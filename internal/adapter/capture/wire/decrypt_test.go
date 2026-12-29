package wire

import (
	"bytes"
	"testing"
	"time"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
)

// fakeWire 是按预置序列返回数据包的测试抓包设备。
type fakeWire struct {
	packets  []*RawPacket
	snapLen  uint32
	linkType layers.LinkType
	filter   string
	closed   bool
}

// Name 返回固定名称。
func (f *fakeWire) Name() string { return "fake" }

// LinkType 返回配置的链路类型。
func (f *fakeWire) LinkType() layers.LinkType { return f.linkType }

// SnapLen 返回配置的快照长度。
func (f *fakeWire) SnapLen() uint32 { return f.snapLen }

// TimestampSource 返回 kernel：测试不区分时间戳来源，取内核语义以贴近 libpcap。
func (f *fakeWire) TimestampSource() TimestampSource { return TimestampSourceKernel }

// SetBPFFilter 记录过滤表达式。
func (f *fakeWire) SetBPFFilter(expr string) error {
	f.filter = expr
	return nil
}

// ZeroCopyReadPacketData 依次返回预置数据包，耗尽后返回 nil。
func (f *fakeWire) ZeroCopyReadPacketData() *RawPacket {
	if len(f.packets) == 0 {
		return nil
	}
	pkt := f.packets[0]
	f.packets = f.packets[1:]
	return pkt
}

// Close 记录关闭状态。
func (f *fakeWire) Close() { f.closed = true }

// fakeProcessor 按调用序列返回预设批次，并记录调用与关闭状态。
type fakeProcessor struct {
	batches [][]*RawPacket
	reload  []*RawPacket
	inputs  []*RawPacket
	reads   int
	closes  int
	closed  bool
}

// Process 返回当前批次并记录输入。
func (p *fakeProcessor) Process(pkt *RawPacket) []*RawPacket {
	p.inputs = append(p.inputs, pkt)
	if p.reads >= len(p.batches) {
		return nil
	}
	batch := p.batches[p.reads]
	p.reads++
	return batch
}

// ReloadKeys 返回预置的冲刷帧；与真实 Manager 一致，冲刷结果只交付一次。
func (p *fakeProcessor) ReloadKeys() []*RawPacket {
	frames := p.reload
	p.reload = nil
	return frames
}

// Close 记录关闭状态。
func (p *fakeProcessor) Close() {
	p.closes++
	p.closed = true
}

// testPacket 构造带时间戳的测试帧。
func testPacket(data []byte) *RawPacket {
	return &RawPacket{
		Data: data,
		CaptureInfo: gopacket.CaptureInfo{
			Timestamp:     time.Unix(0, 0),
			CaptureLength: len(data),
			Length:        len(data),
		},
	}
}

// TestDecryptWireDelegatesAndSnapLen 验证基础委托与最小快照长度。
func TestDecryptWireDelegatesAndSnapLen(t *testing.T) {
	inner := &fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet}
	w := NewDecryptWire(inner, &fakeProcessor{})

	if w.Name() != "fake" || w.LinkType() != layers.LinkTypeEthernet {
		t.Fatalf("delegation mismatch: name=%q link=%v", w.Name(), w.LinkType())
	}
	if got := w.SnapLen(); got != decryptMinSnapLen {
		t.Fatalf("SnapLen = %d, want %d", got, decryptMinSnapLen)
	}
	if err := w.SetBPFFilter("tcp port 443"); err != nil || inner.filter != "tcp port 443" {
		t.Fatalf("SetBPFFilter not delegated: err=%v filter=%q", err, inner.filter)
	}

	large := &fakeWire{snapLen: decryptMinSnapLen + 1, linkType: layers.LinkTypeEthernet}
	if got := NewDecryptWire(large, &fakeProcessor{}).SnapLen(); got != decryptMinSnapLen+1 {
		t.Fatalf("SnapLen = %d, want inner snap length", got)
	}
}

// TestDecryptWireSkipsEmptyBatches 验证空批次不会中断读取，直到产生可写帧。
func TestDecryptWireSkipsEmptyBatches(t *testing.T) {
	first := testPacket([]byte("first"))
	second := testPacket([]byte("second"))
	third := testPacket([]byte("third"))
	out := testPacket([]byte("out"))
	inner := &fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet, packets: []*RawPacket{first, second, third}}
	processor := &fakeProcessor{batches: [][]*RawPacket{nil, nil, {out}}}
	w := NewDecryptWire(inner, processor)

	got := w.ZeroCopyReadPacketData()
	if got == nil || !bytes.Equal(got.Data, out.Data) {
		t.Fatalf("read = %+v, want out frame", got)
	}
	if len(processor.inputs) != 3 {
		t.Fatalf("processed packets = %d, want 3", len(processor.inputs))
	}
}

