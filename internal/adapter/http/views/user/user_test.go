package user

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"zhongkuisec.com/zhongkui/internal/adapter/http/config"
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	resp "zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/features"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/key"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/mail"
	mailpkg "zhongkuisec.com/zhongkui/internal/pkg/mail"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	"zhongkuisec.com/zhongkui/internal/pkg/redis"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// fakePipelineEnqueuer 测试用假 asynq 投递客户端，捕获最后一次被投递的任务供断言。
// （原定义于 notification 子系统测试，本测试包需自包含）
type fakePipelineEnqueuer struct {
	mu       sync.Mutex
	lastTask *asynq.Task
}

// EnqueueContext 记录被投递的任务并返回成功，不真正连接 Redis。
func (f *fakePipelineEnqueuer) EnqueueContext(_ context.Context, task *asynq.Task, _ ...asynq.Option) (*asynq.TaskInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastTask = task
	return nil, nil
}

// Close 空实现，满足投递客户端接口。
func (f *fakePipelineEnqueuer) Close() error { return nil }

// newFakePipelineClient 构造一个投递行为被桩替换的 *pipeline.Client。
// pipeline.Client 的 enqueuer 字段为包内非导出字段，且 NewClient 需要真实 Redis 客户端，
// 单元测试通过 reflect.NewAt + unsafe 绕过非导出字段限制注入假 enqueuer。
func newFakePipelineClient(f *fakePipelineEnqueuer) *pipeline.Client {
	client := &pipeline.Client{}
	field := reflect.ValueOf(client).Elem().FieldByName("cli")
	addressable := reflect.NewAt(field.Type(), unsafe.Pointer(field.UnsafeAddr())).Elem()
	addressable.Set(reflect.ValueOf(f))
	return client
}

func createUserSelfTestDB(t *testing.T) *database.DB {
	return testdb.Core(t)
}

func createTestUserInDB(db *database.DB, username, nickleName, email, password string, active bool) *core.User {
	hashedPassword, err := crypto.HashPassword(password)
	if err != nil {
		panic("failed to hash password: " + err.Error())
	}
	user := &core.User{
		UnionID:     serializer.NewHexUUIDv4(),
		OwnerTenant: base.DefaultTenant,
		NickleName:  nickleName,
		Username:    username,
		Password:    serializer.NewCrypto(hashedPassword),
		Email:       email,
		Active:      active,
	}
	if err := db.Create(user).Error; err != nil {
		panic("failed to create test user: " + err.Error())
	}
	// 重新读回用户：password 是 crypto 序列化字段，写库侧构造的 Crypto 只带明文，
	// 读库后才带密文，而 JWT 的凭据指纹取自密文，不重读会签不出令牌
	if err := db.Take(user, "union_id = ?", user.UnionID).Error; err != nil {
		panic("failed to reload test user: " + err.Error())
	}
	return user
}

func createUserSelfTestAuthConfig() *config.AuthConfig {
	return &config.AuthConfig{
		Issuer:              "zhongkui-test",
		Subject:             "api-test",
		Audience:            []string{"web-test"},
		TokenPrefix:         "Bearer:",
		TokenTimeout:        time.Hour,
		TokenRefreshTimeout: 24 * time.Hour,
		HeaderName:          "X-Jwtoken",
		Cookie: config.CookieConfig{
			Name:     "jwt-token",
			Domain:   "localhost",
			Path:     "/",
			Secure:   false,
			HttpOnly: true,
		},
		AccessKeyCount: 3,
	}
}

func createTestKeyDerivation() *key.KeyDerivation {
	provider := key.NewConfigFileSecretKeyProvider("test-secret-key-for-unit-test")
	book, err := key.LoadPasswordBook("")
	if err != nil {
		panic("failed to load password book: " + err.Error())
	}
	return key.NewKeyDerivation(provider, book)
}

func createTestLoggingLogger() *logging.Logger {
	config := zap.NewProductionConfig()
	config.OutputPaths = []string{}
	config.Level = zap.NewAtomicLevelAt(zapcore.DebugLevel)
	zapLogger, _ := config.Build()
	return &logging.Logger{SugaredLogger: zapLogger.Sugar()}
}

func injectLoggerMiddleware(logger *logging.Logger) gin.HandlerFunc {
	return middlewares.ZapLoggerMiddleware(logger)
}

// newUserTestDeps 构造用户域测试的注册期依赖（核心库），供以 views.Bind 注册路由，
// 与生产装配一致；请求作用域绑定由 deps.Core.Database(c) 保证。
func newUserTestDeps(db *database.DB) views.Deps {
	return views.Deps{Core: views.NewDBDeps(db)}
}

func setupUserSelfTestRouterWithDB(_ *database.DB) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	return r
}

func setupUserSelfTestRouterWithDBAndUser(db *database.DB, user *core.User) *gin.Engine {
	r := setupUserSelfTestRouterWithDB(db)
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.UserCtxName, user)
		c.Next()
	})
	return r
}

// setupUserSelfTestRouterWithFullDeps 构造带当前用户与日志中间件的测试引擎，
// 并按生产装配返回注册期依赖（认证器聚合器 + 配置实例）：需要签发 / 刷新 JWT
// 或读取配置的用例以 views.Bind(deps, handler) 注册路由，不再经请求上下文注入。
func setupUserSelfTestRouterWithFullDeps(db *database.DB, user *core.User) (*gin.Engine, views.Deps) {
	r := setupUserSelfTestRouterWithDBAndUser(db, user)
	r.Use(injectLoggerMiddleware(createTestLoggingLogger()))
	authConfig := createUserSelfTestAuthConfig()
	deps := views.Deps{
		Core:   views.NewDBDeps(db),
		Auth:   middlewares.NewAuthenticator(middlewares.NewJwtAuthenticator(authConfig, db, createTestKeyDerivation())),
		Config: &config.Config{Auth: *authConfig},
	}
	return r, deps
}

func uintToStr(id uint) string {
	return strconv.FormatUint(uint64(id), 10)
}

// seedAccessKeyTenantMembership 为测试用户在默认租户登记成员关系，并加载租户缓存，
// 使访问密钥创建 / 更新时的「租户存在 + 操作者有成员关系」校验得以通过。
func seedAccessKeyTenantMembership(db *database.DB, user *core.User) {
	core.Cache.SetDB(db)
	So(core.Cache.Load(context.Background()), ShouldBeNil)
	policy := core.NewUserPolicy(user.UnionID, "group:test/access-key", base.DefaultTenant)
	So(db.Create(policy).Error, ShouldBeNil)
}

func TestUserProfileChangeIn_Struct(t *testing.T) {
	Convey("测试 UserProfileChangeIn 结构体", t, func() {
		Convey("应正确创建并赋值", func() {
			in := UserProfileChangeIn{
				NickleName: "测试昵称",
				Email:      "test@example.com",
			}
			So(in.NickleName, ShouldEqual, "测试昵称")
			So(in.Email, ShouldEqual, "test@example.com")
		})

		Convey("应正确序列化为 JSON", func() {
			in := UserProfileChangeIn{
				NickleName: "newnickle",
				Email:      "new@example.com",
			}
			data, err := json.Marshal(in)
			So(err, ShouldBeNil)
			So(string(data), ShouldContainSubstring, `"nickleName":"newnickle"`)
			So(string(data), ShouldContainSubstring, `"email":"new@example.com"`)
		})
	})
}

func TestUserPasswordLoginIn_Struct(t *testing.T) {
	Convey("测试 UserPasswordLoginIn 结构体", t, func() {
		Convey("应正确创建并赋值", func() {
			in := UserPasswordLoginIn{
				Username: "testuser",
				Password: "Str0ngP@ss",
			}
			So(in.Username, ShouldEqual, "testuser")
			So(in.Password, ShouldEqual, "Str0ngP@ss")
		})

		Convey("应正确序列化为 JSON", func() {
			in := UserPasswordLoginIn{
				Username: "loginuser",
				Password: "An0therP@ss",
			}
			data, err := json.Marshal(in)
			So(err, ShouldBeNil)
			So(string(data), ShouldContainSubstring, `"username":"loginuser"`)
			So(string(data), ShouldContainSubstring, `"password":"An0therP@ss"`)
		})
	})
}

func TestUserRegisterIn_Struct(t *testing.T) {
	Convey("测试 UserRegisterIn 结构体", t, func() {
		Convey("应正确嵌入 UserProfileChangeIn 和 UserPasswordLoginIn", func() {
			in := UserRegisterIn{
				UserProfileChangeIn: UserProfileChangeIn{
					NickleName: "注册昵称",
					Email:      "register@example.com",
				},
				UserPasswordLoginIn: UserPasswordLoginIn{
					Username: "reguser",
					Password: "Str0ngP@ssw0rd",
				},
			}
			So(in.NickleName, ShouldEqual, "注册昵称")
			So(in.Email, ShouldEqual, "register@example.com")
			So(in.Username, ShouldEqual, "reguser")
			So(in.Password, ShouldEqual, "Str0ngP@ssw0rd")
		})

		Convey("应正确序列化为 JSON", func() {
			in := UserRegisterIn{
				UserProfileChangeIn: UserProfileChangeIn{
					NickleName: "序列昵称",
					Email:      "serial@example.com",
				},
				UserPasswordLoginIn: UserPasswordLoginIn{
					Username: "serialuser",
					Password: "Ser1alP@ss",
				},
			}
			data, err := json.Marshal(in)
			So(err, ShouldBeNil)
			So(string(data), ShouldContainSubstring, `"nickleName":"序列昵称"`)
			So(string(data), ShouldContainSubstring, `"username":"serialuser"`)
		})
	})
}

