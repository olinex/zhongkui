// Package base 提供应用的基础定义：环境配置（Env）、全局常量、语言类型及其解析与序列化、
// 主机名工具，以及语言与策略动作的枚举注册。
package base

// 通用常量：资源前缀、RBAC 模型与标签、内置分组/租户、权限点前缀与语义动作、HTTP 头部名。
const (
	// GlobalPrefix 全局资源名称统一前缀。
	GlobalPrefix = "zki"
	// rbac 模型定义（casbin 模型文本）。
	//
	// 鉴权链固定为「用户 → 用户组 → p 行」：p.sub 为用户组节点（格式 group:<owner_tenant>/<name>），
	// 角色只存在于元数据表（roles / role_permissions），绝不写入 p.sub 或 g，故模型中没有角色节点与两级 g。
	//
	// r.nsp / p.nsp 恒为租户名；system 是平台租户（合法取值），"*" 仅是匹配器使用的通配值，
	// 不是租户。系统用户组的 p 行物化在 nsp="*"，成员关系为 g(user, 组节点, "*")，因此在任意租户生效。
	RbacModel = `
[request_definition]
r = sub, obj, act, nsp

[policy_definition]
p = sub, obj, act, nsp

[role_definition]
g = _, _, _

[policy_effect]
e = some(where (p.eft == allow))

[matchers]
m = (p.nsp == "*" || p.nsp == r.nsp) && \
    (p.obj == "*" || p.obj == r.obj) && \
    (p.act == "*" || p.act == r.act) && \
    (g(r.sub, p.sub, "*") || g(r.sub, p.sub, r.nsp))
`
	// rbac 标签
	WideMatchLabel = "*"
	PolicyLabel    = "p"
	GroupLabel     = "g"

	// 内置分组
	SuperuserGroup = "superuser"
	AdminGroup     = "admin"
	DefaultGroup   = "default"
	// TenantAdminGroup 共享租户管理员用户组 / 角色名称，归属 "*"，成员关系按租户绑定。
	TenantAdminGroup = "tenant-admin"
	// PlatformOpsGroup 平台运维用户组 / 角色名称，归属 system：覆盖平台维护、ETL 与只读流量 / AI 能力。
	PlatformOpsGroup = "platform-ops"
	// TenantOpsGroup 共享租户运维用户组 / 角色名称，归属 "*"：覆盖非安全类租户能力，权限与租户运营不相交。
	TenantOpsGroup = "tenant-ops"
	// TenantOperationGroup 共享租户运营用户组 / 角色名称，归属 "*"：覆盖标签、告警规则、周期报告与 AI 交互。
	TenantOperationGroup = "tenant-operation"
	// TenantReportReaderGroup 共享租户报告读者用户组 / 角色名称，归属 "*"：只读报告、流量与系统知识库。
	TenantReportReaderGroup = "tenant-report-reader"
	// TrafficCollectorGroup 共享租户流量采集者用户组 / 角色名称，归属 "*"：仅覆盖 Reporter gRPC
	// 的 Watch / Feedback 权限点，供采集端凭据所属账号按租户绑定成员关系。
	TrafficCollectorGroup = "traffic-collector"

	// 权限模板适用范围：scope=system 的平台接口权限点只能进入 system 角色；
	// scope=tenant 的租户 / 业务接口权限点只能进入租户角色或共享角色。
	ScopeSystem = "system"
	ScopeTenant = "tenant"

	// 内置租户
	DefaultTenant = "default"
	// SystemTenant 内置系统租户：既是平台管理租户（平台用户组 / 角色归属 system，
	// 其策略与成员关系使用 "*" 通配），也承载由代码声明的公开共享数据（如原生接口目录）。
	// 未持有成员关系的用户看不到该租户：它不出现在租户管理列表与租户用户的切换器中，且禁止删除。
	SystemTenant = "system"

	// 全局权限点（permission point）格式规范：
	//   object = {prefix}:{subtype}:{model}:{field}
	//   action = 语义动作（大写），如 READ / WRITE
	// 说明：
	//   - prefix 区分权限点大类（如 plaintext 明文查看）
	//   - subtype 区分同一大类下的资源形态（crypto 加密字段 / s3 对象）
	//   - model 为模型注册名（RegisterPlaintextModel 时指定，如 ipv4-tcp、http-transport）
	//   - field 为模型字段的 json 名
	// 示例：plaintext:crypto:http-transport:req_hdr_authorization（READ）
	//       plaintext:s3:http-transport:req_body（READ）

	// 权限点前缀：web 为管理端 Web 接口层（object = web:{FullPath}，action = HTTP 方法），
	// grpc 为 gRPC 接口层（object = grpc:{FullMethod}，action = INVOKE），
	// plaintext 为明文查看数据层（object = plaintext:{subtype}:{model}:{field}，action = 语义动作）
	WebPrefix       = "web"
	GrpcPrefix      = "grpc"
	PlaintextPrefix = "plaintext"
	PlaintextCrypto = "crypto"
	PlaintextS3     = "s3"

	// 全局语义动作词汇表（后续权限点可复用）
	ActionRead  = "READ"
	ActionWrite = "WRITE"
	// ActionInvoke 是 gRPC 接口层权限点使用的语义动作：一次 RPC 调用。
	ActionInvoke = "INVOKE"

	// HTTP URL scheme。
	// 标准库 net/http 未导出 scheme 常量，而「是否为 http/https」的判定分散在
	// 出网守卫与表单独验等处，故集中在此：一处修改即可覆盖全部判定，避免各处字面量漂移。
	// 注意：net/url 解析时已把 scheme 统一为小写，比较前无需再自行转小写。
	SchemeHTTP  = "http"
	SchemeHTTPS = "https"

	// HTTP 头名（请求与响应共用同一份常量，拼写遵循 RFC 9110）。
	// 同名头只声明一份（如 Content-Type、Cache-Control 在请求/响应两侧共用），
	// 模型、检测器等消费方一律引用此处，避免头名字面量散落漂移。

	// 认证 (Authentication)
	HdrAuthorization      = "Authorization"
	HdrProxyAuthorization = "Proxy-Authorization"
	HdrWWWAuthenticate    = "WWW-Authenticate"
	HdrProxyAuthenticate  = "Proxy-Authenticate"

	// 缓存 (Caching)
	HdrCacheControl  = "Cache-Control"
	HdrAge           = "Age"
	HdrClearSiteData = "Clear-Site-Data"
	HdrExpires       = "Expires"
	HdrNoVarySearch  = "No-Vary-Search"

	// 条件请求 (Conditionals)
	HdrIfMatch           = "If-Match"
	HdrIfNoneMatch       = "If-None-Match"
	HdrIfModifiedSince   = "If-Modified-Since"
	HdrIfUnmodifiedSince = "If-Unmodified-Since"
	HdrIfRange           = "If-Range"
	HdrLastModified      = "Last-Modified"
	HdrETag              = "ETag"
	HdrVary              = "Vary"

	// 连接管理 (Connection Management)
	HdrConnection = "Connection"
	HdrKeepAlive  = "Keep-Alive"

	// 内容协商 (Content Negotiation)
	HdrAccept         = "Accept"
	HdrAcceptEncoding = "Accept-Encoding"
	HdrAcceptLanguage = "Accept-Language"
	HdrAcceptPatch    = "Accept-Patch"
	HdrAcceptPost     = "Accept-Post"
	HdrAcceptRanges   = "Accept-Ranges"
	HdrAcceptCH       = "Accept-CH"
	HdrCriticalCH     = "Critical-CH"

	// 控制 (Control)
	HdrExpect      = "Expect"
	HdrMaxForwards = "Max-Forwards"

	// Cookie
	HdrCookie    = "Cookie"
	HdrSetCookie = "Set-Cookie"

	// CORS
	HdrOrigin                        = "Origin"
	HdrAccessControlRequestHeaders   = "Access-Control-Request-Headers"
	HdrAccessControlRequestMethod    = "Access-Control-Request-Method"
	HdrAccessControlAllowCredentials = "Access-Control-Allow-Credentials"
	HdrAccessControlAllowHeaders     = "Access-Control-Allow-Headers"
	HdrAccessControlAllowMethods     = "Access-Control-Allow-Methods"
	HdrAccessControlAllowOrigin      = "Access-Control-Allow-Origin"
	HdrAccessControlExposeHeaders    = "Access-Control-Expose-Headers"
	HdrAccessControlMaxAge           = "Access-Control-Max-Age"
	HdrTimingAllowOrigin             = "Timing-Allow-Origin"

	// 消息主体 (Message Body)
	HdrContentType        = "Content-Type"
	HdrContentLength      = "Content-Length"
	HdrContentEncoding    = "Content-Encoding"
	HdrContentLanguage    = "Content-Language"
	HdrContentLocation    = "Content-Location"
	HdrContentRange       = "Content-Range"
	HdrContentMD5         = "Content-MD5"
	HdrContentDisposition = "Content-Disposition"

	// 代理 (Proxies)
	HdrForwarded = "Forwarded"
	HdrVia       = "Via"

	// 代理链与追踪 (Proxy Chain & Tracing)
	HdrXForwardedFor   = "X-Forwarded-For"
	HdrXRealIP         = "X-Real-IP"
	HdrXForwardedProto = "X-Forwarded-Proto"
	HdrXForwardedHost  = "X-Forwarded-Host"
	HdrXForwardedPort  = "X-Forwarded-Port"
	HdrXRequestID      = "X-Request-ID"
	HdrXCorrelationID  = "X-Correlation-ID"
	HdrTraceparent     = "Traceparent"
	HdrTracestate      = "Tracestate"
	HdrBaggage         = "Baggage"

	// 范围请求与请求上下文
	HdrRange          = "Range"
	HdrFrom           = "From"
	HdrHost           = "Host"
	HdrReferer        = "Referer"
	HdrUserAgent      = "User-Agent"
	HdrReferrerPolicy = "Referrer-Policy"

	// 传输编码 (Transfer Coding)
	HdrTE               = "TE"
	HdrTransferEncoding = "Transfer-Encoding"
	HdrTrailer          = "Trailer"

	// WebSocket
	HdrSecWebSocketKey        = "Sec-WebSocket-Key"
	HdrSecWebSocketVersion    = "Sec-WebSocket-Version"
	HdrSecWebSocketProtocol   = "Sec-WebSocket-Protocol"
	HdrSecWebSocketExtensions = "Sec-WebSocket-Extensions"
	HdrSecWebSocketAccept     = "Sec-WebSocket-Accept"

	// Fetch 元数据 (Fetch Metadata)
	HdrSecFetchSite                   = "Sec-Fetch-Site"
	HdrSecFetchMode                   = "Sec-Fetch-Mode"
	HdrSecFetchUser                   = "Sec-Fetch-User"
	HdrSecFetchDest                   = "Sec-Fetch-Dest"
	HdrSecPurpose                     = "Sec-Purpose"
	HdrServiceWorkerNavigationPreload = "Service-Worker-Navigation-Preload"

	// 客户端提示 (Client Hints)
	HdrSecCHUA                         = "Sec-CH-UA"
	HdrSecCHUAArch                     = "Sec-CH-UA-Arch"
	HdrSecCHUABitness                  = "Sec-CH-UA-Bitness"
	HdrSecCHUAFullVersion              = "Sec-CH-UA-Full-Version"
	HdrSecCHUAFullVersionList          = "Sec-CH-UA-Full-Version-List"
	HdrSecCHUAMobile                   = "Sec-CH-UA-Mobile"
	HdrSecCHUAModel                    = "Sec-CH-UA-Model"
	HdrSecCHUAPlatform                 = "Sec-CH-UA-Platform"
	HdrSecCHUAPlatformVersion          = "Sec-CH-UA-Platform-Version"
	HdrSecCHUAWoW64                    = "Sec-CH-UA-WoW64"
	HdrSecCHPrefersColorScheme         = "Sec-CH-Prefers-Color-Scheme"
	HdrSecCHPrefersReducedMotion       = "Sec-CH-Prefers-Reduced-Motion"
	HdrSecCHPrefersReducedTransparency = "Sec-CH-Prefers-Reduced-Transparency"

	// 摘要 (Digest)
	HdrContentDigest     = "Content-Digest"
	HdrReprDigest        = "Repr-Digest"
	HdrWantContentDigest = "Want-Content-Digest"
	HdrWantReprDigest    = "Want-Repr-Digest"
	HdrDigest            = "Digest"

	// 重定向 (Redirects)
	HdrLocation = "Location"
	HdrRefresh  = "Refresh"

	// 响应上下文 (Response Context)
	HdrAllow  = "Allow"
	HdrServer = "Server"

	// 安全 (Security)
	HdrUpgradeInsecureRequests         = "Upgrade-Insecure-Requests"
	HdrContentSecurityPolicy           = "Content-Security-Policy"
	HdrContentSecurityPolicyReportOnly = "Content-Security-Policy-Report-Only"
	HdrCrossOriginEmbedderPolicy       = "Cross-Origin-Embedder-Policy"
	HdrCrossOriginOpenerPolicy         = "Cross-Origin-Opener-Policy"
	HdrCrossOriginResourcePolicy       = "Cross-Origin-Resource-Policy"
	HdrExpectCT                        = "Expect-CT"
	HdrPermissionsPolicy               = "Permissions-Policy"
	HdrStrictTransportSecurity         = "Strict-Transport-Security"
	HdrXContentTypeOptions             = "X-Content-Type-Options"
	HdrXFrameOptions                   = "X-Frame-Options"
	HdrXPermittedCrossDomainPolicies   = "X-Permitted-Cross-Domain-Policies"
	HdrXPoweredBy                      = "X-Powered-By"
	HdrXXssProtection                  = "X-XSS-Protection"

	// 服务器发送事件 / 归因报告 (Server-Sent Events & Attribution Reporting)
	HdrReportingEndpoints                  = "Reporting-Endpoints"
	HdrReportTo                            = "Report-To"
	HdrAttributionReportingEligible        = "Attribution-Reporting-Eligible"
	HdrAttributionReportingRegisterSource  = "Attribution-Reporting-Register-Source"
	HdrAttributionReportingRegisterTrigger = "Attribution-Reporting-Register-Trigger"

	// 追踪与运维 (Tracing & Operations)
	HdrXCache   = "X-Cache"
	HdrCFRay    = "CF-Ray"
	HdrXRunTime = "X-Runtime"

	// 其他 (Other)
	HdrDate                 = "Date"
	HdrLink                 = "Link"
	HdrRetryAfter           = "Retry-After"
	HdrServerTiming         = "Server-Timing"
	HdrServiceWorker        = "Service-Worker"
	HdrServiceWorkerAllowed = "Service-Worker-Allowed"
	HdrSourceMap            = "SourceMap"
	HdrUpgrade              = "Upgrade"
	HdrAltSvc               = "Alt-Svc"
	HdrAltUsed              = "Alt-Used"
	HdrPriority             = "Priority"

	// HdrXAccelBuffering 关闭 Nginx 对响应流的缓冲（SSE 推送需要）
	HdrXAccelBuffering = "X-Accel-Buffering"
)

