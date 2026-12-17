// 本文件实现 L2 指标窗口聚合：把 raw 库的 L1 埋点、core 库的识别反馈与规则配置
// 按窗口收敛为「一窗口一指标一行」的窗口快照（identification_metric_rollups），
// 并在写入后回看历史快照补写趋势字段（变化率 / 滚动均值 / 斜率 / z 分数）。
//
// 指标键与口径的唯一来源是 internal/domain/metrics 的注册表：本文件只声明键常量，
// 单测守卫两者逐字一致；计算失败只影响单行快照，不影响识别主链路。
package feedbackloop

import (
	// 标准库
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	// 第三方
	"gorm.io/datatypes"
	"gorm.io/gorm/clause"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// 聚合参数：调度配置只决定触发节奏，统计口径（分位 / 比率样本门槛、趋势基线天数）
// 随任务载荷传入，本包不持有任何口径缺省值。
const (
	// rollupTable 是 L2 窗口快照表名，建表语句见 internal/migrations/core/001_init.sql。
	rollupTable = "identification_metric_rollups"
)

// L1 维度属性在 ClickHouse 中的取值表达式：属性以 JSON 对象字符串存放，
// 统一经 JSONExtractString 取出后再分组，避免依赖 Map 类型的序列化行为。
const (
	// dimensionNone 表示指标不再按维度细分。
	dimensionNone = "''"
	// dimensionOutcome 按识别结果（hit / miss / error）细分。
	dimensionOutcome = "JSONExtractString(attributes, 'zk.outcome')"
	// dimensionReason 按跳过原因细分。
	dimensionReason = "JSONExtractString(attributes, 'zk.reason')"
	// dimensionModel 按识别目标的模型键细化分层。
	dimensionModel = "JSONExtractString(attributes, 'zk.model')"
	// dimensionRule 按规则标识细化分层。
	dimensionRule = "JSONExtractString(attributes, 'zk.rule.id')"
	// dimensionProtocol 按协议细化分层。
	dimensionProtocol = "JSONExtractString(attributes, 'zk.protocol')"
)

// confidenceLevel 是抽样指标置信区间的置信水平：比率型指标使用 Wilson 区间，评分均值使用
// 正态近似区间，两者共用同一水平。置信水平属统计定义而非业务判定阈值，故不随任务载荷变化。
const confidenceLevel = 0.95

// confidenceZ 是双侧置信区间对应的标准正态分位数，由置信水平经逆误差函数推导
// （z = √2 · erfinv(置信水平)），避免在计算式中写死分位数。
var confidenceZ = math.Sqrt2 * math.Erfinv(confidenceLevel)

// emptyDetail 是无附加信息快照的 detail 列取值。
var emptyDetail = []byte("{}")

// RollupService 是 L2 指标窗口聚合服务：把 L1 埋点与反馈、规则配置收敛为窗口快照。
// 聚合失败只影响自身，不影响识别主链路。
type RollupService struct {
	// core core 库连接，用于统计反馈 / 规则配置与读写窗口快照。
	core *database.DB
	// raw raw 库连接，用于聚合 L1 指标明细。
	raw *database.DB
	// logger 记录单行快照与趋势回看失败等告警，可为 nil。
	logger *logging.Logger
}

// NewRollupService 创建 L2 指标窗口聚合服务；core 与 raw 均为必填，任一缺失时 Evaluate 返回错误。
func NewRollupService(core, raw *database.DB, logger *logging.Logger) *RollupService {
	return &RollupService{core: core, raw: raw, logger: logger}
}

// Evaluate 聚合窗口 [from, to) 的 L1 埋点、识别反馈与规则配置，生成或更新窗口快照。
//
// 统计口径全部由调用方的任务载荷提供：quantileMinSamples 是分位型指标的最小样本量门槛，
// ratioMinSamples 是比率 / 索引型指标的最小样本量门槛，baselineDays 是写后补算趋势字段时
// 回看的历史天数；本方法不持有任何口径缺省值，保证同一窗口的重算结果可复现。
// raw 库或 core 库查询失败均返回错误（调用方据此告警并等待下个周期）；
// 单行快照的计算失败只跳过该行并记录告警，不影响其余租户、域与指标。
// 返回值为窗口内全部快照的库内权威记录（含主键），按租户、域与指标键排序。
func (s *RollupService) Evaluate(ctx context.Context, from, to time.Time, quantileMinSamples, ratioMinSamples, baselineDays int) ([]*core.IdentificationMetricRollup, error) {
	if s == nil || s.core == nil {
		return nil, errors.New("feedbackloop: rollup service has no core database")
	}
	if s.raw == nil {
		return nil, errors.New("feedbackloop: rollup service has no raw database")
	}
	if from.IsZero() || !to.After(from) {
		return nil, errors.Newf("feedbackloop: invalid rollup window %s ~ %s",
			from.Format(time.RFC3339), to.Format(time.RFC3339))
	}
	windowStart, windowEnd := from.UTC(), to.UTC()

	aggregates, err := s.collect(ctx, windowStart, windowEnd, quantileMinSamples, ratioMinSamples)
	if err != nil {
		return nil, errors.WithStack(err)
	}

	generatedAt := time.Now().UTC()
	keys := make([]string, 0, len(aggregates))
	for key := range aggregates {
		keys = append(keys, key)
	}
	slices.Sort(keys)

	rows := make([]*core.IdentificationMetricRollup, 0, len(aggregates)*16)
	for _, key := range keys {
		rows = append(rows, aggregates[key].rollups(windowStart, windowEnd, generatedAt)...)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	if err := upsertRollups(ctx, s.core, rows); err != nil {
		return nil, errors.WithStack(err)
	}
	s.writeTrends(ctx, windowStart, windowEnd, baselineDays)
	return s.reload(ctx, windowStart, windowEnd)
}

// collect 扫描窗口内的全部数据源，按（租户, 域）归并为聚合输入；quantileMinSamples 与
// ratioMinSamples 分别是分位型、比率 / 索引型指标的最小样本量门槛，写入每个聚合容器供快照状态判定使用。
func (s *RollupService) collect(ctx context.Context, from, to time.Time, quantileMinSamples, ratioMinSamples int) (map[string]*domainAggregate, error) {
	collector := &rollupCollector{
		service:            s,
		ctx:                ctx,
		quantileMinSamples: quantileMinSamples,
		ratioMinSamples:    ratioMinSamples,
		aggregates:         make(map[string]*domainAggregate, 8),
		skipped:            make(map[string]struct{}, 2),
	}
	if err := collector.collectMetrics(from, to); err != nil {
		return nil, errors.WithStack(err)
	}
	if err := collector.collectFeedbacks(from, to); err != nil {
		return nil, errors.WithStack(err)
	}
	if err := collector.collectEnabledRules(); err != nil {
		return nil, errors.WithStack(err)
	}
	return collector.aggregates, nil
}

// upsertRollups 写入或更新窗口快照：同一（租户, 域, 层, 指标, 窗口）冲突时覆盖全部指标值。
// L2 趋势聚合与 L3 定性判定共用同一套冲突列与更新列，保证两层落库口径一致。
func upsertRollups(ctx context.Context, db *database.DB, rows []*core.IdentificationMetricRollup) error {
	if len(rows) == 0 {
		return nil
	}
	err := db.WithContext(ctx).Table(rollupTable).Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "tenant_name"}, {Name: "domain"}, {Name: "layer"}, {Name: "metric_key"},
			{Name: "window_start"}, {Name: "window_end"},
		},
		DoUpdates: clause.AssignmentColumns([]string{
			"value", "p10", "p50", "p90", "numerator", "denominator",
			"sample_size", "strata_count", "status", "detail", "generated_at", "updated_at",
		}),
	}).Create(&rows).Error
	if err != nil {
		return errors.Wrapf(err, "feedbackloop: upsert metric rollups of window %s ~ %s failed",
			rows[0].WindowStart.Format(time.RFC3339), rows[0].WindowEnd.Format(time.RFC3339))
	}
	return nil
}

