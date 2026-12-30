package otlp

import (
	"context"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	otelmetric "go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	collectormetricsv1 "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcev1 "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	metricsmodel "zhongkuisec.com/zhongkui/internal/models/metrics"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	pkggrpc "zhongkuisec.com/zhongkui/internal/pkg/grpc"
)

// fakeWriter 记录写入的指标行并可注入写入错误。
type fakeWriter struct {
	// rows 最近一次写入的行集合。
	rows []metricsmodel.MetricPoint
	// err 非空时 Write 返回该错误。
	err error
	// calls Write 被调用的次数。
	calls int
}

// Write 实现 MetricWriter。
func (w *fakeWriter) Write(_ context.Context, rows []metricsmodel.MetricPoint) error {
	w.calls++
	if w.err != nil {
		return w.err
	}
	w.rows = append([]metricsmodel.MetricPoint{}, rows...)
	return nil
}

// stringKV 构造字符串属性键值。
func stringKV(key, value string) *commonv1.KeyValue {
	return &commonv1.KeyValue{
		Key:   key,
		Value: &commonv1.AnyValue{Value: &commonv1.AnyValue_StringValue{StringValue: value}},
	}
}

// intPoint 构造整数数值数据点。
func intPoint(attrs []*commonv1.KeyValue, ts time.Time, value int64) *metricspb.NumberDataPoint {
	return &metricspb.NumberDataPoint{
		Attributes:   attrs,
		TimeUnixNano: uint64(ts.UnixNano()),
		Value:        &metricspb.NumberDataPoint_AsInt{AsInt: value},
	}
}

// doublePoint 构造浮点数值数据点。
func doublePoint(attrs []*commonv1.KeyValue, ts time.Time, value float64) *metricspb.NumberDataPoint {
	return &metricspb.NumberDataPoint{
		Attributes:   attrs,
		TimeUnixNano: uint64(ts.UnixNano()),
		Value:        &metricspb.NumberDataPoint_AsDouble{AsDouble: value},
	}
}

// metricRequest 构造只含一个 ResourceMetrics 的导出请求。
func metricRequest(metrics ...*metricspb.Metric) *collectormetricsv1.ExportMetricsServiceRequest {
	return &collectormetricsv1.ExportMetricsServiceRequest{
		ResourceMetrics: []*metricspb.ResourceMetrics{
			{
				Resource: &resourcev1.Resource{
					Attributes: []*commonv1.KeyValue{stringKV("service.name", "worker")},
				},
				ScopeMetrics: []*metricspb.ScopeMetrics{
					{
						Scope:   &commonv1.InstrumentationScope{Name: "zhongkui/test"},
						Metrics: metrics,
					},
				},
			},
		},
	}
}

