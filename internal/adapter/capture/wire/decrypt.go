package wire

import (
	"github.com/gopacket/gopacket/layers"
)

// decryptMinSnapLen 是解密装饰器写入 pcap 文件头的最小快照长度。
// 合成报文以完整 TLS 记录的明文为载荷，可能超过采集网卡的截断长度；
// 65535 覆盖 IPv4 单包上限，读取方不会据此截断完整的合成帧。
const decryptMinSnapLen uint32 = 65535

// decryptInitialQueueCap 是解密帧环形队列的初始容量（2 的幂），不足时按 2 的幂翻倍。
// 一次 Process 通常只多出少量帧，过大的初始容量会长期占用内存。
const decryptInitialQueueCap = 8

// DecryptProcessor 是解密装饰器所需的帧处理能力，由 decrypt.Manager 实现。
// 定义在 wire 包内可避免反向依赖 decrypt（decrypt 已依赖本包的 RawPacket），
// 同时保持装饰器只依赖自身需要的能力。
type DecryptProcessor interface {
	// Process 处理一个原始帧，返回 0..N 个需要写出的帧。
	Process(pkt *RawPacket) []*RawPacket
	// ReloadKeys 强制检查 keylog 并返回待写出的帧。
	ReloadKeys() []*RawPacket
	// Close 释放解密状态。
	Close()
}

// DecryptWire 在原始抓包设备之上执行 TLS 解密，并逐帧向调用方暴露明文，
// 使上层 dump 流程对解密无感知。
// 所有方法只由 dump 协程串行调用，不加锁。
type DecryptWire struct {
	// inner 是被装饰的原始抓包设备。
	inner Wire
	// processor 负责帧解密与流管理。
	processor DecryptProcessor
	// queue 是保存批量解密后续帧的环形缓冲区，容量为 2 的幂并按需翻倍。
	queue []*RawPacket
	// head 是队首帧在 queue 中的下标。
	head int
	// count 是队列中当前的帧数。
	count int
	// closed 表示已关闭，重复关闭安全。
	closed bool
}

// 编译期断言：确保 DecryptWire 实现 Wire 接口。
var _ Wire = (*DecryptWire)(nil)

// NewDecryptWire 创建解密装饰器。关闭装饰器会同时关闭 processor 与内层设备。
func NewDecryptWire(inner Wire, processor DecryptProcessor) *DecryptWire {
	return &DecryptWire{inner: inner, processor: processor}
}

// Name 返回内层抓包实现的名称。
func (w *DecryptWire) Name() string {
	return w.inner.Name()
}

// LinkType 返回内层抓包实现的链路层类型。
func (w *DecryptWire) LinkType() layers.LinkType {
	return w.inner.LinkType()
}

// SnapLen 返回至少 decryptMinSnapLen 的有效快照长度，以容纳解密合成帧。
func (w *DecryptWire) SnapLen() uint32 {
	if snap := w.inner.SnapLen(); snap > decryptMinSnapLen {
		return snap
	}
	return decryptMinSnapLen
}

// TimestampSource 转发内层后端的时间戳来源：装饰器不改变帧时间戳的产生方式。
func (w *DecryptWire) TimestampSource() TimestampSource {
	return w.inner.TimestampSource()
}

// SetBPFFilter 将过滤表达式委托给内层抓包实现。
func (w *DecryptWire) SetBPFFilter(expr string) error {
	return w.inner.SetBPFFilter(expr)
}

// Stats 转发内层后端的运行期统计文本；内层不支持时返回空串。
func (w *DecryptWire) Stats() string {
	if reporter, ok := w.inner.(StatsReporter); ok {
		return reporter.Stats()
	}
	return ""
}

// ZeroCopyReadPacketData 读取并解密，返回 0..1 个待写出帧；读尽时返回 nil。
//
// 内层返回空批次（等待密钥或策略丢弃）时会继续读取下一帧，不向上层暴露空结果。
// 内层返回错误时原样返回，保持 HasNext 语义。
// 原始帧可能被丢弃（策略丢弃）或已深拷贝进流缓存（等待密钥），此时必须立即 Release，
// 否则 AF_XDP 的该队列可用帧会逐步耗尽。
func (w *DecryptWire) ZeroCopyReadPacketData() *RawPacket {
	for {
		if frame := w.pop(); frame != nil {
			return frame
		}
		pkt := w.inner.ZeroCopyReadPacketData()
		if pkt == nil {
			w.enqueue(w.processor.ReloadKeys())
			if frame := w.pop(); frame != nil {
				return frame
			}
			return nil
		}
		if pkt.Err != nil {
			return pkt
		}
		frames := w.processor.Process(pkt)
		if !containsPacket(frames, pkt) {
			// 原始帧未被任何输出帧引用：解密器要么丢弃它，要么已把数据深拷贝进流缓存。
			pkt.Release()
		}
		w.enqueue(frames)
	}
}

// Close 依次关闭解密器与内层抓包设备，重复调用安全。队列中未交付的帧在此归还。
func (w *DecryptWire) Close() {
	if w.closed {
		return
	}
	w.closed = true
	for w.count > 0 {
		w.pop().Release()
	}
	if w.processor != nil {
		w.processor.Close()
	}
	if w.inner != nil {
		w.inner.Close()
	}
}

// containsPacket 报告批次中是否直接引用了目标帧（按指针比较）。
func containsPacket(frames []*RawPacket, target *RawPacket) bool {
	for _, frame := range frames {
		if frame == target {
			return true
		}
	}
	return false
}

// enqueue 把批量结果写入环形队列。
// 首帧可由下一次 pop 立即返回；其余帧需跨内层读取保留，必须深拷贝，
// 深拷贝后立即归还原帧——原帧引用的内层缓冲不能跨越下一次读取。
func (w *DecryptWire) enqueue(frames []*RawPacket) {
	if len(frames) == 0 {
		return
	}
	w.reserve(len(frames))
	mask := len(w.queue) - 1
	for i, frame := range frames {
		if frame == nil {
			continue
		}
		if i > 0 {
			clone := clonePacket(frame)
			frame.Release()
			frame = clone
		}
		w.queue[(w.head+w.count)&mask] = frame
		w.count++
	}
}

// reserve 确保环形队列还能再容纳 n 帧；容量不足时按 2 的幂扩容并保持帧顺序。
func (w *DecryptWire) reserve(n int) {
	need := w.count + n
	if need <= len(w.queue) {
		return
	}
	capacity := len(w.queue)
	if capacity == 0 {
		capacity = decryptInitialQueueCap
	}
	for capacity < need {
		capacity <<= 1
	}
	queue := make([]*RawPacket, capacity)
	mask := len(w.queue) - 1
	for i := 0; i < w.count; i++ {
		queue[i] = w.queue[(w.head+i)&mask]
	}
	w.queue = queue
	w.head = 0
}

// pop 从队首取出一帧；队列为空时返回 nil。
func (w *DecryptWire) pop() *RawPacket {
	if w.count == 0 {
		return nil
	}
	frame := w.queue[w.head]
	w.queue[w.head] = nil
	w.count--
	if w.count == 0 {
		w.head = 0
	} else {
		w.head = (w.head + 1) & (len(w.queue) - 1)
	}
	return frame
}

// clonePacket 复制帧数据与捕获信息，使其不依赖内层 wire 缓冲；副本不再持有帧租约。
func clonePacket(pkt *RawPacket) *RawPacket {
	return &RawPacket{
		Data:        append([]byte(nil), pkt.Data...),
		CaptureInfo: pkt.CaptureInfo,
		Err:         pkt.Err,
	}
}
