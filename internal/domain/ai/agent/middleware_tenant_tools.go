// 本文件实现工具级租户黑名单门禁：每次模型调用前按本次运行所属租户从下发 schema 中剔除被
// 拉黑的工具，并在执行处兜底拒绝（覆盖旧检查点里仍残留的工具调用），使被拉黑租户既看不到
// 工具也无法调用。
package agent

import (
	"context"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
)

// tenantToolGateMiddleware 按运行租户过滤工具 schema 并拦截被拉黑工具的执行。
type tenantToolGateMiddleware[M adk.MessageType] struct {
	*adk.TypedBaseChatModelAgentMiddleware[M]
	// blacklist 工具名 → 被拉黑租户集合；nil 或空表示不限制
	blacklist tools.TenantBlacklist
}

// newTenantToolGateMiddleware 构造租户工具门禁中间件。
func newTenantToolGateMiddleware[M adk.MessageType](blacklist tools.TenantBlacklist) adk.TypedChatModelAgentMiddleware[M] {
	return &tenantToolGateMiddleware[M]{
		TypedBaseChatModelAgentMiddleware: &adk.TypedBaseChatModelAgentMiddleware[M]{},
		blacklist:                         blacklist,
	}
}

// BeforeModelRewriteState 在模型调用前剔除当前租户被拉黑的工具：重建成新切片后回写
// state.ToolInfos（不原地修改共享底层数组）；租户或黑名单为空、或没有命中时保持原状态不变。
func (m *tenantToolGateMiddleware[M]) BeforeModelRewriteState(ctx context.Context, state *adk.TypedChatModelAgentState[M], _ *adk.TypedModelContext[M]) (context.Context, *adk.TypedChatModelAgentState[M], error) {
	if m == nil || len(m.blacklist) == 0 || state == nil || len(state.ToolInfos) == 0 {
		return ctx, state, nil
	}
	tenant := runTenant[M](ctx)
	if tenant == "" {
		return ctx, state, nil
	}
	filtered := make([]*schema.ToolInfo, 0, len(state.ToolInfos))
	for _, info := range state.ToolInfos {
		if info == nil || m.blacklist.Allows(info.Name, tenant) {
			filtered = append(filtered, info)
		}
	}
	if len(filtered) == len(state.ToolInfos) {
		return ctx, state, nil
	}
	state.ToolInfos = filtered
	return ctx, state, nil
}

// WrapInvokableToolCall 在工具执行处兜底校验租户：被拉黑时以工具失败文本回灌（与
// toolExecMiddleware 的错误回灌风格一致，不中断整条流），避免旧检查点里的调用真正触达实现。
func (m *tenantToolGateMiddleware[M]) WrapInvokableToolCall(_ context.Context, endpoint adk.InvokableToolCallEndpoint, tCtx *adk.ToolContext) (adk.InvokableToolCallEndpoint, error) {
	if m == nil || len(m.blacklist) == 0 || tCtx == nil {
		return endpoint, nil
	}
	name := tCtx.Name
	return func(ctx context.Context, argumentsInJSON string, opts ...tool.Option) (string, error) {
		if tenant := runTenant[M](ctx); !m.blacklist.Allows(name, tenant) {
			return "tool " + name + " is not available for the current tenant", nil
		}
		return endpoint(ctx, argumentsInJSON, opts...)
	}, nil
}

// runTenant 解析本次运行所属租户：新运行优先取运行上下文（RunContext.Request.TenantName），
// 审批续跑不重建运行上下文，回落到 turns 注入的 ctx 载体；两者都缺失时返回空串，由调用方按
// 「不限制」处理（嵌入式 / 测试装配）。
func runTenant[M adk.MessageType](ctx context.Context) string {
	if rc, ok := RunContextFrom[M](ctx); ok && rc.Request.TenantName != "" {
		return rc.Request.TenantName
	}
	return tools.RunTenant(ctx)
}
