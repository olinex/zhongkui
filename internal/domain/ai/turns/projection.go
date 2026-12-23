package turns

// 本文件承载助手事件投影器 assistantProjector 及其全部方法：投影选项与过滤器工厂、投影器状态、
// 投影入口、事件发射基元、思考与正文块的开合收敛、事件流消费与中断投影，以及中断采集的素材
// 载体 interruptProjection。

import (
	"io"
	"strings"

	"github.com/cloudwego/eino/adk"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

type assistantNextStepsFilter interface {
	Write(chunk string) string
	Close() string
	Steps() (steps []contract.NextStep, seen bool, err error)
	Seen() bool
}

// assistantStreamOptions 是事件投影的可选行为。
type assistantStreamOptions struct {
	newNextStepsFilter func() assistantNextStepsFilter
}

// assistantStreamOption 修改投影选项。
type assistantStreamOption func(*assistantStreamOptions)

// withAssistantNextStepsFilter 注入内联下一步过滤器工厂。
func withAssistantNextStepsFilter(factory func() assistantNextStepsFilter) assistantStreamOption {
	return func(options *assistantStreamOptions) {
		options.newNextStepsFilter = factory
	}
}

func resolveAssistantStreamOptions(opts []assistantStreamOption) assistantStreamOptions {
	var options assistantStreamOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}
	return options
}

func (o assistantStreamOptions) newFilter() assistantNextStepsFilter {
	if o.newNextStepsFilter == nil {
		return nil
	}
	return o.newNextStepsFilter()
}

// assistantProjector 把一条 agent 事件流投影为领域事件。
type assistantProjector[M adk.MessageType] struct {
	stream    *turnStream
	options   assistantStreamOptions
	seed      projectionSeed
	res       StreamResult[M]
	blockSeq  int
	round     int
	toolSeqs  map[string]int
	toolCalls map[string]contract.ToolCallRecord
	// onIntermediate 是中间消息的即时落库回调：每产生一条 assistant/tool 消息调用一次，使已完成的
	// 片段在进程重启后仍可回放；未装配时只在回合收口统一落库。
	onIntermediate func(message M)

	reasoningSeq  int
	reasoningText strings.Builder

	contentSeq int
}

// streamAssistantEvents 投影一个回合的 agent 事件流，返回持久化所需结果。
// started 为 turn.started 载荷；续跑时还会下发 interaction.resumed 与挂起块终态。
// onIntermediate 非空时，每产生一条中间消息立即回调（增量落库）；回调必须自行处理错误。
func streamAssistantEvents[M adk.MessageType](stream *turnStream, events *adk.AsyncIterator[*adk.TypedAgentEvent[M]], started contract.TurnStartedPayload, onIntermediate func(message M), opts ...assistantStreamOption) (StreamResult[M], error) {
	p := &assistantProjector[M]{
		stream:         stream,
		options:        resolveAssistantStreamOptions(opts),
		seed:           stream.ProjectionSeed(),
		toolSeqs:       make(map[string]int),
		toolCalls:      make(map[string]contract.ToolCallRecord),
		onIntermediate: onIntermediate,
	}
	p.blockSeq = p.seed.BlockSeq
	p.round = p.seed.Round
	for callID, seq := range p.seed.ToolSeqs {
		p.toolSeqs[callID] = seq
	}
	for callID, record := range p.seed.ToolCalls {
		p.toolCalls[callID] = record
	}

	p.emitTurnStarted(started)
	if started.Resumed {
		if len(p.seed.Interrupts) > 0 {
			ids := append([]string(nil), p.seed.Interrupts...)
			p.stream.Emit(func(e *Emitter) contract.Event {
				return e.InteractionResumed(ids)
			})
		}
		for _, update := range p.seed.Updates {
			update := update
			p.stream.Emit(func(e *Emitter) contract.Event {
				return e.BlockUpdated(update.Seq, update.Kind, update.Payload)
			})
		}
	}
	p.emitMessageStarted(started)
	return p.streamEvents(events)
}

