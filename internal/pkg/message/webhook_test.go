package message

import (
	// 标准库
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	// 第三方
	"github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/egress"
)

// TestWebhookChannel_Send 测试 webhook 渠道的发送行为。
func TestWebhookChannel_Send(t *testing.T) {
	// 测试服务监听在本机环回地址，需放行出网守卫对环回的限制
	egress.AllowLoopbackForTest()

	convey.Convey("webhook 渠道发送", t, func() {
		convey.Convey("POST 到目标 URL，携带消息 JSON 与附加请求头", func() {
			var (
				mu      sync.Mutex
				method  string
				path    string
				token   string
				content string
				body    string
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				method = r.Method
				path = r.URL.Path
				token = r.Header.Get("X-Token")
				content = r.Header.Get("Content-Type")
				b, _ := io.ReadAll(r.Body)
				body = string(b)
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			ch := &webhookChannel{}
			cfg, _ := json.Marshal(map[string]any{
				"url":     srv.URL + "/hooks/alert",
				"headers": map[string]string{"X-Token": "secret"},
			})
			_, err := ch.Send(context.Background(), &Target{Config: cfg}, &RenderedMessage{Title: "t", Content: "c"})
			convey.So(err, convey.ShouldBeNil)

			mu.Lock()
			defer mu.Unlock()
			convey.So(method, convey.ShouldEqual, http.MethodPost)
			convey.So(path, convey.ShouldEqual, "/hooks/alert")
			convey.So(token, convey.ShouldEqual, "secret")
			convey.So(content, convey.ShouldContainSubstring, "application/json")
			convey.So(body, convey.ShouldContainSubstring, `"title":"t"`)
			convey.So(body, convey.ShouldContainSubstring, `"content":"c"`)
		})

		convey.Convey("非 2xx 响应返回错误且不包含对端响应体", func() {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, "boom")
			}))
			defer srv.Close()

			ch := &webhookChannel{}
			cfg, _ := json.Marshal(map[string]any{"url": srv.URL})
			_, err := ch.Send(context.Background(), &Target{Config: cfg}, &RenderedMessage{})
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(err.Error(), convey.ShouldContainSubstring, "unexpected status 500")
			// 错误详情会经 test-send 回显给租户用户，不得携带对端响应体
			convey.So(err.Error(), convey.ShouldNotContainSubstring, "boom")
		})

		convey.Convey("链路本地地址在发起连接前被出网守卫拒绝", func() {
			ch := &webhookChannel{}
			cfg, _ := json.Marshal(map[string]any{"url": "http://169.254.169.254/latest/meta-data/"})
			_, err := ch.Send(context.Background(), &Target{Config: cfg}, &RenderedMessage{})
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(errors.Is(err, egress.ErrAddressNotAllowed), convey.ShouldBeTrue)
		})

		convey.Convey("目标配置缺失 URL 返回错误", func() {
			ch := &webhookChannel{}
			cfg, _ := json.Marshal(map[string]any{"headers": map[string]string{}})
			_, err := ch.Send(context.Background(), &Target{Config: cfg}, &RenderedMessage{})
			convey.So(err, convey.ShouldNotBeNil)
		})

		convey.Convey("目标配置为非法 JSON 返回错误", func() {
			ch := &webhookChannel{}
			_, err := ch.Send(context.Background(), &Target{Config: json.RawMessage(`{invalid`)}, &RenderedMessage{})
			convey.So(err, convey.ShouldNotBeNil)
		})
	})
}
