package middlewares

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// newJwtTestAuthenticator 构造与生产同构、使用测试密钥的 JWT 认证器。
func newJwtTestAuthenticator(db *database.DB) *JwtAuthenticator {
	return NewJwtAuthenticator(newAccessKeyTestAuthConfig(), db, newAccessKeyTestKeyDerivation())
}

// newJwtTestContext 构造只注入日志器的 Gin 上下文（认证/刷新失败路径会写 Debug 日志）。
func newJwtTestContext(t *testing.T, header, token string) *gin.Context {
	t.Helper()
	logger, err := logging.NewDebugLogger()
	if err != nil {
		t.Fatalf("new debug logger: %v", err)
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/test", nil)
	if token != "" {
		c.Request.Header.Set(header, token)
	}
	c.Set(LoggerCtxName, &ApiLogger{logger: logger})
	return c
}

// createJwtTestUser 在测试库中创建启用用户并重新读回（读库后才带上密码列密文）。
func createJwtTestUser(t *testing.T, db *database.DB, username string) *core.User {
	t.Helper()
	hashedPassword, err := crypto.HashPassword("Str0ngP@ss")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user := &core.User{
		UnionID:     serializer.NewHexUUIDv4(),
		OwnerTenant: base.DefaultTenant,
		NickleName:  username,
		Username:    username,
		Password:    serializer.NewCrypto(hashedPassword),
		Email:       username + "@example.com",
		Active:      true,
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("create test user: %v", err)
	}
	if err := db.Take(user, "union_id = ?", user.UnionID).Error; err != nil {
		t.Fatalf("reload test user: %v", err)
	}
	return user
}

// signJwtTestToken 直接构造并签发令牌，用于绕开 Sign 施加凭据指纹，覆盖声明校验与旧令牌场景。
func signJwtTestToken(t *testing.T, auth *JwtAuthenticator, mutate func(*UserClaims)) string {
	t.Helper()
	claims := UserClaims{
		RegisteredClaims: auth.cfg.ToJwtRegisterClaims(),
		UnionID:          serializer.NewHexUUIDv4(),
		NickleName:       "claim-user",
		Email:            "claim@example.com",
	}
	if mutate != nil {
		mutate(&claims)
	}
	cryptoKey, err := auth.cfg.ExtractCryptoKey(auth.kd)
	if err != nil {
		t.Fatalf("extract crypto key: %v", err)
	}
	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS512, claims).SignedString(cryptoKey)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return auth.appendPrefix(signed)
}

// TestJwtSignRequiresPasswordCipher 验证 Sign 在密码列密文不可得时 fail-closed 拒绝签发。
func TestJwtSignRequiresPasswordCipher(t *testing.T) {
	Convey("密码列密文不可得时拒绝签发令牌", t, func() {
		auth := newJwtTestAuthenticator(nil)

		Convey("用户为 nil", func() {
			token, codeErr := auth.Sign(nil)
			So(codeErr, ShouldNotBeNil)
			So(token, ShouldBeEmpty)
		})

		Convey("密码字段为 nil", func() {
			token, codeErr := auth.Sign(&core.User{UnionID: serializer.NewHexUUIDv4()})
			So(codeErr, ShouldNotBeNil)
			So(token, ShouldBeEmpty)
		})

		Convey("密码字段只有明文而无密文（写库侧构造、未经读库）", func() {
			token, codeErr := auth.Sign(&core.User{
				UnionID:  serializer.NewHexUUIDv4(),
				Password: serializer.NewCrypto([]byte("hashed")),
			})
			So(codeErr, ShouldNotBeNil)
			So(token, ShouldBeEmpty)
		})
	})
}