// reload 回读指定窗口内的全部快照：upsert 的冲突分支不会带回主键，故以库内记录作为返回值。
func (s *RollupService) reload(ctx context.Context, from, to time.Time) ([]*core.IdentificationMetricRollup, error) {
	rows := make([]*core.IdentificationMetricRollup, 0, 64)
	err := s.core.WithContext(ctx).Table(rollupTable).
		Where("window_start = ? AND window_end = ?", from, to).
		Order("tenant_name ASC, domain ASC, metric_key ASC").
		Find(&rows).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: reload metric rollups failed")
	}
	return rows, nil
}

// RefreshTrends 重算窗口 [from, to) 内已有快照的趋势字段：对每行回看最近 baselineDays 天
// 同（租户, 域, 指标）的历史快照，重算相邻窗口变化率、7 日滚动均值、7 日按天最小二乘斜率与
// 基线 z 分数并回写。与 Evaluate 写入后的即时补写共用同一套算法，供趋势任务补算历史窗口。
//
// baselineDays 由调用方的任务载荷提供（趋势任务与评估任务同口径），保证同一窗口的重算可复现。
// 与 Evaluate 相同，本方法依赖 core 库与 raw 库（服务契约要求两者齐备）；
// 快照加载失败返回错误由调用方告警，单行回写失败只告警，不影响其余行。
func (s *RollupService) RefreshTrends(ctx context.Context, from, to time.Time, baselineDays int) error {
	if s == nil || s.core == nil {
		return errors.New("feedbackloop: rollup service has no core database")
	}
	if s.raw == nil {
		return errors.New("feedbackloop: rollup service has no raw database")
	}
	if !to.After(from) {
		return errors.Newf("feedbackloop: invalid trend window %s ~ %s",
			from.Format(time.RFC3339), to.Format(time.RFC3339))
	}
	return s.refreshTrends(ctx, from.UTC(), to.UTC(), baselineDays)
}

// writeTrends 为刚写入的窗口补写趋势字段；加载失败只告警，不阻塞本窗口已写入的主值。
func (s *RollupService) writeTrends(ctx context.Context, windowStart, windowEnd time.Time, baselineDays int) {
	if err := s.refreshTrends(ctx, windowStart, windowEnd, baselineDays); err != nil {
		s.warnf(ctx, "feedbackloop: load rollups of window %s for trends failed, err=%v",
			windowEnd.Format(time.RFC3339), err)
	}
}

// refreshTrends 加载窗口 [windowStart, windowEnd] 内的全部快照并逐行回写趋势字段：
// 快照加载失败返回错误，单行的历史查询或回写失败只告警。
func (s *RollupService) refreshTrends(ctx context.Context, windowStart, windowEnd time.Time, baselineDays int) error {
	rows := make([]*core.IdentificationMetricRollup, 0, 64)
	err := s.core.WithContext(ctx).Table(rollupTable).
		Select("tenant_name", "domain", "layer", "metric_key", "window_start", "window_end", "value").
		Where("window_start >= ? AND window_end <= ?", windowStart, windowEnd).
		Find(&rows).Error
	if err != nil {
		return errors.Wrapf(err, "feedbackloop: load rollups of window %s ~ %s for trends failed",
			windowStart.Format(time.RFC3339), windowEnd.Format(time.RFC3339))
	}
	for _, row := range rows {
		if row.Value == nil {
			continue
		}
		history, err := s.history(ctx, row, baselineDays)
		if err != nil {
			s.warnf(ctx, "feedbackloop: load rollup history of %q failed, err=%v", row.MetricKey, err)
			continue
		}
		updates := trendUpdates(row, history)
		if len(updates) == 0 {
			continue
		}
		updates["updated_at"] = time.Now().UTC()
		err = s.core.WithContext(ctx).Table(rollupTable).
			Where("tenant_name = ? AND domain = ? AND layer = ? AND metric_key = ? AND window_start = ? AND window_end = ?",
				row.TenantName, row.Domain, row.Layer, row.MetricKey, row.WindowStart, row.WindowEnd).
			Updates(updates).Error
		if err != nil {
			s.warnf(ctx, "feedbackloop: update trend fields of %q failed, err=%v", row.MetricKey, err)
		}
	}
	return nil
}

// history 回看同一（租户, 域, 层, 指标）在最近 days 天内的历史快照（不含本窗口）；
// days 即趋势基线天数，由调用方的任务载荷提供。
func (s *RollupService) history(ctx context.Context, row *core.IdentificationMetricRollup, days int) ([]rollupHistoryRow, error) {
	history := make([]rollupHistoryRow, 0, 256)
	err := s.core.WithContext(ctx).Table(rollupTable).
		Select("window_start", "window_end", "value").
		Where("tenant_name = ? AND domain = ? AND layer = ? AND metric_key = ?",
			row.TenantName, row.Domain, row.Layer, row.MetricKey).
		Where("window_end <= ? AND window_end > ?", row.WindowEnd, row.WindowEnd.AddDate(0, 0, -days)).
		Where("NOT (window_start = ? AND window_end = ?)", row.WindowStart, row.WindowEnd).
		Order("window_end ASC, window_start ASC").
		Scan(&history).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: load rollup history of %q failed", row.MetricKey)
	}
	return history, nil
}

// warnf 在 logger 可用时输出告警，聚合服务允许以 nil logger 运行。
func (s *RollupService) warnf(ctx context.Context, format string, args ...any) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.Ctx(ctx).Warnf(format, args...)
}

// counterRow 是 raw 库按（租户, 域, 维度）聚合计数器后的一行。
type counterRow struct {
	// Tenant 指标归属租户，空串表示平台级。
	Tenant string `gorm:"column:tenant"`
	// Domain 识别域，取自属性 zk.domain；取值来自枚举类 identificationDomain。
	Domain string `gorm:"column:domain"`
	// Stratum 维度取值（结果 / 原因 / 模型 / 规则 / 协议），不分维度时为空串。
	Stratum string `gorm:"column:stratum"`
	// Total 窗口内该组的计数合计。
	Total float64 `gorm:"column:total"`
}

// histogramRow 是 raw 库按（租户, 域, 维度）折叠直方图桶后的一行：
// 数组列以逗号分隔的字符串返回，避免驱动对 Array 列的扫描差异。
type histogramRow struct {
	// Tenant 指标归属租户，空串表示平台级。
	Tenant string `gorm:"column:tenant"`
	// Domain 识别域。
	Domain string `gorm:"column:domain"`
	// Stratum 分层取值（模型 / 规则 / 协议）。
	Stratum string `gorm:"column:stratum"`
	// BucketCounts 各桶计数的逗号分隔文本。
	BucketCounts string `gorm:"column:bucket_counts"`
	// ExplicitBounds 各桶上界的逗号分隔文本。
	ExplicitBounds string `gorm:"column:explicit_bounds"`
}

// gaugeRow 是 raw 库按（租户, 域）聚合仪表值后的一行。
type gaugeRow struct {
	// Tenant 指标归属租户，空串表示平台级。
	Tenant string `gorm:"column:tenant"`
	// Domain 识别域。
	Domain string `gorm:"column:domain"`
	// AvgValue 窗口内仪表值的均值。
	AvgValue float64 `gorm:"column:avg_value"`
	// MaxValue 窗口内仪表值的最大值。
	MaxValue float64 `gorm:"column:max_value"`
	// Points 窗口内数据点个数。
	Points int64 `gorm:"column:points"`
}

// coverageRow 是 raw 库按（租户, 域）统计数据完整度后的一行。
type coverageRow struct {
	// Tenant 指标归属租户，空串表示平台级。
	Tenant string `gorm:"column:tenant"`
	// Domain 识别域。
	Domain string `gorm:"column:domain"`
	// CoveredMinutes 窗口内 evaluations 覆盖的不同分钟数。
	CoveredMinutes int64 `gorm:"column:covered_minutes"`
}

// apiHitRow 是 raw 库按（租户, 域）统计命中 API 数后的一行。
type apiHitRow struct {
	// Tenant 指标归属租户，空串表示平台级。
	Tenant string `gorm:"column:tenant"`
	// Domain 识别域。
	Domain string `gorm:"column:domain"`
	// APIIDs 窗口内有命中的不同 API 标识数。
	APIIDs int64 `gorm:"column:api_ids"`
}

