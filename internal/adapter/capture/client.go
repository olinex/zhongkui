// Package capture 提供抓包客户端：管理与远程 Reporter 服务的通信、监听配置变更、
// 执行数据包捕获并上传到 S3，同时向服务端反馈抓包状态。
//
// 本文解释采集侧的设计取舍：为什么同时支持两条抓包路径、数据如何从网卡落到对象存储、
// 客户端又怎样与平台保持配置一致。
//
// ## 两条抓包路径
//
// 采集只依赖一个抽象：wire.Wire 接口（见 wire/base.go），它约定 Name / LinkType / SetBPFFilter /
// ZeroCopyReadPacketData / Close 五个方法。所有平台实现都由 wire.NewWire 选择，后端由
// capture.wire.backend 决定（默认 auto）：
//
//   - Linux：优先使用 XDP（`AF_XDP`）。newPlatformWire 按 Native → Generic 的顺序降级，
//     以求零拷贝的高吞吐；两者都不可用时回退到 afpacket，再由 NewWire 兜底 libpcap。
//   - macOS（Darwin）：使用 libpcap。
//   - 其他平台：无原生实现，统一回退到 libpcap。
//
// 显式指定 backend（platform / xdp / afpacket / libpcap）时只用该后端，创建失败直接报错、
// 不再回退，避免要求零拷贝的部署悄悄退化为拷贝路径；创建前会打印该网卡的后端可用矩阵。
//
// 之所以分层，是因为 XDP 能绕过内核网络栈，在高流量下显著降低丢包与 CPU 开销，
// 但它强依赖特定内核与网卡；libpcap 兼容性最好但吞吐有限。抽象接口让上层抓包逻辑与平台无关，
// 环境不满足时自动降级，保证采集在任何受支持平台上都能跑起来。
//
// ## 职责划分
//
//   - client.go：CaptureClient 是采集侧的总协调者。Run 用 errgroupx 并发跑三条长期任务——
//     watch（配置变更流）、feedback（状态反馈流）、upload（上传循环），并可选打印统计。
//     它还负责创建 wire、按 S3 排除规则拼接 BPF 表达式（buildBpfExpr）以及失败重试（runWithRetry）。
//   - capture.go：capturer 把一次抓包拆成 dump 与 upload 两个阶段，同样用 errgroupx 串联；
//     dumpOne 用 pcapgo 写出数据包，并经 combine 的 Zstd+AES-GCM 流式管道边压缩边加密，
//     按包数/字节数分片，产出 .zkcn 文件，dump 循环持续向 upload 阶段发送分片通知；
//     uploadOne 把分片经 s3.FPutObject 上传，启用 Content-MD5 使对象 ETag 即数据 MD5，
//     成功后再删除本地文件。
//   - 对象键格式由 pkg/s3 的 BuildCaptureObjectKey / ParseCaptureObjectKey 定义
//     `pcap/{tenant}/{name}/{version}/{unixmilli}_{sessionID}.zkcn`。
//   - snapshot.go：captureSnapshot 用读写锁持有当前采集配置快照（心跳、更新、启停、深拷贝）。
//   - stats.go：CaptureStats 以原子计数记录包数、字节数、分片数与起始时间。
//   - config.go：采集配置前缀为 capture，含 watch / feedback / upload / decrypt 子配置与 dumpDir、
//     encoderLevel、packetBufferSize 等默认值；DescribeConfig 供 `describe config` 渲染。
//
// ## TLS 解密
//
// 启用 `capture.decrypt` 时，uploadPacketHandler 在 wire.NewWire 之外套一层 wire.DecryptWire：
// 该装饰器读取内层抓包设备、调用 decrypt.Manager 完成解密，并逐帧向 capturer 暴露明文。
// capturer 与 dump 只面对统一的 wire.Wire，不感知解密；无法解密的 TLS 流由装饰器内层直接丢弃。
// 未启用解密时后端 encrypted 检测器继续按策略丢弃原始 TLS 记录流。
//
// ## 为什么先落盘再上传
//
// 抓包是高速数据流，若把每个包同步上传，会给网络与对象存储带来巨量小请求。因此采集先把
// 数据包流式压缩加密成较大的 .zkcn 分片落到本地 dumpDir，再把分片批量上传：
//
//   - 加密：抓包内容可能含敏感载荷，落盘前即用 AES-GCM 加密，磁盘上不出现明文。
//   - 压缩：Zstd 大幅降低存储与传输体积。
//   - 分片：控制单文件大小与内存占用，并由 pendingFiles 跟踪未完成分片，便于收尾与清理。
//
// ## 与平台的上报链路
//
// CaptureClient 经 gRPC 与 Reporter 服务通信（`reporter_v1.ReporterServiceClient`）：
//
//   - Watch：服务端推送配置变更流并周期性发送心跳。心跳超时表示链路异常，客户端会触发退出；
//     全局版本号不一致同样视为致命错误，使两侧配置强制对齐。
//   - Feedback：客户端把采集状态、分片已上传（Uploaded）与加密密钥（SecretKey）回传，
//     平台据此感知采集进度。
//
// 这套机制让采集端无需自持平台配置：配置由平台下发、变更实时生效，采集结果与状态实时回传。
package capture

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/cenkalti/backoff/v5"
	"github.com/pterm/pterm"
	"zhongkuisec.com/zhongkui/internal/adapter/capture/decrypt"
	"zhongkuisec.com/zhongkui/internal/adapter/capture/totel"
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/combine"
	"zhongkuisec.com/zhongkui/internal/pkg/errgroupx"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
)