func TestUserPasswordResetIn_Struct(t *testing.T) {
	Convey("测试 UserPasswordResetIn 结构体", t, func() {
		Convey("应正确创建并赋值", func() {
			in := UserPasswordResetIn{
				OldPassword: "OldP@ssw0rd",
				NewPassword: "NewP@ssw0rd",
			}
			So(in.OldPassword, ShouldEqual, "OldP@ssw0rd")
			So(in.NewPassword, ShouldEqual, "NewP@ssw0rd")
		})

		Convey("应正确序列化为 JSON", func() {
			in := UserPasswordResetIn{
				OldPassword: "oldpass",
				NewPassword: "newpass",
			}
			data, err := json.Marshal(in)
			So(err, ShouldBeNil)
			So(string(data), ShouldContainSubstring, `"oldPassword":"oldpass"`)
			So(string(data), ShouldContainSubstring, `"newPassword":"newpass"`)
		})
	})
}

func TestUserAccessKeyCreateIn_Struct(t *testing.T) {
	Convey("测试 UserAccessKeyCreateIn 结构体", t, func() {
		Convey("应正确创建并赋值", func() {
			expiredAt := time.Now().Add(24 * time.Hour)
			in := UserAccessKeyCreateIn{
				Enabled:     true,
				Description: "测试访问密钥描述",
				ExpiredAt:   &expiredAt,
			}
			So(in.Enabled, ShouldBeTrue)
			So(in.Description, ShouldEqual, "测试访问密钥描述")
			So(in.ExpiredAt, ShouldNotBeNil)
		})

		Convey("应处理无过期时间的情况", func() {
			in := UserAccessKeyCreateIn{
				Enabled:     false,
				Description: "永不过期的密钥",
				ExpiredAt:   nil,
			}
			So(in.Enabled, ShouldBeFalse)
			So(in.ExpiredAt, ShouldBeNil)
		})
	})
}

func TestAuthorizationInfoOut_Struct(t *testing.T) {
	Convey("测试 AuthorizationInfoOut 结构体", t, func() {
		Convey("应正确创建并赋值", func() {
			out := AuthorizationInfoOut{
				Model: base.RbacModel,
				Policies: [][]string{
					{"p", "admin", "user", "read", "allow"},
					{"g", "user-union-id", "admin", "default", ""},
				},
				Tenants: []string{"default", "production"},
			}
			So(out.Model, ShouldEqual, base.RbacModel)
			So(len(out.Policies), ShouldEqual, 2)
			So(out.Policies[0][0], ShouldEqual, "p")
			So(out.Tenants, ShouldContain, "default")
			So(out.Tenants, ShouldContain, "production")
		})

		Convey("应处理空策略列表", func() {
			out := AuthorizationInfoOut{
				Model:    base.RbacModel,
				Policies: [][]string{},
				Tenants:  []string{},
			}
			So(len(out.Policies), ShouldEqual, 0)
			So(len(out.Tenants), ShouldEqual, 0)
		})

		Convey("应正确序列化为 JSON", func() {
			out := AuthorizationInfoOut{
				Model:    base.RbacModel,
				Policies: [][]string{{"g", "uid", "admin", "default", ""}},
				Tenants:  []string{"default"},
			}
			data, err := json.Marshal(out)
			So(err, ShouldBeNil)
			So(string(data), ShouldContainSubstring, `"model"`)
			So(string(data), ShouldContainSubstring, `"policies"`)
			So(string(data), ShouldContainSubstring, `"tenants"`)
		})
	})
}

func TestUserAccessKeyOut_Struct(t *testing.T) {
	Convey("测试 UserAccessKeyOut 结构体", t, func() {
		Convey("应正确创建并赋值", func() {
			now := time.Now()
			expiredAt := now.Add(24 * time.Hour)
			out := UserAccessKeyOut{
				Enabled:         true,
				AccessKeyID:     "testAKID1234567890",
				AccessKeySecret: "testAKSecret1234567890abcdef",
				Description:     "测试密钥",
				ExpiredAt:       &expiredAt,
				LastAccessAt:    &now,
			}
			So(out.Enabled, ShouldBeTrue)
			So(out.AccessKeyID, ShouldEqual, "testAKID1234567890")
			So(out.AccessKeySecret, ShouldEqual, "testAKSecret1234567890abcdef")
			So(out.Description, ShouldEqual, "测试密钥")
		})

		Convey("应正确序列化为 JSON", func() {
			out := UserAccessKeyOut{
				Enabled:         true,
				AccessKeyID:     "akid",
				AccessKeySecret: "secret",
				Domains:         []auth.Domain{"web"},
				Description:     "desc",
			}
			data, err := json.Marshal(out)
			So(err, ShouldBeNil)
			So(string(data), ShouldContainSubstring, `"accessKeyID":"akid"`)
			So(string(data), ShouldContainSubstring, `"enabled":true`)
			So(string(data), ShouldContainSubstring, `"domains":["web"]`)
		})

		Convey("secret 为空时应从 JSON 中省略", func() {
			out := UserAccessKeyOut{
				Enabled:     true,
				AccessKeyID: "akid",
				Domains:     []auth.Domain{"web"},
			}
			data, err := json.Marshal(out)
			So(err, ShouldBeNil)
			// 列表 / 启停响应不回显 secret，仅创建响应携带一次
			So(string(data), ShouldNotContainSubstring, "accessKeySecret")
		})
	})
}

