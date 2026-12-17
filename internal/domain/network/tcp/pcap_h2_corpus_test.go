package tcp

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gopacket/gopacket/layers"
	"zhongkuisec.com/zhongkui/internal/models"
	n "zhongkuisec.com/zhongkui/internal/models/network"
)

// 语料来源：Wireshark 官方仓库 test/captures（GPL-2.0-or-later）与 Wireshark Wiki HTTP2 页面，
// 仅作为测试数据使用：
//   - http2_coverage.pcap      = test/captures/http2_coverage.pcap.gz
//   - http2_h2c_ipv6.pcap      = test/captures/packet-h2-14_headers.pcapng，原包只含前 15 帧、
//     且末尾 5 条请求无响应；这里追加合成 FIN/ACK 三帧让连接正常收尾，
//     以便验证请求侧的收尾冲刷（其余帧字节与时间戳原样保留）
//   - http2_grpc.pcapng        = test/captures/grpc_stream_reassembly_sample.pcapng.gz
//   - http2_h2c_upgrade.pcap   = Wiki HTTP2/http2-h2c.pcap 派生：原抓包缺三次握手，
//     这里前置合成 SYN / SYN-ACK / ACK（ISN 取首包 seq-1），其余帧字节与时间戳原样保留
//
// 这些用例不需要 tshark：期望值来自离线抓包分析并固定写在语料表中。

// h2Want 描述一条期望产出的 h2 流：按（客户端端口, 流标识）定位，其余字段非零时逐项校验。
type h2Want struct {
	// ClientPort 所属 TCP 连接的客户端端口
	ClientPort layers.TCPPort
	// StreamID h2 流标识
	StreamID uint32
	// Method 请求方法，为空时不校验
	Method string
	// Path 请求路径（不含查询串），为空时不校验
	Path string
	// Status 响应状态码，HasStatus 为 true 时校验
	Status    uint16
	HasStatus bool
}

// h2CorpusCase 描述一条 h2c 抓包语料及其期望产出。
type h2CorpusCase struct {
	// name 用例名
	name string
	// pcapPath 抓包路径
	pcapPath string
	// ipv6 是否为 IPv6 抓包（决定 Packet 模型类型）
	ipv6 bool
	// minRows 期望的最少产出条数（容忍基线，防回退）
	minRows int
	// wants 必须命中的关键事务
	wants []h2Want
}

// h2CorpusCases 汇总 h2c 语料。
// http2_coverage 是 dissector 覆盖集，包含故意非法帧（连接会降级），故只断言最少条数与
// 固定事务；其余语料条数稳定，按最小条数 + 关键事务断言。
var h2CorpusCases = []h2CorpusCase{
	{
		name:     "http2_h2c_upgrade",
		pcapPath: "testdata/http2_h2c_upgrade.pcap",
		minRows:  2,
		wants: []h2Want{
			{StreamID: 1, Method: "GET", Path: "/robots.txt", Status: 200, HasStatus: true},
			{StreamID: 3, Method: "GET", Path: "/humans.txt", Status: 404, HasStatus: true},
		},
	},
	{
		name:     "http2_h2c_ipv6",
		pcapPath: "testdata/http2_h2c_ipv6.pcap",
		ipv6:     true,
		minRows:  6,
		wants: []h2Want{
			{StreamID: 1, Method: "GET", Path: "/doc/manual/html/index.html", Status: 200, HasStatus: true},
			{StreamID: 3, Method: "GET", Path: "/doc/manual/html/_static/css/theme.css"},
			{StreamID: 5, Method: "GET", Path: "/doc/manual/html/_static/jquery.js"},
			{StreamID: 7, Method: "GET", Path: "/doc/manual/html/_static/underscore.js"},
			{StreamID: 9, Method: "GET", Path: "/doc/manual/html/_static/doctools.js"},
			{StreamID: 11, Method: "GET", Path: "/doc/manual/html/_static/js/theme.js"},
		},
	},
	{
		name:     "http2_grpc",
		pcapPath: "testdata/http2_grpc.pcapng",
		minRows:  1,
		// 抓包含两条连接：Ethernet(50051) 的 gRPC 流在抓包内未结束（无 END_STREAM、无 FIN），
		// 无法成形完整事务；Linux SLL(42088) 连接有 FIN，可完整收口，用于验证逐包链路类型。
		// 两接口的绝对时间戳相差数年，h2 空闲收口可能在响应头解析前触发，故只断言请求侧字段。
		wants: []h2Want{
			{ClientPort: 42088, StreamID: 1, Method: "POST", Path: "/TestService/Unary"},
		},
	},
	{
		name:     "http2_coverage",
		pcapPath: "testdata/http2_coverage.pcap",
		// 覆盖集包含故意非法帧与无响应的 CONNECT 隧道：稳定成形的是 4 条 END_STREAM 收口事务；
		// 另有请求侧未收口的流依赖空闲超时冲刷，产出与否取决于收尾时序，不做断言。
		minRows: 4,
		wants: []h2Want{
			{ClientPort: 41001, StreamID: 1, Method: "GET", Path: "/", Status: 200, HasStatus: true},
			{ClientPort: 41004, StreamID: 1, Method: "GET", Path: "/", Status: 200, HasStatus: true},
			{ClientPort: 41005, StreamID: 1, Method: "CONNECT", Path: "/"},
			{ClientPort: 41006, StreamID: 1, Method: "CONNECT", Path: "/ws", Status: 200, HasStatus: true},
		},
	},
}