// CaptureClient 抓包客户端，负责管理与远程服务器的通信、监控配置变化、执行数据包捕获和上传
// 该结构体是整个抓包系统的核心组件，负责：
// 1. 与远程Reporter服务建立gRPC连接，监控配置变化
// 2. 根据配置启动/停止数据包捕获任务
// 3. 管理数据包的上传流程（导出、压缩、上传到S3）
// 4. 定期向服务器发送状态反馈，维持连接健康状态
// 5. 实现重试机制，确保在网络波动或服务暂时不可用时的可靠性
//
// 设计原则：
// - 事件驱动：通过通道监听配置变更事件
// - 资源隔离：每个捕获会话有独立的资源管理
// - 错误恢复：内置重试和错误处理机制
// - 状态同步：与服务器保持状态一致性
type CaptureClient struct {
	// cfg 抓包配置，包含资源定义、监控参数、上传设置和反馈策略
	// 配置通过Viper框架从配置文件加载，支持热更新和动态调整
	// 包含心跳间隔、重试次数、缓冲区大小等关键参数
	cfg *Config

	// logger 日志记录器，用于记录客户端运行过程中的关键事件和错误信息
	// 支持不同级别的日志记录（DEBUG、INFO、WARN、ERROR），便于问题排查和系统监控
	logger *logging.Logger

	// client gRPC客户端，用于与远程Reporter服务进行双向流式通信
	// 负责配置监控（Watch）、状态反馈（Feedback）等核心功能
	// 通过gRPC流实现实时配置更新和状态同步
	client reporter_v1.ReporterServiceClient

	// signer 流消息签名器：Feedback 是客户端流，鉴权只覆盖方法名，
	// 每条消息需再用访问密钥签名一次以覆盖消息体；为 nil 时视为装配错误。
	signer MessageSigner

	// s3 S3客户端，用于与S3兼容的对象存储服务进行交互
	// 负责将压缩后的数据包文件上传到对象存储，并设置过期时间
	// 支持多区域、多桶配置，确保数据持久性和可用性
	s3 *s3.S3Client

	// pendingFiles 待清理的临时 zkcn 文件集合，用于在 Shutdown 时统一上报未上传分片
	// key 为文件的绝对路径，value 为空结构体
	// 包含正在导入（dump）和等待上传（upload queue）的临时文件
	// 使用 sync.Map 保证并发安全，无需额外加锁
	pendingFiles sync.Map

	// outbox 进程内待上传队列，承接重试耗尽的分片并按退避重投
	outbox *outbox

	// stats 抓包统计收集器，用于在开启 --stats-print 时累计全局抓包指标
	// 当 stats 为 nil 时，不进行统计收集和打印
	stats *CaptureStats

	// statsInterval 统计信息打印间隔，仅在 stats 不为 nil 时生效
	statsInterval time.Duration
}

// MessageSigner 为流式消息提供签名能力。
// 生产实现是 *grpc.Client：它持有访问密钥明文，并用同一密钥为每条 Feedback 消息计算 HMAC。
type MessageSigner interface {
	// SignMessage 返回 payload 的 HMAC-SHA256 签名（带算法前缀）。
	SignMessage(payload []byte) ([]byte, error)
}

// NewCaptureClient 创建新的抓包客户端实例，初始化所有必要组件和通道
// 该函数是CaptureClient的主要构造函数，负责：
// 1. 初始化客户端核心组件（日志、gRPC客户端、S3客户端、配置）
// 2. 创建状态管理器和通信通道
// 3. 设置合理的通道容量，避免在高负载场景下发生阻塞
//
// 参数：
//
//	logger - 日志记录器实例，用于记录客户端运行日志
//	client - gRPC客户端实例，用于与远程Reporter服务通信
//	s3 - S3客户端实例，用于上传数据包文件到对象存储
//	cfg - 抓包配置实例，包含所有运行参数和策略设置
//
// 返回值：
//
//	*CaptureClient - 初始化完成的抓包客户端实例，可以直接启动使用
//
// 设计说明：
// - notifyChan容量为1：确保最新的配置快照能够及时传递，避免旧配置堆积
// - uploadChan容量为100：适应高频率上传场景，避免上传通知丢失
// - mutex初始化为空：等待第一次配置更新时设置初始状态
//
// 使用示例：
//
//	logger := logging.NewLogger()
//	grpcClient := reporter_v1.NewReporterServiceClient(conn)
//	s3Client := s3.NewS3Client(config)
//	cfg := capture.LoadConfig()
//	client := capture.NewCaptureClient(logger, grpcClient, s3Client, cfg)
func NewCaptureClient(logger *logging.Logger, client reporter_v1.ReporterServiceClient, signer MessageSigner, s3 *s3.S3Client, cfg *Config) *CaptureClient {
	totel.InitMetrics()
	cc := &CaptureClient{
		logger: logger,
		client: client,
		signer: signer,
		s3:     s3,
		cfg:    cfg,
	}
	cc.outbox = newOutbox(&cfg.Upload, s3, logger, cc.untrackFile)
	return cc
}

// EnableStats 开启抓包统计收集与定时打印功能
// 调用后会在 Run 中启动一个后台 goroutine，每隔 interval 时间打印累计统计指标到 stdout
// 统计内容包括：累计数据包数、累计字节数、segment 数、每秒包数（pps）、每秒兆比特数（mbps）
//
// 参数：
//
//	interval - 统计信息打印间隔，例如 5*time.Second 表示每 5 秒打印一次
func (cc *CaptureClient) EnableStats(interval time.Duration) {
	cc.stats = NewCaptureStats()
	cc.statsInterval = interval
}

