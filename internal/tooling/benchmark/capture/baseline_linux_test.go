//go:build linux

package bench

import "testing"

// BenchmarkPlatformSmoke platform 平台基线冒烟。
func BenchmarkPlatformSmoke(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelSmoke})
}

// BenchmarkPlatformSmallFlows platform 平台基线小流量。
func BenchmarkPlatformSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelSmallFlows})
}

// BenchmarkPlatformBigFlows platform 平台基线大流量。
func BenchmarkPlatformBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelBigFlows})
}

// BenchmarkPlatformSlowSmoke platform 慢速回放基线冒烟。
func BenchmarkPlatformSlowSmoke(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelSmoke, Replay: ReplaySlow})
}

// BenchmarkPlatformSlowSmallFlows platform 慢速回放基线小流量。
func BenchmarkPlatformSlowSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelSmallFlows, Replay: ReplaySlow})
}

// BenchmarkXdpSmoke veth 网卡对 XDP 基线冒烟。
func BenchmarkXdpSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireXdp, Level: LevelSmoke})
}

// BenchmarkXdpSmallFlows veth 网卡对 XDP 基线小流量。
func BenchmarkXdpSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireXdp, Level: LevelSmallFlows})
}

// BenchmarkXdpBigFlows veth 网卡对 XDP 基线大流量。
func BenchmarkXdpBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WireXdp, Level: LevelBigFlows})
}

// BenchmarkXdpSlowSmoke veth 网卡对 XDP 慢速回放基线冒烟。
func BenchmarkXdpSlowSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireXdp, Level: LevelSmoke, Replay: ReplaySlow})
}

// BenchmarkXdpSlowSmallFlows veth 网卡对 XDP 慢速回放基线小流量。
func BenchmarkXdpSlowSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireXdp, Level: LevelSmallFlows, Replay: ReplaySlow})
}

// BenchmarkAfpacketSmoke AF_PACKET 基线冒烟。
func BenchmarkAfpacketSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireAfpacket, Level: LevelSmoke})
}

// BenchmarkAfpacketSmallFlows AF_PACKET 基线小流量。
func BenchmarkAfpacketSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireAfpacket, Level: LevelSmallFlows})
}

// BenchmarkAfpacketBigFlows AF_PACKET 基线大流量。
func BenchmarkAfpacketBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WireAfpacket, Level: LevelBigFlows})
}

// BenchmarkAfpacketSlowSmoke AF_PACKET 慢速回放基线冒烟。
func BenchmarkAfpacketSlowSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireAfpacket, Level: LevelSmoke, Replay: ReplaySlow})
}

// BenchmarkAfpacketSlowSmallFlows AF_PACKET 慢速回放基线小流量。
func BenchmarkAfpacketSlowSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireAfpacket, Level: LevelSmallFlows, Replay: ReplaySlow})
}

// BenchmarkRawPlatformSmoke platform 纯计数（skip copy）基线冒烟。
func BenchmarkRawPlatformSmoke(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelSmoke, Mode: CaptureRaw})
}

// BenchmarkRawPlatformSmallFlows platform 纯计数（skip copy）基线小流量。
func BenchmarkRawPlatformSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelSmallFlows, Mode: CaptureRaw})
}

// BenchmarkRawPlatformBigFlows platform 纯计数（skip copy）基线大流量。
func BenchmarkRawPlatformBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelBigFlows, Mode: CaptureRaw})
}

// BenchmarkRawAfpacketSmoke AF_PACKET 纯计数（skip copy）基线冒烟。
func BenchmarkRawAfpacketSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireAfpacket, Level: LevelSmoke, Mode: CaptureRaw})
}

// BenchmarkRawAfpacketSmallFlows AF_PACKET 纯计数（skip copy）基线小流量。
func BenchmarkRawAfpacketSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireAfpacket, Level: LevelSmallFlows, Mode: CaptureRaw})
}

// BenchmarkRawAfpacketBigFlows AF_PACKET 纯计数（skip copy）基线大流量。
func BenchmarkRawAfpacketBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WireAfpacket, Level: LevelBigFlows, Mode: CaptureRaw})
}

// BenchmarkRawXdpSmoke veth 网卡对 XDP 纯计数（skip copy）基线冒烟。
func BenchmarkRawXdpSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireXdp, Level: LevelSmoke, Mode: CaptureRaw})
}

// BenchmarkRawXdpSmallFlows veth 网卡对 XDP 纯计数（skip copy）基线小流量。
func BenchmarkRawXdpSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireXdp, Level: LevelSmallFlows, Mode: CaptureRaw})
}

// BenchmarkRawXdpBigFlows veth 网卡对 XDP 纯计数（skip copy）基线大流量。
func BenchmarkRawXdpBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WireXdp, Level: LevelBigFlows, Mode: CaptureRaw})
}
