// 本文件是 AI 助手线上协议的唯一声明处：事件信封、事件类型、内容块与全部载荷结构，以及供前端
// 类型生成使用的注册表。实时流与历史快照共用同一套块模型；前端 TS 声明由 cmd/tsgen 读取此处的
// 注册表生成，禁止在 web/ 下再手写副本。

package contract

import (
	"fmt"
	"time"

	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/models"
)

// ProtocolVersion 是当前事件协议版本；破坏性变更时递增，客户端据其决定是否降级。
const ProtocolVersion = 1

// UnsupportedBlockLabelKey 是前端渲染未知内容块时的双语 label 键：后端新增块类型而前端尚未实现
// 渲染分支时，界面据此给出显式降级提示，而不是静默丢弃该块。
const UnsupportedBlockLabelKey = "page.aiAssistant.block.unsupported"

// EventType 是 AI 助手 SSE 的事件类型标识。
type EventType string

// 事件类型常量：与协议文档「事件目录」一一对应。
const (
	// EventTypeSnapshotBegin 历史快照开始：客户端清空消息列表与运行状态。
	EventTypeSnapshotBegin EventType = "snapshot.begin"
	// EventTypeSnapshotMessage 历史快照中的一条消息（含终态块与元信息）。
	EventTypeSnapshotMessage EventType = "snapshot.message"
	// EventTypeSnapshotEnd 历史快照结束：客户端结束加载态。
	EventTypeSnapshotEnd EventType = "snapshot.end"
	// EventTypeResumeBegin 断线续播开始：服务端即将重放 seq 之后的事件。
	EventTypeResumeBegin EventType = "resume.begin"
	// EventTypeResumeReset 续播游标已失效：客户端应重新调用 /render 获取快照。
	EventTypeResumeReset EventType = "resume.reset"
	// EventTypeStreamGap 实时订阅通道满导致事件被丢弃：载荷给出被丢弃的游标区间。
	EventTypeStreamGap EventType = "stream.gap"
	// EventTypeRunIdle 无在途运行时的控制事件：载荷给出会话最近一次回合的阶段后即关闭。
	EventTypeRunIdle EventType = "run.idle"
	// EventTypeTurnStarted 新一轮或续跑开始。
	EventTypeTurnStarted EventType = "turn.started"
	// EventTypeTurnPreempted 旧回合被新提问抢占。
	EventTypeTurnPreempted EventType = "turn.preempted"
	// EventTypeMessageStarted 助手消息开始，前端据此创建气泡。
	EventTypeMessageStarted EventType = "message.started"
	// EventTypeMessagePersisted 助手消息已落库，前端回填消息主键。
	EventTypeMessagePersisted EventType = "message.persisted"
	// EventTypeBlockCreated 新建内容块。
	EventTypeBlockCreated EventType = "block.created"
	// EventTypeBlockDelta 思考 / 正文增量。
	EventTypeBlockDelta EventType = "block.delta"
	// EventTypeBlockUpdated 块收敛或非工具块的原位更新。
	EventTypeBlockUpdated EventType = "block.updated"
	// EventTypeToolCallUpdated 单条工具调用状态变化。
	EventTypeToolCallUpdated EventType = "tool.call.updated"
	// EventTypeMessageCitations 检索引用就绪。
	EventTypeMessageCitations EventType = "message.citations"
	// EventTypeMessageCompress 上下文压缩开始、增量或完成。
	EventTypeMessageCompress EventType = "message.compress"
	// EventTypeInteractionWaiting 进入待审批 / 待作答。
	EventTypeInteractionWaiting EventType = "interaction.waiting"
	// EventTypeInteractionResumed 用户提交交互后回合继续。
	EventTypeInteractionResumed EventType = "interaction.resumed"
	// EventTypeTurnCompleted 回合到达终态。
	EventTypeTurnCompleted EventType = "turn.completed"
	// EventTypeTurnError 请求或生成失败。
	EventTypeTurnError EventType = "turn.error"
)

// Event 是 SSE 的单条事件信封：data 行即该结构的 JSON。
type Event struct {
	// V 协议版本。
	V int `json:"v"`
	// Seq 实时游标：同一 RunID 内从 1 单调递增；历史快照内为回放序号。
	Seq int `json:"seq"`
	// Type 事件类型。
	Type EventType `json:"type"`
	// SessionID 会话 ID。
	SessionID uint `json:"sessionID"`
	// RunID 实时运行 ID；历史快照不携带。
	RunID string `json:"runID,omitempty"`
	// MessageID 事件所属助手消息 ID；尚未落库时缺省。
	MessageID uint `json:"messageID,omitempty"`
	// TS 服务端时间（JSON 序列化为 RFC3339）。
	TS time.Time `json:"ts"`
	// Payload 事件载荷：按 Type 解释。
	Payload any `json:"payload,omitempty"`
}

