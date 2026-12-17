// 本文件用合成 TCP 会话 pcap 覆盖组包器（TCP 重组 + HTTP 检测）的场景化行为：
// 每个场景构造一条（或两条）会话，写出 pcap 后经 Router 流水线收集 HttpTransport，
// 断言产出条数与关键字段，作为真实语料之外的确定性回归基线。
package tcp

import (
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopacket/gopacket/layers"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errgroupx"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// syntheticHTTPTimeout 是合成场景经 Router 流水线运行的超时上限。
const syntheticHTTPTimeout = 60 * time.Second

// runSyntheticHTTP 写出单个会话的 pcap，并返回流水线产出的 HttpTransport。
func runSyntheticHTTP(t *testing.T, b *pcapSessionBuilder) []*network.HttpTransport {
	t.Helper()
	return runSyntheticHTTPMulti(t, b)
}

// runSyntheticHTTPMulti 把每个会话各写一个 pcap 文件，一起送进同一个 Router 流水线，
// 返回按到达顺序收集到的 HttpTransport（IPv4/IPv6 由会话的链路描述决定，不支持混用）。
func runSyntheticHTTPMulti(t *testing.T, builders ...*pcapSessionBuilder) []*network.HttpTransport {
	t.Helper()
	if len(builders) == 0 {
		t.Fatal("合成场景至少需要一个会话构造器")
	}
	ipv6 := builders[0].link.IPv6
	dir := t.TempDir()
	paths := make([]string, 0, len(builders))
	for i, b := range builders {
		if b.link.IPv6 != ipv6 {
			t.Fatalf("同一 Router 内不支持混合 IPv4/IPv6 会话")
		}
		path := filepath.Join(dir, fmt.Sprintf("synthetic_%02d.pcap", i))
		b.write(t, path)
		paths = append(paths, path)
	}

	ctx, cancel := context.WithTimeout(context.Background(), syntheticHTTPTimeout)
	defer cancel()

	var (
		transports []*network.HttpTransport
		err        error
	)
	if ipv6 {
		transports, err = collectHTTPTransports[*network.PacketIPv6TCP](ctx, paths...)
	} else {
		transports, err = collectHTTPTransports[*network.PacketIPv4TCP](ctx, paths...)
	}
	if err != nil {
		t.Fatalf("合成场景流水线运行失败: %v", err)
	}
	return transports
}

// collectHTTPTransports 让若干 pcap 文件依次进入同一个 Router 流水线，
// 只收集其中的 HttpTransport 产出（dstChan 里还包含 NetworkStack 帧记录等其它对象）。
// 与 extractApplications 一致地使用临时 SessionID，避免与其他用例共享全局会话标识。
func collectHTTPTransports[P TCPPacket](ctx context.Context, paths ...string) ([]*network.HttpTransport, error) {
	origSessionID := SessionID
	SessionID = serializer.NewHexUUIDv4()
	defer func() { SessionID = origSessionID }()

	logger, err := logging.NewDefaultLogger()
	if err != nil {
		return nil, errors.WithStack(err)
	}

	srcChan := make(chan P, 100)
	dstChan := make(chan any, 1024)

	wg, ctx := errgroupx.WithContext(ctx)

	var (
		transports []*network.HttpTransport
		mu         sync.Mutex
	)

	wg.Go(func() error {
		defer close(srcChan)
		for _, path := range paths {
			if err := extractPackets(ctx, path, srcChan); err != nil {
				return errors.WithStack(err)
			}
		}
		return nil
	})

	wg.Go(func() error {
		defer close(dstChan)
		router := NewRouter[P](100, 100, time.Second)
		return router.Run(ctx, logger, srcChan, dstChan)
	})

	wg.Go(func() error {
		for {
			select {
			case <-ctx.Done():
				return nil
			case app, ok := <-dstChan:
				if !ok {
					return nil
				}
				transport, isTransport := app.(*network.HttpTransport)
				if !isTransport {
					continue
				}
				mu.Lock()
				transports = append(transports, transport)
				mu.Unlock()
			}
		}
	})

	if err := wg.Wait(); err != nil {
		return nil, errors.WithStack(err)
	}
	return transports, nil
}

// httpReq 构造一个 HTTP/1.1 请求（origin-form，Host 固定为 example.com）。
func httpReq(method, uri string, headers ...[2]string) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "%s %s HTTP/1.1\r\n", method, uri)
	buf.WriteString("Host: example.com\r\n")
	for _, header := range headers {
		fmt.Fprintf(&buf, "%s: %s\r\n", header[0], header[1])
	}
	buf.WriteString("\r\n")
	return buf.Bytes()
}

