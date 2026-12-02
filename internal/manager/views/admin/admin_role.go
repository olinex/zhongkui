package admin

import (
	// 标准库
	"time"

	// 第三方
	"github.com/casbin/casbin/v2"
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/rbac"
)

// RoleUpdateIn 定义角色更新输入结构体。
// 角色名创建后不可修改，管理接口只允许更新描述信息。
type RoleUpdateIn struct {
	// Description 角色描述，长度限制为 6-256 个字符
	Description string `json:"description" binding:"required,min=6,max=256"`
}

// RoleCreateIn 定义角色创建输入结构体。
// 角色名限定字母、数字与 _-，创建后不可改名。
type RoleCreateIn struct {
	RoleUpdateIn

	// Name 角色名称，在归属命名空间内唯一，长度限制为 3-32 个字符
	Name string `json:"name" binding:"required,min=3,max=32,alphanumspecial=_-"`

	// Permissions 创建时直接关联的权限模板（以目标对象 + 操作定位）。
	// 可选：为空表示先建空角色、后续再增删模板；非空时与角色在同一事务内写入，
	// 任一模板不存在或不可授予则整体失败，不留下缺模板的角色。
	Permissions []RolePermissionIn `json:"permissions" binding:"dive"`
}

// RolePermissionIn 定义角色权限模板增删输入结构体。
// 以目标对象 + 操作定位权限模板。
type RolePermissionIn struct {
	// Target 目标对象名（如 web:/api/v1/admin/user/list）
	Target string `json:"target" binding:"required,min=1,max=512"`

	// Action 操作名（如 POST）
	Action string `json:"action" binding:"required,min=1,max=64"`
}

// RoleBatchDeleteIn 批量删除角色的请求输入结构。
// Names 接受标量（单个角色名）或数组（多个角色名）。
type RoleBatchDeleteIn struct {
	// Names 待删除的角色名称列表
	Names views.FlexList[string] `json:"names"`
}

// RolePermissionDetailOut 定义角色权限模板输出结构体。
type RolePermissionDetailOut struct {
	utils.BaseItemOut

	// Target 目标对象名
	Target string `json:"target"`

	// Action 操作名
	Action string `json:"action"`

	// Scope 模板适用范围（system / namespace）
	Scope string `json:"scope"`
}

// RoleBaseDetailOut 定义角色基础输出结构体。
type RoleBaseDetailOut struct {
	utils.BaseItemOut

	// OwnerNamespace 角色归属命名空间
	OwnerNamespace string `json:"ownerNamespace"`

	// Name 角色名称
	Name string `json:"name"`

	// Description 角色描述
	Description string `json:"description"`

	// Builtin 是否为内置角色
	Builtin bool `json:"builtin"`
}

// RoleDetailOut 定义角色详情输出结构体，包含权限模板列表。
type RoleDetailOut struct {
	RoleBaseDetailOut

	// Permissions 角色关联的权限模板
	Permissions []RolePermissionDetailOut `json:"permissions"`
}

// RoleListOut 定义角色列表输出结构体。
type RoleListOut struct {
	RoleBaseDetailOut

	// Permissions 角色关联的权限模板
	// gorm:"-"：权限模板由处理器按 role_id 第二趟批量回填，屏蔽 GORM 把该切片当作关联关系解析
	// （否则每次列表查询都会因无法推断外键而打出一条 schema 解析错误日志）
	Permissions []RolePermissionDetailOut `json:"permissions" gorm:"-"`

	utils.BaseTotalOut
}

// abortWithRbacError 把物化临界区内返回的错误统一转为 HTTP 响应：
// *response.CodeError 按其状态与业务码输出；其他错误按意外错误（500）输出。
func abortWithRbacError(c *gin.Context, err error) {
	if err == nil {
		return
	}
	if codeErr, ok := err.(*response.CodeError); ok {
		codeErr.AbortWithGinH(c)
		return
	}
	response.CreateAccidentError(err).AbortWithGinH(c)
}

// rbacLookupError 把查询未命中转为 404、其他数据库错误转为 500。
func rbacLookupError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return response.ErrDefaultPageNotFound
	}
	return response.CreateAccidentError(err)
}

