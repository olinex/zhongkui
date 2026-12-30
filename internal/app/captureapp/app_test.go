package captureapp

import (
	"context"
	"testing"

	"github.com/spf13/viper"
)

// TestNewWithoutDatabaseOrOtelSections 验证独立采集装配不要求 crypto（密码本）/ database / redis / etcd 与 [otel] 段，
// 缺少这些配置时仍可完成装配且 OTel 保持 no-op。
func TestNewWithoutDatabaseOrOtelSections(t *testing.T) {
	v := viper.New()
	v.Set("zap.capture.level", "info")
	v.Set("zap.capture.encoding", "console")
	v.Set("zap.capture.outputPaths", []string{"stdout"})
	v.Set("zap.capture.errorOutputPaths", []string{"stderr"})
	v.Set("s3.endpoint", "127.0.0.1:9000")
	v.Set("s3.accessKey", "test")
	v.Set("s3.secretKey", "test-secret")
	v.Set("s3.bucket", "test-bucket")
	v.Set("grpc.client.reporter.host", "127.0.0.1")
	v.Set("grpc.client.reporter.port", 9090)
	v.Set("capture.resource.tenant", "test")
	v.Set("capture.resource.name", "capture")
	v.Set("capture.resource.version", "1")

	app, err := newFromViper(context.Background(), v)
	if err != nil {
		t.Fatalf("缺少 database / otel 段时应可装配: %v", err)
	}
	if app.Capture == nil || app.Viper == nil {
		t.Fatalf("装配结果缺少抓包客户端或配置实例")
	}
	if err := app.Shutdown(context.Background()); err != nil {
		t.Fatalf("关闭失败: %v", err)
	}
}
