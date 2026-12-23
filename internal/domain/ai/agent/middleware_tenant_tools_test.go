// 本文件覆盖工具级租户黑名单门禁：schema 按运行租户过滤、审批续跑的租户载体回落、空租户
// 不过滤，以及执行处对被拉黑工具的兜底拒绝。
package agent

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
)

// newToolGateState 构造携带给定工具名的模型调用状态。
func newToolGateState(names ...string) *adk.TypedChatModelAgentState[*schema.Message] {
	infos := make([]*schema.ToolInfo, 0, len(names))
	for _, name := range names {
		infos = append(infos, &schema.ToolInfo{Name: name})
	}
	return &adk.TypedChatModelAgentState[*schema.Message]{ToolInfos: infos}
}

// toolInfoNames 取出状态中的工具名（顺序）。
func toolInfoNames(state *adk.TypedChatModelAgentState[*schema.Message]) []string {
	names := make([]string, 0, len(state.ToolInfos))
	for _, info := range state.ToolInfos {
		names = append(names, info.Name)
	}
	return names
}

// TestTenantToolGateFiltersBlacklistedSchema 校验新运行按 RunContext 的租户过滤 schema：
// 被拉黑租户看不到受限工具，其他租户的工具清单不变。
func TestTenantToolGateFiltersBlacklistedSchema(t *testing.T) {
	middleware := newTenantToolGateMiddleware[*schema.Message](tools.TenantBlacklist{
		"secret_tool": {"ns-a": {}},
	})
	cases := []struct {
		name   string
		tenant string
		want   []string
	}{
		{name: "blacklisted tenant", tenant: "ns-a", want: []string{"json"}},
		{name: "other tenant", tenant: "ns-b", want: []string{"secret_tool", "json"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := WithRunContext[*schema.Message](context.Background(), RunContext[*schema.Message]{
				Request: Request{TenantName: tc.tenant},
			})
			state := newToolGateState("secret_tool", "json")
			_, got, err := middleware.BeforeModelRewriteState(ctx, state, nil)
			if err != nil {
				t.Fatalf("BeforeModelRewriteState error = %v", err)
			}
			names := toolInfoNames(got)
			if len(names) != len(tc.want) {
				t.Fatalf("tool infos = %v, want %v", names, tc.want)
			}
			for i := range tc.want {
				if names[i] != tc.want[i] {
					t.Fatalf("tool infos = %v, want %v", names, tc.want)
				}
			}
		})
	}
}

// TestTenantToolGateUsesRunTenantFallback 校验审批续跑（无 RunContext）时回落到 turns 注入的
// 租户载体，过滤规则与新运行一致。
func TestTenantToolGateUsesRunTenantFallback(t *testing.T) {
	middleware := newTenantToolGateMiddleware[*schema.Message](tools.TenantBlacklist{
		"secret_tool": {"ns-a": {}},
	})
	ctx := tools.WithRunTenant(context.Background(), "ns-a")
	state := newToolGateState("secret_tool", "json")
	_, got, err := middleware.BeforeModelRewriteState(ctx, state, nil)
	if err != nil {
		t.Fatalf("BeforeModelRewriteState error = %v", err)
	}
	names := toolInfoNames(got)
	if len(names) != 1 || names[0] != "json" {
		t.Fatalf("tool infos = %v, want only json", names)
	}
}

// TestTenantToolGateKeepsToolsWithoutTenant 校验租户缺失（嵌入式 / 测试装配）时不做过滤，
// 即使工具在某个租户的黑名单中。
func TestTenantToolGateKeepsToolsWithoutTenant(t *testing.T) {
	middleware := newTenantToolGateMiddleware[*schema.Message](tools.TenantBlacklist{
		"secret_tool": {"ns-a": {}},
	})
	state := newToolGateState("secret_tool", "json")
	_, got, err := middleware.BeforeModelRewriteState(context.Background(), state, nil)
	if err != nil {
		t.Fatalf("BeforeModelRewriteState error = %v", err)
	}
	if names := toolInfoNames(got); len(names) != 2 {
		t.Fatalf("tool infos = %v, want both tools when the tenant is unknown", names)
	}
}

// TestTenantToolGateRejectsInvocation 校验执行处兜底：被拉黑租户调用受限工具时返回失败文本，
// 且底层执行器不被调用；未拉黑租户照常执行。
func TestTenantToolGateRejectsInvocation(t *testing.T) {
	middleware := newTenantToolGateMiddleware[*schema.Message](tools.TenantBlacklist{
		"secret_tool": {"ns-a": {}},
	})
	called := false
	endpoint := func(context.Context, string, ...tool.Option) (string, error) {
		called = true
		return "ok", nil
	}
	wrapped, err := middleware.WrapInvokableToolCall(context.Background(), endpoint, &adk.ToolContext{Name: "secret_tool"})
	if err != nil {
		t.Fatalf("WrapInvokableToolCall error = %v", err)
	}

	out, err := wrapped(tools.WithRunTenant(context.Background(), "ns-a"), "{}")
	if err != nil {
		t.Fatalf("wrapped call error = %v", err)
	}
	if called {
		t.Fatal("the endpoint must not be invoked for a blacklisted tenant")
	}
	if out != "tool secret_tool is not available for the current tenant" {
		t.Fatalf("rejected result = %q, want the tenant restriction text", out)
	}

	out, err = wrapped(tools.WithRunTenant(context.Background(), "ns-b"), "{}")
	if err != nil {
		t.Fatalf("wrapped call error = %v", err)
	}
	if !called || out != "ok" {
		t.Fatalf("allowed result = (%q, called=%v), want the endpoint output", out, called)
	}
}
