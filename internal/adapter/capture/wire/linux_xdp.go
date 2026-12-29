//go:build linux

package wire

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/cilium/ebpf"
	"github.com/cilium/ebpf/asm"
	"github.com/cilium/ebpf/link"
	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"golang.org/x/sys/unix"
	"zhongkuisec.com/zhongkui/internal/adapter/capture/totel"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

const (
	xdpWireName = "xdp"

	umemFrameCount = 4096
	rxRingSize     = 2048
	fillRingSize   = 2048
	compRingSize   = 2048

	// xdpMaxQueues 是单网卡可绑定的队列上限，与 xsk_map 的 MaxEntries 一致。
	xdpMaxQueues = 64
	// xdpMergeBufferPerQueue 是合流通道为每个队列预留的缓冲帧数。
	xdpMergeBufferPerQueue = 64

	// xdpOptionsZeroCopy 是 XDP_OPTIONS 返回值中的零拷贝标志位（linux/if_xdp.h 的
	// XDP_OPTIONS_ZEROCOPY）。
	xdpOptionsZeroCopy = 1

	// ethernetOverhead 是单帧除 MTU 之外必须容纳的字节数（14 字节以太头 + 4 字节 VLAN 标签）。
	ethernetOverhead = 18
)

// queueSizes 是一个 RX 队列的容量参数，由采集配置换算得到。
type queueSizes struct {
	frameSize      uint32
	umemFrameCount uint32
	rxRingSize     int
	fillRingSize   int
	compRingSize   int
}

// resolveQueueSizes 把配置换算成队列容量：帧大小按 MTU 自动选档，环容量必须是 2 的幂。
func resolveQueueSizes(device string, opts Options) (queueSizes, error) {
	frameSize, err := resolveFrameSize(device, opts.FrameSize)
	if err != nil {
		return queueSizes{}, err
	}

	sizes := queueSizes{
		frameSize:      frameSize,
		umemFrameCount: uint32(defaultUint(opts.UMEMFrameCount, umemFrameCount)),
		rxRingSize:     int(defaultUint(opts.RXRingSize, rxRingSize)),
		fillRingSize:   int(defaultUint(opts.FillRingSize, fillRingSize)),
		compRingSize:   int(defaultUint(opts.CompRingSize, compRingSize)),
	}
	for _, item := range [...]struct {
		name string
		size int
	}{
		{"rxRingSize", sizes.rxRingSize},
		{"fillRingSize", sizes.fillRingSize},
		{"compRingSize", sizes.compRingSize},
	} {
		if !isPowerOfTwo(item.size) {
			return queueSizes{}, errors.Newf("capture.wire.%s must be a power of two, got %d", item.name, item.size)
		}
	}
	return sizes, nil
}

// resolveFrameSize 依据网卡 MTU 选择单帧字节数；显式配置时校验能否容纳整帧。
func resolveFrameSize(device string, configured uint) (uint32, error) {
	mtu := readInterfaceMTU(device)
	required := uint(mtu) + ethernetOverhead

	if configured > 0 {
		if configured < required {
			log.Printf(
				"XDP: frame size %d on %s can not hold mtu %d frames, large packets will be truncated",
				configured, device, mtu,
			)
		}
		return uint32(configured), nil
	}
	for _, candidate := range []uint{1024, 2048, 4096, 8192} {
		if candidate >= required {
			return uint32(candidate), nil
		}
	}
	return 0, errors.Newf("mtu %d on %s needs frame size above 8192, set capture.wire.frameSize explicitly", mtu, device)
}

// readInterfaceMTU 读取网卡 MTU；读不到时按 1500 处理。
func readInterfaceMTU(device string) int {
	data, err := os.ReadFile(filepath.Join("/sys/class/net", device, "mtu"))
	if err != nil {
		return 1500
	}
	mtu, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || mtu <= 0 {
		return 1500
	}
	return mtu
}

// defaultUint 在未配置（0）时回落到默认值。
func defaultUint(value, fallback uint) uint {
	if value == 0 {
		return fallback
	}
	return value
}

// isPowerOfTwo 判断环容量是否满足内核要求。
func isPowerOfTwo(value int) bool {
	return value > 0 && value&(value-1) == 0
}

// afxdpRing 是 mmap 出来的一段 ring 区域：四个头部字段与描述符数组按内核上报的偏移各自定位。
type afxdpRing struct {
	data     []byte
	producer *uint32
	consumer *uint32
	flags    *uint32
	desc     []unix.XDPDesc
	size     int
}

// enqueue 推进生产者指针。
func (r *afxdpRing) enqueue(idx uint32) {
	atomic.StoreUint32(r.producer, idx)
}

// dequeue 读取消费者指针，返回当前可消费位置；环空时返回 false。
func (r *afxdpRing) dequeue() (uint32, bool) {
	prod := atomic.LoadUint32(r.producer)
	cons := atomic.LoadUint32(r.consumer)
	if cons == prod {
		return 0, false
	}
	return cons, true
}

// release 推进消费者指针。
func (r *afxdpRing) release(idx uint32) {
	if r.size > 0 {
		idx %= uint32(r.size)
	}
	atomic.StoreUint32(r.consumer, idx)
}

