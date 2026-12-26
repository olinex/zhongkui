// 本文件覆盖五条基准命令的门禁结论映射：刷新、通过、退化、不可比、跳过、缺基线与仅观测各自
// 映射到明确的 GateStatus，退化时仍返回差异供报告落盘。用例只读写临时基线文件，不接触数据库。
package cmd

import (
	"path/filepath"
	"testing"

	"github.com/spf13/viper"

	capturebench "zhongkuisec.com/zhongkui/internal/tooling/benchmark/capture"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/chunking"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// sampleRagReport 构造一份口径完整、指标稳定的端到端报告。
func sampleRagReport() rag.Report {
	report := rag.Report{
		Dataset: corpus.DatasetInfo{Name: "scifact", Scale: "medium", UsedDocs: 10, UsedQueries: 20},
		Tenant:  "bench",
		TopK:    5,
	}
	report.Profile.Retrieval.Paths = "hybrid"
	report.Profile.Retrieval.Fusion = "rrf"
	report.Profile.Retrieval.Candidates = 30
	report.Profile.Retrieval.MaxTopK = 10
	report.Profile.Chunking.Mode = "structural"
	report.Profile.Chunking.SizeTokens = 512
	report.Profile.Embedding = corpus.EmbeddingIdentity{Name: "bge-m3", Model: "bge-m3", Dimensions: 1024}
	report.Quality.Recall = 0.8
	report.Quality.Precision = 0.2
	report.Cost.ContentTokensPerQuery = 100
	report.Health.Queries = 20
	return report
}

// TestApplyRagE2EBaselineStatuses 覆盖端到端门禁的六种结论。
func TestApplyRagE2EBaselineStatuses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "golden.json")
	info := corpus.DatasetInfo{Name: "scifact", Scale: "medium", UsedDocs: 10, UsedQueries: 20}
	report := sampleRagReport()

	refresh := viper.New()
	refresh.Set("baseline", true)
	refresh.Set("baseline-file", path)
	if gate, err := applyRagE2EBaseline(refresh, info, report); err != nil || gate.Status != corpus.GateRefreshed {
		t.Fatalf("refresh gate = %+v / err = %v, want refreshed", gate, err)
	}

	compare := viper.New()
	compare.Set("baseline-file", path)
	if gate, err := applyRagE2EBaseline(compare, info, report); err != nil || gate.Status != corpus.GatePassed {
		t.Fatalf("compare gate = %+v / err = %v, want passed", gate, err)
	}

	regressedReport := sampleRagReport()
	regressedReport.Quality.Recall = 0.1
	gate, err := applyRagE2EBaseline(compare, info, regressedReport)
	if err == nil || gate.Status != corpus.GateRegressed || len(gate.Diffs) == 0 {
		t.Fatalf("regressed gate = %+v / err = %v, want regressed with diffs", gate, err)
	}

	incomparableReport := sampleRagReport()
	incomparableReport.Profile.Chunking.Mode = "recursive"
	if gate, err := applyRagE2EBaseline(compare, info, incomparableReport); err != nil || gate.Status != corpus.GateIncomparable {
		t.Fatalf("incomparable gate = %+v / err = %v, want incomparable", gate, err)
	}

	skip := viper.New()
	skip.Set("no-baseline", true)
	skip.Set("baseline-file", path)
	if gate, err := applyRagE2EBaseline(skip, info, report); err != nil || gate.Status != corpus.GateSkipped {
		t.Fatalf("skip gate = %+v / err = %v, want skipped", gate, err)
	}

	missing := viper.New()
	missing.Set("baseline-file", filepath.Join(dir, "missing.json"))
	if gate, err := applyRagE2EBaseline(missing, info, report); err == nil || gate.Status != corpus.GateBaselineMissing {
		t.Fatalf("missing gate = %+v / err = %v, want baseline-missing", gate, err)
	}

	rerankReport := sampleRagReport()
	rerankReport.Profile.Retrieval.FineRerank = true
	if gate, err := applyRagE2EBaseline(compare, info, rerankReport); err != nil || gate.Status != corpus.GateObservationOnly {
		t.Fatalf("rerank gate = %+v / err = %v, want observation-only", gate, err)
	}
}

