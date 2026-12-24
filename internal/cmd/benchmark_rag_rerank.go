// 本文件承载重排基准命令：rag rerank 在同一份索引、同一组查询与同一 topK 下依次执行选定的
// 排序模式（rrf / llm / rrf-then-llm），逐模式输出质量、成本、性能与稳定性指标，并按
// 「数据集 / 规模 / 排序模式」落盘与比较基线。
package cmd

import (
	// 标准库
	"strings"
	"time"

	// 第三方
	"github.com/pterm/pterm"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/app/provider"
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// ragRerankCmd 执行重排基准：同一索引上对比五种排序模式。
var ragRerankCmd = &cobra.Command{
	Use:     "rerank",
	Short:   "cmd.benchmark.rag.rerank.short",
	Long:    "cmd.benchmark.rag.rerank.long",
	Example: "cmd.benchmark.rag.rerank.example",
	RunE:    runBenchmarkRagRerank,
}

// runBenchmarkRagRerank 执行重排基准：解析排序模式 → 获取并裁剪数据集 → 校验模型档位 →
// 导入索引（或复用）→ 逐模式评测 → 输出对比表、可选报告与逐模式基线比较。
func runBenchmarkRagRerank(cmd *cobra.Command, _ []string) error {
	ctx, i := cmdToolBox(cmd)
	v := provider.MustInvokeViper(i)
	acquireOpts, scale, outPath, prepareOnly, err := benchmarkAcquireOptions(v)
	if err != nil {
		return err
	}
	arms, err := benchmarkRerankArms(v)
	if err != nil {
		return err
	}
	if strings.TrimSpace(v.GetString("baseline-file")) != "" && len(arms) > 1 {
		return errors.New(translate.T("cli.benchmark.rerank-baseline-single-file", nil))
	}
	tenant := v.GetString("tenant")
	cleanup := v.GetBool("cleanup")
	topK := benchmarkTopK(v)
	warmup, err := benchmarkRagWarmup(v)
	if err != nil {
		return err
	}
	prepareIndex := v.GetBool("prepare-index")
	answer := v.GetBool("answer")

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
	if err := ensureRerankModels(comps.Retriever, arms); err != nil {
		return err
	}
	core := provider.MustInvokeCoreDatabase(i)
	// 答案级评测复用重排所在的模型档位：同一档位才能把差异归因到检索口径而不是换模型
	var chat llmaccess.ChatGenerator
	if answer {
		chat, err = comps.Retriever.FlashChat()
		if err != nil {
			return err
		}
		if chat == nil {
			return errors.New(translate.T("cli.benchmark.rag-answer-unavailable", nil))
		}
	}

	prepared, stats, err := corpus.Subset(ds, scale)
	if err != nil {
		return err
	}
	printBenchmarkDataset(acquireOpts, source, scale, stats)

	info := benchmarkDatasetInfo(acquireOpts, source, scale, stats)
	dataset := benchmarkDatasetName(acquireOpts, source)
	queryTotal := len(prepared.Queries) - warmup
	if queryTotal < 0 {
		queryTotal = 0
	}
	importProgress := newBenchmarkCountProgress("cli.benchmark.import-progress", len(prepared.Documents))
	queryProgress := newBenchmarkCountProgress("cli.benchmark.query-progress", queryTotal*len(arms))
	deps := corpus.IndexDeps{
		Core:      core,
		Knowledge: comps.Knowledge,
		Retriever: comps.Retriever,
		Params:    comps.Params,
		Chat:      chat,
	}
	ragOptions := rag.Options{
		Dataset: dataset,
		Scale:   scale,
		Tenant:  tenant,
		TopK:    topK,
		Warmup:  warmup,
		Answer:  answer,
	}
	if prepareIndex {
		stats, resolvedTenant, err := rag.Prepare(ctx, deps, prepared, ragOptions, importProgress.update)
		importProgress.stop()
		if err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.index-prepared", map[string]any{
			"Tenant":    resolvedTenant,
			"Documents": stats.Documents,
			"Chunks":    stats.Chunks,
			"ElapsedMs": stats.ElapsedMs,
		}))
		return nil
	}
	report, err := rag.EvaluateRerank(ctx, deps, prepared, info, ragOptions, arms, queryProgress.update)
	importProgress.stop()
	queryProgress.stop()
	if err != nil {
		return benchmarkIndexError(err, dataset, scale)
	}
	printBenchmarkIndexSource(report.Tenant)
	printBenchmarkRagRerankHeader(report, arms)
	printBenchmarkRagRerankComparison(report)
	for _, arm := range report.Rankings {
		printBenchmarkRerankArmDetail(report, arm)
	}

	if cleanup {
		if err := corpus.CleanupTenant(ctx, core, report.Tenant); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.cleanup-done", map[string]any{"Tenant": report.Tenant}))
	}
	if err := applyRerankBaseline(v, info, report); err != nil {
		return err
	}
	return writeBenchmarkReport(outPath, report)
}