// needsWakeup 报告内核是否已停在该环上、需要用户态主动唤醒（XDP_USE_NEED_WAKEUP 语义）。
func (r *afxdpRing) needsWakeup() bool {
	if r == nil || r.flags == nil {
		return false
	}
	return atomic.LoadUint32(r.flags)&unix.XDP_RING_NEED_WAKEUP != 0
}

// xdpQueue 是单个 RX 队列的 AF_XDP 资源：一套 UMEM、三个 ring 与一个 socket。
type xdpQueue struct {
	queueID uint32
	xskFd   int

	umem     []byte
	umemReg  unix.XDPUmemReg
	freePool []uint32
	// poolMu 保护 freePool 与 Fill 环的写路径：读协程补环、消费方释放帧会并发访问二者。
	poolMu sync.Mutex

	fillRing *afxdpRing
	compRing *afxdpRing
	rxRing   *afxdpRing

	// needWakeup 表示该 socket 是否成功以 XDP_USE_NEED_WAKEUP 绑定。
	needWakeup bool

	// statsDisabled 表示该队列的统计读取失败、已停止轮询。
	statsDisabled bool
	// lastStats 是上一次采样的累计统计，用于导出增量。
	lastStats unix.XDPStatistics
	// hasLastStats 表示 lastStats 已有基线，首个样本不产生增量。
	hasLastStats bool

	snaplen         uint32
	device          string
	idlePollTimeout time.Duration

	// 以下为队列级容量：由采集配置下发，未配置时取常量默认值。
	frameSize      uint32
	umemFrameCount uint32
	rxRingSize     int
	fillRingSize   int
	compRingSize   int
}

// newXdpQueue 创建并绑定一个 RX 队列：注册 UMEM、设置三个 ring、按区域偏移映射、填充 Fill 环，
// 最后绑定到指定队列。失败时释放已申请的资源。
func newXdpQueue(device string, ifindex int, queueID uint32, snaplen uint32, sizes queueSizes, idlePollTimeout time.Duration) (*xdpQueue, error) {
	q := &xdpQueue{
		queueID:         queueID,
		device:          device,
		snaplen:         snaplen,
		idlePollTimeout: idlePollTimeout,
		frameSize:       sizes.frameSize,
		umemFrameCount:  sizes.umemFrameCount,
		rxRingSize:      sizes.rxRingSize,
		fillRingSize:    sizes.fillRingSize,
		compRingSize:    sizes.compRingSize,
	}
	if err := q.setupUmem(); err != nil {
		return nil, errors.Newf("failed to set up UMEM: %v", err)
	}
	if err := q.setupSocket(ifindex); err != nil {
		q.close()
		return nil, err
	}
	return q, nil
}

// setupUmem 分配并注册该队列的 UMEM。
func (q *xdpQueue) setupUmem() error {
	umemSize := int(q.umemFrameCount) * int(q.frameSize)
	q.umem = make([]byte, umemSize)

	q.umemReg = unix.XDPUmemReg{
		Addr:     uint64(uintptr(unsafe.Pointer(&q.umem[0]))),
		Len:      uint64(umemSize),
		Size:     q.frameSize,
		Headroom: 0,
		Flags:    0,
	}

	q.freePool = make([]uint32, 0, q.umemFrameCount)
	for i := uint32(0); i < q.umemFrameCount; i++ {
		q.freePool = append(q.freePool, i)
	}

	return nil
}

// setupSocket 创建 AF_XDP socket、注册 UMEM 与三个 ring、映射 ring 区域并绑定到指定队列。
func (q *xdpQueue) setupSocket(ifindex int) error {
	fd, err := unix.Socket(unix.AF_XDP, unix.SOCK_RAW, 0)
	if err != nil {
		return errors.WithStack(err)
	}
	q.xskFd = fd

	if err := setsockoptRaw(fd, unix.SOL_XDP, unix.XDP_UMEM_REG,
		unsafe.Pointer(&q.umemReg), uint32(unsafe.Sizeof(q.umemReg))); err != nil {
		return errors.WithStack(err)
	}

	if err := unix.SetsockoptInt(fd, unix.SOL_XDP, unix.XDP_RX_RING, q.rxRingSize); err != nil {
		return errors.WithStack(err)
	}
	if err := unix.SetsockoptInt(fd, unix.SOL_XDP, unix.XDP_UMEM_FILL_RING, q.fillRingSize); err != nil {
		return errors.WithStack(err)
	}
	if err := unix.SetsockoptInt(fd, unix.SOL_XDP, unix.XDP_UMEM_COMPLETION_RING, q.compRingSize); err != nil {
		return errors.WithStack(err)
	}

	var offsets unix.XDPMmapOffsets
	offLen := uint32(unsafe.Sizeof(offsets))
	if err := getsockoptRaw(fd, unix.SOL_XDP, unix.XDP_MMAP_OFFSETS,
		unsafe.Pointer(&offsets), &offLen); err != nil {
		return errors.WithStack(err)
	}

	// 三个 ring 分别位于 socket 上不同的 mmap 页偏移，必须按各自的区域偏移映射；
	// 区域内部再按内核上报的 Producer / Consumer / Flags / Desc 四个偏移切分字段。
	q.fillRing, err = setupAfxdpRing(fd, q.fillRingSize, offsets.Fr, unix.XDP_UMEM_PGOFF_FILL_RING)
	if err != nil {
		return errors.WithStack(err)
	}
	q.compRing, err = setupAfxdpRing(fd, q.compRingSize, offsets.Cr, unix.XDP_UMEM_PGOFF_COMPLETION_RING)
	if err != nil {
		return errors.WithStack(err)
	}
	q.rxRing, err = setupAfxdpRing(fd, q.rxRingSize, offsets.Rx, unix.XDP_PGOFF_RX_RING)
	if err != nil {
		return errors.WithStack(err)
	}

	q.fillInitialFrames()

	// 启用 need_wakeup：内核停止轮询后由用户态在补 Fill 环后主动唤醒，避免空转与投递延迟。
	sa := unix.SockaddrXDP{
		Flags:        unix.XDP_USE_NEED_WAKEUP,
		Ifindex:      uint32(ifindex),
		QueueID:      q.queueID,
		SharedUmemFD: 0,
	}
	if bindErr := unix.Bind(fd, &sa); bindErr != nil {
		// 内核 < 5.4 不支持 XDP_USE_NEED_WAKEUP：退化为不带唤醒的绑定，避免整个 XDP 后端不可用。
		log.Printf("XDP: bind with need_wakeup on %s queue %d failed: %v, retry without it", q.device, q.queueID, bindErr)
		sa.Flags = 0
		if retryErr := unix.Bind(fd, &sa); retryErr != nil {
			return errors.WithStack(retryErr)
		}
		return nil
	}
	q.needWakeup = true
	return nil
}

