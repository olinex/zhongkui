package metrics

import "context"

// tenantContextKey 是租户上下文值的私有键类型，避免与其他包的同名键碰撞。
type tenantContextKey struct{}

// WithTenant 把租户写入上下文，供识别埋点在无法从目标记录取得租户时回退使用；
// tenant 为空串表示平台级（全局任务），同样写入以显式覆盖上游上下文中的租户。
func WithTenant(ctx context.Context, tenant string) context.Context {
	return context.WithValue(ctx, tenantContextKey{}, tenant)
}

// TenantFrom 从上下文解析租户；上下文无值或值非字符串时返回空串（平台级）。
func TenantFrom(ctx context.Context) string {
	tenant, ok := ctx.Value(tenantContextKey{}).(string)
	if !ok {
		return ""
	}
	return tenant
}
