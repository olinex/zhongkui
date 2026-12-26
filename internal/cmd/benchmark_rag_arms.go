// 本文件承载基准臂命令：rag arms 在同一份索引、同一组查询与同一评估深度下，只翻转一个检索
// 开关（--dimension rerank|adaptive）依次评测，逐臂输出质量、上下文质量、成本、性能与稳定性
// 指标，并按「数据集 / 维度 / 规模 / 臂」落盘与比较基线。
package cmd

import (
	// 标准库
	"slices"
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
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// ragArmsCmd 执行基准臂评测：同一索引上对比同一维度下的各臂。
var ragArmsCmd = &cobra.Command{
	Use:     "arms",
	Short:   "cmd.benchmark.rag.arms.short",
	Long:    "cmd.benchmark.rag.arms.long",
	Example: "cmd.benchmark.rag.arms.example",
	RunE:    runBenchmarkRagArms,
}

// runBenchmarkRagArms 执行基准臂评测：解析维度与臂 → 获取并裁剪数据集 → 校验模型档位 → 复用索引
// → 逐臂评测 → 输出对比表、可选报告与逐臂基线比较。
func runBenchmarkRagArms(cmd *cobra.Command, _ []string) error {
	ctx, i := cmdToolBox(cmd)
	v := provider.MustInvokeViper(i)
	acquireOpts, scale, outPath, prepareOnly, err := benchmarkAcquireOptions(v)
	if err != nil {
		return err
	}
	dimension, err := benchmarkArmDimension(v)
	if err != nil {
		return err
	}
	values, err := benchmarkArmValues(v, dimension)
	if err != nil {
		return err
	}
	if strings.TrimSpace(v.GetString("baseline-file")) != "" && len(values) > 1 {
		return errors.New(translate.T("cli.benchmark.arms-baseline-single-file", nil))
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
	// 臂的未翻转开关取行为参数当前值：各臂之间因此只差被翻转的那一项
	settings := comps.Params.Get()
	arms := make([]rag.Arm, 0, len(values))
	for _, value := range values {
		if dimension == rag.ArmDimensionPaths {
			arms = append(arms, rag.PathArm(settings, config.RetrievalPaths(value)))
			continue
		}
		switch value {
		case rag.ArmIDFixed:
			arms = append(arms, rag.FixedArm(settings, topK))
		case rag.ArmIDOn:
			arms = append(arms, rag.ArmFor(dimension, true, settings))
		default:
			arms = append(arms, rag.ArmFor(dimension, false, settings))
		}
	}
	if err := ensureArmModels(comps.Retriever, arms); err != nil {
		return err
	}
	embedding, err := benchmarkEmbeddingIdentity(rt.Snapshot())
	if err != nil {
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
		Embedding: embedding,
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
	report, err := rag.EvaluateArms(ctx, deps, prepared, info, ragOptions, dimension, arms, queryProgress.update)
	importProgress.stop()
	queryProgress.stop()
	if err != nil {
		return benchmarkIndexError(err, dataset, scale)
	}
	printBenchmarkIndexSource(report.Tenant)
	printBenchmarkRagArmsHeader(report)
	printBenchmarkRagArmsComparison(report)
	if report.Attribution != nil {
		printBenchmarkPathAttribution(report.Attribution)
	}
	for _, arm := range report.Arms {
		printBenchmarkArmDetail(report, arm)
	}

	if cleanup {
		if err := corpus.CleanupTenant(ctx, core, report.Tenant); err != nil {
			return err
		}
		pterm.Success.Println(translate.T("cli.benchmark.cleanup-done", map[string]any{"Tenant": report.Tenant}))
	}
	// 报告先落盘再返回门禁错误：逐臂门禁结论随报告输出，退化运行同样留下可汇总的产物
	gateErr := applyArmsBaseline(v, info, &report)
	if err := writeBenchmarkReport(outPath, report); err != nil {
		return err
	}
	return gateErr
}

// benchmarkArmDimension 解析 --dimension：只接受基准臂维度取值清单里的值，其余以本地化错误拒绝。
func benchmarkArmDimension(v *viper.Viper) (rag.ArmDimension, error) {
	raw := strings.ToLower(strings.TrimSpace(v.GetString("dimension")))
	for _, value := range rag.ArmDimensionValues() {
		if raw == value {
			return rag.ArmDimension(value), nil
		}
	}
	return "", errors.New(translate.T("cli.benchmark.arms-invalid-dimension", map[string]any{
		"Value": v.GetString("dimension"),
		"Err":   strings.Join(rag.ArmDimensionValues(), ", "),
	}))
}

// benchmarkArmValues 按维度解析 --arms 的取值：合法取值由 rag.ArmValues 给出（自适应条数维度为
// off / on / fixed，其余开关维度为 off / on，检索路维度为 keyword / vector / hybrid），默认全跑。
// 重复取值去重并保持声明顺序；非法取值以本地化错误拒绝，不执行任何导入。
func benchmarkArmValues(v *viper.Viper, dimension rag.ArmDimension) ([]string, error) {
	allowed := rag.ArmValues(dimension)
	raw := strings.TrimSpace(v.GetString("arms"))
	if raw == "" || strings.EqualFold(raw, "all") {
		return allowed, nil
	}
	seen := make(map[string]bool, len(allowed))
	out := make([]string, 0, len(allowed))
	for _, part := range strings.Split(raw, ",") {
		value := strings.ToLower(strings.TrimSpace(part))
		if value == "" {
			continue
		}
		if !slices.Contains(allowed, value) {
			return nil, errors.New(translate.T("cli.benchmark.arms-invalid-arm", map[string]any{
				"Value": part,
				"Err":   strings.Join(allowed, ", "),
			}))
		}
		if seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil, errors.New(translate.T("cli.benchmark.arms-invalid-arm", map[string]any{
			"Value": raw,
			"Err":   translate.T("cli.benchmark.arms-empty-arm", nil),
		}))
	}
	return out, nil
}

// armLabel 返回臂在所属维度下的本地化展示名：检索路维度取路径名，开关维度取 off / on / fixed。
func armLabel(arm rag.Arm, dimension rag.ArmDimension) string {
	if dimension == rag.ArmDimensionPaths {
		return translate.T("cli.benchmark.arm.path."+arm.ID(dimension), nil)
	}
	return translate.T("cli.benchmark.arm."+arm.ID(dimension), nil)
}

// armDimensionLabel 返回维度取值的本地化展示名。
func armDimensionLabel(dimension rag.ArmDimension) string {
	return translate.T("cli.benchmark.dimension."+string(dimension), nil)
}

// ensureArmModels 校验所选臂的模型档位可用性：任一臂开启精细重排或查询改写时要求 flash 档位
// 可用，缺失时在导入前终止，避免把「全部回落」的结果当成该臂的真实指标。
func ensureArmModels(retriever *knowledge.Retriever, arms []rag.Arm) error {
	needsChat := false
	for _, arm := range arms {
		needsChat = needsChat || arm.FineRerank || arm.Rewrite
	}
	if !needsChat {
		return nil
	}
	if _, err := retriever.FlashChat(); err != nil {
		return errors.New(translate.T("cli.benchmark.arms-llm-unavailable", map[string]any{"Err": err}))
	}
	return nil
}

// printBenchmarkRagArmsHeader 输出本次基准臂评测的口径与索引规模：切片口径由各臂共享，取首臂展示。
func printBenchmarkRagArmsHeader(report rag.ArmReport) {
	labels := make([]string, 0, len(report.Arms))
	for _, arm := range report.Arms {
		labels = append(labels, armLabel(arm.Arm, report.Dimension))
	}
	answer := translate.T("cli.benchmark.answer-skipped", nil)
	if report.Answer {
		answer = translate.T("cli.benchmark.answer-enabled", nil)
	}
	chunkMode := ""
	if len(report.Arms) > 0 {
		chunkMode = report.Arms[0].Profile.Chunking.Mode
	}
	pterm.Info.Println(translate.T("cli.benchmark.arms-header", map[string]any{
		"Tenant":    report.Tenant,
		"ChunkMode": chunkMode,
		"Dimension": armDimensionLabel(report.Dimension),
		"Arms":      strings.Join(labels, ", "),
		"Answer":    answer,
		"TopK":      report.TopK,
		"Docs":      report.Index.Documents,
		"Chunks":    report.Index.Chunks,
		"Tokens":    report.Index.ContentTokens,
		"Elapsed":   formatDuration(time.Duration(report.Index.ElapsedMs) * time.Millisecond),
	}))
}

// printBenchmarkRagArmsComparison 以「指标 × 臂」输出跨臂对比表：只列最能体现该维度差异的指标
// （检索质量、注入成本、低置信度标记与耗时），完整指标在逐臂明细表中给出。
func printBenchmarkRagArmsComparison(report rag.ArmReport) {
	header := []string{translate.T("cli.benchmark.metric.title", nil)}
	for _, arm := range report.Arms {
		header = append(header, armLabel(arm.Arm, report.Dimension))
	}
	data := [][]string{header}
	row := func(key string, valueOf func(rag.ArmMetrics) float64) {
		values := []string{translate.T("cli.benchmark.metric."+key, nil)}
		for _, arm := range report.Arms {
			values = append(values, formatRagMetric(valueOf(arm)))
		}
		data = append(data, values)
	}
	row("recall", func(a rag.ArmMetrics) float64 { return a.Quality.Recall })
	row("precision", func(a rag.ArmMetrics) float64 { return a.Quality.Precision })
	row("mrr", func(a rag.ArmMetrics) float64 { return a.Quality.MRR })
	row("ndcg", func(a rag.ArmMetrics) float64 { return a.Quality.NDCG })
	row("map", func(a rag.ArmMetrics) float64 { return a.Quality.MAP })
	row("zero-relevance", func(a rag.ArmMetrics) float64 { return a.Quality.ZeroRelevanceRate })
	row("context-precision", func(a rag.ArmMetrics) float64 { return a.Quality.ContextPrecision })
	row("noise-ratio", func(a rag.ArmMetrics) float64 { return a.Quality.NoiseRatio })
	row("low-confidence", func(a rag.ArmMetrics) float64 { return a.Quality.LowConfidenceRate })
	row("noise-flag", func(a rag.ArmMetrics) float64 { return a.Quality.NoiseFlagRate })
	row("noise-false-alarm", func(a rag.ArmMetrics) float64 { return a.Quality.NoiseFlagFalseAlarmRate })
	row("content-tokens", func(a rag.ArmMetrics) float64 { return a.Cost.ContentTokensPerQuery })
	row("model-tokens", func(a rag.ArmMetrics) float64 { return a.Cost.ModelTokensPerQuery })
	row("rerank-calls", func(a rag.ArmMetrics) float64 { return a.Cost.RerankCallsPerQuery })
	row("retrieval-topk-mean", func(a rag.ArmMetrics) float64 { return a.RetrievalTopK.Mean })
	row("retrieve-p95", func(a rag.ArmMetrics) float64 { return a.Performance.RetrieveMs.P95Ms })
	row("errors", func(a rag.ArmMetrics) float64 { return float64(a.Health.Errors) })
	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// printBenchmarkPathAttribution 输出检索路维度的归因表：各单路命中分布、混合相对单路的 Recall
// 增量与混合条目归属。仅在 dimension=paths 且三臂齐全时调用（见 rag.computePathAttribution）。
func printBenchmarkPathAttribution(attribution *rag.PathAttribution) {
	pterm.Info.Println(translate.T("cli.benchmark.attribution.title", nil))
	data := [][]string{
		{translate.T("cli.benchmark.attribution.item", nil), translate.T("cli.benchmark.attribution.value", nil)},
	}
	add := func(key, value string) {
		data = append(data, []string{translate.T("cli.benchmark.attribution."+key, nil), value})
	}
	count := func(value int) string { return strconv.Itoa(value) }
	add("queries", count(attribution.Queries))
	add("keyword-hits", count(attribution.KeywordHits))
	add("vector-hits", count(attribution.VectorHits))
	add("hybrid-hits", count(attribution.HybridHits))
	add("both-hits", count(attribution.BothHits))
	add("keyword-only-hits", count(attribution.KeywordOnlyHits))
	add("vector-only-hits", count(attribution.VectorOnlyHits))
	add("neither-hits", count(attribution.NeitherHits))
	add("gain-over-keyword", formatRagDelta(attribution.HybridRecallGainOverKeyword))
	add("gain-over-vector", formatRagDelta(attribution.HybridRecallGainOverVector))
	add("items-keyword-only", count(attribution.HybridItemsKeywordOnly))
	add("items-vector-only", count(attribution.HybridItemsVectorOnly))
	add("items-both", count(attribution.HybridItemsBoth))
	add("items-other", count(attribution.HybridItemsOther))
	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// formatRagDelta 以四位小数渲染增量类指标（Recall 差值常小于 0.01，两位小数会被截成 0）。
func formatRagDelta(value float64) string {
	return strconv.FormatFloat(value, 'f', 4, 64)
}

// printBenchmarkArmDetail 输出单一臂的完整指标明细（分组与端到端基准一致）。
func printBenchmarkArmDetail(report rag.ArmReport, arm rag.ArmMetrics) {
	pterm.Info.Println(translate.T("cli.benchmark.arms-detail", map[string]any{
		"Arm": armLabel(arm.Arm, report.Dimension),
	}))
	printRagMetricsTable(arm.Metrics, report.Answer)
}

// applyArmsBaseline 逐臂处理基线并把门禁结论写回 report：--baseline 把本次结果写回该臂的基线文件；
// --no-baseline 跳过比较；默认逐臂比较，质量低于下限、成本高于上限或低置信度标记退化即返回错误。
// 开启精细重排的臂有采样随机性，落盘照常但比较降级为告警。调用方必须先写报告再返回门禁错误。
func applyArmsBaseline(v *viper.Viper, info corpus.DatasetInfo, report *rag.ArmReport) error {
	refresh := v.GetBool("baseline")
	skip := v.GetBool("no-baseline")
	if refresh && skip {
		return errors.New(translate.T("cli.benchmark.baseline-conflict", nil))
	}
	explicit := strings.TrimSpace(v.GetString("baseline-file"))
	failed := 0
	for i := range report.Arms {
		arm := &report.Arms[i]
		path := explicit
		if path == "" {
			path = rag.ArmBaselinePath(info.Name, info.Scale, report.Dimension, arm.Arm)
		}
		gate := corpus.Gate{Status: corpus.GateSkipped, BaselinePath: path}
		arm.Gate = &gate
		if skip {
			continue
		}
		target := rag.Target{
			Profile: arm.Profile,
			Metrics: arm.Metrics,
			TopK:    report.TopK,
			Answer:  report.Answer,
		}
		gateable := rag.ArmGateable(report.Dimension, arm.Arm)
		if refresh {
			if err := rag.SaveBaseline(path, rag.NewBaseline(info, report.Tenant, target)); err != nil {
				return err
			}
			gate.Status = corpus.GateRefreshed
			pterm.Success.Println(translate.T("cli.benchmark.rag-baseline-written", map[string]any{"Path": path}))
			if !gateable {
				pterm.Warning.Println(translate.T("cli.benchmark.arms-baseline-nondeterministic", map[string]any{
					"Path": path,
					"Arm":  armLabel(arm.Arm, report.Dimension),
				}))
			}
			continue
		}
		if !gateable {
			gate.Status = corpus.GateObservationOnly
			pterm.Warning.Println(translate.T("cli.benchmark.arms-baseline-nondeterministic", map[string]any{
				"Path": path,
				"Arm":  armLabel(arm.Arm, report.Dimension),
			}))
			continue
		}
		baseline, err := rag.LoadBaseline(path)
		if err != nil {
			gate.Status = corpus.GateBaselineMissing
			return err
		}
		gate.BaselineGeneratedAt = baseline.GeneratedAt
		gate.BaselineBuild = baseline.Build
		diffs, comparable := rag.CompareBaseline(baseline, info, target)
		gate.Comparable = comparable
		gate.Diffs = diffs
		if !comparable {
			gate.Status = corpus.GateIncomparable
			pterm.Warning.Println(translate.T("cli.benchmark.arms-baseline-incomparable", map[string]any{
				"Path": path,
				"Arm":  armLabel(arm.Arm, report.Dimension),
			}))
			continue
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
			failed++
			continue
		}
		gate.Status = corpus.GatePassed
		pterm.Success.Println(translate.T("cli.benchmark.arms-baseline-passed", map[string]any{
			"Path": path,
			"Arm":  armLabel(arm.Arm, report.Dimension),
		}))
	}
	if failed > 0 {
		return errors.New(translate.T("cli.benchmark.arms-baseline-regressed", map[string]any{"Count": failed}))
	}
	return nil
}

func init() {
	registerBenchmarkDatasetFlags(ragArmsCmd, "benchmark.rag.arms", corpus.ScaleMedium)
	registerBenchmarkTopKFlag(ragArmsCmd, "benchmark.rag.arms")
	flags := ragArmsCmd.Flags()
	flags.String("dimension", string(rag.ArmDimensionRerank), "flag.benchmark.rag.arms.dimension")
	flags.String("arms", "all", "flag.benchmark.rag.arms.arms")
	flags.String("tenant", "", "flag.benchmark.rag.arms.tenant")
	flags.Int("warmup", 1, "flag.benchmark.rag.arms.warmup")
	flags.Bool("cleanup", false, "flag.benchmark.rag.arms.cleanup")
	flags.Bool("prepare-index", false, "flag.benchmark.rag.arms.prepare-index")
	flags.Bool("answer", false, "flag.benchmark.rag.arms.answer")
	flags.Bool("baseline", false, "flag.benchmark.rag.arms.baseline")
	flags.String("baseline-file", "", "flag.benchmark.rag.arms.baseline-file")
	flags.Bool("no-baseline", false, "flag.benchmark.rag.arms.no-baseline")
	ragCmd.AddCommand(ragArmsCmd)
}
