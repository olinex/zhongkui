// 本文件由 cmd/tsgen 依据 internal/domain/ai/contract/protocol.go 的注册表生成，禁止手改。
// 重新生成：go run cmd/tsgen/main.go；漂移检查：scripts/check.sh tsgen。

// ASSISTANT_EVENT_VERSION 当前协议版本；破坏性变更时递增。
export const ASSISTANT_EVENT_VERSION = 1 as const;

// ASSISTANT_UNSUPPORTED_BLOCK_LABEL_KEY 未知内容块的降级提示文案键。
export const ASSISTANT_UNSUPPORTED_BLOCK_LABEL_KEY = "page.aiAssistant.block.unsupported";

// AssistantEventType 是枚举类型 EventType 的取值空间。
export type AssistantEventType =
  | "snapshot.begin"
  | "snapshot.message"
  | "snapshot.end"
  | "resume.begin"
  | "resume.reset"
  | "stream.gap"
  | "run.idle"
  | "turn.started"
  | "turn.preempted"
  | "message.started"
  | "message.persisted"
  | "block.created"
  | "block.delta"
  | "block.updated"
  | "tool.call.updated"
  | "message.citations"
  | "message.compress"
  | "interaction.waiting"
  | "interaction.resumed"
  | "turn.completed"
  | "turn.error";

// AssistantBlockKind 是枚举类型 BlockKind 的取值空间。
export type AssistantBlockKind =
  | "reasoning"
  | "content"
  | "tool_calls"
  | "approval"
  | "questionnaire"
  | "next_steps";

// AssistantToolCallStatus 是枚举类型 ToolCallStatus 的取值空间。
export type AssistantToolCallStatus =
  | "start"
  | "done"
  | "failed";

// AssistantInteractionSubstate 是枚举类型 InteractionSubstate 的取值空间。
export type AssistantInteractionSubstate =
  | "approval"
  | "answer";

// AssistantCompressPhase 是枚举类型 CompressPhase 的取值空间。
export type AssistantCompressPhase =
  | "running"
  | "done"
  | "failed";

// AssistantAuditLevel 是枚举类型 AuditLevel 的取值空间。
export type AssistantAuditLevel =
  | "must"
  | "suggest"
  | "auto"
  | "none"
  | "unavailable";

// AssistantToolExecOwner 是枚举类型 ToolExecOwner 的取值空间。
export type AssistantToolExecOwner =
  | "client"
  | "backend";

// AssistantRunPhase 是枚举类型 AgentRunPhase 的取值空间。
export type AssistantRunPhase =
  | "none"
  | "running"
  | "done"
  | "failed"
  | "cancelled"
  | "suspended";

// AssistantTurnErrorCode 是枚举类型 AgentTurnErrorCode 的取值空间。
export type AssistantTurnErrorCode =
  | "none"
  | "retrying"
  | "context_overflow"
  | "provider_error"
  | "cancelled"
  | "restarted";

// AssistantUsage 对应 contract.Usage。
export interface AssistantUsage {
  // PromptTokens 提示 token 累计。
  promptTokens: number;
  // CompletionTokens 补全 token 累计。
  completionTokens: number;
  // TotalTokens 合计 token。
  totalTokens: number;
  // ElapsedMs 本轮总耗时（毫秒）。
  elapsedMs: number;
}

