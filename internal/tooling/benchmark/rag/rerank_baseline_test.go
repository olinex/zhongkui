// 本文件覆盖重排基线的纯逻辑：路径隔离（数据集 / 规模 / 臂）、指纹构造、读写往返、容差比较与
// 「开启精细重排的臂不参与门禁」的判定。全部用例不依赖数据库与模型。
package rag

import (
	"path/filepath"
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// testRerankReport 构造一份固定的重排基准报告与单一臂结果，供基线用例复用。
func testRerankReport(fineRerank bool) (RerankReport, RerankArmReport) {
	arm := RerankArmReport{
		FineRerank: fineRerank,
		Metrics: Metrics{
			Quality: Quality{
				RecallAtK: 0.8, PrecisionAtK: 0.16, MRRAtK: 0.75, NDCGAtK: 0.78, MAPAtK: 0.7,
				HitRateAtK: 0.9, ZeroRelevanceRate: 0.1, DistinctDocsAtK: 4, ContextPrecision: 0.6,
				NoiseRatio: 0.4, EvidencePresenceRate: 0.9, TruncationRate: 0.1,
				LowConfidenceRate: 0.05, EmptyResultRate: 0.05,
			},
			Cost: Cost{
				EmbedTokensPerQuery: 8, ContentTokensPerQuery: 1600, PayloadTokensPerQuery: 1747,
				PayloadBytesPerQuery: 5400, GoldDocTokensPerQuery: 960, ModelTokensPerQuery: 1632,
				RerankCallsPerQuery: 1, RerankPromptTokensPerQuery: 900, RerankCompletionTokensPerQuery: 12,
				ContentTokensP50: 1604, ContentTokensP95: 1627, ContentTokensMax: 1700, PayloadTokensP95: 1774,
			},
			Performance: Performance{RetrieveMs: LatencyStats{MeanMs: 12.5, P50Ms: 11, P95Ms: 20, MaxMs: 30}},
			Health:      Health{Queries: 24, Errors: 0},
		},
	}
	report := RerankReport{
		Dataset:      corpus.DatasetInfo{Name: "scifact", Scale: "small", UsedDocs: 100, UsedQueries: 50},
		Tenant:       "bench-scifact",
		ChunkMode:    "structural",
		TopK:         5,
		MaxTopK:      10,
		AdaptiveTopK: true,
		Rankings:     []RerankArmReport{arm},
	}
	return report, arm
}

// TestRerankBaselinePath 校验基线路径按数据集、规模与臂隔离。
func TestRerankBaselinePath(t *testing.T) {
	path := RerankBaselinePath("scifact", "small", true)
	want := filepath.Join(DefaultBaselineDir, "scifact", "rerank-small-on.json")
	if path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	if !strings.HasSuffix(RerankBaselinePath("a/b", "c d", false), "rerank-c_d-off.json") {
		t.Errorf("path = %q, want unsafe segments neutralized", RerankBaselinePath("a/b", "c d", false))
	}
}

// TestRerankArmGateable 校验门禁范围：开启精细重排的臂不参与基线比较。
func TestRerankArmGateable(t *testing.T) {
	if !RerankArmGateable(false) {
		t.Error("RerankArmGateable(false) = false, want true")
	}
	if RerankArmGateable(true) {
		t.Error("RerankArmGateable(true) = true, want false")
	}
}

// TestNewRerankBaseline 校验基线构造：指纹含精细重排开关、性能段清空、比率保留四位小数。
func TestNewRerankBaseline(t *testing.T) {
	report, arm := testRerankReport(true)
	arm.Metrics.Quality.RecallAtK = 0.123456
	baseline := NewRerankBaseline(report.Dataset, report, arm)
	want := RerankBaselineKey{
		Dataset: "scifact", Scale: "small", UsedDocs: 100, UsedQueries: 50,
		TopK: 5, ChunkMode: "structural", FineRerank: true, Answer: false,
		MaxTopK: 10, AdaptiveTopK: true,
	}
	if baseline.Key != want {
		t.Errorf("key = %+v, want %+v", baseline.Key, want)
	}
	if baseline.Metrics.Quality.RecallAtK != 0.1235 {
		t.Errorf("recall = %v, want 0.1235 (rounded to four decimals)", baseline.Metrics.Quality.RecallAtK)
	}
	if baseline.Metrics.Performance != (Performance{}) {
		t.Errorf("perf = %+v, want it dropped (environment noise)", baseline.Metrics.Performance)
	}
	if baseline.Tenant != report.Tenant {
		t.Errorf("tenant = %q, want %q", baseline.Tenant, report.Tenant)
	}
}

// TestRerankBaselineRoundTrip 校验读写往返与「未退化时不产生差异」。
func TestRerankBaselineRoundTrip(t *testing.T) {
	report, arm := testRerankReport(false)
	baseline := NewRerankBaseline(report.Dataset, report, arm)
	path := filepath.Join(t.TempDir(), "rerank-off.json")
	if err := SaveRerankBaseline(path, baseline); err != nil {
		t.Fatalf("SaveRerankBaseline error = %v", err)
	}
	loaded, err := LoadRerankBaseline(path)
	if err != nil {
		t.Fatalf("LoadRerankBaseline error = %v", err)
	}
	diffs, comparable := CompareRerankBaseline(loaded, report.Dataset, report, arm)
	if !comparable {
		t.Fatal("comparable = false, want true for the same profile")
	}
	if len(diffs) != 0 {
		t.Errorf("diffs = %+v, want none for an unchanged arm", diffs)
	}
}

// TestCompareRerankBaselineRegressions 校验指纹不一致不可比、指标越界与检索失败被判定为退化。
func TestCompareRerankBaselineRegressions(t *testing.T) {
	report, arm := testRerankReport(false)
	baseline := NewRerankBaseline(report.Dataset, report, arm)

	t.Run("臂开关不一致不可比", func(t *testing.T) {
		other := arm
		other.FineRerank = true
		if _, comparable := CompareRerankBaseline(baseline, report.Dataset, report, other); comparable {
			t.Error("comparable = true, want false when the arm differs")
		}
	})

	t.Run("质量低于下限判定退化", func(t *testing.T) {
		worse := arm
		worse.Metrics.Quality.RecallAtK = 0.1
		diffs, comparable := CompareRerankBaseline(baseline, report.Dataset, report, worse)
		if !comparable {
			t.Fatal("comparable = false, want true for the same profile")
		}
		if len(diffs) == 0 {
			t.Error("diffs = nil, want a regression diff for the dropped recall")
		}
	})

	t.Run("成本高于上限判定退化", func(t *testing.T) {
		costlier := arm
		costlier.Metrics.Cost.ContentTokensPerQuery = 4000
		diffs, comparable := CompareRerankBaseline(baseline, report.Dataset, report, costlier)
		if !comparable {
			t.Fatal("comparable = false, want true for the same profile")
		}
		if len(diffs) == 0 {
			t.Error("diffs = nil, want a regression diff for the inflated content tokens")
		}
	})

	t.Run("检索失败是硬门槛", func(t *testing.T) {
		failed := arm
		failed.Metrics.Health.Errors = 1
		diffs, comparable := CompareRerankBaseline(baseline, report.Dataset, report, failed)
		if !comparable {
			t.Fatal("comparable = false, want true for the same profile")
		}
		if len(diffs) == 0 {
			t.Error("diffs = nil, want a regression diff for the failed query")
		}
	})
}
