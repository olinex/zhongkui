// 本文件承载 RAG 基准命令组：rag-offline 执行不依赖数据库与配置文件的离线确定性评测，
// rag-online 复用 AI 运行时把 BEIR 语料导入知识库后执行端到端检索评测。两条链路共享数据集
// 获取、三档裁剪与报告输出参数。

package cmd

import (
	// 标准库
	"path/filepath"
	"strconv"
	"strings"
	"time"

	// 第三方
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/app/provider"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// benchmarkCmd 是 RAG 基准命令组。
var benchmarkCmd = &cobra.Command{
	Use:   "benchmark",
	Short: "cmd.benchmark.short",
	Long:  "cmd.benchmark.long",
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

// benchmarkRagOfflineCmd 执行离线确定性基准：不初始化依赖注入器，无需配置文件、数据库与模型。
var benchmarkRagOfflineCmd = &cobra.Command{
	Use:         "rag-offline",
	Short:       "cmd.benchmark.rag-offline.short",
	Long:        "cmd.benchmark.rag-offline.long",
	Example:     "cmd.benchmark.rag-offline.example",
	Annotations: map[string]string{annotationSkipInjectorInit: "true"},
	RunE:        runBenchmarkRagOffline,
}

// benchmarkRagOnlineCmd 执行在线端到端基准：需要配置文件、core 数据库与已启用的 AI 运行时。
var benchmarkRagOnlineCmd = &cobra.Command{
	Use:     "rag-online",
	Short:   "cmd.benchmark.rag-online.short",
	Long:    "cmd.benchmark.rag-online.long",
	Example: "cmd.benchmark.rag-online.example",
	RunE:    runBenchmarkRagOnline,
}

// runBenchmarkRagOffline 执行离线基准：获取数据集 → 按档位裁剪 → 确定性评测 → 输出表格与可选报告。
func runBenchmarkRagOffline(cmd *cobra.Command, _ []string) error {
	v, err := newFlagViper(cmd)
	if err != nil {
		return err
	}
	acquireOpts, scale, outPath, prepareOnly, err := benchmarkAcquireOptions(v)
	if err != nil {
		return err
	}
	topK, err := benchmarkTopK(v)
	if err != nil {
		return err
	}
	ctx := cmd.Context()

	download := newBenchmarkBytesProgress(translate.T("cli.benchmark.download-title", nil))
	ds, source, err := rag.Acquire(ctx, acquireOpts, download.update)
	download.stop()
	if err != nil {
		return err
	}
	printAcquiredDataset(source, ds)
	if prepareOnly {
		return nil
	}
	prepared, stats, err := rag.Subset(ds, scale)
	if err != nil {
		return err
	}
	printBenchmarkDataset(acquireOpts, source, scale, stats)

	reports, err := rag.EvaluateOffline(prepared, topK)
	if err != nil {
		return err
	}
	summaries := rag.SummarizeModes(reports)
	printBenchmarkOfflineTable(summaries)
	info := benchmarkDatasetInfo(acquireOpts, source, scale, stats)
	if err := applyRagBenchBaseline(v, info, topK, summaries); err != nil {
		return err
	}
	report := rag.Report{
		Dataset: info,
		Offline: &rag.OfflineReport{Modes: summaries},
	}
	return writeBenchmarkReport(outPath, report)
}

// applyRagBenchBaseline 处理离线评测的黄金基线：--baseline 把本次结果写回基线；--no-baseline 跳过
// 比较；默认按容差与基线比较，指标劣化时返回错误（供 CI/本地门禁用）。数据集指纹（名称、档位、
// 规模、评估深度）与基线不一致时跳过比较并告警——不同口径的数字放在一起比没有意义。
func applyRagBenchBaseline(v *viper.Viper, info rag.DatasetInfo, topK int, modes []rag.ModeSummary) error {
	refresh := v.GetBool("baseline")
	skip := v.GetBool("no-baseline")
	if refresh && skip {
		return errors.New(translate.T("cli.benchmark.baseline-conflict", nil))
	}
	if skip {
		return nil
	}
	path := v.GetString("baseline-file")
	if refresh {
		if err := rag.SaveBaseline(path, rag.NewBaseline(info, topK, modes)); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.baseline-written", map[string]any{"Path": path}))
		return nil
	}
	base, err := rag.LoadBaseline(path)
	if err != nil {
		return err
	}
	diffs, comparable := rag.CompareBaseline(base, info, topK, modes)
	if !comparable {
		pterm.Warning.Println(translate.T("cli.benchmark.baseline-incomparable", map[string]any{"Path": path}))
		return nil
	}
	if len(diffs) > 0 {
		for _, diff := range diffs {
			pterm.Error.Println(translate.T("cli.benchmark.baseline-diff."+string(diff.Kind), map[string]any{
				"Mode":     diff.Mode,
				"K":        diff.TopK,
				"Current":  formatBenchmarkRate(diff.Current),
				"Baseline": formatBenchmarkRate(diff.Baseline),
			}))
		}
		return errors.New(translate.T("cli.benchmark.baseline-regressed", map[string]any{"Path": path}))
	}
	pterm.Success.Println(translate.T("cli.benchmark.baseline-passed", map[string]any{"Path": path}))
	return nil
}

// runBenchmarkRagOnline 执行在线基准：获取并裁剪数据集 → 导入知识库 → 真实检索评估 → 输出表格与可选报告。
func runBenchmarkRagOnline(cmd *cobra.Command, _ []string) error {
	ctx, i := cmdToolBox(cmd)
	v := provider.MustInvokeViper(i)
	acquireOpts, scale, outPath, prepareOnly, err := benchmarkAcquireOptions(v)
	if err != nil {
		return err
	}
	tenant := v.GetString("tenant")
	noRerank := v.GetBool("no-rerank")
	cleanup := v.GetBool("cleanup")
	topK, err := benchmarkTopK(v)
	if err != nil {
		return err
	}
	paths, err := benchmarkSearchPaths(v)
	if err != nil {
		return err
	}

	// 数据获取先于 AI 依赖校验：--prepare-only 无需可用模型即可下载数据集
	download := newBenchmarkBytesProgress(translate.T("cli.benchmark.download-title", nil))
	ds, source, err := rag.Acquire(ctx, acquireOpts, download.update)
	download.stop()
	if err != nil {
		return err
	}
	printAcquiredDataset(source, ds)
	if prepareOnly {
		return nil
	}

	rt := provider.MustInvokeAi(ctx, i)
	if !rt.Enabled() {
		return errors.New(translate.T("cli.benchmark.ai-disabled", map[string]any{
			"Reason": rt.DisabledReason(base.DefaultLanguage),
		}))
	}
	comps := rt.Current()
	if comps.Knowledge == nil || comps.Retriever == nil {
		return errors.New(translate.T("cli.benchmark.ai-components-missing", nil))
	}
	core := provider.MustInvokeCoreDatabase(i)

	prepared, stats, err := rag.Subset(ds, scale)
	if err != nil {
		return err
	}
	printBenchmarkDataset(acquireOpts, source, scale, stats)

	dataset := benchmarkDatasetName(acquireOpts, source)
	importProgress := newBenchmarkCountProgress("cli.benchmark.import-progress", len(prepared.Documents))
	queryProgress := newBenchmarkCountProgress("cli.benchmark.query-progress", len(prepared.Queries))
	online, err := rag.EvaluateOnline(ctx, rag.OnlineDeps{
		Core:      core,
		Knowledge: comps.Knowledge,
		Retriever: comps.Retriever,
		Params:    comps.Params,
	}, prepared, rag.OnlineOptions{
		Tenant:  tenant,
		Dataset: dataset,
		Rerank:  !noRerank,
		TopK:    topK,
		Paths:   paths,
	}, importProgress.update, queryProgress.update)
	importProgress.stop()
	queryProgress.stop()
	if err != nil {
		return err
	}
	printBenchmarkOnlineTable(online)

	if cleanup {
		if err := rag.CleanupTenant(ctx, core, online.Tenant); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.cleanup-done", map[string]any{"Tenant": online.Tenant}))
	}
	info := benchmarkDatasetInfo(acquireOpts, source, scale, stats)
	if err := applyRagBenchOnlineBaseline(v, info, topK, online); err != nil {
		return err
	}
	report := rag.Report{
		Dataset: info,
		Online:  &online,
	}
	return writeBenchmarkReport(outPath, report)
}

// benchmarkSearchPaths 读取并校验在线基准执行的检索路：hybrid（默认）/ vector / keyword。
// 取值非法时返回英文错误，避免非法值被静默收敛成混合检索、让分路指标失去意义。
func benchmarkSearchPaths(v *viper.Viper) (config.RetrievalPaths, error) {
	raw := config.RetrievalPaths(strings.ToLower(strings.TrimSpace(v.GetString("search"))))
	switch raw {
	case "":
		return config.RetrievalPathHybrid, nil
	case config.RetrievalPathHybrid, config.RetrievalPathVector, config.RetrievalPathKeyword:
		return raw, nil
	default:
		return "", errors.New(translate.T("cli.benchmark.invalid-search", map[string]any{"Value": raw}))
	}
}

// applyRagBenchOnlineBaseline 处理在线基准的基线：--baseline 把本次报告写回基线；--no-baseline
// 跳过比较；默认按容差与基线比较，指标退化时返回错误。启用 LLM 重排时结果不确定，基线文件只写
// 不比较；数据集指纹（数据集、规模、评估深度、检索路、重排开关）不一致时同样跳过并告警。
func applyRagBenchOnlineBaseline(v *viper.Viper, info rag.DatasetInfo, topK int, report rag.OnlineReport) error {
	refresh := v.GetBool("baseline")
	skip := v.GetBool("no-baseline")
	if refresh && skip {
		return errors.New(translate.T("cli.benchmark.baseline-conflict", nil))
	}
	if skip {
		return nil
	}
	path := strings.TrimSpace(v.GetString("baseline-file"))
	if path == "" {
		path = rag.OnlineBaselinePath(info.Name, report.SearchPath)
	}
	if report.Rerank {
		pterm.Warning.Println(translate.T("cli.benchmark.online-baseline-rerank", map[string]any{"Path": path}))
		return nil
	}
	if refresh {
		if err := rag.SaveOnlineBaseline(path, rag.NewOnlineBaseline(info, topK, report)); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.online-baseline-written", map[string]any{"Path": path}))
		return nil
	}
	base, err := rag.LoadOnlineBaseline(path)
	if err != nil {
		return err
	}
	diffs, comparable := rag.CompareOnlineBaseline(base, info, topK, report)
	if !comparable {
		pterm.Warning.Println(translate.T("cli.benchmark.online-baseline-incomparable", map[string]any{"Path": path}))
		return nil
	}
	if len(diffs) > 0 {
		for _, diff := range diffs {
			pterm.Error.Println(translate.T("cli.benchmark.online-diff."+string(diff.Kind), map[string]any{
				"Mode":     diff.Mode,
				"K":        diff.TopK,
				"Current":  formatBenchmarkRate(diff.Current),
				"Baseline": formatBenchmarkRate(diff.Baseline),
			}))
		}
		return errors.New(translate.T("cli.benchmark.online-baseline-regressed", map[string]any{"Path": path}))
	}
	pterm.Success.Println(translate.T("cli.benchmark.online-baseline-passed", map[string]any{"Path": path}))
	return nil
}

// registerBenchmarkTopKFlag 注册检索评估的截断深度 flag（两个子命令共用），默认值与
// 基准包的评估默认值一致。
func registerBenchmarkTopKFlag(cmd *cobra.Command, prefix string) {
	cmd.Flags().Int("top-k", rag.DefaultTopK, "flag."+prefix+".top-k")
}

// benchmarkTopK 读取并校验检索评估深度：必须为正数，否则指标口径无意义。
func benchmarkTopK(v *viper.Viper) (int, error) {
	topK := v.GetInt("top-k")
	if topK <= 0 {
		return 0, errors.New(translate.T("cli.benchmark.invalid-top-k", map[string]any{"Value": topK}))
	}
	return topK, nil
}

// registerBenchmarkDatasetFlags 注册数据集获取与报告输出的共享 flag。
func registerBenchmarkDatasetFlags(cmd *cobra.Command, prefix string) {
	flags := cmd.Flags()
	flags.String("dataset", rag.DefaultDataset, "flag."+prefix+".dataset")
	flags.String("dir", "", "flag."+prefix+".dir")
	flags.String("scale", string(rag.ScaleSmall), "flag."+prefix+".scale")
	flags.String("cache-dir", "", "flag."+prefix+".cache-dir")
	flags.String("base-url", rag.DefaultBaseURL, "flag."+prefix+".base-url")
	flags.Bool("no-download", false, "flag."+prefix+".no-download")
	flags.Bool("prepare-only", false, "flag."+prefix+".prepare-only")
	flags.String("out", "", "flag."+prefix+".out")
}

// benchmarkAcquireOptions 从 viper 收集数据集获取选项、档位、报告输出路径与仅准备数据的开关。
func benchmarkAcquireOptions(v *viper.Viper) (rag.AcquireOptions, rag.Scale, string, bool, error) {
	dataset := v.GetString("dataset")
	dir := v.GetString("dir")
	cacheDir := v.GetString("cache-dir")
	baseURL := v.GetString("base-url")
	noDownload := v.GetBool("no-download")
	prepareOnly := v.GetBool("prepare-only")
	outPath := v.GetString("out")
	rawScale := v.GetString("scale")
	scale, err := rag.ParseScale(rawScale)
	if err != nil {
		return rag.AcquireOptions{}, "", "", false, errors.New(translate.T("cli.benchmark.invalid-scale", map[string]any{
			"Value": rawScale,
			"Err":   err,
		}))
	}
	return rag.AcquireOptions{
		Dataset:    dataset,
		Dir:        dir,
		CacheDir:   cacheDir,
		BaseURL:    baseURL,
		NoDownload: noDownload,
	}, scale, outPath, prepareOnly, nil
}

// printAcquiredDataset 输出数据集获取结果（不依赖裁剪规模，供 --prepare-only 使用）。
func printAcquiredDataset(source rag.DatasetSource, ds rag.Dataset) {
	pterm.Success.Println(translate.T("cli.benchmark.dataset-ready", map[string]any{
		"Docs":    len(ds.Documents),
		"Queries": len(ds.Queries),
		"Source":  string(source.Source),
		"Dir":     source.Dir,
	}))
}

// benchmarkDatasetName 推导报告中的数据集名称：本地目录取目录名，否则取 --dataset。
func benchmarkDatasetName(acquire rag.AcquireOptions, source rag.DatasetSource) string {
	if dir := strings.TrimSpace(acquire.Dir); dir != "" {
		return filepath.Base(dir)
	}
	if name := strings.TrimSpace(acquire.Dataset); name != "" {
		return name
	}
	return filepath.Base(source.Dir)
}

// benchmarkDatasetInfo 组装报告中的数据集与裁剪规模。
func benchmarkDatasetInfo(acquire rag.AcquireOptions, source rag.DatasetSource,
	scale rag.Scale, stats rag.SubsetStats) rag.DatasetInfo {
	return rag.DatasetInfo{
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

// printBenchmarkDataset 输出数据集来源与裁剪规模。
func printBenchmarkDataset(acquire rag.AcquireOptions, source rag.DatasetSource,
	scale rag.Scale, stats rag.SubsetStats) {
	pterm.Info.Println(translate.T("cli.benchmark.dataset-ready", map[string]any{
		"Docs":    stats.TotalDocs,
		"Queries": stats.TotalQueries,
		"Source":  string(source.Source),
		"Dir":     source.Dir,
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

// printBenchmarkOfflineTable 输出离线各切片模式的汇总指标。
func printBenchmarkOfflineTable(rows []rag.ModeSummary) {
	data := [][]string{{
		translate.T("cli.benchmark.col.mode", nil),
		translate.T("cli.benchmark.col.docs", nil),
		translate.T("cli.benchmark.col.chunks", nil),
		translate.T("cli.benchmark.col.queries", nil),
		translate.T("cli.benchmark.col.top-k", nil),
		translate.T("cli.benchmark.col.recall", nil),
		translate.T("cli.benchmark.col.mrr", nil),
		translate.T("cli.benchmark.col.ndcg", nil),
		translate.T("cli.benchmark.col.precision", nil),
		translate.T("cli.benchmark.col.structure", nil),
		translate.T("cli.benchmark.col.noise", nil),
		translate.T("cli.benchmark.col.too-short", nil),
		translate.T("cli.benchmark.col.too-long", nil),
		translate.T("cli.benchmark.col.zero-relevance", nil),
	}}
	for _, row := range rows {
		data = append(data, []string{
			row.Mode,
			strconv.Itoa(row.Documents),
			strconv.Itoa(row.Chunks),
			strconv.Itoa(row.Queries),
			strconv.Itoa(row.TopK),
			formatBenchmarkRate(row.RecallAtK),
			formatBenchmarkRate(row.MRRAtK),
			formatBenchmarkRate(row.NDCGAtK),
			formatBenchmarkRate(row.PrecisionAtK),
			formatBenchmarkRate(row.StructureFidelity),
			formatBenchmarkRate(row.NoiseClearance),
			formatBenchmarkRate(row.TooShortRate),
			formatBenchmarkRate(row.TooLongRate),
			formatBenchmarkRate(row.ZeroRelevanceRate),
		})
	}
	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// printBenchmarkOnlineTable 以两列表输出在线评测结果；混合模式额外输出关键词路的贡献归因。
func printBenchmarkOnlineTable(report rag.OnlineReport) {
	rerank := translate.T("cli.benchmark.rerank-skipped", nil)
	if report.Rerank {
		rerank = translate.T("cli.benchmark.rerank-enabled", nil)
	}
	data := [][]string{
		{translate.T("cli.benchmark.col.tenant", nil), report.Tenant},
		{translate.T("cli.benchmark.col.chunk-mode", nil), report.ChunkMode},
		{translate.T("cli.benchmark.col.search-path", nil), report.SearchPath},
		{translate.T("cli.benchmark.col.rerank", nil), rerank},
		{translate.T("cli.benchmark.col.docs", nil), strconv.Itoa(report.Documents)},
		{translate.T("cli.benchmark.col.chunks", nil), strconv.Itoa(report.Chunks)},
		{translate.T("cli.benchmark.col.queries", nil), strconv.Itoa(report.Queries)},
		{translate.T("cli.benchmark.col.top-k", nil), strconv.Itoa(report.TopK)},
		{translate.T("cli.benchmark.col.recall", nil), formatBenchmarkRate(report.RecallAtK)},
		{translate.T("cli.benchmark.col.mrr", nil), formatBenchmarkRate(report.MRRAtK)},
		{translate.T("cli.benchmark.col.ndcg", nil), formatBenchmarkRate(report.NDCGAtK)},
		{translate.T("cli.benchmark.col.precision", nil), formatBenchmarkRate(report.PrecisionAtK)},
	}
	// 归因只在混合模式下统计（单路模式没有「另一路」可对比），避免打印无意义的全 0 行
	if report.SearchPath == string(config.RetrievalPathHybrid) {
		data = append(data,
			[]string{translate.T("cli.benchmark.col.keyword-coverage", nil), formatBenchmarkRate(report.KeywordCoverage)},
			[]string{translate.T("cli.benchmark.col.keyword-only", nil), strconv.Itoa(report.KeywordOnly)},
			[]string{translate.T("cli.benchmark.col.vector-only", nil), strconv.Itoa(report.VectorOnly)},
			[]string{translate.T("cli.benchmark.col.both", nil), strconv.Itoa(report.Both)},
		)
	}
	data = append(data, []string{translate.T("cli.benchmark.col.elapsed", nil), formatDuration(time.Duration(report.ElapsedMs) * time.Millisecond)})
	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// formatBenchmarkRate 把比率格式化为四位小数。
func formatBenchmarkRate(value float64) string {
	return strconv.FormatFloat(value, 'f', 4, 64)
}

// writeBenchmarkReport 在指定了 --out 时写入 JSON 报告。
func writeBenchmarkReport(path string, report rag.Report) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if err := rag.WriteReport(path, report); err != nil {
		return errors.Wrapf(err, "write benchmark report")
	}
	pterm.Success.Println(translate.T("cli.benchmark.report-written", map[string]any{"Path": path}))
	return nil
}

// benchmarkBytesProgress 把下载字节回调渲染为 pterm 进度条。
type benchmarkBytesProgress struct {
	// title 进度条标题（已本地化）
	title string
	// bar 进度条实例；总长度未知或创建失败时为 nil
	bar *pterm.ProgressbarPrinter
	// done 已上报的字节数，用于计算增量
	done int64
	// stopped 是否已停止，保证 stop 幂等
	stopped bool
}

// newBenchmarkBytesProgress 构造字节进度条，title 为已本地化的标题。
func newBenchmarkBytesProgress(title string) *benchmarkBytesProgress {
	return &benchmarkBytesProgress{title: title}
}

// update 按增量推进进度条；首次回调且总长度已知时创建进度条。
func (p *benchmarkBytesProgress) update(done, total int64) {
	if p.stopped {
		return
	}
	if p.bar == nil {
		if total <= 0 {
			return
		}
		bar, err := pterm.DefaultProgressbar.
			WithTotal(int(total)).
			WithTitle(p.title).
			WithShowCount(false).
			WithRemoveWhenDone(true).
			Start()
		if err != nil {
			return
		}
		p.bar = bar
	}
	if delta := done - p.done; delta > 0 {
		p.bar.Add(int(delta))
	}
	p.done = done
}

// stop 停止进度条（幂等）。
func (p *benchmarkBytesProgress) stop() {
	if p.stopped || p.bar == nil {
		p.stopped = true
		return
	}
	p.stopped = true
	_, _ = p.bar.Stop()
}

// benchmarkCountProgress 把按条数回调渲染为 pterm 进度条。
type benchmarkCountProgress struct {
	// bar 进度条实例；总数非正或创建失败时为 nil
	bar *pterm.ProgressbarPrinter
	// stopped 是否已停止，保证 stop 幂等
	stopped bool
}

// newBenchmarkCountProgress 按总数创建进度条；创建失败时降级为仅回调不渲染。
func newBenchmarkCountProgress(titleKey string, total int) *benchmarkCountProgress {
	if total <= 0 {
		return &benchmarkCountProgress{}
	}
	bar, err := pterm.DefaultProgressbar.
		WithTotal(total).
		WithTitle(translate.T(titleKey, nil)).
		WithRemoveWhenDone(true).
		WithShowCount(true).
		WithShowPercentage(true).
		Start()
	if err != nil {
		pterm.Error.Println(err.Error())
		return &benchmarkCountProgress{}
	}
	return &benchmarkCountProgress{bar: bar}
}

// update 推进一格进度（回调按条目单调递增）。
func (p *benchmarkCountProgress) update(_ int, _ int) {
	if p.stopped || p.bar == nil {
		return
	}
	p.bar.Add(1)
}

// stop 停止进度条（幂等）。
func (p *benchmarkCountProgress) stop() {
	if p.stopped {
		return
	}
	p.stopped = true
	if p.bar != nil {
		_, _ = p.bar.Stop()
	}
}

func init() {
	registerBenchmarkDatasetFlags(benchmarkRagOfflineCmd, "benchmark.rag-offline")
	registerBenchmarkDatasetFlags(benchmarkRagOnlineCmd, "benchmark.rag-online")
	registerBenchmarkTopKFlag(benchmarkRagOfflineCmd, "benchmark.rag-offline")
	registerBenchmarkTopKFlag(benchmarkRagOnlineCmd, "benchmark.rag-online")
	offlineFlags := benchmarkRagOfflineCmd.Flags()
	offlineFlags.Bool("baseline", false, "flag.benchmark.rag-offline.baseline")
	offlineFlags.String("baseline-file", rag.DefaultBaselinePath, "flag.benchmark.rag-offline.baseline-file")
	offlineFlags.Bool("no-baseline", false, "flag.benchmark.rag-offline.no-baseline")
	flags := benchmarkRagOnlineCmd.Flags()
	flags.String("tenant", "", "flag.benchmark.rag-online.tenant")
	flags.String("search", string(config.RetrievalPathHybrid), "flag.benchmark.rag-online.search")
	flags.Bool("no-rerank", false, "flag.benchmark.rag-online.no-rerank")
	flags.Bool("cleanup", false, "flag.benchmark.rag-online.cleanup")
	flags.Bool("baseline", false, "flag.benchmark.rag-online.baseline")
	flags.String("baseline-file", "", "flag.benchmark.rag-online.baseline-file")
	flags.Bool("no-baseline", false, "flag.benchmark.rag-online.no-baseline")
}