// AssistantCompressState 对应 contract.CompressState。
export interface AssistantCompressState {
  // Phase 压缩阶段（running / done / failed）。
  phase: AssistantCompressPhase;
  // Draft 摘要增量文本（仅 running 有值）。
  draft?: string;
  // Summary 压缩完成后的摘要全文（仅 done 有值）：实时取 compress_done，历史回放取压缩检查点， 供前端在折叠态下点击展开查看。
  summary?: string;
  // Reason 推进原因（auto / manual / rolling）。
  reason?: string;
  // TokensBefore 推进前会话上下文占用 token。
  tokensBefore?: number;
  // TokensBeforeEstimated 标记 TokensBefore 是否为估算值（无真实测量时按窗口消息估算）， 供界面把它标注为估算而不与真实测量混用。
  tokensBeforeEstimated?: boolean;
  // FoldedCount 本次折叠进摘要的消息条数。
  foldedCount?: number;
  // TokensAfter 推进后上下文占用的即时估算 token。
  tokensAfter?: number;
  // CreatedAt 本次推进的落库时刻（仅历史回放有值）：作为「压缩后首个真实测量」的时间分界； 实时事件不携带该字段，由前端按压缩完成时刻补齐。
  createdAt?: string;
}

// AssistantMessageSnapshot 对应 contract.MessageSnapshot。
export interface AssistantMessageSnapshot {
  // ID 消息主键。
  id: number;
  // Role 消息角色（user / assistant / system）。
  role: string;
  // Content 消息正文：仅作纯文本兜底与复制 / 提问导航用。
  content: string;
  // CreatedAt 创建时间；仅合成的中断提示快照无持久消息行，不带该字段。
  createdAt?: string;
  // PromptTokens 助手消息的提示 token 累计；用户消息为 0。
  promptTokens: number;
  // CompletionTokens 助手消息的补全 token 累计；用户消息为 0。
  completionTokens: number;
  // TotalTokens 助手消息的合计 token；用户消息为 0。
  totalTokens: number;
  // ElapsedMs 助手消息的总耗时（毫秒）；用户消息为 0。
  elapsedMs: number;
  // Phase 助手消息所属回合的终态阶段（done/failed/cancelled/suspended/none）；用户 / 系统消息 与不承载阶段的块组为 none。取值来自枚举类 agentRunPhase。
  phase: AssistantRunPhase;
  // UserMessageIndex 用户消息在会话内的序号（从 1 起），供回退 / 分支定位。
  userMessageIndex?: number;
  // SkillID 本条用户消息所在轮次选用的技能 ID，0 表示未选技能；仅用户消息有值。
  skillID?: number;
  // SkillName 本条用户消息所在轮次选用的技能名称快照，空表示未选技能；仅用户消息有值。
  skillName?: string;
  // Citations 检索引用。
  citations?: AssistantRetrievalResult[];
  // Compress 该消息锚定的历史压缩记录。
  compress?: AssistantCompressState;
  // Blocks 该助手消息的有序内容块（按 Seq 升序）；用户消息缺省。
  blocks?: AssistantMessageBlock[];
  // PendingCalls 该助手消息仍待用户输入的挂起调用清单。
  pendingCalls?: AssistantPendingCallSnapshot[];
}

// AssistantUserMessageSnapshot 对应 contract.UserMessageSnapshot。
export interface AssistantUserMessageSnapshot {
  // MessageID 用户消息主键。
  messageID: number;
  // Content 提问正文。
  content: string;
  // CreatedAt 创建时间。
  createdAt: string;
  // UserIndex 该提问在会话内的序号（从 1 起）。
  userIndex: number;
  // SkillID 本轮选用的技能 ID，0 表示未选技能。
  skillID?: number;
  // SkillName 本轮选用的技能名称快照，空表示未选技能。
  skillName?: string;
}

// AssistantToolCallRecord 对应 contract.ToolCallRecord。
export interface AssistantToolCallRecord {
  // CallID 本次调用的唯一标识（与模型 tool call id 一致）。
  callID: string;
  // ToolName 工具名。
  toolName: string;
  // Arguments 模型给出的调用入参（原始 JSON 文本）。
  arguments: string;
  // AuditLevel 本条调用的审核重要级。
  auditLevel: AssistantAuditLevel;
  // ExecOwner 执行归属：client 由前端执行，backend 由后端执行。
  execOwner: AssistantToolExecOwner;
  // Round 该次调用所属的工具轮次（从 1 起）；同一轮并发调用在前端聚为一组。
  round?: number;
  // Status 调用状态（start / done / failed）。
  status: AssistantToolCallStatus;
  // ElapsedMs 调用耗时（毫秒，仅 done / failed 有值）。
  elapsedMs: number;
  // Error 调用失败信息（仅 failed 有值）。
  error?: string;
  // Result 调用结果文本（仅 done 有值）。
  result?: string;
}

