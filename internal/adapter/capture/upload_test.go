package capture

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/zap"

	"zhongkuisec.com/zhongkui/internal/adapter/capture/totel"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// stubUploader 是 objectUploader 的测试替身：按调用次序返回预设错误，并记录调用次数。
type stubUploader struct {
	// mu 保护 calls 与 errs 的读取。
	mu sync.Mutex
	// calls 已发生的上传调用次数。
	calls int
	// errs 第 N 次调用返回的错误，索引为 calls-1；超出长度时返回 nil。
	errs []error
}

// FPutObject 记录一次调用并返回预设结果。
func (s *stubUploader) FPutObject(_ context.Context, _, filePath string, _ minio.PutObjectOptions) (minio.UploadInfo, error) {
	s.mu.Lock()
	index := s.calls
	s.calls++
	err := error(nil)
	if index < len(s.errs) {
		err = s.errs[index]
	}
	s.mu.Unlock()
	if err != nil {
		return minio.UploadInfo{}, err
	}
	info := minio.UploadInfo{}
	if fileInfo, statErr := os.Stat(filePath); statErr == nil {
		info.Size = fileInfo.Size()
	}
	return info, nil
}

// Calls 返回当前已发生的上传调用次数。
func (s *stubUploader) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// retryableUploadErr 构造一个可重试的服务端错误。
func retryableUploadErr() error {
	return minio.ErrorResponse{Code: "SlowDown", StatusCode: 503}
}

// permanentUploadErr 构造一个不可重试的配置类错误。
func permanentUploadErr() error {
	return minio.ErrorResponse{Code: "AccessDenied", StatusCode: 403}
}

// newTestLogger 创建测试用日志记录器，并初始化采集链路的 OpenTelemetry 指标，
// 使上传重试与 outbox 的埋点可在测试中生效。
func newTestLogger(t *testing.T) *logging.Logger {
	t.Helper()
	totel.InitMetrics()
	logger, err := logging.NewProductionLogger(&logging.LoggerCfg{
		Level:            zap.NewAtomicLevelAt(zap.DebugLevel),
		Development:      true,
		Encoding:         "console",
		OutputPaths:      []string{"stdout"},
		ErrorOutputPaths: []string{"stderr"},
	})
	So(err, ShouldBeNil)
	return logger
}

// newTestUploadConfig 构造重试间隔极短的上传配置，使重试测试不依赖真实等待。
func newTestUploadConfig() *UploadConfig {
	return &UploadConfig{
		DumpDir:              os.TempDir(),
		RetryMaxAttempts:     3,
		RetryInitialInterval: time.Millisecond,
		RetryMaxInterval:     2 * time.Millisecond,
		OutboxMaxSegments:    512,
		OutboxMaxBytes:       2 << 20,
	}
}

// newTestCapturer 构造只用于上传路径的 capturer。
func newTestCapturer(t *testing.T, uploader objectUploader, cfg *UploadConfig, untrack func(string)) *capturer {
	t.Helper()
	return &capturer{
		uploadCfg:   cfg,
		logger:      newTestLogger(t),
		s3:          uploader,
		untrackFile: untrack,
	}
}

// netTempError 实现 net.Error，用于覆盖网络类错误的分类分支。
type netTempError struct{}

// Error 返回错误描述。
func (netTempError) Error() string { return "network unreachable" }

// Timeout 表示该错误不是超时错误。
func (netTempError) Timeout() bool { return false }

// Temporary 表示该错误可重试。
func (netTempError) Temporary() bool { return true }

// createSegmentFile 在临时目录创建一个分片文件并返回路径。
func createSegmentFile(t *testing.T, dir, name string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	So(os.WriteFile(path, []byte("segment-bytes"), 0600), ShouldBeNil)
	return path
}

// waitUntil 轮询 cond 直到返回 true 或超时，用于断言异步 outbox 行为。
func waitUntil(t *testing.T, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	return cond()
}

