// 本文件实现单次抓包会话的落盘 / 上传两阶段流水线：capturer 按配置经 pcapgo 把数据包写入
// pcap 分片、经 Zstd + AES-GCM 管道边压缩边加密，再由上传阶段发往 S3 并清理临时文件；
// 含落盘 / 上传通知载体 notice。
package capture

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/gopacket/gopacket/layers"
	"github.com/gopacket/gopacket/pcapgo"
	"github.com/minio/minio-go/v7"

	"zhongkuisec.com/zhongkui/internal/adapter/capture/totel"
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/combine"
	"zhongkuisec.com/zhongkui/internal/pkg/errgroupx"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// capturer 负责抓取网络数据包并将其导出、压缩、上传到S3存储
// 该结构体封装了完整的抓包流程，包括：
// 1. 数据包捕获和导出到pcap文件
// 2. 文件压缩（使用zstd算法）
// 3. 上传到S3兼容的对象存储
// 4. 清理临时文件
// 每个capturer实例对应一次完整的抓包会话，包含唯一的会话ID和时间戳
type capturer struct {
	resource *reporter_v1.ResourceRaw

	uploadCfg *UploadConfig

	// logger 日志记录器，用于记录抓包过程中的关键事件和错误信息
	// 支持不同级别的日志记录（DEBUG、INFO、WARN、ERROR）
	logger *logging.Logger

	// s3 S3客户端，用于与S3兼容的对象存储服务进行交互
	// 负责文件上传、元数据设置和过期策略管理
	s3 objectUploader

	// outbox 进程内待上传队列，承接重试耗尽的分片；nil 表示不上交（直接向上暴露错误）
	outbox *outbox

	// sessionID 会话标识符，唯一标识本次抓包会话
	// 使用HexUUID格式，用于生成文件名和S3对象键名
	sessionID serializer.HexUUID

	// linkType 链路类型，定义网络接口的数据链路层协议类型
	// 如Ethernet、PPP、Raw等，影响pcap文件头的写入
	linkType layers.LinkType

	// trackFile 文件追踪回调，在 dump 阶段创建临时文件后调用，将文件路径注册到 CaptureClient 的待清理集合
	trackFile func(string)

	// untrackFile 文件追踪回调，在 upload 阶段成功删除临时文件后调用，将文件路径从待清理集合中移除
	untrackFile func(string)

	// stats 抓包统计收集器，用于在命令行调试模式下累计全局抓包指标
	// 当 stats 为 nil 时，不进行统计收集（默认行为）
	stats *CaptureStats

	// backlogSegments / backlogBytes 记录已落盘但尚未上传成功的分片，用于导出积压指标
	backlogSegments atomic.Int64
	backlogBytes    atomic.Int64
}

type notice struct {
	ts          time.Time
	cryptoKey   string
	packetCount int
	byteCount   int
}

// filePath 生成压缩文件的完整路径
// 该方法根据配置中的临时目录、会话ID和时间戳生成唯一的压缩文件名
// 返回值：压缩文件的完整绝对路径
func (c *capturer) filePath(ts time.Time) string {
	return filepath.Join(
		c.uploadCfg.DumpDir,
		fmt.Sprintf(
			"%d.%s.%s",
			ts.UnixMilli(),
			c.sessionID.String(),
			combine.FileExt,
		),
	)
}

// 构建唯一的对象存储键名
func (c *capturer) objectKey(ts time.Time) string {
	return s3.BuildCaptureObjectKey(
		c.resource.Tenant,
		c.resource.Name,
		c.resource.Version,
		ts,
		c.sessionID,
	)
}

// capture 执行完整的抓包流程：导出数据包到pcap文件、压缩、上传到S3存储
// 该方法实现了数据包处理的三阶段流水线：
// 1. 导出阶段：将原始数据包写入pcap格式的临时文件
// 2. 压缩阶段：使用zstd算法压缩pcap文件，减少存储和传输开销
// 3. 上传阶段：将压缩后的文件上传到S3对象存储，并设置过期时间
//
// 参数：
//
//	packets <- 数据包通道，提供需要处理的数据包流
//	  通道关闭表示数据包流结束，触发后续处理流程
//
// 返回值：
//
//	error <- 如果任何阶段失败，返回包含堆栈信息的错误
//	  成功时返回nil，并通过uploadChan通知上传完成
//
// 错误处理：
//   - 每个阶段都有独立的错误处理，确保错误信息包含堆栈跟踪
//   - 使用defer确保临时文件在函数退出时被清理
//   - 如果中间阶段失败，后续阶段不会执行，但已创建的临时文件会被清理
//
// 并发安全：
//   - 该方法不是线程安全的，每个capturer实例应独立使用
//   - 数据包通道的读取是阻塞的，直到通道关闭或上下文取消
func (c *capturer) capture(ctx context.Context, ws wire.Wire, uploadChan chan<- notice) error {
	ctx, span := totel.StartCaptureSpan(ctx)
	var err error
	defer totel.EndSpan(span, &err)

	wg, ctx := errgroupx.WithContext(ctx)
	dumpChan := make(chan notice, 10)
	wg.GoNamed("dump", func() error {
		defer close(dumpChan)
		// 第一阶段：数据包捕获/压缩/加密到指定文件
		return c.dump(ctx, ws, dumpChan)
	})
	wg.GoNamed("upload", func() error {
		// 第三阶段：文件上传到S3
		return c.upload(ctx, dumpChan, uploadChan)
	})
	if err = wg.Wait(); err != nil {
		return errors.WithStack(err)
	}

	// 返回nil表示所有阶段都成功完成
	return nil
}

