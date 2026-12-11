package decrypt

import (
	"fmt"
	"sync/atomic"
)

// managerCounters 保存 Manager 的累计统计；每个计数器独立使用原子量，
// 便于未来由状态输出协程读取，尽管当前 Process 通常只由一个抓包协程调用。
type managerCounters struct {
	// flowsSeen 是 Manager 创建的双向流总数。
	flowsSeen atomic.Int64
	// flowsAwaitingKey 是进入 awaiting-key 状态的次数。
	flowsAwaitingKey atomic.Int64
	// flowsDecrypting 是成功进入 decrypting 状态的次数。
	flowsDecrypting atomic.Int64
	// flowsPassthrough 是进入 passthrough 状态的次数。
	flowsPassthrough atomic.Int64
	// flowsBroken 是进入 broken 状态的次数。
	flowsBroken atomic.Int64
	// flowsDropped 是因无法解密而在采集侧直接丢弃原始密文的流数量。
	flowsDropped atomic.Int64
	// droppedBytes 是因无法解密而丢弃的缓存密文载荷与待重放记录字节数。
	droppedBytes atomic.Int64
	// flowsEvicted 是因空闲、容量上限或 LRU 被淘汰的流数量。
	flowsEvicted atomic.Int64
	// recordsDecrypted 是成功送入解码器并完成解密的 TLS 记录数。
	recordsDecrypted atomic.Int64
	// recordsFailed 是分帧或解密失败的 TLS 记录数。
	recordsFailed atomic.Int64
	// plaintextBytes 是解密得到并交由重写器输出的应用数据字节数。
	plaintextBytes atomic.Int64
	// authFailures 是记录认证、完整性校验或填充校验失败的次数。
	authFailures atomic.Int64
}

// StatsSnapshot 是 Manager 统计在某一时刻的一致字段快照。
//
// FlowsAwaitingKey、FlowsDecrypting、FlowsPassthrough、FlowsBroken、FlowsDropped 均为累计
// 进入对应状态的次数，而不是当前存活流数；同一条流在生命周期内最多进入一个
// 终态或解密态，因此这些计数可用于观察状态迁移总量。
type StatsSnapshot struct {
	// FlowsSeen 是已跟踪的双向流总数。
	FlowsSeen int64
	// FlowsAwaitingKey 是进入等待密钥状态的累计次数。
	FlowsAwaitingKey int64
	// FlowsDecrypting 是进入解密状态的累计次数。
	FlowsDecrypting int64
	// FlowsPassthrough 是进入明文透传状态的累计次数。
	FlowsPassthrough int64
	// FlowsBroken 是因解密或协议错误进入失败丢弃状态的累计次数。
	FlowsBroken int64
	// FlowsDropped 是因无法解密而在采集侧直接丢弃原始密文的流累计次数。
	FlowsDropped int64
	// DroppedBytes 是因无法解密而丢弃的缓存密文载荷与待重放记录累计字节数。
	DroppedBytes int64
	// FlowsEvicted 是被资源清理策略淘汰的流总数。
	FlowsEvicted int64
	// RecordsDecrypted 是成功解密的 TLS 记录总数。
	RecordsDecrypted int64
	// RecordsFailed 是分帧或解密失败的记录总数。
	RecordsFailed int64
	// PlaintextBytes 是输出的应用层明文字节总数。
	PlaintextBytes int64
	// AuthFailures 是认证、完整性或填充校验失败总数。
	AuthFailures int64
}

// String 返回适合追加到采集统计行的单行摘要。
func (s StatsSnapshot) String() string {
	return fmt.Sprintf(
		"flows=%d awaiting=%d decrypting=%d pass=%d broken=%d dropped=%d evicted=%d records=%d plaintext=%dB failed=%d auth=%d droppedBytes=%dB",
		s.FlowsSeen,
		s.FlowsAwaitingKey,
		s.FlowsDecrypting,
		s.FlowsPassthrough,
		s.FlowsBroken,
		s.FlowsDropped,
		s.FlowsEvicted,
		s.RecordsDecrypted,
		s.PlaintextBytes,
		s.RecordsFailed,
		s.AuthFailures,
		s.DroppedBytes,
	)
}

// snapshotCounters 读取全部原子计数并组装值类型快照。
func (c *managerCounters) snapshot() StatsSnapshot {
	return StatsSnapshot{
		FlowsSeen:        c.flowsSeen.Load(),
		FlowsAwaitingKey: c.flowsAwaitingKey.Load(),
		FlowsDecrypting:  c.flowsDecrypting.Load(),
		FlowsPassthrough: c.flowsPassthrough.Load(),
		FlowsBroken:      c.flowsBroken.Load(),
		FlowsDropped:     c.flowsDropped.Load(),
		DroppedBytes:     c.droppedBytes.Load(),
		FlowsEvicted:     c.flowsEvicted.Load(),
		RecordsDecrypted: c.recordsDecrypted.Load(),
		RecordsFailed:    c.recordsFailed.Load(),
		PlaintextBytes:   c.plaintextBytes.Load(),
		AuthFailures:     c.authFailures.Load(),
	}
}