// close 关闭该队列的 socket 并解除 ring 映射；先关 fd 让内核停止投递，再解除映射。
// 释放 ring 时持 poolMu，使迟到的 RawPacket.Release 在解锁后看到空 ring 而直接跳过补环。
func (q *xdpQueue) close() {
	if q.xskFd != 0 {
		unix.Close(q.xskFd)
		q.xskFd = 0
	}
	q.poolMu.Lock()
	defer q.poolMu.Unlock()
	if q.fillRing != nil {
		unix.Munmap(q.fillRing.data)
		q.fillRing = nil
	}
	if q.compRing != nil {
		unix.Munmap(q.compRing.data)
		q.compRing = nil
	}
	if q.rxRing != nil {
		unix.Munmap(q.rxRing.data)
		q.rxRing = nil
	}
}

// fillInitialFrames 用空闲帧池填充 Fill 环，使内核有帧可投递。
// 只在队列建立阶段（读协程与 Release 之前）调用，因此不持 poolMu。
func (q *xdpQueue) fillInitialFrames() {
	prod := q.fillRing.producer
	fpSize := uint32(len(q.freePool))
	frSize := uint32(q.fillRing.size)
	if fpSize > frSize {
		fpSize = frSize
	}
	for i := uint32(0); i < fpSize; i++ {
		q.fillRing.desc[*prod] = unix.XDPDesc{Addr: uint64(q.freePool[i]) * uint64(q.frameSize)}
		*prod++
	}
	q.fillRing.enqueue(*prod)
	q.freePool = q.freePool[fpSize:]
}

// run 是该队列的读协程：不断取帧并投入合流通道；通道满时阻塞，形成对望内核 ring 的背压。
func (q *xdpQueue) run(x *xdpWire) {
	defer x.readers.Done()
	for {
		select {
		case <-x.stop:
			return
		default:
		}
		pkt := q.readOnce()
		if pkt == nil {
			continue
		}
		select {
		case x.frames <- *pkt:
		case <-x.stop:
			// 未能交付的帧必须归还，否则该队列的可用帧会随退出流程泄漏。
			pkt.Release()
			return
		}
	}
}

// readOnce 尝试从该队列取一帧：环上无包时先回收完成环、补 Fill 环，并按空闲策略等待。
// 返回 nil 表示本轮没有取到包。
func (q *xdpQueue) readOnce() *RawPacket {
	// 至多两轮：等待返回可读却仍取不到包时最多再试一次，避免内核误报可读导致自旋。
	for attempt := 0; attempt < 2; attempt++ {
		if idx, ok := q.rxRing.dequeue(); ok {
			return q.readFrame(idx)
		}
		if !q.waitForData() {
			return nil
		}
	}
	return nil
}

// readFrame 取出 RX 环上第 idx 个描述符对应的帧，返回直接引用 UMEM 的包数据（零拷贝）。
// 帧在 Release 之前不会重新挂回 Fill 环，因此调用方必须在消费完成后立即 Release；
// 漏 Release 会使该队列可用帧逐步耗尽，内核只能空转丢包。
func (q *xdpQueue) readFrame(idx uint32) *RawPacket {
	desc := q.rxRing.desc[idx]
	wantLen := int(desc.Len)
	pktLen := wantLen
	if pktLen > int(q.snaplen) {
		pktLen = int(q.snaplen)
	}
	frameIdx := uint32(desc.Addr / uint64(q.frameSize))

	// 先推进 RX 环消费者指针：描述符本身已消费，帧内存由 Release 归还。
	q.rxRing.release(idx + 1)

	return &RawPacket{
		Data: q.umem[desc.Addr : desc.Addr+uint64(pktLen)],
		CaptureInfo: gopacket.CaptureInfo{
			Timestamp:     time.Now(),
			CaptureLength: pktLen,
			Length:        wantLen,
		},
		release: func() { q.recycleFrame(frameIdx) },
	}
}