// runWithRetry 使用指数退避算法执行函数，支持重试机制，提高系统可靠性
// 该函数实现了健壮的错误恢复机制，适用于网络通信、远程服务调用等可能失败的操作
// 核心特性：
// 1. 指数退避：重试间隔随时间指数增长，避免对服务造成雪崩效应
// 2. 最大重试次数：防止无限重试，在合理次数后放弃并返回错误
// 3. 超时控制：设置最大运行时间，避免长时间阻塞
// 4. 上下文感知：支持外部取消操作，及时释放资源
// 5. 重试通知：记录重试日志，便于监控和问题排查
//
// 参数：
//
//	ctx - 上下文对象，用于控制超时和取消操作
//	maxRetries - 最大重试次数，0表示不重试，正整数表示最多重试次数
//	fn - 需要执行的函数，接受上下文参数，返回错误表示执行失败
//
// 返回值：
//
//	error - 如果所有重试都失败，返回最后一次的错误（包含堆栈信息）
//	        成功时返回nil
//
// 重试策略配置：
// - 初始间隔：1秒，首次重试等待时间
// - 最大间隔：2秒，重试间隔的上限，避免等待时间过长
// - 最大运行时间：30秒，整个重试过程的最长时间限制
// - 重试通知：每次重试时记录日志，包含重试次数和间隔时间
//
// 使用场景：
// 1. gRPC连接建立失败时的重试
// 2. 网络波动导致的数据包上传失败
// 3. 远程服务暂时不可用时的操作重试
// 4. 资源竞争导致的临时性失败
//
// 错误处理：
// - 使用errors.WithStack包装错误，保留完整的调用堆栈信息
// - 支持上下文取消，及时中断重试过程
// - 记录重试日志，便于监控系统运行状态
func (cc *CaptureClient) runWithRetry(ctx context.Context, maxRetries uint, fn func(context.Context) error) error {
	// 创建指数退避策略实例
	// 指数退避算法：每次重试间隔 = 初始间隔 * 2^(重试次数-1)
	// 但不超过最大间隔限制，避免等待时间过长
	expBackoff := backoff.NewExponentialBackOff()
	expBackoff.InitialInterval = 1 * time.Second // 首次重试等待1秒
	expBackoff.MaxInterval = 2 * time.Second     // 最大重试间隔2秒

	// 执行带重试的函数调用
	// backoff.Retry会自动处理重试逻辑，包括间隔计算和错误检查
	_, err := backoff.Retry(
		ctx,
		func() (any, error) {
			// 检查上下文是否已被取消
			// 如果上下文已取消，立即返回错误，避免不必要的重试
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
				// 上下文正常，继续执行
			}
			// 调用用户提供的函数
			// 如果函数返回错误，backoff.Retry会根据配置决定是否重试
			err := fn(ctx)
			if IsFatal(err) {
				// 配置错位重连也无法自愈，重试只会拉长错误窗口，直接上抛给 Run。
				return nil, backoff.Permanent(err)
			}
			return nil, err
		},
		// 配置重试策略参数
		backoff.WithBackOff(expBackoff),            // 使用指数退避策略
		backoff.WithMaxTries(maxRetries),           // 设置最大重试次数
		backoff.WithMaxElapsedTime(30*time.Second), // 设置最大运行时间30秒
		backoff.WithNotify(func(err error, interval time.Duration) {
			// 重试通知回调函数
			// 每次重试时记录日志，便于监控和问题排查
			cc.logger.Ctx(ctx).Infof("retry %d times, interval: %s", maxRetries, interval)
		}),
	)

	// 使用errors.WithStack包装错误，保留完整的调用堆栈信息
	// 便于在错误发生时快速定位问题根源
	return errors.WithStack(err)
}

// fatal 记录不可恢复错误的指标与日志，并返回该错误；调用方直接上抛，不进入重试。
func (cc *CaptureClient) fatal(ctx context.Context, reason FatalReason, format string, args ...any) error {
	err := newFatalError(reason, format, args...)
	totel.RecordCaptureFatal(ctx, string(reason))
	cc.logger.Ctx(ctx).Errorf("capture fatal error: %v", err)
	return err
}

