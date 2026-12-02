// Package manager 提供 API 管理层的核心能力：HTTP 服务的启动与生命周期编排、配置管理、JWT 认证
// 与 RBAC 授权中间件，以及把路由分发给各业务子包的 RegisterRoutes。
//
// ## 定位与分层
//
// 管理端（internal/manager）是系统对外的 HTTP API 边界：它把「请求 → 鉴权 → 业务查询/写入 →
// 统一响应」这条同步链路收敛在一处，与异步侧的 internal/worker、装配侧的 internal/provider
// 形成清晰分工——worker 负责队列消费与后台任务，provider 负责依赖装配，本包只关心如何把 HTTP
// 请求正确地路由、授权、执行与回写。包内经下列层次自内向外展开：
//
//   - router.go：路由装配薄层，负责中间件链与公共端点，并把各业务域委托给子包；
//   - views/*（子包）：各业务域的 HTTP 处理器与 In/Out 视图结构体，按域内聚；
//   - response：统一响应与错误码体系，是全站错误语义的单一出口；
//   - middlewares：鉴权、授权、多租户、可观测性与各类依赖注入中间件；
//   - features：全局功能开关注册表，供前端与视图层共用「功能是否可用」的判断；
//   - config：管理端配置的提取与校验；service.go：HTTP 服务生命周期编排。
//
// ## 路由装配
//
// RouteRegister 是装配入口，其顺序本身即隐含约束：先初始化命名空间缓存（core.Cache.SetDB 后
// Load，使多租户隔离在首个请求前就绪），再经 datasourcepkg.Reload 依据已启用数据源恢复 SQLite
// 虚拟表注册（保证重启后 rego sqlite.query 立即可查），随后从注入器取用视图层所需的静态依赖
// （核心库与 raw 库 / etcd / S3 / ObjectCache / Pipeline / TagEngine / FeatureRegistry /
// MessagePool / AI 运行时等）与领域管理器（如健康管理器，由 provider 层装配），最后以三参数
// 逐个调用子包的 RegisterRoutes：/api/v1 挂载点、静态依赖集合（views.Deps）与访问控制策略
// （views.AccessControl）。三者分属传输层 / 业务依赖层 / 安全策略层，不合并为单一注册上下文，
// 子包因此拿不到与自身职责无关的能力（如全局 Gin 引擎）；每个业务域在自己的目录内完成路由声明，
// 让「新增一个业务域」退化为新增一个 views 子包并在 registerViewRoutes 中挂一行。
//
// ## 中间件分层
//
// 中间件分两级，作用域不同。全局链对所有请求生效，顺序即执行顺序：gin.Recovery 兜底 panic，
// OtelMiddleware 记录追踪与指标，ConfigMiddleware 注入配置，SecureHeaders / CORS 设置安全与跨域
// 响应头，ZapLoggerMiddleware 输出结构化访问日志，TranslateMiddleware 注入多语言本地化器。分组
// 中间件按访问控制语义固化为 views.AccessControl 的五条具名链（Public 无鉴权 / Login 凭据签发 /
// Authenticated 仅认证无租户 / Tenant 普通租户 / SystemTenant 固定 system），全部在本函数内定序，
// 业务域只按名引用。租户链的顺序即语义：命名空间提取 → 租户校验（存在性 / 暂停）→ 认证（凭据在
// 租户范围内校验自身可用性）→ RBAC 策略注入 → 授权（路径 web:{FullPath} + HTTP 方法 + 命名空间）。
// 与请求无关的静态依赖在注册期经 views.Deps 注入，处理器以 views.Bind 绑定、请求期零查找；数据库
// 依赖只经 DBDeps.Database(c) 取绑定请求上下文的会话。
//
// ## 统一错误与公共端点
//
// 引擎以 NoRoute / NoMethod 重写 Gin 默认 404/405，统一走 ErrDefaultPageNotFound 与
// ErrDefaultNoMethod，保证错误体格式一致。/ping 提供健康检查；/features/list 为无需认证的公共
// 端点，返回全部功能开关（键 + 启停，必要时附不可用原因），供前端据此把入口置为不可用态而非隐藏。
//
// ## 响应与错误码体系
//
// response 包以 CodeError 统一承载 HTTP 状态码、业务错误码与详情，经 ToGinH / ToGinW 序列化，
// 经 AbortWithGinH / AbortWithGinW 直接中断请求。错误码分两段：基础码 1000-1099（CodeUnknown、
// CodeBadBody、CodeBadQuery、CodeBadUrlParam、CodeBadJwtToken、CodeAuthorizeFailed 等），业务码按领域
// 区间分配（1100-1199 通用与账户 / 1200-1299 标签 / 1300-1399 AI 助手 / 1400-1499 平台与运维；如
// CodeLlmBindingIncompatible=1404 表示档位绑定与系统当前配置不兼容）。错误码同时
// 作为 i18n 消息键（`code.{码}`），详情可经 DetailContext 按请求语言本地化。
//
// ## 视图层与 In/Out 解耦
//
// views 层为每个接口定义独立的 In/Out 结构体与处理器，并以内置基础设施支撑：HeaderOption 与
// getJSONTagAndType 反射导出列表列元数据供前端动态渲染表格；StructMetaGinHandler 搭配 WithMethod /
// WithBodyOutput 为同一路径提供 OPTIONS 元信息；GetRawParam / GetUint64Param / GetUUIDParam 统一
// 解析路径参数并在非法时中断请求。
//
// 视图层受一条强约束：In/Out 结构体禁止直接引用模型层（internal/models 下 core / network / tag）的
// 结构体——既不得结构体嵌入，也不得作为字段类型；即便字段完全相同也必须独立定义。处理器先以模型
// 查询数据库，再经显式映射函数 newXxxOut（入参为模型指针）逐字段转换为独立 Out，且 json 标签须与
// 来源字段保持一致以免破坏前端契约。该约束把「外部 API 形状」与「内部持久化形状」解耦：模型演进
// 不会意外泄漏为接口契约变更，接口演进也不必迁就模型，二者各自独立演化。模型专属类型（如
// network.LayerLevel / TCPOptions）同样不得出现，一律以视图层等价类型替换；唯一例外是仅用于 GORM
// 扫描的局部匿名容器。
//
// ## 功能开关与前端协作
//
// features 注册表以 Feature 接口（Key + Enabled）聚合各功能开关，Enabled 必须是能真实反映可用性的
// 派生判断（如密码重置依赖邮件能力、AI 助手依赖档位与 embedding 模型绑定），并可经 Reasoned 接口
// 按请求语言补充「不可用原因」。视图层与前端共用同一注册表，使功能可用性判断收敛到单一事实来源，
// 避免各处理器直接读取底层配置各自判断。
//
// ## 服务生命周期
//
// service.go 的 RunHttpService 在 goroutine 中启动 HTTP 服务，并以 select 等待 context 取消或启动
// 错误：收到信号即调用 srv.Shutdown 优雅关闭，启动失败则记录后返回错误。
//
// 本文件（router.go）承载全局中间件装配、公共端点注册与路由分发；各业务域路由见
// internal/manager/views/*/register.go。
package manager

