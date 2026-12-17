package admin

import (
	// 标准库
	"strings"
	"testing"
	"time"

	// 第三方
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	// 项目内部
	metrics "zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// newDryRunMetricDB 创建 DryRun 模式的 sqlite 内存库：只生成 SQL 与绑定参数、不执行语句，
// 也不连接任何外部数据库，供指标查询的条件拼装断言使用。
func newDryRunMetricDB(t *testing.T) *database.DB {
	t.Helper()
	gdb, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{
		Logger: logger.Discard,
		DryRun: true,
	})
	if err != nil {
		t.Fatalf("gorm.Open(sqlite dry-run) error = %v", err)
	}
	return gdb
}

// TestResolveMetricWindow 覆盖时间范围解析：缺省取最近 1 小时、单端补齐与非法区间。
func TestResolveMetricWindow(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name     string
		from     time.Time
		to       time.Time
		wantFrom time.Time
		wantTo   time.Time
		wantErr  bool
	}{
		{
			name:     "both missing fall back to the last hour",
			wantFrom: now.Add(-time.Hour),
			wantTo:   now,
		},
		{
			name:     "missing from is derived from to",
			to:       now.Add(-2 * time.Hour),
			wantFrom: now.Add(-3 * time.Hour),
			wantTo:   now.Add(-2 * time.Hour),
		},
		{
			name:     "missing to is derived from from",
			from:     now.Add(-4 * time.Hour),
			wantFrom: now.Add(-4 * time.Hour),
			wantTo:   now.Add(-3 * time.Hour),
		},
		{
			name:     "explicit range is kept in UTC",
			from:     now.Add(-30 * time.Minute),
			to:       now,
			wantFrom: now.Add(-30 * time.Minute),
			wantTo:   now,
		},
		{
			name:    "inverted range is rejected",
			from:    now,
			to:      now.Add(-time.Hour),
			wantErr: true,
		},
		{
			name:    "empty range is rejected",
			from:    now,
			to:      now,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			from, to, err := resolveMetricWindow(tc.from, tc.to, now)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望返回错误，实际 from=%s to=%s", from, to)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析时间范围失败：%v", err)
			}
			if !from.Equal(tc.wantFrom) || !to.Equal(tc.wantTo) {
				t.Fatalf("时间范围期望 %s ~ %s，实际 %s ~ %s", tc.wantFrom, tc.wantTo, from, to)
			}
		})
	}
}

// TestResolveMetricStep 覆盖步长收敛：缺省值、下限与上限。
func TestResolveMetricStep(t *testing.T) {
	cases := map[int]int{
		0:     metricDefaultStepSeconds,
		-30:   metricDefaultStepSeconds,
		1:     metricStepMinSeconds,
		10:    10,
		60:    60,
		3600:  3600,
		10000: metricStepMaxSeconds,
	}
	for step, want := range cases {
		if got := resolveMetricStep(step); got != want {
			t.Fatalf("步长 %d 期望收敛为 %d，实际 %d", step, want, got)
		}
	}
}

// TestResolveMetricLabelColumns 覆盖 groupBy 白名单映射：白名单顺序、未知键忽略与重复键去重。
func TestResolveMetricLabelColumns(t *testing.T) {
	columns := resolveMetricLabelColumns([]string{
		string(metrics.AttributeOutcome),
		"zk.unknown",
		string(metrics.AttributeDomain),
		string(metrics.AttributeOutcome),
	})
	if len(columns) != 2 {
		t.Fatalf("期望 2 个白名单分组维度，实际 %d：%+v", len(columns), columns)
	}
	// 顺序以白名单为准（domain 在 outcome 之前），与请求顺序无关，保证 SQL 稳定。
	if columns[0].Attribute != string(metrics.AttributeDomain) || columns[0].Alias != "domain" {
		t.Fatalf("第一个分组维度期望 zk.domain/domain，实际 %+v", columns[0])
	}
	if columns[1].Attribute != string(metrics.AttributeOutcome) || columns[1].Alias != "outcome" {
		t.Fatalf("第二个分组维度期望 zk.outcome/outcome，实际 %+v", columns[1])
	}
	if got := resolveMetricLabelColumns(nil); len(got) != 0 {
		t.Fatalf("空 groupBy 期望无分组维度，实际 %+v", got)
	}
	if got := resolveMetricLabelColumns([]string{"tenant"}); len(got) != 0 {
		t.Fatalf("非白名单键期望被忽略，实际 %+v", got)
	}
}

