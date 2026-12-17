package metrics

import (
	"context"
	"math"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"zhongkuisec.com/zhongkui/internal/models"
)

// newTestRecorder 用手动 reader 构造可断言采集结果的记录器，用例结束关闭 MeterProvider。
func newTestRecorder(t *testing.T) (*Recorder, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() {
		_ = provider.Shutdown(context.Background())
	})
	return newRecorder(provider.Meter("test")), reader
}

// collect 触发一次指标采集，失败时终止用例。
func collect(t *testing.T, reader *sdkmetric.ManualReader) metricdata.ResourceMetrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("采集指标失败: %v", err)
	}
	return rm
}

// metricByName 按名称查找指标，未找到时终止用例。
func metricByName(t *testing.T, rm metricdata.ResourceMetrics, name string) metricdata.Metrics {
	t.Helper()
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metrics := range scopeMetrics.Metrics {
			if metrics.Name == name {
				return metrics
			}
		}
	}
	t.Fatalf("未采集到指标 %s", name)
	return metricdata.Metrics{}
}

// sumOf 取求和类指标的聚合数据，类型不符或缺失时终止用例。
func sumOf(t *testing.T, rm metricdata.ResourceMetrics, name string) metricdata.Sum[int64] {
	t.Helper()
	data, ok := metricByName(t, rm, name).Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("指标 %s 应为 int64 求和类型，实际为 %T", name, metricByName(t, rm, name).Data)
	}
	return data
}

// histogramOf 取 float64 直方图类指标的聚合数据，类型不符或缺失时终止用例。
func histogramOf(t *testing.T, rm metricdata.ResourceMetrics, name string) metricdata.Histogram[float64] {
	t.Helper()
	data, ok := metricByName(t, rm, name).Data.(metricdata.Histogram[float64])
	if !ok {
		t.Fatalf("指标 %s 应为 float64 直方图类型，实际为 %T", name, metricByName(t, rm, name).Data)
	}
	return data
}

// intHistogramOf 取 int64 直方图类指标的聚合数据，类型不符或缺失时终止用例。
func intHistogramOf(t *testing.T, rm metricdata.ResourceMetrics, name string) metricdata.Histogram[int64] {
	t.Helper()
	data, ok := metricByName(t, rm, name).Data.(metricdata.Histogram[int64])
	if !ok {
		t.Fatalf("指标 %s 应为 int64 直方图类型，实际为 %T", name, metricByName(t, rm, name).Data)
	}
	return data
}

// floatGaugeOf 取 float64 瞬时值类指标的聚合数据，类型不符或缺失时终止用例。
func floatGaugeOf(t *testing.T, rm metricdata.ResourceMetrics, name string) metricdata.Gauge[float64] {
	t.Helper()
	data, ok := metricByName(t, rm, name).Data.(metricdata.Gauge[float64])
	if !ok {
		t.Fatalf("指标 %s 应为 float64 仪表类型，实际为 %T", name, metricByName(t, rm, name).Data)
	}
	return data
}

// intGaugeOf 取 int64 瞬时值类指标的聚合数据，类型不符或缺失时终止用例。
func intGaugeOf(t *testing.T, rm metricdata.ResourceMetrics, name string) metricdata.Gauge[int64] {
	t.Helper()
	data, ok := metricByName(t, rm, name).Data.(metricdata.Gauge[int64])
	if !ok {
		t.Fatalf("指标 %s 应为 int64 仪表类型，实际为 %T", name, metricByName(t, rm, name).Data)
	}
	return data
}

// attrString 读取属性集合中指定键的字符串取值，缺失时返回空串与 false。
func attrString(attrs attribute.Set, key attribute.Key) (string, bool) {
	value, ok := attrs.Value(key)
	if !ok {
		return "", false
	}
	return value.AsString(), true
}

