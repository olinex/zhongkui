package ragbench

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/tooling/ragquality"
)

// TestEvaluateOffline 校验内置冒烟语料在全部确定性切片模式下都能产出可评估的查询结果。
func TestEvaluateOffline(t *testing.T) {
	ds, err := ragquality.LoadBEIR("testdata/beir-smoke")
	if err != nil {
		t.Fatalf("LoadBEIR() error = %v", err)
	}
	reports, err := EvaluateOffline(ds, ragquality.DefaultTopK)
	if err != nil {
		t.Fatalf("EvaluateOffline() error = %v", err)
	}
	if len(reports) != len(ragquality.Modes()) {
		t.Fatalf("EvaluateOffline() returned %d reports, want %d", len(reports), len(ragquality.Modes()))
	}
	for _, report := range reports {
		if report.Metrics.QueryCount == 0 {
			t.Errorf("mode %s evaluated no query", report.Mode)
		}
		if report.Metrics.ChunkCount == 0 {
			t.Errorf("mode %s produced no chunk", report.Mode)
		}
	}
}

// TestSummarizeModes 校验汇总结构只搬运指标而不携带分块正文。
func TestSummarizeModes(t *testing.T) {
	ds, err := ragquality.LoadBEIR("testdata/beir-smoke")
	if err != nil {
		t.Fatalf("LoadBEIR() error = %v", err)
	}
	reports, err := EvaluateOffline(ds, ragquality.DefaultTopK)
	if err != nil {
		t.Fatalf("EvaluateOffline() error = %v", err)
	}
	summaries := SummarizeModes(reports)
	if len(summaries) != len(reports) {
		t.Fatalf("SummarizeModes() returned %d rows, want %d", len(summaries), len(reports))
	}
	if summaries[0].Mode != string(reports[0].Mode) || summaries[0].Chunks != reports[0].Metrics.ChunkCount {
		t.Fatalf("SummarizeModes() first row = %+v, want mode %s with %d chunks", summaries[0], reports[0].Mode, reports[0].Metrics.ChunkCount)
	}
}
