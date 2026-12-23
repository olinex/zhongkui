// 本文件声明摘要压缩折算校准的可观测指标：按采样结果分类的采样次数、当前生效的折算比与已采纳
// 样本数。越界样本因此可被发现（此前只能靠人工怀疑估算偏差）。未装配 MeterProvider 时指标为
// no-op，不影响主流程。
package memory

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var (
	// calibrationMetricsOnce 保证指标只注册一次。
	calibrationMetricsOnce sync.Once
	// byteRatioSamples 统计折算采样次数，result 维度取采样结果原因。
	byteRatioSamples metric.Int64Counter
	// byteRatioValue 是当前生效的「字节 / token」折算比。
	byteRatioValue metric.Float64Gauge
	// byteRatioAdoptedSamples 是已采纳的真实样本数（校准置信度）。
	byteRatioAdoptedSamples metric.Int64Gauge
)

// initCalibrationMetrics 惰性注册折算校准指标。
func initCalibrationMetrics() {
	calibrationMetricsOnce.Do(func() {
		meter := otel.Meter("zhongkuisec.com/zhongkui/ai/memory")
		byteRatioSamples, _ = meter.Int64Counter("memory.summary.byte_ratio_samples_total",
			metric.WithDescription("摘要压缩的字节/token 折算采样次数，按采样结果（adopted/tooShort/noUsage/truncated/belowMin/aboveMax）分类"))
		byteRatioValue, _ = meter.Float64Gauge("memory.summary.byte_ratio",
			metric.WithDescription("当前生效的字节/token 折算比（进程内在线校准结果，进程重启回到默认经验比）"))
		byteRatioAdoptedSamples, _ = meter.Int64Gauge("memory.summary.byte_ratio_adopted_samples",
			metric.WithDescription("已采纳的折算样本数，用于判断校准置信度"))
	})
}

// recordByteRatioSampleMetric 记录一次采样结果：按结果原因累加采样次数，并回写当前折算比与已
// 采纳样本数。ratio 与 adopted 由调用方按采样后的最新状态传入。
func recordByteRatioSampleMetric(ctx context.Context, result string, ratio float64, adopted int) {
	initCalibrationMetrics()
	if byteRatioSamples != nil && result != "" {
		byteRatioSamples.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
	}
	if byteRatioValue != nil {
		byteRatioValue.Record(ctx, ratio)
	}
	if byteRatioAdoptedSamples != nil {
		byteRatioAdoptedSamples.Record(ctx, int64(adopted))
	}
}
