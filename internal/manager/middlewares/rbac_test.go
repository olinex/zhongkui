package middlewares

import (
	// 标准库
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	// 第三方
	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// failingReconciler 模拟收敛失败的配置域收敛器，用于覆盖发布失败的告警降级分支。
type failingReconciler struct{}

// Name 返回收敛器名称。
func (failingReconciler) Name() string { return "rbac" }

// Reconcile 恒定返回错误，模拟本地收敛失败。
func (failingReconciler) Reconcile(context.Context, string) error {
	return errors.New("reconcile failed")
}

// newRbacMiddlewareTestLogger 创建中间件测试用日志记录器。
func newRbacMiddlewareTestLogger(t *testing.T) *logging.Logger {
	t.Helper()
	logger, err := logging.NewDebugLogger()
	if err != nil {
		t.Fatalf("failed to create logger: %v", err)
	}
	return logger
}

// TestBroadcastRbacChange 验证策略变更发布的降级语义。
// 总线为注册期依赖（views.Deps.HotSync），本函数只负责发布：
// 未绑定 etcd 时广播失败仅记日志、收敛失败仅告警，总线为 nil 时静默跳过，
// 三种情况均不改变响应。
func TestBroadcastRbacChange(t *testing.T) {
	Convey("Test BroadcastRbacChange", t, func() {
		gin.SetMode(gin.TestMode)
		logger := newRbacMiddlewareTestLogger(t)

		Convey("未绑定 etcd 且未绑定 scope 时广播失败只告警不改变响应", func() {
			bus := hotsync.New(nil, logger, "web-test", "web")
			router := gin.New()
			router.Use(ZapLoggerMiddleware(logger))
			router.POST("/rbac/change", func(c *gin.Context) {
				BroadcastRbacChange(c, bus, "tenant-a", "test")
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/rbac/change", nil))
			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("本地收敛失败时只告警不改变响应", func() {
			bus := hotsync.New(nil, logger, "web-test", "web")
			So(bus.Bind(hotsync.NewBinding(hotsync.ScopeRBAC, failingReconciler{})), ShouldBeNil)
			router := gin.New()
			router.Use(ZapLoggerMiddleware(logger))
			router.POST("/rbac/change", func(c *gin.Context) {
				BroadcastRbacChange(c, bus, "tenant-a", "test")
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/rbac/change", nil))
			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("总线为 nil 时发布静默跳过", func() {
			router := gin.New()
			router.POST("/rbac/change", func(c *gin.Context) {
				BroadcastRbacChange(c, nil, "", "test")
				c.Status(http.StatusOK)
			})

			w := httptest.NewRecorder()
			router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/rbac/change", nil))
			So(w.Code, ShouldEqual, http.StatusOK)
		})
	})
}
