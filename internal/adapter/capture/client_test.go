package capture

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/zap"
	"zhongkuisec.com/zhongkui/internal/adapter/capture/totel"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

// newTestCaptureClient 创建一个用于测试的 CaptureClient，使用临时目录作为 DumpDir
// s3 和 gRPC client 传 nil 即可，本测试不依赖 Run 流程
func newTestCaptureClient(t *testing.T, dumpDir string) *CaptureClient {
	t.Helper()
	// 采集链路的指标由 NewCaptureClient 初始化，测试内显式初始化以覆盖埋点路径。
	totel.InitMetrics()
	logger, err := logging.NewProductionLogger(&logging.LoggerCfg{
		Level:            zap.NewAtomicLevelAt(zap.DebugLevel),
		Development:      true,
		Encoding:         "console",
		OutputPaths:      []string{"stdout"},
		ErrorOutputPaths: []string{"stderr"},
	})
	So(err, ShouldBeNil)
	return &CaptureClient{
		cfg: &Config{
			Resource: reporter_v1.ResourceRaw{
				Tenant:  "test",
				Name:    "test-capture",
				Version: "v1.0.0",
			},
			Upload: UploadConfig{
				DumpDir: dumpDir,
			},
		},
		logger: logger,
	}
}

// createTempZKCN 在指定目录创建一个模拟的 zkcn 文件，返回文件路径
func createTempZKCN(t *testing.T, dir, filename string) string {
	t.Helper()
	path := filepath.Join(dir, filename)
	err := os.WriteFile(path, []byte("mock zkcn content"), 0644)
	So(err, ShouldBeNil)
	return path
}

// syncMapLen 返回 sync.Map 中的元素个数
func syncMapLen(m *sync.Map) int {
	count := 0
	m.Range(func(_, _ any) bool {
		count++
		return true
	})
	return count
}

// TestCaptureClient_Shutdown 验证 CaptureClient 关闭时对未上传分片的处理：
// 分片密钥只在内存中，退出后无法再解密，因此保留文件并保留追踪记录，不再静默删除。
func TestCaptureClient_Shutdown(t *testing.T) {
	Convey("CaptureClient Shutdown 未上传分片处理", t, func() {

		Convey("Shutdown 保留所有未上传分片并维持追踪记录", func() {
			dumpDir := t.TempDir()
			client := newTestCaptureClient(t, dumpDir)

			// 模拟 dump 阶段创建了 3 个 zkcn 文件并注册到 pendingFiles
			file1 := createTempZKCN(t, dumpDir, "1000.session1.zkcn")
			file2 := createTempZKCN(t, dumpDir, "2000.session1.zkcn")
			file3 := createTempZKCN(t, dumpDir, "3000.session1.zkcn")

			client.trackFile(file1)
			client.trackFile(file2)
			client.trackFile(file3)

			// 执行 Shutdown
			err := client.Shutdown()
			So(err, ShouldBeNil)

			// 验证文件仍保留在本地，等待人工清理
			_, err = os.Stat(file1)
			So(err, ShouldBeNil)

			_, err = os.Stat(file2)
			So(err, ShouldBeNil)

			_, err = os.Stat(file3)
			So(err, ShouldBeNil)

			// 追踪记录保留，供运维定位残留分片
			So(syncMapLen(&client.pendingFiles), ShouldEqual, 3)
		})

		Convey("Shutdown 不影响已上传并解除追踪的文件", func() {
			dumpDir := t.TempDir()
			client := newTestCaptureClient(t, dumpDir)

			uploadedFile := createTempZKCN(t, dumpDir, "1000.uploaded.zkcn")
			pendingFile := createTempZKCN(t, dumpDir, "2000.pending.zkcn")

			client.trackFile(uploadedFile)
			client.trackFile(pendingFile)

			// 模拟 uploadedFile 上传成功：解除追踪并删除文件
			client.untrackFile(uploadedFile)
			So(os.Remove(uploadedFile), ShouldBeNil)

			err := client.Shutdown()
			So(err, ShouldBeNil)

			_, err = os.Stat(uploadedFile)
			So(os.IsNotExist(err), ShouldBeTrue)

			_, err = os.Stat(pendingFile)
			So(err, ShouldBeNil)

			So(syncMapLen(&client.pendingFiles), ShouldEqual, 1)
		})

		Convey("Shutdown 对不存在的文件不应报错", func() {
			dumpDir := t.TempDir()
			client := newTestCaptureClient(t, dumpDir)

			nonExistentPath := filepath.Join(dumpDir, "9999.nonexistent.zkcn")
			client.trackFile(nonExistentPath)

			err := client.Shutdown()
			So(err, ShouldBeNil)
		})

		Convey("Shutdown 空 pendingFiles 不应报错", func() {
			dumpDir := t.TempDir()
			client := newTestCaptureClient(t, dumpDir)

			err := client.Shutdown()
			So(err, ShouldBeNil)
		})

		Convey("Shutdown 会先尽力重投 outbox 中的分片", func() {
			dumpDir := t.TempDir()
			client := newTestCaptureClient(t, dumpDir)
			client.cfg.Upload.ShutdownGrace = 2 * time.Second
			client.outbox = newOutbox(&client.cfg.Upload, &stubUploader{}, client.logger, client.untrackFile)

			path := createTempZKCN(t, dumpDir, "3000.outbox.zkcn")
			client.trackFile(path)
			client.outbox.Push(&outboxSegment{objectKey: "key-outbox", filePath: path, size: 17})

			err := client.Shutdown()
			So(err, ShouldBeNil)

			// outbox 重投成功后文件被删除并解除追踪
			_, statErr := os.Stat(path)
			So(os.IsNotExist(statErr), ShouldBeTrue)
			So(syncMapLen(&client.pendingFiles), ShouldEqual, 0)
		})

		Convey("trackFile 和 untrackFile 并发安全", func() {
			dumpDir := t.TempDir()
			client := newTestCaptureClient(t, dumpDir)

			// 并发注册和取消注册
			done := make(chan struct{})
			go func() {
				for i := 0; i < 100; i++ {
					client.trackFile(filepath.Join(dumpDir, "concurrent.zkcn"))
				}
				close(done)
			}()

			for i := 0; i < 100; i++ {
				client.untrackFile(filepath.Join(dumpDir, "concurrent.zkcn"))
			}

			<-done

			// 不应 panic，pendingFiles 状态应一致
			err := client.Shutdown()
			So(err, ShouldBeNil)
		})
	})
}
