package base

import "testing"

// TestTenantScope 测试跨租户操作的作用域解析：租户并入内置系统租户，
// 空租户不追加系统作用域（保持既有「空租户不命中」语义），系统租户本身不重复。
func TestTenantScope(t *testing.T) {
	cases := []struct {
		name       string
		tenantName string
		want       []string
	}{
		{name: "empty keeps empty only", tenantName: "", want: []string{""}},
		{name: "system tenant stays single", tenantName: SystemTenant, want: []string{SystemTenant}},
		{name: "tenant appends system", tenantName: "tenant-a", want: []string{"tenant-a", SystemTenant}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := TenantScope(tc.tenantName)
			if len(got) != len(tc.want) {
				t.Fatalf("TenantScope(%q) = %v, want %v", tc.tenantName, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("TenantScope(%q)[%d] = %q, want %q", tc.tenantName, i, got[i], tc.want[i])
				}
			}
		})
	}
}