// TestJwtParseEnforcesRegisteredClaims 验证 Parse 对 iss / sub / aud 的强校验。
func TestJwtParseEnforcesRegisteredClaims(t *testing.T) {
	Convey("Parse 校验签发者、主题与受众", t, func() {
		auth := newJwtTestAuthenticator(nil)

		Convey("声明与配置一致时通过", func() {
			// Parse 接收的是「去掉前缀的纯净令牌」，与 getPureToken 的行为一致
			_, claims, err := auth.Parse(auth.removePrefix(signJwtTestToken(t, auth, nil)))
			So(err, ShouldBeNil)
			So(claims.Issuer, ShouldEqual, auth.cfg.Issuer)
			So(claims.Subject, ShouldEqual, auth.cfg.Subject)
		})

		Convey("受众不符时被拒绝", func() {
			token := signJwtTestToken(t, auth, func(claims *UserClaims) {
				claims.Audience = jwt.ClaimStrings{"someone-else"}
			})
			_, _, err := auth.Parse(auth.removePrefix(token))
			So(err, ShouldNotBeNil)
		})

		Convey("签发者不符时被拒绝", func() {
			token := signJwtTestToken(t, auth, func(claims *UserClaims) {
				claims.Issuer = "another-service"
			})
			_, _, err := auth.Parse(auth.removePrefix(token))
			So(err, ShouldNotBeNil)
		})

		Convey("主题不符时被拒绝", func() {
			token := signJwtTestToken(t, auth, func(claims *UserClaims) {
				claims.Subject = "another-purpose"
			})
			_, _, err := auth.Parse(auth.removePrefix(token))
			So(err, ShouldNotBeNil)
		})
	})
}

// TestJwtTokenCookieFlags 验证令牌 Cookie 带上 HttpOnly 与 SameSite=Lax，Secure 仍由配置决定。
func TestJwtTokenCookieFlags(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("令牌 Cookie 的安全属性", t, func() {
		auth := newJwtTestAuthenticator(nil)
		router := gin.New()
		router.GET("/cookie", func(c *gin.Context) {
			auth.TokenCookieInject(c, "dummy-token")
			c.Status(http.StatusOK)
		})

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/cookie", nil))

		cookies := w.Result().Cookies()
		So(len(cookies), ShouldEqual, 1)
		So(cookies[0].Name, ShouldEqual, auth.cfg.Cookie.Name)
		So(cookies[0].HttpOnly, ShouldBeTrue)
		So(cookies[0].SameSite, ShouldEqual, http.SameSiteLaxMode)
		// Secure 保持可配置（本机 http 开发默认 false）
		So(cookies[0].Secure, ShouldEqual, auth.cfg.Cookie.Secure)
	})

	Convey("SameSite 可由配置切换为 strict", t, func() {
		auth := newJwtTestAuthenticator(nil)
		auth.cfg.Cookie.SameSite = "strict"
		router := gin.New()
		router.GET("/cookie", func(c *gin.Context) {
			auth.TokenCookieInject(c, "dummy-token")
			c.Status(http.StatusOK)
		})

		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/cookie", nil))

		cookies := w.Result().Cookies()
		So(len(cookies), ShouldEqual, 1)
		So(cookies[0].SameSite, ShouldEqual, http.SameSiteStrictMode)
	})
}

