// 本文件承载 RAG 端到端基准命令：rag e2e 复用数据集获取与裁剪，把语料导入知识库专用租户后执行
// 一次生产口径的检索，输出质量、上下文质量、成本、性能与稳定性指标（可选答案级评测），并与端到端
// 基线比较。需要配置文件、core 数据库与已启用的 AI 运行时。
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
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// ragCmd 是 RAG 端到端基准命令组。
var ragCmd = &cobra.Command{
	Use:   "rag",
	Short: "cmd.benchmark.rag.short",
	Long:  "cmd.benchmark.rag.long",
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

// ragE2ECmd 执行 RAG 端到端评测。
var ragE2ECmd = &cobra.Command{
	Use:     "e2e",
	Short:   "cmd.benchmark.rag.e2e.short",
	Long:    "cmd.benchmark.rag.e2e.long",
	Example: "cmd.benchmark.rag.e2e.example",
	RunE:    runBenchmarkRagE2E,
}

// runBenchmarkRagE2E 执行端到端评测：获取并裁剪数据集 → 导入知识库 → 检索评估（可选答案级）→
// 输出表格、可选报告与基线比较。
func runBenchmarkRagE2E(cmd *cobra.Command, _ []string) error {
	ctx, i := cmdToolBox(cmd)
	v := provider.MustInvokeViper(i)
	acquireOpts, scale, outPath, prepareOnly, err := benchmarkAcquireOptions(v)
	if err != nil {
		return err
	}
	tenant := v.GetString("tenant")
	rerank := v.GetBool("rerank")
	cleanup := v.GetBool("cleanup")
	topK := benchmarkTopK(v)
	warmup, err := benchmarkRagWarmup(v)
	if err != nil {
		return err
	}
	reuseIndex := v.GetBool("reuse-index")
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
	queryProgress := newBenchmarkCountProgress("cli.benchmark.query-progress", queryTotal)
	e2e, err := rag.Evaluate(ctx, corpus.IndexDeps{
		Core:      core,
		Knowledge: comps.Knowledge,
		Retriever: comps.Retriever,
		Params:    comps.Params,
		Chat:      chat,
	}, prepared, info, rag.Options{
		Dataset:    dataset,
		Scale:      string(scale),
		Tenant:     tenant,
		TopK:       topK,
		Rerank:     rerank,
		Warmup:     warmup,
		ReuseIndex: reuseIndex,
		Answer:     answer,
	}, importProgress.update, queryProgress.update)
	importProgress.stop()
	queryProgress.stop()
	if err != nil {
		return err
	}
	printBenchmarkRagE2EIndexSource(e2e, reuseIndex)
	printBenchmarkRagE2EHeader(e2e)
	printBenchmarkRagE2ETable(e2e)

	if cleanup {
		if err := corpus.CleanupTenant(ctx, core, e2e.Tenant); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.cleanup-done", map[string]any{"Tenant": e2e.Tenant}))
	}
	if err := applyRagE2EBaseline(v, info, e2e); err != nil {
		return err
	}
	return writeBenchmarkReport(outPath, e2e)
}

// benchmarkRagWarmup 读取并校验预热条数：必须为非负整数。
func benchmarkRagWarmup(v *viper.Viper) (int, error) {
	warmup := v.GetInt("warmup")
	if warmup < 0 {
		return 0, errors.New(translate.T("cli.benchmark.rag-invalid-warmup", map[string]any{"Value": warmup}))
	}
	return warmup, nil
}

// applyRagE2EBaseline 处理端到端基线：--baseline 把本次报告写回基线；--no-baseline 跳过比较；
// 默认与基线比较，质量低于下限或成本高于上限时返回错误。启用 LLM 重排时质量与顺序不确定，
// 只落盘不比较。
func applyRagE2EBaseline(v *viper.Viper, info corpus.DatasetInfo, report rag.Report) error {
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
		path = rag.BaselinePath(info.Name, info.Scale)
	}
	if report.Rerank {
		if !refresh {
			pterm.Warning.Println(translate.T("cli.benchmark.rag-baseline-rerank", map[string]any{"Path": path}))
			return nil
		}
		if err := rag.SaveBaseline(path, rag.NewBaseline(info, report)); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.rag-baseline-written", map[string]any{"Path": path}))
		pterm.Warning.Println(translate.T("cli.benchmark.rag-baseline-rerank", map[string]any{"Path": path}))
		return nil
	}
	if refresh {
		if err := rag.SaveBaseline(path, rag.NewBaseline(info, report)); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.rag-baseline-written", map[string]any{"Path": path}))
		return nil
	}
	baseline, err := rag.LoadBaseline(path)
	if err != nil {
		return err
	}
	diffs, comparable := rag.CompareBaseline(baseline, info, report)
	if !comparable {
		pterm.Warning.Println(translate.T("cli.benchmark.rag-baseline-incomparable", map[string]any{"Path": path}))
		return nil
	}
	if len(diffs) > 0 {
		for _, diff := range diffs {
			pterm.Error.Println(translate.T("cli.benchmark.rag-diff."+string(diff.Kind), map[string]any{
				"K":        diff.TopK,
				"Current":  formatBenchmarkRate(diff.Current),
				"Baseline": formatBenchmarkRate(diff.Baseline),
			}))
		}
		return errors.New(translate.T("cli.benchmark.rag-baseline-regressed", map[string]any{"Path": path}))
	}
	pterm.Success.Println(translate.T("cli.benchmark.rag-baseline-passed", map[string]any{"Path": path}))
	return nil
}

