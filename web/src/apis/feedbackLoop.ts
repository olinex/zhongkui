// 反馈闭环（feedbackLoop）接口：识别指标目录 / 窗口快照与识别反馈。
// 全部为 POST；租户范围由后端按请求租户（X-Tenant）与可选 tenant 参数裁决，前端只透传。
import type { AxiosPromise } from "axios";

import { request } from "./base";
import type {
  FeedbackCreateIn,
  FeedbackListIn,
  FeedbackSubjectsIn,
  MetricCatalogIn,
  MetricRollupListIn,
} from "./@types/feedbackLoop";

// metricsCatalogGet 读取识别指标目录：条目按 L1 → L2 → L3 排列，展示名与定义已按请求语言本地化。
export function metricsCatalogGet(data: MetricCatalogIn = {}): AxiosPromise {
  return request.post("/feedback-loop/metrics/catalog", data);
}

// metricsRollupListGet 分页读取 L2 / L3 指标窗口快照，按窗口终点倒序、域与指标键升序。
export function metricsRollupListGet(data: MetricRollupListIn): AxiosPromise {
  return request.post("/feedback-loop/metrics/rollups/list", data);
}

// feedbackLoopFeedbackCreate 提交一条识别反馈（归属当前请求租户）。
export function feedbackLoopFeedbackCreate(data: FeedbackCreateIn): AxiosPromise {
  return request.post("/feedback-loop/feedback/create", data);
}

// feedbackLoopFeedbackListGet 分页读取识别反馈，按创建时间倒序。
export function feedbackLoopFeedbackListGet(data: FeedbackListIn): AxiosPromise {
  return request.post("/feedback-loop/feedback/list", data);
}

// feedbackLoopFeedbackSubjectsGet 按识别域读取已有反馈涉及的主体候选（去重），
// 供反馈列表筛选直接选取主体，避免手输标识。
export function feedbackLoopFeedbackSubjectsGet(data: FeedbackSubjectsIn): AxiosPromise {
  return request.post("/feedback-loop/feedback/subjects", data);
}

// 复导出类型，方便消费方按需 import。
export type {
  FeedbackCreateIn,
  FeedbackCreateOut,
  FeedbackListIn,
  FeedbackListOut,
  FeedbackOut,
  FeedbackSubjectOut,
  FeedbackSubjectsIn,
  FeedbackSubjectsOut,
  FormulaVariableOut,
  MetricCatalogIn,
  MetricCatalogItemOut,
  MetricCatalogOut,
  MetricRollupListIn,
  MetricRollupListOut,
  MetricRollupOut,
} from "./@types/feedbackLoop";
