package metrics

import (
	"context"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	otelmetric "go.opentelemetry.io/otel/metric"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// meterScope 是识别类指标的 instrumentation scope 名称，取全局资源前缀加域后缀。
const meterScope = base.GlobalPrefix + "-identification"

// 直方图分桶边界：与注册表 registry.go 中同名指标的 Resolution 一一对应，
// 显式桶边界保证分位插值口径稳定，不随 SDK 默认桶调整而漂移。
var (
	// durationBucketBoundaries 是耗时直方图（秒）的桶边界，覆盖亚毫秒到十秒量级。
	durationBucketBoundaries = []float64{
		0.0005,
		0.001, 0.0025, 0.005,
		0.01, 0.025, 0.05,
		0.1, 0.25, 0.5,
		1, 2.5, 5,
		10,
	}
	// unitShareBucketBoundaries 是 [0,1] 比例型分布的桶边界，步长 0.05。
	unitShareBucketBoundaries = []float64{
		0,
		0.05,
		0.1, 0.15, 0.2, 0.25, 0.3, 0.35, 0.4, 0.45,
		0.5, 0.55, 0.6, 0.65, 0.7, 0.75, 0.8, 0.85, 0.9, 0.95,
		1,
	}
	// tagsPerRecordBucketBoundaries 是单条记录标签数分布的桶边界。
	tagsPerRecordBucketBoundaries = []float64{1, 2, 3, 5, 10, 20, 50}
	// hitExcessRatioBucketBoundaries 是命中超出阈值相对余量分布的桶边界。
	hitExcessRatioBucketBoundaries = []float64{1, 1.05, 1.1, 1.2, 1.3, 1.5, 2, 3, 5, 10}
	// missProximityBucketBoundaries 是未命中阈值贴近度分布的桶边界，步长 0.1。
	missProximityBucketBoundaries = []float64{0, 0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9, 1}
)

// Recorder 是识别类指标的唯一记录入口，持有全部仪器并保证 nil-safe。
//
// 业务包只能持有本包产出的 Recorder 并调用其方法，禁止就地定义同名指标；
// 任一仪器创建失败只令该字段为 nil，对应方法直接返回，观测缺陷不影响识别链路。
type Recorder struct {
	// evaluations 受检单元识别结果计数器，按 zk.outcome 拆分。
	evaluations otelmetric.Int64Counter
	// skips 识别跳过计数器，按 zk.reason 拆分。
	skips otelmetric.Int64Counter
	// findings 识别产出量计数器。
	findings otelmetric.Int64Counter
	// duration 受检单元耗时直方图，单位秒。
	duration otelmetric.Float64Histogram
	// ruleHits 规则命中量计数器，按规则标识与名称拆分。
	ruleHits otelmetric.Int64Counter
	// feedback 反馈量计数器，按判定拆分。
	feedback otelmetric.Int64Counter
	// tagRuleHitShare 标签域规则命中占比直方图。
	tagRuleHitShare otelmetric.Float64Histogram
	// tagTagsPerRecord 标签域单条记录标签数直方图。
	tagTagsPerRecord otelmetric.Int64Histogram
	// riskHitExcessRatio 风险域命中超出阈值相对余量直方图。
	riskHitExcessRatio otelmetric.Float64Histogram
	// riskMissProximity 风险域未命中阈值贴近度直方图。
	riskMissProximity otelmetric.Float64Histogram
	// riskRuleThreshold 风险规则当前阈值仪表。
	riskRuleThreshold otelmetric.Int64Gauge
	// apiSimilarity API 命中记录相似度直方图。
	apiSimilarity otelmetric.Float64Histogram
	// apiSimilarityThreshold API 匹配器当前相似度阈值仪表。
	apiSimilarityThreshold otelmetric.Float64Gauge
	// apiMatches API 命中量计数器，按 zk.api.id 拆分。
	apiMatches otelmetric.Int64Counter
	// apiLag API 快照滞后批次仪表。
	apiLag otelmetric.Int64Gauge
	// apiSnapshotMetaCount 快照覆盖的 API 元信息数量仪表。
	apiSnapshotMetaCount otelmetric.Int64Gauge
}

// defaultRecorder 是惰性初始化的默认 Recorder，首次调用 Default 时绑定全局 MeterProvider。
var defaultRecorder struct {
	// once 保证默认 Recorder 只创建一次，且不早于 otel.Setup。
	once sync.Once
	// recorder 缓存的默认 Recorder 实例。
	recorder *Recorder
}

// NewRecorder 用全局 MeterProvider 创建识别类指标记录器。
//
// 必须在 otel.Setup 之后调用：若在装配前创建，仪器会绑定到 noop MeterProvider，
// 后续启用 OTEL 也不会补建。业务侧通常直接使用 Default 或包级便捷函数。
func NewRecorder() *Recorder {
	return newRecorder(otel.Meter(meterScope))
}

// instrumentUnit 返回注册表为指标声明的计量单位，供 OTel 仪器随数据点上报；
// 未登记的指标不携带单位。单位只在注册表声明一次，仪器、导出列与图表纵轴因此同源。
func instrumentUnit(key string) otelmetric.InstrumentOption {
	spec, ok := SpecFor(key)
	if !ok {
		return otelmetric.WithUnit("")
	}
	return otelmetric.WithUnit(string(spec.Unit))
}

// newRecorder 用指定 Meter 创建记录器，供单测注入内存 reader 的 MeterProvider。
func newRecorder(meter otelmetric.Meter) *Recorder {
	if meter == nil {
		return nil
	}
	r := &Recorder{}
	if counter, err := meter.Int64Counter(MetricEvaluations, instrumentUnit(MetricEvaluations)); err == nil {
		r.evaluations = counter
	}
	if counter, err := meter.Int64Counter(MetricSkips, instrumentUnit(MetricSkips)); err == nil {
		r.skips = counter
	}
	if counter, err := meter.Int64Counter(MetricFindings, instrumentUnit(MetricFindings)); err == nil {
		r.findings = counter
	}
	if histogram, err := meter.Float64Histogram(MetricDuration, instrumentUnit(MetricDuration),
		otelmetric.WithExplicitBucketBoundaries(durationBucketBoundaries...)); err == nil {
		r.duration = histogram
	}
	if counter, err := meter.Int64Counter(MetricRuleHits, instrumentUnit(MetricRuleHits)); err == nil {
		r.ruleHits = counter
	}
	if counter, err := meter.Int64Counter(MetricFeedback, instrumentUnit(MetricFeedback)); err == nil {
		r.feedback = counter
	}
	if histogram, err := meter.Float64Histogram(MetricTagRuleHitShare, instrumentUnit(MetricTagRuleHitShare),
		otelmetric.WithExplicitBucketBoundaries(unitShareBucketBoundaries...)); err == nil {
		r.tagRuleHitShare = histogram
	}
	if histogram, err := meter.Int64Histogram(MetricTagTagsPerRecord, instrumentUnit(MetricTagTagsPerRecord),
		otelmetric.WithExplicitBucketBoundaries(tagsPerRecordBucketBoundaries...)); err == nil {
		r.tagTagsPerRecord = histogram
	}
	if histogram, err := meter.Float64Histogram(MetricRiskHitExcessRatio, instrumentUnit(MetricRiskHitExcessRatio),
		otelmetric.WithExplicitBucketBoundaries(hitExcessRatioBucketBoundaries...)); err == nil {
		r.riskHitExcessRatio = histogram
	}
	if histogram, err := meter.Float64Histogram(MetricRiskMissProximity, instrumentUnit(MetricRiskMissProximity),
		otelmetric.WithExplicitBucketBoundaries(missProximityBucketBoundaries...)); err == nil {
		r.riskMissProximity = histogram
	}
	if gauge, err := meter.Int64Gauge(MetricRiskRuleThreshold, instrumentUnit(MetricRiskRuleThreshold)); err == nil {
		r.riskRuleThreshold = gauge
	}
	if histogram, err := meter.Float64Histogram(MetricAPISimilarity, instrumentUnit(MetricAPISimilarity),
		otelmetric.WithExplicitBucketBoundaries(unitShareBucketBoundaries...)); err == nil {
		r.apiSimilarity = histogram
	}
	if gauge, err := meter.Float64Gauge(MetricAPISimilarityThreshold, instrumentUnit(MetricAPISimilarityThreshold)); err == nil {
		r.apiSimilarityThreshold = gauge
	}
	if counter, err := meter.Int64Counter(MetricAPIMatches, instrumentUnit(MetricAPIMatches)); err == nil {
		r.apiMatches = counter
	}
	if gauge, err := meter.Int64Gauge(MetricAPILag, instrumentUnit(MetricAPILag)); err == nil {
		r.apiLag = gauge
	}
	if gauge, err := meter.Int64Gauge(MetricAPISnapshotMetaCount, instrumentUnit(MetricAPISnapshotMetaCount)); err == nil {
		r.apiSnapshotMetaCount = gauge
	}
	return r
}

// Default 返回惰性初始化的默认记录器；进程内首次使用时创建并复用同一实例。
func Default() *Recorder {
	defaultRecorder.once.Do(func() {
		defaultRecorder.recorder = NewRecorder()
	})
	return defaultRecorder.recorder
}

// Evaluations 记录一次受检单元评估结果，计数 +1；outcome 由调用方设置在事件的 Outcome 上。
func (r *Recorder) Evaluations(ctx context.Context, ev Attributer) {
	if r == nil || r.evaluations == nil {
		return
	}
	r.evaluations.Add(ctx, 1, measurementOption(ctx, ev))
}

// Skips 记录一次识别跳过，reason 取本包 Skip* 常量。
func (r *Recorder) Skips(ctx context.Context, ev Attributer, reason SkipReason) {
	if r == nil || r.skips == nil {
		return
	}
	r.skips.Add(ctx, 1, measurementOption(ctx, ev, AttributeReason.String(string(reason))))
}

// Findings 记录一次识别产出的目标数：标签域为标签数、风险域为事件数、API 域为命中数。
func (r *Recorder) Findings(ctx context.Context, ev Attributer, count int64) {
	if r == nil || r.findings == nil {
		return
	}
	r.findings.Add(ctx, count, measurementOption(ctx, ev))
}

// Duration 记录一次受检单元耗时，单位秒。
func (r *Recorder) Duration(ctx context.Context, ev Attributer, d time.Duration) {
	if r == nil || r.duration == nil {
		return
	}
	r.duration.Record(ctx, d.Seconds(), measurementOption(ctx, ev))
}

// RuleHits 记录规则命中量，count 为本次命中的规则条数（逐规则调用时取 1）。
func (r *Recorder) RuleHits(ctx context.Context, ev Attributer, count int64) {
	if r == nil || r.ruleHits == nil {
		return
	}
	r.ruleHits.Add(ctx, count, measurementOption(ctx, ev))
}

// Feedback 记录一条反馈，verdict 取 models.IdentificationVerdict*。
func (r *Recorder) Feedback(ctx context.Context, ev Attributer, verdict models.IdentificationVerdict) {
	if r == nil || r.feedback == nil {
		return
	}
	r.feedback.Add(ctx, 1, measurementOption(ctx, ev, AttributeFeedback.String(string(verdict))))
}

// TagRuleHitShare 记录一次标签域的规则命中占比，value 为命中规则数占组内规则数的比例。
func (r *Recorder) TagRuleHitShare(ctx context.Context, ev Attributer, value float64) {
	if r == nil || r.tagRuleHitShare == nil {
		return
	}
	r.tagRuleHitShare.Record(ctx, value, measurementOption(ctx, ev))
}

// TagTagsPerRecord 记录一次标签域单条记录的标签数。
func (r *Recorder) TagTagsPerRecord(ctx context.Context, ev Attributer, count int64) {
	if r == nil || r.tagTagsPerRecord == nil {
		return
	}
	r.tagTagsPerRecord.Record(ctx, count, measurementOption(ctx, ev))
}

// RiskHitExcessRatio 记录一次风险域命中超出阈值的相对余量：(实际值 - 阈值) / 阈值。
func (r *Recorder) RiskHitExcessRatio(ctx context.Context, ev Attributer, value float64) {
	if r == nil || r.riskHitExcessRatio == nil {
		return
	}
	r.riskHitExcessRatio.Record(ctx, value, measurementOption(ctx, ev))
}

// RiskMissProximity 记录一次风险域未命中的阈值贴近度：实际值 / 阈值。
func (r *Recorder) RiskMissProximity(ctx context.Context, ev Attributer, value float64) {
	if r == nil || r.riskMissProximity == nil {
		return
	}
	r.riskMissProximity.Record(ctx, value, measurementOption(ctx, ev))
}

// RiskRuleThreshold 记录风险规则当前阈值，用于阈值变更追溯。
func (r *Recorder) RiskRuleThreshold(ctx context.Context, ev Attributer, threshold int64) {
	if r == nil || r.riskRuleThreshold == nil {
		return
	}
	r.riskRuleThreshold.Record(ctx, threshold, measurementOption(ctx, ev))
}

// APISimilarity 记录一次 API 命中记录的路径模板相似度。
func (r *Recorder) APISimilarity(ctx context.Context, ev Attributer, value float64) {
	if r == nil || r.apiSimilarity == nil {
		return
	}
	r.apiSimilarity.Record(ctx, value, measurementOption(ctx, ev))
}

// APISimilarityThreshold 记录匹配器当前相似度阈值，用于与相似度分布对照。
func (r *Recorder) APISimilarityThreshold(ctx context.Context, ev Attributer, value float64) {
	if r == nil || r.apiSimilarityThreshold == nil {
		return
	}
	r.apiSimilarityThreshold.Record(ctx, value, measurementOption(ctx, ev))
}

// APIMatches 记录一次 API 命中，apiID 为命中的元信息标识（空串不产生标识属性）。
func (r *Recorder) APIMatches(ctx context.Context, ev Attributer, apiID string) {
	if r == nil || r.apiMatches == nil {
		return
	}
	if apiID == "" {
		r.apiMatches.Add(ctx, 1, measurementOption(ctx, ev))
		return
	}
	r.apiMatches.Add(ctx, 1, measurementOption(ctx, ev, AttributeAPIID.String(apiID)))
}

// APILag 记录一次 API 快照滞后批次。
func (r *Recorder) APILag(ctx context.Context, ev Attributer, lag int64) {
	if r == nil || r.apiLag == nil {
		return
	}
	r.apiLag.Record(ctx, lag, measurementOption(ctx, ev))
}

// APISnapshotMetaCount 记录快照覆盖的 API 元信息数量。
func (r *Recorder) APISnapshotMetaCount(ctx context.Context, ev Attributer, count int64) {
	if r == nil || r.apiSnapshotMetaCount == nil {
		return
	}
	r.apiSnapshotMetaCount.Record(ctx, count, measurementOption(ctx, ev))
}

// Evaluations 用默认记录器记录一次受检单元评估结果。
func Evaluations(ctx context.Context, ev Attributer) {
	Default().Evaluations(ctx, ev)
}

// Skips 用默认记录器记录一次识别跳过。
func Skips(ctx context.Context, ev Attributer, reason SkipReason) {
	Default().Skips(ctx, ev, reason)
}

// Findings 用默认记录器记录一次识别产出量。
func Findings(ctx context.Context, ev Attributer, count int64) {
	Default().Findings(ctx, ev, count)
}

// Duration 用默认记录器记录一次受检单元耗时。
func Duration(ctx context.Context, ev Attributer, d time.Duration) {
	Default().Duration(ctx, ev, d)
}

// RuleHits 用默认记录器记录规则命中量。
func RuleHits(ctx context.Context, ev Attributer, count int64) {
	Default().RuleHits(ctx, ev, count)
}

// Feedback 用默认记录器记录一条反馈。
func Feedback(ctx context.Context, ev Attributer, verdict models.IdentificationVerdict) {
	Default().Feedback(ctx, ev, verdict)
}

// TagRuleHitShare 用默认记录器记录一次标签域规则命中占比。
func TagRuleHitShare(ctx context.Context, ev Attributer, value float64) {
	Default().TagRuleHitShare(ctx, ev, value)
}

// TagTagsPerRecord 用默认记录器记录一次标签域单条记录的标签数。
func TagTagsPerRecord(ctx context.Context, ev Attributer, count int64) {
	Default().TagTagsPerRecord(ctx, ev, count)
}

// RiskHitExcessRatio 用默认记录器记录一次风险域命中超出阈值的相对余量。
func RiskHitExcessRatio(ctx context.Context, ev Attributer, value float64) {
	Default().RiskHitExcessRatio(ctx, ev, value)
}

// RiskMissProximity 用默认记录器记录一次风险域未命中的阈值贴近度。
func RiskMissProximity(ctx context.Context, ev Attributer, value float64) {
	Default().RiskMissProximity(ctx, ev, value)
}

// RiskRuleThreshold 用默认记录器记录风险规则当前阈值。
func RiskRuleThreshold(ctx context.Context, ev Attributer, threshold int64) {
	Default().RiskRuleThreshold(ctx, ev, threshold)
}

// APISimilarity 用默认记录器记录一次 API 命中记录的相似度。
func APISimilarity(ctx context.Context, ev Attributer, value float64) {
	Default().APISimilarity(ctx, ev, value)
}

// APISimilarityThreshold 用默认记录器记录匹配器当前相似度阈值。
func APISimilarityThreshold(ctx context.Context, ev Attributer, value float64) {
	Default().APISimilarityThreshold(ctx, ev, value)
}

// APIMatches 用默认记录器记录一次 API 命中。
func APIMatches(ctx context.Context, ev Attributer, apiID string) {
	Default().APIMatches(ctx, ev, apiID)
}

// APILag 用默认记录器记录一次 API 快照滞后批次。
func APILag(ctx context.Context, ev Attributer, lag int64) {
	Default().APILag(ctx, ev, lag)
}

// APISnapshotMetaCount 用默认记录器记录快照覆盖的 API 元信息数量。
func APISnapshotMetaCount(ctx context.Context, ev Attributer, count int64) {
	Default().APISnapshotMetaCount(ctx, ev, count)
}
