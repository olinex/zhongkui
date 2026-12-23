package bench

import (
	"path/filepath"
	"runtime"
	"testing"
)

// TestParseFlowLevel 校验流量档位解析与非法值。
func TestParseFlowLevel(t *testing.T) {
	cases := []struct {
		raw  string
		want FlowLevel
		ok   bool
	}{
		{raw: "smoke", want: LevelSmoke, ok: true},
		{raw: " SMALL ", want: LevelSmallFlows, ok: true},
		{raw: "bigflows", want: LevelBigFlows, ok: true},
		{raw: "huge", ok: false},
	}
	for _, c := range cases {
		got, err := ParseFlowLevel(c.raw)
		if c.ok {
			if err != nil || got != c.want {
				t.Fatalf("ParseFlowLevel(%q) = %v, %v; want %v", c.raw, got, err, c.want)
			}
			continue
		}
		if err == nil {
			t.Fatalf("ParseFlowLevel(%q) error = nil, want an error", c.raw)
		}
	}
}

// TestParseWire 校验 wire 解析与非法值。
func TestParseWire(t *testing.T) {
	for _, want := range wireKinds {
		got, err := ParseWire(string(want))
		if err != nil || got != want {
			t.Fatalf("ParseWire(%q) = %v, %v; want %v", want, got, err, want)
		}
	}
	if _, err := ParseWire("dpdk"); err == nil {
		t.Fatal("ParseWire(dpdk) error = nil, want an error")
	}
}

// TestParseCaptureMode 校验抓取口径解析与非法值。
func TestParseCaptureMode(t *testing.T) {
	for _, want := range []CaptureMode{CaptureCopy, CaptureRaw} {
		got, err := ParseCaptureMode(string(want))
		if err != nil || got != want {
			t.Fatalf("ParseCaptureMode(%q) = %v, %v; want %v", want, got, err, want)
		}
	}
	if _, err := ParseCaptureMode("skip"); err == nil {
		t.Fatal("ParseCaptureMode(skip) error = nil, want an error")
	}
}

// TestAvailableWires 校验平台可运行 wire 集合：Linux 五种，其余平台两种。
func TestAvailableWires(t *testing.T) {
	got := AvailableWires()
	want := 2
	if runtime.GOOS == "linux" {
		want = 5
	}
	if len(got) != want {
		t.Fatalf("AvailableWires() on %s = %v, want %d entries", runtime.GOOS, got, want)
	}
}

// TestCaseName 校验用例名称的构成与稳定性：名称同时用作基线用例键。
func TestCaseName(t *testing.T) {
	cases := []struct {
		c    Case
		want string
	}{
		{c: Case{Wire: WireLibpcap, Level: LevelSmoke}, want: "libpcap-smoke"},
		{c: Case{Wire: WirePlatform, Level: LevelSmallFlows}, want: "platform-small"},
		{c: Case{Wire: WireXdp, Level: LevelSmallFlows, Replay: ReplaySlow}, want: "xdp-slow-small"},
		{c: Case{Wire: WireXdpNative, Level: LevelBigFlows, Mode: CaptureRaw}, want: "raw-xdp-native-big"},
	}
	for _, item := range cases {
		if got := item.c.Name(); got != item.want {
			t.Fatalf("Case.Name() = %q, want %q", got, item.want)
		}
	}
}

// TestCaseValidate 校验 raw 口径不支持慢速回放。
func TestCaseValidate(t *testing.T) {
	if err := (Case{Wire: WireLibpcap, Level: LevelSmoke, Mode: CaptureRaw, Replay: ReplaySlow}).validate(); err == nil {
		t.Fatal("validate(raw + slow) error = nil, want an error")
	}
	if err := (Case{Wire: WireLibpcap, Level: LevelSmoke}).validate(); err != nil {
		t.Fatalf("validate(copy + top-speed) error = %v", err)
	}
}

// TestLoadFlowPacketsMissing 校验 small / big 缺文件返回 SkipError，smoke 回退内嵌 pcap。
func TestLoadFlowPacketsMissing(t *testing.T) {
	dir := t.TempDir()
	for _, level := range []FlowLevel{LevelSmallFlows, LevelBigFlows} {
		if _, err := LoadFlowPackets(level, dir); err == nil {
			t.Fatalf("LoadFlowPackets(%s) error = nil, want a skip error", level)
		} else if _, ok := IsSkip(err); !ok {
			t.Fatalf("LoadFlowPackets(%s) error = %v, want a SkipError", level, err)
		}
	}
	packets, err := LoadFlowPackets(LevelSmoke, dir)
	if err != nil {
		t.Fatalf("LoadFlowPackets(smoke) error = %v", err)
	}
	if len(packets) == 0 {
		t.Fatal("LoadFlowPackets(smoke) returned no packet")
	}
}

// TestLoadFlowPacketsFromFiles 校验已有 pcap 文件可被加载。
func TestLoadFlowPacketsFromFiles(t *testing.T) {
	dir := t.TempDir()
	if err := prepareFilesForTest(t, dir); err != nil {
		t.Fatalf("prepare test files: %v", err)
	}
	for _, level := range FlowLevels() {
		packets, err := LoadFlowPackets(level, filepath.Clean(dir))
		if err != nil {
			t.Fatalf("LoadFlowPackets(%s) error = %v", level, err)
		}
		if len(packets) == 0 {
			t.Fatalf("LoadFlowPackets(%s) returned no packet", level)
		}
	}
}