// TestJwtCredentialFingerprint 验证凭据指纹把令牌与签发时的密码绑定：
// 未改密可认证与刷新，改密后旧令牌既不能认证也不能续期，缺失指纹的历史令牌同样被拒。
func TestJwtCredentialFingerprint(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("JWT 凭据指纹绑定", t, func() {
		initAccessKeyTestKeyDerivation()
		db := testdb.Core(t)
		// goconvey 会为每个叶子重放父 Convey 体，未提交事务须及时回滚以免行锁重叠
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		auth := newJwtTestAuthenticator(db)
		user := createJwtTestUser(t, db, "jwt-fingerprint")

		Convey("未改密时令牌可认证且可刷新", func() {
			token, codeErr := auth.Sign(user)
			So(codeErr, ShouldBeNil)
			So(token, ShouldNotBeEmpty)

			So(auth.Authenticate(newJwtTestContext(t, auth.cfg.HeaderName, token)), ShouldNotBeNil)

			newToken, refreshErr := auth.Refresh(newJwtTestContext(t, auth.cfg.HeaderName, token))
			So(refreshErr, ShouldBeNil)
			So(newToken, ShouldNotBeEmpty)
			// 同一秒内重新签发时声明完全相同，令牌文本可能一致，故改以「刷新结果仍可认证」为准
			So(auth.Authenticate(newJwtTestContext(t, auth.cfg.HeaderName, newToken)), ShouldNotBeNil)
		})

		Convey("改密后旧令牌立即失效且无法刷新，新令牌可用", func() {
			token, codeErr := auth.Sign(user)
			So(codeErr, ShouldBeNil)

			So(user.ResetPassword(db, "NewP@ssw0rd"), ShouldBeNil)

			// 旧令牌：认证与刷新都必须失败（否则泄露的令牌可在刷新窗口内无限续期）
			So(auth.Authenticate(newJwtTestContext(t, auth.cfg.HeaderName, token)), ShouldBeNil)
			newToken, refreshErr := auth.Refresh(newJwtTestContext(t, auth.cfg.HeaderName, token))
			So(refreshErr, ShouldEqual, response.ErrJwtBadToken)
			So(newToken, ShouldBeEmpty)

			// 改密后用新密文签发的令牌恢复正常
			var reloaded core.User
			So(db.Take(&reloaded, "union_id = ?", user.UnionID).Error, ShouldBeNil)
			freshToken, codeErr := auth.Sign(&reloaded)
			So(codeErr, ShouldBeNil)
			So(auth.Authenticate(newJwtTestContext(t, auth.cfg.HeaderName, freshToken)), ShouldNotBeNil)
		})

		Convey("不含凭据指纹的历史令牌一律被拒", func() {
			token := signJwtTestToken(t, auth, func(claims *UserClaims) {
				claims.UnionID = user.UnionID
				claims.NickleName = user.NickleName
				claims.Email = user.Email
			})
			So(auth.Authenticate(newJwtTestContext(t, auth.cfg.HeaderName, token)), ShouldBeNil)
		})
	})
}

// TestRefreshSessionHonorsAbsoluteLifetime 验证滑动刷新继承 AuthTime，并受会话绝对有效期约束。
func TestRefreshSessionHonorsAbsoluteLifetime(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("JWT 会话绝对有效期", t, func() {
		initAccessKeyTestKeyDerivation()
		db := testdb.Core(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		auth := newJwtTestAuthenticator(db)
		user := createJwtTestUser(t, db, "jwt-abs-lifetime")

		authTime := time.Now().Add(-2 * time.Hour).Unix()
		token, _, codeErr := auth.SignSessionWithAuthTime(user, authTime)
		So(codeErr, ShouldBeNil)

		Convey("刷新继承 AuthTime", func() {
			auth.cfg.TokenMaxLifetime = 24 * time.Hour
			newToken, _, refreshErr := auth.RefreshSession(newJwtTestContext(t, auth.cfg.HeaderName, token))
			So(refreshErr, ShouldBeNil)
			So(newToken, ShouldNotBeEmpty)

			parsed, claims, err := auth.parseWithoutTimeValidation(auth.removePrefix(newToken))
			So(err, ShouldBeNil)
			So(parsed.Valid, ShouldBeTrue)
			So(claims.AuthTime, ShouldEqual, authTime)
		})

		Convey("超过绝对有效期后拒绝续期", func() {
			auth.cfg.TokenMaxLifetime = time.Hour
			_, _, refreshErr := auth.RefreshSession(newJwtTestContext(t, auth.cfg.HeaderName, token))
			So(refreshErr, ShouldEqual, response.ErrJwtTimeoutToken)
		})
	})
}
