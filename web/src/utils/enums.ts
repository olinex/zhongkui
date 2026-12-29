import { useEnumsStore } from "@/stores/enums";
import i18n from "@/utils/i18n";

// 类型
import type { EnumEntryOut } from "@/apis/enums";
import type { ApiMeta } from "@/components/@types/meta";
import { fieldMetaOfMeta } from "@/utils/meta";

// EnumClass 枚举类名常量（与后端 enum 注册表类名一一对应，消费点统一引用避免手写字面量）
export const EnumClass = {
  channelType: "channelType",
  notificationEvent: "notificationEvent",
  notificationRecordStatus: "notificationRecordStatus",
  tagAlertStatus: "tagAlertStatus",
  datasourceType: "datasourceType",
  datasourceStruct: "datasourceStruct",
  tagRuleModel: "tagRuleModel",
  // 标签规则类别（归属 internal/models）：tag / client_identity / user_identity
  tagRuleKind: "tagRuleKind",
  tagEventDimension: "tagEventDimension",
  templateScope: "templateScope",
  notificationSource: "notificationSource",
  language: "language",
  httpMethod: "httpMethod",
  httpVersion: "httpVersion",
  llmModelKind: "llmModelKind",
  llmSlot: "llmSlot",
  // 融合策略（归属 internal/domain/ai/retrieval，参数 retrieval.fusion）：rrf / weighted
  fusionStrategy: "fusionStrategy",
  mcpTransport: "mcpTransport",
  llmToolSource: "llmToolSource",
  agentSkillSource: "agentSkillSource",
  evalStage: "evalStage",
  evalStageStatus: "evalStageStatus",
  diagnosisCategory: "diagnosisCategory",
  chunkUnitKind: "chunkUnitKind",
  // 知识库文档来源格式（归属 internal/pkg/docconv）与处理状态（归属 internal/models/ai）
  documentFormat: "documentFormat",
  knowledgeDocStatus: "knowledgeDocStatus",
  agentKind: "agentKind",
  // 对话模型接口形态（归属 internal/pkg/llm）：chat / responses
  llmAPIMode: "llmAPIMode",
  memoryKind: "memoryKind",
  memoryStatus: "memoryStatus",
  // 租户生命周期状态（归属 internal/models/core）：active / suspended
  tenantStatus: "tenantStatus",
  // HTTP 指纹设备类别（归属 internal/models）：mobile / desktop / server / iot / unknown
  deviceCategory: "deviceCategory",
  // 客户端工具调用的审核重要级（归属 internal/ai）与会话级审核阀门（归属 internal/models/ai）
  auditLevel: "auditLevel",
  reviewValve: "reviewValve",
  // 会话交互主状态 / 子状态（归属 internal/models/ai）：状态唯一权威来源，label 由后端枚举注册表下发
  agentInteractionState: "agentInteractionState",
  agentInteractionSubstate: "agentInteractionSubstate",
  // 报告运行状态（归属 internal/models/ai）：running / success / failed
  periodicReportRunStatus: "periodicReportRunStatus",
  // 任务类型（归属 internal/worker）：取值空间为任务处理器注册表
  taskType: "taskType",
  // API 树节点类型 / 节点值类型（归属 internal/apitree/http）：key 为符号名、value 为数值常量，
  // 前端不硬编码数值，结构性判断经 enumValueOf 把符号名解析为数值后比较
  apiNodeType: "apiNodeType",
  apiValueType: "apiValueType",
  // API 协议标识（归属 internal/apitree/http）：key 与 value 同为协议标识 http1 / http2，
  // 协议文案由后端枚举注册表下发，前端不维护本地文案副本
  apiProtocol: "apiProtocol",
  // 配置变更域（归属 internal/pkg/hotsync）：datasource / tagrule / rbac / apitree / ai
  hotSyncScope: "hotSyncScope",
  // 访问密钥领域与技能输入字段类型（取值与文案均由后端枚举注册表下发）
  accessKeyDomain: "accessKeyDomain",
  skillInputFieldType: "skillInputFieldType",
  // 识别闭环（归属 internal/domain/feedbackloop）：识别域 / 反馈判定 / 反馈来源
  identificationDomain: "identificationDomain",
  identificationVerdict: "identificationVerdict",
  identificationFeedbackSource: "identificationFeedbackSource",
  // 平台模型键（归属 internal/models）：全部数据库结构体的完整类型键，Key 为小驼峰短展示键
  modelKey: "modelKey",
  // 识别反馈相关主体记录模型键（归属 internal/models/core）：传输记录 / 标签事件记录
  identificationRelatedModel: "identificationRelatedModel",
  // 识别反馈目标主体模型键（归属 internal/models/core）：标签规则 / 标签事件规则 / API 元信息
  identificationTargetModel: "identificationTargetModel",
  // 识别埋点的阶段 / 结果与周期评估维度（归属 internal/domain/metrics）
  identificationStage: "identificationStage",
  identificationOutcome: "identificationOutcome",
  // 指标计量单位（归属 internal/pkg/base）：次 / 条 / 个 / 秒 / 毫秒 / 比例 / 批次 / 分
  metricUnit: "metricUnit",
} as const;