// watch 通过gRPC流监控远程配置变化，处理心跳和配置创建/修改/删除事件
// 该函数是CaptureClient的核心监控组件，负责：
// 1. 建立与远程Reporter服务的gRPC Watch流连接
// 2. 处理心跳消息，维持连接健康状态
// 3. 响应配置变更事件（创建、修改、删除）
// 4. 维护本地状态与远程状态的版本一致性
// 5. 检测异常情况（心跳超时、版本冲突）并采取相应措施
//
// 工作流程：
//  1. 创建Watch请求，包含资源标识、时间戳、心跳间隔和当前全局版本
//  2. 建立gRPC流连接，开始接收服务器推送的消息
//  3. 循环处理接收到的消息：
//     a. 心跳消息：更新本地心跳时间，检查心跳间隔是否超时
//     b. 配置事件：根据事件类型（创建/修改/删除）更新本地配置
//     c. 错误消息：立即返回错误，中断监控流程
//  4. 持续监控直到上下文取消或发生不可恢复的错误
//
// 参数：
//
//	ctx - 上下文对象，用于控制监控流程的超时和取消
//
// 返回值：
//
//	error - 如果发生错误（连接失败、流错误、配置错误等），返回包含堆栈信息的错误
//	        正常退出时返回nil（通常由上下文取消触发）
//
// 心跳机制：
// - 服务器定期发送心跳消息，客户端记录接收时间
// - 检查心跳间隔是否超过容忍阈值，超时即返回不可恢复错误（不重试，进程非零码退出）
// - 首次心跳时初始化本地心跳时间，后续心跳进行间隔检查
//
// 版本控制：
// - 全局版本（GlobalVersion）：服务器维护的全局递增版本号
// - 配置版本（ConfigVersion）：特定配置的版本号
// - 本地版本必须小于等于远程版本，否则返回不可恢复错误
//
// 事件处理：
// 1. CREATED：新配置创建，更新本地配置和版本信息
// 2. MODIFIED：配置修改，验证版本连续性后更新配置
// 3. DELETED：配置删除，重置本地状态，等待新配置
//
// 错误处理：
// - 连接失败：记录警告日志，返回包含堆栈信息的错误
// - 流错误：记录警告日志，返回包含堆栈信息的错误
// - 心跳超时：返回不可恢复错误，由编排层重启进程
// - 版本冲突：返回不可恢复错误，由编排层重启进程
// - 配置错误：记录错误日志，返回包含堆栈信息的错误
//
// 并发安全：
// - 通过mutex保护共享状态（配置、版本信息）
// - 使用通道进行事件通知，避免数据竞争
// - 支持多goroutine并发处理不同资源
func (cc *CaptureClient) watch(ctx context.Context, mutex *captureMutex) (err error) {
	ctx, span := totel.StartWatchSpan(ctx, cc.cfg.Resource.String())
	defer totel.EndSpan(span, &err)
	// 记录监控启动日志，包含资源标识信息
	// 便于跟踪监控流程和问题排查
	cc.logger.Ctx(ctx).Infof("watch resource %s", cc.cfg.Resource.String())

	// 计算允许的心跳间隔容忍阈值
	// 用于检测心跳是否超时，防止连接假死
	allowInterval := cc.cfg.Watch.TolerateIntervalTimeout()

	// 获取当前本地状态快照
	// 快照机制确保在读取状态时不会发生数据竞争
	snapshot := mutex.snapshot()

	// 创建Watch请求，建立与服务器的gRPC流连接
	// 请求包含资源标识、当前时间戳、心跳间隔和本地全局版本
	stream, err := cc.client.Watch(ctx, &reporter_v1.WatchRequest{
		Resource:                 cc.cfg.Resource.ToGRPC(),                      // 资源标识（转换为gRPC格式）
		Timestamp:                time.Now().UnixMilli(),                        // 当前时间戳（毫秒）
		HeartbeatIntervalSeconds: int32(cc.cfg.Watch.IntervalTimeout.Seconds()), // 心跳间隔（秒）
		GlobalVersion:            snapshot.globalVersion,                        // 本地全局版本
	})
	if err != nil {
		// 连接建立失败，记录警告日志并返回错误
		// 上层调用者可以通过重试机制恢复
		cc.logger.Ctx(ctx).Warnf("failed to create watch stream: %v", err)
		return errors.WithStack(err)
	}

	// 主监控循环，持续处理服务器推送的消息
	// 直到上下文取消或发生不可恢复的错误
	for {
		// 检查上下文是否已被取消
		// 如果已取消，立即退出监控循环
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			// 上下文正常，继续处理消息
		}

		// 接收服务器推送的消息
		// Recv()是阻塞调用，直到收到消息或流关闭
		resp, err := stream.Recv()
		if err != nil {
			// 流错误，记录警告日志并返回错误
			// 可能是网络中断、服务器重启或协议错误
			cc.logger.Ctx(ctx).Warnf("watch stream error: %v", err)
			return errors.WithStack(err)
		}

		// 根据消息类型进行不同的处理
		// 使用类型开关（type switch）区分心跳、事件和错误
		switch content := resp.Content.(type) {
		case *reporter_v1.WatchResponse_Error:
			// 服务器返回的错误消息
			// 表示请求参数错误、权限不足或其他业务错误
			errDetail := errors.New(content.Error.Detail)
			return errDetail

		case *reporter_v1.WatchResponse_Heartbeat:
			// 心跳消息，用于维持连接健康状态
			// 获取当前本地状态快照（可能已被其他goroutine更新）
			snapshot = mutex.snapshot()

			// 解析心跳时间戳
			curHeartbeat := time.UnixMilli(resp.Timestamp)

			// 记录心跳接收日志（调试级别）
			// 便于监控连接状态和问题排查
			cc.logger.Ctx(ctx).Debugf(
				"receive current heartbeat: %s, previous heartbeat: %s",
				curHeartbeat.Format(time.RFC3339),
				snapshot.prevHeartbeat.Format(time.RFC3339),
			)

			// 如果是首次心跳，直接更新本地心跳时间
			// 不进行间隔检查（因为没有前一次心跳时间）
			if snapshot.prevHeartbeat.IsZero() {
				mutex.heartbeat(curHeartbeat)
				continue
			}

			// 计算实际心跳间隔
			interval := curHeartbeat.Sub(snapshot.prevHeartbeat)

			// 检查心跳间隔是否超过容忍阈值
			// 如果超时，表示连接可能假死或服务器异常
			if interval > allowInterval {
				// 链路已不可信，按致命错误退出，由编排层重启进程重建会话
				return cc.fatal(
					ctx,
					FatalReasonHeartbeatTimeout,
					"heartbeat interval %s must less than or equal to allow heartbeat interval %s",
					interval,
					allowInterval,
				)
			}

			// 心跳正常，更新本地心跳时间
			mutex.heartbeat(curHeartbeat)

		case *reporter_v1.WatchResponse_Event:
			// 配置变更事件，包括创建、修改、删除
			// 获取当前本地状态快照
			snapshot = mutex.snapshot()

			// 检查版本一致性：本地全局版本必须小于等于远程全局版本
			// 否则表示状态不一致（可能错过了某些更新）
			if snapshot.globalVersion >= resp.GlobalVersion {
				// 视为错过了配置事件，按致命错误退出，由编排层重启后全量对齐
				return cc.fatal(
					ctx,
					FatalReasonGlobalVersion,
					"local global version %d must less than remote global version %d",
					mutex.globalVersion,
					resp.GlobalVersion,
				)
			}

			// 根据事件类型进行不同的处理
			switch content.Event.Type {
			case reporter_v1.EventType_CREATED:
				// 新配置创建事件
				// 更新本地配置、配置版本和全局版本
				mutex.update(
					content.Event.CurSnapshot.Config,
					content.Event.CurSnapshot.ConfigVersion,
					resp.GlobalVersion,
				)

				// 记录配置创建日志
				cc.logger.Ctx(ctx).Infof(
					"config created, config version: %d, global version: %d",
					content.Event.CurSnapshot.ConfigVersion,
					resp.GlobalVersion,
				)

			case reporter_v1.EventType_MODIFIED:
				// 配置修改事件
				// 验证版本连续性：本地配置版本必须等于事件中的前一个配置版本
				if snapshot.configVersion != content.Event.PrvSnapshot.ConfigVersion {
					// 版本不连续说明中间事件丢失，按致命错误退出，由编排层重启后全量对齐
					return cc.fatal(
						ctx,
						FatalReasonConfigVersion,
						"config version not match, expect %d, got %d",
						snapshot.configVersion,
						content.Event.PrvSnapshot.ConfigVersion,
					)
				}

				// 版本连续，更新本地配置、配置版本和全局版本
				mutex.update(
					content.Event.CurSnapshot.Config,
					content.Event.CurSnapshot.ConfigVersion,
					resp.GlobalVersion,
				)

				// 记录配置修改日志
				cc.logger.Ctx(ctx).Infof(
					"config modified, config version: %d, global version: %d",
					content.Event.CurSnapshot.ConfigVersion,
					resp.GlobalVersion,
				)

			case reporter_v1.EventType_DELETED:
				// 配置删除事件
				// 重置本地状态，等待新配置
				mutex.reset()

				// 记录配置删除日志
				cc.logger.Ctx(ctx).Infof(
					"config deleted, config version: %d, global version: %d",
					content.Event.PrvSnapshot.ConfigVersion,
					resp.GlobalVersion,
				)
			}
		}
	}
}

