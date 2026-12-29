import type { FilterByItem, SearchIn } from "@/components/@types/table";

// TrafficType 流量审计支持的数据类型（对应后端 /api/v1/traffic/{type} 路由段）
export type TrafficType = "ipv4-tcp" | "ipv6-tcp" | "http-transport" | "http2-transport";

// TrafficListItem 流量列表项（列表接口直接返回全部字段）
// 表头默认列出常用审计字段，其余字段（密文/S3 对象键/指纹细项等）经索引签名访问，
// 供行详情对话框直接展示，无需再发起详情请求
export interface TrafficListItem {
  tenant: string;
  timestamp: string;
  createdAt: string;
  sessionID: string;
  tcpStreamID?: string | null;
  traceID?: string | null;
  capture?: string | null;
  version?: string | null;
  // ipv4-tcp / ipv6-tcp 网络层字段
  ipv4Src?: string | null;
  ipv4Dst?: string | null;
  ipv6Src?: string | null;
  ipv6Dst?: string | null;
  srcPort?: number | null;
  dstPort?: number | null;
  // ipv4-tcp / ipv6-tcp TCP 头部审计字段
  seq?: number | null;
  ack?: number | null;
  bitFin?: boolean | null;
  bitSyn?: boolean | null;
  bitRst?: boolean | null;
  bitPsh?: boolean | null;
  bitAck?: boolean | null;
  bitUrg?: boolean | null;
  window?: number | null;
  // ipv4-tcp 网络层审计字段
  ipv4Ttl?: number | null;
  ipv4IpProtocol?: number | null;
  ipv4Length?: number | null;
  // ipv6-tcp 网络层审计字段
  ipv6NextHeader?: number | null;
  ipv6HopLimit?: number | null;
  ipv6Length?: number | null;
  // ipv4-tcp / ipv6-tcp TCP 被动指纹
  fpOs?: string | null;
  fpSig?: string | null;
  fpMtu?: number | null;
  // http-transport 字段
  method?: string | null;
  host?: string | null;
  path?: string | null;
  clientIp?: string | null;
  // 标识提取结果（仅 h1 / h2）：由身份规则识别，未命中时为 anonymous
  clientId?: string | null;
  userId?: string | null;
  serverIp?: string | null;
  clientPort?: number | null;
  serverPort?: number | null;
  httpVersion?: string | null;
  rspStatusCode?: number | null;
  rspStatusText?: string | null;
  rspHttpVersion?: string | null;
  requestTimestamp?: string | null;
  reqDurationMs?: number | null;
  rspDurationMs?: number | null;
  ttfbMs?: number | null;
  durationMs?: number | null;
  timingValid?: boolean | null;
  reqBodyLength?: number | null;
  rspBodyLength?: number | null;
  reqBodyTruncated?: boolean | null;
  rspBodyTruncated?: boolean | null;
  fpTcpClientOs?: string | null;
  fpTcpServerOs?: string | null;
  fpTcpHandshakeCaptured?: boolean | null;
  fpHttpBrowser?: string | null;
  fpHttpServer?: string | null;
  fpDeviceGuess?: string | null;
  // http2-transport 字段（一条 h2 流一行）：authority 等价 h1 的 host，
  // 头/尾为整块加密字段（密文经明文接口解密后按 JSON 展示），settings 为明文 JSON
  scheme?: string | null;
  authority?: string | null;
  streamID?: number | null;
  url?: string | null;
  // 其余全字段，键为模型字段 json 名
  [key: string]: unknown;
}

// TrafficListOut 流量列表响应
export interface TrafficListOut {
  total: number;
  items: TrafficListItem[];
}

// NetworkStackListItem HTTP 传输关联网络堆栈列表项
// 对应后端 network.NetworkStack 模型（POST /traffic/http-transport/stack/list 返回），
// 一包可能展开为多条记录（链路/网络/传输各一层），payloadStart/EndOffset 为该帧所在
// TCP 包载荷在所属方向字节流中的 [start, end) 区间，用于与 HttpTransport.AppTailer
// 的 Client/Server*PayloadOffset 相交定位请求/响应包
export interface NetworkStackListItem {
  tenant: string;
  timestamp: string;
  createdAt: string;
  sessionID: string;
  traceID: string;
  capture?: string | null;
  version?: string | null;
  cli2Srv: boolean;
  topProto?: number | null;
  proto?: number | null;
  seq?: number | null;
  level?: number | null;
  headers?: string | null;
  payloadStartOffset?: number | null;
  payloadEndOffset?: number | null;
  // 其余全字段（BaseTotalOut 的分页计数等），键为模型字段 json 名
  [key: string]: unknown;
}

// NetworkStackListOut 网络堆栈列表响应
export interface NetworkStackListOut {
  total: number;
  items: NetworkStackListItem[];
}

