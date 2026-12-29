// Package totel 提供抓包链路（capture）的 OpenTelemetry 埋点：scope/span 名称常量、span 辅助函数与指标记录函数。
package totel

import (
	"context"
	"fmt"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// 抓包链路的 OpenTelemetry scope 与 span 名称常量。
const (
	// ScopeName 抓包链路的 tracer/meter scope 名称
	ScopeName = base.GlobalPrefix + "-capture"
	// SpanRun Run 生命周期的 span 名称
	SpanRun = "capture.run"
	// SpanWatch watch 监控循环的 span 名称
	SpanWatch = "capture.watch"
	// SpanFeedback feedback 流的 span 名称
	SpanFeedback = "capture.feedback"
	// SpanUpload upload 生命周期的 span 名称
	SpanUpload = "capture.upload"
	// SpanPacketHandler 数据包处理器的 span 名称
	SpanPacketHandler = "capture.packet_handler"
	// SpanCapture 抓包阶段的 span 名称
	SpanCapture = "capture.capture"
	// SpanDump dump 循环的 span 名称
	SpanDump = "capture.dump"
	// SpanDumpOne 单个数据段 dump 的 span 名称
	SpanDumpOne = "capture.dump_one"
	// SpanUploadFile 上传循环的 span 名称
	SpanUploadFile = "capture.upload_file"
	// SpanUploadOne 单个对象上传的 span 名称
	SpanUploadOne = "capture.upload_one"
)

var (
	once sync.Once
	// ---------- 指标 ----------
	// segmentsDumpedCounter 统计 dump 出的数据段文件数量
	segmentsDumpedCounter metric.Int64Counter
	// segmentsUploadedCounter 统计成功上传到 S3 的数据段数量
	segmentsUploadedCounter metric.Int64Counter
	// packetsCapturedCounter 统计捕获的原始数据包数量
	packetsCapturedCounter metric.Int64Counter
	// bytesCapturedCounter 统计捕获的数据字节数
	bytesCapturedCounter metric.Int64Counter
	// dumpErrorCounter 统计 dump 阶段错误次数
	dumpErrorCounter metric.Int64Counter
	// uploadErrorCounter 统计 upload 阶段错误次数
	uploadErrorCounter metric.Int64Counter
	// uploadRetriesCounter 统计分片上传的内部重试次数，按失败原因分流
	uploadRetriesCounter metric.Int64Counter
	// uploadPermanentFailureCounter 统计不可重试的上传失败次数（配置类错误）
	uploadPermanentFailureCounter metric.Int64Counter
	// outboxDepthGauge 记录进程内 outbox 当前积压的分片数
	outboxDepthGauge metric.Int64Gauge
	// outboxEvictedCounter 统计因超出 outbox 上限被淘汰的分片数
	outboxEvictedCounter metric.Int64Counter
	// outboxAbandonedCounter 统计退出时仍未上传成功、被保留在本地目录的分片数
	outboxAbandonedCounter metric.Int64Counter
	// xdpWakeupsCounter 统计 XDP 读路径主动唤醒内核的次数
	xdpWakeupsCounter metric.Int64Counter
	// xdpIdlePollsCounter 统计 XDP 读路径空转等待、未取到数据的次数
	xdpIdlePollsCounter metric.Int64Counter
	// xdpQueuesGauge 记录当前 AF_XDP 绑定的 RX 队列数
	xdpQueuesGauge metric.Int64Gauge
	// xdpRxDroppedCounter 统计内核侧因 ring 满等原因丢弃的包数
	xdpRxDroppedCounter metric.Int64Counter
	// xdpRxRingFullCounter 统计 RX ring 满的次数
	xdpRxRingFullCounter metric.Int64Counter
	// xdpRxInvalidDescsCounter 统计非法 RX 描述符数
	xdpRxInvalidDescsCounter metric.Int64Counter
	// xdpFillRingEmptyCounter 统计 Fill 环无可用描述符的次数
	xdpFillRingEmptyCounter metric.Int64Counter
	// dumpBacklogSegmentsGauge 记录待上传积压的分片数
	dumpBacklogSegmentsGauge metric.Int64Gauge
	// dumpBacklogBytesGauge 记录待上传积压的字节数
	dumpBacklogBytesGauge metric.Int64Gauge
	// captureFatalCounter 统计导致采集进程退出的不可恢复错误次数
	captureFatalCounter metric.Int64Counter
	// tlsFlowsCounter 按状态统计解密器的流状态迁移次数
	tlsFlowsCounter metric.Int64Counter
	// tlsRecordsDecryptedCounter 统计成功解密的 TLS 记录数
	tlsRecordsDecryptedCounter metric.Int64Counter
	// tlsRecordsFailedCounter 统计分帧或解密失败的 TLS 记录数
	tlsRecordsFailedCounter metric.Int64Counter
	// tlsPlaintextBytesCounter 统计解密后输出的明文字节数
	tlsPlaintextBytesCounter metric.Int64Counter
	// tlsDroppedBytesCounter 统计因无法解密而丢弃的密文字节数
	tlsDroppedBytesCounter metric.Int64Counter
	// tlsAuthFailuresCounter 统计记录认证、完整性或填充校验失败的次数
	tlsAuthFailuresCounter metric.Int64Counter
)

// TLSStatsDelta 是一次解密统计采样得到的累计计数增量。
type TLSStatsDelta struct {
	// AwaitingKey 本区间进入等待密钥状态的流数。
	AwaitingKey int64
	// Decrypting 本区间进入解密状态的流数。
	Decrypting int64
	// Passthrough 本区间进入明文透传状态的流数。
	Passthrough int64
	// Broken 本区间因解密或协议错误进入失败状态的流数。
	Broken int64
	// Dropped 本区间因无法解密而丢弃原始密文的流数。
	Dropped int64
	// Evicted 本区间被空闲或容量策略淘汰的流数。
	Evicted int64
	// RecordsDecrypted 本区间成功解密的 TLS 记录数。
	RecordsDecrypted int64
	// RecordsFailed 本区间分帧或解密失败的 TLS 记录数。
	RecordsFailed int64
	// PlaintextBytes 本区间输出的明文字节数。
	PlaintextBytes int64
	// DroppedBytes 本区间丢弃的密文字节数。
	DroppedBytes int64
	// AuthFailures 本区间认证、完整性或填充校验失败次数。
	AuthFailures int64
}

// XDPStatsSnapshot 是一次采样得到的单队列 XDP 丢包计数增量。
type XDPStatsSnapshot struct {
	// QueueID 队列号。
	QueueID uint32
	// RxDropped 本区间丢弃的包数。
	RxDropped uint64
	// RxRingFull 本区间 RX ring 满的次数。
	RxRingFull uint64
	// RxInvalidDesc 本区间非法描述符数。
	RxInvalidDesc uint64
	// FillRingEmpty 本区间 Fill 环无描述符的次数。
	FillRingEmpty uint64
}

// InitMetrics 初始化抓包链路的 OpenTelemetry 指标，仅执行一次。
func InitMetrics() {
	once.Do(initMetrics)
}

func initMetrics() {
	var err, e error
	meter := otel.Meter(ScopeName)

	segmentsDumpedCounter, e = meter.Int64Counter(
		"capture.segments.dumped",
		metric.WithDescription("Total number of capture file segments dumped"),
		metric.WithUnit("{segment}"),
	)
	err = errors.Join(err, e)

	segmentsUploadedCounter, e = meter.Int64Counter(
		"capture.segments.uploaded",
		metric.WithDescription("Total number of capture file segments uploaded to S3"),
		metric.WithUnit("{segment}"),
	)
	err = errors.Join(err, e)

	packetsCapturedCounter, e = meter.Int64Counter(
		"capture.packets.captured",
		metric.WithDescription("Total number of raw packets captured"),
		metric.WithUnit("{packet}"),
	)
	err = errors.Join(err, e)

	bytesCapturedCounter, e = meter.Int64Counter(
		"capture.bytes.captured",
		metric.WithDescription("Total number of bytes captured"),
		metric.WithUnit("By"),
	)
	err = errors.Join(err, e)

	dumpErrorCounter, e = meter.Int64Counter(
		"capture.dump.errors",
		metric.WithDescription("Total number of dump phase errors"),
		metric.WithUnit("{error}"),
	)
	err = errors.Join(err, e)

	uploadErrorCounter, e = meter.Int64Counter(
		"capture.upload.errors",
		metric.WithDescription("Total number of upload phase errors"),
		metric.WithUnit("{error}"),
	)
	err = errors.Join(err, e)

	uploadRetriesCounter, e = meter.Int64Counter(
		"capture.upload.retries",
		metric.WithDescription("Total number of in-segment upload retries"),
		metric.WithUnit("{retry}"),
	)
	err = errors.Join(err, e)

	uploadPermanentFailureCounter, e = meter.Int64Counter(
		"capture.upload.permanent_failures",
		metric.WithDescription("Total number of non-retryable upload failures"),
		metric.WithUnit("{error}"),
	)
	err = errors.Join(err, e)

	outboxDepthGauge, e = meter.Int64Gauge(
		"capture.upload.outbox.depth",
		metric.WithDescription("Current number of segments waiting in the in-process outbox"),
		metric.WithUnit("{segment}"),
	)
	err = errors.Join(err, e)

	outboxEvictedCounter, e = meter.Int64Counter(
		"capture.upload.outbox.evicted",
		metric.WithDescription("Total number of segments evicted from the outbox due to size limits"),
		metric.WithUnit("{segment}"),
	)
	err = errors.Join(err, e)

	outboxAbandonedCounter, e = meter.Int64Counter(
		"capture.upload.outbox.abandoned",
		metric.WithDescription("Total number of segments left on local disk because the outbox could not be flushed"),
		metric.WithUnit("{segment}"),
	)
	err = errors.Join(err, e)

	xdpWakeupsCounter, e = meter.Int64Counter(
		"capture.xdp.wakeups",
		metric.WithDescription("Total number of kernel wakeups issued by the XDP read path"),
		metric.WithUnit("{wakeup}"),
	)
	err = errors.Join(err, e)

	xdpIdlePollsCounter, e = meter.Int64Counter(
		"capture.xdp.idle_polls",
		metric.WithDescription("Total number of XDP idle polls that produced no packet"),
		metric.WithUnit("{poll}"),
	)
	err = errors.Join(err, e)

	xdpQueuesGauge, e = meter.Int64Gauge(
		"capture.xdp.queues",
		metric.WithDescription("Number of RX queues bound to AF_XDP sockets"),
		metric.WithUnit("{queue}"),
	)
	err = errors.Join(err, e)

	xdpRxDroppedCounter, e = meter.Int64Counter(
		"capture.xdp.rx_dropped",
		metric.WithDescription("Total number of packets dropped in the kernel receive path"),
		metric.WithUnit("{packet}"),
	)
	err = errors.Join(err, e)

	xdpRxRingFullCounter, e = meter.Int64Counter(
		"capture.xdp.rx_ring_full",
		metric.WithDescription("Total number of times the RX ring was full"),
		metric.WithUnit("{event}"),
	)
	err = errors.Join(err, e)

	xdpRxInvalidDescsCounter, e = meter.Int64Counter(
		"capture.xdp.rx_invalid_descs",
		metric.WithDescription("Total number of invalid RX descriptors"),
		metric.WithUnit("{descriptor}"),
	)
	err = errors.Join(err, e)

	xdpFillRingEmptyCounter, e = meter.Int64Counter(
		"capture.xdp.fill_ring_empty",
		metric.WithDescription("Total number of times the fill ring had no descriptors available"),
		metric.WithUnit("{event}"),
	)
	err = errors.Join(err, e)

	dumpBacklogSegmentsGauge, e = meter.Int64Gauge(
		"capture.dump.backlog.segments",
		metric.WithDescription("Current number of segments written but not yet uploaded"),
		metric.WithUnit("{segment}"),
	)
	err = errors.Join(err, e)

	dumpBacklogBytesGauge, e = meter.Int64Gauge(
		"capture.dump.backlog.bytes",
		metric.WithDescription("Current bytes of segments written but not yet uploaded"),
		metric.WithUnit("By"),
	)
	err = errors.Join(err, e)

	captureFatalCounter, e = meter.Int64Counter(
		"capture.fatal",
		metric.WithDescription("Total number of unrecoverable capture errors that terminate the process"),
		metric.WithUnit("{error}"),
	)
	err = errors.Join(err, e)

	tlsFlowsCounter, e = meter.Int64Counter(
		"capture.tls.flows",
		metric.WithDescription("Total number of TLS decryptor flow state transitions, attributed by state"),
		metric.WithUnit("{flow}"),
	)
	err = errors.Join(err, e)

	tlsRecordsDecryptedCounter, e = meter.Int64Counter(
		"capture.tls.records.decrypted",
		metric.WithDescription("Total number of TLS records decrypted successfully"),
		metric.WithUnit("{record}"),
	)
	err = errors.Join(err, e)

	tlsRecordsFailedCounter, e = meter.Int64Counter(
		"capture.tls.records.failed",
		metric.WithDescription("Total number of TLS records that failed framing or decryption"),
		metric.WithUnit("{record}"),
	)
	err = errors.Join(err, e)

	tlsPlaintextBytesCounter, e = meter.Int64Counter(
		"capture.tls.plaintext.bytes",
		metric.WithDescription("Total plaintext bytes emitted by the TLS decryptor"),
		metric.WithUnit("By"),
	)
	err = errors.Join(err, e)

	tlsDroppedBytesCounter, e = meter.Int64Counter(
		"capture.tls.dropped.bytes",
		metric.WithDescription("Total ciphertext bytes dropped because the flow could not be decrypted"),
		metric.WithUnit("By"),
	)
	err = errors.Join(err, e)

	tlsAuthFailuresCounter, e = meter.Int64Counter(
		"capture.tls.auth_failures",
		metric.WithDescription("Total number of TLS record authentication, integrity or padding failures"),
		metric.WithUnit("{error}"),
	)
	err = errors.Join(err, e)

	if err != nil {
		panic(fmt.Errorf("capture otel metrics init failed: %w", err))
	}
}

// ---------------------------------------------------------------------------
// Span 辅助函数
// ---------------------------------------------------------------------------

// StartRunSpan 在 CaptureClient.Run 中创建 span。
func StartRunSpan(ctx context.Context, resource string) (context.Context, trace.Span) {
	tracer := otel.Tracer(ScopeName)
	ctx, span := tracer.Start(ctx, SpanRun,
		trace.WithAttributes(
			attribute.String("capture.resource", resource),
		),
	)
	return ctx, span
}

// StartWatchSpan 在 watch 监控循环中创建 span。
func StartWatchSpan(ctx context.Context, resource string) (context.Context, trace.Span) {
	tracer := otel.Tracer(ScopeName)
	ctx, span := tracer.Start(ctx, SpanWatch,
		trace.WithAttributes(
			attribute.String("capture.resource", resource),
		),
	)
	return ctx, span
}

// StartFeedbackSpan 在 feedback 流中创建 span。
func StartFeedbackSpan(ctx context.Context, sessionID string) (context.Context, trace.Span) {
	tracer := otel.Tracer(ScopeName)
	ctx, span := tracer.Start(ctx, SpanFeedback,
		trace.WithAttributes(
			attribute.String("capture.session_id", sessionID),
		),
	)
	return ctx, span
}

// StartUploadSpan 在 upload 生命周期管理中创建 span。
func StartUploadSpan(ctx context.Context, resource, sessionID string) (context.Context, trace.Span) {
	tracer := otel.Tracer(ScopeName)
	ctx, span := tracer.Start(ctx, SpanUpload,
		trace.WithAttributes(
			attribute.String("capture.resource", resource),
			attribute.String("capture.session_id", sessionID),
		),
	)
	return ctx, span
}

// StartPacketHandlerSpan 在 uploadPacketHandler 中创建 span。
func StartPacketHandlerSpan(ctx context.Context, device string, configVersion int64) (context.Context, trace.Span) {
	tracer := otel.Tracer(ScopeName)
	ctx, span := tracer.Start(ctx, SpanPacketHandler,
		trace.WithAttributes(
			attribute.String("capture.device", device),
			attribute.Int64("capture.config_version", configVersion),
		),
	)
	return ctx, span
}

// StartCaptureSpan 在 capturer.capture 中创建 span。
func StartCaptureSpan(ctx context.Context) (context.Context, trace.Span) {
	tracer := otel.Tracer(ScopeName)
	return tracer.Start(ctx, SpanCapture)
}

// StartDumpSpan 在 dump 循环中创建 span。
func StartDumpSpan(ctx context.Context) (context.Context, trace.Span) {
	tracer := otel.Tracer(ScopeName)
	return tracer.Start(ctx, SpanDump)
}

// StartDumpOneSpan 在 dumpOne 中创建 span。
func StartDumpOneSpan(ctx context.Context, filePath string) (context.Context, trace.Span) {
	tracer := otel.Tracer(ScopeName)
	ctx, span := tracer.Start(ctx, SpanDumpOne,
		trace.WithAttributes(
			attribute.String("capture.file_path", filePath),
		),
	)
	return ctx, span
}

// StartUploadFileSpan 在 upload 循环中创建 span。
func StartUploadFileSpan(ctx context.Context) (context.Context, trace.Span) {
	tracer := otel.Tracer(ScopeName)
	return tracer.Start(ctx, SpanUploadFile)
}

// StartUploadOneSpan 在 uploadOne 中创建 span。
func StartUploadOneSpan(ctx context.Context, objectKey string) (context.Context, trace.Span) {
	tracer := otel.Tracer(ScopeName)
	ctx, span := tracer.Start(ctx, SpanUploadOne,
		trace.WithAttributes(
			attribute.String("capture.object_key", objectKey),
		),
	)
	return ctx, span
}

// ---------------------------------------------------------------------------
// Metrics 记录辅助函数
// ---------------------------------------------------------------------------

// RecordSegmentDumped 记录一次 dump 数据段完成。
func RecordSegmentDumped(ctx context.Context, packetCount int, byteCount int) {
	segmentsDumpedCounter.Add(ctx, 1)
	packetsCapturedCounter.Add(ctx, int64(packetCount))
	bytesCapturedCounter.Add(ctx, int64(byteCount))
}

// RecordSegmentUploaded 记录一次 S3 上传完成。
func RecordSegmentUploaded(ctx context.Context, size int64) {
	segmentsUploadedCounter.Add(ctx, 1)
}

// RecordDumpError 记录一次 dump 错误。
func RecordDumpError(ctx context.Context) {
	dumpErrorCounter.Add(ctx, 1)
}

// RecordUploadError 记录一次 upload 错误。
func RecordUploadError(ctx context.Context) {
	uploadErrorCounter.Add(ctx, 1)
}

// RecordUploadRetry 记录一次分片上传的内部重试，reason 为失败原因分类。
func RecordUploadRetry(ctx context.Context, reason string) {
	uploadRetriesCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

// RecordUploadPermanentFailure 记录一次不可重试的上传失败（配置类错误）。
func RecordUploadPermanentFailure(ctx context.Context) {
	uploadPermanentFailureCounter.Add(ctx, 1)
}

// RecordOutboxDepth 记录 outbox 当前的积压分片数。
func RecordOutboxDepth(ctx context.Context, segments int64) {
	outboxDepthGauge.Record(ctx, segments)
}

// RecordOutboxEvicted 记录被淘汰出 outbox 的分片数。
func RecordOutboxEvicted(ctx context.Context, segments int64) {
	outboxEvictedCounter.Add(ctx, segments)
}

// RecordOutboxAbandoned 记录退出时未能上传、被保留在本地目录的分片数。
func RecordOutboxAbandoned(ctx context.Context, segments int64) {
	outboxAbandonedCounter.Add(ctx, segments)
}

// RecordXdpWakeup 记录一次 XDP 读路径的内核唤醒。
// wire 后端可被基准测试单独使用，此时指标尚未初始化，因此对空仪器静默跳过。
func RecordXdpWakeup(ctx context.Context) {
	if xdpWakeupsCounter == nil {
		return
	}
	xdpWakeupsCounter.Add(ctx, 1)
}

// RecordXdpIdlePoll 记录一次未取到数据的 XDP 空闲轮询。
func RecordXdpIdlePoll(ctx context.Context) {
	if xdpIdlePollsCounter == nil {
		return
	}
	xdpIdlePollsCounter.Add(ctx, 1)
}

// RecordXdpQueues 记录当前 AF_XDP 绑定的 RX 队列数。
func RecordXdpQueues(ctx context.Context, queues int64) {
	if xdpQueuesGauge == nil {
		return
	}
	xdpQueuesGauge.Record(ctx, queues)
}

// RecordXdpQueueStats 按队列导出 XDP 丢包计数增量。
func RecordXdpQueueStats(ctx context.Context, stats XDPStatsSnapshot) {
	attrs := metric.WithAttributes(attribute.Int("queue", int(stats.QueueID)))
	if stats.RxDropped > 0 && xdpRxDroppedCounter != nil {
		xdpRxDroppedCounter.Add(ctx, int64(stats.RxDropped), attrs)
	}
	if stats.RxRingFull > 0 && xdpRxRingFullCounter != nil {
		xdpRxRingFullCounter.Add(ctx, int64(stats.RxRingFull), attrs)
	}
	if stats.RxInvalidDesc > 0 && xdpRxInvalidDescsCounter != nil {
		xdpRxInvalidDescsCounter.Add(ctx, int64(stats.RxInvalidDesc), attrs)
	}
	if stats.FillRingEmpty > 0 && xdpFillRingEmptyCounter != nil {
		xdpFillRingEmptyCounter.Add(ctx, int64(stats.FillRingEmpty), attrs)
	}
}

// RecordDumpBacklog 记录待上传积压的分片数与字节数。
func RecordDumpBacklog(ctx context.Context, segments, bytes int64) {
	if dumpBacklogSegmentsGauge != nil {
		dumpBacklogSegmentsGauge.Record(ctx, segments)
	}
	if dumpBacklogBytesGauge != nil {
		dumpBacklogBytesGauge.Record(ctx, bytes)
	}
}

// RecordCaptureFatal 记录一次导致采集进程退出的不可恢复错误，reason 取 FatalReason 分类。
func RecordCaptureFatal(ctx context.Context, reason string) {
	if captureFatalCounter == nil {
		return
	}
	captureFatalCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

// RecordTLSStats 记录一次解密统计采样增量：流状态按 state 维度分流，
// 记录与字节计数各自独立，便于判断 keylog 覆盖范围与解密损耗环节。
func RecordTLSStats(ctx context.Context, delta TLSStatsDelta) {
	if tlsFlowsCounter != nil {
		for _, item := range [...]struct {
			state string
			value int64
		}{
			{"awaiting_key", delta.AwaitingKey},
			{"decrypting", delta.Decrypting},
			{"passthrough", delta.Passthrough},
			{"broken", delta.Broken},
			{"dropped", delta.Dropped},
			{"evicted", delta.Evicted},
		} {
			if item.value > 0 {
				tlsFlowsCounter.Add(ctx, item.value, metric.WithAttributes(attribute.String("state", item.state)))
			}
		}
	}
	if delta.RecordsDecrypted > 0 && tlsRecordsDecryptedCounter != nil {
		tlsRecordsDecryptedCounter.Add(ctx, delta.RecordsDecrypted)
	}
	if delta.RecordsFailed > 0 && tlsRecordsFailedCounter != nil {
		tlsRecordsFailedCounter.Add(ctx, delta.RecordsFailed)
	}
	if delta.PlaintextBytes > 0 && tlsPlaintextBytesCounter != nil {
		tlsPlaintextBytesCounter.Add(ctx, delta.PlaintextBytes)
	}
	if delta.DroppedBytes > 0 && tlsDroppedBytesCounter != nil {
		tlsDroppedBytesCounter.Add(ctx, delta.DroppedBytes)
	}
	if delta.AuthFailures > 0 && tlsAuthFailuresCounter != nil {
		tlsAuthFailuresCounter.Add(ctx, delta.AuthFailures)
	}
}

// ---------------------------------------------------------------------------
// 通用 span 工具
// ---------------------------------------------------------------------------

// EndSpan 安全结束 span，并在发生错误时记录错误状态。
func EndSpan(span trace.Span, errPtr *error) {
	if span == nil {
		return
	}
	if errPtr != nil && *errPtr != nil {
		span.RecordError(*errPtr)
		span.SetStatus(codes.Error, (*errPtr).Error())
	}
	span.End()
}
