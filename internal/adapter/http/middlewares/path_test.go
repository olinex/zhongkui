package middlewares

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
)

// TestCanonicalPathMiddleware 覆盖请求路径形态守卫：
//   - 含点段（`.` / `..`，含百分号编码形式）的路径在进入处理器前被 400 拒绝；
//   - 合法路径（含 a.b / v1.2 这类「段内含点」）正常放行。
//
// 由于 gin 不折叠点段，含点段的请求不会匹配任何路由，测试用 NoRoute 兜底处理器来确认
// 「中间件先于处理器执行并中断请求」。
func TestCanonicalPathMiddleware(t *testing.T) {
	Convey("测试 CanonicalPathMiddleware", t, func() {
		gin.SetMode(gin.TestMode)
		engine := gin.New()
		// 守卫的错误响应走统一错误体（需要本地化器），与线上全局链顺序一致
		engine.Use(TranslateMiddleware())
		engine.Use(CanonicalPathMiddleware())

		reached := false
		handler := func(c *gin.Context) {
			reached = true
			c.Status(http.StatusOK)
		}
		// 正常路由与 404 兜底都走同一个处理器：只要请求没被守卫拦下，就会把 reached 置为 true
		engine.POST("/api/v1/tag-event/tag-rule/list", handler)
		engine.NoRoute(handler)

		do := func(method, target string) *httptest.ResponseRecorder {
			reached = false
			w := httptest.NewRecorder()
			req := httptest.NewRequest(method, target, nil)
			engine.ServeHTTP(w, req)
			return w
		}

		Convey("含 `..` 段的路径应返回 400 且不进入处理器", func() {
			w := do(http.MethodPost, "/api/v1/tag-event/tag-rule/../admin")
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(reached, ShouldBeFalse)

			var rsp map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &rsp), ShouldBeNil)
			So(rsp["code"], ShouldEqual, float64(response.CodeBadUrlParam))
		})

		Convey("含 `.` 段的路径应返回 400", func() {
			w := do(http.MethodPost, "/api/v1/./tag-event/tag-rule/list")
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(reached, ShouldBeFalse)
		})

		Convey("百分号编码的点段应被解码后拒绝", func() {
			// httptest 会把 %2e%2e 解码进 URL.Path，守卫按解码结果判定
			w := do(http.MethodPost, "/api/v1/%2e%2e/admin/user/list")
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(reached, ShouldBeFalse)
		})

		Convey("段内含点的合法路径应放行", func() {
			w := do(http.MethodPost, "/api/v1/tag-event/tag-rule/list")
			So(w.Code, ShouldEqual, http.StatusOK)
			So(reached, ShouldBeTrue)

			// 未注册路由 + 段内含点：守卫放行，交由 NoRoute 处理
			w = do(http.MethodPost, "/v1.2/a.b/list")
			So(w.Code, ShouldEqual, http.StatusOK)
			So(reached, ShouldBeTrue)
		})
	})
}
