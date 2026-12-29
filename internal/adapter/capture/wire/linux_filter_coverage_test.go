//go:build linux

package wire

import "testing"

// xdpFilterCoverageExpressions 是需要在 XDP 后端可执行的常见 pcap 表达式集合。
// 覆盖协议、地址/网络、端口、组合、载荷字节比较与 `len` 判断：libpcap 生成的 cBPF
// 全部落在翻译器已支持的指令集内，因此这些表达式都必须能翻译成功。
var xdpFilterCoverageExpressions = []string{
	"ip",
	"ip6",
	"arp",
	"tcp",
	"udp",
	"icmp",
	"icmp6",
	"tcp port 443",
	"udp port 53",
	"host 10.0.0.1",
	"src host 10.0.0.1",
	"net 10.0.0.0/8",
	"dst net 192.168.0.0/16",
	"portrange 1000-2000",
	"ip and not port 22",
	"tcp or udp",
	"(tcp port 80 or tcp port 443) and not host 10.0.0.1",
	"icmp[icmptype] == 8",
	"tcp[tcpflags] & tcp-syn != 0",
	"tcp[13] & 2 != 0",
	"ip[0] & 0xf0 = 0x40",
	"len > 100",
	"greater 100",
	"less 60",
	"ether proto 0x0800",
	"ether host aa:bb:cc:dd:ee:ff",
	"vlan and ip",
	"ip proto \\tcp",
}

// TestXDPFilterCoverage 验证上述表达式在 Linux 上都能编译并按以太网翻译为 XDP 程序，
// 避免「文档承诺可执行、运行时才失败」的漂移。
func TestXDPFilterCoverage(t *testing.T) {
	for _, expr := range xdpFilterCoverageExpressions {
		report, err := CheckFilter(expr)
		if err != nil {
			t.Errorf("%s: CheckFilter: %v", expr, err)
			continue
		}
		if !report.XdpSupported {
			t.Errorf("%s: not translatable to eBPF: %s", expr, report.Detail)
		}
		if report.XdpInstructions <= 0 {
			t.Errorf("%s: eBPF instruction count = %d, want > 0", expr, report.XdpInstructions)
		}
	}
}