// benchmarkRerankArms 解析 --rerank：all（或空值）表示两个臂全跑，否则按逗号分隔取 off / on；
// 重复取值去重并保持声明顺序。非法取值以本地化错误拒绝，不执行任何导入。
func benchmarkRerankArms(v *viper.Viper) ([]bool, error) {
	raw := strings.TrimSpace(v.GetString("rerank"))
	if raw == "" || strings.EqualFold(raw, "all") {
		return allRerankArms(), nil
	}
	seen := make(map[bool]bool, 2)
	out := make([]bool, 0, 2)
	for _, part := range strings.Split(raw, ",") {
		value := strings.ToLower(strings.TrimSpace(part))
		if value == "" {
			continue
		}
		var arm bool
		switch value {
		case "off":
			arm = false
		case "on":
			arm = true
		default:
			return nil, errors.New(translate.T("cli.benchmark.rerank-invalid-arm", map[string]any{
				"Value": part,
				"Err":   strings.Join([]string{"off", "on"}, ", "),
			}))
		}
		if seen[arm] {
			continue
		}
		seen[arm] = true
		out = append(out, arm)
	}
	if len(out) == 0 {
		return nil, errors.New(translate.T("cli.benchmark.rerank-invalid-arm", map[string]any{
			"Value": raw,
			"Err":   translate.T("cli.benchmark.rerank-empty-arm", nil),
		}))
	}
	return out, nil
}

// allRerankArms 返回全部基准臂（先关闭、后开启精细重排）。
func allRerankArms() []bool {
	return []bool{false, true}
}

// rerankArmLabel 返回臂的本地化展示名。
func rerankArmLabel(fineRerank bool) string {
	if fineRerank {
		return translate.T("cli.benchmark.arm.on", nil)
	}
	return translate.T("cli.benchmark.arm.off", nil)
}

// ensureRerankModels 校验所选臂的模型档位可用性：包含开启精细重排的臂时要求 flash 档位可用，
// 缺失时在导入前终止，避免把「全部回落融合排序」的结果当成该臂的真实指标。
func ensureRerankModels(retriever *knowledge.Retriever, arms []bool) error {
	needsChat := false
	for _, arm := range arms {
		needsChat = needsChat || arm
	}
	if needsChat {
		if _, err := retriever.FlashChat(); err != nil {
			return errors.New(translate.T("cli.benchmark.rerank-llm-unavailable", map[string]any{"Err": err}))
		}
	}
	return nil
}

// printBenchmarkRagRerankHeader 输出本次重排基准的口径与索引规模。
func printBenchmarkRagRerankHeader(report rag.RerankReport, arms []bool) {
	modes := make([]string, 0, len(arms))
	for _, arm := range arms {
		modes = append(modes, rerankArmLabel(arm))
	}
	answer := translate.T("cli.benchmark.answer-skipped", nil)
	if report.Answer {
		answer = translate.T("cli.benchmark.answer-enabled", nil)
	}
	pterm.Info.Println(translate.T("cli.benchmark.rerank-header", map[string]any{
		"Tenant":    report.Tenant,
		"ChunkMode": report.ChunkMode,
		"Rankings":  strings.Join(modes, ", "),
		"Answer":    answer,
		"TopK":      report.TopK,
		"Docs":      report.Index.Documents,
		"Chunks":    report.Index.Chunks,
		"Tokens":    report.Index.ContentTokens,
		"Elapsed":   formatDuration(time.Duration(report.Index.ElapsedMs) * time.Millisecond),
	}))
}