func (p *assistantProjector[M]) emitTurnStarted(started contract.TurnStartedPayload) {
	payload := started
	p.stream.Emit(func(e *Emitter) contract.Event {
		return e.Next(contract.EventTypeTurnStarted, payload)
	})
}

func (p *assistantProjector[M]) emitMessageStarted(started contract.TurnStartedPayload) {
	payload := contract.MessageStartedPayload{Role: "assistant"}
	if started.Resumed {
		payload.MessageID = started.AssistantMessageID
	}
	p.stream.Emit(func(e *Emitter) contract.Event {
		return e.Next(contract.EventTypeMessageStarted, payload)
	})
}

// nextBlock 分配块序号、记录跨轮状态并下发 block.created。
func (p *assistantProjector[M]) nextBlock(kind contract.BlockKind, payload any) int {
	p.blockSeq++
	p.stream.NoteBlockSeq(p.blockSeq)
	seq := p.blockSeq
	p.stream.Emit(func(e *Emitter) contract.Event {
		return e.BlockCreated(seq, kind, payload)
	})
	return seq
}

func (p *assistantProjector[M]) emitDelta(seq int, kind contract.BlockKind, text string) {
	p.stream.Emit(func(e *Emitter) contract.Event {
		return e.BlockDelta(seq, kind, text)
	})
}

func (p *assistantProjector[M]) emitUpdated(seq int, kind contract.BlockKind, payload any) {
	p.stream.Emit(func(e *Emitter) contract.Event {
		return e.BlockUpdated(seq, kind, payload)
	})
}

// emitError 把终态生成错误投影为 turn.error：错误码按错误类别标注，供前端区分提示与降级策略。
func (p *assistantProjector[M]) emitError(err error) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	p.stream.Emit(func(e *Emitter) contract.Event {
		return e.TurnError(message, models.AgentTurnErrorCodeProviderError)
	})
}

// emitRetrying 把可重试错误作为非终态提示下发：code=retrying 表示模型调用将重试。
func (p *assistantProjector[M]) emitRetrying(err error) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	p.stream.Emit(func(e *Emitter) contract.Event {
		return e.TurnError(message, models.AgentTurnErrorCodeRetrying)
	})
}

// appendReasoning 追加思考增量：首个增量建块，其后发 block.delta。
func (p *assistantProjector[M]) appendReasoning(text string) {
	if text == "" {
		return
	}
	p.reasoningText.WriteString(text)
	if p.reasoningSeq == 0 {
		p.reasoningSeq = p.nextBlock(contract.BlockKindReasoning, contract.ReasoningBlockPayload{Text: text})
		return
	}
	p.emitDelta(p.reasoningSeq, contract.BlockKindReasoning, text)
}

// sealReasoning 收敛当前思考块；下一段思考会另起一块。
func (p *assistantProjector[M]) sealReasoning() {
	if p.reasoningSeq == 0 {
		return
	}
	p.emitUpdated(p.reasoningSeq, contract.BlockKindReasoning, contract.ReasoningBlockPayload{Text: p.reasoningText.String()})
	p.reasoningSeq = 0
	p.reasoningText.Reset()
}

// openContent 新建正文块，载荷为首个增量。
func (p *assistantProjector[M]) openContent(text string) {
	p.contentSeq = p.nextBlock(contract.BlockKindContent, contract.ContentBlockPayload{Text: text})
}

func (p *assistantProjector[M]) appendContent(text string) {
	if text == "" {
		return
	}
	p.emitDelta(p.contentSeq, contract.BlockKindContent, text)
}

// sealContent 收敛当前正文块为终态全文。
func (p *assistantProjector[M]) sealContent(final string) {
	if p.contentSeq == 0 {
		return
	}
	p.emitUpdated(p.contentSeq, contract.BlockKindContent, contract.ContentBlockPayload{Text: final})
	p.contentSeq = 0
}

// interruptProjection 汇总一次中断的投影素材：按类型归集的审批 / 问卷负载、
// 对应的根中断 ID 与兜底描述文本。
type interruptProjection struct {
	approvals        []contract.PendingCall
	approvalIDs      []string
	questions        []contract.QuestionnaireQuestion
	questionnaireIDs []string
	pending          []contract.PendingCall
	fallback         string
}

