package views

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// TestBind 验证 Bind 在注册期固定依赖并原样传给处理函数。
func TestBind(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("Bind 把注册期依赖传入处理函数", t, func() {
		deps := Deps{}
		var (
			called    bool
			gotDeps   Deps
			gotMethod string
		)
		router := gin.New()
		router.POST("/probe", Bind(deps, func(c *gin.Context, d Deps) {
			called = true
			gotDeps = d
			gotMethod = c.Request.Method
			c.Status(http.StatusNoContent)
		}))

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/probe", nil)
		router.ServeHTTP(w, req)

		So(called, ShouldBeTrue)
		So(gotDeps, ShouldResemble, deps)
		So(gotMethod, ShouldEqual, http.MethodPost)
		So(w.Code, ShouldEqual, http.StatusNoContent)
	})
}

// TestDBDepsDatabaseBindsRequestContext 验证 DBDeps.Database 每次取用都派生绑定当前请求上下文的会话。
// 零值构造的 gorm.DB 不含真实连接，足以观察会话派生语义：返回的会话 Statement.Context 必须是请求上下文，
// 且每次调用都派生新会话（同一请求内可安全多次取用，不同请求之间不串用 Statement 条件）。
func TestDBDepsDatabaseBindsRequestContext(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("DBDeps.Database 返回绑定当前请求上下文的派生会话", t, func() {
		shared := &database.DB{Config: &gorm.Config{}, Statement: &gorm.Statement{}}
		deps := Deps{Core: NewDBDeps(shared)}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())

		first := deps.Core.Database(c)
		So(first == shared, ShouldBeFalse)
		So(first.Statement.Context, ShouldEqual, c)

		second := deps.Core.Database(c)
		So(second == first, ShouldBeFalse)
		So(second.Statement.Context, ShouldEqual, c)
	})
}