// TestApplyMetricTenantScope 覆盖租户条件的追加：普通租户含平台级、系统租户可总览或精确过滤。
func TestApplyMetricTenantScope(t *testing.T) {
	from := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	db := newDryRunMetricDB(t)

	// build 返回追加租户条件后的 SQL 与绑定参数；前两个参数恒为时间范围。
	// DryRun 只支持 Find（Scan 依赖真实游标），此处仅用于断言生成的 SQL 形状。
	build := func(requestTenant, requested string) (string, []any) {
		t.Helper()
		query := applyMetricTenantScope(newMetricQuery(db, from, to), requestTenant, requested)
		var rows []MetricNameOut
		result := query.Find(&rows)
		if result.Error != nil {
			t.Fatalf("构建租户条件查询失败: %v", result.Error)
		}
		return result.Statement.SQL.String(), result.Statement.Vars
	}

	sqlText, vars := build("tenant-a", "")
	if !strings.Contains(sqlText, "(tenant = ? OR tenant = '')") {
		t.Fatalf("普通租户条件期望包含平台级指标，实际 %q", sqlText)
	}
	if len(vars) != 3 || vars[2] != "tenant-a" {
		t.Fatalf("普通租户条件参数期望 [tenant-a]，实际 %v", vars)
	}

	sqlText, vars = build(base.SystemTenant, "")
	if strings.Contains(sqlText, "tenant") || len(vars) != 2 {
		t.Fatalf("系统租户未指定 tenant 时不应限制租户，实际 %q %v", sqlText, vars)
	}

	sqlText, vars = build(base.SystemTenant, "tenant-b")
	if !strings.Contains(sqlText, " AND tenant = ?") || len(vars) != 3 || vars[2] != "tenant-b" {
		t.Fatalf("系统租户指定 tenant 时期望精确匹配，实际 %q %v", sqlText, vars)
	}

	// 普通租户即使传入 tenant 也只按请求租户过滤，无法越权读取他租户数据。
	sqlText, vars = build("tenant-a", "tenant-b")
	if !strings.Contains(sqlText, "(tenant = ? OR tenant = '')") || len(vars) != 3 || vars[2] != "tenant-a" {
		t.Fatalf("普通租户的租户条件期望恒为请求租户，实际 %q %v", sqlText, vars)
	}
}

// metricApproxEqual 判断两个浮点数在 1e-9 容差内相等，用于分位插值的断言。
func metricApproxEqual(got, want float64) bool {
	diff := got - want
	if diff < 0 {
		diff = -diff
	}
	return diff < 1e-9
}

