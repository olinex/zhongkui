package tcp

import (
	"context"
	"fmt"
	"net"
	"time"

	"github.com/gopacket/gopacket/layers"
	"zhongkuisec.com/zhongkui/internal/domain/network/detectors"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"

	n "zhongkuisec.com/zhongkui/internal/models/network"
)

// Reassembler 表示一个TCP流重组器，用于从TCP数据包流中重组完整的应用层消息。
// 该结构体使用泛型设计，支持不同类型的TCP数据包实现，如IPv4 TCP和IPv6 TCP。
// Reassembler 负责管理 TCP 连接的两端（客户端和服务端），处理三次握手、四次挥手、
// 乱序包重组及应用层协议识别等功能。
//
// 类型参数:
//   - P: 实现了TCPPacket接口的数据包类型，用于支持不同的TCP数据包实现
type Reassembler[P TCPPacket] struct {
	// TraceID 流跟踪ID，用于关联不同数据包的元数据
	TraceID serializer.HexUUID
	// startTime 流的起始时间戳（首个SYN包的捕获时间），
	// 用于Meta()中填充流的起始时间。
	startTime time.Time
	// timeout 单流无活动超时（取自路由器的通知超时）：既作为两侧环形缓冲区的读写超时，
	// 也注入 StreamMeta.IdleTimeout，供连接级探测器判定单流是否长时间无活动。
	timeout time.Duration
	// logger 日志记录器，用于记录TCP Reassembler的运行时信息。
	logger *logging.Logger
	// ClientAddr 客户端IP地址
	ClientAddr net.IP
	// ClientPort 客户端端口号
	ClientPort layers.TCPPort
	// client 客户端侧的TCP流管理
	client *Side[P]
	// ServerAddr 服务端IP地址
	ServerAddr net.IP
	// ServerPort 服务端端口号
	ServerPort layers.TCPPort
	// server 服务端侧的TCP流管理
	server *Side[P]
	// stickyProtocol 已确定的连接级协议，非空表示已进入粘性选择
	stickyProtocol detectors.AppProtocol
	// stickyDetector 已确定的连接级探测器，供 Build 阶段复用
	stickyDetector detectors.AppProtocolDetector
	// stickySession 已确定的连接级探测器会话，后续信号直接复用、不再重复 Detect
	stickySession detectors.ConnectionDetector
	// idleFlushed 已上报的空闲超时冲刷流数量，用于把会话累计值换算成本次增量
	idleFlushed int
	// refusedStreams 已上报的被拒绝流数量，用于把会话累计值换算成本次增量
	refusedStreams int
}

// newReassembler 根据TCP三次握手的第一个SYN包创建一个新的TCP Reassembler。
func newReassembler[P TCPPacket](
	ctx context.Context,
	logger *logging.Logger,
	first P,
	maxOutOrderPacketSize int,
	timeout time.Duration,
	dstChan chan<- any,
) (*Reassembler[P], error) {
	traceID := serializer.NewHexUUIDv4()
	clientSide, serverSide, err := newSides(ctx, logger, first, maxOutOrderPacketSize, timeout, traceID, dstChan)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	recordReassemblerCreated(ctx)
	return &Reassembler[P]{
		TraceID:    traceID,
		startTime:  first.CaptureTimestamp(),
		timeout:    timeout,
		logger:     logger,
		ClientAddr: first.SrcAddr(),
		ClientPort: first.SrcPort(),
		ServerAddr: first.DstAddr(),
		ServerPort: first.DstPort(),
		client:     clientSide,
		server:     serverSide,
	}, nil
}

// Meta 返回当前流的元数据，包含 TraceID、四元组、双方 ISN 与被动指纹等信息。
func (r *Reassembler[P]) Meta() *detectors.StreamMeta {
	return &detectors.StreamMeta{
		TraceID:           r.TraceID,
		ClientAddr:        r.ClientAddr,
		ClientPort:        r.ClientPort,
		ClientISN:         r.client.isn,
		ServerAddr:        r.ServerAddr,
		ServerPort:        r.ServerPort,
		ServerISN:         r.server.isn,
		ClientFingerprint: r.client.fingerprint,
		ServerFingerprint: r.server.fingerprint,
		Timestamp:         r.startTime,
		// 按方向转发到对应端的偏移查询，供连接级探测器计算消息级时间戳
		TimestampAt: func(c2s bool, offset uint64) (time.Time, bool) {
			if c2s {
				return r.client.TimestampAt(offset)
			}
			return r.server.TimestampAt(offset)
		},
		// 按方向转发到对应端的已消费偏移，供连接级探测器把帧起始位置换算成偏移
		Offset: func(c2s bool) uint64 {
			if c2s {
				return r.client.ConsumedOffset()
			}
			return r.server.ConsumedOffset()
		},
		// 单流无活动超时：连接级探测器据此把长时间无响应的流按无响应收口
		IdleTimeout: r.timeout,
	}
}

