// Package otlp 实现标准 OTLP/gRPC 指标接收服务：接收 ExportMetricsServiceRequest，
// 把 Gauge / Sum / Histogram 映射为 otel_metric_points 明细行并批量写入 raw 库。
package otlp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"math"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	otelmetric "go.opentelemetry.io/otel/metric"
	collectormetricsv1 "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	commonv1 "go.opentelemetry.io/proto/otlp/common/v1"
	metricspb "go.opentelemetry.io/proto/otlp/metrics/v1"
	resourcev1 "go.opentelemetry.io/proto/otlp/resource/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	metricsmodel "zhongkuisec.com/zhongkui/internal/models/metrics"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	pkgrpc "zhongkuisec.com/zhongkui/internal/pkg/grpc"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

const (
	// receiverMetricPrefix 是接收端自身指标前缀，入库前跳过以避免自导出递归。
	receiverMetricPrefix = "zk.observability.receiver."
	// receiverMeterScope 是接收端自身指标的 instrumentation scope 名称。
	receiverMeterScope = base.GlobalPrefix + "-metrics-receiver"
	// receiverRequestsMetric 是接收端处理的 Export 请求数计数器名。
	receiverRequestsMetric = receiverMetricPrefix + "requests"
	// receiverRowsMetric 是成功写入 raw 库的行数计数器名。
	receiverRowsMetric = receiverMetricPrefix + "rows"
	// receiverDroppedMetric 是被跳过的数据点数计数器名。
	receiverDroppedMetric = receiverMetricPrefix + "dropped"
	// receiverErrorsMetric 是写入失败次数计数器名。
	receiverErrorsMetric = receiverMetricPrefix + "errors"
	// serviceNameAttributeKey 是资源属性中的服务名键。
	serviceNameAttributeKey = "service.name"
	// tenantAttributeKey 是数据点属性中的租户键，缺省归为平台级空租户。
	tenantAttributeKey = "zk.tenant"
)

// MetricWriter 是接收端的指标明细写入依赖，由领域层指标入库写入器实现。
type MetricWriter interface {
	// Write 把指标明细行写入 raw 库。
	Write(ctx context.Context, rows []metricsmodel.MetricPoint) error
}

// receiverInstruments 是接收端自身指标的四件仪器；任一仪器创建失败只令对应字段为 nil，
// 不影响接收与入库本身。
type receiverInstruments struct {
	// requests 接收的 Export 请求数。
	requests otelmetric.Int64Counter
	// rows 成功写入 raw 库的行数。
	rows otelmetric.Int64Counter
	// dropped 被跳过的数据点数。
	dropped otelmetric.Int64Counter
	// errors 写入失败的次数。
	errors otelmetric.Int64Counter
}

// histogramState 是累计直方图序列上次的计数状态，用于差分为 delta。
type histogramState struct {
	// count 上次的样本计数。
	count uint64
	// sum 上次的样本总和。
	sum float64
	// bucketCounts 上次各桶计数。
	bucketCounts []uint64
}

// Service 是标准 OTLP/gRPC MetricsService 的实现。
type Service struct {
	collectormetricsv1.UnimplementedMetricsServiceServer
	// grpc gRPC 服务器实例，由 Run 启动与优雅停止。
	grpc *pkgrpc.Server
	// writer 指标明细写入器。
	writer MetricWriter
	// logger 记录写入失败等告警日志。
	logger *logging.Logger
	// now 当前时间函数，测试可替换。
	now func() time.Time
	// mu 保护累计序列状态（sums / histograms）。
	mu sync.Mutex
	// sums 累计 Sum 序列上次值，键为序列标识。
	sums map[string]float64
	// histograms 累计 Histogram 序列上次状态，键为序列标识。
	histograms map[string]histogramState
	// selfOnce 保证自指标仪器只在首次导出时创建一次：接收端构造早于
	// otel.Setup 设置全局 MeterProvider，提前创建会绑定到 noop MeterProvider。
	selfOnce sync.Once
	// self 由 selfOnce 惰性创建的接收端自指标仪器。
	self receiverInstruments
}

