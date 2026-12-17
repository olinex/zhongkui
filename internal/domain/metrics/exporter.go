// Package metrics（本文件）提供内置 ClickHouse 指标导出器：把 OpenTelemetry SDK
// 聚合出的指标数据点批量写入 raw 库的指标明细表，使 OTEL 在不接外部后端时也能自持指标。
package metrics

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	otelmetric "go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

const (
	// exportBatchSize 是单次批量写入的行数上限。
	exportBatchSize = 500
	// tenantAttributeKey 是数据点上的租户属性键，缺省归为平台级空租户。
	tenantAttributeKey = attribute.Key("zk.tenant")
	// exporterMetricPrefix 是导出器自身指标的前缀，写入前跳过以避免自导出递归。
	exporterMetricPrefix = "zk.observability.exporter."
	// exporterMeterScope 是导出器自身指标的 instrumentation scope 名称。
	exporterMeterScope = base.GlobalPrefix + "-metrics-exporter"
	// exporterRowsMetric 是成功写入行数的增量计数器名。
	exporterRowsMetric = exporterMetricPrefix + "rows"
	// exporterDroppedMetric 是被跳过的自指标数据点数计数器名。
	exporterDroppedMetric = exporterMetricPrefix + "dropped"
	// exporterErrorsMetric 是写入失败次数计数器名。
	exporterErrorsMetric = exporterMetricPrefix + "errors"
)

// otelMetricPoint 是指标明细表 otel_metric_points 的一行。
type otelMetricPoint struct {
	// Tenant 指标所属租户，平台级指标为空串。
	Tenant string `gorm:"column:tenant"`
	// ServiceName 进程角色，如 web / worker / grpc / capture。
	ServiceName string `gorm:"column:service_name"`
	// Scope 产生指标的 instrumentation scope 名称。
	Scope string `gorm:"column:scope"`
	// MetricName 指标名。
	MetricName string `gorm:"column:metric_name"`
	// MetricType 指标类型，取值为 counter / gauge / histogram。
	MetricType string `gorm:"column:metric_type"`
	// Unit 指标单位。
	Unit string `gorm:"column:unit"`
	// Attributes 属性集合的 JSON 对象字符串。
	Attributes string `gorm:"column:attributes"`
	// Timestamp 数据点的记录时间。
	Timestamp time.Time `gorm:"column:timestamp"`
	// Value counter / gauge 的值，histogram 取样本总和。
	Value float64 `gorm:"column:value"`
	// ValueCount histogram 的样本计数，非 histogram 为 0。
	ValueCount uint64 `gorm:"column:value_count"`
	// ValueSum histogram 的样本总和，非 histogram 为 0。
	ValueSum float64 `gorm:"column:value_sum"`
	// BucketCounts histogram 各桶的计数，非 histogram 为空切片。
	// 必须显式声明 ClickHouse 数组列类型：gorm 无法从 Go 切片推断列类型，会退化为
	// 「关联关系」解析并报 unsupported data type，导致整表写入中断。
	BucketCounts []uint64 `gorm:"column:bucket_counts;type:Array(UInt64)"`
	// ExplicitBounds histogram 各桶的上界，非 histogram 为空切片。
	ExplicitBounds []float64 `gorm:"column:explicit_bounds;type:Array(Float64)"`
	// CreatedAt 记录写入时间。
	CreatedAt time.Time `gorm:"column:created_at"`
}

// exporterInstruments 是导出器自身指标的三件仪器；任一仪器创建失败只令对应字段为 nil，
// 不影响导出本身。
type exporterInstruments struct {
	// rows 成功写入 raw 库的行数增量。
	rows otelmetric.Int64Counter
	// dropped 因命中自指标前缀而被跳过的数据点数。
	dropped otelmetric.Int64Counter
	// errors 写入失败的次数。
	errors otelmetric.Int64Counter
}

// ClickHouseMetricExporter 是写入 raw 库的内置指标导出器，可与外部导出器并存。
type ClickHouseMetricExporter struct {
	// db raw 库连接，用于批量写入指标明细行。
	db *database.DB
	// logger 记录写入失败与降级信息的告警日志。
	logger *logging.Logger
	// rows 累计成功写入的行数，供导出器自指标读取。
	rows atomic.Uint64
	// errs 累计写入失败的次数，供导出器自指标读取。
	errs atomic.Uint64
	// closed 标记导出器是否已关闭，保证 Shutdown 幂等。
	closed atomic.Bool
	// selfOnce 保证自指标仪器只在首次导出时创建一次：导出器构造早于
	// otel.Setup 设置全局 MeterProvider，提前创建会绑定到 noop MeterProvider。
	selfOnce sync.Once
	// self 由 selfOnce 惰性创建的自指标仪器，读取前必须先经 selfInstruments。
	self exporterInstruments
}

