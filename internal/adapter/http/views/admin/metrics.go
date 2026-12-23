package admin

import (
	// 标准库
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	// 第三方
	"github.com/gin-gonic/gin"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	metrics "zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// metricDefaultWindow 是指标查询的缺省时间窗口：请求未给出时间范围时取最近 1 小时。
	metricDefaultWindow = time.Hour
	// metricDefaultStepSeconds 是时间序列的缺省步长（秒）。
	metricDefaultStepSeconds = 60
	// metricStepMinSeconds 是时间序列步长下限（秒），越界按边界收敛。
	metricStepMinSeconds = 10
	// metricStepMaxSeconds 是时间序列步长上限（秒），越界按边界收敛。
	metricStepMaxSeconds = 3600
)

// 指标属性过滤与直方图分位相关的常量：SQL 片段与分位点在此声明，属性键一律取自
// internal/domain/metrics 的属性键常量；条件拼装处只引用常量，绝不把请求原文写进 SQL 文本。
const (
	// metricAttributeEqualsTemplate 是属性等值过滤的 SQL 模板：属性键为常量，取值走占位符。
	metricAttributeEqualsTemplate = "JSONExtractString(attributes, '%s') = ?"
	// metricHistogramCountColumn 是概览查询追加的直方图桶计数列：窗口内各数据点的桶计数按桶累加，
	// 折叠为逗号分隔字符串返回，再由 Go 侧解析做桶内插值（ClickHouse 的 Array 列经 GORM Scan
	// 兼容性不佳，故在 SQL 内先折叠为字符串）。
	metricHistogramCountColumn = `arrayStringConcat(arrayMap(x -> toString(x), sumForEach(bucket_counts)), ',') AS bucket_counts`
	// metricHistogramBoundsColumn 是概览查询追加的直方图桶上界列：桶上界取最近一次写入的分桶定义，
	// 同样折叠为逗号分隔字符串返回。
	metricHistogramBoundsColumn = `arrayStringConcat(arrayMap(x -> toString(x), argMax(explicit_bounds, timestamp)), ',') AS explicit_bounds`
)

// applyMetricTenantScope 依据请求租户追加租户条件，返回追加后的查询。
//
// 普通租户强制只读自身与平台级指标（tenant 为空串的平台级指标对其可见），故条件为
// `(tenant = ? OR tenant = ”)`；系统租户不传 tenant 时跨租户总览、不作限制，
// 传了则精确匹配该租户。条件片段固定为常量，取值一律走占位符绑定。
func applyMetricTenantScope(db *database.DB, requestTenant, requested string) *database.DB {
	if requestTenant == base.SystemTenant {
		if requested == "" {
			return db
		}
		return db.Where("tenant = ?", requested)
	}
	return db.Where("(tenant = ? OR tenant = '')", requestTenant)
}

// metricLabelColumn 是时间序列的一个分组维度：指标属性键与 SQL 列别名。
type metricLabelColumn struct {
	// Attribute 指标属性键，取值来自 internal/domain/metrics 的属性键常量
	Attribute string
	// Alias SQL 列别名，由属性键末段派生（如 zk.domain → domain）
	Alias string
}

// metricLabelWhitelist 是时间序列允许的分组维度白名单。
// 请求的 groupBy 只能命中本表：属性键经 JSONExtractString 取上层字段时以常量拼进 SQL，
// 从而杜绝请求原文进入 SQL 文本。
var metricLabelWhitelist = []metricLabelColumn{
	{Attribute: string(metrics.AttributeDomain), Alias: "domain"},
	{Attribute: string(metrics.AttributeOutcome), Alias: "outcome"},
	{Attribute: string(metrics.AttributeStage), Alias: "stage"},
	{Attribute: string(metrics.AttributeService), Alias: "service"},
	{Attribute: string(metrics.AttributeModel), Alias: "model"},
	{Attribute: string(metrics.AttributeProtocol), Alias: "protocol"},
}

// resolveMetricLabelColumns 把请求的 groupBy 收敛为白名单内的分组维度，按白名单顺序返回。
// 未知属性键静默忽略（与列表字段投影一致），重复键只保留一次。
func resolveMetricLabelColumns(requested []string) []metricLabelColumn {
	if len(requested) == 0 {
		return nil
	}
	wanted := make(map[string]struct{}, len(requested))
	for _, key := range requested {
		wanted[key] = struct{}{}
	}
	columns := make([]metricLabelColumn, 0, len(wanted))
	for _, column := range metricLabelWhitelist {
		if _, ok := wanted[column.Attribute]; ok {
			columns = append(columns, column)
		}
	}
	return columns
}

