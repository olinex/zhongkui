// h2.go 实现明文 HTTP/2（h2c）连接级探测器的协议入口与连接会话 h2Conn 的全部方法。
//
// 解析分层：
//
//   - h2_frame.go：9 字节帧头、帧载荷剥壳（填充/优先级）与各控制帧字段解析，以及按方向累计的
//     帧读取与捕获时间查询；
//   - h2_hpack.go：HEADERS 与 CONTINUATION 的头块拼接、HPACK 解码、伪头映射与有序头列表；
//   - h2_stream.go：流状态 h2Stream 及其状态推进方法（帧计数与时序、正文追加、END_STREAM 标记）；
//   - h2_upgrade.go：h2c 升级请求的识别与解析；
//   - 本文件：前言与升级交换的消费、会话创建、批量提取主循环、帧分发与流表状态机、
//     资源上限与 Build 边界。
//
// 探测器实例本身无状态：检测器注册表为全局共享，单流状态放在 NewSession 创建的 h2Conn
// 会话里；会话由重组器的「连接级探测器粘性选择」复用，一条 TCP 流一个会话。
package detectors

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/textproto"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gopacket/gopacket/layers"
	"gorm.io/datatypes"
	"zhongkuisec.com/zhongkui/internal/models"
	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errgroupx"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

const (
	// AppH2 表示明文 HTTP/2（h2c）协议，包含 prior-knowledge 与 HTTP/1.1 Upgrade 两种入口。
	// 后端只解析明文 h2c；明文可以来自 TLS 终结侧回源链路，也可以由采集侧按本地
	// NSS keylog 解密 TLS 流后写入 pcap。h2c 常见于服务网格、gRPC 等显式启用场景。
	AppH2 AppProtocol = "http2"
	// h2Preface 是 HTTP/2 连接前言（RFC 9113 §3.4）：客户端在连接建立后立即发送，服务端不回送。
	h2Preface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
	// h2PrefaceLength 是连接前言的字节长度。
	h2PrefaceLength = len(h2Preface)

	// h2DefaultMaxFrameSize 是尚未收到对端 SETTINGS_MAX_FRAME_SIZE 时的帧长度上限（RFC 9113 §4.2）。
	h2DefaultMaxFrameSize uint32 = 16384
	// h2MinMaxFrameSize 是 SETTINGS_MAX_FRAME_SIZE 允许的最小值。
	h2MinMaxFrameSize uint32 = 16384
	// h2MaxMaxFrameSize 是 SETTINGS_MAX_FRAME_SIZE 允许的最大值。
	h2MaxMaxFrameSize uint32 = 16777215
	// h2DefaultHeaderTableSize 是 HPACK 动态表尺寸的协议缺省值。
	h2DefaultHeaderTableSize uint32 = 4096
	// h2DefaultMaxStreamBody 是单流单方向正文缓冲上限的默认值（8 MiB）。
	h2DefaultMaxStreamBody uint64 = 8 << 20
	// h2DefaultMaxConcurrentStreams 是单连接并发未完成流上限的默认值。
	h2DefaultMaxConcurrentStreams = 256
)

// ErrH2ParseError 表示 h2 连接已降级：出现 HPACK 解码失败或非法帧结构，整条连接不再产出新流。
// 该哨兵出现在 h2 解析错误链上，供重组器累加 h2 解析错误指标；错误链同时携带
// ErrStreamDiscarded，使解析循环按「提前释放」处理该连接（不视为故障）。
var ErrH2ParseError = errors.New("http2 connection degraded")

// h2ParseError 是 h2 降级的具体错误，同时携带 ErrH2ParseError（指标分流）与
// ErrStreamDiscarded（提前释放语义）。
type h2ParseError struct {
	// cause 降级原因，可能为空
	cause error
}

// Error 返回降级原因文本。
func (e *h2ParseError) Error() string {
	if e.cause == nil {
		return ErrH2ParseError.Error()
	}
	return fmt.Sprintf("%s: %v", ErrH2ParseError.Error(), e.cause)
}

// Unwrap 返回错误链：既匹配 h2 解析错误哨兵，也匹配流丢弃哨兵。
func (e *h2ParseError) Unwrap() []error {
	if e.cause == nil {
		return []error{ErrH2ParseError, ErrStreamDiscarded}
	}
	return []error{ErrH2ParseError, ErrStreamDiscarded, e.cause}
}

// newH2ParseError 构造一次 h2 降级错误。
func newH2ParseError(cause error) error {
	return &h2ParseError{cause: cause}
}

// H2Limits 描述 h2 解析器的资源上限，零值字段在构造时取默认值。
type H2Limits struct {
	// MaxStreamBody 单流单方向的正文缓冲上限，超限后该方向正文不再累积（长度仍继续计数），默认 8 MiB。
	MaxStreamBody uint64
	// MaxConcurrentStreams 单连接并发未完成流上限，超限的新流立即标记 RST 且不产出，默认 256。
	MaxConcurrentStreams int
	// MaxFrameSize 帧长度上限的缺省值，默认 16384；收到对端 SETTINGS_MAX_FRAME_SIZE 后按设置调整。
	MaxFrameSize uint32
}

// withDefaults 返回补齐默认值后的资源上限副本。
func (l H2Limits) withDefaults() H2Limits {
	if l.MaxStreamBody == 0 {
		l.MaxStreamBody = h2DefaultMaxStreamBody
	}
	if l.MaxConcurrentStreams <= 0 {
		l.MaxConcurrentStreams = h2DefaultMaxConcurrentStreams
	}
	if l.MaxFrameSize == 0 {
		l.MaxFrameSize = h2DefaultMaxFrameSize
	}
	return l
}

// H2Header 表示一条 h2 头或尾字段，保留到达顺序与同名重复项。
type H2Header struct {
	// Name 字段名（小写，h2 规定头名必须为小写）
	Name string
	// Value 字段值
	Value string
}