// waitForData 在 RX 环为空时回收完成环、补充 FILL 环，并按配置唤醒内核后阻塞等待。
// 返回 true 表示环上可能已有新帧（调用方应重试读取）；返回 false 表示本轮未等到数据。
func (q *xdpQueue) waitForData() bool {
	q.processCompletions()

	// 补 Fill 环后内核若已停止轮询就绪通知，必须主动唤醒，否则不会继续投递。
	if q.fillRing.needsWakeup() {
		q.wakeKernel()
	}

	timeout := q.idlePollTimeout
	if timeout <= 0 {
		// 忙轮询：上层立即重试（仅压测对照使用）。
		return false
	}

	fds := []unix.PollFd{{Fd: int32(q.xskFd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, pollTimeoutMillis(timeout))
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			log.Printf("XDP: poll on %s queue %d failed: %v", q.device, q.queueID, err)
			return false
		}
		if n == 0 || fds[0].Revents&unix.POLLIN == 0 {
			totel.RecordXdpIdlePoll(context.Background())
			return false
		}
		return true
	}
}

// wakeKernel 通过 recvfrom 唤醒已停止轮询的内核：FILL / RX 环的唤醒走接收路径，
// sendto 只用于 TX 环，本实现没有 TX。
func (q *xdpQueue) wakeKernel() {
	totel.RecordXdpWakeup(context.Background())
	if _, _, err := unix.Recvfrom(q.xskFd, nil, unix.MSG_DONTWAIT); err != nil && err != unix.EAGAIN {
		log.Printf("XDP: wakeup recvfrom on %s queue %d failed: %v", q.device, q.queueID, err)
	}
}

// pollTimeoutMillis 把等待上限换算成 poll 需要的毫秒数，最小值 1ms 以避免退化成非阻塞轮询。
func pollTimeoutMillis(timeout time.Duration) int {
	millis := int(timeout / time.Millisecond)
	if millis < 1 {
		return 1
	}
	return millis
}

// recycleFrame 把已消费的 UMEM 帧归还空闲池并立即补充 Fill 环：AF_XDP 的 RX 帧由用户态
// 负责回收，缺少这一步会在初始 FILL 环耗尽后静默停抓。
// 本方法由消费方协程（dump / 解密装饰器）在 RawPacket.Release 中调用，与读协程并发访问
// 空闲池与 Fill 环，因此统一持锁；补环后内核可能已停止就绪通知，需在此主动唤醒。
func (q *xdpQueue) recycleFrame(frameIdx uint32) {
	q.poolMu.Lock()
	q.freePool = append(q.freePool, frameIdx)
	q.refillFillRingLocked()
	needWakeup := q.fillRing != nil && q.fillRing.needsWakeup()
	q.poolMu.Unlock()

	if needWakeup {
		q.wakeKernel()
	}
}

// processCompletions 回收 Completion 环上的帧索引并补充 Fill 环。
func (q *xdpQueue) processCompletions() {
	if q.compRing == nil {
		return
	}

	prod := atomic.LoadUint32(q.compRing.producer)
	cons := atomic.LoadUint32(q.compRing.consumer)
	if cons == prod {
		return
	}

	q.poolMu.Lock()
	for cons != prod {
		frameIdx := uint32(q.compRing.desc[cons].Addr / uint64(q.frameSize))
		q.freePool = append(q.freePool, frameIdx)
		cons++
		if cons >= uint32(q.compRing.size) {
			cons = 0
		}
		prod = atomic.LoadUint32(q.compRing.producer)
	}
	q.compRing.release(cons)
	q.refillFillRingLocked()
	q.poolMu.Unlock()
}

// refillFillRing 把空闲帧池中的帧尽可能补进 Fill 环。
func (q *xdpQueue) refillFillRing() {
	q.poolMu.Lock()
	q.refillFillRingLocked()
	q.poolMu.Unlock()
}

// refillFillRingLocked 在持有 poolMu 的前提下补 Fill 环。
func (q *xdpQueue) refillFillRingLocked() {
	if q.fillRing == nil || len(q.freePool) == 0 {
		return
	}

	prod := atomic.LoadUint32(q.fillRing.producer)
	cons := atomic.LoadUint32(q.fillRing.consumer)

	for len(q.freePool) > 0 {
		nextProd := prod + 1
		if nextProd >= uint32(q.fillRing.size) {
			nextProd = 0
		}
		if nextProd == cons {
			break
		}

		frameIdx := q.freePool[len(q.freePool)-1]
		q.freePool = q.freePool[:len(q.freePool)-1]
		q.fillRing.desc[prod] = unix.XDPDesc{
			Addr: uint64(frameIdx) * uint64(q.frameSize),
		}
		prod = nextProd
	}
	q.fillRing.enqueue(prod)
}

// xdpWire 是 AF_XDP 抓包设备：持有共享的 eBPF 程序与一组 RX 队列，读路径把多队列帧合流成单流。
type xdpWire struct {
	snaplen         uint32
	device          string
	ifindex         int
	idlePollTimeout time.Duration
	// statsInterval 是读取 XDP 统计的间隔；0 表示不采集。
	statsInterval time.Duration
	// sizes 是队列级容量参数（帧大小、UMEM 帧数与三个环容量）。
	sizes queueSizes

	// queueCount 是实际绑定的 RX 队列数；nicQueueCount 是网卡上报的队列总数。
	queueCount    int
	nicQueueCount int

	queues []*xdpQueue

	// frames 是合流通道：各队列读协程投入帧，读路径按到达顺序取出。
	frames chan RawPacket
	// stop 关闭后各队列读协程退出。
	stop chan struct{}
	// readers 等待全部读协程结束后才关闭 frames。
	readers sync.WaitGroup
	// stopOnce 保证 stop 只关闭一次且 frames 只关闭一次。
	stopOnce sync.Once

	objs    *ebpf.Collection
	xdpLink link.Link
	bpfSpec *ebpf.CollectionSpec
}

