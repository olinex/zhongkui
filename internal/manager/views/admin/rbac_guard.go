package admin

import (
	// 第三方
	"github.com/casbin/casbin/v2"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/rbac"
)

// isSuperuser 判断用户是否为超级管理员（持有 system/superuser 用户组在 "*" 的成员关系）。
//
// 参数:
//   - enforcer: Casbin 策略引擎
//   - unionID: 用户 UnionID
//
// 返回值:
//   - bool: 是超级管理员返回 true
func isSuperuser(enforcer *casbin.SyncedEnforcer, unionID string) bool {
	ok, err := enforcer.HasGroupingPolicy(
		unionID,
		core.GroupKey(base.SystemNamespace, base.SuperuserGroup),
		base.WideMatchLabel,
	)
	return err == nil && ok
}

// reservedRoleOrGroupNames 是内置角色 / 用户组名称，租户侧禁止创建同名对象。
//
// 内置对象分别归属 system 与共享 "*"，但在请求命名空间内按名称解析时本命名空间优先；
// 若允许租户创建同名对象，会遮蔽内置对象并造成管理语义歧义。
var reservedRoleOrGroupNames = map[string]struct{}{
	base.SuperuserGroup:          {},
	base.AdminGroup:              {},
	base.DefaultGroup:            {},
	base.TenantAdminGroup:        {},
	base.PlatformOpsGroup:        {},
	base.TenantOpsGroup:          {},
	base.TenantOperationGroup:    {},
	base.TenantReportReaderGroup: {},
	base.TrafficCollectorGroup:   {},
}

// ensureReservedNameFree 校验租户侧创建的角色 / 用户组名称不与内置名称冲突。
//
// 参数:
//   - name: 待创建的角色或用户组名称
//
// 返回值:
//   - *response.CodeError: 命中保留名时返回保护错误，否则返回 nil
func ensureReservedNameFree(name string) *response.CodeError {
	if _, ok := reservedRoleOrGroupNames[name]; ok {
		return response.ErrProtectedAccount
	}
	return nil
}

// ensureNotSelfModification 禁止操作者修改自身的成员关系。
//
// 参数:
//   - actor: 操作者 UnionID
//   - targetUnionID: 目标用户 UnionID
//
// 返回值:
//   - *response.CodeError: 目标为自身时返回越权错误，否则返回 nil
func ensureNotSelfModification(actor, targetUnionID string) *response.CodeError {
	if actor == targetUnionID {
		return response.ErrPrivilegeEscalationDenied
	}
	return nil
}

// ensureGroupAssignable 校验目标用户组是否允许在请求命名空间内被操作（关联角色、增删成员）。
//
// 规则:
//   - system 命名空间仅允许操作归属 system 的平台用户组；
//   - 租户命名空间允许操作归属本租户的用户组与归属 * 的共享内置用户组；
//   - 其他归属（含 tenant 操作 system 组、操作其他租户组）一律拒绝。
//
// 参数:
//   - group: 目标用户组
//   - namespace: 请求命名空间
//
// 返回值:
//   - *response.CodeError: 不允许时返回越权错误，否则返回 nil
func ensureGroupAssignable(group *core.Group, namespace string) *response.CodeError {
	if group == nil {
		return response.ErrPrivilegeEscalationDenied
	}
	if namespace == base.SystemNamespace {
		if group.OwnerNamespace != base.SystemNamespace {
			return response.ErrPrivilegeEscalationDenied
		}
		return nil
	}
	switch group.OwnerNamespace {
	case base.SystemNamespace:
		return response.ErrPrivilegeEscalationDenied
	case base.WideMatchLabel, namespace:
		return nil
	default:
		return response.ErrPrivilegeEscalationDenied
	}
}

// ensureCanLinkRoleToGroup 校验用户组关联角色的归属合法性与权限包含性。
//
// 归属规则: system 用户组只能关联 system 角色；共享用户组只能关联共享角色；
// 租户用户组可关联同命名空间角色或共享角色。
// 包含性: 操作者必须具备该角色全部权限模板（按角色归属的物化命名空间判定）。
//
// 参数:
//   - db: 数据库连接
//   - enforcer: Casbin 策略引擎
//   - actor: 操作者 UnionID
//   - group: 目标用户组
//   - role: 目标角色
//
// 返回值:
//   - *response.CodeError: 归属或包含性不满足时返回越权错误，否则返回 nil
func ensureCanLinkRoleToGroup(
	db *database.DB,
	enforcer *casbin.SyncedEnforcer,
	actor string,
	group *core.Group,
	role *core.Role,
) *response.CodeError {
	if group == nil || role == nil {
		return response.ErrPrivilegeEscalationDenied
	}
	if !roleLinkableByGroup(group.OwnerNamespace, role.OwnerNamespace) {
		return response.ErrPrivilegeEscalationDenied
	}

	templates := make([]core.RbacPolicyTemplate, 0)
	if err := db.Table("role_permissions AS rp").
		Select("t.*").
		Joins("JOIN rbac_policy_templates AS t ON t.id = rp.template_id").
		Where("rp.role_id = ?", role.ID).
		Scan(&templates).Error; err != nil {
		return response.CreateAccidentError(err)
	}
	nsp := rbac.MaterializeNamespace(group.OwnerNamespace)
	for _, template := range templates {
		if ok, err := enforcer.Enforce(actor, template.Target, template.Action, nsp); err != nil || !ok {
			return response.ErrPrivilegeEscalationDenied
		}
	}
	return nil
}

