//go:build !linux

// 本文件提供非 Linux 平台的 wire 构造与收发端点：仅支持 libpcap 与 platform 走环回，
// 其余 wire 返回 SkipError。

package bench

import (
	// 标准库
	"context"
	"runtime"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

// wireFactoryFor 返回非 Linux 平台可用的 wire 构造函数。
func wireFactoryFor(kind WireKind) (wireFactory, bool) {
	switch kind {
	case WireLibpcap:
		return func(_ context.Context, cfg *reporter_v1.Config) (wire.Wire, error) {
			return wire.NewLibpcapWire(cfg)
		}, true
	case WirePlatform:
		return func(ctx context.Context, cfg *reporter_v1.Config) (wire.Wire, error) {
			return wire.NewWire(ctx, cfg, newBenchLogger(), wire.Options{})
		}, true
	default:
		return nil, false
	}
}

// availableWires 返回非 Linux 平台支持的 wire 列表。
func availableWires() []WireKind {
	return []WireKind{WireLibpcap, WirePlatform}
}

// openEndpoint 在环回网卡上建立收发端点。
func openEndpoint(c Case) (endpoint, error) {
	switch c.Wire {
	case WireLibpcap, WirePlatform:
		dev := LoopbackName()
		if dev == "" {
			return endpoint{}, skipf("no loopback device found")
		}
		handle, err := OpenLoopback()
		if err != nil {
			return endpoint{}, skipf("failed to open %s for replay: %v (try running with sudo)", dev, err)
		}
		return endpoint{captureDev: dev, sendHandle: handle, close: func() { handle.Close() }}, nil
	default:
		return endpoint{}, skipf("wire %q is not supported on %s", c.Wire, runtime.GOOS)
	}
}