// uploadPacketHandler 处理数据包捕获、上传的主要逻辑，打开网络设备并实时捕获数据包
func (cc *CaptureClient) uploadPacketHandler(
	ctx context.Context,
	cause context.CancelCauseFunc,
	sessionID serializer.HexUUID,
	uploadChan chan notice,
	snapshot *captureSnapshot,
) {
	device := snapshot.config.Device
	ctx, span := totel.StartPacketHandlerSpan(ctx, device, snapshot.configVersion)
	var handlerErr error
	defer totel.EndSpan(span, &handlerErr)

	ws, err := wire.NewWire(ctx, snapshot.config, cc.logger, wire.Options{
		Backend:         cc.cfg.Wire.Backend,
		IdlePollTimeout: cc.cfg.Wire.IdlePollTimeout,
		QueueCount:      cc.cfg.Wire.QueueCount,
		StatsInterval:   cc.cfg.Wire.StatsInterval,
		FrameSize:       cc.cfg.Wire.FrameSize,
		UMEMFrameCount:  cc.cfg.Wire.UMEMFrameCount,
		RXRingSize:      cc.cfg.Wire.RXRingSize,
		FillRingSize:    cc.cfg.Wire.FillRingSize,
		CompRingSize:    cc.cfg.Wire.CompRingSize,
	})
	if err != nil {
		handlerErr = err
		cause(errors.WithStack(err))
		return
	}
	// 包装后 ws 指向装饰器；闭包捕获变量，最终由装饰器关闭 Manager 与内层设备。
	defer func() { ws.Close() }()

	// 解密开启时用 wire 装饰器承载，capturer 与 dump 不再感知解密。
	if cc.stats != nil {
		// 清理上一个采集会话注册的附加统计行。
		cc.stats.SetExtraLine(nil)
		cc.stats.SetWireLine(nil)
	}
	if cc.cfg.Decrypt.Enabled {
		manager, managerErr := decrypt.NewManager(decrypt.ManagerConfig{
			KeyLogPath:            cc.cfg.Decrypt.KeylogFile,
			KeyLogArchiveGlob:     cc.cfg.Decrypt.KeylogArchiveGlob,
			KeyLogArchiveMaxFiles: int(cc.cfg.Decrypt.KeylogArchiveMaxFiles),
			KeyLogArchiveMaxBytes: int64(cc.cfg.Decrypt.KeylogArchiveMaxBytes),
			LinkType:              ws.LinkType(),
			MaxFlows:              int(cc.cfg.Decrypt.MaxFlows),
			MaxPendingBytes:       int64(cc.cfg.Decrypt.MaxPendingBytes),
			MaxBufferedBytes:      int64(cc.cfg.Decrypt.MaxBufferedBytes),
			KeyWaitTimeout:        cc.cfg.Decrypt.KeyWaitTimeout,
			IdleTimeout:           cc.cfg.Decrypt.IdleTimeout,
			Logger:                cc.logger,
		})
		if managerErr != nil {
			// keylog 首次加载失败属于配置或密钥材料错误，不能静默退化为只抓密文。
			handlerErr = managerErr
			cause(errors.WithStack(managerErr))
			return
		}
		if cc.stats != nil {
			// 解密指标作为独立一行输出，统计器无需依赖 decrypt 类型。
			cc.stats.SetExtraLine(func() string { return "decrypt: " + manager.Stats().String() })
		}
		ws = wire.NewDecryptWire(ws, manager)
		// 解密统计按 capture.decrypt.statsInterval 导出为指标：会话结束的一行文本只能事后看，
		// 采样导出后才能持续判断 keylog 覆盖范围与丢弃环节。
		newTLSStatsReporter(manager, cc.cfg.Decrypt.StatsInterval).start(ctx)
		// 解密统计在会话结束时输出一次累计值，不逐分片打日志。
		defer func() { cc.logger.Ctx(ctx).Infof("tls decrypt: %s", manager.Stats()) }()
		cc.logger.Ctx(ctx).Infof("tls decrypt enabled, keylog: %s", cc.cfg.Decrypt.KeylogFile)
	}

	// 抓包后端统计行：XDP 报告丢包与队列数，其余后端不输出；outbox 深度同处展示，便于判断积压在采集侧还是上传侧。
	if cc.stats != nil {
		if reporter, ok := ws.(wire.StatsReporter); ok {
			cc.stats.SetWireLine(func() string {
				segments, _ := cc.outbox.Depth()
				return fmt.Sprintf("wire: %s, outbox: %d", reporter.Stats(), segments)
			})
		}
	}

	cc.logger.Ctx(ctx).Infof(
		"open wire(%s) device %s, snaplen: %d, promisc: %v, timeout: %s, frame timestamp source: %s",
		ws.Name(),
		snapshot.config.Device,
		ws.SnapLen(),
		snapshot.config.Promisc,
		time.Duration(snapshot.config.Timeout)*time.Second,
		ws.TimestampSource(),
	)

	// 组合 BPF 过滤器：将用户指定的过滤表达式与 S3 上传流量的排除规则合并
	// 避免抓包时捕获到自身向 S3 上传数据的流量，防止流量无限递归放大
	bpfExpr, err := buildBpfExpr(snapshot.config.BpfExpr, cc.s3.GetEndpoint())
	if err != nil {
		handlerErr = err
		cause(errors.WithStack(err))
		return
	}
	err = ws.SetBPFFilter(bpfExpr)
	if err != nil {
		handlerErr = err
		cause(errors.WithStack(err))
		return
	}
	cc.logger.Ctx(ctx).Infof("set bpf filter %s", bpfExpr)
	linkType := ws.LinkType()
	cc.logger.Ctx(ctx).Infof("link type %s", linkType)
	tmpCapturer := capturer{
		resource:    &cc.cfg.Resource,
		uploadCfg:   &cc.cfg.Upload,
		logger:      cc.logger,
		s3:          cc.s3,
		outbox:      cc.outbox,
		sessionID:   sessionID,
		linkType:    linkType,
		trackFile:   cc.trackFile,
		untrackFile: cc.untrackFile,
		stats:       cc.stats,
	}
	err = tmpCapturer.capture(ctx, ws, uploadChan)
	if err != nil {
		handlerErr = err
		cause(errors.WithStack(err))
	}
}