// resolveMetricWindow 解析指标查询的时间范围 [from, to)。
//
// 两端都缺省时取最近 metricDefaultWindow；只给出一端时按缺省窗口补齐另一端；
// to 不晚于 from 视为非法输入。now 由调用方注入，便于单测固定时钟。
func resolveMetricWindow(from, to, now time.Time) (time.Time, time.Time, error) {
	switch {
	case from.IsZero() && to.IsZero():
		from, to = now.Add(-metricDefaultWindow), now
	case from.IsZero():
		from = to.Add(-metricDefaultWindow)
	case to.IsZero():
		to = from.Add(metricDefaultWindow)
	}
	if !to.After(from) {
		return time.Time{}, time.Time{}, errors.Newf(
			"metrics: invalid metric window, to (%s) must be after from (%s)", to.Format(time.RFC3339), from.Format(time.RFC3339))
	}
	return from.UTC(), to.UTC(), nil
}

// resolveMetricStep 把请求的步长收敛到 [metricStepMinSeconds, metricStepMaxSeconds]；
// 非正数取缺省值 metricDefaultStepSeconds，越界收敛到最近边界（而不是拒绝请求）。
func resolveMetricStep(step int) int {
	if step <= 0 {
		return metricDefaultStepSeconds
	}
	if step < metricStepMinSeconds {
		return metricStepMinSeconds
	}
	if step > metricStepMaxSeconds {
		return metricStepMaxSeconds
	}
	return step
}

// metricAggregateColumns 按指标类型返回时间序列的聚合列：
// counter 求和、gauge 取窗口末值、histogram 返回样本计数与总和。
// 未知类型按 counter 处理，避免历史数据中的新类型直接返回空序列。
func metricAggregateColumns(metricType string) []string {
	switch metricType {
	case base.MetricPointTypeGauge:
		return []string{"argMax(value, timestamp) AS point_value"}
	case base.MetricPointTypeHistogram:
		return []string{"sum(value_count) AS point_count", "sum(value_sum) AS point_sum"}
	default:
		return []string{"sum(value) AS point_value"}
	}
}

// metricSummaryProjection 返回概览查询的投影列与指标类型绑定参数：基础聚合列在前，
// 直方图桶列在后，逐列声明便于增删。指标类型枚举常量一律经 ? 注入，绝不拼进 SQL 文本
// （GORM 的 Select 只有携带占位符时才走表达式分支，故全部投影列拼成同一条投影一并渲染）。
func metricSummaryProjection() (string, []any) {
	columns := []string{
		"metric_name",
		"metric_type",
		"count() AS points",
		"sumIf(value, metric_type IN (?, ?)) AS value_total",
		"avgIf(value, metric_type = ?) AS gauge_avg",
		"sumIf(value_count, metric_type = ?) AS histogram_count",
		"sumIf(value_sum, metric_type = ?) AS histogram_sum",
		metricHistogramCountColumn,
		metricHistogramBoundsColumn,
	}
	args := []any{
		base.MetricPointTypeCounter, base.MetricPointTypeGauge,
		base.MetricPointTypeGauge,
		base.MetricPointTypeHistogram,
		base.MetricPointTypeHistogram,
	}
	return strings.Join(columns, ", "), args
}

// newMetricQuery 以指标数据点表为数据源创建只读查询，并把时间范围固定为 [from, to)。
// 时间戳按 ClickHouse DateTime64 文本绑定，强制走分区裁剪；后续条件与投影一律经 GORM 链式
// API（Where / Select / Group / Order）追加，本包不自行维护 SQL 文本与绑定参数列表。
func newMetricQuery(db *database.DB, from, to time.Time) *database.DB {
	return db.Table(base.TableOtelMetricPoints).
		Where("timestamp >= ? AND timestamp < ?",
			database.ToUTCDatetime64(from, 6), database.ToUTCDatetime64(to, 6))
}

// metricAttributeFilter 是一个指标属性等值过滤：属性键是常量，取值来自请求。
type metricAttributeFilter struct {
	// Attribute attributes JSON 中的属性键，取值只来自本包或 domain/metrics 的常量
	Attribute string
	// Value 期望的属性取值，空串表示该属性不参与过滤
	Value string
}

