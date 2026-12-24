// 本文件覆盖在线黄金基线的纯逻辑：指纹构造、精度收敛（性能段清空）、读写往返、容差比较与
// 答案级门禁。全部用例不依赖数据库与模型。
package rag

import (
	"path/filepath"
	"testing"

	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// testReport 构造一份固定的黄金评测报告，供基线与比较用例复用。
func testReport() Report {
	return Report{
		Dataset:      corpus.DatasetInfo{Name: "longdoc", Scale: "small", UsedDocs: 12, UsedQueries: 24},
		Tenant:       "bench-longdoc",
		ChunkMode:    "structural",
		TopK:         5,
		MaxTopK:      10,
		AdaptiveTopK: true,
		Metrics: Metrics{
			Quality: Quality{
				RecallAtK: 0.8, PrecisionAtK: 0.16, MRRAtK: 0.75, NDCGAtK: 0.78, MAPAtK: 0.7,
				HitRateAtK: 0.9, ZeroRelevanceRate: 0.1, DistinctDocsAtK: 4, ContextPrecision: 0.6,
				NoiseRatio: 0.4, EvidencePresenceRate: 0.9, TruncationRate: 0.1,
				LowConfidenceRate: 0.05, EmptyResultRate: 0.05, AnswerAccuracy: 0.8,
			},
			Cost: Cost{
				EmbedTokensPerQuery: 8, ContentTokensPerQuery: 1600, PayloadTokensPerQuery: 1747,
				PayloadBytesPerQuery: 5400, GoldDocTokensPerQuery: 960, ModelTokensPerQuery: 1632,
				AnswerPromptTokensPerQuery: 1466, AnswerCompletionTokensPerQuery: 147,
				ContentTokensP50: 1604, ContentTokensP95: 1627, ContentTokensMax: 1700, PayloadTokensP95: 1774,
			},
			Performance: Performance{RetrieveMs: LatencyStats{MeanMs: 12.5, P50Ms: 11, P95Ms: 20, MaxMs: 30}},
			Health:      Health{Queries: 24, Errors: 0, RerankSkippedRate: 1},
		},
	}
}

// TestNewBaseline 校验基线构造：指纹完整、性能段清空、比率保留四位小数。
func TestNewBaseline(t *testing.T) {
	report := testReport()
	report.Metrics.Quality.RecallAtK = 0.123456
	baseline := NewBaseline(report.Dataset, report)
	if baseline.Key.Dataset != "longdoc" || baseline.Key.Scale != "small" ||
		baseline.Key.UsedDocs != 12 || baseline.Key.UsedQueries != 24 ||
		baseline.Key.TopK != 5 || baseline.Key.ChunkMode != "structural" ||
		baseline.Key.Rerank || baseline.Key.Answer ||
		baseline.Key.MaxTopK != 10 || !baseline.Key.AdaptiveTopK {
		t.Errorf("key = %+v, want the report profile", baseline.Key)
	}
	if baseline.Metrics.Quality.RecallAtK != 0.1235 {
		t.Errorf("recall = %v, want 0.1235 (rounded to four decimals)", baseline.Metrics.Quality.RecallAtK)
	}
	if baseline.Metrics.Performance != (Performance{}) {
		t.Errorf("perf = %+v, want it dropped (environment noise)", baseline.Metrics.Performance)
	}
	if baseline.Metrics.Cost.ContentTokensPerQuery != 1600 {
		t.Errorf("content tokens = %v, want 1600 kept in the baseline", baseline.Metrics.Cost.ContentTokensPerQuery)
	}
}

// TestBaselineRoundTrip 校验基线读写往返与「未退化时不产生差异」。
func TestBaselineRoundTrip(t *testing.T) {
	report := testReport()
	baseline := NewBaseline(report.Dataset, report)
	path := filepath.Join(t.TempDir(), "golden.json")
	if err := SaveBaseline(path, baseline); err != nil {
		t.Fatalf("SaveBaseline error = %v", err)
	}
	loaded, err := LoadBaseline(path)
	if err != nil {
		t.Fatalf("LoadBaseline error = %v", err)
	}
	diffs, comparable := CompareBaseline(loaded, report.Dataset, report)
	if !comparable {
		t.Fatal("comparable = false, want true for the same profile")
	}
	if len(diffs) != 0 {
		t.Errorf("diffs = %+v, want none for an unchanged report", diffs)
	}
}

// TestCompareBaselineIncomparable 校验指纹不一致时判定不可比。
func TestCompareBaselineIncomparable(t *testing.T) {
	report := testReport()
	baseline := NewBaseline(report.Dataset, report)

	mutated := report
	mutated.ChunkMode = "recursive"
	if _, comparable := CompareBaseline(baseline, mutated.Dataset, mutated); comparable {
		t.Error("comparable = true, want false when the chunk mode changes")
	}

	mutated = report
	mutated.Dataset.Name = "scifact"
	if _, comparable := CompareBaseline(baseline, mutated.Dataset, mutated); comparable {
		t.Error("comparable = true, want false when the dataset changes")
	}

	mutated = report
	mutated.Answer = true
	if _, comparable := CompareBaseline(baseline, mutated.Dataset, mutated); comparable {
		t.Error("comparable = true, want false when the answer flag changes")
	}
}

// TestCompareBaselineRegressions 校验质量下限、成本上限、噪声上限与检索失败的差异识别。
func TestCompareBaselineRegressions(t *testing.T) {
	report := testReport()
	baseline := NewBaseline(report.Dataset, report)

	// 质量回退：Recall 下降超过按查询数放宽的检索容差
	mutated := testReport()
	mutated.Metrics.Quality.RecallAtK = baseline.Metrics.Quality.RecallAtK -
		corpus.RetrievalToleranceFor(baseline.Key.UsedQueries) - 0.01
	diffs, comparable := CompareBaseline(baseline, mutated.Dataset, mutated)
	if !comparable || len(diffs) != 1 || diffs[0].Kind != DiffRecall {
		t.Fatalf("diffs = %+v / comparable = %v, want exactly one recall regression", diffs, comparable)
	}

	// 成本回退：噪声占比上升超过 CostTolerance
	mutated = testReport()
	mutated.Metrics.Quality.NoiseRatio = baseline.Metrics.Quality.NoiseRatio * (1 + CostTolerance + 0.01)
	diffs, _ = CompareBaseline(baseline, mutated.Dataset, mutated)
	if len(diffs) != 1 || diffs[0].Kind != DiffNoiseRatio {
		t.Fatalf("diffs = %+v, want exactly one noise ratio regression", diffs)
	}

	// 成本回退：注入正文 token 超过相对容差
	mutated = testReport()
	mutated.Metrics.Cost.ContentTokensPerQuery = baseline.Metrics.Cost.ContentTokensPerQuery * 1.5
	diffs, _ = CompareBaseline(baseline, mutated.Dataset, mutated)
	if len(diffs) != 1 || diffs[0].Kind != DiffContentTokens {
		t.Fatalf("diffs = %+v, want exactly one content token regression", diffs)
	}

	// 检索失败是硬门槛
	mutated = testReport()
	mutated.Metrics.Health.Errors = 1
	diffs, _ = CompareBaseline(baseline, mutated.Dataset, mutated)
	if len(diffs) != 1 || diffs[0].Kind != DiffErrors {
		t.Fatalf("diffs = %+v, want exactly one errors diff", diffs)
	}
}

// TestCompareBaselineAnswerAccuracy 校验答案级评测的门禁：准确率低于「基线 − AnswerTolerance」
// 判定退化，容差内不报警。
func TestCompareBaselineAnswerAccuracy(t *testing.T) {
	report := testReport()
	report.Answer = true
	baseline := NewBaseline(report.Dataset, report)
	if !baseline.Key.Answer {
		t.Fatal("baseline key answer = false, want true")
	}

	within := testReport()
	within.Answer = true
	within.Metrics.Quality.AnswerAccuracy = 0.8 - AnswerTolerance + 0.01
	diffs, comparable := CompareBaseline(baseline, within.Dataset, within)
	if !comparable || len(diffs) != 0 {
		t.Fatalf("diffs = %+v / comparable = %v, want none within AnswerTolerance", diffs, comparable)
	}

	regressed := testReport()
	regressed.Answer = true
	regressed.Metrics.Quality.AnswerAccuracy = 0.8 - AnswerTolerance - 0.01
	diffs, comparable = CompareBaseline(baseline, regressed.Dataset, regressed)
	if !comparable || len(diffs) != 1 || diffs[0].Kind != DiffAnswerAccuracy {
		t.Fatalf("diffs = %+v / comparable = %v, want exactly one answer accuracy regression", diffs, comparable)
	}
}

// TestBaselinePath 校验默认路径按数据集分目录、规模进文件名，并把不安全字符收敛为下划线。
func TestBaselinePath(t *testing.T) {
	path := BaselinePath("scifact", "medium")
	want := filepath.Join(DefaultBaselineDir, "scifact", "golden-medium.json")
	if path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	unsafe := BaselinePath("../etc", "small")
	if filepath.Base(filepath.Dir(unsafe)) == ".." || filepath.Dir(unsafe) == DefaultBaselineDir {
		t.Errorf("unsafe path = %q, want the dataset segment sanitized", unsafe)
	}
}