// Validate 校验事件的必填字段，供构造与测试使用。
func (e Event) Validate() error {
	if e.V != ProtocolVersion {
		return fmt.Errorf("assistant: unsupported event version %d", e.V)
	}
	if e.Seq <= 0 {
		return fmt.Errorf("assistant: invalid event seq %d", e.Seq)
	}
	if e.Type == "" {
		return fmt.Errorf("assistant: empty event type")
	}
	if e.SessionID == 0 {
		return fmt.Errorf("assistant: empty session id")
	}
	return nil
}

// BlockKind 是助手消息内容块的类型。
type BlockKind string

// 内容块类型常量：与前端渲染分派及持久化块模型一致。
const (
	// BlockKindReasoning 一段连续思考文本。
	BlockKindReasoning BlockKind = "reasoning"
	// BlockKindContent 一段连续正文文本。
	BlockKindContent BlockKind = "content"
	// BlockKindToolCalls 同一轮发起的工具调用组。
	BlockKindToolCalls BlockKind = "tool_calls"
	// BlockKindApproval 一轮待审批调用清单。
	BlockKindApproval BlockKind = "approval"
	// BlockKindQuestionnaire 一轮 ask_user 问卷。
	BlockKindQuestionnaire BlockKind = "questionnaire"
	// BlockKindNextSteps 回答末尾的推荐下一步。
	BlockKindNextSteps BlockKind = "next_steps"
)

// Block 是助手消息内的一块内容：Seq 为消息内单调序号（从 1 起），Kind 为块类型，
// Payload 按 Kind 解释（见各 Block*Payload 结构）。
type Block struct {
	// Seq 块在所属消息内的单调序号（从 1 起），即真实产生顺序。
	Seq int `json:"seq"`
	// Kind 块类型。
	Kind BlockKind `json:"kind"`
	// Payload 块的明文 JSON 载荷，形状按 Kind 区分。
	Payload any `json:"payload"`
}

// ToolCallStatus 是工具调用的生命周期状态。
type ToolCallStatus string

// 工具调用状态常量。
const (
	// ToolCallStatusStart 调用已发起、结果尚未返回。
	ToolCallStatusStart ToolCallStatus = "start"
	// ToolCallStatusDone 调用成功完成。
	ToolCallStatusDone ToolCallStatus = "done"
	// ToolCallStatusFailed 调用失败。
	ToolCallStatusFailed ToolCallStatus = "failed"
)

// InteractionSubstate 是会话等待用户输入的子状态。
type InteractionSubstate string

// 交互子状态常量：审批等待 / 问卷作答等待。
const (
	// InteractionSubstateApproval 等待人工审批。
	InteractionSubstateApproval InteractionSubstate = "approval"
	// InteractionSubstateAnswer 等待问卷作答。
	InteractionSubstateAnswer InteractionSubstate = "answer"
)

// CompressPhase 是上下文压缩的展示阶段。
type CompressPhase string

// 压缩阶段常量。
const (
	// CompressPhaseRunning 压缩进行中（摘要增量流式产出）。
	CompressPhaseRunning CompressPhase = "running"
	// CompressPhaseDone 压缩完成。
	CompressPhaseDone CompressPhase = "done"
	// CompressPhaseFailed 压缩失败。
	CompressPhaseFailed CompressPhase = "failed"
)

// ReasoningBlockPayload 是一段连续思考文本。
type ReasoningBlockPayload struct {
	// Text 思考文本；实时流中由 block.delta 追加，收敛事件携带终态全文。
	Text string `json:"text"`
}

// ContentBlockPayload 是一段连续正文文本。
type ContentBlockPayload struct {
	// Text 正文文本；实时流中由 block.delta 追加，收敛事件携带终态全文。
	Text string `json:"text"`
}

