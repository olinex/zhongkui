// 本文件覆盖在线黄金基线的纯逻辑：口径快照指纹、精度收敛（性能段清空、检索条数保留）、读写
// 往返、容差比较与低置信度判定门禁。全部用例不依赖数据库与模型。
package rag

import (
	"path/filepath"
	"testing"
	"time"

	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// testProfile 构造一份固定的口径快照，供基线与比较用例复用。
func testProfile(fineRerank, adaptiveTopK bool) Profile {
	return Profile{
		Retrieval: RetrievalProfile{
			Paths: "hybrid", Fusion: "rrf", Candidates: 30, MaxTopK: 10,
			AdaptiveTopK: adaptiveTopK, AdaptiveScoreRatio: 0.8, AdaptiveMinClusterGap: 0.5,
			MinRelevanceScore: 0, MinVectorSimilarity: 0.47,
			WeightVector: 0.6, WeightKeyword: 0.4, FineRerank: fineRerank,
		},
		Chunking:  ChunkingProfile{Mode: "structural", SizeTokens: 512, OverlapTokens: 64, MinSizeTokens: 256},
		Embedding: corpus.EmbeddingIdentity{Name: "bge-m3", Model: "bge-m3", Dimensions: 1024},
	}
}

// testReport 构造一份固定的黄金评测报告，供基线与比较用例复用。
func testReport() Report {
	return Report{
		Dataset: corpus.DatasetInfo{Name: "longdoc", Scale: "small", UsedDocs: 12, UsedQueries: 24},
		Tenant:  "bench-longdoc",
		Profile: testProfile(false, true),
		TopK:    5,
		Metrics: Metrics{
			Quality: Quality{
				Recall: 0.8, Precision: 0.16, MRR: 0.75, NDCG: 0.78, MAP: 0.7,
				HitRate: 0.9, ZeroRelevanceRate: 0.1, DistinctDocs: 4, ContextPrecision: 0.6,
				NoiseRatio: 0.4, EvidencePresenceRate: 0.9, BudgetOmitRate: 0.1,
				LowConfidenceRate: 0.05, NoiseFlagRate: 0.5, NoiseFlagFalseAlarmRate: 0.05,
				EmptyResultRate: 0.05, AnswerAccuracy: 0.8,
			},
			Cost: Cost{
				EmbedTokensPerQuery: 8, ContentTokensPerQuery: 1600, PayloadTokensPerQuery: 1747,
				PayloadBytesPerQuery: 5400, GoldDocTokensPerQuery: 960, ModelTokensPerQuery: 1632,
				AnswerPromptTokensPerQuery: 1466, AnswerCompletionTokensPerQuery: 147,
				ContentTokensP50: 1604, ContentTokensP95: 1627, ContentTokensMax: 1700, PayloadTokensP95: 1774,
			},
			Performance:   Performance{RetrieveMs: LatencyStats{MeanMs: 12.5, P50Ms: 11, P95Ms: 20, MaxMs: 30}},
			Health:        Health{Queries: 24, Errors: 0, RerankSkippedRate: 1},
			RetrievalTopK: TopKStats{Mean: 4.5, P50: 4, P95: 8, Max: 10},
		},
	}
}

// TestNewBaseline 校验基线构造：指纹含口径快照、性能段清空、检索条数保留、比率保留四位小数，
// 且写入生成审计信息。
func TestNewBaseline(t *testing.T) {
	report := testReport()
	report.Metrics.Quality.Recall = 0.123456
	baseline := NewBaseline(report.Dataset, report.Tenant, TargetOfReport(report))
	if baseline.Key.Dataset != "longdoc" || baseline.Key.Scale != "small" ||
		baseline.Key.UsedDocs != 12 || baseline.Key.UsedQueries != 24 ||
		baseline.Key.TopK != 5 || baseline.Key.Answer ||
		baseline.Key.Profile != report.Profile {
		t.Errorf("key = %+v, want the report profile", baseline.Key)
	}
	if baseline.Metrics.Quality.Recall != 0.1235 {
		t.Errorf("recall = %v, want 0.1235 (rounded to four decimals)", baseline.Metrics.Quality.Recall)
	}
	if baseline.Metrics.Performance != (Performance{}) {
		t.Errorf("perf = %+v, want it dropped (environment noise)", baseline.Metrics.Performance)
	}
	if baseline.Metrics.Cost.ContentTokensPerQuery != 1600 {
		t.Errorf("content tokens = %v, want 1600 kept in the baseline", baseline.Metrics.Cost.ContentTokensPerQuery)
	}
	// 检索条数分布是 CAR 收敛情况的唯一历史观测量，落盘保留但不参与门禁
	if baseline.Metrics.RetrievalTopK.Mean != 4.5 || baseline.Metrics.RetrievalTopK.Max != 10 {
		t.Errorf("retrieval topK = %+v, want the distribution kept in the baseline", baseline.Metrics.RetrievalTopK)
	}
}

// TestBaselineRoundTrip 校验基线读写往返与「未退化时不产生差异」。
func TestBaselineRoundTrip(t *testing.T) {
	report := testReport()
	baseline := NewBaseline(report.Dataset, report.Tenant, TargetOfReport(report))
	path := filepath.Join(t.TempDir(), "golden.json")
	if err := SaveBaseline(path, baseline); err != nil {
		t.Fatalf("SaveBaseline error = %v", err)
	}
	loaded, err := LoadBaseline(path)
	if err != nil {
		t.Fatalf("LoadBaseline error = %v", err)
	}
	diffs, comparable := CompareBaseline(loaded, report.Dataset, TargetOfReport(report))
	if !comparable {
		t.Fatal("comparable = false, want true for the same profile")
	}
	if len(diffs) != 0 {
		t.Errorf("diffs = %+v, want none for an unchanged report", diffs)
	}
}

// TestBaselineAuditFields 校验生成审计信息：写入时记录生成时间与构建标识，且两者都不参与可比性
// ——仅审计字段不同的两份基线仍可比、且不产生差异。
func TestBaselineAuditFields(t *testing.T) {
	report := testReport()
	baseline := NewBaseline(report.Dataset, report.Tenant, TargetOfReport(report))
	if baseline.Build == "" {
		t.Error("build = empty, want a value or the unknown placeholder")
	}
	if _, err := time.Parse(time.RFC3339, baseline.GeneratedAt); err != nil {
		t.Errorf("generatedAt = %q, want an RFC3339 timestamp: %v", baseline.GeneratedAt, err)
	}

	baseline.GeneratedAt = "2026-01-01T00:00:00Z"
	baseline.Build = "000000000000"
	diffs, comparable := CompareBaseline(baseline, report.Dataset, TargetOfReport(report))
	if !comparable {
		t.Fatal("comparable = false, want true: audit fields must not enter the fingerprint")
	}
	if len(diffs) != 0 {
		t.Errorf("diffs = %+v, want none: audit fields must not affect the comparison", diffs)
	}
}

// TestCompareBaselineIncomparable 校验指纹不一致时判定不可比：数据集、评估口径、检索配置、
// 切片预算与 embedding 模型任一项变化都不可互比。
func TestCompareBaselineIncomparable(t *testing.T) {
	report := testReport()
	baseline := NewBaseline(report.Dataset, report.Tenant, TargetOfReport(report))

	mutations := map[string]func(*Report){
		"切片模式":    func(r *Report) { r.Profile.Chunking.Mode = "recursive" },
		"切片预算":    func(r *Report) { r.Profile.Chunking.SizeTokens = 800 },
		"条数上限":    func(r *Report) { r.Profile.Retrieval.MaxTopK = 5 },
		"数据集":     func(r *Report) { r.Dataset.Name = "scifact" },
		"答案级开关":   func(r *Report) { r.Answer = true },
		"融合策略":    func(r *Report) { r.Profile.Retrieval.Fusion = "weighted" },
		"检索路":     func(r *Report) { r.Profile.Retrieval.Paths = "vector" },
		"候选条数":    func(r *Report) { r.Profile.Retrieval.Candidates = 60 },
		"相关度阈值":   func(r *Report) { r.Profile.Retrieval.MinRelevanceScore = 0.01 },
		"向量相似度下限": func(r *Report) { r.Profile.Retrieval.MinVectorSimilarity = 0.4 },
		"自适应开关":   func(r *Report) { r.Profile.Retrieval.AdaptiveTopK = false },
		"embedding 模型": func(r *Report) {
			r.Profile.Embedding = corpus.EmbeddingIdentity{Name: "other", Model: "other", Dimensions: 1024}
		},
		"embedding 维度": func(r *Report) {
			r.Profile.Embedding.Dimensions = 768
		},
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			mutated := testReport()
			mutate(&mutated)
			if _, comparable := CompareBaseline(baseline, mutated.Dataset, TargetOfReport(mutated)); comparable {
				t.Errorf("comparable = true, want false when %s changes", name)
			}
		})
	}
}

