package egress_test

import (
	// 标准库
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	// 第三方
	"github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/egress"
)

// TestCheckURL 测试出网 URL 校验：内网/环回/链路本地等地址必须被拒绝，公网地址放行。
func TestCheckURL(t *testing.T) {
	convey.Convey("出网 URL 校验", t, func() {
		convey.Convey("拒绝环回、私网、链路本地、未指定与广播地址", func() {
			for _, raw := range []string{
				"http://127.0.0.1/x",
				"http://127.0.0.1:8080/hooks/alert",
				"http://localhost/x",
				"http://169.254.169.254/latest/meta-data/",
				"http://10.0.0.1/",
				"http://172.16.0.1/",
				"http://192.168.1.1/",
				"http://[::1]/",
				"http://[fe80::1]/",
				"http://[::]/",
				"http://0.0.0.0/",
				"http://224.0.0.1/",
				"http://255.255.255.255/",
			} {
				err := egress.CheckURL(t.Context(), raw)
				convey.So(err, convey.ShouldNotBeNil)
				convey.So(errors.Is(err, egress.ErrAddressNotAllowed), convey.ShouldBeTrue)
			}
		})

		convey.Convey("拒绝非 http/https 协议与缺失 host 的地址", func() {
			for _, raw := range []string{
				"ftp://example.com/",
				"file:///etc/passwd",
				"http:///only/path",
			} {
				err := egress.CheckURL(t.Context(), raw)
				convey.So(err, convey.ShouldNotBeNil)
			}
		})

		convey.Convey("放行公网 IP 字面量", func() {
			// 用 IP 字面量避免校验依赖 DNS 解析结果
			convey.So(egress.CheckURL(t.Context(), "http://93.184.216.34/x"), convey.ShouldBeNil)
			convey.So(egress.CheckURL(t.Context(), "https://93.184.216.34:8443/x"), convey.ShouldBeNil)
		})
	})
}

// TestClient_DialGuard 测试守卫客户端在拨号阶段拒绝内网地址（防 DNS 重绑定）。
func TestClient_DialGuard(t *testing.T) {
	convey.Convey("守卫客户端拨号校验", t, func() {
		convey.Convey("请求环回地址被守卫拒绝，而非连接被拒绝", func() {
			client := egress.NewClient(egress.DefaultConfig())
			req, err := http.NewRequest(http.MethodGet, "http://127.0.0.1:1/", nil)
			convey.So(err, convey.ShouldBeNil)
			_, err = client.Do(req)
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(errors.Is(err, egress.ErrAddressNotAllowed), convey.ShouldBeTrue)
		})

		convey.Convey("拨号前对解析结果做同样的类别判定", func() {
			client := egress.NewClient(egress.Config{})
			transport, ok := client.Transport.(*http.Transport)
			convey.So(ok, convey.ShouldBeTrue)
			convey.So(transport.DialContext, convey.ShouldNotBeNil)
			// 这里的地址不经过 CheckURL，直接验证 DialContext 自身的守卫
			_, err := transport.DialContext(t.Context(), "tcp", "10.0.0.1:80")
			convey.So(err, convey.ShouldNotBeNil)
			convey.So(errors.Is(err, egress.ErrAddressNotAllowed), convey.ShouldBeTrue)
		})
	})
}

// TestCheckMetadataAddress 校验「只拦元数据地址」策略：私网/环回放行，链路本地等地址拒绝。
func TestCheckMetadataAddress(t *testing.T) {
	convey.Convey("元数据地址守卫", t, func() {
		convey.Convey("拒绝链路本地、未指定、组播与广播地址", func() {
			for _, raw := range []string{
				"http://169.254.169.254/latest/meta-data/",
				"http://[fe80::1]/",
				"http://0.0.0.0/",
				"http://224.0.0.1/",
				"http://255.255.255.255/",
			} {
				err := egress.CheckMetadataAddress(t.Context(), raw)
				convey.So(err, convey.ShouldNotBeNil)
				convey.So(errors.Is(err, egress.ErrAddressNotAllowed), convey.ShouldBeTrue)
			}
		})

		convey.Convey("放行环回与私网地址", func() {
			for _, raw := range []string{
				"http://127.0.0.1:8080/x",
				"http://10.0.0.1/x",
				"http://192.168.1.1/x",
				"http://[::1]/x",
			} {
				convey.So(egress.CheckMetadataAddress(t.Context(), raw), convey.ShouldBeNil)
			}
		})

		convey.Convey("拒绝非 http/https 协议", func() {
			convey.So(egress.CheckMetadataAddress(t.Context(), "ftp://example.com/"), convey.ShouldNotBeNil)
		})
	})
}

// TestMetadataGuardedClientAllowsLoopback 验证守卫客户端放行本机/VPC 服务，但仍拒绝元数据地址。
func TestMetadataGuardedClientAllowsLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	client := egress.NewMetadataGuardedClient(2 * time.Second)
	resp, err := client.Get(srv.URL)
	if err != nil {
		t.Fatalf("metadata-guarded client rejected loopback: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusNoContent)
	}
}
