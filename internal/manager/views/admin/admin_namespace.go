package admin

import (
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	message "zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/rbac"
)

// NamespaceUpdateIn 定义命名空间更新输入结构体。
//
// 该结构体用于接收更新命名空间的请求参数，包含以下字段：
//   - Description: 命名空间描述，必填，长度限制为3-256个字符
type NamespaceUpdateIn struct {
	// Description 命名空间描述，必填且长度 3-256 字符。
	Description string `json:"description" binding:"required,min=3,max=256"`
}

// NamespaceCreateIn 定义命名空间创建输入结构体。
//
// 该结构体用于接收创建命名空间的请求参数，包含以下字段：
//   - NamespaceUpdateIn: 嵌入的命名空间更新结构体，包含Description字段
//   - Name: 命名空间名称，必填，长度限制为3-32个字符，且全局唯一
//
// 字段说明：
//   - json:"name": JSON序列化时使用"name"作为字段名
//   - binding:"required,min=3,max=32": Gin绑定验证规则，要求必填且长度在3-32字符之间
//
// 注意：命名空间名称一旦创建不可修改，具有唯一性约束。
// 名称限制为 Unicode 字母数字与 _-（alphanumspecial），
// 保证名称可作为 URL 路径参数安全传递（如 /admin/namespace/:name/delete）。
type NamespaceCreateIn struct {
	NamespaceUpdateIn
	// Name 命名空间名称，创建后不可修改。
	Name string `json:"name" binding:"required,min=3,max=32,alphanumspecial=_-"`
	// Invite 是否在同一次开通中生成一条租户管理员邀请码（缺省 false）。
	// 生成的邀请码让被邀请的已有账号加入本租户的 tenant-admin 组。
	Invite bool `json:"invite"`
}

// NamespaceCreateOut 定义命名空间创建的响应体。
type NamespaceCreateOut struct {
	// InvitationCode 本次开通生成的租户管理员邀请码；未申请（invite=false）时为空
	InvitationCode string `json:"invitationCode"`
}

// NamespaceDetailOut 定义命名空间详情输出结构体。
//
// 该结构体用于返回单个命名空间的详细信息，包含以下字段：
//   - BaseItemOut: 嵌入的基础项输出结构体，包含ID、CreatedAt、UpdatedAt等通用字段
//   - Name: 命名空间名称，字符串类型
//   - Description: 命名空间描述，字符串类型
//
// 字段说明：
//   - json:"name": JSON序列化时使用"name"作为字段名
//   - json:"description": JSON序列化时使用"description"作为字段名
//
// 该结构体在查询单个命名空间详情时使用。
type NamespaceDetailOut struct {
	utils.BaseItemOut
	// Name 命名空间名称。
	Name string `json:"name"`
	// Description 命名空间描述。
	Description string `json:"description"`
	// Status 生命周期状态（active / suspended）；暂停的租户请求在鉴权前被拒绝。
	Status string `json:"status"`
}

// NamespaceStatusIn 设置命名空间生命周期状态的请求体。
type NamespaceStatusIn struct {
	// Status 目标状态，只接受 active（恢复）与 suspended（暂停）。
	Status string `json:"status" binding:"required,oneof=active suspended"`
}

// NamespaceListOut 定义命名空间列表输出结构体。
//
// 该结构体用于返回命名空间列表查询结果，包含以下字段：
//   - NamespaceDetailOut: 嵌入的命名空间详情结构体，包含Name、Description等字段
//   - BaseTotalOut: 嵌入的基础总数输出结构体，包含分页相关的Total等字段
//
// 该结构体在分页查询命名空间列表时使用，支持搜索、过滤、排序等功能。
// 注意：由于嵌入NamespaceDetailOut，因此也包含ID、CreatedAt、UpdatedAt等基础字段。
type NamespaceListOut struct {
	NamespaceDetailOut
	utils.BaseTotalOut
}

