package wire

import (
	"bytes"
	"testing"

	"github.com/gopacket/gopacket/layers"
)

// leasedPacket 构造带租约归还计数的测试帧。
func leasedPacket(data []byte, released *int) *RawPacket {
	pkt := testPacket(data)
	pkt.release = func() { *released++ }
	return pkt
}

// TestRawPacketReleaseIdempotent 验证归还幂等，且无租约与 nil 接收者调用安全。
func TestRawPacketReleaseIdempotent(t *testing.T) {
	released := 0
	pkt := leasedPacket([]byte("frame"), &released)
	pkt.Release()
	pkt.Release()
	if released != 1 {
		t.Fatalf("release called %d times, want 1", released)
	}

	(&RawPacket{}).Release()
	var nilPacket *RawPacket
	nilPacket.Release()
}

// TestDecryptWireReleasesDroppedFrame 验证被解密器丢弃的原始帧立即归还，不依赖上层。
func TestDecryptWireReleasesDroppedFrame(t *testing.T) {
	dropped, out := 0, 0
	original := leasedPacket([]byte("cipher"), &dropped)
	replacement := leasedPacket([]byte("plain"), &out)
	inner := &fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet, packets: []*RawPacket{original}}
	processor := &fakeProcessor{batches: [][]*RawPacket{{replacement}}}
	w := NewDecryptWire(inner, processor)

	got := w.ZeroCopyReadPacketData()
	if got != replacement {
		t.Fatalf("read = %+v, want replacement frame", got)
	}
	if dropped != 1 {
		t.Fatalf("dropped original release = %d, want 1", dropped)
	}
	// 返回帧的租约交给调用方，由 dump 写出后归还。
	if out != 0 {
		t.Fatalf("returned frame released by decorator: %d", out)
	}
	got.Release()
	if out != 1 {
		t.Fatalf("returned frame release = %d, want 1", out)
	}
}

// TestDecryptWireReleasesClonedTail 验证批量结果中跨读取保留的帧被深拷贝，原帧随即归还。
func TestDecryptWireReleasesClonedTail(t *testing.T) {
	firstReleased, secondReleased := 0, 0
	first := leasedPacket([]byte("first"), &firstReleased)
	secondBuffer := []byte("second")
	second := leasedPacket(secondBuffer, &secondReleased)
	inner := &fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet}
	w := NewDecryptWire(inner, &fakeProcessor{})
	// 直接入队模拟批量解密结果：首帧原样交付，其余帧跨读取保留需深拷贝并归还原帧。
	w.enqueue([]*RawPacket{first, second})

	gotFirst := w.ZeroCopyReadPacketData()
	if gotFirst != first {
		t.Fatalf("first read = %+v, want original", gotFirst)
	}
	if secondReleased != 1 {
		t.Fatalf("cloned tail release = %d, want 1", secondReleased)
	}
	if firstReleased != 0 {
		t.Fatalf("first frame released by decorator: %d", firstReleased)
	}

	// 副本已不依赖内层缓冲：改写原缓冲后仍读到完整内容。
	for i := range secondBuffer {
		secondBuffer[i] = 'x'
	}
	gotSecond := w.ZeroCopyReadPacketData()
	if gotSecond == nil || !bytes.Equal(gotSecond.Data, []byte("second")) {
		t.Fatalf("queued frame was not cloned: %+v", gotSecond)
	}

	gotFirst.Release()
	gotSecond.Release()
	if firstReleased != 1 {
		t.Fatalf("first frame release = %d, want 1", firstReleased)
	}
}

// TestDecryptWireCloseReleasesQueuedFrames 验证关闭时归还队列中尚未交付的帧。
func TestDecryptWireCloseReleasesQueuedFrames(t *testing.T) {
	firstReleased, secondReleased := 0, 0
	w := NewDecryptWire(&fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet}, &fakeProcessor{})
	w.enqueue([]*RawPacket{
		leasedPacket([]byte("a"), &firstReleased),
		leasedPacket([]byte("b"), &secondReleased),
	})
	w.Close()

	if firstReleased != 1 || secondReleased != 1 {
		t.Fatalf("queued frames release = %d/%d, want 1/1", firstReleased, secondReleased)
	}
	if w.count != 0 {
		t.Fatalf("queue not drained on close: count=%d", w.count)
	}
}
