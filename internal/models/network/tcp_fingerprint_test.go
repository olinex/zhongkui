package network

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"
)

// TestTcpFingerprintHandshakeSample 守卫 TcpFingerprint 的握手样本语义：
// SYN / SYN-ACK 即使指纹字段为空也返回非 nil（区分「样本未命中」与「无握手样本」），
// 非握手包返回 nil；IPv4 与 IPv6 行为一致。
func TestTcpFingerprintHandshakeSample(t *testing.T) {
	Convey("Test TcpFingerprint handshake sample semantics", t, func() {
		Convey("IPv4 SYN without fingerprint should still return non-nil", func() {
			packet := &PacketIPv4TCP{
				TCPHeaders: TCPHeaders{TCPBitSYN: true},
			}
			fp := packet.TcpFingerprint()
			So(fp, ShouldNotBeNil)
			So(fp.OS, ShouldEqual, "")
			So(fp.Sig, ShouldEqual, "")
		})

		Convey("IPv4 SYN-ACK should return non-nil", func() {
			packet := &PacketIPv4TCP{
				TCPHeaders: TCPHeaders{TCPBitSYN: true, TCPBitACK: true},
			}
			So(packet.TcpFingerprint(), ShouldNotBeNil)
		})

		Convey("IPv4 ACK-only packet should return nil", func() {
			packet := &PacketIPv4TCP{
				TCPHeaders: TCPHeaders{TCPBitACK: true},
			}
			So(packet.TcpFingerprint(), ShouldBeNil)
		})

		Convey("IPv4 SYN with fingerprint should return the fingerprint fields", func() {
			packet := &PacketIPv4TCP{
				TCPHeaders: TCPHeaders{TCPBitSYN: true},
				PacketTCPFingerprint: PacketTCPFingerprint{
					OS: "Linux 3.1-3.10", Sig: "4:64:0", MTU: 1500,
				},
			}
			fp := packet.TcpFingerprint()
			So(fp, ShouldNotBeNil)
			So(fp.OS, ShouldEqual, "Linux 3.1-3.10")
			So(fp.Sig, ShouldEqual, "4:64:0")
		})

		Convey("IPv6 SYN without fingerprint should still return non-nil", func() {
			packet := &PacketIPv6TCP{
				TCPHeaders: TCPHeaders{TCPBitSYN: true},
			}
			fp := packet.TcpFingerprint()
			So(fp, ShouldNotBeNil)
			So(fp.OS, ShouldEqual, "")
		})

		Convey("IPv6 ACK-only packet should return nil", func() {
			packet := &PacketIPv6TCP{
				TCPHeaders: TCPHeaders{TCPBitACK: true},
			}
			So(packet.TcpFingerprint(), ShouldBeNil)
		})
	})
}
