package feedbackloop

import (
	// 标准库
	"math"
	"testing"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
)

// approxEqual 判断浮点值是否在容差内相等。
func approxEqual(got, want, tolerance float64) bool {
	return math.Abs(got-want) <= tolerance
}

// TestQuantileOf 校验分位插值：桶内线性插值、首桶下界按 0、溢出桶取最后边界、空桶返回 0。
func TestQuantileOf(t *testing.T) {
	buckets := histogram{
		Counts: []float64{10, 10, 10},
		Bounds: []float64{1, 2, 4},
	}
	// P10：rank = 3，落在首桶 (0, 1]，插值 0 + 3/10*(1-0)。
	if got, want := quantileOf(buckets, metrics.QuantileP10), 0.3; !approxEqual(got, want, 1e-9) {
		t.Errorf("P10 = %v，期望 %v", got, want)
	}
	// P50：rank = 15，落在第二桶 (1, 2]，插值 1 + (15-10)/10*(2-1)。
	if got, want := quantileOf(buckets, metrics.QuantileP50), 1.5; !approxEqual(got, want, 1e-9) {
		t.Errorf("P50 = %v，期望 %v", got, want)
	}
	// P90：rank = 27，落在第三桶 (2, 4]，插值 2 + (27-20)/10*(4-2)。
	if got, want := quantileOf(buckets, metrics.QuantileP90), 3.4; !approxEqual(got, want, 1e-9) {
		t.Errorf("P90 = %v，期望 %v", got, want)
	}

	// 空桶 / 样本量为 0 一律返回 0，由调用方置 insufficient_data。
	if got := quantileOf(histogram{}, metrics.QuantileP50); got != 0 {
		t.Errorf("空直方图分位 = %v，期望 0", got)
	}
	if got := quantileOf(histogram{Counts: []float64{0, 0}, Bounds: []float64{1}}, metrics.QuantileP50); got != 0 {
		t.Errorf("零计数直方图分位 = %v，期望 0", got)
	}

	// 溢出桶没有上界，取最后一个边界作为上界。
	overflow := histogram{Counts: []float64{0, 10}, Bounds: []float64{1}}
	if got, want := quantileOf(overflow, metrics.QuantileP50), 1.0; !approxEqual(got, want, 1e-9) {
		t.Errorf("溢出桶分位 = %v，期望 %v", got, want)
	}
}

// TestMedian 校验中位数：空样本返回 0，奇数取中位，偶数取中间两值均值（输入无序）。
func TestMedian(t *testing.T) {
	cases := []struct {
		values []float64
		want   float64
	}{
		{nil, 0},
		{[]float64{3}, 3},
		{[]float64{3, 1, 2}, 2},
		{[]float64{4, 1, 3, 2}, 2.5},
	}
	for _, testCase := range cases {
		if got := median(testCase.values); !approxEqual(got, testCase.want, 1e-9) {
			t.Errorf("median(%v) = %v，期望 %v", testCase.values, got, testCase.want)
		}
	}
}

// TestHHIAndTopShare 校验规则集中度：均匀分布、独占分布与空样本边界。
func TestHHIAndTopShare(t *testing.T) {
	if got, want := hhi([]float64{10, 10, 10}), 1.0/3.0; !approxEqual(got, want, 1e-9) {
		t.Errorf("均匀分布 HHI = %v，期望 %v", got, want)
	}
	if got, want := topShare([]float64{10, 10, 10}), 1.0/3.0; !approxEqual(got, want, 1e-9) {
		t.Errorf("均匀分布 Top1 占比 = %v，期望 %v", got, want)
	}
	if got, want := hhi([]float64{30}), 1.0; !approxEqual(got, want, 1e-9) {
		t.Errorf("单规则 HHI = %v，期望 %v", got, want)
	}
	if got, want := topShare([]float64{30, 10}), 0.75; !approxEqual(got, want, 1e-9) {
		t.Errorf("Top1 占比 = %v，期望 %v", got, want)
	}
	if got := hhi(nil); got != 0 {
		t.Errorf("空样本 HHI = %v，期望 0", got)
	}
	if got := topShare(nil); got != 0 {
		t.Errorf("空样本 Top1 占比 = %v，期望 0", got)
	}
}

