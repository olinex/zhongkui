package admin

import (
	"time"

	// 第三方
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	viewsutils "zhongkuisec.com/zhongkui/internal/manager/views/utils"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/rbac"
)

// GroupUpdateIn 定义用户组更新输入结构体。
// 用户组名创建后不可修改，管理接口只允许更新描述信息。
type GroupUpdateIn struct {
	// Description 用户组描述，长度限制为 6-256 个字符
	Description string `json:"description" binding:"required,min=6,max=256"`
}

// GroupCreateIn 定义用户组创建输入结构体。
// 组名限定字母、数字与 _-，创建后不可改名。
type GroupCreateIn struct {
	GroupUpdateIn

	// Name 用户组名称，在归属命名空间内唯一，长度限制为 3-32 个字符
	Name string `json:"name" binding:"required,min=3,max=32,alphanumspecial=_-"`
}

// GroupRoleIn 定义用户组关联 / 取消关联角色的输入结构体。
type GroupRoleIn struct {
	// RoleName 角色名称，按请求命名空间解析（本命名空间角色优先，其次共享角色）
	RoleName string `json:"roleName" binding:"required,min=3,max=32,alphanumspecial=_-"`
}

// GroupRoleDetailOut 定义用户组关联角色的输出结构体。
type GroupRoleDetailOut struct {
	utils.BaseItemOut

	// OwnerNamespace 角色归属命名空间
	OwnerNamespace string `json:"ownerNamespace"`

	// Name 角色名称
	Name string `json:"name"`

	// Builtin 是否为内置角色
	Builtin bool `json:"builtin"`
}

// GroupBaseDetailOut 定义用户组基础输出结构体。
type GroupBaseDetailOut struct {
	utils.BaseItemOut

	// OwnerNamespace 用户组归属命名空间
	OwnerNamespace string `json:"ownerNamespace"`

	// Name 用户组名称
	Name string `json:"name"`

	// Description 用户组描述
	Description string `json:"description"`

	// Builtin 是否为内置用户组
	Builtin bool `json:"builtin"`
}

// GroupDetailOut 定义用户组详情输出结构体，包含关联角色。
type GroupDetailOut struct {
	GroupBaseDetailOut

	// Roles 用户组关联的角色
	Roles []GroupRoleDetailOut `json:"roles"`
}

// GroupListOut 定义用户组列表输出结构体。
type GroupListOut struct {
	GroupBaseDetailOut

	// Roles 用户组关联的角色
	// gorm:"-"：角色由处理器按 group_id 第二趟批量回填，屏蔽 GORM 把该切片当作关联关系解析
	// （否则每次列表查询都会因无法推断外键而打出一条 schema 解析错误日志）
	Roles []GroupRoleDetailOut `json:"roles" gorm:"-"`

	utils.BaseTotalOut
}

// loadGroupRoles 通过一次 group_roles → roles 连接查询批量加载用户组关联角色，
// 返回 groupID → 角色列表 的映射，避免逐组或先查关联再查角色的多次往返。
// 每个入参 groupID 都预置空切片：关联集合的 JSON 恒为数组（`[]`），不出 `null`，
// 否则前端把详情直接绑定到表格时会因 null 而崩溃。
func loadGroupRoles(db *database.DB, groupIDs []uint) (map[uint][]GroupRoleDetailOut, error) {
	result := make(map[uint][]GroupRoleDetailOut, len(groupIDs))
	for _, id := range groupIDs {
		result[id] = []GroupRoleDetailOut{}
	}
	if len(groupIDs) == 0 {
		return result, nil
	}

	var rows []struct {
		GroupID        uint
		ID             uint
		CreatedAt      time.Time
		UpdatedAt      time.Time
		OwnerNamespace string
		Name           string
		Builtin        bool
	}
	if err := db.Table("group_roles").
		Select(`group_roles.group_id AS group_id,
			roles.id AS id,
			roles.created_at AS created_at,
			roles.updated_at AS updated_at,
			roles.owner_namespace AS owner_namespace,
			roles.name AS name,
			roles.builtin AS builtin`).
		Joins("JOIN roles ON roles.id = group_roles.role_id").
		Where("group_roles.group_id IN ?", groupIDs).
		Order("group_roles.group_id, roles.id").
		Scan(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}

	for _, row := range rows {
		result[row.GroupID] = append(result[row.GroupID], GroupRoleDetailOut{
			BaseItemOut: utils.BaseItemOut{
				ID:        row.ID,
				CreatedAt: row.CreatedAt,
				UpdatedAt: row.UpdatedAt,
			},
			OwnerNamespace: row.OwnerNamespace,
			Name:           row.Name,
			Builtin:        row.Builtin,
		})
	}
	return result, nil
}