// upload 监听配置变更，当收到新配置时启动数据包捕获处理器
func (cc *CaptureClient) upload(ctx context.Context, sessionID serializer.HexUUID, mutex *captureMutex, uploadChan chan notice) (err error) {
	ctx, span := totel.StartUploadSpan(ctx, cc.cfg.Resource.String(), sessionID.String())
	defer totel.EndSpan(span, &err)
	err = os.MkdirAll(cc.cfg.Upload.DumpDir, 0755)
	if err != nil {
		return errors.WithStack(err)
	}
	cc.warnLeftoverSegments(ctx)
	watchNotifyTicker := time.NewTicker(time.Second * 5)
	defer watchNotifyTicker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case snapshot, open := <-mutex.snapshots():
			if !open {
				return errors.New("notify channel was closed before context done")
			}
			if snapshot.config == nil || !snapshot.config.Enabled {
				continue
			}
			innerCtx, innerCause := context.WithCancelCause(ctx)
			cc.logger.Ctx(ctx).Infof(
				"upload resource %s/%s, config version: %d",
				cc.cfg.Resource.String(),
				sessionID,
				snapshot.configVersion,
			)
			go cc.uploadPacketHandler(
				innerCtx,
				innerCause,
				sessionID,
				uploadChan,
				snapshot,
			)
			mutex.asRunning()
		WATCH_LOOP:
			for {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-innerCtx.Done():
					break WATCH_LOOP
				case <-watchNotifyTicker.C:
					if len(mutex.snapshots()) > 0 {
						innerCause(nil)
						break WATCH_LOOP
					}
				}
			}
			mutex.asStopped()
			if err := context.Cause(innerCtx); err == nil || errors.Is(err, context.Canceled) {
				cc.logger.Ctx(ctx).Infof("upload packet handler exit, session id: %s", sessionID)
			} else {
				cc.logger.Ctx(ctx).Warnf("recv report inner ctx err: %v, upgrade error to main context", err)
				return errors.WithStack(err)
			}
		}
	}
}

