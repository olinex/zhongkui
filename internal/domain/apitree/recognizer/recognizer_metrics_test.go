package recognizer_test

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"zhongkuisec.com/zhongkui/internal/domain/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/models"
)

// metricsReader 收集本测试进程的识别指标。
// 识别埋点走 metrics 包级函数，其默认记录器只在首次使用时绑定全局
// MeterProvider，故在 init 中先行装配内存 reader，保证用例能断言到真实数据点。
var metricsReader = sdkmetric.NewManualReader()

// init 把内存 reader 装配为全局 MeterProvider，必须早于任何识别调用。
func init() {
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(metricsReader)))
}

// metricsCollect 触发一次指标采集，失败时终止用例。
func metricsCollect(t *testing.T) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := metricsReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("采集指标失败: %v", err)
	}
	return rm
}

// metricsAttrsMatch 判断数据点属性是否包含全部期望键值。
func metricsAttrsMatch(attrs attribute.Set, want map[attribute.Key]string) bool {
	for key, value := range want {
		actual, ok := attrs.Value(key)
		if !ok || actual.AsString() != value {
			return false
		}
	}
	return true
}

// metricsSumFor 返回指定求和类指标中属性匹配给定键值的数据点取值之和。
// 指标尚未产生任何数据点时返回 0，供用例以增量方式断言。
func metricsSumFor(t *testing.T, name string, want map[attribute.Key]string) int64 {
	t.Helper()
	var total int64
	for _, scopeMetrics := range metricsCollect(t).ScopeMetrics {
		for _, metrics := range scopeMetrics.Metrics {
			if metrics.Name != name {
				continue
			}
			sum, ok := metrics.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("指标 %s 应为 int64 求和类型，实际为 %T", name, metrics.Data)
			}
			for _, dp := range sum.DataPoints {
				if metricsAttrsMatch(dp.Attributes, want) {
					total += dp.Value
				}
			}
		}
	}
	return total
}

// metricsHistogramCountFor 返回指定直方图指标中属性匹配给定键值的样本计数之和。
// 指标尚未产生任何数据点时返回 0，供用例以增量方式断言。
func metricsHistogramCountFor(t *testing.T, name string, want map[attribute.Key]string) uint64 {
	t.Helper()
	var total uint64
	for _, scopeMetrics := range metricsCollect(t).ScopeMetrics {
		for _, metrics := range scopeMetrics.Metrics {
			if metrics.Name != name {
				continue
			}
			histogram, ok := metrics.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("指标 %s 应为 float64 直方图类型，实际为 %T", name, metrics.Data)
			}
			for _, dp := range histogram.DataPoints {
				if metricsAttrsMatch(dp.Attributes, want) {
					total += dp.Count
				}
			}
		}
	}
	return total
}

// metricsHasAttribute 报告指定求和类指标是否存在携带该属性的数据点。
func metricsHasAttribute(t *testing.T, name string, key attribute.Key) bool {
	t.Helper()
	for _, scopeMetrics := range metricsCollect(t).ScopeMetrics {
		for _, metrics := range scopeMetrics.Metrics {
			if metrics.Name != name {
				continue
			}
			sum, ok := metrics.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("指标 %s 应为 int64 求和类型，实际为 %T", name, metrics.Data)
			}
			for _, dp := range sum.DataPoints {
				if _, ok := dp.Attributes.Value(key); ok {
					return true
				}
			}
		}
	}
	return false
}

