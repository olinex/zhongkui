import type { AxiosPromise } from "axios";
import { current_base_url, request } from "./base";

import { useAppStore } from "@/stores/app";
import { HttpHeader } from "@/types";

import type { SearchIn } from "@/components/@types/table";
import type { FlexIDs } from "./@types/admin";
import type { AssistantEventUnion } from "./@types/assistant";
import type {
  AgentChatIn,
  AgentInteractionReopenIn,
  AgentMemoryStatusIn,
  AgentMessageTruncateIn,
  AgentPromptOptimizeIn,
  AgentSessionBranchIn,
  AgentSessionCompactIn,
  AgentSessionCreateIn,
  AgentSessionRenameIn,
  AgentSessionValveIn,
  AgentSkillCreateIn,
  AgentSkillStatusIn,
  AgentSkillUpdateIn,
  AssistantActionRequest,
  DryRunStageEvent,
  EvalStage,
  KnowledgeDocumentCreateIn,
  KnowledgeDocumentUpdateIn,
  RetrievalDryRunIn,
  RetrievalDryRunOut,
} from "./@types/ai";

// ---- 知识库文档 ----
export function knowledgeDocumentListGet(data: SearchIn): AxiosPromise {
  return request.post("/ai/doc/list", data);
}

export function knowledgeDocumentListOptions(): AxiosPromise {
  return request.options("/ai/doc/list");
}

export function knowledgeDocumentCreate(data: KnowledgeDocumentCreateIn): AxiosPromise {
  return request.post("/ai/doc/create", data);
}

// knowledgeDocumentUpload 导入文档原件：以 multipart/form-data 提交，字段 title 可选（缺省取
// 文件名去扩展名）、file 必填。后端契约要求 file 必须为最后一个表单部分，故 FormData 构造时
// 须最后 append file（与 apis/datasource.ts 的 buildCreateForm 范式一致）；出参 data 为
// KnowledgeDocumentUploadOut（新建文档 id 与 pending 状态）。
export function knowledgeDocumentUpload(formData: FormData): AxiosPromise {
  return request.post("/ai/doc/upload", formData);
}

export function knowledgeDocumentDetailGet(id: number): AxiosPromise {
  return request.post(`/ai/doc/${id}/get`, {});
}

export function knowledgeDocumentUpdate(id: number, data: KnowledgeDocumentUpdateIn): AxiosPromise {
  return request.post(`/ai/doc/${id}/update`, data);
}

export function knowledgeDocumentDelete(ids: FlexIDs): AxiosPromise {
  return request.post("/ai/doc/delete", { ids });
}

export function knowledgeDocumentReindex(id: number): AxiosPromise {
  return request.post(`/ai/doc/${id}/reindex`, {});
}

// 知识库文档分块明细：读取该文档分块并返回索引摘要与逐块明细（读路径不要求 AI 能力已启用）
export function knowledgeDocumentChunksGet(id: number): AxiosPromise {
  return request.post(`/ai/doc/${id}/chunks`, {});
}

// 系统租户知识库文档列表：系统内置租户的只读接口，数据范围恒为系统租户
// （不取自客户端租户），供知识库页「系统知识库（只读）」视图读取列表。
export function knowledgeSystemDocumentListGet(data: SearchIn): AxiosPromise {
  return request.post("/ai/doc/system/list", data);
}

// 系统租户知识库文档列表参数：与列表接口同源的只读接口，供「系统知识库（只读）」
// 视图预取筛选项 / 字段元信息，数据范围恒为系统租户。
export function knowledgeSystemDocumentListOptions(): AxiosPromise {
  return request.options("/ai/doc/system/list");
}

// 系统租户知识库文档详情：系统内置租户的只读接口，数据范围恒为系统租户，
// 供引用溯源详情页读取来源文档正文。
export function knowledgeSystemDocumentDetailGet(id: number): AxiosPromise {
  return request.post(`/ai/doc/system/${id}/get`, {});
}

// 系统租户知识库文档分块明细：系统内置租户的只读接口，数据范围恒为系统租户，
// 供引用溯源详情页读取来源文档分块明细。
export function knowledgeSystemDocumentChunksGet(id: number): AxiosPromise {
  return request.post(`/ai/doc/system/${id}/chunks`, {});
}