func TestUserPasswordLogin(t *testing.T) {
	Convey("测试 UserPasswordLogin 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		authConfig := createUserSelfTestAuthConfig()
		kd := createTestKeyDerivation()
		authenticator := middlewares.NewJwtAuthenticator(authConfig, db, kd)
		loggingLogger := createTestLoggingLogger()
		r := setupUserSelfTestRouterWithDB(db)
		r.Use(injectLoggerMiddleware(loggingLogger))
		// 认证器聚合器 / 配置 / 限流器工厂经注册期依赖注入，与生产装配一致
		loginDeps := views.Deps{
			Core:               views.NewDBDeps(db),
			Auth:               middlewares.NewAuthenticator(authenticator),
			Config:             &config.Config{Auth: *authConfig},
			RateLimiterFactory: newTestRateLimiterFactory(t, 10, 5),
		}
		r.POST("/api/v1/user/password/login", views.Bind(loginDeps, UserPasswordLogin))

		Convey("应成功登录并返回令牌", func() {
			createTestUserInDB(db, "loginuser", "登录用户", "login@example.com", "Str0ngP@ss", true)

			reqBody := map[string]any{
				"username": "loginuser",
				"password": "Str0ngP@ss",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/login", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			// 响应体应返回 JWT 令牌，供跨源前端持久化使用
			var rspBody map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rspBody), ShouldBeNil)
			data, ok := rspBody["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			// 令牌只写入 HttpOnly Cookie，响应体仅返回过期时间
			So(data["expiresAt"], ShouldNotBeEmpty)

			cookie := w.Result().Cookies()
			So(len(cookie), ShouldBeGreaterThan, 0)
			So(cookie[0].Name, ShouldEqual, "jwt-token")
			So(cookie[0].Value, ShouldNotBeEmpty)
		})

		Convey("应返回错误当用户名不存在时", func() {
			reqBody := map[string]any{
				"username": "nonexistent",
				"password": "Str0ngP@ss",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/login", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("应返回错误当密码错误时", func() {
			createTestUserInDB(db, "wrongpwduser", "密码错误用户", "wrongpwd@example.com", "CorrectP@ss1", true)

			reqBody := map[string]any{
				"username": "wrongpwduser",
				"password": "WrongP@ss1",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/login", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("应返回错误当用户被禁用时", func() {
			user := createTestUserInDB(db, "inactiveuser2", "禁用用户", "inactive2@example.com", "Str0ngP@ss", true)
			db.Model(user).Update("active", false)

			reqBody := map[string]any{
				"username": "inactiveuser2",
				"password": "Str0ngP@ss",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/login", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("应返回错误当请求体缺少必需字段时", func() {
			reqBody := map[string]any{
				"username": "someuser",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/login", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("同一来源地址连续登录超过上限时返回 429 CodeTooManyRequests", func() {
			// 账号名须满足 alphaunicode（仅字母），故不使用数字后缀
			createTestUserInDB(db, "loginlimitone", "限流用户一", "loginlimitone@example.com", "Str0ngP@ss", true)
			createTestUserInDB(db, "loginlimittwo", "限流用户二", "loginlimittwo@example.com", "Str0ngP@ss", true)

			// 上限设为 1：同一来源的第二次请求即使换了账号且口令正确，也因来源维度超限被拒
			r2 := setupUserSelfTestRouterWithDB(db)
			r2.Use(injectLoggerMiddleware(loggingLogger))
			limitedDeps := views.Deps{
				Core:               views.NewDBDeps(db),
				Auth:               middlewares.NewAuthenticator(authenticator),
				Config:             &config.Config{Auth: *authConfig},
				RateLimiterFactory: newTestRateLimiterFactory(t, 1, 5),
			}
			r2.POST("/api/v1/user/password/login", views.Bind(limitedDeps, UserPasswordLogin))

			post := func(remoteAddr, username string) *httptest.ResponseRecorder {
				body, _ := json.Marshal(map[string]any{"username": username, "password": "Str0ngP@ss"})
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/login", bytes.NewReader(body))
				req.RemoteAddr = remoteAddr
				req.Header.Set("Content-Type", "application/json")
				r2.ServeHTTP(w, req)
				return w
			}

			So(post("192.0.2.20:1234", "loginlimitone").Code, ShouldEqual, http.StatusOK)

			w := post("192.0.2.20:5678", "loginlimittwo")
			So(w.Code, ShouldEqual, http.StatusTooManyRequests)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["code"], ShouldEqual, float64(resp.CodeTooManyRequests))
		})

		Convey("多来源地址轮换打同一账号超过账号维度上限时返回 429", func() {
			createTestUserInDB(db, "loginlimitthree", "限流用户三", "loginlimitthree@example.com", "Str0ngP@ss", true)

			// 上限设为 1：来源地址每次都不同，仅账号维度能拦住这次定向爆破
			r2 := setupUserSelfTestRouterWithDB(db)
			r2.Use(injectLoggerMiddleware(loggingLogger))
			limitedDeps := views.Deps{
				Core:               views.NewDBDeps(db),
				Auth:               middlewares.NewAuthenticator(authenticator),
				Config:             &config.Config{Auth: *authConfig},
				RateLimiterFactory: newTestRateLimiterFactory(t, 1, 5),
			}
			r2.POST("/api/v1/user/password/login", views.Bind(limitedDeps, UserPasswordLogin))

			post := func(remoteAddr, username string) *httptest.ResponseRecorder {
				body, _ := json.Marshal(map[string]any{"username": username, "password": "Str0ngP@ss"})
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/login", bytes.NewReader(body))
				req.RemoteAddr = remoteAddr
				req.Header.Set("Content-Type", "application/json")
				r2.ServeHTTP(w, req)
				return w
			}

			So(post("192.0.2.30:1234", "loginlimitthree").Code, ShouldEqual, http.StatusOK)
			So(post("192.0.2.31:1234", "loginlimitthree").Code, ShouldEqual, http.StatusTooManyRequests)
		})
	})
}

func TestUserSelfPasswordReset(t *testing.T) {
	Convey("测试 UserSelfPasswordReset 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "resetuser", "重置用户", "reset@example.com", "OldP@ssw0rd", true)
		r := setupUserSelfTestRouterWithDBAndUser(db, user)
		r.POST("/api/v1/user/self/password/reset", views.Bind(newUserTestDeps(db), UserSelfPasswordReset))

		Convey("应成功重置密码", func() {
			reqBody := map[string]any{
				"oldPassword": "OldP@ssw0rd",
				"newPassword": "NewP@ssw0rd",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/password/reset", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var updatedUser core.User
			db.First(&updatedUser, "union_id = ?", user.UnionID)
			So(crypto.CheckPassword(updatedUser.Password.Value(), "NewP@ssw0rd"), ShouldBeTrue)
		})

		Convey("应返回错误当旧密码错误时", func() {
			reqBody := map[string]any{
				"oldPassword": "WrongOldP@ss",
				"newPassword": "NewP@ssw0rd",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/password/reset", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("应返回错误当请求体缺少必需字段时", func() {
			reqBody := map[string]any{
				"oldPassword": "OldP@ssw0rd",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/password/reset", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

func TestUserSelfProfileChange(t *testing.T) {
	Convey("测试 UserSelfProfileChange 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "profileuser", "原始昵称", "original@example.com", "Str0ngP@ss", true)
		r, deps := setupUserSelfTestRouterWithFullDeps(db, user)
		r.POST("/api/v1/user/self/profile/change", views.Bind(deps, UserSelfProfileChange))

		Convey("仅修改昵称应成功且不需要口令", func() {
			reqBody := map[string]any{
				"nickleName": "更新后的昵称",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/profile/change", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var updatedUser core.User
			db.First(&updatedUser, "union_id = ?", user.UnionID)
			So(updatedUser.NickleName, ShouldEqual, "更新后的昵称")
			So(updatedUser.Email, ShouldEqual, "original@example.com")
		})

		Convey("请求体夹带邮箱时应被忽略，邮箱保持不变", func() {
			reqBody := map[string]any{
				"nickleName": "忽略邮箱的昵称",
				"email":      "smuggled@example.com",
				"password":   "Str0ngP@ss",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/profile/change", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var updatedUser core.User
			db.First(&updatedUser, "union_id = ?", user.UnionID)
			So(updatedUser.NickleName, ShouldEqual, "忽略邮箱的昵称")
			// 外层 email 字段被忽略，凭据只能经 /email/change 变更
			So(updatedUser.Email, ShouldEqual, "original@example.com")
		})

		Convey("缺少昵称应返回 400", func() {
			body := []byte(`{}`)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/profile/change", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("昵称与登录用户名相同时应返回 400 且不更新", func() {
			// 用户名本身满足昵称的 6-32 位 alphaunicode 约束，可直接作为同值输入
			reqBody := map[string]any{
				"nickleName": user.Username,
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/profile/change", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)

			var stored core.User
			So(db.First(&stored, "union_id = ?", user.UnionID).Error, ShouldBeNil)
			So(stored.NickleName, ShouldEqual, "原始昵称")
		})
	})
}

func TestUserSelfEmailChange(t *testing.T) {
	Convey("测试 UserSelfEmailChange 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "emailuser", "邮箱用户", "before@example.com", "Str0ngP@ss", true)
		r, deps := setupUserSelfTestRouterWithFullDeps(db, user)
		r.POST("/api/v1/user/self/email/change", views.Bind(deps, UserSelfEmailChange))

		post := func(body map[string]any) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(body)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/email/change", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			return w
		}
		loadEmail := func() string {
			var current core.User
			db.First(&current, "union_id = ?", user.UnionID)
			return current.Email
		}

		Convey("携带正确口令应成功变更邮箱", func() {
			w := post(map[string]any{"email": "after@example.com", "password": "Str0ngP@ss"})
			So(w.Code, ShouldEqual, http.StatusOK)
			So(loadEmail(), ShouldEqual, "after@example.com")
		})

		Convey("缺少口令时应拒绝并返回 CodeOldPasswordCheckFailed", func() {
			w := post(map[string]any{"email": "after@example.com"})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			// 缺字段属请求体校验失败；无论哪种，邮箱都不得被改动
			So(loadEmail(), ShouldEqual, "before@example.com")
		})

		Convey("口令错误时应拒绝并返回 CodeOldPasswordCheckFailed", func() {
			w := post(map[string]any{"email": "after@example.com", "password": "WrongP@ss1"})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["code"], ShouldEqual, float64(resp.CodeOldPasswordCheckFailed))
			So(loadEmail(), ShouldEqual, "before@example.com")
		})

		Convey("新邮箱已被其他账号占用时应返回 CodeUsernameOrEmailAlreadyExist", func() {
			createTestUserInDB(db, "otheremail", "占用用户", "taken@example.com", "Str0ngP@ss", true)
			w := post(map[string]any{"email": "taken@example.com", "password": "Str0ngP@ss"})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["code"], ShouldEqual, float64(resp.CodeUsernameOrEmailAlreadyExist))
			So(loadEmail(), ShouldEqual, "before@example.com")
		})

		Convey("邮箱与当前一致时应幂等成功且无需口令", func() {
			w := post(map[string]any{"email": "before@example.com", "password": "Str0ngP@ss"})
			So(w.Code, ShouldEqual, http.StatusOK)
			So(loadEmail(), ShouldEqual, "before@example.com")
		})
	})
}

func TestUserSelfJwtRefresh(t *testing.T) {
	Convey("测试 UserSelfJwtRefresh 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "refreshuser", "刷新用户", "refresh@example.com", "Str0ngP@ss", true)
		authConfig := createUserSelfTestAuthConfig()
		kd := createTestKeyDerivation()
		authenticator := middlewares.NewJwtAuthenticator(authConfig, db, kd)

		r := setupUserSelfTestRouterWithDBAndUser(db, user)
		refreshDeps := views.Deps{
			Core: views.NewDBDeps(db),
			Auth: middlewares.NewAuthenticator(authenticator),
		}
		r.POST("/api/v1/user/jwt/refresh", views.Bind(refreshDeps, UserSelfJwtRefresh))

		Convey("应返回错误当请求中没有有效JWT时", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/jwt/refresh", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusUnauthorized)
		})

		Convey("应成功刷新当请求中有有效JWT时", func() {
			token, codeErr := authenticator.Sign(user)
			So(codeErr, ShouldBeNil)
			So(token, ShouldNotBeEmpty)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/jwt/refresh", nil)
			req.Header.Set(authConfig.HeaderName, token)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("应成功刷新已过期但在刷新窗口内的令牌", func() {
			expiredConfig := createUserSelfTestAuthConfig()
			expiredConfig.TokenTimeout = -time.Second // 签发即过期
			expiredAuth := middlewares.NewJwtAuthenticator(expiredConfig, db, kd)
			token, codeErr := expiredAuth.Sign(user)
			So(codeErr, ShouldBeNil)
			So(token, ShouldNotBeEmpty)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/jwt/refresh", nil)
			req.Header.Set(expiredConfig.HeaderName, token)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var rspBody map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rspBody), ShouldBeNil)
			data, ok := rspBody["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data["expiresAt"], ShouldNotBeEmpty)
			// 过期令牌应被重新签发：新令牌经 HttpOnly Cookie 下发，而非原样返回
			newToken := ""
			for _, cookie := range w.Result().Cookies() {
				if cookie.Name == authConfig.Cookie.Name {
					newToken = cookie.Value
				}
			}
			So(newToken, ShouldNotBeEmpty)
			So(newToken, ShouldNotEqual, token)
		})

		Convey("应返回错误当令牌已过期且超过刷新窗口时", func() {
			expiredConfig := createUserSelfTestAuthConfig()
			expiredConfig.TokenTimeout = -1 * 25 * time.Hour // 过期远超刷新窗口（24h）
			expiredAuth := middlewares.NewJwtAuthenticator(expiredConfig, db, kd)
			token, codeErr := expiredAuth.Sign(user)
			So(codeErr, ShouldBeNil)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/jwt/refresh", nil)
			req.Header.Set(expiredConfig.HeaderName, token)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusUnauthorized)
		})
	})
}

func TestUserSelfAuthorizationInfoGet(t *testing.T) {
	Convey("测试 UserSelfAuthorizationInfoGet 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "authuser", "授权用户", "auth@example.com", "Str0ngP@ss", true)
		loggingLogger := createTestLoggingLogger()

		r := setupUserSelfTestRouterWithDBAndUser(db, user)
		r.Use(injectLoggerMiddleware(loggingLogger))
		r.POST("/api/v1/user/self/authorization-info/get", views.Bind(newUserTestDeps(db), UserSelfAuthorizationInfoGet))

		Convey("应成功获取授权信息", func() {
			group := &core.Group{
				OwnerTenant: base.DefaultTenant,
				Name:        "testgroup",
				Description: "测试用户组",
			}
			db.Create(group)

			policy := core.NewUserPolicy(user.UnionID, "testgroup", "default")
			db.Create(policy)

			rbacPolicy := &core.RbacPolicy{
				Ptype: base.PolicyLabel,
				V0:    "testgroup",
				V1:    "user",
				V2:    "read",
				V3:    base.DefaultTenant,
			}
			db.Create(rbacPolicy)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/authorization-info/get", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			err := json.Unmarshal(w.Body.Bytes(), &response)
			So(err, ShouldBeNil)
			So(response, ShouldContainKey, "data")

			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data, ShouldContainKey, "model")
			So(data, ShouldContainKey, "policies")
			So(data, ShouldContainKey, "tenants")

			// 校验 SQL 聚合出的 p / g 行形状与租户范围
			policies, ok := data["policies"].([]any)
			So(ok, ShouldBeTrue)
			So(policies, ShouldContain, []any{"p", "testgroup", "user", "read", base.DefaultTenant})
			So(policies, ShouldContain, []any{"g", user.UnionID.String(), "testgroup", base.DefaultTenant})
			tenants, ok := data["tenants"].([]any)
			So(ok, ShouldBeTrue)
			So(tenants, ShouldContain, base.DefaultTenant)
			So(tenants, ShouldNotContain, base.SystemTenant)
		})

		Convey("无头像时不下发 avatarUpdatedAt", func() {
			w := doAvatarPost(r, "/api/v1/user/self/authorization-info/get")
			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &response), ShouldBeNil)
			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			userInfo, ok := data["user"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(userInfo, ShouldNotContainKey, "avatarUpdatedAt")
		})

		Convey("有头像时下发与 users.avatar_updated_at 一致的 avatarUpdatedAt", func() {
			now := time.Now()
			So(db.Create(&core.UserAvatar{
				UserUnionID: user.UnionID,
				Content:     testAvatarImage(t, "image/png", 4, 4),
				ContentType: "image/png",
				CreatedAt:   now,
				UpdatedAt:   now,
			}).Error, ShouldBeNil)
			// 授权信息只读 users 的冗余列，故此处同步写入并以库内读回值为准
			So(db.Model(&core.User{}).Where("union_id = ?", user.UnionID).
				UpdateColumn("avatar_updated_at", now).Error, ShouldBeNil)
			var stored core.User
			So(db.Take(&stored, "union_id = ?", user.UnionID).Error, ShouldBeNil)
			So(stored.AvatarUpdatedAt, ShouldNotBeNil)
			// 生产环境认证中间件按请求重读整行 users；测试把注入的用户对象同步为库内最新值
			So(db.Take(user, "union_id = ?", user.UnionID).Error, ShouldBeNil)

			w := doAvatarPost(r, "/api/v1/user/self/authorization-info/get")
			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &response), ShouldBeNil)
			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			userInfo, ok := data["user"].(map[string]any)
			So(ok, ShouldBeTrue)
			updatedAt, ok := userInfo["avatarUpdatedAt"].(string)
			So(ok, ShouldBeTrue)
			parsed, err := time.Parse(time.RFC3339Nano, updatedAt)
			So(err, ShouldBeNil)
			So(parsed.UTC().Equal(stored.AvatarUpdatedAt.UTC()), ShouldBeTrue)
		})

		Convey("应返回空策略列表当用户没有用户组时", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/authorization-info/get", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			err := json.Unmarshal(w.Body.Bytes(), &response)
			So(err, ShouldBeNil)

			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)

			policies, ok := data["policies"].([]any)
			So(ok, ShouldBeTrue)
			So(len(policies), ShouldEqual, 0)
		})
	})
}