// TestCompareBaselineRegressions 校验质量下限、成本上限、噪声上限、低置信度标记与检索失败的差异
// 识别。
func TestCompareBaselineRegressions(t *testing.T) {
	report := testReport()
	baseline := NewBaseline(report.Dataset, report.Tenant, TargetOfReport(report))

	// 质量回退：Recall 下降超过按查询数放宽的检索容差
	mutated := testReport()
	mutated.Metrics.Quality.Recall = baseline.Metrics.Quality.Recall -
		corpus.RetrievalToleranceFor(baseline.Key.UsedQueries) - 0.01
	diffs, comparable := CompareBaseline(baseline, mutated.Dataset, TargetOfReport(mutated))
	if !comparable || len(diffs) != 1 || diffs[0].Kind != DiffRecall {
		t.Fatalf("diffs = %+v / comparable = %v, want exactly one recall regression", diffs, comparable)
	}

	// 成本回退：噪声占比上升超过 CostTolerance
	mutated = testReport()
	mutated.Metrics.Quality.NoiseRatio = baseline.Metrics.Quality.NoiseRatio * (1 + CostTolerance + 0.01)
	diffs, _ = CompareBaseline(baseline, mutated.Dataset, TargetOfReport(mutated))
	if len(diffs) != 1 || diffs[0].Kind != DiffNoiseRatio {
		t.Fatalf("diffs = %+v, want exactly one noise ratio regression", diffs)
	}

	// 成本回退：注入正文 token 超过相对容差
	mutated = testReport()
	mutated.Metrics.Cost.ContentTokensPerQuery = baseline.Metrics.Cost.ContentTokensPerQuery * 1.5
	diffs, _ = CompareBaseline(baseline, mutated.Dataset, TargetOfReport(mutated))
	if len(diffs) != 1 || diffs[0].Kind != DiffContentTokens {
		t.Fatalf("diffs = %+v, want exactly one content token regression", diffs)
	}

	// 低置信度标记：对零相关查询的召回只观测，不产生退化（判据未定标，下限会锁死调优）
	mutated = testReport()
	mutated.Metrics.Quality.NoiseFlagRate = 0
	diffs, _ = CompareBaseline(baseline, mutated.Dataset, TargetOfReport(mutated))
	if len(diffs) != 0 {
		t.Fatalf("diffs = %+v, want none: the flag recall is observation-only", diffs)
	}

	// 低置信度标记：把有效命中误标为噪声是新的噪声源
	mutated = testReport()
	mutated.Metrics.Quality.NoiseFlagFalseAlarmRate = baseline.Metrics.Quality.NoiseFlagFalseAlarmRate +
		corpus.RetrievalToleranceFor(baseline.Key.UsedQueries) + 0.01
	diffs, _ = CompareBaseline(baseline, mutated.Dataset, TargetOfReport(mutated))
	if len(diffs) != 1 || diffs[0].Kind != DiffNoiseFalseAlarm {
		t.Fatalf("diffs = %+v, want exactly one false alarm regression", diffs)
	}

	// 检索失败是硬门槛
	mutated = testReport()
	mutated.Metrics.Health.Errors = 1
	diffs, _ = CompareBaseline(baseline, mutated.Dataset, TargetOfReport(mutated))
	if len(diffs) != 1 || diffs[0].Kind != DiffErrors {
		t.Fatalf("diffs = %+v, want exactly one errors diff", diffs)
	}
}

