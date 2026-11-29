package middlewares

import (
	"net/http"

	"github.com/casbin/casbin/v2"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"zhongkuisec.com/zhongkui/internal/manager/metaroute"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// RbacPolicyCtxName 是 Gin 上下文中存储 RBAC 策略的键名
const RbacPolicyCtxName = "policy"

// RbacPolicyMiddleware 创建一个 Gin 中间件，将 RBAC 策略设置到 Gin 上下文中
// 参数 policy: RBAC 策略实例
// 返回: Gin 中间件函数
func RbacPolicyMiddleware(policy *casbin.SyncedEnforcer) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(RbacPolicyCtxName, policy)
		c.Next()
	}
}

// GetRbacPolicy 从 Gin 上下文中获取 RBAC 策略实例
// 参数 c: Gin 上下文
// 返回: RBAC 策略实例
// 注意: 如果上下文不存在 RBAC 策略，会触发 panic
func GetRbacPolicy(c *gin.Context) *casbin.SyncedEnforcer {
	if policy, ok := c.Get(RbacPolicyCtxName); ok {
		return policy.(*casbin.SyncedEnforcer)
	}
	panic("rbac policy does not exists")
}

// Authorize 执行动态授权检查，基于当前请求的命名空间、路径和方法进行权限验证。
//
// 鉴权主体是用户（经用户组节点映射到 p 行），角色不参与运行时鉴权。
// 除「已登记的 OPTIONS 元信息路由」外，本函数不做任何“仅认证”例外：凡挂载该中间件的
// 业务路由都必须通过 RBAC 校验；仅需认证的接口（用户自助、枚举查询）应在路由注册时
// 不挂载授权中间件。
//
// OPTIONS 放行有门禁：只有经 views.RegisterApi / RegisterListApi 登记到 metaroute 的路径
// （其 OPTIONS 处理器是接口入参/出参元信息，不读写业务数据）才仅认证放行；未登记的
// OPTIONS 请求与普通请求一样走完整鉴权，避免把业务处理器挂到 OPTIONS 上绕过授权。
//
// 参数 c: Gin 上下文
// 返回: 授权错误码，nil 表示授权成功
func Authorize(c *gin.Context, span trace.Span) *response.CodeError {
	// 接口自省元信息请求：仅认证，不查策略（见函数注释与 metaroute 包说明）。
	if c.Request.Method == http.MethodOptions && metaroute.IsMarked(c.FullPath()) {
		span.SetAttributes(
			attribute.String("action", http.MethodOptions),
			attribute.String("object", base.APIPrefix+":"+c.FullPath()),
		)
		span.SetStatus(codes.Ok, "metadata route allowed by authentication")
		return nil
	}

	policy := GetRbacPolicy(c)
	attrs := []attribute.KeyValue{attribute.String("action", c.Request.Method)}
	namespace, err := GetNamespace(c)
	if err != nil {
		span.SetAttributes(attrs...)
		span.SetStatus(codes.Error, "namespace does not exist")
		return err
	}
	attrs = append(attrs, attribute.String("namespace", namespace))
	// 接口层权限点 object = api:{FullPath}（规范见 internal/pkg/base/consts.go）
	path := c.FullPath()
	object := ""
	if path != "" {
		object = base.APIPrefix + ":" + path
		attrs = append(attrs, attribute.String("object", object))
	}
	user, err := GetUser(c)
	if err != nil {
		span.SetAttributes(attrs...)
		span.SetStatus(codes.Error, "user does not exist")
		return err
	}
	attrs = append(attrs, attribute.String("user", user.UnionID.String()))
	if path == "" {
		span.SetAttributes(attrs...)
		span.SetStatus(codes.Error, "object is blank")
		return response.ErrAuthorizeBlankFullPath
	}
	if ok, err := policy.Enforce(
		user.UnionID.String(), // 用户标识
		object,                // 资源路径
		c.Request.Method,      // HTTP 方法
		namespace,             // 命名空间
	); err != nil || !ok {
		span.SetAttributes(attrs...)
		span.SetStatus(codes.Error, "authorize failed")
		GetLogger(c).Infof(
			c,
			nil,
			"authorize failed wtih %s:%s:%s:%s, cause: %v",
			user.UnionID.String(),
			object,
			c.Request.Method,
			namespace,
			err,
		)
		return response.ErrAuthorizeFailed
	} else {
		span.SetAttributes(attrs...)
		span.SetStatus(codes.Ok, "authorize success")
		return nil
	}
}

// StaticAuthorize 执行静态授权检查，使用指定的命名空间、对象和操作进行权限验证
// 参数 c: Gin 上下文
// 参数 namespace: 命名空间
// 参数 object: 资源对象（权限点 object）
// 参数 action: 操作类型（语义动作，如 READ / WRITE）
// 返回: 授权错误码，nil 表示授权成功
// 注意: 此函数用于固定资源的授权检查，不依赖于请求路径；
// 与 Casbin 模型 r = sub, obj, act, nsp 对应，Enforce 参数顺序为 (sub, obj, act, nsp)
func StaticAuthorize(c *gin.Context, span trace.Span, namespace, object, action string) *response.CodeError {
	attrs := []attribute.KeyValue{
		attribute.String("action", action),
		attribute.String("namespace", namespace),
		attribute.String("object", object),
	}
	policy := GetRbacPolicy(c)
	if user, err := GetUser(c); err != nil {
		span.SetAttributes(attrs...)
		span.SetStatus(codes.Error, "user does not exist")
		return err
	} else if ok, err := policy.Enforce(
		user.UnionID.String(), // 用户标识
		object,                // 资源对象（权限点 object）
		action,                // 操作类型（语义动作）
		namespace,             // 命名空间
	); err != nil {
		span.SetAttributes(attrs...)
		span.SetStatus(codes.Error, err.Error())
		return response.ErrAuthorizeFailed
	} else if !ok {
		span.SetAttributes(attrs...)
		span.SetStatus(codes.Error, "authorize failed")
		return response.ErrAuthorizeFailed
	} else {
		span.SetAttributes(attrs...)
		span.SetStatus(codes.Ok, "authorize success")
		return nil
	}
}

// RbacPolicyAuthorizeMiddleware 创建一个动态授权的 Gin 中间件
// 返回: Gin 中间件函数
// 功能: 对每个请求自动执行 Authorize 函数进行权限检查
func RbacPolicyAuthorizeMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		_, span := StartMiddlewareSpan(c, "authorize")
		defer span.End()
		if err := Authorize(c, span); err != nil {
			err.AbortWithGinH(c)
			return
		} else {
			c.Next()
		}
	}
}

// StaticRbacPolicyAuthorizeMiddleware 创建一个静态授权的 Gin 中间件
// 参数 namespace: 命名空间
// 参数 object: 资源对象
// 参数 action: 操作类型
// 返回: Gin 中间件函数
// 功能: 对每个请求自动执行 StaticAuthorize 函数进行固定资源的权限检查
func StaticRbacPolicyAuthorizeMiddleware(namespace, object, action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, span := StartMiddlewareSpan(c, "static-authorize")
		defer span.End()
		if err := StaticAuthorize(c, span, namespace, object, action); err != nil {
			err.AbortWithGinH(c)
			return
		} else {
			c.Next()
		}
	}
}
