// 本文件覆盖在线黄金标准评测的纯计算部分：分位与耗时摘要、逐查询样本聚合、corpus ID 映射与
// 相关文档增益。全部用例不依赖数据库与模型。
package rag

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// TestLatencyStatsOf 校验耗时摘要的均值、最近秩 P50 / P95 与最大值。
func TestLatencyStatsOf(t *testing.T) {
	stats := latencyStatsOf([]float64{1, 2, 3, 4, 100})
	if stats.MeanMs != 22 {
		t.Errorf("mean = %v, want 22", stats.MeanMs)
	}
	if stats.P50Ms != 3 {
		t.Errorf("p50 = %v, want 3", stats.P50Ms)
	}
	if stats.P95Ms != 100 {
		t.Errorf("p95 = %v, want 100", stats.P95Ms)
	}
	if stats.MaxMs != 100 {
		t.Errorf("max = %v, want 100", stats.MaxMs)
	}
	if empty := latencyStatsOf(nil); empty != (LatencyStats{}) {
		t.Errorf("empty stats = %+v, want zero value", empty)
	}
}

// TestPercentileOf 校验最近秩分位在边界上的取值。
func TestPercentileOf(t *testing.T) {
	sorted := []float64{10, 20, 30, 40}
	cases := map[float64]float64{0: 10, 0.24: 10, 0.25: 10, 0.5: 20, 0.51: 30, 0.95: 40, 1: 40}
	for ratio, want := range cases {
		if got := percentileOf(sorted, ratio); got != want {
			t.Errorf("percentileOf(%v) = %v, want %v", ratio, got, want)
		}
	}
}

// goldenSampleOf 构造一个成功的逐查询样本，便于聚合用例复用。
func goldenSampleOf(content, payload int, items, omitted, gold int) sample {
	return sample{
		queryID:          "q",
		items:            items,
		contentTokens:    content,
		payloadTokens:    payload,
		payloadBytes:     payload * 2,
		goldTokens:       gold,
		omittedItems:     omitted,
		embedTokens:      7,
		ranked:           []string{"d1", "d2"},
		hit:              true,
		recall:           0.5,
		precision:        0.4,
		mrr:              1,
		ndcg:             0.9,
		averagePrecision: 0.5,
		trace:            knowledgeTraceOf(),
	}
}

// knowledgeTraceOf 返回一份带阶段耗时的观测快照。
func knowledgeTraceOf() knowledge.RetrieveTrace {
	return knowledge.RetrieveTrace{
		TotalMs: 10, EmbedMs: 2, VectorMs: 3, KeywordMs: 1, FuseMs: 0.5,
		RerankMs: 0, RerankCalls: 0, RerankSkipped: true,
	}
}

// TestSummarizeMetrics 校验聚合：质量均值为样本均值，噪声为 1 - 上下文精确率，成本与分位取自
// 逐查询样本，失败查询不计入指标但计入失败数。
func TestSummarizeMetrics(t *testing.T) {
	samples := []sample{
		goldenSampleOf(100, 200, 4, 2, 40),
		goldenSampleOf(300, 400, 2, 0, 100),
	}
	samples[0].conflicts = 1
	failed := goldenSampleOf(0, 0, 0, 0, 0)
	failed.err = "boom"
	samples = append(samples, failed)

	metrics := summarizeMetrics(samples)
	if metrics.Health.Queries != 3 {
		t.Fatalf("queries = %d, want 3", metrics.Health.Queries)
	}
	if metrics.Health.Errors != 1 {
		t.Errorf("errors = %d, want 1", metrics.Health.Errors)
	}
	if metrics.Quality.RecallAtK != 0.5 {
		t.Errorf("recall = %v, want 0.5 (mean over successful samples)", metrics.Quality.RecallAtK)
	}
	if metrics.Quality.HitRateAtK != 1 {
		t.Errorf("hit rate = %v, want 1", metrics.Quality.HitRateAtK)
	}
	if metrics.Quality.ConflictRate != 0.5 {
		t.Errorf("conflict rate = %v, want 0.5 (one of two successful samples)", metrics.Quality.ConflictRate)
	}
	// 上下文精确率 = gold / content：两样本分别为 40/100=0.4 与 100/300≈0.3333，噪声为其补数
	wantPrecision := corpus.RoundRate((0.4 + 100.0/300.0) / 2)
	if metrics.Quality.ContextPrecision != wantPrecision {
		t.Errorf("context precision = %v, want %v", metrics.Quality.ContextPrecision, wantPrecision)
	}
	if metrics.Quality.NoiseRatio != corpus.RoundRate(1-wantPrecision) {
		t.Errorf("noise = %v, want 1 - context precision = %v",
			metrics.Quality.NoiseRatio, corpus.RoundRate(1-wantPrecision))
	}
	if metrics.Quality.EvidencePresenceRate != 1 {
		t.Errorf("evidence presence = %v, want 1 (every successful sample carries gold tokens)",
			metrics.Quality.EvidencePresenceRate)
	}
	if metrics.Cost.ContentTokensPerQuery != 200 {
		t.Errorf("content tokens = %v, want 200", metrics.Cost.ContentTokensPerQuery)
	}
	if metrics.Cost.EmbedTokensPerQuery != 7 {
		t.Errorf("embed tokens = %v, want 7", metrics.Cost.EmbedTokensPerQuery)
	}
	if metrics.Cost.ContentTokensMax != 300 || metrics.Cost.ContentTokensP50 != 100 {
		t.Errorf("content p50/max = %v/%v, want 100/300", metrics.Cost.ContentTokensP50, metrics.Cost.ContentTokensMax)
	}
	if metrics.Performance.RetrieveMs.MeanMs != 10 {
		t.Errorf("retrieve mean = %v, want 10", metrics.Performance.RetrieveMs.MeanMs)
	}
	if metrics.Health.RerankSkippedRate != 1 {
		t.Errorf("rerank skipped rate = %v, want 1", metrics.Health.RerankSkippedRate)
	}
}

