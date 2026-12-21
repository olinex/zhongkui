package core

import (
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// Group 表示系统中的用户组实体。
// 组用于对用户进行逻辑分组，便于权限管理和资源分配；
// 用户组是 Casbin 的权限主体，其 p 行由关联角色的权限模板物化生成。
type Group struct {
	database.BaseModel
	// OwnerTenant 是用户组归属租户
	// system 表示平台系统用户组，* 表示共享内置用户组，其余为租户
	OwnerTenant string `gorm:"column:owner_tenant;type:VARCHAR(64);uniqueIndex:uq_groups_owner_tenant_name;index:idx_groups_owner_tenant"`
	// Name 是组名称，在归属租户内唯一，最大长度为32个字符，不能为空
	Name string `gorm:"type:VARCHAR(32);uniqueIndex:uq_groups_owner_tenant_name"`
	// Description 是组的可选描述信息，最大长度为256个字符
	Description string `gorm:"type:VARCHAR(256)"`
	// Builtin 表示是否为内置用户组，内置组不可删除、改名或修改角色关联
	Builtin bool `gorm:"type:BOOLEAN"`
}

// TableName 返回 Group 对应的数据库表名。
func (m *Group) TableName() string {
	return "groups"
}

// GroupRole 表示用户组与角色的关联关系。
// 角色是一组权限模板的集合，关联后由物化服务生成用户组的 p 行。
type GroupRole struct {
	database.BaseModel
	// GroupID 用户组 ID
	GroupID uint `gorm:"column:group_id;type:INT;uniqueIndex:uq_group_roles_group_id_role_id"`
	// RoleID 角色 ID，与 GroupID 组合唯一
	RoleID uint `gorm:"column:role_id;type:INT;uniqueIndex:uq_group_roles_group_id_role_id"`
}

// TableName 返回 GroupRole 对应的数据库表名。
func (m *GroupRole) TableName() string {
	return "group_roles"
}
