// 本文件覆盖基准租户绑定文件的读写与路径口径：绑定文件把「语料 → 租户」的事实落盘，
// 评测与复跑据此定位索引，代码不再依赖命名规则推导租户。
package rag

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestTenantBindingRoundTrip 校验绑定文件读写往返、缺失文件的判定与路径形状。
func TestTenantBindingRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tenant-small.json")
	if _, ok, err := LoadTenantBinding(path); err != nil || ok {
		t.Fatalf("LoadTenantBinding(missing) ok = %v, err = %v, want ok=false and no error", ok, err)
	}

	want := TenantBinding{Dataset: "scifact", Scale: "small", Tenant: "bench-0123456789abcdef", Documents: 100, Chunks: 111}
	if err := SaveTenantBinding(path, want); err != nil {
		t.Fatalf("SaveTenantBinding() error = %v", err)
	}
	got, ok, err := LoadTenantBinding(path)
	if err != nil || !ok {
		t.Fatalf("LoadTenantBinding() ok = %v, err = %v, want ok=true", ok, err)
	}
	if got != want {
		t.Fatalf("LoadTenantBinding() = %+v, want %+v", got, want)
	}

	// 空 tenant 的绑定文件视为非法，避免评测拿到空租户名后静默查空
	if err := SaveTenantBinding(path, TenantBinding{Dataset: "scifact", Scale: "small"}); err != nil {
		t.Fatalf("SaveTenantBinding(empty tenant) error = %v", err)
	}
	if _, ok, err := LoadTenantBinding(path); err == nil || ok {
		t.Fatalf("LoadTenantBinding(empty tenant) ok = %v, err = %v, want an error", ok, err)
	}
}

// TestTenantBindingPath 校验绑定文件路径按数据集与规模隔离，并收敛为安全路径段。
func TestTenantBindingPath(t *testing.T) {
	path := TenantBindingPath("Sci Fact", "large")
	if !strings.HasSuffix(path, filepath.Join("Sci_Fact", "tenant-large.json")) {
		t.Fatalf("TenantBindingPath() = %q, want <dir>/Sci_Fact/tenant-large.json", path)
	}
	if !strings.HasPrefix(path, DefaultBaselineDir) {
		t.Fatalf("TenantBindingPath() = %q, want it under %q", path, DefaultBaselineDir)
	}
}
