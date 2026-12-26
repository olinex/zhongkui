// 本文件覆盖基准报告的识别与读取：四类报告按顶层键分类、同一路径去重、未知结构报错并带出
// 顶层键。全部用例只读写临时文件，不依赖配置、数据库与模型。
package report

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	capturebench "zhongkuisec.com/zhongkui/internal/tooling/benchmark/capture"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/chunking"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// writeReport 把任意报告结构写入临时文件并返回路径。
func writeReport(t *testing.T, name string, value any) string {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// sampleE2E 构造一份最小的端到端报告：检测只依赖 dataset / profile / index / metrics。
func sampleE2E() rag.Report {
	report := rag.Report{Dataset: corpus.DatasetInfo{Name: "scifact", Scale: "medium"}, Tenant: "bench"}
	report.Profile.Retrieval.Paths = "hybrid"
	report.Profile.Chunking.Mode = "structural"
	report.Profile.Embedding = corpus.EmbeddingIdentity{Name: "bge-m3", Model: "bge-m3", Dimensions: 1024}
	report.Index.Documents = 12
	report.Index.Chunks = 24
	report.TopK = 5
	return report
}

// sampleArms 构造一份最小的基准臂报告。
func sampleArms() rag.ArmReport {
	report := rag.ArmReport{
		Dataset:   corpus.DatasetInfo{Name: "scifact", Scale: "medium"},
		Dimension: rag.ArmDimensionRerank,
		TopK:      5,
	}
	report.Arms = []rag.ArmMetrics{{Arm: rag.Arm{FineRerank: true}}}
	return report
}

// sampleChunking 构造一份最小的离线切片报告。
func sampleChunking() chunking.Report {
	return chunking.Report{
		Dataset: corpus.DatasetInfo{Name: "scifact", Scale: "medium"},
		Offline: &chunking.OfflineReport{Modes: []chunking.ModeSummary{{Mode: "structural"}}},
	}
}

// sampleCapture 构造一份最小的抓包报告。
func sampleCapture() capturebench.Report {
	return capturebench.Report{
		Platform: "linux",
		Outcomes: []capturebench.Outcome{{
			CaptureMetrics: capturebench.CaptureMetrics{Name: "platform-smoke", SentCount: 10, CapturedCount: 10},
			Wire:           "libpcap",
			Status:         capturebench.StatusOK,
		}},
	}
}

// TestLoadDetectsKinds 校验四类报告按顶层键分类，且同一路径只读取一次。
func TestLoadDetectsKinds(t *testing.T) {
	paths := []string{
		writeReport(t, "e2e.json", sampleE2E()),
		writeReport(t, "arms.json", sampleArms()),
		writeReport(t, "chunking.json", sampleChunking()),
		writeReport(t, "capture.json", sampleCapture()),
	}
	doc, err := Load(paths)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(doc.RAG) != 1 || len(doc.Arms) != 1 || len(doc.Chunking) != 1 || len(doc.Capture) != 1 {
		t.Fatalf("Load() kinds = %d/%d/%d/%d, want 1 each",
			len(doc.RAG), len(doc.Arms), len(doc.Chunking), len(doc.Capture))
	}
	if len(doc.Sources) != 4 {
		t.Fatalf("Load() sources = %d, want 4", len(doc.Sources))
	}
	if doc.Sources[0].Kind != KindRAGE2E || doc.Sources[3].Kind != KindCapture {
		t.Errorf("Load() kinds = %v, want input order preserved", doc.Sources)
	}
	deduped, err := Load([]string{paths[0], paths[0]})
	if err != nil {
		t.Fatalf("Load(duplicate) error = %v", err)
	}
	if len(deduped.Sources) != 1 || len(deduped.RAG) != 1 {
		t.Fatalf("Load(duplicate) sources = %d, want 1", len(deduped.Sources))
	}
}

// TestLoadRejectsUnknownShape 校验未知结构报错并带上文件名与顶层键。
func TestLoadRejectsUnknownShape(t *testing.T) {
	path := writeReport(t, "unknown.json", map[string]any{"foo": 1, "bar": 2})
	_, err := Load([]string{path})
	if err == nil {
		t.Fatal("Load(unknown) error = nil, want an error")
	}
	if !strings.Contains(err.Error(), "unknown.json") || !strings.Contains(err.Error(), "foo") {
		t.Errorf("Load(unknown) error = %q, want file name and top-level keys", err)
	}
}

// TestLoadRequiresInput 校验空输入直接失败。
func TestLoadRequiresInput(t *testing.T) {
	if _, err := Load(nil); err == nil {
		t.Fatal("Load(nil) error = nil, want an error")
	}
}
