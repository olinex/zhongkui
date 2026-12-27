import type { SearchIn } from "@/components/@types/table";
import type { BaseModelOut, NormalModelOut } from "@/types";

// RolePermission 角色关联的权限模板条目。
export interface RolePermission extends NormalModelOut {
  target: string;
  action: string;
  scope: string;
}

// GroupRole 用户组关联的角色条目。
export interface GroupRole extends NormalModelOut {
  ownerTenant: string;
  name: string;
  builtin: boolean;
}

// Role 角色详情：归属、名称、描述、内置标记与权限模板。
export interface Role extends NormalModelOut {
  ownerTenant: string;
  name: string;
  description: string;
  builtin: boolean;
  permissions: RolePermission[];
}

export interface UserGroupIn {
  groupName: string;
}

export interface UserCreateIn {
  username: string;
  password: string;
  nickleName: string;
  email: string;
}

export interface UserPasswordResetIn {
  password?: string;
}

export interface UserPasswordResetOut {
  password: string;
}

export interface GroupRoleIn {
  roleName: string;
}

export interface GroupUpdateIn {
  description: string;
}

export interface GroupCreateIn extends GroupUpdateIn {
  name: string;
}

export interface RoleUpdateIn {
  description: string;
}

export interface RoleCreateIn extends RoleUpdateIn {
  name: string;
  /** permissions 创建时直接关联的权限模板；为空表示先建空角色 */
  permissions?: RolePermissionIn[];
}

export interface RolePermissionIn {
  target: string;
  action: string;
}

export interface TenantUpdateIn {
  description: string;
}

export interface TenantCreateIn extends TenantUpdateIn {
  name: string;
  // invite 是否在开通时同时生成一条租户管理员邀请码；生成的码在创建响应中一次性返回
  invite?: boolean;
}

// InvitationCreateIn 签发租户邀请的入参。
export interface InvitationCreateIn {
  /** 兑换后加入的用户组名，按当前租户解析 */
  groupName: string;
  /** 指定受邀账号的 UnionID；留空表示「持码即可兑换」 */
  invitedUnionID?: string;
  /** 过期时间（ISO 8601）；留空表示永不过期 */
  expiresAt?: string;
}

export interface InvitationCreateOut {
  /** 兑换码，仅在签发响应中返回，需人工转达给受邀者 */
  code: string;
}

// InvitationOut 单条租户邀请：兑换码对管理员可见（需人工转达），不做遮蔽。
export interface InvitationOut extends BaseModelOut {
  code: string;
  groupName: string;
  /** 指定受邀账号；为空表示持码即可兑换 */
  invitedUnionID: string;
  expiresAt: string | null;
  usedAt: string | null;
  /** 实际兑换的账号；未兑换为空 */
  usedByUnionID: string;
  revokedAt: string | null;
}

export interface CapturerConfigIn {
  device: string;
  snapLen: number;
  promisc: boolean;
  timeout: number;
  bpfExpr: string;
  enabled: boolean;
}

export interface CapturerCreateIn {
  tenant: string;
  name: string;
  version: string;
  config: CapturerConfigIn;
}

// CapturerStatusItemOut 单个采集器资源运行状态项。
export interface CapturerStatusItemOut {
  tenant: string;
  name: string;
  version: string;
  sessionID: string;
  // 运行状态短键（running / stopped），经 model.capturer.option.status.* 渲染标签。
  status: string;
  configVersion: number;
  globalVersion: number;
  lastSeen: string;
}

// CapturerStatusListOut 采集器运行状态列表出参。
export interface CapturerStatusListOut {
  items: CapturerStatusItemOut[];
}

// 标签规则
// TagRuleKind 规则类别：tag 标签规则 / client_identity 客户端标识规则 / user_identity 用户标识规则。
// 创建后不可变（更新与回滚入参不含该字段），身份规则契约产出 identity 而非 tags
export type TagRuleKind = "tag" | "client_identity" | "user_identity";

export interface TagRuleCreateIn {
  name: string;
  description: string;
  model: string;
  kind: TagRuleKind;
  rego: string;
  enabled: boolean;
}

export interface TagRuleUpdateIn {
  description: string;
  rego: string;
  enabled: boolean;
}

export interface TagRuleValidateIn {
  rego: string;
  model?: string;
  /** kind 规则类别：决定契约校验的输出规则名（tag 校验 tags，身份规则校验 identity） */
  kind?: TagRuleKind;
}

export interface TagRuleModelIn {
  model: string;
}

export interface TagRuleDryRunIn {
  /** 候选规则名称，草稿阶段可为空（后端以占位名兜底） */
  name?: string;
  model: string;
  /** kind 规则类别：身份规则按 identity 契约编译并输出提取到的标识值 */
  kind?: TagRuleKind;
  rego: string;
  input: Record<string, unknown>;
}

// 标签规则样本
export interface TagRuleSampleCreateIn {
  model: string;
  name: string;
  description?: string;
  input: Record<string, unknown>;
}

export interface TagRuleSampleUpdateIn {
  name: string;
  description: string;
}

// 标签事件规则
// 规则即主体：主体（目标模型 / 标签维度 / 维度值 / 两个标识细分开关）由规则入参承载，
// 条件只描述在该主体上的判定口径，不再重复携带主体字段。
export interface TagEventRuleSubjectIn {
  /** model 规则主体的目标模型类型键 */
  model: string;
  /** dimension 规则主体的标签维度 */
  dimension: string;
  /** item 规则主体的标签维度具体值，空串表示该维度值不限 */
  item: string;
  /** subdivideClientID 是否按客户端标识细分事件实例（未开启即不叠加该轴） */
  subdivideClientID: boolean;
  /** subdivideUserID 是否按用户标识细分事件实例（未开启即不叠加该轴） */
  subdivideUserID: boolean;
}

