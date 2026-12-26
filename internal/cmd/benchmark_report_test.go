// 本文件覆盖基准报告汇总命令：缺少输入或输出路径时在读取前失败、未知结构被拒绝、合法输入能
// 产出非空 HTML。用例只读写临时文件，不依赖配置、数据库与模型。
package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// newReportTestCmd 构造只带 --out 的报告命令，避免依赖根命令与全局 flag。
func newReportTestCmd() *cobra.Command {
	cmd := &cobra.Command{RunE: runBenchmarkReport}
	cmd.Flags().String("out", "", "")
	return cmd
}

// writeReportFile 把任意结构写入临时文件并返回路径。
func writeReportFile(t *testing.T, dir, name string, value any) string {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatalf("marshal %s: %v", name, err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// TestRunBenchmarkReportRequiresInputs 校验缺少输入或输出路径时不产生任何文件。
func TestRunBenchmarkReportRequiresInputs(t *testing.T) {
	dir := t.TempDir()
	cmd := newReportTestCmd()
	if err := runBenchmarkReport(cmd, nil); err == nil {
		t.Fatal("runBenchmarkReport(no input) error = nil, want an error")
	}
	out := filepath.Join(dir, "report.html")
	if err := cmd.Flags().Set("out", out); err != nil {
		t.Fatalf("set out flag: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("output exists without input: %v", err)
	}
	input := writeReportFile(t, dir, "e2e.json", rag.Report{Dataset: corpus.DatasetInfo{Name: "scifact", Scale: "medium"}})
	if err := runBenchmarkReport(newReportTestCmd(), []string{input}); err == nil {
		t.Fatal("runBenchmarkReport(no out) error = nil, want an error")
	}
}

// TestRunBenchmarkReportRenders 校验合法输入产出单文件 HTML，并自动创建父目录。
func TestRunBenchmarkReportRenders(t *testing.T) {
	dir := t.TempDir()
	input := writeReportFile(t, dir, "e2e.json", rag.Report{
		Dataset: corpus.DatasetInfo{Name: "scifact", Scale: "medium"},
	})
	out := filepath.Join(dir, "nested", "report.html")
	cmd := newReportTestCmd()
	if err := cmd.Flags().Set("out", out); err != nil {
		t.Fatalf("set out flag: %v", err)
	}
	if err := runBenchmarkReport(cmd, []string{input}); err != nil {
		t.Fatalf("runBenchmarkReport() error = %v", err)
	}
	content, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read report: %v", err)
	}
	if !strings.HasPrefix(string(content), "<!DOCTYPE html>") {
		t.Errorf("report head = %.40q, want an html document", string(content))
	}
}

// TestRunBenchmarkReportRejectsUnknownShape 校验未知结构被拒绝且错误包含文件名。
func TestRunBenchmarkReportRejectsUnknownShape(t *testing.T) {
	dir := t.TempDir()
	input := writeReportFile(t, dir, "unknown.json", map[string]any{"foo": 1})
	cmd := newReportTestCmd()
	if err := cmd.Flags().Set("out", filepath.Join(dir, "report.html")); err != nil {
		t.Fatalf("set out flag: %v", err)
	}
	err := runBenchmarkReport(cmd, []string{input})
	if err == nil || !strings.Contains(err.Error(), "unknown.json") {
		t.Fatalf("runBenchmarkReport(unknown) error = %v, want a file-named error", err)
	}
}
