package s3

import (
	"strings"
	"testing"
)

// TestNewUploadOnlyS3Client 验证仅上传客户端不依赖密钥派生即可创建，且默认加解密管道保持未初始化。
func TestNewUploadOnlyS3Client(t *testing.T) {
	cfg := &Config{
		Endpoint:  "127.0.0.1:9000",
		AccessKey: "test",
		SecretKey: "test-secret",
		Bucket:    "capture",
	}
	client, err := NewUploadOnlyS3Client(cfg)
	if err != nil {
		t.Fatalf("创建仅上传 S3 客户端失败: %v", err)
	}
	if client.GetEndpoint() != cfg.Endpoint {
		t.Errorf("endpoint = %q, want %q", client.GetEndpoint(), cfg.Endpoint)
	}
	if client.Bucket() != cfg.Bucket {
		t.Errorf("bucket = %q, want %q", client.Bucket(), cfg.Bucket)
	}
	if client.pipeline != nil {
		t.Errorf("仅上传客户端不应初始化默认加解密管道")
	}
	if _, err := client.defaultPipeline(); err == nil {
		t.Errorf("仅上传客户端调用默认加解密管道应返回错误")
	} else if !strings.Contains(err.Error(), "upload-only client") {
		t.Errorf("默认加解密管道错误信息不明确: %v", err)
	}
}
