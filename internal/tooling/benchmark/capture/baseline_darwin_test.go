//go:build darwin

package bench

import "testing"

// BenchmarkPlatformSmoke platform 常规基线冒烟（darwin 下 platform = libpcap）。
func BenchmarkPlatformSmoke(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelSmoke})
}

// BenchmarkPlatformSmallFlows platform 常规基线小流量。
func BenchmarkPlatformSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelSmallFlows})
}

// BenchmarkPlatformBigFlows platform 常规基线大流量。
func BenchmarkPlatformBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WirePlatform, Level: LevelBigFlows})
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
