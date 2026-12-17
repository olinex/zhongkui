package middlewares

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/adapter/http/config"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
)

// setupTenantTestRouter 构造带 i18n、租户提取与租户校验的测试路由，处理器回显租户。
func setupTenantTestRouter(cfg *config.TenantConfig) *gin.Engine {
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(response.LocalizerCtxName, newTestLocalizer())
		c.Set(response.TranslatorCtxName, newTestTranslator())
		c.Next()
	})
	router.Use(TenantResolveMiddleware(cfg), TenantMiddleware())
	router.GET("/test", func(c *gin.Context) {
		tenant, err := GetTenant(c)
		if err != nil {
			err.AbortWithGinH(c)
			return
		}
		c.String(http.StatusOK, tenant)
	})
	return router
}

// tenantResponseCode 提取响应体中的业务码。
func tenantResponseCode(w *httptest.ResponseRecorder) float64 {
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	code, _ := body["code"].(float64)
	return code
}

// TestTenantMiddleware 测试租户校验中间件：存在性、生命周期与缺失租户的失败关闭。
func TestTenantMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("测试 TenantMiddleware 中间件", t, func() {
		cfg := &config.TenantConfig{
			HeaderName: "X-Tenant",
			QueryName:  "tenant",
			CookieName: "tenant",
		}

		Convey("正常状态的租户应放行并写入上下文", func() {
			cleanup := setupTenantCache("tenant-live")
			defer cleanup()

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set(cfg.HeaderName, "tenant-live")
			setupTenantTestRouter(cfg).ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "tenant-live")
		})

		Convey("不存在的租户应返回 400 与 1009", func() {
			cleanup := setupTenantCache(DefaultTenant)
			defer cleanup()

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set(cfg.HeaderName, "nonexistent-ns")
			setupTenantTestRouter(cfg).ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(tenantResponseCode(w), ShouldEqual, float64(response.CodeTenantNotExist))
		})

		Convey("已暂停的租户应返回 403 与 1409，且后续处理器不执行", func() {
			originalCache := core.Cache
			suspendedCache := core.NewTenantCache()
			suspendedCache.SetStatus("tenant-paused", models.TenantStatusSuspended)
			core.Cache = suspendedCache
			defer func() { core.Cache = originalCache }()

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set(cfg.HeaderName, "tenant-paused")
			setupTenantTestRouter(cfg).ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusForbidden)
			So(tenantResponseCode(w), ShouldEqual, float64(response.CodeTenantSuspended))
			So(w.Body.String(), ShouldNotContainSubstring, "tenant-paused\"")
		})
	})
}

// TestTenantMiddlewareWithoutTenant 验证装配缺失（未挂租户提取）时失败关闭。
func TestTenantMiddlewareWithoutTenant(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("缺少租户时应以 1009 拒绝", t, func() {
		router := gin.New()
		router.Use(func(c *gin.Context) {
			c.Set(response.LocalizerCtxName, newTestLocalizer())
			c.Set(response.TranslatorCtxName, newTestTranslator())
			c.Next()
		})
		router.Use(TenantMiddleware())
		router.GET("/test", func(c *gin.Context) {
			c.String(http.StatusOK, "should not reach here")
		})

		w := httptest.NewRecorder()
		req, _ := http.NewRequest("GET", "/test", nil)
		router.ServeHTTP(w, req)

		So(w.Code, ShouldEqual, http.StatusBadRequest)
		So(tenantResponseCode(w), ShouldEqual, float64(response.CodeTenantNotExist))
	})
}
