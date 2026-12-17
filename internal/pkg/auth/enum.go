package auth

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// accessKeyDomainValues 是 accessKeyDomain 枚举类的取值空间，直接复用访问密钥全部可用领域的
// 具名类型切片（Domain），使枚举类与视图层 / 模型层字段共用同一取值来源。
var accessKeyDomainValues = AllDomains()

// init 注册访问密钥可用领域枚举类。
func init() {
	enum.Register(enum.Type{Name: "accessKeyDomain", Entries: enum.EntriesOf(accessKeyDomainValues)})
}
