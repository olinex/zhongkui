// 本文件定义 HTTP 适配器的显式依赖集合：路由注册与 HTTP 服务生命周期所需的
// 进程级静态资源由入口层（internal/cmd）从装配层解析后填充，适配器内部不再查找注入器。
package manager

import (
	"github.com/casbin/casbin/v2"
	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"

	"zhongkuisec.com/zhongkui/internal/adapter/http/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai"
	"zhongkuisec.com/zhongkui/internal/domain/features"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/key"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/health"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	"zhongkuisec.com/zhongkui/internal/pkg/redis"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab/vtab"
)

// Deps 是 HTTP 适配器的显式依赖集合。
//
// 字段由入口层在启动期从装配层解析后填充：RouteRegister 与 RunHttpService 只读取，
// 不负责构造或关闭任何资源（资源生命周期仍由装配层管理）。
type Deps struct {
	// Viper 配置实例（进程内只读），供需要原始配置项的装配逻辑使用。
	Viper *viper.Viper
	// KeyDerivation 密钥派生器，JWT 认证器据此校验签名与派生密钥。
	KeyDerivation *key.KeyDerivation
	// Etcd etcd 客户端（视图层定时任务配置读写与广播）。
	Etcd *etcd.EtcdClient
	// HotSync 统一配置变更总线（视图层写路径在 DB 提交后发布变更信号）。
	HotSync *hotsync.Bus
	// CoreDB 核心库（PostgreSQL）连接。
	CoreDB *database.DB
	// RawDB raw 库（ClickHouse）连接。
	RawDB *database.DB
	// S3 S3 客户端（视图层明文查看等对象读取）。
	S3 *s3.S3Client
	// ObjectCache S3 通用加密对象缓存（知识库原件与报告产物的上传/下载/清理）。
	ObjectCache *s3.ObjectCache
	// HealthManager 健康管理器（服务目录查询与外部依赖探测）。
	HealthManager *health.Manager
	// SQLiteVTabPools 按租户隔离的 sqlite vtable 池持有者（第三方数据源与标签规则 dry-run）。
	SQLiteVTabPools *vtab.Pools
	// Engine Gin 引擎实例，路由注册向其中挂载中间件与端点。
	Engine *gin.Engine
	// PipelineInspector 异步任务队列检查器（ETL 监控）。
	PipelineInspector *pipeline.Inspector
	// PipelineClient 异步任务投递客户端。
	PipelineClient *pipeline.Client
	// ApiLogger HTTP 访问日志记录器，日志中间件与 HTTP 服务生命周期共用。
	ApiLogger *logging.Logger
	// Rbac RBAC 策略引擎（进程级共享实例），授权中间件与视图层共用。
	Rbac *casbin.SyncedEnforcer
	// TagEngine 标签规则引擎（写路径缓存失效与变更广播、dry-run 求值）。
	TagEngine *tagengine.Engine
	// FeatureRegistry 全局功能开关注册表（/features/list 与视图层共用）。
	FeatureRegistry *features.Registry
	// MessagePool 消息渠道连接池（通知目标测试发送 / 模板渲染预览）。
	MessagePool *message.Pool
	// AiRuntime AI 助手运行时（能力声明注入与视图层组件快照）。
	AiRuntime *ai.Runtime
	// CacheRedis 缓存用 Redis 客户端（限流器工厂）。
	CacheRedis *redis.Client
	// AccessKeyPool 访问密钥池，聚合进统一鉴权中间件。
	AccessKeyPool *core.AccessKeyPool
	// Config 管理端配置实例（启动期解析、进程内只读），路由注册与 HTTP 服务启动共用。
	Config *config.Config
}