// Close 关闭流并释放客户端与服务端两侧的缓冲区资源。
func (r *Reassembler[P]) Close() {
	r.client.bufferClose()
	r.server.bufferClose()
}

// String 返回TCP Reassembler的字符串表示。
func (r *Reassembler[P]) String() string {
	return fmt.Sprintf(
		`TCPReassembler(%s:%d->%s:%d)`,
		r.ClientAddr.String(),
		r.ClientPort,
		r.ServerAddr.String(),
		r.ServerPort,
	)
}

// isSameFlow 检查给定的数据包是否属于当前TCP流。
func (r *Reassembler[P]) isSameFlow(packet P) (same, c2s bool) {
	if r.ClientPort == packet.SrcPort() &&
		r.ServerPort == packet.DstPort() &&
		r.ClientAddr.Equal(packet.SrcAddr()) &&
		r.ServerAddr.Equal(packet.DstAddr()) {
		same = true
		c2s = true
	} else if r.ServerPort == packet.SrcPort() &&
		r.ClientPort == packet.DstPort() &&
		r.ServerAddr.Equal(packet.SrcAddr()) &&
		r.ClientAddr.Equal(packet.DstAddr()) {
		same = true
		c2s = false
	}
	return
}

// addPacket 将一个TCP数据包添加到流中，处理TCP状态转换和乱序包重组。
func (r *Reassembler[P]) addPacket(ctx context.Context, packet P) error {
	var currentSide, otherSide *Side[P]
	var c2s bool
	if same, dir := r.isSameFlow(packet); !same {
		return errors.Newf(`%s is not same flow`, tcpPacketSeq(packet))
	} else if dir {
		currentSide = r.client
		otherSide = r.server
		c2s = true
	} else {
		currentSide = r.server
		otherSide = r.client
		c2s = false
	}

	ctx, span := startRectifierSpan(ctx, packet, c2s)
	defer endSpan(span, nil)

	if err := currentSide.addPacket(ctx, packet, otherSide); err != nil {
		return errors.WithStack(err)
	}
	return nil
}

func (r *Reassembler[P]) isCompleted() bool {
	return r.client.isCompleted() && r.server.isCompleted()
}

func (r *Reassembler[P]) buildTailer(ctx context.Context) (tailer *detectors.AppTailer, err error) {
	clientConsumed, clientStartPayloadOffset, clientEndPayloadOffset, clientStartTimestamp, clientEndTimestamp, clientValid := r.client.UpdateComsumed()
	serverConsumed, serverStartPayloadOffset, serverEndPayloadOffset, serverStartTimestamp, serverEndTimestamp, serverValid := r.server.UpdateComsumed()
	return &detectors.AppTailer{
		ClientConsumed:           clientConsumed,
		ServerConsumed:           serverConsumed,
		ClientStartPayloadOffset: clientStartPayloadOffset,
		ClientEndPayloadOffset:   clientEndPayloadOffset,
		ClientStartTimestamp:     clientStartTimestamp,
		ClientEndTimestamp:       clientEndTimestamp,
		ServerStartPayloadOffset: serverStartPayloadOffset,
		ServerEndPayloadOffset:   serverEndPayloadOffset,
		ServerStartTimestamp:     serverStartTimestamp,
		ServerEndTimestamp:       serverEndTimestamp,
		ClientValid:              clientValid,
		ServerValid:              serverValid,
	}, nil
}

// applicationBatch 表示一次应用层提取的结果：命中的协议、检测器实例与本次产出的消息。
// 单条协议的检测器产出一条消息，连接级探测器（ConnectionDetector）可产出 0..N 条。
type applicationBatch struct {
	// protocol 本次命中的应用层协议
	protocol detectors.AppProtocol
	// detector 命中协议的检测器实现，供逐条组装复用
	detector detectors.AppProtocolDetector
	// items 本次提取出的消息，允许为空（连接级探测器本次未成形出完整消息）
	items []detectors.BatchItem
}