// knowledgeDocumentDownload 下载导入文档原件：响应为二进制流（不走 getResponse 的 JSON 成功
// 回调，由调用方直接处理 Blob；原件文件名在 Content-Disposition 响应头中）。仅导入文档可下载，
// 手动录入文档返回 404。
export function knowledgeDocumentDownload(id: number): AxiosPromise {
  return request.post(
    `/ai/doc/${id}/download`,
    {},
    {
      headers: {
        Accept: "application/octet-stream",
      },
      responseType: "blob",
    },
  );
}

// 检索试运行参数默认值（来自后端 [llm].rerank 配置，供前端对话框预填展示）
export function knowledgeRetrievalOptions(): AxiosPromise {
  return request.post("/ai/retrieval/options", {});
}

// ---- AI 会话 ----
export function agentSessionListGet(): AxiosPromise {
  return request.post("/ai/session/list", {});
}

// agentSessionCreate 创建会话：后端会据首个问题同步调用 LLM 生成会话主题，
// 故显式覆盖 axios 实例的全局短超时（1s），避免远端模型响应稍慢时客户端提前判失败——
// 请求被中止后 getResponse 无成功/失败回调可触发，前端既不建流也无提示（会话已在后端创建）。
export function agentSessionCreate(data: AgentSessionCreateIn): AxiosPromise {
  return request.post("/ai/session/create", data, {
    timeout: 60000,
  });
}

// agentPromptOptimize 优化用户提问：把当前诉求改写为更清晰、更易被正确理解的提问。
// 该接口在后端单轮调用 LLM，故显式覆盖 axios 实例的全局短超时（60s），避免模型响应稍慢被误判失败。
export function agentPromptOptimize(data: AgentPromptOptimizeIn): AxiosPromise {
  return request.post("/ai/prompt/optimize", data, {
    timeout: 60000,
  });
}

// agentSessionBranch 以某轮对话为结尾分支出新会话：把该轮及之前的全部消息复制到新会话，
// 出参 data 为新建的会话项，前端据其切换到新会话。
export function agentSessionBranch(id: number, data: AgentSessionBranchIn): AxiosPromise {
  return request.post(`/ai/session/${id}/branch`, data);
}

export function agentSessionDetailGet(id: number): AxiosPromise {
  return request.post(`/ai/session/${id}/get`, {});
}

export function agentSessionRename(id: number, data: AgentSessionRenameIn): AxiosPromise {
  return request.post(`/ai/session/${id}/rename`, data);
}

// agentSessionValveSet 更新单个会话的审核阀门：返回更新后的会话项（与 rename 同风格）
export function agentSessionValveSet(id: number, data: AgentSessionValveIn): AxiosPromise {
  return request.post(`/ai/session/${id}/valve`, data);
}

// agentSessionBatchDelete 批量删除会话：逐条停循环并硬删会话及其从属数据，返回批量结果汇总；
// 单条删除传单元素数组，删除会话只经该接口
export function agentSessionBatchDelete(ids: FlexIDs): AxiosPromise {
  return request.post("/ai/session/delete", { ids });
}

export function agentMessageListGet(id: number): AxiosPromise {
  return request.post(`/ai/session/${id}/messages`, {});
}

// agentQuestionListGet 读取会话全部用户提问索引：只含主键、轮次序号、正文、技能快照与创建时间，
// 供提问导航与历史分页定位；不返回助手内容。
export function agentQuestionListGet(id: number): AxiosPromise {
  return request.post(`/ai/session/${id}/questions`, {});
}

// agentMessageTruncate 从某一轮用户消息起截断会话消息：删除该轮提问（按其用户在会话内的序号定位）
// 及其之后的全部消息。供「回退 / 删除到某一轮对话」使用。
export function agentMessageTruncate(id: number, data: AgentMessageTruncateIn): AxiosPromise {
  return request.post(`/ai/session/${id}/messages/truncate`, data);
}

// ---- 长期记忆 ----
export function agentMemoryListGet(data: SearchIn): AxiosPromise {
  return request.post("/ai/memory/list", data);
}

export function agentMemoryListOptions(): AxiosPromise {
  return request.options("/ai/memory/list");
}

export function agentMemoryDetailGet(id: number): AxiosPromise {
  return request.post(`/ai/memory/${id}/get`, {});
}

export function agentMemoryDelete(ids: FlexIDs): AxiosPromise {
  return request.post("/ai/memory/delete", { ids });
}