// TestClassifyUploadError 验证上传错误的可重试判定与原因分类。
func TestClassifyUploadError(t *testing.T) {
	Convey("classifyUploadError 按错误类型分流", t, func() {
		reason, retryable := classifyUploadError(nil)
		So(reason, ShouldBeEmpty)
		So(retryable, ShouldBeFalse)

		reason, retryable = classifyUploadError(context.Canceled)
		So(reason, ShouldBeEmpty)
		So(retryable, ShouldBeFalse)

		reason, retryable = classifyUploadError(context.DeadlineExceeded)
		So(reason, ShouldEqual, uploadRetryReasonTimeout)
		So(retryable, ShouldBeTrue)

		reason, retryable = classifyUploadError(&netTempError{})
		So(reason, ShouldEqual, uploadRetryReasonNetwork)
		So(retryable, ShouldBeTrue)

		reason, retryable = classifyUploadError(retryableUploadErr())
		So(reason, ShouldEqual, uploadRetryReasonServer)
		So(retryable, ShouldBeTrue)

		_, retryable = classifyUploadError(permanentUploadErr())
		So(retryable, ShouldBeFalse)

		_, retryable = classifyUploadError(os.ErrNotExist)
		So(retryable, ShouldBeFalse)

		reason, retryable = classifyUploadError(errors.New("transport blew up"))
		So(reason, ShouldEqual, uploadRetryReasonNetwork)
		So(retryable, ShouldBeTrue)
	})
}

// TestRetryDelay 验证退避间隔按 2 倍增长并封顶。
func TestRetryDelay(t *testing.T) {
	Convey("retryDelay 指数退避并封顶", t, func() {
		cfg := &UploadConfig{RetryInitialInterval: 100 * time.Millisecond, RetryMaxInterval: 250 * time.Millisecond}
		So(retryDelay(cfg, 1), ShouldEqual, 100*time.Millisecond)
		So(retryDelay(cfg, 2), ShouldEqual, 200*time.Millisecond)
		So(retryDelay(cfg, 3), ShouldEqual, 250*time.Millisecond)
		So(retryDelay(cfg, 9), ShouldEqual, 250*time.Millisecond)

		Convey("未配置间隔时使用 1s 初始值", func() {
			zero := &UploadConfig{}
			So(retryDelay(zero, 1), ShouldEqual, time.Second)
		})
	})
}

// TestUploadWithRetry 验证分片上传的内部重试：成功后返回、耗尽后失败、配置类错误不重试。
func TestUploadWithRetry(t *testing.T) {
	Convey("uploadWithRetry 的重试语义", t, func() {
		dir := t.TempDir()

		Convey("前两次可重试失败后成功", func() {
			path := createSegmentFile(t, dir, "a.zkcn")
			uploader := &stubUploader{errs: []error{retryableUploadErr(), retryableUploadErr()}}
			c := newTestCapturer(t, uploader, newTestUploadConfig(), nil)

			info, err := c.uploadWithRetry(context.Background(), "key-a", path)
			So(err, ShouldBeNil)
			So(uploader.Calls(), ShouldEqual, 3)
			So(info.Size, ShouldEqual, int64(len("segment-bytes")))
		})

		Convey("重试耗尽返回最后一次错误", func() {
			path := createSegmentFile(t, dir, "b.zkcn")
			uploader := &stubUploader{errs: []error{retryableUploadErr(), retryableUploadErr(), retryableUploadErr()}}
			c := newTestCapturer(t, uploader, newTestUploadConfig(), nil)

			_, err := c.uploadWithRetry(context.Background(), "key-b", path)
			So(err, ShouldNotBeNil)
			So(uploader.Calls(), ShouldEqual, 3)
		})

		Convey("配置类错误不重试", func() {
			path := createSegmentFile(t, dir, "c.zkcn")
			uploader := &stubUploader{errs: []error{permanentUploadErr()}}
			c := newTestCapturer(t, uploader, newTestUploadConfig(), nil)

			_, err := c.uploadWithRetry(context.Background(), "key-c", path)
			So(err, ShouldNotBeNil)
			So(uploader.Calls(), ShouldEqual, 1)
		})
	})
}

