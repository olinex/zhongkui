// Package models 汇总平台模型层的全部枚举类型、取值常量、取值序列、解析 helper 与枚举类注册。
//
// models 各子包（core / api / tag / network / ai）不再就地声明或注册枚举：枚举类型、取值常量、
// 按条目顺序组织的取值序列、解析/校验 helper 与 enum.Register 调用全部集中在本文件，子包模型
// 只以 models.<类型> 引用枚举类型。这样枚举的「类型与取值空间」只有一处定义，枚举类也只有一处
// 注册点，避免同一取值在多层重复声明，或因引用他包取值而发生子包之间的横向依赖。
package models

import (
	// 标准库
	"database/sql/driver"
	"fmt"
	"strings"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// ModelKey 是平台模型的类型键枚举：取值为 internal/models 各子包数据库结构体（以 TableName()
// 为判据）的完整类型键（pkgpath.TypeName）。
//
// 模型键分两个层次，勿混用：
//   - 全局 ModelKey（本类型）：回答「这是哪个模型」，取值空间是全部数据库结构体，注册为枚举类
//     modelKey；它只作全项目统一词汇与子集类型的转换基准，不作为任何模型列的列类型。
//   - 业务子集（TaggableModelKey / IdentificationRelatedModelKey 等具名类型）：回答「此处允许
//     哪些模型」，由消费方按业务需要声明，并各自注册枚举类（如 tagRuleModel /
//     identificationRelatedModel）。模型列一律使用子集类型，避免只接受子集的列被写入任意模型。
//
// 全部取值集中声明在本文件：models 根包不能 import 各子包（子包均 import models），字面量
// 与真实类型键的一致性由 internal/models/model_key_test.go 的守卫测试强制。
type ModelKey string

// 全局模型键常量：按子包分组（core、api、tag、network、ai），组内按既定登记顺序排列，
// 新增模型在所属子包分组内按登记顺序追加。
// 常量名一律为「ModelKey + 结构体类型名」，供守卫测试机械校验。
const (
	// ./core
	ModelKeyAccessKey                  ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.AccessKey"
	ModelKeyAccessKeyTenant            ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.AccessKeyTenant"
	ModelKeyCapturer                   ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.Capturer"
	ModelKeyConfigChangeEvent          ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.ConfigChangeEvent"
	ModelKeyDatasource                 ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.Datasource"
	ModelKeyGroup                      ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.Group"
	ModelKeyGroupRole                  ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.GroupRole"
	ModelKeyIdentificationFeedback     ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.IdentificationFeedback"
	ModelKeyIdentificationMetricRollup ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.IdentificationMetricRollup"
	ModelKeyTenant                     ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.Tenant"
	ModelKeyTenantInvitation           ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.TenantInvitation"
	ModelKeyNotificationChannel        ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.NotificationChannel"
	ModelKeyNotificationGroup          ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.NotificationGroup"
	ModelKeyNotificationGroupTarget    ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.NotificationGroupTarget"
	ModelKeyNotificationRecord         ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.NotificationRecord"
	ModelKeyNotificationTarget         ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.NotificationTarget"
	ModelKeyNotificationTemplate       ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.NotificationTemplate"
	ModelKeyRbacPolicy                 ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.RbacPolicy"
	ModelKeyRbacPolicyTemplate         ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.RbacPolicyTemplate"
	ModelKeyRole                       ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.Role"
	ModelKeyRolePermission             ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.RolePermission"
	ModelKeyUser                       ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.User"
	ModelKeyUserAvatar                 ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.UserAvatar"
	ModelKeyUserPasswordReset          ModelKey = "zhongkuisec.com/zhongkui/internal/models/core.UserPasswordReset"

	// ./api
	ModelKeyHttpApiMeta            ModelKey = "zhongkuisec.com/zhongkui/internal/models/api.HttpApiMeta"
	ModelKeyHttpApiNode            ModelKey = "zhongkuisec.com/zhongkui/internal/models/api.HttpApiNode"
	ModelKeyHttpApiMetaHead        ModelKey = "zhongkuisec.com/zhongkui/internal/models/api.HttpApiMetaHead"
	ModelKeyHttpApiNodeHead        ModelKey = "zhongkuisec.com/zhongkui/internal/models/api.HttpApiNodeHead"
	ModelKeyHttpApiMetaHeadStaging ModelKey = "zhongkuisec.com/zhongkui/internal/models/api.HttpApiMetaHeadStaging"
	ModelKeyHttpApiNodeHeadStaging ModelKey = "zhongkuisec.com/zhongkui/internal/models/api.HttpApiNodeHeadStaging"

	// ./tag
	ModelKeyTagEventCondition   ModelKey = "zhongkuisec.com/zhongkui/internal/models/tag.TagEventCondition"
	ModelKeyTagEventRecord      ModelKey = "zhongkuisec.com/zhongkui/internal/models/tag.TagEventRecord"
	ModelKeyTagEventRecordHit   ModelKey = "zhongkuisec.com/zhongkui/internal/models/tag.TagEventRecordHit"
	ModelKeyTagEventRule        ModelKey = "zhongkuisec.com/zhongkui/internal/models/tag.TagEventRule"
	ModelKeyTagEventRuleVersion ModelKey = "zhongkuisec.com/zhongkui/internal/models/tag.TagEventRuleVersion"
	ModelKeyTagRule             ModelKey = "zhongkuisec.com/zhongkui/internal/models/tag.TagRule"
	ModelKeyTagRuleSample       ModelKey = "zhongkuisec.com/zhongkui/internal/models/tag.TagRuleSample"
	ModelKeyTagRuleVersion      ModelKey = "zhongkuisec.com/zhongkui/internal/models/tag.TagRuleVersion"
	ModelKeyTagSumming          ModelKey = "zhongkuisec.com/zhongkui/internal/models/tag.TagSumming"
	ModelKeyDimensionSumming    ModelKey = "zhongkuisec.com/zhongkui/internal/models/tag.DimensionSumming"

	// ./network
	ModelKeyHttpTransport   ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.HttpTransport"
	ModelKeyHttp2Transport  ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.Http2Transport"
	ModelKeyNetworkStack    ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.NetworkStack"
	ModelKeyPacketEthernet  ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketEthernet"
	ModelKeyPacketLinuxSLL  ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketLinuxSLL"
	ModelKeyPacketLinuxSLL2 ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketLinuxSLL2"
	ModelKeyPacketPPP       ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketPPP"
	ModelKeyPacketDot11     ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketDot11"
	ModelKeyPacketIPv4      ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketIPv4"
	ModelKeyPacketIPv4TCP   ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketIPv4TCP"
	ModelKeyPacketIPv4UDP   ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketIPv4UDP"
	ModelKeyPacketIPv6      ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketIPv6"
	ModelKeyPacketIPv6TCP   ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketIPv6TCP"
	ModelKeyPacketIPv6UDP   ModelKey = "zhongkuisec.com/zhongkui/internal/models/network.PacketIPv6UDP"

	// ./metrics
	ModelKeyMetricPoint ModelKey = "zhongkuisec.com/zhongkui/internal/models/metrics.MetricPoint"

	// ./ai
	ModelKeyAgentCheckpoint         ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.AgentCheckpoint"
	ModelKeyAgentInteraction        ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.AgentInteraction"
	ModelKeyAgentMemory             ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.AgentMemory"
	ModelKeyAgentMessage            ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.AgentMessage"
	ModelKeyAgentParam              ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.AgentParam"
	ModelKeyAgentRun                ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.AgentRun"
	ModelKeyAgentSession            ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.AgentSession"
	ModelKeyAgentSessionCompaction  ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.AgentSessionCompaction"
	ModelKeyAgentSkill              ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.AgentSkill"
	ModelKeyKnowledgeChunk          ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.KnowledgeChunk"
	ModelKeyKnowledgeDocument       ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.KnowledgeDocument"
	ModelKeyLlmBinding              ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.LlmBinding"
	ModelKeyLlmModel                ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.LlmModel"
	ModelKeyLlmTool                 ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.LlmTool"
	ModelKeyLlmToolTenantBlacklist  ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.LlmToolTenantBlacklist"
	ModelKeyMcpServer               ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.McpServer"
	ModelKeyPeriodicReportPlan      ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.PeriodicReportPlan"
	ModelKeyPeriodicReportPlanWatch ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.PeriodicReportPlanWatch"
	ModelKeyPeriodicReportRun       ModelKey = "zhongkuisec.com/zhongkui/internal/models/ai.PeriodicReportRun"
)

// TaggableModelKey 是可打标模型键：ModelKey 的子集，成员须与 tagengine 目标模型注册表
// （枚举类 tagRuleModel 的条目来源）一致，一致性由守卫测试强制。
// 标签规则 / 标签事件规则 / 标签聚合等「可打标模型」列一律使用本类型。
type TaggableModelKey ModelKey

// 可打标模型键常量（由全局模型键转换而来，字面量只在全局常量出现一次）。
const (
	// TaggableModelKeyHttpTransport 明文 HTTP/1.x 传输模型（network.HttpTransport）。
	TaggableModelKeyHttpTransport TaggableModelKey = TaggableModelKey(ModelKeyHttpTransport)
	// TaggableModelKeyHttp2Transport 明文 HTTP/2 传输模型（network.Http2Transport）。
	TaggableModelKeyHttp2Transport TaggableModelKey = TaggableModelKey(ModelKeyHttp2Transport)
)

// IdentificationRelatedModelKey 是识别反馈「相关主体记录」的模型键：识别结果所在数据记录的模型。
// 标签域为传输记录模型，风险域为标签事件记录模型（tag.TagEventRecord），注册为枚举类
// identificationRelatedModel；它不等同于可打标模型子集（标签事件记录不可打标）。
type IdentificationRelatedModelKey ModelKey

// 识别反馈相关主体记录模型键常量（由全局模型键转换而来）。none 表示该域的主体不按模型区分。
const (
	// IdentificationRelatedModelKeyNone 不按模型区分：相关主体记录不由某个模型类型限定。
	IdentificationRelatedModelKeyNone IdentificationRelatedModelKey = "none"
	// IdentificationRelatedModelKeyHttpTransport 明文 HTTP/1.x 传输记录（network.HttpTransport）。
	IdentificationRelatedModelKeyHttpTransport IdentificationRelatedModelKey = IdentificationRelatedModelKey(ModelKeyHttpTransport)
	// IdentificationRelatedModelKeyHttp2Transport 明文 HTTP/2 传输记录（network.Http2Transport）。
	IdentificationRelatedModelKeyHttp2Transport IdentificationRelatedModelKey = IdentificationRelatedModelKey(ModelKeyHttp2Transport)
	// IdentificationRelatedModelKeyTagEventRecord 标签事件记录（tag.TagEventRecord），风险域的相关主体。
	IdentificationRelatedModelKeyTagEventRecord IdentificationRelatedModelKey = IdentificationRelatedModelKey(ModelKeyTagEventRecord)
)

// IdentificationTargetModelKey 是识别反馈「目标主体」的模型键：被评估的规则或元信息的实体模型。
// 标签域为标签规则（tag.TagRule）、风险域为标签事件规则（tag.TagEventRule）、API 域为
// API 元信息（api.HttpApiMeta），注册为枚举类 identificationTargetModel。
// 它不等同于可打标模型子集：目标主体是规则 / 元信息本身，而不是规则作用的数据模型。
type IdentificationTargetModelKey ModelKey

// 识别反馈目标主体模型键常量（由全局模型键转换而来）。none 表示该域的主体不按模型区分。
const (
	// IdentificationTargetModelKeyNone 不按模型区分：目标主体不由某个模型类型限定。
	IdentificationTargetModelKeyNone IdentificationTargetModelKey = "none"
	// IdentificationTargetModelKeyTagRule 标签规则（tag.TagRule），标签域的目标主体。
	IdentificationTargetModelKeyTagRule IdentificationTargetModelKey = IdentificationTargetModelKey(ModelKeyTagRule)
	// IdentificationTargetModelKeyTagEventRule 标签事件规则（tag.TagEventRule），风险域的目标主体。
	IdentificationTargetModelKeyTagEventRule IdentificationTargetModelKey = IdentificationTargetModelKey(ModelKeyTagEventRule)
	// IdentificationTargetModelKeyHttpApiMeta API 元信息（api.HttpApiMeta），API 域的目标主体。
	IdentificationTargetModelKeyHttpApiMeta IdentificationTargetModelKey = IdentificationTargetModelKey(ModelKeyHttpApiMeta)
)

// DisplayKey 返回模型类型键的短展示键（camelCase），作为模型键枚举类的条目 Key（i18n 定位依据）。
// 取类型键（pkgpath.TypeName）末段并将首字母转小写（如 …HttpTransport → httpTransport）；
// 对已是短键的输入幂等（不含 `.` 时回退原串再转小驼峰），因此可安全处理完整类型键 / 短键两种入参。
// 与前端 modelTypeKeyToI18nKey 保持同一推导规则，前后端单源一致。
func DisplayKey(key ModelKey) string {
	typeKey := string(key)
	last := typeKey
	if i := strings.LastIndexByte(typeKey, '.'); i >= 0 {
		last = typeKey[i+1:]
	}
	if last == "" {
		return ""
	}
	return strings.ToLower(last[:1]) + last[1:]
}

// modelKeyEnumEntries 把模型键子集的取值序列转为枚举条目：Key 取短展示键（i18n 定位依据），
// Value 取完整类型键（数据库存储值）。
func modelKeyEnumEntries[T ~string](keys []T) []enum.Entry {
	entries := make([]enum.Entry, len(keys))
	for i, key := range keys {
		entries[i] = enum.Entry{Key: DisplayKey(ModelKey(key)), Value: string(key)}
	}
	return entries
}

// TenantStatus 是租户生命周期状态的取值类型（tenant_status 列与缓存状态）。
type TenantStatus string

// 租户生命周期状态取值（枚举类 tenantStatus，由 core 包注册）。
//
// 只登记 active / suspended 两态：归档与保留期属运营策略（需先定回收规则），不预置空状态。
// 值域不允许为空：写入侧由 DB 列的非空约束与默认值保证，读取侧统一经 normalizeTenantStatus
// 归一（空值按缺省值 active 处理），因此调用方拿到的状态一定是合法取值之一。
const (
	// TenantStatusActive 正常可用，请求放行（缺省值）。
	TenantStatusActive TenantStatus = "active"
	// TenantStatusSuspended 已暂停：HTTP 管理端请求在鉴权前被拒绝（gRPC 采集链路与
	// 后台处理不受影响，语义边界见 AGENTS.md「暂停只停管理端，不停采集」）。
	TenantStatusSuspended TenantStatus = "suspended"
)

// NotificationEvent 是通知事件类型的取值类型（notification_records.event_type 与
// notification_templates.event 列）；取值空间由事件模板注册表（internal/domain/notify）维护。
type NotificationEvent string

// EventTypeTagEventRecord 标签事件记录类型，用于 NotificationRecord.EventType 标记事件 ID 指向的事件类型
const EventTypeTagEventRecord NotificationEvent = "tag_event_record"

// NotificationSource 是通知模板来源的取值类型（notification_templates.source 列）。
type NotificationSource string

// 通知模板来源常量，标记 NotificationTemplate 行的来源：内置默认模板或用户覆盖模板。
const (
	// TemplateSourceDefault 内置默认模板，由事件模板注册表（internal/domain/notify/template.go）种子生成
	TemplateSourceDefault NotificationSource = "default"
	// TemplateSourceOverride 用户覆盖模板，覆盖同一（event, channel_type, language）组合的默认模板
	TemplateSourceOverride NotificationSource = "override"
)

// NotificationRecordStatus 是通知发送状态的取值类型（notification_records.status 列）。
type NotificationRecordStatus string

// 通知记录状态常量，定义通知发送的三态状态机：
//   - RecordStatusPending: 通知记录已创建，等待渠道发送
//   - RecordStatusSuccess: 通知已由渠道成功发送
//   - RecordStatusFailed:  通知发送失败，错误信息记录在 NotificationRecord.Error
const (
	RecordStatusPending NotificationRecordStatus = "pending"
	RecordStatusSuccess NotificationRecordStatus = "success"
	RecordStatusFailed  NotificationRecordStatus = "failed"
)

// IdentificationDomain 是识别域取值：标签识别、风险规则识别与 API 识别。
type IdentificationDomain string

// 识别域常量。
const (
	// IdentificationDomainTag 标签识别域。
	IdentificationDomainTag IdentificationDomain = "tag"
	// IdentificationDomainRisk 风险规则识别域。
	IdentificationDomainRisk IdentificationDomain = "risk"
	// IdentificationDomainAPI API 识别域。
	IdentificationDomainAPI IdentificationDomain = "api"
)

// IdentificationVerdict 是反馈判定取值：正确与误判。
type IdentificationVerdict string

// 反馈判定常量。
const (
	// IdentificationVerdictCorrect 识别结果正确。
	IdentificationVerdictCorrect IdentificationVerdict = "correct"
	// IdentificationVerdictWrong 识别结果误判。
	IdentificationVerdictWrong IdentificationVerdict = "wrong"
)

// IdentificationFeedbackSource 是反馈来源取值：人工复核与自动判定。
type IdentificationFeedbackSource string

// 反馈来源常量。
const (
	// IdentificationFeedbackSourceManual 人工提交的复核结论。
	IdentificationFeedbackSourceManual IdentificationFeedbackSource = "manual"
	// IdentificationFeedbackSourceAuto 自动判定生成的复核结论。
	IdentificationFeedbackSourceAuto IdentificationFeedbackSource = "auto"
)

// IdentificationMetricLayer 是指标快照的分层取值类型（identification_metric_rollups.layer）。
type IdentificationMetricLayer string

// 指标分层常量。
const (
	// IdentificationMetricLayerBase L1 基础层：代码计数与实时计算的基础指标。
	IdentificationMetricLayerBase IdentificationMetricLayer = "base"
	// IdentificationMetricLayerTrend L2 趋势层：按窗口聚合与趋势计算出的指标。
	IdentificationMetricLayerTrend IdentificationMetricLayer = "trend"
	// IdentificationMetricLayerQualitative L3 定性层：LLM as judge 抽样评审出的定性指标。
	IdentificationMetricLayerQualitative IdentificationMetricLayer = "qualitative"
)

// IdentificationMetricRollupStatus 是指标快照状态取值类型（identification_metric_rollups.status）。
type IdentificationMetricRollupStatus string

// 指标快照状态常量。
const (
	// IdentificationMetricRollupStatusOK 可解读：样本量达到门槛且分母非零。
	IdentificationMetricRollupStatusOK IdentificationMetricRollupStatus = "ok"
	// IdentificationMetricRollupStatusInsufficient 样本不足或分母为零：只展示不解读。
	IdentificationMetricRollupStatusInsufficient IdentificationMetricRollupStatus = "insufficient_data"
	// IdentificationMetricRollupStatusUnavailable 无数据源：指标本身缺失。
	IdentificationMetricRollupStatusUnavailable IdentificationMetricRollupStatus = "unavailable"
)

// IdentificationMetricKey 是指标快照的指标键取值类型（identification_metric_rollups.metric_key）。
// 取值空间由 internal/domain/metrics 的指标注册表维护并注册为枚举类 identificationMetricKey；
// 本包只提供列类型，不重复声明取值常量，避免与注册表漂移。
type IdentificationMetricKey string

// Protocol 是 API 协议标识的取值类型（http_api_meta.protocol 与 h1/h2 两条采集链路）。
type Protocol string

// 协议标识常量，取值即 ClickHouse protocol 列的存储值。
const (
	// ProtocolHTTP1 明文 HTTP/1.x 流量的协议标识。
	ProtocolHTTP1 Protocol = "http1"
	// ProtocolHTTP2 明文 HTTP/2 流量的协议标识。
	ProtocolHTTP2 Protocol = "http2"
)

// Dimension 标签维度类型：tag_summings.dimension 的存储值。
// 维度取值为可打标目标模型的字段标识（camelCase，与 ClickHouse 物化视图展开列一致）。
type Dimension string

// 标签维度常量。
const (
	// DimensionAPI 以 API 元信息作为标签聚合维度；维度值为「请求方法 + 空格 + API 路径模板」。
	DimensionAPI Dimension = "api"
	// DimensionClientID 客户端标识维度；维度值取自流量的 client_id 列（身份规则提取值或 anonymous）。
	DimensionClientID Dimension = "clientId"
	// DimensionFPTcpClientSig 客户端 TCP 被动指纹签名维度。
	DimensionFPTcpClientSig Dimension = "fpTcpClientSig"
	// DimensionFPTcpServerSig 服务端 TCP 被动指纹签名维度。
	DimensionFPTcpServerSig Dimension = "fpTcpServerSig"
	// DimensionUserID 用户标识维度；维度值取自流量的 user_id 列（身份规则提取值或 anonymous）。
	DimensionUserID Dimension = "userId"
)

// TagRuleKind 是标签规则类别的取值类型（tag_rules.kind 列）：普通标签规则与两类身份提取规则。
// 三类规则共用 data.zki 包路径与语法校验，但契约输出规则名不同：tag 产出 tags，两类身份规则产出
// identity。kind 创建后不可变，身份规则在 (租户, 模型, kind) 内至多一条。
type TagRuleKind string

// 标签规则类别常量。
const (
	// TagRuleKindTag 普通标签规则：契约产出 tags 集合，命中结果写入流量标签。
	TagRuleKindTag TagRuleKind = "tag"
	// TagRuleKindClientIdentity 客户端标识规则：契约产出 identity 值，写入流量 client_id 列。
	TagRuleKindClientIdentity TagRuleKind = "client_identity"
	// TagRuleKindUserIdentity 用户标识规则：契约产出 identity 值，写入流量 user_id 列。
	TagRuleKindUserIdentity TagRuleKind = "user_identity"
)

// AlertStatus 是标签事件状态的取值类型（tag_event_records.status 列）。
type AlertStatus string

// 标签事件状态常量，定义事件的四态状态机：
//   - EventStatusPending:    事件已创建，处于待处理状态，尚未进入告警或抑制判定
//   - EventStatusAlerting:   事件处于告警状态，已触发告警通知
//   - EventStatusSuppressed: 事件被抑制（从未发送通知），同一事件键在抑制窗口内不重复告警
//   - EventStatusClosed:     事件已关闭，不再参与告警与抑制流程；已通知过的告警
//
// 状态流转方向为
//   - pending -> alerting
//   - pending -> suppressed（从未通知，无效数据，可被定期清理）
//   - alerting -> closed（手动关闭或自动关闭，已通知过的告警历史，予以保留）
const (
	EventStatusPending    AlertStatus = "pending"
	EventStatusAlerting   AlertStatus = "alerting"
	EventStatusSuppressed AlertStatus = "suppressed"
	EventStatusClosed     AlertStatus = "closed"
)

// HTTPMethod 是 HTTP 请求方法的取值类型（HttpRequestBody.Method 字段）。
type HTTPMethod string

// HTTP 请求方法常量。
const (
	// HTTPMethodGet GET 方法
	HTTPMethodGet HTTPMethod = "GET"
	// HTTPMethodPost POST 方法
	HTTPMethodPost HTTPMethod = "POST"
	// HTTPMethodPut PUT 方法
	HTTPMethodPut HTTPMethod = "PUT"
	// HTTPMethodDelete DELETE 方法
	HTTPMethodDelete HTTPMethod = "DELETE"
	// HTTPMethodPatch PATCH 方法
	HTTPMethodPatch HTTPMethod = "PATCH"
	// HTTPMethodHead HEAD 方法
	HTTPMethodHead HTTPMethod = "HEAD"
	// HTTPMethodOptions OPTIONS 方法
	HTTPMethodOptions HTTPMethod = "OPTIONS"
	// HTTPMethodTrace TRACE 方法
	HTTPMethodTrace HTTPMethod = "TRACE"
	// HTTPMethodConnect CONNECT 方法
	HTTPMethodConnect HTTPMethod = "CONNECT"
)

// DeviceCategory 是 HTTP 指纹推导的设备类别取值类型（HttpFingerprint.DeviceGuess 字段）。
type DeviceCategory string

// 设备类别常量。
const (
	// DeviceCategoryMobile 移动设备（客户端 OS 含移动平台关键词）
	DeviceCategoryMobile DeviceCategory = "mobile"
	// DeviceCategoryDesktop 桌面端（识别出浏览器）
	DeviceCategoryDesktop DeviceCategory = "desktop"
	// DeviceCategoryServer 服务端（识别出服务端软件）
	DeviceCategoryServer DeviceCategory = "server"
	// DeviceCategoryIoT 物联网 / 非浏览器客户端（无浏览器且无客户端 OS 指纹）
	DeviceCategoryIoT DeviceCategory = "iot"
	// DeviceCategoryUnknown 未知（兜底取值，不承载「未设置」语义）
	DeviceCategoryUnknown DeviceCategory = "unknown"
)

// HTTPVersion 是 HTTP 协议版本的取值类型（HttpBase.HttpVersion 字段）。
type HTTPVersion string

// HTTP 协议版本常量。
const (
	// HTTPVersion10 HTTP/1.0 版本
	HTTPVersion10 HTTPVersion = "HTTP/1.0"
	// HTTPVersion11 HTTP/1.1 版本
	HTTPVersion11 HTTPVersion = "HTTP/1.1"
	// HTTPVersion2 HTTP/2 版本
	HTTPVersion2 HTTPVersion = "HTTP/2"
	// HTTPVersion3 HTTP/3 版本
	HTTPVersion3 HTTPVersion = "HTTP/3"
)

// DecodeKind 表示层解码器对解析流程的推进方式
// 编排器根据该值决定继续解析下一层、递归解析内层数据包或终止解析；
// 该类型注册为枚举类 decodeKind（由 network 包注册），取值空间为 continue / recurse / stop
type DecodeKind string

// 层解码器的解析推进方式
const (
	// DecodeContinue 表示当前层解析完成后继续解析下一层
	DecodeContinue DecodeKind = "continue"
	// DecodeRecurse 表示当前层是封装协议，需要递归解析内层数据包
	DecodeRecurse DecodeKind = "recurse"
	// DecodeStop 表示解析在当前层终止，不再解析后续层
	DecodeStop DecodeKind = "stop"
)

// LayerLevel 表示网络协议栈的层次级别
// 使用OSI模型中的层级定义，但跳过了表示层和会话层（第5-6层）
type LayerLevel uint8

// 网络协议栈层级常量。
const (
	// LayerLevelDecodeFailure 表示解码失败协议层（OSI第0层）
	LayerLevelDecodeFailure LayerLevel = 0

	// LayerLevelLink 表示链路层（OSI第2层）
	LayerLevelLink LayerLevel = 2

	// LayerLevelNetwork 表示网络层（OSI第3层）
	LayerLevelNetwork LayerLevel = 3

	// LayerLevelTransport 表示传输层（OSI第4层）
	LayerLevelTransport LayerLevel = 4

	// LayerLevelApplication 表示应用层（OSI第7层）
	LayerLevelApplication LayerLevel = 7
)

// Next 返回下一个协议层级别
// 根据OSI模型，链路层(2) -> 网络层(3) -> 传输层(4) -> 应用层(7)
// 注意：跳过了表示层(5)和会话层(6)
func (l LayerLevel) Next() LayerLevel {
	if l == LayerLevelApplication {
		panic("application layer next level is not defined")
	}
	if l == LayerLevelTransport {
		return LayerLevel(l + 3)
	}
	return LayerLevel(l + 1)
}

// KnowledgeDocStatus 是知识文档的处理状态标识：文档从导入到可被检索的流转状态。
type KnowledgeDocStatus string

// 知识文档处理状态常量。
const (
	// KnowledgeDocStatusPending 待处理（已入库，尚未开始解析）
	KnowledgeDocStatusPending KnowledgeDocStatus = "pending"
	// KnowledgeDocStatusParsing 解析中
	KnowledgeDocStatusParsing KnowledgeDocStatus = "parsing"
	// KnowledgeDocStatusReady 就绪（解析完成，可被检索）
	KnowledgeDocStatusReady KnowledgeDocStatus = "ready"
	// KnowledgeDocStatusFailed 解析失败（失败原因见 ParseError）
	KnowledgeDocStatusFailed KnowledgeDocStatus = "failed"
)

// AgentKind 是 Agent 类型的标识：通用对话（general）、知识检索/知识库运营（knowledge）与
// Rego 规则生成（rego）。会话与长期记忆均按「租户 + AgentKind」归属与隔离，取值与
// agent_sessions.agent_kind、agent_memories.agent_kind 列的取值一致。
type AgentKind string

// Agent 类型常量。
const (
	// AgentKindGeneral 通用对话 Agent（不绑定知识库运营与 Rego 规则生成场景，纯 Markdown 回答）
	AgentKindGeneral AgentKind = "general"
	// AgentKindKnowledge 知识检索/知识库运营 Agent
	AgentKindKnowledge AgentKind = "knowledge"
	// AgentKindRego Rego 规则生成 Agent
	AgentKindRego AgentKind = "rego"
)

// AgentRunStatus 是 Agent 运行现场状态的标识：待恢复（pending）与已消费（consumed），取值与
// agent_runs.status 列的取值一致。运行现场在命中客户端工具时挂起并落库，处于 pending 的现场
// 可被恢复（现场不设过期，只要会话未删除即可恢复）。
type AgentRunStatus string

// 运行现场状态常量。
const (
	// AgentRunStatusPending 待恢复：运行已挂起、等待前端回传审批决定与执行结果
	AgentRunStatusPending AgentRunStatus = "pending"
	// AgentRunStatusConsumed 已消费：运行现场已被成功恢复，不可再次恢复
	AgentRunStatusConsumed AgentRunStatus = "consumed"
)

// AgentRunPhase 是 Agent 回合生命周期阶段的标识：无阶段（none）、运行中（running）、已完成
// （done）、失败（failed）、已取消（cancelled）与挂起待审批（suspended），取值与
// agent_messages.phase 列的取值一致。与运行现场状态 AgentRunStatus 是不同概念：AgentRunStatus
// 描述 agent_runs 中「待恢复现场」的消费状态，AgentRunPhase 描述一次回合的生命周期阶段。
type AgentRunPhase string

// 运行生命周期阶段常量。
const (
	// AgentRunPhaseNone 无阶段：会话尚无助手回合，或该消息不承载回合阶段（用户消息、工具消息、
	// 尚未终结的阶段性落库行）。该语义由显式成员表达，不再以空串兼作「无值」。
	AgentRunPhaseNone AgentRunPhase = "none"
	// AgentRunPhaseRunning 运行中：图循环正在执行
	AgentRunPhaseRunning AgentRunPhase = "running"
	// AgentRunPhaseDone 已完成：图循环正常结束
	AgentRunPhaseDone AgentRunPhase = "done"
	// AgentRunPhaseFailed 失败：图循环以错误结束
	AgentRunPhaseFailed AgentRunPhase = "failed"
	// AgentRunPhaseCancelled 已取消：被显式停止或退订宽限到点自动取消
	AgentRunPhaseCancelled AgentRunPhase = "cancelled"
	// AgentRunPhaseSuspended 挂起待审批：命中客户端工具，等待前端回传审批与执行结果
	AgentRunPhaseSuspended AgentRunPhase = "suspended"
)

// AgentAction 是 AI 助手动作标识：既用于客户端提交的动作接口（审批 / 问卷 / 发送等），也用于
// 服务端把动作映射为续跑目标与前端按钮。取值不承载「未设置」语义，空串一律非法。
type AgentAction string

// 助手动作常量：服务端与 Web 客户端共用同一取值空间，前端按钮据生成常量而非手写字面量。
const (
	// AgentActionApprovalDecide 提交审批决定（approve / reject）。
	AgentActionApprovalDecide AgentAction = "approval.decide"
	// AgentActionQuestionnaireSubmit 提交问卷作答。
	AgentActionQuestionnaireSubmit AgentAction = "questionnaire.submit"
	// AgentActionChatSend 发送一条新提问（统一走 /chat，不接受经动作接口发送）。
	AgentActionChatSend AgentAction = "chat.send"
	// AgentActionMessageCopy 前端把上下文中文本复制到剪贴板（不经过服务端动作接口）。
	AgentActionMessageCopy AgentAction = "message.copy"
	// AgentActionMessageRollback 前端从指定用户轮次回退（截断该轮及其之后的消息）。
	AgentActionMessageRollback AgentAction = "message.rollback"
	// AgentActionMessageBranch 前端以指定用户轮次为结尾创建会话分支。
	AgentActionMessageBranch AgentAction = "message.branch"
	// AgentActionMessageCompact 前端把上下文中的助手消息作为压缩边界发起上下文压缩。
	AgentActionMessageCompact AgentAction = "message.compact"
)

// AgentTurnErrorCode 是回合错误码：区分失败类别，供前端选择提示与降级策略；none 表示无错误。
type AgentTurnErrorCode string

// 回合错误码常量：none 为显式「无错误」成员，空串不承载任何语义。
const (
	// AgentTurnErrorCodeNone 无错误：回合正常收敛。
	AgentTurnErrorCodeNone AgentTurnErrorCode = "none"
	// AgentTurnErrorCodeRetrying 可重试错误：模型调用将自动重试，属于非终态提示。
	AgentTurnErrorCodeRetrying AgentTurnErrorCode = "retrying"
	// AgentTurnErrorCodeContextOverflow 上下文超出预算且降级后仍不可用。
	AgentTurnErrorCodeContextOverflow AgentTurnErrorCode = "context_overflow"
	// AgentTurnErrorCodeProviderError 模型供应商返回错误（网络、鉴权、限流等）。
	AgentTurnErrorCodeProviderError AgentTurnErrorCode = "provider_error"
	// AgentTurnErrorCodeCancelled 回合被用户或退订宽限显式中止。
	AgentTurnErrorCodeCancelled AgentTurnErrorCode = "cancelled"
	// AgentTurnErrorCodeRestarted 进程重启导致在途回合收敛为失败。
	AgentTurnErrorCodeRestarted AgentTurnErrorCode = "restarted"
)

// AgentInteractionState 是会话交互状态（四主状态）的标识：等待中（waiting）、运行中（running）、
// 暂停（paused）与已锁定（locked）。交互状态由既有事实（在途活动、挂起现场、会话消息与轮次上限）
// 唯一推导，不落库为独立可变列；等待中/运行中/暂停各自携带子状态（见 AgentInteractionSubstate），
// 已锁定无子状态。
type AgentInteractionState string

// 会话交互状态常量。
const (
	// AgentInteractionStateWaiting 等待中：本轮尚未结束，且必须由用户输入才能继续（等授权或等回答）
	AgentInteractionStateWaiting AgentInteractionState = "waiting"
	// AgentInteractionStateRunning 运行中：会话内存在在途活动（生成或上下文压缩），后端正在产出
	AgentInteractionStateRunning AgentInteractionState = "running"
	// AgentInteractionStatePaused 暂停：会话静默待命，最近一次运行已有终局或尚未开始，可发起新提问或回滚类操作
	AgentInteractionStatePaused AgentInteractionState = "paused"
	// AgentInteractionStateLocked 已锁定：有效轮次已达上限，拒绝新的提问，仍可执行回滚类操作
	AgentInteractionStateLocked AgentInteractionState = "locked"
)

// AgentInteractionSubstate 是会话交互子状态的标识：无子状态（none）、等待中（approval/answer）、
// 运行中（generating/thinking/tool_calling/compacting）与暂停（idle/success/failed/aborted）三类
// 主状态各自的细分取值，与 AgentInteractionState 一同由交互状态机推导；已锁定的子状态固定为 none。
type AgentInteractionSubstate string

// 交互子状态常量。
const (
	// AgentInteractionSubstateNone 无子状态：主状态为已锁定时无子状态可表达；同时用于表达
	// 「无挂起现场 / 无在途活动」的事实输入，不以空串兼作「无值」。
	AgentInteractionSubstateNone AgentInteractionSubstate = "none"
	// AgentInteractionSubstateApproval 等待授权：等待用户批准/拒绝客户端工具调用
	AgentInteractionSubstateApproval AgentInteractionSubstate = "approval"
	// AgentInteractionSubstateAnswer 等待回答：等待用户提交主动提问问卷
	AgentInteractionSubstateAnswer AgentInteractionSubstate = "answer"
	// AgentInteractionSubstateGenerating 正文生成中：模型正在流式产出正文
	AgentInteractionSubstateGenerating AgentInteractionSubstate = "generating"
	// AgentInteractionSubstateThinking 思考中：模型正在产出思考/推理内容
	AgentInteractionSubstateThinking AgentInteractionSubstate = "thinking"
	// AgentInteractionSubstateToolCalling 工具调用中：正在执行工具调用
	AgentInteractionSubstateToolCalling AgentInteractionSubstate = "tool_calling"
	// AgentInteractionSubstateCompacting 上下文压缩中：正在生成滚动摘要
	AgentInteractionSubstateCompacting AgentInteractionSubstate = "compacting"
	// AgentInteractionSubstateIdle 未开始：会话尚无任何助手产出（从未运行），用于与「成功」区分
	AgentInteractionSubstateIdle AgentInteractionSubstate = "idle"
	// AgentInteractionSubstateSuccess 成功：最近一次运行正常结束
	AgentInteractionSubstateSuccess AgentInteractionSubstate = "success"
	// AgentInteractionSubstateFailed 失败：最近一次运行以错误结束
	AgentInteractionSubstateFailed AgentInteractionSubstate = "failed"
	// AgentInteractionSubstateAborted 用户中止：最近一次运行被用户（或退订宽限）中止
	AgentInteractionSubstateAborted AgentInteractionSubstate = "aborted"
)

// SessionStatus 是 Agent 会话状态的标识：活跃（active）与归档（archived），取值与
// agent_sessions.status 列的取值一致（与长期记忆状态 MemoryStatus 是不同概念，勿混用）。
// 此处只声明类型与取值常量，不注册枚举类：会话状态不是前端下拉的枚举类。
type SessionStatus string

// 会话状态常量。
const (
	// SessionStatusActive 会话状态：活跃（默认）
	SessionStatusActive SessionStatus = "active"
	// SessionStatusArchived 会话状态：归档（不再展示/参与上下文）
	SessionStatusArchived SessionStatus = "archived"
)

// SessionOrigin 是 Agent 会话来由的标识：普通助手会话（chat）与内部运行会话（periodic_report），
// 取值与 agent_sessions.origin 列的取值一致。内部运行会话只在创建它的业务入口（如周期性报告的
// 历史报告）中查看，不出现在 AI 助手会话列表。此处只声明类型与取值常量，不注册枚举类。
type SessionOrigin string

// 会话来由常量。
const (
	// SessionOriginChat 普通助手会话：用户在 AI 助手中创建并展示在会话列表中
	SessionOriginChat SessionOrigin = "chat"
	// SessionOriginPeriodicReport 周期报告运行会话：每次运行独立创建，不在助手会话列表中展示
	SessionOriginPeriodicReport SessionOrigin = "periodic_report"
)

// MessageRole 是 Agent 会话消息角色的标识：用户（user）、助手（assistant）与系统（system），
// 取值与 agent_messages.role 列的取值一致。此处只声明类型与取值常量，不注册枚举类：消息角色
// 不是前端下拉的枚举类。
type MessageRole string

// 消息角色常量。
const (
	// MessageRoleUser 用户消息
	MessageRoleUser MessageRole = "user"
	// MessageRoleAssistant 助手消息
	MessageRoleAssistant MessageRole = "assistant"
	// MessageRoleSystem 系统消息
	MessageRoleSystem MessageRole = "system"
)

// MemoryKind 是长期记忆类别的标识：事实（fact）、偏好（preference）、决策（decision）与产物
// （artifact），取值与 agent_memories.kind 列的取值一致。
// 类型与取值空间集中声明在本文件，是因为它与 AgentKind 同属「跨层共享的 AI 归属枚举」：
// 模型层、运行时层、工具层与视图层统一引用这里声明的取值，避免各自就地声明字符串常量。
type MemoryKind string

// 记忆类别常量。
const (
	// MemoryKindFact 事实类记忆：客观陈述与结论
	MemoryKindFact MemoryKind = "fact"
	// MemoryKindPreference 偏好类记忆：用户的倾向与约定
	MemoryKindPreference MemoryKind = "preference"
	// MemoryKindDecision 决策类记忆：已确定的选择与取舍
	MemoryKindDecision MemoryKind = "decision"
	// MemoryKindArtifact 产物类记忆：可复用的片段与产出
	MemoryKindArtifact MemoryKind = "artifact"
)

// MemoryStatus 是长期记忆状态的标识：生效（active）与归档（archived），取值与
// agent_memories.status 列的取值一致（与会话状态 SessionStatus 是不同概念，勿混用）。
type MemoryStatus string

// 记忆状态常量。
const (
	// MemoryStatusActive 记忆状态：生效（参与检索与注入）
	MemoryStatusActive MemoryStatus = "active"
	// MemoryStatusArchived 记忆状态：归档（不参与检索与注入）
	MemoryStatusArchived MemoryStatus = "archived"
)

// ToolSource 是工具来源的取值类型（llm_tools.source 与视图层 source 字段）。
type ToolSource string

// 工具来源常量。
const (
	// ToolSourceBuiltin 内置工具：由代码内实现注册表声明，生命周期由代码掌握
	ToolSourceBuiltin ToolSource = "builtin"
	// ToolSourceMCP MCP 工具：由所属 MCP 服务器同步而来的远端工具
	ToolSourceMCP ToolSource = "mcp"
	// ToolSourceClient 客户端工具：由前端在用户凭据下执行，后端只下发请求描述符并等待审批结果
	ToolSourceClient ToolSource = "client"
)

// SkillSource 是技能来源的取值类型（agent_skills.source 与视图层 source 字段）。
type SkillSource string

// 技能来源常量。
const (
	// SkillSourceCustom 自定义技能：由用户在租户内维护，正文加密落库
	SkillSourceCustom SkillSource = "custom"
	// SkillSourceBuiltin 内置技能：由代码注册表声明、fixture 注入注册行，正文由代码按名提供
	SkillSourceBuiltin SkillSource = "builtin"
)

// Slot 是模型档位槽位标识：flash（轻量）、standard（标准）、advanced（增强）三档对话模型
// 与 embedding（向量化）一个固定槽位。与 llm_bindings.slot 列的取值一致。
type Slot string

// 档位常量。
const (
	// SlotNone 无档位：仅用于「未指定档位」的可空档位覆盖列（agent_sessions.target_model），
	// 表示按参数 agent.defaultSlot 解析。它不是可绑定的档位，不进入 AllSlots 与对话档位清单。
	SlotNone Slot = "none"
	// SlotFlash 轻量档：低时延、低成本的对话档位
	SlotFlash Slot = "flash"
	// SlotStandard 标准档：日常问答的默认对话档位
	SlotStandard Slot = "standard"
	// SlotAdvanced 增强档：复杂推理与长输出的对话档位
	SlotAdvanced Slot = "advanced"
	// SlotEmbedding 向量化档位：知识库索引与向量检索使用
	SlotEmbedding Slot = "embedding"
)

// ReviewValve 是 Agent 会话的审核阀门标识：会话级持久化的三档开关，取值 each / auto / none，
// 依次对应「逐一审核 / 自动审核 / 无需审核」，与 agent_sessions.review_valve 列的取值一致。
// 阀门与该会话内 client 工具调用的审核重要级合成后决定调用是否需人工审核。
type ReviewValve string

// 审核阀门常量。
const (
	// ReviewValveEach 逐一审核：本会话内任何重要级的调用均需人工审核
	ReviewValveEach ReviewValve = "each"
	// ReviewValveAuto 自动审核：仅 must / suggest 重要级的调用需人工审核，其余自动执行
	ReviewValveAuto ReviewValve = "auto"
	// ReviewValveNone 无需审核：仅 must 重要级的调用需人工审核，其余自动执行
	ReviewValveNone ReviewValve = "none"
)

// DefaultReviewValve 出厂默认阀门：会话未创建或未记录阀门时的默认档位，取「逐一审核」以保持
// 引入本特性前「一律人工审核」的既有行为，与 agent_sessions.review_valve 列的默认值一致。
const DefaultReviewValve = ReviewValveEach

// SkillInputFieldType 是技能输入字段的类型标识：由用户填写，决定报告计划输入表单的控件
// 形态与计划 inputValues 中允许承载的 JSON 值类型。取值集合由 skillInputFieldType
// 枚举类统一注册（由 ai 包注册），请求与运行期命令边界均以 enum 规则校验。
type SkillInputFieldType string

// 技能输入字段类型常量。
const (
	// SkillInputFieldTypeString 文本类型，承载 JSON 字符串
	SkillInputFieldTypeString SkillInputFieldType = "string"
	// SkillInputFieldTypeNumber 数字类型，承载 JSON 数字
	SkillInputFieldTypeNumber SkillInputFieldType = "number"
	// SkillInputFieldTypeBoolean 布尔类型，承载 JSON 布尔
	SkillInputFieldTypeBoolean SkillInputFieldType = "boolean"
	// SkillInputFieldTypeEnum 枚举类型，承载 JSON 字符串
	SkillInputFieldTypeEnum SkillInputFieldType = "enum"
	// SkillInputFieldTypeDate 日期类型，承载 JSON 字符串；name=nowTime 的字段必须使用该类型
	SkillInputFieldTypeDate SkillInputFieldType = "date"
)

// ExpectedJSONKind 返回该输入字段类型在计划 inputValues 中要求承载的 JSON 值类型；未知类型
// 返回 ok=false。date / enum 本质是字符串（其取值语义由前端控件约束），故与 string 同属
// JSON 字符串。
func (t SkillInputFieldType) ExpectedJSONKind() (validator.JSONKind, bool) {
	switch t {
	case SkillInputFieldTypeNumber:
		return validator.JSONKindNumber, true
	case SkillInputFieldTypeBoolean:
		return validator.JSONKindBoolean, true
	case SkillInputFieldTypeString, SkillInputFieldTypeEnum, SkillInputFieldTypeDate:
		return validator.JSONKindString, true
	default:
		return "", false
	}
}

// Transport 是远程 MCP 服务器传输方式的取值类型（mcp_servers.transport 与视图层 transport 字段）。
type Transport string

// 传输方式常量。
const (
	// TransportStreamableHTTP 可流式 HTTP 传输（MCP 现行推荐传输）
	TransportStreamableHTTP Transport = "streamable_http"
	// TransportSSE Server-Sent Events 传输（兼容旧版远程服务器）
	TransportSSE Transport = "sse"
)

// PeriodicReportRunStatus 是报告运行记录状态的标识：运行中（running）、成功（success）与失败（failed）。
// 取值与 periodic_report_runs.status 列的取值一致，取值空间由 ai 包注册为枚举类 periodicReportRunStatus。
type PeriodicReportRunStatus string

// 报告运行记录状态常量。
const (
	// PeriodicReportRunStatusRunning 运行中：报告任务已触发，正在取数与生成
	PeriodicReportRunStatusRunning PeriodicReportRunStatus = "running"
	// PeriodicReportRunStatusSuccess 成功：报告已生成并落对象存储
	PeriodicReportRunStatusSuccess PeriodicReportRunStatus = "success"
	// PeriodicReportRunStatusFailed 失败：报告生成失败，失败原因见 PeriodicReportRun.Error
	PeriodicReportRunStatusFailed PeriodicReportRunStatus = "failed"
)

// InteractionKind 是持久化交互（agent_interactions.kind）的类型标识：审批（approval）、问卷
// （questionnaire）与推荐的下一步（next_steps）。取值与 agent_interactions.kind 列一致。
type InteractionKind string

// 持久化交互类型常量。
const (
	// InteractionKindApproval 审批：后端 must 级工具调用的待审清单与用户决策
	InteractionKindApproval InteractionKind = "approval"
	// InteractionKindQuestionnaire 问卷：ask_user 主动提问的题目与用户作答
	InteractionKindQuestionnaire InteractionKind = "questionnaire"
	// InteractionKindNextSteps 推荐的下一步：回答完成后供用户一键发起的可选诉求
	InteractionKindNextSteps InteractionKind = "next_steps"
)

// InteractionStatus 是持久化交互（agent_interactions.status）的生命周期状态：待处理（pending）、
// 已作答 / 已决策（answered）与已取消（cancelled）。取值与 agent_interactions.status 列一致。
type InteractionStatus string

// 持久化交互状态常量。
const (
	// InteractionStatusPending 待处理：交互已渲染，等待用户审批或作答
	InteractionStatusPending InteractionStatus = "pending"
	// InteractionStatusAnswered 已作答：用户已提交审批决策或问卷答案
	InteractionStatusAnswered InteractionStatus = "answered"
	// InteractionStatusCancelled 已取消：交互随中止 / 回滚 / 抢占而作废
	InteractionStatusCancelled InteractionStatus = "cancelled"
)

// NodeType 是 API 树节点类型的具名类型，取值空间即枚举类 apiNodeType。
// 类型声明在平台模型层，使持久化模型（api.HttpApiNodeHead / api.HttpApiNode）与领域层
// （apitree 节点元信息）共用同一类型；取值常量保持无类型，便于与数据库 bigint 列直接比较。
type NodeType int64

// API 树节点类型常量：与枚举类 apiNodeType 的条目一一对应，值即数据库 n_type 列的存储值。
const (
	// NodeTypeRoot 根节点：每个 API 树有且仅有一个根节点。
	NodeTypeRoot = iota + 1
	// NodeTypeTenant 租户节点：位于根节点与端点节点之间，键为租户名。
	NodeTypeTenant
	// NodeTypeEndpoint 端点节点：对应 HTTP 请求的主机名 + 端口。
	NodeTypeEndpoint
	// NodeTypeSegment 路径段节点：对应 URL Path 按斜杠分隔后的每一段。
	NodeTypeSegment
	// NodeTypeProtocol 协议节点：键为协议标识（http1 / http2）。
	NodeTypeProtocol
	// NodeTypeMethod 方法节点：对应 HTTP 请求方法。
	NodeTypeMethod
	// NodeTypeQuery URL 查询参数名集合节点。
	NodeTypeQuery
	// NodeTypeRequestHeader 请求头节点。
	NodeTypeRequestHeader
	// NodeTypeResponseStatusCode 响应状态码节点。
	NodeTypeResponseStatusCode
	// NodeTypeResponseHeader 响应头节点。
	NodeTypeResponseHeader
)

// ValueType 是 API 树节点值类型的具名类型，取值空间即枚举类 apiValueType。
// 类型声明在平台模型层，使持久化模型与领域层（apitree 值类型识别）共用同一类型；
// 取值常量保持无类型，便于与数据库 bigint 列直接比较。
type ValueType int64

// API 树特殊语义值类型常量（区间 [1, 1000)）：用于识别具有特定语义的字符串值。
const (
	// ValueTypeFix 固定路径段（如 /api/users 中的 "api" 与 "users"）
	ValueTypeFix = iota + 1
	// ValueTypeMD5 MD5 哈希值（32 位十六进制字符串）
	ValueTypeMD5
	// ValueTypeSHA1 SHA-1 哈希值（40 位十六进制字符串）
	ValueTypeSHA1
	// ValueTypeSHA256 SHA-256 哈希值（64 位十六进制字符串）
	ValueTypeSHA256
	// ValueTypeHex 通用十六进制字符串
	ValueTypeHex
	// ValueTypeUUID UUID / GUID 标识符
	ValueTypeUUID
	// ValueTypeBase32 Base32 编码字符串
	ValueTypeBase32
	// ValueTypeBase64 Base64 编码字符串
	ValueTypeBase64
	// ValueTypeDate 日期值
	ValueTypeDate
	// ValueTypeDateTime 日期时间值
	ValueTypeDateTime
	// ValueTypeYearQuarter 年份-季度格式（如 "2024-Q1"）
	ValueTypeYearQuarter
	// ValueTypeYearWeek 年份-周数格式（如 "2024-W01"）
	ValueTypeYearWeek
	// ValueTypeCountry 国家 / 地区代码
	ValueTypeCountry
	// ValueTypeLanguage 语言代码
	ValueTypeLanguage
	// ValueTypeCurrency 货币代码
	ValueTypeCurrency
	// ValueTypeScript 文字 / 脚本代码
	ValueTypeScript
	// ValueTypeLocale 区域设置
	ValueTypeLocale
	// ValueTypeFilenameExtension 文件扩展名
	ValueTypeFilenameExtension
	// ValueTypeSlug 短横线拼接的可读标识
	ValueTypeSlug
)

// API 树基础值类型常量（区间 [1001, 1100]）：对应 Go 语言的内置数据类型。
const (
	// ValueTypeEmpty 空值（未初始化或缺失）
	ValueTypeEmpty = iota + 1001
	// ValueTypeNull nil 值
	ValueTypeNull
	// ValueTypeBool 布尔值
	ValueTypeBool
	// ValueTypeInt 整数值
	ValueTypeInt
	// ValueTypeFloat 浮点数值
	ValueTypeFloat
	// ValueTypeString 字符串值
	ValueTypeString
	// ValueTypeUnknown 无法识别的未知类型
	ValueTypeUnknown = 1099
)

// 以下取值序列是各枚举类的条目来源：按声明顺序收集本文件的取值常量，注册时快照为枚举条目，
// 同时也是取值遍历（解析 helper 与前端下拉）的顺序来源；取值序列只在本文件维护，子包与消费方
// 不重复列举。
var (
	// modelKeyValues 是 modelKey 枚举类的取值空间：全部数据库结构体的完整类型键，按子包分组、
	// 组内按既定登记顺序排列。
	modelKeyValues = []ModelKey{
		// ./core
		ModelKeyAccessKey, ModelKeyAccessKeyTenant, ModelKeyCapturer, ModelKeyConfigChangeEvent,
		ModelKeyDatasource, ModelKeyGroup, ModelKeyGroupRole,
		ModelKeyIdentificationFeedback, ModelKeyIdentificationMetricRollup, ModelKeyTenant,
		ModelKeyTenantInvitation, ModelKeyNotificationChannel, ModelKeyNotificationGroup,
		ModelKeyNotificationGroupTarget, ModelKeyNotificationRecord, ModelKeyNotificationTarget,
		ModelKeyNotificationTemplate, ModelKeyRbacPolicy, ModelKeyRbacPolicyTemplate, ModelKeyRole,
		ModelKeyRolePermission, ModelKeyUser, ModelKeyUserAvatar, ModelKeyUserPasswordReset,
		// ./api
		ModelKeyHttpApiMeta, ModelKeyHttpApiNode, ModelKeyHttpApiMetaHead, ModelKeyHttpApiNodeHead,
		ModelKeyHttpApiMetaHeadStaging, ModelKeyHttpApiNodeHeadStaging,
		// ./tag
		ModelKeyTagEventCondition, ModelKeyTagEventRecord, ModelKeyTagEventRecordHit,
		ModelKeyTagEventRule, ModelKeyTagEventRuleVersion, ModelKeyTagRule, ModelKeyTagRuleSample,
		ModelKeyTagRuleVersion, ModelKeyTagSumming, ModelKeyDimensionSumming,
		// ./network
		ModelKeyHttpTransport, ModelKeyHttp2Transport, ModelKeyNetworkStack, ModelKeyPacketEthernet,
		ModelKeyPacketLinuxSLL, ModelKeyPacketLinuxSLL2, ModelKeyPacketPPP, ModelKeyPacketDot11,
		ModelKeyPacketIPv4, ModelKeyPacketIPv4TCP, ModelKeyPacketIPv4UDP, ModelKeyPacketIPv6,
		ModelKeyPacketIPv6TCP, ModelKeyPacketIPv6UDP,
		// ./metrics
		ModelKeyMetricPoint,
		// ./ai
		ModelKeyAgentCheckpoint, ModelKeyAgentInteraction, ModelKeyAgentMemory, ModelKeyAgentMessage,
		ModelKeyAgentParam, ModelKeyAgentRun, ModelKeyAgentSession, ModelKeyAgentSessionCompaction,
		ModelKeyAgentSkill, ModelKeyKnowledgeChunk, ModelKeyKnowledgeDocument, ModelKeyLlmBinding,
		ModelKeyLlmModel, ModelKeyLlmTool, ModelKeyLlmToolTenantBlacklist, ModelKeyMcpServer,
		ModelKeyPeriodicReportPlan,
		ModelKeyPeriodicReportPlanWatch, ModelKeyPeriodicReportRun,
	}

	// taggableModelKeyValues 是 tagRuleModel 枚举类的静态类型化视图：取值须与 tagengine
	// 目标模型注册表一致（守卫测试强制），声明顺序即前端模型下拉的展示顺序。
	taggableModelKeyValues = []TaggableModelKey{
		TaggableModelKeyHttpTransport,
		TaggableModelKeyHttp2Transport,
	}

	// identificationRelatedModelValues 是 identificationRelatedModel 枚举类的取值空间，
	// 声明顺序即枚举类条目顺序与前端展示顺序。
	identificationRelatedModelValues = []IdentificationRelatedModelKey{
		IdentificationRelatedModelKeyNone,
		IdentificationRelatedModelKeyHttpTransport,
		IdentificationRelatedModelKeyHttp2Transport,
		IdentificationRelatedModelKeyTagEventRecord,
	}

	// identificationTargetModelValues 是 identificationTargetModel 枚举类的取值空间，
	// 声明顺序即枚举类条目顺序与前端展示顺序。
	identificationTargetModelValues = []IdentificationTargetModelKey{
		IdentificationTargetModelKeyNone,
		IdentificationTargetModelKeyTagRule,
		IdentificationTargetModelKeyTagEventRule,
		IdentificationTargetModelKeyHttpApiMeta,
	}

	// tenantStatusValues 是 tenantStatus 枚举类的取值空间，声明顺序即枚举类条目顺序与前端下拉的展示顺序。
	tenantStatusValues = []TenantStatus{TenantStatusActive, TenantStatusSuspended}

	// deviceCategoryValues 是 deviceCategory 枚举类的取值空间，声明顺序即枚举类条目顺序与前端展示顺序。
	deviceCategoryValues = []DeviceCategory{
		DeviceCategoryMobile,
		DeviceCategoryDesktop,
		DeviceCategoryServer,
		DeviceCategoryIoT,
		DeviceCategoryUnknown,
	}

	// notificationSourceValues 是 notificationSource 枚举类的取值空间（内置默认模板 / 用户覆盖模板），
	// 声明顺序即枚举类条目顺序与前端下拉的展示顺序。
	notificationSourceValues = []NotificationSource{TemplateSourceDefault, TemplateSourceOverride}

	// notificationRecordStatusValues 是 notificationRecordStatus 枚举类的取值空间，声明顺序即枚举类
	// 条目顺序与前端下拉的展示顺序。
	notificationRecordStatusValues = []NotificationRecordStatus{
		RecordStatusPending,
		RecordStatusSuccess,
		RecordStatusFailed,
	}

	// identificationDomainValues 是 identificationDomain 枚举类的取值空间，声明顺序即枚举类条目顺序。
	identificationDomainValues = []IdentificationDomain{
		IdentificationDomainTag,
		IdentificationDomainRisk,
		IdentificationDomainAPI,
	}

	// identificationVerdictValues 是 identificationVerdict 枚举类的取值空间，声明顺序即枚举类条目顺序。
	identificationVerdictValues = []IdentificationVerdict{
		IdentificationVerdictCorrect,
		IdentificationVerdictWrong,
	}

	// identificationFeedbackSourceValues 是 identificationFeedbackSource 枚举类的取值空间，
	// 声明顺序即枚举类条目顺序。
	identificationFeedbackSourceValues = []IdentificationFeedbackSource{
		IdentificationFeedbackSourceManual,
		IdentificationFeedbackSourceAuto,
	}

	// identificationMetricLayerValues 是 identificationMetricLayer 枚举类的取值空间，
	// 声明顺序即枚举类条目顺序（基础层 → 趋势层 → 定性层）。
	identificationMetricLayerValues = []IdentificationMetricLayer{
		IdentificationMetricLayerBase,
		IdentificationMetricLayerTrend,
		IdentificationMetricLayerQualitative,
	}

	// identificationMetricRollupStatusValues 是 identificationMetricRollupStatus 枚举类的取值空间，
	// 声明顺序即枚举类条目顺序。
	identificationMetricRollupStatusValues = []IdentificationMetricRollupStatus{
		IdentificationMetricRollupStatusOK,
		IdentificationMetricRollupStatusInsufficient,
		IdentificationMetricRollupStatusUnavailable,
	}

	// apiProtocolValues 是 apiProtocol 枚举类的取值空间，key 与 value 相同（http1 / http2），
	// 与 ClickHouse protocol 列的存储值同源。
	apiProtocolValues = []Protocol{ProtocolHTTP1, ProtocolHTTP2}

	// tagEventDimensionValues 是 tagEventDimension 枚举类的取值空间，声明顺序（按取值升序）即枚举类
	// 条目顺序与前端下拉的展示顺序。
	tagEventDimensionValues = []string{
		string(DimensionAPI),
		string(DimensionClientID),
		string(DimensionFPTcpClientSig),
		string(DimensionFPTcpServerSig),
		string(DimensionUserID),
	}

	// tagRuleKindValues 是 tagRuleKind 枚举类的取值空间，声明顺序即枚举类条目顺序与前端展示顺序
	// （普通标签规则在前，两类身份规则随后）。
	tagRuleKindValues = []TagRuleKind{
		TagRuleKindTag,
		TagRuleKindClientIdentity,
		TagRuleKindUserIdentity,
	}

	// tagAlertStatusValues 是 tagAlertStatus 枚举类的取值空间，声明顺序即枚举类条目顺序与前端下拉的展示顺序。
	tagAlertStatusValues = []AlertStatus{
		EventStatusPending,
		EventStatusAlerting,
		EventStatusSuppressed,
		EventStatusClosed,
	}

	// fingerprintDimensionValues 是 fingerprintDimension 枚举类的取值空间，仅包含 TCP 客户端与服务端
	// 指纹签名维度，不包含 API 维度。
	fingerprintDimensionValues = []string{
		string(DimensionFPTcpClientSig),
		string(DimensionFPTcpServerSig),
	}

	// httpMethods 是 HTTP 请求方法的取值空间，声明顺序即枚举类条目顺序，也是前端下拉的展示顺序。
	httpMethods = []HTTPMethod{
		HTTPMethodGet,
		HTTPMethodPost,
		HTTPMethodPut,
		HTTPMethodDelete,
		HTTPMethodPatch,
		HTTPMethodHead,
		HTTPMethodOptions,
		HTTPMethodTrace,
		HTTPMethodConnect,
	}

	// httpVersions 是 HTTP 协议版本的取值空间，声明顺序即枚举类条目顺序，也是前端下拉的展示顺序。
	httpVersions = []HTTPVersion{HTTPVersion10, HTTPVersion11, HTTPVersion2, HTTPVersion3}

	// decodeKindValues 是 decodeKind 枚举类的取值空间，声明顺序即枚举类条目顺序。
	decodeKindValues = []DecodeKind{DecodeContinue, DecodeRecurse, DecodeStop}

	// knowledgeDocStatusValues 是 knowledgeDocStatus 枚举类的取值空间，声明顺序即枚举类条目顺序。
	knowledgeDocStatusValues = []KnowledgeDocStatus{
		KnowledgeDocStatusPending,
		KnowledgeDocStatusParsing,
		KnowledgeDocStatusReady,
		KnowledgeDocStatusFailed,
	}

	// agentKindValues 是 agentKind 枚举类的取值空间，声明顺序即枚举类条目顺序与前端下拉的展示顺序。
	agentKindValues = []AgentKind{AgentKindGeneral, AgentKindKnowledge, AgentKindRego}

	// agentRunStatusValues 是 agentRunStatus 枚举类的取值空间，声明顺序即枚举类条目顺序与前端展示顺序。
	agentRunStatusValues = []AgentRunStatus{AgentRunStatusPending, AgentRunStatusConsumed}

	// agentRunPhaseValues 是 agentRunPhase 枚举类的取值空间，声明顺序即枚举类条目顺序与前端展示顺序。
	agentRunPhaseValues = []AgentRunPhase{
		AgentRunPhaseNone,
		AgentRunPhaseRunning,
		AgentRunPhaseDone,
		AgentRunPhaseFailed,
		AgentRunPhaseCancelled,
		AgentRunPhaseSuspended,
	}

	// agentActionValues 是 agentAction 枚举类的取值空间，声明顺序即枚举类条目顺序与前端按钮顺序。
	agentActionValues = []AgentAction{
		AgentActionApprovalDecide,
		AgentActionQuestionnaireSubmit,
		AgentActionChatSend,
		AgentActionMessageCopy,
		AgentActionMessageRollback,
		AgentActionMessageBranch,
		AgentActionMessageCompact,
	}

	// agentTurnErrorCodeValues 是 agentTurnErrorCode 枚举类的取值空间，声明顺序即枚举类条目顺序。
	agentTurnErrorCodeValues = []AgentTurnErrorCode{
		AgentTurnErrorCodeNone,
		AgentTurnErrorCodeRetrying,
		AgentTurnErrorCodeContextOverflow,
		AgentTurnErrorCodeProviderError,
		AgentTurnErrorCodeCancelled,
		AgentTurnErrorCodeRestarted,
	}

	// agentInteractionStateValues 是 agentInteractionState 枚举类的取值空间，声明顺序即枚举类条目
	// 顺序与前端展示顺序。
	agentInteractionStateValues = []AgentInteractionState{
		AgentInteractionStateWaiting,
		AgentInteractionStateRunning,
		AgentInteractionStatePaused,
		AgentInteractionStateLocked,
	}

	// agentInteractionSubstateValues 是 agentInteractionSubstate 枚举类的取值空间，声明顺序即枚举类
	// 条目顺序与前端展示顺序。
	agentInteractionSubstateValues = []AgentInteractionSubstate{
		AgentInteractionSubstateNone,
		AgentInteractionSubstateApproval,
		AgentInteractionSubstateAnswer,
		AgentInteractionSubstateGenerating,
		AgentInteractionSubstateThinking,
		AgentInteractionSubstateToolCalling,
		AgentInteractionSubstateCompacting,
		AgentInteractionSubstateIdle,
		AgentInteractionSubstateSuccess,
		AgentInteractionSubstateFailed,
		AgentInteractionSubstateAborted,
	}

	// memoryKindValues 是 memoryKind 枚举类的取值空间，声明顺序即枚举类条目顺序与前端展示顺序。
	memoryKindValues = []MemoryKind{
		MemoryKindFact,
		MemoryKindPreference,
		MemoryKindDecision,
		MemoryKindArtifact,
	}

	// memoryStatusValues 是 memoryStatus 枚举类的取值空间，声明顺序即枚举类条目顺序与前端展示顺序。
	memoryStatusValues = []MemoryStatus{MemoryStatusActive, MemoryStatusArchived}

	// toolSourceValues 是 llmToolSource 枚举类的取值空间，声明顺序即枚举类条目顺序与前端下拉的展示顺序。
	toolSourceValues = []ToolSource{ToolSourceBuiltin, ToolSourceMCP, ToolSourceClient}

	// skillSourceValues 是 agentSkillSource 枚举类的取值空间，声明顺序即枚举类条目顺序与前端展示顺序。
	skillSourceValues = []SkillSource{SkillSourceCustom, SkillSourceBuiltin}

	// reviewValveValues 是 reviewValve 枚举类的取值空间，声明顺序即枚举类条目顺序与前端下拉的展示顺序。
	reviewValveValues = []ReviewValve{ReviewValveEach, ReviewValveAuto, ReviewValveNone}

	// allSkillInputFieldTypes 是 skillInputFieldType 枚举类的取值空间，声明顺序即前端编辑器中的展示顺序。
	allSkillInputFieldTypes = []SkillInputFieldType{
		SkillInputFieldTypeDate,
		SkillInputFieldTypeNumber,
		SkillInputFieldTypeString,
		SkillInputFieldTypeEnum,
		SkillInputFieldTypeBoolean,
	}

	// mcpTransportValues 是 mcpTransport 枚举类的取值空间，声明顺序即枚举类条目顺序，也是前端下拉的展示顺序。
	mcpTransportValues = []Transport{TransportStreamableHTTP, TransportSSE}

	// periodicReportRunStatusValues 是 periodicReportRunStatus 枚举类的取值空间，声明顺序即枚举类
	// 条目顺序与前端展示顺序。
	periodicReportRunStatusValues = []PeriodicReportRunStatus{
		PeriodicReportRunStatusRunning,
		PeriodicReportRunStatusSuccess,
		PeriodicReportRunStatusFailed,
	}
)

// AllSlots 是全部可绑定档位的清单，声明顺序即前端展示顺序：三档对话档位在前，向量化槽位在后。
// 档位枚举的成员取值声明在本文件，本清单按展示顺序收集，视图层与 ai 运行时一律引用本清单，
// 不自行列举档位。SlotNone 不在其列——它只表达「未指定档位」，不是可绑定档位。
var AllSlots = []Slot{SlotFlash, SlotStandard, SlotAdvanced, SlotEmbedding}

// llmSlotValues 是 llmSlot 枚举类的取值空间：SlotNone 在前，其后为全部可绑定档位。
var llmSlotValues = append([]Slot{SlotNone}, AllSlots...)

// AllModelKeys 返回全部模型键的副本，顺序与 modelKey 枚举类条目一致；供校验遍历与守卫测试使用，
// 调用方修改返回值不影响该取值空间。
func AllModelKeys() []ModelKey {
	keys := make([]ModelKey, len(modelKeyValues))
	copy(keys, modelKeyValues)
	return keys
}

// AllTaggableModelKeys 返回全部可打标模型键的副本，声明顺序即前端模型下拉的展示顺序；
// 供遍历与守卫测试使用，调用方修改返回值不影响该取值空间。
func AllTaggableModelKeys() []TaggableModelKey {
	keys := make([]TaggableModelKey, len(taggableModelKeyValues))
	copy(keys, taggableModelKeyValues)
	return keys
}

// AllIdentificationRelatedModelKeys 返回全部识别反馈相关主体记录模型键的副本，声明顺序即枚举类
// 条目顺序；供遍历与守卫测试使用，调用方修改返回值不影响该取值空间。
func AllIdentificationRelatedModelKeys() []IdentificationRelatedModelKey {
	keys := make([]IdentificationRelatedModelKey, len(identificationRelatedModelValues))
	copy(keys, identificationRelatedModelValues)
	return keys
}

// AllIdentificationTargetModelKeys 返回全部识别反馈目标主体模型键的副本，声明顺序即枚举类
// 条目顺序；供遍历与守卫测试使用，调用方修改返回值不影响该取值空间。
func AllIdentificationTargetModelKeys() []IdentificationTargetModelKey {
	keys := make([]IdentificationTargetModelKey, len(identificationTargetModelValues))
	copy(keys, identificationTargetModelValues)
	return keys
}

// chatSlots 是允许作为对话档位的槽位清单（embedding 不在其列），由 AllSlots 按档位所要求的
// 模型类型过滤得出：档位成员仍只声明在 AllSlots 一处，顺序与其一致。
var chatSlots = func() []Slot {
	slots := make([]Slot, 0, len(AllSlots))
	for _, slot := range AllSlots {
		if SlotKind(slot) == llm.ModelKindChat {
			slots = append(slots, slot)
		}
	}
	return slots
}()

// AllSkillInputFieldTypes 返回全部输入字段类型的副本，声明顺序即前端编辑器中的展示顺序；供边界校验与
// 测试遍历使用，调用方修改返回值不影响该取值空间。
func AllSkillInputFieldTypes() []SkillInputFieldType {
	types := make([]SkillInputFieldType, len(allSkillInputFieldTypes))
	copy(types, allSkillInputFieldTypes)
	return types
}

// ParseSlot 解析并校验档位取值（忽略首尾空白；不区分大小写）：四个固定档位均为合法取值，
// 其余取值返回英文错误。档位清单与取值规范化只在本文件声明，调用方不各自校验并拼错误文案。
func ParseSlot(value Slot) (Slot, error) {
	slot := Slot(strings.ToLower(strings.TrimSpace(string(value))))
	for _, known := range AllSlots {
		if known == slot {
			return slot, nil
		}
	}
	return "", errors.Newf("invalid slot %q: expected one of %s", value, slotNames(AllSlots))
}

// ChatSlotValues 把对话档位清单展开为字面量清单（embedding 不在其列），返回新切片，调用方
// 修改不影响内部档位清单。档位成员仍只声明在 AllSlots 一处，清单由此派生，新增档位无需同步
// 修改消费方（如参数注册表 agent.defaultSlot 的封闭取值清单）。
func ChatSlotValues() []string {
	values := make([]string, 0, len(chatSlots))
	for _, slot := range chatSlots {
		values = append(values, string(slot))
	}
	return values
}

// slotNames 把档位清单渲染为错误文案中的枚举串（如 "flash, standard, advanced"）：文案与
// 档位清单同源，新增档位时无需再同步修改任何错误消息。
func slotNames(slots []Slot) string {
	names := make([]string, len(slots))
	for i, slot := range slots {
		names[i] = string(slot)
	}
	return strings.Join(names, ", ")
}

// InvalidChatSlotError 返回「对话档位取值不合法」的英文错误，枚举文案与档位清单同源；供
// 视图层在 ParseChatSlot 返回 false 时直接使用，各处不重复拼写档位枚举。
func InvalidChatSlotError(value Slot) error {
	return chatSlotError("invalid chat slot", value)
}

// chatSlotError 拼装「对话档位取值不合法」的英文错误：subject 是错误主语，用于区分取值
// 来源（显式指定 / 调用点声明 / 注册表默认），枚举文案取自 chatSlots。
func chatSlotError(subject string, value Slot) error {
	return errors.Newf("%s %q: expected one of %s", subject, value, slotNames(chatSlots))
}

// ParseChatSlot 解析并校验对话档位取值（忽略首尾空白；不区分大小写）：
// 仅 flash / standard / advanced 合法，embedding 或未知取值返回 ok=false。
func ParseChatSlot(value Slot) (Slot, bool) {
	slot := Slot(strings.ToLower(strings.TrimSpace(string(value))))
	for _, known := range chatSlots {
		if known == slot {
			return slot, true
		}
	}
	return "", false
}

// SlotKind 返回档位要求的模型类型：embedding 档位要求向量模型，其余对话档位要求对话模型。
func SlotKind(slot Slot) llm.ModelKind {
	if slot == SlotEmbedding {
		return llm.ModelKindEmbedding
	}
	return llm.ModelKindChat
}

// ResolveSlot 按「显式指定 → 调用点声明 → 注册表默认」的优先级解析本次调用使用的对话档位：
// requested 为调用方显式指定（如请求体字段），declared 为调用点声明的建议档位（如视图层
// 按业务场景推荐或会话记录的缺省档位），fallback 为参数注册表 agent.defaultSlot 的默认档位。
// 三者按序取第一个非空且非 none 的取值（none 与空值同义，均表示「未指定」）；任一被采用的
// 取值不合法（embedding 或未知档位）或全部未指定时返回英文错误。
func ResolveSlot(requested, declared, fallback Slot) (Slot, error) {
	if requested != "" && requested != SlotNone {
		slot, ok := ParseChatSlot(requested)
		if !ok {
			return "", InvalidChatSlotError(requested)
		}
		return slot, nil
	}
	if declared != "" && declared != SlotNone {
		slot, ok := ParseChatSlot(declared)
		if !ok {
			return "", chatSlotError("invalid declared chat slot", declared)
		}
		return slot, nil
	}
	slot, ok := ParseChatSlot(fallback)
	if !ok {
		return "", chatSlotError("invalid default chat slot", fallback)
	}
	return slot, nil
}

// AllAgentKinds 返回全部 Agent 类型的副本，声明顺序即枚举类条目顺序与前端展示顺序；供展示与
// 校验遍历使用，调用方修改返回值不影响该取值空间。
func AllAgentKinds() []AgentKind {
	kinds := make([]AgentKind, len(agentKindValues))
	copy(kinds, agentKindValues)
	return kinds
}

// AllAgentRunStatuses 返回全部运行现场状态的副本，声明顺序即枚举类条目顺序与前端展示顺序；
// 供运行现场服务与视图层复用，调用方修改返回值不影响该取值空间。
func AllAgentRunStatuses() []AgentRunStatus {
	statuses := make([]AgentRunStatus, len(agentRunStatusValues))
	copy(statuses, agentRunStatusValues)
	return statuses
}

// AllAgentRunPhases 返回全部运行生命周期阶段的副本，声明顺序即枚举类条目顺序与前端展示顺序；
// 供 RunHub 与视图层复用，调用方修改返回值不影响该取值空间。
func AllAgentRunPhases() []AgentRunPhase {
	phases := make([]AgentRunPhase, len(agentRunPhaseValues))
	copy(phases, agentRunPhaseValues)
	return phases
}

// AllAgentActions 返回全部助手动作的副本，声明顺序即枚举类条目顺序与前端按钮顺序；调用方修改
// 返回值不影响该取值空间。
func AllAgentActions() []AgentAction {
	actions := make([]AgentAction, len(agentActionValues))
	copy(actions, agentActionValues)
	return actions
}

// AllAgentTurnErrorCodes 返回全部回合错误码的副本，声明顺序即枚举类条目顺序；调用方修改返回值
// 不影响该取值空间。
func AllAgentTurnErrorCodes() []AgentTurnErrorCode {
	codes := make([]AgentTurnErrorCode, len(agentTurnErrorCodeValues))
	copy(codes, agentTurnErrorCodeValues)
	return codes
}

// AllAgentInteractionStates 返回全部会话交互状态（主状态）的副本，声明顺序即枚举类条目顺序与
// 前端展示顺序；供交互状态机与视图层复用，调用方修改返回值不影响该取值空间。
func AllAgentInteractionStates() []AgentInteractionState {
	states := make([]AgentInteractionState, len(agentInteractionStateValues))
	copy(states, agentInteractionStateValues)
	return states
}

// AllAgentInteractionSubstates 返回全部会话交互子状态的副本，声明顺序即枚举类条目顺序与前端
// 展示顺序；供交互状态机与视图层复用，调用方修改返回值不影响该取值空间。
func AllAgentInteractionSubstates() []AgentInteractionSubstate {
	substates := make([]AgentInteractionSubstate, len(agentInteractionSubstateValues))
	copy(substates, agentInteractionSubstateValues)
	return substates
}

// AllMemoryKinds 返回全部记忆类别的副本，声明顺序即枚举类条目顺序与前端展示顺序；供记忆服务、
// 工具层与视图层复用，调用方修改返回值不影响该取值空间。
func AllMemoryKinds() []MemoryKind {
	kinds := make([]MemoryKind, len(memoryKindValues))
	copy(kinds, memoryKindValues)
	return kinds
}

// AllMemoryStatuses 返回全部记忆状态的副本，声明顺序即枚举类条目顺序与前端展示顺序；供记忆服务
// 与视图层复用，调用方修改返回值不影响该取值空间。
func AllMemoryStatuses() []MemoryStatus {
	statuses := make([]MemoryStatus, len(memoryStatusValues))
	copy(statuses, memoryStatusValues)
	return statuses
}

// ParseMemoryKind 解析并校验记忆类别：空串取缺省值 fact；非空但不在取值空间内的取值返回英文
// 错误；合法取值原样返回。取值清单只在本文件声明，调用方不各自校验并拼错误文案。
func ParseMemoryKind(raw MemoryKind) (MemoryKind, error) {
	if raw == "" {
		return MemoryKindFact, nil
	}
	for _, known := range memoryKindValues {
		if known == raw {
			return raw, nil
		}
	}
	return "", errors.Newf("invalid memory kind %q", raw)
}

// init 注册平台模型层的全部枚举类（取值空间固定，条目在注册时快照）：类名须与前端
// utils/enums.ts 的 EnumClass 成员、i18n 键 enum.<类名>.<key> 以及 search.toml 字段绑定一致。
func init() {
	enum.Register(enum.Type{Name: "modelKey", Entries: modelKeyEnumEntries(modelKeyValues)})
	enum.Register(enum.Type{Name: "identificationRelatedModel", Entries: modelKeyEnumEntries(identificationRelatedModelValues)})
	enum.Register(enum.Type{Name: "identificationTargetModel", Entries: modelKeyEnumEntries(identificationTargetModelValues)})
	enum.Register(enum.Type{Name: "tenantStatus", Entries: enum.EntriesOf(tenantStatusValues)})
	enum.Register(enum.Type{Name: "deviceCategory", Entries: enum.EntriesOf(deviceCategoryValues)})
	enum.Register(enum.Type{Name: "notificationSource", Entries: enum.EntriesOf(notificationSourceValues)})
	enum.Register(enum.Type{Name: "notificationRecordStatus", Entries: enum.EntriesOf(notificationRecordStatusValues)})
	enum.Register(enum.Type{Name: "identificationDomain", Entries: enum.EntriesOf(identificationDomainValues)})
	enum.Register(enum.Type{Name: "identificationVerdict", Entries: enum.EntriesOf(identificationVerdictValues)})
	enum.Register(enum.Type{Name: "identificationFeedbackSource", Entries: enum.EntriesOf(identificationFeedbackSourceValues)})
	enum.Register(enum.Type{Name: "identificationMetricLayer", Entries: enum.EntriesOf(identificationMetricLayerValues)})
	enum.Register(enum.Type{Name: "identificationMetricRollupStatus", Entries: enum.EntriesOf(identificationMetricRollupStatusValues)})
	enum.Register(enum.Type{Name: "apiProtocol", Entries: enum.EntriesOf(apiProtocolValues)})
	enum.Register(enum.Type{Name: "tagEventDimension", Entries: enum.EntriesOf(tagEventDimensionValues)})
	enum.Register(enum.Type{Name: "tagRuleKind", Entries: enum.EntriesOf(tagRuleKindValues)})
	enum.Register(enum.Type{Name: "tagAlertStatus", Entries: enum.EntriesOf(tagAlertStatusValues)})
	enum.Register(enum.Type{Name: "fingerprintDimension", Entries: enum.EntriesOf(fingerprintDimensionValues)})
	enum.Register(enum.Type{Name: "httpMethod", Entries: enum.EntriesOf(httpMethods)})
	enum.Register(enum.Type{Name: "httpVersion", Entries: enum.EntriesOf(httpVersions)})
	enum.Register(enum.Type{Name: "decodeKind", Entries: enum.EntriesOf(decodeKindValues)})
	enum.Register(enum.Type{Name: "knowledgeDocStatus", Entries: enum.EntriesOf(knowledgeDocStatusValues)})
	enum.Register(enum.Type{Name: "agentKind", Entries: enum.EntriesOf(agentKindValues)})
	enum.Register(enum.Type{Name: "agentRunStatus", Entries: enum.EntriesOf(agentRunStatusValues)})
	enum.Register(enum.Type{Name: "agentRunPhase", Entries: enum.EntriesOf(agentRunPhaseValues)})
	enum.Register(enum.Type{Name: "agentAction", Entries: enum.EntriesOf(agentActionValues)})
	enum.Register(enum.Type{Name: "agentTurnErrorCode", Entries: enum.EntriesOf(agentTurnErrorCodeValues)})
	enum.Register(enum.Type{Name: "agentInteractionState", Entries: enum.EntriesOf(agentInteractionStateValues)})
	enum.Register(enum.Type{Name: "agentInteractionSubstate", Entries: enum.EntriesOf(agentInteractionSubstateValues)})
	enum.Register(enum.Type{Name: "memoryKind", Entries: enum.EntriesOf(memoryKindValues)})
	enum.Register(enum.Type{Name: "memoryStatus", Entries: enum.EntriesOf(memoryStatusValues)})
	enum.Register(enum.Type{Name: "llmToolSource", Entries: enum.EntriesOf(toolSourceValues)})
	enum.Register(enum.Type{Name: "agentSkillSource", Entries: enum.EntriesOf(skillSourceValues)})
	enum.Register(enum.Type{Name: "llmSlot", Entries: enum.EntriesOf(llmSlotValues)})
	enum.Register(enum.Type{Name: "reviewValve", Entries: enum.EntriesOf(reviewValveValues)})
	enum.Register(enum.Type{Name: "skillInputFieldType", Entries: enum.EntriesOf(allSkillInputFieldTypes)})
	enum.Register(enum.Type{Name: "mcpTransport", Entries: enum.EntriesOf(mcpTransportValues)})
	enum.Register(enum.Type{Name: "periodicReportRunStatus", Entries: enum.EntriesOf(periodicReportRunStatusValues)})
}

// 以下枚举作为 ClickHouse 的 String / LowCardinality(String) 列或 PostgreSQL 的 VARCHAR 列读写
// （HTTP 版本、请求方法、协议标识、标签维度、可打标模型键、识别反馈相关主体模型键）。
// clickhouse-go 的字符串列只接受内建 string 与 driver.Valuer 写入、
// *string 与 sql.Scanner 读取，既不自动转换具名 string 类型，也不做反射回退，因此这些枚举
// 须自行实现 driver.Valuer 与 sql.Scanner：否则写库报 converting models.HTTPVersion to
// String is unsupported，读库报 converting String to *models.HTTPVersion is unsupported。

// scanEnumString 把数据库字符串值转换为枚举的底层字符串，NULL 视为空串。
func scanEnumString(src any) (string, error) {
	switch v := src.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case []byte:
		return string(v), nil
	default:
		return "", fmt.Errorf("unsupported string enum value type: %T", src)
	}
}

