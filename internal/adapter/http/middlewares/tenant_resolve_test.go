package middlewares

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	en2 "github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/pelletier/go-toml/v2"
	. "github.com/smartystreets/goconvey/convey"
	"golang.org/x/text/language"
	"zhongkuisec.com/zhongkui/internal/adapter/http/config"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// newTestLocalizer 创建一个用于测试的 i18n 本地化器
// 注册了所有错误码和错误消息的翻译，确保 AbortWithGinH 的国际化功能可用
func newTestLocalizer() *i18n.Localizer {
	bundle := i18n.NewBundle(language.English)
	bundle.RegisterUnmarshalFunc("toml", toml.Unmarshal)
	bundle.MustParseMessageFileBytes([]byte(`
code.1000 = "unknown error"
code.1001 = "user not exist"
code.1002 = "bad body"
code.1003 = "bad query"
code.1004 = "bad url param"
code.1005 = "bad jwt token"
code.1006 = "timeout jwt token"
code.1007 = "authorize blank full path"
code.1008 = "authorize failed"
code.1009 = "tenant not exist"
code.1010 = "cannot delete cause relate record"
code.200 = "ok"
code.400 = "bad request"
code.401 = "unauthorized"
code.404 = "not found"
code.405 = "method not allowed"
code.500 = "internal server error"
code.1100 = "username or password check failed"
code.1101 = "old password check failed"
code.1102 = "username or email already exist"
code.1103 = "too many access key"
code.1107 = "bad access key"
code.1108 = "access key domain forbidden"
code.1109 = "access key tenant forbidden"
code.1409 = "tenant suspended"
code.1411 = "tenant mismatch"
code.1412 = "tenant membership required"
error.pageSize = "page size must be less than %d"
error.invalidID = "invalid id: %s"
error.requiredField = "%s is required"
`), "en.toml")
	return i18n.NewLocalizer(bundle, "en")
}

// newTestTranslator 创建一个用于测试的 ut.Translator
func newTestTranslator() ut.Translator {
	uni := ut.New(en2.New())
	trans, _ := uni.GetTranslator("en")
	return trans
}

// setupTenantResolveTestRouter 创建用于租户中间件测试的 Gin 路由
// 注册 TenantResolveMiddleware 和一个测试处理函数，用于验证租户是否正确注入上下文。
// 同时注入 Localizer 和 Translator 中间件，以支持 AbortWithGinH 的国际化功能。
func setupTenantResolveTestRouter(cfg *config.TenantConfig) *gin.Engine {
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(response.LocalizerCtxName, newTestLocalizer())
		c.Set(response.TranslatorCtxName, newTestTranslator())
		c.Next()
	})
	router.Use(TenantResolveMiddleware(cfg))
	router.GET("/test", func(c *gin.Context) {
		ns, err := GetTenant(c)
		if err != nil {
			err.AbortWithGinH(c)
			return
		}
		c.String(http.StatusOK, ns)
	})
	return router
}

// setupTenantContext 设置租户测试所需的 Gin 上下文，
// 包括 Localizer 和 Translator，以支持 AbortWithGinH 的国际化功能
func setupTenantContext() (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set(response.LocalizerCtxName, newTestLocalizer())
	c.Set(response.TranslatorCtxName, newTestTranslator())
	return c, w
}

// setupTenantCache 设置测试所需的租户缓存
// 向全局缓存中添加指定的租户名称，返回一个清理函数，
// 测试结束后应调用该函数恢复原始缓存状态
func setupTenantCache(tenants ...string) func() {
	originalCache := core.Cache
	testCache := core.NewTenantCache()
	for _, ns := range tenants {
		testCache.Add(ns)
	}
	core.Cache = testCache
	return func() {
		core.Cache = originalCache
	}
}

// tenantBodyCode 提取响应体中的业务码。
func tenantBodyCode(w *httptest.ResponseRecorder) float64 {
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	code, _ := body["code"].(float64)
	return code
}

// TestDefaultTenantConstant 测试 DefaultTenant 常量
func TestDefaultTenantConstant(t *testing.T) {
	Convey("测试 DefaultTenant 常量", t, func() {
		Convey("默认租户应为 'default'", func() {
			So(DefaultTenant, ShouldEqual, "default")
		})
	})
}

// TestTenantCtxNameConstant 测试 TenantCtxName 常量
func TestTenantCtxNameConstant(t *testing.T) {
	Convey("测试 TenantCtxName 常量", t, func() {
		Convey("上下文键名应为 'tenant'", func() {
			So(TenantCtxName, ShouldEqual, "tenant")
		})
	})
}

