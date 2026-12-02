// Package middlewares 提供了 HTTP 请求处理所需的核心中间件与管理功能，
// 包括命名空间识别、认证鉴权、数据库连接管理、响应序列化等。
package middlewares

import (
	"net/url"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"zhongkuisec.com/zhongkui/internal/manager/config"
	"zhongkuisec.com/zhongkui/internal/manager/response"
)

// DefaultNamespace 定义默认命名空间名称。
// 当请求中未携带任何命名空间标识时，将使用此值作为当前请求所属的命名空间。
const DefaultNamespace = "default"

// NamespaceCtxName 定义命名空间在 Gin 上下文中存储时使用的键名。
// 通过 c.Set / c.Get 与此键名进行命名空间的存取操作。
const NamespaceCtxName = "namespace"

// namespaceSource 标识命名空间的来源，用于区分「客户端显式指定」与「回落默认值」。
// 固定命名空间中间件据此判断是否需要拒绝请求。
type namespaceSource string

const (
	// namespaceSourceHeader 命名空间来自 HTTP 请求头。
	namespaceSourceHeader namespaceSource = "header"
	// namespaceSourceQuery 命名空间来自 URL 查询参数。
	namespaceSourceQuery namespaceSource = "query"
	// namespaceSourceCookie 命名空间来自 Cookie。
	namespaceSourceCookie namespaceSource = "cookie"
	// namespaceSourceDefault 三个来源均未提供，回落到 DefaultNamespace。
	namespaceSourceDefault namespaceSource = "default"
)

// decodeNamespace 将命名空间标识从 HTTP 传输编码（URL 百分号编码）还原为原始名称。
//
// 命名空间名称允许包含中文等非 ASCII 字符，而 HTTP 请求头值仅允许 ISO-8859-1（Latin-1）
// 字符，前端在写入请求头前会先调用 encodeURIComponent 编码；否则浏览器会抛出
// "String contains non ISO-8859-1 code point" 异常导致请求从未发出。
// 解码失败（非法百分号编码）返回空串：非法传输编码不可能是合法命名空间，由租户中间件按
// 「命名空间不存在」拒绝。
func decodeNamespace(raw string) string {
	decoded, err := url.PathUnescape(raw)
	if err != nil {
		return ""
	}
	return decoded
}

// resolveNamespace 按优先级从请求中提取命名空间并返回其来源，不做任何存在性 / 生命周期校验。
//
// 来源优先级：
//  1. HTTP 请求头（由 cfg.HeaderName 指定，默认 "X-Namespace"）
//  2. URL 查询参数（由 cfg.QueryName 指定，默认 "namespace"）
//  3. Cookie（由 cfg.CookieName 指定，默认 "namespace"）
//
// 三者均未提供时返回 DefaultNamespace 与 namespaceSourceDefault。
func resolveNamespace(c *gin.Context, cfg *config.NamespaceConfig) (string, namespaceSource) {
	if raw := c.GetHeader(cfg.HeaderName); raw != "" {
		return decodeNamespace(raw), namespaceSourceHeader
	}
	if raw, ok := c.GetQuery(cfg.QueryName); ok && raw != "" {
		return decodeNamespace(raw), namespaceSourceQuery
	}
	if raw, err := c.Cookie(cfg.CookieName); err == nil {
		return decodeNamespace(raw), namespaceSourceCookie
	}
	return DefaultNamespace, namespaceSourceDefault
}

// NamespaceMiddleware 创建一个命名空间提取中间件。
//
// 该中间件只负责「请求属于哪个命名空间」：按优先级从请求头 / 查询参数 / Cookie 提取标识，
// 均未提供时回落 DefaultNamespace，然后写入 Gin 上下文（键名 NamespaceCtxName）。
// 存在性、生命周期状态与凭据的租户范围都不在此判定——它们属于访问控制流程，分别由
// TenantMiddleware（租户校验）与各认证器（凭据范围）完成，本中间件保持无数据库依赖。
//
// 参数：
//   - cfg: 命名空间配置，定义了从请求头、查询参数和 Cookie 中获取命名空间标识的键名
//
// 返回值：
//   - gin.HandlerFunc: 可直接注册到 Gin 路由中的中间件处理函数
func NamespaceMiddleware(cfg *config.NamespaceConfig) gin.HandlerFunc {
	return namespaceMiddleware(cfg, "")
}