export function agentMemoryStatusSet(id: number, data: AgentMemoryStatusIn): AxiosPromise {
  return request.post(`/ai/memory/${id}/status`, data);
}

// ---- AI 技能 ----
export function agentSkillListGet(data: SearchIn): AxiosPromise {
  return request.post("/ai/skill/list", data);
}

export function agentSkillListOptions(): AxiosPromise {
  return request.options("/ai/skill/list");
}

// agentSkillOptionsGet 拉取聊天框技能选择器选项：合并跨租户内置技能与当前租户已启用技能
export function agentSkillOptionsGet(): AxiosPromise {
  return request.post("/ai/skill/options", {});
}

export function agentSkillDetailGet(id: number): AxiosPromise {
  return request.post(`/ai/skill/${id}/get`, {});
}

// agentSkillCreate 创建技能：周期能力、输入字段与固定参数随请求一次落库。
export function agentSkillCreate(data: AgentSkillCreateIn): AxiosPromise {
  return request.post("/ai/skill/create", data);
}

// agentSkillUpdate 更新技能：全部定义字段整体覆盖。
export function agentSkillUpdate(id: number, data: AgentSkillUpdateIn): AxiosPromise {
  return request.post(`/ai/skill/${id}/update`, data);
}

export function agentSkillDelete(ids: FlexIDs): AxiosPromise {
  return request.post("/ai/skill/delete", { ids });
}

export function agentSkillStatusSet(id: number, data: AgentSkillStatusIn): AxiosPromise {
  return request.post(`/ai/skill/${id}/status`, data);
}

// ---- AI 状态 ----
// agentStatusGet 查询 AI 助手状态；显式传入 sessionID 时请求体携带该会话 ID，
// 后端据此在出参中回带该会话的在途运行态（AgentStatusOut.liveRun，无在途运行时为 null）。
export function agentStatusGet(sessionID?: number): AxiosPromise {
  return request.post("/ai/status", sessionID ? { sessionID } : {});
}

// ---- 流式响应（SSE，原生 fetch 实现）----
// 检索试运行流式处理器：stage 为阶段状态事件（start/done/failed），
// delta 为该阶段的模型增量原始输出，done 为最终完整结果（含调用元信息）。
export interface RetrievalDryRunStreamHandlers {
  onStage?: (stage: DryRunStageEvent) => void;
  onDelta?: (stage: EvalStage, delta: string) => void;
  onDone?: (out: RetrievalDryRunOut) => void;
  onError?: (msg: string) => void;
}

// 解析后的原始 SSE 事件（事件类型 + 可选序号 + 已反序列化的 JSON 负载）。
interface SSERawEvent {
  type: string;
  // id 事件序号（SSE `id:` 行），无该行时为 undefined；供续播去重与游标持久化
  id?: number;
  data: unknown;
}

// parseEventBlock 解析单个 SSE 事件块（`id:` / `event:` / `data:` 行）；缺少 type 或 data 时返回 null。
// ping 事件无 data，仅作保活，因此自然被丢弃。负载非 JSON 时抛出，由调用方（块解析器）吞掉。
export function parseEventBlock(block: string): SSERawEvent | null {
  let type = "";
  let data = "";
  let id: number | undefined;
  for (const line of block.split("\n")) {
    if (line.startsWith("id:")) {
      const parsed = Number(line.slice("id:".length).trim());
      if (Number.isFinite(parsed)) {
        id = parsed;
      }
    } else if (line.startsWith("event:")) {
      type = line.slice("event:".length).trim();
    } else if (line.startsWith("data:")) {
      data = line.slice("data:".length).trim();
    }
  }
  if (!type || !data) {
    return null;
  }
  return { type, id, data: JSON.parse(data) as unknown };
}

// responseErrorText 从开流前返回的非 SSE 错误响应中提取展示文案：优先统一错误封套的
// summary（后端已本地化），其次 details（仅字符串形态），都取不到再回落到状态码描述。
// 用于把「接口调用已超时 / 已处理 / 无权恢复」等业务提示透出给用户，而非只显示状态码。
async function responseErrorText(rsp: Response): Promise<string> {
  try {
    const body = (await rsp.json()) as { summary?: unknown; details?: unknown };
    if (typeof body.summary === "string" && body.summary) {
      return body.summary;
    }
    if (typeof body.details === "string" && body.details) {
      return body.details;
    }
  } catch {
    // 响应体非 JSON（如网关错误页），忽略并按状态码兜底
  }
  return `Request failed with status ${rsp.status}`;
}

