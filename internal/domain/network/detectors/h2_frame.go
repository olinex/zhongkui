// h2_frame.go 实现 h2 帧层：9 字节帧头、按方向累计的帧读取、帧载荷剥壳、
// SETTINGS/GOAWAY 等控制帧的字段解析，以及按对端 SETTINGS 调整该方向的解析上限。
package detectors

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"time"

	"golang.org/x/net/http2/hpack"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// h2FrameHeaderLen 是 h2 帧头长度：Length(24) + Type(8) + Flags(8) + R + StreamID(31)。
	h2FrameHeaderLen = 9
	// h2FrameData 是 DATA 帧类型。
	h2FrameData uint8 = 0x0
	// h2FrameHeaders 是 HEADERS 帧类型。
	h2FrameHeaders uint8 = 0x1
	// h2FramePriority 是 PRIORITY 帧类型。
	h2FramePriority uint8 = 0x2
	// h2FrameRstStream 是 RST_STREAM 帧类型。
	h2FrameRstStream uint8 = 0x3
	// h2FrameSettings 是 SETTINGS 帧类型。
	h2FrameSettings uint8 = 0x4
	// h2FramePushPromise 是 PUSH_PROMISE 帧类型。
	h2FramePushPromise uint8 = 0x5
	// h2FramePing 是 PING 帧类型。
	h2FramePing uint8 = 0x6
	// h2FrameGoAway 是 GOAWAY 帧类型。
	h2FrameGoAway uint8 = 0x7
	// h2FrameWindowUpdate 是 WINDOW_UPDATE 帧类型。
	h2FrameWindowUpdate uint8 = 0x8
	// h2FrameContinuation 是 CONTINUATION 帧类型。
	h2FrameContinuation uint8 = 0x9
)

const (
	// h2FlagEndStream 表示 DATA/HEADERS 的 END_STREAM 标志。
	h2FlagEndStream uint8 = 0x1
	// h2FlagAck 表示 SETTINGS/PING 的 ACK 标志。
	h2FlagAck uint8 = 0x1
	// h2FlagEndHeaders 表示 HEADERS/PUSH_PROMISE/CONTINUATION 的 END_HEADERS 标志。
	h2FlagEndHeaders uint8 = 0x4
	// h2FlagPadded 表示 DATA/HEADERS/PUSH_PROMISE 的 PADDED 标志。
	h2FlagPadded uint8 = 0x8
	// h2FlagPriority 表示 HEADERS 携带优先级字段的 PRIORITY 标志。
	h2FlagPriority uint8 = 0x20
)

const (
	// h2SettingHeaderTableSize 是 SETTINGS_HEADER_TABLE_SIZE 参数标识。
	h2SettingHeaderTableSize uint16 = 0x1
	// h2SettingEnablePush 是 SETTINGS_ENABLE_PUSH 参数标识。
	h2SettingEnablePush uint16 = 0x2
	// h2SettingMaxConcurrentStreams 是 SETTINGS_MAX_CONCURRENT_STREAMS 参数标识。
	h2SettingMaxConcurrentStreams uint16 = 0x3
	// h2SettingInitialWindowSize 是 SETTINGS_INITIAL_WINDOW_SIZE 参数标识。
	h2SettingInitialWindowSize uint16 = 0x4
	// h2SettingMaxFrameSize 是 SETTINGS_MAX_FRAME_SIZE 参数标识。
	h2SettingMaxFrameSize uint16 = 0x5
	// h2SettingMaxHeaderListSize 是 SETTINGS_MAX_HEADER_LIST_SIZE 参数标识。
	h2SettingMaxHeaderListSize uint16 = 0x6
)

const (
	// h2ErrCodeNoError 表示无错误（正常关闭）。
	h2ErrCodeNoError uint32 = 0x0
	// h2ErrCodeProtocol 表示协议错误。
	h2ErrCodeProtocol uint32 = 0x1
	// h2ErrCodeRefusedStream 表示流被拒绝，用于并发流超限时的新流标记。
	h2ErrCodeRefusedStream uint32 = 0x7
	// h2ErrCodeCancel 表示流被取消。
	h2ErrCodeCancel uint32 = 0x8
)

