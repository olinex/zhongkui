package grpc

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/signature"
)

// mockAccessKey 是 auth.AccessKey 接口的模拟实现，用于单元测试
type mockAccessKey struct {
	userID    string
	enabled   bool
	secret    string
	expiredAt *time.Time
	domains   []auth.Domain
	tenants   []string
}

// UserID 返回访问密钥归属的用户 ID。
func (m *mockAccessKey) UserID() string { return m.userID }

// IsEnabled 返回访问密钥是否启用。
func (m *mockAccessKey) IsEnabled() bool { return m.enabled }

// Secret 返回访问密钥的签名密钥。
func (m *mockAccessKey) Secret() string { return m.secret }

// ExpiredAt 返回访问密钥的过期时间。
func (m *mockAccessKey) ExpiredAt() *time.Time { return m.expiredAt }

// Domains 返回访问密钥的可用领域，未设置时默认为 web。
func (m *mockAccessKey) Domains() []auth.Domain {
	if m.domains == nil {
		return []auth.Domain{auth.DomainWeb}
	}
	return m.domains
}

// Tenants 返回访问密钥生效的租户，未设置时默认为 default。
func (m *mockAccessKey) Tenants() []string {
	if m.tenants == nil {
		return []string{"default"}
	}
	return m.tenants
}

// mockAccessKeyPool 是 auth.AccessKeyPool 接口的模拟实现，用于单元测试
type mockAccessKeyPool struct {
	key             *mockAccessKey
	getKeyErr       error
	isDuplicated    bool
	isDuplicatedErr error
	updateLastErr   error
}

// GetKey 返回预设的访问密钥或预设的查询错误。
func (m *mockAccessKeyPool) GetKey(_ context.Context, _ string) (auth.AccessKey, error) {
	if m.getKeyErr != nil {
		return nil, m.getKeyErr
	}
	if m.key == nil {
		return nil, nil
	}
	return m.key, nil
}

// IsDuplicated 返回预设的随机串重复判定与错误。
func (m *mockAccessKeyPool) IsDuplicated(_ context.Context, _ string, _ time.Time, _ string) (bool, error) {
	return m.isDuplicated, m.isDuplicatedErr
}

// UpdateLastAccess 返回预设的最后访问时间更新错误。
func (m *mockAccessKeyPool) UpdateLastAccess(_ context.Context, _ string) error {
	return m.updateLastErr
}

// buildToken 构建认证令牌，格式为 accessKeyID:timestamp:nonce:base64(method):signature
func buildToken(accessKeyID, secret, method string, timestamp int64, nonce string) string {
	timestampStr := strconv.FormatInt(timestamp, 10)
	base64Method := base64.URLEncoding.EncodeToString([]byte(method))
	signaturer := signature.NewHMACSHA256Signaturer(secret)
	raw := fmt.Sprintf("%s/%s/%s/%s", timestampStr, nonce, method, "")
	signature, _ := signaturer.Sign(raw)
	return fmt.Sprintf("%s:%s:%s:%s:%s", accessKeyID, timestampStr, nonce, base64Method, signature)
}

