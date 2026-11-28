package middlewares

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/rbac"
)

// newRbacMiddlewareTestLogger 创建中间件测试用日志记录器。
func newRbacMiddlewareTestLogger(t *testing.T) *logging.Logger {
	t.Helper()
	logger, err := logging.NewDebugLogger()
	if err != nil {
		t.Fatalf("failed to create logger: %v", err)
	}
	return logger
}

// TestRbacSyncMiddleware 验证同步器注入与广播的降级语义。
func TestRbacSyncMiddleware(t *testing.T) {
	Convey("Test RbacSyncMiddleware", t, func() {
		gin.SetMode(gin.TestMode)
		logger := newRbacMiddlewareTestLogger(t)

		Convey("注入后可从上下文取得同一实例", func() {
			sync := rbac.New(nil, nil, logger)
			router := gin.New()
			router.Use(RbacSyncMiddleware(sync))
			router.POST("/rbac/sync", func(c *gin.Context) {
				So(GetRbacSync(c), ShouldEqual, sync)
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/rbac/sync", nil))
			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("未注入 etcd 客户端时广播只告警不改变响应", func() {
			sync := rbac.New(nil, nil, logger)
			router := gin.New()
			router.Use(ZapLoggerMiddleware(logger))
			router.Use(RbacSyncMiddleware(sync))
			router.POST("/rbac/change", func(c *gin.Context) {
				BroadcastRbacChange(c, "test")
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/rbac/change", nil))
			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("未注入同步器时广播静默跳过", func() {
			router := gin.New()
			router.POST("/rbac/change", func(c *gin.Context) {
				BroadcastRbacChange(c, "test")
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/rbac/change", nil))
			So(w.Code, ShouldEqual, http.StatusOK)
		})
	})
}