// recordExtractFailure 按错误类型记录提取阶段指标：h2 降级记 h2 解析错误，
// 丢弃策略记丢弃计数（原因标签即命中协议名），其余记提取失败。
func recordExtractFailure(ctx context.Context, protocol detectors.AppProtocol, err error) {
	if errors.Is(err, detectors.ErrH2ParseError) {
		recordH2ParseError(ctx)
	}
	if errors.Is(err, detectors.ErrStreamDiscarded) {
		recordFlowDiscarded(ctx, string(protocol))
		return
	}
	recordAppExtractionError(ctx)
}

// extractApplication 从当前TCP流中提取应用层协议数据，返回命中的协议与本次产出的消息。
//
// 参数:
//   - ctx: 上下文对象，用于传递取消信号和超时控制
//
// 返回值:
//   - *applicationBatch: 命中的协议与本次产出的消息；无协议命中时为 nil
//   - error: 提取过程中的错误，哨兵错误（ErrDataIncomplete/ErrStreamDiscarded）原样返回
//
// 处理流程:
//  1. 无阻塞预取双向可用数据（peekAll），供 Detect 使用
//  2. 已进入粘性选择（stickySession 非空）时跳过 Detect，直接复用语批量提取
//  3. 遍历有序注册表快照（OrderedDetectors）：优先级小者先，同优先级按注册顺序，判定结果稳定
//     a. 连接级探测器（ConnectionDetector）：任一方向 Detect 命中即进入批量提取，一次产出 0..N 条消息
//     b. 其余检测器：双向 Detect 都匹配后走原有单条 Extract 路径，产出一条消息，行为与改造前一致
//  4. 未命中任何协议时返回 nil, nil
//
// 注意:
//   - 该方法假设TCP流已经包含了足够的数据来识别应用层协议
//   - 丢弃决策处即记录丢弃指标（原因由命中协议推导），因为 parse 层已丢失协议上下文
//   - 连接级探测器命中后进入粘性选择：后续信号不再重复 Detect。h2 的服务端方向没有连接前言，
//     若每轮都双向判定会周期性失配；ErrProtocolMismatch 表示前缀误命中，此时清空粘性并回退
func (r *Reassembler[P]) extractApplication(ctx context.Context) (*applicationBatch, error) {
	// 无阻塞检查双方是否有数据可读取：bufio.Reader 内部缓存 + RingBuffer 剩余数据。
	// 仅检查是否有数据，不做实际读取，避免阻塞等待不够的数据量。
	reqPeek, err := r.client.peekAll()
	if err != nil {
		return nil, errors.WithStack(err)
	}
	rspPeek, err := r.server.peekAll()
	if err != nil {
		return nil, errors.WithStack(err)
	}

	// 粘性选择：协议已确定，直接复用会话批量提取，不再重复 Detect
	if r.stickySession != nil {
		innerCtx, extractSpan := startExtractSpan(ctx, r.stickyProtocol)
		items, dErr := r.stickySession.ExtractBatch(innerCtx, r.client.brw.Reader, r.server.brw.Reader)
		if errors.Is(dErr, detectors.ErrProtocolMismatch) {
			// 前缀误命中：清空粘性，本轮回退到常规逐检测器判定
			endSpan(extractSpan, nil)
			recordDetectorMismatch(innerCtx, r.stickyProtocol)
			r.stickyProtocol, r.stickyDetector, r.stickySession = "", nil, nil
		} else {
			endSpan(extractSpan, &dErr)
			if dErr != nil {
				recordExtractFailure(innerCtx, r.stickyProtocol, dErr)
				return nil, errors.WithStack(dErr)
			}
			recordDetectorHit(innerCtx, r.stickyProtocol)
			return &applicationBatch{protocol: r.stickyProtocol, detector: r.stickyDetector, items: items}, nil
		}
	}

	for _, entry := range detectors.OrderedDetectors() {
		protocol, supposer := entry.Protocol, entry.Detector
		_, sessionFactory := supposer.(detectors.ConnectionSessionFactory)
		_, isBatch := supposer.(detectors.ConnectionDetector)
		// 连接级探测器：既可以是自带 ExtractBatch 的实现，也可以是需要每流私有状态的会话工厂
		isConnection := sessionFactory || isBatch
		innerCtx, detectSpan := startDetectSpan(ctx, protocol)
		var dErr error
		var ok bool
		ok, dErr = supposer.Detect(innerCtx, reqPeek, true)
		if dErr == nil {
			if isConnection {
				// 连接级探测器只要任一方向命中即可进入提取
				if !ok {
					ok, dErr = supposer.Detect(innerCtx, rspPeek, false)
				}
			} else if ok {
				// 普通检测器保持改造前的双向判定
				ok, dErr = supposer.Detect(innerCtx, rspPeek, false)
			}
		}
		if dErr != nil {
			endSpan(detectSpan, &dErr)
			return nil, errors.WithStack(dErr)
		}
		if !ok {
			endSpan(detectSpan, nil)
			continue
		}
		endSpan(detectSpan, nil)

		innerCtx, extractSpan := startExtractSpan(ctx, protocol)
		// 连接级探测器一次可产出 0..N 条消息，未成形数据留在会话内部或共享 bufio 中
		if isConnection {
			var session detectors.ConnectionDetector
			if factory, isSessionFactory := supposer.(detectors.ConnectionSessionFactory); isSessionFactory {
				session = factory.NewSession(r.client.brw.Reader, r.server.brw.Reader, r.Meta())
			} else {
				session = supposer.(detectors.ConnectionDetector)
			}
			var items []detectors.BatchItem
			items, dErr = session.ExtractBatch(innerCtx, r.client.brw.Reader, r.server.brw.Reader)
			if errors.Is(dErr, detectors.ErrProtocolMismatch) {
				// 前缀误命中：未消费任何数据，回退到下一个检测器
				endSpan(extractSpan, nil)
				recordDetectorMismatch(innerCtx, protocol)
				continue
			}
			endSpan(extractSpan, &dErr)
			if dErr != nil {
				recordExtractFailure(innerCtx, protocol, dErr)
				// 丢弃语义（如 h2 降级）需要该会话在收尾时把已解析出头的未收口流冲刷出来，
				// 因此本次提取虽然失败，仍先记录粘性会话供 parse 调用 Flush
				if errors.Is(dErr, detectors.ErrStreamDiscarded) {
					r.stickyProtocol, r.stickyDetector, r.stickySession = protocol, supposer, session
				}
				return nil, errors.WithStack(dErr)
			}
			// 命中即进入粘性选择：后续信号直接复用该会话，不再重复 Detect
			r.stickyProtocol, r.stickyDetector, r.stickySession = protocol, supposer, session
			recordDetectorHit(innerCtx, protocol)
			return &applicationBatch{protocol: protocol, detector: supposer, items: items}, nil
		}
		var clientPayload, serverPayload any
		clientPayload, serverPayload, dErr = supposer.Extract(
			innerCtx,
			r.client.brw.Reader,
			r.server.brw.Reader,
		)
		if dErr != nil {
			endSpan(extractSpan, &dErr)
			recordExtractFailure(innerCtx, protocol, dErr)
			return nil, errors.WithStack(dErr)
		}
		endSpan(extractSpan, nil)
		recordDetectorHit(innerCtx, protocol)
		return &applicationBatch{
			protocol: protocol,
			detector: supposer,
			items: []detectors.BatchItem{{
				ClientPayload: clientPayload,
				ServerPayload: serverPayload,
			}},
		}, nil
	}
	return nil, nil
}