// TestNewAccessKeyAuthenticator 验证认证器实例可被正确创建并持有密钥池与必需领域。
func TestNewAccessKeyAuthenticator(t *testing.T) {
	Convey("TestNewAccessKeyAuthenticator", t, func() {
		Convey("应该成功创建认证器实例", func() {
			pool := &mockAccessKeyPool{}
			authenticator := NewAccessKeyAuthenticator(pool, auth.DomainReporter)
			So(authenticator, ShouldNotBeNil)
			So(authenticator.pool, ShouldEqual, pool)
			So(authenticator.requiredDomain, ShouldEqual, auth.DomainReporter)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_Success 验证有效令牌可成功认证并返回用户 ID。
func TestAccessKeyAuthenticator_Handle_Success(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_Success", t, func() {
		now := time.Now().UTC()
		expiredAt := now.Add(24 * time.Hour)
		key := &mockAccessKey{
			userID:    "user-123",
			enabled:   true,
			secret:    "test-secret",
			expiredAt: &expiredAt,
		}
		pool := &mockAccessKeyPool{key: key}
		authenticator := NewAccessKeyAuthenticator(pool, "")
		method := "/test.Service/Method"

		Convey("当提供有效的令牌时，应该认证成功并返回用户ID", func() {
			token := buildToken("ak-001", "test-secret", method, now.UnixMilli(), "random-nonce")
			principal, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldBeNil)
			So(principal.UserID, ShouldEqual, "user-123")
		})

		Convey("当密钥没有设置过期时间时，也应该认证成功", func() {
			keyNoExpiry := &mockAccessKey{
				userID:    "user-456",
				enabled:   true,
				secret:    "another-secret",
				expiredAt: nil,
			}
			poolNoExpiry := &mockAccessKeyPool{key: keyNoExpiry}
			authNoExpiry := NewAccessKeyAuthenticator(poolNoExpiry, "")
			token := buildToken("ak-002", "another-secret", method, now.UnixMilli(), "nonce-abc")
			principal, err := authNoExpiry.Handle(context.Background(), method, token)
			So(err, ShouldBeNil)
			So(principal.UserID, ShouldEqual, "user-456")
		})

		Convey("当密钥的过期时间在请求时间戳之后时，应该认证成功", func() {
			token := buildToken("ak-001", "test-secret", method, now.UnixMilli(), "nonce-future")
			principal, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldBeNil)
			So(principal.UserID, ShouldEqual, "user-123")
		})
	})
}

// TestAccessKeyAuthenticator_Handle_InvalidTokenFormat 验证令牌格式非法时返回未认证错误。
func TestAccessKeyAuthenticator_Handle_InvalidTokenFormat(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_InvalidTokenFormat", t, func() {
		pool := &mockAccessKeyPool{}
		authenticator := NewAccessKeyAuthenticator(pool, "")

		Convey("当令牌为空字符串时，应该返回ErrInvalidToken", func() {
			_, err := authenticator.Handle(context.Background(), "/test.Service/Method", "")
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})

		Convey("当令牌缺少部分字段时，应该返回ErrInvalidToken", func() {
			_, err := authenticator.Handle(context.Background(), "/test.Service/Method", "ak:123:nonce")
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})

		Convey("当令牌有过多部分时，应该返回ErrInvalidToken", func() {
			_, err := authenticator.Handle(context.Background(), "/test.Service/Method", "a:b:c:d:e:f")
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_InvalidBase64Method 验证方法名 Base64 解码失败时返回未认证错误。
func TestAccessKeyAuthenticator_Handle_InvalidBase64Method(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_InvalidBase64Method", t, func() {
		pool := &mockAccessKeyPool{}
		authenticator := NewAccessKeyAuthenticator(pool, "")

		Convey("当Base64编码的方法名无效时，应该返回ErrInvalidToken", func() {
			token := "ak-001:1234567890:nonce:!!!invalid-base64!!!:signature"
			_, err := authenticator.Handle(context.Background(), "/test.Service/Method", token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_MethodMismatch 验证令牌方法名与实际调用不一致时返回未认证错误。
func TestAccessKeyAuthenticator_Handle_MethodMismatch(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_MethodMismatch", t, func() {
		key := &mockAccessKey{
			userID:  "user-123",
			enabled: true,
			secret:  "test-secret",
		}
		pool := &mockAccessKeyPool{key: key}
		authenticator := NewAccessKeyAuthenticator(pool, "")

		Convey("当令牌中的方法名与实际调用的方法名不匹配时，应该返回ErrInvalidToken", func() {
			tokenMethod := "/test.Service/Get"
			actualMethod := "/test.Service/Create"
			token := buildToken("ak-001", "test-secret", tokenMethod, time.Now().UTC().UnixMilli(), "nonce-xyz")
			_, err := authenticator.Handle(context.Background(), actualMethod, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_InvalidTimestamp 验证时间戳非整数时返回未认证错误。
func TestAccessKeyAuthenticator_Handle_InvalidTimestamp(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_InvalidTimestamp", t, func() {
		key := &mockAccessKey{
			userID:  "user-123",
			enabled: true,
			secret:  "test-secret",
		}
		pool := &mockAccessKeyPool{key: key}
		authenticator := NewAccessKeyAuthenticator(pool, "")
		method := "/test.Service/Method"
		base64Method := base64.URLEncoding.EncodeToString([]byte(method))

		Convey("当时间戳不是有效整数时，应该返回ErrInvalidToken", func() {
			token := fmt.Sprintf("ak-001:not-a-number:nonce:%s:signature", base64Method)
			_, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_NonceDuplicated 验证随机串被复用时返回未认证错误。
func TestAccessKeyAuthenticator_Handle_NonceDuplicated(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_NonceDuplicated", t, func() {
		pool := &mockAccessKeyPool{
			isDuplicated: true,
			key: &mockAccessKey{
				userID:  "user-123",
				enabled: true,
				secret:  "test-secret",
			},
		}
		authenticator := NewAccessKeyAuthenticator(pool, "")
		method := "/test.Service/Method"

		Convey("当nonce已被使用时，应该返回ErrNonceDuplicated", func() {
			token := buildToken("ak-001", "test-secret", method, time.Now().UTC().UnixMilli(), "reused-nonce")
			_, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_IsDuplicatedError 验证随机串重复检查内部错误时返回内部错误。
func TestAccessKeyAuthenticator_Handle_IsDuplicatedError(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_IsDuplicatedError", t, func() {
		pool := &mockAccessKeyPool{
			isDuplicatedErr: fmt.Errorf("database error"),
		}
		authenticator := NewAccessKeyAuthenticator(pool, "")
		method := "/test.Service/Method"

		Convey("当nonce重复检查发生内部错误时，应该返回ErrInternal", func() {
			token := buildToken("ak-001", "test-secret", method, time.Now().UTC().UnixMilli(), "nonce")
			_, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Internal)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_GetKeyError 验证查询密钥内部错误时返回内部错误。
func TestAccessKeyAuthenticator_Handle_GetKeyError(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_GetKeyError", t, func() {
		pool := &mockAccessKeyPool{
			getKeyErr: fmt.Errorf("database error"),
		}
		authenticator := NewAccessKeyAuthenticator(pool, "")
		method := "/test.Service/Method"

		Convey("当查询密钥发生内部错误时，应该返回ErrInternal", func() {
			token := buildToken("ak-001", "test-secret", method, time.Now().UTC().UnixMilli(), "nonce")
			_, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Internal)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_KeyNotFound 验证密钥不存在时返回未认证错误。
func TestAccessKeyAuthenticator_Handle_KeyNotFound(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_KeyNotFound", t, func() {
		pool := &mockAccessKeyPool{key: nil}
		authenticator := NewAccessKeyAuthenticator(pool, "")
		method := "/test.Service/Method"

		Convey("当密钥不存在时，应该返回ErrInvalidToken", func() {
			token := buildToken("ak-001", "test-secret", method, time.Now().UTC().UnixMilli(), "nonce")
			_, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_KeyDisabled 验证密钥被禁用时返回权限不足错误。
func TestAccessKeyAuthenticator_Handle_KeyDisabled(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_KeyDisabled", t, func() {
		key := &mockAccessKey{
			userID:  "user-123",
			enabled: false,
			secret:  "test-secret",
		}
		pool := &mockAccessKeyPool{key: key}
		authenticator := NewAccessKeyAuthenticator(pool, "")
		method := "/test.Service/Method"

		Convey("当密钥已被禁用时，应该返回ErrAccessKeyDisabled", func() {
			token := buildToken("ak-001", "test-secret", method, time.Now().UTC().UnixMilli(), "nonce")
			_, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.PermissionDenied)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_KeyExpired 验证密钥过期时返回权限不足错误、未过期时认证成功。
func TestAccessKeyAuthenticator_Handle_KeyExpired(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_KeyExpired", t, func() {
		now := time.Now().UTC()
		expiredAt := now.Add(-1 * time.Hour)
		key := &mockAccessKey{
			userID:    "user-123",
			enabled:   true,
			secret:    "test-secret",
			expiredAt: &expiredAt,
		}
		pool := &mockAccessKeyPool{key: key}
		authenticator := NewAccessKeyAuthenticator(pool, "")
		method := "/test.Service/Method"

		Convey("当密钥已过期（过期时间在请求时间戳之前）时，应该返回ErrAccessKeyExpired", func() {
			token := buildToken("ak-001", "test-secret", method, now.UnixMilli(), "nonce")
			_, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.PermissionDenied)
		})

		Convey("当密钥过期时间在请求时间戳之后时，应该认证成功", func() {
			futureExpiredAt := now.Add(1 * time.Hour)
			keyNotExpired := &mockAccessKey{
				userID:    "user-123",
				enabled:   true,
				secret:    "test-secret",
				expiredAt: &futureExpiredAt,
			}
			poolNotExpired := &mockAccessKeyPool{key: keyNotExpired}
			authNotExpired := NewAccessKeyAuthenticator(poolNotExpired, "")
			token := buildToken("ak-001", "test-secret", method, now.UnixMilli(), "nonce")
			principal, err := authNotExpired.Handle(context.Background(), method, token)
			So(err, ShouldBeNil)
			So(principal.UserID, ShouldEqual, "user-123")
		})
	})
}

// TestAccessKeyAuthenticator_Handle_InvalidSignature 验证签名错误或遭篡改时返回未认证错误。
func TestAccessKeyAuthenticator_Handle_InvalidSignature(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_InvalidSignature", t, func() {
		key := &mockAccessKey{
			userID:  "user-123",
			enabled: true,
			secret:  "test-secret",
		}
		pool := &mockAccessKeyPool{key: key}
		authenticator := NewAccessKeyAuthenticator(pool, "")
		method := "/test.Service/Method"
		now := time.Now().UTC()

		Convey("当使用错误的密钥生成签名时，应该返回ErrInvalidToken", func() {
			token := buildToken("ak-001", "wrong-secret", method, now.UnixMilli(), "nonce")
			_, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})

		Convey("当签名被篡改时，应该返回ErrInvalidToken", func() {
			token := buildToken("ak-001", "test-secret", method, now.UnixMilli(), "nonce")
			parts := splitToken(token)
			parts[4] = "hmac-sha256:invalidsignature=="
			tamperedToken := joinToken(parts)
			_, err := authenticator.Handle(context.Background(), method, tamperedToken)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_UpdateLastAccessError 验证更新最后访问时间失败时返回内部错误。
func TestAccessKeyAuthenticator_Handle_UpdateLastAccessError(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_UpdateLastAccessError", t, func() {
		now := time.Now().UTC()
		key := &mockAccessKey{
			userID:  "user-123",
			enabled: true,
			secret:  "test-secret",
		}
		pool := &mockAccessKeyPool{
			key:           key,
			updateLastErr: fmt.Errorf("database error"),
		}
		authenticator := NewAccessKeyAuthenticator(pool, "")
		method := "/test.Service/Method"

		Convey("当更新最后访问时间发生内部错误时，应该返回ErrInternal", func() {
			token := buildToken("ak-001", "test-secret", method, now.UnixMilli(), "nonce")
			_, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Internal)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_EdgeCases 验证特殊方法名、零时间戳、空随机串与空密钥 ID 等边界场景。
func TestAccessKeyAuthenticator_Handle_EdgeCases(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_EdgeCases", t, func() {
		key := &mockAccessKey{
			userID:  "user-123",
			enabled: true,
			secret:  "test-secret",
		}
		pool := &mockAccessKeyPool{key: key}
		authenticator := NewAccessKeyAuthenticator(pool, "")

		Convey("当gRPC方法名包含特殊字符时，应该能正确认证", func() {
			method := "/test.Service/Special-Method_v2"
			token := buildToken("ak-001", "test-secret", method, time.Now().UTC().UnixMilli(), "nonce")
			principal, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldBeNil)
			So(principal.UserID, ShouldEqual, "user-123")
		})

		Convey("当时间戳为零时，应该能正常处理", func() {
			method := "/test.Service/Method"
			expiredAt := time.UnixMilli(86400000)
			keyWithExpiry := &mockAccessKey{
				userID:    "user-123",
				enabled:   true,
				secret:    "test-secret",
				expiredAt: &expiredAt,
			}
			poolZero := &mockAccessKeyPool{key: keyWithExpiry}
			authZero := NewAccessKeyAuthenticator(poolZero, "")
			token := buildToken("ak-001", "test-secret", method, 0, "nonce-zero")
			principal, err := authZero.Handle(context.Background(), method, token)
			So(err, ShouldBeNil)
			So(principal.UserID, ShouldEqual, "user-123")
		})

		Convey("当nonce为空字符串时，仍应正常处理", func() {
			method := "/test.Service/Method"
			token := buildToken("ak-001", "test-secret", method, time.Now().UTC().UnixMilli(), "")
			principal, err := authenticator.Handle(context.Background(), method, token)
			So(err, ShouldBeNil)
			So(principal.UserID, ShouldEqual, "user-123")
		})

		Convey("当accessKeyID为空字符串时，密钥不存在应返回ErrInvalidToken", func() {
			emptyPool := &mockAccessKeyPool{key: nil}
			emptyAuth := NewAccessKeyAuthenticator(emptyPool, "")
			method := "/test.Service/Method"
			token := buildToken("", "test-secret", method, time.Now().UTC().UnixMilli(), "nonce")
			_, err := emptyAuth.Handle(context.Background(), method, token)
			So(err, ShouldNotBeNil)
			So(status.Code(err), ShouldEqual, codes.Unauthenticated)
		})
	})
}

// TestAccessKeyAuthenticator_Handle_DomainForbidden 验证密钥领域不覆盖服务必需领域时返回权限不足。
func TestAccessKeyAuthenticator_Handle_DomainForbidden(t *testing.T) {
	Convey("TestAccessKeyAuthenticator_Handle_DomainForbidden", t, func() {
		method := "/test.Service/Method"

		Convey("当密钥只有 web 领域而服务要求 reporter 时，应该返回ErrAccessKeyDomainForbidden", func() {
			key := &mockAccessKey{
				userID:  "user-123",
				enabled: true,
				secret:  "test-secret",
				domains: []auth.Domain{auth.DomainWeb},
			}
			pool := &mockAccessKeyPool{key: key}
			authenticator := NewAccessKeyAuthenticator(pool, auth.DomainReporter)
			token := buildToken("ak-001", "test-secret", method, time.Now().UTC().UnixMilli(), "nonce")

			principal, err := authenticator.Handle(context.Background(), method, token)

			So(principal, ShouldBeNil)
			So(err, ShouldNotBeNil)
			So(err, ShouldEqual, ErrAccessKeyDomainForbidden)
			So(status.Code(err), ShouldEqual, codes.PermissionDenied)
		})

		Convey("当密钥领域包含服务要求领域时，应该认证成功并返回领域", func() {
			key := &mockAccessKey{
				userID:  "user-123",
				enabled: true,
				secret:  "test-secret",
				domains: []auth.Domain{auth.DomainReporter},
			}
			pool := &mockAccessKeyPool{key: key}
			authenticator := NewAccessKeyAuthenticator(pool, auth.DomainReporter)
			token := buildToken("ak-001", "test-secret", method, time.Now().UTC().UnixMilli(), "nonce")

			principal, err := authenticator.Handle(context.Background(), method, token)

			So(err, ShouldBeNil)
			So(principal.HasDomain(auth.DomainReporter), ShouldBeTrue)
		})
	})
}

func splitToken(token string) []string {
	result := make([]string, 0, 5)
	start := 0
	for i, c := range token {
		if c == ':' {
			result = append(result, token[start:i])
			start = i + 1
			if len(result) == 4 {
				break
			}
		}
	}
	result = append(result, token[start:])
	return result
}

func joinToken(parts []string) string {
	result := ""
	for i, p := range parts {
		if i > 0 {
			result += ":"
		}
		result += p
	}
	return result
}
