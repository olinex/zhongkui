// 对外绑定单元测试：binding.go。
//
// 覆盖 4 个公开函数、JSON 契约字段名、空输入 / 解析失败返回 nil、
// HTTP 解析成功但未命中签名仍返回结果的行为。
package huginn

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// 测试 IPv4 SYN 报文指纹解析的完整往返结果。
func TestAnalyzeTCPIPv4RoundTrip(t *testing.T) {
	fp, err := AnalyzeTCPIPv4(linuxSYNPacket())
	if err != nil {
		t.Fatalf("AnalyzeTCPIPv4: %v", err)
	}
	if fp == nil {
		t.Fatal("nil fingerprint")
	}
	if fp.OS != "Linux 3.1-3.10" {
		t.Errorf("OS = %q", fp.OS)
	}
	if fp.OSQuality != 1.0 {
		t.Errorf("OSQuality = %v, want 1.0", fp.OSQuality)
	}
	if fp.Sig != "4:64+0:0:1460:mss*10,6:mss,sok,ts,nop,ws:df,id+:0" {
		t.Errorf("Sig = %q", fp.Sig)
	}
	if fp.MTU != 1500 {
		t.Errorf("MTU = %d, want 1500", fp.MTU)
	}
}

// 测试空输入、过短数据、非 TCP 协议与非法标志组合均返回 nil。
func TestAnalyzeTCPEmptyAndErrors(t *testing.T) {
	if fp, err := AnalyzeTCPIPv4(nil); fp != nil || err != nil {
		t.Errorf("empty v4: fp=%v err=%v, want nil/nil", fp, err)
	}
	if fp, err := AnalyzeTCPIPv6(nil); fp != nil || err != nil {
		t.Errorf("empty v6: fp=%v err=%v, want nil/nil", fp, err)
	}
	// 过短数据
	if fp, _ := AnalyzeTCPIPv4([]byte{0, 1, 2}); fp != nil {
		t.Errorf("short: fp=%v, want nil", fp)
	}
	// 非 TCP 协议
	udp := buildIPv4(5, 0, 0, 0, 0, 64, 17, nil)
	if fp, _ := AnalyzeTCPIPv4(udp); fp != nil {
		t.Errorf("udp: fp=%v, want nil", fp)
	}
	// 非法标志组合（SYN+FIN）
	tcp := buildTCP(1, 2, 0, 0, tcpFlagSYN|tcpFlagFIN, 100, nil, nil)
	if fp, _ := AnalyzeTCPIPv4(buildIPv4(5, 0, 0, 0, 0, 64, ipProtoTCP, tcp)); fp != nil {
		t.Errorf("syn|fin: fp=%v, want nil", fp)
	}
}

// 测试 IPv6 SYN 与 SYN-ACK（服务端方向）解析。
func TestAnalyzeTCPIPv6AndResponse(t *testing.T) {
	// IPv6 SYN：无匹配签名 → OS 为空但 sig/mtu 仍填充
	opts := tcpOptBytes(tcpOptMSS, 0x05, 0xa0)
	opts = append(opts, tcpOptBytes(tcpOptSOK)...)
	opts = append(opts, tcpOptBytes(tcpOptNOP)...)
	opts = append(opts, tcpOptBytes(tcpOptNOP)...)
	tcp := buildTCP(12345, 80, 1, 0, tcpFlagSYN, 2880, opts, nil)
	fp, err := AnalyzeTCPIPv6(buildIPv6(0, 0, ipProtoTCP, 64, tcp))
	if err != nil {
		t.Fatalf("AnalyzeTCPIPv6: %v", err)
	}
	if fp == nil {
		t.Fatal("nil v6 fingerprint")
	}
	if fp.Sig == "" {
		t.Error("v6 Sig is empty")
	}
	if fp.MTU != 1488 {
		t.Errorf("v6 MTU = %d, want 1488", fp.MTU)
	}

	// SYN-ACK → 服务端方向（tcpResponse 分支）
	tcp = buildTCP(80, 12345, 1, 1, tcpFlagSYN|tcpFlagACK, 14600, nil, nil)
	fp, err = AnalyzeTCPIPv4(buildIPv4(5, 0, 0x1234, 0x40, 0, 64, ipProtoTCP, tcp))
	if err != nil {
		t.Fatalf("AnalyzeTCPIPv4 synack: %v", err)
	}
	if fp == nil {
		t.Fatal("nil synack fingerprint")
	}
	if fp.Sig == "" {
		t.Error("synack Sig is empty")
	}
}