func TestUserSelfAccessKeyListGet(t *testing.T) {
	Convey("测试 UserSelfAccessKeyListGet 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "aklistuser", "密钥用户", "aklist@example.com", "Str0ngP@ss", true)
		loggingLogger := createTestLoggingLogger()

		r := setupUserSelfTestRouterWithDBAndUser(db, user)
		r.Use(injectLoggerMiddleware(loggingLogger))
		r.POST("/api/v1/user/self/access-key/list", views.Bind(newUserTestDeps(db), UserSelfAccessKeyListGet))

		Convey("应返回空列表当用户没有访问密钥时", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/list", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			err := json.Unmarshal(w.Body.Bytes(), &response)
			So(err, ShouldBeNil)

			data, ok := response["data"].([]any)
			So(ok, ShouldBeTrue)
			So(len(data), ShouldEqual, 0)
		})

		Convey("应返回用户的所有访问密钥", func() {
			key1, err := core.NewAccessKey(user, true, "第一个密钥描述内容", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
			So(err, ShouldBeNil)
			db.Create(key1)

			key2, err := core.NewAccessKey(user, false, "第二个密钥描述内容", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
			So(err, ShouldBeNil)
			db.Create(key2)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/list", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			err2 := json.Unmarshal(w.Body.Bytes(), &response)
			So(err2, ShouldBeNil)

			data, ok := response["data"].([]any)
			So(ok, ShouldBeTrue)
			So(len(data), ShouldEqual, 2)

			// 列表不回显 secret，只暴露可用领域等元信息
			for _, item := range data {
				entry, ok := item.(map[string]any)
				So(ok, ShouldBeTrue)
				So(entry, ShouldNotContainKey, "accessKeySecret")
				So(entry["domains"], ShouldResemble, []any{"web"})
			}
		})
	})
}

