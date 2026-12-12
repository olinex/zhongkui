// 配置同步（config sync）监控面板接口。
import type { AxiosPromise } from "axios";

import { request } from "./base";
import type { ConfigSyncEventSearchIn, ConfigSyncResyncIn } from "./@types/configSync";

// configSyncChannelListGet 读取各配置通道的最新 revision、实例落后量与运行状态汇总。
export function configSyncChannelListGet(): AxiosPromise {
  return request.post("/admin/configsync/channel/list", {});
}

// configSyncEventListGet 按标准搜索入参分页读取配置变更审计事件（缺省按发生时间倒序）。
export function configSyncEventListGet(data: ConfigSyncEventSearchIn): AxiosPromise {
  return request.post("/admin/configsync/event/list", data);
}

// configSyncResync 向指定配置域发布一次全量重同步信号，由全部订阅进程各自读库收敛。
export function configSyncResync(data: ConfigSyncResyncIn): AxiosPromise {
  return request.post("/admin/configsync/resync", data);
}

// 复导出类型，方便消费方按需 import。
export type {
  ConfigSyncChannelListOut,
  ConfigSyncChannelOut,
  ConfigSyncChannelSummaryOut,
  ConfigSyncEventSearchIn,
  ConfigSyncEventListOut,
  ConfigSyncEventOut,
  ConfigSyncInstanceOut,
  ConfigSyncResyncIn,
} from "./@types/configSync";