// feedbackCountRow 是 core 库按（租户, 域, 判定）统计反馈数量后的一行。
type feedbackCountRow struct {
	// TenantName 反馈归属租户，空串表示平台级。
	TenantName string `gorm:"column:tenant_name"`
	// Domain 识别域。
	Domain string `gorm:"column:domain"`
	// Verdict 判定结论，取值来自枚举类 identificationVerdict。
	Verdict string `gorm:"column:verdict"`
	// Total 该判定下的反馈条数。
	Total int64 `gorm:"column:total"`
}

// ruleCountRow 是 core 库按租户统计启用规则数后的一行。
type ruleCountRow struct {
	// TenantName 规则归属租户。
	TenantName string `gorm:"column:tenant_name"`
	// Total 该租户的启用规则数。
	Total int64 `gorm:"column:total"`
}

// ruleCounts 是按租户的启用规则数：平台级行（空租户）取全部租户合计，
// 因为平台级 L1 埋点本身就是跨租户汇总的。
type ruleCounts struct {
	// byTenant 按租户索引的启用规则数。
	byTenant map[string]int64
	// global 全部租户的启用规则合计。
	global int64
}

// at 返回指定租户的启用规则数；空租户返回全部租户合计。
func (c ruleCounts) at(tenant string) int64 {
	if tenant == "" {
		return c.global
	}
	return c.byTenant[tenant]
}

// rollupHistoryRow 是回看历史快照时读取的一行。
type rollupHistoryRow struct {
	// WindowStart 历史窗口起点。
	WindowStart time.Time `gorm:"column:window_start"`
	// WindowEnd 历史窗口终点。
	WindowEnd time.Time `gorm:"column:window_end"`
	// Value 历史指标主值，NULL 表示该窗口无数据。
	Value *float64 `gorm:"column:value"`
}

// histogram 是一组直方图桶：Counts 与 Bounds 一一对应，最后一个桶为无上界的溢出桶。
type histogram struct {
	// Counts 各桶的计数。
	Counts []float64
	// Bounds 各桶的上界（升序）。
	Bounds []float64
}

// total 返回桶计数合计，即该直方图的样本量。
func (h histogram) total() float64 {
	return sum(h.Counts)
}

// domainAggregate 是单个（租户, 域）在窗口内的全部聚合输入。
type domainAggregate struct {
	// Tenant 归属租户，空串表示平台级。
	Tenant string
	// Domain 识别域。
	Domain models.IdentificationDomain
	// Outcomes 按识别结果（hit / miss / error）拆分的受检单元数。
	Outcomes map[metrics.Outcome]float64
	// Skips 按跳过原因拆分的跳过数。
	Skips map[string]float64
	// Findings 识别产出量合计。
	Findings float64
	// RuleHits 按规则标识拆分的规则命中量。
	RuleHits map[string]float64
	// Duration 受检单元耗时直方图（秒）。
	Duration histogram
	// HitShare 按模型分层的规则命中占比直方图。
	HitShare map[string]histogram
	// TagsPerRecord 按模型分层的单条记录标签数直方图。
	TagsPerRecord map[string]histogram
	// HitExcess 按规则分层的命中相对余量直方图。
	HitExcess map[string]histogram
	// MissProximity 按规则分层的未命中贴近度直方图。
	MissProximity map[string]histogram
	// Similarity 按协议分层的路径模板相似度直方图。
	Similarity map[string]histogram
	// LagAvg API 快照滞后量的窗口均值。
	LagAvg float64
	// LagMax API 快照滞后量的窗口最大值。
	LagMax float64
	// LagPoints API 快照滞后量的数据点个数。
	LagPoints int64
	// SnapshotMetaCount API 快照覆盖的元信息数（窗口内最大值）。
	SnapshotMetaCount float64
	// APIHits 窗口内有命中的不同 API 标识数。
	APIHits int64
	// CoveredMinutes 窗口内 evaluations 覆盖的不同分钟数。
	CoveredMinutes int64
	// FeedbackCorrect 判定为正确的反馈数。
	FeedbackCorrect int64
	// FeedbackWrong 判定为误判的反馈数。
	FeedbackWrong int64
	// EnabledRules 该租户在该域的启用规则数。
	EnabledRules int64
	// minQuantileSamples 分位型指标的最小样本量门槛，由任务载荷的 quantileMinSamples 提供：
	// 样本量低于该值时插值不可靠，快照状态落 insufficient_data。
	minQuantileSamples int
	// minRatioSamples 比率 / 索引型指标的最小样本量门槛，由任务载荷的 ratioMinSamples 提供：
	// 样本量低于该值时只展示不解读，快照状态落 insufficient_data。
	minRatioSamples int

	// hasEvaluations 标记窗口内是否存在 evaluations 计数。
	hasEvaluations bool
	// hasSkips 标记窗口内是否存在 skips 计数。
	hasSkips bool
	// hasFindings 标记窗口内是否存在 findings 计数。
	hasFindings bool
	// hasRuleHits 标记窗口内是否存在 rule_hits 计数。
	hasRuleHits bool
}

// newDomainAggregate 创建单个（租户, 域）的聚合容器。
func newDomainAggregate(tenant string, domain models.IdentificationDomain) *domainAggregate {
	return &domainAggregate{
		Tenant:        tenant,
		Domain:        domain,
		Outcomes:      make(map[metrics.Outcome]float64, 3),
		Skips:         make(map[string]float64, 4),
		RuleHits:      make(map[string]float64, 8),
		HitShare:      make(map[string]histogram, 2),
		TagsPerRecord: make(map[string]histogram, 2),
		HitExcess:     make(map[string]histogram, 4),
		MissProximity: make(map[string]histogram, 4),
		Similarity:    make(map[string]histogram, 2),
	}
}

// outcome 返回指定识别结果的受检单元数。
func (a *domainAggregate) outcome(outcome metrics.Outcome) float64 {
	return a.Outcomes[outcome]
}

// evaluated 返回受检单元总数（E = H + M + X，跳过不计入）。
func (a *domainAggregate) evaluated() float64 {
	return a.outcome(metrics.OutcomeHit) + a.outcome(metrics.OutcomeMiss) + a.outcome(metrics.OutcomeError)
}

// skipped 返回跳过总数。
func (a *domainAggregate) skipped() float64 {
	var total float64
	for _, count := range a.Skips {
		total += count
	}
	return total
}

// feedbackTotal 返回反馈总数。
func (a *domainAggregate) feedbackTotal() int64 {
	return a.FeedbackCorrect + a.FeedbackWrong
}

// rollupCollector 承载一次窗口扫描的中间态：按（租户, 域）归并的聚合容器与已告警的未知域。
type rollupCollector struct {
	// service 聚合服务，提供数据库连接与告警能力。
	service *RollupService
	// ctx 本次聚合的上下文。
	ctx context.Context
	// quantileMinSamples 分位型指标的最小样本量门槛，来自 Evaluate 入参。
	quantileMinSamples int
	// ratioMinSamples 比率 / 索引型指标的最小样本量门槛，来自 Evaluate 入参。
	ratioMinSamples int
	// aggregates 按（租户, 域）索引的聚合容器。
	aggregates map[string]*domainAggregate
	// skipped 已告警的未知识别域，避免同一窗口内重复刷屏。
	skipped map[string]struct{}
}

// aggregateOf 返回（租户, 域）对应的聚合容器；域缺失或未登记时返回 false 并只告警一次。
func (c *rollupCollector) aggregateOf(tenant, domain string) (*domainAggregate, bool) {
	value := models.IdentificationDomain(domain)
	// 只有已登记的识别域参与聚合：空域或未登记取值一律跳过，同一窗口内只告警一次。
	switch value {
	case models.IdentificationDomainTag, models.IdentificationDomainRisk, models.IdentificationDomainAPI:
	default:
		if _, reported := c.skipped[domain]; !reported {
			c.skipped[domain] = struct{}{}
			c.service.warnf(c.ctx, "feedbackloop: skip metric points with unknown identification domain %q", domain)
		}
		return nil, false
	}
	key := tenant + "\x00" + domain
	aggregate, ok := c.aggregates[key]
	if !ok || aggregate == nil {
		aggregate = newDomainAggregate(tenant, value)
		aggregate.minQuantileSamples = c.quantileMinSamples
		aggregate.minRatioSamples = c.ratioMinSamples
		c.aggregates[key] = aggregate
	}
	return aggregate, true
}