// handleInterrupt 把一次中断投影为审批 / 问卷块与 interaction.waiting 事件。
func (p *assistantProjector[M]) handleInterrupt(info *adk.InterruptInfo) {
	p.res.Interrupted = true

	projection := p.collectInterrupt(info)
	p.res.PendingCalls = append(p.res.PendingCalls, projection.pending...)

	p.emitApprovalInterrupt(projection)
	p.emitQuestionnaireInterrupt(projection)
	p.emitFallbackInterrupt(projection)
}

// collectInterrupt 采集根中断上下文：记录中断 ID，并把负载按审批、问卷、兜底归集。
func (p *assistantProjector[M]) collectInterrupt(info *adk.InterruptInfo) interruptProjection {
	var projection interruptProjection

	for _, ctx := range info.InterruptContexts {
		if ctx == nil || !ctx.IsRootCause {
			continue
		}
		p.res.InterruptIDs = append(p.res.InterruptIDs, ctx.ID)

		switch request := ctx.Info.(type) {
		case *contract.ApprovalRequest:
			if request == nil {
				continue
			}
			call := pendingCallFromApproval(request, ctx.ID)
			projection.approvals = append(projection.approvals, call)
			projection.pending = append(projection.pending, call)
			projection.approvalIDs = append(projection.approvalIDs, ctx.ID)
		case contract.ApprovalRequest:
			call := pendingCallFromApproval(&request, ctx.ID)
			projection.approvals = append(projection.approvals, call)
			projection.pending = append(projection.pending, call)
			projection.approvalIDs = append(projection.approvalIDs, ctx.ID)
		case *contract.QuestionnaireRequest:
			if request == nil {
				continue
			}
			projection.questions = append(projection.questions, request.Questions...)
			projection.questionnaireIDs = append(projection.questionnaireIDs, ctx.ID)
			projection.pending = append(projection.pending, pendingCallFromQuestionnaire(request, ctx.ID))
		case contract.QuestionnaireRequest:
			projection.questions = append(projection.questions, request.Questions...)
			projection.questionnaireIDs = append(projection.questionnaireIDs, ctx.ID)
			projection.pending = append(projection.pending, pendingCallFromQuestionnaire(&request, ctx.ID))
		default:
			if ctx.Info != nil && projection.fallback == "" {
				projection.fallback = formatInterruptInfo(ctx.Info)
			}
		}
	}

	return projection
}

// emitApprovalInterrupt 投影审批负载：把审核级别与执行归属回填到已有 tool_calls 块，
// 再建 approval 块并下发 interaction.waiting 与待处理交互。
func (p *assistantProjector[M]) emitApprovalInterrupt(projection interruptProjection) {
	if len(projection.approvals) == 0 {
		return
	}
	records := make([]contract.ApprovalCallRecord, 0, len(projection.approvals))
	callIDs := make([]string, 0, len(projection.approvals))
	for _, call := range projection.approvals {
		records = append(records, contract.ApprovalCallRecord{
			CallID:           call.CallID,
			ToolName:         call.ToolName,
			Arguments:        call.Arguments,
			AuditLevel:       call.AuditLevel,
			ApprovalRequired: call.ApprovalRequired,
			ExecOwner:        call.ExecOwner,
		})
		if call.CallID != "" {
			callIDs = append(callIDs, call.CallID)
		}
		// 待审批调用在块内补全审核级别与执行归属，前端据此展示审核 chip 与执行说明。
		if call.CallID != "" {
			if record, ok := p.toolCalls[call.CallID]; ok {
				record.AuditLevel = call.AuditLevel
				record.ExecOwner = call.ExecOwner
				if seq, located := p.toolSeqs[call.CallID]; located {
					p.toolCalls[call.CallID] = record
					p.stream.NoteToolCall(call.CallID, seq, record)
					p.stream.Emit(func(e *Emitter) contract.Event {
						return e.ToolCallUpdated(seq, record)
					})
				}
			}
		}
	}
	payload := contract.ApprovalBlockPayload{Calls: records, CallIDs: callIDs}
	seq := p.nextBlock(contract.BlockKindApproval, payload)
	p.stream.NoteInteraction(contract.InteractionSubstateApproval, resumeBlock{
		Substate: contract.InteractionSubstateApproval,
		Seq:      seq,
		Kind:     contract.BlockKindApproval,
		Payload:  payload,
	})
	ids := append([]string(nil), projection.approvalIDs...)
	p.stream.Emit(func(e *Emitter) contract.Event {
		return e.InteractionWaiting(contract.InteractionSubstateApproval, ids, seq)
	})
	p.res.Interactions = append(p.res.Interactions, contract.Interaction{
		Kind:    contract.InteractionApproval,
		Status:  contract.InteractionPending,
		Payload: contract.ApprovalPayload{Calls: projection.approvals},
	})
}

