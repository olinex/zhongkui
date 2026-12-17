import type { AxiosPromise } from "axios";
import { getResponse, request } from "./base";

import { BackendDataType } from "@/types";
import type { FieldMeta, MetaOut } from "@/components/@types/meta";
import type { SearchIn } from "@/components/@types/table";
import { EnumClass, enumEntryOf } from "@/utils/enums";
import { fieldRenderTypeOfMeta } from "@/utils/meta";
import type {
  ApiMetaTagStatsIn,
  ApiTreeChildrenIn,
  DimensionListIn,
  FingerprintTagStatsIn,
  PlaintextCryptoIn,
  PlaintextS3In,
  TrafficDetailIn,
  TrafficType,
} from "./@types/traffic";

// trafficFieldMetasCache 流量类型 → 列表 OPTIONS 自省字段元信息（按 JSON 字段名索引）缓存
const trafficFieldMetasCache = new Map<TrafficType, Promise<Record<string, FieldMeta>>>();

// trafficFieldMetasOf 取该流量类型的列表字段元信息：来源为 OPTIONS 的 meta.bodyOutput，
// 字段展示语义（kind）与数据类型均由后端 Out 结构体声明，前端不再维护重复字段清单；
// 自省失败时不缓存并回退空对象，下次调用重新拉取。
export function trafficFieldMetasOf(type: TrafficType): Promise<Record<string, FieldMeta>> {
  const cached = trafficFieldMetasCache.get(type);
  if (cached) {
    return cached;
  }
  const pending = new Promise<Record<string, FieldMeta>>((resolve) => {
    const failed = async (): Promise<void> => {
      trafficFieldMetasCache.delete(type);
      resolve({});
    };
    void getResponse<MetaOut>(
      trafficListOptions(type),
      async (rsp) => {
        const metas: Record<string, FieldMeta> = {};
        for (const field of rsp.data.meta?.POST?.bodyOutput?.fields ?? []) {
          metas[field.name] = field;
        }
        resolve(metas);
      },
      failed,
      failed,
      failed,
    );
  });
  trafficFieldMetasCache.set(type, pending);
  return pending;
}

// trafficKindKeysOf 按展示语义 kind（crypto / s3）取字段名集合
async function trafficKindKeysOf(type: TrafficType, kind: string): Promise<Set<string>> {
  const metas = await trafficFieldMetasOf(type);
  return new Set(
    Object.values(metas)
      .filter((field) => field.kind === kind)
      .map((field) => field.name),
  );
}

// trafficCryptoKeysOf 加密字段集合（Out 字段 form:"kind=crypto" 声明）
export const trafficCryptoKeysOf = (type: TrafficType): Promise<Set<string>> =>
  trafficKindKeysOf(type, "crypto");

// trafficS3KeysOf S3 对象字段集合（Out 字段 form:"kind=s3" 声明）
export const trafficS3KeysOf = (type: TrafficType): Promise<Set<string>> =>
  trafficKindKeysOf(type, "s3");

// trafficFieldTypesOf 字段渲染类型映射：由 OPTIONS 自省推导，替代前端硬编码字段类型表
export async function trafficFieldTypesOf(
  type: TrafficType,
): Promise<Record<string, BackendDataType>> {
  const metas = await trafficFieldMetasOf(type);
  return Object.fromEntries(
    Object.entries(metas).map(([name, meta]) => [name, fieldRenderTypeOfMeta(meta)]),
  );
}

// trafficModelSymbols 流量类型 → tagRuleModel 枚举符号名（key）：这里只声明两者的对应关系，
// 枚举值（目标模型的完整类型键）由后端枚举注册表下发，前端不书写模型类型键字面量。
const trafficModelSymbols: Partial<Record<TrafficType, string>> = {
  "http-transport": "httpTransport",
  "http2-transport": "http2Transport",
};

// trafficModelKeyOf 流量类型 → 目标模型类型键（tagRuleModel 的 value）；未缓存或未登记返回 undefined。
// 供「收藏样例」与反馈入口使用，未登记模型的类型不显示入口。
export const trafficModelKeyOf = (type: TrafficType): string | undefined =>
  enumEntryOf(EnumClass.tagRuleModel, trafficModelSymbols[type] ?? "")?.value;

// trafficTypeFromModelKey 目标模型类型键 → 流量类型（trafficModelKeyOf 的逆映射）；
// 未知类型返回 undefined，调用方据此跳过加密/S3 字段识别等依赖模型的能力
export function trafficTypeFromModelKey(typeKey: string): TrafficType | undefined {
  return (Object.keys(trafficModelSymbols) as TrafficType[]).find(
    (trafficType) => trafficModelKeyOf(trafficType) === typeKey,
  );
}

// trafficListGet 流量列表（分页 + 排序 + 过滤）
export function trafficListGet(type: TrafficType, data: SearchIn): AxiosPromise {
  return request.post(`/traffic/${type}/list`, data);
}

// trafficDetailGet 流量行详情查询（租户取自 X-Tenant 请求头，按 id 获取单条全字段记录），
// 列表仅返回投影字段，行详情对话框/收藏样例/堆栈下钻经此接口补齐全字段
export function trafficDetailGet(type: TrafficType, data: TrafficDetailIn): AxiosPromise {
  return request.post(`/traffic/${type}/detail`, data);
}

