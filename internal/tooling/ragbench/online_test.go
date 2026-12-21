package ragbench

import (
	"context"
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/tooling/ragquality"
)

// TestBenchmarkTenantName 校验基准租户名派生：小写、非法字符转连字符、超长截断。
func TestBenchmarkTenantName(t *testing.T) {
	cases := []struct {
		dataset string
		want    string
	}{
		{dataset: "scifact", want: "bench-scifact"},
		{dataset: "Sci Fact", want: "bench-sci-fact"},
		{dataset: "  nfcorpus  ", want: "bench-nfcorpus"},
	}
	for _, c := range cases {
		got, err := BenchmarkTenantName(c.dataset)
		if err != nil {
			t.Fatalf("BenchmarkTenantName(%q) error = %v", c.dataset, err)
		}
		if got != c.want {
			t.Fatalf("BenchmarkTenantName(%q) = %q, want %q", c.dataset, got, c.want)
		}
	}

	long, err := BenchmarkTenantName(strings.Repeat("a", 64))
	if err != nil {
		t.Fatalf("BenchmarkTenantName(long) error = %v", err)
	}
	if len(long) > tenantNameMax {
		t.Fatalf("BenchmarkTenantName(long) = %q, len %d exceeds %d", long, len(long), tenantNameMax)
	}
	if _, err := BenchmarkTenantName("  "); err == nil {
		t.Fatal("BenchmarkTenantName(blank) error = nil, want an error")
	}
}

// TestEvaluateOnlineRequiresDeps 校验在线评测缺少依赖时立即报错，不触碰数据库。
func TestEvaluateOnlineRequiresDeps(t *testing.T) {
	_, err := EvaluateOnline(context.Background(), OnlineDeps{}, ragquality.Dataset{}, OnlineOptions{}, nil, nil)
	if err == nil {
		t.Fatal("EvaluateOnline() error = nil, want an error")
	}
}

// TestCleanupTenantRequiresArgs 校验清理入口的参数校验。
func TestCleanupTenantRequiresArgs(t *testing.T) {
	if err := CleanupTenant(context.Background(), nil, "bench-x"); err == nil {
		t.Fatal("CleanupTenant(nil db) error = nil, want an error")
	}
}
