package admin

import (
	"time"

	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/user"
	viewsutils "zhongkuisec.com/zhongkui/internal/adapter/http/views/utils"
	"zhongkuisec.com/zhongkui/internal/domain/rbac"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// randomPasswordLength 定义管理员重置用户密码时随机生成密码的长度，
// 该长度满足 AdminUserPasswordResetIn 的 min=8 约束。
const randomPasswordLength = 10

// userVisibilitySQL 是用户可见性条件：账号归属请求租户，或已在请求租户存在成员关系。
// 使用 users 表名限定列，要求查询以 users 为基表（db.Model(&core.User{})）。
// 整体必须加括号：外层还会 AND 其它条件（过滤、union_id 定位等），裸 OR 会因 SQL 优先级
// 变成「A OR (B AND C)」，使宽条件挤出窄条件（越权 / 命中错误用户）。
const userVisibilitySQL = "(owner_tenant = ? OR EXISTS (SELECT 1 FROM rbac_policies g WHERE g.ptype = 'g' AND g.v0 = users.union_id::text AND g.v2 = ?))"

// UserGroupIn 定义用户加入/离开用户组的输入参数结构体。
// 成员关系租户恒为请求租户，入参不得指定。
type UserGroupIn struct {
	// GroupName 表示用户组名称，按请求租户解析（本租户用户组优先，其次共享内置组）
	// 必须提供，长度限制为3-32个字符
	GroupName string `json:"groupName" binding:"required,min=3,max=32"`
}

// UserCreateIn 定义管理员创建用户的输入结构体
// 继承个人资料与登录凭据结构，包含用户名、密码、昵称和邮箱
type UserCreateIn struct {
	user.UserProfileChangeIn
	user.UserPasswordLoginIn
}

// AdminUserPasswordResetIn 定义管理员重置用户密码的输入结构体
//
// 该结构体用于接收管理员强制重置用户密码的请求参数，包含以下字段：
//   - Password: 新密码，可选。若提供则必须满足强密码要求（8-64个ASCII字符）；
//     若为空或省略，则由系统自动生成符合强密码要求的随机密码
type AdminUserPasswordResetIn struct {
	// Password 新密码；为空时由系统自动生成随机强密码。
	Password string `json:"password" binding:"omitempty,min=8,max=64,ascii,strongPassword"`
}

// AdminUserPasswordResetOut 定义管理员重置用户密码的输出结构体
//
// 该结构体用于返回重置后的明文密码（仅一次性展示），
// 管理员须将新密码安全地告知目标用户。
type AdminUserPasswordResetOut struct {
	// Password 重置后的明文密码（仅一次性展示）。
	Password string `json:"password"`
}

// UserBaseDetailOut 定义用户基础详情输出结构体
// 包含用户的基本信息和系统字段，用于用户详情和列表展示。
// 用户表以 union_id 为主键（无自增 id 列），故不嵌入 BaseSoftDeleteItemOut（它会带出 id 列），
// 只保留创建 / 更新 / 删除时间三个系统字段。
type UserBaseDetailOut struct {
	// CreatedAt 账号创建时间
	CreatedAt time.Time `json:"createdAt"`
	// UpdatedAt 账号最近更新时间
	UpdatedAt time.Time `json:"updatedAt"`
	// DeletedAt 账号软删除时间，未删除为空
	DeletedAt *time.Time `json:"deletedAt"`

	// UnionID 表示用户的全局唯一标识符
	// 使用HexUUID类型，确保在整个系统中的唯一性
	UnionID serializer.HexUUID `json:"unionID"`

	// OwnerTenant 表示账号归属租户
	// system 表示平台账号，其余为租户；决定账号级操作归属
	OwnerTenant string `json:"ownerTenant"`

	// NickleName 表示用户的昵称
	// 用于显示和个性化标识
	NickleName string `json:"nickleName"`

	// Username 表示用户的登录用户名
	// 用于用户登录认证，具有唯一性
	Username string `json:"username"`

	// Email 表示用户的电子邮件地址
	// 用于用户通信和密码重置，具有唯一性
	Email string `json:"email"`

	// Active 表示用户是否处于激活状态
	// 当用户被禁用时，该字段为false，用户将无法登录系统
	Active bool `json:"active"`

	// FrontendConfigSyncEnabled 表示用户是否开启了前端配置同步
	// 供管理员在列表中识别已启用配置同步的用户
	FrontendConfigSyncEnabled bool `json:"frontendConfigSyncEnabled"`
}

// UserDetailOut 定义用户完整详情输出结构体
// 包含用户的基本信息及其关联的用户组列表，用于用户详情查询
type UserDetailOut struct {
	UserBaseDetailOut // 嵌入基础详情结构

	// Groups 表示用户所属的所有用户组
	// 每个组条目包含组名和租户信息
	Groups []UserRbacPolicyDetailOut `json:"groups"`
}

// UserListOut 定义用户列表输出结构体
// 用于分页查询用户列表时的返回结构，包含分页统计信息
type UserListOut struct {
	UserBaseDetailOut // 嵌入基础详情结构

	utils.BaseTotalOut // 嵌入分页统计信息，包含总记录数等
}

// UserListGet 处理获取用户列表请求
// 支持分页、排序和过滤查询，返回符合条件的用户列表
//
// 参数:
//   - c *gin.Context: Gin框架的上下文对象，包含HTTP请求和响应信息
//
// 请求体:
//   - 使用UserListGetSearchIn结构体，支持分页参数、排序条件和过滤条件
//
// 响应:
//   - 成功: 返回包含用户列表和分页信息的JSON响应
//   - 失败: 返回相应的错误信息
func UserListGet(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 初始化搜索输入参数，设置默认值
	var in views.UserListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 绑定并验证JSON请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 准备查询结果容器
	var items []*UserListOut

	// 获取数据库连接并指定查询模型；可见性 = 归属本租户 或 已是本租户成员
	db := deps.Core.Database(c).Model(&core.User{}).Where(userVisibilitySQL, tenant, tenant)

	// 构建搜索查询，应用分页、排序和过滤条件
	if query, err := utils.BuildSearchCountQuery(db, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := query.Find(&items).Error; err != nil {
		// 执行查询并处理结果
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 字段投影：按请求 fields 投影，未指定时回退全部白名单字段（封装于 utils.ProjectSearchItems）
	var total uint
	if len(items) > 0 {
		total = items[0].GetTotal()
	}
	projected := utils.ProjectSearchItems(items, &in, func(o **UserListOut) any {
		return *o
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(total, projected))
}

// UserCreate 处理管理员创建用户请求
// 路由：POST /api/v1/admin/user/create
// 功能：创建新用户账户，新用户默认激活并加入默认用户组
//
// 参数:
//   - c *gin.Context: Gin框架的上下文对象，包含HTTP请求和响应信息
//
// 请求体:
//   - 使用UserCreateIn结构体，包含用户名、密码、昵称和邮箱
//
// 响应:
//   - 成功: 返回操作成功的响应
//   - 失败: 返回相应的错误信息（如用户名或邮箱已存在、验证失败）
func UserCreate(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 初始化创建输入参数，设置默认值
	var in UserCreateIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 绑定并验证JSON请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 昵称不得与登录用户名相同：同值会让账号展示与登录标识失去区分度
	if codeErr := user.NickleNameEqualsUsernameError(in.NickleName, in.Username); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	// 对密码进行哈希处理
	hashPassword, err := crypto.HashPassword(in.Password)
	if err != nil {
		logger := middlewares.GetLogger(c)
		logger.Errorf(c, nil, "cannot hash password, cause: %v", err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 创建用户对象
	newUser := core.User{
		UnionID:     serializer.NewHexUUIDv4(), // 生成唯一标识符
		OwnerTenant: tenant,                    // 账号归属请求租户
		Username:    in.Username,
		NickleName:  in.NickleName,
		Password:    serializer.NewCrypto(hashPassword),
		Email:       in.Email,
		Active:      true, // 新用户默认激活
	}

	// 保存用户到数据库（仅写 users 行；成员关系由后续授权流程经引擎分配）
	db := deps.Core.Database(c)
	if err = newUser.Create(db); err != nil {
		response.ErrUsernameOrEmailAlreadyExist.AbortWithGinH(c)
		return
	}

	// 返回成功响应
	response.SimpleOK.AbortWithGinH(c)
}

// UserDetailGet 处理获取用户详情请求
// 根据用户unionID查询用户基本信息和所属用户组
//
// 参数:
//   - c *gin.Context: Gin框架的上下文对象，包含HTTP请求和响应信息
//
// URL参数:
//   - unionID: 用户的全局唯一标识符，必须为有效的UUID格式
//
// 响应:
//   - 成功: 返回包含用户基本信息和关联用户组的JSON响应
//   - 失败: 返回相应的错误信息
func UserDetailGet(c *gin.Context, deps views.Deps) {
	// 从URL参数中获取用户unionID并验证
	unionID, ok := views.GetUUIDParam(c, "unionID")
	if !ok {
		return
	}
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 获取数据库连接
	db := deps.Core.Database(c)

	// 查询用户基本信息：必须在本租户可见
	var baseOut UserBaseDetailOut
	// groupsOut 预置空切片：成员关系集合的 JSON 恒为数组（`[]`），不出 `null`
	groupsOut := make([]UserRbacPolicyDetailOut, 0)
	if err := db.Model(&core.User{}).
		Where("union_id = ?", unionID).
		Where(userVisibilitySQL, tenant, tenant).
		First(&baseOut).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 成员关系只返回本租户的 g 行；system 租户额外包含 "*" 全局成员关系
	// （平台系统组的成员关系物化在 "*"，在 system 视图中应可见）
	membershipQuery := db.Model(&core.RbacPolicy{}).
		Where("ptype = ? AND v0 = ?", base.GroupLabel, baseOut.UnionID.String())
	if tenant == base.SystemTenant {
		membershipQuery = membershipQuery.Where("v2 = ? OR v2 = ?", tenant, base.WideMatchLabel)
	} else {
		membershipQuery = membershipQuery.Where("v2 = ?", tenant)
	}
	if err := membershipQuery.Find(&groupsOut).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 返回用户详情信息，包含基本信息和用户组列表
	response.SimpleOK.AbortWithGinW(c, UserDetailOut{
		UserBaseDetailOut: baseOut,
		Groups:            groupsOut,
	})
}

// UserUpdate 处理更新用户信息请求
// 根据用户unionID更新用户的昵称和邮箱信息
//
// 参数:
//   - c *gin.Context: Gin框架的上下文对象，包含HTTP请求和响应信息
//
// URL参数:
//   - unionID: 用户的全局唯一标识符，必须为有效的UUID格式
//
// 请求体:
//   - 使用UserProfileChangeIn结构体，包含要更新的昵称和邮箱信息
//
// 响应:
//   - 成功: 返回操作成功的响应
//   - 失败: 返回相应的错误信息
func UserUpdate(c *gin.Context, deps views.Deps) {
	// 从URL参数中获取用户unionID并验证
	unionID, ok := views.GetUUIDParam(c, "unionID")
	if !ok {
		return
	}
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 获取数据库连接与策略引擎
	db := deps.Core.Database(c)
	enforcer := deps.Rbac

	// 绑定并验证请求体
	var in user.UserProfileChangeIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 账号级操作：目标必须归属请求租户；非超级管理员不得修改超级管理员资料
	var target core.User
	if err := db.First(&target, "union_id = ? AND owner_tenant = ?", unionID, tenant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if codeErr := ensureCanOperateAccount(c, enforcer, &target); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	// 昵称不得与目标账号的登录用户名相同
	if codeErr := user.NickleNameEqualsUsernameError(in.NickleName, target.Username); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	// 更新用户信息，只更新昵称和邮箱字段
	if err := db.Model(&core.User{}).
		Where("union_id = ? AND owner_tenant = ?", unionID, tenant).
		Updates(core.User{NickleName: in.NickleName, Email: in.Email}).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 返回操作成功的响应
	response.SimpleOK.AbortWithGinH(c)
}

// UserBatchActiveIn 批量设置用户激活状态的请求输入结构。
// UnionIDs 接受标量（单个 unionID 字符串）或数组（多个 unionID 字符串）。
type UserBatchActiveIn struct {
	// UnionIDs 待设置激活状态的用户 unionID 列表。
	UnionIDs views.FlexList[serializer.HexUUID] `json:"unionIDs"`
}

// UserBatchSetActive 批量设置用户激活/禁用状态的处理函数工厂。
// 逐条幂等更新：目标用户不存在（0 行更新）视为成功。
//
// 参数:
//   - active bool: 要设置的用户状态，true表示激活，false表示禁用
//
// 返回值:
//   - views.HandlerFunc: 批量处理用户状态设置的处理函数
func UserBatchSetActive(active bool) views.HandlerFunc {
	return func(c *gin.Context, deps views.Deps) {
		tenant, ok := middlewares.RequireTenant(c)
		if !ok {
			return
		}
		var in UserBatchActiveIn
		if err := c.ShouldBindBodyWithJSON(&in); err != nil {
			response.CreateBadBodyError(err).AbortWithGinH(c)
			return
		}
		unionIds := []serializer.HexUUID(in.UnionIDs)
		if !views.ValidFlexLen(c, unionIds) {
			return
		}
		db := deps.Core.Database(c)
		enforcer := deps.Rbac
		views.BatchExecute(c, unionIds,
			func(u serializer.HexUUID) string { return u.String() },
			func(u serializer.HexUUID) error {
				var target core.User
				if err := db.First(&target, "union_id = ? AND owner_tenant = ?", u, tenant).Error; err != nil {
					if errors.Is(err, gorm.ErrRecordNotFound) {
						// 不可见账号视为 0 行更新，成功幂等
						return nil
					}
					return errors.WithStack(err)
				}
				if codeErr := ensureCanOperateAccount(c, enforcer, &target); codeErr != nil {
					return codeErr
				}
				if !active {
					// 停用是收敛性操作：禁止停用自己，且不得让平台超管或本租户管理员清零
					if codeErr := ensureNotSelfDeactivation(c, u.String()); codeErr != nil {
						return codeErr
					}
					if codeErr := ensureNotLastSuperuser(db, u.String()); codeErr != nil {
						return codeErr
					}
					if codeErr := ensureNotLastTenantAdmin(db, u.String(), tenant); codeErr != nil {
						return codeErr
					}
				}
				// 账号级操作附加归属租户条件
				return db.Model(&core.User{}).
					Where("union_id = ? AND owner_tenant = ?", u, tenant).
					Update("active", active).Error
			},
		)
	}
}

// UserPasswordReset 处理管理员强制重置用户密码请求
// 路由：POST /api/v1/admin/user/:unionID/password/reset
// 功能：管理员为指定用户重置登录密码，可自行指定新密码或由系统随机生成
//
// 参数:
//   - c *gin.Context: Gin框架的上下文对象，包含HTTP请求和响应信息
//
// URL参数:
//   - unionID: 用户的全局唯一标识符，必须为有效的UUID格式
//
// 请求体:
//   - 使用AdminUserPasswordResetIn结构体，Password字段可选：
//   - 提供时使用该密码（需满足强密码要求）
//   - 为空时系统自动生成随机密码
//
// 响应:
//   - 成功: 返回重置后的明文密码（一次性展示），管理员须安全告知目标用户
//   - 失败: 返回相应的错误信息（如用户不存在、密码强度不足）
func UserPasswordReset(c *gin.Context, deps views.Deps) {
	// 从URL参数中获取用户unionID并验证
	unionID, ok := views.GetUUIDParam(c, "unionID")
	if !ok {
		return
	}
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 绑定并验证请求体
	var in AdminUserPasswordResetIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 查询目标用户：账号级操作附加归属租户条件
	db := deps.Core.Database(c)
	enforcer := deps.Rbac
	var target core.User
	if err := db.First(&target, "union_id = ? AND owner_tenant = ?", unionID, tenant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrUserNotFound.AbortWithGinH(c)
		} else {
			response.CreateAccidentError(err).AbortWithGinH(c)
		}
		return
	}
	if codeErr := ensureCanOperateAccount(c, enforcer, &target); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	// 确定新密码：优先使用管理员指定的密码，否则随机生成
	password := in.Password
	if password == "" {
		var err error
		if password, err = validator.GenerateStrongPassword(randomPasswordLength); err != nil {
			logger := middlewares.GetLogger(c)
			logger.Errorf(c, nil, "cannot generate random password for user %s, cause: %v", unionID.String(), err)
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
	}

	// 更新用户密码
	if err := target.ResetPassword(db, password); err != nil {
		logger := middlewares.GetLogger(c)
		logger.Errorf(c, nil, "cannot reset user %s's password, cause: %v", unionID.String(), err)
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 返回重置后的明文密码（仅一次性展示）
	response.SimpleOK.AbortWithGinW(c, AdminUserPasswordResetOut{Password: password})
}

// UserGroupJoin 处理用户加入用户组请求。
// 组名按请求租户解析（本租户用户组优先，其次共享内置组）；成员关系租户
// 由用户组归属决定（system 组为 "*"，其余为请求租户）。
//
// 守卫：禁止把自身加入用户组；目标用户必须在本租户可见；用户组必须归属本租户
// 或为共享内置组；操作者必须具备该用户组当前全部 p 行权限。
func UserGroupJoin(c *gin.Context, deps views.Deps) {
	unionID, ok := views.GetUUIDParam(c, "unionID")
	if !ok {
		return
	}
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	var in UserGroupIn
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
	enforcer := deps.Rbac
	if err := rbac.WithWriteLock(func() error {
		// 目标用户必须存在且处于激活状态
		var target core.User
		if err := db.First(&target, "union_id = ? AND active = true", unionID).Error; err != nil {
			return rbacLookupError(err)
		}
		// 组名解析：本租户优先，其次共享内置组
		group, err := viewsutils.FindGroupByName(db, tenant, in.GroupName)
		if err != nil {
			return rbacLookupError(err)
		}
		if codeErr := ensureNotSelfModification(actor.UnionID.String(), unionID.String()); codeErr != nil {
			return codeErr
		}
		if codeErr := ensureCanAddUserToGroup(db, enforcer, actor.UnionID.String(), &target, group, tenant); codeErr != nil {
			return codeErr
		}

		nsp := membershipTenant(group, tenant)
		if _, err := enforcer.AddGroupingPolicy(unionID.String(), core.GroupKey(group.OwnerTenant, group.Name), nsp); err != nil {
			return errors.WithStack(err)
		}
		return nil
	}); err != nil {
		abortWithRbacError(c, err)
		return
	}

	// DB 与策略引擎均已更新：广播通知其它副本重载策略，失败仅告警降级。
	middlewares.BroadcastRbacChange(c, deps.HotSync, tenant, "user-group-join")
	response.SimpleOK.AbortWithGinH(c)
}

// UserGroupLeave 处理用户离开用户组请求。
//
// 守卫：禁止把自身移出用户组；目标用户必须在本租户可见；用户组必须归属本租户
// 或为共享内置组；移出 system/superuser 组时不得移除最后一名启用的超级管理员。
func UserGroupLeave(c *gin.Context, deps views.Deps) {
	unionID, ok := views.GetUUIDParam(c, "unionID")
	if !ok {
		return
	}
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	var in UserGroupIn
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
	enforcer := deps.Rbac
	if err := rbac.WithWriteLock(func() error {
		var target core.User
		if err := db.First(&target, "union_id = ?", unionID).Error; err != nil {
			return rbacLookupError(err)
		}
		group, err := viewsutils.FindGroupByName(db, tenant, in.GroupName)
		if err != nil {
			return rbacLookupError(err)
		}
		if codeErr := ensureNotSelfModification(actor.UnionID.String(), unionID.String()); codeErr != nil {
			return codeErr
		}
		if !userVisibleInTenant(db, &target, tenant) {
			return response.ErrPrivilegeEscalationDenied
		}
		if codeErr := ensureGroupAssignable(group, tenant); codeErr != nil {
			return codeErr
		}
		if group.OwnerTenant == base.SystemTenant && group.Name == base.SuperuserGroup {
			if codeErr := ensureNotLastSuperuser(db, unionID.String()); codeErr != nil {
				return codeErr
			}
		}
		// 移出租户管理员同样可能让租户无人可治：与超管同等保护
		if group.OwnerTenant == base.WideMatchLabel && group.Name == base.TenantAdminGroup {
			if codeErr := ensureNotLastTenantAdmin(db, unionID.String(), tenant); codeErr != nil {
				return codeErr
			}
		}

		nsp := membershipTenant(group, tenant)
		if _, err := enforcer.RemoveGroupingPolicy(unionID.String(), core.GroupKey(group.OwnerTenant, group.Name), nsp); err != nil {
			return errors.WithStack(err)
		}
		return nil
	}); err != nil {
		abortWithRbacError(c, err)
		return
	}

	// DB 与策略引擎均已更新：广播通知其它副本重载策略，失败仅告警降级。
	middlewares.BroadcastRbacChange(c, deps.HotSync, tenant, "user-group-leave")
	response.SimpleOK.AbortWithGinH(c)
}

// UserFrontendConfigReset 管理员重置指定用户的前端页面配置
// 路由：POST /api/v1/admin/user/:unionID/frontend-config/reset
// 功能：清空用户的配置内容与哈希，并将版本号重置为 0；
// 同步开关状态保留不变，由用户自行决定是否继续同步
//
// 参数:
//   - c *gin.Context: Gin框架的上下文对象，包含HTTP请求和响应信息
//
// URL参数:
//   - unionID: 用户的全局唯一标识符，必须为有效的UUID格式
//
// 响应:
//   - 成功: 返回操作成功的响应
//   - 失败: 返回相应的错误信息
func UserFrontendConfigReset(c *gin.Context, deps views.Deps) {
	// 从URL参数中获取用户unionID并验证
	unionID, ok := views.GetUUIDParam(c, "unionID")
	if !ok {
		return
	}
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 获取数据库连接与策略引擎
	db := deps.Core.Database(c)
	enforcer := deps.Rbac

	// 账号级操作：目标必须归属请求租户；非超级管理员不得重置超级管理员配置
	var target core.User
	if err := db.First(&target, "union_id = ? AND owner_tenant = ?", unionID, tenant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if codeErr := ensureCanOperateAccount(c, enforcer, &target); codeErr != nil {
		codeErr.AbortWithGinH(c)
		return
	}

	// 清空配置内容与哈希并重置版本号
	if err := db.Model(&core.User{}).
		Where("union_id = ? AND owner_tenant = ?", unionID, tenant).
		Updates(map[string]any{
			"frontend_config":         "",
			"frontend_config_hash":    "",
			"frontend_config_version": 0,
		}).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 返回操作成功的响应
	response.SimpleOK.AbortWithGinH(c)
}
