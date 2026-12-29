// Package detectors 定义应用层协议推测器接口与注册表，并内置 HTTP 协议的检测、提取与组装实现。
//
// 本文解释 zhongkui 如何从原始数据包里"看懂"一次应用层会话：先基于 TCP/IP 头做被动指纹，
// 再把同一会话的多段数据重组为一次请求/响应，最终组装成可打标、可展示的业务模型。
//
// ## 协议推测器
//
// base.go 定义了三件事：
//
//   - AppProtocolDetector 接口：Detect 判断某段数据是否像该协议；Extract 从字节流中解析出协议对象；
//     Build 把解析结果与流元信息组装为目标模型。三步分离，便于按协议渐进实现。
//   - AppTailer 与 StreamMeta：StreamMeta 携带会话级元信息（TraceID、客户端/服务端地址与端口、
//     ISN、被动 TCP 指纹 PacketTCPFingerprint、时间戳），供 Build 阶段组装模型使用。
//   - 有序检测器注册表与 RegisterAppProtocolDetector：各协议在包初始化时登记，按显式优先级排序，
//     供重组器按数据特征确定性地选择检测器。
//
// 目前内置 AppHttp（HTTP/1.0、HTTP/1.1）实现（http.go）：HttpDetector.Detect 先做最小长度判断，
// 再区分请求/响应方向；Extract 用 http.ReadRequest / http.ReadResponse 解析；Build 生成
// network.HttpTransport，并回填 TCP 指纹与 HTTP 指纹。后端应用层检测器只处理明文；
// 采集侧可按本地 NSS keylog 解密 TLS 流，并把明文 TCP 报文写入 pcap，无法解密的 TLS 流
// 在采集侧直接丢弃、不会上传。另内置 AppEncrypted（encrypted.go）：未启用采集侧解密时，
// 识别到达后端的 TLS 记录头并按策略丢弃。
// 明文 h2c 由 AppH2（h2.go 及 h2_frame/h2_hpack/h2_stream）实现：连接级探测器一次解析
// 产出 0..N 条流，按前言识别、帧层解析、HPACK 解码与流表状态机成形。
//
// ## 被动 TCP 指纹从哪来
//
// 指纹能力来自 internal/pkg/huginn——一个 p0f 风格被动指纹识别的纯 Go 移植。
// 它把 p0f 签名库 p0f.fp 与本地扩展 p0f.local.fp 以内嵌方式（go:embed）加载、拼接并建立索引，
// 对外提供 AnalyzeTCPIPv4 / AnalyzeTCPIPv6 / AnalyzeHTTPRequest / AnalyzeHTTPResponse，
// 分别返回 TCPFingerprint（OS、OSQuality、Sig、MTU）与 HTTPFingerprint（Browser、Server、Language、Quality）。
//
// 指纹的原始输入是 TCP 握手包。流水线在 internal/adapter/worker/handlers/pcap/transformer.go 的
// enrichTCPFingerprint 中，仅对 SYN / SYN-ACK 包拼接网络层与传输层的原始头字节：
// IPv4 走 AnalyzeTCPIPv4、IPv6 走 AnalyzeTCPIPv6，把结果回填到 PacketTCPFingerprint，
// 随数据包模型写入 `packet_ipv4_tcps` / `packet_ipv6_tcps`。
//
// 之所以只看握手包，是因为操作系统的 TCP 栈特征（TTL、窗口大小、选项布局、MSS、各类 quirk）
// 集中在三次握手的前两个包里——它们是内核协议栈"自报家门"的独特组合，稳定且可与已知指纹库比对；
// 连接一旦建立，这些字段便不再出现。识别失败（未匹配到签名或解析失败）只记录指标，不阻断导入流水线。
//
// ## 从指纹到标签输入
//
// 组包阶段把数据包透传为 HttpTransport：TCP 指纹落入 fpTcpClientSig / fpTcpServerSig，
// HTTP 指纹落入浏览器/服务器等字段。它们既是展示信息，也是标签引擎的输入——这正是
// internal/domain/tagengine 能按"客户端/服务端指纹签名"维度做窗口统计与告警的基础。
package detectors

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/gopacket/gopacket/layers"
	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// ErrDataIncomplete 表示应用层数据尚未完整到达。
// 当 Extract 阶段发现数据不足以构成完整消息时，Detector 实现应返回此错误，
// 以通知 parse 循环等待后续数据包到达后重试，而非将流视为失败终止。
var ErrDataIncomplete = errors.New("application data incomplete, retry later")

// ErrStreamDiscarded 表示该流按策略丢弃：不产出任何业务对象，并提前释放其重组缓冲区。
// 与 ErrDataIncomplete 不同，丢弃是不可重试的终态——parse 记录指标后以正常结束返回，
// 既不上报故障，也不再等待后续数据包。
var ErrStreamDiscarded = errors.New("stream discarded by policy")