// MIME 媒体类型常量：作为全局枚举类 mediaType 的取值来源，供按 Content-Type 解析与
// 分流的底层逻辑复用，避免各包散落字面量。
const (
	// MediaTypeJSON JSON 媒体类型。
	MediaTypeJSON = "application/json"
	// MediaTypeTextJSON 兼容的 JSON 文本媒体类型。
	MediaTypeTextJSON = "text/json"
	// MediaTypeForm 表单编码媒体类型。
	MediaTypeForm = "application/x-www-form-urlencoded"
	// MediaTypeHTML HTML 媒体类型。
	MediaTypeHTML = "text/html"
	// MediaTypeXHTML XHTML 媒体类型。
	MediaTypeXHTML = "application/xhtml+xml"
	// MediaTypeXML XML 媒体类型。
	MediaTypeXML = "application/xml"
	// MediaTypeTextXML 兼容的 XML 文本媒体类型。
	MediaTypeTextXML = "text/xml"
	// MediaTypeTextPlain 纯文本媒体类型。
	MediaTypeTextPlain = "text/plain"
	// MediaTypeEventStream SSE 事件流媒体类型（服务端推送）。
	MediaTypeEventStream = "text/event-stream"
	// MediaTypeOctetStream 二进制流媒体类型（未知格式或原始字节下载的回退）。
	MediaTypeOctetStream = "application/octet-stream"
	// MediaTypePNG PNG 图片媒体类型。
	MediaTypePNG = "image/png"
	// MediaTypeJPEG JPEG 图片媒体类型。
	MediaTypeJPEG = "image/jpeg"
	// MediaTypeWebP WebP 图片媒体类型。
	MediaTypeWebP = "image/webp"
)