// newService 创建接收端服务实例（不注册 gRPC 服务），供 NewService 与单测使用。
func newService(writer MetricWriter, logger *logging.Logger) *Service {
	return &Service{
		writer:     writer,
		logger:     logger,
		now:        time.Now,
		sums:       make(map[string]float64),
		histograms: make(map[string]histogramState),
	}
}

// Export 实现 OTLP MetricsService/Export：把请求转换为明细行并写入 raw 库。
func (s *Service) Export(
	ctx context.Context,
	req *collectormetricsv1.ExportMetricsServiceRequest,
) (*collectormetricsv1.ExportMetricsServiceResponse, error) {
	self := s.selfInstruments()
	if self.requests != nil {
		self.requests.Add(ctx, 1)
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is nil")
	}
	now := s.nowTime()
	rows, dropped, err := s.rowsOf(req, now)
	if self.dropped != nil && dropped > 0 {
		self.dropped.Add(ctx, int64(dropped))
	}
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if len(rows) == 0 {
		return &collectormetricsv1.ExportMetricsServiceResponse{}, nil
	}
	if s.writer == nil {
		if self.errors != nil {
			self.errors.Add(ctx, 1)
		}
		return nil, status.Error(codes.Internal, "metric writer is not configured")
	}
	if err := s.writer.Write(ctx, rows); err != nil {
		if self.errors != nil {
			self.errors.Add(ctx, 1)
		}
		if s.logger != nil {
			s.logger.Ctx(ctx).Warnf("otel receiver: write %d metric points failed, err=%v", len(rows), err)
		}
		return nil, status.Error(codes.Unavailable, "failed to write metric points")
	}
	if self.rows != nil {
		self.rows.Add(ctx, int64(len(rows)))
	}
	return &collectormetricsv1.ExportMetricsServiceResponse{}, nil
}

// nowTime 返回当前时间，未注入时钟时使用 time.Now。
func (s *Service) nowTime() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// selfInstruments 惰性创建接收端自身指标仪器并返回。
func (s *Service) selfInstruments() receiverInstruments {
	s.selfOnce.Do(func() {
		meter := otel.Meter(receiverMeterScope)
		if counter, err := meter.Int64Counter(
			receiverRequestsMetric,
			otelmetric.WithDescription("Total number of OTLP metric export requests received"),
			otelmetric.WithUnit("{request}"),
		); err == nil {
			s.self.requests = counter
		}
		if counter, err := meter.Int64Counter(
			receiverRowsMetric,
			otelmetric.WithDescription("Total number of metric points written to storage"),
			otelmetric.WithUnit("{row}"),
		); err == nil {
			s.self.rows = counter
		}
		if counter, err := meter.Int64Counter(
			receiverDroppedMetric,
			otelmetric.WithDescription("Total number of metric points skipped"),
			otelmetric.WithUnit("{row}"),
		); err == nil {
			s.self.dropped = counter
		}
		if counter, err := meter.Int64Counter(
			receiverErrorsMetric,
			otelmetric.WithDescription("Total number of metric write failures"),
			otelmetric.WithUnit("{error}"),
		); err == nil {
			s.self.errors = counter
		}
	})
	return s.self
}