export interface TagEventRuleConditionIn {
  name: string;
  /** 窗口，形如时长字符串（如 "5m"） */
  window: string;
  threshold: number;
  expression: string;
  enabled: boolean;
  description: string;
}

export interface TagEventRuleCreateIn extends TagEventRuleSubjectIn {
  name: string;
  description: string;
  matchAll: boolean;
  /** suppressWindow 以纳秒为单位（前端按分钟换算） */
  suppressWindow: number;
  enabled: boolean;
  /** notificationGroupID 规则绑定的通知组 ID，缺省表示未绑定（使用租户默认组） */
  notificationGroupID?: number;
  /** notificationTargetID 规则直绑的通知目标 ID，缺省表示未直绑目标；与通知组互斥 */
  notificationTargetID?: number;
  conditions: TagEventRuleConditionIn[];
}

export interface TagEventRuleUpdateIn {
  description: string;
  matchAll: boolean;
  /** suppressWindow 以纳秒为单位（前端按分钟换算） */
  suppressWindow: number;
  enabled: boolean;
  /** notificationGroupID 规则绑定的通知组 ID，缺省表示未绑定（使用租户默认组） */
  notificationGroupID?: number;
  /** notificationTargetID 规则直绑的通知目标 ID，缺省表示未直绑目标；与通知组互斥 */
  notificationTargetID?: number;
  conditions: TagEventRuleConditionIn[];
}

export interface TagEventRuleValidateIn {
  expression: string;
}

export interface TagEventRuleDryRunIn extends TagEventRuleSubjectIn {
  name: string;
  matchAll: boolean;
  enabled: boolean;
  conditions: TagEventRuleConditionIn[];
}

// 批量操作
export type FlexIDs = number | number[];
export type FlexUnionIds = string | string[];
export type FlexNames = string | string[];

export interface BatchFailureReasonOut {
  /** 业务错误码（与响应体顶层 code 同一套编码） */
  code: number;
  /** 业务错误码对应的本地化摘要 */
  summary: string;
  /** 失败详情（本地化文案、校验错误映射等），无详情时不出现 */
  details?: unknown;
}

export interface BatchFailureOut {
  id: string;
  reason: BatchFailureReasonOut;
}

export interface BatchResultOut {
  succeeded: number;
  failed: BatchFailureOut[];
}

// ---- 标签事件记录 ----
// TagEventRecordItem 标签事件记录项
export interface TagEventRecordItem {
  id: number;
  createdAt: string;
  updatedAt: string;
  ruleID: number;
  ruleName: string;
  matchAll: boolean;
  status: string;
  detectedAt: string;
}

// TagEventRecordListOut 标签事件记录列表出参
export interface TagEventRecordListOut {
  items: TagEventRecordItem[];
  total: number;
}

// TagEventRecordHitOut 标签事件命中明细项
export interface TagEventRecordHitOut {
  id: number;
  conditionName: string;
  model: string;
  dimension: string;
  item: string;
  /** clientId 命中分组的客户端标识；恒非空，未提取到标识或该条件未按客户端标识细分时为 anonymous */
  clientId: string;
  /** userId 命中分组的用户标识；恒非空，未提取到标识或该条件未按用户标识细分时为 anonymous */
  userId: string;
  count: number;
  threshold: number;
  window: string;
  ids: string[];
}

// TagEventRecordHitRecordsIn 标签事件命中条件原始数据反查入参
// model/ids 来自详情命中明细；createdAtFrom/createdAtTo 为原始记录入库时间预筛范围
// （前端由事件检测时间 detectedAt 与条件窗口 window 推导），
// 用于后端 ClickHouse created_at 分区裁剪（http_transports 按小时分区）
export interface TagEventRecordHitRecordsIn {
  model: string;
  ids: string[];
  createdAtFrom: string;
  createdAtTo: string;
}

// TagEventRecordHitRecordsOut 标签事件命中条件原始数据反查出参
// items 为命中条件对应的原始数据明细行（http_transports 全字段，键与流量列表一致）
export interface TagEventRecordHitRecordsOut {
  items: Record<string, unknown>[];
}

// TagEventRecordSendOut 标签事件关联的通知发送记录项
export interface TagEventRecordSendOut {
  id: number;
  targetID: number;
  targetName: string;
  channelID: number;
  channelName: string;
  channelType: string;
  status: string;
  messageID: string;
  error: string;
  payload: string;
  notifiedAt: string | null;
}

// TagEventRecordDetailOut 标签事件记录详情出参
export interface TagEventRecordDetailOut {
  id: number;
  createdAt: string;
  updatedAt: string;
  ruleID: number;
  ruleName: string;
  matchAll: boolean;
  status: string;
  dedupKey: string;
  detectedAt: string;
  hits: TagEventRecordHitOut[];
  sends: TagEventRecordSendOut[];
}

// TagEventRecordSearchIn 标签事件记录搜索入参
// 过滤字段命名与后端 search.go 的 TagEventRecordListGetFilterBy 一致
export interface TagEventRecordSearchIn extends SearchIn {
  search?: string;
  status?: string;
  matchAll?: boolean;
  ruleName?: string;
  createdAt?: string;
  updatedAt?: string;
  detectedAt?: string;
}