// 数据库名（database 配置节点名 / migration 归属统一标识）：核心库、原始库及其测试库。
// 作为单一事实来源，供 migrations 与 provider 共同引用，避免重复字面量引发不一致。
const (
	CoreDbName     = "core"
	CoreTestDbName = "core_test"
	RawDbName      = "raw"
	RawTestDbName  = "raw_test"
)

// logger 配置前缀，作为单一事实来源供 provider 引用。
const (
	DefaultLoggerName  = "default"
	ApiLoggerName      = "api"
	DatabaseLoggerName = "database"
	CaptureLoggerName  = "capture"
	EtcdLoggerName     = "etcd"
	GrpcLoggerName     = "grpc"
	PipelineLoggerName = "pipeline"
)

// redis 配置前缀，作为单一事实来源供 provider 引用。
const (
	CacheRedisName    = "cache"
	PipelineRedisName = "pipeline"
)

// 上报服务 gRPC 配置前缀，作为单一事实来源供 provider 引用。
const ReporterGrpcName = "reporter"

// OTelGrpcName 是 OTLP 指标接收端 gRPC 配置前缀，作为单一事实来源供 provider 引用。
const OtelGrpcName = "otel"

// 注入器上下文键名，用于在任务上下文或注入器中定位 do.Scope。
const ContextScopeName = "ctx_scope"