// rowsOf 把 OTLP 指标请求转换为明细行，并返回因自指标前缀或暂不支持的指标类型
// 被跳过的数据点数；now 同时用作 created_at 与零值时间戳的兜底。
func (s *Service) rowsOf(
	req *collectormetricsv1.ExportMetricsServiceRequest,
	now time.Time,
) ([]metricsmodel.MetricPoint, int, error) {
	var rows []metricsmodel.MetricPoint
	dropped := 0
	for _, rm := range req.GetResourceMetrics() {
		if rm == nil {
			continue
		}
		serviceName := resourceServiceName(rm.GetResource())
		resourceKey := resourceAttributesJSON(rm.GetResource())
		for _, sm := range rm.GetScopeMetrics() {
			if sm == nil {
				continue
			}
			scope := ""
			if sm.GetScope() != nil {
				scope = sm.GetScope().GetName()
			}
			for _, m := range sm.GetMetrics() {
				if m == nil || m.GetName() == "" {
					return nil, dropped, errors.New("metric name is required")
				}
				if m.GetData() == nil {
					return nil, dropped, errors.Newf("metric %s has no data", m.GetName())
				}
				// 接收端自身指标不再落库，否则每次接收都会生成新的自指标行，形成递归放大。
				if strings.HasPrefix(m.GetName(), receiverMetricPrefix) {
					dropped += metricPointCount(m)
					continue
				}
				switch data := m.GetData().(type) {
				case *metricspb.Metric_Gauge:
					if data.Gauge == nil {
						return nil, dropped, errors.Newf("metric %s gauge is nil", m.GetName())
					}
					for _, dp := range data.Gauge.GetDataPoints() {
						value, err := numberValue(dp)
						if err != nil {
							return nil, dropped, errors.Wrapf(err, "metric %s", m.GetName())
						}
						row := newMetricPoint(now, serviceName, scope, m, base.MetricPointTypeGauge, dp.GetAttributes(), dp.GetTimeUnixNano())
						row.Value = value
						rows = append(rows, row)
					}
				case *metricspb.Metric_Sum:
					if data.Sum == nil {
						return nil, dropped, errors.Newf("metric %s sum is nil", m.GetName())
					}
					cumulative := data.Sum.GetAggregationTemporality() == metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
					for _, dp := range data.Sum.GetDataPoints() {
						value, err := numberValue(dp)
						if err != nil {
							return nil, dropped, errors.Wrapf(err, "metric %s", m.GetName())
						}
						attrsJSON := attributesJSON(dp.GetAttributes())
						if cumulative {
							value = s.cumulativeDelta(seriesKey(resourceKey, scope, m.GetName(), attrsJSON), value)
						}
						row := newMetricPoint(now, serviceName, scope, m, base.MetricPointTypeCounter, dp.GetAttributes(), dp.GetTimeUnixNano())
						row.Value = value
						rows = append(rows, row)
					}
				case *metricspb.Metric_Histogram:
					if data.Histogram == nil {
						return nil, dropped, errors.Newf("metric %s histogram is nil", m.GetName())
					}
					cumulative := data.Histogram.GetAggregationTemporality() == metricspb.AggregationTemporality_AGGREGATION_TEMPORALITY_CUMULATIVE
					for _, dp := range data.Histogram.GetDataPoints() {
						if err := validateHistogramDataPoint(dp); err != nil {
							return nil, dropped, errors.Wrapf(err, "metric %s", m.GetName())
						}
						count := dp.GetCount()
						sum := dp.GetSum()
						bucketCounts := dp.GetBucketCounts()
						if cumulative {
							count, sum, bucketCounts = s.cumulativeHistogramDelta(
								seriesKey(resourceKey, scope, m.GetName(), attributesJSON(dp.GetAttributes())),
								count, sum, bucketCounts,
							)
						}
						row := newMetricPoint(now, serviceName, scope, m, base.MetricPointTypeHistogram, dp.GetAttributes(), dp.GetTimeUnixNano())
						row.Value = sum
						row.ValueCount = count
						row.ValueSum = sum
						row.BucketCounts = append([]uint64{}, bucketCounts...)
						row.ExplicitBounds = append([]float64{}, dp.GetExplicitBounds()...)
						rows = append(rows, row)
					}
				case *metricspb.Metric_ExponentialHistogram, *metricspb.Metric_Summary:
					// 暂不支持指数直方图与摘要：跳过并计数，不影响同批其他指标。
					dropped += metricPointCount(m)
				default:
					return nil, dropped, errors.Newf("metric %s has unsupported data type", m.GetName())
				}
			}
		}
	}
	return rows, dropped, nil
}

