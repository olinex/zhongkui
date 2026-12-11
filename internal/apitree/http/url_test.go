package http

import (
	"net/url"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

func TestExtractHttpEndpoint(t *testing.T) {
	Convey("正常用例", t, func() {
		Convey("http 协议不带端口，应使用默认端口 80", func() {
			parsed, err := url.Parse("http://example.com")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "http://example.com:80")
		})

		Convey("http 协议带显式端口，应使用指定端口", func() {
			parsed, err := url.Parse("http://example.com:8080")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "http://example.com:8080")
		})

		Convey("https 协议不带端口，应使用默认端口 443", func() {
			parsed, err := url.Parse("https://example.com")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "https://example.com:443")
		})

		Convey("https 协议带显式端口，应使用指定端口", func() {
			parsed, err := url.Parse("https://example.com:8443")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "https://example.com:8443")
		})

		Convey("带路径的 URL 应忽略路径部分", func() {
			parsed, err := url.Parse("http://example.com/api/v1/users")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "http://example.com:80")
		})

		Convey("带查询参数的 URL 应忽略查询部分", func() {
			parsed, err := url.Parse("https://example.com/search?q=golang&page=1")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "https://example.com:443")
		})

		Convey("带路径和查询参数的 URL 应同时忽略", func() {
			parsed, err := url.Parse("http://example.com:9090/api?key=value#fragment")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "http://example.com:9090")
		})

		Convey("IP 地址作为主机名", func() {
			parsed, err := url.Parse("http://192.168.1.1")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "http://192.168.1.1:80")
		})

		Convey("IP 地址带端口", func() {
			parsed, err := url.Parse("https://10.0.0.1:3000")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "https://10.0.0.1:3000")
		})

		Convey("localhost 作为主机名", func() {
			parsed, err := url.Parse("http://localhost")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "http://localhost:80")
		})

		Convey("localhost 带端口", func() {
			parsed, err := url.Parse("http://localhost:3000")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "http://localhost:3000")
		})

		Convey("带用户信息的 URL 应忽略用户信息", func() {
			parsed, err := url.Parse("http://user:pass@example.com:8080/path")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "http://example.com:8080")
		})

		Convey("http 协议显式指定端口 80 与默认端口结果一致", func() {
			parsed, err := url.Parse("http://example.com:80")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "http://example.com:80")
		})

		Convey("https 协议显式指定端口 443 与默认端口结果一致", func() {
			parsed, err := url.Parse("https://example.com:443")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(err, ShouldBeNil)
			So(endpoint, ShouldEqual, "https://example.com:443")
		})
	})

	Convey("异常用例", t, func() {
		Convey("ftp 协议应返回错误", func() {
			parsed, err := url.Parse("ftp://example.com")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(endpoint, ShouldBeEmpty)
			So(err, ShouldNotBeNil)
		})

		Convey("ws 协议应返回错误", func() {
			parsed, err := url.Parse("ws://example.com")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(endpoint, ShouldBeEmpty)
			So(err, ShouldNotBeNil)
		})

		Convey("wss 协议应返回错误", func() {
			parsed, err := url.Parse("wss://example.com")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(endpoint, ShouldBeEmpty)
			So(err, ShouldNotBeNil)
		})

		Convey("自定义协议方案应返回错误", func() {
			parsed, err := url.Parse("myapp://example.com:33")
			So(err, ShouldBeNil)
			endpoint, err := ExtractHttpEndpoint(parsed)
			So(endpoint, ShouldBeEmpty)
			So(err, ShouldNotBeNil)
		})

		Convey("错误信息应包含不支持的协议方案名称", func() {
			parsed, err := url.Parse("ftp://example.com")
			So(err, ShouldBeNil)
			_, err = ExtractHttpEndpoint(parsed)
			So(err, ShouldNotBeNil)
			So(err.Error(), ShouldContainSubstring, "ftp")
		})
	})
}