// NewClickHouseMetricExporter 创建内置指标导出器；db 为 nil 时返回 nil，由调用方跳过装配。
func NewClickHouseMetricExporter(db *database.DB, logger *logging.Logger) *ClickHouseMetricExporter {
	if db == nil {
		return nil
	}
	return &ClickHouseMetricExporter{db: db, logger: logger}
}

// Temporality 对全部仪器类型返回 delta 时序，使区间求和不重复计数。
func (e *ClickHouseMetricExporter) Temporality(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.DeltaTemporality
}

// Aggregation 使用 SDK 默认聚合（计数器求和、直方图分桶）。
func (e *ClickHouseMetricExporter) Aggregation(sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.AggregationDefault{}
}

// Export 把一批指标数据转换为明细行并批量写入 raw 库，同时记录导出器自指标。
// 写入失败只记录告警并累加错误计数，返回 nil，避免 SDK 因导出失败而关闭导出器。
func (e *ClickHouseMetricExporter) Export(ctx context.Context, rm *metricdata.ResourceMetrics) error {
	if e == nil || e.closed.Load() {
		return nil
	}
	self := e.selfInstruments()
	rows, dropped := rowsOf(rm, time.Now())
	if self.dropped != nil && dropped > 0 {
		self.dropped.Add(ctx, int64(dropped))
	}
	if len(rows) == 0 {
		return nil
	}
	if err := e.db.WithContext(ctx).Table(base.TableOtelMetricPoints).CreateInBatches(&rows, exportBatchSize).Error; err != nil {
		e.errs.Add(1)
		if self.errors != nil {
			self.errors.Add(ctx, 1)
		}
		if e.logger != nil {
			e.logger.Ctx(ctx).Warnf("metrics: write %d metric points to %s failed, err=%v",
				len(rows), base.TableOtelMetricPoints, err)
		}
		return nil
	}
	e.rows.Add(uint64(len(rows)))
	if self.rows != nil {
		self.rows.Add(ctx, int64(len(rows)))
	}
	return nil
}

// selfInstruments 惰性创建导出器自身指标仪器并返回；首次调用发生在第一次 Export 时，
// 此时全局 MeterProvider 已由 otel.Setup 装配完成。并发安全由 selfOnce 保证。
func (e *ClickHouseMetricExporter) selfInstruments() exporterInstruments {
	e.selfOnce.Do(func() {
		meter := otel.Meter(exporterMeterScope)
		if counter, err := meter.Int64Counter(exporterRowsMetric); err == nil {
			e.self.rows = counter
		}
		if counter, err := meter.Int64Counter(exporterDroppedMetric); err == nil {
			e.self.dropped = counter
		}
		if counter, err := meter.Int64Counter(exporterErrorsMetric); err == nil {
			e.self.errors = counter
		}
	})
	return e.self
}

// ForceFlush 无缓冲数据，直接返回 nil。
func (e *ClickHouseMetricExporter) ForceFlush(context.Context) error {
	return nil
}

// Shutdown 标记导出器已关闭，重复调用幂等。
func (e *ClickHouseMetricExporter) Shutdown(context.Context) error {
	e.closed.Store(true)
	return nil
}

// Rows 返回累计成功写入的行数。
func (e *ClickHouseMetricExporter) Rows() uint64 {
	return e.rows.Load()
}

// Errors 返回累计写入失败的次数。
func (e *ClickHouseMetricExporter) Errors() uint64 {
	return e.errs.Load()
}