// httpResp 构造一个无响应体的 HTTP/1.1 响应（Content-Length: 0）。
func httpResp(status int, headers ...[2]string) []byte {
	var buf bytes.Buffer
	fmt.Fprintf(&buf, "HTTP/1.1 %d %s\r\n", status, http.StatusText(status))
	buf.WriteString("Content-Length: 0\r\n")
	for _, header := range headers {
		fmt.Fprintf(&buf, "%s: %s\r\n", header[0], header[1])
	}
	buf.WriteString("\r\n")
	return buf.Bytes()
}

// httpRespBody 构造一个带响应体的 HTTP/1.1 200 响应，Content-Length 自动补齐。
func httpRespBody(body string, headers ...[2]string) []byte {
	var buf bytes.Buffer
	buf.WriteString("HTTP/1.1 200 OK\r\n")
	fmt.Fprintf(&buf, "Content-Length: %d\r\n", len(body))
	for _, header := range headers {
		fmt.Fprintf(&buf, "%s: %s\r\n", header[0], header[1])
	}
	buf.WriteString("\r\n")
	buf.WriteString(body)
	return buf.Bytes()
}

// joinBytes 按顺序拼接多段字节，用于把多条消息塞进同一个 TCP 段。
func joinBytes(parts ...[]byte) []byte {
	return bytes.Join(parts, nil)
}

// splitBytes 把数据按 size 切成若干段（最后一段可能更短）。
func splitBytes(data []byte, size int) [][]byte {
	if size <= 0 || len(data) == 0 {
		return [][]byte{data}
	}
	parts := make([][]byte, 0, len(data)/size+1)
	for len(data) > 0 {
		n := size
		if n > len(data) {
			n = len(data)
		}
		parts = append(parts, data[:n])
		data = data[n:]
	}
	return parts
}

// httpWant 描述一条期望的 HttpTransport 的关键字段，为空表示不校验。
type httpWant struct {
	Method     string
	URL        string
	Path       string
	ServerPort layers.TCPPort
	IPVersion  layers.IPProtocol
	// RspBody 非空时校验响应体明文完全相等
	RspBody string
	// rspBodyLen 大于 0 时校验响应体字节长度
	rspBodyLen int
	// rspBodyEmpty 为 true 时校验响应体为空
	rspBodyEmpty bool
}

// summarizeTransports 输出产出的 Method+URL 等摘要，便于断言失败时排查。
func summarizeTransports(transports []*network.HttpTransport) string {
	if len(transports) == 0 {
		return "  (无产出)"
	}
	var buf strings.Builder
	for i, transport := range transports {
		fmt.Fprintf(
			&buf,
			"  #%d %s %s path=%q bodyLen=%d serverPort=%d ipVersion=%d\n",
			i,
			transport.Method,
			transport.URL,
			transport.Path,
			len(transport.RspBody.Key()),
			transport.ServerPort,
			transport.IPVersion,
		)
	}
	return buf.String()
}

// assertHTTPTransports 断言产出条数与每条的 Method/URL/Path/端口/IP 版本/响应体。
func assertHTTPTransports(t *testing.T, got []*network.HttpTransport, wants ...httpWant) {
	t.Helper()
	if len(got) != len(wants) {
		t.Fatalf("HTTP 产出条数不符: got=%d want=%d\n实际产出:\n%s", len(got), len(wants), summarizeTransports(got))
	}
	for i, want := range wants {
		actual := got[i]
		if want.Method != "" && actual.Method != models.HTTPMethod(want.Method) {
			t.Errorf("#%d Method 不符: got=%q want=%q\n实际产出:\n%s", i, actual.Method, want.Method, summarizeTransports(got))
		}
		if want.URL != "" && actual.URL != want.URL {
			t.Errorf("#%d URL 不符: got=%q want=%q\n实际产出:\n%s", i, actual.URL, want.URL, summarizeTransports(got))
		}
		if want.Path != "" && actual.Path != want.Path {
			t.Errorf("#%d Path 不符: got=%q want=%q\n实际产出:\n%s", i, actual.Path, want.Path, summarizeTransports(got))
		}
		if want.ServerPort != 0 && actual.ServerPort != want.ServerPort {
			t.Errorf("#%d ServerPort 不符: got=%d want=%d\n实际产出:\n%s", i, actual.ServerPort, want.ServerPort, summarizeTransports(got))
		}
		if want.IPVersion != 0 && actual.IPVersion != want.IPVersion {
			t.Errorf("#%d IPVersion 不符: got=%d want=%d\n实际产出:\n%s", i, actual.IPVersion, want.IPVersion, summarizeTransports(got))
		}
		if want.RspBody != "" && actual.RspBody.Key() != want.RspBody {
			t.Errorf("#%d 响应体不符: got=%q want=%q\n实际产出:\n%s", i, actual.RspBody.Key(), want.RspBody, summarizeTransports(got))
		}
		if want.rspBodyLen > 0 && len(actual.RspBody.Key()) != want.rspBodyLen {
			t.Errorf("#%d 响应体长度不符: got=%d want=%d\n实际产出:\n%s", i, len(actual.RspBody.Key()), want.rspBodyLen, summarizeTransports(got))
		}
		if want.rspBodyEmpty && actual.RspBody.Key() != "" {
			t.Errorf("#%d 响应体应为空: got=%q\n实际产出:\n%s", i, actual.RspBody.Key(), summarizeTransports(got))
		}
	}
}