// NamespaceListGet 处理获取命名空间列表请求。
//
// 该函数提供分页查询命名空间列表的功能，支持以下特性：
//   - 分页查询：通过page和pageSize参数控制分页
//   - 排序功能：支持按createdAt和updatedAt字段排序
//   - 过滤功能：支持按名称、创建时间、更新时间等字段过滤
//   - 搜索功能：支持前缀匹配、后缀匹配、包含匹配等多种搜索方式
//
// 请求流程：
//  1. 接收并验证请求参数，包括分页、排序、过滤条件
//  2. 从Gin上下文中获取数据库连接
//  3. 构建搜索查询，应用过滤和排序条件
//  4. 执行查询并返回结果
//
// 参数：
//   - c: Gin请求上下文，包含请求参数和数据库连接等信息
//
// 错误处理：
//   - 参数绑定失败：返回BadBodyError错误（HTTP 400）
//   - 数据库查询错误：返回AccidentError错误（HTTP 500）
//   - 搜索查询构建错误：返回AccidentError错误（HTTP 500）
//
// 成功响应：
//   - HTTP 200状态码
//   - 包含分页信息的命名空间列表数据
func NamespaceListGet(c *gin.Context, deps views.Deps) {
	var in views.NamespaceListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	var items []*NamespaceListOut
	// 内置系统命名空间承载代码声明的共享数据，对前端完全隐藏，故从列表中排除。
	db := deps.Core.Database(c).Model(&core.Namespace{}).Where("name <> ?", base.SystemNamespace)
	if query, err := utils.BuildSearchCountQuery(db, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := query.Find(&items).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 字段投影：按请求 fields 投影，未指定时回退全部白名单字段（封装于 utils.ProjectSearchItems）
	var total uint
	if len(items) > 0 {
		total = items[0].GetTotal()
	}
	projected := utils.ProjectSearchItems(items, &in, func(o **NamespaceListOut) any {
		return *o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// NamespaceDetailGet 处理获取命名空间详情请求。
//
// 该函数根据命名空间名称查询单个命名空间的详细信息。
//
// 请求流程：
//  1. 从URL路径参数中获取命名空间名称
//  2. 验证名称参数是否有效
//  3. 从Gin上下文中获取数据库连接
//  4. 根据名称查询命名空间详情
//  5. 返回查询结果或相应的错误信息
//
// 参数：
//   - c: Gin请求上下文，包含请求参数和数据库连接等信息
//
// URL路径参数：
//   - name: 命名空间名称，作为URL路径参数传递
//
// 错误处理：
//   - 名称参数缺失：由getRawParam函数处理，返回相应的错误响应
//   - 数据库查询错误：返回AccidentError错误（HTTP 500）
//   - 记录不存在：返回AccidentError错误（HTTP 500），包含gorm.ErrRecordNotFound
//
// 成功响应：
//   - HTTP 200状态码
//   - 包含命名空间详情的JSON数据
func NamespaceDetailGet(c *gin.Context, deps views.Deps) {
	name, ok := views.GetRawParam(c, "name")
	if !ok {
		return
	}
	db := deps.Core.Database(c)
	var out NamespaceDetailOut
	if err := db.Model(&core.Namespace{}).First(&out, "name = ?", name).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else {
		response.SimpleOK.AbortWithGinW(c, out)
	}
}

// NamespaceBatchDeleteIn 批量删除命名空间的请求输入结构。
// Names 接受标量（单个命名空间名）或数组（多个命名空间名）。
type NamespaceBatchDeleteIn struct {
	// Names 待删除的命名空间名称列表。
	Names views.FlexList[string] `json:"names"`
}

// ensureNamespaceMutable 校验目标命名空间不是内置命名空间，即允许删除与状态变更。
//
// system 承载代码声明的共享数据，default 是请求未携带命名空间时的回落目标：
// 删除会经外键 ON DELETE CASCADE 级联清空其全部数据，暂停则让该回落整体不可用，
// 故二者一律按保护处理。
//
// 参数:
//   - name: 目标命名空间名称
//
// 返回值:
//   - *response.CodeError: 内置命名空间返回保护错误，否则返回 nil
func ensureNamespaceMutable(name string) *response.CodeError {
	if name == base.SystemNamespace || name == base.DefaultNamespace {
		return response.ErrSystemNamespaceProtected
	}
	return nil
}

// NamespaceBatchDelete 批量删除命名空间。
// 逐条校验内置命名空间保护与引用关系：
//   - system / default 为内置命名空间，直接拒绝；
//   - 被 RBAC 策略引用（g 行 v2=命名空间名，或 p 行 v3=命名空间名）→ 该条记入 Failed；
//   - 存在归属该命名空间的用户 / 用户组 / 角色（owner_namespace=命名空间名）→ 拒绝；
//   - 命名空间不存在 → 视为成功跳过（幂等）；
//   - 其他数据库错误 → 该条记入 Failed。
//
// 删除前先查出记录再按主键删除，确保触发 Namespace.AfterDelete 钩子，
// 同步清理命名空间缓存（批量 Delete 不触发 GORM 钩子）。
//
// 参数:
//   - c *gin.Context: Gin框架的上下文对象，包含HTTP请求和响应信息
//
// 请求体:
//   - 使用NamespaceBatchDeleteIn结构体，Names字段接受标量或数组
//
// 响应:
//   - 成功: 返回BatchResultOut汇总（succeeded + failed明细）
func NamespaceBatchDelete(c *gin.Context, deps views.Deps) {
	var in NamespaceBatchDeleteIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	names := []string(in.Names)
	if !views.ValidFlexLen(c, names) {
		return
	}
	db := deps.Core.Database(c)
	views.BatchExecute(c, names,
		func(name string) string { return name },
		func(name string) error {
			// 内置命名空间受保护，故在锁行之前直接拒绝。
			if codeErr := ensureNamespaceMutable(name); codeErr != nil {
				return codeErr
			}
			return db.Transaction(func(tx *database.DB) error {
				// 以 FOR UPDATE 行锁锁定命名空间行，与成员关系 / 归属对象的写入串行化，
				// 避免"校验无引用后，并发加入引用再删除命名空间"导致的悬挂引用（SQLite 退化为普通读）
				var ns core.Namespace
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&ns, "name = ?", name).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						// 命名空间不存在，视为成功跳过（幂等）
						return nil
					}
					return errors.WithStack(err)
				}

				// 检查策略引用：g 行的成员关系命名空间（v2）与 p 行的授权命名空间（v3）
				var policyRefs int64
				if err := tx.Model(&core.RbacPolicy{}).
					Where("(ptype = ? AND v2 = ?) OR (ptype = ? AND v3 = ?)",
						base.GroupLabel, name, base.PolicyLabel, name).
					Count(&policyRefs).Error; err != nil {
					return errors.WithStack(err)
				}
				if policyRefs > 0 {
					return response.ErrCannotDeleteCauseRelateRecord
				}

				// 检查归属对象：用户 / 用户组 / 角色的 owner_namespace 指向该命名空间时禁止删除。
				// 用户使用 Unscoped 统计软删除行，与 users.owner_namespace 外键的阻止语义保持一致。
				for _, model := range []any{&core.User{}, &core.Group{}, &core.Role{}} {
					var owned int64
					if err := tx.Unscoped().Model(model).Where("owner_namespace = ?", name).Count(&owned).Error; err != nil {
						return errors.WithStack(err)
					}
					if owned > 0 {
						return response.ErrCannotDeleteCauseRelateRecord
					}
				}
				return tx.Delete(&ns).Error
			})
		},
	)
}

// NamespaceCreate 处理创建命名空间请求。
//
// 该函数创建新的命名空间，命名空间名称必须全局唯一。
// 命名空间在多租户架构中用于隔离不同租户的数据和权限。
//
// 请求流程：
//  1. 接收并验证请求参数，包括名称和描述
//  2. 设置参数的默认值（如果适用）
//  3. 从Gin上下文中获取数据库连接
//  4. 创建新的命名空间记录
//  5. 返回创建结果或相应的错误信息
//
// 参数：
//   - c: Gin请求上下文，包含请求参数和数据库连接等信息
//
// 请求体参数：
//   - name: 命名空间名称，必填，长度3-32字符，全局唯一
//   - description: 命名空间描述，必填，长度3-256字符
//
// 验证规则：
//   - 名称验证：required,min=3,max=32
//   - 描述验证：required,min=3,max=256
//
// 错误处理：
//   - 参数默认值设置失败：返回AccidentError错误（HTTP 500）
//   - 参数绑定失败：返回BadBodyError错误（HTTP 400）
//   - 数据库创建错误：返回AccidentError错误（HTTP 500）
//   - 唯一性约束冲突：名称已存在时返回数据库错误
//
// 成功响应：
//   - HTTP 200状态码
//   - 简单的成功响应，不包含数据体
func NamespaceCreate(c *gin.Context, deps views.Deps) {
	var in NamespaceCreateIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	// 保留命名空间禁止创建：* 仅为匹配器通配值，system 为平台内置命名空间（由迁移种子化）。
	switch in.Name {
	case base.WideMatchLabel, base.SystemNamespace:
		response.ErrReservedNamespace.AbortWithGinH(c)
		return
	}
	db := deps.Core.Database(c)
	// 创建者取当前操作人，用于追溯开通来源。
	actor, codeErr := middlewares.GetUser(c)
	if codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}
	actorUnionID := actor.UnionID

	// 可选：同一次开通里生成一条租户管理员邀请码，便于把首个管理员凭据直接转达出去
	var invitationCode string
	if in.Invite {
		code, err := crypto.GenerateRandomString(invitationCodeLength)
		if err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
		invitationCode = code
	}

	// 事务内先创建命名空间，成功后再为其种子化「占位符」通知渠道（如 webhook：渠道级
	// 配置无参数，仅标明目标类型）。占位渠道为固定数据，命名空间创建时自动入库，
	// 前端不可创建、不可删除；任一步失败整事务回滚，保持命名空间与占位渠道原子一致。
	// 邀请码同样落在本事务内：命名空间创建失败时不留悬空凭据。
	if err := db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&core.Namespace{
			Name:        in.Name,
			Description: in.Description,
			Status:      core.NamespaceStatusActive,
			CreatedBy:   actorUnionID,
		}).Error; err != nil {
			return errors.WithStack(err)
		}
		for _, typ := range message.PlaceholderTypes() {
			if err := tx.Create(&core.NotificationChannel{
				NamespaceName: in.Name,
				Name:          typ,
				Type:          typ,
				Enabled:       true,
				Description:   "builtin placeholder channel: marks the notification target type",
			}).Error; err != nil {
				return errors.WithStack(err)
			}
		}
		if invitationCode != "" {
			if err := tx.Create(&core.NamespaceInvitation{
				NamespaceName: in.Name,
				Code:          invitationCode,
				GroupName:     base.TenantAdminGroup,
				CreatedBy:     actorUnionID,
			}).Error; err != nil {
				return errors.WithStack(err)
			}
		}
		return nil
	}); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 开户即赋权：把创建者加入共享租户管理员组（成员关系绑定到新命名空间），
	// 否则新租户处于「无人可治」状态，只能由平台超管代管。
	// 成员关系只能经 Casbin 引擎写入（策略单一写入口），无法并入上面的 DB 事务，
	// 故失败时补偿删除刚建的命名空间（邀请与占位渠道随外键级联清除），保持开通原子性。
	if err := rbac.WithWriteLock(func() error {
		groupKey := core.GroupKey(base.WideMatchLabel, base.TenantAdminGroup)
		var group core.Group
		if err := db.First(&group, "owner_namespace = ? AND name = ?", base.WideMatchLabel, base.TenantAdminGroup).
			Error; err != nil {
			return response.CreateAccidentError(err)
		}
		enforcer := middlewares.GetRbacPolicy(c)
		if _, err := enforcer.AddGroupingPolicy(actorUnionID.String(), groupKey, in.Name); err != nil {
			return errors.WithStack(err)
		}
		return nil
	}); err != nil {
		// 补偿：撤销刚创建的命名空间，避免留下没有管理员的半成品租户
		db.Where("name = ?", in.Name).Delete(&core.Namespace{})
		abortWithRbacError(c, err)
		return
	}

	// 成员关系已变更：广播通知其它副本重载策略
	middlewares.BroadcastRbacChange(c, deps.RbacSync, "namespace-provision")
	response.SimpleOK.AbortWithGinW(c, NamespaceCreateOut{InvitationCode: invitationCode})
}

