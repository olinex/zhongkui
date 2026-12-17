package capture

import (
	"testing"
	"time"
)

// TestCaptureStatsSnapshotString 验证抓包指标的单行格式。
func TestCaptureStatsSnapshotString(t *testing.T) {
	base := CaptureStatsSnapshot{
		Packets:  1234,
		Bytes:    2_000_000,
		Segments: 3,
		Elapsed:  2 * time.Second,
	}
	want := "packets: 1234, bytes: 2.00 MB, segments: 3, pps: 617.0, mbps: 8.00"
	if got := base.String(); got != want {
		t.Fatalf("stats string mismatch:\n got: %s\nwant: %s", got, want)
	}
}

// TestCaptureStatsExtraLine 验证附加统计行的注册、输出与清理，以及 nil 接收者安全。
func TestCaptureStatsExtraLine(t *testing.T) {
	stats := NewCaptureStats()
	if line := stats.ExtraLine(); line != "" {
		t.Fatalf("extra line without provider = %q, want empty", line)
	}

	stats.SetExtraLine(func() string { return "decrypt: flows=1" })
	if line := stats.ExtraLine(); line != "decrypt: flows=1" {
		t.Fatalf("extra line = %q", line)
	}
	// Snapshot 只包含抓包指标，附加行由 ExtraLine 单独提供。
	stats.RecordPacket(1500)
	stats.RecordPacket(900)
	stats.RecordSegment()
	snapshot := stats.Snapshot()
	if snapshot.Packets != 2 || snapshot.Bytes != 2400 || snapshot.Segments != 1 {
		t.Fatalf("unexpected capture counters: packets=%d bytes=%d segments=%d", snapshot.Packets, snapshot.Bytes, snapshot.Segments)
	}

	stats.SetExtraLine(nil)
	if line := stats.ExtraLine(); line != "" {
		t.Fatalf("extra line after clearing = %q, want empty", line)
	}

	var nilStats *CaptureStats
	nilStats.SetExtraLine(func() string { return "ignored" })
	if line := nilStats.ExtraLine(); line != "" {
		t.Fatalf("nil stats extra line = %q, want empty", line)
	}
}