// collectCounters 按（租户, 域, 维度）聚合一个计数器指标，并把每行分发给 apply。
func (c *rollupCollector) collectCounters(metricName, dimension string, from, to time.Time, apply func(*domainAggregate, string, float64)) error {
	query := fmt.Sprintf(`
SELECT tenant,
       JSONExtractString(attributes, 'zk.domain') AS domain,
       %s AS stratum,
       sum(value) AS total
FROM %s
WHERE timestamp >= ? AND timestamp < ? AND metric_name = ?
GROUP BY tenant, domain, stratum`, dimension, base.TableOtelMetricPoints)

	rows := make([]counterRow, 0, 32)
	if err := c.service.raw.WithContext(c.ctx).Raw(query,
		database.ToUTCDatetime64(from, 6), database.ToUTCDatetime64(to, 6), metricName).Scan(&rows).Error; err != nil {
		return errors.Wrapf(err, "feedbackloop: aggregate metric %q failed", metricName)
	}
	for _, row := range rows {
		aggregate, ok := c.aggregateOf(row.Tenant, row.Domain)
		if !ok {
			continue
		}
		apply(aggregate, row.Stratum, row.Total)
	}
	return nil
}

// collectHistograms 按（租户, 域, 维度）折叠直方图桶后分发给 apply。
// 桶计数用 sumForEach 逐桶累加，桶边界取窗口内最新的数据点（同一指标的分桶边界稳定，
// 取最新值即可，避免不同数据点的边界顺序差异）。
func (c *rollupCollector) collectHistograms(metricName, dimension string, from, to time.Time, apply func(*domainAggregate, string, histogram)) error {
	query := fmt.Sprintf(`
SELECT tenant,
       JSONExtractString(attributes, 'zk.domain') AS domain,
       %s AS stratum,
       arrayStringConcat(arrayMap(x -> toString(x), sumForEach(bucket_counts)), ',') AS bucket_counts,
       arrayStringConcat(arrayMap(x -> toString(x), argMax(explicit_bounds, timestamp)), ',') AS explicit_bounds
FROM %s
WHERE timestamp >= ? AND timestamp < ? AND metric_name = ?
GROUP BY tenant, domain, stratum`, dimension, base.TableOtelMetricPoints)

	rows := make([]histogramRow, 0, 32)
	if err := c.service.raw.WithContext(c.ctx).Raw(query,
		database.ToUTCDatetime64(from, 6), database.ToUTCDatetime64(to, 6), metricName).Scan(&rows).Error; err != nil {
		return errors.Wrapf(err, "feedbackloop: aggregate histogram %q failed", metricName)
	}
	for _, row := range rows {
		aggregate, ok := c.aggregateOf(row.Tenant, row.Domain)
		if !ok {
			continue
		}
		buckets := histogram{
			Counts: parseFloatList(row.BucketCounts),
			Bounds: parseFloatList(row.ExplicitBounds),
		}
		if len(buckets.Counts) == 0 {
			continue
		}
		apply(aggregate, row.Stratum, buckets)
	}
	return nil
}

// collectGauges 按（租户, 域）聚合一个仪表值指标（均值与最大值）。
func (c *rollupCollector) collectGauges(metricName string, from, to time.Time, apply func(*domainAggregate, gaugeRow)) error {
	query := fmt.Sprintf(`
SELECT tenant,
       JSONExtractString(attributes, 'zk.domain') AS domain,
       avg(value) AS avg_value,
       max(value) AS max_value,
       count() AS points
FROM %s
WHERE timestamp >= ? AND timestamp < ? AND metric_name = ?
GROUP BY tenant, domain`, base.TableOtelMetricPoints)

	rows := make([]gaugeRow, 0, 16)
	if err := c.service.raw.WithContext(c.ctx).Raw(query,
		database.ToUTCDatetime64(from, 6), database.ToUTCDatetime64(to, 6), metricName).Scan(&rows).Error; err != nil {
		return errors.Wrapf(err, "feedbackloop: aggregate gauge %q failed", metricName)
	}
	for _, row := range rows {
		aggregate, ok := c.aggregateOf(row.Tenant, row.Domain)
		if !ok {
			continue
		}
		apply(aggregate, row)
	}
	return nil
}

// collectMetrics 扫描窗口内的全部 L1 指标并归并到聚合容器。
func (c *rollupCollector) collectMetrics(from, to time.Time) error {
	if err := c.collectCoverage(from, to); err != nil {
		return err
	}
	// 识别结果：命中 / 未命中 / 出错。
	err := c.collectCounters(metrics.MetricEvaluations, dimensionOutcome, from, to,
		func(a *domainAggregate, stratum string, total float64) {
			a.hasEvaluations = true
			a.Outcomes[metrics.Outcome(stratum)] += total
		})
	if err != nil {
		return err
	}
	// 跳过：按原因拆分。
	err = c.collectCounters(metrics.MetricSkips, dimensionReason, from, to,
		func(a *domainAggregate, stratum string, total float64) {
			a.hasSkips = true
			a.Skips[stratum] += total
		})
	if err != nil {
		return err
	}
	// 识别产出量。
	err = c.collectCounters(metrics.MetricFindings, dimensionNone, from, to,
		func(a *domainAggregate, _ string, total float64) {
			a.hasFindings = true
			a.Findings += total
		})
	if err != nil {
		return err
	}
	// 规则命中量：按规则标识拆分，供集中度与活跃率计算。
	err = c.collectCounters(metrics.MetricRuleHits, dimensionRule, from, to,
		func(a *domainAggregate, stratum string, total float64) {
			if stratum == "" {
				return
			}
			a.hasRuleHits = true
			a.RuleHits[stratum] += total
		})
	if err != nil {
		return err
	}
	// 受检单元耗时直方图（秒）。
	err = c.collectHistograms(metrics.MetricDuration, dimensionNone, from, to,
		func(a *domainAggregate, _ string, buckets histogram) {
			a.Duration = buckets
		})
	if err != nil {
		return err
	}
	// 标签域：规则命中占比与单条记录标签数，均按模型分层。
	err = c.collectHistograms(metrics.MetricTagRuleHitShare, dimensionModel, from, to,
		func(a *domainAggregate, stratum string, buckets histogram) {
			a.HitShare[stratum] = buckets
		})
	if err != nil {
		return err
	}
	err = c.collectHistograms(metrics.MetricTagTagsPerRecord, dimensionModel, from, to,
		func(a *domainAggregate, stratum string, buckets histogram) {
			a.TagsPerRecord[stratum] = buckets
		})
	if err != nil {
		return err
	}
	// 风险域：命中相对余量与未命中贴近度，均按规则分层。
	err = c.collectHistograms(metrics.MetricRiskHitExcessRatio, dimensionRule, from, to,
		func(a *domainAggregate, stratum string, buckets histogram) {
			a.HitExcess[stratum] = buckets
		})
	if err != nil {
		return err
	}
	err = c.collectHistograms(metrics.MetricRiskMissProximity, dimensionRule, from, to,
		func(a *domainAggregate, stratum string, buckets histogram) {
			a.MissProximity[stratum] = buckets
		})
	if err != nil {
		return err
	}
	// API 域：路径模板相似度按协议分层；滞后量与快照元信息数为仪表值。
	err = c.collectHistograms(metrics.MetricAPISimilarity, dimensionProtocol, from, to,
		func(a *domainAggregate, stratum string, buckets histogram) {
			a.Similarity[stratum] = buckets
		})
	if err != nil {
		return err
	}
	err = c.collectGauges(metrics.MetricAPILag, from, to, func(a *domainAggregate, row gaugeRow) {
		a.LagAvg = row.AvgValue
		a.LagMax = row.MaxValue
		a.LagPoints = row.Points
	})
	if err != nil {
		return err
	}
	err = c.collectGauges(metrics.MetricAPISnapshotMetaCount, from, to, func(a *domainAggregate, row gaugeRow) {
		a.SnapshotMetaCount = row.MaxValue
	})
	if err != nil {
		return err
	}
	return c.collectAPIActivity(from, to)
}

