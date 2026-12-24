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

// TestTenantNameGeneration 校验基准租户名生成与校验：随机名合法、显式名按字符集与列宽校验。
func TestTenantNameGeneration(t *testing.T) {
	first, err := corpus.NewTenantName()
	if err != nil {
		t.Fatalf("corpus.NewTenantName() error = %v", err)
	}
	second, err := corpus.NewTenantName()
	if err != nil {
		t.Fatalf("corpus.NewTenantName() error = %v", err)
	}
	if first == second {
		t.Fatalf("corpus.NewTenantName() returned the same name twice: %q", first)
	}
	if err := corpus.ValidateTenantName(first); err != nil {
		t.Fatalf("corpus.ValidateTenantName(%q) error = %v", first, err)
	}

	valid := []string{"bench-abc", "a", "tenant-2024", strings.Repeat("a", corpus.TenantNameMax)}
	for _, name := range valid {
		if err := corpus.ValidateTenantName(name); err != nil {
			t.Errorf("corpus.ValidateTenantName(%q) error = %v, want nil", name, err)
		}
	}
	invalid := []string{"", "  ", "Bench-ABC", "bench_abc", strings.Repeat("a", corpus.TenantNameMax+1)}
	for _, name := range invalid {
		if err := corpus.ValidateTenantName(name); err == nil {
			t.Errorf("corpus.ValidateTenantName(%q) error = nil, want an error", name)
		}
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