// warnLeftoverSegments 在采集会话开始时提示 dumpDir 中残留的未上传分片。
// 分片密钥只在进程内存中，残留文件无法再上传，需要人工清理。
func (cc *CaptureClient) warnLeftoverSegments(ctx context.Context) {
	pattern := filepath.Join(cc.cfg.Upload.DumpDir, "*"+combine.FileExt)
	leftovers, err := filepath.Glob(pattern)
	if err != nil {
		cc.logger.Ctx(ctx).Warnf("scan dumpDir %s for leftover segments failed: %v", cc.cfg.Upload.DumpDir, err)
		return
	}
	if len(leftovers) == 0 {
		return
	}
	cc.logger.Ctx(ctx).Warnf(
		"dumpDir %s contains %d unattached segments; their secret keys are not persisted, so they can not be uploaded and need manual cleanup",
		cc.cfg.Upload.DumpDir,
		len(leftovers),
	)
}

// feedback 通过gRPC流定期向服务器发送反馈，包含抓包状态和上传信息
func (cc *CaptureClient) feedback(ctx context.Context, sessionID serializer.HexUUID, mutex *captureMutex, uploadChan <-chan notice) (err error) {
	ctx, span := totel.StartFeedbackSpan(ctx, sessionID.String())
	defer totel.EndSpan(span, &err)

	ticker := time.NewTicker(cc.cfg.Feedback.IntervalTimeout)
	defer ticker.Stop()

	stream, err := cc.client.Feedback(ctx)
	if err != nil {
		cc.logger.Ctx(ctx).Warnf("failed to create feedback stream: %v", err)
		return errors.WithStack(err)
	}

	for {
		var n notice
		var uploaded bool
		select {
		case <-ctx.Done():
			if _, closeErr := stream.CloseAndRecv(); closeErr != nil {
				cc.logger.Ctx(ctx).Warnf("failed to close feedback stream: %v", closeErr)
			}
			return ctx.Err()
		case timestamp := <-ticker.C:
			n = notice{ts: timestamp}
			uploaded = false
		case n = <-uploadChan:
			uploaded = true
		}

		snapshot := mutex.snapshot()
		request := &reporter_v1.FeedbackRequest{
			Timestamp: n.ts.UnixMilli(),
			Resource:  cc.cfg.Resource.ToGRPC(),
			SessionId: sessionID.String(),
			Status: &reporter_v1.Status{
				Type:          snapshot.status,
				ConfigVersion: snapshot.configVersion,
				GlobalVersion: snapshot.globalVersion,
			},
			TimeoutSeconds: int64(cc.cfg.Feedback.TolerateIntervalTimeout().Seconds()),
			Uploaded:       uploaded,
			SecretKey:      n.cryptoKey,
		}
		// 逐消息签名：流建立时的鉴权只覆盖方法名，消息体必须由每条消息自己的 checksum 覆盖，
		// 否则中间人可在同一流内篡改 uploaded/secret_key 等字段。
		if cc.signer == nil {
			return errors.New("capture: feedback message signer is not configured")
		}
		payload, signErr := auth.FeedbackChecksumPayload(request)
		if signErr != nil {
			return errors.WithStack(signErr)
		}
		checksum, signErr := cc.signer.SignMessage(payload)
		if signErr != nil {
			return errors.WithStack(signErr)
		}
		request.Checksum = checksum
		err := stream.Send(request)
		if err != nil {
			cc.logger.Ctx(ctx).Warnf("feedback stream error: %v", err)
			if _, closeErr := stream.CloseAndRecv(); closeErr != nil {
				cc.logger.Ctx(ctx).Warnf("failed to close feedback stream after send error: %v", closeErr)
			}
			return errors.WithStack(err)
		}
	}
}

// buildBpfExpr 构建最终的 BPF 过滤表达式，将用户指定的过滤规则与 S3 上传流量的排除规则合并。
// 当 s3Endpoint 为空时，直接返回用户的 bpfExpr 不做修改。
//
// S3 上传流量排除规则：
// 通过解析 S3 端点地址（支持 http://host:port, https://host, host:port 等形式），
// 生成 "not (host <host> and port <port>)" 的 pcap 过滤表达式，确保抓包时不会捕获到
// 自身向 S3 上传数据的 TCP 流量，从而避免流量包的无限递归放大。
func buildBpfExpr(bpfExpr, s3Endpoint string) (string, error) {
	s3Filter, err := buildS3ExclusionFilter(s3Endpoint)
	if err != nil {
		return "", errors.WithStack(err)
	}
	if bpfExpr == "" {
		return s3Filter, nil
	}
	return fmt.Sprintf("(%s) and %s", bpfExpr, s3Filter), nil
}

