package hotsync

import (
	// 标准库
	"context"
	"time"

	// 第三方
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	// scopeAttribute 指标的作用域属性键，取值即配置域标识（scope）。
	scopeAttribute = "scope"
	// eventAttribute 事件属性键，区分广播与本地收敛两类事件计数。
	eventAttribute = "event"
	// eventBroadcast 事件属性取值：向 scope 的事件键写入一次变更信号。
	eventBroadcast = "broadcast"
	// eventReconcile 事件属性取值：执行一次本地收敛（含精准、全量、兜底与首轮）。
	eventReconcile = "reconcile"
)

// metrics 配置变更总线的运行指标集合。
//
// 全部仪器经全局 MeterProvider 创建、复用既有 OTLP 管道导出，不新增 exporter 与 reader；
// OTEL 未启用时全局 meter 为 noop，记录被丢弃，业务侧无需分支短路。
// 仪器创建失败时对应字段保持 nil，全部记录方法逐字段判空，避免观测缺陷影响写路径与收敛路径。
//
// 指标语义（scope 维度用于区分配置域：同一进程内多个 scope 共用同一仪器，
// 面板按 scope 拆分后可定位到具体配置域的发布量、收敛耗时、落后量与降级情况）：
//   - zk.hotsync.events：事件计数，event=broadcast 为事件键写入成功次数，
//     event=reconcile 为本地收敛次数；广播失败只记日志与通道 Failures 状态，不计入本指标，
//     以免把失败混进事件计数；
//   - zk.hotsync.reconcile.duration：单次收敛耗时（秒），成功与失败都记录；
//   - zk.hotsync.lag：收敛完成时相对最近一次 watch 响应 revision 的落后量，
//     任一起点未知（未消费过事件）时跳过，取值恒为非负；
//   - zk.hotsync.degraded：通道降级状态 0/1，仅在状态发生变化时记录。
type metrics struct {
	// events 事件计数（广播成功与本地收敛）
	events metric.Int64Counter
	// reconcileDuration 单次收敛耗时
	reconcileDuration metric.Float64Histogram
	// lag 收敛完成时的 revision 落后量
	lag metric.Int64Gauge
	// degraded 通道降级状态
	degraded metric.Int64Gauge
}

// newMetrics 创建总线指标仪器；单个仪器创建失败只放弃该仪器，其余照常创建。
func newMetrics() *metrics {
	meter := otel.Meter("zhongkui.hotsync")
	m := &metrics{}
	if counter, err := meter.Int64Counter("zk.hotsync.events"); err == nil {
		m.events = counter
	}
	if histogram, err := meter.Float64Histogram("zk.hotsync.reconcile.duration", metric.WithUnit("s")); err == nil {
		m.reconcileDuration = histogram
	}
	if gauge, err := meter.Int64Gauge("zk.hotsync.lag"); err == nil {
		m.lag = gauge
	}
	if gauge, err := meter.Int64Gauge("zk.hotsync.degraded"); err == nil {
		m.degraded = gauge
	}
	return m
}

// scopeOptions 构造只含 scope 维度的属性集合，供耗时与落后量仪器复用。
func scopeOptions(scope Scope) metric.MeasurementOption {
	return metric.WithAttributes(attribute.String(scopeAttribute, string(scope)))
}

// recordEvent 记录一次事件计数，event 取 eventBroadcast 或 eventReconcile。
func (m *metrics) recordEvent(ctx context.Context, scope Scope, event string) {
	if m == nil || m.events == nil {
		return
	}
	m.events.Add(ctx, 1, metric.WithAttributes(
		attribute.String(scopeAttribute, string(scope)),
		attribute.String(eventAttribute, event),
	))
}

// recordReconcile 记录一次本地收敛：计数 +1 并记录耗时，成功与失败都记录。
func (m *metrics) recordReconcile(ctx context.Context, scope Scope, duration time.Duration) {
	if m == nil {
		return
	}
	m.recordEvent(ctx, scope, eventReconcile)
	if m.reconcileDuration != nil {
		m.reconcileDuration.Record(ctx, duration.Seconds(), scopeOptions(scope))
	}
}

// recordLag 记录收敛完成时的 revision 落后量；负值按 0 处理，调用方负责在起点未知时跳过。
func (m *metrics) recordLag(ctx context.Context, scope Scope, lag int64) {
	if m == nil || m.lag == nil {
		return
	}
	if lag < 0 {
		lag = 0
	}
	m.lag.Record(ctx, lag, scopeOptions(scope))
}

// recordDegraded 记录通道降级状态 0/1，仅在状态发生变化时调用。
func (m *metrics) recordDegraded(ctx context.Context, scope Scope, degraded bool) {
	if m == nil || m.degraded == nil {
		return
	}
	value := int64(0)
	if degraded {
		value = 1
	}
	m.degraded.Record(ctx, value, scopeOptions(scope))
}