// metricAttributeEquals 返回属性等值条件片段；属性键由调用方传入常量，取值恒走占位符。
func metricAttributeEquals(attribute string) string {
	return fmt.Sprintf(metricAttributeEqualsTemplate, attribute)
}

// applyMetricAttributeFilters 把属性等值过滤逐个追加到查询：空取值跳过，
// 条件片段固定、请求取值一律绑定为参数。
func applyMetricAttributeFilters(db *database.DB, filters []metricAttributeFilter) *database.DB {
	for _, filter := range filters {
		if filter.Value == "" {
			continue
		}
		db = db.Where(metricAttributeEquals(filter.Attribute), filter.Value)
	}
	return db
}

// MetricNamesIn 定义指标清单查询的入参；时间范围缺省时取最近 1 小时。
type MetricNamesIn struct {
	// From 时间范围起点（含），零值表示按缺省窗口推导
	From time.Time `json:"from"`
	// To 时间范围终点（不含），零值表示按缺省窗口推导
	To time.Time `json:"to"`
	// Tenant 租户过滤，仅系统租户生效；不传表示跨租户总览，普通租户恒按请求租户过滤
	Tenant string `json:"tenant"`
	// Service 进程角色过滤（web / worker / grpc / capture），空串表示不限制
	Service string `json:"service"`
	// Scope instrumentation scope 过滤，空串表示不限制
	Scope string `json:"scope"`
}

// MetricNameOut 定义指标清单中的一个指标。
type MetricNameOut struct {
	// MetricName 指标名
	MetricName string `json:"metricName" gorm:"column:metric_name"`
	// MetricType 指标类型（counter / gauge / histogram）
	MetricType string `json:"metricType" gorm:"column:metric_type"`
	// DisplayName 指标名的本地化展示名；未登记文案时与 MetricName 相同
	DisplayName string `json:"displayName" gorm:"-"`
	// DisplayType 指标类型的本地化展示名；未登记文案时与 MetricType 相同
	DisplayType string `json:"displayType" gorm:"-"`
	// Unit 指标单位
	Unit string `json:"unit" gorm:"column:unit"`
	// Scope 产生该指标的 instrumentation scope 名称
	Scope string `json:"scope" gorm:"column:scope"`
}

// MetricNamesOut 定义指标清单查询的出参。
type MetricNamesOut struct {
	// Items 指标清单，按指标名升序；窗口内无数据时为空数组
	Items []*MetricNameOut `json:"items"`
}

// MetricNamesGet 处理指标清单查询：返回窗口内出现过的指标名、类型、单位与 scope。
// 租户条件由请求上下文决定：普通租户只看到自身与平台级指标，
// 系统租户可按 tenant 下钻，不传 tenant 时为跨租户总览。
func MetricNamesGet(c *gin.Context, deps views.Deps) {
	var in MetricNamesIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	from, to, err := resolveMetricWindow(in.From, in.To, time.Now().UTC())
	if err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	query := newMetricQuery(deps.Raw.Database(c), from, to).
		Distinct("metric_name", "metric_type", "unit", "scope")
	if in.Service != "" {
		query = query.Where("service_name = ?", in.Service)
	}
	if in.Scope != "" {
		query = query.Where("scope = ?", in.Scope)
	}
	query = applyMetricTenantScope(query, middlewares.CurrentTenant(c), in.Tenant).
		Order("metric_name")

	items := make([]*MetricNameOut, 0, 32)
	if err := query.Scan(&items).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	lang := middlewares.GetLanguage(c)
	for _, item := range items {
		item.DisplayName = metrics.MetricDisplayName(lang, item.MetricName)
		item.DisplayType = metrics.MetricTypeDisplayName(lang, item.MetricType)
	}
	response.SimpleOK.AbortWithGinW(c, MetricNamesOut{Items: items})
}

