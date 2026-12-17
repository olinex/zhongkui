package tag_event

import (
	// 标准库
	"context"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// cleanupTaskPayload 清理任务载荷，保留期随任务调度参数一并维护于 etcd 的 scheduler/cfg 配置。
type cleanupTaskPayload struct {
	// Retention 清理保留期；suppressed 事件 detected_at 早于"当前时间-保留期"即被删除。
	// 缺省值与取值范围由 default / binding 标签声明。
	Retention serializer.DurationNS `json:"retention" default:"168h" binding:"required,gt=0"`
}

// EventCleanupHandler 标签事件无效记录清理处理器，消费 tag:event:cleanup 任务。
// 语义：suppressed 状态仅表示"同一事件键在抑制窗口内被抑制、从未向用户发送通知"，
// 属无效数据可安全清理；已通知后被自动/手动关闭的事件状态为 closed，是真实验告警历史，予以保留。
type EventCleanupHandler struct {
	coreDB *database.DB    // core 库，删除无效标签事件
	logger *logging.Logger // 日志记录器
}

// 编译期断言：确保 EventCleanupHandler 实现了 etl.Handler 接口。
var _ etl.Handler = (*EventCleanupHandler)(nil)

// NewEventCleanupHandler 由显式依赖创建无效记录清理处理器。
func NewEventCleanupHandler(d *handlerdeps.Deps) *EventCleanupHandler {
	return &EventCleanupHandler{coreDB: d.CoreDB, logger: d.DatabaseLogger}
}

// Do 执行一次清理：解析任务载荷中的保留期（缺失或非正值时用默认 7 天），
// 单条 DELETE 删除 status=suppressed 且 detected_at 早于截止时间的记录，命中明细经数据库外键级联删除。
func (h *EventCleanupHandler) Do(ctx context.Context, task etl.Task) error {
	retention, err := parseCleanupRetention(task.Payload())
	if err != nil {
		// 保留期非法属配置错误：必须中断清理，避免以 0 保留期误删全部 suppressed 事件。
		h.logger.Ctx(ctx).Warnf("tag event cleanup: parse retention failed: %v", err)
		return errors.WithStack(err)
	}
	cutoff := time.Now().Add(-retention)
	res := h.coreDB.WithContext(ctx).
		Where("status = ? AND detected_at < ?", models.EventStatusSuppressed, cutoff).
		Delete(&tag.TagEventRecord{})
	if res.Error != nil {
		return errors.WithStack(res.Error)
	}
	if res.RowsAffected > 0 {
		h.logger.Ctx(ctx).Infof("tag event cleanup: deleted %d suppressed events (retention=%s)", res.RowsAffected, retention)
	}
	return nil
}

// parseCleanupRetention 从任务载荷解码清理保留期：default 标签填默认值，binding 标签校验正值。
// 解析或校验失败返回错误，调用方不得以 0 保留期继续清理。
func parseCleanupRetention(raw []byte) (time.Duration, error) {
	payload, err := etl.DecodePayload[cleanupTaskPayload](raw)
	if err != nil {
		return 0, err
	}
	return payload.Retention.Std(), nil
}
