//go:build !linux

package wire

import "testing"

// TestCheckFilterWithoutXDP 验证非 Linux 平台仍能完成 cBPF 编译，并明确 XDP 不可用。
func TestCheckFilterWithoutXDP(t *testing.T) {
	report, err := CheckFilter("ip and tcp")
	if err != nil {
		t.Fatalf("CheckFilter(ip and tcp): %v", err)
	}
	if report.CBpfInstructions <= 0 {
		t.Fatalf("cBPF instruction count = %d, want > 0", report.CBpfInstructions)
	}
	if report.XdpSupported {
		t.Fatal("XdpSupported = true on a non-linux platform")
	}
	if report.Detail == "" {
		t.Fatal("Detail is empty, want a platform explanation")
	}
}