// TestExportMapping 校验 Gauge / Sum / Histogram 字段映射、属性 JSON、时间戳与跳过计数。
func TestExportMapping(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	pointTime := time.Date(2026, 12, 30, 9, 59, 30, 0, time.UTC)
	attrs := []*commonv1.KeyValue{
		stringKV("zk.tenant", "tenant-a"),
		stringKV("zk.domain", "tag"),
	}
	sum := 12.5
	req := metricRequest(
		&metricspb.Metric{
			Name: "zk.test.gauge",
			Unit: "1",
			Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
				DataPoints: []*metricspb.NumberDataPoint{
					doublePoint(attrs, pointTime, 1.5),
					// 零值时间戳回退为当前时间，无租户属性归为平台级。
					doublePoint(nil, time.Time{}, 2.5),
				},
			}},
		},
		&metricspb.Metric{
			Name: "zk.test.counter",
			Unit: "{count}",
			Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
				DataPoints:             []*metricspb.NumberDataPoint{intPoint(attrs, pointTime, 7)},
				AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA,
				IsMonotonic:            true,
			}},
		},
		&metricspb.Metric{
			Name: "zk.test.histogram",
			Unit: "ms",
			Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
				DataPoints: []*metricspb.HistogramDataPoint{
					{
						Attributes:     attrs,
						TimeUnixNano:   uint64(pointTime.UnixNano()),
						Count:          3,
						Sum:            &sum,
						BucketCounts:   []uint64{1, 1, 1},
						ExplicitBounds: []float64{5, 10},
					},
				},
				AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_DELTA,
			}},
		},
		// 接收端自身指标必须被跳过，避免自导出递归。
		&metricspb.Metric{
			Name: "zk.observability.receiver.rows",
			Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
				DataPoints: []*metricspb.NumberDataPoint{intPoint(nil, pointTime, 100)},
			}},
		},
		// 暂不支持的指数直方图与摘要跳过并计数。
		&metricspb.Metric{
			Name: "zk.test.exp_histogram",
			Data: &metricspb.Metric_ExponentialHistogram{ExponentialHistogram: &metricspb.ExponentialHistogram{
				DataPoints: []*metricspb.ExponentialHistogramDataPoint{{TimeUnixNano: uint64(pointTime.UnixNano())}},
			}},
		},
		&metricspb.Metric{
			Name: "zk.test.summary",
			Data: &metricspb.Metric_Summary{Summary: &metricspb.Summary{
				DataPoints: []*metricspb.SummaryDataPoint{{TimeUnixNano: uint64(pointTime.UnixNano())}},
			}},
		},
	)

	writer := &fakeWriter{}
	svc := newService(writer, nil)
	svc.now = func() time.Time { return now }

	resp, err := svc.Export(context.Background(), req)
	if err != nil {
		t.Fatalf("Export 不应失败：%v", err)
	}
	if resp == nil {
		t.Fatal("Export 应返回非空响应")
	}
	if len(writer.rows) != 4 {
		t.Fatalf("应写入 4 行，实际为 %d", len(writer.rows))
	}
	byName := make(map[string][]metricsmodel.MetricPoint)
	for _, row := range writer.rows {
		byName[row.MetricName] = append(byName[row.MetricName], row)
	}
	if _, ok := byName["zk.observability.receiver.rows"]; ok {
		t.Error("接收端自身指标不应落库")
	}

	gauges := byName["zk.test.gauge"]
	if len(gauges) != 2 {
		t.Fatalf("gauge 应有 2 行，实际为 %d", len(gauges))
	}
	first := gauges[0]
	if first.MetricType != base.MetricPointTypeGauge {
		t.Errorf("metric_type 应为 gauge，实际为 %s", first.MetricType)
	}
	if first.Tenant != "tenant-a" || first.ServiceName != "worker" || first.Scope != "zhongkui/test" {
		t.Errorf("租户/服务/scope 映射不正确：%+v", first)
	}
	if first.Unit != "1" || first.Value != 1.5 {
		t.Errorf("单位或值映射不正确：%+v", first)
	}
	if !first.Timestamp.Equal(pointTime) || !first.CreatedAt.Equal(now) {
		t.Errorf("时间戳映射不正确：%+v", first)
	}
	if first.Attributes != `{"zk.domain":"tag","zk.tenant":"tenant-a"}` {
		t.Errorf("attributes 应保留全部属性，实际为 %s", first.Attributes)
	}
	second := gauges[1]
	if second.Tenant != "" || second.Attributes != "{}" || !second.Timestamp.Equal(now) {
		t.Errorf("缺省租户/属性/时间戳回退不正确：%+v", second)
	}

	counters := byName["zk.test.counter"]
	if len(counters) != 1 || counters[0].MetricType != base.MetricPointTypeCounter || counters[0].Value != 7 {
		t.Errorf("counter 映射不正确：%+v", counters)
	}
	histograms := byName["zk.test.histogram"]
	if len(histograms) != 1 {
		t.Fatalf("histogram 应有 1 行，实际为 %d", len(histograms))
	}
	histogram := histograms[0]
	if histogram.MetricType != base.MetricPointTypeHistogram {
		t.Errorf("metric_type 应为 histogram，实际为 %s", histogram.MetricType)
	}
	if histogram.Value != 12.5 || histogram.ValueSum != 12.5 || histogram.ValueCount != 3 {
		t.Errorf("histogram 数值映射不正确：%+v", histogram)
	}
	if len(histogram.BucketCounts) != 3 || histogram.BucketCounts[0] != 1 {
		t.Errorf("bucket_counts 应为 [1 1 1]，实际为 %v", histogram.BucketCounts)
	}
	if len(histogram.ExplicitBounds) != 2 || histogram.ExplicitBounds[1] != 10 {
		t.Errorf("explicit_bounds 应为 [5 10]，实际为 %v", histogram.ExplicitBounds)
	}
}