// cumulativeDelta 按序列标识把累计值差分为 delta：首次出现返回当前值，
// 当前值小于上次值按计数器重置处理返回当前值，否则返回差值。
func (s *Service) cumulativeDelta(key string, current float64) float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sums == nil {
		s.sums = make(map[string]float64)
	}
	last, ok := s.sums[key]
	delta := current
	if ok && current >= last {
		delta = current - last
	}
	s.sums[key] = current
	return delta
}

// cumulativeHistogramDelta 按序列标识把累计直方图差分为 delta：首次出现、计数回退
// 或桶计数回退均视为重置，返回当前值；否则返回 count / sum / bucket_counts 的差值。
func (s *Service) cumulativeHistogramDelta(
	key string,
	count uint64,
	sum float64,
	bucketCounts []uint64,
) (uint64, float64, []uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.histograms == nil {
		s.histograms = make(map[string]histogramState)
	}
	last, ok := s.histograms[key]
	deltaCount := count
	deltaSum := sum
	deltaBuckets := append([]uint64{}, bucketCounts...)
	if ok && count >= last.count && len(last.bucketCounts) == len(bucketCounts) {
		reset := false
		for i := range bucketCounts {
			if bucketCounts[i] < last.bucketCounts[i] {
				reset = true
				break
			}
		}
		if !reset {
			deltaCount = count - last.count
			deltaSum = sum - last.sum
			for i := range bucketCounts {
				deltaBuckets[i] = bucketCounts[i] - last.bucketCounts[i]
			}
		}
	}
	s.histograms[key] = histogramState{
		count:        count,
		sum:          sum,
		bucketCounts: append([]uint64{}, bucketCounts...),
	}
	return deltaCount, deltaSum, deltaBuckets
}

// metricPointCount 返回指标包含的数据点数量，用于跳过时累加丢弃计数。
func metricPointCount(m *metricspb.Metric) int {
	if m == nil {
		return 0
	}
	switch data := m.GetData().(type) {
	case *metricspb.Metric_Gauge:
		if data.Gauge == nil {
			return 0
		}
		return len(data.Gauge.GetDataPoints())
	case *metricspb.Metric_Sum:
		if data.Sum == nil {
			return 0
		}
		return len(data.Sum.GetDataPoints())
	case *metricspb.Metric_Histogram:
		if data.Histogram == nil {
			return 0
		}
		return len(data.Histogram.GetDataPoints())
	case *metricspb.Metric_ExponentialHistogram:
		if data.ExponentialHistogram == nil {
			return 0
		}
		return len(data.ExponentialHistogram.GetDataPoints())
	case *metricspb.Metric_Summary:
		if data.Summary == nil {
			return 0
		}
		return len(data.Summary.GetDataPoints())
	default:
		return 0
	}
}

// numberValue 提取数值数据点的值，缺少值字段时返回错误。
func numberValue(dp *metricspb.NumberDataPoint) (float64, error) {
	if dp == nil {
		return 0, errors.New("number data point is nil")
	}
	switch value := dp.GetValue().(type) {
	case *metricspb.NumberDataPoint_AsDouble:
		return value.AsDouble, nil
	case *metricspb.NumberDataPoint_AsInt:
		return float64(value.AsInt), nil
	default:
		return 0, errors.New("number data point has no value")
	}
}

// validateHistogramDataPoint 校验直方图数据点的桶计数与桶上界长度匹配。
func validateHistogramDataPoint(dp *metricspb.HistogramDataPoint) error {
	if dp == nil {
		return errors.New("histogram data point is nil")
	}
	counts := dp.GetBucketCounts()
	bounds := dp.GetExplicitBounds()
	if len(counts) == 0 && len(bounds) == 0 {
		return nil
	}
	if len(counts) != len(bounds)+1 {
		return errors.Newf(
			"histogram bucket_counts length %d does not match explicit_bounds length %d",
			len(counts), len(bounds),
		)
	}
	return nil
}