// h2SettingNames 把 SETTINGS 参数标识映射为可读名称，用于 settings 摘要。
var h2SettingNames = map[uint16]string{
	h2SettingHeaderTableSize:      "HEADER_TABLE_SIZE",
	h2SettingEnablePush:           "ENABLE_PUSH",
	h2SettingMaxConcurrentStreams: "MAX_CONCURRENT_STREAMS",
	h2SettingInitialWindowSize:    "INITIAL_WINDOW_SIZE",
	h2SettingMaxFrameSize:         "MAX_FRAME_SIZE",
	h2SettingMaxHeaderListSize:    "MAX_HEADER_LIST_SIZE",
}

// h2SettingName 返回 SETTINGS 参数的可读名称，未知参数保留原始标识。
func h2SettingName(id uint16) string {
	if name, ok := h2SettingNames[id]; ok {
		return name
	}
	return fmt.Sprintf("UNKNOWN_0x%04X", id)
}

// h2Priority 记录 PRIORITY 帧中的优先级参数（只记录，不构建优先级树）。
type h2Priority struct {
	// weight 权重（线上值为 1..256 编码为 0..255，此处保留原始编码值）
	weight uint8
	// exclusive 是否独占
	exclusive bool
}

// h2Frame 描述一个已完整读取的 h2 帧。
type h2Frame struct {
	// typ 帧类型
	typ uint8
	// flags 帧标志位
	flags uint8
	// streamID 流标识（SETTINGS/PING/GOAWAY 为 0）
	streamID uint32
	// payload 帧载荷（不含 9 字节帧头）
	payload []byte
	// startOffset 帧首字节（帧头）在该方向载荷流中的偏移
	startOffset uint64
	// endOffset 帧末字节在该方向载荷流中的偏移
	endOffset uint64
	// startTime 帧首字节所在 TCP 包的捕获时间
	startTime time.Time
	// endTime 帧末字节所在 TCP 包的捕获时间
	endTime time.Time
	// timingValid 起止时间是否都可用
	timingValid bool
}

// h2Dir 表示一个方向的帧读取与 HPACK 解码状态。
// 每个方向独立一套：对端编码、本端解码，因此两个方向的 HPACK 动态表互不影响。
type h2Dir struct {
	// pending 已从 bufio 取出、但尚未构成完整帧的字节
	pending []byte
	// hpack 该方向头块解码器
	hpack *hpack.Decoder
	// hpackLimit 解码器允许使用的动态表尺寸上限（由对端 SETTINGS_HEADER_TABLE_SIZE 决定）
	hpackLimit uint32
	// maxFrameSize 该方向允许的最大帧长度（由对端 SETTINGS_MAX_FRAME_SIZE 决定）
	maxFrameSize uint32
	// block 正在拼接的头块（HEADERS/PUSH_PROMISE 起始，需 CONTINUATION 补齐）
	block *h2HeaderBlock
	// frameCount 该方向已解析的帧数
	frameCount int
}

// newH2Dir 创建一个方向的帧读取与 HPACK 解码状态。
func newH2Dir(maxFrameSize uint32) h2Dir {
	decoder := hpack.NewDecoder(h2DefaultHeaderTableSize, nil)
	decoder.SetAllowedMaxDynamicTableSize(h2DefaultHeaderTableSize)
	return h2Dir{
		hpack:        decoder,
		hpackLimit:   h2DefaultHeaderTableSize,
		maxFrameSize: maxFrameSize,
	}
}

// h2DirIndex 把方向映射为 dirs 下标：0 为客户端→服务端，1 为服务端→客户端。
func h2DirIndex(c2s bool) int {
	if c2s {
		return 0
	}
	return 1
}