// 编译期断言：确保 xdpWire 能向命令行统计行报告丢包与队列信息。
var _ StatsReporter = (*xdpWire)(nil)

// NewXdpWire 依据配置创建基于 AF_XDP + XDP 的抓包实现：先按网卡 RX 队列数绑定多个队列，
// 再依次尝试 Native XDP 与 Generic XDP 两种模式，均失败则返回错误，由调用方降级到其他抓包后端。
func NewXdpWire(config *reporter_v1.Config, opts Options) (Wire, error) {
	if config.Device == "any" {
		return nil, errors.New("xdp does not support 'any' device")
	}

	iface, err := net.InterfaceByName(config.Device)
	if err != nil {
		return nil, errors.WithStack(err)
	}

	sizes, err := resolveQueueSizes(config.Device, opts)
	if err != nil {
		return nil, errors.WithStack(err)
	}

	nicQueues := xdpQueueCounter(config.Device)
	bindQueues := resolveQueueCount(nicQueues, opts.QueueCount)
	xw := &xdpWire{
		snaplen:         config.SnapLen,
		device:          config.Device,
		ifindex:         iface.Index,
		idlePollTimeout: opts.IdlePollTimeout,
		statsInterval:   opts.StatsInterval,
		sizes:           sizes,
		queueCount:      bindQueues,
		nicQueueCount:   nicQueues,
		frames:          make(chan RawPacket, bindQueues*xdpMergeBufferPerQueue),
		stop:            make(chan struct{}),
	}

	if err := xw.setupQueues(); err != nil {
		xw.Close()
		log.Printf("XDP: AF_XDP socket not available on %s: %v", config.Device, err)
		return nil, errors.Newf("AF_XDP socket setup failed (interface may not support AF_XDP): %v", err)
	}
	xw.logModes()
	xw.startStatsPoller()

	xw.bpfSpec = buildDefaultCollectionSpec()

	// 模式 1：AF_XDP + Native XDP（驱动模式，受支持的网卡上为零拷贝）
	log.Printf("XDP: attempting mode 1 — AF_XDP + Native XDP (driver) on %s", config.Device)
	if err := xw.loadAndAttachXdp(link.XDPDriverMode); err == nil {
		log.Printf("XDP: mode 1 succeeded — AF_XDP + Native XDP on %s", config.Device)
		xw.startReaders()
		return xw, nil
	} else {
		log.Printf("XDP: mode 1 failed on %s: %v", config.Device, err)
	}

	// 模式 2：AF_XDP + Generic XDP（SKB 模式，基于拷贝）
	log.Printf("XDP: attempting mode 2 — AF_XDP + Generic XDP (SKB) on %s", config.Device)
	if err := xw.loadAndAttachXdp(link.XDPGenericMode); err == nil {
		log.Printf("XDP: mode 2 succeeded — AF_XDP + Generic XDP on %s", config.Device)
		xw.startReaders()
		return xw, nil
	} else {
		log.Printf("XDP: mode 2 failed on %s: %v", config.Device, err)
	}

	// 全部 XDP 模式均失败——调用方应降级到 afpacket / libpcap
	xw.Close()
	log.Printf("XDP: all modes exhausted on %s, falling back to afpacket", config.Device)
	return nil, errors.New("XDP: failed to attach eBPF program in both Native and Generic modes")
}

// setupQueues 创建并绑定全部 RX 队列；任一队列失败时释放已建队列。
func (x *xdpWire) setupQueues() error {
	x.queues = make([]*xdpQueue, 0, x.queueCount)
	for i := 0; i < x.queueCount; i++ {
		q, err := newXdpQueue(x.device, x.ifindex, uint32(i), x.snaplen, x.sizes, x.idlePollTimeout)
		if err != nil {
			for _, created := range x.queues {
				created.close()
			}
			x.queues = nil
			return errors.Newf("RX queue %d/%d: %v", i, x.queueCount, err)
		}
		x.queues = append(x.queues, q)
	}

	totalUMEM := int64(len(x.queues)) * int64(x.sizes.umemFrameCount) * int64(x.sizes.frameSize)
	log.Printf(
		"XDP: bound %d/%d RX queues on %s, UMEM total %d MiB",
		len(x.queues), x.nicQueueCount, x.device, totalUMEM/(1<<20),
	)
	if len(x.queues) < x.nicQueueCount {
		log.Printf(
			"XDP: traffic on %s queues %d..%d is not captured (bounded by capture.wire.queueCount or xsk_map capacity)",
			x.device, len(x.queues), x.nicQueueCount-1,
		)
	}
	totel.RecordXdpQueues(context.Background(), int64(len(x.queues)))
	return nil
}

// startReaders 为每个队列启动读协程，把帧投入合流通道。
func (x *xdpWire) startReaders() {
	for _, q := range x.queues {
		x.readers.Add(1)
		go q.run(x)
	}
}

