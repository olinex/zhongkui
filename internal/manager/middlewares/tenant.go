package middlewares

import (
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
)

// TenantStatusCtxName 是租户生命周期状态在 Gin 上下文中的键名。
// 由 TenantMiddleware 在租户校验通过后写入，供后续中间件 / 处理器读取，避免重复回源。
const TenantStatusCtxName = "tenant-status"

// ValidateTenant 校验当前请求所属租户：命名空间必须已被解析、存在且处于 active。
//
// 校验通过时把生命周期状态写入上下文（TenantStatusCtxName）并返回命名空间名称。
// 命名空间缺失或不存在返回 response.ErrNampspaceDoesNotExist；已暂停返回
// response.ErrNamespaceSuspended。状态归一（空值按 active 处理）由 core.NamespaceStatus 保证，
// 故此处只与 active 比较，无需再处理空串。
//
// 参数：
//   - c: Gin 请求上下文（须已执行 NamespaceMiddleware）
//
// 返回值：
//   - string: 通过校验的命名空间名称；失败时为空串或原始命名空间
//   - *response.CodeError: 失败原因，nil 表示通过
func ValidateTenant(c *gin.Context) (string, *response.CodeError) {
	namespace := CurrentNamespace(c)
	if namespace == "" {
		return "", response.ErrNampspaceDoesNotExist
	}
	status, ok := core.NamespaceStatus(namespace)
	if !ok {
		return "", response.ErrNampspaceDoesNotExist
	}
	if status != core.NamespaceStatusActive {
		return namespace, response.ErrNamespaceSuspended
	}
	c.Set(TenantStatusCtxName, status)
	return namespace, nil
}

// TenantMiddleware 创建一个租户校验中间件：命名空间必须存在且处于 active。
//
// 本中间件是租户路由访问控制的第一步，必须先于认证执行——凭据（访问密钥 / JWT）都要在
// 已知租户范围内判定自身可用性。它只回答「这个请求属于哪个（可用）租户」，不涉及任何
// 凭据与权限：凭据范围在认证器内判定，接口权限由 Authorize 的 RBAC 判定。
//
// 拒绝语义：
//   - 命名空间缺失或不存在 → response.ErrNampspaceDoesNotExist（1009 / 400）
//   - 命名空间已暂停 → response.ErrNamespaceSuspended（1409 / 403）
//
// 边界：本判定只覆盖 HTTP 管理端；gRPC Reporter 与采集 / 后台处理链路不经过此处，
// 暂停期间仍继续工作（语义见 AGENTS.md「暂停只停管理端，不停采集」）。
//
// 返回值：
//   - gin.HandlerFunc: 可直接注册到 Gin 路由中的中间件处理函数
func TenantMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		_, span := StartMiddlewareSpan(c, "tenant")
		defer span.End()
		namespace, codeErr := ValidateTenant(c)
		if codeErr != nil {
			span.SetAttributes(
				attribute.String("namespace", namespace),
				attribute.Bool("tenantAvailable", false),
			)
			span.SetStatus(codes.Error, "tenant is not available")
			codeErr.AbortWithGinH(c)
			return
		}
		span.SetAttributes(
			attribute.String("namespace", namespace),
			attribute.String("namespaceStatus", core.NamespaceStatusActive),
		)
		span.SetStatus(codes.Ok, "tenant is active")
		c.Next()
	}
}