// H2StreamPayload 是一条 h2 流的中间解析结果：一条流一个，请求与响应合并其中。
//
// 该类型是解析器与落库层之间的阶段性载荷：由 payloadOf 产出，随后由 Build 逐字段
// 搬运为落库模型 network.Http2Transport。
type H2StreamPayload struct {
	// StreamID 流标识
	StreamID uint32
	// ParentStreamID 服务端推送流的父流标识，非推送流为 0
	ParentStreamID uint32
	// IsPush 是否为 PUSH_PROMISE 创建的推送流
	IsPush bool
	// Weight PRIORITY 帧记录的权重
	Weight uint8
	// Exclusive PRIORITY 帧记录的是否独占
	Exclusive bool
	// ReqEndStream 请求侧是否以 END_STREAM 结束
	ReqEndStream bool
	// RspEndStream 响应侧是否以 END_STREAM 结束
	RspEndStream bool
	// RstStreamReceived 是否收到过 RST_STREAM
	RstStreamReceived bool
	// RstErrorCode RST_STREAM 携带的错误码
	RstErrorCode uint32
	// GoAwayReceived 连接上是否收到过 GOAWAY
	GoAwayReceived bool
	// GoAwayLastStreamID GOAWAY 携带的最后处理流标识
	GoAwayLastStreamID uint32
	// GoAwayErrorCode GOAWAY 携带的错误码
	GoAwayErrorCode uint32
	// Method 请求方法（:method 伪头）
	Method string
	// Scheme 请求协议（:scheme 伪头）
	Scheme string
	// Authority 请求权威（:authority 伪头，等价于 h1 的 Host）
	Authority string
	// Path 请求路径（:path 伪头去掉查询串的部分）
	Path string
	// URL 重建后的完整 URL
	URL string
	// Queries 查询参数 JSON（同名参数以数组表达，与 h1 口径一致）
	Queries string
	// FileExt 路径末段文件扩展名（小写、不含点号），非文件资源为空
	FileExt string
	// ReqHeaders 请求头（有序，保留重复）
	ReqHeaders []H2Header
	// ReqTrailers 请求尾（有序，保留重复）
	ReqTrailers []H2Header
	// RspHeaders 响应头（有序，保留重复）
	RspHeaders []H2Header
	// RspTrailers 响应尾（有序，保留重复）
	RspTrailers []H2Header
	// RspStatusCode 响应状态码（:status 伪头），无响应为 0
	RspStatusCode uint32
	// ReqBody 请求正文（超限时仅保留前 N 字节前缀）
	ReqBody []byte
	// ReqBodyLength 请求正文真实长度（超限后仍继续累计）
	ReqBodyLength uint64
	// ReqBodyTruncated 请求正文是否因超过单流上限被截断
	ReqBodyTruncated bool
	// RspBody 响应正文（超限时仅保留前 N 字节前缀）
	RspBody []byte
	// RspBodyLength 响应正文真实长度（超限后仍继续累计）
	RspBodyLength uint64
	// RspBodyTruncated 响应正文是否因超过单流上限被截断
	RspBodyTruncated bool
	// FrameCount 该流相关的帧总数（两个方向合计）
	FrameCount int
	// DataFrameCount 该流相关的 DATA 帧数（两个方向合计）
	DataFrameCount int
	// HeaderBlockCount 该流收到的头块数量（含 CONTINUATION 补齐的块）
	HeaderBlockCount int
	// ClientSettings 客户端 SETTINGS 摘要，键为参数名、值为原始取值序列
	ClientSettings map[string][]uint32
	// ServerSettings 服务端 SETTINGS 摘要，键为参数名、值为原始取值序列
	ServerSettings map[string][]uint32
	// ReqStart 请求首帧的捕获时间
	ReqStart time.Time
	// ReqEnd 请求侧末帧的捕获时间
	ReqEnd time.Time
	// RspStart 响应首帧的捕获时间
	RspStart time.Time
	// RspEnd 响应侧末帧的捕获时间
	RspEnd time.Time
	// TimingValid 四个时间戳是否都可用
	TimingValid bool
}

// 编译期断言：确保 h2 探测器同时实现单条与连接级探测接口
var (
	_ AppProtocolDetector         = (*H2Detector)(nil)
	_ ConnectionSessionFactory    = (*H2Detector)(nil)
	_ ConnectionDetector          = (*h2Conn)(nil)
	_ ConnectionFlusher           = (*h2Conn)(nil)
	_ ConnectionIdleFlushReporter = (*h2Conn)(nil)
)

// init 以 h2c 专用优先级注册 h2 探测器，保证排在 HTTP/1.x 之前判定。
func init() {
	RegisterAppProtocolDetectorWithPriority(AppH2, NewH2Detector(), DetectorPriorityH2)
}

// H2Detector 是明文 HTTP/2 连接级探测器。
// 实例无状态（仅携带资源上限与 S3 客户端），单流解析状态由 NewSession 返回的会话持有。
type H2Detector struct {
	// limits 资源上限
	limits H2Limits
	// client S3 客户端，用于正文内容的存储与去重；为空时跳过正文上传并标记 skipped。
	// 检测器在包初始化时注册、运行期只读，客户端由流水线启动阶段经 SetObjectClient 注入，
	// 因此用原子指针保证注入与并发解析之间的可见性。
	client atomic.Pointer[s3.S3Client]
}

// NewH2Detector 以缺省资源上限创建 h2 探测器，正文不落 S3。
// 该形式供包初始化注册使用：检测器注册表是全局共享的，此时尚未注入 S3 客户端；
// 流水线启动后会调用 SetObjectClient 注入真实客户端，不重复注册探测器。
func NewH2Detector() *H2Detector {
	return &H2Detector{limits: H2Limits{}.withDefaults()}
}

// NewH2DetectorWithLimits 以显式资源上限创建 h2 探测器，零值字段回落到默认值，正文不落 S3。
func NewH2DetectorWithLimits(limits H2Limits) *H2Detector {
	return &H2Detector{limits: limits.withDefaults()}
}

// SetObjectClient 注入正文落库使用的 S3 客户端。
// 探测器注册唯一且发生在包初始化，流水线只能通过本方法注入依赖，
// 不得以重复注册的方式替换探测器实例。
func (d *H2Detector) SetObjectClient(client *s3.S3Client) {
	d.client.Store(client)
}

// Detect 判断当前方向的数据是否可能为 h2 连接：peek 是连接前言的严格前缀，
// 或是一个 HTTP/1.1 Upgrade: h2c 升级请求（101 之后切换为 h2）即命中。
// 前言分片到达时（peek 短于 24 字节且与前言前缀一致）同样判定命中，
// 由 ExtractBatch 返回 ErrDataIncomplete 等待后续数据，避免误判为非 h2。
// 服务端方向没有前言，此时通常不命中；连接级探测器只要任一方向命中即可进入提取。
func (d *H2Detector) Detect(ctx context.Context, peek []byte, c2s bool) (ok bool, err error) {
	return h2MatchPreface(peek) || h2MatchUpgradeRequest(peek), nil
}

// Extract 恒返回错误：h2 必须走连接级批量提取（ExtractBatch），单条路径不可达。
func (d *H2Detector) Extract(
	ctx context.Context,
	clientReader, serverReader *bufio.Reader,
) (clientPayload, serverPayload any, err error) {
	return nil, nil, errors.New("http2 detector requires connection batch extraction")
}

// NewSession 为一条新的 TCP 流创建 h2 解析会话。
// 会话持有该连接私有的前言状态、双向帧读取状态、HPACK 解码器与流表，
// 之后该流的所有信号都复用同一会话，不再重复 Detect。
func (d *H2Detector) NewSession(
	clientReader, serverReader *bufio.Reader,
	meta *StreamMeta,
) ConnectionDetector {
	return newH2Conn(d.limits, meta)
}

