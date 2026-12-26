// 本文件承载基准报告汇总命令：读取各基准命令 --out 产出的 JSON 报告，渲染为单文件 HTML。
// 命令只读文件并写一个输出文件，不初始化依赖注入器、不连接数据库、不调用模型，因此在没有
// 配置文件与运行环境时也能对历史报告离线重渲染。
package cmd

import (
	// 标准库
	"os"
	"path/filepath"
	"strings"

	// 第三方
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/report"
)

// benchmarkReportCmd 把多份基准报告汇总为一份可阅读的 HTML。
var benchmarkReportCmd = &cobra.Command{
	Use:         "report <json...>",
	Short:       "cmd.benchmark.report.short",
	Long:        "cmd.benchmark.report.long",
	Example:     "cmd.benchmark.report.example",
	Annotations: map[string]string{annotationSkipInjectorInit: "true"},
	RunE:        runBenchmarkReport,
}

// runBenchmarkReport 读取全部输入报告并渲染 HTML：缺少输入或输出路径时在读取任何文件之前失败，
// 输出目录不存在时自动创建。
func runBenchmarkReport(cmd *cobra.Command, args []string) error {
	v, err := newFlagViper(cmd)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New(translate.T("cli.benchmark.report-input-required", nil))
	}
	out := strings.TrimSpace(v.GetString("out"))
	if out == "" {
		return errors.New(translate.T("cli.benchmark.report-out-required", nil))
	}
	doc, err := report.Load(args)
	if err != nil {
		return errors.New(translate.T("cli.benchmark.report-invalid", map[string]any{"Err": err}))
	}
	if dir := filepath.Dir(out); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return errors.Wrapf(err, "report: create output directory %s", dir)
		}
	}
	file, err := os.Create(out)
	if err != nil {
		return errors.Wrapf(err, "report: create output file %s", out)
	}
	if renderErr := report.Render(file, doc); renderErr != nil {
		if closeErr := file.Close(); closeErr != nil {
			return errors.Join(renderErr, closeErr)
		}
		return renderErr
	}
	if err := file.Close(); err != nil {
		return errors.Wrapf(err, "report: close output file %s", out)
	}
	pterm.Info.Println(translate.T("cli.benchmark.report-summary", map[string]any{
		"RAG":      len(doc.RAG),
		"Arms":     len(doc.Arms),
		"Chunking": len(doc.Chunking),
		"Capture":  len(doc.Capture),
	}))
	if datasets := doc.Datasets(); len(datasets) > 0 {
		pterm.Info.Println(translate.T("cli.benchmark.report-datasets", map[string]any{
			"Datasets": strings.Join(datasets, ", "),
		}))
	}
	pterm.Success.Println(translate.T("cli.benchmark.report-written", map[string]any{"Path": out}))
	return nil
}

func init() {
	benchmarkReportCmd.Flags().String("out", "", "flag.benchmark.report.out")
	benchmarkCmd.AddCommand(benchmarkReportCmd)
}
