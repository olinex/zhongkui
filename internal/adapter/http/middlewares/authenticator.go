package middlewares

import (
	// 第三方
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// CredentialAuthenticator 是一路凭据的认证器抽象。聚合器按注册顺序选择第一个匹配当前请求的
// 认证器执行认证；一旦匹配，认证失败即终止请求，不回退到其他方式或匿名身份。
type CredentialAuthenticator interface {
	// Name 返回认证方式名称，用于日志与可观测性。
	Name() string
	// Match 报告当前请求是否携带本认证方式的凭据。
	Match(c *gin.Context) bool
	// AuthenticateRequest 认证当前请求。
	// tenant 是调用方已解析的租户；空串表示账号级路由（无租户范围）。
	// 租户级凭据据此校验自身是否在该租户内可用，账号级凭据可忽略该参数。
	AuthenticateRequest(c *gin.Context, tenant string) (*core.User, *response.CodeError)
}

const (
	// AnonymousUsername 定义匿名用户的用户名
	AnonymousUsername = "anon"
	// UserCtxName 定义在 Gin 上下文中存储用户信息的键名
	UserCtxName = "user"
)

var (
	// anonymous 匿名用户对象，用于处理不需要认证的请求
	anonymous = &core.User{
		Username: AnonymousUsername,
		UnionID: [16]byte{
			0xff, 0xff, 0xff, 0xff,
			0xff, 0xff, 0xff, 0xff,
			0xff, 0xff, 0xff, 0xff,
			0xff, 0xff, 0xff, 0xff,
		},
	}
)

// Authenticator 是统一的多路鉴权聚合器：按注册顺序遍历 CredentialAuthenticator，
// 命中第一个携带凭据的认证器后只执行该路认证，从而实现可扩展的多路鉴权中间件。
type Authenticator struct {
	// authenticators 按注册顺序排列的凭据认证器
	authenticators []CredentialAuthenticator
}

// NewAuthenticator 创建多路鉴权聚合器。传入 nil 认证器属于装配错误，直接 panic（fail fast）。
func NewAuthenticator(authenticators ...CredentialAuthenticator) *Authenticator {
	items := make([]CredentialAuthenticator, 0, len(authenticators))
	for _, item := range authenticators {
		if item == nil {
			panic("middlewares: nil credential authenticator")
		}
		items = append(items, item)
	}
	return &Authenticator{authenticators: items}
}

// JWT 返回聚合器中注册的 JWT 认证器；未注册时返回 nil。
// 登录、刷新等需要签发令牌的处理器经此取用，认证选择本身仍由聚合器负责。
func (a *Authenticator) JWT() *JwtAuthenticator {
	for _, item := range a.authenticators {
		if jwt, ok := item.(*JwtAuthenticator); ok {
			return jwt
		}
	}
	return nil
}

// AuthenticateMiddleware 认证中间件：按注册顺序选择第一个匹配的认证器执行认证，
// 成功时把用户写入上下文；无任何凭据命中时按 allowAnonymous 注入匿名用户或返回 401。
//
// 租户级路由须先挂载 TenantResolveMiddleware + TenantMiddleware，认证器据此在正确的租户范围内
// 校验凭据（访问密钥的绑定租户 / JWT 的租户成员关系）；账号级路由不挂载这两者，
// 传给认证器的 tenant 为空串，代表无租户范围。
//
// 参数:
//   - allowAnonymous: 是否允许匿名访问
//
// 返回:
//   - gin.HandlerFunc: Gin 中间件函数
func (a *Authenticator) AuthenticateMiddleware(allowAnonymous bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, span := StartMiddlewareSpan(c, "authenticate")
		defer span.End()
		tenant := CurrentTenant(c)
		attrs := []attribute.KeyValue{
			attribute.Bool("allow-anon", allowAnonymous),
			attribute.String("tenant", tenant),
		}
		for _, item := range a.authenticators {
			if !item.Match(c) {
				continue
			}
			user, codeErr := item.AuthenticateRequest(c, tenant)
			if codeErr != nil {
				attrs = append(attrs, attribute.String("method", item.Name()))
				span.SetAttributes(attrs...)
				span.SetStatus(codes.Error, item.Name()+" auth failed")
				codeErr.AbortWithGinH(c)
				return
			}
			attrs = append(attrs,
				attribute.String("method", item.Name()),
				attribute.String("user", user.UnionID.String()),
			)
			c.Set(UserCtxName, user)
			span.SetAttributes(attrs...)
			span.SetStatus(codes.Ok, "auth success")
			c.Next()
			return
		}
		if allowAnonymous {
			attrs = append(attrs, attribute.String("user", AnonymousUsername))
			c.Set(UserCtxName, anonymous)
			span.SetAttributes(attrs...)
			span.SetStatus(codes.Ok, "auth success")
			c.Next()
			return
		}
		span.SetAttributes(attrs...)
		span.SetStatus(codes.Error, "auth failed")
		response.ErrNoCredential.AbortWithGinH(c)
	}
}

// GetUser 从 Gin 上下文中获取用户信息。
// 参数:
//   - c: Gin 上下文
//
// 返回:
//   - *core.User: 用户对象
//   - *CodeError: 如果用户不存在返回错误
func GetUser(c *gin.Context) (*core.User, *response.CodeError) {
	if user, ok := c.Get(UserCtxName); ok {
		return user.(*core.User), nil
	} else {
		return nil, response.ErrUserNotExist
	}
}

// RequireUserUnionID 从请求上下文获取当前请求用户的 UnionID（users.union_id，users 表主键）。
//
// 与 GetUser 的区别在于：用户缺失时不会返回错误值由调用方处理，而是直接中断请求并返回 false，
// 适用于必须已认证才能继续执行的处理器。
//
// 参数：
//   - c: Gin 请求上下文
//
// 返回值：
//   - serializer.HexUUID: 当前请求用户的 UnionID；获取失败时为零值
//   - bool: 是否成功获取；false 表示用户缺失，请求已被中断
func RequireUserUnionID(c *gin.Context) (serializer.HexUUID, bool) {
	user, err := GetUser(c)
	if err != nil {
		err.AbortWithGinH(c)
		return serializer.HexUUID{}, false
	}
	return user.UnionID, true
}