// emitQuestionnaireInterrupt 投影问卷负载：建 questionnaire 块并下发 interaction.waiting
// 与待处理交互，块内题目带 awaiting 标记。
func (p *assistantProjector[M]) emitQuestionnaireInterrupt(projection interruptProjection) {
	if len(projection.questions) == 0 {
		return
	}
	payload := contract.QuestionnaireBlockPayload{
		Questions:    projection.questions,
		Awaiting:     true,
		InterruptIDs: append([]string(nil), projection.questionnaireIDs...),
	}
	seq := p.nextBlock(contract.BlockKindQuestionnaire, payload)
	p.stream.NoteInteraction(contract.InteractionSubstateAnswer, resumeBlock{
		Substate: contract.InteractionSubstateAnswer,
		Seq:      seq,
		Kind:     contract.BlockKindQuestionnaire,
		Payload:  payload,
	})
	ids := append([]string(nil), projection.questionnaireIDs...)
	p.stream.Emit(func(e *Emitter) contract.Event {
		return e.InteractionWaiting(contract.InteractionSubstateAnswer, ids, seq)
	})
	p.res.Interactions = append(p.res.Interactions, contract.Interaction{
		Kind:    contract.InteractionQuestionnaire,
		Status:  contract.InteractionPending,
		Payload: contract.QuestionnairePayload{Questions: projection.questions, Awaiting: true, InterruptIDs: projection.questionnaireIDs},
	})
}

// emitFallbackInterrupt 在中断负载无法识别为审批或问卷时，仅下发 interaction.waiting
// 使客户端进入等待态。
func (p *assistantProjector[M]) emitFallbackInterrupt(projection interruptProjection) {
	if len(projection.approvals) > 0 || len(projection.questions) > 0 || projection.fallback == "" {
		return
	}
	ids := append([]string(nil), p.res.InterruptIDs...)
	p.stream.Emit(func(e *Emitter) contract.Event {
		return e.InteractionWaiting(contract.InteractionSubstateApproval, ids, 0)
	})
}

// streamEvents 是投影循环：解释 agent 事件并产出实时事件与持久化结果。
func (p *assistantProjector[M]) streamEvents(events *adk.AsyncIterator[*adk.TypedAgentEvent[M]]) (StreamResult[M], error) {
	timings := newAssistantToolTimer()

	for {
		event, ok := events.Next()
		if !ok {
			break
		}

		if event.Err != nil {
			if isRetryableAssistantError(event.Err) {
				p.sealReasoning()
				p.emitRetrying(event.Err)
				continue
			}
			p.sealReasoning()
			// 用户主动取消以 turn.completed(cancelled) 收敛，不再额外下发错误。
			if !isCancellation(event.Err) {
				p.emitError(event.Err)
			}
			p.res.Err = event.Err
			return p.res, event.Err
		}
		if event.Action != nil && event.Action.Interrupted != nil {
			p.handleInterrupt(event.Action.Interrupted)
			return p.res, nil
		}

		if event.Output != nil {
			collectAssistantCitations(event.Output.CustomizedOutput, &p.res)
			if mv := event.Output.MessageOutput; mv != nil {
				if messaging.VariantIsToolResult(mv) {
					content, callID, name := messaging.DrainToolResult(mv)
					p.completeToolCall(callID, name, content, timings.elapsed(callID))
					p.appendIntermediate(messaging.NewToolResult[M](callID, name, content))
				} else if mv.IsStreaming && mv.MessageStream != nil {
					if err := p.consumeStream(mv, timings); err != nil {
						return p.res, errors.WithStack(err)
					}
				} else if !messaging.IsNil(mv.Message) {
					p.consumeMessage(mv.Message, timings)
				}
			}
		}

		if event.Action != nil && event.Action.Exit {
			break
		}
	}

	return p.res, nil
}