// h2ApplySettingsLimit 按对端 SETTINGS 调整某方向的帧长度上限与 HPACK 动态表尺寸上限。
// 语义：SETTINGS 由发送方声明「我能接收/解码的上限」，因此作用于反方向（本端接收该方向数据）。
func (d *h2Dir) h2ApplySettingsLimit(last map[uint16]uint32) error {
	if value, ok := last[h2SettingMaxFrameSize]; ok {
		if value < h2MinMaxFrameSize || value > h2MaxMaxFrameSize {
			return errors.Newf("http2 SETTINGS_MAX_FRAME_SIZE %d out of range", value)
		}
		d.maxFrameSize = value
	}
	if value, ok := last[h2SettingHeaderTableSize]; ok {
		// 只放宽解码器允许的动态表尺寸，实际尺寸由对端在头块中下发的表尺寸更新指令决定
		d.hpack.SetAllowedMaxDynamicTableSize(value)
		d.hpackLimit = value
	}
	return nil
}

// fill 把 bufio 中已经到达的字节读入 pending，直到 pending 达到 need 长度或缓冲区取空。
// 只消费已经到达的字节，不为等待数据而阻塞读取：重组器每次信号都会先 peek 填充缓冲区，
// 因此这里不会因为等不到数据而卡住解析协程。
func (d *h2Dir) fill(reader *bufio.Reader, need int) int {
	for len(d.pending) < need {
		avail := reader.Buffered()
		if avail <= 0 {
			return len(d.pending)
		}
		want := need - len(d.pending)
		if want > avail {
			want = avail
		}
		buf := make([]byte, want)
		read, err := io.ReadFull(reader, buf)
		if read > 0 {
			d.pending = append(d.pending, buf[:read]...)
		}
		if err != nil {
			return len(d.pending)
		}
	}
	return len(d.pending)
}

// nextFrame 读取下一个完整帧；缓冲区不足以构成完整帧时返回 (nil, nil)。
// 帧长度超过该方向允许的上限时返回错误，由调用方把连接降级。
func (d *h2Dir) nextFrame(reader *bufio.Reader, conn *h2Conn, c2s bool) (*h2Frame, error) {
	d.fill(reader, h2FrameHeaderLen)
	if len(d.pending) < h2FrameHeaderLen {
		return nil, nil
	}
	length := uint32(d.pending[0])<<16 | uint32(d.pending[1])<<8 | uint32(d.pending[2])
	if length > d.maxFrameSize {
		return nil, errors.Newf("http2 frame length %d exceeds limit %d", length, d.maxFrameSize)
	}
	total := h2FrameHeaderLen + int(length)
	d.fill(reader, total)
	if len(d.pending) < total {
		return nil, nil
	}
	// 帧起始偏移 = 已消费总字节数 - pending 中尚未解析的字节数
	var startOffset uint64
	if consumed := conn.offsetOf(c2s); consumed >= uint64(len(d.pending)) {
		startOffset = consumed - uint64(len(d.pending))
	}
	frame := &h2Frame{
		typ:         d.pending[3],
		flags:       d.pending[4],
		streamID:    (uint32(d.pending[5])&0x7f)<<24 | uint32(d.pending[6])<<16 | uint32(d.pending[7])<<8 | uint32(d.pending[8]),
		payload:     append([]byte(nil), d.pending[h2FrameHeaderLen:total]...),
		startOffset: startOffset,
		endOffset:   startOffset + uint64(total) - 1,
	}
	startTime, startOK := conn.timeAt(c2s, frame.startOffset)
	endTime, endOK := conn.timeAt(c2s, frame.endOffset)
	frame.startTime, frame.endTime = startTime, endTime
	frame.timingValid = startOK && endOK
	if !endOK {
		frame.endTime = frame.startTime
	}
	// 消费已解析字节；用拷贝而非前移切片，避免长期连接持有整段底层数组
	d.pending = append(d.pending[:0], d.pending[total:]...)
	return frame, nil
}