// currentLang 当前语言（i18n locale value，如 zh-Hans / en）
const currentLang = (): string => String(i18n.global.locale.value);

// enumFieldTypeOfMeta 从列表接口自省响应（MetaOut）的 bodyOutput 中取字段的枚举类名（enumType）；
// 未注册枚举或字段不存在时返回 undefined，前端据此回退为普通文本筛选项。
export const enumFieldTypeOfMeta = (meta: ApiMeta | undefined, field: string): string | undefined =>
  fieldMetaOfMeta(meta, field)?.enumType;

// ensureEnum 确保某枚举类已按当前语言缓存（页面挂载/选项构造前调用；store 内部在途去重）
export const ensureEnum = (type: string): Promise<void> =>
  useEnumsStore().ensure(type, currentLang());

// enumEntriesOf 取某枚举类当前语言条目；未缓存返回 undefined
export const enumEntriesOf = (type: string): EnumEntryOut[] | undefined =>
  useEnumsStore().entries(type, currentLang());

// enumLabelOf 按 value 或 key 解析 label（value 优先匹配，再 key）；未命中回退原始值字符串。
// 响应式：读取的是 store 响应式缓存，缓存到达后引用处自动刷新。
export const enumLabelOf = (type: string, value: string | number | null | undefined): string =>
  useEnumsStore().labelOf(type, value, currentLang());

// enumKeyOf 按 value 或 key 反查符号名（value 优先匹配，再 key）；未缓存或未命中返回 undefined。
// 供「以符号名为键」的本地配置（如展示配色）使用：数值取值空间由后端枚举决定，前端不硬编码数值。
export const enumKeyOf = (
  type: string,
  value: string | number | null | undefined,
): string | undefined => {
  const str = String(value ?? "");
  const entries = useEnumsStore().entries(type, currentLang());
  const entry = entries?.find((e) => e.value === str) ?? entries?.find((e) => e.key === str);
  return entry?.key;
};

// enumEntryOf 按符号名（key）取枚举条目；未缓存或未命中返回 undefined。
// 供 value 非数值的枚举类按符号定位（如 tagRuleModel 的 value 为完整模型类型键）。
export const enumEntryOf = (type: string, key: string): EnumEntryOut | undefined =>
  useEnumsStore()
    .entries(type, currentLang())
    ?.find((e) => e.key === key);

// enumValueOf 按符号名（key）解析枚举条目的数值（后端常量的十进制字符串）；未命中返回 undefined。
// 结构性判断（如「是否方法节点」「值类型是否固定值」）据此比较，后端插入新常量导致的数值位移
// 无需改前端；枚举缓存尚未到达时返回 undefined，调用方应保守处理并在缓存到达后重新求值。
export const enumValueOf = (type: string, key: string): number | undefined => {
  const entry = useEnumsStore()
    .entries(type, currentLang())
    ?.find((e) => e.key === key);
  if (!entry) {
    return undefined;
  }
  const numeric = Number(entry.value);
  return Number.isFinite(numeric) ? numeric : undefined;
};

// enumOptionsOf 构造 v-select 下拉选项（value=枚举存储值，title=label）
export const enumOptionsOf = (type: string): Array<{ title: string; value: string }> =>
  (useEnumsStore().entries(type, currentLang()) ?? []).map((e) => ({
    title: e.label,
    value: e.value,
  }));