// ToolCallRecord 是一条工具调用从发起到结果的完整事实。
type ToolCallRecord struct {
	// CallID 本次调用的唯一标识（与模型 tool call id 一致）。
	CallID string `json:"callID"`
	// ToolName 工具名。
	ToolName string `json:"toolName"`
	// Arguments 模型给出的调用入参（原始 JSON 文本）。
	Arguments string `json:"arguments"`
	// AuditLevel 本条调用的审核重要级。
	AuditLevel AuditLevel `json:"auditLevel"`
	// ExecOwner 执行归属：client 由前端执行，backend 由后端执行。
	ExecOwner ToolExecOwner `json:"execOwner"`
	// Round 该次调用所属的工具轮次（从 1 起）；同一轮并发调用在前端聚为一组。
	Round int `json:"round,omitempty"`
	// Status 调用状态（start / done / failed）。
	Status ToolCallStatus `json:"status"`
	// ElapsedMs 调用耗时（毫秒，仅 done / failed 有值）。
	ElapsedMs int64 `json:"elapsedMs"`
	// Error 调用失败信息（仅 failed 有值）。
	Error string `json:"error,omitempty"`
	// Result 调用结果文本（仅 done 有值）。
	Result string `json:"result,omitempty"`
}

// ToolCallsBlockPayload 是同一轮发起的工具调用组。
type ToolCallsBlockPayload struct {
	// Calls 本轮调用记录；创建时仅首条，其后由 tool.call.updated 按 CallID 增量更新。
	Calls []ToolCallRecord `json:"calls"`
}

// ApprovalCallRecord 是一轮待审批调用的单条记录。
type ApprovalCallRecord struct {
	// CallID 本次调用的唯一标识。
	CallID string `json:"callID"`
	// ToolName 工具名。
	ToolName string `json:"toolName"`
	// Arguments 模型给出的调用入参（原始 JSON 文本）。
	Arguments string `json:"arguments"`
	// AuditLevel 本条调用的审核重要级。
	AuditLevel AuditLevel `json:"auditLevel"`
	// ApprovalRequired 合成后的最终结论：true 表示需人工审核。
	ApprovalRequired bool `json:"approvalRequired"`
	// ExecOwner 执行归属：client 由前端执行，backend 由后端执行。
	ExecOwner ToolExecOwner `json:"execOwner"`
	// Decision 用户决策：缺省表示尚无最终决策，true 批准、false 拒绝。
	Decision *bool `json:"decision,omitempty"`
	// Result 调用结果文本（仅已批准并执行完成时有值）。
	Result string `json:"result,omitempty"`
	// Error 调用失败信息（仅执行失败时有值）。
	Error string `json:"error,omitempty"`
}

// ApprovalBlockPayload 是一轮待审批调用清单。
type ApprovalBlockPayload struct {
	// Calls 本轮待审批调用。
	Calls []ApprovalCallRecord `json:"calls"`
	// CallIDs 卡片上的全部调用 ID（含已决策行），供「重新审批」回退定位。
	CallIDs []string `json:"callIDs,omitempty"`
}

// QuestionnaireBlockPayload 是一轮 ask_user 问卷：题目、作答与是否仍待回答。
type QuestionnaireBlockPayload struct {
	// Questions 本轮题目。
	Questions []QuestionnaireQuestion `json:"questions"`
	// Answers 本轮用户作答；未作答或取消时缺省。
	Answers []QuestionnaireAnswer `json:"answers,omitempty"`
	// Awaiting 本轮是否仍待用户作答。
	Awaiting bool `json:"awaiting"`
	// InterruptIDs 本轮 ask_user 调用的根中断 ID，供「重新回答」回退定位。
	InterruptIDs []string `json:"interruptIDs,omitempty"`
}

// NextStepsBlockPayload 是回答末尾的推荐下一步。
type NextStepsBlockPayload struct {
	// Steps 推荐项，顺序即推荐程度（首条最推荐）。
	Steps []NextStep `json:"steps"`
}

// Usage 是一轮助手消息的用量合计。
type Usage struct {
	// PromptTokens 提示 token 累计。
	PromptTokens int `json:"promptTokens"`
	// CompletionTokens 补全 token 累计。
	CompletionTokens int `json:"completionTokens"`
	// TotalTokens 合计 token。
	TotalTokens int `json:"totalTokens"`
	// ElapsedMs 本轮总耗时（毫秒）。
	ElapsedMs int64 `json:"elapsedMs"`
}

