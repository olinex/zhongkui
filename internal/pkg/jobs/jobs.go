// Package jobs 定义全仓异步任务类型的唯一注册表：任务类型字面量在此声明一次，投递侧与
// 消费侧共同引用，避免两侧各自复制字面量而失配。
//
// 本包只依赖枚举注册表（pkg/enum），不 import 任何业务域，因此可被领域层、平台层与接口层
// 共同引用而不引入依赖环。任务载荷构造器仍留在各自领域包（如 notify、ai/knowledge、
// pkg/mail、network/pcap），本包只承载「有哪些任务类型」这一清单。
package jobs

import (
	// 标准库
	"sort"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// 全部任务类型常量：取值即 asynq 任务类型，投递侧与消费侧共享同一字面量。
const (
	// PcapImport PCAP 抓包文件导入任务，载荷为 network/pcap.PcapS3Object。
	PcapImport = "network:pcapimport"
	// TagEventDetect 标签事件检测任务，由游标调度器按触发间隔投递。
	TagEventDetect = "tag:event:detect"
	// TagEventSuppress 标签事件抑制评估任务，由游标调度器按触发间隔投递。
	TagEventSuppress = "tag:event:suppress"
	// TagEventCleanup 标签事件无效记录清理任务，由 cron 调度器投递。
	TagEventCleanup = "tag:event:cleanup"
	// APITreeLearn API 树批次学习任务，由游标调度器按 cron/interval 触发。
	APITreeLearn = "apitree:http:learn"
	// MailSend 系统级邮件直发任务，载荷为 pkg/mail.MailSendInput。
	MailSend = "mail:send"
	// NotifySendGroup 通用通知组发送任务，载荷为 notify.SendGroupInput。
	NotifySendGroup = "notify:send:group"
	// NotifySendTarget 通用通知单目标直投任务，载荷为 notify.SendTargetInput。
	NotifySendTarget = "notify:send:target"
	// KnowledgeParse 知识文档导入解析任务，载荷为 ai/knowledge.ParsePayload。
	KnowledgeParse = "ai:doc:parse"
	// PeriodicReportPlanDispatch 报告计划分发任务，扫描到期计划并投递 plan:run。
	PeriodicReportPlanDispatch = "periodic-report:plan:dispatch"
	// PeriodicReportPlanRun 报告计划生成任务，按触发时间点生成一份报告。
	PeriodicReportPlanRun = "periodic-report:plan:run"
	// PeriodicReportRunCleanup 报告生命周期清理任务，清理过期报告与运行记录。
	PeriodicReportRunCleanup = "periodic-report:run:cleanup"
	// FeedbackLoopEvaluate 反馈闭环周期评估任务，聚合指标生成评估快照。
	FeedbackLoopEvaluate = "feedbackloop:evaluate"
	// IdentificationTrend 识别趋势指标重算任务，按窗口补算 L2 快照的趋势字段。
	IdentificationTrend = "identification:trend"
	// IdentificationJudge 识别定性判定任务，抽样识别产物与规则配置交给对话模型打分，落 L3 快照。
	IdentificationJudge = "identification:judge"
)

// taskTypes 全部任务类型清单，是 TaskTypes 与 taskType 枚举类的唯一事实来源。
var taskTypes = []string{
	PcapImport,
	TagEventDetect,
	TagEventSuppress,
	TagEventCleanup,
	APITreeLearn,
	MailSend,
	NotifySendGroup,
	NotifySendTarget,
	KnowledgeParse,
	PeriodicReportPlanDispatch,
	PeriodicReportPlanRun,
	PeriodicReportRunCleanup,
	FeedbackLoopEvaluate,
	IdentificationTrend,
	IdentificationJudge,
}

// TaskType 是异步任务类型的具名类型：取值空间即 taskType 枚举类。
// 任务类型常量本身保持无类型字符串（asynq 投递与配置键直接使用），
// 视图层等需要类型表达的消费方经本类型声明字段，避免用裸 string 承载枚举取值。
type TaskType string

// TaskTypes 返回全部任务类型（按类型名升序），供消费侧一致性断言与枚举注册使用。
func TaskTypes() []string {
	types := make([]string, 0, len(taskTypes))
	types = append(types, taskTypes...)
	sort.Strings(types)
	return types
}

// TaskTypeValues 返回全部任务类型的具名类型切片（顺序同 TaskTypes），
// 是 taskType 枚举类与视图层字段类型的共同取值来源。
func TaskTypeValues() []TaskType {
	types := TaskTypes()
	values := make([]TaskType, len(types))
	for i, taskType := range types {
		values[i] = TaskType(taskType)
	}
	return values
}

// taskTypeEnumName 任务类型枚举类名。
// 与视图层 search.toml 的 set 引用、前端 EnumClass.taskType 保持一致。
const taskTypeEnumName = "taskType"

// init 注册 taskType 枚举类：取值空间取自本包的任务类型清单，每次读取时实时派生，
// 避免枚举清单与消费侧登记清单漂移。
func init() {
	enum.RegisterSource(taskTypeEnumName, func() []enum.Entry {
		return enum.EntriesOf(TaskTypeValues())
	})
}
