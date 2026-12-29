//go:build linux

package wire

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/cilium/ebpf/asm"
	"github.com/gopacket/gopacket/pcap"
	"golang.org/x/sys/unix"
)

// testRingOffset 返回一个典型的 ring 偏移布局：producer / consumer / flags 各 4 字节，
// 描述符数组紧随其后。
func testRingOffset() unix.XDPRingOffset {
	return unix.XDPRingOffset{
		Producer: 0,
		Consumer: 4,
		Flags:    8,
		Desc:     16,
	}
}

// TestRingMmapLength 验证映射长度覆盖头部字段与完整描述符数组，且当 flags 位于描述符之后时取更大值。
func TestRingMmapLength(t *testing.T) {
	const size = 4
	descBytes := int(unsafe.Sizeof(unix.XDPDesc{})) * size

	compact := testRingOffset()
	if got, want := ringMmapLength(size, compact), 16+descBytes; got != want {
		t.Fatalf("ringMmapLength(compact) = %d, want %d", got, want)
	}

	trailingFlags := unix.XDPRingOffset{Producer: 0, Consumer: 4, Desc: 16, Flags: uint64(16 + descBytes)}
	if got, want := ringMmapLength(size, trailingFlags), 16+descBytes+4; got != want {
		t.Fatalf("ringMmapLength(trailing flags) = %d, want %d", got, want)
	}
}

// TestNewAfxdpRingSplitsFields 验证四个字段按内核上报的偏移各自定位，不依赖「producer 紧邻描述符」的推导。
func TestNewAfxdpRingSplitsFields(t *testing.T) {
	const size = 2
	buf := make([]byte, ringMmapLength(size, testRingOffset()))
	descBytes := int(unsafe.Sizeof(unix.XDPDesc{}))
	ring := newAfxdpRing(buf, size, testRingOffset())

	*ring.producer = 0x0102
	*ring.consumer = 0x0304
	*ring.flags = unix.XDP_RING_NEED_WAKEUP

	if got := binary.LittleEndian.Uint32(buf[0:4]); got != 0x0102 {
		t.Fatalf("producer written at wrong offset: %#x", got)
	}
	if got := binary.LittleEndian.Uint32(buf[4:8]); got != 0x0304 {
		t.Fatalf("consumer written at wrong offset: %#x", got)
	}
	if got := binary.LittleEndian.Uint32(buf[8:12]); got != unix.XDP_RING_NEED_WAKEUP {
		t.Fatalf("flags written at wrong offset: %#x", got)
	}

	if len(ring.desc) != size {
		t.Fatalf("desc length = %d, want %d", len(ring.desc), size)
	}
	ring.desc[1].Addr = 4096
	if got := binary.LittleEndian.Uint64(buf[16+descBytes : 16+descBytes+8]); got != 4096 {
		t.Fatalf("desc[1] written at wrong offset: %d", got)
	}

	if !ring.needsWakeup() {
		t.Fatal("needsWakeup() = false, want true when XDP_RING_NEED_WAKEUP is set")
	}
	*ring.flags = 0
	if ring.needsWakeup() {
		t.Fatal("needsWakeup() = true, want false after the flag is cleared")
	}
}

// TestAfxdpRingNilFlags 验证未映射 flags 的 ring 不会误判需要唤醒。
func TestAfxdpRingNilFlags(t *testing.T) {
	if (*afxdpRing)(nil).needsWakeup() {
		t.Fatal("nil ring must not report wakeup")
	}
	if (&afxdpRing{size: 1}).needsWakeup() {
		t.Fatal("ring without flags must not report wakeup")
	}
}

// TestPollTimeoutMillis 验证等待上限到 poll 毫秒数的换算，且不会退化成 0（非阻塞）。
func TestPollTimeoutMillis(t *testing.T) {
	cases := []struct {
		timeout time.Duration
		want    int
	}{
		{timeout: 0, want: 1},
		{timeout: 500 * time.Microsecond, want: 1},
		{timeout: 20 * time.Millisecond, want: 20},
		{timeout: time.Second, want: 1000},
	}
	for _, c := range cases {
		if got := pollTimeoutMillis(c.timeout); got != c.want {
			t.Fatalf("pollTimeoutMillis(%s) = %d, want %d", c.timeout, got, c.want)
		}
	}
}

