package config

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

const (
	// sameSiteLax 是跨站子请求默认不携带 Cookie 的策略值。
	sameSiteLax = "lax"
	// sameSiteStrict 是任何跨站请求都不携带 Cookie 的策略值。
	sameSiteStrict = "strict"
)

// cookieSameSiteValues 是 cookieSameSite 枚举类的取值空间；令牌 Cookie 不开放 none。
var cookieSameSiteValues = []string{sameSiteLax, sameSiteStrict}

// init 注册令牌 Cookie 的 SameSite 策略枚举类。
func init() {
	enum.Register(enum.Type{Name: "cookieSameSite", Entries: enum.EntriesOf(cookieSameSiteValues)})
}
