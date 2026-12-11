package key

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// cryptoSourceValues 是 cryptoSource 枚举类的取值空间，复用主密钥来源常量。
var cryptoSourceValues = []string{CryptoSourceConfig, CryptoSourceKms}

// init 注册主密钥来源枚举类。
func init() {
	enum.Register(enum.Type{Name: "cryptoSource", Entries: enum.EntriesOf(cryptoSourceValues)})
}
