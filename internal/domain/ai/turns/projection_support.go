package turns

// 本文件承载投影器的支撑件：流式分片归并、工具调用记账、续跑现场与投影辅助函数；投影器本体见
// projection.go。

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// assistantStreamAccumulator 累计一条流式 assistant 消息：原始分片、外发正文与思考文本，
// 以及按首次出现顺序排列的流式工具调用增量。
type assistantStreamAccumulator[M adk.MessageType] struct {
	chunks    []M
	text      strings.Builder
	reasoning strings.Builder
	calls     map[int]*assistantStreamToolCall
	callOrder []int
	nextSteps assistantNextStepsFilter
}

// newAssistantStreamAccumulator 创建一条流式消息的累计状态，并接管内联下一步过滤器。
func newAssistantStreamAccumulator[M adk.MessageType](nextSteps assistantNextStepsFilter) *assistantStreamAccumulator[M] {
	return &assistantStreamAccumulator[M]{
		calls:     make(map[int]*assistantStreamToolCall),
		nextSteps: nextSteps,
	}
}

// collectToolCalls 按分片内出现顺序累计工具调用：首次出现分配索引，其后补齐 ID、名称与参数。
func (a *assistantStreamAccumulator[M]) collectToolCalls(chunk M) {
	for _, call := range messaging.ToolCalls(chunk) {
		entry, ok := a.calls[call.Index]
		if !ok {
			entry = &assistantStreamToolCall{index: call.Index}
			a.calls[call.Index] = entry
			a.callOrder = append(a.callOrder, call.Index)
		}
		if entry.id == "" {
			entry.id = call.ID
		}
		if entry.name == "" {
			entry.name = call.Name
		}
		entry.args.WriteString(call.Args)
	}
}

// assistantStreamToolCall 是流式分片累计的一次工具调用。
type assistantStreamToolCall struct {
	index int
	id    string
	name  string
	args  strings.Builder
}

// flattenAssistantToolCalls 按分片首次出现顺序把累计的调用还原为可下发的工具调用，
// 丢弃没有名称（参数分片残缺）的条目。
func flattenAssistantToolCalls(calls map[int]*assistantStreamToolCall, order []int) []messaging.ToolCall {
	out := make([]messaging.ToolCall, 0, len(order))
	for _, idx := range order {
		call := calls[idx]
		if call == nil || call.name == "" {
			continue
		}
		out = append(out, messaging.ToolCall{
			ID:    call.id,
			Name:  call.name,
			Args:  call.args.String(),
			Index: call.index,
		})
	}
	return out
}

// assistantToolTimer 记录一次运行内各工具调用的发起时刻，结果到达时算出执行耗时。
type assistantToolTimer struct {
	starts map[string]time.Time
}

// newAssistantToolTimer 创建一次运行的调用计时器。
func newAssistantToolTimer() *assistantToolTimer {
	return &assistantToolTimer{starts: make(map[string]time.Time)}
}

// start 记录调用的发起时刻；同一 callID 只记首次，空 ID 无法定位结果故忽略。
func (t *assistantToolTimer) start(callID string) {
	if callID == "" || t == nil {
		return
	}
	if _, ok := t.starts[callID]; ok {
		return
	}
	t.starts[callID] = time.Now()
}

// elapsed 返回调用从发起到结果到达的毫秒耗时，并清除该调用的计时；
// 未记录过的调用返回 0。
func (t *assistantToolTimer) elapsed(callID string) int64 {
	if callID == "" || t == nil {
		return 0
	}
	started, ok := t.starts[callID]
	if !ok {
		return 0
	}
	delete(t.starts, callID)
	return time.Since(started).Milliseconds()
}

type resumeBlock struct {
	// Substate 交互子状态（审批 / 作答）。
	Substate contract.InteractionSubstate
	// Seq 块在助手消息内的序号。
	Seq int
	// Kind 块类型（approval / questionnaire）。
	Kind contract.BlockKind
	// Payload 块创建时的载荷（含调用清单或题目）。
	Payload any
}

// resumeBlockUpdate 是续跑时要原位下发的块终态。
type resumeBlockUpdate struct {
	// Seq 目标块的序号。
	Seq int
	// Kind 块类型。
	Kind contract.BlockKind
	// Payload 更新后的整块载荷。
	Payload any
}

// projectionSeed 是事件投影的起始状态：续跑时承接上一轮的块序号、工具调用定位与
// 待更新块，使续跑内容与挂起前的内容处于同一条助手消息、同一组块序号中。
type projectionSeed struct {
	// BlockSeq 已分配的最大块序号。
	BlockSeq int
	// Round 已使用的最大工具轮次。
	Round int
	// ToolSeqs 调用 ID 到 tool_calls 块的定位。
	ToolSeqs map[string]int
	// ToolCalls 调用 ID 到当前调用事实。
	ToolCalls map[string]contract.ToolCallRecord
	// Pending 挂起交互块。
	Pending map[contract.InteractionSubstate]resumeBlock
	// Updates 续跑时需原位更新的块。
	Updates []resumeBlockUpdate
	// Interrupts 续跑消费的根中断 ID。
	Interrupts []string
}