// attrInt64 读取属性集合中指定键的整数取值，缺失时返回 0 与 false。
func attrInt64(attrs attribute.Set, key attribute.Key) (int64, bool) {
	value, ok := attrs.Value(key)
	if !ok {
		return 0, false
	}
	return value.AsInt64(), true
}

// TestRecorderEvaluationsTenant 校验 evaluations 按租户与结果拆分：上下文租户回退、显式租户优先，
// 公共属性（域 / 阶段 / 结果 / 模型）随数据点输出。
func TestRecorderEvaluationsTenant(t *testing.T) {
	recorder, reader := newTestRecorder(t)
	ctx := WithTenant(context.Background(), "tenant-ctx")

	recorder.Evaluations(ctx, TagEvent{
		Event: Event{Domain: models.IdentificationDomainTag, Stage: StageRecognize, Outcome: OutcomeHit},
		Model: models.ModelKeyPacketIPv4TCP,
	})
	recorder.Evaluations(context.Background(), Event{Tenant: "tenant-explicit", Domain: models.IdentificationDomainRisk, Outcome: OutcomeMiss})
	// 无上下文租户且无显式租户时归为平台级，属性仍带空串租户。
	recorder.Evaluations(context.Background(), Event{Domain: models.IdentificationDomainAPI, Outcome: OutcomeError})

	sum := sumOf(t, collect(t, reader), MetricEvaluations)
	if len(sum.DataPoints) != 3 {
		t.Fatalf("按租户与结果拆分后应有 3 个数据点，实际为 %d", len(sum.DataPoints))
	}

	byTenant := make(map[string]metricdata.DataPoint[int64], len(sum.DataPoints))
	for _, dp := range sum.DataPoints {
		tenant, ok := attrString(dp.Attributes, AttributeTenant)
		if !ok {
			t.Fatalf("数据点必须携带租户属性，实际属性为 %v", dp.Attributes.ToSlice())
		}
		byTenant[tenant] = dp
	}

	if dp, ok := byTenant["tenant-ctx"]; !ok || dp.Value != 1 {
		t.Fatalf("上下文租户 tenant-ctx 的受检量应为 1，实际为 %v", byTenant)
	} else if outcome, _ := attrString(dp.Attributes, AttributeOutcome); outcome != string(OutcomeHit) {
		t.Errorf("tenant-ctx 的结果属性应为 %s，实际为 %q", OutcomeHit, outcome)
	} else if model, _ := attrString(dp.Attributes, AttributeModel); model != string(models.ModelKeyPacketIPv4TCP) {
		t.Errorf("tenant-ctx 的模型属性应为 %s，实际为 %q", models.ModelKeyPacketIPv4TCP, model)
	}

	if dp, ok := byTenant["tenant-explicit"]; !ok || dp.Value != 1 {
		t.Fatalf("显式租户 tenant-explicit 的受检量应为 1，实际为 %v", byTenant)
	} else if _, ok := attrString(dp.Attributes, AttributeModel); ok {
		t.Error("空模型字段不应产生模型属性")
	}

	if dp, ok := byTenant[""]; !ok || dp.Value != 1 {
		t.Fatalf("平台级受检量应为 1，实际为 %v", byTenant)
	} else if outcome, _ := attrString(dp.Attributes, AttributeOutcome); outcome != string(OutcomeError) {
		t.Errorf("平台级数据点的结果属性应为 %s，实际为 %q", OutcomeError, outcome)
	}
}