// TestRecognizerMatchMetrics 校验 API 识别埋点：快照缺失与无状态码记跳过（带原因），
// 命中记受检量、产出量、相似度分布与按 API 标识拆分的命中量，未匹配记未命中。
func TestRecognizerMatchMetrics(t *testing.T) {
	cfg := defaultConfig(t)
	engine := recognizer.New(cfg)
	now := time.Now()
	base := map[attribute.Key]string{
		metrics.AttributeTenant:   testTenant,
		metrics.AttributeDomain:   string(models.IdentificationDomainAPI),
		metrics.AttributeStage:    string(metrics.StageRecognize),
		metrics.AttributeProtocol: string(models.ProtocolHTTP1),
	}
	withAttrs := func(key attribute.Key, value string) map[attribute.Key]string {
		want := make(map[attribute.Key]string, len(base)+1)
		for k, v := range base {
			want[k] = v
		}
		want[key] = value
		return want
	}

	// 快照未加载：跳过，不构成受检单元。
	snapshotWant := withAttrs(metrics.AttributeReason, string(metrics.SkipNoSnapshot))
	snapshotBefore := metricsSumFor(t, metrics.MetricSkips, snapshotWant)
	evaluatedBefore := metricsSumFor(t, metrics.MetricEvaluations, base)
	result, err := engine.Match(recognizer.HTTP1Input(newTransport(now)))
	if err != nil || result.Api != "" || result.Batch != 0 {
		t.Fatalf("快照未加载时应返回空结果，实际 result=%+v err=%v", result, err)
	}
	if delta := metricsSumFor(t, metrics.MetricSkips, snapshotWant) - snapshotBefore; delta != 1 {
		t.Errorf("快照缺失的跳过量应增加 1，实际增加 %d", delta)
	}
	if delta := metricsSumFor(t, metrics.MetricEvaluations, base) - evaluatedBefore; delta != 0 {
		t.Errorf("跳过不构成受检单元，受检量不应增加，实际增加 %d", delta)
	}

	// 快照已加载但流量无响应状态码：跳过，不构成受检单元。
	loadLearnedSnapshot(t, engine, cfg, now)
	statusWant := withAttrs(metrics.AttributeReason, string(metrics.SkipNoStatusCode))
	statusBefore := metricsSumFor(t, metrics.MetricSkips, statusWant)
	noStatus := newTransport(now)
	noStatus.RspStatusCode = 0
	if _, err := engine.Match(recognizer.HTTP1Input(noStatus)); err != nil {
		t.Fatalf("无响应状态码的流量不应返回错误，实际为 %v", err)
	}
	if delta := metricsSumFor(t, metrics.MetricSkips, statusWant) - statusBefore; delta != 1 {
		t.Errorf("无状态码的跳过量应增加 1，实际增加 %d", delta)
	}

	// 未匹配：记未命中。
	missWant := withAttrs(metrics.AttributeOutcome, string(metrics.OutcomeMiss))
	missBefore := metricsSumFor(t, metrics.MetricEvaluations, missWant)
	unknownHost := newTransport(now)
	unknownHost.Host = "unknown.example.com"
	if _, err := engine.Match(recognizer.HTTP1Input(unknownHost)); err != nil {
		t.Fatalf("未匹配的流量不应返回错误，实际为 %v", err)
	}
	if delta := metricsSumFor(t, metrics.MetricEvaluations, missWant) - missBefore; delta != 1 {
		t.Errorf("未匹配的受检量应增加 1，实际增加 %d", delta)
	}

	// 命中：记受检量、产出量、相似度分布与按 API 标识的命中量。
	hitWant := withAttrs(metrics.AttributeOutcome, string(metrics.OutcomeHit))
	hitBefore := metricsSumFor(t, metrics.MetricEvaluations, hitWant)
	findingsBefore := metricsSumFor(t, metrics.MetricFindings, hitWant)
	matchesBefore := metricsSumFor(t, metrics.MetricAPIMatches, base)
	similarityBefore := metricsHistogramCountFor(t, metrics.MetricAPISimilarity, hitWant)
	result, err = engine.Match(recognizer.HTTP1Input(newTransport(now)))
	if err != nil || result.Api == "" || result.Confidence <= 0 {
		t.Fatalf("快照加载后应命中 API，实际 result=%+v err=%v", result, err)
	}
	if delta := metricsSumFor(t, metrics.MetricEvaluations, hitWant) - hitBefore; delta != 1 {
		t.Errorf("命中的受检量应增加 1，实际增加 %d", delta)
	}
	if delta := metricsSumFor(t, metrics.MetricFindings, hitWant) - findingsBefore; delta != 1 {
		t.Errorf("命中的产出量应增加 1，实际增加 %d", delta)
	}
	if delta := metricsHistogramCountFor(t, metrics.MetricAPISimilarity, hitWant) - similarityBefore; delta != 1 {
		t.Errorf("相似度应增加 1 个样本，实际增加 %d", delta)
	}
	if delta := metricsSumFor(t, metrics.MetricAPIMatches, base) - matchesBefore; delta != 1 {
		t.Errorf("API 命中量应增加 1，实际增加 %d", delta)
	}
	if !metricsHasAttribute(t, metrics.MetricAPIMatches, metrics.AttributeAPIID) {
		t.Error("API 命中量应携带 API 标识属性")
	}
}