// CompressState 是上下文压缩的展示态。
type CompressState struct {
	// Phase 压缩阶段（running / done / failed）。
	Phase CompressPhase `json:"phase"`
	// Draft 摘要增量文本（仅 running 有值）。
	Draft string `json:"draft,omitempty"`
	// Summary 压缩完成后的摘要全文（仅 done 有值）：实时取 compress_done，历史回放取压缩检查点，
	// 供前端在折叠态下点击展开查看。
	Summary string `json:"summary,omitempty"`
	// Reason 推进原因（auto / manual / rolling）。
	Reason string `json:"reason,omitempty"`
	// TokensBefore 推进前会话上下文占用 token。
	TokensBefore int `json:"tokensBefore,omitempty"`
	// TokensBeforeEstimated 标记 TokensBefore 是否为估算值（无真实测量时按窗口消息估算），
	// 供界面把它标注为估算而不与真实测量混用。
	TokensBeforeEstimated bool `json:"tokensBeforeEstimated,omitempty"`
	// FoldedCount 本次折叠进摘要的消息条数。
	FoldedCount int `json:"foldedCount,omitempty"`
	// TokensAfter 推进后上下文占用的即时估算 token。
	TokensAfter int `json:"tokensAfter,omitempty"`
	// CreatedAt 本次推进的落库时刻（仅历史回放有值）：作为「压缩后首个真实测量」的时间分界；
	// 实时事件不携带该字段，由前端按压缩完成时刻补齐。
	CreatedAt *time.Time `json:"createdAt,omitempty"`
}

// PendingCallSnapshot 是历史快照中的一条挂起调用：在 PendingCall 基础上补充锚点消息 ID。
type PendingCallSnapshot struct {
	PendingCall
	// MessageID 该挂起所锚定的助手消息 ID。
	MessageID uint `json:"messageID,omitempty"`
}

// MessageSnapshot 是历史快照中的一条消息：字段与现有会话消息出参一致，并附带终态块与元信息。
type MessageSnapshot struct {
	// ID 消息主键。
	ID uint `json:"id"`
	// Role 消息角色（user / assistant / system）。
	Role string `json:"role"`
	// Content 消息正文：仅作纯文本兜底与复制 / 提问导航用。
	Content string `json:"content"`
	// CreatedAt 创建时间；仅合成的中断提示快照无持久消息行，不带该字段。
	CreatedAt *time.Time `json:"createdAt,omitempty"`
	// PromptTokens 助手消息的提示 token 累计；用户消息为 0。
	PromptTokens int `json:"promptTokens"`
	// CompletionTokens 助手消息的补全 token 累计；用户消息为 0。
	CompletionTokens int `json:"completionTokens"`
	// TotalTokens 助手消息的合计 token；用户消息为 0。
	TotalTokens int `json:"totalTokens"`
	// ElapsedMs 助手消息的总耗时（毫秒）；用户消息为 0。
	ElapsedMs int64 `json:"elapsedMs"`
	// Phase 助手消息所属回合的终态阶段（done/failed/cancelled/suspended/none）；用户 / 系统消息
	// 与不承载阶段的块组为 none。取值来自枚举类 agentRunPhase。
	Phase models.AgentRunPhase `json:"phase"`
	// UserMessageIndex 用户消息在会话内的序号（从 1 起），供回退 / 分支定位。
	UserMessageIndex int `json:"userMessageIndex,omitempty"`
	// SkillID 本条用户消息所在轮次选用的技能 ID，0 表示未选技能；仅用户消息有值。
	SkillID uint `json:"skillID,omitempty"`
	// SkillName 本条用户消息所在轮次选用的技能名称快照，空表示未选技能；仅用户消息有值。
	SkillName string `json:"skillName,omitempty"`
	// Citations 检索引用。
	Citations []retrieval.RetrievalResult `json:"citations,omitempty"`
	// Compress 该消息锚定的历史压缩记录。
	Compress *CompressState `json:"compress,omitempty"`
	// Blocks 该助手消息的有序内容块（按 Seq 升序）；用户消息缺省。
	Blocks []Block `json:"blocks,omitempty"`
	// PendingCalls 该助手消息仍待用户输入的挂起调用清单。
	PendingCalls []PendingCallSnapshot `json:"pendingCalls,omitempty"`
}