// NamespaceUpdate 处理更新命名空间请求。
//
// 该函数更新指定命名空间的描述信息。
// 注意：命名空间名称不可修改，只能更新描述字段。
//
// 请求流程：
//  1. 从URL路径参数中获取命名空间名称
//  2. 验证名称参数是否有效
//  3. 接收并验证请求体中的描述参数
//  4. 从Gin上下文中获取数据库连接
//  5. 根据名称更新命名空间的描述字段
//  6. 返回更新结果或相应的错误信息
//
// 参数：
//   - c: Gin请求上下文，包含请求参数和数据库连接等信息
//
// URL路径参数：
//   - name: 命名空间名称，作为URL路径参数传递，用于定位要更新的命名空间
//
// 请求体参数：
//   - description: 命名空间描述，必填，长度3-256字符
//
// 验证规则：
//   - 描述验证：required,min=3,max=256
//
// 错误处理：
//   - 名称参数缺失：由getRawParam函数处理，返回相应的错误响应
//   - 参数绑定失败：返回BadBodyError错误（HTTP 400）
//   - 数据库更新错误：返回AccidentError错误（HTTP 500）
//   - 记录不存在：更新操作会返回错误
//
// 成功响应：
//   - HTTP 200状态码
//   - 简单的成功响应，不包含数据体
func NamespaceUpdate(c *gin.Context, deps views.Deps) {
	name, ok := views.GetRawParam(c, "name")
	if !ok {
		return
	}
	var in NamespaceUpdateIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	db := deps.Core.Database(c)
	result := db.Model(&core.Namespace{}).Where("name = ?", name).Updates(core.Namespace{Description: in.Description})
	if result.Error != nil {
		response.CreateAccidentError(result.Error).AbortWithGinH(c)
		return
	}
	// 检查是否有行被更新
	if result.RowsAffected == 0 {
		// 没有找到指定的命名空间
		response.CreateAccidentError(gorm.ErrRecordNotFound).AbortWithGinH(c)
		return
	}
	response.SimpleOK.AbortWithGinH(c)
}