// Value 实现 driver.Valuer，以字符串写入 h1/h2 流量的 fp_device_guess 列。
func (c DeviceCategory) Value() (driver.Value, error) { return string(c), nil }

// Scan 实现 sql.Scanner，NULL 置为零值。
func (c *DeviceCategory) Scan(src any) error {
	s, err := scanEnumString(src)
	if err != nil {
		return err
	}
	*c = DeviceCategory(s)
	return nil
}

// Value 实现 driver.Valuer，以字符串写入 h1/h2 流量的 http_version 列。
func (v HTTPVersion) Value() (driver.Value, error) { return string(v), nil }

// Scan 实现 sql.Scanner，NULL 置为零值。
func (v *HTTPVersion) Scan(src any) error {
	s, err := scanEnumString(src)
	if err != nil {
		return err
	}
	*v = HTTPVersion(s)
	return nil
}

// Value 实现 driver.Valuer，以字符串写入 h1/h2 流量的 method 列。
func (m HTTPMethod) Value() (driver.Value, error) { return string(m), nil }

// Scan 实现 sql.Scanner，NULL 置为零值。
func (m *HTTPMethod) Scan(src any) error {
	s, err := scanEnumString(src)
	if err != nil {
		return err
	}
	*m = HTTPMethod(s)
	return nil
}