// ---- 事件流统一传输层 ----
// EventStreamResume 续播策略：sessionID 拼续播路径，initialCursor 给出起点游标
// （调用方传该会话已消费的最大事件序号）。
export interface EventStreamResume {
  sessionID: number;
  initialCursor: () => number;
}

// EventStreamOptions 流式调用策略：调用方只声明「是否可续播」，重连与游标维护都在传输层完成。
export interface EventStreamOptions {
  resumable?: EventStreamResume;
}

// 中断重连的指数退避参数：初始 500ms、每次翻倍、单次上限 8s、最多重连 5 次。
// 取值理由：弱网与网关抖动通常在数百毫秒内自愈，500ms 起步即可抓住这类瞬时故障；倍率 2 使累计
// 等待（约 15.5s）仍落在「流仍在跑」的可接受区间，不让 UI 长时间无响应；单次上限 8s 兜住后端滚动
// 重启与网络切换这类较长恢复窗口；5 次之后多为此会话已不可续播，继续等待没有收益，交给调用方按错误处理。
const EVENT_STREAM_RETRY_BASE_MS = 500;
const EVENT_STREAM_RETRY_FACTOR = 2;
const EVENT_STREAM_RETRY_MAX_MS = 8000;
const EVENT_STREAM_MAX_RETRIES = 5;

// EventStreamSink 事件解析器：push 收增量文本、flush 处理读流结束后的残余缓冲。
// 两种流共用传输层，差异只在分隔与解析方式（块解析 / 行解析）。
interface EventStreamSink {
  push(text: string): void;
  flush(): void;
}

// EventStreamRequest 一次开流的请求描述：GET 不携带请求体（续播），POST 携带 JSON 体。
interface EventStreamRequest {
  method: "POST" | "GET";
  path: string;
  body: unknown;
}

// EventStreamHandlers 传输层回调：onError 为失败文案，onComplete 为正常 EOF，
// onNoContent 为服务端返回 204（无内容可回放）时的收尾，缺省按正常 EOF 处理。
interface EventStreamHandlers {
  onError?: (msg: string) => void;
  onComplete?: () => void;
  onNoContent?: () => void;
}

// waitForRetry 退避等待：期间收到中止信号立即返回，避免关闭抽屉后仍挂着一个等待中的定时器。
function waitForRetry(ms: number, signal: AbortSignal): Promise<void> {
  return new Promise<void>((resolve) => {
    const finish = (): void => {
      clearTimeout(timer);
      signal.removeEventListener("abort", finish);
      resolve();
    };
    const timer = setTimeout(finish, ms);
    if (signal.aborted) {
      finish();
      return;
    }
    signal.addEventListener("abort", finish, { once: true });
  });
}

