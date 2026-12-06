// Package apitree 提供 HTTP URL 解析和端点提取等工具功能，
// 用于从 URL 中提取标准化的 HTTP 端点地址。
package http

import (
	"fmt"
	"net/url"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// ExtractHttpEndpoint 从解析后的 URL 中提取标准化的 HTTP 端点地址。
//
// 该函数根据 URL 的协议方案（Scheme）自动推断默认端口号：
//   - http 协议默认端口为 80
//   - https 协议默认端口为 443
//
// 如果 URL 中已显式指定了端口号，则使用显式指定的端口，而非默认端口。
// 对于非 http/https 协议的 URL，将返回错误。
//
// 返回值格式为：scheme://hostname:port
//
// 参数：
//   - parsed: 已通过 url.Parse 解析的 URL 对象
//
// 返回值：
//   - string: 标准化后的端点地址，格式为 "scheme://hostname:port"
//   - error: 当协议方案不是 http 或 https 时返回错误
//
// 示例：
//
//	parsed, _ := url.Parse("http://example.com/api")
//	endpoint, err := ExtractHttpEndpoint(parsed)
//	// endpoint = "http://example.com:80"
//
//	parsed, _ := url.Parse("https://example.com:8443/api")
//	endpoint, err := ExtractHttpEndpoint(parsed)
//	// endpoint = "https://example.com:8443"
func ExtractHttpEndpoint(parsed *url.URL) (string, error) {
	var port string
	switch parsed.Scheme {
	case "http":
		port = "80"
	case "https":
		port = "443"
	default:
		return "", errors.Newf("Cannot extract http endpoint cause unknown scheme: %s", parsed.Scheme)
	}
	if tmp := parsed.Port(); tmp != "" {
		port = tmp
	}
	return fmt.Sprintf(`%s://%s:%s`, parsed.Scheme, parsed.Hostname(), port), nil
}