// roleLinkableByGroup 判断用户组归属与角色归属是否允许关联。
//
// 参数:
//   - groupOwner: 用户组归属命名空间
//   - roleOwner: 角色归属命名空间
//
// 返回值:
//   - bool: 允许关联返回 true
func roleLinkableByGroup(groupOwner, roleOwner string) bool {
	switch groupOwner {
	case base.SystemNamespace:
		return roleOwner == base.SystemNamespace
	case base.WideMatchLabel:
		return roleOwner == base.WideMatchLabel
	default:
		return roleOwner == groupOwner || roleOwner == base.WideMatchLabel
	}
}

// ensureCanAddUserToGroup 校验把目标用户加入目标用户组是否允许。
//
// 规则: 目标用户必须在请求命名空间可见（归属该命名空间或已存在命名空间内的成员关系）；
// 用户组必须归属该命名空间或为共享内置组；操作者必须具备该用户组当前全部 p 行权限。
//
// 参数:
//   - db: 数据库连接
//   - enforcer: Casbin 策略引擎
//   - actor: 操作者 UnionID
//   - target: 目标用户
//   - group: 目标用户组
//   - namespace: 请求命名空间
//
// 返回值:
//   - *response.CodeError: 不允许时返回越权错误，否则返回 nil
func ensureCanAddUserToGroup(
	db *database.DB,
	enforcer *casbin.SyncedEnforcer,
	actor string,
	target *core.User,
	group *core.Group,
	namespace string,
) *response.CodeError {
	if target == nil || group == nil {
		return response.ErrPrivilegeEscalationDenied
	}
	if !userVisibleInNamespace(db, target, namespace) {
		return response.ErrPrivilegeEscalationDenied
	}
	if err := ensureGroupAssignable(group, namespace); err != nil {
		return err
	}
	return ensureCanGrantGroup(db, enforcer, actor, group, namespace)
}

// ensureCanGrantGroup 校验操作者是否具备该用户组当前全部 p 行权限。
//
// 「把别人加入用户组」与「签发邀请让他人加入用户组」是同一类授权：两者都会让操作者
// 间接把自己的权限转授出去，故共用同一包含性判定。
//
// 参数:
//   - db: 数据库连接
//   - enforcer: Casbin 策略引擎
//   - actor: 操作者 UnionID
//   - group: 目标用户组
//   - namespace: 请求命名空间（用于按命名空间执行 Enforce）
//
// 返回值:
//   - *response.CodeError: 不具备该组全部权限时返回越权错误，否则返回 nil
func ensureCanGrantGroup(
	db *database.DB,
	enforcer *casbin.SyncedEnforcer,
	actor string,
	group *core.Group,
	namespace string,
) *response.CodeError {
	if group == nil {
		return response.ErrPrivilegeEscalationDenied
	}
	policies := make([]core.RbacPolicy, 0)
	if err := db.Where("ptype = ? AND v0 = ?", base.PolicyLabel, core.GroupKey(group.OwnerNamespace, group.Name)).
		Find(&policies).Error; err != nil {
		return response.CreateAccidentError(err)
	}
	for _, policy := range policies {
		if ok, err := enforcer.Enforce(actor, policy.V1, policy.V2, namespace); err != nil || !ok {
			return response.ErrPrivilegeEscalationDenied
		}
	}
	return nil
}