// openEventStream 统一事件流传输：请求头构造、fetch、AbortController、非 2xx 文案提取、读流与断流
// 重连都收敛在这里，调用方只提供事件解析器并声明是否可续播，返回中止函数。
//
// 重连约束：
//   - 仅「传输中断」（fetch 抛错 / 读流抛错）且声明了 resumable 才重连，续播固定为
//     GET /ai/agent/<sessionID>/events?after=<游标>，绝不重发原 POST，避免重复触发模型生成；
//   - 游标初值取 initialCursor()，随每次 onSeq 取 max 单调递增，多次重连不会回到初始值重复消费；
//   - 非 2xx、204、空响应体属「服务端已明确答复」，不重连，直接按既有语义回调；
//   - 主动中止（signal.aborted）静默结束，不重连也不回调；重试耗尽才回调 onError。
function openEventStream(
  request: EventStreamRequest,
  createSink: (onSeq: (seq: number) => void) => EventStreamSink,
  handlers: EventStreamHandlers,
  options?: EventStreamOptions,
): () => void {
  const controller = new AbortController();
  const resumable = options?.resumable;
  let cursor = resumable ? resumable.initialCursor() : 0;
  const noteSeq = (seq: number): void => {
    if (seq > cursor) {
      cursor = seq;
    }
  };

  // resumeRequest 生成续播请求：固定 GET /events?after=<当前游标>，绝不重发原请求。
  const resumeRequest = (resume: EventStreamResume): EventStreamRequest => ({
    method: "GET",
    path: `/ai/agent/${resume.sessionID}/events?after=${encodeURIComponent(String(cursor))}`,
    body: undefined,
  });

  // openOnce 发起一次开流并读到 EOF：服务端明确答复（EOF / 204 / 非 2xx / 空响应体）时按回调收尾，
  // 传输中断时抛错交由外层决定是否重连。
  const openOnce = async (req: EventStreamRequest, sink: EventStreamSink): Promise<void> => {
    const store = useAppStore();
    const rsp = await fetch(`${current_base_url()}${req.path}`, {
      method: req.method,
      signal: controller.signal,
      headers: {
        [HttpHeader.CONTENT_TYPE]: "application/json",
        [HttpHeader.ACCEPT]: "text/event-stream",
        [HttpHeader.ACCEPT_LANGUAGE]: store.language,
        [HttpHeader.CONTENT_LANGUAGE]: store.language,
        // 租户可能包含非 ASCII 字符，请求头仅允许 Latin-1，故先 URL 编码
        // （与 base.ts 拦截器行为一致，后端 TenantResolveMiddleware 会相应解码）。
        [HttpHeader.TENANT]: encodeURIComponent(store.tenant),
      },
      // 认证凭据在 HttpOnly Cookie 中：跨源请求需显式携带 Cookie（同源时浏览器默认携带）
      credentials: "include",
      body: req.method === "POST" ? JSON.stringify(req.body) : undefined,
    });
    if (rsp.status === 204) {
      (handlers.onNoContent ?? handlers.onComplete)?.();
      return;
    }
    if (!rsp.ok) {
      handlers.onError?.(await responseErrorText(rsp));
      return;
    }
    if (!rsp.body) {
      handlers.onError?.("Request failed: empty response body");
      return;
    }
    const reader = rsp.body.getReader();
    const decoder = new TextDecoder();
    for (;;) {
      const { done, value } = await reader.read();
      if (done) {
        break;
      }
      sink.push(decoder.decode(value, { stream: true }));
    }
    sink.flush();
    handlers.onComplete?.();
  };

  const run = async (): Promise<void> => {
    let attempt = 0;
    let req = request;
    for (;;) {
      try {
        // 每次尝试重建解析器：中断前的半截缓冲不再参与解析，重连后从游标位置重新累积
        await openOnce(req, createSink(noteSeq));
        return;
      } catch (err) {
        if (controller.signal.aborted) {
          return;
        }
        if (!resumable || attempt >= EVENT_STREAM_MAX_RETRIES) {
          handlers.onError?.(err instanceof Error ? err.message : String(err));
          return;
        }
        const delay = Math.min(
          EVENT_STREAM_RETRY_BASE_MS * EVENT_STREAM_RETRY_FACTOR ** attempt,
          EVENT_STREAM_RETRY_MAX_MS,
        );
        attempt += 1;
        await waitForRetry(delay, controller.signal);
        if (controller.signal.aborted) {
          return;
        }
        req = resumeRequest(resumable);
      }
    }
  };

  void run();
  return () => controller.abort();
}

// createBlockSink 块解析器：按空行（\n\n）切分事件块，逐块解析并分发；负载非 JSON 时静默跳过该块。
// 块内 `id:` 由 parseEventBlock 放进事件自身，检索试运行不参与续播，故不占用 onSeq 游标。
function createBlockSink(onEvent: (event: SSERawEvent) => void): EventStreamSink {
  let buffer = "";
  const dispatch = (block: string): void => {
    let event: SSERawEvent | null = null;
    try {
      event = parseEventBlock(block);
    } catch {
      return;
    }
    if (event) {
      onEvent(event);
    }
  };
  return {
    push(text: string): void {
      buffer += text;
      let sep = buffer.indexOf("\n\n");
      while (sep !== -1) {
        const block = buffer.slice(0, sep);
        buffer = buffer.slice(sep + 2);
        dispatch(block);
        sep = buffer.indexOf("\n\n");
      }
    },
    flush(): void {
      // 无尾随空行的残余块也需处理
      if (buffer.trim()) {
        dispatch(buffer);
      }
      buffer = "";
    },
  };
}

