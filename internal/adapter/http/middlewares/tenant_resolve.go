// Package middlewares 提供了 HTTP 请求处理所需的核心中间件与管理功能，
// 包括租户识别、认证鉴权、数据库连接管理、响应序列化等。
package middlewares

import (
	"net/url"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"zhongkuisec.com/zhongkui/internal/adapter/http/config"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
)

// DefaultTenant 定义默认租户名称。
// 当请求中未携带任何租户标识时，将使用此值作为当前请求所属的租户。
const DefaultTenant = "default"

// TenantCtxName 定义租户在 Gin 上下文中存储时使用的键名。
// 通过 c.Set / c.Get 与此键名进行租户的存取操作。
const TenantCtxName = "tenant"

// tenantSource 标识租户的来源，用于区分「客户端显式指定」与「回落默认值」。
// 固定租户中间件据此判断是否需要拒绝请求。
type tenantSource string

const (
	// tenantSourceHeader 租户来自 HTTP 请求头。
	tenantSourceHeader tenantSource = "header"
	// tenantSourceQuery 租户来自 URL 查询参数。
	tenantSourceQuery tenantSource = "query"
	// tenantSourceCookie 租户来自 Cookie。
	tenantSourceCookie tenantSource = "cookie"
	// tenantSourceDefault 三个来源均未提供，回落到 DefaultTenant。
	tenantSourceDefault tenantSource = "default"
)

// decodeTenant 将租户标识从 HTTP 传输编码（URL 百分号编码）还原为原始名称。
//
// 租户名称允许包含中文等非 ASCII 字符，而 HTTP 请求头值仅允许 ISO-8859-1（Latin-1）
// 字符，前端在写入请求头前会先调用 encodeURIComponent 编码；否则浏览器会抛出
// "String contains non ISO-8859-1 code point" 异常导致请求从未发出。
// 解码失败（非法百分号编码）返回空串：非法传输编码不可能是合法租户，由租户中间件按
// 「租户不存在」拒绝。
func decodeTenant(raw string) string {
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return ""
	}
	return decoded
}

// resolveTenant 按优先级从请求中提取租户并返回其来源，不做任何存在性 / 生命周期校验。
//
// 来源优先级：
//  1. HTTP 请求头（由 cfg.HeaderName 指定，默认 "X-Tenant"）
//  2. URL 查询参数（由 cfg.QueryName 指定，默认 "tenant"）
//  3. Cookie（由 cfg.CookieName 指定，默认 "tenant"）
//
// 三者均未提供时返回 DefaultTenant 与 tenantSourceDefault。
func resolveTenant(c *gin.Context, cfg *config.TenantConfig) (string, tenantSource) {
	if raw := c.GetHeader(cfg.HeaderName); raw != "" {
		return decodeTenant(raw), tenantSourceHeader
	}
	if raw, ok := c.GetQuery(cfg.QueryName); ok && raw != "" {
		return decodeTenant(raw), tenantSourceQuery
	}
	if raw, err := c.Cookie(cfg.CookieName); err == nil {
		return decodeTenant(raw), tenantSourceCookie
	}
	return DefaultTenant, tenantSourceDefault
}

// TenantResolveMiddleware 创建一个租户提取中间件。
//
// 该中间件只负责「请求属于哪个租户」：按优先级从请求头 / 查询参数 / Cookie 提取标识，
// 均未提供时回落 DefaultTenant，然后写入 Gin 上下文（键名 TenantCtxName）。
// 存在性、生命周期状态与凭据的租户范围都不在此判定——它们属于访问控制流程，分别由
// TenantMiddleware（租户校验）与各认证器（凭据范围）完成，本中间件保持无数据库依赖。
//
// 参数：
//   - cfg: 租户配置，定义了从请求头、查询参数和 Cookie 中获取租户标识的键名
//
// 返回值：
//   - gin.HandlerFunc: 可直接注册到 Gin 路由中的中间件处理函数
func TenantResolveMiddleware(cfg *config.TenantConfig) gin.HandlerFunc {
	return resolveTenantMiddleware(cfg, "")
}

