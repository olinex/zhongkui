package admin

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// 编译期守卫：权限模板输出项的适用范围字段必须使用 base.TemplateScope（枚举类 templateScope），
// 字段回退为基础类型（如 string）会使本文件编译失败。
var (
	_ base.TemplateScope = RolePermissionDetailOut{}.Scope
	_ base.TemplateScope = RbacPolicyTemplateDetailOut{}.Scope
)
