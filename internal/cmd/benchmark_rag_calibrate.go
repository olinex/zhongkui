// 本文件承载向量相似度下限的标定命令：余弦相似度是绝对量级，更换 embedding 模型后必须重新
// 标定 retrieval.minVectorSimilarity。默认从租户语料采样分块自动标定（生产租户没有标注），
// --labeled 改在有标注数据集上按 qrels 扫描；默认只打印推荐值，--apply 才写回行为参数并经配置
// 变更总线广播。需要配置文件、数据库与已启用的 AI 运行时。
package cmd

import (
	// 标准库
	"context"
	"strconv"
	"strings"

	// 第三方
	"github.com/pterm/pterm"
	"github.com/samber/do/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/app/provider"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// calibrateParamKey 是标定写回的行为参数键。
const calibrateParamKey = "retrieval.minVectorSimilarity"

// defaultCalibrateSamples 是采样标定的默认样本数：正负样本各取该条数，足以稳定估计两组分位。
const defaultCalibrateSamples = 100

// 有标注标定的约束：零相关查询至少六成被标记，有依据的查询误标不超过一成五。
const (
	// calibrateMinZeroRecall 零相关查询的召回下限
	calibrateMinZeroRecall = 0.6
	// calibrateMaxFalseMark 有依据查询的误标率上限
	calibrateMaxFalseMark = 0.15
)

// ragCalibrateCmd 执行向量相似度下限的标定。
var ragCalibrateCmd = &cobra.Command{
	Use:     "calibrate",
	Short:   "cmd.benchmark.rag.calibrate.short",
	Long:    "cmd.benchmark.rag.calibrate.long",
	Example: "cmd.benchmark.rag.calibrate.example",
	RunE:    runBenchmarkRagCalibrate,
}

// runBenchmarkRagCalibrate 执行标定：按口径采集样本或扫描标注阈值 → 打印推荐值与分布指标 →
// 按需写回行为参数。
func runBenchmarkRagCalibrate(cmd *cobra.Command, _ []string) error {
	ctx, i := cmdToolBox(cmd)
	v := provider.MustInvokeViper(i)
	tenant := strings.TrimSpace(v.GetString("tenant"))
	if tenant == "" {
		return errors.New(translate.T("cli.benchmark.calibrate.tenant-required", nil))
	}
	rt := provider.MustInvokeAi(ctx, i)
	if !rt.Enabled() {
		return errors.New(translate.T("cli.benchmark.ai-disabled", map[string]any{
			"Reason": rt.DisabledReason(base.DefaultLanguage),
		}))
	}
	comps := rt.Current()
	if comps.Knowledge == nil || comps.Retriever == nil || comps.Params == nil {
		return errors.New(translate.T("cli.benchmark.ai-components-missing", nil))
	}
	deps := corpus.IndexDeps{
		Core:      provider.MustInvokeCoreDatabase(i),
		Knowledge: comps.Knowledge,
		Retriever: comps.Retriever,
		Params:    comps.Params,
	}
	current := deps.Params.Get().Retrieval.MinVectorSimilarity
	outPath := v.GetString("out")

	if v.GetBool("labeled") {
		embedding, err := benchmarkEmbeddingIdentity(rt.Snapshot())
		if err != nil {
			return err
		}
		labeled, err := calibrateWithLabels(ctx, v, deps, embedding, tenant)
		if err != nil {
			return err
		}
		printLabeledCalibration(labeled, current)
		if !labeled.Satisfied {
			pterm.Warning.Println(translate.T("cli.benchmark.calibrate.no-solution", nil))
			return writeBenchmarkReport(outPath, labeled)
		}
		return applyOrPrintCalibration(ctx, i, v, labeled.Recommended, current, labeled, outPath)
	}

	progress := newBenchmarkCountProgress("cli.benchmark.query-progress", 0)
	sampled, err := rag.RunSampledCalibration(ctx, deps, tenant, v.GetInt("samples"), current, progress.update)
	progress.stop()
	if err != nil {
		return err
	}
	printSampledCalibration(sampled)
	if !sampled.Separable {
		pterm.Warning.Println(translate.T("cli.benchmark.calibrate.overlap-hint", nil))
		return writeBenchmarkReport(outPath, sampled)
	}
	return applyOrPrintCalibration(ctx, i, v, sampled.Recommended, current, sampled, outPath)
}

// calibrateWithLabels 在有标注数据集上执行一次生产口径评测，再按 qrels 扫描阈值。评测复用已
// 就绪的基准索引（与 rag e2e 同一份租户绑定），索引缺失时按同一提示要求先准备索引；预热固定
// 一条，标定只看分数分布、不需要门槛口径。
func calibrateWithLabels(ctx context.Context, v *viper.Viper, deps corpus.IndexDeps,
	embedding corpus.EmbeddingIdentity, tenant string) (rag.LabeledCalibration, error) {
	acquireOpts, scale, _, _, err := benchmarkAcquireOptions(v)
	if err != nil {
		return rag.LabeledCalibration{}, err
	}
	download := newBenchmarkBytesProgress(translate.T("cli.benchmark.download-title", nil))
	ds, source, err := corpus.Acquire(ctx, acquireOpts, download.update)
	download.stop()
	if err != nil {
		return rag.LabeledCalibration{}, err
	}
	prepared, stats, err := corpus.Subset(ds, scale)
	if err != nil {
		return rag.LabeledCalibration{}, err
	}
	printBenchmarkDataset(acquireOpts, source, scale, stats)
	deps.Embedding = embedding
	options := rag.Options{
		Dataset: benchmarkDatasetName(acquireOpts, source),
		Scale:   scale,
		Tenant:  tenant,
		TopK:    defaultBenchmarkTopK,
		Warmup:  1,
	}
	info := benchmarkDatasetInfo(acquireOpts, source, scale, stats)
	progress := newBenchmarkCountProgress("cli.benchmark.query-progress", len(prepared.Queries))
	report, err := rag.Evaluate(ctx, deps, prepared, info, options, progress.update)
	progress.stop()
	if err != nil {
		return rag.LabeledCalibration{}, benchmarkIndexError(err, options.Dataset, scale)
	}
	printBenchmarkIndexSource(report.Tenant)
	return rag.ScanThresholds(report.Queries, calibrateMinZeroRecall, calibrateMaxFalseMark), nil
}

// applyOrPrintCalibration 处理推荐值的落点：默认只打印写回提示，--apply 才更新行为参数并广播。
// 两种口径的标定结果都随 --out 落盘，便于留档对照。
func applyOrPrintCalibration(ctx context.Context, i do.Injector, v *viper.Viper, recommended, current float64,
	report any, outPath string) error {
	if !v.GetBool("apply") {
		pterm.Info.Println(translate.T("cli.benchmark.calibrate.apply-hint", map[string]any{
			"Value": formatBenchmarkRate(recommended),
		}))
		return writeBenchmarkReport(outPath, report)
	}
	if err := applyVectorSimilarity(ctx, i, recommended); err != nil {
		return err
	}
	pterm.Success.Println(translate.T("cli.benchmark.calibrate.applied", map[string]any{
		"Old":   formatBenchmarkRate(current),
		"Value": formatBenchmarkRate(recommended),
	}))
	return writeBenchmarkReport(outPath, report)
}

// applyVectorSimilarity 把标定值写回行为参数：先按库内全量参数做一次解码校验（避免写入让下次
// 启动失败的值），再更新当前生效值，最后经配置变更总线广播，让运行中的副本立即重载参数。
// 广播失败只告警：库内值已生效，重启后同样生效。
func applyVectorSimilarity(ctx context.Context, i do.Injector, threshold float64) error {
	db := provider.MustInvokeCoreDatabase(i)
	var rows []ai.AgentParam
	if err := db.WithContext(ctx).Find(&rows).Error; err != nil {
		return errors.WithStack(err)
	}
	values := make(map[string]string, len(rows))
	for _, row := range rows {
		values[row.Key] = row.Value
	}
	literal := strconv.FormatFloat(threshold, 'f', 2, 64)
	values[calibrateParamKey] = literal
	if _, err := config.DecodeSettings(values); err != nil {
		return errors.Wrapf(err, "benchmark: calibrated %s = %s", calibrateParamKey, literal)
	}
	result := db.WithContext(ctx).Model(&ai.AgentParam{}).Where("key = ?", calibrateParamKey).Update("value", literal)
	if result.Error != nil {
		return errors.Wrapf(result.Error, "benchmark: update %s", calibrateParamKey)
	}
	if result.RowsAffected == 0 {
		return errors.Newf("benchmark: %s has no seeded row; run `migrate up`", calibrateParamKey)
	}
	if err := provider.MustInvokeHotSync(i).Broadcast(ctx, hotsync.ScopeAI, "", "", "benchmark-rag-calibrate"); err != nil {
		pterm.Warning.Println(translate.T("cli.benchmark.calibrate.broadcast-failed", map[string]any{"Err": err}))
	}
	return nil
}

// printSampledCalibration 输出采样标定的口径与结果：两组 top1 相似度的分位、自命中率与推荐
// 阈值；分布重叠时不给值，只给出两组分位供人工判断。
func printSampledCalibration(report rag.SampledCalibration) {
	source := translate.T("cli.benchmark.calibrate.negative-foreign", nil)
	if report.NegativeFromBuiltin {
		source = translate.T("cli.benchmark.calibrate.negative-builtin", nil)
	}
	pterm.Info.Println(translate.T("cli.benchmark.calibrate.sampled-header", map[string]any{
		"Tenant":   report.Tenant,
		"Positive": report.Positive.Count,
		"Negative": report.Negative.Count,
		"Source":   source,
		"Current":  formatBenchmarkRate(report.Current),
	}))
	data := calibrationTable()
	row := func(key, value string) {
		data = append(data, []string{translate.T("cli.benchmark.calibrate.metric."+key, nil), value})
	}
	row("positive-p10", formatBenchmarkRate(report.Positive.P10))
	row("positive-p50", formatBenchmarkRate(report.Positive.P50))
	row("negative-p50", formatBenchmarkRate(report.Negative.P50))
	row("negative-p95", formatBenchmarkRate(report.Negative.P95))
	row("self-hit-rate", formatBenchmarkRate(report.SelfHitRate))
	if report.Separable {
		row("mark-rate", formatBenchmarkRate(report.MarkRate))
		row("false-mark-rate", formatBenchmarkRate(report.FalseMarkRate))
		row("recommended", formatBenchmarkRate(report.Recommended))
	} else {
		row("recommended", translate.T("cli.benchmark.calibrate.overlap", nil))
	}
	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// printLabeledCalibration 输出有标注标定的口径与选定阈值上的指标；没有满足约束的阈值时只输出
// 口径，由调用方提示放宽口径或改用采样标定。
func printLabeledCalibration(report rag.LabeledCalibration, current float64) {
	pterm.Info.Println(translate.T("cli.benchmark.calibrate.labeled-header", map[string]any{
		"Queries": report.Queries,
		"Zero":    report.ZeroQueries,
		"Current": formatBenchmarkRate(current),
	}))
	if !report.Satisfied || report.Chosen == nil {
		return
	}
	point := report.Chosen
	data := calibrationTable()
	row := func(key, value string) {
		data = append(data, []string{translate.T("cli.benchmark.calibrate.metric."+key, nil), value})
	}
	row("mark-rate", formatBenchmarkRate(point.MarkRate))
	row("precision", formatBenchmarkRate(point.Precision))
	row("zero-recall", formatBenchmarkRate(point.ZeroRecall))
	row("false-mark-rate", formatBenchmarkRate(point.FalseMarkRate))
	row("recommended", formatBenchmarkRate(point.Threshold))
	_ = pterm.DefaultTable.WithHasHeader().WithData(data).Render()
}

// calibrationTable 返回带表头的标定结果表格骨架。
func calibrationTable() [][]string {
	return [][]string{{
		translate.T("cli.benchmark.metric.title", nil),
		translate.T("cli.benchmark.metric.value", nil),
	}}
}

func init() {
	registerBenchmarkCorpusFlags(ragCalibrateCmd, "benchmark.rag.calibrate", corpus.ScaleMedium)
	flags := ragCalibrateCmd.Flags()
	flags.String("tenant", "", "flag.benchmark.rag.calibrate.tenant")
	flags.Int("samples", defaultCalibrateSamples, "flag.benchmark.rag.calibrate.samples")
	flags.Bool("labeled", false, "flag.benchmark.rag.calibrate.labeled")
	flags.Bool("apply", false, "flag.benchmark.rag.calibrate.apply")
	flags.String("out", "", "flag.benchmark.rag.calibrate.out")
	ragCmd.AddCommand(ragCalibrateCmd)
}