// FixedTenantResolveMiddleware 创建一个把请求固定到指定租户的中间件。
//
// 适用于语义上只能在某个租户下执行、不允许客户端切换租户的接口（如平台级 LLM 配置、
// 全局流水线固定为 system）。规则：
//   - 请求显式携带租户（请求头 / 查询参数 / Cookie）且与 fixed 不一致 → 立即以
//     response.ErrTenantMismatch 阻断，在认证与业务处理之前失败；
//   - 未显式携带（本会回落 DefaultTenant）→ 直接写入 fixed，避免平台接口因缺省回落
//     到一个不存在的租户而不可用。
//
// 参数：
//   - cfg: 租户配置
//   - fixed: 固定的租户名称，不能为空（空值属装配错误，直接 panic）
//
// 返回值：
//   - gin.HandlerFunc: 可直接注册到 Gin 路由中的中间件处理函数
func FixedTenantResolveMiddleware(cfg *config.TenantConfig, fixed string) gin.HandlerFunc {
	if fixed == "" {
		panic("middlewares: fixed tenant must not be empty")
	}
	return resolveTenantMiddleware(cfg, fixed)
}

// resolveTenantMiddleware 是两种租户中间件的公共实现；fixed 为空表示按请求动态解析。
func resolveTenantMiddleware(cfg *config.TenantConfig, fixed string) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, span := StartMiddlewareSpan(c, "tenant")
		defer span.End()
		tenant, source := resolveTenant(c, cfg)
		attrs := []attribute.KeyValue{attribute.String("tenantSource", string(source))}
		if fixed != "" {
			// 显式指定了别的租户即视为非法调用：平台接口不接受租户切换
			if source != tenantSourceDefault && tenant != fixed {
				span.SetAttributes(append(attrs,
					attribute.String("tenant", tenant),
					attribute.String("requiredTenant", fixed),
				)...)
				span.SetStatus(codes.Error, "tenant mismatch")
				response.ErrTenantMismatch.AbortWithGinH(c)
				return
			}
			tenant = fixed
			attrs = append(attrs, attribute.Bool("tenantFixed", true))
		}
		span.SetAttributes(append(attrs, attribute.String("tenant", tenant))...)
		c.Set(TenantCtxName, tenant)
		c.Next()
	}
}

// CurrentTenant 返回请求已解析的租户；上下文中没有该键或取值不是字符串时返回空串。
// 供认证器等「允许无租户」的调用方使用：空串表示账号级路由（无租户范围）。
// 要求必须有租户的场景使用 GetTenant / RequireTenant。
//
// 参数：
//   - c: Gin 请求上下文
//
// 返回值：
//   - string: 当前请求的租户名称；未解析时为空串
func CurrentTenant(c *gin.Context) string {
	value, ok := c.Get(TenantCtxName)
	if !ok {
		return ""
	}
	tenant, _ := value.(string)
	return tenant
}

// GetTenant 从 Gin 上下文中获取当前请求所属的租户名称。
//
// 该函数应在 TenantResolveMiddleware 执行之后调用，用于在后续处理函数中
// 获取由中间件解析并写入上下文的租户标识。
//
// 参数：
//   - c: Gin 请求上下文
//
// 返回值：
//   - string: 当前请求所属的租户名称
//   - *CodeError: 如果上下文中不存在租户信息，则返回 response.ErrTenantDoesNotExist
func GetTenant(c *gin.Context) (string, *response.CodeError) {
	if value, ok := c.Get(TenantCtxName); ok {
		if tenant, ok := value.(string); ok {
			return tenant, nil
		}
	}
	return "", response.ErrTenantDoesNotExist
}

// RequireTenant 从请求上下文获取当前请求所属的租户名称。
//
// 与 GetTenant 的区别在于：租户缺失时不会返回错误值由调用方处理，
// 而是直接中断请求并返回 false，适用于需要租户才能继续执行的处理器。
//
// 参数：
//   - c: Gin 请求上下文
//
// 返回值：
//   - string: 当前请求所属的租户名称；获取失败时为空串
//   - bool: 是否成功获取；false 表示租户缺失，请求已被中断
func RequireTenant(c *gin.Context) (string, bool) {
	tenant, err := GetTenant(c)
	if err != nil {
		err.AbortWithGinH(c)
		return "", false
	}
	return tenant, true
}
