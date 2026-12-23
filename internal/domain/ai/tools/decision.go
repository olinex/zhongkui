// 本文件定义工具执行前所需的审核结论及其取用入口：结论由 agent 的审核中间件写入运行态，
// 工具实现（尤其 ask_user / api_invoke）通过装配时注入的 DecisionLookup 读取，避免工具层反向依赖
// 审核中间件的内部状态结构。
package tools

import (
	"context"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
)

// Decision 是一次工具调用的审核结论（工具实现只消费这三项）。
type Decision struct {
	// AuditLevel 审核重要级
	AuditLevel contract.AuditLevel
	// ApprovalRequired 最终是否需人工审核
	ApprovalRequired bool
	// Round 所属工具轮次（从 1 起）
	Round int
}

// DecisionLookup 按 callID 取回本次运行的审核结论；ok=false 表示尚无结论（调用方可按最严档兜底）。
type DecisionLookup func(ctx context.Context, callID string) (Decision, bool)