// TestResolveQueueCount 验证队列数不会超过网卡队列数、xsk_map 容量与配置上限。
func TestResolveQueueCount(t *testing.T) {
	cases := []struct {
		name       string
		nicQueues  int
		configured uint
		want       int
	}{
		{name: "自动按网卡队列数", nicQueues: 8, configured: 0, want: 8},
		{name: "网卡队列数为 0 时按 1 处理", nicQueues: 0, configured: 0, want: 1},
		{name: "受 xsk_map 容量限制", nicQueues: 256, configured: 0, want: xdpMaxQueues},
		{name: "受配置上限限制", nicQueues: 8, configured: 2, want: 2},
		{name: "配置大于网卡时取网卡", nicQueues: 4, configured: 32, want: 4},
	}
	for _, c := range cases {
		if got := resolveQueueCount(c.nicQueues, c.configured); got != c.want {
			t.Fatalf("%s: resolveQueueCount(%d, %d) = %d, want %d", c.name, c.nicQueues, c.configured, got, c.want)
		}
	}
}

// TestCountRXQueues 验证按 sysfs 目录统计 RX 队列数，忽略非 rx-* 入口与读不到的情况。
func TestCountRXQueues(t *testing.T) {
	root := t.TempDir()
	queuesDir := filepath.Join(root, "eth0", "queues")
	if err := os.MkdirAll(filepath.Join(queuesDir, "rx-0"), 0o755); err != nil {
		t.Fatalf("mkdir rx-0: %v", err)
	}
	for _, name := range []string{"rx-1", "rx-2", "tx-0"} {
		if err := os.MkdirAll(filepath.Join(queuesDir, name), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
	}

	if got := countRXQueues(root, "eth0"); got != 3 {
		t.Fatalf("countRXQueues = %d, want 3", got)
	}
	if got := countRXQueues(root, "missing"); got != 1 {
		t.Fatalf("countRXQueues(missing) = %d, want 1", got)
	}
}

// TestStatsDelta 验证累计计数的增量计算，并在计数器回绕或 socket 重建时按本次值处理。
func TestStatsDelta(t *testing.T) {
	if got := statsDelta(120, 100); got != 20 {
		t.Fatalf("statsDelta(120, 100) = %d, want 20", got)
	}
	if got := statsDelta(5, 100); got != 5 {
		t.Fatalf("statsDelta(5, 100) = %d, want 5 after counter reset", got)
	}
	if got := statsDelta(7, 7); got != 0 {
		t.Fatalf("statsDelta(7, 7) = %d, want 0", got)
	}
}

// TestFormatXDPStats 验证命令行统计行同时给出四项丢包计数与队列数。
func TestFormatXDPStats(t *testing.T) {
	text := formatXDPStats(unix.XDPStatistics{
		Rx_dropped:               1,
		Rx_ring_full:             2,
		Rx_fill_ring_empty_descs: 3,
		Rx_invalid_descs:         4,
	}, 5)

	want := "rx_dropped=1 ring_full=2 fill_empty=3 invalid_descs=4 queues=5"
	if text != want {
		t.Fatalf("formatXDPStats = %q, want %q", text, want)
	}
}

// TestIsPowerOfTwo 验证环容量的 2 的幂判定。
func TestIsPowerOfTwo(t *testing.T) {
	for _, size := range []int{64, 256, 2048, 8192} {
		if !isPowerOfTwo(size) {
			t.Fatalf("isPowerOfTwo(%d) = false, want true", size)
		}
	}
	for _, size := range []int{0, -64, 100, 3000} {
		if isPowerOfTwo(size) {
			t.Fatalf("isPowerOfTwo(%d) = true, want false", size)
		}
	}
}

// TestResolveQueueSizes 验证默认容量、MTU 自动选帧与「环容量必须是 2 的幂」的启动期校验。
func TestResolveQueueSizes(t *testing.T) {
	// 设备不存在时 MTU 按 1500 处理，帧大小应选到 2048
	sizes, err := resolveQueueSizes("zki-not-exist", Options{})
	if err != nil {
		t.Fatalf("resolveQueueSizes(default): %v", err)
	}
	if sizes.frameSize != 2048 {
		t.Fatalf("frameSize = %d, want 2048 for mtu 1500", sizes.frameSize)
	}
	if sizes.umemFrameCount != umemFrameCount || sizes.rxRingSize != rxRingSize {
		t.Fatalf("defaults not applied: %+v", sizes)
	}

	// 显式帧大小按配置生效
	sizes, err = resolveQueueSizes("zki-not-exist", Options{FrameSize: 8192, UMEMFrameCount: 512, RXRingSize: 128})
	if err != nil {
		t.Fatalf("resolveQueueSizes(configured): %v", err)
	}
	if sizes.frameSize != 8192 || sizes.umemFrameCount != 512 || sizes.rxRingSize != 128 {
		t.Fatalf("configured sizes not applied: %+v", sizes)
	}

	// 非 2 的幂必须启动期失败
	if _, err := resolveQueueSizes("zki-not-exist", Options{RXRingSize: 3000}); err == nil {
		t.Fatal("resolveQueueSizes(non power of two) = nil error, want failure")
	}
}

// TestRecycleFrameConcurrent 验证消费方 Release 与读协程补环并发安全（在 -race 下有效），
// 且归还的帧最终被补进 Fill 环。
func TestRecycleFrameConcurrent(t *testing.T) {
	const size = 64
	const frameSize = 2048
	fill := newAfxdpRing(make([]byte, ringMmapLength(size, testRingOffset())), size, testRingOffset())
	q := &xdpQueue{
		frameSize: frameSize,
		umem:      make([]byte, frameSize*size),
		fillRing:  fill,
	}

	var wg sync.WaitGroup
	for goroutine := 0; goroutine < 4; goroutine++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				q.recycleFrame(uint32(i % size))
				q.refillFillRing()
			}
		}()
	}
	wg.Wait()

	if prod := atomic.LoadUint32(fill.producer); prod == 0 {
		t.Fatal("fill ring producer did not advance, recycled frames were not pushed")
	}
}