// TestMetricHistogramQuantile 覆盖直方图分位的桶内线性插值：
// 首桶与中间桶插值、空桶跳过、N=0、桶为空以及值落在最后一个（无上界）桶。
func TestMetricHistogramQuantile(t *testing.T) {
	bounds := []float64{0.1, 0.5}
	counts := []uint64{1, 2, 0} // 共 3 个样本：首桶 1 个、次桶 2 个、溢出桶 0 个

	cases := []struct {
		name   string
		bounds []float64
		counts []uint64
		q      float64
		want   float64
	}{
		{
			name:   "first bucket interpolates from zero",
			bounds: bounds,
			counts: counts,
			q:      metrics.QuantileP10, // 0.3 → 首桶内 0.3/1 位置
			want:   0.03,
		},
		{
			name:   "middle bucket interpolates between bounds",
			bounds: bounds,
			counts: counts,
			q:      metrics.QuantileP50, // 1.5 → 次桶内 (1.5-1)/2 位置
			want:   0.2,
		},
		{
			name:   "p90 stays inside the middle bucket",
			bounds: bounds,
			counts: counts,
			q:      metrics.QuantileP90, // 2.7 → 次桶内 (2.7-1)/2 位置
			want:   0.44,
		},
		{
			name:   "empty buckets yield zero",
			bounds: nil,
			counts: nil,
			q:      metrics.QuantileP50,
			want:   0,
		},
		{
			name:   "zero samples yield zero",
			bounds: bounds,
			counts: []uint64{0, 0, 0},
			q:      metrics.QuantileP50,
			want:   0,
		},
		{
			name:   "zero count buckets are skipped",
			bounds: bounds,
			counts: []uint64{0, 4, 0},
			q:      metrics.QuantileP10, // 0.4 → 次桶内 0.4/4 位置
			want:   0.14,
		},
		{
			name:   "value in the overflow bucket falls back to its lower bound",
			bounds: bounds,
			counts: []uint64{0, 0, 2},
			q:      metrics.QuantileP90,
			want:   0.5,
		},
		{
			name:   "samples without bounds fall back to zero lower bound",
			bounds: nil,
			counts: []uint64{3},
			q:      metrics.QuantileP50,
			want:   0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := metricHistogramQuantile(tc.bounds, tc.counts, tc.q)
			if !metricApproxEqual(got, tc.want) {
				t.Fatalf("分位 %v 期望 %v，实际 %v（bounds=%v counts=%v）", tc.q, tc.want, got, tc.bounds, tc.counts)
			}
		})
	}
}

// TestApplyMetricAttributeFilters 覆盖概览查询的属性过滤拼装：五个过滤字段都进入 WHERE、
// 条件片段使用常量属性键、取值一律走占位符绑定，空取值不产生条件。
func TestApplyMetricAttributeFilters(t *testing.T) {
	from := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	db := newDryRunMetricDB(t)

	in := MetricSummaryIn{
		Outcome:  metrics.OutcomeHit,
		Reason:   "matched",
		Protocol: models.ProtocolHTTP1,
		RuleID:   "rule-1",
		Stage:    metrics.StageRecognize,
	}
	query := applyMetricAttributeFilters(newMetricQuery(db, from, to), in.attributeFilters())

	var rows []metricSummaryRow
	result := query.Find(&rows)
	if result.Error != nil {
		t.Fatalf("构建属性过滤查询失败: %v", result.Error)
	}
	sqlText := result.Statement.SQL.String()

	wantConditions := []string{
		metricAttributeEquals(string(metrics.AttributeOutcome)),
		metricAttributeEquals(string(metrics.AttributeReason)),
		metricAttributeEquals(string(metrics.AttributeProtocol)),
		metricAttributeEquals(string(metrics.AttributeRuleID)),
		metricAttributeEquals(string(metrics.AttributeStage)),
	}
	for _, condition := range wantConditions {
		if !strings.Contains(sqlText, condition) {
			t.Fatalf("SQL 期望包含条件 %q，实际为 %q", condition, sqlText)
		}
		// 条件片段只允许常量属性键 + 一个占位符，绝不出现请求取值。
		if strings.Contains(condition, "hit") || strings.Contains(condition, "rule-1") {
			t.Fatalf("条件片段不应内联请求取值：%q", condition)
		}
	}

	// 参数顺序与条件追加顺序一致：时间范围 2 个，其后 5 个属性取值（属性过滤统一以字符串绑定）。
	wantArgs := []any{string(in.Outcome), in.Reason, string(in.Protocol), in.RuleID, string(in.Stage)}
	vars := result.Statement.Vars
	if len(vars) != 2+len(wantArgs) {
		t.Fatalf("参数数量期望 %d，实际 %v", 2+len(wantArgs), vars)
	}
	for i, want := range wantArgs {
		if vars[2+i] != want {
			t.Fatalf("第 %d 个过滤参数期望 %v，实际 %v", i, want, vars[2+i])
		}
	}

	// 全部为空时不追加任何属性条件，仅保留时间范围。
	emptyQuery := applyMetricAttributeFilters(newMetricQuery(db, from, to), (&MetricSummaryIn{}).attributeFilters())
	var emptyRows []metricSummaryRow
	emptyResult := emptyQuery.Find(&emptyRows)
	if emptyResult.Error != nil {
		t.Fatalf("构建空过滤查询失败: %v", emptyResult.Error)
	}
	emptySQL := emptyResult.Statement.SQL.String()
	if strings.Contains(emptySQL, "JSONExtractString") {
		t.Fatalf("空过滤不应追加属性条件，实际 %q", emptySQL)
	}
	if got := len(emptyResult.Statement.Vars); got != 2 {
		t.Fatalf("空过滤期望只有 2 个时间参数，实际 %v", emptyResult.Statement.Vars)
	}
}

