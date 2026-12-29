//go:build !linux

package wire

import "github.com/gopacket/gopacket/pcap"

// xdpFilterInstructions 在非 Linux 平台不可用：XDP 只在 Linux 上存在，
// 该平台上的采集走 libpcap 或 afpacket 之外的实现。
func xdpFilterInstructions(_ []pcap.BPFInstruction) (int, string) {
	return 0, "xdp is only available on linux"
}