// TestRecorderSkipAndMatchAttributes 校验跳过原因、API 标识与反馈判定的特有属性按方法叠加。
func TestRecorderSkipAndMatchAttributes(t *testing.T) {
	recorder, reader := newTestRecorder(t)
	ctx := WithTenant(context.Background(), "tenant-a")

	recorder.Skips(ctx, TagEvent{Event: Event{Domain: models.IdentificationDomainRisk, Stage: StageDetect}}, SkipInvalidThreshold)
	recorder.APIMatches(ctx, APIEvent{Event: Event{Domain: models.IdentificationDomainAPI, Stage: StageRecognize}}, "api-uuid")
	recorder.APIMatches(ctx, APIEvent{Event: Event{Domain: models.IdentificationDomainAPI, Stage: StageRecognize}}, "")
	recorder.Feedback(ctx, Event{Domain: models.IdentificationDomainTag}, models.IdentificationVerdictWrong)

	rm := collect(t, reader)

	skips := sumOf(t, rm, MetricSkips)
	if len(skips.DataPoints) != 1 || skips.DataPoints[0].Value != 1 {
		t.Fatalf("跳过量应为 1，实际为 %v", skips.DataPoints)
	}
	if reason, _ := attrString(skips.DataPoints[0].Attributes, AttributeReason); reason != string(SkipInvalidThreshold) {
		t.Errorf("跳过原因属性应为 %s，实际为 %q", SkipInvalidThreshold, reason)
	}

	matches := sumOf(t, rm, MetricAPIMatches)
	if len(matches.DataPoints) != 2 {
		t.Fatalf("API 命中量应有 2 个数据点（含空标识），实际为 %d", len(matches.DataPoints))
	}
	hasAPIID := false
	for _, dp := range matches.DataPoints {
		apiID, ok := attrString(dp.Attributes, AttributeAPIID)
		if !ok {
			continue
		}
		if apiID == "api-uuid" {
			hasAPIID = true
		} else {
			t.Errorf("API 标识属性应为 api-uuid，实际为 %q", apiID)
		}
	}
	if !hasAPIID {
		t.Error("命中数据点应携带 API 标识属性")
	}

	feedback := sumOf(t, rm, MetricFeedback)
	if len(feedback.DataPoints) != 1 {
		t.Fatalf("反馈量应有 1 个数据点，实际为 %d", len(feedback.DataPoints))
	}
	if verdict, _ := attrString(feedback.DataPoints[0].Attributes, AttributeFeedback); verdict != string(models.IdentificationVerdictWrong) {
		t.Errorf("反馈判定属性应为 %s，实际为 %q", models.IdentificationVerdictWrong, verdict)
	}
}