// extractH2Transports 让抓包经过完整流水线并收集 Http2Transport（忽略 NetworkStack 帧记录）。
func extractH2Transports(t *testing.T, pcapPath string, ipv6 bool) []*n.Http2Transport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	var apps []any
	var err error
	if ipv6 {
		apps, err = extractApplications[*n.PacketIPv6TCP](ctx, pcapPath)
	} else {
		apps, err = extractApplications[*n.PacketIPv4TCP](ctx, pcapPath)
	}
	if err != nil {
		t.Fatalf("抓包 %s 流水线执行失败: %v", pcapPath, err)
	}
	transports := make([]*n.Http2Transport, 0, len(apps))
	for _, app := range apps {
		if transport, ok := app.(*n.Http2Transport); ok {
			transports = append(transports, transport)
		}
	}
	return transports
}

// summarizeH2Transports 输出 (客户端端口, 流标识, 方法, 路径, 状态码) 摘要，便于断言失败时排查。
func summarizeH2Transports(transports []*n.Http2Transport) string {
	lines := make([]string, 0, len(transports))
	for _, transport := range transports {
		lines = append(lines, fmt.Sprintf("  port=%d stream=%d %s %s status=%d",
			transport.ClientPort, transport.StreamID, transport.Method, transport.Path, transport.RspStatusCode))
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// h2WantMatched 判断一条产出是否满足期望事务。
func h2WantMatched(transport *n.Http2Transport, want h2Want) bool {
	if want.ClientPort != 0 && transport.ClientPort != want.ClientPort {
		return false
	}
	if transport.StreamID != want.StreamID {
		return false
	}
	if want.Method != "" && transport.Method != models.HTTPMethod(want.Method) {
		return false
	}
	if want.Path != "" && transport.Path != want.Path {
		return false
	}
	if want.HasStatus && int(transport.RspStatusCode) != int(want.Status) {
		return false
	}
	return true
}

// TestPcapH2Corpus 校验 h2c 抓包的重组与解析结果。
func TestPcapH2Corpus(t *testing.T) {
	for _, tc := range h2CorpusCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			transports := extractH2Transports(t, tc.pcapPath, tc.ipv6)
			t.Logf("[%s] extracted %d Http2Transport(s)\n%s", tc.pcapPath, len(transports), summarizeH2Transports(transports))

			if len(transports) < tc.minRows {
				t.Fatalf("h2 产出条数低于基线: got=%d want>=%d\n%s",
					len(transports), tc.minRows, summarizeH2Transports(transports))
			}
			for _, want := range tc.wants {
				matched := false
				for _, transport := range transports {
					if h2WantMatched(transport, want) {
						matched = true
						break
					}
				}
				if !matched {
					t.Errorf("缺少期望事务 port=%d stream=%d %s %s status=%d\n实际产出:\n%s",
						want.ClientPort, want.StreamID, want.Method, want.Path, want.Status,
						summarizeH2Transports(transports))
				}
			}
		})
	}
}