// GroupListGet 处理用户组列表查询请求，按请求命名空间过滤归属，并返回关联角色。
func GroupListGet(c *gin.Context, deps views.Deps) {
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	var in views.GroupListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	items := make([]*GroupListOut, 0)
	// 用户组可见范围：system 命名空间只返回归属 system 的用户组；
	// 租户命名空间返回本租户与共享内置组。
	scope := db.Model(&core.Group{})
	if namespace == base.SystemNamespace {
		scope = scope.Where("owner_namespace = ?", base.SystemNamespace)
	} else {
		scope = scope.Where("owner_namespace IN ?", []string{namespace, base.WideMatchLabel})
	}
	if query, err := utils.BuildSearchCountQuery(scope, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := query.Find(&items).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	groupIDs := make([]uint, 0, len(items))
	for _, item := range items {
		groupIDs = append(groupIDs, item.ID)
	}
	roles, err := loadGroupRoles(db, groupIDs)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	for _, item := range items {
		item.Roles = roles[item.ID]
	}

	var total uint
	if len(items) > 0 {
		total = items[0].GetTotal()
	}
	projected := utils.ProjectSearchItems(items, &in, func(o **GroupListOut) any {
		return *o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// GroupDetailGet 处理用户组详情查询请求，返回用户组基本信息与关联角色。
func GroupDetailGet(c *gin.Context, deps views.Deps) {
	name, ok := views.GetRawParam(c, "name")
	if !ok {
		return
	}
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	db := deps.Core.Database(c)
	group, err := viewsutils.FindGroupByName(db, namespace, name)
	if err != nil {
		abortWithRbacError(c, rbacLookupError(err))
		return
	}
	roles, err := loadGroupRoles(db, []uint{group.ID})
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinW(c, GroupDetailOut{
		GroupBaseDetailOut: GroupBaseDetailOut{
			BaseItemOut: utils.BaseItemOut{
				ID:        group.ID,
				CreatedAt: group.CreatedAt,
				UpdatedAt: group.UpdatedAt,
			},
			OwnerNamespace: group.OwnerNamespace,
			Name:           group.Name,
			Description:    group.Description,
			Builtin:        group.Builtin,
		},
		Roles: roles[group.ID],
	})
}

// GroupCreate 处理用户组创建请求，归属请求命名空间；system 为保留命名空间，禁止创建用户组。
func GroupCreate(c *gin.Context, deps views.Deps) {
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	var in GroupCreateIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	if namespace == base.SystemNamespace || namespace == base.WideMatchLabel {
		response.ErrReservedNamespace.AbortWithGinH(c)
		return
	}
	if codeErr := ensureReservedNameFree(in.Name); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	if err := db.Create(&core.Group{
		OwnerNamespace: namespace,
		Name:           in.Name,
		Description:    in.Description,
		Builtin:        false,
	}).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// GroupUpdate 处理用户组描述更新请求；内置用户组不可修改，组名不可修改。
func GroupUpdate(c *gin.Context, deps views.Deps) {
	name, ok := views.GetRawParam(c, "name")
	if !ok {
		return
	}
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	var in GroupUpdateIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	group, err := viewsutils.FindGroupByName(db, namespace, name)
	if err != nil {
		abortWithRbacError(c, rbacLookupError(err))
		return
	}
	if codeErr := ensureBuiltinProtected(group.Builtin); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	result := db.Model(&core.Group{}).
		Where("id = ? AND owner_namespace = ?", group.ID, group.OwnerNamespace).
		Update("description", in.Description)
	if result.Error != nil {
		response.CreateAccidentError(result.Error).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// GroupBatchDeleteIn 批量删除用户组的请求输入结构。
// Names 接受标量（单个组名）或数组（多个组名）。
type GroupBatchDeleteIn struct {
	// Names 待删除的用户组名称列表
	Names views.FlexList[string] `json:"names"`
}

// GroupBatchDelete 批量删除用户组。
// 内置用户组拒绝删除；删除前经引擎清理该组节点的 p 行与成员关系，
// 随后删除 groups 行（外键级联清理 group_roles）。
func GroupBatchDelete(c *gin.Context, deps views.Deps) {
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	var in GroupBatchDeleteIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	names := []string(in.Names)
	if !views.ValidFlexLen(c, names) {
		return
	}

	db := deps.Core.Database(c)
	enforcer := middlewares.GetRbacPolicy(c)
	// changed 标记本批是否真的产生了策略变更，整批结束后据此只广播一次。
	changed := false
	views.BatchExecute(c, names,
		func(name string) string { return name },
		func(name string) error {
			return rbac.WithWriteLock(func() error {
				group, err := viewsutils.FindGroupByName(db, namespace, name)
				if err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						// 组不存在视为成功跳过（幂等）
						return nil
					}
					return errors.WithStack(err)
				}
				if codeErr := ensureBuiltinProtected(group.Builtin); codeErr != nil {
					return codeErr
				}
				if group.OwnerNamespace != namespace {
					return response.ErrPrivilegeEscalationDenied
				}

				groupKey := core.GroupKey(group.OwnerNamespace, group.Name)
				if _, err := enforcer.RemoveFilteredPolicy(0, groupKey); err != nil {
					return errors.WithStack(err)
				}
				if _, err := enforcer.RemoveFilteredGroupingPolicy(1, groupKey); err != nil {
					return errors.WithStack(err)
				}
				if err := db.Delete(&core.Group{}, group.ID).Error; err != nil {
					return errors.WithStack(err)
				}
				changed = true
				return nil
			})
		},
	)
	// DB 已提交且本地已清理：广播通知其它副本重载策略，失败仅告警降级。
	if changed {
		middlewares.BroadcastRbacChange(c, deps.RbacSync, "group-delete")
	}
}

// GroupRoleAdd 为用户组关联角色，写入 group_roles 后重新物化该用户组。
func GroupRoleAdd(c *gin.Context, deps views.Deps) {
	changeGroupRole(c, deps, true)
}

// GroupRoleRemove 取消用户组与角色的关联，删除 group_roles 后重新物化该用户组。
func GroupRoleRemove(c *gin.Context, deps views.Deps) {
	changeGroupRole(c, deps, false)
}

// changeGroupRole 处理用户组角色关联的增删共用逻辑。
//
// 参数:
//   - c: Gin 上下文
//   - deps: 注册期静态依赖
//   - add: true 表示关联，false 表示取消关联
func changeGroupRole(c *gin.Context, deps views.Deps, add bool) {
	name, ok := views.GetRawParam(c, "name")
	if !ok {
		return
	}
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	var in GroupRoleIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	actor, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	enforcer := middlewares.GetRbacPolicy(c)
	if err := rbac.WithWriteLock(func() error {
		group, err := viewsutils.FindGroupByName(db, namespace, name)
		if err != nil {
			return rbacLookupError(err)
		}
		if codeErr := ensureBuiltinProtected(group.Builtin); codeErr != nil {
			return codeErr
		}
		if codeErr := ensureGroupAssignable(group, namespace); codeErr != nil {
			return codeErr
		}
		role, err := findRoleByName(db, namespace, in.RoleName)
		if err != nil {
			return rbacLookupError(err)
		}
		if codeErr := ensureCanLinkRoleToGroup(db, enforcer, actor.UnionID.String(), group, role); codeErr != nil {
			return codeErr
		}

		if add {
			if err := db.Clauses(clause.OnConflict{DoNothing: true}).
				Create(&core.GroupRole{GroupID: group.ID, RoleID: role.ID}).Error; err != nil {
				return errors.WithStack(err)
			}
		} else {
			if err := db.Where("group_id = ? AND role_id = ?", group.ID, role.ID).
				Delete(&core.GroupRole{}).Error; err != nil {
				return errors.WithStack(err)
			}
		}
		_, _, err = rbac.ReconcileGroupLocked(db, enforcer, group.OwnerNamespace, group.Name)
		return err
	}); err != nil {
		abortWithRbacError(c, err)
		return
	}

	// DB 已提交且本地已物化：广播通知其它副本重载策略，失败仅告警降级。
	middlewares.BroadcastRbacChange(c, deps.RbacSync, "group-role")
	response.SimpleOK.AbortWithGinH(c)
}