// assertHTTPURLSet 断言产出条数，并校验 URL 集合（并发流场景下产出顺序不稳定）。
func assertHTTPURLSet(t *testing.T, got []*network.HttpTransport, urls ...string) {
	t.Helper()
	if len(got) != len(urls) {
		t.Fatalf("HTTP 产出条数不符: got=%d want=%d\n实际产出:\n%s", len(got), len(urls), summarizeTransports(got))
	}
	remaining := make(map[string]int, len(urls))
	for _, url := range urls {
		remaining[url]++
	}
	for _, transport := range got {
		if remaining[transport.URL] == 0 {
			t.Errorf("产出了未预期的 URL: %q\n实际产出:\n%s", transport.URL, summarizeTransports(got))
			continue
		}
		remaining[transport.URL]--
	}
	for url, count := range remaining {
		if count > 0 {
			t.Errorf("缺少 URL: %q\n实际产出:\n%s", url, summarizeTransports(got))
		}
	}
}

// TestReassemblySyntheticScenarios 覆盖组包器在合成 TCP 会话上的场景化行为。
func TestReassemblySyntheticScenarios(t *testing.T) {
	t.Run("keepalive_3tx", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()
		for _, path := range []string{"/a", "/b", "/c"} {
			b.send(true, httpReq(http.MethodGet, path, [2]string{"User-Agent", "synthetic/1.0"}))
			b.send(false, httpRespBody("ok"+path, [2]string{"Content-Type", "text/plain"}))
		}
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/a", Path: "/a", RspBody: "ok/a"},
			httpWant{Method: http.MethodGet, URL: "/b", Path: "/b", RspBody: "ok/b"},
			httpWant{Method: http.MethodGet, URL: "/c", Path: "/c", RspBody: "ok/c"},
		)
	})

	t.Run("pipelined_2req_in_one_segment", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()
		b.send(true, joinBytes(
			httpReq(http.MethodGet, "/pipe/1"),
			httpReq(http.MethodGet, "/pipe/2"),
		))
		b.send(false, joinBytes(
			httpRespBody("one"),
			httpRespBody("two"),
		))
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/pipe/1", RspBody: "one"},
			httpWant{Method: http.MethodGet, URL: "/pipe/2", RspBody: "two"},
		)
	})

	t.Run("header_split_across_3_segments", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()
		request := httpReq(http.MethodGet, "/split", [2]string{"User-Agent", "synthetic/1.0"})
		for _, part := range splitBytes(request, (len(request)+2)/3) {
			b.send(true, part)
		}
		response := httpRespBody("split-body")
		for _, part := range splitBytes(response, (len(response)+1)/2) {
			b.send(false, part)
		}
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/split", Path: "/split", RspBody: "split-body"},
		)
	})

	t.Run("large_response_40kb", func(t *testing.T) {
		body := bytes.Repeat([]byte("0123456789abcdef"), 40960/16)
		response := httpRespBody(string(body), [2]string{"Content-Type", "application/octet-stream"})

		b := newPcapSession(pcapLinkSpec{}).handshake()
		b.send(true, httpReq(http.MethodGet, "/large"))
		for _, part := range splitBytes(response, 1420) {
			b.send(false, part)
		}
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/large", rspBodyLen: 40960},
		)
	})

	t.Run("out_of_order", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()

		request := httpReq(http.MethodGet, "/ooo", [2]string{"User-Agent", "synthetic/1.0"})
		half := len(request) / 2
		firstRequest, secondRequest := request[:half], request[half:]
		clientBase := b.clientISN() + 1
		// 先发后半（显式序号），再发前半；sendAt 已推进本方向期望序号，故前半也必须显式指定序号
		b.sendAt(true, clientBase+uint32(len(firstRequest)), secondRequest)
		b.sendAt(true, clientBase, firstRequest)

		response := httpRespBody("out-of-order-body")
		half = len(response) / 2
		firstResponse, secondResponse := response[:half], response[half:]
		serverBase := b.serverISN() + 1
		b.sendAt(false, serverBase+uint32(len(firstResponse)), secondResponse)
		b.sendAt(false, serverBase, firstResponse)
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/ooo", RspBody: "out-of-order-body"},
		)
	})

	t.Run("retransmission", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()

		request := httpReq(http.MethodGet, "/retrans")
		clientSeq := b.clientISN() + 1
		b.sendAt(true, clientSeq, request)
		b.sendAt(true, clientSeq, request)

		response := httpRespBody("retrans-body")
		serverSeq := b.serverISN() + 1
		b.sendAt(false, serverSeq, response)
		b.sendAt(false, serverSeq, response)
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/retrans", RspBody: "retrans-body"},
		)
	})

	// 该场景构造「前缀重复 + 尾部新增」的重叠重传：先发 request[:100]，
	// 再从流偏移 50 发送 request[50:]，其前 50 字节与已收数据重叠、其余为新数据。
	// 组包器应丢弃已收前缀、仅把新增尾部拼接进流，请求才完整可解析。
	t.Run("overlap_duplicate_prefix", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()
		request := httpReq(http.MethodGet, "/overlap",
			[2]string{"User-Agent", strings.Repeat("u", 60)},
			[2]string{"Accept", strings.Repeat("a", 40)},
		)
		if len(request) < 150 {
			t.Fatalf("构造的请求长度不足 150 字节: %d", len(request))
		}
		b.send(true, request[:100])
		b.sendAt(true, b.clientISN()+1+50, request[50:])
		b.send(false, httpRespBody("overlap-body"))
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/overlap", RspBody: "overlap-body"},
		)
	})

	t.Run("ooo_plus_retrans", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()

		request := httpReq(http.MethodGet, "/ooo-retrans", [2]string{"User-Agent", "synthetic/1.0"})
		firstLen := len(request) / 3
		secondLen := (len(request) - firstLen) / 2
		seg1 := request[:firstLen]
		seg2 := request[firstLen : firstLen+secondLen]
		seg3 := request[firstLen+secondLen:]

		base := b.clientISN() + 1
		// 按 2、3、1 的顺序发送，再重发第 2 段
		b.sendAt(true, base+uint32(len(seg1)), seg2)
		b.sendAt(true, base+uint32(len(seg1)+len(seg2)), seg3)
		b.sendAt(true, base, seg1)
		b.sendAt(true, base+uint32(len(seg1)), seg2)

		b.send(false, httpRespBody("ooo-retrans-body"))
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/ooo-retrans", RspBody: "ooo-retrans-body"},
		)
	})

	t.Run("trailing_incomplete_request", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()
		for _, path := range []string{"/t1", "/t2"} {
			b.send(true, httpReq(http.MethodGet, path))
			b.send(false, httpRespBody("body"+path))
		}
		// 截断的请求：头部未结束，且没有对应响应
		b.send(true, []byte("GET /trunc HTTP/1.1\r\nHost: example.com\r\nX-Cut"))
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/t1", RspBody: "body/t1"},
			httpWant{Method: http.MethodGet, URL: "/t2", RspBody: "body/t2"},
		)
	})

	t.Run("nonstandard_port_8080", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{ServerPort: 8080}).handshake()
		b.send(true, httpReq(http.MethodGet, "/port"))
		b.send(false, httpRespBody("port-body"))
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/port", ServerPort: 8080, RspBody: "port-body"},
		)
	})

	t.Run("two_flows_parallel", func(t *testing.T) {
		build := func(clientPort layers.TCPPort, path string) *pcapSessionBuilder {
			b := newPcapSession(pcapLinkSpec{ClientPort: clientPort}).handshake()
			b.send(true, httpReq(http.MethodGet, path))
			b.send(false, httpRespBody("flow"+path))
			b.fin(true).fin(false)
			return b
		}
		flowA := build(51240, "/flow-a")
		flowB := build(51241, "/flow-b")

		assertHTTPURLSet(t, runSyntheticHTTPMulti(t, flowA, flowB), "/flow-a", "/flow-b")
	})

	t.Run("ipv6_flow", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{IPv6: true}).handshake()
		b.send(true, httpReq(http.MethodGet, "/v6"))
		b.send(false, httpRespBody("v6-body"))
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/v6", IPVersion: layers.IPProtocol(6), RspBody: "v6-body"},
		)
	})

	t.Run("vlan_tagged", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{VLAN: 100}).handshake()
		b.send(true, httpReq(http.MethodGet, "/vlan"))
		b.send(false, httpRespBody("vlan-body"))
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/vlan", RspBody: "vlan-body"},
		)
	})

	t.Run("no_syn_dropped", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{})
		b.send(true, httpReq(http.MethodGet, "/no-syn"))
		b.send(false, httpRespBody("no-syn-body"))

		// 缺 SYN 时 Router 把包暂存为乱序包等待 SYN，不会创建重组器，也不应报错
		assertHTTPTransports(t, runSyntheticHTTP(t, b))
	})

	t.Run("tls_records_discarded", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()
		b.send(true, []byte{
			0x16, 0x03, 0x01, 0x00, 0x05, 0x01, 0x00, 0x00,
			0x01, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		})
		b.send(false, []byte{
			0x16, 0x03, 0x03, 0x00, 0x02, 0x02, 0x28, 0x00,
			0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		})
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b))
	})

	t.Run("chunked_response", func(t *testing.T) {
		response := []byte("HTTP/1.1 200 OK\r\n" +
			"Content-Type: text/plain\r\n" +
			"Transfer-Encoding: chunked\r\n\r\n" +
			"6\r\nhello \r\n" +
			"5\r\nworld\r\n" +
			"0\r\n\r\n")

		b := newPcapSession(pcapLinkSpec{}).handshake()
		b.send(true, httpReq(http.MethodGet, "/chunked"))
		b.send(false, response)
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/chunked", RspBody: "hello world"},
		)
	})

	t.Run("gzip_response", func(t *testing.T) {
		plain := "hello gzip body from synthetic pcap"
		var compressed bytes.Buffer
		writer := gzip.NewWriter(&compressed)
		if _, err := writer.Write([]byte(plain)); err != nil {
			t.Fatalf("压缩响应体失败: %v", err)
		}
		if err := writer.Close(); err != nil {
			t.Fatalf("关闭 gzip writer 失败: %v", err)
		}

		b := newPcapSession(pcapLinkSpec{}).handshake()
		b.send(true, httpReq(http.MethodGet, "/gzip", [2]string{"Accept-Encoding", "gzip"}))
		b.send(false, httpRespBody(compressed.String(), [2]string{"Content-Encoding", "gzip"}))
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/gzip", RspBody: plain},
		)
	})

	t.Run("status_204_no_body", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()
		b.send(true, httpReq(http.MethodGet, "/no-content"))
		b.send(false, httpResp(http.StatusNoContent))
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/no-content", rspBodyEmpty: true},
		)
	})

	t.Run("http10_connection_close", func(t *testing.T) {
		b := newPcapSession(pcapLinkSpec{}).handshake()
		b.send(true, []byte("GET /legacy HTTP/1.0\r\nHost: example.com\r\nConnection: close\r\n\r\n"))
		b.send(false, httpRespBody("legacy-body"))
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b),
			httpWant{Method: http.MethodGet, URL: "/legacy", RspBody: "legacy-body"},
		)
	})

	t.Run("keepalive_30_tx", func(t *testing.T) {
		const transactions = 30
		b := newPcapSession(pcapLinkSpec{}).handshake()
		wants := make([]httpWant, 0, transactions)
		for i := 0; i < transactions; i++ {
			path := fmt.Sprintf("/item/%d", i)
			b.send(true, httpReq(http.MethodGet, path))
			b.send(false, httpRespBody("item-body"))
			wants = append(wants, httpWant{Method: http.MethodGet, URL: path, RspBody: "item-body"})
		}
		b.fin(true).fin(false)

		assertHTTPTransports(t, runSyntheticHTTP(t, b), wants...)
	})
}
