// 配置同步（config sync）面板出/入参类型。
// 字段与后端 internal/manager/views/admin/configsync.go 的 In/Out 结构体 json tag 一一对应。
import type { SearchIn, SearchOut } from "@/components/@types/table";

// ConfigSyncChannelSummaryOut 面板顶部指标块：通道数、健康通道数、落后实例总数与 24h 变更数。
export interface ConfigSyncChannelSummaryOut {
  channelCount: number;
  healthyChannels: number;
  laggingInstances: number;
  events24h: number;
}

// ConfigSyncInstanceOut 单个实例在单个配置域上的运行状态。
export interface ConfigSyncInstanceOut {
  instance: string;
  role: string;
  appliedRev: number;
  // lastEventAt / lastResyncAt 为 RFC3339 时间；从未发生时后端下发零值时间
  lastEventAt: string;
  lastResyncAt: string;
  pendingKeys: number;
  failures: number;
  degraded: boolean;
  lastError: string;
}

// ConfigSyncChannelOut 单个配置通道的明细：最新 revision、落后量与订阅实例状态。
export interface ConfigSyncChannelOut {
  // scope 配置域标识（datasource / tagrule / rbac / apitree / ai）
  scope: string;
  latestRevision: number;
  maxLag: number;
  degradedInstances: number;
  laggingInstances: number;
  lastEventAt: string;
  lastResyncAt: string;
  healthy: boolean;
  instances: ConfigSyncInstanceOut[];
}

// ConfigSyncChannelListOut 通道列表接口出参：顶部指标 + 每通道明细。
export interface ConfigSyncChannelListOut {
  summary: ConfigSyncChannelSummaryOut;
  items: ConfigSyncChannelOut[];
}

// ConfigSyncEventSearchIn 审计事件搜索入参：继承通用 SearchIn（分页、排序、filterBy 过滤、
// 关键词与字段投影）；过滤字段名与后端 views.ConfigSyncEventListGetFilterBy 一致。
export type ConfigSyncEventSearchIn = SearchIn;

// ConfigSyncEventOut 单条配置变更审计事件。
export interface ConfigSyncEventOut {
  id: number;
  scope: string;
  // tenant 变更影响的租户，空字符串表示平台级变更
  tenant: string;
  // changeKey 精准收敛键，空字符串表示全量信号
  changeKey: string;
  revision: number;
  source: string;
  role: string;
  reason: string;
  occurredAt: string;
}

// ConfigSyncEventListOut 审计事件列表出参：标准搜索输出（总数 + 当前页字段投影项）。
export type ConfigSyncEventListOut = SearchOut<ConfigSyncEventOut>;

// ConfigSyncResyncIn 手动全量重同步入参：scope 只能是已注册的配置域之一。
export interface ConfigSyncResyncIn {
  scope: string;
}
