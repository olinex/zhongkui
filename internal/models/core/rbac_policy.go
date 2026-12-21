package core

import (
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// IsTenantMember 报告用户是否在给定的全部租户都具备成员关系（g 行），
// "*" 视为通配全部租户。仅做租户归属判定，不做接口权限判定（后者由 Casbin 的 p 行完成）；
// 认证期（单个租户）与写路径（批量租户）共用本函数，保证「账号能否进入该租户」只有一处口径。
//
// 一次查询取回用户全部成员关系租户后在内存中判定覆盖，避免按租户逐个查库。
//
// 参数:
//   - db: 核心数据库连接
//   - unionID: 用户统一标识
//   - tenants: 目标租户集合；为空（或含空串）时恒为 false（失败关闭）
//
// 返回:
//   - bool: 全部目标租户都被成员关系覆盖（或持有 "*"）时为 true
//   - error: 查询失败
func IsTenantMember(db *database.DB, unionID string, tenants ...string) (bool, error) {
	if len(tenants) == 0 {
		return false, nil
	}
	var granted []string
	// 成员关系即 g 行：v2 为成员关系所属租户，"*" 表示全部租户
	if err := db.Model(&RbacPolicy{}).
		Where("ptype = ? AND v0 = ?", base.GroupLabel, unionID).
		Distinct("v2").
		Pluck("v2", &granted).Error; err != nil {
		return false, errors.WithStack(err)
	}
	allowed := make(map[string]struct{}, len(granted))
	for _, tenant := range granted {
		allowed[tenant] = struct{}{}
	}
	// 通配成员关系对任意租户成立，直接放行（空串属非法输入，仍拒绝）
	if _, wide := allowed[base.WideMatchLabel]; wide {
		for _, tenant := range tenants {
			if tenant == "" {
				return false, nil
			}
		}
		return true, nil
	}
	for _, tenant := range tenants {
		if _, ok := allowed[tenant]; tenant == "" || !ok {
			return false, nil
		}
	}
	return true, nil
}

// GroupKey 返回用户组节点键，格式为 group:<owner_tenant>/<name>。
//
// 参数:
//   - owner: 用户组归属租户（system 表示平台系统用户组，* 表示共享内置用户组）
//   - name: 用户组名称
func GroupKey(owner, name string) string {
	return "group:" + owner + "/" + name
}

// RbacPolicy 表示基于角色的访问控制策略
// 该结构体遵循 Casbin RBAC 模型，支持策略(policy)和组(group)两种类型；
// 鉴权链固定为「用户 → 用户组 → p 行」，角色不参与鉴权，绝不写入本表。
// 数据库表名默认为"rbac_policies"，唯一索引为 uq_rbac_policies_ptype_v0_v1_v2_v3
type RbacPolicy struct {
	database.BaseModel

	// Ptype 策略类型，只能是'p'(policy)或'g'(group)
	// 'p'表示权限策略，'g'表示用户与用户组的成员关系
	Ptype string `gorm:"type:CHAR(1)"`

	// V0 策略的第一个参数
	// 当Ptype='p'时：表示用户组节点（group:<owner_tenant>/<name>）
	// 当Ptype='g'时：表示用户联合ID(user union id)
	V0 string `gorm:"type:VARCHAR(128)"`

	// V1 策略的第二个参数
	// 当Ptype='p'时：表示目标对象名(target object name)
	// 当Ptype='g'时：表示用户组节点（group:<owner_tenant>/<name>）
	V1 string `gorm:"type:VARCHAR(512)"`

	// V2 策略的第三个参数
	// 当Ptype='p'时：表示操作名(action name)
	// 当Ptype='g'时：表示租户(tenant)
	V2 string `gorm:"type:VARCHAR(64)"`

	// V3 策略的第四个参数
	// 当Ptype='p'时：表示租户(tenant)
	// 当Ptype='g'时：留空
	V3 string `gorm:"type:VARCHAR(64)"`

	// V4 策略的第五个参数
	// 为 gorm-adapter 的 CasbinRule 结构预留（INSERT 会携带 v4 列），当前模型不使用，留空
	V4 string `gorm:"type:VARCHAR(16)"`

	// V5 策略的第六个参数
	// 为 gorm-adapter 的 CasbinRule 结构预留（INSERT 会携带 v5 列），当前模型不使用，留空
	V5 string `gorm:"type:VARCHAR(64)"`
}

// TableName 返回 RbacPolicy 对应的数据库表名。
func (m *RbacPolicy) TableName() string {
	return "rbac_policies"
}

// NewGroupPolicy 创建新的权限策略实例
// 策略定义了一个用户组对特定目标对象在指定租户下的操作权限
//
// 参数:
//   - groupKey: 用户组节点（group:<owner_tenant>/<name>），表示拥有权限的用户组
//   - target: 目标对象名，表示被访问的资源
//   - action: 操作名，表示对资源的操作类型
//   - nsp: 租户，"*" 表示在任意租户生效
//
// 返回:
//   - *RbacPolicy: 新创建的权限策略实例
func NewGroupPolicy(groupKey, target, action, nsp string) *RbacPolicy {
	return &RbacPolicy{
		Ptype: base.PolicyLabel,
		V0:    groupKey,
		V1:    target,
		V2:    action,
		V3:    nsp,
	}
}

// NewUserPolicy 创建新的用户策略实例
// 用户策略定义了用户与用户组节点在特定租户下的成员关系
//
// 参数:
//   - unionID: 用户联合ID，唯一标识用户
//   - groupKey: 用户组节点（group:<owner_tenant>/<name>）
//   - nsp: 成员关系租户，系统用户组使用 "*"
//
// 返回:
//   - *RbacPolicy: 新创建的用户策略实例
func NewUserPolicy(unionID serializer.HexUUID, groupKey, nsp string) *RbacPolicy {
	return &RbacPolicy{
		Ptype: base.GroupLabel,
		V0:    unionID.String(),
		V1:    groupKey,
		V2:    nsp,
	}
}

// RbacPolicyTemplate 表示RBAC策略模板
// 用于预定义可用的目标对象和操作组合，确保策略的一致性
// 数据库表名默认为"rbac_policy_templates"，通过uniqueIndex:uq_rbac_policy_templates_target_action确保唯一性
type RbacPolicyTemplate struct {
	database.BaseModel

	// Target 目标对象名，表示被访问的资源
	// 最大长度512字符，与Action字段共同构成唯一索引
	Target string `gorm:"type:VARCHAR(512)"`

	// Action 操作名，表示对资源的操作类型
	// 最大长度64字符，与Target字段共同构成唯一索引
	Action string `gorm:"type:VARCHAR(64)"`

	// Scope 适用范围，取值 system（平台接口权限点）或 tenant（租户 / 业务接口权限点）
	Scope string `gorm:"type:VARCHAR(16)"`
}

// TableName 返回 RbacPolicyTemplate 对应的数据库表名。
func (m *RbacPolicyTemplate) TableName() string {
	return "rbac_policy_templates"
}

// NewRbacPolicyTemplate 创建新的RBAC策略模板实例
//
// 参数:
//   - target: 目标对象名，表示被访问的资源
//   - action: 操作名，表示对资源的操作类型
//   - scope: 适用范围（system / tenant）
//
// 返回:
//   - *RbacPolicyTemplate: 新创建的策略模板实例
func NewRbacPolicyTemplate(target, action, scope string) *RbacPolicyTemplate {
	return &RbacPolicyTemplate{
		Target: target,
		Action: action,
		Scope:  scope,
	}
}
