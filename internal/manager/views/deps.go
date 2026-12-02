// 本文件定义视图层 handler 的「注册期依赖」契约：与请求无关的静态依赖在路由注册时注入，
// 请求期不再从上下文查找；请求级事实（用户 / 命名空间 / 租户状态 / 日志器 / 本地化器 / RBAC
// 引擎）仍经 middlewares.GetXxx(c) 从请求上下文取，两者边界不得混用。
package views

import (
	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/ai"
	"zhongkuisec.com/zhongkui/internal/manager/features"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/health"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab/vtab"
	"zhongkuisec.com/zhongkui/internal/rbac"
	"zhongkuisec.com/zhongkui/internal/tagengine"
)

// Deps 是路由注册期注入给 handler 的静态依赖集合。
// 由装配层（manager/router.go）在构造 RegisterContext 时填充；离线目录装配取零值，
// 因此 handler 工厂内不得在构造期解引用依赖（只允许在请求处理中读取）。
type Deps struct {
	// PipelineInspector 异步任务队列检查器（ETL 监控：服务器 / 队列 / 任务）。
	PipelineInspector *pipeline.Inspector
	// PipelineClient 异步任务投递客户端（定时任务立即执行 / 通知目标发送投递）。
	PipelineClient *pipeline.Client
	// Etcd etcd 客户端（定时任务配置读写与广播）。
	Etcd *etcd.EtcdClient
	// S3 S3 客户端（明文查看：S3 body 对象读取）。
	S3 *s3.S3Client
	// Core 核心库（PostgreSQL）连接，经 DBDeps.Database 取请求作用域会话。
	Core DBDeps
	// Raw raw 库（ClickHouse）连接，经 DBDeps.Database 取请求作用域会话
	// （标签事件规则 dry-run、事件命中记录反查）。
	Raw DBDeps
	// MessagePool 消息渠道连接池（通知目标测试发送 / 模板渲染预览）。
	MessagePool *message.Pool
	// SQLiteVTabPools 按命名空间隔离的 sqlite vtable 池持有者
	// （第三方数据源 CRUD 注册 / 注销裸名 vtable、标签规则 dry-run 绑定数据源池）。
	SQLiteVTabPools *vtab.Pools
	// TagRuleEngine 标签规则引擎（写路径缓存失效与变更广播、dry-run 求值上下文）。
	TagRuleEngine *tagengine.Engine
	// RbacSync RBAC 策略同步器（管理端写路径提交后广播策略变更，nil 时跳过广播）。
	RbacSync *rbac.Sync
	// FeatureRegistry 全局功能开关注册表（知识库等能力的功能开关判定）。
	FeatureRegistry *features.Registry
	// Ai AI 助手运行时；组件快照经 Ai.Current() 取用（配置热重载后即时生效）。
	Ai *ai.Runtime
	// ObjectCache S3 通用加密对象缓存（知识库原件与报告产物的上传/下载/清理）。
	ObjectCache *s3.ObjectCache
	// Health 健康管理器（服务目录查询与外部依赖探测），封装配置、etcd 与探测登记表。
	Health *health.Manager
}

// DBDeps 是数据库（GORM）连接的注册期依赖，核心库与 raw 库共用同一契约。
//
// 连接本身是进程级静态资源，但每次使用都必须绑定当前请求上下文（取消 / 超时 / trace 透传），
// 故不直接暴露 *database.DB，而是只经 Database(c) 取用：把「请求作用域绑定」收敛到唯一入口，
// 避免 handler 拿到共享连接后漏掉 WithContext(c)。每次调用都返回绑定当前请求上下文的新会话，
// 与历史上「从请求上下文取连接再 WithContext」的语义完全一致。
type DBDeps struct {
	db *database.DB
}

// NewDBDeps 由装配层用进程级数据库连接构造注册期依赖。
func NewDBDeps(db *database.DB) DBDeps {
	return DBDeps{db: db}
}

// Database 返回绑定当前请求上下文的数据库会话。
// 每次调用都基于共享连接派生新会话，因此调用方不得跨请求复用返回值，
// 也不需要在返回值上再次 WithContext。
func (d DBDeps) Database(c *gin.Context) *database.DB {
	return d.db.WithContext(c)
}

// HandlerFunc 是需要注册期依赖的处理函数签名。
// 与 gin.HandlerFunc 的差别只在多一个 deps 参数：依赖在注册期固定，请求期零查找。
type HandlerFunc func(c *gin.Context, deps Deps)

// Bind 把「需要注册期依赖的处理函数」绑定为 gin.HandlerFunc。
// 依赖在注册时按值捕获（Deps 只含指针字段，拷贝成本可忽略），后续请求复用同一份引用。
//
// 参数:
//   - deps: 注册期注入的静态依赖集合
//   - handler: 实际处理函数
//
// 返回值:
//   - gin.HandlerFunc: 可直接交给 gin.RouterGroup.POST/GET 等注册
func Bind(deps Deps, handler HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		handler(c, deps)
	}
}
