// RegisterContext 路由注册上下文：聚合全局引擎、API 版本组与公共中间件实例，
// 供各业务子包的 RegisterRoutes 注册函数复用。
//
// 该结构体承载自原 internal/manager/router 包迁移而来的共享注册信息，
// 字段全部导出，业务子包（notification/tag/traffic/user/admin/datasource/etl/plaintext/ai）
// 经由它完成自己域内的路由注册，从而让每个子路由模块内聚在所属子包内。
package views

import (
	"github.com/gin-gonic/gin"
)

// RegisterContext 路由注册上下文。
type RegisterContext struct {
	// Engine 全局 Gin 引擎。
	Engine *gin.Engine
	// V1Group /api/v1 API 版本路由组。
	V1Group *gin.RouterGroup
	// Deps 注册期注入给 handler 的静态依赖集合（装配层填充；离线装配为零值）。
	Deps Deps

	// TenantChain 租户路由的标准访问控制链：
	// 命名空间提取 → 租户校验 → 认证器注入 → 强制认证 → RBAC 策略注入 → 授权。
	// 顺序即语义：租户必须先于认证确定，凭据才能在正确的租户范围内鉴权。
	TenantChain Chain
	// SystemTenantChain 与 TenantChain 同构，但命名空间固定为内置 system，
	// 供语义上只能在 system 下执行的平台级接口使用。
	SystemTenantChain Chain

	// Authenticator 认证器中间件，将认证器实例注入请求上下文。
	Authenticator gin.HandlerFunc
	// ForceAuthenticate 强制认证中间件，要求请求必须通过受支持的凭据认证。
	ForceAuthenticate gin.HandlerFunc
}
