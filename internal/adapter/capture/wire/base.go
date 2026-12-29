package wire

import (
	"context"
	"io"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

// RawPacket 单个原始抓包数据包，携带数据、捕获信息与读取错误。
type RawPacket struct {
	// Data 数据包原始字节。默认直接引用后端帧缓冲（AF_XDP 的 UMEM 帧、libpcap / afpacket 的读缓冲），
	// 有效期到 Release 或下一次读取为止；需要跨帧保留时必须自行复制。
	Data []byte
	// CaptureInfo 数据包捕获信息（长度、时间戳等）。
	CaptureInfo gopacket.CaptureInfo
	// Err 读取数据包时的错误，nil 表示读取成功。
	Err error
	// release 归还底层帧；nil 表示数据由独立缓冲持有，无需归还。
	release func()
}

// Release 归还底层帧，使后端可以复用该帧的内存；重复调用与 nil 接收者均安全。
// AF_XDP 后端在此把帧重新挂回 Fill 环：漏调用会让该队列可用帧逐步耗尽，
// 表现为 `capture.xdp.fill_ring_empty` / `rx_dropped` 增长而用户态读不到数据。
func (r *RawPacket) Release() {
	if r == nil || r.release == nil {
		return
	}
	release := r.release
	r.release = nil
	release()
}

// 模仿 gopacket 的 packetsToChannel
func (r *RawPacket) HasNext() bool {
	if r.Err == nil {
		return true
	}

	if nerr, ok := r.Err.(net.Error); ok && nerr.Temporary() {
		return true
	}

	if r.Err == syscall.EAGAIN {
		return true
	}

	// gopacket/afpacket 的 poll 超时错误不实现 net.Error，需要按字符串判断
	if strings.Contains(strings.ToLower(r.Err.Error()), "timeout") {
		return true
	}

	if r.Err == io.EOF ||
		r.Err == io.ErrUnexpectedEOF ||
		r.Err == io.ErrNoProgress ||
		r.Err == io.ErrClosedPipe ||
		r.Err == io.ErrShortBuffer ||
		r.Err == syscall.EBADF ||
		strings.Contains(r.Err.Error(), "use of closed file") {
		return false
	}
	return false
}

// Options 是抓包后端的构造选项，来自采集端本地配置（不由平台下发）。
type Options struct {
	// Backend 是抓包后端选择，是覆盖型配置字段：零值表示跟随 auto 的默认降级顺序。
	Backend Backend
	// IdlePollTimeout 是读路径在无包可读时允许阻塞等待的上限；0 表示保持忙轮询（仅压测对照使用）。
	IdlePollTimeout time.Duration
	// QueueCount 是 AF_XDP 绑定的 RX 队列数上限；0 表示按网卡 RX 队列数自动选择。
	QueueCount uint
	// StatsInterval 是读取后端运行期统计（如 XDP 丢包）的间隔；0 表示不采集。
	StatsInterval time.Duration
	// FrameSize 是 AF_XDP 单帧字节数；0 表示按网卡 MTU 自动选择（2048 / 4096 / 8192）。
	FrameSize uint
	// UMEMFrameCount 是每队列 UMEM 帧数；0 表示使用默认值。
	UMEMFrameCount uint
	// RXRingSize 是 RX 环容量；0 表示使用默认值，非 0 时必须是 2 的幂。
	RXRingSize uint
	// FillRingSize 是 Fill 环容量；0 表示使用默认值，非 0 时必须是 2 的幂。
	FillRingSize uint
	// CompRingSize 是 Completion 环容量；0 表示使用默认值，非 0 时必须是 2 的幂。
	CompRingSize uint
}

// resolveBackend 把零值的 Backend 归一为 auto，并拒绝未登记的后端取值。
func (o Options) resolveBackend() (Backend, error) {
	switch o.Backend {
	case "":
		return BackendAuto, nil
	case BackendAuto, BackendPlatform, BackendXDP, BackendAfpacket, BackendLibpcap:
		return o.Backend, nil
	}
	return "", errors.Newf("unknown capture.wire.backend %q", o.Backend)
}

// StatsReporter 由能报告运行期统计文本的抓包后端实现（目前是 AF_XDP），
// 供命令行统计行展示丢包与队列信息；装饰器需转发该能力。
type StatsReporter interface {
	// Stats 返回一行人类可读的统计文本。
	Stats() string
}

// TimestampSource 说明 RawPacket.CaptureInfo.Timestamp 的来源。
// 它决定 pcap 时间戳能否跨后端直接比较：内核来源包含内核收包时刻，用户态来源包含排队延迟。
type TimestampSource string

const (
	// TimestampSourceKernel 时间戳由内核在收包时写入（libpcap 的 SO_TIMESTAMPNS、AF_PACKET 的 tpacket 头）。
	TimestampSourceKernel TimestampSource = "kernel"
	// TimestampSourceUserSpace 时间戳由用户态在取出帧的瞬间取 time.Now()，包含内核排队与唤醒延迟。
	TimestampSourceUserSpace TimestampSource = "user_space"
)

// Wire 定义底层抓包设备的统一接口，屏蔽各平台实现差异。
type Wire interface {
	// Name 返回网卡名称。
	Name() string
	// LinkType 返回链路层类型。
	LinkType() layers.LinkType
	// SnapLen 返回写入 pcap 文件头的有效快照长度。
	// 装饰器可能返回大于实际抓包截断长度的值，以容纳合成帧。
	SnapLen() uint32
	// TimestampSource 返回 CaptureInfo.Timestamp 的来源，供启动日志标注时序偏差；装饰器需转发内层后端。
	TimestampSource() TimestampSource
	// SetBPFFilter 设置 BPF 过滤表达式。
	SetBPFFilter(expr string) error
	// ZeroCopyReadPacketData 零拷贝读取一个数据包。
	// Data 引用后端帧缓冲，有效期到 Release 或下一次读取为止：消费完成后必须调用 Release，
	// 跨帧保留必须复制。无包可读时允许阻塞至多 Options.IdlePollTimeout 再返回 EAGAIN，
	// 调用方必须继续容忍 EAGAIN。
	ZeroCopyReadPacketData() *RawPacket
	// Close 关闭抓包设备。
	Close()
}

// NewWire 创建抓包设备：Backend 未设置或为 auto 时按平台默认顺序降级，
// 显式指定后端时只用该后端，创建失败直接返回错误、不再回退。
// 创建前会打印该网卡的后端可用矩阵，便于在容器 / 虚拟网卡环境定位网卡名不一致或驱动不支持。
func NewWire(ctx context.Context, config *reporter_v1.Config, logger *logging.Logger, opts Options) (Wire, error) {
	if config == nil {
		return nil, errors.New("config is nil")
	}
	backend, err := opts.resolveBackend()
	if err != nil {
		return nil, errors.WithStack(err)
	}
	logger.Ctx(ctx).Infof("wire backends on %s: %s", config.Device, DescribeProbes(ProbeBackends(config.Device)))

	if backend != BackendAuto {
		ws, err := newBackendWire(backend, config, opts)
		if err != nil {
			// 显式指定后端失败即整体失败：静默回退会让要求零拷贝的部署悄悄降级为拷贝路径。
			logger.Ctx(ctx).Errorf("new %s wire on %s failed: %v", backend, config.Device, err)
			return nil, errors.WithStack(err)
		}
		return ws, nil
	}

	pWire, err := NewPlatformWire(config, opts)
	if err != nil {
		logger.Ctx(ctx).Errorf(`new platform wire failed: %v`, err)
		return NewLibpcapWire(config)
	}
	return pWire, nil
}
