// 本文件把无人值守运行上下文 Automation 及其读写入口、降级文案收敛到工具层（tools 包）并在
// agent 包保留同名入口：无人值守装配（turns / 周期报告）与审核中间件继续使用 agent 的公开符号，
// 实际定义只有 tools 一份，避免两个包各持一个不可互换的结构。
package agent

import (
	"context"

	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
)

// Automation 是无人值守运行上下文（定义见 tools 包）。
type Automation = tools.Automation

// WithAutomation 把无人值守上下文写入 ctx；automation 为 nil 时原样返回 ctx。
func WithAutomation(ctx context.Context, automation *Automation) context.Context {
	return tools.WithAutomation(ctx, automation)
}

// AutomationFrom 读取当前 ctx 中的无人值守上下文。
func AutomationFrom(ctx context.Context) (*Automation, bool) {
	return tools.AutomationFrom(ctx)
}

const (
	// AskUserUnattendedNotice 是无人值守时 ask_user 的降级提示。
	AskUserUnattendedNotice = tools.AskUserUnattendedNotice
	// ApiInvokeUnavailableNotice 是无人值守且服务端调用器未配置时 api_invoke 的回灌文本。
	ApiInvokeUnavailableNotice = tools.ApiInvokeUnavailableNotice
	// ApiInvokeFailedPrefix 是无人值守时 api_invoke 执行失败的回灌文本前缀。
	ApiInvokeFailedPrefix = tools.ApiInvokeFailedPrefix
)