// ErrProtocolMismatch 表示探测器判定「非本协议」：多用于只按前缀命中的连接级探测器，
// 后续数据证明前缀不成立时返回，调用方应回退到下一个检测器且不记录失败指标。
// 与 ErrDataIncomplete 的区别是数据已足够判定，重试没有意义。
var ErrProtocolMismatch = errors.New("detector reported protocol mismatch")

// AppProtocol 表示应用层协议的枚举类型。
// 该类型用于标识TCP数据流中承载的应用层协议类型，支持协议识别和协议特定的数据处理。
// 在TCP流重组过程中，系统会根据数据内容自动识别协议类型，并将识别结果存储在此字段中。
type AppProtocol string

const (
	// DetectorPriorityH2 是 h2c（明文 HTTP/2）检测器的优先级，必须小于 DetectorPriorityDefault，
	// 使 h2 检测器先于 HTTP/1.x 被判定的顺序成立。
	// 后续新增 h2 检测器时以该优先级调用 RegisterAppProtocolDetectorWithPriority 注册即可，
	// 无需改动已有调用方；若不显式指定，h2 检测器会排在 http1 之后，导致 h2c 前言被误判为未知流量。
	DetectorPriorityH2 = -100
	// DetectorPriorityDefault 是缺省优先级，HTTP/1.x 等常规检测器取该值，同优先级按注册顺序稳定排序。
	DetectorPriorityDefault = 0
	// DetectorPriorityEncrypted 是未解密 TLS 记录流检测器的优先级，排在明文协议之后：
	// 只有所有明文协议都不匹配时才判定为 TLS 记录流并丢弃，避免误伤明文流。
	DetectorPriorityEncrypted = 100
)

// DetectorEntry 描述注册表中的一个应用层协议检测器条目。
type DetectorEntry struct {
	// Protocol 协议标识，即注册时使用的协议名
	Protocol AppProtocol
	// Detector 协议检测器实现
	Detector AppProtocolDetector
	// Priority 优先级，数值小者优先被尝试，同优先级按注册顺序稳定排列
	Priority int
}

var (
	// detectorMu 保护注册表，注册发生在初始化与测试期，读取发生在各流的解析协程
	detectorMu sync.RWMutex
	// detectorEntries 按注册顺序保存的检测器条目，读取时按优先级稳定排序返回快照
	detectorEntries []DetectorEntry
)

// RegisterAppProtocolDetector 以缺省优先级注册一个应用层协议推测器。
// protocol: 要注册的协议类型
// detector: 协议推测器实现
func RegisterAppProtocolDetector(protocol AppProtocol, detector AppProtocolDetector) {
	RegisterAppProtocolDetectorWithPriority(protocol, detector, DetectorPriorityDefault)
}

// RegisterAppProtocolDetectorWithPriority 以显式优先级注册一个应用层协议推测器。
// 同一协议只允许注册一次：注册表是运行期固定装配的全局表，重复注册属于装配错误，
// 直接 panic 暴露（与枚举注册表一致，避免静默覆盖导致探测器实现与预期不符）。
// priority 数值小者优先被尝试，例如 h2 检测器取 DetectorPriorityH2 以排到 http1 之前。
func RegisterAppProtocolDetectorWithPriority(protocol AppProtocol, detector AppProtocolDetector, priority int) {
	if detector == nil {
		return
	}
	detectorMu.Lock()
	defer detectorMu.Unlock()
	for i := range detectorEntries {
		if detectorEntries[i].Protocol == protocol {
			panic(fmt.Sprintf("detectors: duplicate protocol %q", protocol))
		}
	}
	detectorEntries = append(detectorEntries, DetectorEntry{
		Protocol: protocol,
		Detector: detector,
		Priority: priority,
	})
}

// LookupAppProtocolDetector 按协议名返回已注册的探测器。
// 供运行期向已注册的探测器注入依赖（如 h2 的 S3 客户端）使用：
// 注册动作只发生一次，依赖注入不得通过重复注册实现。
func LookupAppProtocolDetector(protocol AppProtocol) (AppProtocolDetector, bool) {
	detectorMu.RLock()
	defer detectorMu.RUnlock()
	for i := range detectorEntries {
		if detectorEntries[i].Protocol == protocol {
			return detectorEntries[i].Detector, true
		}
	}
	return nil, false
}

