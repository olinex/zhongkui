// Package handlerdeps 定义 worker 任务处理器与流水线处理器工厂的显式依赖集合。
//
// 依赖由入口层（internal/cmd）从装配层解析后一次性构造，再经 worker.Registry 传入各处理器的
// 构造函数；处理器自身不感知依赖注入框架，也不得回头依赖装配层，从而消除
// 「适配器 → 装配层」的依赖倒置。
package handlerdeps

import (
	"github.com/spf13/viper"

	"zhongkuisec.com/zhongkui/internal/domain/ai"
	"zhongkuisec.com/zhongkui/internal/domain/ai/reports"
	"zhongkuisec.com/zhongkui/internal/domain/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/mail"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
)

// Deps 是 worker 任务处理器与流水线处理器工厂的静态依赖集合。
//
// 字段全部由入口层在启动期填充：可选依赖（如 raw 库、AI 运行时）在缺失时保持 nil，
// 由使用方按自身语义决定跳过或降级；必需依赖缺失属于装配错误，启动期即失败。
type Deps struct {
	// CoreDB 核心库（PostgreSQL）连接，处理器读写的默认数据源。
	CoreDB *database.DB
	// RawDB raw 库（ClickHouse）连接，标签事件检测与 TCP 流处理器使用；
	// 不可用时为 nil，周期评估处理器据此跳过本轮。
	RawDB *database.DB
	// DatabaseLogger 数据库侧结构化日志记录器，供任务处理器输出运行日志。
	DatabaseLogger *logging.Logger
	// PipelineLogger 流水线日志记录器，供分布式 TCP 流处理器输出日志。
	PipelineLogger *logging.Logger
	// Viper 配置实例，供需要启动期读取调度参数的处理器使用（如报告分发的 cron 时区）。
	Viper *viper.Viper
	// PipelineClient 异步任务投递客户端，通知扇出、标签事件通知与报告分发使用。
	PipelineClient *pipeline.Client
	// MessagePool 消息渠道连接池，通知服务渲染与投递使用。
	MessagePool *message.Pool
	// MailSender 系统级邮件直发器。
	MailSender *mail.Sender
	// Ai AI 运行时；处理器以回调形式惰性读取其当前快照，不固化启动期组件指针。
	Ai *ai.Runtime
	// ObjectCache S3 通用加密对象缓存，知识库原件与报告对象的上传、下载与删除使用。
	ObjectCache *s3.ObjectCache
	// S3 S3 客户端，PCAP 原件下载与探测器对象客户端注入使用。
	S3 *s3.S3Client
	// AccessKeyPool 访问密钥池，报告运行据此按计划属主取回可用凭据。
	// 取具体类型而非 pkg/auth 的最小接口：报告运行还需要按属主与租户查询可用密钥。
	AccessKeyPool *core.AccessKeyPool
	// HotSync 统一配置变更总线，用于配置变更的跨进程广播。
	HotSync *hotsync.Bus
	// ReportEndpoint 报告运行调用 Web API 所需的内部端点参数（基址与租户请求头名）。
	ReportEndpoint reports.Endpoint
	// TagEngine 标签规则引擎，TCP 流处理器据此为识别产物打标签。
	TagEngine *tagengine.Engine
	// ApiRecognizer API 识别器，TCP 流处理器据此回填 API 归属。
	ApiRecognizer *recognizer.Recognizer
	// ApiLearner API 树学习器，批次学习任务使用。
	ApiLearner *recognizer.Learner
	// Etcd etcd 客户端，分布式 TCP 流处理器的选举与状态存储使用。
	Etcd *etcd.EtcdClient
}
