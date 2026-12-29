//go:build linux

package wire

import (
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

// NewPlatformWire 尝试创建平台原生抓包实现。
// 降级顺序：XDP（AF_XDP + Native → AF_XDP + Generic）→ afpacket。
func NewPlatformWire(config *reporter_v1.Config, opts Options) (Wire, error) {
	wire, err := NewXdpWire(config, opts)
	if err == nil {
		return wire, nil
	}
	xdpErr := errors.WithStack(err)

	wire, err = NewAfpacketWire(config)
	if err == nil {
		return wire, nil
	}

	return nil, errors.Newf("xdp: %v, afpacket: %v", xdpErr, err)
}

// newBackendWire 创建显式指定的抓包后端；该后端不可用时直接返回错误，不做跨后端降级。
func newBackendWire(backend Backend, config *reporter_v1.Config, opts Options) (Wire, error) {
	switch backend {
	case BackendPlatform:
		return NewPlatformWire(config, opts)
	case BackendXDP:
		return NewXdpWire(config, opts)
	case BackendAfpacket:
		return NewAfpacketWire(config)
	case BackendLibpcap:
		return NewLibpcapWire(config)
	}
	return nil, errors.Newf("capture.wire.backend %q is not available on linux", backend)
}