// startStatsPoller 启动统计轮询协程：按 statsInterval 读取各队列的 XDP 统计并导出丢包增量。
// 间隔为 0 时不启动（基准测试与不需要统计的场景）。
func (x *xdpWire) startStatsPoller() {
	if x.statsInterval <= 0 || len(x.queues) == 0 {
		return
	}
	x.readers.Add(1)
	go func() {
		defer x.readers.Done()
		ticker := time.NewTicker(x.statsInterval)
		defer ticker.Stop()
		for {
			select {
			case <-x.stop:
				return
			case <-ticker.C:
				if !x.pollStatistics() {
					return
				}
			}
		}
	}()
}

// pollStatistics 采样一次全部队列的统计并导出增量；返回 false 表示已无队列可轮询。
// 读取失败的队列只告警一次，随后停止轮询该队列，不影响抓包。
func (x *xdpWire) pollStatistics() bool {
	active := 0
	for _, q := range x.queues {
		if q.statsDisabled {
			continue
		}
		active++

		stats, err := q.readStatistics()
		if err != nil {
			q.statsDisabled = true
			log.Printf(
				"XDP: read statistics on %s queue %d failed, stop polling this queue: %v",
				x.device, q.queueID, err,
			)
			continue
		}
		if !q.hasLastStats {
			q.lastStats = stats
			q.hasLastStats = true
			continue
		}

		totel.RecordXdpQueueStats(context.Background(), totel.XDPStatsSnapshot{
			QueueID:       q.queueID,
			RxDropped:     statsDelta(stats.Rx_dropped, q.lastStats.Rx_dropped),
			RxRingFull:    statsDelta(stats.Rx_ring_full, q.lastStats.Rx_ring_full),
			RxInvalidDesc: statsDelta(stats.Rx_invalid_descs, q.lastStats.Rx_invalid_descs),
			FillRingEmpty: statsDelta(stats.Rx_fill_ring_empty_descs, q.lastStats.Rx_fill_ring_empty_descs),
		})
		q.lastStats = stats
	}
	return active > 0
}

// readStatistics 通过 getsockopt 读取该 socket 的累计 XDP 统计。
func (q *xdpQueue) readStatistics() (unix.XDPStatistics, error) {
	var stats unix.XDPStatistics
	length := uint32(unsafe.Sizeof(stats))
	if err := getsockoptRaw(q.xskFd, unix.SOL_XDP, unix.XDP_STATISTICS,
		unsafe.Pointer(&stats), &length); err != nil {
		return unix.XDPStatistics{}, err
	}
	return stats, nil
}

// statsDelta 返回同一计数两次采样之间的增量；计数器回绕或 socket 重建（本次小于上次）时按本次值处理。
func statsDelta(current, previous uint64) uint64 {
	if current < previous {
		return current
	}
	return current - previous
}

// formatXDPStats 把多队列累计统计汇总成一行命令行文本。
func formatXDPStats(total unix.XDPStatistics, queues int) string {
	return fmt.Sprintf(
		"rx_dropped=%d ring_full=%d fill_empty=%d invalid_descs=%d queues=%d",
		total.Rx_dropped, total.Rx_ring_full, total.Rx_fill_ring_empty_descs, total.Rx_invalid_descs, queues,
	)
}

// Stats 汇总各队列的累计 XDP 统计，供命令行统计行展示；读取失败的队列不计入。
func (x *xdpWire) Stats() string {
	var total unix.XDPStatistics
	queues := 0
	for _, q := range x.queues {
		stats, err := q.readStatistics()
		if err != nil {
			continue
		}
		queues++
		total.Rx_dropped += stats.Rx_dropped
		total.Rx_ring_full += stats.Rx_ring_full
		total.Rx_fill_ring_empty_descs += stats.Rx_fill_ring_empty_descs
		total.Rx_invalid_descs += stats.Rx_invalid_descs
	}
	return formatXDPStats(total, queues)
}

// logModes 汇总打印本设备生效的接收模式，避免每队列重复输出。
func (x *xdpWire) logModes() {
	if len(x.queues) == 0 {
		return
	}
	q := x.queues[0]

	wakeup := "unavailable"
	if q.needWakeup {
		wakeup = "enabled"
	}
	log.Printf("XDP: need_wakeup %s on %s", wakeup, x.device)

	// XDP_OPTIONS 是只读选项：bind 之后用 getsockopt 读取内核实际选定的模式，
	// 不能以 setsockopt 写入（内核只提供读语义，写入会返回 ENOPROTOOPT）。
	var options uint32
	optLen := uint32(unsafe.Sizeof(options))
	if err := getsockoptRaw(q.xskFd, unix.SOL_XDP, unix.XDP_OPTIONS,
		unsafe.Pointer(&options), &optLen); err != nil {
		log.Printf("XDP: read XDP_OPTIONS on %s failed: %v", x.device, err)
	} else if options&xdpOptionsZeroCopy != 0 {
		log.Printf("XDP: zero-copy mode enabled on %s", x.device)
	} else {
		log.Printf("XDP: copy mode enabled on %s", x.device)
	}

	if x.idlePollTimeout > 0 {
		log.Printf("XDP: idle poll timeout on %s is %s", x.device, x.idlePollTimeout)
	} else {
		log.Printf("XDP: idle poll disabled on %s, RX rings are busy-polled", x.device)
	}
}