// TestExportCumulativeSumDelta 校验累计 Sum 首次按当前值、后续差值、回退按重置处理。
func TestExportCumulativeSumDelta(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	pointTime := now.Add(-time.Second)
	writer := &fakeWriter{}
	svc := newService(writer, nil)
	svc.now = func() time.Time { return now }

	cumulative := func(value int64) *collectormetricsv1.ExportMetricsServiceRequest {
		return metricRequest(&metricspb.Metric{
			Name: "zk.test.cumulative",
			Data: &metricspb.Metric_Sum{Sum: &metricspb.Sum{
				DataPoints:             []*metricspb.NumberDataPoint{intPoint(nil, pointTime, value)},
				AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
			}},
		})
	}

	cases := []struct {
		name  string
		input int64
		want  float64
	}{
		{name: "首次出现", input: 10, want: 10},
		{name: "后续差值", input: 25, want: 15},
		{name: "计数重置", input: 5, want: 5},
	}
	for _, tc := range cases {
		if _, err := svc.Export(context.Background(), cumulative(tc.input)); err != nil {
			t.Fatalf("%s Export 失败：%v", tc.name, err)
		}
		if len(writer.rows) != 1 {
			t.Fatalf("%s 应写入 1 行，实际为 %d", tc.name, len(writer.rows))
		}
		if writer.rows[0].Value != tc.want {
			t.Errorf("%s delta 应为 %v，实际为 %v", tc.name, tc.want, writer.rows[0].Value)
		}
	}
}

// TestExportCumulativeHistogramDelta 校验累计直方图差分为 delta 与重置语义。
func TestExportCumulativeHistogramDelta(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	pointTime := now.Add(-time.Second)
	writer := &fakeWriter{}
	svc := newService(writer, nil)
	svc.now = func() time.Time { return now }

	cumulative := func(count uint64, sum float64, buckets []uint64) *collectormetricsv1.ExportMetricsServiceRequest {
		return metricRequest(&metricspb.Metric{
			Name: "zk.test.cumulative_histogram",
			Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
				DataPoints: []*metricspb.HistogramDataPoint{
					{
						TimeUnixNano:   uint64(pointTime.UnixNano()),
						Count:          count,
						Sum:            &sum,
						BucketCounts:   buckets,
						ExplicitBounds: []float64{5},
					},
				},
				AggregationTemporality: metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE,
			}},
		})
	}

	cases := []struct {
		name        string
		count       uint64
		sum         float64
		buckets     []uint64
		wantCount   uint64
		wantSum     float64
		wantBuckets []uint64
	}{
		{name: "首次出现", count: 2, sum: 5, buckets: []uint64{1, 1}, wantCount: 2, wantSum: 5, wantBuckets: []uint64{1, 1}},
		{name: "后续差值", count: 5, sum: 12, buckets: []uint64{2, 3}, wantCount: 3, wantSum: 7, wantBuckets: []uint64{1, 2}},
		{name: "计数重置", count: 1, sum: 2, buckets: []uint64{1, 0}, wantCount: 1, wantSum: 2, wantBuckets: []uint64{1, 0}},
	}
	for _, tc := range cases {
		if _, err := svc.Export(context.Background(), cumulative(tc.count, tc.sum, tc.buckets)); err != nil {
			t.Fatalf("%s Export 失败：%v", tc.name, err)
		}
		if len(writer.rows) != 1 {
			t.Fatalf("%s 应写入 1 行，实际为 %d", tc.name, len(writer.rows))
		}
		row := writer.rows[0]
		if row.ValueCount != tc.wantCount || row.ValueSum != tc.wantSum || row.Value != tc.wantSum {
			t.Errorf("%s 计数/总和 delta 不正确：%+v", tc.name, row)
		}
		if len(row.BucketCounts) != len(tc.wantBuckets) {
			t.Fatalf("%s 桶计数长度不正确：%v", tc.name, row.BucketCounts)
		}
		for i := range tc.wantBuckets {
			if row.BucketCounts[i] != tc.wantBuckets[i] {
				t.Errorf("%s 桶计数 delta 应为 %v，实际为 %v", tc.name, tc.wantBuckets, row.BucketCounts)
				break
			}
		}
	}
}