// buildApplication 将一条提取结果组装为应用层对象，单条与批量路径共用。
func (r *Reassembler[P]) buildApplication(ctx context.Context, meta *n.BaseMeta, batch *applicationBatch, streamIndex uint32, item detectors.BatchItem) (any, error) {
	innerCtx, buildSpan := startBuildSpan(ctx, batch.protocol)
	app, err := batch.detector.Build(
		innerCtx,
		meta,
		r.Meta(),
		streamIndex,
		item.ClientPayload,
		item.ServerPayload,
		r.buildTailer,
	)
	if err != nil {
		endSpan(buildSpan, &err)
		recordAppExtractionError(innerCtx)
		return nil, errors.WithStack(err)
	}
	endSpan(buildSpan, nil)
	recordAppExtracted(innerCtx, string(batch.protocol))
	return app, nil
}

// reportIdleFlushed 把连接级会话累计的空闲超时冲刷数量换算成本次增量并记录指标。
// 非连接级会话或未实现 ConnectionIdleFlushReporter 的探测器不会产生空闲冲刷，直接跳过。
func (r *Reassembler[P]) reportIdleFlushed(ctx context.Context) {
	reporter, ok := r.stickySession.(detectors.ConnectionIdleFlushReporter)
	if !ok {
		return
	}
	total := reporter.IdleFlushed()
	if total <= r.idleFlushed {
		return
	}
	recordStreamsFlushed(ctx, detectors.FlushReasonIdle, total-r.idleFlushed)
	r.idleFlushed = total
}

