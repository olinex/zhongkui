// 指标序列（metrics）接口出 / 入参类型。
// 字段与后端 internal/adapter/http/views/admin/metrics.go 的 In / Out 结构体 json tag 一一对应，
// 时间字段由后端以 RFC3339 下发。

// ---------------- 指标清单 ----------------

// MetricNamesIn 指标清单查询入参：时间范围缺省时后端回退最近 1 小时。
export interface MetricNamesIn {
  from?: string;
  to?: string;
  // tenant 租户过滤（仅系统租户生效；不传表示跨租户总览）
  tenant?: string;
  // service 进程角色过滤（web / worker / grpc / capture），空串表示不限制
  service?: string;
  // scope instrumentation scope 过滤，空串表示不限制
  scope?: string;
}

// MetricNameOut 指标清单中的一项。
export interface MetricNameOut {
  metricName: string;
  // metricType 指标存储类型（counter / gauge / histogram）
  metricType: string;
  // displayName 指标名的本地化展示名（未登记文案时与 metricName 相同）
  displayName: string;
  // displayType 指标类型的本地化展示名（未登记文案时与 metricType 相同）
  displayType: string;
  unit: string;
  // scope 产生该指标的 instrumentation scope 名称
  scope: string;
}

// MetricNamesOut 指标清单出参：窗口内无数据时 items 为空数组。
export interface MetricNamesOut {
  items: MetricNameOut[];
}

// ---------------- 指标概览 ----------------

// MetricSummaryIn 指标概览查询入参。
export interface MetricSummaryIn {
  from?: string;
  to?: string;
  // tenant 租户过滤，仅系统租户生效；普通租户恒按请求租户过滤
  tenant?: string;
  service?: string;
  // domain 识别域过滤（zk.domain 属性），空串表示不限制
  domain?: string;
  // metricNames 指标名白名单，空数组表示不限制
  metricNames?: string[];
}

// MetricSummaryItemOut 单个指标在窗口内的聚合结果。
export interface MetricSummaryItemOut {
  metricName: string;
  metricType: string;
  // displayName 指标名的本地化展示名（未登记文案时与 metricName 相同）
  displayName: string;
  // displayType 指标类型的本地化展示名（未登记文案时与 metricType 相同）
  displayType: string;
  // points 窗口内的数据点数量
  points: number;
  // valueTotal counter 与 gauge 的取值合计
  valueTotal: number;
  // gaugeAvg gauge 的窗口均值
  gaugeAvg: number;
  // histogramCount 直方图样本计数合计
  histogramCount: number;
  // histogramSum 直方图样本总和合计
  histogramSum: number;
  // p10 / p50 / p90 直方图分位（桶内线性插值）；非直方图指标或窗口内无样本时为 0
  p10: number;
  p50: number;
  p90: number;
}

// MetricSummaryOut 指标概览出参。
export interface MetricSummaryOut {
  items: MetricSummaryItemOut[];
}

// ---------------- 时间序列 ----------------

// MetricTimeseriesIn 指标时间序列查询入参。
export interface MetricTimeseriesIn {
  metricName: string;
  from?: string;
  to?: string;
  // stepSeconds 分桶步长（秒），后端收敛到 10..3600，缺省 60
  stepSeconds?: number;
  // groupBy 分组维度属性键白名单（zk.domain / zk.outcome / zk.stage / zk.service / zk.model / zk.protocol）
  groupBy?: string[];
  tenant?: string;
}

// MetricPointOut 时间序列上的一个时间桶。
export interface MetricPointOut {
  // bucket 时间桶起点（UTC，RFC3339）
  bucket: string;
  // value counter 的区间求和或 gauge 的桶内末值；直方图为 0
  value: number;
  // count 直方图样本计数；counter / gauge 为 0
  count: number;
  // sum 直方图样本总和；counter / gauge 为 0
  sum: number;
}

// MetricSeriesOut 一条按标签区分的指标序列。
export interface MetricSeriesOut {
  // labels 分组标签，键为请求的 groupBy 属性键（如 zk.domain）；未分组时为空对象
  labels: Record<string, string>;
  points: MetricPointOut[];
}

// MetricTimeseriesOut 指标时间序列出参。
export interface MetricTimeseriesOut {
  metricName: string;
  // metricType 该指标在窗口内的存储类型，窗口内无数据时为空串
  metricType: string;
  // displayName 指标名的本地化展示名（未登记文案时与 metricName 相同）
  displayName: string;
  // displayType 指标类型的本地化展示名（未登记文案时与 metricType 相同）
  displayType: string;
  // unit 指标的计量单位（UCUM，空串表示无量纲），用于图表纵轴标注指标语义
  unit: string;
  stepSeconds: number;
  from: string;
  to: string;
  series: MetricSeriesOut[];
}