// AssistantApprovalCallRecord 对应 contract.ApprovalCallRecord。
export interface AssistantApprovalCallRecord {
  // CallID 本次调用的唯一标识。
  callID: string;
  // ToolName 工具名。
  toolName: string;
  // Arguments 模型给出的调用入参（原始 JSON 文本）。
  arguments: string;
  // AuditLevel 本条调用的审核重要级。
  auditLevel: AssistantAuditLevel;
  // ApprovalRequired 合成后的最终结论：true 表示需人工审核。
  approvalRequired: boolean;
  // ExecOwner 执行归属：client 由前端执行，backend 由后端执行。
  execOwner: AssistantToolExecOwner;
  // Decision 用户决策：缺省表示尚无最终决策，true 批准、false 拒绝。
  decision?: boolean;
  // Result 调用结果文本（仅已批准并执行完成时有值）。
  result?: string;
  // Error 调用失败信息（仅执行失败时有值）。
  error?: string;
}

// AssistantPendingCallSnapshot 对应 contract.PendingCallSnapshot。
export interface AssistantPendingCallSnapshot {
  callID: string;
  toolName: string;
  arguments: string;
  execOwner: AssistantToolExecOwner;
  auditLevel: AssistantAuditLevel;
  approvalRequired: boolean;
  round?: number;
  interruptID?: string;
  // MessageID 该挂起所锚定的助手消息 ID。
  messageID?: number;
}

// AssistantMessageBlock 对应 contract.Block。
export interface AssistantMessageBlock {
  // Seq 块在所属消息内的单调序号（从 1 起），即真实产生顺序。
  seq: number;
  // Kind 块类型。
  kind: AssistantBlockKind;
  // Payload 块的明文 JSON 载荷，形状按 Kind 区分。
  payload: unknown;
}

// AssistantQuestionnaireOption 对应 contract.QuestionnaireOption。
export interface AssistantQuestionnaireOption {
  text: string;
  detail?: string;
}

// AssistantQuestionnaireQuestion 对应 contract.QuestionnaireQuestion。
export interface AssistantQuestionnaireQuestion {
  id: string;
  question: string;
  options: AssistantQuestionnaireOption[];
}

// AssistantQuestionnaireAnswer 对应 contract.QuestionnaireAnswer。
export interface AssistantQuestionnaireAnswer {
  questionID: string;
  answered: boolean;
  answer: string;
  custom: boolean;
}

// AssistantNextStep 对应 contract.NextStep。
export interface AssistantNextStep {
  title?: string;
  text: string;
  reason?: string;
  recommended?: boolean;
}

// AssistantRetrievalResult 对应 contract.RetrievalResult。
export interface AssistantRetrievalResult {
  documentID: string;
  tenantName: string;
  title: string;
  chunkIndex: number;
  content: string;
  score: number;
  lowConfidence?: boolean;
}

// AssistantSnapshotBeginPayload 对应 contract.SnapshotBeginPayload。
export interface AssistantSnapshotBeginPayload {
  // Mode 快照模式；当前固定为 history。
  mode: string;
  // BlockWatermark 快照中助手消息已分配的最大块序号：客户端据此知道续跑的块从该值之后继续， 不会与已回放的块冲突。
  blockWatermark?: number;
  // FirstUserMessageIndex 本页首轮提问在会话内的序号（从 1 起、仅计用户消息）；无提问为 0。
  firstUserMessageIndex: number;
  // LastUserMessageIndex 本页末轮提问在会话内的序号（从 1 起、仅计用户消息）；无提问为 0。
  lastUserMessageIndex: number;
  // UserMessageCount 会话用户提问总数：前端据此判断提问索引与页窗口是否一致。
  userMessageCount: number;
  // HasEarlier 是否存在比本页更早的提问轮次。
  hasEarlier: boolean;
  // HasLater 是否存在比本页更晚的提问轮次。
  hasLater: boolean;
}

