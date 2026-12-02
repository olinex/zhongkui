package middlewares

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/manager/config"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
)

// setupTenantTestRouter 构造带 i18n、命名空间提取与租户校验的测试路由，处理器回显命名空间。
func setupTenantTestRouter(cfg *config.NamespaceConfig) *gin.Engine {
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(response.LocalizerCtxName, newTestLocalizer())
		c.Set(response.TranslatorCtxName, newTestTranslator())
		c.Next()
	})
	router.Use(NamespaceMiddleware(cfg), TenantMiddleware())
	router.GET("/test", func(c *gin.Context) {
		namespace, err := GetNamespace(c)
		if err != nil {
			err.AbortWithGinH(c)
			return
		}
		c.String(http.StatusOK, namespace)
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

// TestTenantMiddleware 测试租户校验中间件：存在性、生命周期与缺失命名空间的失败关闭。
func TestTenantMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("测试 TenantMiddleware 中间件", t, func() {
		cfg := &config.NamespaceConfig{
			HeaderName: "X-Namespace",
			QueryName:  "namespace",
			CookieName: "namespace",
		}

		Convey("正常状态的命名空间应放行并写入上下文", func() {
			cleanup := setupNamespaceCache("tenant-live")
			defer cleanup()

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set(cfg.HeaderName, "tenant-live")
			setupTenantTestRouter(cfg).ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "tenant-live")
		})

		Convey("不存在的命名空间应返回 400 与 1009", func() {
			cleanup := setupNamespaceCache(DefaultNamespace)
			defer cleanup()

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set(cfg.HeaderName, "nonexistent-ns")
			setupTenantTestRouter(cfg).ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(tenantResponseCode(w), ShouldEqual, float64(response.CodeNamespaceNotExist))
		})

		Convey("已暂停的命名空间应返回 403 与 1409，且后续处理器不执行", func() {
			originalCache := core.Cache
			suspendedCache := core.NewNamespaceCache()
			suspendedCache.SetStatus("tenant-paused", core.NamespaceStatusSuspended)
			core.Cache = suspendedCache
			defer func() { core.Cache = originalCache }()

			w := httptest.NewRecorder()
			req, _ := http.NewRequest("GET", "/test", nil)
			req.Header.Set(cfg.HeaderName, "tenant-paused")
			setupTenantTestRouter(cfg).ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusForbidden)
			So(tenantResponseCode(w), ShouldEqual, float64(response.CodeNamespaceSuspended))
			So(w.Body.String(), ShouldNotContainSubstring, "tenant-paused\"")
		})
	})
}

// TestTenantMiddlewareWithoutNamespace 验证装配缺失（未挂命名空间提取）时失败关闭。
func TestTenantMiddlewareWithoutNamespace(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("缺少命名空间时应以 1009 拒绝", t, func() {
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
		So(tenantResponseCode(w), ShouldEqual, float64(response.CodeNamespaceNotExist))
	})
}