// buildS3ExclusionFilter 根据 S3 端点地址构建 pcap 过滤表达式，用于排除上传到 S3 的流量。
// 支持的端点格式：
//   - http://host:port
//   - https://host:port
//   - host:port
//
// 返回格式：not (host <host> and port <port>)
// 若端点为空或无法解析，返回错误——S3 上传是必须的，端点必须有效。
func buildS3ExclusionFilter(endpoint string) (string, error) {
	if endpoint == "" || endpoint == "-" {
		return "", errors.New("s3 endpoint is empty, cannot build S3 exclusion filter")
	}

	host, port := parseEndpoint(endpoint)
	if host == "" {
		return "", errors.Newf("failed to parse s3 endpoint %q: no host found", endpoint)
	}

	if port == "" {
		return fmt.Sprintf("not host %s", host), nil
	}
	return fmt.Sprintf("not (host %s and port %s)", host, port), nil
}

// parseEndpoint 从 S3 端点地址中提取主机名和端口号。
// 使用 net/url 解析带 scheme 的端点；对于不带 scheme 的格式直接按 host:port 分割。
func parseEndpoint(endpoint string) (host, port string) {
	if strings.HasPrefix(endpoint, "http://") || strings.HasPrefix(endpoint, "https://") {
		u, err := url.Parse(endpoint)
		if err != nil || u.Host == "" {
			return "", ""
		}
		return u.Hostname(), u.Port()
	}

	// 不带 scheme，直接按 host:port 分割
	parts := strings.Split(endpoint, ":")
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return endpoint, ""
}

// Run 启动抓包客户端的全部子任务：配置监听（watch）、状态反馈（feedback）、数据包上传
// （upload）与可选的统计打印，任一子任务返回错误或上下文取消时整体退出。
func (cc *CaptureClient) Run(ctx context.Context, sessionID serializer.HexUUID) (err error) {
	resource := cc.cfg.Resource.String()
	ctx, span := totel.StartRunSpan(ctx, resource)
	defer totel.EndSpan(span, &err)

	// mutex 互斥锁管理器，用于保护共享状态和确保线程安全
	// 提供对配置状态、版本信息等共享资源的读写保护
	// 支持快照机制，避免在状态读取时发生数据竞争
	mutex := newCaptureMutex()
	uploadChan := make(chan notice, 100)
	// outbox 跟随 Run 的生命周期：上传成功后把分片通知交回 Feedback 链路并解除文件追踪。
	cc.outbox.Start(ctx, func(n notice) {
		select {
		case uploadChan <- n:
		case <-ctx.Done():
		}
	})
	wg, ctx := errgroupx.WithContext(ctx)
	wg.GoNamed("watch", func() error {
		return cc.runWithRetry(ctx, cc.cfg.Watch.MaxRetries, func(ctx context.Context) error {
			return cc.watch(ctx, mutex)
		})
	})
	wg.GoNamed("feedback", func() error {
		return cc.runWithRetry(ctx, cc.cfg.Feedback.MaxRetries, func(ctx context.Context) error {
			return cc.feedback(ctx, sessionID, mutex, uploadChan)
		})
	})
	wg.GoNamed("upload", func() error {
		return cc.runWithRetry(ctx, cc.cfg.Upload.MaxRetries, func(ctx context.Context) error {
			return cc.upload(ctx, sessionID, mutex, uploadChan)
		})
	})

	// 统计打印 goroutine：定时将累计抓包指标输出到 stdout
	// 仅在 EnableStats 被调用后启动
	if cc.stats != nil {
		wg.Go(func() error {
			ticker := time.NewTicker(cc.statsInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					// 退出前打印最终统计快照
					cc.printStats()
					return nil
				case <-ticker.C:
					cc.printStats()
				}
			}
		})
	}

	return wg.Wait()
}

// printStats 输出一行抓包统计；采集会话注册了附加统计行（如解密指标）与抓包后端统计行时再各输出一行。
func (cc *CaptureClient) printStats() {
	pterm.Debug.Println(translate.T("cli.capture.stats", map[string]any{"Stats": cc.stats.Snapshot()}))
	if line := cc.stats.ExtraLine(); line != "" {
		pterm.Debug.Println(line)
	}
	if line := cc.stats.WireLine(); line != "" {
		pterm.Debug.Println(line)
	}
}

// trackFile 将文件路径加入待清理集合，在文件创建后调用
// 该方法线程安全，可在多个 goroutine 中并发调用
func (cc *CaptureClient) trackFile(path string) {
	cc.pendingFiles.Store(path, struct{}{})
}

// untrackFile 将文件路径从待清理集合中移除，在文件成功上传并删除后调用
// 该方法线程安全，可在多个 goroutine 中并发调用
func (cc *CaptureClient) untrackFile(path string) {
	cc.pendingFiles.Delete(path)
}

// Shutdown 实现 do.ShutdownerWithError 接口，在 DI 容器关闭时被调用。
// 先按 upload.shutdownGrace 尽力清空 outbox；仍未上传的分片保留在本地并计数，
// 因为分片密钥只在进程内存中，进程退出后这些文件无法再解密。
func (cc *CaptureClient) Shutdown() error {
	grace := cc.cfg.Upload.ShutdownGrace
	if grace <= 0 {
		grace = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()

	// 先停后台重投协程，再由 Shutdown 同步收尾，避免同一分片被并发重投两次。
	cc.outbox.Stop()
	cc.outbox.flush(ctx)
	if abandoned := cc.outbox.Abandoned(); abandoned > 0 {
		totel.RecordOutboxAbandoned(context.Background(), int64(abandoned))
	}

	retained := 0
	cc.pendingFiles.Range(func(key, _ any) bool {
		retained++
		cc.logger.Warnf(
			"shutdown keeps local segment %s: upload not finished and secret key is not persisted",
			key.(string),
		)
		return true
	})
	return nil
}
