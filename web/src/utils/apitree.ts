// API 树节点展示辅助：节点类型 / 值类型的文案与取值空间由后端枚举类（apiNodeType / apiValueType）
// 下发，前端只保留「符号名 → 展示色」与内置键文案，供树节点行与右侧节点明细栏共用。
// 结构性判断（方法节点、名称集合节点、固定值类型）一律先把符号名解析为数值再比较，
// 后端插入新常量（如协议层 N_PROTOCOL）导致的数值位移因此不需要改前端。
import { EnumClass, enumKeyOf, enumLabelOf, enumValueOf } from "@/utils/enums";
import i18n from "@/utils/i18n";

// isNodeType 节点类型判断：由枚举条目把符号名解析为数值后与节点自身 nType 比较；
// 枚举缓存尚未到达时解析不出数值，保守返回 false（不展开、不省略），
// 缓存到达后读取的是响应式 store，引用处会自动重新求值校正。
export function isNodeType(nType: number, key: string): boolean {
  return enumValueOf(EnumClass.apiNodeType, key) === nType;
}

// isMethodNodeType 是否为方法节点：方法节点与 API 元信息一一对应，其后的状态码与名称集合
// 都归属于同一条元信息，树内不再展开。
export function isMethodNodeType(nType: number): boolean {
  return isNodeType(nType, "method");
}

// isEndpointNodeType 是否为端点节点：树内逐级累加 API 标识的起点。
export function isEndpointNodeType(nType: number): boolean {
  return isNodeType(nType, "endpoint");
}

// isSegmentNodeType 是否为路径段节点：API 标识按路径段逐级追加。
export function isSegmentNodeType(nType: number): boolean {
  return isNodeType(nType, "segment");
}

// isProtocolNodeType 是否为协议层节点：协议（http1 / http2）是 API 身份的一部分，
// 在树中作为「端点 → 路径段 → 协议 → 方法」的分组层展示，不属于 API 路径，也不对应流量记录。
export function isProtocolNodeType(nType: number): boolean {
  return isNodeType(nType, "protocol");
}

// TERMINAL_NODE_TYPE_KEYS 名称集合节点的符号名：位于树的最底层，直接子节点数恒为 0，
// 展示该字段没有信息量。
const TERMINAL_NODE_TYPE_KEYS = ["query", "reqHeader", "rspHeader"];

// isTerminalNodeType 判断节点类型在结构上是否不可能有子节点（名称集合节点）。
export function isTerminalNodeType(nType: number): boolean {
  return TERMINAL_NODE_TYPE_KEYS.some((key) => isNodeType(nType, key));
}

// isFixedValueType 是否为固定值数据类型（fix）：该类型节点的 key 即字面值，
// 数据类型无额外信息量，展示层省略类型 chip、API 标识直接取 key。
export function isFixedValueType(vType: number): boolean {
  return enumValueOf(EnumClass.apiValueType, "fix") === vType;
}

// NODE_TYPE_COLORS 节点类型展示色：以枚举符号名为键（颜色不属于枚举语义，故仍在前端维护）；
// 未登记符号名回退中性灰，新增节点类型只需后端注册枚举条目。
const NODE_TYPE_COLORS: Record<string, string> = {
  root: "grey",
  tenant: "deep-purple",
  endpoint: "blue",
  segment: "teal",
  protocol: "purple",
  method: "green",
  query: "orange",
  reqHeader: "amber",
  statusCode: "red",
  rspHeader: "brown",
};

// VALUE_TYPE_COLORS 值类型展示色：同样以枚举符号名为键，
// 颜色按语义分组（固定值、哈希编码、时间、ISO 代码、基础类型等）。
const VALUE_TYPE_COLORS: Record<string, string> = {
  fix: "grey",
  md5: "deep-purple",
  sha1: "deep-purple",
  sha256: "deep-purple",
  hex: "deep-purple",
  uuid: "deep-purple",
  base32: "deep-purple",
  base64: "deep-purple",
  date: "indigo",
  datetime: "indigo",
  yearQuarter: "indigo",
  yearWeek: "indigo",
  country: "cyan",
  language: "cyan",
  currency: "cyan",
  script: "cyan",
  locale: "cyan",
  filenameExtension: "teal",
  slug: "teal",
  empty: "grey",
  nil: "grey",
  bool: "amber",
  int: "orange",
  float: "orange",
  string: "blue-grey",
  unknown: "grey",
};

// INTERNAL_KEY_LABELS 后端内置集合节点的占位键 → 文案键。
// __QUERIES__ / __REQ_HEADERS__ / __RSP_HEADERS__ 只是树内部的固定 Key，
// 直接展示会暴露实现细节，界面统一翻译为可读名称。
const INTERNAL_KEY_LABELS: Record<string, string> = {
  __QUERIES__: "queries",
  __REQ_HEADERS__: "reqHeaders",
  __RSP_HEADERS__: "rspHeaders",
};

// nodeTypeLabel 节点类型文案：经后端枚举类 apiNodeType 按数值解析（value 命中枚举条目），
// 枚举缓存尚未到达或后端新增了前端未知的类型时回退原始数值，界面不出现空白。
export function nodeTypeLabel(nType: number): string {
  return enumLabelOf(EnumClass.apiNodeType, nType);
}

// nodeTypeColor 节点类型展示色：先由枚举条目把数值还原为符号名，再按符号名取色；未知类型回退中性灰。
export function nodeTypeColor(nType: number): string {
  const key = enumKeyOf(EnumClass.apiNodeType, nType);
  return (key ? NODE_TYPE_COLORS[key] : undefined) ?? "grey";
}

// ValueTypeMeta 数据类型的标签与展示色。
interface ValueTypeMeta {
  label: string;
  color: string;
}

// valueTypeMetaOf 数据类型标签与展示色：标签取自后端枚举类 apiValueType（与后端 MatchLabel 输出一致），
// 颜色按符号名取；未知 vType 回退原始数值。
export function valueTypeMetaOf(vType: number): ValueTypeMeta {
  const key = enumKeyOf(EnumClass.apiValueType, vType);
  return {
    label: enumLabelOf(EnumClass.apiValueType, vType),
    color: (key ? VALUE_TYPE_COLORS[key] : undefined) ?? "grey",
  };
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