// loadRolePermissions 通过一次 role_permissions → rbac_policy_templates 连接查询批量加载
// 角色关联的权限模板，返回 roleID → 模板列表 的映射，避免先查关联再回查模板的两次往返。
// 每个入参 roleID 都预置空切片：关联集合的 JSON 恒为数组（`[]`），不出 `null`，
// 否则前端把详情直接绑定到表格时会因 null 而崩溃。
func loadRolePermissions(db *database.DB, roleIDs []uint) (map[uint][]RolePermissionDetailOut, error) {
	result := make(map[uint][]RolePermissionDetailOut, len(roleIDs))
	for _, id := range roleIDs {
		result[id] = []RolePermissionDetailOut{}
	}
	if len(roleIDs) == 0 {
		return result, nil
	}

	var rows []struct {
		RoleID    uint
		ID        uint
		CreatedAt time.Time
		UpdatedAt time.Time
		Target    string
		Action    string
		Scope     string
	}
	if err := db.Table("role_permissions AS rp").
		Select(`rp.role_id AS role_id,
			t.id AS id,
			t.created_at AS created_at,
			t.updated_at AS updated_at,
			t.target AS target,
			t.action AS action,
			t.scope AS scope`).
		Joins("JOIN rbac_policy_templates AS t ON t.id = rp.template_id").
		Where("rp.role_id IN ?", roleIDs).
		Order("rp.role_id, t.id").
		Scan(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}

	for _, row := range rows {
		result[row.RoleID] = append(result[row.RoleID], RolePermissionDetailOut{
			BaseItemOut: utils.BaseItemOut{
				ID:        row.ID,
				CreatedAt: row.CreatedAt,
				UpdatedAt: row.UpdatedAt,
			},
			Target: row.Target,
			Action: row.Action,
			Scope:  row.Scope,
		})
	}
	return result, nil
}

