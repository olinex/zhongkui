package views

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// TestBatchExecuteFailureReason 守卫批量失败明细的结构：reason 为
// {code, summary, details} 对象，与常规错误响应体同构，而非内部错误文本。
func TestBatchExecuteFailureReason(t *testing.T) {
	Convey("批量执行把逐条错误渲染为结构化失败原因", t, func() {
		gin.SetMode(gin.TestMode)
		r := gin.New()
		r.Use(setupI18nMiddleware())
		r.POST("/batch", func(c *gin.Context) {
			BatchExecute(c, []string{"protected", "wrapped", "internal"},
				func(id string) string { return id },
				func(id string) error {
					switch id {
					case "protected":
						return response.ErrProtectedAccount
					case "wrapped":
						return errors.WithStack(response.ErrCannotDeleteCauseRelateRecord)
					default:
						return errors.New("disk full")
					}
				})
		})

		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/batch", nil))
		So(w.Code, ShouldEqual, http.StatusOK)

		var resp struct {
			Code int            `json:"code"`
			Data BatchResultOut `json:"data"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Code, ShouldEqual, http.StatusOK)
		So(resp.Data.Succeeded, ShouldEqual, 0)
		So(len(resp.Data.Failed), ShouldEqual, 3)

		// 业务错误：透传业务码、本地化摘要（无详情时不出现 details）
		So(resp.Data.Failed[0].ID, ShouldEqual, "protected")
		So(resp.Data.Failed[0].Reason.Code, ShouldEqual, response.CodeProtectedAccount)
		So(resp.Data.Failed[0].Reason.Summary, ShouldEqual, "protected account or builtin object")
		So(resp.Data.Failed[0].Reason.Details, ShouldBeNil)

		// 带堆栈包裹的业务错误同样按业务码归约
		So(resp.Data.Failed[1].Reason.Code, ShouldEqual, response.CodeCannotDeleteCauseRelateRecord)

		// 内部错误归一为 CodeUnknown，详情为错误文本
		So(resp.Data.Failed[2].Reason.Code, ShouldEqual, response.CodeUnknown)
		So(resp.Data.Failed[2].Reason.Details, ShouldEqual, "disk full")
	})
}