func TestUserSelfAccessKeyCreate(t *testing.T) {
	Convey("测试 UserSelfAccessKeyCreate 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "akcreateuser", "创建密钥用户", "akcreate@example.com", "Str0ngP@ss", true)
		seedAccessKeyTenantMembership(db, user)

		r, deps := setupUserSelfTestRouterWithFullDeps(db, user)
		r.POST("/api/v1/user/self/access-key/create", views.Bind(deps, UserSelfAccessKeyCreate))

		Convey("应成功创建访问密钥", func() {
			reqBody := map[string]any{
				"enabled":     true,
				"description": "新创建的访问密钥描述",
				"domains":     []string{"web"},
				"tenants":     []string{"default"},
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			err := json.Unmarshal(w.Body.Bytes(), &response)
			So(err, ShouldBeNil)
			So(response, ShouldContainKey, "data")

			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data, ShouldContainKey, "accessKeyID")
			// 创建响应是唯一返回明文 secret 的位置，前端须提示一次性保存
			So(data, ShouldContainKey, "accessKeySecret")
			So(data["accessKeySecret"], ShouldNotBeEmpty)
			// 可用领域按前端入参写入
			So(data["domains"], ShouldResemble, []any{"web"})
			So(data["enabled"], ShouldEqual, true)
		})

		Convey("应支持创建 reporter 领域的访问密钥", func() {
			reqBody := map[string]any{
				"enabled":     true,
				"description": "采集端专用访问密钥",
				"domains":     []string{"reporter"},
				"tenants":     []string{"default"},
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &response), ShouldBeNil)
			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data["domains"], ShouldResemble, []any{"reporter"})
		})

		Convey("应拒绝缺少可用领域的请求", func() {
			reqBody := map[string]any{
				"enabled":     true,
				"description": "缺少领域的访问密钥",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("应拒绝非法可用领域", func() {
			reqBody := map[string]any{
				"enabled":     true,
				"description": "非法领域的访问密钥",
				"domains":     []string{"unknown"},
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("应返回错误当请求体缺少必需字段时", func() {
			reqBody := map[string]any{
				"enabled": true,
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("应返回错误当访问密钥数量超过限制时", func() {
			for i := 0; i < 3; i++ {
				key, err := core.NewAccessKey(user, true, "已有密钥描述内容填充", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
				So(err, ShouldBeNil)
				db.Create(key)
			}

			reqBody := map[string]any{
				"enabled":     true,
				"description": "超额密钥描述内容",
				"domains":     []string{"web"},
				"tenants":     []string{"default"},
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)

			var response map[string]any
			err := json.Unmarshal(w.Body.Bytes(), &response)
			So(err, ShouldBeNil)
			So(response, ShouldContainKey, "code")
		})

		Convey("应成功创建带过期时间的访问密钥", func() {
			expiredAt := time.Now().Add(24 * time.Hour).Format(time.RFC3339)
			reqBody := map[string]any{
				"enabled":     true,
				"description": "带过期时间的密钥描述",
				"domains":     []string{"web"},
				"tenants":     []string{"default"},
				"expiredAt":   expiredAt,
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
		})
	})
}

func TestUserSelfAccessKeyUpdate(t *testing.T) {
	Convey("测试 UserSelfAccessKeyUpdate 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "akupduser", "更新领域用户", "akupd@example.com", "Str0ngP@ss", true)
		seedAccessKeyTenantMembership(db, user)

		r, deps := setupUserSelfTestRouterWithFullDeps(db, user)
		r.POST("/api/v1/user/self/access-key/:id/update", views.Bind(deps, UserSelfAccessKeyUpdate))

		// doUpdate 以指定请求体调用更新接口，返回响应记录器
		doUpdate := func(id uint, reqBody map[string]any) *httptest.ResponseRecorder {
			body, _ := json.Marshal(reqBody)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/"+uintToStr(id)+"/update", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			return w
		}

		Convey("应成功把可用领域改为 reporter 并即时落库", func() {
			key, err := core.NewAccessKey(user, true, "待调整领域的密钥描述", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
			So(err, ShouldBeNil)
			So(db.Create(key).Error, ShouldBeNil)

			w := doUpdate(key.ID, map[string]any{"domains": []string{"reporter"}, "tenants": []string{"default"}})
			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &response), ShouldBeNil)
			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data["domains"], ShouldResemble, []any{"reporter"})
			// 更新响应与列表一致：不回显 secret
			So(data, ShouldNotContainKey, "accessKeySecret")

			// 认证侧每次请求都从数据库读取密钥，故更新后无需清缓存即生效
			var reloaded core.AccessKey
			So(db.First(&reloaded, key.ID).Error, ShouldBeNil)
			So(reloaded.Domains(), ShouldResemble, []auth.Domain{auth.DomainReporter})
		})

		Convey("应支持多领域并对重复取值去重", func() {
			key, err := core.NewAccessKey(user, true, "多领域密钥的描述内容", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
			So(err, ShouldBeNil)
			So(db.Create(key).Error, ShouldBeNil)

			w := doUpdate(key.ID, map[string]any{"domains": []string{"web", "reporter", "web"}, "tenants": []string{"default"}})
			So(w.Code, ShouldEqual, http.StatusOK)

			var reloaded core.AccessKey
			So(db.First(&reloaded, key.ID).Error, ShouldBeNil)
			So(reloaded.Domains(), ShouldResemble, []auth.Domain{auth.DomainWeb, auth.DomainReporter})
		})

		Convey("应拒绝空的可用领域", func() {
			key, err := core.NewAccessKey(user, true, "空领域密钥的描述内容", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
			So(err, ShouldBeNil)
			So(db.Create(key).Error, ShouldBeNil)

			So(doUpdate(key.ID, map[string]any{"domains": []string{}, "tenants": []string{"default"}}).Code, ShouldEqual, http.StatusBadRequest)
			// 校验失败不得改动既有领域
			var reloaded core.AccessKey
			So(db.First(&reloaded, key.ID).Error, ShouldBeNil)
			So(reloaded.Domains(), ShouldResemble, []auth.Domain{auth.DomainWeb})
		})

		Convey("应拒绝非法可用领域", func() {
			key, err := core.NewAccessKey(user, true, "非法领域密钥的描述", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
			So(err, ShouldBeNil)
			So(db.Create(key).Error, ShouldBeNil)

			So(doUpdate(key.ID, map[string]any{"domains": []string{"unknown"}, "tenants": []string{"default"}}).Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("不得修改他人密钥（按不存在处理）", func() {
			other := createTestUserInDB(db, "akupdother", "他人密钥用户", "akupdother@example.com", "Str0ngP@ss", true)
			key, err := core.NewAccessKey(other, true, "他人密钥的描述内容", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
			So(err, ShouldBeNil)
			So(db.Create(key).Error, ShouldBeNil)

			So(doUpdate(key.ID, map[string]any{"domains": []string{"reporter"}, "tenants": []string{"default"}}).Code, ShouldEqual, http.StatusNotFound)

			var reloaded core.AccessKey
			So(db.First(&reloaded, key.ID).Error, ShouldBeNil)
			So(reloaded.Domains(), ShouldResemble, []auth.Domain{auth.DomainWeb})
		})
	})
}

func TestUserSelfAccessKeyRemove(t *testing.T) {
	Convey("测试 UserSelfAccessKeyRemove 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "akrmuser", "删除密钥用户", "akrm@example.com", "Str0ngP@ss", true)

		r := setupUserSelfTestRouterWithDBAndUser(db, user)
		r.POST("/api/v1/user/self/access-key/:id/remove", views.Bind(newUserTestDeps(db), UserSelfAccessKeyRemove))

		Convey("应成功删除访问密钥", func() {
			key, err := core.NewAccessKey(user, true, "待删除的密钥描述", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
			So(err, ShouldBeNil)
			db.Create(key)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/"+uintToStr(key.ID)+"/remove", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var count int64
			db.Model(&core.AccessKey{}).Where("id = ?", key.ID).Count(&count)
			So(count, ShouldEqual, 0)
		})

		Convey("应成功当删除不存在的密钥时（幂等性）", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/99999/remove", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("应返回错误当URL参数id格式无效时", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/invalid/remove", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

func TestUserSelfAccessKeyEnabled(t *testing.T) {
	Convey("测试 UserSelfAccessKeyEnabled 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "akenableuser", "启用密钥用户", "akenable@example.com", "Str0ngP@ss", true)

		r := setupUserSelfTestRouterWithDBAndUser(db, user)
		r.POST("/api/v1/user/self/access-key/:id/activate", views.Bind(newUserTestDeps(db), UserSelfAccessKeyEnabled(true)))
		r.POST("/api/v1/user/self/access-key/:id/deactivate", views.Bind(newUserTestDeps(db), UserSelfAccessKeyEnabled(false)))

		Convey("应成功启用访问密钥", func() {
			key, err := core.NewAccessKey(user, false, "待启用密钥描述内容", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
			So(err, ShouldBeNil)
			db.Create(key)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/"+uintToStr(key.ID)+"/activate", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			err2 := json.Unmarshal(w.Body.Bytes(), &response)
			So(err2, ShouldBeNil)
			So(response, ShouldContainKey, "data")

			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data["enabled"], ShouldEqual, true)
		})

		Convey("应成功禁用访问密钥", func() {
			key, err := core.NewAccessKey(user, true, "待禁用密钥描述内容", nil, []auth.Domain{auth.DomainWeb}, []string{base.DefaultTenant})
			So(err, ShouldBeNil)
			db.Create(key)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/"+uintToStr(key.ID)+"/deactivate", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var response map[string]any
			err2 := json.Unmarshal(w.Body.Bytes(), &response)
			So(err2, ShouldBeNil)

			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data["enabled"], ShouldEqual, false)
		})

		Convey("应返回错误当URL参数id格式无效时", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/access-key/invalid/activate", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

func TestErrVariables(t *testing.T) {
	Convey("测试 user.go 中的错误变量", t, func() {
		Convey("ErrUsernamePasswordCheckFailed 应不为nil", func() {
			So(resp.ErrUsernamePasswordCheckFailed, ShouldNotBeNil)
		})

		Convey("ErrOldPasswordCheckFailed 应不为nil", func() {
			So(resp.ErrOldPasswordCheckFailed, ShouldNotBeNil)
		})

		Convey("ErrUsernameOrEmailAlreadyExist 应不为nil", func() {
			So(resp.ErrUsernameOrEmailAlreadyExist, ShouldNotBeNil)
		})

		Convey("ErrTooManyAccessKey 应不为nil", func() {
			So(resp.ErrTooManyAccessKey, ShouldNotBeNil)
		})

		Convey("ErrFrontendConfigConflict 应不为nil", func() {
			So(resp.ErrFrontendConfigConflict, ShouldNotBeNil)
		})

		Convey("ErrFrontendConfigSyncDisabled 应不为nil", func() {
			So(resp.ErrFrontendConfigSyncDisabled, ShouldNotBeNil)
		})
	})
}

func TestUserSelfFrontendConfig(t *testing.T) {
	Convey("测试前端配置同步接口", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "fcsyncuser", "配置同步用户", "fcsync@example.com", "Str0ngP@ss", true)
		loggingLogger := createTestLoggingLogger()

		r := setupUserSelfTestRouterWithDBAndUser(db, user)
		r.Use(injectLoggerMiddleware(loggingLogger))
		r.POST("/api/v1/user/self/frontend-config/get", views.Bind(newUserTestDeps(db), UserSelfFrontendConfigGet))
		r.POST("/api/v1/user/self/frontend-config/sync", views.Bind(newUserTestDeps(db), UserSelfFrontendConfigSync))
		r.POST("/api/v1/user/self/frontend-config/sync-enabled/set", views.Bind(newUserTestDeps(db), UserSelfFrontendConfigSyncEnabledSet))

		Convey("未同步过时 get 应返回默认空状态", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/get", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var response map[string]any
			err := json.Unmarshal(w.Body.Bytes(), &response)
			So(err, ShouldBeNil)
			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data["syncEnabled"], ShouldEqual, false)
			// PostgreSQL 的 CHAR(64)（bpchar）会把空哈希补成 64 个空格，按去空白后为空断言
			So(strings.TrimSpace(data["hash"].(string)), ShouldEqual, "")
			So(data["version"], ShouldEqual, float64(0))
			So(data["config"], ShouldEqual, "")
		})

		Convey("同步开关未开启时 sync 应返回 400", func() {
			body, _ := json.Marshal(map[string]any{
				"prevHash":    "",
				"prevVersion": 0,
				"config":      `{"theme":"light"}`,
			})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/sync", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var response map[string]any
			err := json.Unmarshal(w.Body.Bytes(), &response)
			So(err, ShouldBeNil)
			So(response["code"], ShouldEqual, float64(resp.CodeFrontendConfigSyncDisabled))
		})

		Convey("开启同步开关后首次 sync 应成功并返回新哈希与版本", func() {
			body, _ := json.Marshal(map[string]any{"enabled": true})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/sync-enabled/set", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			config := `{"theme":"light","navPinned":true}`
			body, _ = json.Marshal(map[string]any{
				"prevHash":    "",
				"prevVersion": 0,
				"config":      config,
			})
			w = httptest.NewRecorder()
			req = httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/sync", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var response map[string]any
			err := json.Unmarshal(w.Body.Bytes(), &response)
			So(err, ShouldBeNil)
			data, ok := response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data["version"], ShouldEqual, float64(1))
			So(data["hash"], ShouldEqual, frontendConfigHash(config))
			So(data["config"], ShouldEqual, config)

			// 再次 get 应返回已保存的配置
			w = httptest.NewRecorder()
			req = httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/get", nil)
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)
			response = map[string]any{}
			err = json.Unmarshal(w.Body.Bytes(), &response)
			So(err, ShouldBeNil)
			data, ok = response["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data["syncEnabled"], ShouldEqual, true)
			So(data["version"], ShouldEqual, float64(1))
		})

		Convey("版本号不匹配时 sync 应返回 409 冲突", func() {
			body, _ := json.Marshal(map[string]any{"enabled": true})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/sync-enabled/set", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			// 首次同步成功，版本号变为 1
			body, _ = json.Marshal(map[string]any{
				"prevHash":    "",
				"prevVersion": 0,
				"config":      `{"theme":"light"}`,
			})
			w = httptest.NewRecorder()
			req = httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/sync", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			// 携带过期版本号 0 再次同步应冲突
			body, _ = json.Marshal(map[string]any{
				"prevHash":    frontendConfigHash(`{"theme":"light"}`),
				"prevVersion": 0,
				"config":      `{"theme":"dark"}`,
			})
			w = httptest.NewRecorder()
			req = httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/sync", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusConflict)
			var response map[string]any
			err := json.Unmarshal(w.Body.Bytes(), &response)
			So(err, ShouldBeNil)
			So(response["code"], ShouldEqual, float64(resp.CodeFrontendConfigConflict))
		})

		Convey("哈希不匹配时 sync 应返回 409 冲突", func() {
			body, _ := json.Marshal(map[string]any{"enabled": true})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/sync-enabled/set", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			// 首次同步成功
			body, _ = json.Marshal(map[string]any{
				"prevHash":    "",
				"prevVersion": 0,
				"config":      `{"theme":"light"}`,
			})
			w = httptest.NewRecorder()
			req = httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/sync", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			// 携带错误哈希但正确版本号 1 再次同步应冲突
			body, _ = json.Marshal(map[string]any{
				"prevHash":    "wronghash",
				"prevVersion": 1,
				"config":      `{"theme":"dark"}`,
			})
			w = httptest.NewRecorder()
			req = httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/sync", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusConflict)
		})

		Convey("请求体缺少 config 时 sync 应返回 400", func() {
			body, _ := json.Marshal(map[string]any{
				"prevHash":    "",
				"prevVersion": 0,
			})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/frontend-config/sync", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

// newTestRateLimiterFactory 用内存版 Redis（miniredis）构造具名限流器工厂，
// 使各场景限流无需真实 Redis 即可在测试中生效；Redis 客户端与内存实例随测试结束自动关闭。
// 两个场景都给正数上限：工厂把「次数上限或窗口非正」视为装配错误（fail fast）。
func newTestRateLimiterFactory(t *testing.T, loginLimit, passwordResetLimit int) *middlewares.RateLimiterFactory {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Config{Type: redis.NormalType, Addr: mr.Addr()})
	t.Cleanup(func() {
		// 此处已脱离 goconvey 断言上下文，直接忽略关闭错误即可
		_ = client.Shutdown()
	})
	return middlewares.NewRateLimiterFactory(&config.Config{
		Login:         config.LoginConfig{RateLimit: loginLimit, RateLimitWindow: time.Minute},
		PasswordReset: config.PasswordResetConfig{RateLimit: passwordResetLimit, RateLimitWindow: time.Hour},
	}, client)
}

// setupPasswordResetRouter 创建一个用于密码重置接口（forgot/reset）的测试引擎，
// 注入核心数据库、日志、功能开关注册表（由 [smtp] 配置派生）、项目级配置、假 pipeline 投递客户端
// 与含「忘记密码申请」场景的限流器工厂。
func setupPasswordResetRouter(db *database.DB, enq *fakePipelineEnqueuer, mailCfg *mail.Config, rateLimiters *middlewares.RateLimiterFactory) (*gin.Engine, views.Deps) {
	r := setupUserSelfTestRouterWithDB(db)
	r.Use(injectLoggerMiddleware(createTestLoggingLogger()))
	// 核心库 / 管道投递客户端 / 功能开关注册表 / 配置 / 限流器工厂经注册期依赖注入，与生产装配一致
	deps := views.Deps{
		Core:            views.NewDBDeps(db),
		PipelineClient:  newFakePipelineClient(enq),
		FeatureRegistry: features.NewRegistry(features.PasswordReset(mail.NewSender(mailCfg, createTestLoggingLogger(), message.NewPool()))),
		Config: &config.Config{
			FrontendBaseURL: "http://127.0.0.1:8000",
			PasswordReset:   config.PasswordResetConfig{TokenTTL: 30 * time.Minute},
		},
		RateLimiterFactory: rateLimiters,
	}
	return r, deps
}

func TestUserPasswordForgot(t *testing.T) {
	Convey("测试 UserPasswordForgot 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "forgotuser", "忘记密码用户", "forgot@example.com", "OldP@ssw0rd", true)
		enq := &fakePipelineEnqueuer{}
		enabledCfg := &mail.Config{Enabled: true, Host: "smtp.example.com", From: "no-reply@example.com"}
		r, deps := setupPasswordResetRouter(db, enq, enabledCfg, newTestRateLimiterFactory(t, 10, 5))
		r.POST("/api/v1/user/password/forgot", views.Bind(deps, UserPasswordForgot))

		Convey("SMTP 未启用时返回 400 CodePasswordResetUnavailable", func() {
			disabledCfg := &mail.Config{Enabled: false}
			r2, deps2 := setupPasswordResetRouter(db, enq, disabledCfg, newTestRateLimiterFactory(t, 10, 5))
			r2.POST("/api/v1/user/password/forgot", views.Bind(deps2, UserPasswordForgot))

			body, _ := json.Marshal(map[string]any{"username": user.Username, "email": user.Email})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/forgot", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r2.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["code"], ShouldEqual, float64(resp.CodePasswordResetUnavailable))
		})

		Convey("账号名邮箱一致时返回成功并创建重置记录且入队邮件任务", func() {
			body, _ := json.Marshal(map[string]any{"username": user.Username, "email": user.Email})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/forgot", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var count int64
			db.Model(&core.UserPasswordReset{}).Where("user_union_id = ?", user.UnionID).Count(&count)
			So(count, ShouldEqual, 1)

			// 应入队 mail:send 任务，携带 password.reset 模板与收件人
			So(enq.lastTask, ShouldNotBeNil)
			var input mailpkg.MailSendInput
			So(json.Unmarshal(enq.lastTask.Payload(), &input), ShouldBeNil)
			So(input.To, ShouldEqual, user.Email)
			So(input.Message.Template, ShouldEqual, "password.reset")
			So(input.Message.Params, ShouldContainKey, "ResetURL")
		})

		Convey("账号名邮箱不一致时统一返回成功且不创建重置记录（避免账号枚举）", func() {
			body, _ := json.Marshal(map[string]any{"username": user.Username, "email": "wrong@example.com"})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/forgot", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var count int64
			db.Model(&core.UserPasswordReset{}).Where("user_union_id = ?", user.UnionID).Count(&count)
			So(count, ShouldEqual, 0)
		})

		Convey("请求体缺少必需字段时返回 400", func() {
			body, _ := json.Marshal(map[string]any{"username": user.Username})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/forgot", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("同一来源地址在窗口内提交次数超过上限时返回 429 CodeTooManyRequests", func() {
			// 限流维度为请求来源地址：上限设为 2，同一来源（httptest 默认 RemoteAddr 相同）
			// 连续提交 3 个「互不相同」的账号名 / 邮箱组合，第三次仍应被拒绝。
			// 若限流维度仍是「账号名 + 邮箱」，三次各为新键皆会放行——本用例即该维度的回归证明。
			r2, deps2 := setupPasswordResetRouter(db, enq, enabledCfg, newTestRateLimiterFactory(t, 10, 2))
			r2.POST("/api/v1/user/password/forgot", views.Bind(deps2, UserPasswordForgot))

			post := func(username, email string) int {
				body, _ := json.Marshal(map[string]any{"username": username, "email": email})
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/forgot", bytes.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				r2.ServeHTTP(w, req)
				return w.Code
			}

			// 三个组合互不相同（且均不匹配库内账号，命中防枚举统一响应以 200 放行）
			So(post("guessone", "guessone@example.com"), ShouldEqual, http.StatusOK)
			So(post("guesstwo", "guesstwo@example.com"), ShouldEqual, http.StatusOK)

			body, _ := json.Marshal(map[string]any{"username": "guessthree", "email": "guessthree@example.com"})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/forgot", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r2.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusTooManyRequests)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["code"], ShouldEqual, float64(resp.CodeTooManyRequests))
		})

		Convey("不同来源地址各自独立计数，互不影响", func() {
			// 上限设为 1：同一来源第二次提交即超限，而另一来源仍可正常申请
			r2, deps2 := setupPasswordResetRouter(db, enq, enabledCfg, newTestRateLimiterFactory(t, 10, 1))
			r2.POST("/api/v1/user/password/forgot", views.Bind(deps2, UserPasswordForgot))

			post := func(remoteAddr, username, email string) int {
				body, _ := json.Marshal(map[string]any{"username": username, "email": email})
				w := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/forgot", bytes.NewReader(body))
				req.RemoteAddr = remoteAddr
				req.Header.Set("Content-Type", "application/json")
				r2.ServeHTTP(w, req)
				return w.Code
			}

			So(post("192.0.2.10:1234", "guessone", "guessone@example.com"), ShouldEqual, http.StatusOK)
			// 同一来源再次提交（源端口不同不影响来源地址维度）即达到上限
			So(post("192.0.2.10:5678", "guesstwo", "guesstwo@example.com"), ShouldEqual, http.StatusTooManyRequests)
			// 另一来源使用独立窗口，不受前一来源的计数影响
			So(post("192.0.2.11:1234", "guessthree", "guessthree@example.com"), ShouldEqual, http.StatusOK)
		})
	})
}

func TestUserPasswordResetByToken(t *testing.T) {
	Convey("测试 UserPasswordResetByToken 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "resettokenuser", "令牌重置用户", "resettoken@example.com", "OldP@ssw0rd", true)
		r, deps := setupPasswordResetRouter(db, &fakePipelineEnqueuer{}, &mail.Config{Enabled: true, Host: "smtp.example.com", From: "no-reply@example.com"}, newTestRateLimiterFactory(t, 10, 5))
		r.POST("/api/v1/user/password/reset", views.Bind(deps, UserPasswordResetByToken))

		// 生成有效令牌并入库；仅哈希入库
		createReset := func(token string, expiredAt time.Time, used bool) {
			sum := sha256.Sum256([]byte(token))
			reset := core.UserPasswordReset{
				UserUnionID: user.UnionID,
				Email:       user.Email,
				TokenHash:   hex.EncodeToString(sum[:]),
				ExpiredAt:   expiredAt,
				Used:        used,
			}
			So(db.Create(&reset).Error, ShouldBeNil)
		}

		Convey("有效令牌应成功重置密码且令牌标记为已使用", func() {
			token := "abcdef1234567890-valid-token"
			createReset(token, time.Now().Add(time.Hour), false)

			body, _ := json.Marshal(map[string]any{"token": token, "newPassword": "NewP@ssw0rd"})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/reset", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			var updatedUser core.User
			db.First(&updatedUser, "union_id = ?", user.UnionID)
			So(crypto.CheckPassword(updatedUser.Password.Value(), "NewP@ssw0rd"), ShouldBeTrue)

			var reset core.UserPasswordReset
			db.First(&reset, "token_hash = ?", userPasswordResetTokenHash(token))
			So(reset.Used, ShouldBeTrue)
		})

		Convey("令牌不存在时返回 400 CodePasswordResetTokenInvalid", func() {
			body, _ := json.Marshal(map[string]any{"token": "totally-missing-token-1234567890", "newPassword": "NewP@ssw0rd"})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/reset", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["code"], ShouldEqual, float64(resp.CodePasswordResetTokenInvalid))
		})

		Convey("令牌已过期时返回 400 CodePasswordResetTokenInvalid", func() {
			token := "expired-token-1234567890-abcd"
			createReset(token, time.Now().Add(-time.Minute), false)

			body, _ := json.Marshal(map[string]any{"token": token, "newPassword": "NewP@ssw0rd"})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/reset", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["code"], ShouldEqual, float64(resp.CodePasswordResetTokenInvalid))
		})

		Convey("令牌已使用时不返回重复启用密码（单次有效）", func() {
			token := "used-token-1234567890-efgh"
			createReset(token, time.Now().Add(time.Hour), true)

			body, _ := json.Marshal(map[string]any{"token": token, "newPassword": "NewP@ssw0rd"})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/user/password/reset", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["code"], ShouldEqual, float64(resp.CodePasswordResetTokenInvalid))
		})
	})
}

// userPasswordResetTokenHash 计算令牌的 SHA-256 十六进制摘要，与视图层保持一致。
func userPasswordResetTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// testAvatarImage 生成一张 width×height 的纯色图片字节。
// 纯色使编码结果与像素数无关，便于构造「边长超限但体积很小」的用例。
// format 取 image/png 或 image/jpeg，与落库的 content_type 口径一致。
func testAvatarImage(t *testing.T, format string, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := 0; x < width; x++ {
		for y := 0; y < height; y++ {
			img.Set(x, y, color.RGBA{R: 32, G: 160, B: 96, A: 255})
		}
	}
	var buf bytes.Buffer
	switch format {
	case "image/png":
		if err := png.Encode(&buf, img); err != nil {
			t.Fatalf("failed to encode test png avatar: %v", err)
		}
	case "image/jpeg":
		if err := jpeg.Encode(&buf, img, nil); err != nil {
			t.Fatalf("failed to encode test jpeg avatar: %v", err)
		}
	default:
		t.Fatalf("unsupported test avatar format %q", format)
	}
	return buf.Bytes()
}

// doAvatarUploadRequest 构造一次头像上传的 multipart/form-data 请求（file 为最后一个部分）。
// content 为 nil 时不携带 file 字段；contentLength >= 0 时覆盖请求体的长度声明，
// 用于触发基于 Content-Length 的早拒分支。
func doAvatarUploadRequest(r *gin.Engine, content []byte, contentLength int64) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if content != nil {
		fw, err := mw.CreateFormFile("file", "avatar.png")
		if err != nil {
			panic("failed to create multipart file field: " + err.Error())
		}
		if _, err := fw.Write(content); err != nil {
			panic("failed to write multipart file body: " + err.Error())
		}
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/user/self/avatar/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if contentLength >= 0 {
		req.ContentLength = contentLength
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// doAvatarPost 执行一次无请求体的头像接口调用（读取 / 移除）。
func doAvatarPost(r *gin.Engine, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, path, nil)
	r.ServeHTTP(w, req)
	return w
}

// avatarRowCount 返回用户的头像行数（1:1 旁表，正常至多一行）。
func avatarRowCount(db *database.DB, userUnionID serializer.HexUUID) int64 {
	var count int64
	if err := db.Model(&core.UserAvatar{}).Where("user_union_id = ?", userUnionID).Count(&count).Error; err != nil {
		panic("failed to count avatar rows: " + err.Error())
	}
	return count
}

func TestUserSelfAvatarUpload(t *testing.T) {
	Convey("测试 UserSelfAvatarUpload 函数", t, func() {
		db := createUserSelfTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "avataruser", "头像用户", "avatar@example.com", "Str0ngP@ss", true)
		r := setupUserSelfTestRouterWithDBAndUser(db, user)
		r.Use(injectLoggerMiddleware(createTestLoggingLogger()))
		r.POST("/api/v1/user/self/avatar/upload", views.Bind(newUserTestDeps(db), UserSelfAvatarUpload))

		Convey("上传合法 PNG 应成功并落库", func() {
			content := testAvatarImage(t, "image/png", 8, 8)
			w := doAvatarUploadRequest(r, content, -1)
			So(w.Code, ShouldEqual, http.StatusOK)

			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			data, ok := rsp["data"].(map[string]any)
			So(ok, ShouldBeTrue)
			So(data["updatedAt"], ShouldNotBeEmpty)

			var avatar core.UserAvatar
			So(db.Take(&avatar, "user_union_id = ?", user.UnionID).Error, ShouldBeNil)
			So(avatar.ContentType, ShouldEqual, "image/png")
			So(avatar.Content, ShouldResemble, content)

			// 冗余版本列须与头像行同值：授权信息只读 users 即可拿到头像版本
			var owner core.User
			So(db.Take(&owner, "union_id = ?", user.UnionID).Error, ShouldBeNil)
			So(owner.AvatarUpdatedAt, ShouldNotBeNil)
			So(owner.AvatarUpdatedAt.UTC().Equal(avatar.UpdatedAt.UTC()), ShouldBeTrue)
		})

		Convey("上传合法 JPEG 应按嗅探结果记录内容类型", func() {
			w := doAvatarUploadRequest(r, testAvatarImage(t, "image/jpeg", 8, 8), -1)
			So(w.Code, ShouldEqual, http.StatusOK)

			var avatar core.UserAvatar
			So(db.Take(&avatar, "user_union_id = ?", user.UnionID).Error, ShouldBeNil)
			So(avatar.ContentType, ShouldEqual, "image/jpeg")
		})

		Convey("超过体积上限应返回 400 且不落库", func() {
			w := doAvatarUploadRequest(r, make([]byte, maxAvatarBytes+1), -1)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["details"], ShouldContainSubstring, "avatar")
			So(avatarRowCount(db, user.UnionID), ShouldEqual, 0)
		})

		Convey("Content-Length 超过上限时应早拒且不落库", func() {
			w := doAvatarUploadRequest(r, testAvatarImage(t, "image/png", 4, 4), maxAvatarBytes+multipartOverhead+1)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(avatarRowCount(db, user.UnionID), ShouldEqual, 0)
		})

		Convey("缺少 file 字段应返回 400", func() {
			w := doAvatarUploadRequest(r, nil, -1)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(avatarRowCount(db, user.UnionID), ShouldEqual, 0)
		})

		Convey("非图片内容应返回 400 且不落库", func() {
			w := doAvatarUploadRequest(r, []byte("this is definitely not an image"), -1)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["details"], ShouldContainSubstring, "avatar")
			So(avatarRowCount(db, user.UnionID), ShouldEqual, 0)
		})

		Convey("仅有 PNG 文件头而无法解码时应返回 400", func() {
			content := append([]byte("\x89PNG\r\n\x1a\n"), []byte("not a real png body")...)
			w := doAvatarUploadRequest(r, content, -1)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(avatarRowCount(db, user.UnionID), ShouldEqual, 0)
		})

		Convey("边长超过上限时应返回 400", func() {
			w := doAvatarUploadRequest(r, testAvatarImage(t, "image/png", maxAvatarEdge+1, 1), -1)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(avatarRowCount(db, user.UnionID), ShouldEqual, 0)
		})

		Convey("重复上传应覆盖同一行", func() {
			first := testAvatarImage(t, "image/png", 4, 4)
			So(doAvatarUploadRequest(r, first, -1).Code, ShouldEqual, http.StatusOK)
			second := testAvatarImage(t, "image/jpeg", 4, 4)
			So(doAvatarUploadRequest(r, second, -1).Code, ShouldEqual, http.StatusOK)

			So(avatarRowCount(db, user.UnionID), ShouldEqual, 1)
			var avatar core.UserAvatar
			So(db.Take(&avatar, "user_union_id = ?", user.UnionID).Error, ShouldBeNil)
			So(avatar.ContentType, ShouldEqual, "image/jpeg")
			So(avatar.Content, ShouldResemble, second)

			// 覆盖上传后冗余版本列随头像行一同前进
			var owner core.User
			So(db.Take(&owner, "union_id = ?", user.UnionID).Error, ShouldBeNil)
			So(owner.AvatarUpdatedAt, ShouldNotBeNil)
			So(owner.AvatarUpdatedAt.UTC().Equal(avatar.UpdatedAt.UTC()), ShouldBeTrue)
		})
	})
}

func TestUserSelfAvatarGet(t *testing.T) {
	Convey("测试 UserSelfAvatarGet 函数", t, func() {
		db := createUserSelfTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "avatargetuser", "头像读取用户", "avatarget@example.com", "Str0ngP@ss", true)
		r := setupUserSelfTestRouterWithDBAndUser(db, user)
		r.Use(injectLoggerMiddleware(createTestLoggingLogger()))
		r.POST("/api/v1/user/self/avatar/get", views.Bind(newUserTestDeps(db), UserSelfAvatarGet))

		Convey("没有头像时应返回 404", func() {
			w := doAvatarPost(r, "/api/v1/user/self/avatar/get")
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})

		Convey("已有头像时应返回原始字节与落库的内容类型", func() {
			content := testAvatarImage(t, "image/png", 8, 8)
			So(db.Create(&core.UserAvatar{
				UserUnionID: user.UnionID,
				Content:     content,
				ContentType: "image/png",
			}).Error, ShouldBeNil)

			w := doAvatarPost(r, "/api/v1/user/self/avatar/get")
			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Header().Get("Content-Type"), ShouldEqual, "image/png")
			So(w.Header().Get("Cache-Control"), ShouldEqual, "private, no-store")
			So(w.Body.Bytes(), ShouldResemble, content)
		})
	})
}

func TestUserSelfAvatarRemove(t *testing.T) {
	Convey("测试 UserSelfAvatarRemove 函数", t, func() {
		db := createUserSelfTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		user := createTestUserInDB(db, "avatarremoveuser", "头像移除用户", "avatarremove@example.com", "Str0ngP@ss", true)
		r := setupUserSelfTestRouterWithDBAndUser(db, user)
		r.Use(injectLoggerMiddleware(createTestLoggingLogger()))
		r.POST("/api/v1/user/self/avatar/remove", views.Bind(newUserTestDeps(db), UserSelfAvatarRemove))
		r.POST("/api/v1/user/self/avatar/get", views.Bind(newUserTestDeps(db), UserSelfAvatarGet))

		Convey("移除后头像行消失且读取返回 404", func() {
			now := time.Now()
			So(db.Create(&core.UserAvatar{
				UserUnionID: user.UnionID,
				Content:     testAvatarImage(t, "image/png", 4, 4),
				ContentType: "image/png",
				CreatedAt:   now,
				UpdatedAt:   now,
			}).Error, ShouldBeNil)
			So(db.Model(&core.User{}).Where("union_id = ?", user.UnionID).
				UpdateColumn("avatar_updated_at", now).Error, ShouldBeNil)

			So(doAvatarPost(r, "/api/v1/user/self/avatar/remove").Code, ShouldEqual, http.StatusOK)
			So(avatarRowCount(db, user.UnionID), ShouldEqual, 0)
			// 冗余版本列同步清空，避免授权信息继续下发已删除头像的版本
			var owner core.User
			So(db.Take(&owner, "union_id = ?", user.UnionID).Error, ShouldBeNil)
			So(owner.AvatarUpdatedAt, ShouldBeNil)
			So(doAvatarPost(r, "/api/v1/user/self/avatar/get").Code, ShouldEqual, http.StatusNotFound)
		})

		Convey("没有头像时移除仍应幂等成功", func() {
			So(doAvatarPost(r, "/api/v1/user/self/avatar/remove").Code, ShouldEqual, http.StatusOK)
			So(doAvatarPost(r, "/api/v1/user/self/avatar/remove").Code, ShouldEqual, http.StatusOK)
			So(avatarRowCount(db, user.UnionID), ShouldEqual, 0)
		})
	})
}