// TestCompareBaselineAnswerAccuracy 校验答案级评测的门禁：准确率低于「基线 − AnswerTolerance」
// 判定退化，容差内不报警。
func TestCompareBaselineAnswerAccuracy(t *testing.T) {
	report := testReport()
	report.Answer = true
	baseline := NewBaseline(report.Dataset, report.Tenant, TargetOfReport(report))
	if !baseline.Key.Answer {
		t.Fatal("baseline key answer = false, want true")
	}

	within := testReport()
	within.Answer = true
	within.Metrics.Quality.AnswerAccuracy = 0.8 - AnswerTolerance + 0.01
	diffs, comparable := CompareBaseline(baseline, within.Dataset, TargetOfReport(within))
	if !comparable || len(diffs) != 0 {
		t.Fatalf("diffs = %+v / comparable = %v, want none within AnswerTolerance", diffs, comparable)
	}

	regressed := testReport()
	regressed.Answer = true
	regressed.Metrics.Quality.AnswerAccuracy = 0.8 - AnswerTolerance - 0.01
	diffs, comparable = CompareBaseline(baseline, regressed.Dataset, TargetOfReport(regressed))
	if !comparable || len(diffs) != 1 || diffs[0].Kind != DiffAnswerAccuracy {
		t.Fatalf("diffs = %+v / comparable = %v, want exactly one answer accuracy regression", diffs, comparable)
	}
}