// reportRefusedStreams 把连接级会话累计的被拒绝流数量换算成本次增量并记录指标。
// 被拒绝的流不产出任何业务对象（如 h2 并发流超限），只能靠该计数判断高并发下的丢行。
func (r *Reassembler[P]) reportRefusedStreams(ctx context.Context) {
	reporter, ok := r.stickySession.(detectors.ConnectionRefusedStreamReporter)
	if !ok {
		return
	}
	total := reporter.RefusedStreams()
	if total <= r.refusedStreams {
		return
	}
	recordH2RefusedStreams(ctx, total-r.refusedStreams)
	r.refusedStreams = total
}

// flushPending 触发连接级会话的强制收口，并把收口出的流逐条组装、投递到下游。
//
// 触发时机是流结束（信号通道关闭，正常收尾或超时回收）或连接降级：此时「只收到请求侧、
// 响应永不结束」的流仍留在会话的流表里，冲刷后即以无响应产出一行，而不是被永久丢弃。
// Flush 只使用内存中的流状态与已记录的时间戳，因此可在缓冲区已关闭时安全调用；
// ctx 已取消（强制 kill）时不冲刷，避免向已停止的下游发送；投递带 ctx 检查，不会无限阻塞。
func (r *Reassembler[P]) flushPending(
	ctx context.Context,
	meta *n.BaseMeta,
	streamIndex *uint32,
	dstChan chan<- any,
	reason detectors.FlushReason,
) {
	if ctx.Err() != nil {
		return
	}
	flusher, ok := r.stickySession.(detectors.ConnectionFlusher)
	if !ok {
		return
	}
	items := flusher.Flush(ctx)
	if len(items) == 0 {
		return
	}
	batch := &applicationBatch{protocol: r.stickyProtocol, detector: r.stickyDetector, items: items}
	delivered := 0
	for _, item := range items {
		app, err := r.buildApplication(ctx, meta, batch, *streamIndex, item)
		if err != nil {
			// 已进入收尾阶段，单条组装失败只记录日志，继续交付其余流
			r.logger.Ctx(ctx).Warnf("%s flush pending stream failed: %v", r.String(), err)
			continue
		}
		if app == nil {
			continue
		}
		select {
		case <-ctx.Done():
			recordStreamsFlushed(ctx, reason, delivered)
			return
		case dstChan <- app:
			*streamIndex++
			delivered++
		}
	}
	recordStreamsFlushed(ctx, reason, delivered)
}

// extractRemainingOnClose 在信号通道关闭后尽力提取缓冲区中剩余的完整消息。
//
// 信号通道容量有限，生产侧在通道满时会丢弃信号；尾部消息的数据虽已写入缓冲区，
// 却不会再收到信号驱动，若收尾只冲刷连接级会话，这些消息会随流结束一起丢失。
// 因此这里在收尾阶段主动排空一次：与常规路径一致，单条组装失败只记录日志并继续；
// ctx 已取消时立即停止，避免向已停止的下游投递。
func (r *Reassembler[P]) extractRemainingOnClose(
	ctx context.Context,
	meta *n.BaseMeta,
	streamIndex *uint32,
	dstChan chan<- any,
) {
	for {
		batch, err := r.extractApplication(ctx)
		// 空闲超时与被拒绝的流在批量提取内部即已产生，按会话累计值差分记录指标
		r.reportIdleFlushed(ctx)
		r.reportRefusedStreams(ctx)
		if err != nil {
			if errors.Is(err, detectors.ErrDataIncomplete) {
				return
			}
			// 收尾阶段不再向上传播错误：丢弃策略或解析失败都不影响已成形消息的交付
			r.logger.Ctx(ctx).Warnf("%s final extraction failed: %v", r.String(), err)
			return
		}
		// 无命中或无进展（连接级探测器本轮未成形新消息）时结束排空，
		// 未收口的部分交由 flushPending 处理
		if batch == nil || len(batch.items) == 0 {
			return
		}
		for _, item := range batch.items {
			app, bErr := r.buildApplication(ctx, meta, batch, *streamIndex, item)
			if bErr != nil {
				r.logger.Ctx(ctx).Warnf("%s final build failed: %v", r.String(), bErr)
				continue
			}
			if app == nil {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case dstChan <- app:
				*streamIndex++
			}
		}
	}
}