// UnregisterAppProtocolDetector 移除指定协议的检测器，未注册时无副作用。
// 主要供测试清理临时注册的检测器，避免影响同进程内的其他用例。
func UnregisterAppProtocolDetector(protocol AppProtocol) {
	detectorMu.Lock()
	defer detectorMu.Unlock()
	for i := range detectorEntries {
		if detectorEntries[i].Protocol != protocol {
			continue
		}
		detectorEntries = append(detectorEntries[:i], detectorEntries[i+1:]...)
		return
	}
}

// OrderedDetectors 返回按优先级排序后的检测器条目快照：数值小者先，同优先级保持注册顺序。
// 返回的是副本，调用方可安全遍历，不受并发注册/注销影响。
func OrderedDetectors() []DetectorEntry {
	detectorMu.RLock()
	entries := make([]DetectorEntry, len(detectorEntries))
	copy(entries, detectorEntries)
	detectorMu.RUnlock()
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].Priority < entries[j].Priority
	})
	return entries
}

// StreamMeta 描述一条已重组 TCP 流的元数据：地址、端口、ISN、被动指纹与时间戳。
type StreamMeta struct {
	// TraceID 流跟踪ID，用于关联不同数据包的元数据
	TraceID serializer.HexUUID
	// ClientAddr 客户端IP地址
	ClientAddr net.IP
	// ClientPort 客户端端口号
	ClientPort layers.TCPPort
	// ClientISN 客户端ISN
	ClientISN uint32
	// ClientFingerprint 客户端被动 TCP 指纹（pcap 阶段对 SYN 包识别，组包时透传），无指纹为 nil
	ClientFingerprint *n.PacketTCPFingerprint
	// ServerAddr 服务端IP地址
	ServerAddr net.IP
	// ServerPort 服务端端口号
	ServerPort layers.TCPPort
	// ServerISN 服务端ISN
	ServerISN uint32
	// ServerFingerprint 服务端被动 TCP 指纹（pcap 阶段对 SYN-ACK 包识别，组包时透传），无指纹为 nil
	ServerFingerprint *n.PacketTCPFingerprint
	// Timestamp 重组器第一个 syn 包的时间戳
	Timestamp time.Time
	// TimestampAt 按「方向 + 载荷偏移」查询该偏移所在 TCP 包的捕获时间，偏移越界时 ok 为 false。
	// 由 Reassembler.Meta 注入，供连接级探测器（如 h2 帧解析）在消息级别计算时序。
	TimestampAt func(c2s bool, offset uint64) (time.Time, bool)
	// Offset 返回某方向「下一个待解析字节」在该方向载荷流中的偏移，即已消费字节数。
	// 由 Reassembler.Meta 注入，供连接级探测器把帧起始位置换算成 TimestampAt 的入参。
	Offset func(c2s bool) uint64
	// IdleTimeout 连接内单流无活动超时，用于把未收口流按无响应产出。
	// 由 Reassembler.Meta 注入（取路由器的通知超时），0 表示不启用空闲冲刷。
	IdleTimeout time.Duration
}

// AppTailer 记录一条流在提取阶段消费的客户端/服务端数据量、偏移与时间戳。
type AppTailer struct {
	// ClientConsumed、ServerConsumed 分别为客户端、服务端方向已消费的字节数。
	ClientConsumed, ServerConsumed uint64
	// ClientStartPayloadOffset、ClientEndPayloadOffset 为客户端方向的起始/结束负载偏移。
	ClientStartPayloadOffset, ClientEndPayloadOffset uint64
	// ClientStartTimestamp、ClientEndTimestamp 为客户端方向的起始/结束时间戳。
	ClientStartTimestamp, ClientEndTimestamp time.Time
	// ServerStartPayloadOffset、ServerEndPayloadOffset 为服务端方向的起始/结束负载偏移。
	ServerStartPayloadOffset, ServerEndPayloadOffset uint64
	// ServerStartTimestamp、ServerEndTimestamp 为服务端方向的起始/结束时间戳。
	ServerStartTimestamp, ServerEndTimestamp time.Time
	// ClientValid、ServerValid 表示该方向起止时间戳能否可靠定位到具体 TCP 包。
	// 写侧刚把数据刷入缓冲区、载荷边界记账尚未追加时可能无法定位，此时为 false，
	// 消费方应把基于时间戳派生的延迟标记为未知，而不是当作 0 使用。
	ClientValid, ServerValid bool
}

// BuildTailer 是构建 AppTailer 的回调，供组装阶段取用流的消费偏移信息。
type BuildTailer func(ctx context.Context) (tailer *AppTailer, err error)

