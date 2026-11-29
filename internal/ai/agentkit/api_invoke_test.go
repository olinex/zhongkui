package agentkit

import (
	"strings"
	"testing"
)

// TestApiInvokeResolvePathRejectsDotSegments 校验路径参数取值不得为点段：`.` 与 `..` 会被路径
// 规范化折叠，使实际请求落到能力声明之外的端点（如 /api/v1/ai/doc/../get → /api/v1/ai/get），
// 从而绕开能力白名单声明。
func TestApiInvokeResolvePathRejectsDotSegments(t *testing.T) {
	for _, value := range []string{".", ".."} {
		t.Run(value, func(t *testing.T) {
			if _, err := apiInvokeResolvePath("/api/v1/ai/doc/:id/get", map[string]string{"id": value}); err == nil ||
				!strings.Contains(err.Error(), "must not be a dot segment") {
				t.Fatalf("apiInvokeResolvePath(id=%q) error = %v, want a dot-segment rejection", value, err)
			}
		})
	}
}

// TestApiInvokeResolvePathAcceptsIdentifierValues 校验点段拒绝不影响正常标识符取值，
// 含带点号与波浪号的版本号/文件名。
func TestApiInvokeResolvePathAcceptsIdentifierValues(t *testing.T) {
	cases := []struct {
		// value 路径参数取值
		value string
		// want 期望填充后的完整路径
		want string
	}{
		{"42", "/api/v1/ai/doc/42/get"},
		{"a.b", "/api/v1/ai/doc/a.b/get"},
		{"v1.2", "/api/v1/ai/doc/v1.2/get"},
		{"...", "/api/v1/ai/doc/.../get"},
		{"release~1", "/api/v1/ai/doc/release~1/get"},
	}
	for _, tc := range cases {
		t.Run(tc.value, func(t *testing.T) {
			got, err := apiInvokeResolvePath("/api/v1/ai/doc/:id/get", map[string]string{"id": tc.value})
			if err != nil {
				t.Fatalf("apiInvokeResolvePath(id=%q) error = %v", tc.value, err)
			}
			if got != tc.want {
				t.Fatalf("apiInvokeResolvePath(id=%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}
