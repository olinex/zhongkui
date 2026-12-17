// 本文件定义系统级邮件直发任务（mail:send）的类型常量与载荷构造器。
//
// 任务契约放在邮件能力所在平台包内，使投递侧（HTTP 视图）无需依赖 worker 的消费实现即可
// 编码任务；任务类型字面量统一取自 domain/jobs，避免投递与消费两侧各自复制字面量而失配。
package mail

import (
	// 标准库
	"encoding/json"

	// 第三方
	"github.com/hibiken/asynq"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/jobs"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// MailSendTask 系统级邮件直发任务类型，载荷为 MailSendInput（收件人 + 结构化消息 + 语言）。
// 按系统 smtp 配置直接向指定收件人投递，不经过数据库通知渠道/目标，也不落发送记录。
const MailSendTask = jobs.MailSend

// MailSendInput 系统级邮件直发任务载荷。
type MailSendInput struct {
	// To 收件人邮箱地址（必填，需为合法邮箱）
	To string `json:"to" binding:"required,email"`
	// Message 结构化通知消息（必填），经 locale 模板渲染标题与正文后投递
	Message message.Message `json:"message" binding:"required"`
	// Language 渲染使用的目标语言（可空，回退平台默认语言）
	Language string `json:"language"`
}

// NewMailSendTask 将系统级邮件直发请求编码为 mail:send 异步任务；必填字段缺失或邮箱非法返回错误。
func NewMailSendTask(in MailSendInput) (*asynq.Task, error) {
	if err := validator.Check(&in); err != nil {
		return nil, errors.WithStack(err)
	}
	payload, err := json.Marshal(&in)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return asynq.NewTask(MailSendTask, payload), nil
}