// streamSSE 检索试运行的块解析流（POST 携带 JSON 体）：一次性模型生成重放会重复消耗额度，
// 故声明为不可续播，传输中断时立即回调 onError。
function streamSSE(
  method: "POST" | "GET",
  path: string,
  body: unknown,
  onEvent: (event: SSERawEvent) => void,
  onError: (msg: string) => void,
  onComplete?: () => void,
): () => void {
  return openEventStream({ method, path, body }, () => createBlockSink(onEvent), {
    onError,
    onComplete,
    // 204 对试运行没有可恢复语义，仍按空响应体提示
    onNoContent: () => onError("Request failed: empty response body"),
  });
}

// agentInteractionReopen 「重新审批 / 重新回答」：POST /ai/agent/:sessionID/interaction/reopen。把
// 会话回退到该次审批 / 问卷交互的待处理状态（删除该交互之后的回答、重置交互卡片），不重跑整轮回答；
// 调用方随后经 /render 重放历史即可再次看到批准 / 拒绝按钮或待作答问卷。
export function agentInteractionReopen(
  sessionID: number,
  data: AgentInteractionReopenIn,
): AxiosPromise {
  return request.post(`/ai/agent/${sessionID}/interaction/reopen`, data);
}

// ---- 领域事件流（SSE）----
// AssistantStreamHandlers 流式处理器：onEvent 为逐条领域事件；onSeq 为可选的 SSE `id:`
// 续播游标（快照 / 连接级控制事件不携带）；onError 为开流失败；onComplete 为正常 EOF。
export interface AssistantStreamHandlers {
  onEvent?: (event: AssistantEventUnion) => void;
  onSeq?: (seq: number) => void;
  onError?: (msg: string) => void;
  onComplete?: () => void;
}

// createAssistantLineConsumer 行解析器工厂：按行识别 `id:` / `data:` 并逐条分发领域事件。
// 行为约束：空行、`:` 注释、`event:` / `retry:` 行直接跳过；`id:` 只更新待发游标；`data:` 为空或
// `[DONE]` 表示游标不生效并重置；JSON 解析失败同样重置游标；解析成功时先上报 onSeq 再下发 onEvent，
// 保证续播游标不越过已交付的事件。
export function createAssistantLineConsumer(handlers: AssistantStreamHandlers): {
  consume(line: string): void;
} {
  let pendingSeq: number | undefined;
  const consume = (line: string): void => {
    const trimmed = line.trim();
    if (
      !trimmed ||
      trimmed.startsWith(":") ||
      trimmed.startsWith("event:") ||
      trimmed.startsWith("retry:")
    ) {
      return;
    }
    if (trimmed.startsWith("id:")) {
      const parsed = Number(trimmed.slice("id:".length).trim());
      if (Number.isFinite(parsed)) {
        pendingSeq = parsed;
      }
      return;
    }
    if (!trimmed.startsWith("data:")) {
      return;
    }
    const payload = trimmed.slice("data:".length).trim();
    if (!payload || payload === "[DONE]") {
      pendingSeq = undefined;
      return;
    }
    let event: AssistantEventUnion;
    try {
      event = JSON.parse(payload) as AssistantEventUnion;
    } catch {
      pendingSeq = undefined;
      return;
    }
    if (pendingSeq !== undefined) {
      handlers.onSeq?.(pendingSeq);
      pendingSeq = undefined;
    }
    handlers.onEvent?.(event);
  };
  return { consume };
}

// createLineSink 行解析适配器：把增量文本按行切开交给行解析器，并在上报序号时同步更新传输层游标，
// 使续播的 after 始终取已交付事件的最大序号。
function createLineSink(
  handlers: AssistantStreamHandlers,
  onSeq: (seq: number) => void,
): EventStreamSink {
  const consumer = createAssistantLineConsumer({
    onSeq: (seq: number) => {
      onSeq(seq);
      handlers.onSeq?.(seq);
    },
    onEvent: handlers.onEvent,
  });
  let buffer = "";
  return {
    push(text: string): void {
      buffer += text;
      let sep = buffer.indexOf("\n");
      while (sep !== -1) {
        consumer.consume(buffer.slice(0, sep));
        buffer = buffer.slice(sep + 1);
        sep = buffer.indexOf("\n");
      }
    },
    flush(): void {
      if (buffer.trim()) {
        consumer.consume(buffer);
      }
      buffer = "";
    },
  };
}

