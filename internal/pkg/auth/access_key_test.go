package auth

import (
	"context"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
)

// fakeAccessKey 是 AccessKey 接口的测试实现。
type fakeAccessKey struct {
	userID     string
	enabled    bool
	secret     string
	expiredAt  *time.Time
	domains    []string
	namespaces []string
}

// UserID 返回密钥所属用户标识。
func (f *fakeAccessKey) UserID() string { return f.userID }

// IsEnabled 返回密钥是否启用。
func (f *fakeAccessKey) IsEnabled() bool { return f.enabled }

// Secret 返回签名密钥。
func (f *fakeAccessKey) Secret() string { return f.secret }

// ExpiredAt 返回密钥过期时间。
func (f *fakeAccessKey) ExpiredAt() *time.Time { return f.expiredAt }

// Domains 返回密钥可用领域。
func (f *fakeAccessKey) Domains() []string { return f.domains }

// Namespaces 返回密钥生效的命名空间。
func (f *fakeAccessKey) Namespaces() []string { return f.namespaces }

// fakeAccessKeyPool 是 AccessKeyPool 接口的测试实现，记录最后访问时间的更新次数。
type fakeAccessKeyPool struct {
	key          *fakeAccessKey
	duplicated   bool
	updatedTimes int
}

// GetKey 返回预设的访问密钥。
func (p *fakeAccessKeyPool) GetKey(_ context.Context, _ string) (AccessKey, error) {
	if p.key == nil {
		return nil, nil
	}
	return p.key, nil
}

// IsDuplicated 返回预设的重放判定结果。
func (p *fakeAccessKeyPool) IsDuplicated(_ context.Context, _ string, _ time.Time, _ string) (bool, error) {
	return p.duplicated, nil
}

// UpdateLastAccess 记录更新次数。
func (p *fakeAccessKeyPool) UpdateLastAccess(_ context.Context, _ string) error {
	p.updatedTimes++
	return nil
}

// TestAllDomains 验证合法领域清单包含 Web 与 Reporter。
func TestAllDomains(t *testing.T) {
	Convey("AllDomains 返回全部合法领域", t, func() {
		So(AllDomains(), ShouldResemble, []string{DomainWeb, DomainReporter})
	})
}

// TestValidateDomains 验证领域取值校验：空、合法与未知领域。
func TestValidateDomains(t *testing.T) {
	Convey("ValidateDomains 领域取值校验", t, func() {
		Convey("空领域视为合法", func() {
			So(ValidateDomains(nil), ShouldBeNil)
			So(ValidateDomains([]string{}), ShouldBeNil)
		})

		Convey("已知领域合法", func() {
			So(ValidateDomains([]string{DomainWeb}), ShouldBeNil)
			So(ValidateDomains([]string{DomainReporter}), ShouldBeNil)
			So(ValidateDomains(AllDomains()), ShouldBeNil)
		})

		Convey("未知领域返回 ErrAccessKeyDomainInvalid", func() {
			So(ValidateDomains([]string{"unknown"}), ShouldEqual, ErrAccessKeyDomainInvalid)
			So(ValidateDomains([]string{DomainWeb, "unknown"}), ShouldEqual, ErrAccessKeyDomainInvalid)
			So(ValidateDomains([]string{""}), ShouldEqual, ErrAccessKeyDomainInvalid)
		})
	})
}

// TestPrincipalHasDomain 验证凭据主体的领域判定，含 nil receiver。
func TestPrincipalHasDomain(t *testing.T) {
	Convey("Principal.HasDomain 领域判定", t, func() {
		principal := &Principal{UserID: "user-1", Domains: []string{DomainWeb}}

		Convey("命中领域时返回 true", func() {
			So(principal.HasDomain(DomainWeb), ShouldBeTrue)
		})

		Convey("未命中领域时返回 false", func() {
			So(principal.HasDomain(DomainReporter), ShouldBeFalse)
			So(principal.HasDomain(""), ShouldBeFalse)
		})

		Convey("领域为空时返回 false", func() {
			So((&Principal{UserID: "user-2"}).HasDomain(DomainWeb), ShouldBeFalse)
		})

		Convey("nil receiver 返回 false", func() {
			var nilPrincipal *Principal
			So(nilPrincipal.HasDomain(DomainWeb), ShouldBeFalse)
		})
	})
}

