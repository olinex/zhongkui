// Package mail 提供系统级邮件直发（mail:send）的 asynq 任务处理器。
// MailSendHandler 消费 mail:send 任务：解析 MailSendInput 载荷后，调用 internal/pkg/mail
// 的 Sender 按系统 smtp 配置直接向指定收件人投递邮件，不经过数据库通知渠道/目标，
// 也不落任何发送记录。
package mail

import (
	// 标准库
	"context"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	mailpkg "zhongkuisec.com/zhongkui/internal/pkg/mail"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
)

// mailSender 邮件直发器接口，定义在消费侧并与 internal/pkg/mail 解耦，便于单元测试注入替代实现。
type mailSender interface {
	Send(ctx context.Context, to string, msg message.Message, lang string) error
}

// 编译期断言：确保 MailSendHandler 实现了 etl.Handler 接口。
var _ etl.Handler = (*MailSendHandler)(nil)

// MailSendHandler 系统级邮件直发处理器，消费 mail:send 任务。
// 解析邮件载荷后调用 Sender.Send 按系统 smtp 配置直接投递；
// 载荷非法返回错误触发重试。
type MailSendHandler struct {
	// sender 邮件直发器，按系统 smtp 配置直接投递邮件。
	sender mailSender
	// logger 结构化日志记录器。
	logger *logging.Logger
}

// NewMailSendHandler 由显式依赖创建系统级邮件直发处理器。
func NewMailSendHandler(d *handlerdeps.Deps) *MailSendHandler {
	return &MailSendHandler{sender: d.MailSender, logger: d.DatabaseLogger}
}

// Do 消费一条 mail:send 任务：解析 MailSendInput 载荷并调用 Sender.Send 直接投递；
// 载荷非法或投递失败返回错误触发重试。
func (h *MailSendHandler) Do(ctx context.Context, task etl.Task) error {
	input, err := etl.DecodePayload[mailpkg.MailSendInput](task.Payload())
	if err != nil {
		return errors.WithStack(err)
	}
	if err := h.sender.Send(ctx, input.To, input.Message, input.Language); err != nil {
		h.logger.Ctx(ctx).Errorf("mail: send failed (to=%s template=%s): %v", input.To, input.Message.Template, err)
		return errors.WithStack(err)
	}
	return nil
}