// collectAPIActivity 统计窗口内有命中的不同 API 数（api_active_rate 的分子）。
func (c *rollupCollector) collectAPIActivity(from, to time.Time) error {
	query := fmt.Sprintf(`
SELECT tenant,
       JSONExtractString(attributes, 'zk.domain') AS domain,
       uniqExact(JSONExtractString(attributes, 'zk.api.id')) AS api_ids
FROM %s
WHERE timestamp >= ? AND timestamp < ? AND metric_name = ?
  AND JSONExtractString(attributes, 'zk.api.id') != ''
GROUP BY tenant, domain`, base.TableOtelMetricPoints)

	rows := make([]apiHitRow, 0, 8)
	if err := c.service.raw.WithContext(c.ctx).Raw(query,
		database.ToUTCDatetime64(from, 6), database.ToUTCDatetime64(to, 6), metrics.MetricAPIMatches).Scan(&rows).Error; err != nil {
		return errors.Wrapf(err, "feedbackloop: aggregate metric %q failed", metrics.MetricAPIMatches)
	}
	for _, row := range rows {
		aggregate, ok := c.aggregateOf(row.Tenant, row.Domain)
		if !ok {
			continue
		}
		aggregate.APIHits = row.APIIDs
	}
	return nil
}

// collectCoverage 统计各（租户, 域）在窗口内 evaluations 覆盖的不同分钟数。
func (c *rollupCollector) collectCoverage(from, to time.Time) error {
	query := fmt.Sprintf(`
SELECT tenant,
       JSONExtractString(attributes, 'zk.domain') AS domain,
       uniqExact(toStartOfMinute(timestamp)) AS covered_minutes
FROM %s
WHERE timestamp >= ? AND timestamp < ? AND metric_name = ?
GROUP BY tenant, domain`, base.TableOtelMetricPoints)

	rows := make([]coverageRow, 0, 8)
	if err := c.service.raw.WithContext(c.ctx).Raw(query,
		database.ToUTCDatetime64(from, 6), database.ToUTCDatetime64(to, 6), metrics.MetricEvaluations).Scan(&rows).Error; err != nil {
		return errors.Wrapf(err, "feedbackloop: aggregate metric %q failed", metrics.MetricEvaluations)
	}
	for _, row := range rows {
		aggregate, ok := c.aggregateOf(row.Tenant, row.Domain)
		if !ok {
			continue
		}
		aggregate.CoveredMinutes = row.CoveredMinutes
	}
	return nil
}

// collectFeedbacks 从 core 库按（租户, 域, 判定）统计窗口内的反馈数量，
// 并为没有 L1 数据的租户 / 域创建聚合容器（反馈类指标据此产出）。
func (c *rollupCollector) collectFeedbacks(from, to time.Time) error {
	rows := make([]feedbackCountRow, 0, 8)
	err := c.service.core.WithContext(c.ctx).Model(&core.IdentificationFeedback{}).
		Select("tenant_name", "domain", "verdict", "COUNT(*) AS total").
		Where("created_at >= ? AND created_at < ?", from, to).
		Group("tenant_name, domain, verdict").
		Scan(&rows).Error
	if err != nil {
		return errors.Wrapf(err, "feedbackloop: count identification feedbacks failed")
	}
	for _, row := range rows {
		aggregate, ok := c.aggregateOf(row.TenantName, row.Domain)
		if !ok {
			continue
		}
		switch models.IdentificationVerdict(row.Verdict) {
		case models.IdentificationVerdictCorrect:
			aggregate.FeedbackCorrect += row.Total
		case models.IdentificationVerdictWrong:
			aggregate.FeedbackWrong += row.Total
		}
	}
	return nil
}

// collectEnabledRules 统计标签规则与标签事件规则的启用数（租户维度 + 全部租户合计）。
func (c *rollupCollector) collectEnabledRules() error {
	tagCounts, err := c.countEnabledRules(&tag.TagRule{})
	if err != nil {
		return err
	}
	riskCounts, err := c.countEnabledRules(&tag.TagEventRule{})
	if err != nil {
		return err
	}
	for _, aggregate := range c.aggregates {
		switch aggregate.Domain {
		case models.IdentificationDomainTag:
			aggregate.EnabledRules = tagCounts.at(aggregate.Tenant)
		case models.IdentificationDomainRisk:
			aggregate.EnabledRules = riskCounts.at(aggregate.Tenant)
		}
	}
	return nil
}

// countEnabledRules 统计单个规则表的启用规则数：按租户分组，并汇总全部租户合计。
func (c *rollupCollector) countEnabledRules(model any) (ruleCounts, error) {
	rows := make([]ruleCountRow, 0, 8)
	err := c.service.core.WithContext(c.ctx).Model(model).
		Select("tenant_name", "COUNT(*) AS total").
		Where("enabled = ?", true).
		Group("tenant_name").
		Scan(&rows).Error
	if err != nil {
		return ruleCounts{}, errors.Wrapf(err, "feedbackloop: count enabled rules failed")
	}
	counts := ruleCounts{byTenant: make(map[string]int64, len(rows))}
	for _, row := range rows {
		counts.byTenant[row.TenantName] = row.Total
		counts.global += row.Total
	}
	return counts, nil
}

// rollups 把单个（租户, 域）的聚合输入展开为窗口快照行：
// 通用指标三域共有，域内指标按识别域产出，其余域的行不会被创建。
func (a *domainAggregate) rollups(windowStart, windowEnd, generatedAt time.Time) []*core.IdentificationMetricRollup {
	rows := make([]*core.IdentificationMetricRollup, 0, 16)
	add := func(key string) *core.IdentificationMetricRollup {
		row := &core.IdentificationMetricRollup{
			TenantName:  a.Tenant,
			Domain:      a.Domain,
			Layer:       models.IdentificationMetricLayerTrend,
			MetricKey:   models.IdentificationMetricKey(key),
			WindowStart: windowStart,
			WindowEnd:   windowEnd,
			Status:      models.IdentificationMetricRollupStatusUnavailable,
			Detail:      datatypes.JSON(emptyDetail),
			GeneratedAt: generatedAt,
		}
		rows = append(rows, row)
		return row
	}

	a.appendCommon(add, windowStart, windowEnd)
	switch a.Domain {
	case models.IdentificationDomainTag:
		a.appendTag(add)
	case models.IdentificationDomainRisk:
		a.appendRisk(add)
	case models.IdentificationDomainAPI:
		a.appendAPI(add)
	}
	return rows
}