func (c *capturer) dumpOne(ctx context.Context, ws wire.Wire, filePath string, cryptoKey []byte) (packetCount int, byteCount int, err error) {
	ctx, span := totel.StartDumpOneSpan(ctx, filePath)
	packetCount = 0
	byteCount = 0
	defer func() {
		if err != nil {
			totel.RecordDumpError(ctx)
		} else {
			totel.RecordSegmentDumped(ctx, packetCount, byteCount)
			if c.stats != nil {
				// 数据包数和字节数已在循环中通过 RecordPacket 实时统计，此处仅增加 segment 计数
				c.stats.RecordSegment()
			}
		}
		totel.EndSpan(span, &err)
	}()

	var file *os.File
	file, err = os.Create(filePath)
	if err != nil {
		return 0, 0, errors.WithStack(err)
	}
	// Close 的错误（写入失败 / 刷盘失败）同样意味着分片不完整，必须并入返回值。
	defer func() {
		if closeErr := file.Close(); closeErr != nil && err == nil {
			err = errors.WithStack(closeErr)
		}
	}()
	if c.trackFile != nil {
		c.trackFile(filePath)
	}
	// 带缓冲区的写入器，实现批量写入文件
	buffer := bufio.NewWriterSize(file, int(c.uploadCfg.WriteBufferSize))
	// 注册顺序保证 LIFO 执行：wc.Close（刷加密尾部）→ buffer.Flush → file.Close。
	defer func() {
		if flushErr := buffer.Flush(); flushErr != nil && err == nil {
			err = errors.WithStack(flushErr)
		}
	}()
	// 流式压缩加密层，实现分块压缩后加密
	pipeline, err := combine.NewZstdAESGCMPipelineWithLevel(cryptoKey, c.uploadCfg.EncoderLevel)
	if err != nil {
		return 0, 0, errors.WithStack(err)
	}
	wc, err := pipeline.CompressEncrypt(buffer)
	if err != nil {
		return 0, 0, errors.WithStack(err)
	}
	defer func() {
		if closeErr := wc.Close(); closeErr != nil && err == nil {
			err = errors.WithStack(closeErr)
		}
	}()

	// 压缩加密后的写入器，实现批量写入文件
	writer := pcapgo.NewWriter(wc)
	// 文件头使用 Wire 报告的有效快照长度；解密装饰器会确保其足以容纳合成帧。
	snapLen := ws.SnapLen()
	if err := writer.WriteFileHeader(snapLen, c.linkType); err != nil {
		return 0, 0, errors.WithStack(err)
	}
	c.logger.Ctx(ctx).Infof(
		"header {snap length: %d, link type: %s} is write to pcap file %s",
		snapLen,
		c.linkType,
		filePath,
	)

	timer := time.NewTimer(c.uploadCfg.IntervalTimeout)
	defer timer.Stop()

	packetCount = 0
	byteCount = 0
	for {
		select {
		case <-ctx.Done():
			return packetCount, byteCount, nil
		case <-timer.C:
			return packetCount, byteCount, nil
		default:
		}
		packet := ws.ZeroCopyReadPacketData()
		if packet == nil {
			break
		}
		if packet.Err != nil {
			if packet.HasNext() {
				continue
			}
			return 0, 0, errors.WithStack(packet.Err)
		}
		// 帧直接引用后端缓冲（AF_XDP 为 UMEM 帧），写完立即归还，否则该队列可用帧会耗尽。
		writeErr := writer.WritePacket(packet.CaptureInfo, packet.Data)
		frameLen := len(packet.Data)
		packet.Release()
		if writeErr != nil {
			return 0, 0, errors.WithStack(writeErr)
		}

		// 包数、字节数、实时统计和分片轮换按实际写出帧计算。
		packetCount += 1
		byteCount += frameLen
		if c.stats != nil {
			c.stats.RecordPacket(frameLen)
		}
		if uint32(byteCount) > uint32(c.uploadCfg.SegmentMaxBytes) || uint(packetCount) > c.uploadCfg.PacketCount {
			break
		}
	}

	return packetCount, byteCount, nil
}