// MetricSummaryIn 定义指标概览查询的入参：可枚举的过滤维度一律使用枚举类型并由 enum 标签校验。
type MetricSummaryIn struct {
	// From 时间范围起点（含），零值表示按缺省窗口推导
	From time.Time `json:"from"`
	// To 时间范围终点（不含），零值表示按缺省窗口推导
	To time.Time `json:"to"`
	// Tenant 租户过滤，仅系统租户生效；普通租户恒按请求租户过滤
	Tenant string `json:"tenant"`
	// Service 进程角色过滤，空值表示不限制（服务名不是枚举类，取值随部署形态而定）
	Service string `json:"service"`
	// Domain 识别域过滤（zk.domain 属性），空值表示不限制；取值来自枚举类 identificationDomain
	Domain models.IdentificationDomain `json:"domain" binding:"omitempty,enum=identificationDomain"`
	// Outcome 识别结果过滤（zk.outcome 属性），空值表示不限制；取值来自枚举类 identificationOutcome
	Outcome metrics.Outcome `json:"outcome" binding:"omitempty,enum=identificationOutcome"`
	// Reason 识别原因过滤（zk.reason 属性），空值表示不限制；跳过原因不是枚举类，取值由识别链路决定
	Reason string `json:"reason"`
	// Protocol 识别目标协议过滤（zk.protocol 属性），空值表示不限制；取值来自枚举类 apiProtocol
	Protocol models.Protocol `json:"protocol" binding:"omitempty,enum=apiProtocol"`
	// RuleID 规则标识过滤（zk.rule.id 属性），空值表示不限制
	RuleID string `json:"ruleID"`
	// Stage 识别阶段过滤（zk.stage 属性），空值表示不限制；取值来自枚举类 identificationStage
	Stage metrics.Stage `json:"stage" binding:"omitempty,enum=identificationStage"`
	// MetricNames 指标名白名单，空表示不限制；表中同时存在抓包 / gRPC / worker 等非识别指标，
	// 故不按识别指标枚举类限定，取值直接来自指标清单接口
	MetricNames []string `json:"metricNames"`
}

// attributeFilters 收集概览查询的属性等值过滤：属性键固定、取值来自请求，空取值在追加时跳过。
func (in *MetricSummaryIn) attributeFilters() []metricAttributeFilter {
	return []metricAttributeFilter{
		{Attribute: string(metrics.AttributeOutcome), Value: string(in.Outcome)},
		{Attribute: string(metrics.AttributeReason), Value: in.Reason},
		{Attribute: string(metrics.AttributeProtocol), Value: string(in.Protocol)},
		{Attribute: string(metrics.AttributeRuleID), Value: in.RuleID},
		{Attribute: string(metrics.AttributeStage), Value: string(in.Stage)},
	}
}

// MetricSummaryItemOut 定义单个指标的概览聚合结果。
type MetricSummaryItemOut struct {
	// MetricName 指标名
	MetricName string `json:"metricName" gorm:"column:metric_name"`
	// MetricType 指标类型（counter / gauge / histogram）
	MetricType string `json:"metricType" gorm:"column:metric_type"`
	// DisplayName 指标名的本地化展示名；未登记文案时与 MetricName 相同
	DisplayName string `json:"displayName" gorm:"-"`
	// DisplayType 指标类型的本地化展示名；未登记文案时与 MetricType 相同
	DisplayType string `json:"displayType" gorm:"-"`
	// Points 窗口内的数据点数量
	Points uint64 `json:"points" gorm:"column:points"`
	// ValueTotal counter 与 gauge 的取值合计
	ValueTotal float64 `json:"valueTotal" gorm:"column:value_total"`
	// GaugeAvg gauge 的窗口均值
	GaugeAvg float64 `json:"gaugeAvg" gorm:"column:gauge_avg"`
	// HistogramCount 直方图样本计数合计
	HistogramCount uint64 `json:"histogramCount" gorm:"column:histogram_count"`
	// HistogramSum 直方图样本总和合计
	HistogramSum float64 `json:"histogramSum" gorm:"column:histogram_sum"`
	// P10 直方图 P10 分位（桶内线性插值）；非直方图指标或窗口内无样本时为 0
	P10 float64 `json:"p10" gorm:"-"`
	// P50 直方图 P50 分位（桶内线性插值）；非直方图指标或窗口内无样本时为 0
	P50 float64 `json:"p50" gorm:"-"`
	// P90 直方图 P90 分位（桶内线性插值）；非直方图指标或窗口内无样本时为 0
	P90 float64 `json:"p90" gorm:"-"`
}