// streamAssistantSSE 助手领域事件流（POST 携带 JSON 体；GET 用于 /render 与 /events），按行解析
// `id:` / `data:` 逐条分发；204 与空响应（无任何事件）都按正常 EOF 处理。
function streamAssistantSSE(
  method: "POST" | "GET",
  path: string,
  body: unknown,
  handlers: AssistantStreamHandlers,
  options?: EventStreamOptions,
): () => void {
  return openEventStream(
    { method, path, body },
    (onSeq) => createLineSink(handlers, onSeq),
    handlers,
    options,
  );
}

// assistantChatStream 启动一轮对话：POST /ai/agent/:sessionID/chat（事件流）。可续播：
// 传入 resumable 后断流由传输层经 /events?after= 续播，不会重发本条生成请求。
export function assistantChatStream(
  sessionID: number,
  data: AgentChatIn,
  handlers: AssistantStreamHandlers,
  options?: EventStreamOptions,
): () => void {
  return streamAssistantSSE("POST", `/ai/agent/${sessionID}/chat`, data, handlers, options);
}

// AssistantRenderPage 历史快照的分页入参：复用统一列表搜索的分页字段；page 从 1 起、1 表示最近
// 一页（页码越大越早），pageSize 为每页提问轮数（10 / 20 / 50 / 100）。
export interface AssistantRenderPage {
  page: number;
  pageSize: number;
}

// assistantRenderStream 读取历史快照（snapshot.begin/message/end + 在途实时事件）。
// 请求体复用统一分页参数，由服务端按用户提问轮次切页。快照回放失败由组件重载历史，故不可续播。
export function assistantRenderStream(
  sessionID: number,
  handlers: AssistantStreamHandlers,
  page?: AssistantRenderPage,
  options?: EventStreamOptions,
): () => void {
  return streamAssistantSSE("POST", `/ai/agent/${sessionID}/render`, page ?? {}, handlers, options);
}

// assistantActionStream 提交审批 / 问卷动作并续跑（事件流）。可续播：断流后经 /events?after= 续播，
// 避免重发动作请求造成重复续跑。
export function assistantActionStream(
  sessionID: number,
  data: AssistantActionRequest,
  handlers: AssistantStreamHandlers,
  options?: EventStreamOptions,
): () => void {
  return streamAssistantSSE("POST", `/ai/agent/${sessionID}/action`, data, handlers, options);
}

// assistantEventsStream 运行中重连：GET /ai/agent/:sessionID/events?after=<seq>（事件流）。可续播：
// 传输层重连时以已消费的最大序号重新拼 after，不会退回本次的初始游标。
export function assistantEventsStream(
  sessionID: number,
  after: number,
  handlers: AssistantStreamHandlers,
  options?: EventStreamOptions,
): () => void {
  return streamAssistantSSE(
    "GET",
    `/ai/agent/${sessionID}/events?after=${encodeURIComponent(String(Math.max(0, Math.floor(after))))}`,
    undefined,
    handlers,
    options,
  );
}

// assistantCompactStream 手动压缩上下文：POST /ai/session/:id/compact（message.compress 事件）。
// 一次性压缩不可续播，失败即回调错误。
export function assistantCompactStream(
  id: number,
  data: AgentSessionCompactIn,
  handlers: AssistantStreamHandlers,
  options?: EventStreamOptions,
): () => void {
  return streamAssistantSSE("POST", `/ai/session/${id}/compact`, data, handlers, options);
}

export function agentAbort(sessionID: number): AxiosPromise {
  return request.post(`/ai/agent/${sessionID}/abort`, {});
}

// knowledgeRetrievalDryRunStream 启动 POST /ai/retrieval/dry-run 的 SSE 流式检索试运行，
// 返回中止函数；运行期间按阶段实时回调模型原始输出与阶段状态。
export function knowledgeRetrievalDryRunStream(
  data: RetrievalDryRunIn,
  handlers: RetrievalDryRunStreamHandlers,
): () => void {
  return streamSSE(
    "POST",
    "/ai/retrieval/dry-run",
    data,
    (event) => {
      switch (event.type) {
        case "delta": {
          const payload = event.data as { stage: EvalStage; delta: string };
          handlers.onDelta?.(payload.stage, payload.delta);
          break;
        }
        case "stage":
          handlers.onStage?.(event.data as DryRunStageEvent);
          break;
        case "done":
          handlers.onDone?.(event.data as RetrievalDryRunOut);
          break;
        case "error":
          handlers.onError?.((event.data as { error: string }).error);
          break;
        default:
          break;
      }
    },
    (msg) => handlers.onError?.(msg),
  );
}
