//go:build darwin

package wire

import (
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
)

// NewPlatformWire 在 Darwin 平台创建基于 libpcap 的抓包实例；opts 仅影响 XDP 后端，在此忽略。
func NewPlatformWire(config *reporter_v1.Config, _ Options) (Wire, error) {
	return NewLibpcapWire(config)
}

// newBackendWire 创建显式指定的抓包后端；Darwin 上只有 libpcap 可用。
func newBackendWire(backend Backend, config *reporter_v1.Config, _ Options) (Wire, error) {
	switch backend {
	case BackendPlatform, BackendLibpcap:
		return NewLibpcapWire(config)
	}
	return nil, errors.Newf("capture.wire.backend %q is only available on linux", backend)
}
