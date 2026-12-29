package pcap

import (
	"strings"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

// TestPcapStatsFingerprintMiss 验证指纹未命中计数独立于成功与错误计数，并体现在快照与输出中。
func TestPcapStatsFingerprintMiss(t *testing.T) {
	Convey("Test PcapStats fingerprint miss counter", t, func() {
		stats := NewPcapStats()
		stats.RecordTCPFingerprint()
		stats.RecordTCPFingerprintMiss()
		stats.RecordTCPFingerprintMiss()
		stats.RecordTCPFingerprintError()

		snapshot := stats.Snapshot()
		So(snapshot.TCPFingerprint, ShouldEqual, int64(1))
		So(snapshot.TCPFingerprintMiss, ShouldEqual, int64(2))
		So(snapshot.FingerprintErr, ShouldEqual, int64(1))
		So(strings.Contains(snapshot.String(), "tcp_fingerprint_miss: 2"), ShouldBeTrue)
	})
}
