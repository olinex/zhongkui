//go:build darwin

package wire

// ProbeBackends 在 Darwin 上只探测 libpcap：afpacket 与 xdp 是 Linux 专有后端。
func ProbeBackends(_ string) []BackendProbe {
	return []BackendProbe{
		{Backend: BackendLibpcap, Available: true},
		{Backend: BackendAfpacket, Detail: "linux only"},
		{Backend: BackendXDP, Detail: "linux only"},
	}
}
