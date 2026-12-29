//go:build linux

// 物理网卡 XDP 基线（双网卡方案）：要求两张物理有线网卡互联。
// 抓包端与发包端网卡由 runner 自动探测（wire.FindXdpCapableNics）；探测不足时用例被跳过。

package bench

import "testing"

// BenchmarkXdpNativeSmoke 物理网卡 XDP 原生模式冒烟基线。
func BenchmarkXdpNativeSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireXdpNative, Level: LevelSmoke})
}

// BenchmarkXdpNativeSmallFlows 物理网卡 XDP 原生模式小流量基线。
func BenchmarkXdpNativeSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireXdpNative, Level: LevelSmallFlows})
}

// BenchmarkXdpNativeBigFlows 物理网卡 XDP 原生模式大流量基线。
func BenchmarkXdpNativeBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WireXdpNative, Level: LevelBigFlows})
}

// BenchmarkRawXdpNativeSmoke 物理网卡 XDP 原生模式纯计数（skip copy）冒烟基线。
func BenchmarkRawXdpNativeSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireXdpNative, Level: LevelSmoke, Mode: CaptureRaw})
}

// BenchmarkRawXdpNativeSmallFlows 物理网卡 XDP 原生模式纯计数（skip copy）小流量基线。
func BenchmarkRawXdpNativeSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireXdpNative, Level: LevelSmallFlows, Mode: CaptureRaw})
}

// BenchmarkRawXdpNativeBigFlows 物理网卡 XDP 原生模式纯计数（skip copy）大流量基线。
func BenchmarkRawXdpNativeBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WireXdpNative, Level: LevelBigFlows, Mode: CaptureRaw})
}