// SnapshotBeginPayload 是历史快照开始事件的载荷。
type SnapshotBeginPayload struct {
	// Mode 快照模式；当前固定为 history。
	Mode string `json:"mode"`
	// BlockWatermark 快照中助手消息已分配的最大块序号：客户端据此知道续跑的块从该值之后继续，
	// 不会与已回放的块冲突。
	BlockWatermark int `json:"blockWatermark,omitempty"`
	// FirstUserMessageIndex 本页首轮提问在会话内的序号（从 1 起、仅计用户消息）；无提问为 0。
	FirstUserMessageIndex int `json:"firstUserMessageIndex"`
	// LastUserMessageIndex 本页末轮提问在会话内的序号（从 1 起、仅计用户消息）；无提问为 0。
	LastUserMessageIndex int `json:"lastUserMessageIndex"`
	// UserMessageCount 会话用户提问总数：前端据此判断提问索引与页窗口是否一致。
	UserMessageCount int `json:"userMessageCount"`
	// HasEarlier 是否存在比本页更早的提问轮次。
	HasEarlier bool `json:"hasEarlier"`
	// HasLater 是否存在比本页更晚的提问轮次。
	HasLater bool `json:"hasLater"`
}

// SnapshotMessagePayload 是历史快照中一条消息事件的载荷。
type SnapshotMessagePayload struct {
	// Message 消息终态：含内容块、引用、压缩与挂起调用。
	Message MessageSnapshot `json:"message"`
}

// SnapshotEndPayload 是历史快照结束事件的载荷（无字段）。
type SnapshotEndPayload struct{}

// ResumeBeginPayload 是断线续播开始事件的载荷。
type ResumeBeginPayload struct {
	// RunID 正在续播的运行 ID。
	RunID string `json:"runID"`
	// FromSeq 客户端最后看到的游标，服务端重放其后的缓冲事件。
	FromSeq int `json:"fromSeq"`
}

// ResumeResetPayload 是续播游标失效事件的载荷。
type ResumeResetPayload struct {
	// Reason 失效原因（gap 表示游标已超出缓冲区，expired 表示运行已结束）。
	Reason string `json:"reason"`
}

// StreamGapPayload 是实时订阅丢事件的载荷：通道满时服务端丢弃该订阅者的事件，待通道腾空后先补发
// 本事件，客户端据 FromSeq / ToSeq 知道该区间不会再到达。
type StreamGapPayload struct {
	// FromSeq 被丢弃区间的首个游标（含）。
	FromSeq int `json:"fromSeq"`
	// ToSeq 被丢弃区间的末个游标（含）。
	ToSeq int `json:"toSeq"`
	// Dropped 被丢弃的事件条数。
	Dropped int `json:"dropped"`
}

// RunIdlePayload 是无在途运行时的控制事件载荷：客户端据此区分「空闲」与「刚结束」，不再额外请求
// 历史快照。
type RunIdlePayload struct {
	// Phase 会话最近一条助手消息的回合阶段（done / failed / cancelled / suspended / none）：
	// none 表示会话尚无助手消息，其余取值表示那次回合的终态。
	Phase models.AgentRunPhase `json:"phase"`
}

// UserMessageSnapshot 是一次新提问的用户消息事实，前端据此替换本地回显。
type UserMessageSnapshot struct {
	// MessageID 用户消息主键。
	MessageID uint `json:"messageID"`
	// Content 提问正文。
	Content string `json:"content"`
	// CreatedAt 创建时间。
	CreatedAt time.Time `json:"createdAt"`
	// UserIndex 该提问在会话内的序号（从 1 起）。
	UserIndex int `json:"userIndex"`
	// SkillID 本轮选用的技能 ID，0 表示未选技能。
	SkillID uint `json:"skillID,omitempty"`
	// SkillName 本轮选用的技能名称快照，空表示未选技能。
	SkillName string `json:"skillName,omitempty"`
}

// TurnStartedPayload 是回合开始事件的载荷。
type TurnStartedPayload struct {
	// RunID 本次运行 ID。
	RunID string `json:"runID"`
	// Resumed 是否为审批 / 问卷提交后的续跑；续跑不新建助手气泡。
	Resumed bool `json:"resumed"`
	// AssistantMessageID 续跑或已完成回合的助手消息 ID。
	AssistantMessageID uint `json:"assistantMessageID,omitempty"`
	// UserMessage 新提问的用户消息事实；续跑时缺省。
	UserMessage *UserMessageSnapshot `json:"userMessage,omitempty"`
}

// TurnPreemptedPayload 是回合被抢占事件的载荷。
type TurnPreemptedPayload struct {
	// ByRunID 抢占该回合的新运行 ID。
	ByRunID string `json:"byRunID"`
}

// MessageStartedPayload 是助手消息开始事件的载荷。
type MessageStartedPayload struct {
	// Role 消息角色，当前固定为 assistant。
	Role string `json:"role"`
	// MessageID 助手消息 ID；尚未落库时缺省。
	MessageID uint `json:"messageID,omitempty"`
}