// h2StripPadding 去掉带 PADDED 标志的帧载荷尾部填充，返回有效载荷。
func h2StripPadding(payload []byte, flags uint8) ([]byte, error) {
	if flags&h2FlagPadded == 0 {
		return payload, nil
	}
	if len(payload) < 1 {
		return nil, errors.New("http2 padded frame without pad length")
	}
	pad := int(payload[0])
	body := payload[1:]
	if pad > len(body) {
		return nil, errors.Newf("http2 pad length %d exceeds payload %d", pad, len(body))
	}
	return body[:len(body)-pad], nil
}

// h2HeadersFragment 从 HEADERS 帧载荷中剥离可选填充与优先级字段，返回头块片段与优先级参数。
func h2HeadersFragment(payload []byte, flags uint8) (fragment []byte, priority *h2Priority, err error) {
	body, err := h2StripPadding(payload, flags)
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}
	if flags&h2FlagPriority != 0 {
		if len(body) < 5 {
			return nil, nil, errors.Newf("http2 HEADERS with priority flag too short: %d", len(body))
		}
		dependency := binary.BigEndian.Uint32(body[:4])
		priority = &h2Priority{exclusive: dependency&0x80000000 != 0, weight: body[4]}
		body = body[5:]
	}
	return body, priority, nil
}

// h2PushPromiseFragment 从 PUSH_PROMISE 帧载荷中剥离填充与被推送流标识，返回被推送流与头块片段。
func h2PushPromiseFragment(payload []byte, flags uint8) (promisedID uint32, fragment []byte, err error) {
	body, err := h2StripPadding(payload, flags)
	if err != nil {
		return 0, nil, errors.WithStack(err)
	}
	if len(body) < 4 {
		return 0, nil, errors.Newf("http2 PUSH_PROMISE payload too short: %d", len(body))
	}
	promisedID = binary.BigEndian.Uint32(body[:4]) & 0x7fffffff
	return promisedID, body[4:], nil
}

// h2ParseSettings 解析 SETTINGS 帧载荷：返回「参数名 → 原始取值序列」摘要与各参数的最后取值。
func h2ParseSettings(payload []byte) (summary map[string][]uint32, last map[uint16]uint32, err error) {
	if len(payload)%6 != 0 {
		return nil, nil, errors.Newf("http2 SETTINGS payload length %d is not a multiple of 6", len(payload))
	}
	summary = make(map[string][]uint32)
	last = make(map[uint16]uint32)
	for offset := 0; offset+6 <= len(payload); offset += 6 {
		id := binary.BigEndian.Uint16(payload[offset : offset+2])
		value := binary.BigEndian.Uint32(payload[offset+2 : offset+6])
		name := h2SettingName(id)
		summary[name] = append(summary[name], value)
		last[id] = value
	}
	return summary, last, nil
}

// h2ParseGoAway 解析 GOAWAY 载荷：返回最后处理的流标识与错误码。
func h2ParseGoAway(payload []byte) (lastStreamID uint32, errorCode uint32, err error) {
	if len(payload) < 8 {
		return 0, 0, errors.Newf("http2 GOAWAY payload too short: %d", len(payload))
	}
	lastStreamID = binary.BigEndian.Uint32(payload[:4]) & 0x7fffffff
	errorCode = binary.BigEndian.Uint32(payload[4:8])
	return lastStreamID, errorCode, nil
}

// h2ParsePriority 解析 PRIORITY 帧的优先级参数。
func h2ParsePriority(payload []byte) (priority *h2Priority, err error) {
	if len(payload) != 5 {
		return nil, errors.Newf("http2 PRIORITY payload length %d is not 5", len(payload))
	}
	dependency := binary.BigEndian.Uint32(payload[:4])
	return &h2Priority{exclusive: dependency&0x80000000 != 0, weight: payload[4]}, nil
}

// h2ParseRstStream 解析 RST_STREAM 帧的错误码。
func h2ParseRstStream(payload []byte) (errorCode uint32, err error) {
	if len(payload) != 4 {
		return 0, errors.Newf("http2 RST_STREAM payload length %d is not 4", len(payload))
	}
	return binary.BigEndian.Uint32(payload), nil
}