// AppProtocolDetector 应用层协议推测器接口。
// 用于推测数据包中的应用层协议类型，并判断数据是否完整。
type AppProtocolDetector interface {
	// Detect 判断当前方向的数据是否匹配本协议。
	Detect(
		ctx context.Context,
		peek []byte,
		c2s bool,
	) (ok bool, err error)

	// Extract 从双向缓冲区中提取完整的请求与响应对象。
	Extract(
		ctx context.Context,
		clientReader, serverReader *bufio.Reader,
	) (clientPayload, serverPayload any, err error)

	// Build 将提取到的请求/响应组装为应用层对象。
	Build(
		ctx context.Context,
		baseMeta *n.BaseMeta,
		streamMeta *StreamMeta,
		streamIndex uint32,
		clientPayload, serverPayload any,
		buildTailer BuildTailer,
	) (app any, err error)
}

// BatchItem 表示连接级探测器一次批量产出中的一条已完成消息。
type BatchItem struct {
	// ClientPayload 客户端方向的载荷，具体类型由探测器自行约定
	ClientPayload any
	// ServerPayload 服务端方向的载荷，具体类型由探测器自行约定
	ServerPayload any
}

// ConnectionDetector 是连接级应用层探测器接口，供「一条连接承载多条消息」的协议实现
// （如 HTTP/2 的流表）使用。
//
// 语义：一次 ExtractBatch 调用可返回 0..N 条已完成消息；本次未完成的数据由探测器自身
// 或共享的 bufio.Reader 保留，等待后续数据到达后再次调用。返回空批次且 error 为 nil
// 表示「本次没有新消息」，调用方不得据此判断流已结束。
// 实现该接口的检测器仍须实现 AppProtocolDetector 的 Detect；命中后重组器走批量提取，
// 不再调用 AppProtocolDetector.Extract 这条单条路径。
type ConnectionDetector interface {
	// ExtractBatch 从双向缓冲区中尽可能多地提取已完成的消息，返回 0..N 条。
	ExtractBatch(
		ctx context.Context,
		clientReader, serverReader *bufio.Reader,
	) (items []BatchItem, err error)
}

// ConnectionSessionFactory 由需要「每流私有状态」的连接级探测器实现（如 h2 的流表）。
//
// 检测器实例在注册表中全局共享，不能持有单流状态，因此需要私有状态的探测器把状态放进
// NewSession 返回的会话里：重组器在首次命中后创建会话并粘性复用，后续信号不再重复 Detect，
// 会话随该 TCP 流的生命周期结束而释放。
type ConnectionSessionFactory interface {
	// NewSession 为一条新的 TCP 流创建解析会话；meta 携带该流的时序查询闭包。
	NewSession(
		clientReader, serverReader *bufio.Reader,
		meta *StreamMeta,
	) ConnectionDetector
}

// FlushReason 表示连接级会话「强制收口未完成流」的原因，用于指标分流与日志归因。
type FlushReason string

const (
	// FlushReasonIdle 单流在连接内超过空闲超时仍无活动。
	FlushReasonIdle FlushReason = "idle"
	// FlushReasonEOF 连接结束（重组器的信号通道被关闭）。
	FlushReasonEOF FlushReason = "eof"
	// FlushReasonDegraded 连接降级（如 h2 的 HPACK 解码失败或帧结构非法）。
	FlushReasonDegraded FlushReason = "degraded"
)

// ConnectionFlusher 由连接级会话实现（可选）：把仍未收口的流按当前解析状态强制收口并返回批次。
//
// 重组器在流结束（信号通道关闭）或连接降级时调用本方法，使「只收到请求侧、响应永不结束」
// 的流以无响应（响应状态码为 0、响应侧未 END_STREAM、时序无效）产出一行，而不是被永久丢弃。
// 实现只能使用内存中的流状态与已记录的时间戳，不得再读取 bufio.Reader 或环形缓冲区：
// 调用发生时该流的缓冲区可能已被关闭。
type ConnectionFlusher interface {
	// Flush 收口所有仍未完成的流并返回本次批次，允许返回空批次。
	Flush(ctx context.Context) []BatchItem
}

// ConnectionIdleFlushReporter 由支持空闲超时冲刷的连接级会话实现（可选）。
// 会话在批量提取内部自发收口未收口流时，调用方无法从批次中区分其触发原因，
// 因此由会话报告累计数量，调用方按调用差分后累加对应原因的指标。
type ConnectionIdleFlushReporter interface {
	// IdleFlushed 返回会话生命周期内累计因空闲超时收口的流数量。
	IdleFlushed() int
}

// ConnectionRefusedStreamReporter 由会因内部容量上限拒绝流的连接级会话实现（可选）。
// 被拒绝的流不产出任何业务对象，调用方按累计值差分导出指标，用于量化高并发下的丢行。
type ConnectionRefusedStreamReporter interface {
	// RefusedStreams 返回会话生命周期内累计因并发流上限被拒绝的流数量。
	RefusedStreams() int
}
