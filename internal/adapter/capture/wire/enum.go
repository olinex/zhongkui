package wire

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// backendValues 是抓包后端枚举类的取值空间，唯一来源是本包声明的 Backend 常量。
var backendValues = []Backend{
	BackendAuto,
	BackendPlatform,
	BackendXDP,
	BackendAfpacket,
	BackendLibpcap,
}

// init 注册抓包后端枚举类：capture.wire.backend 以 binding:"enum=captureWireBackend"
// 引用同一份取值，不再在配置结构体上就地书写白名单。
func init() {
	enum.Register(enum.Type{Name: "captureWireBackend", Entries: enum.EntriesOf(backendValues)})
}