// appendCommon 产出三域通用的趋势指标。
func (a *domainAggregate) appendCommon(add func(string) *core.IdentificationMetricRollup, windowStart, windowEnd time.Time) {
	evaluated := a.evaluated()
	hit := a.outcome(metrics.OutcomeHit)
	errors := a.outcome(metrics.OutcomeError)
	rated := a.FeedbackCorrect + a.FeedbackWrong

	// 命中率 H / E。
	setRatio(add(metrics.MetricTrendHitRate), hit, evaluated, int64(evaluated), a.ratioStatus(a.hasEvaluations, evaluated, int64(evaluated)))
	// 错误率 X / E。
	setRatio(add(metrics.MetricTrendErrorRate), errors, evaluated, int64(evaluated), a.ratioStatus(a.hasEvaluations, evaluated, int64(evaluated)))

	// 耗时分位：分桶边界为秒，落库统一换算为毫秒，主值取 P50。
	duration := add(metrics.MetricTrendDurationMs)
	if len(a.Duration.Counts) > 0 {
		duration.StrataCount = 1
		samples := a.Duration.total()
		p50 := quantileOf(a.Duration, metrics.QuantileP50) * durationSecondsToMs
		p90 := quantileOf(a.Duration, metrics.QuantileP90) * durationSecondsToMs
		duration.Value = float64Ptr(p50)
		duration.P50 = float64Ptr(p50)
		duration.P90 = float64Ptr(p90)
		duration.SampleSize = int64(samples)
		duration.Status = a.quantileStatus(true, samples, 1)
	}

	// 数据完整度：evaluations 覆盖的分钟数 / 窗口总分钟数。
	// 该比率的分母是窗口本身的分钟数（15 分钟窗口上限即 15），故不套用 30 样本门槛，
	// 只要求覆盖分钟数非零，否则窗口内没有任何评估样本。
	completeness := add(metrics.MetricTrendDataCompleteness)
	windowMinutes := int64(windowEnd.Sub(windowStart) / time.Minute)
	completeness.Numerator = float64Ptr(float64(a.CoveredMinutes))
	completeness.Denominator = float64Ptr(float64(windowMinutes))
	completeness.SampleSize = a.CoveredMinutes
	switch {
	case !a.hasEvaluations:
		completeness.Status = models.IdentificationMetricRollupStatusUnavailable
	case a.CoveredMinutes == 0 || windowMinutes == 0:
		completeness.Status = models.IdentificationMetricRollupStatusInsufficient
		completeness.Value = float64Ptr(ratio(float64(a.CoveredMinutes), float64(windowMinutes)))
	default:
		completeness.Status = models.IdentificationMetricRollupStatusOK
		completeness.Value = float64Ptr(ratio(float64(a.CoveredMinutes), float64(windowMinutes)))
	}

	// 反馈量 FC + FW：计数型，无样本门槛。
	volume := add(metrics.MetricTrendFeedbackVolume)
	volume.SampleSize = rated
	if a.feedbackTotal() > 0 {
		volume.Value = float64Ptr(float64(rated))
		volume.Status = models.IdentificationMetricRollupStatusOK
	}

	// 反馈覆盖率 (FC + FW) / H。
	setRatio(add(metrics.MetricTrendFeedbackToHit), float64(rated), hit, rated, a.ratioStatus(a.hasEvaluations, hit, rated))

	// 反馈一致率 FC / (FC + FW)，附 Wilson 95% 区间。
	agreement := add(metrics.MetricTrendFeedbackAgreement)
	agreement.Numerator = float64Ptr(float64(a.FeedbackCorrect))
	agreement.Denominator = float64Ptr(float64(rated))
	agreement.SampleSize = rated
	if a.feedbackTotal() == 0 {
		agreement.Status = models.IdentificationMetricRollupStatusUnavailable
	} else {
		agreement.Value = float64Ptr(ratio(float64(a.FeedbackCorrect), float64(rated)))
		agreement.Status = a.ratioStatus(true, float64(rated), rated)
		low, high := wilsonInterval(a.FeedbackCorrect, rated)
		agreement.Detail = detailJSON(map[string]any{
			"wilsonLow":  low,
			"wilsonHigh": high,
			"confidence": confidenceLevel,
		})
	}
}

// appendTag 产出标签域趋势指标。
func (a *domainAggregate) appendTag(add func(string) *core.IdentificationMetricRollup) {
	// 规则命中占比：模型层内分位，跨模型取中位。
	a.appendStrataQuantiles(add(metrics.MetricTrendTagRuleHitShare), a.HitShare)
	// 单条记录标签数：模型层内分位，跨模型取中位。
	a.appendStrataQuantiles(add(metrics.MetricTrendTagTagsPerRecord), a.TagsPerRecord)
	// 规则集中度与活跃度。
	a.appendRuleConcentration(add, ruleRollupKeys{
		hhi:         metrics.MetricTrendTagRuleFindingHHI,
		top1:        metrics.MetricTrendTagTop1RuleShare,
		activeRate:  metrics.MetricTrendTagRuleActiveRate,
		silentCount: metrics.MetricTrendTagSilentRuleCount,
	})
}

// appendRisk 产出风险域趋势指标。
func (a *domainAggregate) appendRisk(add func(string) *core.IdentificationMetricRollup) {
	evaluated := a.evaluated()
	hit := a.outcome(metrics.OutcomeHit)
	skipped := a.skipped()

	// 条件命中率 H / E（风险域口径，与通用命中率同源）。
	setRatio(add(metrics.MetricTrendRiskConditionHitRate), hit, evaluated, int64(evaluated),
		a.ratioStatus(a.hasEvaluations, evaluated, int64(evaluated)))
	// 命中相对余量：规则层内分位，跨规则取中位。
	a.appendStrataQuantiles(add(metrics.MetricTrendRiskHitExcessRatio), a.HitExcess)
	// 未命中贴近度：规则层内 P90，跨规则取中位，主值与 P90 同值。
	a.appendMissProximity(add(metrics.MetricTrendRiskMissProximity), a.MissProximity)
	// 每命中条件产出的事件数 F / H。
	setRatio(add(metrics.MetricTrendRiskEventsPerHitCondition), a.Findings, hit, int64(hit),
		a.ratioStatus(a.hasFindings && a.hasEvaluations, hit, int64(hit)))
	// 规则集中度与活跃度。
	a.appendRuleConcentration(add, ruleRollupKeys{
		hhi:         metrics.MetricTrendRiskRuleFindingHHI,
		top1:        metrics.MetricTrendRiskTop1RuleShare,
		activeRate:  metrics.MetricTrendRiskRuleActiveRate,
		silentCount: metrics.MetricTrendRiskSilentRuleCount,
	})
	// 跳过率 K / (E + K)。
	conditions := evaluated + skipped
	setRatio(add(metrics.MetricTrendRiskSkipRate), skipped, conditions, int64(conditions),
		a.ratioStatus(a.hasEvaluations || a.hasSkips, conditions, int64(conditions)))
}

// appendAPI 产出 API 域趋势指标。
func (a *domainAggregate) appendAPI(add func(string) *core.IdentificationMetricRollup) {
	evaluated := a.evaluated()
	hit := a.outcome(metrics.OutcomeHit)
	miss := a.outcome(metrics.OutcomeMiss)
	skipped := a.skipped()

	// API 命中率 H / E。
	setRatio(add(metrics.MetricTrendAPIHitRate), hit, evaluated, int64(evaluated),
		a.ratioStatus(a.hasEvaluations, evaluated, int64(evaluated)))
	// API 漏判率 M / E。
	setRatio(add(metrics.MetricTrendAPIMissRate), miss, evaluated, int64(evaluated),
		a.ratioStatus(a.hasEvaluations, evaluated, int64(evaluated)))
	// 相似度：协议层内分位，跨协议取中位。
	a.appendStrataQuantiles(add(metrics.MetricTrendAPISimilarity), a.Similarity)

	// 活跃率：有命中的 API 数 / 快照覆盖的元信息数。
	active := add(metrics.MetricTrendAPIActiveRate)
	active.Numerator = float64Ptr(float64(a.APIHits))
	active.Denominator = float64Ptr(a.SnapshotMetaCount)
	active.SampleSize = int64(a.SnapshotMetaCount)
	switch {
	case a.SnapshotMetaCount <= 0:
		active.Status = models.IdentificationMetricRollupStatusUnavailable
	case a.APIHits < int64(a.minRatioSamples):
		active.Status = models.IdentificationMetricRollupStatusInsufficient
		active.Value = float64Ptr(ratio(float64(a.APIHits), a.SnapshotMetaCount))
	default:
		active.Status = models.IdentificationMetricRollupStatusOK
		active.Value = float64Ptr(ratio(float64(a.APIHits), a.SnapshotMetaCount))
	}

	// 快照滞后量：仪表值口径，无样本门槛。
	lagAvg := add(metrics.MetricTrendAPILagAvg)
	lagAvg.SampleSize = a.LagPoints
	if a.LagPoints > 0 {
		lagAvg.Value = float64Ptr(a.LagAvg)
		lagAvg.Status = models.IdentificationMetricRollupStatusOK
	}
	lagMax := add(metrics.MetricTrendAPILagMax)
	lagMax.SampleSize = a.LagPoints
	if a.LagPoints > 0 {
		lagMax.Value = float64Ptr(a.LagMax)
		lagMax.Status = models.IdentificationMetricRollupStatusOK
	}

	// 按原因的跳过率：主值为总跳过率，detail 保留各原因计数。
	byReason := add(metrics.MetricTrendAPISkipRateByReason)
	conditions := evaluated + skipped
	setRatio(byReason, skipped, conditions, int64(conditions),
		a.ratioStatus(a.hasEvaluations || a.hasSkips, conditions, int64(conditions)))
	reasons := make(map[string]float64, len(a.Skips))
	for reason, count := range a.Skips {
		if reason == "" {
			reason = "unknown"
		}
		reasons[reason] = count
	}
	byReason.Detail = detailJSON(map[string]any{"reasons": reasons, "totalSkips": skipped})
}