// parse 解析TCP流中的应用层数据，将提取的应用层对象发送到目标通道。
// 该方法是一个事件循环，监听信号通道和上下文取消信号，当收到信号时尝试从TCP流中
// 提取应用层数据。它使用extractApplication方法进行实际的协议识别和数据提取，
// 然后将成功的应用层对象逐条发送到目标通道供后续处理使用。
//
// 参数:
//   - ctx: 上下文对象，用于传递取消信号和超时控制
//   - meta: 基础元数据，包含租户、捕获器名称、版本号等系统信息
//   - dstChan: 目标通道，用于发送成功提取的应用层对象
//
// 返回值:
//   - error: 致命错误时返回错误信息；上下文取消、流被丢弃或正常关闭时返回nil
//
// 错误处理策略:
//   - 可重试错误（ErrDataIncomplete、DeadlineExceeded、Canceled）：continue 等待下次信号重试
//   - 丢弃策略（ErrStreamDiscarded，如加密流量、h2 降级）：记录指标后 return nil，提前结束该流
//   - 其他致命错误：return error 向上传播
//
// 注意:
//   - 该方法在单独的goroutine中运行，监听信号通道和上下文取消
//   - 信号通道用于通知解析器有新的数据到达，需要重新尝试协议识别
//   - 目标通道应该是缓冲通道，避免阻塞解析器的运行
//   - 每次收到信号都会尝试提取应用层数据，即使数据可能不完整
//   - 一次信号可产出 0..N 条对象（连接级探测器批量产出），streamIndex 逐条递增；
//     空批次不投递任何对象，也不阻塞下一次信号
//   - 信号通道关闭（正常收尾/超时回收）时先排空缓冲区中已到达的完整消息，
//     再冲刷未收口流后退出：信号通道满时生产侧会丢弃信号，仅靠信号驱动会丢尾部消息；
//     未收口的「只收到请求侧」流不会被永久丢弃；ctx 取消（强制 kill）时不做排空与冲刷，
//     避免向已停止的下游发送
//   - 应用层协议推测器可能需要在多个数据包到达后才能成功识别协议
//   - NetworkStack帧记录已在Side.appendPacket中即时写入dstChan，无需在此刷新
func (r *Reassembler[P]) parse(ctx context.Context, meta *n.BaseMeta, signalChan <-chan any, dstChan chan<- any) error {
	ctx, span := startParseSpan(ctx)
	defer endSpan(span, nil)
	defer recordReassemblerCompleted(ctx)
	streamIndex := uint32(0)
	for {
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-signalChan:
			if !ok {
				// 流结束（signalChan被关闭）：先取出缓冲区中剩余的完整消息，再把仍未收口的流
				// 按无响应产出后正常退出
				r.extractRemainingOnClose(ctx, meta, &streamIndex, dstChan)
				r.flushPending(ctx, meta, &streamIndex, dstChan, detectors.FlushReasonEOF)
				return nil
			}
			batch, err := r.extractApplication(ctx)
			// 空闲超时与被拒绝的流在批量提取内部即已产生，按会话累计值差分记录指标
			r.reportIdleFlushed(ctx)
			r.reportRefusedStreams(ctx)
			if err != nil {
				if errors.Is(err, detectors.ErrDataIncomplete) {
					continue
				}
				// 按策略丢弃（如加密流量、h2 降级）：先冲刷已解析出头的未收口流，再提前释放该流
				if errors.Is(err, detectors.ErrStreamDiscarded) {
					r.logger.Ctx(ctx).Debugf("%s discarded by policy, release reassembly buffers", r.String())
					r.flushPending(ctx, meta, &streamIndex, dstChan, detectors.FlushReasonDegraded)
					return nil
				}
				return errors.WithStack(err)
			}
			if batch == nil {
				continue
			}
			for _, item := range batch.items {
				app, bErr := r.buildApplication(ctx, meta, batch, streamIndex, item)
				if bErr != nil {
					return errors.WithStack(bErr)
				}
				if app == nil {
					continue
				}
				select {
				case <-ctx.Done():
					return nil
				case dstChan <- app:
					streamIndex++
				}
			}
		}
	}
}
