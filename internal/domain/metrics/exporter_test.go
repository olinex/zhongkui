package metrics

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/instrumentation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"gorm.io/gorm/schema"

	"zhongkuisec.com/zhongkui/internal/models/metrics"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// TestRowsOf 校验聚合点到明细行的字段映射、自指标跳过、租户提取与属性 JSON 内容。
func TestRowsOf(t *testing.T) {
	now := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	pointTime := time.Date(2026, 12, 12, 9, 59, 30, 0, time.UTC)

	resource := sdkresource.NewSchemaless(semconv.ServiceName("worker"))
	scope := instrumentation.Scope{Name: "zhongkui/test"}
	tenantAttrs := attribute.NewSet(
		attribute.String(string(tenantAttributeKey), "tenant-a"),
		attribute.String("zk.domain", "tag"),
	)

	rm := &metricdata.ResourceMetrics{
		Resource: resource,
		ScopeMetrics: []metricdata.ScopeMetrics{
			{
				Scope: scope,
				Metrics: []metricdata.Metrics{
					{
						Name: "zk.test.gauge",
						Unit: "1",
						Data: metricdata.Gauge[float64]{
							DataPoints: []metricdata.DataPoint[float64]{
								{Attributes: tenantAttrs, Time: pointTime, Value: 1.5},
								{Attributes: attribute.NewSet(), Time: time.Time{}, Value: 2.5},
							},
						},
					},
					{
						Name: "zk.test.counter",
						Unit: "{count}",
						Data: metricdata.Sum[int64]{
							DataPoints: []metricdata.DataPoint[int64]{
								{Attributes: tenantAttrs, Time: pointTime, Value: 7},
							},
							Temporality: metricdata.DeltaTemporality,
							IsMonotonic: true,
						},
					},
					{
						Name: "zk.test.histogram",
						Unit: "ms",
						Data: metricdata.Histogram[float64]{
							DataPoints: []metricdata.HistogramDataPoint[float64]{
								{
									Attributes:   tenantAttrs,
									Time:         pointTime,
									Count:        3,
									Sum:          12.5,
									Bounds:       []float64{5, 10},
									BucketCounts: []uint64{1, 1, 1},
								},
							},
							Temporality: metricdata.DeltaTemporality,
						},
					},
					{
						// 导出器自身指标必须被跳过，避免自导出递归。
						Name: "zk.observability.exporter.rows",
						Data: metricdata.Sum[int64]{
							DataPoints: []metricdata.DataPoint[int64]{
								{Attributes: attribute.NewSet(), Time: pointTime, Value: 100},
							},
						},
					},
					{
						// 第二个自指标逐点计入丢弃数。
						Name: "zk.observability.exporter.errors",
						Data: metricdata.Sum[int64]{
							DataPoints: []metricdata.DataPoint[int64]{
								{Attributes: attribute.NewSet(), Time: pointTime, Value: 1},
							},
						},
					},
				},
			},
		},
	}

	rows, dropped := rowsOf(rm, now)

	byName := make(map[string][]metrics.MetricPoint, len(rows))
	for _, row := range rows {
		byName[row.MetricName] = append(byName[row.MetricName], row)
	}

	if len(rows) != 4 {
		t.Fatalf("行数应为 4，实际为 %d", len(rows))
	}
	// 自指标的数据点被跳过并计入丢弃数，普通指标的映射不受影响。
	if dropped != 2 {
		t.Errorf("自指标丢弃的数据点数应为 2，实际为 %d", dropped)
	}
	if _, ok := byName["zk.observability.exporter.rows"]; ok {
		t.Error("导出器自身指标不应落库")
	}
	if _, ok := byName["zk.observability.exporter.dropped"]; ok {
		t.Error("导出器自身指标不应落库")
	}

	gauges := byName["zk.test.gauge"]
	if len(gauges) != 2 {
		t.Fatalf("zk.test.gauge 应有 2 行，实际为 %d", len(gauges))
	}
	first := gauges[0]
	if first.MetricType != base.MetricPointTypeGauge {
		t.Errorf("metric_type 应为 %s，实际为 %s", base.MetricPointTypeGauge, first.MetricType)
	}
	if first.Tenant != "tenant-a" {
		t.Errorf("tenant 应为 tenant-a，实际为 %q", first.Tenant)
	}
	if first.ServiceName != "worker" {
		t.Errorf("service_name 应为 worker，实际为 %q", first.ServiceName)
	}
	if first.Scope != scope.Name {
		t.Errorf("scope 应为 %s，实际为 %q", scope.Name, first.Scope)
	}
	if first.Unit != "1" {
		t.Errorf("unit 应为 1，实际为 %q", first.Unit)
	}
	if first.Value != 1.5 {
		t.Errorf("value 应为 1.5，实际为 %v", first.Value)
	}
	if !first.Timestamp.Equal(pointTime) {
		t.Errorf("timestamp 应为 %v，实际为 %v", pointTime, first.Timestamp)
	}
	if !first.CreatedAt.Equal(now) {
		t.Errorf("created_at 应为 %v，实际为 %v", now, first.CreatedAt)
	}
	if string(first.Attributes) != `{"zk.domain":"tag","zk.tenant":"tenant-a"}` {
		t.Errorf("attributes 应保留全部属性，实际为 %s", first.Attributes)
	}

	// 无租户属性的数据点归为平台级，零值时间戳回退到当前时间。
	second := gauges[1]
	if second.Tenant != "" {
		t.Errorf("缺少租户属性时 tenant 应为空串，实际为 %q", second.Tenant)
	}
	if second.Attributes != "{}" {
		t.Errorf("无属性时 attributes 应为 {}，实际为 %s", second.Attributes)
	}
	if !second.Timestamp.Equal(now) {
		t.Errorf("零值时间戳应回退到 %v，实际为 %v", now, second.Timestamp)
	}

	counters := byName["zk.test.counter"]
	if len(counters) != 1 {
		t.Fatalf("zk.test.counter 应有 1 行，实际为 %d", len(counters))
	}
	if counters[0].MetricType != base.MetricPointTypeCounter {
		t.Errorf("metric_type 应为 %s，实际为 %s", base.MetricPointTypeCounter, counters[0].MetricType)
	}
	if counters[0].Value != 7 {
		t.Errorf("value 应为 7，实际为 %v", counters[0].Value)
	}

	histograms := byName["zk.test.histogram"]
	if len(histograms) != 1 {
		t.Fatalf("zk.test.histogram 应有 1 行，实际为 %d", len(histograms))
	}
	histogram := histograms[0]
	if histogram.MetricType != base.MetricPointTypeHistogram {
		t.Errorf("metric_type 应为 %s，实际为 %s", base.MetricPointTypeHistogram, histogram.MetricType)
	}
	if histogram.Value != 12.5 || histogram.ValueSum != 12.5 {
		t.Errorf("histogram 的 value / value_sum 应为 12.5，实际为 %v / %v", histogram.Value, histogram.ValueSum)
	}
	if histogram.ValueCount != 3 {
		t.Errorf("value_count 应为 3，实际为 %d", histogram.ValueCount)
	}
	if len(histogram.BucketCounts) != 3 || histogram.BucketCounts[0] != 1 {
		t.Errorf("bucket_counts 应为 [1 1 1]，实际为 %v", histogram.BucketCounts)
	}
	if len(histogram.ExplicitBounds) != 2 || histogram.ExplicitBounds[1] != 10 {
		t.Errorf("explicit_bounds 应为 [5 10]，实际为 %v", histogram.ExplicitBounds)
	}
}