// NamespaceStatusSet 设置命名空间的生命周期状态（active / suspended）。
//
// 暂停是可逆的租户级停用：数据保留，中间件在鉴权前拒绝该命名空间的全部请求，
// 恢复后立即可用；替代「只能物理删除」的现状。
//
// 保护规则：system 承载代码声明的共享数据、default 是请求未携带命名空间时的回落目标，
// 暂停任一个都会让平台或未显式选择租户的请求整体不可用，故与删除同样禁止。
//
// 参数:
//   - c *gin.Context: Gin 上下文
//
// URL路径参数:
//   - name: 命名空间名称
//
// 请求体:
//   - status: 目标状态，只接受 active / suspended
func NamespaceStatusSet(c *gin.Context, deps views.Deps) {
	name, ok := views.GetRawParam(c, "name")
	if !ok {
		return
	}
	var in NamespaceStatusIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	if codeErr := ensureNamespaceMutable(name); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	db := deps.Core.Database(c)
	result := db.Model(&core.Namespace{}).Where("name = ?", name).Update("status", in.Status)
	if result.Error != nil {
		response.CreateAccidentError(result.Error).AbortWithGinH(c)
		return
	}
	if result.RowsAffected == 0 {
		response.CreateAccidentError(gorm.ErrRecordNotFound).AbortWithGinH(c)
		return
	}
	// 本副本立即生效：先写缓存，再借助 rbac/change 广播让其余副本全量重载命名空间缓存
	core.Cache.SetStatus(name, in.Status)
	middlewares.BroadcastRbacChange(c, deps.RbacSync, "namespace-status")
	response.SimpleOK.AbortWithGinH(c)
}