// Build 把 h2 中间载荷组装为落库模型 network.Http2Transport。
//
// 一条 TCP 流上的多条 h2 流各自调用一次 Build，streamIndex 逐条递增（仅记录在解析侧，
// h2 表不存 stream_index 列）；时序取载荷携带的帧级时间戳，不使用流级 tailer 窗口——
// 一次批量产出多条流时，tailer 窗口覆盖的是整批数据，按它计算会把同一窗口写进每一行。
// buildTailer 与 serverPayload 为接口约定参数，h2 不使用。
func (d *H2Detector) Build(
	ctx context.Context,
	baseMeta *n.BaseMeta,
	streamMeta *StreamMeta,
	streamIndex uint32,
	clientPayload, serverPayload any,
	buildTailer BuildTailer,
) (app any, err error) {
	if baseMeta == nil {
		return nil, errors.New("meta is nil")
	}
	payload, ok := clientPayload.(*H2StreamPayload)
	if !ok {
		return nil, errors.New("h2 clientPayload is not *H2StreamPayload")
	}
	return newH2Transport(ctx, d.client.Load(), baseMeta, streamMeta, payload)
}

// newH2Transport 把一条已收口的 h2 流与流元信息组装为落库模型。
// 两侧正文并行写入 S3（内容寻址去重），API 归属与标签保持零值，
// 分别由后续的 API 识别阶段与标签识别阶段回填，与 h1 行的处理时序一致。
func newH2Transport(
	ctx context.Context,
	client *s3.S3Client,
	baseMeta *n.BaseMeta,
	streamMeta *StreamMeta,
	payload *H2StreamPayload,
) (*n.Http2Transport, error) {
	conn := n.Http2Connection{
		ClientIP:    serializer.IPAddr(streamMeta.ClientAddr),
		ClientPort:  streamMeta.ClientPort,
		ClientISN:   streamMeta.ClientISN,
		ServerIP:    serializer.IPAddr(streamMeta.ServerAddr),
		ServerPort:  streamMeta.ServerPort,
		ServerISN:   streamMeta.ServerISN,
		TCPStreamID: n.TCPStreamID(streamMeta.ClientAddr, streamMeta.ServerAddr, streamMeta.ClientPort, streamMeta.ServerPort),
	}
	if streamMeta.ClientAddr.To4() != nil {
		conn.IPVersion = layers.IPProtocolIPv4
	} else {
		conn.IPVersion = layers.IPProtocolIPv6
	}
	var reqBody *n.Http2RequestBody
	var rspBody *n.Http2ResponseBody
	wg, ctx := errgroupx.WithContext(ctx)
	wg.GoNamed("req-body", func() error {
		info, berr := n.NewHttp2RequestBody(
			ctx, client, payload.ReqBody, int64(payload.ReqBodyLength), payload.ReqBodyTruncated, baseMeta.Tenant,
		)
		if berr != nil {
			return errors.WithStack(berr)
		}
		reqBody = info
		return nil
	})
	wg.GoNamed("rsp-body", func() error {
		info, berr := n.NewHttp2ResponseBody(
			ctx, client, payload.RspBody, int64(payload.RspBodyLength), payload.RspBodyTruncated, baseMeta.Tenant,
		)
		if berr != nil {
			return errors.WithStack(berr)
		}
		rspBody = info
		return nil
	})
	if err := wg.Wait(); err != nil {
		return nil, errors.WithStack(err)
	}
	return &n.Http2Transport{
		// 行详情接口依赖非空的全局唯一 ID，构造时即生成
		RowMeta: n.RowMeta{
			ID: serializer.NewHexUUIDv4(),
		},
		BaseMeta: *baseMeta,
		TimestampMeta: n.TimestampMeta{
			Timestamp: streamMeta.Timestamp,
			CreatedAt: time.Now(),
		},
		TraceMeta: n.TraceMeta{
			TraceID: streamMeta.TraceID,
		},
		Http2Connection: conn,
		Http2Stream: n.Http2Stream{
			StreamID:           payload.StreamID,
			ParentStreamID:     payload.ParentStreamID,
			IsPush:             payload.IsPush,
			Weight:             payload.Weight,
			Exclusive:          payload.Exclusive,
			ReqEndStream:       payload.ReqEndStream,
			RspEndStream:       payload.RspEndStream,
			RstErrorCode:       payload.RstErrorCode,
			GoAwayLastStreamID: payload.GoAwayLastStreamID,
			GoAwayErrorCode:    payload.GoAwayErrorCode,
		},
		Http2Request: n.Http2Request{
			Method:           models.HTTPMethod(payload.Method),
			Scheme:           payload.Scheme,
			Authority:        payload.Authority,
			Path:             payload.Path,
			URL:              payload.URL,
			Queries:          datatypes.JSON(payload.Queries),
			FileExt:          payload.FileExt,
			ReqHeaders:       n.NewHttp2Headers(h2HeaderMap(payload.ReqHeaders)),
			ReqTrailers:      n.NewHttp2Headers(h2HeaderMap(payload.ReqTrailers)),
			Http2RequestBody: *reqBody,
		},
		Http2Response: n.Http2Response{
			RspStatusCode:     uint16(min(payload.RspStatusCode, 0xffff)),
			RspHeaders:        n.NewHttp2Headers(h2HeaderMap(payload.RspHeaders)),
			RspTrailers:       n.NewHttp2Headers(h2HeaderMap(payload.RspTrailers)),
			Http2ResponseBody: *rspBody,
		},
		Http2Timing: n.NewHttp2Timing(
			h2TimingFallback(payload.ReqStart, streamMeta.Timestamp),
			h2TimingFallback(payload.ReqEnd, streamMeta.Timestamp),
			h2TimingFallback(payload.RspStart, streamMeta.Timestamp),
			h2TimingFallback(payload.RspEnd, streamMeta.Timestamp),
			payload.TimingValid,
		),
		Http2FrameStats: n.Http2FrameStats{
			FrameCount:       uint32(max(payload.FrameCount, 0)),
			DataFrameCount:   uint32(max(payload.DataFrameCount, 0)),
			HeaderBlockCount: uint32(max(payload.HeaderBlockCount, 0)),
			ClientSettings:   n.NewHttp2Settings(payload.ClientSettings),
			ServerSettings:   n.NewHttp2Settings(payload.ServerSettings),
		},
		TcpFingerprint:  buildTcpFingerprint(streamMeta),
		HttpFingerprint: buildH2HttpFingerprint(streamMeta, payload),
	}, nil
}

// buildH2HttpFingerprint 由 h2 有序头块重建等价 h1 的原始头字节并复用 HTTP 指纹分析。
// h2 头名在协议层固定小写，重建时按 HTTP/1.1 规范大小写规范化（如 user-agent → User-Agent），
// 使 huginn 的签名匹配与 h1 口径一致；:authority 映射为 Host 头，其余伪头不进入头块。
func buildH2HttpFingerprint(streamMeta *StreamMeta, payload *H2StreamPayload) n.HttpFingerprint {
	return analyzeHttpFingerprint(streamMeta, h2RawRequestHeaders(payload), h2RawResponseHeaders(payload))
}