// TestWilsonInterval 校验 Wilson 置信区间：置信分位推导、对称样本的已知区间、全样本边界与空样本。
func TestWilsonInterval(t *testing.T) {
	// 置信水平 95% 的双侧标准正态分位数应为 1.959964（z = √2 · erfinv(0.95)）。
	if !approxEqual(confidenceZ, 1.959964, 1e-6) {
		t.Errorf("95%% 置信水平的标准正态分位数 = %v，期望约 1.959964", confidenceZ)
	}

	low, high := wilsonInterval(50, 100)
	if !approxEqual(low, 0.4038, 1e-3) || !approxEqual(high, 0.5962, 1e-3) {
		t.Errorf("50/100 的 Wilson 区间 = [%v, %v]，期望约 [0.4038, 0.5962]", low, high)
	}

	low, high = wilsonInterval(10, 10)
	if !approxEqual(low, 0.7225, 1e-3) || !approxEqual(high, 1.0, 1e-9) {
		t.Errorf("10/10 的 Wilson 区间 = [%v, %v]，期望约 [0.7225, 1]", low, high)
	}

	if low, high = wilsonInterval(0, 0); low != 0 || high != 0 {
		t.Errorf("空样本 Wilson 区间 = [%v, %v]，期望 [0, 0]", low, high)
	}
}

// TestLinearSlopeAndZscore 校验最小二乘斜率与 z 分数：斜率符号、样本不足与零方差边界。
func TestLinearSlopeAndZscore(t *testing.T) {
	slope, ok := linearSlope([]trendPoint{{X: 0, Y: 1}, {X: 1, Y: 2}, {X: 2, Y: 3}})
	if !ok || !approxEqual(slope, 1, 1e-9) {
		t.Errorf("斜率为 (%v, %v)，期望 (1, true)", slope, ok)
	}
	slope, ok = linearSlope([]trendPoint{{X: 0, Y: 3}, {X: 1, Y: 2}, {X: 2, Y: 1}})
	if !ok || !approxEqual(slope, -1, 1e-9) {
		t.Errorf("斜率为 (%v, %v)，期望 (-1, true)", slope, ok)
	}
	if _, ok = linearSlope([]trendPoint{{X: 1, Y: 1}}); ok {
		t.Error("单点样本不应得到斜率")
	}
	if _, ok = linearSlope([]trendPoint{{X: 1, Y: 1}, {X: 1, Y: 2}}); ok {
		t.Error("横坐标无差异时不应得到斜率")
	}

	mean, stddev, ok := meanStddev([]float64{2, 4})
	if !ok || !approxEqual(mean, 3, 1e-9) || !approxEqual(stddev, 1, 1e-9) {
		t.Errorf("均值与标准差为 (%v, %v, %v)，期望 (3, 1, true)", mean, stddev, ok)
	}
	if _, _, ok = meanStddev([]float64{2}); ok {
		t.Error("单样本不应得到标准差")
	}
}

