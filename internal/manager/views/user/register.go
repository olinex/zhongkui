// Package user 提供用户认证域（注册 / 登录 / 令牌 / 资料）的 API 处理器与视图 In/Out 结构体。
package user

import (
	"net/http"

	"zhongkuisec.com/zhongkui/internal/ai/capability"
	"zhongkuisec.com/zhongkui/internal/manager/views"
)

// RegisterRoutes 注册 /api/v1/user 用户接口路由。
// 用户相关接口，包括公共接口和个人接口。
func RegisterRoutes(ctx *views.RegisterContext) {
	// 创建用户接口组，包含公共接口和个人接口
	userGroup := ctx.V1Group.Group("/user")
	{
		// ========== 公共接口（无需认证） ==========
		// 这些接口对所有用户开放，用于账户登录

		// 密码登录 - 使用用户名密码进行登录认证
		userGroup.POST(
			"/password/login",
			ctx.Authenticator,                       // 认证器注入，用于生成JWT令牌
			views.Bind(ctx.Deps, UserPasswordLogin), // 密码登录处理函数（登录限流经全局 RateLimiterFactory 场景取用）
		)
		// 密码登录元信息
		views.RegisterApi(userGroup, "/password/login", "密码登录 - 使用用户名密码进行登录认证",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserPasswordLoginIn](), views.WithBodyOutput[UserTokenOut]()),
		)
		// 忘记密码 - 未登录态提交账号名与邮箱，校验一致后发送带重置链接的邮件
		userGroup.POST(
			"/password/forgot",
			views.Bind(ctx.Deps, UserPasswordForgot), // 忘记密码处理函数（申请限流经全局 RateLimiterFactory 场景取用）
		)
		// 忘记密码元信息
		views.RegisterApi(userGroup, "/password/forgot", "忘记密码 - 未登录态提交账号名与邮箱，校验一致后发送带重置链接的邮件",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserPasswordForgotIn]()),
		)
		// 重置密码 - 通过邮件链接携带的令牌设置新密码
		userGroup.POST(
			"/password/reset",
			views.Bind(ctx.Deps, UserPasswordResetByToken), // 重置密码处理函数
		)
		// 重置密码元信息
		views.RegisterApi(userGroup, "/password/reset", "重置密码 - 通过邮件链接携带的令牌设置新密码",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserPasswordResetByTokenIn]()),
		)

		// JWT令牌刷新 - 刷新过期的JWT访问令牌（豁免强制认证与授权：
		// 刷新窗口内用过期 access token 换发，强制认证会拒绝，且授权依赖的 GetUser 不可达）
		// 注册在 /user 组下的全局路径 /api/v1/user/jwt/refresh，与命名空间隔离的 /self 子组无关
		userGroup.POST(
			"/jwt/refresh",
			ctx.Authenticator,                        // 认证器注入，用于生成新令牌
			views.Bind(ctx.Deps, UserSelfJwtRefresh), // JWT刷新处理函数
		)
		// JWT令牌刷新元信息
		views.RegisterApi(userGroup, "/jwt/refresh", "JWT令牌刷新", views.WithMethod(http.MethodPost, views.WithBodyOutput[UserTokenOut]()))
	}

	{
		// ========== 个人接口（需要认证） ==========
		// 这些接口需要用户已登录认证，用于管理个人账户和资源

		// 创建个人接口子组：/api/v1/user/self
		// 个人接口仅需认证（authenticator → forceAuthenticate）；静态依赖经 views.Deps 注入。
		selfGroup := userGroup.Group(
			"/self",
			ctx.Authenticator,     // 认证器注入
			ctx.ForceAuthenticate, // 强制认证，确保用户已登录
		)

		// 密码重置 - 用户修改自己的登录密码
		selfGroup.POST("/password/reset", views.Bind(ctx.Deps, UserSelfPasswordReset))
		// 密码重置元信息
		views.RegisterApi(selfGroup, "/password/reset", "密码重置 - 用户修改自己的登录密码", views.WithMethod(http.MethodPost, views.WithBodyInput[UserPasswordResetIn]()))
		// 授权信息获取 - 获取用户的RBAC权限和可访问的命名空间
		selfGroup.POST("/authorization-info/get", views.Bind(ctx.Deps, UserSelfAuthorizationInfoGet))
		// 授权信息获取元信息
		views.RegisterApi(selfGroup, "/authorization-info/get", "授权信息获取 - 获取用户的RBAC权限和可访问的命名空间",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[AuthorizationInfoOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.permission",
				Domain:    "user",
				Intent:    "查看当前用户的 RBAC 权限与可访问命名空间",
				Entities:  []string{"rbac_policies", "namespaces"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 当前命名空间设置 - 记录用户最近选择的命名空间（登录后落地页的权威来源）
		selfGroup.POST("/namespace/set", views.Bind(ctx.Deps, UserSelfNamespaceSet))
		// 当前命名空间设置元信息
		views.RegisterApi(selfGroup, "/namespace/set", "当前命名空间设置 - 记录用户最近选择的命名空间（登录后落地页的权威来源）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserSelfNamespaceSetIn]()),
		)
		// 邀请兑换 - 凭邀请码把当前账号加入邀请所属命名空间与用户组
		selfGroup.POST("/invitation/redeem", views.Bind(ctx.Deps, UserSelfInvitationRedeem))
		// 邀请兑换元信息
		views.RegisterApi(selfGroup, "/invitation/redeem", "邀请兑换 - 凭邀请码把当前账号加入邀请所属命名空间与用户组",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserSelfInvitationRedeemIn](), views.WithBodyOutput[UserSelfInvitationRedeemOut]()),
		)
		// 个人资料修改 - 仅更新昵称（邮箱变更走独立接口，需口令再认证）
		selfGroup.POST("/profile/change", views.Bind(ctx.Deps, UserSelfProfileChange))
		// 个人资料修改元信息
		views.RegisterApi(selfGroup, "/profile/change", "个人资料修改 - 仅更新昵称（邮箱变更走独立接口）", views.WithMethod(http.MethodPost, views.WithBodyInput[UserSelfProfileChangeIn]()))
		// 登录邮箱变更 - 校验当前口令后改绑邮箱并轮换令牌
		selfGroup.POST("/email/change", views.Bind(ctx.Deps, UserSelfEmailChange))
		// 登录邮箱变更元信息
		views.RegisterApi(selfGroup, "/email/change", "登录邮箱变更 - 校验当前口令后改绑邮箱并轮换令牌",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserSelfEmailChangeIn]()),
		)
		// 访问密钥列表获取 - 获取用户的所有访问密钥
		selfGroup.POST("/access-key/list", views.Bind(ctx.Deps, UserSelfAccessKeyListGet))
		// 访问密钥列表元信息
		views.RegisterApi(selfGroup, "/access-key/list", "访问密钥列表获取 - 获取用户的所有访问密钥",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[UserAccessKeyOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.access-key.list",
				Domain:    "user",
				Intent:    "查看当前用户的访问密钥",
				Entities:  []string{"access_keys"},
				Access:    capability.AccessRead,
				Invokable: false,
			}),
		)
		// 创建访问密钥 - 为用户创建新的访问密钥
		selfGroup.POST("/access-key/create", views.Bind(ctx.Deps, UserSelfAccessKeyCreate))
		// 创建访问密钥元信息
		views.RegisterApi(selfGroup, "/access-key/create", "创建访问密钥 - 为用户创建新的访问密钥",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserAccessKeyCreateIn](), views.WithBodyOutput[UserAccessKeyOut]()),
		)
		// 更新访问密钥可用领域 - 调整密钥可用于哪些对外服务
		selfGroup.POST("/access-key/:id/update", views.Bind(ctx.Deps, UserSelfAccessKeyUpdate))
		// 更新访问密钥可用领域元信息
		views.RegisterApi(selfGroup, "/access-key/:id/update", "更新访问密钥可用领域 - 调整密钥可用于哪些对外服务",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserAccessKeyUpdateIn](), views.WithBodyOutput[UserAccessKeyOut]()),
		)
		// 删除访问密钥 - 删除指定的访问密钥
		selfGroup.POST("/access-key/:id/remove", views.Bind(ctx.Deps, UserSelfAccessKeyRemove))
		// 删除访问密钥元信息
		views.RegisterApi(selfGroup, "/access-key/:id/remove", "删除访问密钥 - 删除指定的访问密钥", views.WithMethod(http.MethodPost))
		// 激活访问密钥 - 启用已禁用的访问密钥
		selfGroup.POST("/access-key/:id/activate", views.Bind(ctx.Deps, UserSelfAccessKeyEnabled(true)))
		// 激活访问密钥元信息
		views.RegisterApi(selfGroup, "/access-key/:id/activate", "激活访问密钥 - 启用已禁用的访问密钥", views.WithMethod(http.MethodPost, views.WithBodyOutput[UserAccessKeyOut]()))
		// 停用访问密钥 - 禁用正在使用的访问密钥
		selfGroup.POST("/access-key/:id/deactivate", views.Bind(ctx.Deps, UserSelfAccessKeyEnabled(false)))
		// 停用访问密钥元信息
		views.RegisterApi(selfGroup, "/access-key/:id/deactivate", "停用访问密钥 - 禁用正在使用的访问密钥", views.WithMethod(http.MethodPost, views.WithBodyOutput[UserAccessKeyOut]()))
		// 前端配置查询 - 获取当前用户保存的前端页面配置
		selfGroup.POST("/frontend-config/get", views.Bind(ctx.Deps, UserSelfFrontendConfigGet))
		// 前端配置查询元信息
		views.RegisterApi(selfGroup, "/frontend-config/get", "前端配置查询 - 获取当前用户保存的前端页面配置",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[UserFrontendConfigOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.frontend-config.get",
				Domain:    "user",
				Intent:    "查看当前用户保存的前端页面配置",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: false,
			}),
		)
		// 前端配置同步 - 上传当前用户的前端页面配置（乐观锁并发校验）
		selfGroup.POST("/frontend-config/sync", views.Bind(ctx.Deps, UserSelfFrontendConfigSync))
		// 前端配置同步元信息
		views.RegisterApi(selfGroup, "/frontend-config/sync", "前端配置同步 - 上传当前用户的前端页面配置（乐观锁并发校验）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserFrontendConfigSyncIn](), views.WithBodyOutput[UserFrontendConfigOut]()),
		)
		// 前端配置同步开关 - 设置当前用户是否开启前端配置同步
		selfGroup.POST("/frontend-config/sync-enabled/set", views.Bind(ctx.Deps, UserSelfFrontendConfigSyncEnabledSet))
		// 前端配置同步开关元信息
		views.RegisterApi(selfGroup, "/frontend-config/sync-enabled/set", "前端配置同步开关 - 设置当前用户是否开启前端配置同步",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserFrontendConfigSyncEnabledIn]()),
		)
	}
}