// h2RawRequestHeaders 把 h2 请求头重建为 HTTP/1.1 请求头字节（含请求行与 Host）。
// 请求方法不在 HTTP/1.x 白名单或缺少方法时返回 nil，由调用方保持指纹零值。
func h2RawRequestHeaders(payload *H2StreamPayload) []byte {
	if payload.Method == "" {
		return nil
	}
	path := payload.Path
	if path == "" {
		path = "/"
	}
	var buf bytes.Buffer
	buf.WriteString(payload.Method)
	buf.WriteByte(' ')
	buf.WriteString(path)
	buf.WriteString(" HTTP/1.1\r\n")
	if payload.Authority != "" {
		buf.WriteString("Host: ")
		buf.WriteString(payload.Authority)
		buf.WriteString("\r\n")
	}
	for _, header := range payload.ReqHeaders {
		if strings.HasPrefix(header.Name, ":") {
			continue
		}
		buf.WriteString(textproto.CanonicalMIMEHeaderKey(header.Name))
		buf.WriteString(": ")
		buf.WriteString(header.Value)
		buf.WriteString("\r\n")
	}
	buf.WriteString("\r\n")
	return buf.Bytes()
}

// h2RawResponseHeaders 把 h2 响应头重建为 HTTP/1.1 响应头字节（含状态行）。
// 状态码缺失或非法时返回 nil，由调用方保持指纹零值。
func h2RawResponseHeaders(payload *H2StreamPayload) []byte {
	if payload.RspStatusCode < 100 || payload.RspStatusCode > 999 {
		return nil
	}
	text := http.StatusText(int(payload.RspStatusCode))
	if text == "" {
		text = "Status"
	}
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "HTTP/1.1 %d %s\r\n", payload.RspStatusCode, text)
	for _, header := range payload.RspHeaders {
		if strings.HasPrefix(header.Name, ":") {
			continue
		}
		buf.WriteString(textproto.CanonicalMIMEHeaderKey(header.Name))
		buf.WriteString(": ")
		buf.WriteString(header.Value)
		buf.WriteString("\r\n")
	}
	buf.WriteString("\r\n")
	return buf.Bytes()
}

// h2TimingFallback 在帧级时间戳缺失时回退到流起始时间。
// DateTime64(6) 不接受 Go 零值时间（0001-01-01 越界，会让整批写入失败），
// 而「耗时不可用」已由 TimingValid 单独表达，无需再用零值时间表达一次。
func h2TimingFallback(at, streamStart time.Time) time.Time {
	if at.IsZero() {
		return streamStart
	}
	return at
}

// h2HeaderMap 把 h2 头/尾列表转换为落库用的「名称 → 取值数组」映射：
// 同名头按到达顺序折叠进同一数组，不同名称之间的先后不再保留（落库口径为字典）。
func h2HeaderMap(headers []H2Header) map[string][]string {
	if len(headers) == 0 {
		return nil
	}
	result := make(map[string][]string, len(headers))
	for _, header := range headers {
		result[header.Name] = append(result[header.Name], header.Value)
	}
	return result
}

// h2MatchPreface 判断 peek 是否与连接前言一致或为其严格前缀。
// peek 为空、或首字节起就与前言不一致时返回 false。
func h2MatchPreface(peek []byte) bool {
	if len(peek) == 0 {
		return false
	}
	n := len(peek)
	if n > h2PrefaceLength {
		n = h2PrefaceLength
	}
	return string(peek[:n]) == h2Preface[:n]
}

// h2Conn 是一条 h2 连接的解析会话：持有前言状态、双向帧读取状态、HPACK 解码器、
// 流表与资源计数。一个实例只服务一条 TCP 流，只在解析协程内使用。
type h2Conn struct {
	// limits 资源上限
	limits H2Limits
	// meta 所属流的元数据，提供帧偏移与捕获时间查询闭包
	meta *StreamMeta
	// preludeDone 连接前言是否已消费
	preludeDone bool
	// upgradeDone HTTP/1.1 Upgrade 交换是否已消费（stream 1 已由升级请求建立）
	upgradeDone bool
	// degraded 连接是否已降级（HPACK 失败或帧结构非法）
	degraded bool
	// degradeCause 降级原因，仅用于错误信息
	degradeCause error
	// dirs 两个方向的帧读取与 HPACK 状态：下标 0 为客户端→服务端，1 为服务端→客户端
	dirs [2]h2Dir
	// clientSettings 客户端 SETTINGS 摘要
	clientSettings map[string][]uint32
	// serverSettings 服务端 SETTINGS 摘要
	serverSettings map[string][]uint32
	// streams 流表，键为流标识
	streams map[uint32]*h2Stream
	// refused 因并发流上限被拒绝的流标识及对应错误码，用于忽略其后续帧
	refused map[uint32]uint32
	// priorities 建流之前收到的 PRIORITY 参数，建流时回填
	priorities map[uint32]h2Priority
	// activeStreams 尚未收口的流数量
	activeStreams int
	// idleTimeout 单流无活动超时，<=0 表示不启用空闲冲刷
	idleTimeout time.Duration
	// now 连接内已观察到的最新帧时间（两个方向的首/末字节捕获时间取最大值），
	// 用于判定某条流是否已空闲超时；时间戳不可用时保持零值
	now time.Time
	// idleFlushed 累计因空闲超时收口的流数量，由重组器差分后累加指标
	idleFlushed int
	// refusedStreams 累计因并发流上限被拒绝的流数量，由重组器差分后累加指标
	refusedStreams int
	// emitted 本次调用中已收口、待返回的流（按收口顺序）
	emitted []*h2Stream
	// goawayReceived 是否收到过 GOAWAY
	goawayReceived bool
	// goawayLastStreamID GOAWAY 携带的最后处理流标识
	goawayLastStreamID uint32
	// goawayErrorCode GOAWAY 携带的错误码
	goawayErrorCode uint32
	// frameCount 连接级帧计数（含未知类型）
	frameCount int
	// unknownFrameCount 未知类型帧计数（仅记数、跳过）
	unknownFrameCount int
}

// newH2Conn 创建一条连接的解析会话，两个方向的帧长度上限与 HPACK 表尺寸取协议缺省值。
// 单流空闲超时取自 StreamMeta.IdleTimeout，为零时不启用空闲冲刷。
func newH2Conn(limits H2Limits, meta *StreamMeta) *h2Conn {
	conn := &h2Conn{
		limits:         limits,
		meta:           meta,
		clientSettings: make(map[string][]uint32),
		serverSettings: make(map[string][]uint32),
		streams:        make(map[uint32]*h2Stream),
		refused:        make(map[uint32]uint32),
		priorities:     make(map[uint32]h2Priority),
	}
	if meta != nil {
		conn.idleTimeout = meta.IdleTimeout
	}
	for idx := range conn.dirs {
		conn.dirs[idx] = newH2Dir(limits.MaxFrameSize)
	}
	return conn
}

