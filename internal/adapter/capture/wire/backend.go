package wire

import "strings"

// Backend 是抓包后端选择，取值与配置项 capture.wire.backend 一致。
type Backend string

const (
	// BackendAuto 按平台默认顺序降级：Linux 为 XDP（Native → Generic）→ afpacket → libpcap，
	// Darwin 与其他平台为 libpcap。
	BackendAuto Backend = "auto"
	// BackendPlatform 只用平台原生实现（Linux：XDP → afpacket；Darwin：libpcap），失败即报错。
	BackendPlatform Backend = "platform"
	// BackendXDP 强制使用 AF_XDP + XDP 后端，仅 Linux 可用。
	BackendXDP Backend = "xdp"
	// BackendAfpacket 强制使用 AF_PACKET（TPACKET_V2）后端，仅 Linux 可用。
	BackendAfpacket Backend = "afpacket"
	// BackendLibpcap 强制使用 libpcap 后端。
	BackendLibpcap Backend = "libpcap"
)

// BackendProbe 是某个后端在指定网卡上的可用性探测结果。
type BackendProbe struct {
	// Backend 后端标识。
	Backend Backend
	// Available 表示该后端在指定网卡上可用。
	Available bool
	// Detail 给出不可用原因或关键前提，可用时为空。
	Detail string
}

// DescribeProbes 把探测结果渲染成一行诊断文本，例如
// "libpcap=yes afpacket=yes xdp=no(AF_XDP bind failed)"。
func DescribeProbes(probes []BackendProbe) string {
	var builder strings.Builder
	for i, probe := range probes {
		if i > 0 {
			builder.WriteByte(' ')
		}
		builder.WriteString(string(probe.Backend))
		if probe.Available {
			builder.WriteString("=yes")
			continue
		}
		builder.WriteString("=no")
		if probe.Detail != "" {
			builder.WriteString("(")
			builder.WriteString(probe.Detail)
			builder.WriteString(")")
		}
	}
	return builder.String()
}