// setsockoptRaw 以原始 syscall 调用 setsockopt，用于 x/sys 未封装的 AF_XDP 选项。
func setsockoptRaw(fd, level, opt int, val unsafe.Pointer, vallen uint32) error {
	_, _, e := unix.Syscall6(
		unix.SYS_SETSOCKOPT,
		uintptr(fd),
		uintptr(level),
		uintptr(opt),
		uintptr(val),
		uintptr(vallen),
		0,
	)
	if e != 0 {
		return errors.WithStack(e)
	}
	return nil
}

// getsockoptRaw 以原始 syscall 调用 getsockopt，用于 x/sys 未封装的 AF_XDP 选项。
func getsockoptRaw(fd, level, opt int, val unsafe.Pointer, vallen *uint32) error {
	_, _, e := unix.Syscall6(
		unix.SYS_GETSOCKOPT,
		uintptr(fd),
		uintptr(level),
		uintptr(opt),
		uintptr(val),
		uintptr(unsafe.Pointer(vallen)),
		0,
	)
	if e != 0 {
		return errors.WithStack(e)
	}
	return nil
}

// ringMmapLength 计算映射一个 ring 所需字节数：需覆盖 producer / consumer / flags 三个头部字段
// 与整个描述符数组，三者位置由内核上报，不能假定先后关系。
func ringMmapLength(size int, off unix.XDPRingOffset) int {
	end := off.Desc + uint64(unsafe.Sizeof(unix.XDPDesc{}))*uint64(size)
	header := uint64(unsafe.Sizeof(uint32(0)))
	for _, field := range [...]uint64{off.Producer, off.Consumer, off.Flags} {
		if field+header > end {
			end = field + header
		}
	}
	return int(end)
}

// newAfxdpRing 把一段已映射的 ring 区域按内核上报的四个偏移切开。
func newAfxdpRing(data []byte, size int, off unix.XDPRingOffset) *afxdpRing {
	base := unsafe.Pointer(&data[0])
	ring := &afxdpRing{data: data, size: size}
	ring.producer = (*uint32)(unsafe.Add(base, uintptr(off.Producer)))
	ring.consumer = (*uint32)(unsafe.Add(base, uintptr(off.Consumer)))
	ring.flags = (*uint32)(unsafe.Add(base, uintptr(off.Flags)))
	ring.desc = unsafe.Slice((*unix.XDPDesc)(unsafe.Add(base, uintptr(off.Desc))), size)
	return ring
}

// setupAfxdpRing 按 ring 区域偏移映射一个 ring 并切分字段。
// regionPgoff 是该 ring 在 socket 上的 mmap 页偏移（RX / FILL / COMPLETION 各不相同）。
func setupAfxdpRing(xskFd int, size int, off unix.XDPRingOffset, regionPgoff int64) (*afxdpRing, error) {
	data, err := unix.Mmap(xskFd, regionPgoff, ringMmapLength(size, off),
		unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED|unix.MAP_POPULATE)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return newAfxdpRing(data, size, off), nil
}

// loadAndAttachXdp 加载 eBPF 程序，把每个 RX 队列的 socket fd 写入 XSK map，
// 并以给定 flags 将 XDP 程序挂载到网卡。调用方须已创建好 UMEM 与 AF_XDP socket。
//
// 本方法在重新加载前会清理上一次已加载的 eBPF 对象与链接，故可安全地重复调用
// （例如以不同的挂载 flags 重试，或供 SetBPFFilter 重新编程）。
func (x *xdpWire) loadAndAttachXdp(flags link.XDPAttachFlags) error {
	// 清理上一次失败尝试中已加载的对象
	if x.xdpLink != nil {
		x.xdpLink.Close()
		x.xdpLink = nil
	}
	if x.objs != nil {
		x.objs.Close()
		x.objs = nil
	}

	x.objs = &ebpf.Collection{}
	if err := x.bpfSpec.LoadAndAssign(x.objs, &ebpf.CollectionOptions{}); err != nil {
		return errors.WithStack(err)
	}

	xdpProg, ok := x.objs.Programs["xdp_filter_prog"]
	if !ok {
		return errors.New("xdp_filter_prog not found in eBPF object")
	}

	xskMap, ok := x.objs.Maps["xsk_map"]
	if !ok {
		return errors.New("xsk_map not found in eBPF object")
	}

	// 每个队列的 socket 都要登记到 map，键与 bind 时使用的 QueueID 一致。
	for _, q := range x.queues {
		queueID := q.queueID
		fd := uint32(q.xskFd)
		if err := xskMap.Put(&queueID, &fd); err != nil {
			return errors.WithStack(err)
		}
	}

	var err error
	x.xdpLink, err = link.AttachXDP(link.XDPOptions{
		Program:   xdpProg,
		Interface: x.ifindex,
		Flags:     flags,
	})
	if err != nil {
		return errors.WithStack(err)
	}

	return nil
}

// Name 返回抓包后端名称。
func (x *xdpWire) Name() string {
	return xdpWireName
}

// LinkType 返回链路层类型（以太网）。
func (x *xdpWire) LinkType() layers.LinkType {
	return layers.LinkTypeEthernet
}

// SnapLen 返回配置的抓包快照长度。
func (x *xdpWire) SnapLen() uint32 {
	return x.snaplen
}

