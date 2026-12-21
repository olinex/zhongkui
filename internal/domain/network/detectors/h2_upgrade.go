// h2_upgrade.go 实现 h2c 的 HTTP/1.1 Upgrade 入口的识别与解析：识别带 Upgrade: h2c 的请求、
// 提取 stream 1 所需的请求信息、判定 101 Switching Protocols，以及不消费字节的头部块窥探。
// 升级交换的消费与 stream 1 的建立由 h2Conn 的方法承载（见 h2.go）。
//
// 与 prior-knowledge（连接一上来就是 PRI 前言）不同，Upgrade 形态的连接开头是普通的
// HTTP/1.1 请求与 101 响应；只有确认 101 之后才消费数据，保证服务端拒绝升级时能完整
// 回退到 HTTP/1 探测器。
package detectors

import (
	"bufio"
	"bytes"
	"net/http"
	"strings"
)

const (
	// h2UpgradeMaxHeaderBytes 限制升级请求与 101 响应的头部长度，超过即视为非 h2c 升级。
	h2UpgradeMaxHeaderBytes = 64 << 10
	// h2UpgradeScheme 是 h2c 升级后请求使用的 scheme。
	h2UpgradeScheme = "http"
)

// h2UpgradeRequest 是从 HTTP/1.1 升级请求中提取出的 stream 1 请求信息。
type h2UpgradeRequest struct {
	// headerLen 请求头字节长度（含结尾空行）
	headerLen int
	// contentLength 请求体长度；小于 0 表示长度未知（chunked），不支持升级
	contentLength int64
	// method 请求方法，映射为 :method
	method string
	// authority 请求权威（Host 头），映射为 :authority
	authority string
	// path 请求目标（含查询串），映射为 :path
	path string
	// headers 去掉连接级字段后的有序请求头
	headers []H2Header
}

// h2MatchUpgradeRequest 判断 peek 是否为 h2c 的 HTTP/1.1 升级请求。
//
// 头部完整时严格校验 Connection 含 upgrade、Upgrade 含 h2c；
// 头部跨段尚未收全时，只要已出现连接级升级头就先行命中，避免被 HTTP/1 探测器
// 抢先粘住导致整条 h2c 连接无法识别。真正的合法性由 consumeUpgrade 复核。
func h2MatchUpgradeRequest(peek []byte) bool {
	lineEnd := bytes.Index(peek, []byte("\r\n"))
	if lineEnd <= 0 || !h2IsUpgradeRequestLine(peek[:lineEnd]) {
		return false
	}
	headEnd := bytes.Index(peek, []byte("\r\n\r\n"))
	if headEnd < 0 {
		lower := bytes.ToLower(peek)
		return bytes.Contains(lower, []byte("connection:")) &&
			bytes.Contains(lower, []byte("upgrade: h2c"))
	}
	hasConnection, hasUpgrade := h2UpgradeHeaderTokens(peek[lineEnd+2 : headEnd+2])
	return hasConnection && hasUpgrade
}

// h2IsUpgradeRequestLine 判断首行是否形如「METHOD target HTTP/1.1」。
func h2IsUpgradeRequestLine(line []byte) bool {
	fields := strings.SplitN(string(line), " ", 3)
	if len(fields) != 3 {
		return false
	}
	switch fields[0] {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete,
		http.MethodHead, http.MethodOptions, http.MethodPatch, http.MethodTrace:
	default:
		return false
	}
	return strings.TrimRight(fields[2], "\r\n") == HttpVersion11
}

// h2UpgradeHeaderTokens 解析头部块中的 Connection / Upgrade 连接级升级标记。
func h2UpgradeHeaderTokens(block []byte) (hasConnection, hasUpgrade bool) {
	for _, line := range bytes.Split(block, []byte("\r\n")) {
		colon := bytes.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(string(line[:colon])))
		value := string(line[colon+1:])
		switch name {
		case "connection":
			hasConnection = hasConnection || h2HasHeaderToken(value, "upgrade")
		case "upgrade":
			hasUpgrade = hasUpgrade || h2HasHeaderToken(value, "h2c")
		}
	}
	return
}

// h2HasHeaderToken 判断逗号分隔的头部取值中是否包含指定 token（大小写不敏感）。
func h2HasHeaderToken(value, token string) bool {
	for _, part := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}

// h2PeekBuffered 返回 bufio 中已经到达但尚未消费的全部字节，不阻塞读取。
func h2PeekBuffered(reader *bufio.Reader) []byte {
	buffered := reader.Buffered()
	if buffered <= 0 {
		return nil
	}
	peeked, _ := reader.Peek(buffered)
	return peeked
}

// h2PeekHeaderBlock 窥探一个完整的 HTTP 头部块（含结尾空行），不消费字节。
// 尚未收全时返回 (nil, nil)；超过长度上限仍无结尾空行时按协议不匹配处理。
func h2PeekHeaderBlock(reader *bufio.Reader) ([]byte, error) {
	data := h2PeekBuffered(reader)
	if len(data) == 0 {
		return nil, nil
	}
	if end := bytes.Index(data, []byte("\r\n\r\n")); end >= 0 {
		return data[:end+4], nil
	}
	if len(data) > h2UpgradeMaxHeaderBytes {
		return nil, ErrProtocolMismatch
	}
	return nil, nil
}

// h2ParseUpgradeRequest 解析升级请求头块，返回 stream 1 所需的请求信息。
// ok 为 false 表示这不是一次合法的 h2c 升级请求。
func h2ParseUpgradeRequest(raw []byte) (info *h2UpgradeRequest, ok bool, err error) {
	request, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(raw)))
	if err != nil {
		return nil, false, nil
	}
	hasConnection, hasUpgrade := h2UpgradeHeaderTokens(raw)
	if !hasConnection || !hasUpgrade || request.URL == nil {
		return nil, false, nil
	}
	if request.ContentLength < 0 {
		// 升级请求体为 chunked：不支持在升级路径内解析，交由 HTTP/1 处理
		return nil, false, nil
	}
	return &h2UpgradeRequest{
		headerLen:     len(raw),
		contentLength: request.ContentLength,
		method:        request.Method,
		authority:     request.Host,
		path:          request.URL.RequestURI(),
		headers:       h2UpgradeRequestHeaders(raw),
	}, true, nil
}

// h2UpgradeRequestHeaders 按原始顺序提取升级请求的头字段，剔除连接级字段：
// Host 映射为 :authority，Connection / Upgrade / HTTP2-Settings 只服务于升级本身。
func h2UpgradeRequestHeaders(raw []byte) []H2Header {
	lines := bytes.Split(raw, []byte("\r\n"))
	headers := make([]H2Header, 0, len(lines))
	for i, line := range lines {
		if i == 0 {
			continue
		}
		colon := bytes.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(string(line[:colon])))
		switch name {
		case "host", "connection", "upgrade", "http2-settings":
			continue
		}
		headers = append(headers, H2Header{
			Name:  name,
			Value: strings.TrimSpace(string(line[colon+1:])),
		})
	}
	return headers
}

// h2IsSwitchingProtocols 判断响应头块是否为 101 Switching Protocols。
func h2IsSwitchingProtocols(raw []byte) bool {
	lineEnd := bytes.Index(raw, []byte("\r\n"))
	if lineEnd < 0 {
		return false
	}
	fields := strings.SplitN(string(raw[:lineEnd]), " ", 3)
	if len(fields) < 2 {
		return false
	}
	if fields[0] != HttpVersion11 && fields[0] != HttpVersion10 {
		return false
	}
	return fields[1] == "101"
}
