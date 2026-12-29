package wire

import (
	"strings"

	"github.com/gopacket/gopacket/layers"
	"github.com/gopacket/gopacket/pcap"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// filterCompileSnapLen 是编译过滤表达式时使用的快照长度。表达式只匹配包头，
// 该值只影响 libpcap 对越界读取的裁剪判断，取 IPv4 单包上限即可。
const filterCompileSnapLen = 65535

// FilterReport 是过滤表达式在采集链路上的编译与翻译结果。
type FilterReport struct {
	// Expression 原始表达式。
	Expression string
	// CBpfInstructions 按以太网链路类型编译出的 cBPF 指令数。
	CBpfInstructions int
	// XdpSupported 表示当前平台能否把该表达式翻译成 XDP 程序。
	XdpSupported bool
	// XdpInstructions 翻译后的 eBPF 指令数；XdpSupported 为 false 时为 0。
	XdpInstructions int
	// Detail 说明 XDP 不可用的原因或平台约束，可用时为空。
	Detail string
}

// compileEthernetFilter 用 libpcap 的 dead handle 把 pcap 表达式编译成 cBPF。
// dead handle 不绑定网卡、不需要抓包权限，受限环境同样能完成编译；
// 链路类型固定为以太网：AF_PACKET 与 XDP 收到的都是带以太头的帧。
func compileEthernetFilter(expr string) ([]pcap.BPFInstruction, error) {
	if strings.TrimSpace(expr) == "" {
		return nil, errors.New("filter expression is empty")
	}
	instructions, err := pcap.CompileBPFFilter(layers.LinkTypeEthernet, filterCompileSnapLen, expr)
	if err != nil {
		return nil, errors.Wrapf(err, "compile filter %q for ethernet", expr)
	}
	return instructions, nil
}

// CheckFilter 按采集端实际链路类型（以太网）编译过滤表达式，并在支持 XDP 的平台上尝试翻译，
// 供 `zki describe bpf` 判断同一表达式在各后端能否执行。
func CheckFilter(expr string) (FilterReport, error) {
	cbpf, err := compileEthernetFilter(expr)
	if err != nil {
		return FilterReport{}, err
	}
	instructions, detail := xdpFilterInstructions(cbpf)
	return FilterReport{
		Expression:       expr,
		CBpfInstructions: len(cbpf),
		XdpSupported:     instructions > 0,
		XdpInstructions:  instructions,
		Detail:           detail,
	}, nil
}