// TestTrendUpdates 校验趋势字段：变化率、7 日滚动均值、按天斜率与 28 日 z 分数。
func TestTrendUpdates(t *testing.T) {
	windowEnd := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	current := &core.IdentificationMetricRollup{
		MetricKey:   metrics.MetricTrendHitRate,
		WindowStart: windowEnd.Add(-15 * time.Minute),
		WindowEnd:   windowEnd,
		Value:       float64Ptr(6),
	}
	history := []rollupHistoryRow{
		{WindowStart: windowEnd.Add(-48 * time.Hour), WindowEnd: windowEnd.Add(-48*time.Hour + 15*time.Minute), Value: float64Ptr(2)},
		{WindowStart: windowEnd.Add(-24 * time.Hour), WindowEnd: windowEnd.Add(-24*time.Hour + 15*time.Minute), Value: float64Ptr(4)},
		// 相邻窗口（上一次调度的窗口，按 5 分钟节奏与 15 分钟窗口滚动）：变化率的分母
		{WindowStart: windowEnd.Add(-20 * time.Minute), WindowEnd: windowEnd.Add(-5 * time.Minute), Value: float64Ptr(3)},
	}
	updates := trendUpdates(current, history)

	// 相邻窗口变化率：(6 - 3) / 3 = 1。
	if got, want := updates["delta_ratio"], 1.0; !approxEqual(got.(float64), want, 1e-9) {
		t.Errorf("变化率 = %v，期望 %v", got, want)
	}
	// 7 日滚动均值：(2 + 4 + 3) / 3 = 3。
	if got, want := updates["rolling_mean_7d"], 3.0; !approxEqual(got.(float64), want, 1e-9) {
		t.Errorf("7 日滚动均值 = %v，期望 %v", got, want)
	}
	// 按天均值 2、4、3 的天序号为 0、1、2，斜率约 0.5。
	if got, want := updates["slope_7d"], 0.5; !approxEqual(got.(float64), want, 1e-9) {
		t.Errorf("7 日斜率 = %v，期望 %v", got, want)
	}
	// 28 日基线均值 3、总体标准差 sqrt(2/3)，z = (6 - 3) / sqrt(2/3)。
	if got, want := updates["zscore_28d"], 3/math.Sqrt(2.0/3.0); !approxEqual(got.(float64), want, 1e-9) {
		t.Errorf("28 日 z 分数 = %v，期望 %v", got, want)
	}

	// 无历史值时不写入任何趋势字段（保持 NULL）。
	if empty := trendUpdates(current, nil); len(empty) != 0 {
		t.Errorf("无历史时写入的趋势字段为 %v，期望为空", empty)
	}
	// 当前值为 NULL 时不计算趋势。
	nullCurrent := *current
	nullCurrent.Value = nil
	if empty := trendUpdates(&nullCurrent, history); len(empty) != 0 {
		t.Errorf("当前值缺失时写入的趋势字段为 %v，期望为空", empty)
	}
	// 上一窗口为 0 时变化率无定义，不写入。
	zeroPrevious := []rollupHistoryRow{
		{WindowStart: windowEnd.Add(-20 * time.Minute), WindowEnd: windowEnd.Add(-5 * time.Minute), Value: float64Ptr(0)},
	}
	if _, ok := trendUpdates(current, zeroPrevious)["delta_ratio"]; ok {
		t.Error("上一窗口值为 0 时不应写入变化率")
	}
}

// TestEmptyWindowRollupsStatus 校验空窗口快照：全部指标行状态为 unavailable 且主值为 NULL。
func TestEmptyWindowRollupsStatus(t *testing.T) {
	windowStart := time.Date(2026, 12, 16, 9, 45, 0, 0, time.UTC)
	windowEnd := windowStart.Add(15 * time.Minute)
	generatedAt := windowEnd.Add(time.Minute)

	cases := []struct {
		domain models.IdentificationDomain
		want   int
	}{
		{models.IdentificationDomainTag, 13},
		{models.IdentificationDomainRisk, 16},
		{models.IdentificationDomainAPI, 14},
	}
	for _, testCase := range cases {
		aggregate := newDomainAggregate("tenant-a", testCase.domain)
		rows := aggregate.rollups(windowStart, windowEnd, generatedAt)
		if len(rows) != testCase.want {
			t.Fatalf("域 %s 的快照行数 = %d，期望 %d", testCase.domain, len(rows), testCase.want)
		}
		for _, row := range rows {
			if row.Layer != models.IdentificationMetricLayerTrend {
				t.Errorf("指标 %s 的层为 %q，期望 %q", row.MetricKey, row.Layer, models.IdentificationMetricLayerTrend)
			}
			if row.Status != models.IdentificationMetricRollupStatusUnavailable {
				t.Errorf("指标 %s 的状态为 %q，期望 %q", row.MetricKey, row.Status, models.IdentificationMetricRollupStatusUnavailable)
			}
			if row.Value != nil {
				t.Errorf("指标 %s 的主值为 %v，期望 NULL", row.MetricKey, *row.Value)
			}
			if row.TenantName != "tenant-a" || row.Domain != testCase.domain {
				t.Errorf("指标 %s 的归属为 (%q, %q)，期望 (tenant-a, %s)",
					row.MetricKey, row.TenantName, row.Domain, testCase.domain)
			}
			if !row.WindowStart.Equal(windowStart) || !row.WindowEnd.Equal(windowEnd) || !row.GeneratedAt.Equal(generatedAt) {
				t.Errorf("指标 %s 的窗口或生成时间与入参不一致", row.MetricKey)
			}
		}
	}
}