// TestErrTenantDoesNotExist 测试 response.ErrTenantDoesNotExist 错误变量
func TestErrTenantDoesNotExist(t *testing.T) {
	Convey("测试 response.ErrTenantDoesNotExist 错误变量", t, func() {
		Convey("错误不应为 nil", func() {
			So(response.ErrTenantDoesNotExist, ShouldNotBeNil)
		})

		Convey("AbortWithGinH 应返回 400 状态码和正确的业务错误码", func() {
			c, w := setupTenantContext()

			response.ErrTenantDoesNotExist.AbortWithGinH(c)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(c.IsAborted(), ShouldBeTrue)

			var body map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &body), ShouldBeNil)
			So(body["code"], ShouldEqual, float64(response.CodeTenantNotExist))
		})
	})
}

// TestTenantResolveMiddleware 测试 TenantResolveMiddleware 中间件
func TestTenantResolveMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("测试 TenantResolveMiddleware 中间件", t, func() {
		cfg := &config.TenantConfig{
			HeaderName: "X-Tenant",
			QueryName:  "tenant",
			CookieName: "tenant",
		}

		Convey("应使用默认租户当请求中未携带任何租户标识", func() {
			cleanup := setupTenantCache(DefaultTenant)
			defer cleanup()

			router := setupTenantResolveTestRouter(cfg)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, DefaultTenant)
		})

		Convey("应从请求头中提取租户", func() {
			cleanup := setupTenantCache("tenant-a")
			defer cleanup()

			router := setupTenantResolveTestRouter(cfg)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set("X-Tenant", "tenant-a")
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "tenant-a")
		})

		Convey("应从请求头中提取 URL 编码的中文租户", func() {
			// 中文租户写入请求头前先经前端 encodeURIComponent 编码，
			// 中间件需解码还原后按名称匹配
			cleanup := setupTenantCache("测试空间")
			defer cleanup()

			router := setupTenantResolveTestRouter(cfg)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set("X-Tenant", "%E6%B5%8B%E8%AF%95%E7%A9%BA%E9%97%B4")
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "测试空间")
		})

		Convey("应从查询参数中提取租户（当请求头未提供时）", func() {
			cleanup := setupTenantCache("tenant-b")
			defer cleanup()

			router := setupTenantResolveTestRouter(cfg)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test?tenant=tenant-b", nil)
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "tenant-b")
		})

		Convey("请求头优先级应高于查询参数", func() {
			cleanup := setupTenantCache("header-ns", "query-ns")
			defer cleanup()

			router := setupTenantResolveTestRouter(cfg)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test?tenant=query-ns", nil)
			req.Header.Set("X-Tenant", "header-ns")
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "header-ns")
		})

		Convey("应从 Cookie 中提取租户（当请求头和查询参数均未提供时）", func() {
			cleanup := setupTenantCache("cookie-ns")
			defer cleanup()

			router := setupTenantResolveTestRouter(cfg)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.AddCookie(&http.Cookie{Name: "tenant", Value: "cookie-ns"})
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "cookie-ns")
		})

		Convey("查询参数优先级应高于 Cookie", func() {
			cleanup := setupTenantCache("query-ns", "cookie-ns")
			defer cleanup()

			router := setupTenantResolveTestRouter(cfg)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test?tenant=query-ns", nil)
			req.AddCookie(&http.Cookie{Name: "tenant", Value: "cookie-ns"})
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "query-ns")
		})

		Convey("中间件应调用 c.Next() 使后续处理函数继续执行", func() {
			cleanup := setupTenantCache(DefaultTenant)
			defer cleanup()

			nextCalled := false
			router := setupTenantResolveTestRouter(cfg)
			router.GET("/test-next", func(c *gin.Context) {
				nextCalled = true
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test-next", nil)
			router.ServeHTTP(w, req)

			So(nextCalled, ShouldBeTrue)
		})

		Convey("应使用自定义配置的键名提取租户", func() {
			customCfg := &config.TenantConfig{
				HeaderName: "X-Custom-Ns",
				QueryName:  "ns",
				CookieName: "ns-cookie",
			}
			cleanup := setupTenantCache("custom-tenant")
			defer cleanup()

			router := setupTenantResolveTestRouter(customCfg)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set("X-Custom-Ns", "custom-tenant")
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "custom-tenant")
		})
	})
}

// TestGetTenant 测试 GetTenant 函数
func TestGetTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("测试 GetTenant 函数", t, func() {
		Convey("当上下文中存在租户时应正确返回", func() {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set(TenantCtxName, "test-tenant")

			ns, err := GetTenant(c)
			So(err, ShouldBeNil)
			So(ns, ShouldEqual, "test-tenant")
		})

		Convey("当上下文中不存在租户时应返回错误", func() {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())

			ns, err := GetTenant(c)
			So(err, ShouldNotBeNil)
			So(err, ShouldEqual, response.ErrTenantDoesNotExist)
			So(ns, ShouldEqual, "")
		})

		Convey("应返回 DefaultTenant 的值", func() {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set(TenantCtxName, DefaultTenant)

			ns, err := GetTenant(c)
			So(err, ShouldBeNil)
			So(ns, ShouldEqual, "default")
		})

		Convey("应返回自定义租户的值", func() {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set(TenantCtxName, "my-custom-ns")

			ns, err := GetTenant(c)
			So(err, ShouldBeNil)
			So(ns, ShouldEqual, "my-custom-ns")
		})
	})
}