// consumeStream 投影一条流式 assistant 消息：接收分片期间实时下发块事件，收流后补齐
// 过滤器尾量、工具调用与中间消息。
func (p *assistantProjector[M]) consumeStream(mv *adk.TypedMessageVariant[M], timings *assistantToolTimer) error {
	acc := newAssistantStreamAccumulator[M](p.options.newFilter())
	// 流被错误终止时不再做收尾投影：部分输出已随 retrying 提示丢弃，或已下发终态错误。
	if stop, err := p.recvAssistantStream(mv, acc); stop || err != nil {
		return err
	}
	p.finishAssistantStream(acc, timings)
	return nil
}

// recvAssistantStream 逐个接收分片并累计到 acc。stop 为 true 表示流被错误终止，
// 此时 err 为 nil（模型将重试）或接收错误的带栈包装。
func (p *assistantProjector[M]) recvAssistantStream(mv *adk.TypedMessageVariant[M], acc *assistantStreamAccumulator[M]) (bool, error) {
	for {
		chunk, err := mv.MessageStream.Recv()
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return true, p.handleStreamRecvError(err)
		}
		acc.chunks = append(acc.chunks, chunk)
		p.accumulateAssistantChunk(chunk, acc)
	}
}

// handleStreamRecvError 把接收错误投影到事件流：可重试错误以 retrying 提示保留轮次，
// 其余错误（用户取消除外）下发 turn.error 并记录到结果。
func (p *assistantProjector[M]) handleStreamRecvError(err error) error {
	p.sealReasoning()
	if isRetryableAssistantError(err) {
		// 模型调用将重试：丢弃部分输出。
		p.emitRetrying(err)
		return nil
	}
	if !isCancellation(err) {
		p.emitError(err)
	}
	p.res.Err = err
	return errors.WithStack(err)
}

// accumulateAssistantChunk 把一个分片的工具调用增量、思考、正文与用量并入累计状态。
func (p *assistantProjector[M]) accumulateAssistantChunk(chunk M, acc *assistantStreamAccumulator[M]) {
	acc.collectToolCalls(chunk)

	if reasoning := messaging.ReasoningText(chunk); reasoning != "" {
		acc.reasoning.WriteString(reasoning)
		p.appendReasoning(reasoning)
	}

	p.appendStreamText(messaging.AssistantDeltaText(chunk), acc)

	addAssistantUsage(chunk, &p.res)
}

// appendStreamText 把经内联下一步过滤后的正文增量计入累计状态并投影到正文块：
// 首个增量先收敛思考块再开正文块。
func (p *assistantProjector[M]) appendStreamText(text string, acc *assistantStreamAccumulator[M]) {
	if text == "" {
		return
	}
	if acc.nextSteps != nil {
		text = acc.nextSteps.Write(text)
	}
	if text == "" {
		return
	}
	acc.text.WriteString(text)
	if p.contentSeq == 0 {
		p.sealReasoning()
		p.openContent(text)
		return
	}
	p.appendContent(text)
}

// finishAssistantStream 收流后补齐投影：思考与正文的终态、过滤器尾量、工具调用块、
// 推荐下一步与持久化中间消息。
func (p *assistantProjector[M]) finishAssistantStream(acc *assistantStreamAccumulator[M], timings *assistantToolTimer) {
	p.sealReasoning()
	p.sealStreamReasoning(acc)
	p.flushNextStepsTail(acc)
	p.sealStreamContent(acc)

	toolCalls := flattenAssistantToolCalls(acc.calls, acc.callOrder)
	p.emitToolCalls(toolCalls, timings)

	// 推荐的下一步只属于最终回答（不再调用工具）；中间轮的同一标记不生成块。
	if len(toolCalls) == 0 && p.res.LastContent != "" {
		p.appendInlineNextSteps(acc.nextSteps)
	}

	p.appendStreamIntermediate(acc, toolCalls)
}