// TestRecorderHistogramsAndGauges 校验耗时、域内分布与仪表值按显式桶边界与事件属性记录。
func TestRecorderHistogramsAndGauges(t *testing.T) {
	recorder, reader := newTestRecorder(t)
	ctx := WithTenant(context.Background(), "tenant-a")
	ev := APIEvent{
		Event:    Event{Domain: models.IdentificationDomainAPI, Stage: StageRecognize},
		Protocol: models.ProtocolHTTP1,
		APIBatch: 7,
	}

	recorder.Duration(ctx, ev, 250*time.Millisecond)
	recorder.Findings(ctx, ev, 3)
	recorder.RuleHits(ctx, ev, 1)
	recorder.TagRuleHitShare(ctx, ev, 0.5)
	recorder.TagTagsPerRecord(ctx, ev, 4)
	recorder.RiskHitExcessRatio(ctx, ev, 1.5)
	recorder.RiskMissProximity(ctx, ev, 0.9)
	recorder.RiskRuleThreshold(ctx, ev, 100)
	recorder.APISimilarity(ctx, ev, 0.8)
	recorder.APISimilarityThreshold(ctx, ev, 0.8)
	recorder.APILag(ctx, ev, 12)
	recorder.APISnapshotMetaCount(ctx, ev, 42)

	rm := collect(t, reader)

	if unit := metricByName(t, rm, MetricDuration).Unit; unit != "s" {
		t.Errorf("耗时指标单位应为 s，实际为 %q", unit)
	}
	// 单位由注册表声明随仪器上报：图表纵轴据此标注量纲，无需前端另行维护映射。
	units := map[string]string{
		MetricFindings:             "item",
		MetricTagRuleHitShare:      "ratio",
		MetricAPILag:               "batch",
		MetricAPISnapshotMetaCount: "piece",
	}
	for key, want := range units {
		if unit := metricByName(t, rm, key).Unit; unit != want {
			t.Errorf("指标 %s 的单位应为 %q，实际为 %q", key, want, unit)
		}
	}
	durations := histogramOf(t, rm, MetricDuration)
	if len(durations.DataPoints) != 1 {
		t.Fatalf("耗时应收到 1 个样本，实际为 %d 个数据点", len(durations.DataPoints))
	}
	if dp := durations.DataPoints[0]; dp.Count != 1 || math.Abs(dp.Sum-0.25) > 1e-9 {
		t.Errorf("耗时样本计数/总和应为 1/0.25，实际为 %d/%v", dp.Count, dp.Sum)
	} else if len(dp.Bounds) == 0 || dp.Bounds[0] != 0.0005 || dp.Bounds[len(dp.Bounds)-1] != 10 {
		t.Errorf("耗时应使用显式桶边界 0.0005~10，实际为 %v", dp.Bounds)
	}

	hitShares := histogramOf(t, rm, MetricTagRuleHitShare)
	if dp := hitShares.DataPoints[0]; dp.Count != 1 || math.Abs(dp.Sum-0.5) > 1e-9 {
		t.Errorf("规则命中占比样本计数/总和应为 1/0.5，实际为 %d/%v", dp.Count, dp.Sum)
	} else if len(dp.Bounds) != 21 || dp.Bounds[20] != 1 {
		t.Errorf("规则命中占比应使用 0~1、步长 0.05 的桶边界，实际为 %v", dp.Bounds)
	}

	tagsPerRecord := intHistogramOf(t, rm, MetricTagTagsPerRecord)
	if dp := tagsPerRecord.DataPoints[0]; dp.Count != 1 || dp.Sum != 4 {
		t.Errorf("单条记录标签数样本计数/总和应为 1/4，实际为 %d/%d", dp.Count, dp.Sum)
	}

	excess := histogramOf(t, rm, MetricRiskHitExcessRatio)
	if dp := excess.DataPoints[0]; dp.Count != 1 || math.Abs(dp.Sum-1.5) > 1e-9 {
		t.Errorf("超出阈值余量样本计数/总和应为 1/1.5，实际为 %d/%v", dp.Count, dp.Sum)
	}

	proximity := histogramOf(t, rm, MetricRiskMissProximity)
	if dp := proximity.DataPoints[0]; dp.Count != 1 || math.Abs(dp.Sum-0.9) > 1e-9 {
		t.Errorf("贴近度样本计数/总和应为 1/0.9，实际为 %d/%v", dp.Count, dp.Sum)
	}

	thresholds := intGaugeOf(t, rm, MetricRiskRuleThreshold)
	if len(thresholds.DataPoints) != 1 || thresholds.DataPoints[0].Value != 100 {
		t.Fatalf("规则阈值应为 100，实际为 %v", thresholds.DataPoints)
	}

	similarities := histogramOf(t, rm, MetricAPISimilarity)
	if dp := similarities.DataPoints[0]; dp.Count != 1 || math.Abs(dp.Sum-0.8) > 1e-9 {
		t.Errorf("相似度样本计数/总和应为 1/0.8，实际为 %d/%v", dp.Count, dp.Sum)
	}

	similarityThreshold := floatGaugeOf(t, rm, MetricAPISimilarityThreshold)
	if len(similarityThreshold.DataPoints) != 1 || math.Abs(similarityThreshold.DataPoints[0].Value-0.8) > 1e-9 {
		t.Fatalf("相似度阈值应为 0.8，实际为 %v", similarityThreshold.DataPoints)
	}

	lags := intGaugeOf(t, rm, MetricAPILag)
	if len(lags.DataPoints) != 1 || lags.DataPoints[0].Value != 12 {
		t.Fatalf("滞后量应为 12，实际为 %v", lags.DataPoints)
	}

	metas := intGaugeOf(t, rm, MetricAPISnapshotMetaCount)
	if len(metas.DataPoints) != 1 || metas.DataPoints[0].Value != 42 {
		t.Fatalf("快照元信息数应为 42，实际为 %v", metas.DataPoints)
	}

	findings := sumOf(t, rm, MetricFindings)
	if len(findings.DataPoints) != 1 || findings.DataPoints[0].Value != 3 {
		t.Fatalf("产出量应为 3，实际为 %v", findings.DataPoints)
	}
	if batch, _ := attrInt64(findings.DataPoints[0].Attributes, AttributeAPIBatch); batch != 7 {
		t.Errorf("批次属性应为 7，实际为 %d", batch)
	}
	if protocol, _ := attrString(findings.DataPoints[0].Attributes, AttributeProtocol); protocol != string(models.ProtocolHTTP1) {
		t.Errorf("协议属性应为 %s，实际为 %q", models.ProtocolHTTP1, protocol)
	}

	ruleHits := sumOf(t, rm, MetricRuleHits)
	if len(ruleHits.DataPoints) != 1 || ruleHits.DataPoints[0].Value != 1 {
		t.Fatalf("规则命中量应为 1，实际为 %v", ruleHits.DataPoints)
	}
}

