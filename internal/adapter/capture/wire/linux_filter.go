//go:build linux

package wire

import "github.com/gopacket/gopacket/pcap"

// xdpFilterInstructions 把 cBPF 翻译为 XDP 程序并返回 eBPF 指令数；失败时返回原因。
func xdpFilterInstructions(cbpf []pcap.BPFInstruction) (int, string) {
	spec, err := BuildXdpCollectionSpec(cbpf)
	if err != nil {
		return 0, err.Error()
	}
	prog, ok := spec.Programs["xdp_filter_prog"]
	if !ok {
		return 0, "xdp_filter_prog not found in collection spec"
	}
	return len(prog.Instructions), ""
}
