package reporter

import (
	"context"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/signature"
	grpcpkg "zhongkuisec.com/zhongkui/internal/pkg/grpc"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

// checksumTestKey 是校验用例使用的只读访问密钥。
type checksumTestKey struct {
	secret string
}

// UserID 返回密钥所属用户标识。
func (k *checksumTestKey) UserID() string { return "user-1" }

// IsEnabled 返回密钥是否启用。
func (k *checksumTestKey) IsEnabled() bool { return true }

// Secret 返回校验签名用的密钥明文。
func (k *checksumTestKey) Secret() string { return k.secret }

// ExpiredAt 返回过期时间（测试密钥永不过期）。
func (k *checksumTestKey) ExpiredAt() *time.Time { return nil }

// Domains 返回密钥可用领域。
func (k *checksumTestKey) Domains() []auth.Domain { return []auth.Domain{auth.DomainReporter} }

// Tenants 返回密钥生效租户。
func (k *checksumTestKey) Tenants() []string { return []string{"default"} }

// checksumTestPool 是仅返回固定密钥的访问密钥池替身。
type checksumTestPool struct {
	key auth.AccessKey
}

// GetKey 返回固定密钥。
func (p *checksumTestPool) GetKey(context.Context, string) (auth.AccessKey, error) {
	return p.key, nil
}

// IsDuplicated 始终报告未使用。
func (p *checksumTestPool) IsDuplicated(context.Context, string, time.Time, string) (bool, error) {
	return false, nil
}

// UpdateLastAccess 为空实现。
func (p *checksumTestPool) UpdateLastAccess(context.Context, string) error { return nil }

// TestVerifyFeedbackChecksum 验证逐消息 HMAC：原样通过，篡改字段后拒绝。
func TestVerifyFeedbackChecksum(t *testing.T) {
	const secret = "checksum-test-secret"
	srv := &ReporterService{keys: &checksumTestPool{key: &checksumTestKey{secret: secret}}}
	ctx := context.WithValue(context.Background(), grpcpkg.AccessKeyPrincipal, &auth.Principal{
		KeyID:  "ak-1",
		UserID: "user-1",
	})

	request := &reporter_v1.FeedbackRequest{
		Timestamp: 1,
		SessionId: "6f1d0f2e-1c1e-4f5e-9d3a-2b7c8d9e0f10",
		Uploaded:  true,
		SecretKey: "session-secret",
	}
	payload, err := auth.FeedbackChecksumPayload(request)
	if err != nil {
		t.Fatalf("build payload: %v", err)
	}
	signed, err := signature.NewHMACSHA256Signaturer(secret).Sign(string(payload))
	if err != nil {
		t.Fatalf("sign payload: %v", err)
	}
	request.Checksum = []byte(signed)
	if err := srv.verifyFeedbackChecksum(ctx, request); err != nil {
		t.Fatalf("valid checksum rejected: %v", err)
	}

	tampered, ok := proto.Clone(request).(*reporter_v1.FeedbackRequest)
	if !ok {
		t.Fatal("clone feedback request failed")
	}
	tampered.Uploaded = false
	err = srv.verifyFeedbackChecksum(ctx, tampered)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("tampered checksum code = %v, want PermissionDenied", status.Code(err))
	}

	missing := &reporter_v1.FeedbackRequest{Timestamp: 2, SessionId: request.SessionId}
	err = srv.verifyFeedbackChecksum(ctx, missing)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("missing checksum code = %v, want PermissionDenied", status.Code(err))
	}
}

// TestVerifyFeedbackChecksumWithoutPool 验证密钥池缺失时失败关闭。
func TestVerifyFeedbackChecksumWithoutPool(t *testing.T) {
	srv := &ReporterService{}
	ctx := context.WithValue(context.Background(), grpcpkg.AccessKeyPrincipal, &auth.Principal{KeyID: "ak-1"})
	err := srv.verifyFeedbackChecksum(ctx, &reporter_v1.FeedbackRequest{})
	if status.Code(err) != codes.Internal {
		t.Fatalf("missing pool code = %v, want Internal", status.Code(err))
	}
}