// Value 实现 driver.Valuer，以字符串写入接口元信息的 protocol 列。
func (p Protocol) Value() (driver.Value, error) { return string(p), nil }

// Scan 实现 sql.Scanner，NULL 置为零值。
func (p *Protocol) Scan(src any) error {
	s, err := scanEnumString(src)
	if err != nil {
		return err
	}
	*p = Protocol(s)
	return nil
}

// Value 实现 driver.Valuer，以字符串写入标签聚合的 dimension 列。
func (d Dimension) Value() (driver.Value, error) { return string(d), nil }

// Scan 实现 sql.Scanner，NULL 置为零值。
func (d *Dimension) Scan(src any) error {
	s, err := scanEnumString(src)
	if err != nil {
		return err
	}
	*d = Dimension(s)
	return nil
}

// Value 实现 driver.Valuer，以字符串写入可打标模型列（如 tag_summings.model）。
func (k TaggableModelKey) Value() (driver.Value, error) { return string(k), nil }

// Scan 实现 sql.Scanner，NULL 置为零值。
func (k *TaggableModelKey) Scan(src any) error {
	s, err := scanEnumString(src)
	if err != nil {
		return err
	}
	*k = TaggableModelKey(s)
	return nil
}

// Value 实现 driver.Valuer，以字符串写入识别反馈的相关主体模型列。
func (k IdentificationRelatedModelKey) Value() (driver.Value, error) { return string(k), nil }

// Scan 实现 sql.Scanner，NULL 置为零值。
func (k *IdentificationRelatedModelKey) Scan(src any) error {
	s, err := scanEnumString(src)
	if err != nil {
		return err
	}
	*k = IdentificationRelatedModelKey(s)
	return nil
}

// Value 实现 driver.Valuer，以字符串写入识别反馈的目标主体模型列。
func (k IdentificationTargetModelKey) Value() (driver.Value, error) { return string(k), nil }

// Scan 实现 sql.Scanner，NULL 置为零值。
func (k *IdentificationTargetModelKey) Scan(src any) error {
	s, err := scanEnumString(src)
	if err != nil {
		return err
	}
	*k = IdentificationTargetModelKey(s)
	return nil
}