// metricSummaryRow 是概览查询的单行结果：聚合指标与直方图桶的字符串形态。
// 桶计数与桶上界由 SQL 折叠为逗号分隔字符串，避免依赖驱动对 Array 列的扫描能力。
type metricSummaryRow struct {
	// MetricName 指标名
	MetricName string `gorm:"column:metric_name"`
	// MetricType 指标类型（counter / gauge / histogram）
	MetricType string `gorm:"column:metric_type"`
	// Points 窗口内的数据点数量
	Points uint64 `gorm:"column:points"`
	// ValueTotal counter 与 gauge 的取值合计
	ValueTotal float64 `gorm:"column:value_total"`
	// GaugeAvg gauge 的窗口均值
	GaugeAvg float64 `gorm:"column:gauge_avg"`
	// HistogramCount 直方图样本计数合计
	HistogramCount uint64 `gorm:"column:histogram_count"`
	// HistogramSum 直方图样本总和合计
	HistogramSum float64 `gorm:"column:histogram_sum"`
	// BucketCounts 窗口内按桶累加后的直方图桶计数，逗号分隔；空串表示无桶
	BucketCounts string `gorm:"column:bucket_counts"`
	// ExplicitBounds 直方图桶上界，逗号分隔；空串表示无桶
	ExplicitBounds string `gorm:"column:explicit_bounds"`
}

// MetricSummaryOut 定义指标概览查询的出参。
type MetricSummaryOut struct {
	// Items 各指标的概览聚合，按指标名升序；窗口内无数据时为空数组
	Items []*MetricSummaryItemOut `json:"items"`
}

// MetricSummaryGet 处理指标概览查询：按指标名与类型聚合点数、总量、均值与直方图样本，
// 直方图另按窗口内累加的桶计数插值出 P10 / P50 / P90。
// 属性过滤（识别域、结果、原因、协议、规则、阶段）全部走 attributes JSON 的等值条件，
// 属性键取自常量、请求取值走占位符绑定。
func MetricSummaryGet(c *gin.Context, deps views.Deps) {
	var in MetricSummaryIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	from, to, err := resolveMetricWindow(in.From, in.To, time.Now().UTC())
	if err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 投影列与绑定参数一并交给 Select：指标类型枚举常量经 ? 注入，不拼进 SQL 文本。
	columns, aggregateArgs := metricSummaryProjection()
	query := newMetricQuery(deps.Raw.Database(c), from, to).
		Select(columns, aggregateArgs...).
		Group("metric_name, metric_type").
		Order("metric_name")
	if in.Service != "" {
		query = query.Where("service_name = ?", in.Service)
	}
	if in.Domain != "" {
		query = query.Where(metricAttributeEquals(string(metrics.AttributeDomain)), string(in.Domain))
	}
	query = applyMetricAttributeFilters(query, in.attributeFilters())
	if len(in.MetricNames) > 0 {
		query = query.Where("metric_name IN ?", in.MetricNames)
	}
	query = applyMetricTenantScope(query, middlewares.CurrentTenant(c), in.Tenant)

	rows := make([]metricSummaryRow, 0, 16)
	if err := query.Scan(&rows).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	items := buildMetricSummaryItems(rows)
	lang := middlewares.GetLanguage(c)
	for _, item := range items {
		item.DisplayName = metrics.MetricDisplayName(lang, item.MetricName)
		item.DisplayType = metrics.MetricTypeDisplayName(lang, item.MetricType)
	}
	response.SimpleOK.AbortWithGinW(c, MetricSummaryOut{Items: items})
}

// buildMetricSummaryItems 把概览查询的行转换为出参：直方图按累加后的桶计数插值出分位，
// 非直方图指标的分位保持 0。
func buildMetricSummaryItems(rows []metricSummaryRow) []*MetricSummaryItemOut {
	items := make([]*MetricSummaryItemOut, 0, len(rows))
	for i := range rows {
		row := &rows[i]
		item := &MetricSummaryItemOut{
			MetricName:     row.MetricName,
			MetricType:     row.MetricType,
			Points:         row.Points,
			ValueTotal:     finiteOrZero(row.ValueTotal),
			GaugeAvg:       finiteOrZero(row.GaugeAvg),
			HistogramCount: row.HistogramCount,
			HistogramSum:   finiteOrZero(row.HistogramSum),
		}
		if row.MetricType == base.MetricPointTypeHistogram {
			counts := parseMetricBucketCounts(row.BucketCounts)
			bounds := parseMetricBounds(row.ExplicitBounds)
			item.P10 = finiteOrZero(metricHistogramQuantile(bounds, counts, metrics.QuantileP10))
			item.P50 = finiteOrZero(metricHistogramQuantile(bounds, counts, metrics.QuantileP50))
			item.P90 = finiteOrZero(metricHistogramQuantile(bounds, counts, metrics.QuantileP90))
		}
		items = append(items, item)
	}
	return items
}

