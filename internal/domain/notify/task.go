// 本文件定义通用通知任务（notify:send:group / notify:send:target）的类型常量与载荷构造器。
//
// 任务类型与载荷属于领域契约，放在领域包内使投递侧（HTTP 视图、标签事件处理器）无需依赖
// worker 的消费实现即可编码任务；任务类型字面量统一取自 domain/jobs，避免投递与消费两侧
// 各自复制字面量而失配。
package notify

import (
	// 标准库
	"encoding/json"

	// 第三方
	"github.com/hibiken/asynq"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/jobs"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

const (
	// SendGroupTask 通用通知组发送任务类型，载荷为 SendGroupInput（租户 + 通知组 +
	// 事件引用 + 消息）。与事件类型解耦：标签事件及其他事件源均可投递该任务，由 worker
	// 消费后先解析为逐目标直投再扇出投递，最终经渠道基座发送。
	SendGroupTask = jobs.NotifySendGroup

	// SendTargetTask 单目标直投任务类型，载荷为 SendTargetInput（租户 + 目标 ID + 事件引用 + 消息）。
	// 不经过通知组，直接投递单个目标，由 worker 消费后经渠道基座发送。
	SendTargetTask = jobs.NotifySendTarget
)

// NewSendGroupTask 将通知组发送请求编码为 notify:send:group 异步任务；必填字段缺失返回错误。
func NewSendGroupTask(in SendGroupInput) (*asynq.Task, error) {
	if err := validator.Check(&in); err != nil {
		return nil, errors.WithStack(err)
	}
	payload, err := json.Marshal(&in)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return asynq.NewTask(SendGroupTask, payload), nil
}

// NewSendTargetTask 将单目标直投请求编码为 notify:send:target 异步任务；必填字段缺失返回错误。
func NewSendTargetTask(in SendTargetInput) (*asynq.Task, error) {
	if err := validator.Check(&in); err != nil {
		return nil, errors.WithStack(err)
	}
	payload, err := json.Marshal(&in)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return asynq.NewTask(SendTargetTask, payload), nil
}
