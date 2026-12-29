package capture

import (
	"context"
	"time"

	"zhongkuisec.com/zhongkui/internal/adapter/capture/decrypt"
	"zhongkuisec.com/zhongkui/internal/adapter/capture/totel"
)

// tlsStatsReporter 按固定间隔把解密器的累计计数换算成增量并导出为指标。
// 解密统计原先只在会话结束时输出一行文本，无法判断 keylog 是否覆盖目标服务；
// 采样导出后可按 state 维度观察 awaiting_key / decrypting / dropped 的比例。
type tlsStatsReporter struct {
	// manager 解密器。
	manager *decrypt.Manager
	// interval 采样间隔。
	interval time.Duration
	// previous 上一次采样得到的累计值，用于计算增量。
	previous decrypt.StatsSnapshot
}

// newTLSStatsReporter 创建解密统计导出器；interval <= 0 时按 10s 采样。
func newTLSStatsReporter(manager *decrypt.Manager, interval time.Duration) *tlsStatsReporter {
	if interval <= 0 {
		interval = 10 * time.Second
	}
	return &tlsStatsReporter{manager: manager, interval: interval}
}

// start 启动采样协程：按间隔导出增量，上下文结束时补一次收尾采样后退出。
func (r *tlsStatsReporter) start(ctx context.Context) {
	if r == nil || r.manager == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(r.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				r.sample(ctx)
				return
			case <-ticker.C:
				r.sample(ctx)
			}
		}
	}()
}

// sample 采样一次并按增量导出指标。
func (r *tlsStatsReporter) sample(ctx context.Context) {
	current := r.manager.Stats()
	totel.RecordTLSStats(ctx, tlsStatsDeltaOf(current, r.previous))
	r.previous = current
}

// tlsStatsDeltaOf 计算两次解密统计快照之间的增量。
func tlsStatsDeltaOf(current, previous decrypt.StatsSnapshot) totel.TLSStatsDelta {
	return totel.TLSStatsDelta{
		AwaitingKey:      tlsCounterDelta(current.FlowsAwaitingKey, previous.FlowsAwaitingKey),
		Decrypting:       tlsCounterDelta(current.FlowsDecrypting, previous.FlowsDecrypting),
		Passthrough:      tlsCounterDelta(current.FlowsPassthrough, previous.FlowsPassthrough),
		Broken:           tlsCounterDelta(current.FlowsBroken, previous.FlowsBroken),
		Dropped:          tlsCounterDelta(current.FlowsDropped, previous.FlowsDropped),
		Evicted:          tlsCounterDelta(current.FlowsEvicted, previous.FlowsEvicted),
		RecordsDecrypted: tlsCounterDelta(current.RecordsDecrypted, previous.RecordsDecrypted),
		RecordsFailed:    tlsCounterDelta(current.RecordsFailed, previous.RecordsFailed),
		PlaintextBytes:   tlsCounterDelta(current.PlaintextBytes, previous.PlaintextBytes),
		DroppedBytes:     tlsCounterDelta(current.DroppedBytes, previous.DroppedBytes),
		AuthFailures:     tlsCounterDelta(current.AuthFailures, previous.AuthFailures),
	}
}

// tlsCounterDelta 计算累计计数的增量；计数回绕或解密器重建（本次小于上次）时按本次值处理。
func tlsCounterDelta(current, previous int64) int64 {
	if current < previous {
		return current
	}
	return current - previous
}
