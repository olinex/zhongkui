// Package tag_event 提供标签事件相关的 asynq 任务处理器。
// EventDetectHandler 消费游标调度器（CursorScheduler）按触发间隔投递的 tag:event:detect 任务：
// 从 core 库加载启用条件，以任务载荷携带的游标时间点（TriggerAt）为检测时间，
// 调用 tagengine 的标签事件识别能力（Detect）完成检测，并将命中事件直接批量入库（status=pending）；
// 抑制评估由 EventSuppressHandler 消费 tag:event:suppress 定时任务完成。
package tag_event

import (
	"context"
	"strconv"
	"time"

	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
)

// 编译期断言：确保 EventDetectHandler 实现了 etl.Handler 接口。
var _ etl.Handler = (*EventDetectHandler)(nil)

// EventDetectHandler 标签事件检测处理器，消费游标调度器投递的 tag:event:detect 任务。
// 流程：解析任务载荷中的游标时间点 -> 加载启用条件 -> 过滤非法表达式
// -> tagengine.Detect 单条 UNION ALL SQL 查询 tag_summings -> 聚合事件 -> 将命中事件批量入库（status=pending）。
type EventDetectHandler struct {
	coreDB *database.DB    // core 库，读取标签事件规则与条件并写入检测结果
	rawDB  *database.DB    // raw 库（ClickHouse），查询 tag_summings 聚合统计
	logger *logging.Logger // 日志记录器
}

// NewEventDetectHandler 由显式依赖创建标签事件检测处理器。
// 供 worker 注册处直接构造，与 pcap.NewPcapBatchHandler 的注册模式一致。
func NewEventDetectHandler(d *handlerdeps.Deps) *EventDetectHandler {
	return &EventDetectHandler{coreDB: d.CoreDB, rawDB: d.RawDB, logger: d.DatabaseLogger}
}

// Do 执行一次标签事件检测。
// 检测时间取自任务载荷中的游标时间点（CursorTaskPayload.TriggerAt），由 CursorScheduler
// 按游标推进投递：即使积压补投或多个触发点并行执行，每个触发点也使用自身时间窗口计算，
// 不会因实际执行时刻漂移而重复或遗漏。载荷解析失败或缺失 triggerAt 时返回错误触发 asynq 重试。
// 表达式非法或阈值非正的条件只记录告警日志与跳过埋点（skips{invalid_condition|invalid_threshold}），
// 入库失败或加载/查询失败返回错误触发 asynq 重试。
// 埋点按条件级记录（平台级、空租户）：每个有效条件记一次 evaluations（命中/未命中）与阈值仪表，
// 命中条件另记 rule_hits 与超出阈值的相对余量，未命中条件记阈值贴近度；
// 整轮检测只记一次 findings（事件数）与一次耗时。
func (h *EventDetectHandler) Do(ctx context.Context, task etl.Task) error {
	start := time.Now()
	ev := metrics.TagEvent{Event: metrics.Event{Domain: models.IdentificationDomainRisk, Stage: metrics.StageDetect}}
	defer func() {
		metrics.Duration(ctx, ev, time.Since(start))
	}()

	now, _, err := pipeline.DecodeCursorTaskPayload[pipeline.NoPayload](task.Payload())
	if err != nil {
		return errors.WithStack(err)
	}
	conds, err := h.loadConditions(ctx)
	if err != nil {
		return errors.WithStack(err)
	}
	valid := make([]tagengine.DetectionCondition, 0, len(conds))
	for _, cond := range conds {
		if _, err := tagengine.TranslateExpression(cond.Expression); err != nil {
			h.logger.Ctx(ctx).Warnf("tag event detect: skip condition %d (rule %d), invalid expression %q: %v",
				cond.ConditionID, cond.RuleID, cond.Expression, err)
			metrics.Skips(ctx, ruleEvent(ev, cond.RuleID, cond.RuleName), metrics.SkipInvalidCondition)
			continue
		}
		if cond.Threshold <= 0 {
			// 阈值非正的条件无法判定命中：不参与查询，只记跳过原因，不引入任何内置缺省阈值。
			h.logger.Ctx(ctx).Warnf("tag event detect: skip condition %d (rule %d), invalid threshold %d",
				cond.ConditionID, cond.RuleID, cond.Threshold)
			metrics.Skips(ctx, ruleEvent(ev, cond.RuleID, cond.RuleName), metrics.SkipInvalidThreshold)
			continue
		}
		valid = append(valid, cond)
	}
	if len(valid) == 0 {
		h.logger.Ctx(ctx).Debug("tag event detect: no enabled valid conditions")
		return nil
	}
	events, stats, err := tagengine.DetectWithStats(ctx, h.rawDB, valid, now)
	if err != nil {
		return errors.WithStack(err)
	}
	recordConditionStats(ctx, ev, stats)
	if len(events) > 0 {
		metrics.Findings(ctx, ev, int64(len(events)))
		if err := h.persistEvents(ctx, events); err != nil {
			return errors.WithStack(err)
		}
		h.logger.Ctx(ctx).Infof("tag event detect: persisted %d events", len(events))
	}
	return nil
}