// printBenchmarkRagRerankComparison 以「指标 × 排序模式」输出跨模式对比表：只列最能体现排序
// 模式差异的指标（检索质量、注入成本、重排成本与耗时），完整指标在逐模式明细表中给出。
func printBenchmarkRagRerankComparison(report rag.RerankReport) {
	header := []string{translate.T("cli.benchmark.metric.title", nil)}
	for _, arm := range report.Rankings {
		header = append(header, rerankArmLabel(arm.FineRerank))
	}
	data := [][]string{header}
	row := func(key string, valueOf func(rag.RerankArmReport) float64) {
		values := []string{translate.T("cli.benchmark.metric."+key, nil)}
		for _, ranking := range report.Rankings {
			values = append(values, formatRagMetric(valueOf(ranking)))
		}
		data = append(data, values)
	}
	row("recall", func(r rag.RerankArmReport) float64 { return r.Quality.RecallAtK })
	row("precision", func(r rag.RerankArmReport) float64 { return r.Quality.PrecisionAtK })
	row("mrr", func(r rag.RerankArmReport) float64 { return r.Quality.MRRAtK })
	row("ndcg", func(r rag.RerankArmReport) float64 { return r.Quality.NDCGAtK })
	row("map", func(r rag.RerankArmReport) float64 { return r.Quality.MAPAtK })
	row("zero-relevance", func(r rag.RerankArmReport) float64 { return r.Quality.ZeroRelevanceRate })
	row("context-precision", func(r rag.RerankArmReport) float64 { return r.Quality.ContextPrecision })
	row("noise-ratio", func(r rag.RerankArmReport) float64 { return r.Quality.NoiseRatio })
	row("content-tokens", func(r rag.RerankArmReport) float64 { return r.Cost.ContentTokensPerQuery })
	row("model-tokens", func(r rag.RerankArmReport) float64 { return r.Cost.ModelTokensPerQuery })
	row("rerank-calls", func(r rag.RerankArmReport) float64 { return r.Cost.RerankCallsPerQuery })
	row("retrieval-topk-mean", func(r rag.RerankArmReport) float64 { return r.RetrievalTopK.Mean })
	row("retrieve-p95", func(r rag.RerankArmReport) float64 { return r.Performance.RetrieveMs.P95Ms })
	row("errors", func(r rag.RerankArmReport) float64 { return float64(r.Health.Errors) })
	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// printBenchmarkRankingDetail 输出单一排序模式的完整指标明细（分组与端到端基准一致）。
func printBenchmarkRerankArmDetail(report rag.RerankReport, arm rag.RerankArmReport) {
	pterm.Info.Println(translate.T("cli.benchmark.rerank-detail", map[string]any{
		"Arm": rerankArmLabel(arm.FineRerank),
	}))
	printRagMetricsTable(arm.Metrics, report.Answer)
}

// applyRerankBaseline 逐臂处理基线：--baseline 把本次结果写回该臂的基线文件；--no-baseline
// 跳过比较；默认逐臂比较，质量低于下限或成本高于上限即返回错误。开启精细重排的臂有采样随机性，
// 落盘照常但比较降级为告警。
func applyRerankBaseline(v *viper.Viper, info corpus.DatasetInfo, report rag.RerankReport) error {
	refresh := v.GetBool("baseline")
	skip := v.GetBool("no-baseline")
	if refresh && skip {
		return errors.New(translate.T("cli.benchmark.baseline-conflict", nil))
	}
	if skip {
		return nil
	}
	explicit := strings.TrimSpace(v.GetString("baseline-file"))
	failed := 0
	for _, arm := range report.Rankings {
		path := explicit
		if path == "" {
			path = rag.RerankBaselinePath(info.Name, info.Scale, arm.FineRerank)
		}
		gateable := rag.RerankArmGateable(arm.FineRerank)
		if refresh {
			if err := rag.SaveRerankBaseline(path, rag.NewRerankBaseline(info, report, arm)); err != nil {
				return err
			}
			pterm.Success.Println(translate.T("cli.benchmark.rag-baseline-written", map[string]any{"Path": path}))
			if !gateable {
				pterm.Warning.Println(translate.T("cli.benchmark.rerank-baseline-nondeterministic", map[string]any{
					"Path": path,
					"Arm":  rerankArmLabel(arm.FineRerank),
				}))
			}
			continue
		}
		if !gateable {
			pterm.Warning.Println(translate.T("cli.benchmark.rerank-baseline-nondeterministic", map[string]any{
				"Path": path,
				"Arm":  rerankArmLabel(arm.FineRerank),
			}))
			continue
		}
		baseline, err := rag.LoadRerankBaseline(path)
		if err != nil {
			return err
		}
		diffs, comparable := rag.CompareRerankBaseline(baseline, info, report, arm)
		if !comparable {
			pterm.Warning.Println(translate.T("cli.benchmark.rerank-baseline-incomparable", map[string]any{
				"Path": path,
				"Arm":  rerankArmLabel(arm.FineRerank),
			}))
			continue
		}
		if len(diffs) > 0 {
			for _, diff := range diffs {
				pterm.Error.Println(translate.T("cli.benchmark.rag-diff."+string(diff.Kind), map[string]any{
					"K":        diff.TopK,
					"Current":  formatBenchmarkRate(diff.Current),
					"Baseline": formatBenchmarkRate(diff.Baseline),
				}))
			}
			failed++
			continue
		}
		pterm.Success.Println(translate.T("cli.benchmark.rerank-baseline-passed", map[string]any{
			"Path": path,
			"Arm":  rerankArmLabel(arm.FineRerank),
		}))
	}
	if failed > 0 {
		return errors.New(translate.T("cli.benchmark.rerank-baseline-regressed", map[string]any{"Count": failed}))
	}
	return nil
}

func init() {
	registerBenchmarkDatasetFlags(ragRerankCmd, "benchmark.rag.rerank", corpus.ScaleMedium)
	registerBenchmarkTopKFlag(ragRerankCmd, "benchmark.rag.rerank")
	flags := ragRerankCmd.Flags()
	flags.String("rerank", "off,on", "flag.benchmark.rag.rerank.rerank")
	flags.String("tenant", "", "flag.benchmark.rag.rerank.tenant")
	flags.Int("warmup", 1, "flag.benchmark.rag.rerank.warmup")
	flags.Bool("cleanup", false, "flag.benchmark.rag.rerank.cleanup")
	flags.Bool("prepare-index", false, "flag.benchmark.rag.rerank.prepare-index")
	flags.Bool("answer", false, "flag.benchmark.rag.rerank.answer")
	flags.Bool("baseline", false, "flag.benchmark.rag.rerank.baseline")
	flags.String("baseline-file", "", "flag.benchmark.rag.rerank.baseline-file")
	flags.Bool("no-baseline", false, "flag.benchmark.rag.rerank.no-baseline")
	ragCmd.AddCommand(ragRerankCmd)
}