// TestMetricSummaryProjection 守卫概览查询的投影：指标类型枚举常量经 ? 注入而非拼进 SQL 文本，
// 绑定参数与占位符一一对应。
func TestMetricSummaryProjection(t *testing.T) {
	columns, args := metricSummaryProjection()
	for _, literal := range []string{
		base.MetricPointTypeCounter, base.MetricPointTypeGauge, base.MetricPointTypeHistogram,
	} {
		if strings.Contains(columns, "'"+literal+"'") {
			t.Fatalf("投影列不应内联指标类型字面量 %q：%q", literal, columns)
		}
	}
	for _, fragment := range []string{
		"sumIf(value, metric_type IN (?, ?)) AS value_total",
		"avgIf(value, metric_type = ?) AS gauge_avg",
		"sumIf(value_count, metric_type = ?) AS histogram_count",
		"sumIf(value_sum, metric_type = ?) AS histogram_sum",
	} {
		if !strings.Contains(columns, fragment) {
			t.Fatalf("投影列期望包含 %q，实际 %q", fragment, columns)
		}
	}

	wantArgs := []any{
		base.MetricPointTypeCounter, base.MetricPointTypeGauge,
		base.MetricPointTypeGauge,
		base.MetricPointTypeHistogram,
		base.MetricPointTypeHistogram,
	}
	if len(args) != len(wantArgs) {
		t.Fatalf("绑定参数数量期望 %d，实际 %v", len(wantArgs), args)
	}
	for i, want := range wantArgs {
		if args[i] != want {
			t.Fatalf("第 %d 个绑定参数期望 %v，实际 %v", i, want, args[i])
		}
	}

	// 交给 GORM 后投影仍保留占位符，指标类型作为绑定参数进入 Statement.Vars。
	from := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	var rows []metricSummaryRow
	result := newMetricQuery(newDryRunMetricDB(t), from, to).
		Select(columns, args...).
		Group("metric_name, metric_type").
		Find(&rows)
	if result.Error != nil {
		t.Fatalf("构建概览查询失败: %v", result.Error)
	}
	if sqlText := result.Statement.SQL.String(); !strings.Contains(sqlText, "metric_type IN (?, ?)") {
		t.Fatalf("SQL 期望保留占位符，实际 %q", sqlText)
	}
	vars := result.Statement.Vars
	if len(vars) != len(wantArgs)+2 {
		t.Fatalf("参数数量期望 %d，实际 %v", len(wantArgs)+2, vars)
	}
	for _, want := range wantArgs {
		found := false
		for _, got := range vars {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("绑定参数缺少 %v，实际 %v", want, vars)
		}
	}
}