// sampleOfflineModes 构造一组确定性切片模式指标。
func sampleOfflineModes() []chunking.ModeSummary {
	return []chunking.ModeSummary{{
		Mode: "structural", Documents: 10, Chunks: 12, Queries: 20, TopK: 5,
		RecallAtK: 0.8, MRRAtK: 0.7, NDCGAtK: 0.7, PrecisionAtK: 0.2,
		StructureFidelity: 1, NoiseClearance: 1, TooShortRate: 0.1, TooLongRate: 0.1,
		ZeroRelevanceRate: 0.1,
	}}
}

// TestApplyChunkingOfflineBaselineStatuses 覆盖离线切片门禁的刷新、通过、退化、跳过与缺基线。
func TestApplyChunkingOfflineBaselineStatuses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "offline.json")
	info := corpus.DatasetInfo{Name: "scifact", Scale: "medium", UsedDocs: 10, UsedQueries: 20}
	modes := sampleOfflineModes()

	refresh := viper.New()
	refresh.Set("baseline", true)
	refresh.Set("baseline-file", path)
	refresh.Set("top-k", 5)
	if gate, err := applyChunkingOfflineBaseline(refresh, info, 5, modes); err != nil || gate.Status != corpus.GateRefreshed {
		t.Fatalf("refresh gate = %+v / err = %v, want refreshed", gate, err)
	}

	compare := viper.New()
	compare.Set("baseline-file", path)
	if gate, err := applyChunkingOfflineBaseline(compare, info, 5, modes); err != nil || gate.Status != corpus.GatePassed {
		t.Fatalf("compare gate = %+v / err = %v, want passed", gate, err)
	}

	regressed := sampleOfflineModes()
	regressed[0].RecallAtK = 0.1
	gate, err := applyChunkingOfflineBaseline(compare, info, 5, regressed)
	if err == nil || gate.Status != corpus.GateRegressed || len(gate.Diffs) == 0 {
		t.Fatalf("regressed gate = %+v / err = %v, want regressed with diffs", gate, err)
	}

	skip := viper.New()
	skip.Set("no-baseline", true)
	skip.Set("baseline-file", path)
	if gate, err := applyChunkingOfflineBaseline(skip, info, 5, modes); err != nil || gate.Status != corpus.GateSkipped {
		t.Fatalf("skip gate = %+v / err = %v, want skipped", gate, err)
	}

	// 未显式指定基线且该口径尚无基线文件：跳过比较并标记缺基线，不算运行失败
	absentInfo := corpus.DatasetInfo{Name: "bench-absent-dataset", Scale: "small", UsedDocs: 1, UsedQueries: 1}
	absent := viper.New()
	if gate, err := applyChunkingOfflineBaseline(absent, absentInfo, 5, modes); err != nil || gate.Status != corpus.GateBaselineMissing {
		t.Fatalf("absent gate = %+v / err = %v, want baseline-missing", gate, err)
	}
}

