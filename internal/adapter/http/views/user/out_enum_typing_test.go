package user

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/auth"
)

// 编译期守卫：访问密钥输出项与创建 / 更新入参的可用领域必须使用 auth.Domain
// （枚举类 accessKeyDomain），字段回退为基础类型（如 []string）都会使本文件编译失败。
var (
	_ []auth.Domain = UserAccessKeyOut{}.Domains
	_ []auth.Domain = UserAccessKeyCreateIn{}.Domains
	_ []auth.Domain = UserAccessKeyUpdateIn{}.Domains
)
