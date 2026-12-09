package tag

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// fingerprintDimensionValues 是 fingerprintDimension 枚举类的取值空间，
// 仅包含 TCP 客户端与服务端指纹签名维度，不包含 API 维度。
var fingerprintDimensionValues = []string{
	string(DimensionFPTcpClientSig),
	string(DimensionFPTcpServerSig),
}

// init 注册指纹签名统计可用的维度枚举类。
func init() {
	enum.Register(enum.Type{Name: "fingerprintDimension", Entries: enum.EntriesOf(fingerprintDimensionValues)})
}