// sealStreamReasoning 把累计的思考文本并入投影结果。
func (p *assistantProjector[M]) sealStreamReasoning(acc *assistantStreamAccumulator[M]) {
	if acc.reasoning.Len() == 0 {
		return
	}
	appendAssistantReasoning(&p.res, acc.reasoning.String())
}

// flushNextStepsTail 补发内联下一步段的尾量：该段可能横跨多个分片，直到关流才确定结束。
func (p *assistantProjector[M]) flushNextStepsTail(acc *assistantStreamAccumulator[M]) {
	if acc.nextSteps == nil {
		return
	}
	tail := acc.nextSteps.Close()
	if tail == "" {
		return
	}
	acc.text.WriteString(tail)
	if p.contentSeq != 0 {
		p.appendContent(tail)
		return
	}
	// 整段正文都因过滤器的标记前缀保留而延迟到关流才外发：此时补建正文块，
	// 避免只持久化正文却没有任何 content 块。
	p.openContent(tail)
}

// sealStreamContent 收敛正文块，并把最终正文记为持久化正文。
func (p *assistantProjector[M]) sealStreamContent(acc *assistantStreamAccumulator[M]) {
	if acc.text.Len() == 0 {
		return
	}
	text := acc.text.String()
	p.sealContent(text)
	p.res.LastContent = text
}

// appendIntermediate 记录一条待持久化的中间消息，并在装配了即时落库回调时同步回调：回调把
// 「已完成的片段」在回合收口前就写入会话，进程重启后仍可回放。
func (p *assistantProjector[M]) appendIntermediate(message M) {
	p.res.Intermediates = append(p.res.Intermediates, message)
	if p.onIntermediate != nil {
		p.onIntermediate(message)
	}
}

// appendStreamIntermediate 把流式分片归并为一条可持久化的 assistant 中间消息；
// 分片无法合并时退回用累计正文与工具调用重建。
func (p *assistantProjector[M]) appendStreamIntermediate(acc *assistantStreamAccumulator[M], toolCalls []messaging.ToolCall) {
	if len(acc.chunks) == 0 {
		return
	}
	merged, err := messaging.ConcatChunks(acc.chunks)
	if err == nil && messaging.HasContent(merged) {
		// 内联段已从外发正文剥离，持久化的原生消息也必须是剥离后的正文，刷新 / 回放才不会再展示。
		if acc.nextSteps != nil && acc.nextSteps.Seen() {
			merged = messaging.ReplaceAssistantText(merged, p.res.LastContent)
		}
		p.appendIntermediate(messaging.NormalizeForSession(merged))
		return
	}
	if acc.text.Len() > 0 || len(toolCalls) > 0 {
		message := messaging.NewAssistant[M](acc.text.String(), toolCalls)
		p.appendIntermediate(messaging.NormalizeForSession(message))
	}
}

// consumeMessage 投影一条完整（非流式）assistant 消息。
func (p *assistantProjector[M]) consumeMessage(msg M, timings *assistantToolTimer) {
	content := messaging.AssistantText(msg)
	reasoning := messaging.ReasoningText(msg)
	calls := messaging.ToolCalls(msg)
	nextSteps := p.options.newFilter()
	if nextSteps != nil {
		content = nextSteps.Write(content) + nextSteps.Close()
		if nextSteps.Seen() {
			msg = messaging.ReplaceAssistantText(msg, content)
		}
	}

	if reasoning != "" {
		p.appendReasoning(reasoning)
		p.sealReasoning()
		appendAssistantReasoning(&p.res, reasoning)
	}
	if content != "" {
		p.openContent(content)
		p.sealContent(content)
		p.res.LastContent = content
	}
	p.emitToolCalls(calls, timings)

	if content != "" && len(calls) == 0 {
		p.appendInlineNextSteps(nextSteps)
	}

	addAssistantUsage(msg, &p.res)

	if content != "" || len(calls) > 0 || messaging.HasContent(msg) {
		p.appendIntermediate(messaging.NormalizeForSession(msg))
	}
}