// ExtractBatch 实现 ConnectionDetector：消费本次已到达的字节，返回 0..N 条已收口流。
//
// 返回语义：
//   - 前言不足：ErrDataIncomplete（等待后续数据）
//   - 前言不匹配：ErrProtocolMismatch（不消费数据，重组器回退到下一个检测器）
//   - 正常：已完成流组成的批次，允许为空；空闲超时的未收口流也按无响应随批次产出
//   - 已降级：先返回本次已收口的流，之后返回携带 ErrStreamDiscarded 的 h2 解析错误
func (c *h2Conn) ExtractBatch(ctx context.Context, clientReader, serverReader *bufio.Reader) ([]BatchItem, error) {
	if c.degraded {
		return nil, newH2ParseError(c.degradeCause)
	}
	if !c.preludeDone {
		// 非 prior-knowledge 连接：先尝试 h2c Upgrade（HTTP/1.1 请求 + 101）。
		// 升级交换只有在 101 确认后才消费，被拒绝时返回 ErrProtocolMismatch 交由 HTTP/1 处理。
		if !c.upgradeDone && !c.h2PrefaceStarted(clientReader) {
			done, err := c.consumeUpgrade(clientReader, serverReader)
			if err != nil {
				return nil, err
			}
			if !done {
				return nil, ErrDataIncomplete
			}
			c.upgradeDone = true
		}
		done, err := c.consumePreface(clientReader)
		if err != nil {
			return nil, err
		}
		if !done {
			// 升级交换已消费（stream 1 已建）时不能用 ErrDataIncomplete：
			// 重组器会按「数据不足」重建会话，丢掉已消费的字节与已建流。
			// 这里返回空批次让粘性会话先建立，下一次信号继续消费前言。
			if c.upgradeDone {
				return nil, nil
			}
			return nil, ErrDataIncomplete
		}
		c.preludeDone = true
	}
	readers := [2]*bufio.Reader{clientReader, serverReader}
	for idx := range readers {
		if err := c.drain(readers[idx], idx == 0); err != nil {
			// 降级前把另一方向已到达的完整帧也解析掉，让已完成流随本批次一起产出；
			// 两个方向的 HPACK 状态互相独立，另一方向的解码不受影响
			otherIdx := 1 - idx
			_ = c.drain(readers[otherIdx], otherIdx == 0)
			if items := c.drainEmitted(); len(items) > 0 {
				_ = c.degrade(err)
				return items, nil
			}
			return nil, c.degrade(err)
		}
	}
	// 两个方向都解析完后，把「已解析出头但响应始终未结束」且空闲超时的流按无响应收口
	c.flushIdle()
	return c.drainEmitted(), nil
}

// h2PrefaceStarted 判断客户端方向是否已经以连接前言开头。
// 前言分片到达时前一半字节已被 consumePreface 移入会话缓冲，此时 bufio 中只剩后半段，
// 必须结合 pending 判定，否则会被误认为非 preface 连接而去尝试 Upgrade。
func (c *h2Conn) h2PrefaceStarted(reader *bufio.Reader) bool {
	if pending := c.dirs[h2DirIndex(true)].pending; len(pending) > 0 {
		return h2MatchPreface(pending)
	}
	return h2MatchPreface(h2PeekBuffered(reader))
}

// consumePreface 判定并消费 24 字节连接前言。
// 不足 24 字节时按前缀判定：与前言前缀一致返回 done=false（等待后续数据），
// 不一致返回 ErrProtocolMismatch；只有完整命中才从缓冲中移除，保证误判时数据不被吞掉。
func (c *h2Conn) consumePreface(reader *bufio.Reader) (done bool, err error) {
	dir := &c.dirs[h2DirIndex(true)]
	dir.fill(reader, h2PrefaceLength)
	if len(dir.pending) == 0 {
		return false, nil
	}
	matched := min(len(dir.pending), h2PrefaceLength)
	if string(dir.pending[:matched]) != h2Preface[:matched] {
		return false, ErrProtocolMismatch
	}
	if len(dir.pending) < h2PrefaceLength {
		return false, nil
	}
	dir.pending = append(dir.pending[:0], dir.pending[h2PrefaceLength:]...)
	return true, nil
}

// consumeUpgrade 判定并消费一次 h2c 升级交换，成功时创建 stream 1。
//
// 返回语义与前言消费一致：
//   - (false, nil)：升级交换尚未收齐，等待后续数据（未消费任何字节）
//   - ErrProtocolMismatch：不是合法升级（未消费任何字节，重组器回退到 HTTP/1）
//   - (true, nil)：已消费 h1 请求与 101 响应，stream 1 已建好
func (c *h2Conn) consumeUpgrade(clientReader, serverReader *bufio.Reader) (bool, error) {
	requestHeader, err := h2PeekHeaderBlock(clientReader)
	if err != nil {
		return false, err
	}
	if requestHeader == nil {
		return false, nil
	}
	request, ok, err := h2ParseUpgradeRequest(requestHeader)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, ErrProtocolMismatch
	}
	need := request.headerLen + int(request.contentLength)
	clientData := h2PeekBuffered(clientReader)
	if len(clientData) < need {
		return false, nil
	}

	responseHeader, err := h2PeekHeaderBlock(serverReader)
	if err != nil {
		return false, err
	}
	if responseHeader == nil {
		return false, nil
	}
	if !h2IsSwitchingProtocols(responseHeader) {
		// 服务端拒绝升级：不消费任何字节，交由 HTTP/1 探测器处理
		return false, ErrProtocolMismatch
	}

	if _, err := clientReader.Discard(need); err != nil {
		return false, errors.WithStack(err)
	}
	if _, err := serverReader.Discard(len(responseHeader)); err != nil {
		return false, errors.WithStack(err)
	}
	c.createUpgradeStream(request, clientData[request.headerLen:need])
	return true, nil
}

// createUpgradeStream 把升级请求登记为 stream 1。
// 升级请求在 HTTP/1.1 阶段已经完成，等价于请求侧 END_STREAM（RFC 9113 §3.2）；
// 响应由后续 HEADERS 帧填充，因此这里不设置响应头状态。
func (c *h2Conn) createUpgradeStream(request *h2UpgradeRequest, body []byte) {
	stream := c.createStream(1, 0, false)
	if stream == nil {
		return
	}
	stream.method = request.method
	stream.scheme = h2UpgradeScheme
	stream.authority = request.authority
	stream.path = request.path
	stream.reqHeaders = request.headers
	stream.reqHeaderSeen = true
	stream.reqEndStream = true
	if len(body) > 0 {
		stream.appendBody(true, body, c.limits.MaxStreamBody)
	}
}

// drain 尽可能多地解析某方向的完整帧，直到缓冲区不足以构成一个完整帧。
// 返回非 nil 表示帧结构非法，连接需要降级。
func (c *h2Conn) drain(reader *bufio.Reader, c2s bool) error {
	dir := &c.dirs[h2DirIndex(c2s)]
	for {
		frame, err := dir.nextFrame(reader, c, c2s)
		if err != nil {
			return errors.WithStack(err)
		}
		if frame == nil {
			return nil
		}
		c.frameCount++
		dir.frameCount++
		// 先推进连接时钟再处理帧：该帧自身携带的流活动与连接时钟取同一时间基准，
		// 刚有帧到达的流不会被误判为空闲超时
		c.observeClock(frame)
		if err := c.handleFrame(dir, frame, c2s); err != nil {
			return errors.WithStack(err)
		}
	}
}

