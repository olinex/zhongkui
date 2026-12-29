// 本文件实现分片上传的可靠性层：可重试错误分类、退避重投，以及承载重试耗尽分片的进程内 outbox。
// outbox 只在进程内有效——分片密钥由 notice 携带且不落盘，进程退出后残留分片无法再解密。
package capture

import (
	"context"
	stderrors "errors"
	"net"
	"os"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"

	"zhongkuisec.com/zhongkui/internal/adapter/capture/totel"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/combine"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// objectUploader 是 capturer 与 outbox 依赖的对象上传能力最小面，便于在测试中替换为桩实现。
type objectUploader interface {
	// FPutObject 把本地文件上传为指定对象键。
	FPutObject(ctx context.Context, objectKey, filePath string, opts minio.PutObjectOptions) (minio.UploadInfo, error)
}

// 上传失败的原因分类，作为 capture.upload.retries 的 reason 取值。
const (
	// uploadRetryReasonNetwork 网络层错误：连接重置、DNS、未知传输错误。
	uploadRetryReasonNetwork = "network"
	// uploadRetryReasonServer 服务端错误：5xx、SlowDown、超时类错误码。
	uploadRetryReasonServer = "server"
	// uploadRetryReasonTimeout 上下文超时。
	uploadRetryReasonTimeout = "timeout"
)

// uploadObjectOptions 返回分片上传统一使用的对象选项：内容类型固定为 zkcn，并启用 Content-MD5 校验。
func uploadObjectOptions() minio.PutObjectOptions {
	return minio.PutObjectOptions{
		ContentType:    combine.CompressContentType,
		SendContentMd5: true,
	}
}

// classifyUploadError 判定上传错误是否可重试，并给出发往指标的 cause 分类。
// 配置类错误（鉴权、桶不存在、参数非法）不重试；无法归类的错误按可重试处理，
// 因为采集侧的第一目标是网络抖动时不丢分片。
func classifyUploadError(err error) (reason string, retryable bool) {
	if err == nil {
		return "", false
	}
	switch {
	case stderrors.Is(err, context.Canceled):
		return "", false
	case stderrors.Is(err, context.DeadlineExceeded):
		return uploadRetryReasonTimeout, true
	case os.IsNotExist(err):
		return "", false
	}

	var netErr net.Error
	if stderrors.As(err, &netErr) {
		return uploadRetryReasonNetwork, true
	}

	resp := minio.ToErrorResponse(err)
	if resp.StatusCode >= 500 || retryableMinioCode(resp.Code) {
		return uploadRetryReasonServer, true
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return "", false
	}
	return uploadRetryReasonNetwork, true
}

// retryableMinioCode 判定不带 HTTP 状态码但可重试的 S3 错误码。
func retryableMinioCode(code string) bool {
	switch code {
	case "RequestTimeout", "SlowDown", "InternalError", "ServiceUnavailable",
		"XMinioServerNotInitialized", "XMinioReadQuorum", "XMinioWriteQuorum":
		return true
	default:
		return false
	}
}

// retryDelay 返回第 attempt 次重试前的退避间隔，按 2 倍指数增长并封顶 retryMaxInterval。
// attempt 从 1 开始，1 表示首次重试。
func retryDelay(cfg *UploadConfig, attempt uint) time.Duration {
	initial := cfg.RetryInitialInterval
	if initial <= 0 {
		initial = time.Second
	}
	maxInterval := cfg.RetryMaxInterval
	if maxInterval < initial {
		maxInterval = initial
	}

	delay := initial
	for i := uint(1); i < attempt; i++ {
		if delay >= maxInterval {
			return maxInterval
		}
		delay *= 2
	}
	if delay > maxInterval {
		return maxInterval
	}
	return delay
}

// sleepWithContext 在 context 取消时提前返回，用于退避等待。
func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// outboxSegment 是移交 outbox 的单个分片，自带对象键与文件路径，因此不依赖当前采集会话。
type outboxSegment struct {
	// objectKey 分片在对象存储中的键。
	objectKey string
	// filePath 分片在本地 dumpDir 中的绝对路径。
	filePath string
	// notice 分片上传统计与解密密钥，上传成功后据此上报 Feedback。
	notice notice
	// size 分片文件的字节数，用于 outbox 容量控制。
	size int64
	// attempts 已尝试上传的次数。
	attempts uint
	// nextAttempt 下一次允许尝试的时刻。
	nextAttempt time.Time
}

// outbox 在进程内承载重试耗尽的待上传分片，按退避继续重投，使上传失败不再阻塞 dump。
// 分片密钥只存在于 notice 中且不落盘，因此 outbox 不提供跨进程恢复。
type outbox struct {
	// cfg 上传配置，提供重试与容量上限参数。
	cfg *UploadConfig
	// uploader 对象上传实现。
	uploader objectUploader
	// logger 日志记录器。
	logger *logging.Logger

	// mu 保护 segments 与 bytes；outbox 会被上传协程、dump 协程与 Shutdown 并发访问。
	mu sync.Mutex
	// segments 待上传分片，按入队顺序排列，队首最旧。
	segments []*outboxSegment
	// bytes segments 的字节数总和。
	bytes int64

	// notify 上传成功后的分片通知，交给 Feedback 链路；nil 表示不上报。
	notify func(notice)
	// untrack 上传成功后从待清理集合移除文件；nil 表示不追踪。
	untrack func(string)
	// wake 唤醒重投协程立即检查到期分片。
	wake chan struct{}
	// quit 请求重投协程退出。
	quit chan struct{}
	// done 重投协程退出后关闭。
	done chan struct{}
	// startOnce 保证重投协程只启动一次。
	startOnce sync.Once
	// stopOnce 保证 quit 只关闭一次。
	stopOnce sync.Once
}

// newOutbox 创建进程内 outbox；cfg 为 nil 时使用零值配置（容量上限为 0 表示不淘汰）。
// untrack 用于上传成功后解除本地文件追踪，随 outbox 生命周期固定，不依赖采集会话。
func newOutbox(cfg *UploadConfig, uploader objectUploader, logger *logging.Logger, untrack func(string)) *outbox {
	if cfg == nil {
		cfg = &UploadConfig{}
	}
	return &outbox{
		cfg:      cfg,
		uploader: uploader,
		logger:   logger,
		untrack:  untrack,
		wake:     make(chan struct{}, 1),
		quit:     make(chan struct{}),
		done:     make(chan struct{}),
	}
}

// Start 启动重投协程；notify 在启动时注入，用于把上传成功的分片交回 Feedback 链路。
func (o *outbox) Start(ctx context.Context, notify func(notice)) {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.notify = notify
	o.mu.Unlock()

	o.startOnce.Do(func() {
		go o.run(ctx)
	})
}

// Push 把一个重试耗尽的分片交入 outbox；超容量上限时淘汰最旧分片。
func (o *outbox) Push(seg *outboxSegment) {
	if o == nil || seg == nil {
		return
	}
	if seg.nextAttempt.IsZero() {
		seg.nextAttempt = time.Now()
	}

	o.mu.Lock()
	o.segments = append(o.segments, seg)
	o.bytes += seg.size
	evicted := o.evictLocked()
	depth := int64(len(o.segments))
	o.mu.Unlock()

	if evicted > 0 {
		totel.RecordOutboxEvicted(context.Background(), int64(evicted))
	}
	totel.RecordOutboxDepth(context.Background(), depth)

	select {
	case o.wake <- struct{}{}:
	default:
	}
}

// evictLocked 在超出容量上限时淘汰最旧分片，返回淘汰数量；调用方必须持有 o.mu。
// 仅剩一个分片时不再淘汰，避免单个超大分片被立即丢弃。
func (o *outbox) evictLocked() int {
	evicted := 0
	for len(o.segments) > 1 {
		overSegments := o.cfg.OutboxMaxSegments > 0 && uint(len(o.segments)) > o.cfg.OutboxMaxSegments
		overBytes := o.cfg.OutboxMaxBytes > 0 && o.bytes > int64(o.cfg.OutboxMaxBytes)
		if !overSegments && !overBytes {
			break
		}
		oldest := o.segments[0]
		o.segments = o.segments[1:]
		o.bytes -= oldest.size
		evicted++

		if removeErr := os.Remove(oldest.filePath); removeErr != nil && !os.IsNotExist(removeErr) {
			o.logger.Errorf("outbox evict segment %s: remove file %s failed: %v", oldest.objectKey, oldest.filePath, removeErr)
			continue
		}
		if o.untrack != nil {
			o.untrack(oldest.filePath)
		}
		o.logger.Warnf("outbox evict oldest segment %s (outbox limits reached)", oldest.objectKey)
	}
	return evicted
}

// Depth 返回当前积压的分片数与字节数。
func (o *outbox) Depth() (segments int, bytes int64) {
	if o == nil {
		return 0, 0
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.segments), o.bytes
}

// Abandoned 返回未能上传、被保留在本地目录的分片数。
func (o *outbox) Abandoned() int {
	segments, _ := o.Depth()
	return segments
}

// Stop 停止重投协程；退出流程中应先 Stop 再由 flush 同步收尾，避免同一分片被并发重投。
func (o *outbox) Stop() {
	if o == nil {
		return
	}
	o.stopOnce.Do(func() {
		close(o.quit)
	})
	select {
	case <-o.done:
	case <-time.After(time.Second):
	}
}

// flush 在 ctx 期限内尽力上传 outbox 中的全部分片，用于进程退出前收尾。
func (o *outbox) flush(ctx context.Context) {
	if o == nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		segments, _ := o.Depth()
		if segments == 0 {
			return
		}
		o.drainOnce(ctx, true)
		if err := sleepWithContext(ctx, retryDelay(o.cfg, 1)); err != nil {
			return
		}
	}
}