// TestExportInvalidArgument 校验非法请求返回 InvalidArgument 且不写入任何数据。
func TestExportInvalidArgument(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	writer := &fakeWriter{}
	svc := newService(writer, nil)
	svc.now = func() time.Time { return now }

	requests := map[string]*collectormetricsv1.ExportMetricsServiceRequest{
		"空指标名": metricRequest(&metricspb.Metric{
			Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{}},
		}),
		"数值点缺少值": metricRequest(&metricspb.Metric{
			Name: "zk.test.no_value",
			Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
				DataPoints: []*metricspb.NumberDataPoint{{TimeUnixNano: uint64(now.UnixNano())}},
			}},
		}),
		"直方图桶计数与上界不匹配": metricRequest(&metricspb.Metric{
			Name: "zk.test.bad_histogram",
			Data: &metricspb.Metric_Histogram{Histogram: &metricspb.Histogram{
				DataPoints: []*metricspb.HistogramDataPoint{{
					TimeUnixNano:   uint64(now.UnixNano()),
					BucketCounts:   []uint64{1, 1},
					ExplicitBounds: []float64{1, 2},
				}},
			}},
		}),
	}
	for name, req := range requests {
		_, err := svc.Export(context.Background(), req)
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s 应返回 InvalidArgument，实际为 %v", name, err)
		}
	}
	if writer.calls != 0 {
		t.Errorf("非法请求不应调用写入，实际调用 %d 次", writer.calls)
	}
}

// TestExportWriteFailure 校验写入失败返回可重试状态并记录错误。
func TestExportWriteFailure(t *testing.T) {
	now := time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)
	writer := &fakeWriter{err: context.DeadlineExceeded}
	svc := newService(writer, nil)
	svc.now = func() time.Time { return now }

	req := metricRequest(&metricspb.Metric{
		Name: "zk.test.gauge",
		Data: &metricspb.Metric_Gauge{Gauge: &metricspb.Gauge{
			DataPoints: []*metricspb.NumberDataPoint{doublePoint(nil, now, 1)},
		}},
	})
	_, err := svc.Export(context.Background(), req)
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("写入失败应返回 Unavailable，实际为 %v", err)
	}
	if writer.calls != 1 {
		t.Errorf("应调用写入 1 次，实际为 %d", writer.calls)
	}
}

// TestStandardOTLPClientExporter 用标准 OTLP gRPC exporter 对测试服务器上报并断言写入行。
func TestStandardOTLPClientExporter(t *testing.T) {
	cfg := &pkggrpc.ServerConfig{BaseConfig: pkggrpc.BaseConfig{Host: "127.0.0.1", Port: 0}}
	server, err := pkggrpc.NewServerWithoutAuth(cfg)
	if err != nil {
		t.Fatalf("创建测试 gRPC 服务器失败：%v", err)
	}
	writer := &fakeWriter{}
	if _, err := NewService(Deps{GrpcServer: server, Writer: writer}); err != nil {
		t.Fatalf("装配接收服务失败：%v", err)
	}
	go func() {
		_ = server.Serve()
	}()
	defer server.Stop()

	ctx := context.Background()
	exp, err := otlpmetricgrpc.New(ctx,
		otlpmetricgrpc.WithEndpoint(server.Addr().String()),
		otlpmetricgrpc.WithInsecure(),
		otlpmetricgrpc.WithTemporalitySelector(deltaTemporalitySelectorForTest),
	)
	if err != nil {
		t.Fatalf("创建 OTLP exporter 失败：%v", err)
	}
	reader := sdkmetric.NewPeriodicReader(exp, sdkmetric.WithInterval(50*time.Millisecond))
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() {
		_ = provider.Shutdown(ctx)
	}()
	counter, err := provider.Meter("zhongkui/test").Int64Counter("zk.test.client.counter")
	if err != nil {
		t.Fatalf("创建计数器失败：%v", err)
	}
	counter.Add(ctx, 3, otelmetric.WithAttributes(attribute.String("zk.tenant", "tenant-a")))
	if err := provider.ForceFlush(ctx); err != nil {
		t.Fatalf("强制导出失败：%v", err)
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		if len(writer.rows) > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("等待接收端写入超时")
		}
		time.Sleep(20 * time.Millisecond)
	}
	found := false
	for _, row := range writer.rows {
		if row.MetricName == "zk.test.client.counter" {
			found = true
			if row.Value != 3 || row.Tenant != "tenant-a" || row.MetricType != base.MetricPointTypeCounter {
				t.Errorf("接收行内容不正确：%+v", row)
			}
		}
	}
	if !found {
		t.Errorf("未找到上报的指标行：%+v", writer.rows)
	}
}

// deltaTemporalitySelectorForTest 返回 delta 时序，供标准客户端导出器测试使用。
func deltaTemporalitySelectorForTest(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.DeltaTemporality
}