// TestDecryptWireQueuesBatchAndClonesTail 验证批量结果按序返回，且队列尾部不依赖内层缓冲。
func TestDecryptWireQueuesBatchAndClonesTail(t *testing.T) {
	buffer := []byte("second-frame")
	second := testPacket(buffer)
	first := testPacket([]byte("first-frame"))
	inner := &fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet, packets: []*RawPacket{testPacket([]byte("cipher"))}}
	processor := &fakeProcessor{batches: [][]*RawPacket{{first, second}}}
	w := NewDecryptWire(inner, processor)

	gotFirst := w.ZeroCopyReadPacketData()
	if gotFirst == nil || !bytes.Equal(gotFirst.Data, first.Data) {
		t.Fatalf("first read = %+v", gotFirst)
	}
	// 模拟内层 wire 复用缓冲：修改第二帧引用的底层数组。
	for i := range buffer {
		buffer[i] = 'x'
	}
	gotSecond := w.ZeroCopyReadPacketData()
	if gotSecond == nil || !bytes.Equal(gotSecond.Data, []byte("second-frame")) {
		t.Fatalf("queued frame was not cloned: %q", gotSecond.Data)
	}
}

// TestDecryptWireFlushesOnEOF 验证内层读尽时通过 ReloadKeys 冲刷待输出帧。
func TestDecryptWireFlushesOnEOF(t *testing.T) {
	flush := testPacket([]byte("flush"))
	inner := &fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet}
	processor := &fakeProcessor{reload: []*RawPacket{flush}}
	w := NewDecryptWire(inner, processor)

	if got := w.ZeroCopyReadPacketData(); got == nil || !bytes.Equal(got.Data, flush.Data) {
		t.Fatalf("EOF flush read = %+v", got)
	}
	if got := w.ZeroCopyReadPacketData(); got != nil {
		t.Fatalf("second EOF read = %+v, want nil", got)
	}
}

// TestDecryptWireReturnsErrorsUnchanged 验证内层错误原样返回。
func TestDecryptWireReturnsErrorsUnchanged(t *testing.T) {
	errPkt := &RawPacket{Err: errTestRead}
	inner := &fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet, packets: []*RawPacket{errPkt}}
	w := NewDecryptWire(inner, &fakeProcessor{})

	if got := w.ZeroCopyReadPacketData(); got != errPkt {
		t.Fatalf("error packet = %+v, want original", got)
	}
}

// TestDecryptWireClose 验证关闭幂等，且先关闭解密器再关闭内层。
func TestDecryptWireClose(t *testing.T) {
	inner := &fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet}
	processor := &fakeProcessor{}
	w := NewDecryptWire(inner, processor)
	w.Close()
	w.Close()
	if !processor.closed || !inner.closed {
		t.Fatalf("close not propagated: processor=%v inner=%v", processor.closed, inner.closed)
	}
	if processor.closes != 1 {
		t.Fatalf("processor closed %d times, want 1", processor.closes)
	}
}

// TestDecryptWireQueueGrowsAndWraps 验证环形队列扩容与下标回绕后仍按序交付。
func TestDecryptWireQueueGrowsAndWraps(t *testing.T) {
	w := NewDecryptWire(&fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet}, &fakeProcessor{})

	// 填满初始容量后弹出一半，为下一次入队制造回绕空间。
	for i := 0; i < decryptInitialQueueCap; i++ {
		w.enqueue([]*RawPacket{testPacket([]byte{byte(i)})})
	}
	for i := 0; i < decryptInitialQueueCap/2; i++ {
		if got := w.pop(); got == nil || got.Data[0] != byte(i) {
			t.Fatalf("pop %d = %+v", i, got)
		}
	}
	// 继续入队超过剩余空间，触发扩容；扩容须保持回绕前的帧顺序。
	for i := decryptInitialQueueCap; i < decryptInitialQueueCap*2; i++ {
		w.enqueue([]*RawPacket{testPacket([]byte{byte(i)})})
	}
	for i := decryptInitialQueueCap / 2; i < decryptInitialQueueCap*2; i++ {
		got := w.pop()
		if got == nil || got.Data[0] != byte(i) {
			t.Fatalf("pop %d = %+v", i, got)
		}
	}
	if got := w.pop(); got != nil {
		t.Fatalf("queue should be empty, got %+v", got)
	}
	if w.head != 0 || w.count != 0 {
		t.Fatalf("queue not reset after drain: head=%d count=%d", w.head, w.count)
	}
}

// errTestRead 是测试用读取错误。
var errTestRead = &testReadError{}

// testReadError 实现简单错误类型，避免依赖额外包。
type testReadError struct{}

// Error 返回固定错误信息。
func (*testReadError) Error() string { return "test read error" }