// TestRecorderNilSafe 校验 nil Recorder 与仪器缺失的 Recorder 都不会 panic。
func TestRecorderNilSafe(t *testing.T) {
	ctx := context.Background()
	ev := Event{Domain: models.IdentificationDomainTag}

	var nilRecorder *Recorder
	nilRecorder.Evaluations(ctx, ev)
	nilRecorder.Skips(ctx, ev, SkipNoRules)
	nilRecorder.Findings(ctx, ev, 1)
	nilRecorder.Duration(ctx, ev, time.Second)
	nilRecorder.RuleHits(ctx, ev, 1)
	nilRecorder.Feedback(ctx, ev, models.IdentificationVerdictCorrect)
	nilRecorder.TagRuleHitShare(ctx, ev, 0.5)
	nilRecorder.TagTagsPerRecord(ctx, ev, 2)
	nilRecorder.RiskHitExcessRatio(ctx, ev, 1.5)
	nilRecorder.RiskMissProximity(ctx, ev, 0.9)
	nilRecorder.RiskRuleThreshold(ctx, ev, 10)
	nilRecorder.APISimilarity(ctx, ev, 0.8)
	nilRecorder.APISimilarityThreshold(ctx, ev, 0.8)
	nilRecorder.APIMatches(ctx, ev, "api-uuid")
	nilRecorder.APILag(ctx, ev, 1)
	nilRecorder.APISnapshotMetaCount(ctx, ev, 1)

	var empty Recorder
	empty.Evaluations(ctx, ev)
	empty.Skips(ctx, ev, SkipNoRules)
	empty.Findings(ctx, ev, 1)
	empty.Duration(ctx, ev, time.Second)
	empty.RuleHits(ctx, ev, 1)
	empty.Feedback(ctx, ev, models.IdentificationVerdictCorrect)
	empty.TagRuleHitShare(ctx, ev, 0.5)
	empty.TagTagsPerRecord(ctx, ev, 2)
	empty.RiskHitExcessRatio(ctx, ev, 1.5)
	empty.RiskMissProximity(ctx, ev, 0.9)
	empty.RiskRuleThreshold(ctx, ev, 10)
	empty.APISimilarity(ctx, ev, 0.8)
	empty.APISimilarityThreshold(ctx, ev, 0.8)
	empty.APIMatches(ctx, ev, "api-uuid")
	empty.APILag(ctx, ev, 1)
	empty.APISnapshotMetaCount(ctx, ev, 1)
}

// TestNewRecorderNilMeter 校验 Meter 为 nil 时不构造记录器，避免空仪器集合被误用。
func TestNewRecorderNilMeter(t *testing.T) {
	if recorder := newRecorder(nil); recorder != nil {
		t.Error("Meter 为 nil 时应返回 nil")
	}
}
