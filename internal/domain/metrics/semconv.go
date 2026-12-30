package metrics

import (
	"go.opentelemetry.io/otel/attribute"
)

// Stage 是识别阶段标识：一次识别链路中的环节，用于把耗时、错误与滞后量定位到具体阶段。
// 取值空间固定，注册为枚举类 identificationStage（见 enum.go）。
type Stage string

// 识别阶段常量（枚举类 identificationStage）。
const (
	// StageRecognize 单次识别推理阶段。
	StageRecognize Stage = "recognize"
	// StageDetect 风险规则检测阶段。
	StageDetect Stage = "detect"
	// StageLearn 快照学习阶段。
	StageLearn Stage = "learn"
	// StageRefresh 快照刷新阶段。
	StageRefresh Stage = "refresh"
	// StageFeedback 反馈采集阶段（人工或自动复核结论入库）。
	StageFeedback Stage = "feedback"
	// StageEvaluate 周期评估阶段。
	StageEvaluate Stage = "evaluate"
)

// Outcome 是识别结果标识：受检单元的结论，用于计算命中率与错误率（E = H + M + X）。
// 取值空间固定，注册为枚举类 identificationOutcome（见 enum.go）。
type Outcome string

// 识别结果常量（枚举类 identificationOutcome）。
const (
	// OutcomeHit 识别命中。
	OutcomeHit Outcome = "hit"
	// OutcomeMiss 识别未命中（漏判候选来源）。
	OutcomeMiss Outcome = "miss"
	// OutcomeError 识别过程出错。
	OutcomeError Outcome = "error"
	// OutcomeSkip 因条件不满足而跳过识别（不计入受检单元）。
	OutcomeSkip Outcome = "skip"
)

// SkipReason 是识别跳过原因标识：受检单元未参与评估的原因，用于把 skips 与 evaluations 分开解读。
// 取值空间固定，按 zk.reason 属性输出。
type SkipReason string

// 跳过原因常量。
const (
	// SkipNoRules 无可用规则组，未进入求值。
	SkipNoRules SkipReason = "no_rules"
	// SkipNoSnapshot 无可用快照，未进入匹配。
	SkipNoSnapshot SkipReason = "no_snapshot"
	// SkipNoStatusCode 流量缺响应状态码，无法参与状态码层匹配。
	SkipNoStatusCode SkipReason = "no_status_code"
	// SkipInvalidCondition 规则条件表达式非法，无法翻译为查询谓词。
	SkipInvalidCondition SkipReason = "invalid_condition"
	// SkipInvalidThreshold 规则条件阈值非正，无法判定命中。
	SkipInvalidThreshold SkipReason = "invalid_threshold"
	// SkipDisabled 受检对象未启用。
	SkipDisabled SkipReason = "disabled"
)

// 识别类指标属性键：全部埋点经本包记录，属性键在此唯一声明，业务包不得就地定义同名键。
const (
	// tenantAttributeKey 是数据点上的租户属性键，缺省归为平台级空租户。
	tenantAttributeKey = attribute.Key("zk.tenant")
	// AttributeTenant 指标归属租户，空串表示平台级；与接收端提取的租户键同源。
	AttributeTenant = tenantAttributeKey
	// AttributeDomain 识别域，取值见 models.IdentificationDomain*。
	AttributeDomain = attribute.Key("zk.domain")
	// AttributeStage 识别阶段，取值来自枚举类 identificationStage。
	AttributeStage = attribute.Key("zk.stage")
	// AttributeOutcome 识别结果，取值来自枚举类 identificationOutcome。
	AttributeOutcome = attribute.Key("zk.outcome")
	// AttributeReason 跳过原因，取值来自 SkipReason 常量。
	AttributeReason = attribute.Key("zk.reason")
	// AttributeModel 识别目标的模型键（枚举类 modelKey 的 value，完整类型键）。
	AttributeModel = attribute.Key("zk.model")
	// AttributeProtocol 识别目标协议，取值来自枚举类 apiProtocol（models.Protocol）。
	AttributeProtocol = attribute.Key("zk.protocol")
	// AttributeRuleID 规则标识（标签规则或标签事件规则）。
	AttributeRuleID = attribute.Key("zk.rule.id")
	// AttributeRuleName 规则名称。
	AttributeRuleName = attribute.Key("zk.rule.name")
	// AttributeFeedback 反馈判定，取值见 models.IdentificationVerdict*。
	AttributeFeedback = attribute.Key("zk.feedback")
	// AttributeService 进程角色或服务名（web / worker / grpc / capture）。
	AttributeService = attribute.Key("zk.service")
	// AttributeAPIBatch API 快照批次号。
	AttributeAPIBatch = attribute.Key("zk.api.batch")
	// AttributeAPIID API 元信息标识（命中 API 的唯一标识）。
	AttributeAPIID = attribute.Key("zk.api.id")
	// AttributeErrorType 错误类型（错误分类字符串）。
	AttributeErrorType = attribute.Key("zk.error.type")
)
