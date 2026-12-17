package tcp

import (
	"context"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	_ "zhongkuisec.com/zhongkui/internal/domain/network/detectors"
)

// pcapCorpusCase 描述一条公开抓包语料及其对应的 tshark 夹具目录。
type pcapCorpusCase struct {
	name        string
	pcapPath    string
	fixturesDir string
	opts        reassemblyVerifyOptions
}

// pcapCorpusCases 汇总本包使用的公开 pcap 语料。
//
// 语料来源：Wireshark 官方仓库 test/captures 目录
// （https://gitlab.com/wireshark/wireshark/-/tree/master/test/captures），
// 许可证 GPL-2.0-or-later，仅作为测试数据使用。
// 夹具由 `go run ./cmd/zki create testcase` 调用 tshark 生成，文件名形如
// stream_<流号>_tx_<事务号>.json，内容为 tshark 视角的请求/响应原始字节。
//
// 校验语义：
//   - 严格模式（verifyStrict）：零遗漏 + 零假阳性。所有 tshark 夹具都必须被
//     重组器产出命中，且重组器不得产出任何夹具之外的 HTTP 事务。
//   - 容忍模式（verifyTolerant）：召回率基线 + 零假阳性。语料本身包含少量
//     本实现有意不覆盖的形态（如 Wireshark Upper PDU 封装包、非标准扩展方法
//     的事务），故只断言命中数不低于实测基线 minMatched，同时仍要求不存在
//     未被夹具匹配的产出（requireAllTransportsMatched）。
var pcapCorpusCases = []pcapCorpusCase{
	{
		name:        "http_range_reqlist",
		pcapPath:    "testdata/http_range_reqlist.pcap",
		fixturesDir: "testdata/http_range_reqlist",
		opts: reassemblyVerifyOptions{
			mode:                        verifyStrict,
			requireAllTransportsMatched: true,
		},
	},
	{
		name:        "http_urlencoded",
		pcapPath:    "testdata/http_urlencoded.pcapng",
		fixturesDir: "testdata/http_urlencoded",
		opts: reassemblyVerifyOptions{
			mode:                        verifyStrict,
			requireAllTransportsMatched: true,
		},
	},
	{
		name: "http_redirects",
		// 语料来源：Wireshark Wiki SampleCaptures/http_redirects.pcapng（48 个 302 重定向事务）。
		// 原抓包没有任何握手，这里为每条 TCP 流前置合成 SYN/SYN-ACK/ACK（ISN 取首包 seq-1），
		// 载荷与原时间戳不变；夹具仍由原抓包事务切分生成。
		pcapPath:    "testdata/http_redirects.pcap",
		fixturesDir: "testdata/http_redirects",
		opts: reassemblyVerifyOptions{
			mode:                        verifyStrict,
			requireAllTransportsMatched: true,
		},
	},
	{
		name: "http_coverage",
		// 语料来源：Wireshark test/captures/http_coverage.pcapng.gz（剔除 stream 53 后转为 pcap），
		// 并为缺少 FIN 的 TCP 流追加合成 FIN/ACK，保证抓包在测试中可确定性收尾。
		pcapPath:    "testdata/http_coverage.pcap",
		fixturesDir: "testdata/http_coverage",
		opts: reassemblyVerifyOptions{
			mode: verifyTolerant,
			// 实测基线：185 条产出全部命中夹具（251 条夹具），假阳性为 0。
			// 下限取 184：stream 39（GET /gap1）本身带捕获序列缺口，其事务能否在收尾前
			// 完整成形取决于解析时序，按棘轮下限容忍这一条。
			// 相比引入 h2c Upgrade 之前少 2 条：stream 14/18 是 101 升级成功的连接，
			// 其发起请求已按 RFC 9113 §3.2 归入 h2 的 stream 1；抓包内这些流没有响应，
			// 不再作为 HTTP 事务产出。
			// 未命中的 66 条夹具来自本实现不覆盖的形态：stream 0 的 WebDAV/扩展方法事务、
			// CONNECT 隧道、HTTP/2 前导帧（PRI *）、Wireshark Upper PDU 封装包等。
			minMatched:                  184,
			requireAllTransportsMatched: true,
		},
	},
}

// TestPcapCorpusReassembly 以表驱动方式校验各语料的重组结果与 tshark 夹具一致。
func TestPcapCorpusReassembly(t *testing.T) {
	for _, tc := range pcapCorpusCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			Convey("Test "+tc.name+" reassembly vs tshark", t, func() {
				Convey("Should match tshark fixtures", func(c C) {
					verifyReassemblyAgainstTsharkWithOptions(t, c, tc.pcapPath, tc.fixturesDir, tc.opts)
				})
			})
		})
	}
}

// TestPcapCorpusTLSDiscarded 校验 TLS 分片语料不会被误判为 HTTP。
//
// 该语料为 Raw IP 链路、TLS 分片跨 TCP 段，属于负例：重组器可以产出
// NetworkStack 等帧级记录，但不应产出任何 HttpTransport。
func TestPcapCorpusTLSDiscarded(t *testing.T) {
	Convey("Test tls_fragmented corpus yields no HTTP transports", t, func() {
		transports, err := extractHttpTransports(context.Background(), "testdata/tls_fragmented.pcapng")
		SoMsg("解析 TLS 分片语料不应出错", err, ShouldBeNil)
		SoMsg("TLS 分片语料不应产出 HTTP 事务", len(transports), ShouldEqual, 0)
	})
}
