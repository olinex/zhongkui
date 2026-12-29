//go:build linux

package wire

import "testing"

// TestTimestampSourceOfLinuxBackends 验证 Linux 两个后端的帧时间戳来源：
// AF_PACKET 用内核写入的 tpacket 头时间戳，AF_XDP 只能用用户态 time.Now()。
func TestTimestampSourceOfLinuxBackends(t *testing.T) {
	if got := (&afpacketWire{}).TimestampSource(); got != TimestampSourceKernel {
		t.Fatalf("afpacket TimestampSource = %q, want %q", got, TimestampSourceKernel)
	}
	if got := (&xdpWire{}).TimestampSource(); got != TimestampSourceUserSpace {
		t.Fatalf("xdp TimestampSource = %q, want %q", got, TimestampSourceUserSpace)
	}
}