// RoleListGet 处理角色列表查询请求，按请求命名空间过滤归属，并返回关联的权限模板。
// system 命名空间只返回归属 system 的角色；租户命名空间返回本租户与共享角色。
func RoleListGet(c *gin.Context, deps views.Deps) {
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	var in views.RoleListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	// 按请求命名空间限定可见归属：system 只见 system 角色，租户见本租户与共享角色
	scoped := db.Model(&core.Role{})
	if namespace == base.SystemNamespace {
		scoped = scoped.Where("owner_namespace = ?", base.SystemNamespace)
	} else {
		scoped = scoped.Where("owner_namespace IN ?", []string{namespace, base.WideMatchLabel})
	}
	items := make([]*RoleListOut, 0)
	if query, err := utils.BuildSearchCountQuery(scoped, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := query.Find(&items).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	roleIDs := make([]uint, 0, len(items))
	for _, item := range items {
		roleIDs = append(roleIDs, item.ID)
	}
	permissions, err := loadRolePermissions(db, roleIDs)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	for _, item := range items {
		item.Permissions = permissions[item.ID]
	}

	var total uint
	if len(items) > 0 {
		total = items[0].GetTotal()
	}
	projected := utils.ProjectSearchItems(items, &in, func(o **RoleListOut) any {
		return *o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// RoleCreate 处理角色创建请求。
// 角色归属请求命名空间；system 为保留命名空间，禁止创建归属角色。
// 请求可同时携带权限模板列表：创建与模板关联在同一事务内完成（全有或全无），
// 免去「先建空角色、再逐个添加模板」的两步操作。
// 新角色尚无用户组引用，故无需重新物化，也无需广播策略变更。
func RoleCreate(c *gin.Context, deps views.Deps) {
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	var in RoleCreateIn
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

	actor, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	enforcer := middlewares.GetRbacPolicy(c)
	if err := rbac.WithWriteLock(func() error {
		return db.Transaction(func(tx *database.DB) error {
			role := core.Role{
				OwnerNamespace: namespace,
				Name:           in.Name,
				Description:    in.Description,
				Builtin:        false,
			}
			if err := tx.Create(&role).Error; err != nil {
				return errors.WithStack(err)
			}
			templates, err := resolveRoleTemplatesForCreate(tx, enforcer, actor.UnionID.String(), &role, in.Permissions)
			if err != nil {
				return err
			}
			if len(templates) > 0 {
				// 关联行一次批量写入（单条 INSERT ... VALUES (...),(...)），不逐条往返；
				// 循环仅用于构造内存载荷。OnConflict DoNothing 兜住重复关联。
				links := make([]core.RolePermission, 0, len(templates))
				for _, template := range templates {
					links = append(links, core.RolePermission{RoleID: role.ID, TemplateID: template.ID})
				}
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&links).Error; err != nil {
					return errors.WithStack(err)
				}
			}
			return nil
		})
	}); err != nil {
		abortWithRbacError(c, err)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// roleTemplateKey 权限模板的定位键：target + action 在模板表内唯一。
type roleTemplateKey struct {
	target string
	action string
}

// resolveRoleTemplatesForCreate 解析并校验创建角色时直接关联的权限模板。
// 提交项先按 target + action 在内存里去重，再以一次多列 IN 查询取回全部模板
// （不逐条往返）；任一模板不存在或操作者无权授予时返回错误，由调用方回滚整个
// 创建动作，避免留下「缺模板」的角色。
//
// 参数:
//   - db: 数据库连接（事务内句柄）
//   - enforcer: Casbin 策略引擎，用于判定操作者是否具备该模板权限
//   - actor: 操作者 UnionID
//   - role: 待创建的角色（归属命名空间已确定，供授予规则判定）
//   - items: 请求提交的权限模板定位列表
//
// 返回值:
//   - []core.RbacPolicyTemplate: 去重后的模板列表，顺序与提交顺序一致
//   - error: 模板不存在（404）或不可授予时返回对应错误
func resolveRoleTemplatesForCreate(
	db *database.DB,
	enforcer *casbin.SyncedEnforcer,
	actor string,
	role *core.Role,
	items []RolePermissionIn,
) ([]core.RbacPolicyTemplate, error) {
	// 去重并保留提交顺序：pairs 供一次查询使用，keys 供结果回填使用
	keys := make([]roleTemplateKey, 0, len(items))
	pairs := make([][]any, 0, len(items))
	seen := make(map[roleTemplateKey]struct{}, len(items))
	for _, item := range items {
		key := roleTemplateKey{target: item.Target, action: item.Action}
		if _, exists := seen[key]; exists {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
		pairs = append(pairs, []any{item.Target, item.Action})
	}
	if len(pairs) == 0 {
		return nil, nil
	}

	found := make([]core.RbacPolicyTemplate, 0, len(pairs))
	if err := db.Where("(target, action) IN ?", pairs).Find(&found).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	byKey := make(map[roleTemplateKey]core.RbacPolicyTemplate, len(found))
	for _, template := range found {
		byKey[roleTemplateKey{target: template.Target, action: template.Action}] = template
	}

	templates := make([]core.RbacPolicyTemplate, 0, len(keys))
	for _, key := range keys {
		template, ok := byKey[key]
		if !ok {
			// 定位不到的模板按不存在处理，与单条增删接口的 404 语义一致
			return nil, response.ErrDefaultPageNotFound
		}
		if codeErr := ensureCanGrantTemplate(enforcer, actor, role, &template); codeErr != nil {
			return nil, codeErr
		}
		templates = append(templates, template)
	}
	return templates, nil
}

// RoleDetailGet 处理角色详情查询请求，返回角色基本信息与其权限模板。
func RoleDetailGet(c *gin.Context, deps views.Deps) {
	name, ok := views.GetRawParam(c, "name")
	if !ok {
		return
	}
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	db := deps.Core.Database(c)
	role, err := findRoleByName(db, namespace, name)
	if err != nil {
		abortWithRbacError(c, rbacLookupError(err))
		return
	}
	permissions, err := loadRolePermissions(db, []uint{role.ID})
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinW(c, RoleDetailOut{
		RoleBaseDetailOut: RoleBaseDetailOut{
			BaseItemOut: utils.BaseItemOut{
				ID:        role.ID,
				CreatedAt: role.CreatedAt,
				UpdatedAt: role.UpdatedAt,
			},
			OwnerNamespace: role.OwnerNamespace,
			Name:           role.Name,
			Description:    role.Description,
			Builtin:        role.Builtin,
		},
		Permissions: permissions[role.ID],
	})
}

// RoleUpdate 处理角色描述更新请求；内置角色不可修改，角色名不可修改。
func RoleUpdate(c *gin.Context, deps views.Deps) {
	name, ok := views.GetRawParam(c, "name")
	if !ok {
		return
	}
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	var in RoleUpdateIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	role, err := findRoleByName(db, namespace, name)
	if err != nil {
		abortWithRbacError(c, rbacLookupError(err))
		return
	}
	if codeErr := ensureBuiltinProtected(role.Builtin); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	result := db.Model(&core.Role{}).
		Where("id = ? AND owner_namespace = ?", role.ID, role.OwnerNamespace).
		Update("description", in.Description)
	if result.Error != nil {
		response.CreateAccidentError(result.Error).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// RoleBatchDelete 批量删除角色。
// 内置角色拒绝删除；删除前记录受影响用户组，删除后（外键级联清理 role_permissions / group_roles）
// 对受影响用户组重新物化。
func RoleBatchDelete(c *gin.Context, deps views.Deps) {
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	var in RoleBatchDeleteIn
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
				role, err := findRoleByName(db, namespace, name)
				if err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						return nil
					}
					return errors.WithStack(err)
				}
				if codeErr := ensureBuiltinProtected(role.Builtin); codeErr != nil {
					return codeErr
				}
				if role.OwnerNamespace != namespace {
					return response.ErrPrivilegeEscalationDenied
				}

				groups := make([]core.Group, 0)
				if err := db.Table("groups AS g").
					Select("DISTINCT g.*").
					Joins("JOIN group_roles AS gr ON gr.group_id = g.id").
					Where("gr.role_id = ?", role.ID).
					Scan(&groups).Error; err != nil {
					return errors.WithStack(err)
				}
				if err := db.Delete(&core.Role{}, role.ID).Error; err != nil {
					return errors.WithStack(err)
				}
				for _, group := range groups {
					if _, _, err := rbac.ReconcileGroupLocked(db, enforcer, group.OwnerNamespace, group.Name); err != nil {
						return err
					}
				}
				changed = true
				return nil
			})
		},
	)
	// DB 已提交且本地已物化：广播通知其它副本重载策略，失败仅告警降级。
	if changed {
		middlewares.BroadcastRbacChange(c, deps.RbacSync, "role-delete")
	}
}

// RolePermissionAdd 为角色添加权限模板，写入 role_permissions 后重新物化关联用户组。
func RolePermissionAdd(c *gin.Context, deps views.Deps) {
	addRolePermission(c, deps, true)
}

// RolePermissionRemove 从角色移除权限模板，删除 role_permissions 后重新物化关联用户组。
func RolePermissionRemove(c *gin.Context, deps views.Deps) {
	addRolePermission(c, deps, false)
}

// addRolePermission 处理角色权限模板的增删共用逻辑。
//
// 参数:
//   - c: Gin 上下文
//   - deps: 注册期静态依赖
//   - add: true 表示添加，false 表示移除
func addRolePermission(c *gin.Context, deps views.Deps, add bool) {
	name, ok := views.GetRawParam(c, "name")
	if !ok {
		return
	}
	namespace, ok := middlewares.RequireNamespace(c)
	if !ok {
		return
	}

	var in RolePermissionIn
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
		role, err := findRoleByName(db, namespace, name)
		if err != nil {
			return rbacLookupError(err)
		}
		if codeErr := ensureBuiltinProtected(role.Builtin); codeErr != nil {
			return codeErr
		}
		if role.OwnerNamespace != namespace {
			return response.ErrPrivilegeEscalationDenied
		}

		var template core.RbacPolicyTemplate
		if err := db.First(&template, "target = ? AND action = ?", in.Target, in.Action).Error; err != nil {
			return rbacLookupError(err)
		}

		// 增删对称校验：减权同样要求操作者持有该模板，避免仅持「角色管理」权限者
		// 清空任意角色的权限集（属破坏性操作，与提权同样需要子集约束）。
		if codeErr := ensureCanGrantTemplate(enforcer, actor.UnionID.String(), role, &template); codeErr != nil {
			return codeErr
		}
		if add {
			if err := db.Clauses(clause.OnConflict{DoNothing: true}).
				Create(&core.RolePermission{RoleID: role.ID, TemplateID: template.ID}).Error; err != nil {
				return errors.WithStack(err)
			}
		} else {
			if err := db.Where("role_id = ? AND template_id = ?", role.ID, template.ID).
				Delete(&core.RolePermission{}).Error; err != nil {
				return errors.WithStack(err)
			}
		}
		return rbac.ReconcileRoleLocked(db, enforcer, role.ID)
	}); err != nil {
		abortWithRbacError(c, err)
		return
	}

	// DB 已提交且本地已物化：广播通知其它副本重载策略，失败仅告警降级。
	middlewares.BroadcastRbacChange(c, deps.RbacSync, "role-permission")
	response.SimpleOK.AbortWithGinH(c)
}
