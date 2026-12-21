package bench

import (
	// 标准库
	"context"
	"testing"
)

// runBench 是 go test 基准入口的薄包装：短路跳过环境的用例，真实故障直接失败，
// 成功时把指标交给测试框架并追加到全局结果表。
func runBench(b *testing.B, c Case) {
	if testing.Short() && c.Level != LevelSmoke {
		b.Skip("skipping non-smoke case in short mode")
	}
	c.OnReplayStart = b.ResetTimer
	c.OnReplayEnd = b.StopTimer
	out, err := Run(context.Background(), c)
	if err != nil {
		b.Fatal(err)
	}
	if out.Status == StatusSkipped {
		b.Skip(out.SkipReason)
	}
	out.CaptureMetrics.ReportToBenchmark(b)
}

// BenchmarkLibpcapSmoke libpcap 常规基线冒烟。
func BenchmarkLibpcapSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireLibpcap, Level: LevelSmoke})
}

// BenchmarkLibpcapSmallFlows libpcap 常规基线小流量。
func BenchmarkLibpcapSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireLibpcap, Level: LevelSmallFlows})
}

// BenchmarkLibpcapBigFlows libpcap 常规基线大流量。
func BenchmarkLibpcapBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WireLibpcap, Level: LevelBigFlows})
}

// BenchmarkLibpcapSlowSmoke libpcap 慢速回放基线冒烟。
func BenchmarkLibpcapSlowSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireLibpcap, Level: LevelSmoke, Replay: ReplaySlow})
}

// BenchmarkLibpcapSlowSmallFlows libpcap 慢速回放基线小流量。
func BenchmarkLibpcapSlowSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireLibpcap, Level: LevelSmallFlows, Replay: ReplaySlow})
}

// BenchmarkRawLibpcapSmoke libpcap 纯计数（skip copy）基线冒烟。
func BenchmarkRawLibpcapSmoke(b *testing.B) {
	runBench(b, Case{Wire: WireLibpcap, Level: LevelSmoke, Mode: CaptureRaw})
}

// BenchmarkRawLibpcapSmallFlows libpcap 纯计数（skip copy）基线小流量。
func BenchmarkRawLibpcapSmallFlows(b *testing.B) {
	runBench(b, Case{Wire: WireLibpcap, Level: LevelSmallFlows, Mode: CaptureRaw})
}

// BenchmarkRawLibpcapBigFlows libpcap 纯计数（skip copy）基线大流量。
func BenchmarkRawLibpcapBigFlows(b *testing.B) {
	runBench(b, Case{Wire: WireLibpcap, Level: LevelBigFlows, Mode: CaptureRaw})
}
