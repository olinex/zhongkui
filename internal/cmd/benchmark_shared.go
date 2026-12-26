// 本文件承载基准命令组的共享装置：数据集获取参数、评估深度、规模信息、报告落盘与终端进度条。
// 切片基准（chunking）与 RAG 端到端基准（rag）共用这些参数与输出口径，避免两侧各写一遍。
package cmd

import (
	// 标准库
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	// 第三方
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// benchmarkCmd 是基准测试命令组。
var benchmarkCmd = &cobra.Command{
	Use:   "benchmark",
	Short: "cmd.benchmark.short",
	Long:  "cmd.benchmark.long",
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

// registerBenchmarkCorpusFlags 注册数据集获取相关的共享 flag；defaultScale 指定该命令的默认
// 规模档位：RAG 基准默认 medium（全量 large 的向量化耗时过长，仅按需手动指定），其余基准
// 沿用 small。只读取语料、不落盘报告的命令（如向量阈值标定）用它即可。
func registerBenchmarkCorpusFlags(cmd *cobra.Command, prefix string, defaultScale corpus.Scale) {
	flags := cmd.Flags()
	flags.String("dataset", corpus.DefaultDataset, "flag."+prefix+".dataset")
	flags.String("dir", "", "flag."+prefix+".dir")
	flags.String("scale", string(defaultScale), "flag."+prefix+".scale")
	flags.String("cache-dir", "", "flag."+prefix+".cache-dir")
	flags.String("base-url", corpus.DefaultBaseURL, "flag."+prefix+".base-url")
	flags.Bool("no-download", false, "flag."+prefix+".no-download")
}

// registerBenchmarkDatasetFlags 在语料 flag 之上追加仅准备数据与报告输出：先准备数据集、后落盘
// 报告的命令（chunking / rag 各子命令）使用它。
func registerBenchmarkDatasetFlags(cmd *cobra.Command, prefix string, defaultScale corpus.Scale) {
	registerBenchmarkCorpusFlags(cmd, prefix, defaultScale)
	flags := cmd.Flags()
	flags.Bool("prepare-only", false, "flag."+prefix+".prepare-only")
	flags.String("out", "", "flag."+prefix+".out")
}

// defaultBenchmarkTopK 是基准命令的评估深度默认值：默认值只在命令行层提供一次，下游按入参直接
// 使用，不再各自兜底。
const defaultBenchmarkTopK = 5

// registerBenchmarkTopKFlag 注册检索评估的截断深度 flag。
func registerBenchmarkTopKFlag(cmd *cobra.Command, prefix string) {
	cmd.Flags().Int("top-k", defaultBenchmarkTopK, "flag."+prefix+".top-k")
}

// benchmarkTopK 读取并校验检索评估深度：必须为正整数，否则指标口径无意义。该值是命令行契约的
// 一部分，非法取值直接 panic，避免下游带着无意义的 K 继续跑出一份看似正常的报告。
func benchmarkTopK(v *viper.Viper) int {
	topK := v.GetInt("top-k")
	if topK <= 0 {
		panic(errors.Newf("benchmark: invalid --top-k %d: must be a positive integer", topK))
	}
	return topK
}

// benchmarkAcquireOptions 从 viper 收集数据集获取选项、档位、报告输出路径与仅准备数据的开关。
func benchmarkAcquireOptions(v *viper.Viper) (corpus.AcquireOptions, corpus.Scale, string, bool, error) {
	dataset := v.GetString("dataset")
	dir := v.GetString("dir")
	cacheDir := v.GetString("cache-dir")
	baseURL := v.GetString("base-url")
	noDownload := v.GetBool("no-download")
	prepareOnly := v.GetBool("prepare-only")
	outPath := v.GetString("out")
	rawScale := v.GetString("scale")
	scale, err := corpus.ParseScale(rawScale)
	if err != nil {
		return corpus.AcquireOptions{}, "", "", false, errors.New(translate.T("cli.benchmark.invalid-scale", map[string]any{
			"Value": rawScale,
			"Err":   err,
		}))
	}
	return corpus.AcquireOptions{
		Dataset:    dataset,
		Dir:        dir,
		CacheDir:   cacheDir,
		BaseURL:    baseURL,
		NoDownload: noDownload,
	}, scale, outPath, prepareOnly, nil
}

// benchmarkIndexError 把「基准索引未就绪」翻译为带准备命令的本地化提示，其余错误原样返回：
// 评测默认只复用已向量化的索引，缺索引时不得静默触发全量导入。scale 取规模档位类型，避免调用方
// 各自转成字符串后在提示里出现非法取值。
func benchmarkIndexError(err error, dataset string, scale corpus.Scale) error {
	if !errors.Is(err, rag.ErrIndexNotReady) {
		return err
	}
	return errors.New(translate.T("cli.benchmark.rag-index-not-ready", map[string]any{
		"Dataset": dataset,
		"Scale":   string(scale),
	}))
}

// benchmarkDatasetName 推导报告中的数据集名称：本地目录取目录名，否则取 --dataset。
func benchmarkDatasetName(acquire corpus.AcquireOptions, source corpus.DatasetSource) string {
	if dir := strings.TrimSpace(acquire.Dir); dir != "" {
		return filepath.Base(dir)
	}
	if name := strings.TrimSpace(acquire.Dataset); name != "" {
		return name
	}
	return filepath.Base(source.Dir)
}

// benchmarkDatasetInfo 组装报告中的数据集与裁剪规模。
func benchmarkDatasetInfo(acquire corpus.AcquireOptions, source corpus.DatasetSource,
	scale corpus.Scale, stats corpus.SubsetStats) corpus.DatasetInfo {
	return corpus.DatasetInfo{
		Name:         benchmarkDatasetName(acquire, source),
		Source:       string(source.Source),
		Dir:          source.Dir,
		Scale:        string(scale),
		TotalDocs:    stats.TotalDocs,
		UsedDocs:     stats.UsedDocs,
		TotalQueries: stats.TotalQueries,
		UsedQueries:  stats.UsedQueries,
	}
}

// benchmarkSourceDir 返回数据集落地目录的展示值：内置数据集没有落地目录，用本地化文案代替空串，
// 避免终端输出出现空的「目录」段。
func benchmarkSourceDir(source corpus.DatasetSource) string {
	if dir := strings.TrimSpace(source.Dir); dir != "" {
		return dir
	}
	return translate.T("cli.benchmark.dir-builtin", nil)
}

// printAcquiredDataset 输出数据集获取结果（不依赖裁剪规模，供 --prepare-only 使用）。
func printAcquiredDataset(source corpus.DatasetSource, ds corpus.Dataset) {
	pterm.Success.Println(translate.T("cli.benchmark.dataset-ready", map[string]any{
		"Docs":    len(ds.Documents),
		"Queries": len(ds.Queries),
		"Source":  string(source.Source),
		"Dir":     benchmarkSourceDir(source),
	}))
}

// printBenchmarkDataset 输出数据集来源与裁剪规模。
func printBenchmarkDataset(acquire corpus.AcquireOptions, source corpus.DatasetSource,
	scale corpus.Scale, stats corpus.SubsetStats) {
	pterm.Info.Println(translate.T("cli.benchmark.dataset-ready", map[string]any{
		"Docs":    stats.TotalDocs,
		"Queries": stats.TotalQueries,
		"Source":  string(source.Source),
		"Dir":     benchmarkSourceDir(source),
	}))
	pterm.Info.Println(translate.T("cli.benchmark.subset-ready", map[string]any{
		"Scale":        string(scale),
		"UsedDocs":     stats.UsedDocs,
		"TotalDocs":    stats.TotalDocs,
		"UsedQueries":  stats.UsedQueries,
		"TotalQueries": stats.TotalQueries,
		"Name":         benchmarkDatasetName(acquire, source),
	}))
}

// writeBenchmarkReport 在指定了 --out 时把报告写入 JSON 文件。
func writeBenchmarkReport(path string, report any) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return errors.Wrapf(err, "marshal benchmark report")
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return errors.Wrapf(err, "write benchmark report %s", path)
	}
	pterm.Success.Println(translate.T("cli.benchmark.report-written", map[string]any{"Path": path}))
	return nil
}