// emitToolCalls 把同一条消息内的工具调用投影为一个 tool_calls 块：首条随块创建，
// 其余按 callID 逐条下发。
func (p *assistantProjector[M]) emitToolCalls(calls []messaging.ToolCall, timings *assistantToolTimer) {
	if len(calls) == 0 {
		return
	}
	p.round++
	p.stream.NoteRound(p.round)
	round := p.round

	blockSeq := 0
	for _, call := range calls {
		if call.Name == "" {
			continue
		}
		timings.start(call.ID)
		record := contract.ToolCallRecord{
			CallID:    call.ID,
			ToolName:  call.Name,
			Arguments: call.Args,
			ExecOwner: contract.ToolExecOwnerBackend,
			Round:     round,
			Status:    contract.ToolCallStatusStart,
		}
		if seq, ok := p.toolSeqs[call.ID]; ok && call.ID != "" {
			// 同一调用（跨轮续跑 / 重复分片）：原位更新，不重复建块。
			p.toolCalls[call.ID] = record
			p.stream.NoteToolCall(call.ID, seq, record)
			p.stream.Emit(func(e *Emitter) contract.Event {
				return e.ToolCallUpdated(seq, record)
			})
			continue
		}
		if blockSeq == 0 {
			blockSeq = p.nextBlock(contract.BlockKindToolCalls, contract.ToolCallsBlockPayload{Calls: []contract.ToolCallRecord{record}})
		} else {
			p.stream.Emit(func(e *Emitter) contract.Event {
				return e.ToolCallUpdated(blockSeq, record)
			})
		}
		p.toolCalls[call.ID] = record
		p.stream.NoteToolCall(call.ID, blockSeq, record)
	}
}

// completeToolCall 把工具结果落回对应调用：按 callID 原位更新状态、耗时与结果；
// 调用块不存在时（续跑现场缺失）新建一块终态调用。
func (p *assistantProjector[M]) completeToolCall(callID, name, content string, elapsed int64) {
	if callID == "" {
		return
	}
	record, known := p.toolCalls[callID]
	seq, located := p.toolSeqs[callID]
	if known && located {
		record.Status = contract.ToolCallStatusDone
		record.Result = content
		record.ElapsedMs = elapsed
		if name != "" {
			record.ToolName = name
		}
		p.toolCalls[callID] = record
		p.stream.NoteToolCall(callID, seq, record)
		p.stream.Emit(func(e *Emitter) contract.Event {
			return e.ToolCallUpdated(seq, record)
		})
		return
	}
	p.round++
	p.stream.NoteRound(p.round)
	record = contract.ToolCallRecord{
		CallID:    callID,
		ToolName:  name,
		ExecOwner: contract.ToolExecOwnerBackend,
		Round:     p.round,
		Status:    contract.ToolCallStatusDone,
		ElapsedMs: elapsed,
		Result:    content,
	}
	seq = p.nextBlock(contract.BlockKindToolCalls, contract.ToolCallsBlockPayload{Calls: []contract.ToolCallRecord{record}})
	p.toolCalls[callID] = record
	p.stream.NoteToolCall(callID, seq, record)
}

// appendInlineNextSteps 把过滤器解析出的推荐项追加为 next_steps 块与可持久化交互。
func (p *assistantProjector[M]) appendInlineNextSteps(filter assistantNextStepsFilter) {
	if filter == nil {
		return
	}
	steps, seen, err := filter.Steps()
	if err != nil || !seen || len(steps) == 0 {
		return
	}
	p.nextBlock(contract.BlockKindNextSteps, contract.NextStepsBlockPayload{Steps: steps})
	p.res.Interactions = append(p.res.Interactions, contract.Interaction{
		Kind:    contract.InteractionNextSteps,
		Status:  contract.InteractionAnswered,
		Payload: contract.NextStepsPayload{Steps: steps},
	})
}