// handleFrame 按帧类型分发到具体处理函数。
// CONTINUATION 规则在此统一校验：头块未补齐时只允许 CONTINUATION，补齐后不得再出现 CONTINUATION；
// 其余帧在头块未补齐时出现即视为帧结构非法，连接降级（HPACK 动态表已无法保证同步）。
func (c *h2Conn) handleFrame(dir *h2Dir, frame *h2Frame, c2s bool) error {
	if dir.block != nil && frame.typ != h2FrameContinuation {
		return errors.Newf(
			"http2 expects CONTINUATION for stream %d, got frame type %d",
			dir.block.frameStreamID,
			frame.typ,
		)
	}
	if dir.block == nil && frame.typ == h2FrameContinuation {
		return errors.Newf("http2 CONTINUATION without preceding header block on stream %d", frame.streamID)
	}
	switch frame.typ {
	case h2FrameData:
		return c.onData(frame, c2s)
	case h2FrameHeaders:
		return c.onHeaders(dir, frame, c2s)
	case h2FrameContinuation:
		return c.onContinuation(dir, frame)
	case h2FramePriority:
		return c.onPriority(frame, c2s)
	case h2FrameRstStream:
		return c.onRstStream(frame, c2s)
	case h2FrameSettings:
		return c.onSettings(frame, c2s)
	case h2FramePushPromise:
		return c.onPushPromise(dir, frame, c2s)
	case h2FramePing:
		return c.onPing(frame)
	case h2FrameGoAway:
		return c.onGoAway(frame)
	case h2FrameWindowUpdate:
		return c.onWindowUpdate(frame)
	default:
		// 未知帧类型：按 RFC 9113 §4.1 忽略，只记数
		c.unknownFrameCount++
		return nil
	}
}

// onData 处理 DATA 帧：追加正文（受单流上限约束）、记录时序与帧计数，END_STREAM 时收口。
func (c *h2Conn) onData(frame *h2Frame, c2s bool) error {
	if frame.streamID == 0 {
		return errors.New("http2 DATA on stream 0")
	}
	payload, err := h2StripPadding(frame.payload, frame.flags)
	if err != nil {
		return errors.WithStack(err)
	}
	stream := c.streams[frame.streamID]
	if stream == nil || stream.finished {
		// 未知流、已收口流与被拒绝流：忽略载荷，不影响其他流
		return nil
	}
	stream.observeFrame(c2s, frame)
	stream.dataFrameCount++
	stream.appendBody(c2s, payload, c.limits.MaxStreamBody)
	if frame.flags&h2FlagEndStream != 0 {
		stream.markEndStream(c2s)
		c.maybeFinish(stream)
	}
	return nil
}

// onHeaders 处理 HEADERS 帧：建流或继续已有流的头块，END_HEADERS 时立即解码，否则等待 CONTINUATION。
func (c *h2Conn) onHeaders(dir *h2Dir, frame *h2Frame, c2s bool) error {
	if frame.streamID == 0 {
		return errors.New("http2 HEADERS on stream 0")
	}
	fragment, priority, err := h2HeadersFragment(frame.payload, frame.flags)
	if err != nil {
		return errors.WithStack(err)
	}
	stream := c.streams[frame.streamID]
	if stream == nil && c2s {
		// 请求方向的 HEADERS 建流；并发流超限时建流被拒绝（返回 nil），头块仍要解码以保持 HPACK 同步
		stream = c.createStream(frame.streamID, 0, false)
	}
	kind := h2HeaderRequest
	switch {
	case stream == nil && !c2s:
		kind = h2HeaderResponse
	case stream != nil && c2s && stream.reqHeaderSeen:
		kind = h2HeaderRequestTrailer
	case stream != nil && !c2s && stream.rspHeaderSeen:
		kind = h2HeaderResponseTrailer
	case stream != nil && !c2s:
		kind = h2HeaderResponse
	}
	if stream != nil {
		if priority != nil {
			stream.weight = priority.weight
			stream.exclusive = priority.exclusive
		}
		stream.observeFrame(c2s, frame)
		if frame.flags&h2FlagEndStream != 0 {
			stream.markEndStream(c2s)
		}
	}
	block := &h2HeaderBlock{
		streamID:      frame.streamID,
		frameStreamID: frame.streamID,
		kind:          kind,
	}
	block.append(fragment)
	if frame.flags&h2FlagEndHeaders == 0 {
		dir.block = block
		return nil
	}
	return c.finishHeaderBlock(dir, block)
}

// onContinuation 处理 CONTINUATION 帧：拼接头块片段，END_HEADERS 时解码。
func (c *h2Conn) onContinuation(dir *h2Dir, frame *h2Frame) error {
	block := dir.block
	if block == nil {
		return errors.Newf("http2 CONTINUATION without preceding header block on stream %d", frame.streamID)
	}
	if block.frameStreamID != frame.streamID {
		return errors.Newf(
			"http2 CONTINUATION stream %d mismatches header block stream %d",
			frame.streamID,
			block.frameStreamID,
		)
	}
	block.append(frame.payload)
	if frame.flags&h2FlagEndHeaders == 0 {
		return nil
	}
	return c.finishHeaderBlock(dir, block)
}

// onPriority 处理 PRIORITY 帧：只记录权重与独占位，不构建优先级树。
func (c *h2Conn) onPriority(frame *h2Frame, c2s bool) error {
	if frame.streamID == 0 {
		return errors.New("http2 PRIORITY on stream 0")
	}
	priority, err := h2ParsePriority(frame.payload)
	if err != nil {
		return errors.WithStack(err)
	}
	if stream := c.streams[frame.streamID]; stream != nil && !stream.finished {
		stream.weight = priority.weight
		stream.exclusive = priority.exclusive
		stream.observeFrame(c2s, frame)
		return nil
	}
	if _, refused := c.refused[frame.streamID]; !refused {
		// 建流之前到达的优先级参数先缓存，建流时回填
		c.priorities[frame.streamID] = *priority
	}
	return nil
}

// onRstStream 处理 RST_STREAM 帧：标记异常并收口该流（已有任一侧头块时产出）。
func (c *h2Conn) onRstStream(frame *h2Frame, c2s bool) error {
	if frame.streamID == 0 {
		return errors.New("http2 RST_STREAM on stream 0")
	}
	errorCode, err := h2ParseRstStream(frame.payload)
	if err != nil {
		return errors.WithStack(err)
	}
	stream := c.streams[frame.streamID]
	if stream == nil || stream.finished {
		return nil
	}
	stream.observeFrame(c2s, frame)
	stream.rst = true
	stream.rstErrorCode = errorCode
	c.maybeFinish(stream)
	return nil
}

// onSettings 处理 SETTINGS 帧：记录两侧参数摘要，并按对端声明调整反方向的帧长度与 HPACK 表上限。
func (c *h2Conn) onSettings(frame *h2Frame, c2s bool) error {
	if frame.flags&h2FlagAck != 0 {
		if len(frame.payload) != 0 {
			return errors.Newf("http2 SETTINGS ack with payload length %d", len(frame.payload))
		}
		return nil
	}
	summary, last, err := h2ParseSettings(frame.payload)
	if err != nil {
		return errors.WithStack(err)
	}
	target := c.clientSettings
	if !c2s {
		target = c.serverSettings
	}
	for name, values := range summary {
		target[name] = append(target[name], values...)
	}
	// SETTINGS 是发送方声明「我能接收的上限」，因此约束反方向（本端接收该方向数据）的解析参数
	return errors.WithStack(c.dirs[h2DirIndex(!c2s)].h2ApplySettingsLimit(last))
}