// ensureCanGrantTemplate 校验向角色增删权限模板是否允许。
//
// 规则: system / 共享角色只读；租户角色只能包含 scope=namespace 的模板；
// 操作者必须具备该模板权限（按角色归属的物化命名空间判定）。
// 增与删对称适用：减权会让持该角色全部用户失去该权限点，破坏性与授予等价，
// 故同样要求操作者自身持有该模板，避免仅持「角色管理」权限者清空任意角色的权限集。
//
// 参数:
//   - enforcer: Casbin 策略引擎
//   - actor: 操作者 UnionID
//   - role: 目标角色
//   - template: 目标权限模板
//
// 返回值:
//   - *response.CodeError: 不允许时返回越权或保护错误，否则返回 nil
func ensureCanGrantTemplate(
	enforcer *casbin.SyncedEnforcer,
	actor string,
	role *core.Role,
	template *core.RbacPolicyTemplate,
) *response.CodeError {
	if role == nil || template == nil {
		return response.ErrPrivilegeEscalationDenied
	}
	if role.Builtin || role.OwnerNamespace == base.SystemNamespace || role.OwnerNamespace == base.WideMatchLabel {
		return response.ErrProtectedAccount
	}
	if template.Scope != base.ScopeNamespace {
		return response.ErrPrivilegeEscalationDenied
	}
	nsp := rbac.MaterializeNamespace(role.OwnerNamespace)
	if ok, err := enforcer.Enforce(actor, template.Target, template.Action, nsp); err != nil || !ok {
		return response.ErrPrivilegeEscalationDenied
	}
	return nil
}

// ensureCanOperateAccount 校验操作者是否有权对目标账号执行账号级操作。
//
// 规则：非超级管理员不得对超级管理员账号执行改密、改资料、重置前端配置等账号级操作。
//
// 参数:
//   - c: Gin 上下文（用于取得当前操作者）
//   - enforcer: Casbin 策略引擎
//   - target: 目标账号
//
// 返回值:
//   - *response.CodeError: 不允许时返回保护错误，否则返回 nil
func ensureCanOperateAccount(c *gin.Context, enforcer *casbin.SyncedEnforcer, target *core.User) *response.CodeError {
	actor, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		return codeErr
	}
	if isSuperuser(enforcer, target.UnionID.String()) && !isSuperuser(enforcer, actor.UnionID.String()) {
		return response.ErrProtectedAccount
	}
	return nil
}

// ensureNotSelfDeactivation 禁止操作者停用自己的账号。
//
// 停用自己会让当前会话在下一次鉴权时失效，且若操作者是租户唯一管理员将直接锁死该租户；
// 账号停用只允许作用于其他账号（超级管理员同样受此约束，避免误操作锁死平台）。
//
// 参数:
//   - c: Gin 上下文（用于取得当前操作者）
//   - targetUnionID: 目标账号 UnionID
//
// 返回值:
//   - *response.CodeError: 目标为自身时返回保护错误，否则返回 nil
func ensureNotSelfDeactivation(c *gin.Context, targetUnionID string) *response.CodeError {
	actor, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		return codeErr
	}
	if actor.UnionID.String() == targetUnionID {
		return response.ErrProtectedAccount
	}
	return nil
}

// ensureNotLastGroupAdmin 在停用账号或移除成员关系前，保证目标用户组在指定命名空间
// 仍留有启用的成员。
//
// 仅当目标用户当前是该用户组的成员（g 行存在于该命名空间）时才统计启用成员数，
// 统计结果不大于 1 时拒绝操作，避免把最后一个管理员移出租户导致无人可治理。
//
// 参数:
//   - db: 数据库连接
//   - unionID: 目标用户 UnionID
//   - groupKey: 用户组节点（group:<owner_namespace>/<name>）
//   - nsp: 成员关系命名空间（系统组为 "*"，共享组为租户命名空间）
//
// 返回值:
//   - *response.CodeError: 目标为该命名空间最后一名启用管理员时返回保护错误，否则返回 nil
func ensureNotLastGroupAdmin(db *database.DB, unionID, groupKey, nsp string) *response.CodeError {
	var membership int64
	if err := db.Model(&core.RbacPolicy{}).
		Where("ptype = ? AND v0 = ? AND v1 = ? AND v2 = ?", base.GroupLabel, unionID, groupKey, nsp).
		Count(&membership).Error; err != nil {
		return response.CreateAccidentError(err)
	}
	if membership == 0 {
		return nil
	}

	var enabled int64
	if err := db.Table("users AS u").
		Joins("JOIN rbac_policies AS g ON g.ptype = ? AND g.v0 = u.union_id::text", base.GroupLabel).
		Where("g.v1 = ? AND g.v2 = ? AND u.active = true AND u.deleted_at IS NULL", groupKey, nsp).
		Distinct("u.id").
		Count(&enabled).Error; err != nil {
		return response.CreateAccidentError(err)
	}
	if enabled <= 1 {
		return response.ErrProtectedAccount
	}
	return nil
}