// findInstruction 返回第一个满足条件的指令下标，找不到返回 -1。
func findInstruction(insns asm.Instructions, match func(asm.Instruction) bool) int {
	for i, ins := range insns {
		if match(ins) {
			return i
		}
	}
	return -1
}

// TestBuildDefaultCollectionSpecRedirectsByQueue 验证默认程序以入口队列号作为 xsk_map 键。
func TestBuildDefaultCollectionSpecRedirectsByQueue(t *testing.T) {
	spec := buildDefaultCollectionSpec()
	prog, ok := spec.Programs["xdp_filter_prog"]
	if !ok {
		t.Fatal("xdp_filter_prog not found")
	}

	keyLoad := findInstruction(prog.Instructions, func(ins asm.Instruction) bool {
		return ins.OpCode == asm.LoadMemOp(asm.Word) &&
			ins.Src == asm.R1 && ins.Offset == xdpMDQueueIndexOffset && ins.Dst == asm.R2
	})
	if keyLoad < 0 {
		t.Fatal("program does not load ctx->rx_queue_index into the redirect key register")
	}

	redirect := findInstruction(prog.Instructions, func(ins asm.Instruction) bool {
		return ins.OpCode == asm.FnRedirectMap.Call().OpCode && ins.Constant == int64(asm.FnRedirectMap)
	})
	if redirect < 0 {
		t.Fatal("program does not call bpf_redirect_map")
	}
	if keyLoad > redirect {
		t.Fatal("queue index must be loaded before bpf_redirect_map")
	}
}

