// Package user 提供用户认证域（注册 / 登录 / 令牌 / 资料）的 API 处理器与视图 In/Out 结构体。
package user

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
)

// RegisterRoutes 注册 /api/v1/user 用户接口路由。
// 用户相关接口，包括公共接口和个人接口。
func RegisterRoutes(group *gin.RouterGroup, deps views.Deps, access views.AccessControl) {
	// 创建用户接口组，包含公共接口和个人接口
	userGroup := group.Group("/user")
	{
		// ========== 公共接口（无需认证） ==========
		// 这些接口对所有用户开放，用于账户登录

		// 密码登录 - 使用用户名密码进行登录认证
		userGroup.POST(
			"/password/login",
			// 凭据签发链：仅注入认证器，处理器据此取回 JWT 认证器生成令牌
			access.Login.Then(views.Bind(deps, UserPasswordLogin))...,
		)
		// 密码登录元信息
		views.RegisterApi(userGroup, "/password/login", "密码登录 - 使用用户名密码进行登录认证",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserPasswordLoginIn](), views.WithBodyOutput[UserSessionOut]()),
		)
		// 忘记密码 - 未登录态提交账号名与邮箱，校验一致后发送带重置链接的邮件
		userGroup.POST(
			"/password/forgot",
			// 无鉴权链：未登录可访问，处理器内做账号与邮箱一致性校验
			access.Public.Then(views.Bind(deps, UserPasswordForgot))...,
		)
		// 忘记密码元信息
		views.RegisterApi(userGroup, "/password/forgot", "忘记密码 - 未登录态提交账号名与邮箱，校验一致后发送带重置链接的邮件",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserPasswordForgotIn]()),
		)
		// 重置密码 - 通过邮件链接携带的令牌设置新密码
		userGroup.POST(
			"/password/reset",
			// 无鉴权链：凭邮件令牌重置，不依赖登录态
			access.Public.Then(views.Bind(deps, UserPasswordResetByToken))...,
		)
		// 重置密码元信息
		views.RegisterApi(userGroup, "/password/reset", "重置密码 - 通过邮件链接携带的令牌设置新密码",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserPasswordResetByTokenIn]()),
		)

		// JWT令牌刷新 - 刷新过期的JWT访问令牌（豁免强制认证与授权：
		// 刷新窗口内用过期 access token 换发，强制认证会拒绝，且授权依赖的 GetUser 不可达）
		// 注册在 /user 组下的全局路径 /api/v1/user/jwt/refresh，与租户隔离的 /self 子组无关
		userGroup.POST(
			"/jwt/refresh",
			// 凭据签发链：注入认证器，处理器取回 JWT 认证器签发新令牌
			access.Login.Then(views.Bind(deps, UserSelfJwtRefresh))...,
		)
		// JWT令牌刷新元信息
		views.RegisterApi(userGroup, "/jwt/refresh", "JWT令牌刷新", views.WithMethod(http.MethodPost, views.WithBodyOutput[UserSessionOut]()))

		// 退出登录 - 清除 HttpOnly Cookie 中的令牌（令牌可能已失效，故不做认证）
		userGroup.POST(
			"/sign-out",
			access.Public.Then(views.Bind(deps, UserSignOut))...,
		)
		// 退出登录元信息
		views.RegisterApi(userGroup, "/sign-out", "退出登录 - 清除 HttpOnly Cookie 中的令牌",
			views.WithMethod(http.MethodPost))
	}

	{
		// ========== 个人接口（需要认证） ==========
		// 这些接口需要用户已登录认证，用于管理个人账户和资源

		// 创建个人接口子组：/api/v1/user/self
		// 个人接口仅需认证（无租户范围）：只注入认证器并强制认证，不做 RBAC 授权；
		// 需要改写成员关系的处理器（如凭邀请码加入租户用户组）经 views.Deps.Rbac 取策略引擎。
		selfGroup := userGroup.Group(
			"/self",
			access.Authenticated...,
		)

		// 密码重置 - 用户修改自己的登录密码
		selfGroup.POST("/password/reset", views.Bind(deps, UserSelfPasswordReset))
		// 密码重置元信息
		views.RegisterApi(selfGroup, "/password/reset", "密码重置 - 用户修改自己的登录密码", views.WithMethod(http.MethodPost, views.WithBodyInput[UserPasswordResetIn]()))
		// 授权信息获取 - 获取用户的RBAC权限和可访问的租户
		selfGroup.POST("/authorization-info/get", views.Bind(deps, UserSelfAuthorizationInfoGet))
		// 授权信息获取元信息
		views.RegisterApi(selfGroup, "/authorization-info/get", "授权信息获取 - 获取用户的RBAC权限和可访问的租户",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[AuthorizationInfoOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "user.permission",
				Domain:    "user",
				Intent:    "查看当前用户的 RBAC 权限与可访问租户",
				Entities:  []string{"rbac_policies", "tenants"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 当前租户设置 - 记录用户最近选择的租户（登录后落地页的权威来源）
		selfGroup.POST("/tenant/set", views.Bind(deps, UserSelfTenantSet))
		// 当前租户设置元信息
		views.RegisterApi(selfGroup, "/tenant/set", "当前租户设置 - 记录用户最近选择的租户（登录后落地页的权威来源）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserSelfTenantSetIn]()),
		)
		// 邀请兑换 - 凭邀请码把当前账号加入邀请所属租户与用户组
		selfGroup.POST("/invitation/redeem", views.Bind(deps, UserSelfInvitationRedeem))
		// 邀请兑换元信息
		views.RegisterApi(selfGroup, "/invitation/redeem", "邀请兑换 - 凭邀请码把当前账号加入邀请所属租户与用户组",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserSelfInvitationRedeemIn](), views.WithBodyOutput[UserSelfInvitationRedeemOut]()),
		)
		// 个人资料修改 - 仅更新昵称（邮箱变更走独立接口，需口令再认证）
		selfGroup.POST("/profile/change", views.Bind(deps, UserSelfProfileChange))
		// 个人资料修改元信息
		views.RegisterApi(selfGroup, "/profile/change", "个人资料修改 - 仅更新昵称（邮箱变更走独立接口）", views.WithMethod(http.MethodPost, views.WithBodyInput[UserSelfProfileChangeIn]()))
		// 登录邮箱变更 - 校验当前口令后改绑邮箱并轮换令牌
		selfGroup.POST("/email/change", views.Bind(deps, UserSelfEmailChange))
		// 登录邮箱变更元信息
		views.RegisterApi(selfGroup, "/email/change", "登录邮箱变更 - 校验当前口令后改绑邮箱并轮换令牌",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserSelfEmailChangeIn]()),
		)
		// 头像上传 - multipart 上传当前用户的自定义头像（PNG/JPEG/WebP，≤256KiB）
		selfGroup.POST("/avatar/upload", views.Bind(deps, UserSelfAvatarUpload))
		// 头像上传元信息（multipart 输入无法用结构体描述，仅登记请求方法与出参）
		views.RegisterApi(selfGroup, "/avatar/upload", "头像上传 - multipart 上传当前用户的自定义头像（PNG/JPEG/WebP，≤256KiB）",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[UserAvatarOut]()),
		)
		// 头像读取 - 返回当前用户头像的原始字节，无头像时 404
		selfGroup.POST("/avatar/get", views.Bind(deps, UserSelfAvatarGet))
		// 头像读取元信息（响应体为原始字节，无法用结构体描述）
		views.RegisterApi(selfGroup, "/avatar/get", "头像读取 - 返回当前用户头像的原始字节（Content-Type 取上传时落库的类型），无头像时 404",
			views.WithMethod(http.MethodPost),
		)
		// 头像移除 - 删除当前用户头像，幂等
		selfGroup.POST("/avatar/remove", views.Bind(deps, UserSelfAvatarRemove))
		// 头像移除元信息
		views.RegisterApi(selfGroup, "/avatar/remove", "头像移除 - 删除当前用户头像（幂等，无论此前是否有头像均成功）",
			views.WithMethod(http.MethodPost),
		)
		// 访问密钥列表获取 - 获取用户的所有访问密钥
		selfGroup.POST("/access-key/list", views.Bind(deps, UserSelfAccessKeyListGet))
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
		selfGroup.POST("/access-key/create", views.Bind(deps, UserSelfAccessKeyCreate))
		// 创建访问密钥元信息
		views.RegisterApi(selfGroup, "/access-key/create", "创建访问密钥 - 为用户创建新的访问密钥",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserAccessKeyCreateIn](), views.WithBodyOutput[UserAccessKeyOut]()),
		)
		// 更新访问密钥可用领域 - 调整密钥可用于哪些对外服务
		selfGroup.POST("/access-key/:id/update", views.Bind(deps, UserSelfAccessKeyUpdate))
		// 更新访问密钥可用领域元信息
		views.RegisterApi(selfGroup, "/access-key/:id/update", "更新访问密钥可用领域 - 调整密钥可用于哪些对外服务",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserAccessKeyUpdateIn](), views.WithBodyOutput[UserAccessKeyOut]()),
		)
		// 删除访问密钥 - 删除指定的访问密钥
		selfGroup.POST("/access-key/:id/remove", views.Bind(deps, UserSelfAccessKeyRemove))
		// 删除访问密钥元信息
		views.RegisterApi(selfGroup, "/access-key/:id/remove", "删除访问密钥 - 删除指定的访问密钥", views.WithMethod(http.MethodPost))
		// 激活访问密钥 - 启用已禁用的访问密钥
		selfGroup.POST("/access-key/:id/activate", views.Bind(deps, UserSelfAccessKeyEnabled(true)))
		// 激活访问密钥元信息
		views.RegisterApi(selfGroup, "/access-key/:id/activate", "激活访问密钥 - 启用已禁用的访问密钥", views.WithMethod(http.MethodPost, views.WithBodyOutput[UserAccessKeyOut]()))
		// 停用访问密钥 - 禁用正在使用的访问密钥
		selfGroup.POST("/access-key/:id/deactivate", views.Bind(deps, UserSelfAccessKeyEnabled(false)))
		// 停用访问密钥元信息
		views.RegisterApi(selfGroup, "/access-key/:id/deactivate", "停用访问密钥 - 禁用正在使用的访问密钥", views.WithMethod(http.MethodPost, views.WithBodyOutput[UserAccessKeyOut]()))
		// 前端配置查询 - 获取当前用户保存的前端页面配置
		selfGroup.POST("/frontend-config/get", views.Bind(deps, UserSelfFrontendConfigGet))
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
		selfGroup.POST("/frontend-config/sync", views.Bind(deps, UserSelfFrontendConfigSync))
		// 前端配置同步元信息
		views.RegisterApi(selfGroup, "/frontend-config/sync", "前端配置同步 - 上传当前用户的前端页面配置（乐观锁并发校验）",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserFrontendConfigSyncIn](), views.WithBodyOutput[UserFrontendConfigOut]()),
		)
		// 前端配置同步开关 - 设置当前用户是否开启前端配置同步
		selfGroup.POST("/frontend-config/sync-enabled/set", views.Bind(deps, UserSelfFrontendConfigSyncEnabledSet))
		// 前端配置同步开关元信息
		views.RegisterApi(selfGroup, "/frontend-config/sync-enabled/set", "前端配置同步开关 - 设置当前用户是否开启前端配置同步",
			views.WithMethod(http.MethodPost, views.WithBodyInput[UserFrontendConfigSyncEnabledIn]()),
		)
	}
}
