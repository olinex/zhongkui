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
	"zhongkuisec.com/zhongkui/internal/models"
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
	rewrite := v.GetBool("rewrite")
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
	// 查询改写同样声明使用 flash 档位：档位不可用时提前终止，避免把「全部回落原查询」当成该口径
	// 的真实指标
	if rewrite {
		if _, err := comps.Retriever.FlashChat(); err != nil {
			return errors.New(translate.T("cli.benchmark.rag-rewrite-unavailable", map[string]any{"Err": err}))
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
	embedding, err := benchmarkEmbeddingIdentity(rt.Snapshot())
	if err != nil {
		return err
	}
	deps := corpus.IndexDeps{
		Core:      core,
		Knowledge: comps.Knowledge,
		Retriever: comps.Retriever,
		Params:    comps.Params,
		Chat:      chat,
		Embedding: embedding,
	}
	ragOptions := rag.Options{
		Dataset:    dataset,
		Scale:      scale,
		Tenant:     tenant,
		TopK:       topK,
		FineRerank: rerank,
		Rewrite:    rewrite,
		Warmup:     warmup,
		Answer:     answer,
	}
	if prepareIndex {
		importProgress.start()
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
	e2e, err := rag.Evaluate(ctx, deps, prepared, info, ragOptions, queryProgress.update)
	importProgress.stop()
	queryProgress.stop()
	if err != nil {
		return benchmarkIndexError(err, dataset, scale)
	}
	printBenchmarkIndexSource(e2e.Tenant)
	printBenchmarkRagE2EHeader(e2e)
	printBenchmarkRagE2ETable(e2e)

	if cleanup {
		if err := corpus.CleanupTenant(ctx, core, e2e.Tenant); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.cleanup-done", map[string]any{"Tenant": e2e.Tenant}))
	}
	// 报告先落盘再返回门禁错误：退化时也要留下可供 HTML 汇总的产物
	gate, gateErr := applyRagE2EBaseline(v, info, e2e)
	e2e.Gate = &gate
	if err := writeBenchmarkReport(outPath, e2e); err != nil {
		return err
	}
	return gateErr
}

// benchmarkRagWarmup 读取并校验预热条数：必须为非负整数。
func benchmarkRagWarmup(v *viper.Viper) (int, error) {
	warmup := v.GetInt("warmup")
	if warmup < 0 {
		return 0, errors.New(translate.T("cli.benchmark.rag-invalid-warmup", map[string]any{"Value": warmup}))
	}
	return warmup, nil
}

// applyRagE2EBaseline 处理端到端基线并返回门禁结论：--baseline 把本次报告写回基线；--no-baseline
// 跳过比较；默认与基线比较，质量低于下限或成本高于上限时返回错误。启用精细重排时质量与顺序
// 不确定，只落盘不比较。调用方必须先写报告再返回门禁错误，否则退化运行不会留下报告。
func applyRagE2EBaseline(v *viper.Viper, info corpus.DatasetInfo, report rag.Report) (corpus.Gate, error) {
	refresh := v.GetBool("baseline")
	skip := v.GetBool("no-baseline")
	if refresh && skip {
		return corpus.Gate{Status: corpus.GateUnknown}, errors.New(translate.T("cli.benchmark.baseline-conflict", nil))
	}
	path := strings.TrimSpace(v.GetString("baseline-file"))
	if path == "" {
		path = rag.BaselinePath(info.Name, info.Scale)
	}
	gate := corpus.Gate{Status: corpus.GateSkipped, BaselinePath: path}
	if skip {
		return gate, nil
	}
	target := rag.TargetOfReport(report)
	if report.Profile.Retrieval.FineRerank {
		if !refresh {
			gate.Status = corpus.GateObservationOnly
			pterm.Warning.Println(translate.T("cli.benchmark.rag-baseline-rerank", map[string]any{"Path": path}))
			return gate, nil
		}
		if err := rag.SaveBaseline(path, rag.NewBaseline(info, report.Tenant, target)); err != nil {
			return gate, err
		}
		gate.Status = corpus.GateRefreshed
		pterm.Success.Println(translate.T("cli.benchmark.rag-baseline-written", map[string]any{"Path": path}))
		pterm.Warning.Println(translate.T("cli.benchmark.rag-baseline-rerank", map[string]any{"Path": path}))
		return gate, nil
	}
	if refresh {
		if err := rag.SaveBaseline(path, rag.NewBaseline(info, report.Tenant, target)); err != nil {
			return gate, err
		}
		gate.Status = corpus.GateRefreshed
		pterm.Success.Println(translate.T("cli.benchmark.rag-baseline-written", map[string]any{"Path": path}))
		return gate, nil
	}
	baseline, err := rag.LoadBaseline(path)
	if err != nil {
		gate.Status = corpus.GateBaselineMissing
		return gate, err
	}
	gate.BaselineGeneratedAt = baseline.GeneratedAt
	gate.BaselineBuild = baseline.Build
	diffs, comparable := rag.CompareBaseline(baseline, info, target)
	gate.Comparable = comparable
	gate.Diffs = diffs
	if !comparable {
		gate.Status = corpus.GateIncomparable
		pterm.Warning.Println(translate.T("cli.benchmark.rag-baseline-incomparable", map[string]any{"Path": path}))
		return gate, nil
	}
	if len(diffs) > 0 {
		gate.Status = corpus.GateRegressed
		for _, diff := range diffs {
			pterm.Error.Println(translate.T("cli.benchmark.rag-diff."+string(diff.Kind), map[string]any{
				"K":        diff.TopK,
				"Current":  formatBenchmarkRate(diff.Current),
				"Baseline": formatBenchmarkRate(diff.Baseline),
			}))
		}
		return gate, errors.New(translate.T("cli.benchmark.rag-baseline-regressed", map[string]any{"Path": path}))
	}
	gate.Status = corpus.GatePassed
	pterm.Success.Println(translate.T("cli.benchmark.rag-baseline-passed", map[string]any{"Path": path}))
	return gate, nil
}

// printBenchmarkIndexSource 说明本次评测复用了已就绪的基准索引：评测默认不再隐式导入与向量化，
// 端到端基准与重排基准共用同一口径。
func printBenchmarkIndexSource(tenant string) {
	pterm.Info.Println(translate.T("cli.benchmark.rag-index-reused", map[string]any{"Tenant": tenant}))
}

// printBenchmarkRagE2EHeader 输出本次端到端评测的口径与索引规模。
func printBenchmarkRagE2EHeader(report rag.Report) {
	rerank := translate.T("cli.benchmark.rerank-skipped", nil)
	if report.Profile.Retrieval.FineRerank {
		rerank = translate.T("cli.benchmark.rerank-enabled", nil)
	}
	rewrite := translate.T("cli.benchmark.rewrite-skipped", nil)
	if report.Profile.Retrieval.QueryRewrite {
		rewrite = translate.T("cli.benchmark.rewrite-enabled", nil)
	}
	answer := translate.T("cli.benchmark.answer-skipped", nil)
	if report.Answer {
		answer = translate.T("cli.benchmark.answer-enabled", nil)
	}
	pterm.Info.Println(translate.T("cli.benchmark.rag-header", map[string]any{
		"Tenant":    report.Tenant,
		"ChunkMode": report.Profile.Chunking.Mode,
		"Rerank":    rerank,
		"Rewrite":   rewrite,
		"Answer":    answer,
		"TopK":      report.TopK,
		"Docs":      report.Index.Documents,
		"Chunks":    report.Index.Chunks,
		"Tokens":    report.Index.ContentTokens,
		"Elapsed":   formatDuration(time.Duration(report.Index.ElapsedMs) * time.Millisecond),
	}))
}

// benchmarkEmbeddingIdentity 从 AI 运行时快照读取 embedding 档位的模型标识：模型名与向量维度一起
// 进入基线指纹，换模型后指标不再可比。AI 运行时启用时 embedding 档位必然可用，缺失即视为异常。
func benchmarkEmbeddingIdentity(snapshot *llmaccess.Snapshot) (corpus.EmbeddingIdentity, error) {
	cfg, err := snapshot.ModelConfig(models.SlotEmbedding)
	if err != nil {
		return corpus.EmbeddingIdentity{}, errors.Wrapf(err, "benchmark: embedding slot is not bound")
	}
	return corpus.EmbeddingIdentity{Name: cfg.Name, Model: cfg.Model, Dimensions: cfg.Dimensions}, nil
}

// printBenchmarkRagE2ETable 以「指标 × 值」两列输出端到端结果，分质量、答案级、成本、性能、
// 稳定性五段；答案级分段只在启用答案级评测时输出。
func printBenchmarkRagE2ETable(report rag.Report) {
	printRagMetricsTable(report.Metrics, report.Answer)
}

// printRagMetricsTable 以「指标 × 值」两列输出一次检索评测的指标：端到端基准与重排基准的
// 逐模式明细共用本渲染，保证同口径指标在两处展示一致。answer 为 true 时额外输出答案级分段。
func printRagMetricsTable(metrics rag.Metrics, answer bool) {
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
	metric("recall", metrics.Quality.Recall)
	metric("precision", metrics.Quality.Precision)
	metric("mrr", metrics.Quality.MRR)
	metric("ndcg", metrics.Quality.NDCG)
	metric("map", metrics.Quality.MAP)
	metric("hit-rate", metrics.Quality.HitRate)
	metric("zero-relevance", metrics.Quality.ZeroRelevanceRate)
	metric("distinct-docs", metrics.Quality.DistinctDocs)
	metric("context-precision", metrics.Quality.ContextPrecision)
	metric("noise-ratio", metrics.Quality.NoiseRatio)
	metric("evidence-presence", metrics.Quality.EvidencePresenceRate)
	metric("budget-omit-rate", metrics.Quality.BudgetOmitRate)
	metric("conflict-rate", metrics.Quality.ConflictRate)
	metric("payload-trim-rate", metrics.Quality.PayloadTrimRate)
	metric("low-confidence", metrics.Quality.LowConfidenceRate)
	metric("noise-flag", metrics.Quality.NoiseFlagRate)
	metric("noise-false-alarm", metrics.Quality.NoiseFlagFalseAlarmRate)
	metric("empty-result", metrics.Quality.EmptyResultRate)

	// 答案级指标只在启用答案级评测时输出：未启用时这些值恒为 0，打印出来只会误导
	if answer {
		group("answer")
		metric("answer-accuracy", metrics.Quality.AnswerAccuracy)
		metric("answer-prompt-tokens", metrics.Cost.AnswerPromptTokensPerQuery)
		metric("answer-completion-tokens", metrics.Cost.AnswerCompletionTokensPerQuery)
		metric("answer-p95", metrics.Performance.AnswerMs.P95Ms)
		metric("answer-errors", float64(metrics.Health.AnswerErrors))
	}

	group("cost")
	metric("embed-tokens", metrics.Cost.EmbedTokensPerQuery)
	metric("content-tokens", metrics.Cost.ContentTokensPerQuery)
	metric("payload-tokens", metrics.Cost.PayloadTokensPerQuery)
	metric("payload-bytes", metrics.Cost.PayloadBytesPerQuery)
	metric("gold-doc-tokens", metrics.Cost.GoldDocTokensPerQuery)
	metric("rerank-calls", metrics.Cost.RerankCallsPerQuery)
	metric("rerank-prompt-tokens", metrics.Cost.RerankPromptTokensPerQuery)
	metric("rerank-completion-tokens", metrics.Cost.RerankCompletionTokensPerQuery)
	metric("rewrite-calls", metrics.Cost.RewriteCallsPerQuery)
	metric("rewrite-prompt-tokens", metrics.Cost.RewritePromptTokensPerQuery)
	metric("rewrite-completion-tokens", metrics.Cost.RewriteCompletionTokensPerQuery)
	metric("model-tokens", metrics.Cost.ModelTokensPerQuery)
	metric("content-p50", metrics.Cost.ContentTokensP50)
	metric("content-p95", metrics.Cost.ContentTokensP95)
	metric("content-max", metrics.Cost.ContentTokensMax)
	metric("payload-p95", metrics.Cost.PayloadTokensP95)

	group("perf")
	metric("retrieval-topk-mean", metrics.RetrievalTopK.Mean)
	metric("retrieval-topk-p50", metrics.RetrievalTopK.P50)
	metric("retrieval-topk-p95", metrics.RetrievalTopK.P95)
	metric("retrieve-mean", metrics.Performance.RetrieveMs.MeanMs)
	metric("retrieve-p50", metrics.Performance.RetrieveMs.P50Ms)
	metric("retrieve-p95", metrics.Performance.RetrieveMs.P95Ms)
	metric("embed-mean", metrics.Performance.EmbedMs.MeanMs)
	metric("path-stage-p95", metrics.Performance.PathStageMs.P95Ms)
	metric("vector-p95", metrics.Performance.VectorMs.P95Ms)
	metric("keyword-p95", metrics.Performance.KeywordMs.P95Ms)
	metric("rerank-p95", metrics.Performance.RerankMs.P95Ms)
	metric("queries-per-second", metrics.Performance.QueriesPerSecond)

	group("health")
	metric("errors", float64(metrics.Health.Errors))
	metric("rerank-fallback-rate", metrics.Health.RerankFallbackRate)
	metric("rerank-skipped-rate", metrics.Health.RerankSkippedRate)
	metric("rerank-token-estimated", float64(metrics.Health.RerankTokenEstimatedQueries))

	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// formatRagMetric 把一个指标值格式化为两位小数。
func formatRagMetric(value float64) string {
	return strconv.FormatFloat(value, 'f', 2, 64)
}

func init() {
	registerBenchmarkDatasetFlags(ragE2ECmd, "benchmark.rag.e2e", corpus.ScaleMedium)
	registerBenchmarkTopKFlag(ragE2ECmd, "benchmark.rag.e2e")
	flags := ragE2ECmd.Flags()
	flags.String("tenant", "", "flag.benchmark.rag.e2e.tenant")
	flags.Int("warmup", 1, "flag.benchmark.rag.e2e.warmup")
	flags.Bool("rerank", false, "flag.benchmark.rag.e2e.rerank")
	flags.Bool("rewrite", false, "flag.benchmark.rag.e2e.rewrite")
	flags.Bool("cleanup", false, "flag.benchmark.rag.e2e.cleanup")
	flags.Bool("prepare-index", false, "flag.benchmark.rag.e2e.prepare-index")
	flags.Bool("answer", false, "flag.benchmark.rag.e2e.answer")
	flags.Bool("baseline", false, "flag.benchmark.rag.e2e.baseline")
	flags.String("baseline-file", "", "flag.benchmark.rag.e2e.baseline-file")
	flags.Bool("no-baseline", false, "flag.benchmark.rag.e2e.no-baseline")
	ragCmd.AddCommand(ragE2ECmd)
}
