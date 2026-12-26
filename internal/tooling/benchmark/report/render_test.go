// 本文件覆盖 HTML 渲染：自包含（无外部资源引用）、内容转义、关键区块与门禁徽章存在，以及
// 空数据下不产生非法图表。用例只渲染到内存缓冲。
package report

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// renderDocument 渲染文档并返回 HTML 文本。
func renderDocument(t *testing.T, doc Document) string {
	t.Helper()
	var buffer bytes.Buffer
	if err := Render(&buffer, doc); err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	return buffer.String()
}

// TestRenderSelfContainedAndEscaped 校验输出是单文件 HTML、不引用外部资源，且查询错误文本中的
// 脚本片段被转义。
func TestRenderSelfContainedAndEscaped(t *testing.T) {
	item := sampleE2E()
	item.Queries = []rag.QueryRecord{{
		QueryID: "q-script", Error: "<script>alert(1)</script>", Items: 2, RelevantDocs: 1,
	}}
	item.Gate = &corpus.Gate{
		Status:       corpus.GateRegressed,
		BaselinePath: "testdata/golden/scifact/golden-medium.json",
		Diffs: []corpus.Diff{{
			Kind: rag.DiffRecall, TopK: 5, Current: 0.8, Baseline: 0.9,
			Tolerance: 0.01, Direction: corpus.DiffHigherIsBetter,
		}},
	}
	doc := Document{
		GeneratedAt: time.Now(),
		Sources:     []Source{{Path: "e2e.json", Kind: KindRAGE2E}},
		RAG:         []rag.Report{item},
		ragPaths:    []string{"e2e.json"},
	}
	doc.Stages = buildStages(doc)
	doc.Anomalies = collectAnomalies(doc)
	doc.GateSummary = summarizeGates(doc)
	page := renderDocument(t, doc)

	if !strings.HasPrefix(page, "<!DOCTYPE html>") {
		t.Error("output does not start with <!DOCTYPE html>")
	}
	for _, forbidden := range []string{"http://", "https://", "<script>alert(1)</script>"} {
		if strings.Contains(page, forbidden) {
			t.Errorf("output contains %q, want a self-contained escaped page", forbidden)
		}
	}
	for _, want := range []string{
		translate.T("report.title", nil),
		translate.T("report.stages", nil),
		translate.T("report.table.gate", nil),
		"badge-regressed",
		`class="chart"`,
		"&lt;script&gt;",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("output is missing %q", want)
		}
	}
}

// TestRenderSurvivesEmptyDocument 校验只有来源清单、没有任何指标数据时也能渲染，不出现 NaN 或
// 非法 SVG 尺寸。
func TestRenderSurvivesEmptyDocument(t *testing.T) {
	doc := Document{
		GeneratedAt: time.Now(),
		Sources:     []Source{{Path: "empty.json", Kind: KindCapture}},
	}
	page := renderDocument(t, doc)
	if strings.Contains(page, "NaN") || strings.Contains(page, "Inf") {
		t.Error("output contains NaN/Inf with empty data")
	}
	if !strings.Contains(page, translate.T("report.anomaly.none", nil)) {
		t.Error("output is missing the empty-anomaly hint")
	}
	if strings.Contains(page, "width=\"-") {
		t.Error("output contains a negative svg width")
	}
}