func (c *capturer) dump(ctx context.Context, ws wire.Wire, notifyChan chan<- notice) (err error) {
	ctx, span := totel.StartDumpSpan(ctx)
	defer totel.EndSpan(span, &err)
	for {
		ts := time.Now()
		filePath := c.filePath(ts)
		cryptoKey, e := crypto.GenerateRandomBase64String(32)
		if e != nil {
			err = e
			return errors.WithStack(e)
		}
		n := notice{
			ts:        ts,
			cryptoKey: cryptoKey,
		}
		select {
		case <-ctx.Done():
			return nil
		default:
			var packetCount, byteCount int
			packetCount, byteCount, err = c.dumpOne(ctx, ws, filePath, []byte(cryptoKey))
			n.packetCount = packetCount
			n.byteCount = byteCount
			if err != nil {
				return errors.WithStack(err)
			}
			// 分片落盘即计入待上传积压，上传成功或移交 outbox 时再调整。
			if info, statErr := os.Stat(filePath); statErr == nil {
				c.trackBacklog(ctx, 1, info.Size())
			}
			select {
			case <-ctx.Done():
				return nil
			case notifyChan <- n:
			}
			c.logger.Ctx(ctx).Infof("dump pcap file %s success", filePath)
		}
	}
}

// trackBacklog 调整待上传积压计数（segments / bytes 可为负），并把「待上传队列 + outbox」的总积压写入指标。
func (c *capturer) trackBacklog(ctx context.Context, segments, bytes int64) {
	queuedSegments := c.backlogSegments.Add(segments)
	queuedBytes := c.backlogBytes.Add(bytes)

	outboxSegments, outboxBytes := int64(0), int64(0)
	if c.outbox != nil {
		depth, size := c.outbox.Depth()
		outboxSegments, outboxBytes = int64(depth), size
	}
	totel.RecordDumpBacklog(ctx, queuedSegments+outboxSegments, queuedBytes+outboxBytes)
}

// uploadOne 上传单个分片：内部按配置做有限次退避重试，成功后删除本地文件并解除追踪。
// 失败时保留本地文件，由调用方决定交入 outbox 还是向上暴露错误。
func (c *capturer) uploadOne(ctx context.Context, objectKey, filePath string, n notice) (err error) {
	ctx, span := totel.StartUploadOneSpan(ctx, objectKey)
	var uploadedSize int64
	defer func() {
		if err != nil {
			totel.RecordUploadError(ctx)
		} else {
			totel.RecordSegmentUploaded(ctx, uploadedSize)
		}
		totel.EndSpan(span, &err)
	}()

	var info minio.UploadInfo
	info, err = c.uploadWithRetry(ctx, objectKey, filePath)
	if err != nil {
		return errors.WithStack(err)
	}
	uploadedSize = info.Size

	// 只有上传成功才删除本地文件：失败时保留文件，避免把「未上传」伪装成「已清理」。
	if removeErr := os.Remove(filePath); removeErr != nil {
		c.logger.Ctx(ctx).Errorf(`remove file %s error: %v`, filePath, removeErr)
	} else {
		c.logger.Ctx(ctx).Infof(`remove file %s success`, filePath)
		if c.untrackFile != nil {
			c.untrackFile(filePath)
		}
	}

	// 记录上传成功日志
	// ETag 在单次上传中等于文件内容的 MD5 哈希，下载侧可据此校验完整性
	c.logger.Ctx(ctx).Infof(
		`upload file %s to s3, size: %d, packets: %d, bytes: %d, etag: %s`,
		objectKey, info.Size, n.packetCount, n.byteCount, info.ETag,
	)
	return nil
}

// upload 消费 dump 阶段产出的分片通知并逐个上传。
// 可重试错误在重试耗尽后交入 outbox 继续重投（不阻塞 dump），配置类错误则向上暴露。
func (c *capturer) upload(ctx context.Context, sourceChan <-chan notice, notifyChan chan<- notice) (err error) {
	ctx, span := totel.StartUploadFileSpan(ctx)
	defer totel.EndSpan(span, &err)
	for {
		select {
		case <-ctx.Done():
			return nil
		case n, open := <-sourceChan:
			if !open {
				return nil
			}
			filePath := c.filePath(n.ts)
			objectKey := c.objectKey(n.ts)
			// 分片离开待上传队列：积压转为「正在上传」，移交 outbox 时由 outbox 深度继续计入。
			if info, statErr := os.Stat(filePath); statErr == nil {
				c.trackBacklog(ctx, -1, -info.Size())
			}
			e := c.uploadOne(ctx, objectKey, filePath, n)
			if e == nil {
				select {
				case <-ctx.Done():
					return nil
				case notifyChan <- n:
				}
				c.logger.Ctx(ctx).Infof(`upload file %s to %s success`, filePath, objectKey)
				continue
			}

			_, retryable := classifyUploadError(e)
			if !retryable || c.outbox == nil {
				// 配置类错误重投不会成功，交回上层让会话重启并暴露问题；分片文件已保留在本地。
				if !retryable {
					totel.RecordUploadPermanentFailure(ctx)
				}
				err = e
				return errors.WithStack(e)
			}

			c.outbox.Push(c.newOutboxSegment(objectKey, filePath, n))
			c.logger.Ctx(ctx).Warnf(
				"upload file %s failed after %d attempts, handed over to outbox: %v",
				filePath, c.uploadCfg.RetryMaxAttempts, e,
			)
		}
	}
}