// finiteOrZero 把 NaN / ±Inf 收敛为 0：ClickHouse 的 avg / 分位在窗口内没有匹配样本时返回 NaN，
// 而 encoding/json 无法序列化非有限浮点（整条响应会因一个 NaN 而写不出正文），故出参统一收敛。
func finiteOrZero(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return value
}

// parseMetricBucketCounts 解析逗号分隔的直方图桶计数；空串或存在非法数值时返回空切片。
func parseMetricBucketCounts(raw string) []uint64 {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	counts := make([]uint64, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64)
		if err != nil {
			return nil
		}
		counts = append(counts, value)
	}
	return counts
}

// parseMetricBounds 解析逗号分隔的直方图桶上界；空串或存在非法数值时返回空切片。
func parseMetricBounds(raw string) []float64 {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	bounds := make([]float64, 0, len(parts))
	for _, part := range parts {
		value, err := strconv.ParseFloat(strings.TrimSpace(part), 64)
		if err != nil {
			return nil
		}
		bounds = append(bounds, value)
	}
	return bounds
}

// metricHistogramQuantile 按直方图桶的累计计数做桶内线性插值，计算分位数 q（0..1）：
//
//	P_q = lower_k + (q*N - cum_{k-1}) / count_k * (upper_k - lower_k)
//
// 其中 N 为样本总数，k 为累计计数首次 ≥ q*N 的桶，lower_k / upper_k 为该桶的上下界
// （首桶下界取 0，第 i 个桶上界取 bounds[i]）。样本总数为 0、桶为空或 q 越界时返回 0，
// 保持「0 表示无数据」的既有语义；落在最后一个桶（无上界）时退化为该桶下界。
func metricHistogramQuantile(bounds []float64, counts []uint64, q float64) float64 {
	if q < 0 || q > 1 || len(counts) == 0 {
		return 0
	}
	var total uint64
	for _, count := range counts {
		total += count
	}
	if total == 0 {
		return 0
	}
	target := q * float64(total)
	var cumulative uint64
	for k, count := range counts {
		if count == 0 {
			continue
		}
		before := cumulative
		cumulative += count
		if float64(cumulative) < target {
			continue
		}
		lower, upper, bounded := metricBucketRange(bounds, k)
		if !bounded {
			// 溢出桶没有上界，无法插值，取下界作为估计值。
			return lower
		}
		position := (target - float64(before)) / float64(count)
		if position < 0 {
			position = 0
		}
		if position > 1 {
			position = 1
		}
		return lower + position*(upper-lower)
	}
	return 0
}

// metricBucketRange 返回第 k 个桶的取值区间：上界取 bounds[k]，下界取 bounds[k-1]（首桶取 0）。
// 第 k 个桶没有上界（k 越过 bounds）时 bounded 为 false，lower 退化为最后一个显式上界。
func metricBucketRange(bounds []float64, k int) (lower, upper float64, bounded bool) {
	if k < 0 {
		return 0, 0, false
	}
	if k-1 >= 0 && k-1 < len(bounds) {
		lower = bounds[k-1]
	}
	if k < len(bounds) {
		return lower, bounds[k], true
	}
	return lower, 0, false
}

// MetricTimeseriesIn 定义指标时间序列查询的入参。
type MetricTimeseriesIn struct {
	// MetricName 指标名，必填
	MetricName string `json:"metricName" binding:"required"`
	// From 时间范围起点（含），零值表示按缺省窗口推导
	From time.Time `json:"from"`
	// To 时间范围终点（不含），零值表示按缺省窗口推导
	To time.Time `json:"to"`
	// StepSeconds 分桶步长（秒），收敛到 10..3600，缺省 60
	StepSeconds int `json:"stepSeconds"`
	// GroupBy 分组维度属性键白名单（zk.domain / zk.outcome / zk.stage / zk.service /
	// zk.model / zk.protocol），未知键静默忽略
	GroupBy []string `json:"groupBy"`
	// Tenant 租户过滤，仅系统租户生效；普通租户恒按请求租户过滤
	Tenant string `json:"tenant"`
}

