// 本文件承载「原生接口知识目录」的离线装配：以 /api/v1 组 + 空操作访问控制链完成最小注册，
// 调用与在线路由注册（RouteRegister）同一份域注册清单，从而在无 DB / Redis / Etcd 的环境下
// 取得与生产一致的接口目录快照，供 zki sync apis 与守卫测试消费。
package manager

import (
	_ "zhongkuisec.com/zhongkui/internal/pkg/validator/ginbinding"
	// 标准库
	"net/http"

	// 第三方
	"github.com/gin-gonic/gin"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/admin"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/ai"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/datasource"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/etl"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/feedbackloop"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/llm"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/notification"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/plaintext"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/tag"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/traffic"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/user"
	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
)

// noopMiddleware 是离线装配用的空操作中间件：注册期不做任何处理，仅占位以满足分组中间件参数。
func noopMiddleware(c *gin.Context) {}

// registerOfflineViewRoutes 离线装配全部视图域并返回可枚举路由表的引擎。
// 链路与在线装配一致（/api/v1 组 + 两条访问控制链 + 认证中间件），但中间件为空操作、
// 静态依赖取零值——处理器捕获的依赖只在请求期读取，注册期不会被解引用。
func registerOfflineViewRoutes() *gin.Engine {
	// 离线装配只借用 gin 路由表枚举接口目录，不对外提供服务；路由调试输出（[GIN-debug] 逐条
	// 清单）在 CLI 中会盖过 sync 自身的进度与明细输出，故强制置为发布模式默认不打印。
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	// 离线装配只需占位：五条访问控制链的中间件数量与在线装配一致（Public / Login 为空链），
	// 保证注册出的路由表形态（分组层级 / 挂载点）与生产完全相同。
	access := views.AccessControl{
		Public:        views.NewChain(),
		Login:         views.NewChain(),
		Authenticated: views.NewChain(noopMiddleware),
		Tenant:        views.NewChain(noopMiddleware, noopMiddleware, noopMiddleware, noopMiddleware),
		SystemTenant:  views.NewChain(noopMiddleware, noopMiddleware, noopMiddleware, noopMiddleware),
	}
	registerViewRoutes(engine.Group("/api/v1"), views.Deps{}, access)
	return engine
}

// registerViewRoutes 注册全局功能开关端点与全部视图域路由。在线装配（RouteRegister）与离线目录
// 装配（CollectApiCatalog）必须共用本函数，新增/移除视图域只改此处，避免两份清单漂移。
func registerViewRoutes(v1 *gin.RouterGroup, deps views.Deps, access views.AccessControl) {
	// 全局功能开关列表（公共接口，无鉴权链）：仅输出，无请求体。
	v1.POST("/features/list", access.Public.Then(views.Bind(deps, views.FeaturesListGet))...)
	views.RegisterApi(v1, "/features/list", "查询全部功能开关（key + 是否启用）",
		views.WithMethod(http.MethodPost, views.WithBodyOutput[views.FeaturesListGetOut]()),
		views.WithCapability(views.CapabilityMeta{
			ID:        "platform.feature.list",
			Domain:    "platform",
			Intent:    "查看平台功能开关及启用状态",
			Entities:  []string{},
			Access:    capability.AccessRead,
			Invokable: true,
		}),
	)

	admin.RegisterRoutes(v1, deps, access)
	traffic.RegisterRoutes(v1, deps, access)
	tag.RegisterRoutes(v1, deps, access)
	datasource.RegisterRoutes(v1, deps, access)
	plaintext.RegisterRoutes(v1, deps, access)
	user.RegisterRoutes(v1, deps, access)
	notification.RegisterRoutes(v1, deps, access)
	etl.RegisterRoutes(v1, deps, access)
	ai.RegisterRoutes(v1, deps, access)
	llm.RegisterRoutes(v1, deps, access)
	feedbackloop.RegisterRoutes(v1, deps, access)
}

// CollectApiCatalog 离线装配全部视图域并返回原生接口目录快照（无需 DB / Redis / Etcd）。
func CollectApiCatalog() []views.ApiDescriptor {
	registerOfflineViewRoutes()
	return views.ApiCatalog()
}

// CollectCapabilities 离线装配全部视图域并返回视图层声明的能力快照；供 CLI（能力知识同步）
// 与文档投影使用，保证与在线路由声明同源。
func CollectCapabilities() []capability.Capability {
	registerOfflineViewRoutes()
	return views.CapabilityItems()
}

// CollectApiKnowledgeDocs 离线装配全部视图域并返回纳入 RAG 的原生接口知识文档。
func CollectApiKnowledgeDocs() []views.ApiKnowledgeDoc {
	registerOfflineViewRoutes()
	return views.ApiKnowledgeDocs()
}