// formatBenchmarkRate 把比率格式化为四位小数。
func formatBenchmarkRate(value float64) string {
	return strconv.FormatFloat(value, 'f', 4, 64)
}

// benchmarkBytesProgress 把下载字节回调渲染为终端进度条。
type benchmarkBytesProgress struct {
	// title 进度条标题（已本地化）
	title string
	// bar 进度条实例；总长度未知或非终端时为 nil
	bar *terminalProgress
	// done 已上报的字节数，用于计算增量
	done int64
	// stopped 是否已停止，保证 stop 幂等
	stopped bool
}

// newBenchmarkBytesProgress 构造字节进度条，title 为已本地化的标题。
func newBenchmarkBytesProgress(title string) *benchmarkBytesProgress {
	return &benchmarkBytesProgress{title: title}
}

// update 按增量推进进度条；首次回调且总长度已知时创建进度条。非终端下不渲染。
func (p *benchmarkBytesProgress) update(done, total int64) {
	if p.stopped {
		return
	}
	if p.bar == nil {
		if total <= 0 {
			return
		}
		p.bar = newTerminalProgress()
		p.bar.start(p.title, total, true)
	}
	if delta := done - p.done; delta > 0 {
		p.bar.add(int(delta))
	}
	p.done = done
}

// stop 停止进度条（幂等）。
func (p *benchmarkBytesProgress) stop() {
	if p.stopped {
		return
	}
	p.stopped = true
	if p.bar != nil {
		p.bar.finish()
	}
}