// printBenchmarkRagE2EIndexSource 在请求复用索引时说明本次是复用还是重建，避免把「跳过导入」
// 误读为「索引未变化」。
func printBenchmarkRagE2EIndexSource(report rag.Report, requested bool) {
	if !requested {
		return
	}
	if report.Index.Reused {
		pterm.Info.Println(translate.T("cli.benchmark.rag-index-reused", map[string]any{"Tenant": report.Tenant}))
		return
	}
	pterm.Info.Println(translate.T("cli.benchmark.rag-index-rebuilt", nil))
}

// printBenchmarkRagE2EHeader 输出本次端到端评测的口径与索引规模。
func printBenchmarkRagE2EHeader(report rag.Report) {
	rerank := translate.T("cli.benchmark.rerank-skipped", nil)
	if report.Rerank {
		rerank = translate.T("cli.benchmark.rerank-enabled", nil)
	}
	answer := translate.T("cli.benchmark.answer-skipped", nil)
	if report.Answer {
		answer = translate.T("cli.benchmark.answer-enabled", nil)
	}
	pterm.Info.Println(translate.T("cli.benchmark.rag-header", map[string]any{
		"Tenant":    report.Tenant,
		"ChunkMode": report.ChunkMode,
		"Rerank":    rerank,
		"Answer":    answer,
		"TopK":      report.TopK,
		"Docs":      report.Index.Documents,
		"Chunks":    report.Index.Chunks,
		"Tokens":    report.Index.ContentTokens,
		"Elapsed":   formatDuration(time.Duration(report.Index.ElapsedMs) * time.Millisecond),
	}))
}

