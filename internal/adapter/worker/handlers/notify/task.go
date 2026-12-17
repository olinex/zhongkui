// Package notify 提供通用通知发送的 asynq 任务处理器。
// SendGroupHandler 消费标签事件等事件源投递的 notify:send:group 任务：解析
// SendGroupInput 载荷后，调用 internal/domain/notify 的 Service.ResolveGroupTargets 将通知组
// 分解为逐目标直投入参，再以 SendTargetHandler 的 notify:send:target 任务逐目标扇出投递。
// SendTargetHandler 消费 notify:send:target 任务：解析 SendTargetInput 载荷后，调用
// internal/domain/notify 的 Service 不经通知组直接投递单个目标（SendToTarget）。
package notify

import (
	// 标准库
	"context"

	// 第三方
	"github.com/hibiken/asynq"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps"
	notifybase "zhongkuisec.com/zhongkui/internal/domain/notify"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// taskEnqueuer 任务投递客户端接口，定义在消费侧并与 tag_event 包解耦（不能 import 该包），
// 便于单元测试注入替代实现。
type taskEnqueuer interface {
	EnqueueContext(ctx context.Context, task *asynq.Task, opts ...asynq.Option) (*asynq.TaskInfo, error)
}

// 编译期断言：确保 SendGroupHandler 实现了 etl.Handler 接口。
var _ etl.Handler = (*SendGroupHandler)(nil)

// 编译期断言：确保 SendTargetHandler 实现了 etl.Handler 接口。
var _ etl.Handler = (*SendTargetHandler)(nil)

// SendGroupHandler 通用通知组发送处理器，消费 notify:send:group 任务。
// 解析载荷后调用 Service.ResolveGroupTargets 将通知组分解为逐目标直投入参，再为每个
// 目标投递一条 notify:send:target 任务（由 SendTargetHandler 消费完成实际发送与记录写入）；
// 载荷非法返回错误触发重试。
type SendGroupHandler struct {
	// service 通知服务，负责将通知组解析为逐目标直投入参。
	service *notifybase.Service
	// client 任务投递客户端，用于扇出投递逐目标直投任务。
	client taskEnqueuer
	// logger 结构化日志记录器。
	logger *logging.Logger
}

// NewSendGroupHandler 由显式依赖创建通用通知组发送处理器。
func NewSendGroupHandler(d *handlerdeps.Deps) *SendGroupHandler {
	logger := d.DatabaseLogger
	return &SendGroupHandler{
		service: notifybase.NewService(d.CoreDB, logger, d.MessagePool),
		client:  d.PipelineClient,
		logger:  logger,
	}
}

// Do 消费一条 notify:send:group 任务：解析 SendGroupInput 载荷，解析通知组并扇出为
// 逐目标直投任务；载荷非法返回错误触发重试。任一目标任务投递失败都会累计并返回非 nil
// 错误以触发重试，目标级幂等可在重试时去重。
func (h *SendGroupHandler) Do(ctx context.Context, task etl.Task) error {
	input, err := etl.DecodePayload[notifybase.SendGroupInput](task.Payload())
	if err != nil {
		return errors.WithStack(err)
	}
	targets, err := h.service.ResolveGroupTargets(ctx, input)
	if err != nil {
		h.logger.Ctx(ctx).Errorf("notify: resolve group targets failed (tenant=%s groupID=%v event=%s/%d): %v",
			input.Tenant, input.GroupID, input.EventType, input.EventID, err)
		return errors.WithStack(err)
	}
	h.logger.Ctx(ctx).Infof("notify: fan out %d send:target tasks (tenant=%s groupID=%v event=%s/%d)",
		len(targets), input.Tenant, input.GroupID, input.EventType, input.EventID)
	var enqueueErr error
	for _, target := range targets {
		t, err := notifybase.NewSendTargetTask(target)
		if err != nil {
			enqueueErr = errors.Join(enqueueErr, err)
			continue
		}
		if _, err := h.client.EnqueueContext(ctx, t, asynq.MaxRetry(3)); err != nil {
			enqueueErr = errors.Join(enqueueErr, err)
		}
	}
	return errors.WithStack(enqueueErr)
}

// SendTargetHandler 单目标直投处理器，消费 notify:send:target 任务。
// 解析载荷后调用 Service.SendToTarget 不经通知组直接投递单个目标；
// 载荷非法返回错误触发重试。
type SendTargetHandler struct {
	// service 通知服务，负责单目标直投发送。
	service *notifybase.Service
	// logger 结构化日志记录器。
	logger *logging.Logger
}

// NewSendTargetHandler 由显式依赖创建单目标直投处理器。
func NewSendTargetHandler(d *handlerdeps.Deps) *SendTargetHandler {
	logger := d.DatabaseLogger
	return &SendTargetHandler{
		service: notifybase.NewService(d.CoreDB, logger, d.MessagePool),
		logger:  logger,
	}
}

// Do 消费一条 notify:send:target 任务：解析 SendTargetInput 载荷并执行直投；载荷非法返回错误触发重试。
func (h *SendTargetHandler) Do(ctx context.Context, task etl.Task) error {
	input, err := etl.DecodePayload[notifybase.SendTargetInput](task.Payload())
	if err != nil {
		return errors.WithStack(err)
	}
	if err := h.service.SendToTarget(ctx, input); err != nil {
		h.logger.Ctx(ctx).Errorf("notify: send-to-target failed (tenant=%s targetID=%d event=%s/%d): %v",
			input.Tenant, input.TargetID, input.EventType, input.EventID, err)
		return errors.WithStack(err)
	}
	return nil
}