// 测试 HTTP 请求精确命中已知签名。
func TestAnalyzeHTTPRequestMatch(t *testing.T) {
	// 精确匹配 p0f.fp 中 Firefox 2.x 签名（含全部头值与顺序）→ 总距离 0
	raw := []byte("GET / HTTP/1.1\r\n" +
		"Host: example.com\r\n" +
		"User-Agent: Mozilla/5.0 (X11; Linux x86_64; rv:115.0) Gecko/20100101 Firefox/115.0\r\n" +
		"Accept: ,*/*;q=\r\n" +
		"Accept-Language: en-US,en;q=0.5\r\n" +
		"Accept-Encoding: gzip,deflate\r\n" +
		"Accept-Charset: utf-8;q=0.7,*;q=0.7\r\n" +
		"Keep-Alive: 300\r\n" +
		"Connection: keep-alive\r\n\r\n")
	fp, err := AnalyzeHTTPRequest(raw)
	if err != nil {
		t.Fatalf("AnalyzeHTTPRequest: %v", err)
	}
	if fp == nil {
		t.Fatal("nil request fingerprint")
	}
	if fp.Browser != "Firefox 2.x" {
		t.Errorf("Browser = %q, want Firefox 2.x", fp.Browser)
	}
	if fp.Quality != 1.0 {
		t.Errorf("Quality = %v, want 1.0", fp.Quality)
	}
	if fp.Language != "English" {
		t.Errorf("Language = %q, want English", fp.Language)
	}
}

// 测试 HTTP 请求解析成功但未命中任何签名。
func TestAnalyzeHTTPRequestNoMatch(t *testing.T) {
	// 大量未知头 → 所有签名头距离均超上限 → 解析成功但未命中
	var sb strings.Builder
	sb.WriteString("GET / HTTP/1.1\r\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&sb, "X-%d: %d\r\n", i, i)
	}
	sb.WriteString("\r\n")
	fp, err := AnalyzeHTTPRequest([]byte(sb.String()))
	if err != nil {
		t.Fatalf("AnalyzeHTTPRequest: %v", err)
	}
	if fp == nil {
		t.Fatal("nil request fingerprint (parse succeeded)")
	}
	if fp.Browser != "" || fp.Quality != 0 {
		t.Errorf("Browser=%q Quality=%v, want empty/0", fp.Browser, fp.Quality)
	}
}

// 测试 HTTP 响应命中已知服务端签名。
func TestAnalyzeHTTPResponseMatch(t *testing.T) {
	raw := []byte("HTTP/1.1 200 OK\r\n" +
		"Server: nginx/1.18.0\r\n" +
		"Date: Mon, 01 Jan 2024 00:00:00 GMT\r\n" +
		"Content-Type: text/html\r\n" +
		"Connection: keep-alive\r\n" +
		"Keep-Alive: timeout\r\n" +
		"Accept-Ranges: bytes\r\n\r\n")
	fp, err := AnalyzeHTTPResponse(raw)
	if err != nil {
		t.Fatalf("AnalyzeHTTPResponse: %v", err)
	}
	if fp == nil {
		t.Fatal("nil response fingerprint")
	}
	if fp.Server != "nginx 1.x" {
		t.Errorf("Server = %q, want nginx 1.x", fp.Server)
	}
	if fp.Quality != 1.0 {
		t.Errorf("Quality = %v, want 1.0", fp.Quality)
	}
}

// 测试 HTTP 空输入与解析失败均返回 nil。
func TestAnalyzeHTTPEmptyAndErrors(t *testing.T) {
	if fp, err := AnalyzeHTTPRequest(nil); fp != nil || err != nil {
		t.Errorf("empty request: fp=%v err=%v, want nil/nil", fp, err)
	}
	if fp, err := AnalyzeHTTPResponse(nil); fp != nil || err != nil {
		t.Errorf("empty response: fp=%v err=%v, want nil/nil", fp, err)
	}
	// 解析失败 → nil
	if fp, _ := AnalyzeHTTPRequest([]byte("GET / HTTP/1.1\r\nHost: x")); fp != nil {
		t.Errorf("incomplete request: fp=%v, want nil", fp)
	}
	if fp, _ := AnalyzeHTTPResponse([]byte{0xff, 0xfe}); fp != nil {
		t.Errorf("invalid utf8 response: fp=%v, want nil", fp)
	}
}

// 测试 TCP 指纹的 JSON 字段名与取值。
func TestTCPFingerprintJSON(t *testing.T) {
	fp, err := AnalyzeTCPIPv4(linuxSYNPacket())
	if err != nil || fp == nil {
		t.Fatalf("AnalyzeTCPIPv4: fp=%v err=%v", fp, err)
	}
	data, err := json.Marshal(fp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"os", "os_quality", "sig", "mtu"} {
		if _, ok := m[key]; !ok {
			t.Errorf("JSON missing key %q: %s", key, data)
		}
	}
	if m["os"] != "Linux 3.1-3.10" {
		t.Errorf("os = %v", m["os"])
	}
	if m["mtu"] != float64(1500) {
		t.Errorf("mtu = %v", m["mtu"])
	}
}

