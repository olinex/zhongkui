package chunking

import (
	"context"
	"math"
	"strings"
	"testing"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// TestNDCGAtK 校验文档级 NDCG 口径：完美排序为 1、无命中为 0、分级增益按折损累加。
func TestNDCGAtKDocumentLevel(t *testing.T) {
	cases := []struct {
		name   string
		ranked []string
		gains  map[string]float64
		want   float64
	}{
		{name: "perfect", ranked: []string{"a", "b"}, gains: map[string]float64{"a": 2, "b": 1}, want: 1},
		{name: "no-hit", ranked: []string{"c"}, gains: map[string]float64{"a": 1}, want: 0},
		{name: "graded-reversed", ranked: []string{"b", "a"}, gains: map[string]float64{"a": 2, "b": 1}, want: 0.8597},
	}
	for _, c := range cases {
		got := corpus.NDCGAtK(c.ranked, c.gains, 5)
		if math.Abs(got-c.want) > 1e-4 {
			t.Errorf("%s: corpus.NDCGAtK() = %.4f, want %.4f", c.name, got, c.want)
		}
	}
}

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
		got, err := corpus.BenchmarkTenantName(c.dataset)
		if err != nil {
			t.Fatalf("corpus.BenchmarkTenantName(%q) error = %v", c.dataset, err)
		}
		if got != c.want {
			t.Fatalf("corpus.BenchmarkTenantName(%q) = %q, want %q", c.dataset, got, c.want)
		}
	}

	long, err := corpus.BenchmarkTenantName(strings.Repeat("a", 64))
	if err != nil {
		t.Fatalf("corpus.BenchmarkTenantName(long) error = %v", err)
	}
	if len(long) > corpus.TenantNameMax {
		t.Fatalf("corpus.BenchmarkTenantName(long) = %q, len %d exceeds %d", long, len(long), corpus.TenantNameMax)
	}
	if _, err := corpus.BenchmarkTenantName("  "); err == nil {
		t.Fatal("corpus.BenchmarkTenantName(blank) error = nil, want an error")
	}
}

// TestEvaluateOnlineRequiresDeps 校验在线评测缺少依赖时立即报错，不触碰数据库。
func TestEvaluateOnlineRequiresDeps(t *testing.T) {
	_, err := EvaluateOnline(context.Background(), corpus.IndexDeps{}, corpus.Dataset{}, OnlineOptions{}, nil, nil)
	if err == nil {
		t.Fatal("EvaluateOnline() error = nil, want an error")
	}
}

// TestCleanupTenantRequiresArgs 校验清理入口的参数校验。
func TestCleanupTenantRequiresArgs(t *testing.T) {
	if err := corpus.CleanupTenant(context.Background(), nil, "bench-x"); err == nil {
		t.Fatal("corpus.CleanupTenant(nil db) error = nil, want an error")
	}
}