// TimestampSource 返回 user_space：AF_XDP 的 XDPDesc 不携带内核时间戳，
// 时间戳只能在取出帧的瞬间用 time.Now() 生成，因此包含内核排队与 poll 唤醒延迟。
func (x *xdpWire) TimestampSource() TimestampSource {
	return TimestampSourceUserSpace
}

// SetBPFFilter 将过滤表达式编译为 eBPF 程序并重新挂载到网卡，优先使用 Native XDP，
// 失败则回退到 Generic XDP。重挂时会重新把全部队列 fd 写入 XSK map。
func (x *xdpWire) SetBPFFilter(expr string) error {
	spec, err := CompileBPFProgramJIT(expr)
	if err != nil {
		return errors.WithStack(err)
	}

	x.bpfSpec = spec

	// 先尝试 Native XDP，再尝试 Generic
	if err := x.loadAndAttachXdp(link.XDPDriverMode); err == nil {
		return nil
	}
	return x.loadAndAttachXdp(link.XDPGenericMode)
}

// ZeroCopyReadPacketData 从合流通道取一帧。各队列读协程把帧投入通道，本方法只做阻塞取件：
// 空闲超过 idlePollTimeout 后返回 EAGAIN；该值配 0 时立即返回 EAGAIN（仅压测对照使用）。
func (x *xdpWire) ZeroCopyReadPacketData() *RawPacket {
	select {
	case pkt, ok := <-x.frames:
		if !ok {
			return &RawPacket{Err: syscall.EBADF}
		}
		return &pkt
	default:
	}

	if x.idlePollTimeout <= 0 {
		return &RawPacket{Err: syscall.EAGAIN}
	}

	timer := time.NewTimer(x.idlePollTimeout)
	defer timer.Stop()
	select {
	case pkt, ok := <-x.frames:
		if !ok {
			return &RawPacket{Err: syscall.EBADF}
		}
		return &pkt
	case <-timer.C:
		return &RawPacket{Err: syscall.EAGAIN}
	}
}

// Close 按固定顺序释放资源：先停读协程并关闭合流通道，再卸载 XDP 程序、释放 eBPF 对象，
// 最后逐队列关闭 socket 并解除 ring 映射。先断挂载点再解除映射，避免内核向已解除映射的地址投递。
func (x *xdpWire) Close() {
	x.stopOnce.Do(func() {
		close(x.stop)
		x.readers.Wait()
		close(x.frames)
	})

	if x.xdpLink != nil {
		x.xdpLink.Close()
		x.xdpLink = nil
	}
	if x.objs != nil {
		x.objs.Close()
		x.objs = nil
	}
	for _, q := range x.queues {
		q.close()
	}
	x.queues = nil
}

// xdpQueueCounter 返回网卡 RX 队列数；单测可替换实现。
var xdpQueueCounter = func(device string) int {
	return countRXQueues("/sys/class/net", device)
}

// countRXQueues 统计 sysfs 中该网卡的 RX 队列数（sysfsRoot/<device>/queues/rx-<n>）；
// 读不到时按 1 个队列处理。
func countRXQueues(sysfsRoot, device string) int {
	entries, err := os.ReadDir(filepath.Join(sysfsRoot, device, "queues"))
	if err != nil {
		return 1
	}

	count := 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "rx-") {
			continue
		}
		if _, err := strconv.Atoi(strings.TrimPrefix(name, "rx-")); err != nil {
			continue
		}
		count++
	}
	if count == 0 {
		return 1
	}
	return count
}

// resolveQueueCount 计算实际绑定的队列数：不超过网卡队列数、xsk_map 容量与配置上限。
func resolveQueueCount(nicQueues int, configured uint) int {
	if nicQueues < 1 {
		nicQueues = 1
	}
	if nicQueues > xdpMaxQueues {
		nicQueues = xdpMaxQueues
	}
	if configured > 0 && int(configured) < nicQueues {
		return int(configured)
	}
	return nicQueues
}

// buildDefaultCollectionSpec 构建默认的 XDP CollectionSpec，
// 按入口队列号把全部数据包重定向到对应的 AF_XDP socket。
func buildDefaultCollectionSpec() *ebpf.CollectionSpec {
	spec := &ebpf.CollectionSpec{
		Maps: map[string]*ebpf.MapSpec{
			"xsk_map": {
				Type:       ebpf.XSKMap,
				KeySize:    4,
				ValueSize:  4,
				MaxEntries: 64,
			},
		},
		Programs: map[string]*ebpf.ProgramSpec{},
	}

	prog := asm.Instructions{
		// map 键取 ctx->rx_queue_index（struct xdp_md 偏移 16），使每个队列落到自己的 socket。
		asm.LoadMem(asm.R2, asm.R1, 16, asm.Word),
		asm.LoadMapPtr(asm.R1, 0).WithReference("xsk_map"),
		asm.Mov.Imm(asm.R3, 0),
		asm.FnRedirectMap.Call(),
		// 确保返回值是有效的 XDP action：
		// redirect 成功时返回 R0=4（XDP_REDIRECT），失败时回退到 XDP_PASS
		asm.JGT.Imm(asm.R0, 0, "redirect_success"),
		asm.Mov.Imm(asm.R0, 2), // XDP_PASS
		asm.Return().WithSymbol("redirect_success"),
	}

	spec.Programs["xdp_filter_prog"] = &ebpf.ProgramSpec{
		Type:         ebpf.XDP,
		Instructions: prog,
		License:      "GPL",
	}

	return spec
}
