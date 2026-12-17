// 反馈闭环（feedbackLoop）接口出 / 入参类型：指标目录、指标窗口快照与识别反馈。
// 字段与后端 internal/adapter/http/views/feedbackloop/*.go 的 In / Out 结构体 json tag 一一对应，
// 时间字段由后端以 RFC3339 下发，分页沿用后端固定档位（page 从 1 起、pageSize 取 10 / 20 / 50 / 100）。

// ---------------- 指标目录 ----------------

// MetricCatalogIn 指标目录查询入参：不传域时返回三个识别域的全部指标。
export interface MetricCatalogIn {
  // domain 识别域（tag / risk / api），可选；取值来自枚举类 identificationDomain
  domain?: string;
}

// MetricCatalogItemOut 指标目录中的一条指标口径：分层、适用域、单位与统计方式等静态事实，
// 展示名与定义由后端按请求语言本地化。
export interface MetricCatalogItemOut {
  // key 指标键，与埋点名 / 快照的 metricKey 一致
  key: string;
  // layer 指标分层（base / trend / qualitative）
  layer: string;
  // domains 适用识别域；空数组表示三域通用
  domains: string[];
  // unit 单位取值（枚举类 metricUnit 的英文单位值，如 count / s / ms / ratio）
  unit: string;
  // unitLabel 单位展示文案（按请求语言本地化）
  unitLabel: string;
  // stat 统计方式（counter / gauge / ratio / quantile / score / index）
  stat: string;
  // title 指标展示名（按请求语言本地化）
  title: string;
  // definition 指标定义：分子分母与口径（按请求语言本地化）
  definition: string;
  // formula 语言无关的符号公式
  formula: string;
  // thresholdSource 判定阈值来源（none / system_param / user_config / statistical）
  thresholdSource: string;
  // resolution 直方图分桶边界，仅 L1 分布指标非空
  resolution: string;
  // sampleRequirement 样本量门槛，低于门槛时指标只展示不解读
  sampleRequirement: number;
  // comparable 是否可在三个识别域之间横向比较
  comparable: boolean;
  // nullable 取值是否允许缺失
  nullable: boolean;
}

// FormulaVariableOut 符号公式中的一个变量或函数记号及其本地化说明。
export interface FormulaVariableOut {
  // symbol 公式中出现的记号（变量或函数名）
  symbol: string;
  // label 记号含义（按请求语言本地化）
  label: string;
}

// MetricCatalogOut 指标目录集合：条目按 L1 → L2 → L3 排列，并附符号公式字典。
export interface MetricCatalogOut {
  items: MetricCatalogItemOut[];
  formulaVariables: FormulaVariableOut[];
}

// ---------------- 指标窗口快照 ----------------

// MetricRollupListIn 指标快照列表查询入参：分页 + 全局列表搜索过滤条件。
// 识别域 / 分层 / 指标键经 filterBy 下发；窗口区间过滤经 filterBy.windowStart / filterBy.windowEnd
// 的区间动作（如 gte / lte）表达，只返回窗口完整落在区间内的快照。
export interface MetricRollupListIn {
  page: number;
  pageSize: number;
  // filterBy 搜索过滤条件：键为列名，值为动作（如 eq / gte）与取值
  filterBy?: Record<string, { action: string; value: string }>;
}

// MetricRollupOut 一条指标窗口快照：主值 / 分位 / 比率分子分母与趋势字段，
// 取值字段为空表示该窗口无数据（后端下发 null，前端按无效值占位展示）。
export interface MetricRollupOut {
  id: number;
  // tenantName 快照归属租户，空串表示平台级
  tenantName: string;
  domain: string;
  layer: string;
  metricKey: string;
  // title 指标展示名（按请求语言本地化）
  title: string;
  // definition 指标定义（按请求语言本地化）
  definition: string;
  windowStart: string;
  windowEnd: string;
  // value 指标主值，null 表示该窗口无数据
  value?: number | null;
  // p10 / p50 / p90 分位口径的取值，非分位指标为 null
  p10?: number | null;
  p50?: number | null;
  p90?: number | null;
  // numerator 比率型指标的分子
  numerator?: number | null;
  // denominator 比率型指标的分母
  denominator?: number | null;
  // sampleSize 参与本次聚合的样本量
  sampleSize: number;
  // strataCount 参与聚合的分层数
  strataCount: number;
  // status 快照状态（ok / insufficient_data / unavailable）
  status: string;
  // deltaRatio 相邻窗口变化率
  deltaRatio?: number | null;
  // rollingMean7d 最近 7 天滚动均值
  rollingMean7d?: number | null;
  // slope7d 最近 7 天按天最小二乘斜率
  slope7d?: number | null;
  // zscore28d 相对 28 日基线的 z 分数
  zscore28d?: number | null;
  // detail 指标附加信息（Wilson 区间、按原因的跳过计数等）
  detail?: Record<string, unknown>;
  generatedAt: string;
}