// benchmarkCountProgress 把按条数回调渲染为终端进度条：首次上报时才创建，避免「复用了已有
// 索引、根本没有导入」时闪出一个空的进度条。
type benchmarkCountProgress struct {
	// title 进度条标题（已本地化）
	title string
	// total 总条数；非正数时只回调不渲染
	total int
	// bar 进度条实例；尚未开始时为 nil
	bar *terminalProgress
	// started 是否已尝试创建进度条
	started bool
	// stopped 是否已停止，保证 stop 幂等
	stopped bool
}

// newBenchmarkCountProgress 记录标题与总数；进度条在首次 update 或显式 start 时创建。
func newBenchmarkCountProgress(titleKey string, total int) *benchmarkCountProgress {
	return &benchmarkCountProgress{title: translate.T(titleKey, nil), total: total}
}

// start 在总数已知时提前创建进度条：长任务一开始就有进度反馈，而不是等首条进度回调后才
// 创建（首条回调通常在首个文档处理完之后）。
func (p *benchmarkCountProgress) start() {
	if p.stopped || p.started {
		return
	}
	p.started = true
	if p.total <= 0 {
		p.stopped = true
		return
	}
	p.bar = newTerminalProgress()
	p.bar.start(p.title, int64(p.total), false)
}

// update 推进一格进度；首次上报时按调用方给出的总数创建进度条，因此总数可以在上报时才确定
// （构造时传 0 表示待定，首次回调给出真实总数）。总数始终未知或非终端时不渲染。到达总数后
// 自动结束，确保下一阶段（如导入结束后的查询）能创建新的进度条。
func (p *benchmarkCountProgress) update(done, total int) {
	if p.stopped {
		return
	}
	p.started = true
	if total > 0 {
		p.total = total
	}
	if p.bar == nil {
		if p.total <= 0 {
			p.stopped = true
			return
		}
		p.bar = newTerminalProgress()
		p.bar.start(p.title, int64(p.total), false)
	}
	p.bar.add(1)
	if done >= p.total {
		p.stop()
	}
}

// stop 停止进度条（幂等）。
func (p *benchmarkCountProgress) stop() {
	if p.stopped {
		return
	}
	p.stopped = true
	if p.bar != nil {
		p.bar.finish()
	}
}