// TestRowsOfNil 校验空输入返回空结果，导出器不会因 nil 输入 panic。
func TestRowsOfNil(t *testing.T) {
	rows, dropped := rowsOf(nil, time.Now())
	if len(rows) != 0 || dropped != 0 {
		t.Errorf("nil 输入应返回空行且无丢弃，实际 rows=%d dropped=%d", len(rows), dropped)
	}
}

// TestNewClickHouseMetricExporterNilDB 校验 db 为 nil 时构造函数返回 nil，由调用方跳过装配。
func TestNewClickHouseMetricExporterNilDB(t *testing.T) {
	if exp := NewClickHouseMetricExporter(nil, nil); exp != nil {
		t.Error("db 为 nil 时应返回 nil")
	}
}

// TestTemporalityDelta 校验全部仪器类型都使用 delta 时序，保证区间求和不重复计数。
func TestTemporalityDelta(t *testing.T) {
	exp := &ClickHouseMetricExporter{}
	kinds := []sdkmetric.InstrumentKind{
		sdkmetric.InstrumentKindCounter,
		sdkmetric.InstrumentKindUpDownCounter,
		sdkmetric.InstrumentKindHistogram,
		sdkmetric.InstrumentKindObservableCounter,
		sdkmetric.InstrumentKindObservableUpDownCounter,
		sdkmetric.InstrumentKindObservableGauge,
	}
	for _, kind := range kinds {
		if got := exp.Temporality(kind); got != metricdata.DeltaTemporality {
			t.Errorf("仪器类型 %v 的时序应为 delta，实际为 %v", kind, got)
		}
	}
}

