package chunking

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// TestWriteReport 校验报告可写入并原样读回。
func TestWriteReport(t *testing.T) {
	path := filepath.Join(t.TempDir(), "report.json")
	want := Report{
		Dataset: corpus.DatasetInfo{Name: "smoke", Source: string(corpus.SourceLocal), Scale: string(corpus.ScaleSmall), UsedDocs: 2, UsedQueries: 2},
		Offline: &OfflineReport{Modes: []ModeSummary{{Mode: "structural", TopK: 5, RecallAtK: 0.5, PrecisionAtK: 0.2}}},
		Online:  &OnlineReport{Tenant: "bench-smoke", ChunkMode: "structural", Rerank: true, Documents: 2, TopK: 5, RecallAtK: 0.75},
	}
	if err := WriteReport(path, want); err != nil {
		t.Fatalf("WriteReport() error = %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	var got Report
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if got.Dataset.Name != want.Dataset.Name || got.Offline == nil || len(got.Offline.Modes) != 1 {
		t.Fatalf("report round trip = %+v", got)
	}
	if got.Online == nil || got.Online.Tenant != want.Online.Tenant || got.Online.RecallAtK != want.Online.RecallAtK {
		t.Fatalf("online report round trip = %+v", got.Online)
	}
}

// TestWriteReportMissingDir 校验父目录不存在时返回错误。
func TestWriteReportMissingDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "report.json")
	if err := WriteReport(path, Report{}); err == nil {
		t.Fatal("WriteReport() error = nil, want an error")
	}
}