// TestApplyChunkingOnlineBaselineStatuses 覆盖在线切片门禁：开启重排时仅观测，关闭时可比较。
func TestApplyChunkingOnlineBaselineStatuses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "online.json")
	info := corpus.DatasetInfo{Name: "scifact", Scale: "medium", UsedDocs: 10, UsedQueries: 20}
	report := chunking.OnlineReport{
		Tenant: "bench", SearchPath: "hybrid", Documents: 10, Chunks: 12, Queries: 20, TopK: 5,
		RecallAtK: 0.8, MRRAtK: 0.7, NDCGAtK: 0.7, PrecisionAtK: 0.2,
	}

	refresh := viper.New()
	refresh.Set("baseline", true)
	refresh.Set("baseline-file", path)
	if gate, err := applyChunkingOnlineBaseline(refresh, info, 5, report); err != nil || gate.Status != corpus.GateRefreshed {
		t.Fatalf("refresh gate = %+v / err = %v, want refreshed", gate, err)
	}

	compare := viper.New()
	compare.Set("baseline-file", path)
	if gate, err := applyChunkingOnlineBaseline(compare, info, 5, report); err != nil || gate.Status != corpus.GatePassed {
		t.Fatalf("compare gate = %+v / err = %v, want passed", gate, err)
	}

	rerankReport := report
	rerankReport.Rerank = true
	if gate, err := applyChunkingOnlineBaseline(compare, info, 5, rerankReport); err != nil || gate.Status != corpus.GateObservationOnly {
		t.Fatalf("rerank gate = %+v / err = %v, want observation-only", gate, err)
	}

	// 未显式指定基线且该口径尚无基线文件：跳过比较并标记缺基线，不算运行失败
	absentInfo := corpus.DatasetInfo{Name: "bench-absent-online", Scale: "small", UsedDocs: 1, UsedQueries: 1}
	if gate, err := applyChunkingOnlineBaseline(viper.New(), absentInfo, 5, report); err != nil || gate.Status != corpus.GateBaselineMissing {
		t.Fatalf("absent gate = %+v / err = %v, want baseline-missing", gate, err)
	}

	// 显式指定的基线文件缺失仍按错误处理，避免拼错路径被静默当成「没有基线」
	explicit := viper.New()
	explicit.Set("baseline-file", filepath.Join(dir, "missing-online.json"))
	if _, err := applyChunkingOnlineBaseline(explicit, info, 5, report); err == nil {
		t.Fatal("applyChunkingOnlineBaseline(explicit missing) error = nil, want an error")
	}
}

// TestApplyCaptureBenchBaselineStatuses 覆盖抓包门禁：跳过、通过、退化、缺基线。
func TestApplyCaptureBenchBaselineStatuses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "capture.json")
	report := capturebench.Report{
		Platform: capturebench.BaselinePlatform(),
		Outcomes: []capturebench.Outcome{{
			CaptureMetrics: capturebench.CaptureMetrics{
				Name: "libpcap-smoke", SentCount: 100, CapturedCount: 100, PPS: 1000, BPS: 10000,
			},
			Wire: "libpcap", Level: "smoke", Status: capturebench.StatusOK,
		}},
	}

	skip := benchmarkCaptureOptions{noBaseline: true}
	if gate, err := applyCaptureBenchBaseline(skip, report); err != nil || gate.Status != corpus.GateSkipped {
		t.Fatalf("skip gate = %+v / err = %v, want skipped", gate, err)
	}

	refresh := benchmarkCaptureOptions{baseline: true, baselineFile: path}
	if gate, err := applyCaptureBenchBaseline(refresh, report); err != nil || gate.Status != corpus.GateRefreshed {
		t.Fatalf("refresh gate = %+v / err = %v, want refreshed", gate, err)
	}

	compare := benchmarkCaptureOptions{baselineFile: path}
	if gate, err := applyCaptureBenchBaseline(compare, report); err != nil || gate.Status != corpus.GatePassed {
		t.Fatalf("compare gate = %+v / err = %v, want passed", gate, err)
	}

	regressed := report
	regressed.Outcomes = []capturebench.Outcome{{
		CaptureMetrics: capturebench.CaptureMetrics{
			Name: "libpcap-smoke", SentCount: 100, CapturedCount: 100, PPS: 10, BPS: 10000,
		},
		Wire: "libpcap", Level: "smoke", Status: capturebench.StatusOK,
	}}
	gate, err := applyCaptureBenchBaseline(compare, regressed)
	if err == nil || gate.Status != corpus.GateRegressed || len(gate.Diffs) == 0 {
		t.Fatalf("regressed gate = %+v / err = %v, want regressed with diffs", gate, err)
	}

	missing := benchmarkCaptureOptions{baselineFile: filepath.Join(dir, "missing.json")}
	if gate, err := applyCaptureBenchBaseline(missing, report); err != nil || gate.Status != corpus.GateBaselineMissing {
		t.Fatalf("missing gate = %+v / err = %v, want baseline-missing", gate, err)
	}
}