// TestUploadOne 验证 uploadOne 只在上传成功时删除文件并解除追踪。
func TestUploadOne(t *testing.T) {
	Convey("uploadOne 的删除与追踪语义", t, func() {
		dir := t.TempDir()

		Convey("上传成功后删除文件并解除追踪", func() {
			path := createSegmentFile(t, dir, "ok.zkcn")
			untracked := make([]string, 0, 1)
			c := newTestCapturer(t, &stubUploader{}, newTestUploadConfig(), func(p string) {
				untracked = append(untracked, p)
			})

			err := c.uploadOne(context.Background(), "key-ok", path, notice{})
			So(err, ShouldBeNil)
			_, statErr := os.Stat(path)
			So(os.IsNotExist(statErr), ShouldBeTrue)
			So(untracked, ShouldResemble, []string{path})
		})

		Convey("上传失败后保留文件且不解除追踪", func() {
			path := createSegmentFile(t, dir, "fail.zkcn")
			tracked := make([]string, 0, 1)
			c := newTestCapturer(t, &stubUploader{errs: []error{permanentUploadErr()}}, newTestUploadConfig(), func(p string) {
				tracked = append(tracked, p)
			})

			err := c.uploadOne(context.Background(), "key-fail", path, notice{})
			So(err, ShouldNotBeNil)
			_, statErr := os.Stat(path)
			So(statErr, ShouldBeNil)
			So(tracked, ShouldBeEmpty)
		})
	})
}

// TestOutboxEvict 验证 outbox 在超出段数或字节上限时淘汰最旧分片。
func TestOutboxEvict(t *testing.T) {
	Convey("outbox 超限淘汰最旧分片", t, func() {
		dir := t.TempDir()

		Convey("超出段数上限时淘汰队首", func() {
			cfg := newTestUploadConfig()
			cfg.OutboxMaxSegments = 2
			cfg.OutboxMaxBytes = 0
			box := newOutbox(cfg, &stubUploader{}, newTestLogger(t), nil)

			first := createSegmentFile(t, dir, "1.zkcn")
			second := createSegmentFile(t, dir, "2.zkcn")
			third := createSegmentFile(t, dir, "3.zkcn")
			box.Push(&outboxSegment{objectKey: "1", filePath: first, size: 10})
			box.Push(&outboxSegment{objectKey: "2", filePath: second, size: 10})
			box.Push(&outboxSegment{objectKey: "3", filePath: third, size: 10})

			segments, bytes := box.Depth()
			So(segments, ShouldEqual, 2)
			So(bytes, ShouldEqual, 20)
			_, statErr := os.Stat(first)
			So(os.IsNotExist(statErr), ShouldBeTrue)
		})

		Convey("超出字节上限时淘汰队首", func() {
			cfg := newTestUploadConfig()
			cfg.OutboxMaxSegments = 0
			cfg.OutboxMaxBytes = 10
			box := newOutbox(cfg, &stubUploader{}, newTestLogger(t), nil)

			first := createSegmentFile(t, dir, "1.zkcn")
			second := createSegmentFile(t, dir, "2.zkcn")
			box.Push(&outboxSegment{objectKey: "1", filePath: first, size: 8})
			box.Push(&outboxSegment{objectKey: "2", filePath: second, size: 8})

			segments, _ := box.Depth()
			So(segments, ShouldEqual, 1)
			_, statErr := os.Stat(first)
			So(os.IsNotExist(statErr), ShouldBeTrue)
		})
	})
}