// trafficListOptions 流量列表元信息（可过滤字段/可排序字段），
// 供高级筛选条件编辑器（ExpressionField）动态渲染各类型可筛选字段与动作
export function trafficListOptions(type: TrafficType): AxiosPromise {
  return request.options(`/traffic/${type}/list`);
}

// trafficStackListGet HTTP 传输关联网络堆栈列表（分页 + 排序 + 过滤）
// 以 HttpTransport 的 traceID + 时间范围查询组成该 TCP 流的全部网络堆栈记录；
// 前端借助 HttpTransport.AppTailer 的 payload offset 与记录的
// payloadStartOffset/payloadEndOffset 相交，高亮请求/响应对应的数据包
export function trafficStackListGet(data: SearchIn): AxiosPromise {
  return request.post("/traffic/http-transport/stack/list", data);
}

// plaintextCryptoGet 加密字段明文解密（全局通用接口）
// model 为模型注册名、field 为字段名，二者与后端权限点 object（plaintext:crypto:{model}:{field}）对应；
// 响应为原始字节流，不走 getResponse 的 JSON 成功回调，由调用方直接处理 ArrayBuffer
export function plaintextCryptoGet(data: PlaintextCryptoIn): AxiosPromise {
  return request.post("/plaintext/crypto", data, {
    headers: {
      Accept: "application/octet-stream",
    },
    responseType: "arraybuffer",
  });
}

// plaintextS3Get S3 body 明文读取（全局通用接口）
// 响应为原始字节流，不走 getResponse 的 JSON 成功回调，由调用方直接处理 ArrayBuffer
export function plaintextS3Get(data: PlaintextS3In): AxiosPromise {
  return request.post("/plaintext/s3", data, {
    headers: {
      Accept: "application/octet-stream",
    },
    responseType: "arraybuffer",
  });
}

// apiMetaListGet API 元信息列表（分页 + 排序 + 过滤）
// 数据来源为 http_api_meta_head 快照，仅返回 X-Tenant 请求头对应租户的记录
export function apiMetaListGet(data: SearchIn): AxiosPromise {
  return request.post("/traffic/api-meta/list", data);
}

// apiMetaListOptions API 元信息列表元信息（可过滤字段 / 可排序字段），供 SearchTable 自省
export function apiMetaListOptions(): AxiosPromise {
  return request.options("/traffic/api-meta/list");
}

// apiTreeChildren API 树子节点懒加载：parentID 缺省或为空时返回当前租户首层（端点层），
// 否则返回该父节点的直接子节点，并以 childsCount 给出直接子节点数量
export function apiTreeChildren(data: ApiTreeChildrenIn): AxiosPromise {
  return request.post("/traffic/api-tree/children", data);
}

// apiMetaTagStats API 元信息标签统计：一次请求返回标签词云与标签命中次数时序热力图
export function apiMetaTagStats(data: ApiMetaTagStatsIn): AxiosPromise {
  return request.post("/traffic/api-meta/tag-stats", data);
}

// apiMetaSummary API 聚合页面级汇总：API 总数、命中总次数、平均 / 最高命中与活跃 API 数量
// 统计口径为 http_api_meta_head 快照，无请求体（租户由 X-Tenant 请求头固定附加）
export function apiMetaSummary(): AxiosPromise {
  return request.post("/traffic/api-meta/summary", {});
}

// dimensionListGet 通用维度聚合列表（按维度值分组，分页 + 排序 + 过滤）
// 维度是必选过滤条件（filterBy.dimension 等值），指纹页传客户端 / 服务端维度，未来其它维度页复用同一接口
export function dimensionListGet(data: DimensionListIn): AxiosPromise {
  return request.post("/traffic/dimension/list", data);
}

// dimensionListOptions 通用维度列表元信息（可过滤 / 可排序字段），各维度共用。
// dimension 是接口的必选过滤字段、由页面按当前 tab 固定注入，这里从筛选字段中剔除，
// 避免它以用户可编辑的筛选项出现（用户改动会被页面注入值覆盖，产生误导）。
export async function dimensionListOptions(): AxiosPromise {
  const rsp = await request.options("/traffic/dimension/list");
  const options = rsp.data?.data as MetaOut | undefined;
  if (options) {
    options.filterBy = options.filterBy.filter((item) => item.name !== "dimension");
  }
  return rsp;
}

// fingerprintTagStats 单个指纹签名的标签统计：一次请求返回标签词云与命中次数时序热力图
export function fingerprintTagStats(data: FingerprintTagStatsIn): AxiosPromise {
  return request.post("/traffic/fingerprint/tag-stats", data);
}

// dimensionSummary 通用维度汇总：按维度返回维度值数量与命中总次数；
// protocol 为协议范围（http1 / http2），缺省同时统计两种协议
export function dimensionSummary(dimensions: string[], protocol?: string): AxiosPromise {
  return request.post("/traffic/dimension/summary", { dimensions, protocol });
}