// newMetricPoint 构造一行指标明细的公共字段，数值列由调用方按指标类型补齐。
func newMetricPoint(
	now time.Time,
	serviceName, scope string,
	m *metricspb.Metric,
	metricType string,
	attrs []*commonv1.KeyValue,
	timeUnixNano uint64,
) metricsmodel.MetricPoint {
	values := protoAttributesToMap(attrs)
	return metricsmodel.MetricPoint{
		Tenant:         stringAttribute(values, tenantAttributeKey),
		ServiceName:    serviceName,
		Scope:          scope,
		MetricName:     m.GetName(),
		MetricType:     metricType,
		Unit:           m.GetUnit(),
		Attributes:     marshalAttributes(values),
		Timestamp:      timestampFromNano(timeUnixNano, now),
		BucketCounts:   []uint64{},
		ExplicitBounds: []float64{},
		CreatedAt:      now.UTC(),
	}
}

// seriesKey 构造累计序列标识：资源属性集合 + scope + 指标名 + 数据点属性。
func seriesKey(resourceKey, scope, metricName, attrsJSON string) string {
	return resourceKey + "|" + scope + "|" + metricName + "|" + attrsJSON
}

// resourceServiceName 从资源属性中取 service.name，缺失时返回空串。
func resourceServiceName(res *resourcev1.Resource) string {
	if res == nil {
		return ""
	}
	return stringAttribute(protoAttributesToMap(res.GetAttributes()), serviceNameAttributeKey)
}

// resourceAttributesJSON 把资源属性序列化为 JSON 字符串，用于构造累计序列标识。
func resourceAttributesJSON(res *resourcev1.Resource) string {
	if res == nil {
		return "{}"
	}
	return marshalAttributes(protoAttributesToMap(res.GetAttributes()))
}

// stringAttribute 从属性映射中取字符串值，缺失或类型不符时返回空串。
func stringAttribute(values map[string]any, key string) string {
	value, ok := values[key]
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return text
}

// protoAttributesToMap 把 OTLP 属性集合转换为 Go 值映射。
func protoAttributesToMap(attrs []*commonv1.KeyValue) map[string]any {
	values := make(map[string]any, len(attrs))
	for _, kv := range attrs {
		if kv == nil {
			continue
		}
		values[kv.GetKey()] = anyValueToGo(kv.GetValue())
	}
	return values
}

// anyValueToGo 把 OTLP AnyValue 转换为可 JSON 序列化的 Go 值。
func anyValueToGo(v *commonv1.AnyValue) any {
	if v == nil {
		return nil
	}
	switch value := v.GetValue().(type) {
	case *commonv1.AnyValue_StringValue:
		return value.StringValue
	case *commonv1.AnyValue_BoolValue:
		return value.BoolValue
	case *commonv1.AnyValue_IntValue:
		return value.IntValue
	case *commonv1.AnyValue_DoubleValue:
		return value.DoubleValue
	case *commonv1.AnyValue_BytesValue:
		return base64.StdEncoding.EncodeToString(value.BytesValue)
	case *commonv1.AnyValue_ArrayValue:
		if value.ArrayValue == nil {
			return []any{}
		}
		items := make([]any, 0, len(value.ArrayValue.GetValues()))
		for _, item := range value.ArrayValue.GetValues() {
			items = append(items, anyValueToGo(item))
		}
		return items
	case *commonv1.AnyValue_KvlistValue:
		if value.KvlistValue == nil {
			return map[string]any{}
		}
		return protoAttributesToMap(value.KvlistValue.GetValues())
	default:
		return nil
	}
}

// attributesJSON 把数据点属性序列化为 JSON 对象字符串，保留全部属性（含租户）。
func attributesJSON(attrs []*commonv1.KeyValue) string {
	return marshalAttributes(protoAttributesToMap(attrs))
}

// marshalAttributes 把属性映射序列化为 JSON 字符串，失败时返回空对象。
func marshalAttributes(values map[string]any) string {
	encoded, err := json.Marshal(values)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// timestampFromNano 把 Unix 纳秒时间戳转换为 UTC 时间，零值回退为 now。
func timestampFromNano(ns uint64, now time.Time) time.Time {
	if ns == 0 || ns > math.MaxInt64 {
		return now.UTC()
	}
	return time.Unix(0, int64(ns)).UTC()
}
