package metrics

import (
	"context"
	"testing"
)

// TestTenantContext 校验租户写入与解析：无值为空串，写入后可读，重复写入以最后一次为准。
func TestTenantContext(t *testing.T) {
	if tenant := TenantFrom(context.Background()); tenant != "" {
		t.Errorf("未写入租户时应返回空串，实际为 %q", tenant)
	}

	ctx := WithTenant(context.Background(), "tenant-a")
	if tenant := TenantFrom(ctx); tenant != "tenant-a" {
		t.Errorf("租户应为 tenant-a，实际为 %q", tenant)
	}

	// 显式写入空串表示平台级，覆盖上游上下文中的租户。
	overridden := WithTenant(ctx, "")
	if tenant := TenantFrom(overridden); tenant != "" {
		t.Errorf("显式平台级租户应为空串，实际为 %q", tenant)
	}
	// 覆盖不污染上游上下文。
	if tenant := TenantFrom(ctx); tenant != "tenant-a" {
		t.Errorf("上游上下文租户应保持 tenant-a，实际为 %q", tenant)
	}
}

// TestEventTenantOf 校验埋点租户解析：显式租户优先，其次为上下文租户，均缺失为空串。
func TestEventTenantOf(t *testing.T) {
	ctx := WithTenant(context.Background(), "tenant-ctx")

	if tenant := (Event{Tenant: "tenant-explicit"}).tenantOf(ctx); tenant != "tenant-explicit" {
		t.Errorf("显式租户应优先，实际为 %q", tenant)
	}
	if tenant := (Event{}).tenantOf(ctx); tenant != "tenant-ctx" {
		t.Errorf("缺少显式租户时应回退上下文租户，实际为 %q", tenant)
	}
	if tenant := (Event{}).tenantOf(context.Background()); tenant != "" {
		t.Errorf("无任何租户来源时应为空串，实际为 %q", tenant)
	}
}