// run 是重投协程主循环：有待投分片时按到期时间轮询重投，无待投分片时阻塞等待唤醒。
func (o *outbox) run(ctx context.Context) {
	defer close(o.done)
	for {
		if segments, _ := o.Depth(); segments == 0 {
			select {
			case <-ctx.Done():
				return
			case <-o.quit:
				return
			case <-o.wake:
				continue
			}
		}

		wait := o.drainOnce(ctx, false)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-o.quit:
			timer.Stop()
			return
		case <-o.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// drainOnce 尝试上传所有到期分片，返回距离下次尝试的等待时长。
// force 为 true 时忽略 nextAttempt，用于退出前的收尾重投。
func (o *outbox) drainOnce(ctx context.Context, force bool) time.Duration {
	now := time.Now()
	o.mu.Lock()
	due := make([]*outboxSegment, 0, len(o.segments))
	for _, seg := range o.segments {
		if force || !seg.nextAttempt.After(now) {
			due = append(due, seg)
		}
	}
	o.mu.Unlock()

	for _, seg := range due {
		if ctx.Err() != nil {
			break
		}
		seg.attempts++
		_, err := o.uploader.FPutObject(ctx, seg.objectKey, seg.filePath, uploadObjectOptions())
		if err != nil {
			if ctx.Err() != nil {
				// 上下文取消（退出流程）不是分片本身的问题：保留在 outbox 交由 Shutdown 收尾
				seg.nextAttempt = time.Now()
				break
			}
			reason, retryable := classifyUploadError(err)
			if !retryable {
				o.abandon(ctx, seg, err)
				continue
			}
			seg.nextAttempt = time.Now().Add(retryDelay(o.cfg, seg.attempts))
			totel.RecordUploadRetry(ctx, reason)
			o.logger.Ctx(ctx).Warnf(
				"outbox retry segment %s failed (attempt %d, next in %s): %v",
				seg.objectKey, seg.attempts, retryDelay(o.cfg, seg.attempts), err,
			)
			continue
		}
		o.complete(ctx, seg)
	}
	return o.nextWait(force)
}

// nextWait 返回距离最近一个分片到期的时间；没有待投分片时返回退避上限。
func (o *outbox) nextWait(force bool) time.Duration {
	if force {
		return retryDelay(o.cfg, 1)
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.segments) == 0 {
		return retryDelay(o.cfg, 1)
	}
	now := time.Now()
	wait := o.cfg.RetryMaxInterval
	for _, seg := range o.segments {
		d := seg.nextAttempt.Sub(now)
		if d <= 0 {
			return retryDelay(o.cfg, 1)
		}
		if wait <= 0 || d < wait {
			wait = d
		}
	}
	if wait <= 0 {
		wait = retryDelay(o.cfg, 1)
	}
	return wait
}

// complete 处理一个重投成功的分片：出队、删除本地文件、解除追踪并上报通知。
func (o *outbox) complete(ctx context.Context, seg *outboxSegment) {
	o.remove(seg)
	o.mu.Lock()
	notify := o.notify
	o.mu.Unlock()

	if removeErr := os.Remove(seg.filePath); removeErr != nil && !os.IsNotExist(removeErr) {
		o.logger.Ctx(ctx).Errorf("outbox remove uploaded segment %s failed: %v", seg.filePath, removeErr)
	} else if o.untrack != nil {
		o.untrack(seg.filePath)
	}
	if notify != nil {
		select {
		case <-ctx.Done():
		default:
			notify(seg.notice)
		}
	}
	o.logger.Ctx(ctx).Infof("outbox uploaded segment %s after %d attempts", seg.objectKey, seg.attempts)
}

// abandon 处理一个不可重试的分片：出队并保留本地文件，记录告警与计数。
func (o *outbox) abandon(ctx context.Context, seg *outboxSegment, cause error) {
	o.remove(seg)
	totel.RecordOutboxAbandoned(ctx, 1)
	o.logger.Ctx(ctx).Errorf(
		"outbox abandon segment %s after %d attempts, file kept at %s: %v",
		seg.objectKey, seg.attempts, seg.filePath, cause,
	)
}

// remove 把分片移出 outbox 并更新积压指标。
func (o *outbox) remove(seg *outboxSegment) {
	o.mu.Lock()
	for i, item := range o.segments {
		if item == seg {
			o.segments = append(o.segments[:i], o.segments[i+1:]...)
			o.bytes -= seg.size
			break
		}
	}
	depth := int64(len(o.segments))
	o.mu.Unlock()
	totel.RecordOutboxDepth(context.Background(), depth)
}

// newOutboxSegment 依据分片通知构造 outbox 条目，size 取本地文件大小，取不到时退回未压缩字节数。
func (c *capturer) newOutboxSegment(objectKey, filePath string, n notice) *outboxSegment {
	size := int64(n.byteCount)
	if info, err := os.Stat(filePath); err == nil {
		size = info.Size()
	}
	return &outboxSegment{
		objectKey: objectKey,
		filePath:  filePath,
		notice:    n,
		size:      size,
	}
}

// uploadWithRetry 在 uploadOne 内对可重试错误做有限次退避重试，返回最后一次失败。
func (c *capturer) uploadWithRetry(ctx context.Context, objectKey, filePath string) (minio.UploadInfo, error) {
	attempts := c.uploadCfg.RetryMaxAttempts
	if attempts == 0 {
		attempts = 1
	}

	var lastErr error
	for attempt := uint(1); attempt <= attempts; attempt++ {
		info, err := c.putObject(ctx, objectKey, filePath)
		if err == nil {
			return info, nil
		}
		lastErr = err
		reason, retryable := classifyUploadError(err)
		if !retryable || attempt == attempts {
			return minio.UploadInfo{}, err
		}
		totel.RecordUploadRetry(ctx, reason)
		c.logger.Ctx(ctx).Warnf(
			"upload segment %s failed (attempt %d/%d, retry in %s): %v",
			objectKey, attempt, attempts, retryDelay(c.uploadCfg, attempt), err,
		)
		if sleepErr := sleepWithContext(ctx, retryDelay(c.uploadCfg, attempt)); sleepErr != nil {
			return minio.UploadInfo{}, errors.WithStack(sleepErr)
		}
	}
	return minio.UploadInfo{}, lastErr
}

// putObject 执行一次对象上传。
func (c *capturer) putObject(ctx context.Context, objectKey, filePath string) (minio.UploadInfo, error) {
	return c.s3.FPutObject(ctx, objectKey, filePath, uploadObjectOptions())
}
