package config

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// SameSite 是令牌 Cookie 跨站策略的取值类型（cookie.sameSite 配置项与枚举类 cookieSameSite）。
type SameSite string

const (
	// sameSiteLax 是跨站子请求默认不携带 Cookie 的策略值。
	sameSiteLax SameSite = "lax"
	// sameSiteStrict 是任何跨站请求都不携带 Cookie 的策略值。
	sameSiteStrict SameSite = "strict"
)

// cookieSameSiteValues 是 cookieSameSite 枚举类的取值空间；令牌 Cookie 不开放 none。
var cookieSameSiteValues = []SameSite{sameSiteLax, sameSiteStrict}

// init 注册令牌 Cookie 的 SameSite 策略枚举类。
func init() {
	enum.Register(enum.Type{Name: "cookieSameSite", Entries: enum.EntriesOf(cookieSameSiteValues)})
}