// onPushPromise 处理 PUSH_PROMISE 帧：记录父流与被推送流，并解码被推送流的请求头块。
func (c *h2Conn) onPushPromise(dir *h2Dir, frame *h2Frame, c2s bool) error {
	if frame.streamID == 0 {
		return errors.New("http2 PUSH_PROMISE on stream 0")
	}
	promisedID, fragment, err := h2PushPromiseFragment(frame.payload, frame.flags)
	if err != nil {
		return errors.WithStack(err)
	}
	if promisedID == 0 {
		return errors.New("http2 PUSH_PROMISE with promised stream 0")
	}
	if parent := c.streams[frame.streamID]; parent != nil && !parent.finished {
		parent.observeFrame(c2s, frame)
	}
	if c.streams[promisedID] == nil {
		c.createStream(promisedID, frame.streamID, true)
	}
	// 被推送流的请求头块由 CONTINUATION 补齐，但 CONTINUATION 帧本身的流标识是父流
	block := &h2HeaderBlock{
		streamID:       promisedID,
		frameStreamID:  frame.streamID,
		kind:           h2HeaderPushRequest,
		parentStreamID: frame.streamID,
	}
	block.append(fragment)
	if frame.flags&h2FlagEndHeaders == 0 {
		dir.block = block
		return nil
	}
	return c.finishHeaderBlock(dir, block)
}

// onPing 处理 PING 帧：只校验长度，不回送 ACK。
func (c *h2Conn) onPing(frame *h2Frame) error {
	if len(frame.payload) != 8 {
		return errors.Newf("http2 PING payload length %d is not 8", len(frame.payload))
	}
	return nil
}

// onGoAway 处理 GOAWAY 帧：记录最后处理流标识与错误码。
func (c *h2Conn) onGoAway(frame *h2Frame) error {
	lastStreamID, errorCode, err := h2ParseGoAway(frame.payload)
	if err != nil {
		return errors.WithStack(err)
	}
	c.goawayReceived = true
	c.goawayLastStreamID = lastStreamID
	c.goawayErrorCode = errorCode
	return nil
}

// onWindowUpdate 处理 WINDOW_UPDATE 帧：只校验长度，流量控制不影响流成形。
func (c *h2Conn) onWindowUpdate(frame *h2Frame) error {
	if len(frame.payload) != 4 {
		return errors.Newf("http2 WINDOW_UPDATE payload length %d is not 4", len(frame.payload))
	}
	return nil
}

// finishHeaderBlock 解码已拼接完整的头块并把结果落到流上。
// 即使流已被拒绝或未知也照常解码：HPACK 动态表必须与发送端保持同步，结果直接丢弃。
func (c *h2Conn) finishHeaderBlock(dir *h2Dir, block *h2HeaderBlock) error {
	dir.block = nil
	fields, err := h2DecodeHeaderBlock(dir, block)
	if err != nil {
		return errors.WithStack(err)
	}
	stream := c.streams[block.streamID]
	if stream == nil || stream.finished {
		return nil
	}
	stream.headerBlockCount++
	pseudo, headers := h2ExtractPseudo(fields)
	switch block.kind {
	case h2HeaderRequest:
		stream.reqHeaderSeen = true
		stream.reqHeaders = headers
		stream.applyRequestPseudo(pseudo)
	case h2HeaderRequestTrailer:
		stream.reqTrailers = headers
	case h2HeaderResponse:
		stream.rspHeaderSeen = true
		stream.rspHeaders = headers
		stream.rspStatus = h2ParseStatus(pseudo[":status"])
	case h2HeaderResponseTrailer:
		stream.rspTrailers = headers
	case h2HeaderPushRequest:
		stream.reqHeaderSeen = true
		stream.reqHeaders = headers
		stream.applyRequestPseudo(pseudo)
		if stream.parentID == 0 {
			stream.parentID = block.parentStreamID
		}
	}
	c.maybeFinish(stream)
	return nil
}

// createStream 建流并登记到流表；并发未完成流超限时拒绝该流并返回 nil。
// 被拒绝的流不进入流表、不产出任何载荷，后续帧按未知流忽略（头块仍解码以保持 HPACK 同步）；
// 拒绝语义与 RST_STREAM(REFUSED_STREAM) 一致，仅作为解析侧的标记。
func (c *h2Conn) createStream(id uint32, parentID uint32, isPush bool) *h2Stream {
	if _, refused := c.refused[id]; refused {
		return nil
	}
	if c.activeStreams >= c.limits.MaxConcurrentStreams {
		c.refused[id] = h2ErrCodeRefusedStream
		c.refusedStreams++
		return nil
	}
	stream := &h2Stream{id: id, parentID: parentID, isPush: isPush}
	if priority, ok := c.priorities[id]; ok {
		stream.weight = priority.weight
		stream.exclusive = priority.exclusive
		delete(c.priorities, id)
	}
	c.streams[id] = stream
	c.activeStreams++
	return stream
}

// maybeFinish 在收口条件满足时把流放入待产出队列。
// 收口条件：响应侧已 END_STREAM（正常完成）；或收到 RST_STREAM 且已有任一侧头块（异常终止）。
// 只有请求侧结束、尚未等到响应的流保持未完成状态，等待后续帧（长连接持续多轮流）；
// 这类流最终由空闲超时（flushIdle）或连接结束（Flush）按无响应收口。
func (c *h2Conn) maybeFinish(stream *h2Stream) {
	if stream.finished {
		return
	}
	switch {
	case stream.rspEndStream:
	case stream.rst && (stream.reqHeaderSeen || stream.rspHeaderSeen):
	default:
		return
	}
	c.finalize(stream)
}

// finalize 把流标记为已收口并放入本次待产出队列，返回本次是否真正收口（幂等，重复调用不再产出）。
// 正常收口与集中收口（空闲超时、连接结束、降级）共用该路径，保证计数与队列口径一致。
func (c *h2Conn) finalize(stream *h2Stream) bool {
	if stream.finished {
		return false
	}
	stream.finished = true
	if c.activeStreams > 0 {
		c.activeStreams--
	}
	c.emitted = append(c.emitted, stream)
	return true
}

