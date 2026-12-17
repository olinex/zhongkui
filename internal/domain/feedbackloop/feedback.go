// Package feedbackloop 提供识别反馈闭环的领域服务：反馈采集与周期指标快照。
//
// 反馈与指标快照读写 core 库；识别指标明细的口径聚合与埋点记录统一由
// internal/domain/metrics 提供。枚举取值在本包内校验，视图层只做入参映射。
package feedbackloop

import (
	// 标准库
	"context"
	"encoding/json"
	"strconv"
	"strings"

	// 第三方
	"gorm.io/datatypes"
	"gorm.io/gorm/clause"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// feedbackTable 是识别反馈表名，建表语句见 internal/migrations/core/001_init.sql。
const feedbackTable = "identification_feedbacks"

// feedbackUniqueColumns 是唯一索引 uq_identification_feedbacks_subjects 的列清单，
// 同时作为 upsert 的冲突目标与去重键的来源（列顺序须与迁移定义一致）。
var feedbackUniqueColumns = []string{"tenant_name", "domain", "related_id", "target_id", "operator_union_id"}

// FeedbackService 是识别反馈的持久化服务：负责去重 upsert 与反馈指标记录。
// 入参的形状校验（必填 / 枚举 / 长度 / 规则标识格式 / 上下文字节上限）由调用方（视图层）
// 在进入边界时完成；租户隔离同样由调用方保证 tenant 与请求租户一致，本服务只按传入记录落库。
type FeedbackService struct {
	// db core 库连接，反馈表位于 core 库
	db *database.DB
}

// NewFeedbackService 创建识别反馈服务。
func NewFeedbackService(db *database.DB) *FeedbackService {
	return &FeedbackService{db: db}
}

// Create 落库一条识别反馈并记录反馈指标，返回库内权威记录。
//
// 同一（租户, 域, 相关主体标识, 目标主体标识, 操作人账号 UUID）重复提交按唯一索引 upsert 覆盖判定、
// 来源、原因、上下文与两组主体描述，使同一复核被纠正时不产生额外行；写入成功后回读一次，
// 保证返回的 ID 与时间戳来自数据库而非本地构造。
// 规则类目标主体的规则维度不落库：tag / risk 域的目标主体标识本身就是规则 ID，需要时按需派生。
func (s *FeedbackService) Create(ctx context.Context, record *core.IdentificationFeedback) (*core.IdentificationFeedback, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("feedbackloop: feedback service has no core database")
	}
	if record == nil {
		return nil, errors.New("feedbackloop: nil identification feedback")
	}
	columns := make([]clause.Column, 0, len(feedbackUniqueColumns))
	for _, name := range feedbackUniqueColumns {
		columns = append(columns, clause.Column{Name: name})
	}
	if err := s.db.WithContext(ctx).Table(feedbackTable).Clauses(clause.OnConflict{
		Columns: columns,
		DoUpdates: clause.AssignmentColumns([]string{
			"verdict", "source", "reason", "context",
			"related_model", "related_ref", "target_model", "target_ref",
			"updated_at",
		}),
	}).Create(record).Error; err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: upsert identification feedback %q failed", feedbackDedupKey(record))
	}

	stored, err := s.findByDedupKey(ctx, record)
	if err != nil {
		return nil, errors.WithStack(err)
	}

	// 指标在落库成功后记录：写入失败的提交不应出现在反馈趋势里，避免看板与库内数据不一致。
	// 模型维度取相关主体（识别结果所在的数据记录），规则维度取规则类目标主体的派生标识。
	metrics.Feedback(ctx, metrics.FeedbackEvent{
		Event: metrics.Event{
			Tenant:  record.TenantName,
			Domain:  record.Domain,
			Stage:   metrics.StageFeedback,
			Outcome: metrics.OutcomeHit,
		},
		Model:    models.ModelKey(record.RelatedModel),
		Protocol: feedbackContextProtocol(record.Context),
		RuleID:   feedbackRuleID(record.Domain, record.TargetID),
	}, record.Verdict)
	return stored, nil
}

// findByDedupKey 按唯一索引列回读一条反馈，返回库内权威记录（含 ID 与时间戳）。
func (s *FeedbackService) findByDedupKey(ctx context.Context, record *core.IdentificationFeedback) (*core.IdentificationFeedback, error) {
	var stored core.IdentificationFeedback
	err := s.db.WithContext(ctx).Table(feedbackTable).
		Where("tenant_name = ? AND domain = ? AND related_id = ? AND target_id = ? AND operator_union_id = ?",
			record.TenantName, record.Domain, record.RelatedID, record.TargetID, record.OperatorUnionID).
		Take(&stored).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: reload identification feedback %q failed", feedbackDedupKey(record))
	}
	return &stored, nil
}

// feedbackDedupKey 返回一条反馈的去重键（与唯一索引列同源），用于日志与排障定位重复提交。
func feedbackDedupKey(record *core.IdentificationFeedback) string {
	return strings.Join([]string{
		record.TenantName,
		string(record.Domain),
		record.RelatedID,
		record.TargetID,
		record.OperatorUnionID.String(),
	}, "|")
}

// feedbackRuleID 规则维度取值：tag / risk 域的目标主体标识本身就是规则 ID，直接按十进制使用；
// API 域的目标主体是元信息，没有规则归属；非正整数标识视为无规则归属，输出空串。
func feedbackRuleID(domain models.IdentificationDomain, targetID string) string {
	switch domain {
	case models.IdentificationDomainTag, models.IdentificationDomainRisk:
		id, err := strconv.ParseInt(targetID, 10, 64)
		if err != nil || id <= 0 {
			return ""
		}
		return strconv.FormatInt(id, 10)
	default:
		return ""
	}
}

// feedbackContextProtocol 从域内上下文取协议标识：仅接受枚举类 apiProtocol 的合法取值，
// 其余（字段缺失、JSON 非法、非字符串或未知取值）返回空串，不产生协议属性，也不影响反馈落库。
func feedbackContextProtocol(raw datatypes.JSON) models.Protocol {
	if len(raw) == 0 {
		return ""
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		return ""
	}
	protocol, _ := fields["protocol"].(string)
	switch models.Protocol(protocol) {
	case models.ProtocolHTTP1, models.ProtocolHTTP2:
		return models.Protocol(protocol)
	default:
		return ""
	}
}