// MessagePersistedPayload 是助手消息落库事件的载荷。
type MessagePersistedPayload struct {
	// MessageID 已落库的助手消息主键。
	MessageID uint `json:"messageID"`
}

// BlockCreatedPayload 是新建内容块事件的载荷。
type BlockCreatedPayload struct {
	// BlockSeq 块在助手消息内的序号（从 1 起）。
	BlockSeq int `json:"blockSeq"`
	// Kind 块类型。
	Kind BlockKind `json:"kind"`
	// Payload 块的初始载荷。
	Payload any `json:"payload"`
}

// BlockDeltaPayload 是思考 / 正文增量事件的载荷。
type BlockDeltaPayload struct {
	// BlockSeq 目标块的序号。
	BlockSeq int `json:"blockSeq"`
	// Kind 块类型（仅 reasoning / content）。
	Kind BlockKind `json:"kind"`
	// Text 本次追加的增量文本。
	Text string `json:"text"`
}

// BlockUpdatedPayload 是块收敛或原位更新事件的载荷。
type BlockUpdatedPayload struct {
	// BlockSeq 目标块的序号。
	BlockSeq int `json:"blockSeq"`
	// Kind 块类型。
	Kind BlockKind `json:"kind"`
	// Payload 更新后的整块载荷。
	Payload any `json:"payload"`
}

// ToolCallUpdatedPayload 是单条工具调用状态变化事件的载荷。
type ToolCallUpdatedPayload struct {
	// BlockSeq 该调用所属 tool_calls 块的序号。
	BlockSeq int `json:"blockSeq"`
	// Call 更新后的调用记录。
	Call ToolCallRecord `json:"call"`
}

// MessageCitationsPayload 是检索引用就绪事件的载荷。
type MessageCitationsPayload struct {
	// Citations 检索引用列表。
	Citations []retrieval.RetrievalResult `json:"citations"`
}

// MessageCompressPayload 是上下文压缩状态事件的载荷。
type MessageCompressPayload struct {
	// Compress 压缩展示态。
	Compress CompressState `json:"compress"`
}

// InteractionWaitingPayload 是进入待审批 / 待作答事件的载荷。
type InteractionWaitingPayload struct {
	// Substate 等待子状态（approval / answer）。
	Substate InteractionSubstate `json:"substate"`
	// InterruptIDs 本轮挂起的根中断 ID。
	InterruptIDs []string `json:"interruptIDs"`
	// BlockSeq 触发等待的块序号，供多轮挂起时定位。
	BlockSeq int `json:"blockSeq,omitempty"`
}

// InteractionResumedPayload 是用户提交交互后续跑事件的载荷。
type InteractionResumedPayload struct {
	// InterruptIDs 已消费的根中断 ID。
	InterruptIDs []string `json:"interruptIDs"`
}

// TurnCompletedPayload 是回合终态事件的载荷。
type TurnCompletedPayload struct {
	// Phase 回合终态阶段（done / failed / cancelled）。
	Phase models.AgentRunPhase `json:"phase"`
	// MessageID 落库后的助手消息 ID。
	MessageID uint `json:"messageID,omitempty"`
	// Usage 本轮用量合计。
	Usage *Usage `json:"usage,omitempty"`
}

// TurnErrorPayload 是请求或生成失败事件的载荷。
type TurnErrorPayload struct {
	// Message 本地化错误文案。
	Message string `json:"message"`
	// Code 回合错误码，取值来自枚举类 agentTurnErrorCode；none 表示无错误。
	Code models.AgentTurnErrorCode `json:"code"`
}

// ProtocolEvent 是事件类型的一条注册项：类型、载荷零值（供生成器反射字段）与生成的前端类型名。
type ProtocolEvent struct {
	// Type 事件类型标识。
	Type EventType
	// Payload 该事件的载荷零值。
	Payload any
	// TSName 生成的前端 interface 名。
	TSName string
}

// ProtocolBlock 是内容块类型的一条注册项：类型、载荷零值（供生成器反射字段）与生成的前端类型名。
type ProtocolBlock struct {
	// Kind 块类型标识。
	Kind BlockKind
	// Payload 该块类型的载荷零值。
	Payload any
	// TSName 生成的前端 interface 名。
	TSName string
}

// ProtocolType 是协议载荷间接引用、但需要独立前端类型名的辅助类型。
type ProtocolType struct {
	// Value 该类型的零值。
	Value any
	// TSName 生成的前端 interface 名。
	TSName string
}

