package wire

import "testing"

// TestResolveBackend 验证后端归一：零值与 auto 等价，显式取值原样保留，未登记取值报错。
func TestResolveBackend(t *testing.T) {
	cases := []struct {
		name    string
		backend Backend
		want    Backend
		wantErr bool
	}{
		{name: "零值按 auto", backend: "", want: BackendAuto},
		{name: "auto", backend: BackendAuto, want: BackendAuto},
		{name: "platform", backend: BackendPlatform, want: BackendPlatform},
		{name: "xdp", backend: BackendXDP, want: BackendXDP},
		{name: "afpacket", backend: BackendAfpacket, want: BackendAfpacket},
		{name: "libpcap", backend: BackendLibpcap, want: BackendLibpcap},
		{name: "未登记取值", backend: "bpf", wantErr: true},
	}
	for _, c := range cases {
		got, err := Options{Backend: c.backend}.resolveBackend()
		if c.wantErr {
			if err == nil {
				t.Fatalf("%s: resolveBackend(%q) = %q, want error", c.name, c.backend, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: resolveBackend(%q): %v", c.name, c.backend, err)
		}
		if got != c.want {
			t.Fatalf("%s: resolveBackend(%q) = %q, want %q", c.name, c.backend, got, c.want)
		}
	}
}

// TestDescribeProbes 验证诊断文本按探测顺序输出可用性，并保留不可用原因。
func TestDescribeProbes(t *testing.T) {
	probes := []BackendProbe{
		{Backend: BackendLibpcap, Available: true},
		{Backend: BackendAfpacket, Available: true},
		{Backend: BackendXDP, Detail: "AF_XDP bind failed"},
	}
	want := "libpcap=yes afpacket=yes xdp=no(AF_XDP bind failed)"
	if got := DescribeProbes(probes); got != want {
		t.Fatalf("DescribeProbes = %q, want %q", got, want)
	}

	if got := DescribeProbes(nil); got != "" {
		t.Fatalf("DescribeProbes(nil) = %q, want empty", got)
	}
}
