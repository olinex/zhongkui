// 本文件定义 OTLP 指标接收端存储的共享词汇：raw 库指标明细表名与 metric_type 取值。
// 写入方（zki run otel 接收端与 internal/domain/metrics 入库写入器）与读取方（admin 指标查询接口）
// 共同引用这里的常量，避免同一字面量在多处重复声明后出现漂移。
package base

const (
	// TableOtelMetricPoints 是 OTLP 指标接收端的指标明细表名，建表语句见 internal/migrations/raw/001_init.sql。
	TableOtelMetricPoints = "otel_metric_points"
	// MetricPointTypeCounter 是求和类指标的 metric_type 取值（delta 时序存储，区间求和）。
	MetricPointTypeCounter = "counter"
	// MetricPointTypeGauge 是瞬时值类指标的 metric_type 取值（窗口内取末值）。
	MetricPointTypeGauge = "gauge"
	// MetricPointTypeHistogram 是直方图指标的 metric_type 取值（返回样本计数与总和）。
	MetricPointTypeHistogram = "histogram"
)
