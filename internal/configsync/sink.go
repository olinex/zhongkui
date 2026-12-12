// Package configsync 提供统一配置变更总线（internal/pkg/hotsync）的业务侧落库实现。
//
// 总线只负责发布变更信号与本地收敛，本身不依赖数据库；变更审计由本包的 AuditSink
// 实现 hotsync.AuditSink 接口后注入，使「事件是变更信号、权威数据在 DB」的语义在
// 审计侧同样成立：审计行只记录谁在何时把哪个配置域推进到了哪个 revision，不含配置内容。
package configsync

import (
	// 标准库
	"context"
	"fmt"
	"math/rand/v2"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
)

const (
	// cleanupProbabilityDenominator 惰性清理的抽样分母：每次审计写入以 1/64 的概率
	// 顺带清理过期记录，避免引入独立调度任务，也不让每次写入都付出一次 DELETE 的代价。
	cleanupProbabilityDenominator = 64
	// retentionDays 审计记录的保留天数，与面板「最近 30 天」的查询口径一致。
	retentionDays = 30
)

// AuditSink 把总线广播成功的事件写入 core 库的 config_change_events 表。
// 写入是 best-effort 的：错误直接返回给总线，由总线记日志并计入状态，
// 不影响已提交的业务写入与广播结果。
type AuditSink struct {
	// db core 库连接，写入与清理共用该连接（请求 / 运行上下文由调用方经 ctx 传入）
	db *database.DB
}

// NewAuditSink 创建变更审计落库实现。
// db 是审计写入的必要依赖，nil 属于装配期编程错误，构造时直接 panic（fail fast），
// 避免审计在运行期静默失效。
func NewAuditSink(db *database.DB) *AuditSink {
	if db == nil {
		panic("configsync: NewAuditSink requires a non-nil database")
	}
	return &AuditSink{db: db}
}

// Record 记录一次成功广播：写入一行审计记录，并按低频概率顺带清理过期记录。
//
// e.At 为零值时以当前时间作为发生时刻；清理失败与写入失败一样只返回错误，
// 由总线记日志，不重试也不阻断调用方。接收者或数据库为 nil 属于装配期编程错误，
// 直接 panic，不静默跳过审计。
func (s *AuditSink) Record(ctx context.Context, e hotsync.Envelope, role string) error {
	if s == nil || s.db == nil {
		panic("configsync: AuditSink.Record requires a non-nil sink and database")
	}
	occurredAt := e.At
	if occurredAt.IsZero() {
		occurredAt = time.Now()
	}
	event := core.ConfigChangeEvent{
		Scope:      string(e.Scope),
		TenantName: e.Tenant,
		ChangeKey:  e.Key,
		Revision:   e.Rev,
		Source:     e.Source,
		Role:       role,
		Reason:     e.Reason,
		OccurredAt: occurredAt,
	}
	if err := s.db.WithContext(ctx).Create(&event).Error; err != nil {
		return errors.Wrapf(err, "configsync: record audit event of scope %s failed", e.Scope)
	}
	if rand.IntN(cleanupProbabilityDenominator) != 0 {
		return nil
	}
	return s.cleanup(ctx)
}

// cleanup 删除超过保留期的审计记录；仅由 Record 低频抽样触发。
func (s *AuditSink) cleanup(ctx context.Context) error {
	statement := fmt.Sprintf(
		"DELETE FROM config_change_events WHERE occurred_at < NOW() - INTERVAL '%d days'",
		retentionDays,
	)
	if err := s.db.WithContext(ctx).Exec(statement).Error; err != nil {
		return errors.Wrapf(err, "configsync: cleanup expired audit events failed")
	}
	return nil
}
