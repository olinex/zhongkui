// h2_stream.go 定义 h2 流状态 h2Stream 及其上的状态推进方法：累加帧计数与时序、
// 追加正文、标记 END_STREAM 与无响应收口能力，以及流级设置摘要复制与状态码解析辅助。
// 帧到流的分发、建流与收口路径由 h2Conn 的方法承载（见 h2.go）。
package detectors

import (
	"strconv"
	"time"
)

// h2Stream 表示连接上的一条流（一次请求/响应交换）及其两侧解析状态。
type h2Stream struct {
	// id 流标识
	id uint32
	// parentID 推送流的父流标识，非推送流为 0
	parentID uint32
	// isPush 是否为 PUSH_PROMISE 创建的推送流
	isPush bool
	// weight PRIORITY 帧记录的权重
	weight uint8
	// exclusive PRIORITY 帧记录的是否独占
	exclusive bool
	// method 请求方法（:method）
	method string
	// scheme 请求协议（:scheme）
	scheme string
	// authority 请求权威（:authority）
	authority string
	// path 原始请求路径（:path，可能含查询串）
	path string
	// reqHeaders 请求头（有序）
	reqHeaders []H2Header
	// reqTrailers 请求尾（有序）
	reqTrailers []H2Header
	// rspHeaders 响应头（有序）
	rspHeaders []H2Header
	// rspTrailers 响应尾（有序）
	rspTrailers []H2Header
	// rspStatus 响应状态码（:status）
	rspStatus uint32
	// reqHeaderSeen 是否已收到请求头块
	reqHeaderSeen bool
	// rspHeaderSeen 是否已收到响应头块
	rspHeaderSeen bool
	// reqBody 请求正文
	reqBody []byte
	// reqBodyLength 请求正文真实长度
	reqBodyLength uint64
	// reqBodyTruncated 请求正文是否因超过单流上限被截断（仅保留前缀）
	reqBodyTruncated bool
	// rspBody 响应正文
	rspBody []byte
	// rspBodyLength 响应正文真实长度
	rspBodyLength uint64
	// rspBodyTruncated 响应正文是否因超过单流上限被截断（仅保留前缀）
	rspBodyTruncated bool
	// reqEndStream 请求侧是否已收到 END_STREAM
	reqEndStream bool
	// rspEndStream 响应侧是否已收到 END_STREAM
	rspEndStream bool
	// rst 是否收到过 RST_STREAM
	rst bool
	// rstErrorCode RST_STREAM 携带的错误码
	rstErrorCode uint32
	// reqFrameCount 请求方向的帧数
	reqFrameCount int
	// rspFrameCount 响应方向的帧数
	rspFrameCount int
	// dataFrameCount DATA 帧数量（两个方向合计）
	dataFrameCount int
	// headerBlockCount 头块数量
	headerBlockCount int
	// reqStart 请求侧首帧的捕获时间
	reqStart time.Time
	// reqEnd 请求侧末帧的捕获时间
	reqEnd time.Time
	// rspStart 响应侧首帧的捕获时间
	rspStart time.Time
	// rspEnd 响应侧末帧的捕获时间
	rspEnd time.Time
	// lastActivity 该流最后一次帧的捕获时间（帧首/帧末取较大者），
	// 供连接级空闲超时判定；时间戳不可用时保持零值
	lastActivity time.Time
	// finished 是否已收口并进入待产出队列
	finished bool
}

// flushable 判断未收口的流能否按无响应收口。
// 至少要解析出任一侧的头块才有可落库内容；仅有 PRIORITY 帧、头块解码失败或未知的流
// 没有请求/响应字段，收口只会产出空行，因此保持原样不产出。
func (s *h2Stream) flushable() bool {
	return !s.finished && (s.reqHeaderSeen || s.rspHeaderSeen)
}

// applyRequestPseudo 把请求伪头映射到流字段。
func (s *h2Stream) applyRequestPseudo(pseudo map[string]string) {
	s.method = pseudo[":method"]
	s.scheme = pseudo[":scheme"]
	s.authority = pseudo[":authority"]
	s.path = pseudo[":path"]
}

// observeFrame 累计流级帧计数、两侧时序与流级最后活动时间。
// 起始时间取该方向首帧的首字节捕获时间，结束时间取该方向末帧的末字节捕获时间；
// 时间不可用时保持零值，由载荷的 TimingValid 统一表达。
func (s *h2Stream) observeFrame(c2s bool, frame *h2Frame) {
	if frame.startTime.After(s.lastActivity) {
		s.lastActivity = frame.startTime
	}
	if frame.endTime.After(s.lastActivity) {
		s.lastActivity = frame.endTime
	}
	if c2s {
		s.reqFrameCount++
		if s.reqStart.IsZero() {
			s.reqStart = frame.startTime
		}
		if !frame.endTime.IsZero() {
			s.reqEnd = frame.endTime
		}
		return
	}
	s.rspFrameCount++
	if s.rspStart.IsZero() {
		s.rspStart = frame.startTime
	}
	if !frame.endTime.IsZero() {
		s.rspEnd = frame.endTime
	}
}

// appendBody 把 DATA 载荷追加到对应方向的正文缓冲。
// 超过单流上限时保留前 limit 字节并标记 truncated，后续字节只继续累计真实长度、不再写入缓冲。
func (s *h2Stream) appendBody(c2s bool, data []byte, limit uint64) {
	if c2s {
		s.reqBodyLength += uint64(len(data))
		if s.reqBodyTruncated {
			return
		}
		remain := limit - uint64(len(s.reqBody))
		if uint64(len(data)) > remain {
			s.reqBody = append(s.reqBody, data[:remain]...)
			s.reqBodyTruncated = true
			return
		}
		s.reqBody = append(s.reqBody, data...)
		return
	}
	s.rspBodyLength += uint64(len(data))
	if s.rspBodyTruncated {
		return
	}
	remain := limit - uint64(len(s.rspBody))
	if uint64(len(data)) > remain {
		s.rspBody = append(s.rspBody, data[:remain]...)
		s.rspBodyTruncated = true
		return
	}
	s.rspBody = append(s.rspBody, data...)
}

// markEndStream 标记某方向的 END_STREAM。
func (s *h2Stream) markEndStream(c2s bool) {
	if c2s {
		s.reqEndStream = true
		return
	}
	s.rspEndStream = true
}

// h2CopySettings 复制一份 SETTINGS 摘要，避免后续控制帧的修改影响已产出的载荷快照。
func h2CopySettings(settings map[string][]uint32) map[string][]uint32 {
	copied := make(map[string][]uint32, len(settings))
	for name, values := range settings {
		copied[name] = append([]uint32(nil), values...)
	}
	return copied
}

// h2ParseStatus 解析 :status 伪头，非法或缺失时返回 0。
func h2ParseStatus(value string) uint32 {
	if value == "" {
		return 0
	}
	parsed, err := strconv.ParseUint(value, 10, 32)
	if err != nil {
		return 0
	}
	return uint32(parsed)
}
