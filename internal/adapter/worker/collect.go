// Package worker 提供异步任务的消费侧编排：把各业务域的任务处理器注册进 etl 的全局注册表，
// 供 worker 进程按任务类型分发执行。本包本身不实现队列与调度——投递、消费与定时触发在
// internal/pkg/pipeline，业务逻辑在各子包；本包是二者的装配点，也是「有哪些任务可被消费」的
// 唯一清单。
//
// ## 两类执行模型
//
// 任务按其生命周期分两类，对应 etl 的两组契约：
//
//   - Handler 处理单个短期任务，执行完立即返回，适用于事件驱动的一次性工作（如解析一份文档、
//     投递一封邮件）。经 etl.HandlerRegister 以「任务类型 → 处理器」登记，由队列消费进程按
//     类型路由。
//   - Processor 是长期运行的后台协程，经 Start 启动循环、Shutdown 优雅停止，适用于分布式常驻
//     处理（如抓包 TCP 流处理）。经 etl.RegisterProcessorFactory 以「处理器名 → 工厂」登记，
//     由外部运行时按需实例化并编排生命周期，不经过队列。
//
// 两类之上是统一的 etl.Task 抽象（Type 与 Payload），使 etl 包不依赖具体队列实现；asynq.Task
// 满足该契约，故队列任务可直接被 Handler 消费。
//
// ## 注册清单
//
// 本包的 Registry 在启动期一次性完成全部登记，覆盖以下任务：
//
//   - jobs.PcapImport：PCAP 抓包文件导入的批量处理（经 BatchHandler）；
//   - `jobs.TagEventDetect` / `jobs.TagEventSuppress` / `jobs.TagEventCleanup`：标签事件检测、
//     抑制评估与无效记录清理；
//   - jobs.MailSend（mail:send）：系统级邮件直发，按系统 smtp 配置直接投递，不经数据库通知
//     渠道与目标；
//   - jobs.NotifySendGroup / jobs.NotifySendTarget：通用通知的组发送与单目标直投；
//   - jobs.KnowledgeParse（ai:doc:parse）：知识文档导入解析，拉取解密 S3 原件、抽取文本、切块
//     向量化并收敛文档状态；
//   - jobs.PeriodicReportPlanDispatch（periodic-report:plan:dispatch）/ jobs.PeriodicReportPlanRun
//     （periodic-report:plan:run）/ jobs.PeriodicReportRunCleanup（periodic-report:run:cleanup）：
//     周期性报告计划的到期扫描分发、生成与生命周期清理；
//   - jobs.FeedbackLoopEvaluate（feedbackloop:evaluate）：周期把 L1 埋点聚合为 L2 指标窗口快照；
//   - jobs.IdentificationTrend（identification:trend）：回看最近窗口的快照并重算 L2 趋势字段；
//   - jobs.IdentificationJudge（identification:judge）：抽样识别产物与规则配置做 L3 定性判定。
//
// 同时登记两个分布式 TCP 流处理器工厂（flow.ProcIpv4Tcp / flow.ProcIpv6Tcp）。任务类型常量统一
// 声明在 internal/pkg/jobs，本包只引用，保证「投递侧与消费侧」共享同一字面量。
//
// ## 配置驱动的处理函数
//
// etl.HandlerRegistry(params) 把全局注册表快照为一份 HandlerFuncs，并把 params 中命名的处理器
// 包装为「调用前向 ctx 注入该处理器的配置参数」；处理器内部经 etl.GetHandlerParam[T] 取回强类型
// 配置。由此，同一份代码可按配置文件为不同任务注入不同参数，而无需把配置烘进处理器构造。
//
// ## 批量任务与失败语义
//
// 批量任务（如 pcap 导入）由子包 handlers/base 的 BatchHandler 承载：其内核是 etl.Chain，把
// extract → transforms → buffer → loads 用原生 channel + errgroup 编排，并内置前置/后置钩子与
// OTEL 指标。任一阶段出错即取消整条流水线，但已提取的数据在缓冲冲刷后仍会被加载完成，保证
// 「已提取不丢」。消费侧另由 pipeline 在最外层挂 RecoverWithStack 中间件兜底 panic 并把带堆栈的
// 错误回写 asynq（可在任务详情查看），是「坏输入不至于让 worker 进程崩溃」的最后一道防线。
//
// ## 失败与重试
//
// 是否重试由投递侧的任务选项决定，而非消费侧：例如 jobs.KnowledgeParse 以 asynq.MaxRetry(0)
// 投递，解析失败不自动重试，由用户经「重新解析」显式重跑；处理器需在失败路径上把领域状态（如
// 文档 status）收敛为终态，避免任务既不重试又留下悬空状态。
//
// ## 设计取舍
//
// 把登记集中在一处而非散落各子包，是为了让「worker 进程能消费哪些任务」成为可审阅的单一清单：
// 新增任务必然在此处出现，遗漏与重复一目了然。处理器实现留在各业务子包，本包只做装配，故
// worker 进程的启动路径不承载业务逻辑，业务逻辑也可独立测试。任务类型常量统一由 domain/jobs
// 声明、本包引用，保证投递侧与消费侧永远不会因各自复制字面量而失配。
package worker