// ruleRollupKeys 是规则类指标键的分组：不同识别域共用同一套集中度与活跃度算法。
type ruleRollupKeys struct {
	// hhi 规则命中集中度（HHI）。
	hhi string
	// top1 规则命中首位占比。
	top1 string
	// activeRate 规则活跃率。
	activeRate string
	// silentCount 静默规则数。
	silentCount string
}

// appendRuleConcentration 写入规则集中度（HHI、Top1 占比）与活跃度（活跃率、静默规则数）。
// 集中度以规则命中量为分母且需 minRatioSamples 门槛；活跃率以启用规则数为样本。
func (a *domainAggregate) appendRuleConcentration(add func(string) *core.IdentificationMetricRollup, keys ruleRollupKeys) {
	hits := make([]float64, 0, len(a.RuleHits))
	for _, count := range a.RuleHits {
		hits = append(hits, count)
	}
	total := sum(hits)
	active := 0
	for _, count := range hits {
		if count > 0 {
			active++
		}
	}
	enabled := a.EnabledRules
	concentrationStatus := a.ratioStatus(a.hasRuleHits, total, int64(total))
	activeStatus := a.ratioStatus(a.hasRuleHits || enabled > 0, float64(enabled), enabled)

	hhiRow := add(keys.hhi)
	hhiRow.SampleSize = int64(total)
	hhiRow.StrataCount = active
	hhiRow.Status = concentrationStatus
	if concentrationStatus != models.IdentificationMetricRollupStatusUnavailable {
		hhiRow.Value = float64Ptr(hhi(hits))
	}

	topRow := add(keys.top1)
	topRow.Numerator = float64Ptr(maxOf(hits))
	topRow.Denominator = float64Ptr(total)
	topRow.SampleSize = int64(total)
	topRow.StrataCount = active
	topRow.Status = concentrationStatus
	if concentrationStatus != models.IdentificationMetricRollupStatusUnavailable {
		topRow.Value = float64Ptr(topShare(hits))
	}

	activeRow := add(keys.activeRate)
	activeRow.Numerator = float64Ptr(float64(active))
	activeRow.Denominator = float64Ptr(float64(enabled))
	activeRow.SampleSize = enabled
	activeRow.StrataCount = int(enabled)
	activeRow.Status = activeStatus
	if activeStatus != models.IdentificationMetricRollupStatusUnavailable {
		activeRow.Value = float64Ptr(ratio(float64(active), float64(enabled)))
	}

	silentRow := add(keys.silentCount)
	silentRow.StrataCount = int(enabled)
	silentRow.Status = activeStatus
	if activeStatus != models.IdentificationMetricRollupStatusUnavailable {
		silent := enabled - int64(active)
		if silent < 0 {
			silent = 0
		}
		silentRow.Value = float64Ptr(float64(silent))
	}
}

// appendStrataQuantiles 写入跨分层取中位的分位指标：P10 / P50 / P90 与主值 P50。
func (a *domainAggregate) appendStrataQuantiles(row *core.IdentificationMetricRollup, strata map[string]histogram) {
	p10, p50, p90, samples, used := strataQuantiles(strata)
	row.StrataCount = used
	row.SampleSize = int64(samples)
	if used == 0 {
		return
	}
	row.Value = float64Ptr(p50)
	row.P10 = float64Ptr(p10)
	row.P50 = float64Ptr(p50)
	row.P90 = float64Ptr(p90)
	row.Status = a.quantileStatus(true, samples, used)
}

// appendMissProximity 写入未命中贴近度：规则层内 P90，跨规则取中位，主值与 P90 同值。
func (a *domainAggregate) appendMissProximity(row *core.IdentificationMetricRollup, strata map[string]histogram) {
	p90s := make([]float64, 0, len(strata))
	var samples float64
	for _, buckets := range strata {
		total := buckets.total()
		if total <= 0 {
			continue
		}
		samples += total
		p90s = append(p90s, quantileOf(buckets, metrics.QuantileP90))
	}
	row.StrataCount = len(p90s)
	row.SampleSize = int64(samples)
	if len(p90s) == 0 {
		return
	}
	value := median(p90s)
	row.Value = float64Ptr(value)
	row.P90 = float64Ptr(value)
	row.Status = a.quantileStatus(true, samples, len(p90s))
}

// setRatio 把比率型指标的分子、分母、主值与样本量写入行，状态由调用方给定；
// 状态为 unavailable 时主值留空，其余状态即使样本不足也写入计算结果便于观察。
func setRatio(row *core.IdentificationMetricRollup, numerator, denominator float64, sample int64, status models.IdentificationMetricRollupStatus) {
	row.Numerator = float64Ptr(numerator)
	row.Denominator = float64Ptr(denominator)
	row.SampleSize = sample
	row.Status = status
	if status == models.IdentificationMetricRollupStatusUnavailable {
		return
	}
	row.Value = float64Ptr(ratio(numerator, denominator))
}

// ratioStatus 返回比率型指标的快照状态：无数据源为 unavailable，
// 分母为零或样本不足为 insufficient_data，否则为 ok。
// 样本门槛取自聚合容器的 minRatioSamples（由任务载荷的 ratioMinSamples 提供）。
func (a *domainAggregate) ratioStatus(present bool, denominator float64, sample int64) models.IdentificationMetricRollupStatus {
	switch {
	case !present:
		return models.IdentificationMetricRollupStatusUnavailable
	case denominator <= 0 || sample < int64(a.minRatioSamples):
		return models.IdentificationMetricRollupStatusInsufficient
	default:
		return models.IdentificationMetricRollupStatusOK
	}
}

// quantileStatus 返回分位型指标的快照状态：无分层样本为 unavailable，样本不足为 insufficient_data。
// 样本门槛取自聚合容器的 minQuantileSamples（由任务载荷的 quantileMinSamples 提供）。
func (a *domainAggregate) quantileStatus(present bool, sample float64, strata int) models.IdentificationMetricRollupStatus {
	switch {
	case !present || strata == 0:
		return models.IdentificationMetricRollupStatusUnavailable
	case sample < float64(a.minQuantileSamples):
		return models.IdentificationMetricRollupStatusInsufficient
	default:
		return models.IdentificationMetricRollupStatusOK
	}
}