// TestPrincipalHasNamespace 验证凭据主体的命名空间上限判定（空集失败关闭）。
func TestPrincipalHasNamespace(t *testing.T) {
	Convey("Principal.HasNamespace 命名空间判定", t, func() {
		principal := &Principal{UserID: "user-1", Namespaces: []string{"tenant-a"}}

		Convey("命中命名空间时返回 true", func() {
			So(principal.HasNamespace("tenant-a"), ShouldBeTrue)
		})

		Convey("未命中命名空间时返回 false", func() {
			So(principal.HasNamespace("tenant-b"), ShouldBeFalse)
			So(principal.HasNamespace(""), ShouldBeFalse)
		})

		Convey("命名空间为空集时一律返回 false", func() {
			So((&Principal{UserID: "user-2"}).HasNamespace("tenant-a"), ShouldBeFalse)
		})

		Convey("nil receiver 返回 false", func() {
			var nilPrincipal *Principal
			So(nilPrincipal.HasNamespace("tenant-a"), ShouldBeFalse)
		})
	})
}

// TestAuthenticateAccessKey 验证认证成功后返回的用户标识与可用领域，且签名校验行为不变。
func TestAuthenticateAccessKey(t *testing.T) {
	const method = "/test.Service/Method"
	now := time.Now()

	Convey("AuthenticateAccessKey 返回凭据主体", t, func() {
		key := &fakeAccessKey{
			userID:     "user-1",
			enabled:    true,
			secret:     "test-secret",
			domains:    []string{DomainWeb, DomainReporter},
			namespaces: []string{"tenant-a"},
		}
		pool := &fakeAccessKeyPool{key: key}

		Convey("签名合法时返回用户标识、领域与命名空间", func() {
			token, err := NewAccessKeyToken(key.secret, "ak-1", method, now.UnixMilli())
			So(err, ShouldBeNil)

			principal, err := AuthenticateAccessKey(context.Background(), pool, token.String(), method)
			So(err, ShouldBeNil)
			So(principal, ShouldNotBeNil)
			So(principal.UserID, ShouldEqual, "user-1")
			So(principal.Domains, ShouldResemble, []string{DomainWeb, DomainReporter})
			So(principal.HasDomain(DomainReporter), ShouldBeTrue)
			So(principal.Namespaces, ShouldResemble, []string{"tenant-a"})
			So(principal.HasNamespace("tenant-a"), ShouldBeTrue)
			So(pool.updatedTimes, ShouldEqual, 1)
		})

		Convey("签名不匹配时返回 ErrAccessKeySignatureInvalid 且不返回主体", func() {
			token, err := NewAccessKeyToken("wrong-secret", "ak-1", method, now.UnixMilli())
			So(err, ShouldBeNil)

			principal, err := AuthenticateAccessKey(context.Background(), pool, token.String(), method)
			So(principal, ShouldBeNil)
			So(err, ShouldEqual, ErrAccessKeySignatureInvalid)
		})
	})
}

// TestAuthenticateAccessKeyForDomain 验证领域门禁：匹配通过、不匹配拒绝、空领域不校验。
func TestAuthenticateAccessKeyForDomain(t *testing.T) {
	const method = "/test.Service/Method"
	now := time.Now()

	Convey("AuthenticateAccessKeyForDomain 领域门禁", t, func() {
		webOnlyKey := &fakeAccessKey{
			userID:  "user-1",
			enabled: true,
			secret:  "test-secret",
			domains: []string{DomainWeb},
		}
		pool := &fakeAccessKeyPool{key: webOnlyKey}
		token, err := NewAccessKeyToken(webOnlyKey.secret, "ak-1", method, now.UnixMilli())
		So(err, ShouldBeNil)

		Convey("领域匹配时通过", func() {
			principal, err := AuthenticateAccessKeyForDomain(context.Background(), pool, token.String(), method, DomainWeb)
			So(err, ShouldBeNil)
			So(principal.UserID, ShouldEqual, "user-1")
		})

		Convey("领域不匹配时返回 ErrAccessKeyDomainForbidden", func() {
			principal, err := AuthenticateAccessKeyForDomain(context.Background(), pool, token.String(), method, DomainReporter)
			So(principal, ShouldBeNil)
			So(err, ShouldEqual, ErrAccessKeyDomainForbidden)
		})

		Convey("领域为空时不校验领域", func() {
			principal, err := AuthenticateAccessKeyForDomain(context.Background(), pool, token.String(), method, "")
			So(err, ShouldBeNil)
			So(principal.UserID, ShouldEqual, "user-1")
		})

		Convey("认证失败时优先返回认证错误", func() {
			principal, err := AuthenticateAccessKeyForDomain(context.Background(), pool, "malformed-token", method, DomainWeb)
			So(principal, ShouldBeNil)
			So(err, ShouldEqual, ErrAccessKeyTokenMalformed)
		})
	})
}
