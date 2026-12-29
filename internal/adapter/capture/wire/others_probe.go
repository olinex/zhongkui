//go:build !linux && !darwin

package wire

// ProbeBackends 在非 Linux / Darwin 平台只保留 libpcap：afpacket 与 xdp 是 Linux 专有后端。
func ProbeBackends(_ string) []BackendProbe {
	return []BackendProbe{
		{Backend: BackendLibpcap, Available: true},
		{Backend: BackendAfpacket, Detail: "linux only"},
		{Backend: BackendXDP, Detail: "linux only"},
	}
}
