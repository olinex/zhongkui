import { AxiosHeaders, type RawAxiosRequestHeaders } from "axios";

// BaseResponse 接口响应的公共基础结构（统一状态码与摘要）。
export interface BaseResponse {
  code: number;
  summary: string;
}

// BaseHeaders 请求头类型（axios 原始头或 AxiosHeaders 实例）。
export type BaseHeaders = RawAxiosRequestHeaders | AxiosHeaders;

// SuccessResponse 成功响应：在基础结构上附加业务数据。
export interface SuccessResponse<Data> extends BaseResponse {
  data: Data;
}

// ErrorResponse 失败响应：在基础结构上附加可选的错误详情。
export interface ErrorResponse extends BaseResponse {
  details?: string | Record<string, string>;
}

// Status 前端请求状态枚举。
export enum Status {
  Success,
  Fail,
  NoResponse,
  NoRequest,
}

// CustomCode 业务自定义错误码：基础错误码 1000-1099，业务错误码按领域区间分配
// （1100-1199 通用与账户 / 1200-1299 标签 / 1300-1399 AI 助手 / 1400-1499 平台与运维）。
export enum CustomCode {
  CodeUnknown = 1000,
  // 基础错误码
  CodeUserNotExist = 1001,
  CodeBadBody = 1002,
  CodeBadQuery = 1003,
  CodeBadUrlParam = 1004,
  CodeBadJwtToken = 1005,
  CodeTimeoutJwtToken = 1006,
  CodeAuthorizeBlankFullPath = 1007,
  CodeAuthorizeFailed = 1008,
  CodeTenantNotExist = 1009,
  // 业务错误码
  CodeUsernamePasswordCheckFailed = 1100,
  CodeOldPasswordCheckFailed = 1101,
  CodeUsernameOrEmailAlreadyExist = 1102,
  // 标签：条件集合校验失败（逐条 index + message）与同主体规则已存在
  CodeTagEventRuleInvalid = 1201,
  CodeTagEventRuleSubjectConflict = 1207,
  CodeFrontendConfigConflict = 1400,
  CodeFrontendConfigSyncDisabled = 1401,
}
