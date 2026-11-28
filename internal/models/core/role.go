package core

import (
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// Role 表示角色实体。
// 角色是一组权限模板的集合，只用于写入期生成用户组的 p 行，不参与运行时鉴权。
type Role struct {
	database.BaseModel
	// OwnerNamespace 是角色归属命名空间
	// system 表示平台角色，* 表示共享角色模板，其余为租户命名空间
	OwnerNamespace string `gorm:"column:owner_namespace;type:VARCHAR(64);uniqueIndex:uq_roles_owner_namespace_name"`
	// Name 是角色名称，在归属命名空间内唯一，最大长度为32个字符，不能为空
	Name string `gorm:"type:VARCHAR(32);uniqueIndex:uq_roles_owner_namespace_name"`
	// Description 是角色的可选描述信息，最大长度为256个字符
	Description string `gorm:"type:VARCHAR(256)"`
	// Builtin 表示是否为内置角色，内置角色不可经管理接口修改
	Builtin bool `gorm:"type:BOOLEAN"`
}

// RolePermission 表示角色与权限模板的关联关系。
type RolePermission struct {
	database.BaseModel
	// RoleID 角色 ID
	RoleID uint `gorm:"column:role_id;type:INT;uniqueIndex:uq_role_permissions_role_id_template_id"`
	// TemplateID 权限模板 ID，与 RoleID 组合唯一
	TemplateID uint `gorm:"column:template_id;type:INT;uniqueIndex:uq_role_permissions_role_id_template_id"`
}