// ProtocolEnum 是协议中出现的枚举类型：生成器据此产出字面量联合类型，取值只来自对应常量。
type ProtocolEnum struct {
	// Value 该枚举类型的零值。
	Value any
	// TSName 生成的前端类型名。
	TSName string
	// Values 枚举取值，顺序即枚举类条目顺序。
	Values []string
}

// ProtocolEvents 是事件注册表：新增事件类型必须在此登记，否则生成物与契约守卫测试失败。
var ProtocolEvents = []ProtocolEvent{
	{Type: EventTypeSnapshotBegin, Payload: SnapshotBeginPayload{}, TSName: "AssistantSnapshotBeginPayload"},
	{Type: EventTypeSnapshotMessage, Payload: SnapshotMessagePayload{}, TSName: "AssistantSnapshotMessagePayload"},
	{Type: EventTypeSnapshotEnd, Payload: SnapshotEndPayload{}, TSName: "AssistantSnapshotEndPayload"},
	{Type: EventTypeResumeBegin, Payload: ResumeBeginPayload{}, TSName: "AssistantResumeBeginPayload"},
	{Type: EventTypeResumeReset, Payload: ResumeResetPayload{}, TSName: "AssistantResumeResetPayload"},
	{Type: EventTypeStreamGap, Payload: StreamGapPayload{}, TSName: "AssistantStreamGapPayload"},
	{Type: EventTypeRunIdle, Payload: RunIdlePayload{}, TSName: "AssistantRunIdlePayload"},
	{Type: EventTypeTurnStarted, Payload: TurnStartedPayload{}, TSName: "AssistantTurnStartedPayload"},
	{Type: EventTypeTurnPreempted, Payload: TurnPreemptedPayload{}, TSName: "AssistantTurnPreemptedPayload"},
	{Type: EventTypeMessageStarted, Payload: MessageStartedPayload{}, TSName: "AssistantMessageStartedPayload"},
	{Type: EventTypeMessagePersisted, Payload: MessagePersistedPayload{}, TSName: "AssistantMessagePersistedPayload"},
	{Type: EventTypeBlockCreated, Payload: BlockCreatedPayload{}, TSName: "AssistantBlockCreatedPayload"},
	{Type: EventTypeBlockDelta, Payload: BlockDeltaPayload{}, TSName: "AssistantBlockDeltaPayload"},
	{Type: EventTypeBlockUpdated, Payload: BlockUpdatedPayload{}, TSName: "AssistantBlockUpdatedPayload"},
	{Type: EventTypeToolCallUpdated, Payload: ToolCallUpdatedPayload{}, TSName: "AssistantToolCallUpdatedPayload"},
	{Type: EventTypeMessageCitations, Payload: MessageCitationsPayload{}, TSName: "AssistantMessageCitationsPayload"},
	{Type: EventTypeMessageCompress, Payload: MessageCompressPayload{}, TSName: "AssistantMessageCompressPayload"},
	{Type: EventTypeInteractionWaiting, Payload: InteractionWaitingPayload{}, TSName: "AssistantInteractionWaitingPayload"},
	{Type: EventTypeInteractionResumed, Payload: InteractionResumedPayload{}, TSName: "AssistantInteractionResumedPayload"},
	{Type: EventTypeTurnCompleted, Payload: TurnCompletedPayload{}, TSName: "AssistantTurnCompletedPayload"},
	{Type: EventTypeTurnError, Payload: TurnErrorPayload{}, TSName: "AssistantTurnErrorPayload"},
}

// ProtocolBlocks 是内容块注册表：新增块类型必须在此登记，否则生成物与契约守卫测试失败。
var ProtocolBlocks = []ProtocolBlock{
	{Kind: BlockKindReasoning, Payload: ReasoningBlockPayload{}, TSName: "AssistantReasoningBlockPayload"},
	{Kind: BlockKindContent, Payload: ContentBlockPayload{}, TSName: "AssistantContentBlockPayload"},
	{Kind: BlockKindToolCalls, Payload: ToolCallsBlockPayload{}, TSName: "AssistantToolCallsBlockPayload"},
	{Kind: BlockKindApproval, Payload: ApprovalBlockPayload{}, TSName: "AssistantApprovalBlockPayload"},
	{Kind: BlockKindQuestionnaire, Payload: QuestionnaireBlockPayload{}, TSName: "AssistantQuestionnaireBlockPayload"},
	{Kind: BlockKindNextSteps, Payload: NextStepsBlockPayload{}, TSName: "AssistantNextStepsBlockPayload"},
}

