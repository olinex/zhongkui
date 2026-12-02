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

// TestBroadcastRbacChange 验证策略变更广播的降级语义。
// 同步器为注册期依赖（views.Deps.RbacSync），本函数只负责广播：
// 未装配 etcd 的同步器广播失败仅告警，同步器为 nil 时静默跳过，均不改变响应。
func TestBroadcastRbacChange(t *testing.T) {
	Convey("Test BroadcastRbacChange", t, func() {
		gin.SetMode(gin.TestMode)
		logger := newRbacMiddlewareTestLogger(t)

		Convey("未绑定 etcd 的同步器广播只告警不改变响应", func() {
			sync := rbac.New(nil, nil, logger)
			router := gin.New()
			router.Use(ZapLoggerMiddleware(logger))
			router.POST("/rbac/change", func(c *gin.Context) {
				BroadcastRbacChange(c, sync, "test")
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/rbac/change", nil))
			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("同步器为 nil 时广播静默跳过", func() {
			router := gin.New()
			router.POST("/rbac/change", func(c *gin.Context) {
				BroadcastRbacChange(c, nil, "test")
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/rbac/change", nil))
			So(w.Code, ShouldEqual, http.StatusOK)
		})
	})
}