// TestSummarizeNoiseFlag 校验低置信度标记的两个派生指标：零相关查询被标记的比例（召回）与有命中
// 查询被标记的比例（误标）。
func TestSummarizeNoiseFlag(t *testing.T) {
	noise := goldenSampleOf(100, 200, 2, 0, 0)
	noise.hit = false
	noise.recall, noise.precision, noise.mrr, noise.ndcg, noise.averagePrecision = 0, 0, 0, 0, 0
	noise.lowConfidence = true

	flaggedHit := goldenSampleOf(100, 200, 2, 0, 40)
	flaggedHit.lowConfidence = true

	cleanHit := goldenSampleOf(100, 200, 2, 0, 40)

	metrics := summarizeMetrics([]sample{noise, flaggedHit, cleanHit})
	if metrics.Quality.ZeroRelevanceRate != corpus.RoundRate(1.0/3.0) {
		t.Errorf("zero relevance = %v, want 1/3", metrics.Quality.ZeroRelevanceRate)
	}
	if metrics.Quality.LowConfidenceRate != corpus.RoundRate(2.0/3.0) {
		t.Errorf("low confidence = %v, want 2/3", metrics.Quality.LowConfidenceRate)
	}
	// 零相关查询只有一个且被标记，召回为 1；两个有命中的查询里有一个被误标，误标率为 0.5
	if metrics.Quality.NoiseFlagRate != 1 {
		t.Errorf("noise flag = %v, want 1 (the only zero-relevance query is flagged)", metrics.Quality.NoiseFlagRate)
	}
	if metrics.Quality.NoiseFlagFalseAlarmRate != 0.5 {
		t.Errorf("noise false alarm = %v, want 0.5", metrics.Quality.NoiseFlagFalseAlarmRate)
	}

	// 没有零相关查询时召回率无定义，按 0 处理而不是虚高
	if clean := summarizeMetrics([]sample{cleanHit}); clean.Quality.NoiseFlagRate != 0 {
		t.Errorf("noise flag = %v, want 0 without zero-relevance queries", clean.Quality.NoiseFlagRate)
	}
}

// TestQueryRecords 校验逐查询明细透传低置信度定标用的观测量：零相关标记与两路最高分，且检索
// 失败的查询不算零相关。
func TestQueryRecords(t *testing.T) {
	hit := goldenSampleOf(100, 200, 2, 0, 40)
	hit.queryID = "q-hit"
	hit.trace.VectorTopScore = 0.62
	hit.trace.KeywordTopScore = 0.031

	noise := goldenSampleOf(0, 0, 0, 0, 0)
	noise.queryID = "q-noise"
	noise.hit = false
	noise.trace.VectorTopScore = 0.42

	failed := goldenSampleOf(0, 0, 0, 0, 0)
	failed.queryID = "q-failed"
	failed.hit = false
	failed.err = "boom"

	records := queryRecords([]sample{hit, noise, failed})
	if len(records) != 3 {
		t.Fatalf("records = %d, want 3", len(records))
	}
	if records[0].ZeroRelevance || records[0].VectorTopScore != 0.62 || records[0].KeywordTopScore != 0.031 {
		t.Errorf("hit record = %+v, want zeroRelevance=false with the per-path top scores", records[0])
	}
	if !records[1].ZeroRelevance || records[1].VectorTopScore != 0.42 {
		t.Errorf("noise record = %+v, want zeroRelevance=true with the vector top score", records[1])
	}
	if records[2].ZeroRelevance {
		t.Errorf("failed record = %+v, want zeroRelevance=false for a failed query", records[2])
	}
}

// TestRankCorpusIDsFromHits 校验命中到 corpus ID 的映射：未知文档跳过、同文档去重、按 topK 截断。
func TestRankCorpusIDsFromHits(t *testing.T) {
	hits := []tools.KnowledgeHit{
		{DocumentID: "11"}, {DocumentID: "11"}, {DocumentID: "12"}, {DocumentID: "99"}, {DocumentID: "13"},
	}
	mapping := map[string]string{"11": "a", "12": "b", "13": "c"}
	ranked := rankCorpusIDsFromHits(hits, mapping, 2)
	if len(ranked) != 2 || ranked[0] != "a" || ranked[1] != "b" {
		t.Errorf("ranked = %v, want [a b] (dedupe, skip unknown, truncate to K)", ranked)
	}
}

// TestGoldenRelevanceOf 校验相关文档与增益：无 qrels 得分时按 1，非正数得分同样按 1。
func TestGoldenRelevanceOf(t *testing.T) {
	ds := corpus.Dataset{
		Queries: []corpus.Query{{ID: "q1", DocIDs: []string{"a", "b", "c"}}},
		Qrels:   map[string]map[string]int{"q1": {"a": 3, "b": 0, "c": -1}},
	}
	relevant, gains := relevanceOf(ds, ds.Queries[0])
	if len(relevant) != 3 {
		t.Fatalf("relevant = %v, want all three docs", relevant)
	}
	if gains["a"] != 3 || gains["b"] != 1 || gains["c"] != 1 {
		t.Errorf("gains = %v, want a=3, b=1, c=1", gains)
	}
}
