// 本文件承载切片基准命令组：chunking offline 执行不依赖数据库与配置文件的确定性切片质量评测，
// chunking online 复用 AI 运行时把 BEIR 语料导入知识库后按检索路评测同一份切片。两条链路共享
// 数据集获取、三档裁剪与报告输出参数。
package cmd

import (
	// 标准库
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
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/chunking"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// chunkingCmd 是切片基准命令组。
var chunkingCmd = &cobra.Command{
	Use:   "chunking",
	Short: "cmd.benchmark.chunking.short",
	Long:  "cmd.benchmark.chunking.long",
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

// chunkingOfflineCmd 执行离线确定性切片质量评测：不初始化依赖注入器，无需配置文件、数据库与模型。
var chunkingOfflineCmd = &cobra.Command{
	Use:         "offline",
	Short:       "cmd.benchmark.chunking.offline.short",
	Long:        "cmd.benchmark.chunking.offline.long",
	Example:     "cmd.benchmark.chunking.offline.example",
	Annotations: map[string]string{annotationSkipInjectorInit: "true"},
	RunE:        runBenchmarkChunkingOffline,
}

// chunkingOnlineCmd 执行在线切片检索评测：需要配置文件、core 数据库与已启用的 AI 运行时。
var chunkingOnlineCmd = &cobra.Command{
	Use:     "online",
	Short:   "cmd.benchmark.chunking.online.short",
	Long:    "cmd.benchmark.chunking.online.long",
	Example: "cmd.benchmark.chunking.online.example",
	RunE:    runBenchmarkChunkingOnline,
}

// runBenchmarkChunkingOffline 执行离线评测：获取数据集 → 按档位裁剪 → 确定性评测 → 输出表格与可选报告。
func runBenchmarkChunkingOffline(cmd *cobra.Command, _ []string) error {
	v, err := newFlagViper(cmd)
	if err != nil {
		return err
	}
	acquireOpts, scale, outPath, prepareOnly, err := benchmarkAcquireOptions(v)
	if err != nil {
		return err
	}
	topK := benchmarkTopK(v)
	ctx := cmd.Context()

	download := newBenchmarkBytesProgress(translate.T("cli.benchmark.download-title", nil))
	ds, source, err := corpus.Acquire(ctx, acquireOpts, download.update)
	download.stop()
	if err != nil {
		return err
	}
	printAcquiredDataset(source, ds)
	if prepareOnly {
		return nil
	}
	prepared, stats, err := corpus.Subset(ds, scale)
	if err != nil {
		return err
	}
	printBenchmarkDataset(acquireOpts, source, scale, stats)

	reports, err := chunking.EvaluateOffline(prepared, topK)
	if err != nil {
		return err
	}
	summaries := chunking.SummarizeModes(reports)
	printBenchmarkOfflineTable(summaries)
	info := benchmarkDatasetInfo(acquireOpts, source, scale, stats)
	// 报告先落盘再返回门禁错误：退化运行同样留下可汇总的产物
	gate, gateErr := applyChunkingOfflineBaseline(v, info, topK, summaries)
	report := chunking.Report{
		Dataset: info,
		Offline: &chunking.OfflineReport{Modes: summaries},
		Gate:    &gate,
	}
	if err := writeBenchmarkReport(outPath, report); err != nil {
		return err
	}
	return gateErr
}

// applyChunkingOfflineBaseline 处理离线切片基线并返回门禁结论：--baseline 把本次结果写回基线；
// --no-baseline 跳过比较；默认按容差与基线比较，指标劣化时返回错误（供 CI/本地门禁用）。数据集
// 指纹（名称、档位、规模、评估深度）与基线不一致时跳过比较并告警。
func applyChunkingOfflineBaseline(v *viper.Viper, info corpus.DatasetInfo, topK int,
	modes []chunking.ModeSummary) (corpus.Gate, error) {
	refresh := v.GetBool("baseline")
	skip := v.GetBool("no-baseline")
	if refresh && skip {
		return corpus.Gate{Status: corpus.GateUnknown}, errors.New(translate.T("cli.benchmark.baseline-conflict", nil))
	}
	path := strings.TrimSpace(v.GetString("baseline-file"))
	explicit := path != ""
	if path == "" {
		path = chunking.OfflineBaselinePath(info.Name, info.Scale)
	}
	gate := corpus.Gate{Status: corpus.GateSkipped, BaselinePath: path}
	if skip {
		return gate, nil
	}
	if refresh {
		if err := chunking.SaveOfflineBaseline(path, chunking.NewOfflineBaseline(info, topK, modes)); err != nil {
			return gate, err
		}
		gate.Status = corpus.GateRefreshed
		pterm.Success.Println(translate.T("cli.benchmark.baseline-written", map[string]any{"Path": path}))
		return gate, nil
	}
	base, err := chunking.LoadOfflineBaseline(path)
	if err != nil {
		// 未显式指定基线文件时，当前数据集与档位可能尚未建立基线：跳过比较并提示生成方式，
		// 不把「还没有这个口径的基线」当作运行失败。
		gate.Status = corpus.GateBaselineMissing
		if !explicit {
			pterm.Info.Println(translate.T("cli.benchmark.baseline-absent", map[string]any{"Path": path}))
			return gate, nil
		}
		return gate, err
	}
	diffs, comparable := chunking.CompareOfflineBaseline(base, info, topK, modes)
	gate.Comparable = comparable
	gate.Diffs = diffs
	if !comparable {
		gate.Status = corpus.GateIncomparable
		pterm.Warning.Println(translate.T("cli.benchmark.baseline-incomparable", map[string]any{"Path": path}))
		return gate, nil
	}
	if len(diffs) > 0 {
		gate.Status = corpus.GateRegressed
		for _, diff := range diffs {
			pterm.Error.Println(translate.T("cli.benchmark.baseline-diff."+string(diff.Kind), map[string]any{
				"Target":   diff.Target,
				"K":        diff.TopK,
				"Current":  formatBenchmarkRate(diff.Current),
				"Baseline": formatBenchmarkRate(diff.Baseline),
			}))
		}
		return gate, errors.New(translate.T("cli.benchmark.baseline-regressed", map[string]any{"Path": path}))
	}
	gate.Status = corpus.GatePassed
	pterm.Success.Println(translate.T("cli.benchmark.baseline-passed", map[string]any{"Path": path}))
	return gate, nil
}

// runBenchmarkChunkingOnline 执行在线切片检索评测：获取并裁剪数据集 → 导入知识库 → 真实检索评估 →
// 输出表格与可选报告。
func runBenchmarkChunkingOnline(cmd *cobra.Command, _ []string) error {
	ctx, i := cmdToolBox(cmd)
	v := provider.MustInvokeViper(i)
	acquireOpts, scale, outPath, prepareOnly, err := benchmarkAcquireOptions(v)
	if err != nil {
		return err
	}
	tenant := v.GetString("tenant")
	noRerank := v.GetBool("no-rerank")
	cleanup := v.GetBool("cleanup")
	topK := benchmarkTopK(v)
	paths, err := benchmarkSearchPaths(v)
	if err != nil {
		return err
	}

	// 数据获取先于 AI 依赖校验：--prepare-only 无需可用模型即可下载数据集
	download := newBenchmarkBytesProgress(translate.T("cli.benchmark.download-title", nil))
	ds, source, err := corpus.Acquire(ctx, acquireOpts, download.update)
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

	prepared, stats, err := corpus.Subset(ds, scale)
	if err != nil {
		return err
	}
	printBenchmarkDataset(acquireOpts, source, scale, stats)

	dataset := benchmarkDatasetName(acquireOpts, source)
	importProgress := newBenchmarkCountProgress("cli.benchmark.import-progress", len(prepared.Documents))
	queryProgress := newBenchmarkCountProgress("cli.benchmark.query-progress", len(prepared.Queries))
	// 导入前先创建进度条：长任务一开始就有进度反馈
	importProgress.start()
	online, err := chunking.EvaluateOnline(ctx, corpus.IndexDeps{
		Core:      core,
		Knowledge: comps.Knowledge,
		Retriever: comps.Retriever,
		Params:    comps.Params,
	}, prepared, chunking.OnlineOptions{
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
		if err := corpus.CleanupTenant(ctx, core, online.Tenant); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.cleanup-done", map[string]any{"Tenant": online.Tenant}))
	}
	info := benchmarkDatasetInfo(acquireOpts, source, scale, stats)
	// 报告先落盘再返回门禁错误：退化运行同样留下可汇总的产物
	gate, gateErr := applyChunkingOnlineBaseline(v, info, topK, online)
	report := chunking.Report{
		Dataset: info,
		Online:  &online,
		Gate:    &gate,
	}
	if err := writeBenchmarkReport(outPath, report); err != nil {
		return err
	}
	return gateErr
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

// applyChunkingOnlineBaseline 处理在线切片基线并返回门禁结论：--baseline 把本次报告写回基线；
// --no-baseline 跳过比较；默认按容差与基线比较，指标退化时返回错误。启用 LLM 重排时结果不确定，
// 基线比较降级为告警；指纹（数据集、规模、评估深度、检索路、重排开关）不一致时同样跳过并告警；
// 基线文件缺失且未显式指定时按「该口径尚无基线」跳过（门禁记为缺基线），显式指定的缺失仍报错。
func applyChunkingOnlineBaseline(v *viper.Viper, info corpus.DatasetInfo, topK int,
	report chunking.OnlineReport) (corpus.Gate, error) {
	refresh := v.GetBool("baseline")
	skip := v.GetBool("no-baseline")
	if refresh && skip {
		return corpus.Gate{Status: corpus.GateUnknown}, errors.New(translate.T("cli.benchmark.baseline-conflict", nil))
	}
	path := strings.TrimSpace(v.GetString("baseline-file"))
	explicit := path != ""
	if path == "" {
		path = chunking.OnlineBaselinePath(info.Name, report.SearchPath)
	}
	gate := corpus.Gate{Status: corpus.GateSkipped, BaselinePath: path}
	if skip {
		return gate, nil
	}
	if report.Rerank {
		gate.Status = corpus.GateObservationOnly
		pterm.Warning.Println(translate.T("cli.benchmark.online-baseline-rerank", map[string]any{"Path": path}))
		return gate, nil
	}
	if refresh {
		if err := chunking.SaveOnlineBaseline(path, chunking.NewOnlineBaseline(info, topK, report)); err != nil {
			return gate, err
		}
		gate.Status = corpus.GateRefreshed
		pterm.Success.Println(translate.T("cli.benchmark.online-baseline-written", map[string]any{"Path": path}))
		return gate, nil
	}
	base, err := chunking.LoadOnlineBaseline(path)
	if err != nil {
		gate.Status = corpus.GateBaselineMissing
		// 未显式指定基线文件时，当前数据集与检索路可能尚未建立基线：跳过比较并提示生成方式，
		// 不把「还没有这个口径的基线」当作运行失败。
		if !explicit {
			pterm.Info.Println(translate.T("cli.benchmark.online-baseline-absent", map[string]any{"Path": path}))
			return gate, nil
		}
		return gate, err
	}
	diffs, comparable := chunking.CompareOnlineBaseline(base, info, topK, report)
	gate.Comparable = comparable
	gate.Diffs = diffs
	if !comparable {
		gate.Status = corpus.GateIncomparable
		pterm.Warning.Println(translate.T("cli.benchmark.online-baseline-incomparable", map[string]any{"Path": path}))
		return gate, nil
	}
	if len(diffs) > 0 {
		gate.Status = corpus.GateRegressed
		for _, diff := range diffs {
			pterm.Error.Println(translate.T("cli.benchmark.online-diff."+string(diff.Kind), map[string]any{
				"Target":   diff.Target,
				"K":        diff.TopK,
				"Current":  formatBenchmarkRate(diff.Current),
				"Baseline": formatBenchmarkRate(diff.Baseline),
			}))
		}
		return gate, errors.New(translate.T("cli.benchmark.online-baseline-regressed", map[string]any{"Path": path}))
	}
	gate.Status = corpus.GatePassed
	pterm.Success.Println(translate.T("cli.benchmark.online-baseline-passed", map[string]any{"Path": path}))
	return gate, nil
}

// printBenchmarkOfflineTable 输出离线各切片模式的汇总指标。
func printBenchmarkOfflineTable(rows []chunking.ModeSummary) {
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
func printBenchmarkOnlineTable(report chunking.OnlineReport) {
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

func init() {
	registerBenchmarkDatasetFlags(chunkingOfflineCmd, "benchmark.chunking.offline", corpus.ScaleSmall)
	registerBenchmarkDatasetFlags(chunkingOnlineCmd, "benchmark.chunking.online", corpus.ScaleSmall)
	registerBenchmarkTopKFlag(chunkingOfflineCmd, "benchmark.chunking.offline")
	registerBenchmarkTopKFlag(chunkingOnlineCmd, "benchmark.chunking.online")
	offlineFlags := chunkingOfflineCmd.Flags()
	offlineFlags.Bool("baseline", false, "flag.benchmark.chunking.offline.baseline")
	offlineFlags.String("baseline-file", "", "flag.benchmark.chunking.offline.baseline-file")
	offlineFlags.Bool("no-baseline", false, "flag.benchmark.chunking.offline.no-baseline")
	flags := chunkingOnlineCmd.Flags()
	flags.String("tenant", "", "flag.benchmark.chunking.online.tenant")
	flags.String("search", string(config.RetrievalPathHybrid), "flag.benchmark.chunking.online.search")
	flags.Bool("no-rerank", false, "flag.benchmark.chunking.online.no-rerank")
	flags.Bool("cleanup", false, "flag.benchmark.chunking.online.cleanup")
	flags.Bool("baseline", false, "flag.benchmark.chunking.online.baseline")
	flags.String("baseline-file", "", "flag.benchmark.chunking.online.baseline-file")
	flags.Bool("no-baseline", false, "flag.benchmark.chunking.online.no-baseline")
	chunkingCmd.AddCommand(chunkingOfflineCmd)
	chunkingCmd.AddCommand(chunkingOnlineCmd)
}