// MetricPointOut 定义时间序列上的一个时间桶。
type MetricPointOut struct {
	// Bucket 时间桶起点（UTC）
	Bucket time.Time `json:"bucket"`
	// Value counter 的区间求和或 gauge 的桶内末值；直方图为 0
	Value float64 `json:"value"`
	// Count 直方图样本计数；counter / gauge 为 0
	Count uint64 `json:"count"`
	// Sum 直方图样本总和；counter / gauge 为 0
	Sum float64 `json:"sum"`
}

// MetricSeriesOut 定义一条按标签区分的指标序列。
type MetricSeriesOut struct {
	// Labels 该序列的分组标签，键为请求的 groupBy 属性键（如 zk.domain）；
	// 未指定 groupBy 时为空 map
	Labels map[string]string `json:"labels"`
	// Points 时间桶序列，按桶起点升序；只返回确有数据的桶
	Points []*MetricPointOut `json:"points"`
}

// MetricTimeseriesOut 定义指标时间序列查询的出参。
type MetricTimeseriesOut struct {
	// MetricName 本次查询的指标名
	MetricName string `json:"metricName"`
	// MetricType 该指标的存储类型（counter / gauge / histogram），窗口内无数据时为空串
	MetricType string `json:"metricType"`
	// DisplayName 指标名的本地化展示名；未登记文案时与 MetricName 相同
	DisplayName string `json:"displayName"`
	// DisplayType 指标类型的本地化展示名；未登记文案时与 MetricType 相同
	DisplayType string `json:"displayType"`
	// Unit 指标的计量单位（UCUM，空串表示无量纲），供图表纵轴标注指标语义
	Unit string `json:"unit"`
	// StepSeconds 实际生效的分桶步长（秒）
	StepSeconds int `json:"stepSeconds"`
	// From 实际生效的时间范围起点（UTC）
	From time.Time `json:"from"`
	// To 实际生效的时间范围终点（UTC）
	To time.Time `json:"to"`
	// Series 按标签区分的序列，按标签取值组合升序；窗口内无数据时为空数组
	Series []*MetricSeriesOut `json:"series"`
}

// metricTimeseriesRow 是时间序列查询的单行结果：时间桶、按类型选出的聚合值与各分组标签取值。
// 未被选中的分组列不出现于结果集，对应字段保持零值。
type metricTimeseriesRow struct {
	// Bucket 时间桶起点
	Bucket time.Time `gorm:"column:bucket"`
	// PointValue counter 求和或 gauge 末值
	PointValue float64 `gorm:"column:point_value"`
	// PointCount 直方图样本计数
	PointCount uint64 `gorm:"column:point_count"`
	// PointSum 直方图样本总和
	PointSum float64 `gorm:"column:point_sum"`
	// Domain zk.domain 分组取值
	Domain string `gorm:"column:domain"`
	// Outcome zk.outcome 分组取值
	Outcome string `gorm:"column:outcome"`
	// Stage zk.stage 分组取值
	Stage string `gorm:"column:stage"`
	// Service zk.service 分组取值
	Service string `gorm:"column:service"`
	// Model zk.model 分组取值
	Model string `gorm:"column:model"`
	// Protocol zk.protocol 分组取值
	Protocol string `gorm:"column:protocol"`
}

// labelValue 返回指定 SQL 别名对应的分组取值；未知别名返回空串。
func (r *metricTimeseriesRow) labelValue(alias string) string {
	switch alias {
	case "domain":
		return r.Domain
	case "outcome":
		return r.Outcome
	case "stage":
		return r.Stage
	case "service":
		return r.Service
	case "model":
		return r.Model
	case "protocol":
		return r.Protocol
	default:
		return ""
	}
}

// metricTypeRow 是指标类型与单位探测查询的单行结果。
type metricTypeRow struct {
	// MetricType 该指标在窗口内最近一次写入的类型
	MetricType string `gorm:"column:metric_type"`
	// Unit 该指标在窗口内最近一次写入的计量单位（空串表示无量纲）
	Unit string `gorm:"column:unit"`
}

