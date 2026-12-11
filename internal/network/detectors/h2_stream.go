// h2_stream.go 实现 h2 流表状态机：HEADERS 建流、DATA 追加正文、END_STREAM 收口、
// RST_STREAM 标记异常、PUSH_PROMISE 记录推送关系，以及流级中间载荷成形。
package detectors

import (
	"strconv"
	"time"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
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
	// reqBodySkipped 请求正文是否因超过单流上限而未累积
	reqBodySkipped bool
	// rspBody 响应正文
	rspBody []byte
	// rspBodyLength 响应正文真实长度
	rspBodyLength uint64
	// rspBodySkipped 响应正文是否因超过单流上限而未累积
	rspBodySkipped bool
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
// 超过单流上限后该方向正文不再累积（已累积内容一并丢弃），但长度继续按真实值累计。
func (s *h2Stream) appendBody(c2s bool, data []byte, limit uint64) {
	if c2s {
		s.reqBodyLength += uint64(len(data))
		if s.reqBodySkipped {
			return
		}
		if uint64(len(s.reqBody))+uint64(len(data)) > limit {
			s.reqBodySkipped = true
			s.reqBody = nil
			return
		}
		s.reqBody = append(s.reqBody, data...)
		return
	}
	s.rspBodyLength += uint64(len(data))
	if s.rspBodySkipped {
		return
	}
	if uint64(len(s.rspBody))+uint64(len(data)) > limit {
		s.rspBodySkipped = true
		s.rspBody = nil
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
		ReqBodySkipped:     stream.reqBodySkipped,
		RspBody:            stream.rspBody,
		RspBodyLength:      stream.rspBodyLength,
		RspBodySkipped:     stream.rspBodySkipped,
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