// TestReadFrameLeasesUmem 验证读路径直接返回 UMEM 视图（不再复制），帧只在 Release 时归还，
// 且按 snaplen 截断时仍保留真实线长。
func TestReadFrameLeasesUmem(t *testing.T) {
	const size = 4
	const frameSize = 2048
	ring := newAfxdpRing(make([]byte, ringMmapLength(size, testRingOffset())), size, testRingOffset())
	q := &xdpQueue{
		frameSize: frameSize,
		snaplen:   1500,
		umem:      make([]byte, frameSize*size),
		rxRing:    ring,
	}

	// 第 1 帧的线长超过 snaplen，用于验证截断语义与零拷贝视图。
	q.umem[frameSize] = 0x5a
	ring.desc[0] = unix.XDPDesc{Addr: frameSize, Len: 2000}

	pkt := q.readFrame(0)
	if pkt.CaptureInfo.Length != 2000 || pkt.CaptureInfo.CaptureLength != 1500 {
		t.Fatalf("capture info = %+v, want length 2000 / capture length 1500", pkt.CaptureInfo)
	}
	if len(pkt.Data) != 1500 {
		t.Fatalf("data length = %d, want snaplen 1500", len(pkt.Data))
	}

	// 零拷贝：改写 UMEM 立即反映到 Data，说明 Data 直接引用帧内存。
	q.umem[frameSize] = 0x11
	if pkt.Data[0] != 0x11 {
		t.Fatalf("data does not alias UMEM frame: %#x", pkt.Data[0])
	}

	// 消费者指针前进，但帧在 Release 之前不得回收。
	if got := atomic.LoadUint32(ring.consumer); got != 1 {
		t.Fatalf("rx ring consumer = %d, want 1", got)
	}
	if len(q.freePool) != 0 {
		t.Fatalf("frame recycled before release: %v", q.freePool)
	}

	pkt.Release()
	if len(q.freePool) != 1 || q.freePool[0] != 1 {
		t.Fatalf("free pool = %v, want [1]", q.freePool)
	}
	// 重复归还不重复记账。
	pkt.Release()
	if len(q.freePool) != 1 {
		t.Fatalf("free pool = %v after repeated release, want [1]", q.freePool)
	}
}

// TestBuildXdpCollectionSpecKeepsQueueIndex 验证带过滤的程序把入口队列号保存在栈上并在重定向时取回，
// 避免被 cBPF 翻译占用的寄存器与栈槽位覆盖。
func TestBuildXdpCollectionSpecKeepsQueueIndex(t *testing.T) {
	// BPF_RET|BPF_K，恒返回非零表示命中，等价于「无过滤」的最短 cBPF 程序
	spec, err := BuildXdpCollectionSpec([]pcap.BPFInstruction{{Code: 0x06, K: 1}})
	if err != nil {
		t.Fatalf("BuildXdpCollectionSpec: %v", err)
	}
	prog, ok := spec.Programs["xdp_filter_prog"]
	if !ok {
		t.Fatal("xdp_filter_prog not found")
	}

	store := findInstruction(prog.Instructions, func(ins asm.Instruction) bool {
		return ins.OpCode == asm.StoreMemOp(asm.Word) &&
			ins.Dst == asm.R10 && ins.Offset == xdpQueueIndexStackOffset
	})
	if store < 0 {
		t.Fatal("program does not spill rx_queue_index onto the stack")
	}

	keyLoad := findInstruction(prog.Instructions, func(ins asm.Instruction) bool {
		return ins.OpCode == asm.LoadMemOp(asm.Word) &&
			ins.Src == asm.R10 && ins.Offset == xdpQueueIndexStackOffset && ins.Dst == asm.R2
	})
	if keyLoad < 0 {
		t.Fatal("program does not restore rx_queue_index as the redirect key")
	}
	if store > keyLoad {
		t.Fatal("rx_queue_index must be spilled before it is restored")
	}
}