// PlaintextCryptoIn 加密字段明文查看请求
// model 为后端模型注册名（如 "ipv4-tcp"、"http-transport"，与 TrafficType 一致），
// field 为字段 json 名，二者与后端权限点 object（plaintext:crypto:{model}:{field}）对应
export interface PlaintextCryptoIn {
  model: string;
  field: string;
  ciphertext: string;
}

// PlaintextS3In S3 body 明文查看请求
// model/field 与后端权限点 object（plaintext:s3:{model}:{field}）对应
export interface PlaintextS3In {
  model: string;
  field: string;
  object_key: string;
}

// TrafficDetailIn 流量行详情查询入参（租户由 X-Tenant 请求头确定，按 id 获取单条全字段记录）
export interface TrafficDetailIn {
  id: string;
}

// ApiMetaItem API 元信息列表项（POST /traffic/api-meta/list 返回）
// 对应后端 http_api_meta_head 快照，按 X-Tenant 请求头做租户隔离
export interface ApiMetaItem {
  id: string;
  tenant: string;
  // protocol 元信息所属协议标识（http1 / http2）：协议是 API 身份的一部分，
  // 前端据此把标签统计限定到对应协议（统计模型由协议在后端推导，不单独传模型）
  protocol: string;
  method: string;
  api: string;
  hits: number;
  // statusCodes 该 API 出现过的响应状态码集合（JSON 数组），快照未记录时为 null
  statusCodes: number[] | null;
  batch: number;
  createTime: string;
  lastHitTime: string;
}

// TagRuleRef 传输标签的规则归属（POST /traffic/*-transport/detail 返回的 tagRules 元素）：
// 标识产生该标签的标签规则，规则已删除时 ruleName 为空
export interface TagRuleRef {
  // tag 被该规则命中的标签
  tag: string;
  // ruleID 产生该标签的标签规则标识
  ruleID: number;
  // ruleName 规则的当前名称，规则已删除时为空
  ruleName: string;
}

// ApiTreeFeatureStat 子节点统计特征的可读摘要
// 后端把快照中的样本数 / 线性和 / 平方和换算为均值与标准差，前端据此展示分布语义
export interface ApiTreeFeatureStat {
  // n 参与统计的后代节点数
  n: number;
  // mean 特征均值
  mean: number;
  // std 特征标准差
  std: number;
}

// ApiTreeNodeStats 子节点统计特征
// popularity 为 depth * hits 聚合的热度，concentration 为 depth * 变体数聚合的值多样性
export interface ApiTreeNodeStats {
  popularity: ApiTreeFeatureStat;
  concentration: ApiTreeFeatureStat;
}

// ApiTreeNode API 树节点（POST /traffic/api-tree/children 返回）
// 对应后端 http_api_nodes_head 快照，首层为当前租户的端点层（隐藏 ROOT 与租户节点）
export interface ApiTreeNode {
  id: string;
  parent: string;
  // nType 节点类型：1 根 / 2 租户 / 3 端点 / 4 路径段 / 5 方法 / 6 查询参数 / 7 请求头 /
  // 8 响应状态码 / 9 响应头
  nType: number;
  vType: number;
  // key 节点键值：固定值节点即值本身（如端点 "api.example.com:443"），否则为值类型标签
  key: string;
  depth: number;
  hits: number;
  // variants 节点出现过的不同取值数量（变体位图置位数），固定值节点为 0
  variants: number;
  // variantDispersion 变体离散度（变体数 / 命中次数），固定值节点为 0；
  // 名称集合节点一次命中可引入多个名称，可大于 1
  variantDispersion: number;
  createTime: string;
  lastHitTime: string;
  // childsCount 直接子节点数量：为 0 即叶子节点，前端据此决定是否展示展开入口
  childsCount: number;
  // stats 子节点统计特征；无后代节点时缺省
  stats?: ApiTreeNodeStats;
}

// ApiTreeChildrenIn API 树子节点查询入参
// parentID 缺省或为空时返回当前租户首层（端点层），否则返回该父节点的直接子节点
export interface ApiTreeChildrenIn {
  parentID?: string;
}

// ApiTreeChildrenOut API 树子节点响应
export interface ApiTreeChildrenOut {
  children: ApiTreeNode[];
}

// ApiMetaTagCount 单个标签及其命中次数（POST /traffic/api-meta/tag-stats 的 cloud.tags 元素）
export interface ApiMetaTagCount {
  tag: string;
  count: number;
}

// ApiMetaTagCloudOut 标签词云结果：按命中次数降序，数量由入参 limit 决定
export interface ApiMetaTagCloudOut {
  tags: ApiMetaTagCount[];
}

// ApiMetaTagBucket 热力图单个时间桶：start 为桶起点（UTC），count 为命中次数
export interface ApiMetaTagBucket {
  start: string;
  count: number;
}

