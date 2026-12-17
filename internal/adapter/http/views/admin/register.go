// RegisterRoutes 注册 /api/v1/admin 管理接口路由。
package admin

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/user"
	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// RegisterRoutes 注册 /api/v1/admin 管理接口路由。
// 管理接口需要完整的认证和授权，用于系统管理和配置。
func RegisterRoutes(group *gin.RouterGroup, deps views.Deps, access views.AccessControl) {
	adminGroup := group.Group(
		"/admin", // 管理接口路径前缀
		// 统一访问控制链：租户提取 → 租户校验 → 认证（租户范围内）→ RBAC → 授权
		access.Tenant...,
	)
	// 枚举查询接口仅需认证：单独分组，使用无租户的仅认证链，
	// 避免在通用授权逻辑中按路径开“仅认证”例外。
	enumGroup := group.Group(
		"/admin",
		access.Authenticated...,
	)
	{
		// ========== 服务状态接口 ==========
		// 读取 etcd 服务目录，向用户呈现各类服务的整体运行状态
		adminGroup.POST("/service/list", views.Bind(deps, ServiceListGet))
		views.RegisterApi(adminGroup, "/service/list", "读取 etcd 服务目录，向用户呈现各类服务的整体运行状态",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[ServiceListOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "platform.service.list",
				Domain:    "platform",
				Intent:    "查看平台服务运行状态",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)

		// ========== 用户管理接口 ==========
		// 提供用户信息的增删改查和状态管理功能

		// 用户列表查询 - 支持分页、搜索和排序
		adminGroup.POST("/user/list", views.Bind(deps, UserListGet))
		// 用户列表自省信息 - 返回搜索选项、表格列与各 HTTP 方法的入参出参结构体定义
		views.RegisterListApi[*views.UserListGetSearchIn, *UserListOut](adminGroup, "/user/list", "用户列表查询 - 支持分页、搜索和排序",
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.list",
				Domain:    "user",
				Intent:    "查看平台用户列表",
				Entities:  []string{"users"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 创建用户 - 管理员创建新用户账户
		adminGroup.POST("/user/create", views.Bind(deps, UserCreate))
		// 创建用户元信息
		views.RegisterApi(adminGroup, "/user/create", "创建用户 - 管理员创建新用户账户", views.WithMethod(http.MethodPost, views.WithBodyInput[UserCreateIn]()))
		// 用户详情查询 - 根据unionID获取用户详细信息
		adminGroup.POST("/user/:unionID/get", views.Bind(deps, UserDetailGet))
		// 用户详情元信息
		views.RegisterApi(adminGroup, "/user/:unionID/get", "用户详情查询 - 根据unionID获取用户详细信息",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[UserDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.detail",
				Domain:    "user",
				Intent:    "查看用户详情",
				Entities:  []string{"users", "groups", "rbac_policies"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 用户信息更新 - 更新用户基本信息
		adminGroup.POST("/user/:unionID/update", views.Bind(deps, UserUpdate))
		// 用户信息更新元信息
		views.RegisterApi(adminGroup, "/user/:unionID/update", "用户信息更新 - 更新用户基本信息", views.WithMethod(http.MethodPost, views.WithBodyInput[user.UserProfileChangeIn]()))
		// 用户激活 - 批量启用用户账户
		adminGroup.POST("/user/activate", views.Bind(deps, UserBatchSetActive(true)))
		// 用户激活元信息
		views.RegisterApi(adminGroup, "/user/activate", "用户激活 - 批量启用用户账户",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserBatchActiveIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 用户停用 - 批量禁用用户账户
		adminGroup.POST("/user/deactivate", views.Bind(deps, UserBatchSetActive(false)))
		// 用户停用元信息
		views.RegisterApi(adminGroup, "/user/deactivate", "用户停用 - 批量禁用用户账户",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserBatchActiveIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 管理员重置用户密码 - 强制重置指定用户的登录密码，可指定新密码或随机生成
		adminGroup.POST("/user/:unionID/password/reset", views.Bind(deps, UserPasswordReset))
		// 管理员重置用户密码元信息
		views.RegisterApi(adminGroup, "/user/:unionID/password/reset", "管理员重置用户密码 - 强制重置指定用户的登录密码，可指定新密码或随机生成",
			views.WithMethod(http.MethodPost, views.WithBodyInput[AdminUserPasswordResetIn](), views.WithBodyOutput[AdminUserPasswordResetOut]()),
		)
		// 用户加入用户组 - 将用户添加到指定用户组（成员关系租户为请求租户）
		adminGroup.POST("/user/:unionID/join-group", views.Bind(deps, UserGroupJoin))
		// 用户加入用户组元信息
		views.RegisterApi(adminGroup, "/user/:unionID/join-group", "用户加入用户组 - 将用户添加到指定用户组（成员关系租户为请求租户）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserGroupIn]()),
		)
		// 用户离开用户组 - 将用户从指定用户组移除
		adminGroup.POST("/user/:unionID/leave-group", views.Bind(deps, UserGroupLeave))
		// 用户离开用户组元信息
		views.RegisterApi(adminGroup, "/user/:unionID/leave-group", "用户离开用户组 - 将用户从指定用户组移除", views.WithMethod(http.MethodPost, views.WithBodyInput[UserGroupIn]()))
		// 重置用户前端配置 - 清空指定用户保存的前端页面配置
		adminGroup.POST("/user/:unionID/frontend-config/reset", views.Bind(deps, UserFrontendConfigReset))
		// 重置用户前端配置元信息
		views.RegisterApi(adminGroup, "/user/:unionID/frontend-config/reset", "重置用户前端配置 - 清空指定用户保存的前端页面配置", views.WithMethod(http.MethodPost))
		// ========== 用户组管理接口 ==========
		// 管理用户组及其RBAC权限策略

		// 用户组列表查询 - 获取所有用户组信息
		adminGroup.POST("/group/list", views.Bind(deps, GroupListGet))
		// 用户组列表自省信息 - 返回搜索选项、表格列与各 HTTP 方法的入参出参结构体定义
		views.RegisterListApi[*views.GroupListGetSearchIn, *GroupListOut](adminGroup, "/group/list", "用户组列表查询 - 获取所有用户组信息",
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.group.list",
				Domain:    "user",
				Intent:    "查看用户组列表",
				Entities:  []string{"groups"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 创建用户组 - 创建新的用户组
		adminGroup.POST("/group/create", views.Bind(deps, GroupCreate))
		// 创建用户组元信息
		views.RegisterApi(adminGroup, "/group/create", "创建用户组 - 创建新的用户组", views.WithMethod(http.MethodPost, views.WithBodyInput[GroupCreateIn]()))
		// 用户组详情查询 - 根据名称获取用户组详细信息
		adminGroup.POST("/group/:name/get", views.Bind(deps, GroupDetailGet))
		// 用户组详情元信息
		views.RegisterApi(adminGroup, "/group/:name/get", "用户组详情查询 - 根据名称获取用户组详细信息",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[GroupDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.group.detail",
				Domain:    "user",
				Intent:    "查看用户组详情及其关联角色",
				Entities:  []string{"groups", "roles"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 用户组信息更新 - 更新用户组基本信息
		adminGroup.POST("/group/:name/update", views.Bind(deps, GroupUpdate))
		// 用户组信息更新元信息
		views.RegisterApi(adminGroup, "/group/:name/update", "用户组信息更新 - 更新用户组基本信息", views.WithMethod(http.MethodPost, views.WithBodyInput[GroupUpdateIn]()))
		// 删除用户组 - 批量删除指定的用户组
		adminGroup.POST("/group/delete", views.Bind(deps, GroupBatchDelete))
		// 删除用户组元信息
		views.RegisterApi(adminGroup, "/group/delete", "删除用户组 - 批量删除指定的用户组",
			views.WithMethod(http.MethodPost, views.WithBodyInput[GroupBatchDeleteIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 用户组关联角色 - 关联后由物化服务生成用户组 p 行
		adminGroup.POST("/group/:name/role/add", views.Bind(deps, GroupRoleAdd))
		// 用户组关联角色元信息
		views.RegisterApi(adminGroup, "/group/:name/role/add", "用户组关联角色 - 关联后由物化服务生成用户组 p 行",
			views.WithMethod(http.MethodPost, views.WithBodyInput[GroupRoleIn]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.group.role.add",
				Domain:    "user",
				Intent:    "为用户组关联角色",
				Entities:  []string{"groups", "roles", "group_roles"},
				Access:    capability.AccessWrite,
				Invokable: false,
			}),
		)
		// 用户组取消关联角色 - 取消后按剩余角色重新物化用户组 p 行
		adminGroup.POST("/group/:name/role/remove", views.Bind(deps, GroupRoleRemove))
		// 用户组取消关联角色元信息
		views.RegisterApi(adminGroup, "/group/:name/role/remove", "用户组取消关联角色 - 取消后按剩余角色重新物化用户组 p 行",
			views.WithMethod(http.MethodPost, views.WithBodyInput[GroupRoleIn]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.group.role.remove",
				Domain:    "user",
				Intent:    "取消用户组的角色关联",
				Entities:  []string{"groups", "roles", "group_roles"},
				Access:    capability.AccessWrite,
				Invokable: false,
			}),
		)

		// ========== 租户邀请接口 ==========
		// 邀请把「已有账号」拉进本租户的用户组；兑换在个人端 /user/self 完成（仅认证）

		// 邀请列表 - 当前租户的邀请（按创建时间倒序）
		adminGroup.POST("/invitation/list", views.Bind(deps, InvitationList))
		// 邀请列表元信息
		views.RegisterListApi[*views.InvitationListGetSearchIn, *InvitationOut](adminGroup, "/invitation/list", "邀请列表 - 当前租户的邀请（支持分页、排序、过滤与字段投影）",
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.invitation.list",
				Domain:    "user",
				Intent:    "查看当前租户的邀请码及其使用情况",
				Entities:  []string{"tenant_invitations"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 签发邀请 - 生成一次性兑换码
		adminGroup.POST("/invitation/create", views.Bind(deps, InvitationCreate))
		// 签发邀请元信息
		views.RegisterApi(adminGroup, "/invitation/create", "签发邀请 - 生成一次性兑换码",
			views.WithMethod(http.MethodPost, views.WithBodyInput[InvitationCreateIn](), views.WithBodyOutput[InvitationCreateOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.invitation.create",
				Domain:    "user",
				Intent:    "签发邀请码，让已有账号加入本租户的指定用户组",
				Entities:  []string{"tenant_invitations", "groups"},
				Access:    capability.AccessWrite,
				Invokable: false,
			}),
		)
		// 撤销邀请 - 置撤销时间并保留审计痕迹
		adminGroup.POST("/invitation/:id/revoke", views.Bind(deps, InvitationRevoke))
		// 撤销邀请元信息
		views.RegisterApi(adminGroup, "/invitation/:id/revoke", "撤销邀请 - 置撤销时间并保留审计痕迹",
			views.WithMethod(http.MethodPost),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.invitation.revoke",
				Domain:    "user",
				Intent:    "撤销尚未使用的邀请码",
				Entities:  []string{"tenant_invitations"},
				Access:    capability.AccessWrite,
				Invokable: false,
			}),
		)

		// ========== 角色管理接口 ==========
		// 角色是权限模板的集合，只用于写入期生成用户组 p 行，不参与运行时鉴权

		// 角色列表查询 - 按归属租户返回本租户与共享角色
		adminGroup.POST("/role/list", views.Bind(deps, RoleListGet))
		// 角色列表自省信息
		views.RegisterListApi[*views.RoleListGetSearchIn, *RoleListOut](adminGroup, "/role/list", "角色列表查询 - 按归属租户返回本租户与共享角色",
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.role.list",
				Domain:    "user",
				Intent:    "查看角色列表及其权限模板",
				Entities:  []string{"roles", "role_permissions"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 创建角色 - 创建归属请求租户的角色
		adminGroup.POST("/role/create", views.Bind(deps, RoleCreate))
		// 创建角色元信息
		views.RegisterApi(adminGroup, "/role/create", "创建角色 - 创建归属请求租户的角色", views.WithMethod(http.MethodPost, views.WithBodyInput[RoleCreateIn]()))
		// 角色详情查询 - 返回角色基本信息与权限模板
		adminGroup.POST("/role/:name/get", views.Bind(deps, RoleDetailGet))
		// 角色详情元信息
		views.RegisterApi(adminGroup, "/role/:name/get", "角色详情查询 - 返回角色基本信息与权限模板",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[RoleDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.role.detail",
				Domain:    "user",
				Intent:    "查看角色详情及其权限模板",
				Entities:  []string{"roles", "role_permissions", "rbac_policy_templates"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 角色信息更新 - 仅更新描述，角色名不可修改
		adminGroup.POST("/role/:name/update", views.Bind(deps, RoleUpdate))
		// 角色信息更新元信息
		views.RegisterApi(adminGroup, "/role/:name/update", "角色信息更新 - 仅更新描述，角色名不可修改", views.WithMethod(http.MethodPost, views.WithBodyInput[RoleUpdateIn]()))
		// 删除角色 - 批量删除指定的角色
		adminGroup.POST("/role/delete", views.Bind(deps, RoleBatchDelete))
		// 删除角色元信息
		views.RegisterApi(adminGroup, "/role/delete", "删除角色 - 批量删除指定的角色",
			views.WithMethod(http.MethodPost, views.WithBodyInput[RoleBatchDeleteIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 角色添加权限模板 - 写入后重新物化关联用户组
		adminGroup.POST("/role/:name/permission/add", views.Bind(deps, RolePermissionAdd))
		// 角色添加权限模板元信息
		views.RegisterApi(adminGroup, "/role/:name/permission/add", "角色添加权限模板 - 写入后重新物化关联用户组",
			views.WithMethod(http.MethodPost, views.WithBodyInput[RolePermissionIn]()),
		)
		// 角色移除权限模板 - 删除后重新物化关联用户组
		adminGroup.POST("/role/:name/permission/remove", views.Bind(deps, RolePermissionRemove))
		// 角色移除权限模板元信息
		views.RegisterApi(adminGroup, "/role/:name/permission/remove", "角色移除权限模板 - 删除后重新物化关联用户组",
			views.WithMethod(http.MethodPost, views.WithBodyInput[RolePermissionIn]()),
		)
		// ========== RBAC策略模板管理接口 ==========
		// 管理预定义的RBAC权限策略模板

		// RBAC策略模板列表查询 - 获取所有可用的权限策略模板
		adminGroup.POST("/rbac-policy-template/list", views.Bind(deps, RbacPolicyTemplateListGet))
		// RBAC策略模板列表自省信息 - 返回搜索选项、表格列与各 HTTP 方法的入参出参结构体定义
		views.RegisterListApi[*views.RbacPolicyTemplateListGetSearchIn, *RbacPolicyTemplateListOut](adminGroup, "/rbac-policy-template/list", "RBAC策略模板列表查询 - 获取所有可用的权限策略模板",
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.rbac-template.list",
				Domain:    "user",
				Intent:    "查看可用的 RBAC 策略模板",
				Entities:  []string{"rbac_policy_templates"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)

		// ========== 租户管理接口 ==========
		// 管理多租户，实现资源隔离

		// 租户列表查询 - 获取所有租户信息
		adminGroup.POST("/tenant/list", views.Bind(deps, TenantListGet))
		// 租户列表自省信息 - 返回搜索选项、表格列与各 HTTP 方法的入参出参结构体定义
		views.RegisterListApi[*views.TenantListGetSearchIn, *TenantListOut](adminGroup, "/tenant/list", "租户列表查询 - 获取所有租户信息",
			views.WithCapability(views.CapabilityMeta{
				ID:        "platform.tenant.list",
				Domain:    "platform",
				Intent:    "查看当前部署的租户",
				Entities:  []string{"tenants"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 创建租户 - 创建新的租户
		adminGroup.POST("/tenant/create", views.Bind(deps, TenantCreate))
		// 创建租户元信息
		views.RegisterApi(adminGroup, "/tenant/create", "创建租户 - 创建新的租户（创建者自动加入该租户的 tenant-admin，可选生成管理员邀请码）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TenantCreateIn](), views.WithBodyOutput[TenantCreateOut]()),
		)
		// 租户详情查询 - 根据名称获取租户详细信息
		adminGroup.POST("/tenant/:name/get", views.Bind(deps, TenantDetailGet))
		// 租户详情元信息
		views.RegisterApi(adminGroup, "/tenant/:name/get", "租户详情查询 - 根据名称获取租户详细信息",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[TenantDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "platform.tenant.detail",
				Domain:    "platform",
				Intent:    "查看租户详情",
				Entities:  []string{"tenants"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 租户信息更新 - 更新租户配置
		adminGroup.POST("/tenant/:name/update", views.Bind(deps, TenantUpdate))
		// 租户信息更新元信息
		views.RegisterApi(adminGroup, "/tenant/:name/update", "租户信息更新 - 更新租户配置", views.WithMethod(http.MethodPost, views.WithBodyInput[TenantUpdateIn]()))
		// 租户生命周期状态 - 暂停或恢复租户（数据保留，恢复后立即可用）
		adminGroup.POST("/tenant/:name/status", views.Bind(deps, TenantStatusSet))
		// 租户生命周期状态元信息
		views.RegisterApi(adminGroup, "/tenant/:name/status", "租户生命周期状态 - 暂停或恢复租户（数据保留，恢复后立即可用）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TenantStatusIn]()),
		)
		// 删除租户 - 批量删除指定的租户
		adminGroup.POST("/tenant/delete", views.Bind(deps, TenantBatchDelete))
		// 删除租户元信息
		views.RegisterApi(adminGroup, "/tenant/delete", "删除租户 - 批量删除指定的租户",
			views.WithMethod(http.MethodPost, views.WithBodyInput[TenantBatchDeleteIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)

		// ========== 抓包器管理接口 ==========
		// 管理网络数据包抓取器配置，需要etcd中间件进行配置同步

		// 抓包器列表查询 - 获取所有抓包器配置
		adminGroup.POST("/capturer/list", views.Bind(deps, CapturerListGet))
		// 抓包器列表自省信息 - 返回搜索选项、表格列与各 HTTP 方法的入参出参结构体定义
		views.RegisterListApi[*views.CapturerListGetSearchIn, *CapturerListOut](adminGroup, "/capturer/list", "抓包器列表查询 - 获取所有抓包器配置",
			views.WithCapability(views.CapabilityMeta{
				ID:        "capturer.list",
				Domain:    "capturer",
				Intent:    "查看采集器配置与运行状态",
				Entities:  []string{"capturers"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 创建抓包器 - 创建新的抓包器配置（需要etcd中间件）
		adminGroup.POST("/capturer/create", views.Bind(deps, CapturerCreate))
		// 创建抓包器元信息
		views.RegisterApi(adminGroup, "/capturer/create", "创建抓包器 - 创建新的抓包器配置（需要etcd中间件）", views.WithMethod(http.MethodPost, views.WithBodyInput[CapturerCreateIn]()))
		// 抓包器详情查询 - 根据ID获取抓包器详细信息（需要etcd中间件）
		adminGroup.POST("/capturer/:id/get", views.Bind(deps, CapturerDetailGet))
		// 抓包器详情元信息
		views.RegisterApi(adminGroup, "/capturer/:id/get", "抓包器详情查询 - 根据ID获取抓包器详细信息（需要etcd中间件）",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[CapturerDetailOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "capturer.detail",
				Domain:    "capturer",
				Intent:    "查看单个采集器的完整配置",
				Entities:  []string{"capturers"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 抓包器信息更新 - 更新抓包器配置（需要etcd中间件）
		adminGroup.POST("/capturer/:id/update", views.Bind(deps, CapturerUpdate))
		// 抓包器信息更新元信息
		views.RegisterApi(adminGroup, "/capturer/:id/update", "抓包器信息更新 - 更新抓包器配置（需要etcd中间件）", views.WithMethod(http.MethodPost, views.WithBodyInput[CapturerConfigIn]()))
		// 删除抓包器 - 批量删除指定的抓包器配置（需要etcd中间件）
		adminGroup.POST("/capturer/delete", views.Bind(deps, CapturerBatchDelete))
		// 删除抓包器元信息
		views.RegisterApi(adminGroup, "/capturer/delete", "删除抓包器 - 批量删除指定的抓包器配置（需要etcd中间件）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[CapturerBatchDeleteIn](), views.WithBodyOutput[views.BatchResultOut]()),
		)
		// 采集器运行状态列表 - 读取 etcd 中 reporter 代为写入的在线会话状态
		adminGroup.POST("/capturer/status/list", views.Bind(deps, CapturerStatusListGet))
		// 采集器运行状态列表元信息（仅输出，无请求体）
		views.RegisterApi(adminGroup, "/capturer/status/list", "采集器运行状态列表 - 读取 etcd 中 reporter 代为写入的在线会话状态",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[CapturerStatusListOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "capturer.status.list",
				Domain:    "capturer",
				Intent:    "查看采集器在线运行状态",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)

		// ========== 统一枚举获取接口（仅认证） ==========
		// 前端获取枚举值（key/value）与可读 label 的唯一通道，值来源为 enum 注册表；
		// 该分组不挂载授权中间件，因此不需要权限模板。
		enumGroup.POST("/enum/get", views.EnumGet)
		// 枚举类查询元信息
		views.RegisterApi(enumGroup, "/enum/get", "前端获取枚举值（key/value）与可读 label 的唯一通道，值来源为 enum 注册表",
			views.WithMethod(http.MethodPost, views.WithBodyInput[views.EnumGetIn](), views.WithBodyOutput[views.EnumTypeOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "platform.enum.get",
				Domain:    "platform",
				Intent:    "按枚举类与语言查询枚举条目",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 枚举全量类查询 - 按语言返回全部枚举类条目
		enumGroup.POST("/enum/list", views.EnumList)
		// 枚举全量类查询元信息
		views.RegisterApi(enumGroup, "/enum/list", "枚举全量类查询 - 按语言返回全部枚举类条目",
			views.WithMethod(http.MethodPost, views.WithBodyInput[views.EnumListIn](), views.WithBodyOutput[views.EnumListOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "platform.enum.list",
				Domain:    "platform",
				Intent:    "查询全部枚举类条目",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)

		// ========== 配置同步面板接口 ==========
		// 聚合统一配置变更总线的运行状态与审计事件，并提供手动全量重同步

		// 通道列表 - 各配置域的最新 revision、实例落后量与运行状态
		adminGroup.POST("/configsync/channel/list", views.Bind(deps, ConfigSyncChannelList))
		// 通道列表元信息（仅输出，无请求体）
		views.RegisterApi(adminGroup, "/configsync/channel/list", "配置同步通道列表 - 返回各配置域的最新 revision、实例落后量与运行状态汇总",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[ConfigSyncChannelListOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "platform.configsync.channel.list",
				Domain:    "platform",
				Intent:    "查看配置变更总线的通道订阅、落后量与健康状态",
				Entities:  []string{"config_change_events"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 事件列表 - 配置变更审计事件按时间倒序分页（标准搜索：过滤/排序/关键词/字段投影）
		adminGroup.POST("/configsync/event/list", views.Bind(deps, ConfigSyncEventListGet))
		// 事件列表元信息
		views.RegisterListApi[*views.ConfigSyncEventListGetSearchIn, *ConfigSyncEventOut](adminGroup, "/configsync/event/list", "配置同步事件列表 - 按配置域、租户、时间范围与来源分页查询变更审计事件",
			views.WithCapability(views.CapabilityMeta{
				ID:        "platform.configsync.event.list",
				Domain:    "platform",
				Intent:    "查看配置变更事件时间线",
				Entities:  []string{"config_change_events"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 手动全量重同步 - 向指定配置域发布空 key 信号，由各订阅进程各自收敛
		adminGroup.POST("/configsync/resync", views.Bind(deps, ConfigSyncResync))
		// 手动全量重同步元信息
		views.RegisterApi(adminGroup, "/configsync/resync", "配置同步手动重同步 - 向指定配置域发布全量信号，由各订阅进程各自读库收敛",
			views.WithMethod(http.MethodPost, views.WithBodyInput[ConfigSyncResyncIn](), views.WithBodyOutput[ConfigSyncResyncOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "platform.configsync.resync",
				Domain:    "platform",
				Intent:    "手动触发指定配置域的全量重同步",
				Entities:  []string{"config_change_events"},
				Access:    capability.AccessWrite,
				Invokable: false,
			}),
		)

		// ========== 依赖状态自省接口 ==========
		// 返回全部外部依赖（database / redis / etcd / s3 / mail / grpc / llm）的配置与连通状态
		adminGroup.POST("/deps/list", views.Bind(deps, DependencyListGet))
		// 依赖状态列表元信息（仅输出，无请求体）
		views.RegisterApi(adminGroup, "/deps/list", "返回全部外部依赖（database / redis / etcd / s3 / mail / grpc / llm）的配置与连通状态",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[DependencyListOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "platform.dependency.list",
				Domain:    "platform",
				Intent:    "查看外部依赖配置与连通状态",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: false,
			}),
		)

		// ========== 指标序列接口：/api/v1/admin/metrics ==========
		// 只读 raw 库的内置指标明细：清单用于筛选项，概览用于卡片，时间序列用于趋势图。
		// 指标序列是系统运维视角的通用指标浏览器，与反馈闭环的识别域看板分属不同归属。
		{
			metricsGroup := adminGroup.Group("/metrics")
			// 指标清单 - 返回窗口内出现过的指标名、类型、单位与 scope
			metricsGroup.POST("/names", views.Bind(deps, MetricNamesGet))
			// 指标清单元信息
			views.RegisterApi(metricsGroup, "/names", "指标清单查询 - 返回时间窗口内出现过的指标名、类型、单位与 scope（按请求租户过滤）",
				views.WithMethod(http.MethodPost, views.WithBodyInput[MetricNamesIn](), views.WithBodyOutput[MetricNamesOut]()),
				views.WithCapability(views.CapabilityMeta{
					ID:        "platform.metric.names",
					Domain:    "platform",
					Intent:    "查看指标序列清单（指标名、类型、单位与 scope）",
					Entities:  []string{base.TableOtelMetricPoints},
					Access:    capability.AccessRead,
					Invokable: true,
				}),
			)
			// 指标概览 - 按指标名聚合的点数、总量、仪表均值与直方图样本计数 / 总和
			metricsGroup.POST("/summary", views.Bind(deps, MetricSummaryGet))
			// 指标概览元信息
			views.RegisterApi(metricsGroup, "/summary", "指标概览查询 - 按指标名聚合窗口内的点数、总量、仪表均值与直方图样本计数 / 总和",
				views.WithMethod(http.MethodPost, views.WithBodyInput[MetricSummaryIn](), views.WithBodyOutput[MetricSummaryOut]()),
				views.WithCapability(views.CapabilityMeta{
					ID:        "platform.metric.summary",
					Domain:    "platform",
					Intent:    "查看指标概览（点数、总量、均值、直方图样本）",
					Entities:  []string{base.TableOtelMetricPoints},
					Access:    capability.AccessRead,
					Invokable: true,
				}),
			)
			// 指标时间序列 - 按固定步长分桶，可按白名单属性维度拆分多条序列
			metricsGroup.POST("/timeseries", views.Bind(deps, MetricTimeseriesGet))
			// 指标时间序列元信息
			views.RegisterApi(metricsGroup, "/timeseries", "指标时间序列查询 - 按固定步长分桶聚合单个指标，可按白名单属性维度拆分多条序列，并返回存储类型与计量单位",
				views.WithMethod(http.MethodPost, views.WithBodyInput[MetricTimeseriesIn](), views.WithBodyOutput[MetricTimeseriesOut]()),
				views.WithCapability(views.CapabilityMeta{
					ID:        "platform.metric.timeseries",
					Domain:    "platform",
					Intent:    "查看单个指标的时间序列趋势（可按域 / 阶段 / 结果等维度拆分）",
					Entities:  []string{base.TableOtelMetricPoints},
					Access:    capability.AccessRead,
					Invokable: true,
				}),
			)
		}
	}
}