// AssistantSnapshotMessagePayload 对应 contract.SnapshotMessagePayload。
export interface AssistantSnapshotMessagePayload {
  // Message 消息终态：含内容块、引用、压缩与挂起调用。
  message: AssistantMessageSnapshot;
}

// AssistantSnapshotEndPayload 对应 contract.SnapshotEndPayload（无字段）。
export type AssistantSnapshotEndPayload = Record<string, never>;

// AssistantResumeBeginPayload 对应 contract.ResumeBeginPayload。
export interface AssistantResumeBeginPayload {
  // RunID 正在续播的运行 ID。
  runID: string;
  // FromSeq 客户端最后看到的游标，服务端重放其后的缓冲事件。
  fromSeq: number;
}

// AssistantResumeResetPayload 对应 contract.ResumeResetPayload。
export interface AssistantResumeResetPayload {
  // Reason 失效原因（gap 表示游标已超出缓冲区，expired 表示运行已结束）。
  reason: string;
}

// AssistantStreamGapPayload 对应 contract.StreamGapPayload。
export interface AssistantStreamGapPayload {
  // FromSeq 被丢弃区间的首个游标（含）。
  fromSeq: number;
  // ToSeq 被丢弃区间的末个游标（含）。
  toSeq: number;
  // Dropped 被丢弃的事件条数。
  dropped: number;
}

// AssistantRunIdlePayload 对应 contract.RunIdlePayload。
export interface AssistantRunIdlePayload {
  // Phase 会话最近一条助手消息的回合阶段（done / failed / cancelled / suspended / none）： none 表示会话尚无助手消息，其余取值表示那次回合的终态。
  phase: AssistantRunPhase;
}

// AssistantTurnStartedPayload 对应 contract.TurnStartedPayload。
export interface AssistantTurnStartedPayload {
  // RunID 本次运行 ID。
  runID: string;
  // Resumed 是否为审批 / 问卷提交后的续跑；续跑不新建助手气泡。
  resumed: boolean;
  // AssistantMessageID 续跑或已完成回合的助手消息 ID。
  assistantMessageID?: number;
  // UserMessage 新提问的用户消息事实；续跑时缺省。
  userMessage?: AssistantUserMessageSnapshot;
}

// AssistantTurnPreemptedPayload 对应 contract.TurnPreemptedPayload。
export interface AssistantTurnPreemptedPayload {
  // ByRunID 抢占该回合的新运行 ID。
  byRunID: string;
}

// AssistantMessageStartedPayload 对应 contract.MessageStartedPayload。
export interface AssistantMessageStartedPayload {
  // Role 消息角色，当前固定为 assistant。
  role: string;
  // MessageID 助手消息 ID；尚未落库时缺省。
  messageID?: number;
}

// AssistantMessagePersistedPayload 对应 contract.MessagePersistedPayload。
export interface AssistantMessagePersistedPayload {
  // MessageID 已落库的助手消息主键。
  messageID: number;
}

// AssistantBlockCreatedPayload 对应 contract.BlockCreatedPayload。
export interface AssistantBlockCreatedPayload {
  // BlockSeq 块在助手消息内的序号（从 1 起）。
  blockSeq: number;
  // Kind 块类型。
  kind: AssistantBlockKind;
  // Payload 块的初始载荷。
  payload: unknown;
}

// AssistantBlockDeltaPayload 对应 contract.BlockDeltaPayload。
export interface AssistantBlockDeltaPayload {
  // BlockSeq 目标块的序号。
  blockSeq: number;
  // Kind 块类型（仅 reasoning / content）。
  kind: AssistantBlockKind;
  // Text 本次追加的增量文本。
  text: string;
}

