package wire

import (
	"testing"

	"github.com/gopacket/gopacket/layers"
)

// TestTimestampSourceValues 固定枚举字面量：启动日志与文档都按这些字符串检索，
// 同时让两种取值在所有平台的构建中都被引用——`user_space` 只有 Linux 的 XDP 后端会产出，
// 其余平台的文件被构建标签排除，否则 IDE 会把它当成未引用符号。
func TestTimestampSourceValues(t *testing.T) {
	cases := map[TimestampSource]string{
		TimestampSourceKernel:    "kernel",
		TimestampSourceUserSpace: "user_space",
	}
	for source, want := range cases {
		if string(source) != want {
			t.Fatalf("TimestampSource = %q, want %q", source, want)
		}
	}
}

// TestTimestampSourceOfKernelBackends 验证 libpcap 后端报告内核时间戳来源。
func TestTimestampSourceOfKernelBackends(t *testing.T) {
	libpcap := &LibpcapWire{}
	if got := libpcap.TimestampSource(); got != TimestampSourceKernel {
		t.Fatalf("libpcap TimestampSource = %q, want %q", got, TimestampSourceKernel)
	}
}

// TestDecryptWireForwardsTimestampSource 验证解密装饰器转发内层后端的时间戳来源：
// 装饰器只改写帧内容，不改变时间戳的产生方式。
func TestDecryptWireForwardsTimestampSource(t *testing.T) {
	inner := &fakeWire{snapLen: 1600, linkType: layers.LinkTypeEthernet}
	w := NewDecryptWire(inner, &fakeProcessor{})
	if got := w.TimestampSource(); got != TimestampSourceKernel {
		t.Fatalf("DecryptWire TimestampSource = %q, want %q", got, TimestampSourceKernel)
	}
}
