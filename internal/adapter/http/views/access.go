// AccessControl 是各业务域路由注册期注入的访问控制策略：与请求无关的中间件链，
// 由装配层（manager/router.go）按「是否需要鉴权、是否有租户范围」统一构造，
// 域注册函数只引用具名链，不得自行拼装中间件顺序。
//
// 本类型只承载「安全策略」层。传输层挂载点（*gin.RouterGroup）与业务静态依赖（Deps）
// 各自独立传参，三者不合并为单一注册上下文，避免一个结构体横跨多层、让子包拿到与自身
// 职责无关的能力（如全局 Gin 引擎）。
package views

// AccessControl 是访问控制链的注册期集合。链的顺序即语义，全部在 RouteRegister 内定义。
type AccessControl struct {
	// Public 无鉴权链（空链）：公共接口不挂任何认证 / 授权中间件，
	// 处理器自行处理「未登录」语义（如忘记密码、凭邮件令牌重置密码）。
	Public Chain
	// Login 凭据签发链：只注入认证器聚合器，不校验请求凭据。
	// 登录与令牌刷新依赖上下文中的聚合器取回 JWT 认证器签发新令牌。
	Login Chain
	// Authenticated 仅认证链（无租户范围）：注入认证器并强制认证，
	// 不解析租户、不做 RBAC 授权。账号级接口（/user/self、/admin/enum）使用；
	// 其中需要改写成员关系的处理器直接经 views.Deps.Rbac 取策略引擎。
	Authenticated Chain

	// Tenant 租户路由的标准访问控制链：
	// 租户提取 → 租户校验 → 认证器注入 → 强制认证 → RBAC 策略注入 → 授权。
	// 顺序即语义：租户必须先于认证确定，凭据才能在正确的租户范围内鉴权。
	Tenant Chain
	// SystemTenant 与 Tenant 同构，但租户固定为内置 system，
	// 供语义上只能在 system 下执行的平台级接口使用。
	SystemTenant Chain
}