// payloadOf 把已收口的流转换为中间载荷，供 Build 组装为落库模型。
func (c *h2Conn) payloadOf(stream *h2Stream) *H2StreamPayload {
	path, rawQuery := h2SplitPath(stream.path)
	payload := &H2StreamPayload{
		StreamID:           stream.id,
		ParentStreamID:     stream.parentID,
		IsPush:             stream.isPush,
		Weight:             stream.weight,
		Exclusive:          stream.exclusive,
		ReqEndStream:       stream.reqEndStream,
		RspEndStream:       stream.rspEndStream,
		RstStreamReceived:  stream.rst,
		RstErrorCode:       stream.rstErrorCode,
		GoAwayReceived:     c.goawayReceived,
		GoAwayLastStreamID: c.goawayLastStreamID,
		GoAwayErrorCode:    c.goawayErrorCode,
		Method:             stream.method,
		Scheme:             stream.scheme,
		Authority:          stream.authority,
		Path:               path,
		URL:                h2BuildURL(stream.scheme, stream.authority, path, rawQuery),
		Queries:            h2BuildQueries(rawQuery),
		FileExt:            h2FileExt(path),
		ReqHeaders:         stream.reqHeaders,
		ReqTrailers:        stream.reqTrailers,
		RspHeaders:         stream.rspHeaders,
		RspTrailers:        stream.rspTrailers,
		RspStatusCode:      stream.rspStatus,
		ReqBody:            stream.reqBody,
		ReqBodyLength:      stream.reqBodyLength,
		ReqBodyTruncated:   stream.reqBodyTruncated,
		RspBody:            stream.rspBody,
		RspBodyLength:      stream.rspBodyLength,
		RspBodyTruncated:   stream.rspBodyTruncated,
		FrameCount:         stream.reqFrameCount + stream.rspFrameCount,
		DataFrameCount:     stream.dataFrameCount,
		HeaderBlockCount:   stream.headerBlockCount,
		ClientSettings:     h2CopySettings(c.clientSettings),
		ServerSettings:     h2CopySettings(c.serverSettings),
		ReqStart:           stream.reqStart,
		ReqEnd:             stream.reqEnd,
		RspStart:           stream.rspStart,
		RspEnd:             stream.rspEnd,
	}
	payload.TimingValid = !payload.ReqStart.IsZero() &&
		!payload.ReqEnd.IsZero() &&
		!payload.RspStart.IsZero() &&
		!payload.RspEnd.IsZero()
	return payload
}

// observeClock 把连接内已观察到的最新帧时间推进到 max(now, 帧首/帧末捕获时间)。
func (c *h2Conn) observeClock(frame *h2Frame) {
	if frame.startTime.After(c.now) {
		c.now = frame.startTime
	}
	if frame.endTime.After(c.now) {
		c.now = frame.endTime
	}
}

// streamIDs 返回流表中所有流标识的升序切片。
// map 遍历顺序随机，集中收口（空闲超时/连接结束）时按流标识排序可让产出顺序稳定。
func (c *h2Conn) streamIDs() []uint32 {
	ids := make([]uint32, 0, len(c.streams))
	for id := range c.streams {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// flushIdle 把空闲超过 IdleTimeout 的未收口流按无响应收口。
//
// 判定依据是连接内已观察到的最新帧时间 now 与流最后一次活动时间之差：连接仍在活动
// （now 持续推进）而某条流长时间没有任何帧，说明对端已放弃该流（客户端取消、被中间设备
// 丢弃等），响应不会再来，此时按无响应产出一行，而不是让它永久占用流表。
// IdleTimeout 为 0（不启用）或时间戳不可用（now 为零值）时不做任何处理。
func (c *h2Conn) flushIdle() {
	if c.idleTimeout <= 0 || c.now.IsZero() {
		return
	}
	for _, id := range c.streamIDs() {
		stream := c.streams[id]
		if !stream.flushable() || stream.lastActivity.IsZero() {
			continue
		}
		if c.now.Sub(stream.lastActivity) <= c.idleTimeout {
			continue
		}
		if c.finalize(stream) {
			c.idleFlushed++
		}
	}
}

// Flush 实现 ConnectionFlusher：把仍未收口的流按当前解析状态收口并返回批次。
//
// 只使用内存中的流状态与已记录的时间戳，不读取 bufio.Reader 或环形缓冲区——调用发生在
// 流结束（信号通道已关闭）或连接降级时，此时底层缓冲区可能已被释放。
// 未收到响应的流即按「无响应」产出：响应状态码为 0、响应侧未 END_STREAM、时序无效。
func (c *h2Conn) Flush(ctx context.Context) []BatchItem {
	for _, id := range c.streamIDs() {
		if stream := c.streams[id]; stream.flushable() {
			c.finalize(stream)
		}
	}
	return c.drainEmitted()
}

// IdleFlushed 实现 ConnectionIdleFlushReporter：返回累计因空闲超时收口的流数量。
func (c *h2Conn) IdleFlushed() int {
	return c.idleFlushed
}

// RefusedStreams 实现 ConnectionRefusedStreamReporter：返回累计因并发流上限被拒绝的流数量。
func (c *h2Conn) RefusedStreams() int {
	return c.refusedStreams
}

// degrade 把连接标记为降级并返回携带降级原因的 h2 解析错误。
func (c *h2Conn) degrade(cause error) error {
	c.degraded = true
	c.degradeCause = cause
	return newH2ParseError(cause)
}

// drainEmitted 取出本次已收口的流并组装为批量产出。
func (c *h2Conn) drainEmitted() []BatchItem {
	if len(c.emitted) == 0 {
		return nil
	}
	items := make([]BatchItem, 0, len(c.emitted))
	for _, stream := range c.emitted {
		items = append(items, BatchItem{ClientPayload: c.payloadOf(stream)})
	}
	c.emitted = c.emitted[:0]
	return items
}

// offsetOf 返回某方向「下一个待解析字节」在载荷流中的偏移，
// 供帧起始偏移计算；元数据缺失时返回 0。
func (c *h2Conn) offsetOf(c2s bool) uint64 {
	if c.meta == nil || c.meta.Offset == nil {
		return 0
	}
	return c.meta.Offset(c2s)
}

// timeAt 查询某方向载荷偏移所在 TCP 包的捕获时间；元数据缺失时 ok 为 false。
func (c *h2Conn) timeAt(c2s bool, offset uint64) (time.Time, bool) {
	if c.meta == nil || c.meta.TimestampAt == nil {
		return time.Time{}, false
	}
	return c.meta.TimestampAt(c2s, offset)
}

// h2BuildURL 用 scheme、authority、path 与查询串重建完整 URL，scheme 缺失时按 http 兜底。
func h2BuildURL(scheme, authority, path, rawQuery string) string {
	if scheme == "" {
		scheme = "http"
	}
	target := path
	if target == "" {
		target = "/"
	}
	if rawQuery != "" {
		target = target + "?" + rawQuery
	}
	return fmt.Sprintf("%s://%s%s", scheme, authority, target)
}

// h2SplitPath 把 :path 拆为不含查询串的路径与原始查询串。
func h2SplitPath(rawPath string) (path, rawQuery string) {
	if index := strings.IndexByte(rawPath, '?'); index >= 0 {
		return rawPath[:index], rawPath[index+1:]
	}
	return rawPath, ""
}

// h2BuildQueries 把查询串序列化为 JSON 对象，与 h1 的 queries 列口径一致：
// 同名参数以数组表达，无查询参数时为空对象。
func h2BuildQueries(rawQuery string) string {
	if rawQuery == "" {
		return "{}"
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return "{}"
	}
	encoded, merr := json.Marshal(values)
	if merr != nil {
		return "{}"
	}
	return string(encoded)
}

// h2FileExt 从路径推导文件扩展名，与 h1 的 file_ext 列口径一致。
func h2FileExt(path string) string {
	return utils.FileExtension(path)
}