// trendUpdates 由历史快照与当前行计算趋势字段更新集合：无法计算的字段不写入（保持 NULL）。
func trendUpdates(current *core.IdentificationMetricRollup, history []rollupHistoryRow) map[string]any {
	updates := make(map[string]any, 4)
	if current == nil || current.Value == nil {
		return updates
	}
	value := *current.Value

	// 相邻窗口变化率：取窗口起点早于当前的最新一条历史值（相邻一次调度的窗口）。
	var previous *float64
	var previousStart time.Time
	for _, row := range history {
		if row.Value == nil || !row.WindowStart.Before(current.WindowStart) {
			continue
		}
		if previous != nil && !row.WindowStart.After(previousStart) {
			continue
		}
		previous = row.Value
		previousStart = row.WindowStart
	}
	if previous != nil && *previous != 0 {
		updates["delta_ratio"] = (value - *previous) / *previous
	}

	// 7 日滚动均值与按天最小二乘斜率。
	sevenDays := current.WindowEnd.AddDate(0, 0, -7)
	recent := make([]float64, 0, len(history))
	daily := make(map[int64][]float64, 7)
	for _, row := range history {
		if row.Value == nil || !row.WindowEnd.After(sevenDays) {
			continue
		}
		recent = append(recent, *row.Value)
		day := row.WindowEnd.UTC().Unix() / int64(24*time.Hour/time.Second)
		daily[day] = append(daily[day], *row.Value)
	}
	if len(recent) > 0 {
		updates["rolling_mean_7d"] = sum(recent) / float64(len(recent))
	}
	days := make([]int64, 0, len(daily))
	for day := range daily {
		days = append(days, day)
	}
	slices.Sort(days)
	if len(days) > 1 {
		points := make([]trendPoint, 0, len(days))
		for _, day := range days {
			values := daily[day]
			points = append(points, trendPoint{
				X: float64(day - days[0]),
				Y: sum(values) / float64(len(values)),
			})
		}
		if slope, ok := linearSlope(points); ok {
			updates["slope_7d"] = slope
		}
	}

	// 28 日 z 分数：基线为窗口内全部历史值（不含当前行），历史不足或标准差为零时留空。
	baseline := make([]float64, 0, len(history))
	for _, row := range history {
		if row.Value == nil {
			continue
		}
		baseline = append(baseline, *row.Value)
	}
	if mean, stddev, ok := meanStddev(baseline); ok && stddev > 0 {
		updates["zscore_28d"] = (value - mean) / stddev
	}
	return updates
}

// trendPoint 是按天聚合后的最小二乘拟合点：X 为相对首日的天序号，Y 为当日均值。
type trendPoint struct {
	// X 相对首日的天序号。
	X float64
	// Y 当日均值。
	Y float64
}

// durationSecondsToMs 把 duration 直方图的秒级样本换算为毫秒的系数。
const durationSecondsToMs = 1000

// parseFloatList 解析 ClickHouse 折叠后的逗号分隔数值文本；空文本返回空切片。
func parseFloatList(text string) []float64 {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	fields := strings.Split(text, ",")
	values := make([]float64, 0, len(fields))
	for _, field := range fields {
		value, err := strconv.ParseFloat(strings.TrimSpace(field), 64)
		if err != nil {
			return nil
		}
		values = append(values, value)
	}
	return values
}

// quantileOf 按桶内线性插值计算单个直方图的 q 分位：
// P_q = lower + (q*N - cum_prev) / count * (upper - lower)。
// 样本量为 0 时返回 0；首个桶的下界按 0 处理，溢出桶（无上界）取最后一个边界。
func quantileOf(buckets histogram, q float64) float64 {
	counts, bounds := buckets.Counts, buckets.Bounds
	total := sum(counts)
	if total <= 0 || len(counts) == 0 {
		return 0
	}
	rank := q * total
	cumulative := 0.0
	for index, count := range counts {
		if count <= 0 {
			continue
		}
		previous := cumulative
		cumulative += count
		if rank > cumulative {
			continue
		}
		lower := 0.0
		if index > 0 && index-1 < len(bounds) {
			lower = bounds[index-1]
		}
		upper := lower
		if index < len(bounds) {
			upper = bounds[index]
		}
		if upper <= lower {
			return lower
		}
		return lower + (rank-previous)/count*(upper-lower)
	}
	// 浮点误差导致 rank 超出累计值时，取最后一个桶的上界。
	if len(bounds) > 0 {
		return bounds[len(bounds)-1]
	}
	return 0
}

// strataQuantiles 计算分层分位：层内按桶插值求分位，再对同一分位跨层取中位，
// 使指标口径不受单层样本规模影响；返回 P10 / P50 / P90、样本合计与有效层数。
func strataQuantiles(strata map[string]histogram) (p10, p50, p90, samples float64, used int) {
	if len(strata) == 0 {
		return 0, 0, 0, 0, 0
	}
	keys := make([]string, 0, len(strata))
	for key := range strata {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	low := make([]float64, 0, len(strata))
	middle := make([]float64, 0, len(strata))
	high := make([]float64, 0, len(strata))
	for _, key := range keys {
		buckets := strata[key]
		total := buckets.total()
		if total <= 0 {
			continue
		}
		used++
		samples += total
		low = append(low, quantileOf(buckets, metrics.QuantileP10))
		middle = append(middle, quantileOf(buckets, metrics.QuantileP50))
		high = append(high, quantileOf(buckets, metrics.QuantileP90))
	}
	return median(low), median(middle), median(high), samples, used
}

// median 返回中位数：偶数个样本取中间两值的均值，空样本返回 0。
func median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	slices.Sort(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}

// hhi 返回赫芬达尔—赫希曼指数 Σ(share_i²)，分母为 0 时返回 0。
func hhi(values []float64) float64 {
	total := sum(values)
	if total <= 0 {
		return 0
	}
	index := 0.0
	for _, value := range values {
		share := value / total
		index += share * share
	}
	return index
}

// topShare 返回首位占比 max(value_i) / Σvalue_i，分母为 0 时返回 0。
func topShare(values []float64) float64 {
	total := sum(values)
	if total <= 0 {
		return 0
	}
	return maxOf(values) / total
}

// wilsonInterval 返回二项比例的 Wilson 置信区间（置信水平见 confidenceLevel）；
// total 为 0 时返回 (0, 0)。
func wilsonInterval(success, total int64) (float64, float64) {
	if total <= 0 {
		return 0, 0
	}
	n := float64(total)
	p := float64(success) / n
	denominator := 1 + confidenceZ*confidenceZ/n
	center := (p + confidenceZ*confidenceZ/(2*n)) / denominator
	margin := confidenceZ * math.Sqrt(p*(1-p)/n+confidenceZ*confidenceZ/(4*n*n)) / denominator
	return math.Max(0, center-margin), math.Min(1, center+margin)
}

// linearSlope 返回最小二乘斜率；样本不足两点或横坐标无差异时返回 (0, false)。
func linearSlope(points []trendPoint) (float64, bool) {
	if len(points) < 2 {
		return 0, false
	}
	var sumX, sumY float64
	for _, point := range points {
		sumX += point.X
		sumY += point.Y
	}
	meanX := sumX / float64(len(points))
	meanY := sumY / float64(len(points))
	var numerator, denominator float64
	for _, point := range points {
		dx := point.X - meanX
		numerator += dx * (point.Y - meanY)
		denominator += dx * dx
	}
	if denominator == 0 {
		return 0, false
	}
	return numerator / denominator, true
}

// meanStddev 返回均值与总体标准差；样本不足两点时返回 (0, 0, false)。
func meanStddev(values []float64) (float64, float64, bool) {
	if len(values) < 2 {
		return 0, 0, false
	}
	mean := sum(values) / float64(len(values))
	var squared float64
	for _, value := range values {
		delta := value - mean
		squared += delta * delta
	}
	return mean, math.Sqrt(squared / float64(len(values))), true
}

// sum 返回切片元素合计。
func sum(values []float64) float64 {
	total := 0.0
	for _, value := range values {
		total += value
	}
	return total
}

// maxOf 返回切片最大元素，空切片返回 0。
func maxOf(values []float64) float64 {
	maximum := 0.0
	for _, value := range values {
		if value > maximum {
			maximum = value
		}
	}
	return maximum
}

// ratio 返回 numerator / denominator；分母不为正时返回 0，避免无样本窗口产生 NaN/Inf。
func ratio(numerator, denominator float64) float64 {
	if denominator <= 0 {
		return 0
	}
	return numerator / denominator
}

// float64Ptr 返回 float64 值的指针，用于「有值 / 无值」语义明确的列。
func float64Ptr(value float64) *float64 {
	return &value
}

// detailJSON 把附加信息序列化为 JSONB 列值；序列化失败时退化为空对象。
func detailJSON(value map[string]any) datatypes.JSON {
	raw, err := json.Marshal(value)
	if err != nil {
		return datatypes.JSON(emptyDetail)
	}
	return datatypes.JSON(raw)
}