// TestOutboxRetryAndNotify 验证 outbox 在退避后重投成功，并把通知交回 Feedback 链路。
func TestOutboxRetryAndNotify(t *testing.T) {
	Convey("outbox 重投成功后上报通知", t, func() {
		dir := t.TempDir()
		path := createSegmentFile(t, dir, "retry.zkcn")
		cfg := newTestUploadConfig()
		uploader := &stubUploader{errs: []error{retryableUploadErr()}}

		notified := make(chan notice, 1)
		untracked := make(chan string, 1)
		box := newOutbox(cfg, uploader, newTestLogger(t), func(p string) { untracked <- p })
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		box.Start(ctx, func(n notice) { notified <- n })

		box.Push(&outboxSegment{objectKey: "key-retry", filePath: path, size: 13, notice: notice{packetCount: 7}})

		var got notice
		select {
		case got = <-notified:
		case <-time.After(2 * time.Second):
			t.Fatal("outbox 未在超时内上报通知")
		}
		So(got.packetCount, ShouldEqual, 7)
		select {
		case p := <-untracked:
			So(p, ShouldEqual, path)
		case <-time.After(2 * time.Second):
			t.Fatal("outbox 未在超时内解除文件追踪")
		}
		So(waitUntil(t, func() bool { segments, _ := box.Depth(); return segments == 0 }), ShouldBeTrue)
		_, statErr := os.Stat(path)
		So(os.IsNotExist(statErr), ShouldBeTrue)
		So(uploader.Calls(), ShouldEqual, 2)

		box.Stop()
	})
}

// TestOutboxAbandonPermanentError 验证不可重试错误使分片出队但保留本地文件。
func TestOutboxAbandonPermanentError(t *testing.T) {
	Convey("outbox 对不可重试错误保留文件并出队", t, func() {
		dir := t.TempDir()
		path := createSegmentFile(t, dir, "denied.zkcn")
		cfg := newTestUploadConfig()
		box := newOutbox(cfg, &stubUploader{errs: []error{permanentUploadErr()}}, newTestLogger(t), nil)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		notified := make(chan notice, 1)
		box.Start(ctx, func(n notice) { notified <- n })

		box.Push(&outboxSegment{objectKey: "key-denied", filePath: path, size: 13})

		So(waitUntil(t, func() bool { segments, _ := box.Depth(); return segments == 0 }), ShouldBeTrue)
		_, statErr := os.Stat(path)
		So(statErr, ShouldBeNil)
		select {
		case <-notified:
			t.Fatal("不可重试错误不应上报通知")
		default:
		}

		box.Stop()
	})
}

// TestTrackBacklog 验证待上传积压计数与 outbox 深度合并写入指标，且扣减后不会出现负值。
func TestTrackBacklog(t *testing.T) {
	Convey("trackBacklog 合并队列与 outbox 积压", t, func() {
		cfg := newTestUploadConfig()
		box := newOutbox(cfg, &stubUploader{}, newTestLogger(t), nil)
		c := &capturer{logger: newTestLogger(t), uploadCfg: cfg, outbox: box}
		ctx := context.Background()

		c.trackBacklog(ctx, 2, 100)
		So(c.backlogSegments.Load(), ShouldEqual, 2)
		So(c.backlogBytes.Load(), ShouldEqual, 100)

		// 移交 outbox 的分片由 outbox 深度继续计入，队列侧同步扣减
		box.Push(&outboxSegment{objectKey: "key-backlog", filePath: filepath.Join(t.TempDir(), "b.zkcn"), size: 50})
		c.trackBacklog(ctx, -2, -100)
		So(c.backlogSegments.Load(), ShouldEqual, 0)
		So(c.backlogBytes.Load(), ShouldEqual, 0)
		segments, bytes := box.Depth()
		So(segments, ShouldEqual, 1)
		So(bytes, ShouldEqual, 50)
	})
}

// TestOutboxFlush 验证退出前 flush 会忽略退避立即重投并清空 outbox。
func TestOutboxFlush(t *testing.T) {
	Convey("outbox flush 立即重投全部分片", t, func() {
		dir := t.TempDir()
		path := createSegmentFile(t, dir, "flush.zkcn")
		cfg := newTestUploadConfig()
		// nextAttempt 设在很久之后，验证 flush 会忽略退避。
		box := newOutbox(cfg, &stubUploader{}, newTestLogger(t), nil)
		box.Push(&outboxSegment{
			objectKey:   "key-flush",
			filePath:    path,
			size:        13,
			nextAttempt: time.Now().Add(time.Hour),
		})

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		box.flush(ctx)

		segments, _ := box.Depth()
		So(segments, ShouldEqual, 0)
		_, statErr := os.Stat(path)
		So(os.IsNotExist(statErr), ShouldBeTrue)
	})
}