// FixedNamespaceMiddleware 创建一个把请求固定到指定命名空间的中间件。
//
// 适用于语义上只能在某个命名空间下执行、不允许客户端切换租户的接口（如平台级 LLM 配置、
// 全局流水线固定为 system）。规则：
//   - 请求显式携带命名空间（请求头 / 查询参数 / Cookie）且与 fixed 不一致 → 立即以
//     response.ErrNamespaceMismatch 阻断，在认证与业务处理之前失败；
//   - 未显式携带（本会回落 DefaultNamespace）→ 直接写入 fixed，避免平台接口因缺省回落
//     到一个不存在的命名空间而不可用。
//
// 参数：
//   - cfg: 命名空间配置
//   - fixed: 固定的命名空间名称，不能为空（空值属装配错误，直接 panic）
//
// 返回值：
//   - gin.HandlerFunc: 可直接注册到 Gin 路由中的中间件处理函数
func FixedNamespaceMiddleware(cfg *config.NamespaceConfig, fixed string) gin.HandlerFunc {
	if fixed == "" {
		panic("middlewares: fixed namespace must not be empty")
	}
	return namespaceMiddleware(cfg, fixed)
}

// namespaceMiddleware 是两种命名空间中间件的公共实现；fixed 为空表示按请求动态解析。
func namespaceMiddleware(cfg *config.NamespaceConfig, fixed string) gin.HandlerFunc {
	return func(c *gin.Context) {
		_, span := StartMiddlewareSpan(c, "namespace")
		defer span.End()
		namespace, source := resolveNamespace(c, cfg)
		attrs := []attribute.KeyValue{attribute.String("namespaceSource", string(source))}
		if fixed != "" {
			// 显式指定了别的命名空间即视为非法调用：平台接口不接受租户切换
			if source != namespaceSourceDefault && namespace != fixed {
				span.SetAttributes(append(attrs,
					attribute.String("namespace", namespace),
					attribute.String("requiredNamespace", fixed),
				)...)
				span.SetStatus(codes.Error, "namespace mismatch")
				response.ErrNamespaceMismatch.AbortWithGinH(c)
				return
			}
			namespace = fixed
			attrs = append(attrs, attribute.Bool("namespaceFixed", true))
		}
		span.SetAttributes(append(attrs, attribute.String("namespace", namespace))...)
		c.Set(NamespaceCtxName, namespace)
		c.Next()
	}
}

// CurrentNamespace 返回请求已解析的命名空间；上下文中没有该键或取值不是字符串时返回空串。
// 供认证器等「允许无租户」的调用方使用：空串表示账号级路由（无租户范围）。
// 要求必须有命名空间的场景使用 GetNamespace / RequireNamespace。
//
// 参数：
//   - c: Gin 请求上下文
//
// 返回值：
//   - string: 当前请求的命名空间名称；未解析时为空串
func CurrentNamespace(c *gin.Context) string {
	value, ok := c.Get(NamespaceCtxName)
	if !ok {
		return ""
	}
	namespace, _ := value.(string)
	return namespace
}

// GetNamespace 从 Gin 上下文中获取当前请求所属的命名空间名称。
//
// 该函数应在 NamespaceMiddleware 执行之后调用，用于在后续处理函数中
// 获取由中间件解析并写入上下文的命名空间标识。
//
// 参数：
//   - c: Gin 请求上下文
//
// 返回值：
//   - string: 当前请求所属的命名空间名称
//   - *CodeError: 如果上下文中不存在命名空间信息，则返回 response.ErrNampspaceDoesNotExist
func GetNamespace(c *gin.Context) (string, *response.CodeError) {
	if value, ok := c.Get(NamespaceCtxName); ok {
		if namespace, ok := value.(string); ok {
			return namespace, nil
		}
	}
	return "", response.ErrNampspaceDoesNotExist
}

// RequireNamespace 从请求上下文获取当前请求所属的命名空间名称。
//
// 与 GetNamespace 的区别在于：命名空间缺失时不会返回错误值由调用方处理，
// 而是直接中断请求并返回 false，适用于需要命名空间才能继续执行的处理器。
//
// 参数：
//   - c: Gin 请求上下文
//
// 返回值：
//   - string: 当前请求所属的命名空间名称；获取失败时为空串
//   - bool: 是否成功获取；false 表示命名空间缺失，请求已被中断
func RequireNamespace(c *gin.Context) (string, bool) {
	namespace, err := GetNamespace(c)
	if err != nil {
		err.AbortWithGinH(c)
		return "", false
	}
	return namespace, true
}