import (
	"context"

	"github.com/gin-gonic/gin"
	"github.com/samber/do/v2"

	datasourcepkg "zhongkuisec.com/zhongkui/internal/datasource"
	"zhongkuisec.com/zhongkui/internal/manager/config"
	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
	"zhongkuisec.com/zhongkui/internal/provider"
)

// RouteRegister 注册全部 HTTP 路由：初始化全局中间件链后，
// 按业务域委托各子包的 RegisterRoutes 完成路由注册。
func RouteRegister(ctx context.Context, i do.Injector) error {
	viper := provider.MustInvokeViper(i)
	kd := provider.MustInvokeKeyDerivation(i)
	etcd := provider.MustInvokeEtcdClient(i)
	coreDB := provider.MustInvokeCoreDatabase(i)
	rawDB := provider.MustInvokeRawDatabase(i)
	s3Client := provider.MustInvokeS3(i)
	objCache := provider.MustInvokeObjectCache(i)
	healthManager := provider.MustInvokeHealthManager(i)

	// 初始化命名空间缓存：设置数据库引用并预加载全量命名空间
	core.Cache.SetDB(coreDB)
	if err := core.Cache.Load(ctx); err != nil {
		return errors.WithStack(err)
	}

	// 启动重载标签事件第三方数据源：扫描已启用数据源注册为 SQLite vtable，
	// 使前端动态配置在重启后恢复注册状态（rego sqlite.query 立即可查）
	sqliteVTabPools := provider.MustInvokeSQLiteVTabPools(i)
	if err := datasourcepkg.Reload(ctx, coreDB, sqliteVTabPools); err != nil {
		return errors.WithStack(err)
	}

	engine := provider.MustInvokeGin(i)
	inspector := provider.MustInvokePipelineInspector(i)
	pipelineClient := provider.MustInvokePipelineClient(i)
	apiLogger := provider.MustInvokeApiLogger(i)
	rbac := provider.MustInvokeRbac(i)
	// RBAC 策略同步器的后台监听已在依赖注入装配期启动，此处仅取用实例注入中间件，
	// 关闭阶段由容器统一调用其 Shutdown。
	rbacSync := provider.MustInvokeRbacSync(i)
	tagEngine := provider.MustInvokeTagEngine(i)
	featureRegistry := provider.MustInvokeFeatureRegistry(i)
	messagePool := provider.MustInvokeMessagePool(i)
	aiRuntime := provider.MustInvokeAi(ctx, i)
	cacheRedis := provider.MustInvokeCacheRedis(i)
	cfg := config.MustExtractConfig(viper, validator.Validate)
	// 创建 JWT 与访问密钥认证器，并聚合为统一的多路鉴权中间件；访问密钥池由 provider 统一装配
	accessKeyPool := provider.MustInvokeAccessKeyPool(i)
	jwtAuthenticator := middlewares.NewJwtAuthenticator(&cfg.Auth, coreDB, kd)
	accessKeyAuthenticator := middlewares.NewAccessKeyAuthenticator(accessKeyPool, coreDB)
	authenticator := middlewares.NewAuthenticator(accessKeyAuthenticator, jwtAuthenticator)

	// 受信代理网段：Gin 默认信任所有代理并采信 X-Forwarded-For，来源地址可被伪造，
	// 故按配置收紧——默认空列表即不信任任何代理，ClientIP 退化为 TCP 对端地址；
	// 反向代理部署时须在 api.trustedProxies 显式填入代理网段。配置值已按网段类型
	// 在校验阶段解析（非法网段启动即失败），此处仅转换回 Gin 需要的文本列表
	trustedProxies := make([]string, 0, len(cfg.TrustedProxies))
	for _, proxy := range cfg.TrustedProxies {
		trustedProxies = append(trustedProxies, proxy.String())
	}
	if err := engine.SetTrustedProxies(trustedProxies); err != nil {
		return errors.WithStack(err)
	}

	// ==================== 全局中间件配置 ====================
	// 以下中间件将应用于所有HTTP请求，按照添加顺序执行

	// gin.Recovery() - Gin框架的崩溃恢复中间件，防止未处理的panic导致服务崩溃
	engine.Use(gin.Recovery())
	// OtelMiddleware - OTEL中间件，用于记录请求跟踪和指标
	engine.Use(middlewares.OtelMiddleware())
	// ConfigMiddleware - 配置中间件，将应用程序配置注入到请求上下文
	engine.Use(config.ConfigMiddleware(cfg))
	// SecureHeadersMiddleware - 安全响应头中间件，设置CSP、HSTS等安全头
	engine.Use(middlewares.SecureHeadersMiddleware(&cfg.Secure))
	// CORSHeadersMiddleware - CORS跨域中间件，处理跨域请求
	engine.Use(middlewares.CORSHeadersMiddleware(&cfg.Secure.CORS))
	// ZapLoggerMiddleware - 结构化日志中间件，记录请求详情和性能指标
	engine.Use(middlewares.ZapLoggerMiddleware(apiLogger))
	// TranslateMiddleware - 国际化中间件，支持多语言错误消息和界面
	engine.Use(middlewares.TranslateMiddleware())
	// CanonicalPathMiddleware - 请求路径形态守卫：拒绝含 `.` / `..` 点段的路径。
	// 点段会被浏览器或反向代理在发出/转发前折叠，使「申请访问的端点」与「实际执行的端点」
	// 不一致；API 边界只接受规范路径，故在任何限流与鉴权之前直接以 400 失败。
	engine.Use(middlewares.CanonicalPathMiddleware())
	// RateLimiterFactory - 具名限流器工厂：全部限流场景统一在此装配并注入上下文，
	// 处理器按场景名取用（新增场景只需在工厂的场景清单登记，无需新增中间件与上下文键）
	engine.Use(middlewares.NewRateLimiterFactory(cfg, cacheRedis).Middleware())

	// ==================== 分组中间件配置 ====================
	// 以下中间件将根据路由分组选择性应用，提供细粒度的访问控制和功能支持

	// Authenticator - 统一鉴权聚合器注入中间件，供处理器取用聚合器与 JWT 认证器
	authenticatorMiddleware := authenticator.AuthenticatorMiddleware()
	// ForceAuthenticate - 强制认证中间件，要求请求必须通过受支持的凭据认证
	forceAuthenticateMiddleware := authenticator.AuthenticateMiddleware(false)
	// Policy - RBAC策略中间件，将策略引擎注入请求上下文
	policyMiddleware := middlewares.RbacPolicyMiddleware(rbac)
	// Authorize - 权限验证中间件：基于请求路径（web:{FullPath}）+ HTTP 方法
	// 动态授权，权限点由 rbac_policy_templates 模板校验合法范围、用户组策略生效
	authorizeMiddleware := middlewares.RbacPolicyAuthorizeMiddleware()
	// Namespace - 命名空间提取中间件（只解析请求来源，不做校验）
	namespaceMiddleware := middlewares.NamespaceMiddleware(&cfg.Namespace)
	// SystemNamespace - 固定到 system 的命名空间中间件，供平台级接口（LLM 配置 / ETL）使用
	systemNamespaceMiddleware := middlewares.FixedNamespaceMiddleware(&cfg.Namespace, base.SystemNamespace)
	// Tenant - 租户校验中间件，命名空间必须存在且处于 active（须在 Namespace 之后）
	tenantMiddleware := middlewares.TenantMiddleware()

	// ==================== 默认错误处理 ====================
	// 重写Gin框架的默认错误响应，提供统一的错误格式和国际化支持

	// NoRoute - 处理404路由未找到错误
	engine.NoRoute(response.ErrDefaultPageNotFound.AbortWithGinH)
	// NoMethod - 处理405方法不允许错误
	engine.NoMethod(response.ErrDefaultNoMethod.AbortWithGinH)

	// ==================== 全局API端点 ====================
	// 这些端点不经过分组中间件，可用于健康检查和服务发现

	// /ping - 健康检查端点，用于服务健康监测和负载均衡器检查
	engine.GET("/ping", func(c *gin.Context) {
		c.JSON(200, gin.H{
			"message": "pong",
		})
	})

	// ==================== API路由注册 ====================
	// 以下部分注册所有业务API路由，按照功能模块进行分组

	// 访问控制链全部在本函数内定序，业务域只按名引用（见 views.AccessControl）。
	// 无鉴权链：公共接口（忘记密码 / 凭邮件令牌重置密码 / 功能开关）不挂任何中间件
	publicChain := views.NewChain()
	// 凭据签发链：只注入认证器聚合器，不校验请求凭据；登录与令牌刷新据此取回 JWT 认证器
	loginChain := views.NewChain(authenticatorMiddleware)
	// 仅认证链（无租户范围）：注入认证器并强制认证，不解析命名空间、不做 RBAC 授权，
	// 供账号级接口（/user/self、/admin/enum）使用
	authenticatedChain := views.NewChain(authenticatorMiddleware, forceAuthenticateMiddleware)
	// 租户路由的标准访问控制链：命名空间提取 → 租户校验 → 认证器注入 → 强制认证 →
	// RBAC 策略注入 → 授权。顺序即语义：租户必须先于认证确定，凭据才能在正确的租户范围内鉴权。
	tenantChain := views.NewChain(
		namespaceMiddleware,
		tenantMiddleware,
		authenticatorMiddleware,
		forceAuthenticateMiddleware,
		policyMiddleware,
		authorizeMiddleware,
	)
	// 平台级接口（admin/llm、etl）固定 system 命名空间，其余顺序与租户链完全一致
	systemTenantChain := views.NewChain(
		systemNamespaceMiddleware,
		tenantMiddleware,
		authenticatorMiddleware,
		forceAuthenticateMiddleware,
		policyMiddleware,
		authorizeMiddleware,
	)

	// 创建API版本根路径组：/api/v1
	// 所有业务API都挂载在此路径下，便于版本管理和路由组织
	v1Group := engine.Group("/api/v1")
	// 注册期静态依赖：与请求无关的进程级资源，处理器经 views.Bind 在注册期取值，请求期零查找
	deps := views.Deps{
		PipelineInspector: inspector,
		PipelineClient:    pipelineClient,
		Etcd:              etcd,
		S3:                s3Client,
		Core:              views.NewDBDeps(coreDB),
		Raw:               views.NewDBDeps(rawDB),
		MessagePool:       messagePool,
		SQLiteVTabPools:   sqliteVTabPools,
		TagRuleEngine:     tagEngine,
		RbacSync:          rbacSync,
		FeatureRegistry:   featureRegistry,
		Ai:                aiRuntime,
		ObjectCache:       objCache,
		Health:            healthManager,
	}
	// 访问控制策略：五条具名链，各业务域按接口语义选择
	access := views.AccessControl{
		Public:        publicChain,
		Login:         loginChain,
		Authenticated: authenticatedChain,
		Tenant:        tenantChain,
		SystemTenant:  systemTenantChain,
	}

	// ==================== 全局功能开关端点与业务路由 ====================
	// 全局功能开关端点（/features/list，公共接口）与全部视图域路由统一由 registerViewRoutes
	// 注册，使在线装配与离线接口目录装配（CollectApiCatalog）共用同一份域注册清单。
	registerViewRoutes(v1Group, deps, access)
	// 能力声明随路由注册写入接口目录，此处把同一份快照注入 AI 运行时，仅供 api_invoke
	// 白名单校验；能力发现走 knowledge_search 的 capability 分区，不常驻模型上下文。
	aiRuntime.SetCapabilities(views.CapabilityItems())

	return nil
}