// 测试 HTTP 指纹的 JSON 字段名与取值。
func TestHTTPFingerprintJSON(t *testing.T) {
	raw := []byte("HTTP/1.1 200 OK\r\n" +
		"Server: nginx/1.18.0\r\n" +
		"Date: x\r\n" +
		"Content-Type: text/html\r\n" +
		"Connection: keep-alive\r\n" +
		"Keep-Alive: timeout\r\n" +
		"Accept-Ranges: bytes\r\n\r\n")
	fp, err := AnalyzeHTTPResponse(raw)
	if err != nil || fp == nil {
		t.Fatalf("AnalyzeHTTPResponse: fp=%v err=%v", fp, err)
	}
	data, err := json.Marshal(fp)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, key := range []string{"browser", "server", "language", "quality"} {
		if _, ok := m[key]; !ok {
			t.Errorf("JSON missing key %q: %s", key, data)
		}
	}
	if m["server"] != "nginx 1.x" {
		t.Errorf("server = %v", m["server"])
	}
}

// TestAnalyzeHTTPLowercaseHeaders 验证头名大小写不敏感：全小写头名与规范大小写命中同一签名。
func TestAnalyzeHTTPLowercaseHeaders(t *testing.T) {
	req := []byte("GET / HTTP/1.1\r\n" +
		"host: example.com\r\n" +
		"user-agent: Mozilla/5.0 (X11; Linux x86_64; rv:109.0) Gecko/20100101 Firefox/115.0\r\n" +
		"accept-language: en-US,en;q=0.5\r\n" +
		"accept: text/html\r\n" +
		"connection: keep-alive\r\n\r\n")
	fp, err := AnalyzeHTTPRequest(req)
	if err != nil || fp == nil {
		t.Fatalf("AnalyzeHTTPRequest: fp=%v err=%v", fp, err)
	}
	if fp.Browser != "Firefox 115 or newer" || fp.Quality != 0.95 {
		t.Errorf("request lowercase: Browser=%q Quality=%v, want Firefox 115 or newer/0.95", fp.Browser, fp.Quality)
	}
	if fp.Language != "English" {
		t.Errorf("Language = %q, want English", fp.Language)
	}

	rsp := []byte("HTTP/1.1 200 OK\r\n" +
		"server: nginx/1.18.0\r\n" +
		"date: Mon, 01 Jan 2024 00:00:00 GMT\r\n" +
		"content-type: text/html\r\n" +
		"connection: keep-alive\r\n" +
		"keep-alive: timeout\r\n" +
		"accept-ranges: bytes\r\n\r\n")
	fp, err = AnalyzeHTTPResponse(rsp)
	if err != nil || fp == nil {
		t.Fatalf("AnalyzeHTTPResponse: fp=%v err=%v", fp, err)
	}
	if fp.Server != "nginx 1.x" || fp.Quality != 1.0 {
		t.Errorf("response lowercase: Server=%q Quality=%v, want nginx 1.x/1.0", fp.Server, fp.Quality)
	}
}

// TestAnalyzeHTTPMissingDiscriminatingHeader 验证缺少 User-Agent / Server 头时不做身份识别。
func TestAnalyzeHTTPMissingDiscriminatingHeader(t *testing.T) {
	req := []byte("GET / HTTP/1.1\r\n" +
		"Host: example.com\r\n" +
		"Accept-Language: en-US,en;q=0.9\r\n" +
		"Accept: */*\r\n" +
		"Connection: keep-alive\r\n\r\n")
	fp, err := AnalyzeHTTPRequest(req)
	if err != nil || fp == nil {
		t.Fatalf("AnalyzeHTTPRequest: fp=%v err=%v", fp, err)
	}
	if fp.Browser != "" || fp.Quality != 0 {
		t.Errorf("request without UA: Browser=%q Quality=%v, want empty/0", fp.Browser, fp.Quality)
	}
	if fp.Language != "English" {
		t.Errorf("Language = %q, want English", fp.Language)
	}

	rsp := []byte("HTTP/1.1 200 OK\r\n" +
		"content-type: text/html\r\n" +
		"vary: accept-encoding\r\n" +
		"x-request-id: abc\r\n" +
		"date: Mon, 01 Jan 2024 00:00:00 GMT\r\n\r\n")
	fp, err = AnalyzeHTTPResponse(rsp)
	if err != nil || fp == nil {
		t.Fatalf("AnalyzeHTTPResponse: fp=%v err=%v", fp, err)
	}
	if fp.Server != "" || fp.Quality != 0 {
		t.Errorf("response without Server: Server=%q Quality=%v, want empty/0", fp.Server, fp.Quality)
	}
}