// AssistantBlockUpdatedPayload 对应 contract.BlockUpdatedPayload。
export interface AssistantBlockUpdatedPayload {
  // BlockSeq 目标块的序号。
  blockSeq: number;
  // Kind 块类型。
  kind: AssistantBlockKind;
  // Payload 更新后的整块载荷。
  payload: unknown;
}

// AssistantToolCallUpdatedPayload 对应 contract.ToolCallUpdatedPayload。
export interface AssistantToolCallUpdatedPayload {
  // BlockSeq 该调用所属 tool_calls 块的序号。
  blockSeq: number;
  // Call 更新后的调用记录。
  call: AssistantToolCallRecord;
}

// AssistantMessageCitationsPayload 对应 contract.MessageCitationsPayload。
export interface AssistantMessageCitationsPayload {
  // Citations 检索引用列表。
  citations: AssistantRetrievalResult[];
}

// AssistantMessageCompressPayload 对应 contract.MessageCompressPayload。
export interface AssistantMessageCompressPayload {
  // Compress 压缩展示态。
  compress: AssistantCompressState;
}

// AssistantInteractionWaitingPayload 对应 contract.InteractionWaitingPayload。
export interface AssistantInteractionWaitingPayload {
  // Substate 等待子状态（approval / answer）。
  substate: AssistantInteractionSubstate;
  // InterruptIDs 本轮挂起的根中断 ID。
  interruptIDs: string[];
  // BlockSeq 触发等待的块序号，供多轮挂起时定位。
  blockSeq?: number;
}

// AssistantInteractionResumedPayload 对应 contract.InteractionResumedPayload。
export interface AssistantInteractionResumedPayload {
  // InterruptIDs 已消费的根中断 ID。
  interruptIDs: string[];
}

// AssistantTurnCompletedPayload 对应 contract.TurnCompletedPayload。
export interface AssistantTurnCompletedPayload {
  // Phase 回合终态阶段（done / failed / cancelled）。
  phase: AssistantRunPhase;
  // MessageID 落库后的助手消息 ID。
  messageID?: number;
  // Usage 本轮用量合计。
  usage?: AssistantUsage;
}

// AssistantTurnErrorPayload 对应 contract.TurnErrorPayload。
export interface AssistantTurnErrorPayload {
  // Message 本地化错误文案。
  message: string;
  // Code 回合错误码，取值来自枚举类 agentTurnErrorCode；none 表示无错误。
  code: AssistantTurnErrorCode;
}

// AssistantReasoningBlockPayload 对应 contract.ReasoningBlockPayload。
export interface AssistantReasoningBlockPayload {
  // Text 思考文本；实时流中由 block.delta 追加，收敛事件携带终态全文。
  text: string;
}

// AssistantContentBlockPayload 对应 contract.ContentBlockPayload。
export interface AssistantContentBlockPayload {
  // Text 正文文本；实时流中由 block.delta 追加，收敛事件携带终态全文。
  text: string;
}

// AssistantToolCallsBlockPayload 对应 contract.ToolCallsBlockPayload。
export interface AssistantToolCallsBlockPayload {
  // Calls 本轮调用记录；创建时仅首条，其后由 tool.call.updated 按 CallID 增量更新。
  calls: AssistantToolCallRecord[];
}

// AssistantApprovalBlockPayload 对应 contract.ApprovalBlockPayload。
export interface AssistantApprovalBlockPayload {
  // Calls 本轮待审批调用。
  calls: AssistantApprovalCallRecord[];
  // CallIDs 卡片上的全部调用 ID（含已决策行），供「重新审批」回退定位。
  callIDs?: string[];
}