// buildResumeUpdates 根据挂起块与用户提交的操作构建续跑原位更新：审批回填决策与执行结果，
// 问卷回填作答并置 awaiting=false。载荷类型不匹配的块跳过。
func buildResumeUpdates(blocks []resumeBlock, request contract.ActionRequest) []resumeBlockUpdate {
	if len(blocks) == 0 {
		return nil
	}
	decisions := make(map[string]contract.ApprovalDecision, len(request.Decisions))
	for _, decision := range request.Decisions {
		decisions[decision.CallID] = decision
	}
	answers := make([]contract.QuestionnaireAnswer, 0, len(request.Answers))
	for _, answer := range request.Answers {
		answers = append(answers, contract.QuestionnaireAnswer{
			QuestionID: answer.QuestionID,
			Answered:   answer.Answered,
			Answer:     answer.Answer,
			Custom:     answer.Custom,
		})
	}

	out := make([]resumeBlockUpdate, 0, len(blocks))
	for _, block := range blocks {
		switch block.Kind {
		case contract.BlockKindApproval:
			payload, ok := block.Payload.(contract.ApprovalBlockPayload)
			if !ok {
				continue
			}
			calls := append([]contract.ApprovalCallRecord(nil), payload.Calls...)
			for i := range calls {
				decision, ok := decisions[calls[i].CallID]
				if !ok {
					continue
				}
				approved := decision.Approved
				calls[i].Decision = &approved
				calls[i].Result = decision.Result
				calls[i].Error = decision.Error
			}
			payload.Calls = calls
			out = append(out, resumeBlockUpdate{Seq: block.Seq, Kind: block.Kind, Payload: payload})
		case contract.BlockKindQuestionnaire:
			payload, ok := block.Payload.(contract.QuestionnaireBlockPayload)
			if !ok {
				continue
			}
			payload.Answers = answers
			payload.Awaiting = false
			out = append(out, resumeBlockUpdate{Seq: block.Seq, Kind: block.Kind, Payload: payload})
		}
	}
	return out
}

// sortedKeys 返回 map 键的升序切片，保证下发顺序稳定。
func sortedKeys[V any](values map[string]V) []string {
	out := make([]string, 0, len(values))
	for key := range values {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

func appendAssistantReasoning[M adk.MessageType](res *StreamResult[M], text string) {
	if text == "" {
		return
	}
	if res.Reasoning == "" {
		res.Reasoning = text
		return
	}
	res.Reasoning += "\n" + text
}

func addAssistantUsage[M adk.MessageType](msg M, res *StreamResult[M]) {
	usage := assistantMessageUsage(msg)
	if usage == nil {
		return
	}
	res.PromptTokens += usage.PromptTokens
	res.CompletionTokens += usage.CompletionTokens
	res.TotalTokens += usage.TotalTokens
}

func collectAssistantCitations[M adk.MessageType](custom any, res *StreamResult[M]) {
	switch value := custom.(type) {
	case nil:
		return
	case []retrieval.RetrievalResult:
		res.Citations = append(res.Citations, value...)
	case retrieval.RetrievalResult:
		res.Citations = append(res.Citations, value)
	case *retrieval.RetrievalResult:
		if value != nil {
			res.Citations = append(res.Citations, *value)
		}
	}
}

// isRetryableAssistantError 判断哪些模型调用重试不应导致轮次失败。
func isRetryableAssistantError(err error) bool {
	if err == nil {
		return false
	}
	var willRetry *adk.WillRetryError
	if errors.As(err, &willRetry) {
		return true
	}
	message := err.Error()
	return strings.Contains(message, "429") ||
		strings.Contains(message, "Too Many Requests") ||
		strings.Contains(message, "too many requests") ||
		strings.Contains(message, "qpm limit")
}

// pendingCallFromApproval 把审批中断负载转换为 PendingCall，并携带用于恢复定位的根中断 ID。
func pendingCallFromApproval(request *contract.ApprovalRequest, interruptID string) contract.PendingCall {
	return contract.PendingCall{
		CallID:           request.CallID,
		ToolName:         request.ToolName,
		Arguments:        request.Arguments,
		ExecOwner:        request.ExecOwner,
		AuditLevel:       request.AuditLevel,
		ApprovalRequired: request.ApprovalRequired,
		Round:            request.Round,
		InterruptID:      interruptID,
	}
}

// pendingCallFromQuestionnaire 把 ask_user 挂起表示为待处理的客户端调用（无需审批）。
func pendingCallFromQuestionnaire(request *contract.QuestionnaireRequest, interruptID string) contract.PendingCall {
	return contract.PendingCall{
		CallID:           request.CallID,
		ToolName:         contract.AskUserToolName,
		Arguments:        request.Arguments,
		ExecOwner:        contract.ToolExecOwnerClient,
		AuditLevel:       contract.AuditLevelNone,
		ApprovalRequired: false,
		Round:            request.Round,
		InterruptID:      interruptID,
	}
}

// assistantMessageUsage 从任一种消息表示中提取 token 用量。
func assistantMessageUsage[M adk.MessageType](msg M) *schema.TokenUsage {
	switch m := any(msg).(type) {
	case *schema.Message:
		if m == nil || m.ResponseMeta == nil {
			return nil
		}
		return m.ResponseMeta.Usage
	case *schema.AgenticMessage:
		if m == nil || m.ResponseMeta == nil {
			return nil
		}
		return m.ResponseMeta.TokenUsage
	default:
		return nil
	}
}

func formatInterruptInfo(info any) string {
	return strings.TrimSpace(fmt.Sprintf("%v", info))
}