// rowsOf 把 SDK 聚合结果转换为指标明细行，并返回其中因命中自指标前缀被跳过的数据点数；
// now 同时用作 created_at 与零值时间戳的兜底。该函数不触碰数据库，便于单测覆盖字段映射、
// 自指标跳过与租户提取。
func rowsOf(rm *metricdata.ResourceMetrics, now time.Time) ([]otelMetricPoint, int) {
	if rm == nil {
		return nil, 0
	}
	serviceName := resourceServiceName(rm)
	var rows []otelMetricPoint
	dropped := 0
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metrics := range scopeMetrics.Metrics {
			// 导出器自身指标不再落库，否则每次导出都会生成新的自指标行，形成递归放大。
			if strings.HasPrefix(metrics.Name, exporterMetricPrefix) {
				dropped += aggregationPoints(metrics.Data)
				continue
			}
			switch data := metrics.Data.(type) {
			case metricdata.Gauge[int64]:
				for _, dp := range data.DataPoints {
					row := newMetricPoint(now, serviceName, scopeMetrics.Scope.Name, metrics, base.MetricPointTypeGauge, dp.Attributes, dp.Time)
					row.Value = float64(dp.Value)
					rows = append(rows, row)
				}
			case metricdata.Gauge[float64]:
				for _, dp := range data.DataPoints {
					row := newMetricPoint(now, serviceName, scopeMetrics.Scope.Name, metrics, base.MetricPointTypeGauge, dp.Attributes, dp.Time)
					row.Value = dp.Value
					rows = append(rows, row)
				}
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					row := newMetricPoint(now, serviceName, scopeMetrics.Scope.Name, metrics, base.MetricPointTypeCounter, dp.Attributes, dp.Time)
					row.Value = float64(dp.Value)
					rows = append(rows, row)
				}
			case metricdata.Sum[float64]:
				for _, dp := range data.DataPoints {
					row := newMetricPoint(now, serviceName, scopeMetrics.Scope.Name, metrics, base.MetricPointTypeCounter, dp.Attributes, dp.Time)
					row.Value = dp.Value
					rows = append(rows, row)
				}
			case metricdata.Histogram[int64]:
				for _, dp := range data.DataPoints {
					row := newMetricPoint(now, serviceName, scopeMetrics.Scope.Name, metrics, base.MetricPointTypeHistogram, dp.Attributes, dp.Time)
					row.Value = float64(dp.Sum)
					row.ValueCount = dp.Count
					row.ValueSum = float64(dp.Sum)
					row.BucketCounts = dp.BucketCounts
					row.ExplicitBounds = dp.Bounds
					rows = append(rows, row)
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					row := newMetricPoint(now, serviceName, scopeMetrics.Scope.Name, metrics, base.MetricPointTypeHistogram, dp.Attributes, dp.Time)
					row.Value = dp.Sum
					row.ValueCount = dp.Count
					row.ValueSum = dp.Sum
					row.BucketCounts = dp.BucketCounts
					row.ExplicitBounds = dp.Bounds
					rows = append(rows, row)
				}
			}
		}
	}
	return rows, dropped
}

// aggregationPoints 返回一次指标聚合包含的数据点数量；未知聚合类型返回 0。
func aggregationPoints(data metricdata.Aggregation) int {
	switch d := data.(type) {
	case metricdata.Gauge[int64]:
		return len(d.DataPoints)
	case metricdata.Gauge[float64]:
		return len(d.DataPoints)
	case metricdata.Sum[int64]:
		return len(d.DataPoints)
	case metricdata.Sum[float64]:
		return len(d.DataPoints)
	case metricdata.Histogram[int64]:
		return len(d.DataPoints)
	case metricdata.Histogram[float64]:
		return len(d.DataPoints)
	case metricdata.ExponentialHistogram[int64]:
		return len(d.DataPoints)
	case metricdata.ExponentialHistogram[float64]:
		return len(d.DataPoints)
	case metricdata.Summary:
		return len(d.DataPoints)
	default:
		return 0
	}
}

// newMetricPoint 构造一行指标明细的公共字段，数值列由调用方按指标类型补齐。
func newMetricPoint(now time.Time, serviceName, scope string, metrics metricdata.Metrics, metricType string, attrs attribute.Set, ts time.Time) otelMetricPoint {
	if ts.IsZero() {
		ts = now
	}
	return otelMetricPoint{
		Tenant:         tenantOf(attrs),
		ServiceName:    serviceName,
		Scope:          scope,
		MetricName:     metrics.Name,
		MetricType:     metricType,
		Unit:           metrics.Unit,
		Attributes:     attributesJSON(attrs),
		Timestamp:      ts.UTC(),
		BucketCounts:   []uint64{},
		ExplicitBounds: []float64{},
		CreatedAt:      now.UTC(),
	}
}

// resourceServiceName 从资源属性中取 service.name，缺失时返回空串。
func resourceServiceName(rm *metricdata.ResourceMetrics) string {
	if rm.Resource == nil {
		return ""
	}
	if value, ok := rm.Resource.Set().Value(semconv.ServiceNameKey); ok {
		return value.AsString()
	}
	return ""
}

// tenantOf 从数据点属性中取租户，缺失时返回空串（平台级）。
func tenantOf(attrs attribute.Set) string {
	if value, ok := attrs.Value(tenantAttributeKey); ok {
		return value.AsString()
	}
	return ""
}

// attributesJSON 把属性集合序列化为 JSON 对象字符串，保留全部属性（含租户）。
func attributesJSON(attrs attribute.Set) string {
	values := make(map[string]any, attrs.Len())
	for _, kv := range attrs.ToSlice() {
		values[string(kv.Key)] = kv.Value.AsInterface()
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}
