// API 树节点展示辅助：集中节点类型 / 数据类型 / 内置键的文案与配色，
// 供树节点行与右侧节点明细栏共用，避免两处维护同一份映射。
import i18n from "@/utils/i18n";

// NODE_TYPE_METHOD 方法节点类型值：与后端 apitree N_METHOD(5) 一致。
// 方法节点与 API 元信息一一对应，其后的状态码与名称集合都归属于同一条元信息。
export const NODE_TYPE_METHOD = 5;

// NODE_TYPE_ENDPOINT / NODE_TYPE_SEGMENT 端点 / 路径段节点类型值：
// 与后端 apitree N_ENDPOINT(3) / N_SEGMENT(4) 一致，用于在树内逐级累加 API 标识。
export const NODE_TYPE_ENDPOINT = 3;
export const NODE_TYPE_SEGMENT = 4;

// NODE_TYPE_QUERY / NODE_TYPE_REQ_HEADER / NODE_TYPE_RSP_HEADER 名称集合节点类型值：
// 与后端 N_QUERY(6) / N_REQ_HEADER(7) / N_RSP_HEADER(9) 一致。
export const NODE_TYPE_QUERY = 6;
export const NODE_TYPE_REQ_HEADER = 7;
export const NODE_TYPE_RSP_HEADER = 9;

// isTerminalNodeType 判断节点类型在结构上是否不可能有子节点：
// 名称集合节点位于树的最底层，直接子节点数恒为 0，展示该字段没有信息量。
export function isTerminalNodeType(nType: number): boolean {
  return (
    nType === NODE_TYPE_QUERY || nType === NODE_TYPE_REQ_HEADER || nType === NODE_TYPE_RSP_HEADER
  );
}

// VALUE_TYPE_FIX 固定值数据类型：与后端 apitree V_FIX(1) 一致。
// 该类型节点的 key 即字面值，数据类型无额外信息量，展示层省略类型 chip。
export const VALUE_TYPE_FIX = 1;

// NodeTypeMeta 节点类型的文案键与展示色。
interface NodeTypeMeta {
  key: string;
  color: string;
}

// NODE_TYPE_META nType → 文案键与展示色：与后端 N_ROOT(1) ~ N_RSP_HEADER(9) 一一对应。
const NODE_TYPE_META: Record<number, NodeTypeMeta> = {
  1: { key: "root", color: "grey" },
  2: { key: "tenant", color: "deep-purple" },
  3: { key: "endpoint", color: "blue" },
  4: { key: "segment", color: "teal" },
  5: { key: "method", color: "green" },
  6: { key: "query", color: "orange" },
  7: { key: "reqHeader", color: "amber" },
  8: { key: "statusCode", color: "red" },
  9: { key: "rspHeader", color: "brown" },
};

// ValueTypeMeta 数据类型的标签与展示色。
interface ValueTypeMeta {
  label: string;
  color: string;
}

// VALUE_TYPE_META vType → 标签与展示色：标签与后端 MatchLabel 输出一致，
// 颜色按语义分组（固定值、哈希编码、时间、ISO 代码、基础类型等）。
const VALUE_TYPE_META: Record<number, ValueTypeMeta> = {
  1: { label: "<fix>", color: "grey" },
  2: { label: "<md5>", color: "deep-purple" },
  3: { label: "<sha1>", color: "deep-purple" },
  4: { label: "<sha256>", color: "deep-purple" },
  5: { label: "<hex>", color: "deep-purple" },
  6: { label: "<uuid>", color: "deep-purple" },
  7: { label: "<base32>", color: "deep-purple" },
  8: { label: "<base64>", color: "deep-purple" },
  9: { label: "<date>", color: "indigo" },
  10: { label: "<datetime>", color: "indigo" },
  11: { label: "<year_quarter>", color: "indigo" },
  12: { label: "<year_week>", color: "indigo" },
  13: { label: "<country>", color: "cyan" },
  14: { label: "<language>", color: "cyan" },
  15: { label: "<currency>", color: "cyan" },
  16: { label: "<script>", color: "cyan" },
  17: { label: "<locale>", color: "cyan" },
  18: { label: "<filename_extension>", color: "teal" },
  19: { label: "<slug>", color: "teal" },
  1001: { label: "<empty>", color: "grey" },
  1002: { label: "<nil>", color: "grey" },
  1003: { label: "<bool>", color: "amber" },
  1004: { label: "<int>", color: "orange" },
  1005: { label: "<float>", color: "orange" },
  1006: { label: "<str>", color: "blue-grey" },
  1099: { label: "<unknown>", color: "grey" },
};

// INTERNAL_KEY_LABELS 后端内置集合节点的占位键 → 文案键。
// __QUERIES__ / __REQ_HEADERS__ / __RSP_HEADERS__ 只是树内部的固定 Key，
// 直接展示会暴露实现细节，界面统一翻译为可读名称。
const INTERNAL_KEY_LABELS: Record<string, string> = {
  __QUERIES__: "queries",
  __REQ_HEADERS__: "reqHeaders",
  __RSP_HEADERS__: "rspHeaders",
};

// nodeTypeLabel 节点类型文案：未知类型回退原始数值，避免界面出现空白。
export function nodeTypeLabel(nType: number): string {
  const meta = NODE_TYPE_META[nType];
  return meta ? i18n.global.t(`apiAggregation.nodeType.${meta.key}`) : String(nType);
}

// nodeTypeColor 节点类型展示色：未知类型回退中性灰。
export function nodeTypeColor(nType: number): string {
  return NODE_TYPE_META[nType]?.color ?? "grey";
}

// valueTypeMetaOf 数据类型标签与展示色：未知 vType 回退原始数值。
export function valueTypeMetaOf(vType: number): ValueTypeMeta {
  return VALUE_TYPE_META[vType] ?? { label: String(vType), color: "grey" };
}

// nodeDisplayKey 节点展示键：内置集合节点翻译为可读名称，其余节点直接展示 key。
export function nodeDisplayKey(key: string): string {
  const labelKey = INTERNAL_KEY_LABELS[key];
  return labelKey ? i18n.global.t(`apiAggregation.nodeKey.${labelKey}`) : key;
}

// variantDispersionPercent 变体离散度百分比：0~1 的比例换算为 0~100 的整数
export function variantDispersionPercent(dispersion: number): number {
  return Math.round(dispersion * 100);
}