// ruleEvent 返回带规则定位的条件级事件：规则标识按十进制输出，规则名称原样透传。
func ruleEvent(ev metrics.TagEvent, ruleID uint, ruleName string) metrics.TagEvent {
	ev.RuleID = strconv.FormatUint(uint64(ruleID), 10)
	ev.RuleName = ruleName
	return ev
}

// recordConditionStats 逐条件记录 risk 域埋点：命中记 evaluations{hit}、rule_hits 与超出阈值的相对余量，
// 未命中记 evaluations{miss} 与阈值贴近度；每个有效条件另记一次阈值仪表，供阈值变更追溯。
func recordConditionStats(ctx context.Context, ev metrics.TagEvent, stats []tagengine.ConditionStat) {
	for _, stat := range stats {
		condEv := ruleEvent(ev, stat.RuleID, stat.RuleName)
		if stat.Hit {
			hit := condEv
			hit.Outcome = metrics.OutcomeHit
			metrics.Evaluations(ctx, hit)
			metrics.RuleHits(ctx, hit, 1)
			metrics.RiskHitExcessRatio(ctx, hit, hitExcessRatio(stat.MaxTotal, stat.Threshold))
		} else {
			miss := condEv
			miss.Outcome = metrics.OutcomeMiss
			metrics.Evaluations(ctx, miss)
			metrics.RiskMissProximity(ctx, miss, missProximity(stat.MaxTotal, stat.Threshold))
		}
		metrics.RiskRuleThreshold(ctx, condEv, int64(stat.Threshold))
	}
}

// hitExcessRatio 返回命中超出阈值的相对余量：(实际值 - 阈值) / 阈值；阈值非正时返回 0。
func hitExcessRatio(actual uint64, threshold int) float64 {
	if threshold <= 0 {
		return 0
	}
	return (float64(actual) - float64(threshold)) / float64(threshold)
}

// missProximity 返回未命中的阈值贴近度：实际值 / 阈值；阈值非正时返回 0。
func missProximity(actual uint64, threshold int) float64 {
	if threshold <= 0 {
		return 0
	}
	return float64(actual) / float64(threshold)
}

// loadConditions 从 core 库加载启用且所属规则启用的标签事件条件。
func (h *EventDetectHandler) loadConditions(ctx context.Context) ([]tagengine.DetectionCondition, error) {
	var rows []*tag.TagEventCondition
	if err := h.coreDB.WithContext(ctx).
		Preload("TagEventRule").
		Where("enabled = ?", true).
		Find(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	conds := make([]tagengine.DetectionCondition, 0, len(rows))
	for _, row := range rows {
		if row.TagEventRule.ID == 0 || !row.TagEventRule.Enabled {
			continue
		}
		conds = append(conds, tagengine.DetectionCondition{
			RuleID:         row.TagEventRule.ID,
			RuleName:       row.TagEventRule.Name,
			MatchAll:       row.TagEventRule.MatchAll,
			SuppressWindow: row.TagEventRule.SuppressWindow,
			ConditionID:    row.ID,
			ConditionName:  row.Name,
			// 租户由所属规则承载（条件与规则多对一，条件自身不冗余存储）
			Tenant:     row.TagEventRule.TenantName,
			Model:      row.Model,
			Dimension:  row.Dimension,
			Item:       row.Item,
			Window:     row.Window,
			Threshold:  row.Threshold,
			Expression: row.Expression,
		})
	}
	return conds, nil
}

// persistEvents 将检测命中的标签事件记录批量写入 core 库：记录与其命中明细在同一事务内提交，状态固定为 pending。
func (h *EventDetectHandler) persistEvents(ctx context.Context, events []*tagengine.TagEventRecord) error {
	records := make([]*tag.TagEventRecord, 0, len(events))
	for _, ev := range events {
		records = append(records, toEventModel(ev))
	}
	if len(records) == 0 {
		return nil
	}
	return h.coreDB.WithContext(ctx).Transaction(func(tx *database.DB) error {
		return tx.Create(&records).Error
	})
}

// toEventModel 将检测结果 TagEventRecord 映射为持久化模型：计算 DedupKey、状态置 pending、DetectedAt 透传，命中明细映射为 TagEventRecordHit。
func toEventModel(ev *tagengine.TagEventRecord) *tag.TagEventRecord {
	hits := make([]tag.TagEventRecordHit, 0, len(ev.Hits))
	for _, hit := range ev.Hits {
		hits = append(hits, tag.TagEventRecordHit{
			ConditionID:   hit.ConditionID,
			ConditionName: hit.ConditionName,
			Model:         hit.Model,
			Dimension:     hit.Dimension,
			Item:          hit.Item,
			Count:         hit.Count,
			Threshold:     hit.Threshold,
			Window:        hit.Window,
			IDs:           hit.IDs,
		})
	}
	return &tag.TagEventRecord{
		TenantName: ev.Tenant,
		RuleID:     ev.RuleID,
		RuleName:   ev.RuleName,
		MatchAll:   ev.MatchAll,
		DedupKey:   DedupKey(ev),
		Status:     models.EventStatusPending,
		DetectedAt: ev.DetectedAt,
		Hits:       hits,
	}
}
