// 指标序列（metrics）接口：指标清单 / 概览 / 时间序列。
// 归属系统管理的「指标序列」页；全部为 POST，租户范围由后端按请求租户（X-Tenant）与
// 可选 tenant 参数裁决，前端只透传。
import type { AxiosPromise } from "axios";

import { request } from "./base";
import type { MetricNamesIn, MetricSummaryIn, MetricTimeseriesIn } from "./@types/metrics";

// metricNamesGet 读取窗口内出现过的指标名、类型、单位与 scope。
export function metricNamesGet(data: MetricNamesIn = {}): AxiosPromise {
  return request.post("/admin/metrics/names", data);
}

// metricSummaryGet 按指标名聚合窗口内的点数、总量、仪表均值与直方图样本。
export function metricSummaryGet(data: MetricSummaryIn): AxiosPromise {
  return request.post("/admin/metrics/summary", data);
}

// metricTimeseriesGet 按固定步长分桶聚合单个指标，可按白名单属性维度拆分序列。
export function metricTimeseriesGet(data: MetricTimeseriesIn): AxiosPromise {
  return request.post("/admin/metrics/timeseries", data);
}

// 复导出类型，方便消费方按需 import。
export type {
  MetricNameOut,
  MetricNamesIn,
  MetricNamesOut,
  MetricPointOut,
  MetricSeriesOut,
  MetricSummaryIn,
  MetricSummaryItemOut,
  MetricSummaryOut,
  MetricTimeseriesIn,
  MetricTimeseriesOut,
} from "./@types/metrics";