// printBenchmarkRagE2ETable 以「指标 × 值」两列输出端到端结果，分质量、答案级、成本、性能、
// 稳定性五段；答案级分段只在启用答案级评测时输出。
func printBenchmarkRagE2ETable(report rag.Report) {
	data := [][]string{{
		translate.T("cli.benchmark.metric.title", nil),
		translate.T("cli.benchmark.metric.value", nil),
	}}
	group := func(key string) {
		data = append(data, []string{translate.T("cli.benchmark.group."+key, nil), ""})
	}
	metric := func(key string, value float64) {
		data = append(data, []string{
			translate.T("cli.benchmark.metric."+key, nil),
			formatRagMetric(value),
		})
	}

	group("quality")
	metric("recall", report.Quality.RecallAtK)
	metric("precision", report.Quality.PrecisionAtK)
	metric("mrr", report.Quality.MRRAtK)
	metric("ndcg", report.Quality.NDCGAtK)
	metric("map", report.Quality.MAPAtK)
	metric("hit-rate", report.Quality.HitRateAtK)
	metric("zero-relevance", report.Quality.ZeroRelevanceRate)
	metric("distinct-docs", report.Quality.DistinctDocsAtK)
	metric("context-precision", report.Quality.ContextPrecision)
	metric("noise-ratio", report.Quality.NoiseRatio)
	metric("evidence-presence", report.Quality.EvidencePresenceRate)
	metric("truncation-rate", report.Quality.TruncationRate)
	metric("payload-trim-rate", report.Quality.PayloadTrimRate)
	metric("low-confidence", report.Quality.LowConfidenceRate)
	metric("empty-result", report.Quality.EmptyResultRate)

	// 答案级指标只在启用答案级评测时输出：未启用时这些值恒为 0，打印出来只会误导
	if report.Answer {
		group("answer")
		metric("answer-accuracy", report.Quality.AnswerAccuracy)
		metric("answer-prompt-tokens", report.Cost.AnswerPromptTokensPerQuery)
		metric("answer-completion-tokens", report.Cost.AnswerCompletionTokensPerQuery)
		metric("answer-p95", report.Performance.AnswerMs.P95Ms)
		metric("answer-errors", float64(report.Health.AnswerErrors))
	}

	group("cost")
	metric("embed-tokens", report.Cost.EmbedTokensPerQuery)
	metric("content-tokens", report.Cost.ContentTokensPerQuery)
	metric("payload-tokens", report.Cost.PayloadTokensPerQuery)
	metric("payload-bytes", report.Cost.PayloadBytesPerQuery)
	metric("gold-doc-tokens", report.Cost.GoldDocTokensPerQuery)
	metric("rerank-calls", report.Cost.RerankCallsPerQuery)
	metric("rerank-prompt-tokens", report.Cost.RerankPromptTokensPerQuery)
	metric("rerank-completion-tokens", report.Cost.RerankCompletionTokensPerQuery)
	metric("model-tokens", report.Cost.ModelTokensPerQuery)
	metric("content-p50", report.Cost.ContentTokensP50)
	metric("content-p95", report.Cost.ContentTokensP95)
	metric("content-max", report.Cost.ContentTokensMax)
	metric("payload-p95", report.Cost.PayloadTokensP95)

	group("perf")
	metric("retrieve-mean", report.Performance.RetrieveMs.MeanMs)
	metric("retrieve-p50", report.Performance.RetrieveMs.P50Ms)
	metric("retrieve-p95", report.Performance.RetrieveMs.P95Ms)
	metric("embed-mean", report.Performance.EmbedMs.MeanMs)
	metric("vector-p95", report.Performance.VectorMs.P95Ms)
	metric("keyword-p95", report.Performance.KeywordMs.P95Ms)
	metric("rerank-p95", report.Performance.RerankMs.P95Ms)
	metric("queries-per-second", report.Performance.QueriesPerSecond)

	group("health")
	metric("errors", float64(report.Health.Errors))
	metric("rerank-fallback-rate", report.Health.RerankFallbackRate)
	metric("rerank-skipped-rate", report.Health.RerankSkippedRate)
	metric("rerank-token-estimated", float64(report.Health.RerankTokenEstimatedQueries))

	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// formatRagMetric 把一个指标值格式化为两位小数。
func formatRagMetric(value float64) string {
	return strconv.FormatFloat(value, 'f', 2, 64)
}

func init() {
	registerBenchmarkDatasetFlags(ragE2ECmd, "benchmark.rag.e2e")
	registerBenchmarkTopKFlag(ragE2ECmd, "benchmark.rag.e2e")
	flags := ragE2ECmd.Flags()
	flags.String("tenant", "", "flag.benchmark.rag.e2e.tenant")
	flags.Int("warmup", 1, "flag.benchmark.rag.e2e.warmup")
	flags.Bool("rerank", false, "flag.benchmark.rag.e2e.rerank")
	flags.Bool("cleanup", false, "flag.benchmark.rag.e2e.cleanup")
	flags.Bool("reuse-index", false, "flag.benchmark.rag.e2e.reuse-index")
	flags.Bool("answer", false, "flag.benchmark.rag.e2e.answer")
	flags.Bool("baseline", false, "flag.benchmark.rag.e2e.baseline")
	flags.String("baseline-file", "", "flag.benchmark.rag.e2e.baseline-file")
	flags.Bool("no-baseline", false, "flag.benchmark.rag.e2e.no-baseline")
	ragCmd.AddCommand(ragE2ECmd)
}