// TestBaselinePaths 校验基线路径：端到端按数据集分目录、规模进文件名；臂基线再加维度与臂名，
// 不安全字符收敛为下划线。
func TestBaselinePaths(t *testing.T) {
	path := BaselinePath("scifact", "medium")
	want := filepath.Join(DefaultBaselineDir, "scifact", "golden-medium.json")
	if path != want {
		t.Errorf("path = %q, want %q", path, want)
	}
	unsafe := BaselinePath("../etc", "small")
	if filepath.Base(filepath.Dir(unsafe)) == ".." || filepath.Dir(unsafe) == DefaultBaselineDir {
		t.Errorf("unsafe path = %q, want the dataset segment sanitized", unsafe)
	}

	armPath := ArmBaselinePath("scifact", "medium", ArmDimensionAdaptive, Arm{AdaptiveTopK: true})
	wantArm := filepath.Join(DefaultBaselineDir, "scifact", "adaptive-medium-on.json")
	if armPath != wantArm {
		t.Errorf("arm path = %q, want %q", armPath, wantArm)
	}
	if got := ArmBaselinePath("a/b", "c d", ArmDimensionRerank, Arm{}); filepath.Base(got) != "rerank-c_d-off.json" {
		t.Errorf("arm path = %q, want unsafe segments neutralized", got)
	}
}

// TestCompareBaselineDiffAnnotations 校验差异项带本次生效的容差与方向：质量项允许下降按查询数
// 放宽的检索容差（越高越好），成本项允许上浮相对容差（越低越好），检索失败没有容差。
func TestCompareBaselineDiffAnnotations(t *testing.T) {
	report := testReport()
	baseline := NewBaseline(report.Dataset, report.Tenant, TargetOfReport(report))
	mutated := testReport()
	mutated.Metrics.Quality.Recall = baseline.Metrics.Quality.Recall - 0.1
	mutated.Metrics.Cost.ContentTokensPerQuery = baseline.Metrics.Cost.ContentTokensPerQuery * 2
	mutated.Metrics.Health.Errors = 1
	diffs, comparable := CompareBaseline(baseline, mutated.Dataset, TargetOfReport(mutated))
	if !comparable {
		t.Fatal("CompareBaseline(regressed) is not comparable, want comparable")
	}
	byKind := make(map[corpus.DiffKind]corpus.Diff, len(diffs))
	for _, diff := range diffs {
		byKind[diff.Kind] = diff
	}
	recall, ok := byKind[DiffRecall]
	if !ok {
		t.Fatalf("diffs = %+v, want a recall diff", diffs)
	}
	if want := corpus.RetrievalToleranceFor(baseline.Key.UsedQueries); recall.Tolerance != want {
		t.Errorf("recall tolerance = %v, want %v", recall.Tolerance, want)
	}
	if recall.Direction != corpus.DiffHigherIsBetter {
		t.Errorf("recall direction = %q, want higher-is-better", recall.Direction)
	}
	contentTokens, ok := byKind[DiffContentTokens]
	if !ok {
		t.Fatalf("diffs = %+v, want a content-token diff", diffs)
	}
	if contentTokens.Tolerance <= 0 || contentTokens.Direction != corpus.DiffLowerIsBetter {
		t.Errorf("content-token diff = %+v, want a positive tolerance and lower-is-better", contentTokens)
	}
	errorsDiff, ok := byKind[DiffErrors]
	if !ok {
		t.Fatalf("diffs = %+v, want an errors diff", diffs)
	}
	if errorsDiff.Tolerance != 0 || errorsDiff.Direction != corpus.DiffLowerIsBetter {
		t.Errorf("errors diff = %+v, want zero tolerance and lower-is-better", errorsDiff)
	}
}