// ProtocolTypes 是需要独立前端类型名的辅助载荷类型（被上述注册项间接引用，含问卷与引用等复用结构）。
var ProtocolTypes = []ProtocolType{
	{Value: Usage{}, TSName: "AssistantUsage"},
	{Value: CompressState{}, TSName: "AssistantCompressState"},
	{Value: MessageSnapshot{}, TSName: "AssistantMessageSnapshot"},
	{Value: UserMessageSnapshot{}, TSName: "AssistantUserMessageSnapshot"},
	{Value: ToolCallRecord{}, TSName: "AssistantToolCallRecord"},
	{Value: ApprovalCallRecord{}, TSName: "AssistantApprovalCallRecord"},
	{Value: PendingCallSnapshot{}, TSName: "AssistantPendingCallSnapshot"},
	{Value: Block{}, TSName: "AssistantMessageBlock"},
	{Value: QuestionnaireOption{}, TSName: "AssistantQuestionnaireOption"},
	{Value: QuestionnaireQuestion{}, TSName: "AssistantQuestionnaireQuestion"},
	{Value: QuestionnaireAnswer{}, TSName: "AssistantQuestionnaireAnswer"},
	{Value: NextStep{}, TSName: "AssistantNextStep"},
	{Value: retrieval.RetrievalResult{}, TSName: "AssistantRetrievalResult"},
}

// ProtocolEnums 是协议中出现的枚举类型：取值逐一取自对应枚举类的常量。
var ProtocolEnums = []ProtocolEnum{
	{
		Value:  EventType(""),
		TSName: "AssistantEventType",
		Values: []string{
			string(EventTypeSnapshotBegin), string(EventTypeSnapshotMessage), string(EventTypeSnapshotEnd),
			string(EventTypeResumeBegin), string(EventTypeResumeReset), string(EventTypeStreamGap),
			string(EventTypeRunIdle), string(EventTypeTurnStarted),
			string(EventTypeTurnPreempted), string(EventTypeMessageStarted), string(EventTypeMessagePersisted),
			string(EventTypeBlockCreated), string(EventTypeBlockDelta), string(EventTypeBlockUpdated),
			string(EventTypeToolCallUpdated), string(EventTypeMessageCitations), string(EventTypeMessageCompress),
			string(EventTypeInteractionWaiting), string(EventTypeInteractionResumed), string(EventTypeTurnCompleted),
			string(EventTypeTurnError),
		},
	},
	{
		Value:  BlockKind(""),
		TSName: "AssistantBlockKind",
		Values: []string{
			string(BlockKindReasoning), string(BlockKindContent), string(BlockKindToolCalls),
			string(BlockKindApproval), string(BlockKindQuestionnaire), string(BlockKindNextSteps),
		},
	},
	{
		Value:  ToolCallStatus(""),
		TSName: "AssistantToolCallStatus",
		Values: []string{string(ToolCallStatusStart), string(ToolCallStatusDone), string(ToolCallStatusFailed)},
	},
	{
		Value:  InteractionSubstate(""),
		TSName: "AssistantInteractionSubstate",
		Values: []string{string(InteractionSubstateApproval), string(InteractionSubstateAnswer)},
	},
	{
		Value:  CompressPhase(""),
		TSName: "AssistantCompressPhase",
		Values: []string{string(CompressPhaseRunning), string(CompressPhaseDone), string(CompressPhaseFailed)},
	},
	{
		Value:  AuditLevel(""),
		TSName: "AssistantAuditLevel",
		Values: enumStrings(AuditLevels),
	},
	{
		Value:  ToolExecOwner(""),
		TSName: "AssistantToolExecOwner",
		Values: []string{string(ToolExecOwnerClient), string(ToolExecOwnerBackend)},
	},
	{
		Value:  models.AgentRunPhase(""),
		TSName: "AssistantRunPhase",
		Values: enumStrings(models.AllAgentRunPhases()),
	},
	{
		Value:  models.AgentTurnErrorCode(""),
		TSName: "AssistantTurnErrorCode",
		Values: enumStrings(models.AllAgentTurnErrorCodes()),
	},
}

// enumStrings 把枚举取值转为字符串切片，供注册表按常量声明取值。
func enumStrings[T ~string](values []T) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		out = append(out, string(value))
	}
	return out
}
