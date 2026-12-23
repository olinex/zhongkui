import type { AxiosPromise } from "axios";
import { request } from "./base";

import type { FlexIDs } from "./@types/admin";
import type {
  LlmBindingSetIn,
  LlmModelCreateIn,
  LlmModelSearchIn,
  LlmModelTestIn,
  LlmModelUpdateIn,
  LlmParamResetIn,
  LlmParamSetIn,
  LlmToolBlacklistSetIn,
  LlmToolSearchIn,
  LlmToolSetEnabledIn,
  McpServerCreateIn,
  McpServerSearchIn,
  McpServerTestIn,
  McpServerUpdateIn,
} from "./@types/llm";

// ---- LLM 模型注册表（/api/v1/admin/llm/model）----
export function llmModelListGet(data: LlmModelSearchIn): AxiosPromise {
  return request.post("/admin/llm/model/list", data);
}

// llmModelListOptions 模型列表自省元信息：表头、筛选字段与枚举类名由后端 search 定义派生
export function llmModelListOptions(): AxiosPromise {
  return request.options("/admin/llm/model/list");
}

export function llmModelCreate(data: LlmModelCreateIn): AxiosPromise {
  return request.post("/admin/llm/model/create", data);
}

export function llmModelDetailGet(id: number): AxiosPromise {
  return request.post(`/admin/llm/model/${id}/get`, {});
}

export function llmModelUpdate(id: number, data: LlmModelUpdateIn): AxiosPromise {
  return request.post(`/admin/llm/model/${id}/update`, data);
}

export function llmModelBatchDelete(ids: FlexIDs): AxiosPromise {
  return request.post("/admin/llm/model/delete", { ids });
}

// llmModelTest 测试模型端点连通性：探活最长可达注册的超时秒数（默认 60s），
// 故显式覆盖 axios 实例的全局短超时，避免客户端提前判失败
export function llmModelTest(data: LlmModelTestIn): AxiosPromise {
  return request.post("/admin/llm/model/test", data, {
    timeout: 60000,
  });
}

// ---- 档位绑定（/api/v1/admin/llm/binding）----
export function llmBindingListGet(): AxiosPromise {
  return request.post("/admin/llm/binding/list", {});
}

export function llmBindingSet(slot: string, data: LlmBindingSetIn): AxiosPromise {
  return request.post(`/admin/llm/binding/${slot}/set`, data);
}

export function llmBindingUnbind(slot: string): AxiosPromise {
  return request.post(`/admin/llm/binding/${slot}/unbind`, {});
}

// ---- Agent 参数覆盖（/api/v1/admin/llm/param）----
export function llmParamListGet(): AxiosPromise {
  return request.post("/admin/llm/param/list", {});
}

export function llmParamSet(data: LlmParamSetIn): AxiosPromise {
  return request.post("/admin/llm/param/set", data);
}

export function llmParamReset(data: LlmParamResetIn): AxiosPromise {
  return request.post("/admin/llm/param/reset", data);
}

// ---- MCP 服务器注册表（/api/v1/admin/llm/mcp）----
export function mcpServerListGet(data: McpServerSearchIn): AxiosPromise {
  return request.post("/admin/llm/mcp/list", data);
}

// mcpServerListOptions MCP 服务器列表自省元信息：表头、筛选字段与枚举类名由后端 search 定义派生
export function mcpServerListOptions(): AxiosPromise {
  return request.options("/admin/llm/mcp/list");
}

export function mcpServerCreate(data: McpServerCreateIn): AxiosPromise {
  return request.post("/admin/llm/mcp/create", data);
}

export function mcpServerDetailGet(id: number): AxiosPromise {
  return request.post(`/admin/llm/mcp/${id}/get`, {});
}

export function mcpServerUpdate(id: number, data: McpServerUpdateIn): AxiosPromise {
  return request.post(`/admin/llm/mcp/${id}/update`, data);
}

export function mcpServerBatchDelete(ids: FlexIDs): AxiosPromise {
  return request.post("/admin/llm/mcp/delete", { ids });
}

// mcpServerTest 测试 MCP 服务器连通性：探活最长可达注册的超时秒数（默认 60s），
// 故显式覆盖 axios 实例的全局短超时，避免客户端提前判失败
export function mcpServerTest(data: McpServerTestIn): AxiosPromise {
  return request.post("/admin/llm/mcp/test", data, {
    timeout: 120000,
  });
}

// mcpServerSync 同步远端工具清单：需连远端拉取工具列表，同样显式覆盖全局短超时
export function mcpServerSync(id: number): AxiosPromise {
  return request.post(
    `/admin/llm/mcp/${id}/sync`,
    {},
    {
      timeout: 120000,
    },
  );
}

// ---- 工具注册表（/api/v1/admin/llm/tool）----
export function llmToolListGet(data: LlmToolSearchIn): AxiosPromise {
  return request.post("/admin/llm/tool/list", data);
}

// llmToolListOptions 工具列表自省元信息：表头、筛选字段与枚举类名由后端 search 定义派生
export function llmToolListOptions(): AxiosPromise {
  return request.options("/admin/llm/tool/list");
}

export function llmToolSetEnabled(data: LlmToolSetEnabledIn): AxiosPromise {
  return request.post("/admin/llm/tool/set-enabled", data);
}

// llmToolBatchDelete 批量删除工具：含 builtin 来源工具时后端整批拒绝
export function llmToolBatchDelete(ids: FlexIDs): AxiosPromise {
  return request.post("/admin/llm/tool/delete", { ids });
}

// llmToolBlacklistSet 设置工具租户黑名单：以提交的租户名清单整体替换（空清单即清空）
export function llmToolBlacklistSet(id: number, data: LlmToolBlacklistSetIn): AxiosPromise {
  return request.post(`/admin/llm/tool/${id}/blacklist/set`, data);
}