// MetricRollupListOut 指标快照列表出参：按窗口终点倒序、域与指标键升序。
export interface MetricRollupListOut {
  items: MetricRollupOut[];
  total: number;
}

// ---------------- 识别反馈 ----------------

// FeedbackListIn 识别反馈列表查询入参。
export interface FeedbackListIn {
  page: number;
  pageSize: number;
  tenant?: string;
  // filterBy 搜索过滤条件：键为列名，值为动作（如 eq）与取值；
  // 识别域过滤经此字段按后端搜索入参下发（filterBy.domain）
  filterBy?: Record<string, { action: string; value: string }>;
}

// FeedbackOut 一条识别反馈：同时携带相关主体与目标主体两组引用。
export interface FeedbackOut {
  id: number;
  // tenantName 反馈归属租户，空串表示平台级
  tenantName: string;
  domain: string;
  // verdict 复核结论（correct / wrong）
  verdict: string;
  // source 反馈来源（manual / auto）
  source: string;
  // relatedModel 相关主体模型类型键（标签域为传输记录模型、风险域为标签事件记录模型）
  relatedModel: string;
  // relatedID 相关主体标识（流量 UID / 事件 ID / API 标识）
  relatedID: string;
  // relatedRef 相关主体的人可读描述
  relatedRef: string;
  // targetModel 目标主体模型类型键（标签域为标签规则、风险域为标签事件规则、API 域为元信息），
  // 取值来自枚举类 identificationTargetModel；提交时由后端按识别域推导，入参不含该字段
  targetModel: string;
  // targetID 目标主体标识（规则 ID / 元信息 ID）
  targetID: string;
  // targetRef 目标主体的人可读描述
  targetRef: string;
  // context 域内上下文（JSON 对象），如 api 域的 protocol（http1 / http2）
  context: Record<string, unknown>;
  reason: string;
  // operatorUnionID 提交反馈的操作人账号 UUID（users.union_id）
  operatorUnionID: string;
  // operator 提交反馈的操作人昵称，由后端关联 users 取回
  operator: string;
  createdAt: string;
  updatedAt: string;
}

// FeedbackListOut 识别反馈列表出参。
export interface FeedbackListOut {
  total: number;
  items: FeedbackOut[];
}

// FeedbackCreateIn 提交识别反馈入参；域与判定的枚举校验由后端完成，规则维度由后端按目标主体派生。
export interface FeedbackCreateIn {
  // tenant 反馈归属租户，仅系统租户生效；留空表示平台级
  tenant?: string;
  domain: string;
  verdict: string;
  // source 反馈来源（manual / auto），缺省按 manual 落库
  source?: string;
  // relatedModel 相关主体模型类型键（API 域留空，风险域由后端按标签事件记录模型补全）
  relatedModel?: string;
  // relatedID 相关主体标识，必填
  relatedID: string;
  // relatedRef 相关主体的人可读描述
  relatedRef?: string;
  // targetID 目标主体标识，必填
  targetID: string;
  // targetRef 目标主体的人可读描述
  targetRef?: string;
  // context 域内上下文（JSON 对象），如 api 域的 protocol（http1 / http2）
  context?: Record<string, unknown>;
  reason?: string;
}

// FeedbackCreateOut 提交反馈的出参即该条反馈本身。
export type FeedbackCreateOut = FeedbackOut;

// FeedbackSubjectsIn 反馈主体候选查询入参：候选按识别域隔离。
export interface FeedbackSubjectsIn {
  domain: string;
}

// FeedbackSubjectOut 一个反馈主体候选：group 区分相关主体与目标主体。
export interface FeedbackSubjectOut {
  // group 主体分组（related 相关主体 / target 目标主体）
  group: "related" | "target";
  // model 主体模型类型键（相关主体为记录模型，目标主体为规则 / 元信息模型），
  // 取值分别来自枚举类 identificationRelatedModel 与 identificationTargetModel
  model: string;
  // id 主体标识，作为筛选值直接回填
  id: string;
  // ref 主体的人可读描述，缺省时前端回退展示标识
  ref: string;
}

// FeedbackSubjectsOut 反馈主体候选集合：相关主体在前、目标主体在后。
export interface FeedbackSubjectsOut {
  items: FeedbackSubjectOut[];
}