// TestShutdownIdempotent 校验关闭后的导出器幂等：重复关闭不报错，导出直接跳过。
func TestShutdownIdempotent(t *testing.T) {
	exp := &ClickHouseMetricExporter{}
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("首次关闭不应报错: %v", err)
	}
	if err := exp.Shutdown(context.Background()); err != nil {
		t.Fatalf("重复关闭不应报错: %v", err)
	}
	if err := exp.Export(context.Background(), &metricdata.ResourceMetrics{}); err != nil {
		t.Errorf("关闭后导出应静默跳过，实际返回 %v", err)
	}
}

// TestMetricPointSchemaParses 守卫明细行模型可被 gorm 解析：直方图的桶计数与桶上界是
// ClickHouse Array 列，切片字段必须显式声明列类型，否则 gorm 会把它们当关联关系解析并报
// unsupported data type，使整表指标写入中断（导出器只在告警日志里体现，页面表现为无数据）。
func TestMetricPointSchemaParses(t *testing.T) {
	if _, err := schema.Parse(&metrics.MetricPoint{}, &sync.Map{}, schema.NamingStrategy{}); err != nil {
		t.Fatalf("解析指标明细行模型失败：%v", err)
	}
}

// TestExportHistogramBucketsRoundTrip 校验带直方图桶的明细行可经 gorm 批量写入 raw 库并完整读回；
// 依赖 ClickHouse 测试库，默认跳过（设置 ZKI_TEST_INTEGRATION=1 时执行）。
func TestExportHistogramBucketsRoundTrip(t *testing.T) {
	db := testdb.Raw(t)

	now := time.Now().UTC().Truncate(time.Millisecond)
	row := metrics.MetricPoint{
		Tenant:         "tenant-a",
		ServiceName:    "web",
		Scope:          "zhongkui/test",
		MetricName:     "zk.test.histogram",
		MetricType:     base.MetricPointTypeHistogram,
		Unit:           "ms",
		Attributes:     "{}",
		Timestamp:      now,
		ValueCount:     3,
		ValueSum:       1.5,
		BucketCounts:   []uint64{1, 2, 0},
		ExplicitBounds: []float64{0.1, 0.5},
		CreatedAt:      now,
	}
	if err := db.Table(base.TableOtelMetricPoints).CreateInBatches([]metrics.MetricPoint{row}, exportBatchSize).Error; err != nil {
		t.Fatalf("写入指标明细行失败：%v", err)
	}

	var got metrics.MetricPoint
	if err := db.Table(base.TableOtelMetricPoints).Where("metric_name = ?", row.MetricName).Take(&got).Error; err != nil {
		t.Fatalf("读回指标明细行失败：%v", err)
	}
	if !slices.Equal(got.BucketCounts, row.BucketCounts) {
		t.Fatalf("桶计数未完整往返：期望 %v，实际 %v", row.BucketCounts, got.BucketCounts)
	}
	if !slices.Equal(got.ExplicitBounds, row.ExplicitBounds) {
		t.Fatalf("桶上界未完整往返：期望 %v，实际 %v", row.ExplicitBounds, got.ExplicitBounds)
	}
}
