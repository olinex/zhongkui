//go:build linux

package wire

import "testing"

// cBPFLoadHalfAbs 是 BPF_LD | BPF_H | BPF_ABS 的指令码，即 `ldh [k]`。
const cBPFLoadHalfAbs = 0x28

// TestCompileEthernetFilterUsesEthernetOffsets 验证过滤表达式按以太网链路类型编译：
// 以太头 14 字节，IP 版本/长度与以太类型的读取偏移必须是 12，而不是 Linux cooked（`any`）的偏移。
// 这条断言同时锁住「XDP 不得用 pcap.OpenLive("any") 编译」这一约束。
func TestCompileEthernetFilterUsesEthernetOffsets(t *testing.T) {
	instructions, err := compileEthernetFilter("ip")
	if err != nil {
		t.Fatalf("compileEthernetFilter(ip): %v", err)
	}
	if len(instructions) == 0 {
		t.Fatal("compileEthernetFilter(ip) returned an empty program")
	}
	first := instructions[0]
	if first.Code != cBPFLoadHalfAbs || first.K != 0x0c {
		t.Fatalf("first instruction = {code:%#x k:%d}, want ldh [12] for ethernet", first.Code, first.K)
	}
}

// TestCheckFilterReportsXdpTranslation 验证 CheckFilter 在 Linux 上把同一份 cBPF 翻译为 XDP 程序。
// 该路径只用 libpcap 的 dead handle：不打开网卡、不需要抓包权限，因此可在容器内直接验证。
func TestCheckFilterReportsXdpTranslation(t *testing.T) {
	report, err := CheckFilter("tcp port 443")
	if err != nil {
		t.Fatalf("CheckFilter(tcp port 443): %v", err)
	}
	if report.CBpfInstructions <= 0 {
		t.Fatalf("cBPF instruction count = %d, want > 0", report.CBpfInstructions)
	}
	if !report.XdpSupported {
		t.Fatalf("XdpSupported = false, detail: %s", report.Detail)
	}
	if report.XdpInstructions <= 0 {
		t.Fatalf("eBPF instruction count = %d, want > 0", report.XdpInstructions)
	}
	if report.Detail != "" {
		t.Fatalf("Detail = %q, want empty when translation succeeds", report.Detail)
	}
}

// TestCompileEthernetFilterRejectsBadExpression 验证非法表达式与空表达式都返回错误。
func TestCompileEthernetFilterRejectsBadExpression(t *testing.T) {
	if _, err := compileEthernetFilter("port notaport"); err == nil {
		t.Fatal("compileEthernetFilter(bad port) = nil error, want failure")
	}
	if _, err := compileEthernetFilter("   "); err == nil {
		t.Fatal("compileEthernetFilter(empty) = nil error, want failure")
	}
}
