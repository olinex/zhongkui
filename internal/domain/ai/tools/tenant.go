// 本文件定义本次运行所属租户的 ctx 载体：新运行由 agent 运行上下文携带租户，审批续跑不重建
// 运行上下文，故由 turns 在两条路径上都经 WithRunTenant 写入，供工具门禁在模型调用与工具执行
// 处取回。
package tools

import "context"

// runTenantKey 是运行租户的上下文键。
type runTenantKey struct{}

// WithRunTenant 把本次运行所属租户写入 ctx；tenant 为空时等价于未注入。
func WithRunTenant(ctx context.Context, tenant string) context.Context {
	if tenant == "" {
		return ctx
	}
	return context.WithValue(ctx, runTenantKey{}, tenant)
}

// RunTenant 从 ctx 取回本次运行所属租户；未注入时返回空串。
func RunTenant(ctx context.Context) string {
	tenant, _ := ctx.Value(runTenantKey{}).(string)
	return tenant
}