// TestRollupMetricKeysMatchRegistry 守卫聚合所用的趋势指标键：每个键都必须已登记为注册表的
// L2 趋势层条目，且适用域包含其产出域（避免口径漂移与域归属错配）。
func TestRollupMetricKeysMatchRegistry(t *testing.T) {
	cases := []struct {
		key    string
		domain models.IdentificationDomain
	}{
		{metrics.MetricTrendHitRate, models.IdentificationDomainTag},
		{metrics.MetricTrendErrorRate, models.IdentificationDomainAPI},
		{metrics.MetricTrendDurationMs, models.IdentificationDomainRisk},
		{metrics.MetricTrendDataCompleteness, models.IdentificationDomainTag},
		{metrics.MetricTrendFeedbackVolume, models.IdentificationDomainAPI},
		{metrics.MetricTrendFeedbackToHit, models.IdentificationDomainRisk},
		{metrics.MetricTrendFeedbackAgreement, models.IdentificationDomainTag},
		{metrics.MetricTrendTagRuleHitShare, models.IdentificationDomainTag},
		{metrics.MetricTrendTagTagsPerRecord, models.IdentificationDomainTag},
		{metrics.MetricTrendTagRuleFindingHHI, models.IdentificationDomainTag},
		{metrics.MetricTrendTagTop1RuleShare, models.IdentificationDomainTag},
		{metrics.MetricTrendTagRuleActiveRate, models.IdentificationDomainTag},
		{metrics.MetricTrendTagSilentRuleCount, models.IdentificationDomainTag},
		{metrics.MetricTrendRiskConditionHitRate, models.IdentificationDomainRisk},
		{metrics.MetricTrendRiskHitExcessRatio, models.IdentificationDomainRisk},
		{metrics.MetricTrendRiskMissProximity, models.IdentificationDomainRisk},
		{metrics.MetricTrendRiskEventsPerHitCondition, models.IdentificationDomainRisk},
		{metrics.MetricTrendRiskRuleFindingHHI, models.IdentificationDomainRisk},
		{metrics.MetricTrendRiskTop1RuleShare, models.IdentificationDomainRisk},
		{metrics.MetricTrendRiskRuleActiveRate, models.IdentificationDomainRisk},
		{metrics.MetricTrendRiskSilentRuleCount, models.IdentificationDomainRisk},
		{metrics.MetricTrendRiskSkipRate, models.IdentificationDomainRisk},
		{metrics.MetricTrendAPIHitRate, models.IdentificationDomainAPI},
		{metrics.MetricTrendAPIMissRate, models.IdentificationDomainAPI},
		{metrics.MetricTrendAPISimilarity, models.IdentificationDomainAPI},
		{metrics.MetricTrendAPIActiveRate, models.IdentificationDomainAPI},
		{metrics.MetricTrendAPILagAvg, models.IdentificationDomainAPI},
		{metrics.MetricTrendAPILagMax, models.IdentificationDomainAPI},
		{metrics.MetricTrendAPISkipRateByReason, models.IdentificationDomainAPI},
	}
	seen := make(map[string]struct{}, len(cases))
	for _, testCase := range cases {
		if _, ok := seen[testCase.key]; ok {
			t.Errorf("指标键 %q 重复声明", testCase.key)
		}
		seen[testCase.key] = struct{}{}

		spec, ok := metrics.SpecFor(testCase.key)
		if !ok {
			t.Errorf("指标键 %q 未在注册表登记", testCase.key)
			continue
		}
		if spec.Layer != metrics.LayerTrend {
			t.Errorf("指标键 %q 的层为 %q，期望 %q", testCase.key, spec.Layer, metrics.LayerTrend)
		}
		applicable := len(spec.Domains) == 0
		for _, domain := range spec.Domains {
			if domain == testCase.domain {
				applicable = true
			}
		}
		if !applicable {
			t.Errorf("指标键 %q 不适用于域 %q", testCase.key, testCase.domain)
		}
	}
}