// TestBuildMetricSummaryItems 覆盖概览行到出参的转换：直方图按桶计数插值出分位，
// 非直方图指标分位恒为 0，聚合字段原样透传。
func TestBuildMetricSummaryItems(t *testing.T) {
	rows := []metricSummaryRow{
		{
			MetricName:     metrics.MetricDuration,
			MetricType:     base.MetricPointTypeHistogram,
			Points:         2,
			HistogramCount: 3,
			HistogramSum:   0.7,
			BucketCounts:   "1,2,0",
			ExplicitBounds: "0.1,0.5",
		},
		{
			MetricName: "zk.identification.attempts",
			MetricType: base.MetricPointTypeCounter,
			Points:     4,
			ValueTotal: 9,
		},
	}

	items := buildMetricSummaryItems(rows)
	if len(items) != 2 {
		t.Fatalf("期望 2 条概览，实际 %d", len(items))
	}

	histogram := items[0]
	if histogram.HistogramCount != 3 || histogram.Points != 2 {
		t.Fatalf("聚合字段应原样透传，实际 %+v", histogram)
	}
	if !metricApproxEqual(histogram.P10, 0.03) || !metricApproxEqual(histogram.P50, 0.2) || !metricApproxEqual(histogram.P90, 0.44) {
		t.Fatalf("直方图分位期望 0.03/0.2/0.44，实际 %v/%v/%v", histogram.P10, histogram.P50, histogram.P90)
	}

	counter := items[1]
	if counter.P10 != 0 || counter.P50 != 0 || counter.P90 != 0 {
		t.Fatalf("非直方图指标分位应恒为 0，实际 %v/%v/%v", counter.P10, counter.P50, counter.P90)
	}
	if counter.ValueTotal != 9 || counter.MetricName != "zk.identification.attempts" {
		t.Fatalf("counter 聚合字段应原样透传，实际 %+v", counter)
	}

	// 直方图但窗口内无桶数据（如非法或缺失的数组列）时分位保持 0。
	noBuckets := buildMetricSummaryItems([]metricSummaryRow{{MetricName: "m", MetricType: base.MetricPointTypeHistogram}})
	if len(noBuckets) != 1 || noBuckets[0].P50 != 0 {
		t.Fatalf("无桶数据时分位期望 0，实际 %+v", noBuckets)
	}
}

// TestMetricNamesTenantDrillDown 覆盖指标清单的租户下钻：系统租户按 tenant 精确过滤，
// 普通租户恒为「自身或平台级」，且条件一律经占位符绑定。
func TestMetricNamesTenantDrillDown(t *testing.T) {
	from := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	to := from.Add(time.Hour)
	db := newDryRunMetricDB(t)

	cases := []struct {
		name          string
		requestTenant string
		in            MetricNamesIn
		wantSQL       string
		wantArgs      []any
	}{
		{
			name:          "system tenant drills down to one tenant",
			requestTenant: base.SystemTenant,
			in:            MetricNamesIn{Tenant: "tenant-b", Service: "worker"},
			wantSQL:       " AND service_name = ? AND tenant = ?",
			wantArgs:      []any{"worker", "tenant-b"},
		},
		{
			name:          "system tenant without tenant reads all tenants",
			requestTenant: base.SystemTenant,
			wantSQL:       " WHERE timestamp >= ? AND timestamp < ?",
			wantArgs:      nil,
		},
		{
			name:          "ordinary tenant stays scoped to itself and the platform",
			requestTenant: "tenant-a",
			in:            MetricNamesIn{Tenant: "tenant-b"},
			wantSQL:       "(tenant = ? OR tenant = '')",
			wantArgs:      []any{"tenant-a"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			query := newMetricQuery(db, from, to).Select("DISTINCT metric_name")
			if tc.in.Service != "" {
				query = query.Where("service_name = ?", tc.in.Service)
			}
			query = applyMetricTenantScope(query, tc.requestTenant, tc.in.Tenant)

			var rows []MetricNameOut
			result := query.Find(&rows)
			if result.Error != nil {
				t.Fatalf("构建指标清单查询失败: %v", result.Error)
			}
			if sqlText := result.Statement.SQL.String(); !strings.Contains(sqlText, tc.wantSQL) {
				t.Fatalf("SQL 期望包含 %q，实际为 %q", tc.wantSQL, sqlText)
			}
			vars := result.Statement.Vars
			if len(vars) != 2+len(tc.wantArgs) {
				t.Fatalf("参数数量期望 %d，实际 %v", 2+len(tc.wantArgs), vars)
			}
			for i, want := range tc.wantArgs {
				if vars[2+i] != want {
					t.Fatalf("第 %d 个租户条件参数期望 %v，实际 %v", i, want, vars[2+i])
				}
			}
		})
	}
}

