// 本文件声明轮次流的订阅健康指标：实时通道丢弃的事件条数与断线续播的命中情况。
// 未装配 MeterProvider 时指标为 no-op，不影响主流程。

package turns

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

var (
	// streamMetricsOnce 保证指标只注册一次。
	streamMetricsOnce sync.Once
	// streamDropped 统计实时订阅通道满而被丢弃的事件条数。
	streamDropped metric.Int64Counter
	// streamReplayHits 统计断线续播成功从环形缓冲重放事件的次数。
	streamReplayHits metric.Int64Counter
	// streamReplayMisses 统计续播游标失效、必须重新 /render 的次数。
	streamReplayMisses metric.Int64Counter
)

// initStreamMetrics 惰性注册订阅健康指标。
func initStreamMetrics() {
	streamMetricsOnce.Do(func() {
		meter := otel.Meter("zhongkuisec.com/zhongkui/ai/turns")
		streamDropped, _ = meter.Int64Counter("agent.stream.dropped_total",
			metric.WithDescription("实时订阅通道满而被丢弃的事件条数"))
		streamReplayHits, _ = meter.Int64Counter("agent.stream.replay_hits_total",
			metric.WithDescription("断线续播成功从环形缓冲重放事件的次数"))
		streamReplayMisses, _ = meter.Int64Counter("agent.stream.replay_misses_total",
			metric.WithDescription("续播游标失效、必须重新渲染快照的次数"))
	})
}

// recordStreamDropped 记录一次实时事件丢弃。
func recordStreamDropped(count int) {
	initStreamMetrics()
	if streamDropped != nil && count > 0 {
		streamDropped.Add(context.Background(), int64(count))
	}
}

// recordReplayHit 记录一次续播命中：缓冲重放了客户端游标之后的事件。
func recordReplayHit() {
	initStreamMetrics()
	if streamReplayHits != nil {
		streamReplayHits.Add(context.Background(), 1)
	}
}

// recordReplayMiss 记录一次续播失效：游标已超出缓冲或来自上一轮运行。
func recordReplayMiss() {
	initStreamMetrics()
	if streamReplayMisses != nil {
		streamReplayMisses.Add(context.Background(), 1)
	}
}