// AssistantQuestionnaireBlockPayload 对应 contract.QuestionnaireBlockPayload。
export interface AssistantQuestionnaireBlockPayload {
  // Questions 本轮题目。
  questions: AssistantQuestionnaireQuestion[];
  // Answers 本轮用户作答；未作答或取消时缺省。
  answers?: AssistantQuestionnaireAnswer[];
  // Awaiting 本轮是否仍待用户作答。
  awaiting: boolean;
  // InterruptIDs 本轮 ask_user 调用的根中断 ID，供「重新回答」回退定位。
  interruptIDs?: string[];
}

// AssistantNextStepsBlockPayload 对应 contract.NextStepsBlockPayload。
export interface AssistantNextStepsBlockPayload {
  // Steps 推荐项，顺序即推荐程度（首条最推荐）。
  steps: AssistantNextStep[];
}

// AssistantBlock 是一块内容：kind 与 payload 一一对应（见 contract.ProtocolBlocks）。
export type AssistantBlock =
  | { kind: "reasoning"; payload: AssistantReasoningBlockPayload }
  | { kind: "content"; payload: AssistantContentBlockPayload }
  | { kind: "tool_calls"; payload: AssistantToolCallsBlockPayload }
  | { kind: "approval"; payload: AssistantApprovalBlockPayload }
  | { kind: "questionnaire"; payload: AssistantQuestionnaireBlockPayload }
  | { kind: "next_steps"; payload: AssistantNextStepsBlockPayload };

// AssistantEvent 是单条 SSE 事件信封：data 行的 JSON 形状。
export interface AssistantEvent<T = unknown> {
  // V 协议版本。
  v: typeof ASSISTANT_EVENT_VERSION;
  // Seq 实时游标：同一 RunID 内从 1 单调递增；历史快照内为回放序号。
  seq: number;
  // Type 事件类型。
  type: AssistantEventType;
  // SessionID 会话 ID。
  sessionID: number;
  // RunID 实时运行 ID；历史快照不携带。
  runID?: string;
  // MessageID 事件所属助手消息 ID；尚未落库时缺省。
  messageID?: number;
  // TS 服务端时间（JSON 序列化为 RFC3339）。
  ts: string;
  // Payload 事件载荷：按 Type 解释。
  payload: T;
}

// AssistantEventPayloadMap 事件类型到载荷类型的映射。
export interface AssistantEventPayloadMap {
  "snapshot.begin": AssistantSnapshotBeginPayload;
  "snapshot.message": AssistantSnapshotMessagePayload;
  "snapshot.end": AssistantSnapshotEndPayload;
  "resume.begin": AssistantResumeBeginPayload;
  "resume.reset": AssistantResumeResetPayload;
  "stream.gap": AssistantStreamGapPayload;
  "run.idle": AssistantRunIdlePayload;
  "turn.started": AssistantTurnStartedPayload;
  "turn.preempted": AssistantTurnPreemptedPayload;
  "message.started": AssistantMessageStartedPayload;
  "message.persisted": AssistantMessagePersistedPayload;
  "block.created": AssistantBlockCreatedPayload;
  "block.delta": AssistantBlockDeltaPayload;
  "block.updated": AssistantBlockUpdatedPayload;
  "tool.call.updated": AssistantToolCallUpdatedPayload;
  "message.citations": AssistantMessageCitationsPayload;
  "message.compress": AssistantMessageCompressPayload;
  "interaction.waiting": AssistantInteractionWaitingPayload;
  "interaction.resumed": AssistantInteractionResumedPayload;
  "turn.completed": AssistantTurnCompletedPayload;
  "turn.error": AssistantTurnErrorPayload;
}

// AssistantEventOf 指定类型的事件：type 与 payload 同时收窄。
export type AssistantEventOf<T extends AssistantEventType> = AssistantEvent<
  AssistantEventPayloadMap[T]
> & { type: T };

// AssistantEventUnion 全部事件的联合类型，供解析器穷举分派。
export type AssistantEventUnion = {
  [K in AssistantEventType]: AssistantEventOf<K>;
}[AssistantEventType];