// MetricTimeseriesGet 处理指标时间序列查询：按步长分桶聚合单个指标，可按白名单维度拆分。
//
// 分两步执行：先按窗口探测该指标的存储类型（counter / gauge / histogram），再据类型选择聚合
// 表达式（求和 / 取末值 / 样本计数与总和），使不同类型的口径在 SQL 与出参上都保持一致。
func MetricTimeseriesGet(c *gin.Context, deps views.Deps) {
	var in MetricTimeseriesIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	from, to, err := resolveMetricWindow(in.From, in.To, time.Now().UTC())
	if err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	step := resolveMetricStep(in.StepSeconds)
	columns := resolveMetricLabelColumns(in.GroupBy)
	requestTenant := middlewares.CurrentTenant(c)
	db := deps.Raw.Database(c)
	lang := middlewares.GetLanguage(c)

	out := MetricTimeseriesOut{
		MetricName:  in.MetricName,
		DisplayName: metrics.MetricDisplayName(lang, in.MetricName),
		StepSeconds: step,
		From:        from,
		To:          to,
		Series:      []*MetricSeriesOut{},
	}

	typeQuery := newMetricQuery(db, from, to).
		Select([]string{
			"argMax(metric_type, timestamp) AS metric_type",
			"argMax(unit, timestamp) AS unit",
		}).
		Where("metric_name = ?", in.MetricName)
	typeQuery = applyMetricTenantScope(typeQuery, requestTenant, in.Tenant)
	var typeRow metricTypeRow
	if err := typeQuery.Scan(&typeRow).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if typeRow.MetricType == "" {
		// 窗口内没有任何数据点：返回空序列而非错误，前端据此展示空状态。
		response.SimpleOK.AbortWithGinW(c, out)
		return
	}
	out.MetricType = typeRow.MetricType
	out.DisplayType = metrics.MetricTypeDisplayName(lang, typeRow.MetricType)
	out.Unit = typeRow.Unit
	if out.Unit == "" {
		// 数据点未携带单位时回退注册表声明，使历史数据点同样能在图表纵轴标注量纲。
		if spec, ok := metrics.SpecFor(in.MetricName); ok {
			out.Unit = string(spec.Unit)
		}
	}

	selects := make([]string, 0, 1+len(columns))
	// 步长已经过 10..3600 的整数收敛，%d 格式化不承载请求原文。
	selects = append(selects, fmt.Sprintf("toStartOfInterval(timestamp, INTERVAL %d SECOND) AS bucket", step))
	selects = append(selects, metricAggregateColumns(typeRow.MetricType)...)
	groups := []string{"bucket"}
	for _, column := range columns {
		selects = append(selects, fmt.Sprintf("JSONExtractString(attributes, '%s') AS %s", column.Attribute, column.Alias))
		groups = append(groups, column.Alias)
	}

	query := newMetricQuery(db, from, to).
		Select(selects).
		Where("metric_name = ?", in.MetricName).
		Group(strings.Join(groups, ", ")).
		Order("bucket")
	query = applyMetricTenantScope(query, requestTenant, in.Tenant)

	rows := make([]metricTimeseriesRow, 0, 64)
	if err := query.Scan(&rows).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	out.Series = buildMetricSeries(rows, columns)
	response.SimpleOK.AbortWithGinW(c, out)
}

// buildMetricSeries 把「时间桶 × 标签」行组装为按标签区分的时间序列。
// 标签取值组合相同的行为同一序列；标签取值来自白名单列，绝无请求原文。
// 序列按标签取值组合升序、桶按扫描顺序（SQL 已按 bucket 升序）排列，保证结果稳定。
func buildMetricSeries(rows []metricTimeseriesRow, columns []metricLabelColumn) []*MetricSeriesOut {
	seriesByKey := make(map[string]*MetricSeriesOut, len(rows))
	keys := make([]string, 0, len(rows))
	labelValues := make([]string, 0, len(columns))
	for i := range rows {
		row := &rows[i]
		labelValues = labelValues[:0]
		labels := make(map[string]string, len(columns))
		for _, column := range columns {
			value := row.labelValue(column.Alias)
			labels[column.Attribute] = value
			labelValues = append(labelValues, value)
		}
		key := strings.Join(labelValues, "\x00")
		series, ok := seriesByKey[key]
		if !ok {
			series = &MetricSeriesOut{Labels: labels, Points: make([]*MetricPointOut, 0, 8)}
			seriesByKey[key] = series
			keys = append(keys, key)
		}
		series.Points = append(series.Points, &MetricPointOut{
			Bucket: row.Bucket.UTC(),
			Value:  row.PointValue,
			Count:  row.PointCount,
			Sum:    row.PointSum,
		})
	}

	sort.Strings(keys)
	series := make([]*MetricSeriesOut, 0, len(keys))
	for _, key := range keys {
		series = append(series, seriesByKey[key])
	}
	return series
}