// TestAnalyzeHTTPModernSignatures 验证 p0f.local.fp 中现代浏览器与服务端签名的识别结果。
func TestAnalyzeHTTPModernSignatures(t *testing.T) {
	chromeUA := "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
	edgeUA := chromeUA + " Edg/120.0.0.0"
	safariUA := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Safari/605.1.15"

	reqCases := []struct {
		name    string
		raw     string
		browser string
	}{
		{
			name: "edge",
			raw: "GET / HTTP/1.1\r\n" +
				"Host: example.com\r\n" +
				"Connection: keep-alive\r\n" +
				"Upgrade-Insecure-Requests: 1\r\n" +
				"User-Agent: " + edgeUA + "\r\n" +
				"Accept: text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8\r\n" +
				"Accept-Encoding: gzip, deflate, br\r\n" +
				"Accept-Language: zh-CN,zh;q=0.9\r\n\r\n",
			browser: "Edge 90 or newer",
		},
		{
			name: "chrome",
			raw: "GET / HTTP/1.1\r\n" +
				"Host: example.com\r\n" +
				"Connection: keep-alive\r\n" +
				"Upgrade-Insecure-Requests: 1\r\n" +
				"User-Agent: " + chromeUA + "\r\n" +
				"Accept: text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8\r\n" +
				"Accept-Encoding: gzip, deflate, br\r\n" +
				"Accept-Language: zh-CN,zh;q=0.9\r\n\r\n",
			browser: "Chrome 11 or newer",
		},
		{
			name: "safari",
			raw: "GET / HTTP/1.1\r\n" +
				"Host: example.com\r\n" +
				"Accept-Language: zh-CN,zh-Hans;q=0.9\r\n" +
				"Accept-Encoding: gzip, deflate, br\r\n" +
				"Connection: keep-alive\r\n" +
				"Upgrade-Insecure-Requests: 1\r\n" +
				"Accept: text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8\r\n" +
				"Sec-Fetch-Site: none\r\n" +
				"Sec-Fetch-Mode: navigate\r\n" +
				"Sec-Fetch-User: ?1\r\n" +
				"Sec-Fetch-Dest: document\r\n" +
				"User-Agent: " + safariUA + "\r\n\r\n",
			browser: "Safari 15 or newer",
		},
	}
	for _, tc := range reqCases {
		fp, err := AnalyzeHTTPRequest([]byte(tc.raw))
		if err != nil || fp == nil {
			t.Fatalf("%s: fp=%v err=%v", tc.name, fp, err)
		}
		if fp.Browser != tc.browser {
			t.Errorf("%s: Browser=%q, want %q", tc.name, fp.Browser, tc.browser)
		}
		if fp.Quality != 1.0 {
			t.Errorf("%s: Quality=%v, want 1.0", tc.name, fp.Quality)
		}
	}

	rspCases := []struct {
		name   string
		raw    string
		server string
	}{
		{
			name: "caddy",
			raw: "HTTP/1.1 200 OK\r\n" +
				"Accept-Ranges: bytes\r\n" +
				"Content-Type: text/html; charset=utf-8\r\n" +
				"Server: Caddy\r\n" +
				"Vary: Accept-Encoding\r\n" +
				"Date: Mon, 01 Jan 2024 00:00:00 GMT\r\n" +
				"Content-Length: 11\r\n" +
				"Connection: close\r\n\r\n",
			server: "Caddy 2.x",
		},
		{
			name: "openresty",
			raw: "HTTP/1.1 200 OK\r\n" +
				"Server: openresty/1.21.4.1\r\n" +
				"Date: Mon, 01 Jan 2024 00:00:00 GMT\r\n" +
				"Content-Type: text/html\r\n" +
				"Content-Length: 10\r\n" +
				"Connection: keep-alive\r\n" +
				"Keep-Alive: timeout=10\r\n" +
				"Accept-Ranges: bytes\r\n\r\n",
			server: "OpenResty 1.x",
		},
		{
			name: "nginx without version",
			raw: "HTTP/1.1 200 OK\r\n" +
				"Server: nginx\r\n" +
				"Date: Mon, 01 Jan 2024 00:00:00 GMT\r\n" +
				"Content-Type: text/html\r\n" +
				"Content-Length: 10\r\n" +
				"Connection: keep-alive\r\n" +
				"Keep-Alive: timeout=10\r\n" +
				"Accept-Ranges: bytes\r\n\r\n",
			server: "nginx 1.x",
		},
	}
	for _, tc := range rspCases {
		fp, err := AnalyzeHTTPResponse([]byte(tc.raw))
		if err != nil || fp == nil {
			t.Fatalf("%s: fp=%v err=%v", tc.name, fp, err)
		}
		if fp.Server != tc.server {
			t.Errorf("%s: Server=%q, want %q", tc.name, fp.Server, tc.server)
		}
		if fp.Quality != 1.0 {
			t.Errorf("%s: Quality=%v, want 1.0", tc.name, fp.Quality)
		}
	}
}
