// 本文件由 cmd/tsgen 依据 internal/models/enum.go 的枚举注册表生成，禁止手改。
// 重新生成：go run cmd/tsgen/main.go；漂移检查：scripts/check.sh tsgen。

// AGENT_ACTION 是 AI 助手动作常量：前端按钮提交的动作名直接引用这里，禁止手写字面量。
export const AGENT_ACTION = {
  approvalDecide: "approval.decide",
  questionnaireSubmit: "questionnaire.submit",
  chatSend: "chat.send",
  messageCopy: "message.copy",
  messageRollback: "message.rollback",
  messageBranch: "message.branch",
  messageCompact: "message.compact",
} as const;

// AgentAction 是 AGENT_ACTION 的取值联合。
export type AgentAction = (typeof AGENT_ACTION)[keyof typeof AGENT_ACTION];

// AGENT_TURN_ERROR_CODE 是回合错误码常量：前端据 code 区分重试 / 超限 / 供应商错误等终态。
export const AGENT_TURN_ERROR_CODE = {
  none: "none",
  retrying: "retrying",
  contextOverflow: "context_overflow",
  providerError: "provider_error",
  cancelled: "cancelled",
  restarted: "restarted",
} as const;

// AgentTurnErrorCode 是 AGENT_TURN_ERROR_CODE 的取值联合。
export type AgentTurnErrorCode = (typeof AGENT_TURN_ERROR_CODE)[keyof typeof AGENT_TURN_ERROR_CODE];
