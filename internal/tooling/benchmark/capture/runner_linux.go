//go:build linux

// 本文件提供 Linux 平台的 wire 构造与收发端点：环回、veth 网卡对（XDP）与物理网卡对
// （XDP Native）。端点不可用时返回 SkipError，由调用方决定打印告警并继续。

package bench

import (
	// 标准库
	"context"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

// wireFactoryFor 返回 Linux 平台可用的 wire 构造函数。
func wireFactoryFor(kind WireKind) (wireFactory, bool) {
	switch kind {
	case WireLibpcap:
		return func(_ context.Context, cfg *reporter_v1.Config) (wire.Wire, error) {
			return wire.NewLibpcapWire(cfg)
		}, true
	case WirePlatform:
		return func(ctx context.Context, cfg *reporter_v1.Config) (wire.Wire, error) {
			// 基准测试保持忙轮询，便于与引入空闲等待后的采集路径对照。
			return wire.NewWire(ctx, cfg, newBenchLogger(), wire.Options{})
		}, true
	case WireAfpacket:
		return func(_ context.Context, cfg *reporter_v1.Config) (wire.Wire, error) {
			return wire.NewAfpacketWire(cfg)
		}, true
	case WireXdp, WireXdpNative:
		return func(_ context.Context, cfg *reporter_v1.Config) (wire.Wire, error) {
			return wire.NewXdpWire(cfg, wire.Options{})
		}, true
	default:
		return nil, false
	}
}

// availableWires 返回 Linux 支持的 wire 列表。
func availableWires() []WireKind {
	return []WireKind{WireLibpcap, WirePlatform, WireAfpacket, WireXdp, WireXdpNative}
}

// openEndpoint 按 wire 建立收发端点：环回、veth 网卡对或物理网卡对。
func openEndpoint(c Case) (endpoint, error) {
	switch c.Wire {
	case WireLibpcap, WirePlatform, WireAfpacket:
		dev := LoopbackName()
		if dev == "" {
			return endpoint{}, skipf("no loopback device found")
		}
		handle, err := OpenLoopback()
		if err != nil {
			return endpoint{}, skipf("failed to open %s for replay: %v (try running with sudo)", dev, err)
		}
		return endpoint{captureDev: dev, sendHandle: handle, close: func() { handle.Close() }}, nil
	case WireXdp:
		capIface, sendIface, cleanup, err := SetupVethPair()
		if err != nil {
			return endpoint{}, skipf("failed to create veth pair: %v (try running with sudo)", err)
		}
		handle, err := OpenInterface(sendIface)
		if err != nil {
			cleanup()
			return endpoint{}, skipf("failed to open send interface %s: %v (try running with sudo)", sendIface, err)
		}
		return endpoint{captureDev: capIface, sendHandle: handle, close: func() {
			handle.Close()
			cleanup()
		}}, nil
	case WireXdpNative:
		capIface, sendIface := c.NicCap, c.NicSend
		if capIface == "" || sendIface == "" {
			nics := wire.FindXdpCapableNics(2)
			if len(nics) < 2 {
				return endpoint{}, skipf("xdp-native needs 2 AF_XDP capable physical NICs connected together, found %d (use --nic-cap/--nic-send to pin interfaces)", len(nics))
			}
			capIface, sendIface = nics[0], nics[1]
		}
		handle, err := OpenInterface(sendIface)
		if err != nil {
			return endpoint{}, skipf("failed to open send NIC %s: %v (try running with sudo)", sendIface, err)
		}
		return endpoint{captureDev: capIface, sendHandle: handle, close: func() { handle.Close() }}, nil
	default:
		return endpoint{}, skipf("wire %q is not supported on linux", c.Wire)
	}
}