import (
	"context"
	"sort"

	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps"
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlers/apitree"
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlers/feedbackloop"
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlers/knowledge"
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlers/mail"
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlers/notify"
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlers/pcap"
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlers/periodicreport"
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlers/tag_event"
	"zhongkuisec.com/zhongkui/internal/adapter/worker/processors/flow"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/jobs"
)

// taskHandlerSpec 描述一个 worker 可消费的任务处理器：任务类型常量与构造方式。
// Registry 与 TaskTypes 都以此切片为唯一事实来源，新增任务只在此处登记一次。
type taskHandlerSpec struct {
	// typ 任务类型常量，投递侧与消费侧共享同一字面量
	typ string
	// newHandler 按显式依赖构造处理器；入参为 worker 启动期解析好的依赖集合
	newHandler func(deps *handlerdeps.Deps) etl.Handler
}

// taskHandlerSpecs 是 worker 可消费任务的唯一清单。
// 顺序仅影响注册顺序，TaskTypes 导出时会按类型名排序。
var taskHandlerSpecs = []taskHandlerSpec{
	// pcap 导入任务：PCAP 抓包文件导入的批量处理
	{
		typ: jobs.PcapImport,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return pcap.NewPcapBatchHandler(deps)
		},
	},
	// 标签事件检测、抑制评估与无效记录清理
	{
		typ: jobs.TagEventDetect,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return tag_event.NewEventDetectHandler(deps)
		},
	},
	{
		typ: jobs.TagEventSuppress,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return tag_event.NewEventSuppressHandler(deps)
		},
	},
	{
		typ: jobs.TagEventCleanup,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return tag_event.NewEventCleanupHandler(deps)
		},
	},
	// API 树批次学习：按小时批次加载上一批次树，追加窗口内流量后写回新批次
	{
		typ: jobs.APITreeLearn,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return apitree.NewLearnHandler(deps)
		},
	},
	// 系统级邮件直发：按系统 smtp 配置直接向指定收件人投递，不经过数据库通知渠道/目标
	{
		typ: jobs.MailSend,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return mail.NewMailSendHandler(deps)
		},
	},
	// 通用通知组发送与单目标直投
	{
		typ: jobs.NotifySendGroup,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return notify.NewSendGroupHandler(deps)
		},
	},
	{
		typ: jobs.NotifySendTarget,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return notify.NewSendTargetHandler(deps)
		},
	},
	// 知识文档导入解析：拉取解密 S3 原件、抽取文本、切块向量化并收敛状态
	{
		typ: jobs.KnowledgeParse,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return knowledge.NewParseHandler(deps)
		},
	},
	// 报告计划分发、生成与生命周期清理
	{
		typ: jobs.PeriodicReportPlanDispatch,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return periodicreport.NewDispatchHandler(deps)
		},
	},
	{
		typ: jobs.PeriodicReportPlanRun,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return periodicreport.NewRunHandler(deps)
		},
	},
	{
		typ: jobs.PeriodicReportRunCleanup,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return periodicreport.NewCleanupHandler(deps)
		},
	},
	// 周期评估：聚合反馈与识别指标生成评估快照
	{
		typ: jobs.FeedbackLoopEvaluate,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return feedbackloop.NewEvaluateHandler(deps)
		},
	},
	// 识别趋势指标重算：回看最近窗口的快照，重算变化率 / 滚动均值 / 斜率 / z 分数
	{
		typ: jobs.IdentificationTrend,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return feedbackloop.NewTrendHandler(deps)
		},
	},
	// 识别定性判定：抽样识别产物与规则配置交给对话模型打分，落 L3 定性快照
	{
		typ: jobs.IdentificationJudge,
		newHandler: func(deps *handlerdeps.Deps) etl.Handler {
			return feedbackloop.NewJudgeHandler(deps)
		},
	},
}

// Registry 注册所有 worker 处理器到任务队列与处理器框架。
// 任务处理器按 taskHandlerSpecs 逐项登记；另注册分布式 TCP 流处理器工厂（IPv4 和 IPv6），
// 后者由外部运行时按需实例化，不经过队列。
func Registry(ctx context.Context, deps *handlerdeps.Deps) {
	for _, spec := range taskHandlerSpecs {
		etl.HandlerRegister(spec.typ, spec.newHandler(deps))
	}

	// 注册分布式 TCP 流处理器
	etl.RegisterProcessorFactory(flow.ProcIpv4Tcp, flow.NewIPv4PacketProcessorFactory(deps))
	etl.RegisterProcessorFactory(flow.ProcIpv6Tcp, flow.NewIPv6PacketProcessorFactory(deps))
}

// TaskTypes 返回 worker 已注册的全部任务类型（按类型名升序）。
// 与 Registry 共用 taskHandlerSpecs，故导出清单即实际登记清单；
// 供管理端「已注册任务类型」视图展示。
func TaskTypes() []string {
	types := make([]string, 0, len(taskHandlerSpecs))
	for _, spec := range taskHandlerSpecs {
		types = append(types, spec.typ)
	}
	sort.Strings(types)
	return types
}