// ApiMetaTagHeatmapOut 时序热力图结果：稀疏时间桶序列（只含命中的桶）与统计窗口内的命中总数
export interface ApiMetaTagHeatmapOut {
  tag: string;
  bucketMinutes: number;
  total: number;
  buckets: ApiMetaTagBucket[];
}

// TagStatsQuery 标签统计弹窗的公共查询参数：时间范围（UTC）由弹窗给出，
// limit 为词云 TopN（1~200），tag 指定热力图聚焦的标签，为空表示汇总全部标签；
// 统计对象（API 元信息 / 指纹签名）由调用方在请求闭包中补齐
export interface TagStatsQuery {
  timestampFrom: string;
  timestampTo: string;
  tag?: string;
  limit: number;
}

// ApiMetaTagStatsIn 标签统计查询入参：词云与热力图一次返回；元信息由 id 唯一确定，
// 协议与目标模型一一映射（http1 ↔ h1 模型、http2 ↔ h2 模型），统计范围由 protocol 推导，不再单独传模型
export interface ApiMetaTagStatsIn extends TagStatsQuery {
  id: string;
  protocol?: string;
}

// ApiMetaTagStatsOut 标签统计响应：词云与热力图由同一次查询返回
export interface ApiMetaTagStatsOut {
  cloud: ApiMetaTagCloudOut;
  heatmap: ApiMetaTagHeatmapOut;
}

// ApiMetaSummaryOut API 聚合页面级汇总：基于 API 元信息 head 快照统计
// totalApis 为 API 总数，totalHits 为累计命中总次数，avgHits / maxHits 为单 API 的平均 / 最高命中次数；
// activeApis 为 activeWindowHours 小时（默认 24 小时）内命中过的 API 数量
export interface ApiMetaSummaryOut {
  // totalApis API 总数（元信息 head 快照中的 API 条数）
  totalApis: number;
  // totalHits 累计命中总次数
  totalHits: number;
  // avgHits 单 API 平均命中次数（一位小数）
  avgHits: number;
  // maxHits 单 API 最高命中次数
  maxHits: number;
  // methodCount 覆盖的请求方法种类数
  methodCount: number;
  // activeApis 活跃窗口内命中过的 API 数量
  activeApis: number;
  // activeWindowHours 活跃统计窗口（小时）
  activeWindowHours: number;
}

// FingerprintDimension 设备指纹维度：客户端 / 服务端 TCP 被动指纹签名
export type FingerprintDimension = "fpTcpClientSig" | "fpTcpServerSig";

// DimensionListIn 通用维度聚合列表入参：标准搜索参数，filterBy 中必带维度等值条件；
// 协议 protocol（http1 / http2）为可选过滤字段，缺省同时统计两种协议
export type DimensionListIn = SearchIn & {
  filterBy: Record<string, FilterByItem> & { dimension: FilterByItem };
};

// DimensionListItem 通用维度聚合列表项（按「协议 + 维度值」分组聚合）
export interface DimensionListItem {
  // item 维度取值（指纹签名串、API 方法 + 路径模板等）
  item: string;
  // protocol 该维度值所属协议（http1 / http2）；同一维度值在不同协议下是两行独立统计
  protocol: string;
  // hits 命中次数（SUM(hits)）
  hits: number;
  // firstSeen 首次命中时间（MIN(first_minute)）
  firstSeen: string;
  // lastSeen 最近命中时间（MAX(last_minute)）
  lastSeen: string;
}

// DimensionSummaryIn 通用维度汇总入参：dimensions 为空表示全部已注册维度；
// protocol 为协议范围（http1 / http2），缺省同时统计两种协议
export interface DimensionSummaryIn {
  dimensions?: string[];
  protocol?: string;
}

// DimensionSummaryItem 单个维度的汇总计数
export interface DimensionSummaryItem {
  dimension: string;
  // items 该维度下按「协议 + 维度值」去重后的数量
  items: number;
  // hits 该维度下的命中次数
  hits: number;
}

// DimensionSummaryOut 通用维度汇总响应
export interface DimensionSummaryOut {
  items: DimensionSummaryItem[];
}

// FingerprintTagStatsIn 单个指纹签名的标签统计入参：维度 + 签名串唯一确定统计对象；
// protocol 决定统计的目标模型（http1 / http2 一一映射，空值按 http1）
export interface FingerprintTagStatsIn extends TagStatsQuery {
  dimension: FingerprintDimension;
  item: string;
  protocol?: string;
}

// FingerprintTagStatsOut 指纹签名标签统计响应：结构与 API 元信息标签统计一致
export interface FingerprintTagStatsOut {
  cloud: ApiMetaTagCloudOut;
  heatmap: ApiMetaTagHeatmapOut;
}