// ensureNotLastSuperuser 在移除成员关系或停用账号前，保证系统仍有启用的超级管理员。
//
// 系统用户组的成员关系物化在 "*"，故按该命名空间统计。
//
// 参数:
//   - db: 数据库连接
//   - unionID: 目标用户 UnionID
//
// 返回值:
//   - *response.CodeError: 目标为最后一名启用超级管理员时返回保护错误，否则返回 nil
func ensureNotLastSuperuser(db *database.DB, unionID string) *response.CodeError {
	return ensureNotLastGroupAdmin(
		db,
		unionID,
		core.GroupKey(base.SystemNamespace, base.SuperuserGroup),
		base.WideMatchLabel,
	)
}

// ensureNotLastTenantAdmin 在停用账号或移除成员关系前，保证该命名空间仍有启用的租户管理员。
//
// 共享内置组 tenant-admin 的成员关系按租户命名空间绑定（g 行 v2=命名空间），
// 故按请求命名空间统计；租户把自己锁死后只能由平台超管救援，故与超管同等保护。
//
// 参数:
//   - db: 数据库连接
//   - unionID: 目标用户 UnionID
//   - namespace: 请求命名空间
//
// 返回值:
//   - *response.CodeError: 目标为该命名空间最后一名启用租户管理员时返回保护错误，否则返回 nil
func ensureNotLastTenantAdmin(db *database.DB, unionID, namespace string) *response.CodeError {
	return ensureNotLastGroupAdmin(
		db,
		unionID,
		core.GroupKey(base.WideMatchLabel, base.TenantAdminGroup),
		namespace,
	)
}

// ensureBuiltinProtected 校验内置对象不可经管理接口删除或修改。
//
// 参数:
//   - builtin: 目标对象是否为内置对象
//
// 返回值:
//   - *response.CodeError: 内置对象返回保护错误，否则返回 nil
func ensureBuiltinProtected(builtin bool) *response.CodeError {
	if builtin {
		return response.ErrProtectedAccount
	}
	return nil
}

// userVisibleInNamespace 判断用户是否在指定命名空间可见：
// 归属该命名空间，或已在该命名空间存在成员关系。
//
// 参数:
//   - db: 数据库连接
//   - user: 目标用户
//   - namespace: 请求命名空间
//
// 返回值:
//   - bool: 可见返回 true
func userVisibleInNamespace(db *database.DB, user *core.User, namespace string) bool {
	if user == nil {
		return false
	}
	if user.OwnerNamespace == namespace {
		return true
	}
	var count int64
	if err := db.Model(&core.RbacPolicy{}).
		Where("ptype = ? AND v0 = ? AND v2 = ?", base.GroupLabel, user.UnionID.String(), namespace).
		Count(&count).Error; err != nil {
		return false
	}
	return count > 0
}

// membershipNamespace 返回成员关系 g 行的命名空间：
// system 用户组的成员关系恒为 "*"（在任意命名空间生效），其余用户组使用请求命名空间。
//
// 参数:
//   - group: 目标用户组
//   - namespace: 请求命名空间
//
// 返回值:
//   - string: 成员关系命名空间
func membershipNamespace(group *core.Group, namespace string) string {
	if group != nil && group.OwnerNamespace == base.SystemNamespace {
		return base.WideMatchLabel
	}
	return namespace
}

// resolveRoleOwner 返回在指定请求命名空间下可解析的角色归属优先级：
// 请求命名空间本身优先，其次共享角色 "*"；system 命名空间只解析 system 角色。
//
// 参数:
//   - namespace: 请求命名空间
//
// 返回值:
//   - []string: 按优先级排列的候选归属
func resolveRoleOwner(namespace string) []string {
	if namespace == base.SystemNamespace {
		return []string{base.SystemNamespace}
	}
	return []string{namespace, base.WideMatchLabel}
}

// findRoleByName 在请求命名空间下按名称解析角色（本命名空间优先，其次共享角色）。
//
// 参数:
//   - db: 数据库连接
//   - namespace: 请求命名空间
//   - name: 角色名称
//
// 返回值:
//   - *core.Role: 命中的角色
//   - error: 未命中或查询失败时返回错误
func findRoleByName(db *database.DB, namespace, name string) (*core.Role, error) {
	var role core.Role
	// 单次查询完成「本命名空间优先、共享角色兜底」：WHERE 收窄到候选归属，
	// 再按是否命中请求命名空间排序取首行，避免按候选归属逐个回库（N 次往返）。
	err := db.Where("owner_namespace IN ? AND name = ?", resolveRoleOwner(namespace), name).
		Order(gorm.Expr("owner_namespace = ? DESC", namespace)).
		Take(&role).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, errors.WithStack(err)
	}
	return &role, nil
}