// TestTenantResolveMiddlewareAndGetTenant_Integration 测试 TenantResolveMiddleware 和 GetTenant 的集成
func TestTenantResolveMiddlewareAndGetTenant_Integration(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("测试 TenantResolveMiddleware 和 GetTenant 集成", t, func() {
		cfg := &config.TenantConfig{
			HeaderName: "X-Tenant",
			QueryName:  "tenant",
			CookieName: "tenant",
		}

		Convey("完整的租户识别和提取流程应正常工作", func() {
			cleanup := setupTenantCache("integration-ns")
			defer cleanup()

			var extractedNS string
			var extractErr *response.CodeError

			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set(response.LocalizerCtxName, newTestLocalizer())
				c.Set(response.TranslatorCtxName, newTestTranslator())
				c.Next()
			})
			router.Use(TenantResolveMiddleware(cfg))
			router.GET("/test", func(c *gin.Context) {
				extractedNS, extractErr = GetTenant(c)
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set("X-Tenant", "integration-ns")
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(extractErr, ShouldBeNil)
			So(extractedNS, ShouldEqual, "integration-ns")
		})

		Convey("多个请求应各自获取正确的租户", func() {
			cleanup := setupTenantCache("tenant-x", "tenant-y")
			defer cleanup()

			router := setupTenantResolveTestRouter(cfg)

			w1 := httptest.NewRecorder()
			req1, _ := http.NewRequest("GET", "/test", nil)
			req1.Header.Set("X-Tenant", "tenant-x")
			router.ServeHTTP(w1, req1)

			w2 := httptest.NewRecorder()
			req2, _ := http.NewRequest("GET", "/test", nil)
			req2.Header.Set("X-Tenant", "tenant-y")
			router.ServeHTTP(w2, req2)

			So(w1.Code, ShouldEqual, http.StatusOK)
			So(w1.Body.String(), ShouldEqual, "tenant-x")
			So(w2.Code, ShouldEqual, http.StatusOK)
			So(w2.Body.String(), ShouldEqual, "tenant-y")
		})
	})
}

// TestTenantResolveMiddlewareRejectsSuspended 验证已暂停的租户在鉴权前即被拒绝。
//
// 暂停是可逆的租户级停用：数据保留，但该租户的全部请求应得到 1409 而非逐接口的
// 权限不足——否则暂停一个租户后，前端看到的是「权限坏了」，无法判断是租户被停用。
// TestFixedTenantResolveMiddleware 测试固定租户中间件：显式不一致即拒、未显式携带则注入。
func TestFixedTenantResolveMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("测试 FixedTenantResolveMiddleware 中间件", t, func() {
		cfg := &config.TenantConfig{
			HeaderName: "X-Tenant",
			QueryName:  "tenant",
			CookieName: "tenant",
		}
		systemCfg := &config.TenantConfig{
			HeaderName: "X-Tenant",
			QueryName:  "tenant",
			CookieName: "tenant",
		}

		// setupFixedRouter 构造固定到 system 的路由，处理器回显解析结果
		setupFixedRouter := func() *gin.Engine {
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set(response.LocalizerCtxName, newTestLocalizer())
				c.Set(response.TranslatorCtxName, newTestTranslator())
				c.Next()
			})
			router.Use(FixedTenantResolveMiddleware(cfg, base.SystemTenant))
			router.GET("/test", func(c *gin.Context) {
				c.String(http.StatusOK, CurrentTenant(c))
			})
			return router
		}

		Convey("显式携带一致租户时应通过", func() {
			cleanup := setupTenantCache(base.SystemTenant)
			defer cleanup()

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set(systemCfg.HeaderName, base.SystemTenant)
			setupFixedRouter().ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, base.SystemTenant)
		})

		Convey("显式携带其他租户时应立即以 1411 拒绝", func() {
			cleanup := setupTenantCache(base.SystemTenant, "tenant-a")
			defer cleanup()

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set(systemCfg.HeaderName, "tenant-a")
			setupFixedRouter().ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusForbidden)
			So(tenantBodyCode(w), ShouldEqual, float64(response.CodeTenantMismatch))
		})

		Convey("未携带租户时应注入固定值", func() {
			cleanup := setupTenantCache(base.SystemTenant)
			defer cleanup()

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			setupFixedRouter().ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, base.SystemTenant)
		})
	})
}