// TestMetricAggregateColumns 覆盖按指标类型选择聚合表达式。
func TestMetricAggregateColumns(t *testing.T) {
	counter := metricAggregateColumns(base.MetricPointTypeCounter)
	if len(counter) != 1 || counter[0] != "sum(value) AS point_value" {
		t.Fatalf("counter 期望求和，实际 %v", counter)
	}

	gauge := metricAggregateColumns(base.MetricPointTypeGauge)
	if len(gauge) != 1 || gauge[0] != "argMax(value, timestamp) AS point_value" {
		t.Fatalf("gauge 期望取窗口末值，实际 %v", gauge)
	}

	histogram := metricAggregateColumns(base.MetricPointTypeHistogram)
	if len(histogram) != 2 {
		t.Fatalf("histogram 期望返回样本计数与总和，实际 %v", histogram)
	}

	// 未知类型按 counter 兜底，保证新类型不会直接得到空序列。
	if unknown := metricAggregateColumns("summary"); len(unknown) != 1 || unknown[0] != "sum(value) AS point_value" {
		t.Fatalf("未知类型期望按求和兜底，实际 %v", unknown)
	}
}

// TestBuildMetricSeries 覆盖时间桶行到序列的组装：标签分组、桶顺序与稳定排序。
func TestBuildMetricSeries(t *testing.T) {
	from := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	columns := resolveMetricLabelColumns([]string{string(metrics.AttributeDomain)})
	rows := []metricTimeseriesRow{
		{Bucket: from, PointValue: 1, Domain: string(models.IdentificationDomainTag)},
		{Bucket: from, PointValue: 5, Domain: string(models.IdentificationDomainAPI)},
		{Bucket: from.Add(time.Minute), PointValue: 2, Domain: string(models.IdentificationDomainTag)},
	}

	series := buildMetricSeries(rows, columns)
	if len(series) != 2 {
		t.Fatalf("期望 2 条序列，实际 %d", len(series))
	}
	// 序列按标签取值组合升序：api 先于 tag。
	if series[0].Labels[string(metrics.AttributeDomain)] != string(models.IdentificationDomainAPI) {
		t.Fatalf("第一条序列期望 api，实际 %+v", series[0].Labels)
	}
	if len(series[0].Points) != 1 || series[0].Points[0].Value != 5 {
		t.Fatalf("api 序列期望单点 5，实际 %+v", series[0].Points)
	}
	if len(series[1].Points) != 2 {
		t.Fatalf("tag 序列期望 2 个点，实际 %d", len(series[1].Points))
	}
	if !series[1].Points[0].Bucket.Equal(from) || series[1].Points[0].Bucket.Location() != time.UTC {
		t.Fatalf("tag 序列期望按桶升序且时间归一为 UTC，实际 %+v", series[1].Points)
	}
	if !series[1].Points[1].Bucket.After(series[1].Points[0].Bucket) {
		t.Fatalf("tag 序列的桶期望升序，实际 %+v", series[1].Points)
	}

	// 未指定分组维度时只有一条序列且标签为空 map。
	plain := buildMetricSeries([]metricTimeseriesRow{{Bucket: from, PointValue: 3}}, nil)
	if len(plain) != 1 || len(plain[0].Labels) != 0 || plain[0].Points[0].Value != 3 {
		t.Fatalf("无分组维度时期望单序列单点，实际 %+v", plain)
	}
}
