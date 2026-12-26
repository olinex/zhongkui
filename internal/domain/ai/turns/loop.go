// 本文件实现泛型会话主循环 genericSessionLoop 及其全部方法：循环结构定义与生命周期、查询与操作的
// 入队、恢复项到续跑输入的映射、事件流消费与终态收敛、首轮输入组装、运行期工具注入与结果落库；
// 并声明本轮查询项的选择辅助 selectQueryItem 与轮次绑定 turnBinding 的上下文读写。
package turns

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/adk"

	"zhongkuisec.com/zhongkui/internal/domain/ai/agent"
	"zhongkuisec.com/zhongkui/internal/domain/ai/budget"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// sessionLoop 是类型擦除后的接口，Manager 用它在不知道 M 的情况下
// 驱动一个会话的 TurnLoop。
type sessionLoop interface {
	// Chat 推入一个查询轮次（必要时抢占进行中的轮次）。
	Chat(ctx context.Context, item ChatItem, stream *turnStream) error
	// Action 推入一个恢复挂起运行的操作项。
	Action(ctx context.Context, item ChatItem, stream *turnStream) error
	// Abort 立即停止循环。
	Abort()
	// Wait 阻塞直到循环退出。
	Wait()
	// Slot 返回循环固定的模型槽位。
	Slot() models.Slot
	// Kind 返回循环的消息表示（对话模型接口形态）。
	Kind() llm.APIMode
	// ExitError 返回循环的退出原因（正常结束为 nil），供管理器把真实错误透出到流内。
	ExitError() error
}

// genericSessionLoop 封装一个 adk.TurnLoop[*ChatItem, M] 及其会话、
// 逐轮次绑定和持久化状态访问。
type genericSessionLoop[M adk.MessageType] struct {
	owner        *Manager
	deps         Deps
	handle       *agent.SlotHandle[M]
	checkpointID string
	detached     context.Context

	loop             *adk.TurnLoop[*ChatItem, M]
	initialCitations []retrieval.RetrievalResult

	startOnce sync.Once
	waitOnce  sync.Once
	finished  chan struct{}

	mu      sync.Mutex
	sess    *modelsai.AgentSession
	turns   map[*ChatItem]*turnBinding
	started bool
	// exitErr 保存 TurnLoop 的退出原因（正常结束为 nil），供管理器在流内收敛时透出具体错误，
	// 而不是只给用户一条泛化的「回合提前退出」提示。
	exitErr error
	running bool
}

func newGenericSessionLoop[M adk.MessageType](
	owner *Manager,
	handle *agent.SlotHandle[M],
	sess *modelsai.AgentSession,
	checkpointID string,
	initialCitations []retrieval.RetrievalResult,
	ctx context.Context,
) *genericSessionLoop[M] {
	l := &genericSessionLoop[M]{
		owner:            owner,
		deps:             owner.deps,
		handle:           handle,
		checkpointID:     checkpointID,
		detached:         context.WithoutCancel(ctx),
		initialCitations: append([]retrieval.RetrievalResult(nil), initialCitations...),
		finished:         make(chan struct{}),
		sess:             sess,
		turns:            make(map[*ChatItem]*turnBinding),
	}
	l.loop = adk.NewTurnLoop(adk.TurnLoopConfig[*ChatItem, M]{
		GenInput:      l.genInput,
		GenResume:     l.genResume,
		PrepareAgent:  l.prepareAgent,
		OnAgentEvents: l.onAgentEvents,
		Store:         owner.checkpointStore(),
		CheckpointID:  checkpointID,
	})
	return l
}

// Slot 返回循环固定的模型槽位。
func (l *genericSessionLoop[M]) Slot() models.Slot { return l.handle.Slot }

// Kind 返回循环的消息表示（对话模型接口形态）。
func (l *genericSessionLoop[M]) Kind() llm.APIMode { return l.handle.Kind }

// Chat 推入一个查询轮次（必要时抢占进行中的轮次）。
func (l *genericSessionLoop[M]) Chat(_ context.Context, item ChatItem, stream *turnStream) error {
	ptr := &item
	l.bindTurn(ptr, &turnBinding{stream: stream})
	preempt := l.isStarted()
	if err := l.push(ptr, preempt); err != nil {
		l.unbind([]*ChatItem{ptr})
		return errors.WithStack(err)
	}
	l.start()
	return nil
}

// Action 推入一个恢复挂起运行的操作项。
func (l *genericSessionLoop[M]) Action(_ context.Context, item ChatItem, stream *turnStream) error {
	ptr := &item
	l.bindTurn(ptr, &turnBinding{
		stream: stream,
		resume: true,
	})
	preempt := l.isStarted()
	if err := l.push(ptr, preempt); err != nil {
		l.unbind([]*ChatItem{ptr})
		return errors.WithStack(err)
	}
	l.start()
	return nil
}

func (l *genericSessionLoop[M]) push(item *ChatItem, preempt bool) error {
	var ok bool
	if preempt {
		ok, _ = l.loop.Push(item, adk.WithPreempt[*ChatItem, M](adk.AfterToolCalls))
	} else {
		ok, _ = l.loop.Push(item)
	}
	if !ok {
		l.setRunning(false)
		return ErrLoopClosed
	}
	l.setRunning(true)
	return nil
}

func (l *genericSessionLoop[M]) start() {
	l.startOnce.Do(func() {
		l.mu.Lock()
		l.started = true
		l.mu.Unlock()
		l.loop.Run(l.detached)
		go func() {
			l.setExitState(l.loop.Wait())
			l.finish()
		}()
	})
}

// setExitState 记录 TurnLoop 的退出原因；在 finish 之前写入，保证 Wait 返回时已可读。
func (l *genericSessionLoop[M]) setExitState(state *adk.TurnLoopExitState[*ChatItem, M]) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if state != nil {
		l.exitErr = state.ExitReason
	}
}

// ExitError 返回 TurnLoop 的退出原因（正常结束为 nil）。
func (l *genericSessionLoop[M]) ExitError() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.exitErr
}

func (l *genericSessionLoop[M]) finish() {
	l.waitOnce.Do(func() {
		l.setRunning(false)
		close(l.finished)
	})
}

func (l *genericSessionLoop[M]) isStarted() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.started
}

func (l *genericSessionLoop[M]) setRunning(running bool) {
	l.mu.Lock()
	l.running = running
	l.mu.Unlock()
}

// Abort 立即停止循环。
func (l *genericSessionLoop[M]) Abort() {
	l.loop.Stop(adk.WithImmediate())
}

// Wait 阻塞直到循环退出。
func (l *genericSessionLoop[M]) Wait() {
	<-l.finished
}

func (l *genericSessionLoop[M]) bindTurn(item *ChatItem, binding *turnBinding) {
	l.mu.Lock()
	l.turns[item] = binding
	l.mu.Unlock()
}

func (l *genericSessionLoop[M]) turnFor(item *ChatItem) *turnBinding {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.turns[item]
}

func (l *genericSessionLoop[M]) unbind(items []*ChatItem) {
	l.mu.Lock()
	for _, item := range items {
		delete(l.turns, item)
	}
	l.mu.Unlock()
}

func (l *genericSessionLoop[M]) setSession(sess *modelsai.AgentSession) {
	l.mu.Lock()
	l.sess = sess
	l.mu.Unlock()
}

func (l *genericSessionLoop[M]) session() *modelsai.AgentSession {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.sess
}

func (l *genericSessionLoop[M]) prepareAgent(_ context.Context, _ *adk.TurnLoop[*ChatItem, M], _ []*ChatItem) (adk.TypedAgent[M], error) {
	return l.handle.Agent, nil
}

// genResume 把第一个操作项映射为 ResumeParams.Targets。
func (l *genericSessionLoop[M]) genResume(ctx context.Context, _ *adk.TurnLoop[*ChatItem, M], interruptedItems, unhandledItems, newItems []*ChatItem) (*adk.GenResumeResult[*ChatItem, M], error) {
	item := findActionItem(interruptedItems, unhandledItems, newItems)
	if item == nil || item.Action == nil {
		return nil, ErrNoActionItem
	}
	binding := l.turnFor(item)
	if binding == nil || binding.stream == nil {
		return nil, errors.New("turns: action item has no turn stream")
	}

	targets := make(map[string]any, len(item.Action.Targets))
	for interruptID, target := range item.Action.Targets {
		value := target
		targets[interruptID] = &value
	}

	sess, err := l.loadSession(ctx)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	slot, err := l.effectiveSlot(item.Slot, sess)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if slot != l.handle.Slot {
		return nil, errors.Newf("turns: loop slot %q does not match resolved slot %q", l.handle.Slot, slot)
	}

	runCtx := l.buildResumeContext(ctx, sess, item, slot, binding.stream)
	return &adk.GenResumeResult[*ChatItem, M]{
		RunCtx:       runCtx,
		RunOpts:      l.agentRunOptions(),
		ResumeParams: &adk.ResumeParams{Targets: targets},
		Consumed:     interruptedItems,
		Remaining:    unhandledItems,
	}, nil
}

// agentRunOptions 为每次 agent run（新提问 / 审批续跑）生成独立的工具轮数闸门：
// ADK 的剩余轮数会随检查点跨挂起累计，审批次数会把额度耗尽；因此每个 run 段重新计数，
// 人工交互不消耗工具轮额度，纯自主循环仍受 agent.maxToolRounds 约束。
func (l *genericSessionLoop[M]) agentRunOptions() []adk.AgentRunOption {
	if rt := l.deps.Agents(); rt != nil {
		return rt.RunOptions()
	}
	return nil
}

// onAgentEvents 把事件流投影为实时输出（缓冲 + 持久化），并在
// 运行因中断结束时记录挂起元数据。
func (l *genericSessionLoop[M]) onAgentEvents(ctx context.Context, tc *adk.TurnContext[*ChatItem, M], events *adk.AsyncIterator[*adk.TypedAgentEvent[M]]) error {
	binding, ok := turnBindingFrom(ctx)
	if !ok || binding.stream == nil {
		drainEvents(events)
		return nil
	}
	stream := binding.stream
	defer func() {
		stream.Close()
		l.unbind(tc.Consumed)
		l.setRunning(false)
		if l.owner != nil {
			if sess := l.session(); sess != nil {
				l.owner.markRunningForStream(sess.ID, stream, false)
			}
		}
	}()

	// 持久化必须能在请求取消（中止/抢占）后继续完成。
	persistCtx := context.WithoutCancel(ctx)

	sess := l.session()
	// 中间消息在投影产生时即落库：进程重启后已完成的片段仍可回放，最多丢失正在生成的那一段。
	sink := newIntermediateSink[M](persistCtx, l.deps.Sessions, sess, func(format string, args ...any) {
		l.warnf(persistCtx, format, args...)
	})
	res, err := streamAssistantEvents[M](stream, events,
		turnStartedPayload(stream, binding),
		sink.persist,
		withAssistantNextStepsFilter(func() assistantNextStepsFilter {
			return agent.NewInlineNextStepsFilter()
		}))
	if err == nil {
		err = res.Err
	}
	if binding.collector != nil {
		res.Citations = binding.collector.Snapshot()
	}
	// 实时引用以知识收集器的权威快照下发：投影期的 event-output 引用可能为空，而持久化与
	// 历史快照使用的是收集器快照，二者必须同源（否则实时终态没有引用列表、刷新后才出现）。
	if len(res.Citations) > 0 {
		citations := append([]retrieval.RetrievalResult(nil), res.Citations...)
		stream.Emit(func(e *Emitter) contract.Event {
			return e.Next(contract.EventTypeMessageCitations, contract.MessageCitationsPayload{Citations: citations})
		})
	}

	phase := phaseForResult(res)
	// 终态耗时同时落库，使刷新后的历史用量与实时 turn.completed 一致。
	elapsedMs := time.Since(stream.CreatedAt()).Milliseconds()
	lastMessageID, lastAssistantID := l.persistIntermediates(persistCtx, sess, res, sink, phase, elapsedMs)

	if res.Interrupted && lastAssistantID == 0 {
		if anchor := l.ensureAnchor(persistCtx, sess); anchor != 0 {
			lastAssistantID = anchor
			lastMessageID = anchor
		}
	}
	l.persistInteractions(persistCtx, sess, res.Interactions, lastAssistantID, lastMessageID)

	if res.Interrupted {
		ids := interruptIDsForResult(res)
		l.saveSuspendedRun(persistCtx, sess, res, lastAssistantID, ids)
		if setErr := l.deps.Sessions.SetPendingInterrupt(persistCtx, sess.ID, sess.UserUnionID, strings.Join(ids, ",")); setErr != nil {
			l.warnf(persistCtx, "turns: persist pending interrupt failed: %v", setErr)
		}
		return nil
	}

	if setErr := l.deps.Sessions.SetPendingInterrupt(persistCtx, sess.ID, sess.UserUnionID, ""); setErr != nil {
		l.warnf(persistCtx, "turns: clear pending interrupt failed: %v", setErr)
	}

	if err != nil {
		l.setLastErr(sess.ID, stream, err.Error())
	} else {
		l.setLastErr(sess.ID, stream, "")
	}

	l.emitTerminalEvents(stream, phase, lastAssistantID, res, elapsedMs)
	l.owner.deleteCheckpoint(persistCtx, l.checkpointID)
	return nil
}

// turnStartedPayload 装配 turn.started：新提问携带用户消息事实与 userIndex，续跑携带
// 助手消息锚点。
func turnStartedPayload(stream *turnStream, binding *turnBinding) contract.TurnStartedPayload {
	payload := contract.TurnStartedPayload{RunID: stream.RunID(), Resumed: binding.resume}
	if binding.resume {
		payload.AssistantMessageID = stream.MessageID()
		return payload
	}
	payload.UserMessage = binding.userMessage
	return payload
}

// emitTerminalEvents 在持久化完成后下发 message.persisted 与 turn.completed，并收敛流。
func (l *genericSessionLoop[M]) emitTerminalEvents(stream *turnStream, phase models.AgentRunPhase, messageID uint, res StreamResult[M], elapsedMs int64) {
	if messageID != 0 {
		stream.SetMessageID(messageID)
		stream.Emit(func(e *Emitter) contract.Event {
			return e.Next(contract.EventTypeMessagePersisted, contract.MessagePersistedPayload{MessageID: messageID})
		})
	}
	usage := &contract.Usage{
		PromptTokens:     res.PromptTokens,
		CompletionTokens: res.CompletionTokens,
		TotalTokens:      res.TotalTokens,
		ElapsedMs:        elapsedMs,
	}
	stream.CloseTurn(phase, messageID, usage)
}

// buildResumeContext 装配续跑上下文：请求沿用原轮次的事实，并挂上继承自挂起轮次的
// 知识收集器。
func (l *genericSessionLoop[M]) buildResumeContext(ctx context.Context, sess *modelsai.AgentSession, item *ChatItem, slot models.Slot, stream *turnStream) context.Context {
	request := agent.Request{
		TenantName:       firstNonEmpty(item.TenantName, sess.TenantName),
		DocIDs:           append([]uint(nil), item.DocIDs...),
		SessionID:        sess.ID,
		UserUnionID:      firstNonNilUnionID(item.UserUnionID, sess.UserUnionID),
		AgentKind:        sess.AgentKind,
		Thinking:         item.Thinking,
		Slot:             slot,
		ReviewValve:      sess.ReviewValve,
		SkillName:        item.SkillName,
		SkillDescription: item.SkillDescription,
		SkillContent:     item.SkillContent,
		SystemHint:       item.SystemHint,
	}

	collector := knowledge.NewCollector(l.initialCitations)
	runCtx := withTurnBinding(ctx, &turnBinding{
		stream:    stream,
		collector: collector,
		resume:    true,
	})
	runCtx = l.withToolRuntimes(runCtx, request, collector)
	return runCtx
}

func (l *genericSessionLoop[M]) loadSession(ctx context.Context) (*modelsai.AgentSession, error) {
	current := l.session()
	if current == nil {
		return nil, errors.New("turns: session is not loaded")
	}
	sess, err := l.deps.Sessions.GetSession(ctx, current.ID, current.TenantName, current.UserUnionID)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	l.setSession(sess)
	return sess, nil
}

// userMessageSnapshot 把刚落库的提问整理为 turn.started 的用户消息事实（含本轮技能）；
// userIndex 取落库后的用户提问条数（从 1 起）。
func (l *genericSessionLoop[M]) userMessageSnapshot(ctx context.Context, sess *modelsai.AgentSession, item *ChatItem, appended *modelsai.AgentMessage) *contract.UserMessageSnapshot {
	if appended == nil {
		return nil
	}
	snapshot := &contract.UserMessageSnapshot{
		MessageID: appended.ID,
		Content:   item.Query,
		CreatedAt: appended.CreatedAt,
		SkillID:   item.SkillID,
		SkillName: item.SkillName,
	}
	if count, err := l.deps.Sessions.CountUserTurns(ctx, sess.ID, sess.TenantName, sess.UserUnionID); err == nil {
		snapshot.UserIndex = count
	}
	return snapshot
}

// effectiveSlot 解析本轮使用的对话档位：显式指定 → 会话记录 → 参数 agent.defaultSlot。
// 参数值为封闭取值（启动期已校验），此处不再判空；Params 未装配（测试）时按 standard 兜底。
func (l *genericSessionLoop[M]) effectiveSlot(requested models.Slot, sess *modelsai.AgentSession) (models.Slot, error) {
	fallback := models.SlotStandard
	if l.deps.Params != nil {
		fallback = l.deps.Params.Get().Agent.DefaultSlot
	}
	return models.ResolveSlot(requested, sess.TargetModel, fallback)
}

func (l *genericSessionLoop[M]) setLastErr(sessionID uint, stream *turnStream, message string) {
	if l.owner != nil {
		l.owner.markLastErrForStream(sessionID, stream, message)
	}
}

func (l *genericSessionLoop[M]) warnf(ctx context.Context, format string, args ...any) {
	if l.deps.Logger == nil {
		return
	}
	l.deps.Logger.Ctx(ctx).Warnf(format, args...)
}

func decodeBusinessData(raw string) contract.BusinessData {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var data contract.BusinessData
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return nil
	}
	return data
}

func findActionItem(groups ...[]*ChatItem) *ChatItem {
	for _, items := range groups {
		for _, item := range items {
			if item != nil && item.Action != nil {
				return item
			}
		}
	}
	return nil
}

func drainEvents[M adk.MessageType](events *adk.AsyncIterator[*adk.TypedAgentEvent[M]]) {
	for {
		if _, ok := events.Next(); !ok {
			return
		}
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func firstNonNilUnionID(values ...serializer.HexUUID) serializer.HexUUID {
	for _, value := range values {
		if !value.IsNil() {
			return value
		}
	}
	return serializer.NewNilHexUUIDv4()
}

// genInput 选择第一个查询项，追加用户消息，加载规范化历史并构建
// agent 输入。
func (l *genericSessionLoop[M]) genInput(ctx context.Context, loop *adk.TurnLoop[*ChatItem, M], items []*ChatItem) (*adk.GenInputResult[*ChatItem, M], error) {
	queryItem, remaining := selectQueryItem(items)
	if queryItem == nil {
		loop.Stop(adk.WithStopCause("no query"))
		return nil, ErrNoQuery
	}
	binding, err := l.queryTurnBinding(queryItem)
	if err != nil {
		return nil, err
	}
	sess, slot, err := l.sessionAndSlot(ctx, queryItem)
	if err != nil {
		return nil, err
	}
	sess, history, err := l.loadTurnHistory(ctx, sess, slot, queryItem.Query, queryItem.SkillContent)
	if err != nil {
		return nil, err
	}
	appended, err := l.appendUserMessage(ctx, sess, queryItem)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return l.assembleGenInput(ctx, sess, queryItem, slot, history, binding.stream, appended, remaining), nil
}

// queryTurnBinding 返回查询项绑定的轮次绑定；未绑定轮次流时无法输出，直接报错。
func (l *genericSessionLoop[M]) queryTurnBinding(item *ChatItem) (*turnBinding, error) {
	binding := l.turnFor(item)
	if binding == nil || binding.stream == nil {
		return nil, errors.New("turns: query item has no turn stream")
	}
	return binding, nil
}

// sessionAndSlot 重新加载会话并解析本轮档位，要求解析结果与循环固定的槽位一致。
func (l *genericSessionLoop[M]) sessionAndSlot(ctx context.Context, item *ChatItem) (*modelsai.AgentSession, models.Slot, error) {
	sess, err := l.loadSession(ctx)
	if err != nil {
		return nil, "", errors.WithStack(err)
	}
	slot, err := l.effectiveSlot(item.Slot, sess)
	if err != nil {
		return nil, "", errors.WithStack(err)
	}
	if slot != l.handle.Slot {
		return nil, "", errors.Newf("turns: loop slot %q does not match resolved slot %q", l.handle.Slot, slot)
	}
	return sess, slot, nil
}

// loadTurnHistory 按唯一预算规划窗口：取未摘要消息、按 token 从最新反向累加选窗口，窗口之前的
// 未摘要消息折叠进滚动摘要；随后返回窗口内的历史消息。压缩可能重新加载会话，故返回最新的会话。
func (l *genericSessionLoop[M]) loadTurnHistory(ctx context.Context, sess *modelsai.AgentSession, slot models.Slot, query, skillContent string) (*modelsai.AgentSession, []M, error) {
	sess, stored := l.planWindow(ctx, sess, slot, query, skillContent)
	return sess, decodeStoredMessages[M](stored), nil
}

// assembleGenInput 把历史、请求与轮次绑定装配成运行上下文，并给出本轮生成结果。
func (l *genericSessionLoop[M]) assembleGenInput(ctx context.Context, sess *modelsai.AgentSession, item *ChatItem, slot models.Slot, history []M, stream *turnStream, appended *modelsai.AgentMessage, remaining []*ChatItem) *adk.GenInputResult[*ChatItem, M] {
	rc, runCtx := l.buildRunContext(ctx, sess, item, slot, history, stream, l.userMessageSnapshot(ctx, sess, item, appended))
	return &adk.GenInputResult[*ChatItem, M]{
		RunCtx:    runCtx,
		Input:     l.handle.NewInput(rc),
		RunOpts:   l.agentRunOptions(),
		Consumed:  []*ChatItem{item},
		Remaining: remaining,
	}
}

// planWindow 以档位预算为界计算未摘要消息的窗口：从最新一条反向累加，窗口之前的消息即折叠集合，
// 与窗口起点同源（summary_upto_seq 推进到窗口起点前一条）。折叠成功后重新加载会话、重新取未摘要
// 消息并重新规划一次（摘要长度可能与估算不同）；仍超预算时保留全部剩余消息并告警，交由运行期
// 降级处理，绝不再静默丢弃历史。
func (l *genericSessionLoop[M]) planWindow(ctx context.Context, sess *modelsai.AgentSession, slot models.Slot, query, skillContent string) (*modelsai.AgentSession, []*modelsai.AgentMessage) {
	agents := l.deps.Agents()
	if agents == nil || l.deps.Sessions == nil || sess == nil {
		return sess, nil
	}
	rows, err := l.deps.Sessions.ListMessagesAfter(ctx, sess.ID, sess.TenantName, sess.UserUnionID, sess.SummaryUptoSeq)
	if err != nil {
		l.warnf(ctx, "turns: load uncovered messages failed: %v", err)
		return sess, nil
	}
	limits := agents.BudgetLimitsFor(slot, skillContent)
	queryTokens := llm.EstimateTokens(query)
	plan := budget.Plan(l.messageTokens(rows), llm.EstimateTokens(string(sess.Summary.Value())), queryTokens, limits)
	if plan.EvictedCount == 0 {
		return sess, rows
	}

	occupied, estimated := l.occupancyBasis(ctx, sess, plan.EstimatedTokens)
	evicted := rows[:plan.EvictedCount]
	agents.CompressSessionWithMetrics(ctx, sess, evicted, "auto", slot,
		contract.CompactionMetrics{
			TokensBefore:          occupied,
			TokensBeforeEstimated: estimated,
			BudgetTokens:          plan.Budget,
			FoldedCount:           len(evicted),
		}, nil)

	reloaded, err := l.deps.Sessions.GetSession(ctx, sess.ID, sess.TenantName, sess.UserUnionID)
	if err != nil {
		l.warnf(ctx, "turns: reload session after auto compaction failed: %v", err)
		return sess, rows
	}
	l.setSession(reloaded)
	remaining, err := l.deps.Sessions.ListMessagesAfter(ctx, reloaded.ID, reloaded.TenantName, reloaded.UserUnionID, reloaded.SummaryUptoSeq)
	if err != nil {
		l.warnf(ctx, "turns: reload uncovered messages after compaction failed: %v", err)
		return reloaded, nil
	}
	second := budget.Plan(l.messageTokens(remaining), llm.EstimateTokens(string(reloaded.Summary.Value())), queryTokens, limits)
	if second.EvictedCount > 0 {
		l.warnf(ctx, "turns: context still exceeds the budget after compaction (estimated=%d, budget=%d), deferring to runtime degradation",
			second.EstimatedTokens, second.Budget)
	}
	return reloaded, remaining
}

// messageTokens 返回未摘要消息的逐条 token 估算；无法解码的行（如无载荷锚点）计 0。
func (l *genericSessionLoop[M]) messageTokens(rows []*modelsai.AgentMessage) []int {
	tokens := make([]int, len(rows))
	for i, row := range rows {
		if msg, ok := decodeStoredMessage[M](row); ok {
			tokens[i] = messaging.EstimateTokens(msg)
		}
	}
	return tokens
}

// occupancyBasis 返回压缩检查点记录的「压缩前占用」：优先末次真实测量；会话从未落下带用量的
// 助手消息时回落到本次规划的估算合计，并以 estimated=true 标记。测量读取失败只告警并按估算继续。
func (l *genericSessionLoop[M]) occupancyBasis(ctx context.Context, sess *modelsai.AgentSession, estimated int) (int, bool) {
	measured, err := l.deps.Sessions.ContextTokens(ctx, sess.ID, sess.TenantName, sess.UserUnionID)
	if err != nil {
		l.warnf(ctx, "turns: load context tokens failed, fallback to estimation: %v", err)
	}
	if measured > 0 {
		return measured, false
	}
	return estimated, true
}

// buildRunContext 把本轮请求、历史与摘要装配成 agent 运行上下文，并在其中挂上轮次绑定与
// 工具运行时。
func (l *genericSessionLoop[M]) buildRunContext(ctx context.Context, sess *modelsai.AgentSession, item *ChatItem, slot models.Slot, history []M, stream *turnStream, userMessage *contract.UserMessageSnapshot) (agent.RunContext[M], context.Context) {
	request := agent.Request{
		Query:            item.Query,
		TenantName:       firstNonEmpty(item.TenantName, sess.TenantName),
		DocIDs:           append([]uint(nil), item.DocIDs...),
		SessionID:        sess.ID,
		UserUnionID:      firstNonNilUnionID(item.UserUnionID, sess.UserUnionID),
		AgentKind:        sess.AgentKind,
		BusinessData:     decodeBusinessData(item.BusinessDataJSON),
		Thinking:         item.Thinking,
		Slot:             slot,
		ReviewValve:      sess.ReviewValve,
		SkillName:        item.SkillName,
		SkillDescription: item.SkillDescription,
		SkillContent:     item.SkillContent,
		SystemHint:       item.SystemHint,
	}
	rc := agent.RunContext[M]{
		History: history,
		Request: request,
		Summary: string(sess.Summary.Value()),
	}

	collector := knowledge.NewCollector(nil)
	runCtx := agent.WithRunContext[M](ctx, rc)
	runCtx = withTurnBinding(runCtx, &turnBinding{
		stream:      stream,
		collector:   collector,
		userMessage: userMessage,
	})
	runCtx = l.withToolRuntimes(runCtx, request, collector)
	return rc, runCtx
}

// withToolRuntimes 按请求的租户与文档范围装配知识检索与记忆写入运行时，供工具层在
// 本次运行内取用；同时无条件写入本次运行所属租户，供工具门禁在模型调用与工具执行处按租户
// 过滤黑名单（新运行与审批续跑都经过本方法）。
func (l *genericSessionLoop[M]) withToolRuntimes(ctx context.Context, request agent.Request, collector *knowledge.Collector) context.Context {
	ctx = tools.WithRunTenant(ctx, request.TenantName)
	if l.deps.Retriever != nil {
		injectTokens := 0
		resultBudgetBytes := 0
		retrievalCap := 0
		if l.deps.Params != nil {
			settings := l.deps.Params.Get()
			// 知识检索结果的字节自检与单条工具结果预算同源：超限由工具侧结构化裁剪，
			// 与运行期降级裁剪工具结果的预算保持一致
			resultBudgetBytes = settings.Context.ToolResultTrimBytes
			// 注入预算按档位上下文窗口自动推导（见 budget.ToolInjectionBudget）：不新增人工参数，
			// 小窗口档位由可用空间收敛工具预留，历史预算因此不会被工具预留挤成 0
			limits := budget.Limits{ToolReserve: settings.Context.ToolResultReserveTokens}
			if agents := l.deps.Agents(); agents != nil {
				limits = agents.BudgetLimits(request.Slot)
			}
			injectTokens, retrievalCap = knowledgeInjectionOf(settings, limits)
		}
		searcher := &knowledge.Searcher{
			Retriever:  l.deps.Retriever,
			TenantName: request.TenantName,
			DocIDs:     request.DocIDs,
			MaxTopK:    retrievalCap,
			Collector:  collector,
		}
		ctx = tools.WithKnowledgeRuntime(ctx, tools.KnowledgeRuntime{
			Searcher:          searcher,
			InjectTokens:      injectTokens,
			ResultBudgetBytes: resultBudgetBytes,
		})
	}
	if l.deps.Memory != nil {
		if writer := l.deps.Memory.Writer(); writer != nil {
			ctx = tools.WithMemoryRuntime(ctx, tools.MemoryRuntime{
				Writer:      writer,
				TenantName:  request.TenantName,
				AgentKind:   request.AgentKind,
				SessionID:   request.SessionID,
				UserUnionID: request.UserUnionID,
			})
		}
	}
	return ctx
}

// knowledgeInjectionOf 计算本次运行的知识注入预算与检索条数上限：预算取生效工具预留的
// 1/budget.InjectionSharesPerTurn（同一回合后续注入仍有空间，生效预留最多占可用空间一半），
// 条数上限由预算与 chunking.minSizeTokens 推导并受 retrieval.maxTopK 约束；可用空间容不下任何
// 正文时预算收敛到 1，使注入只保留首条整块，而不是把 0 当成「不限」注入全部命中。
func knowledgeInjectionOf(settings config.Settings, limits budget.Limits) (injectTokens, retrievalCap int) {
	injectTokens = limits.ToolInjectionBudget(budget.InjectionSharesPerTurn)
	if injectTokens <= 0 {
		injectTokens = 1
	}
	retrievalCap = budget.RetrievalCap(injectTokens, settings.Chunking.MinSizeTokens, settings.Retrieval.MaxTopK)
	return injectTokens, retrievalCap
}

// appendUserMessage 把当前查询作为原生用户消息持久化，并把本轮选用的技能锚定在这条用户消息上
// （技能归属轮次而非会话，同一会话的不同轮次可各自选用不同技能）。模型历史在此追加之前加载，
// 以免用户消息被 GenModelInput 重复添加。
func (l *genericSessionLoop[M]) appendUserMessage(ctx context.Context, sess *modelsai.AgentSession, item *ChatItem) (*modelsai.AgentMessage, error) {
	msg := messaging.NewUser[M](item.Query)
	payload, err := json.Marshal(msg)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	row := &modelsai.AgentMessage{
		SessionID:   sess.ID,
		TenantName:  sess.TenantName,
		UserUnionID: sess.UserUnionID,
		Role:        models.MessageRoleUser,
		MessageKind: messaging.APIModeOf[M](),
		Payload:     serializer.NewCrypto(payload),
		// 用户消息不承载回合阶段：显式取 none，不依赖列缺省值。
		Phase:     models.AgentRunPhaseNone,
		SkillID:   modelsai.SkillIDColumn(item.SkillID),
		SkillName: item.SkillName,
	}
	return l.deps.Sessions.AppendNativeMessage(ctx, row)
}

// persistIntermediates 收口本轮的 assistant/tool 消息：投影期已由 sink 增量落库的行不再重复追加，
// 只把最后一条助手行原地改成终态并补上引用、用量与耗时；sink 未覆盖的行（序列化失败、写入失败，
// 以及「无中间消息但仅有最终正文」的合成行）仍按普通追加补写，保证内容不丢。
// 最后一条 assistant 消息作为挂起/下一轮次的锚点返回。
func (l *genericSessionLoop[M]) persistIntermediates(ctx context.Context, sess *modelsai.AgentSession, res StreamResult[M], sink *intermediateSink[M], phase models.AgentRunPhase, elapsedMs int64) (lastMessageID, lastAssistantID uint) {
	messages := res.Intermediates
	synthesized := false
	if len(messages) == 0 && res.LastContent != "" {
		messages = []M{messaging.NewAssistant[M](res.LastContent, nil)}
		// 合成行没有经过投影，因此不存在对应的 sink 记录。
		synthesized = true
	}
	if len(messages) == 0 {
		return 0, 0
	}

	lastAssistantIdx := -1
	for i, msg := range messages {
		if messaging.RoleLabel[M](msg) == "Agent" {
			lastAssistantIdx = i
		}
	}

	var citations []byte
	if lastAssistantIdx >= 0 && len(res.Citations) > 0 {
		if data, err := json.Marshal(res.Citations); err == nil {
			citations = data
		}
	}

	for i, msg := range messages {
		payload, err := json.Marshal(msg)
		if err != nil {
			l.warnf(ctx, "turns: marshal intermediate message failed: %v", err)
			continue
		}
		row := &modelsai.AgentMessage{
			SessionID:   sess.ID,
			TenantName:  sess.TenantName,
			UserUnionID: sess.UserUnionID,
			Role:        persistedRole[M](msg),
			MessageKind: messaging.APIModeOf[M](),
			Payload:     serializer.NewCrypto(payload),
			// 只有最后一条助手行承载回合终态阶段，其余行（工具行等）显式取 none。
			Phase: models.AgentRunPhaseNone,
		}
		if i == lastAssistantIdx {
			row.Phase = phase
			row.PromptTokens = res.PromptTokens
			row.CompletionTokens = res.CompletionTokens
			row.TotalTokens = res.TotalTokens
			row.ElapsedMs = elapsedMs
			if len(citations) > 0 {
				row.CitationsJSON = serializer.NewCrypto(citations)
			}
		}

		var id uint
		if !synthesized {
			id = sink.idAt(i)
		}
		if id != 0 {
			// 增量落库时助手行写的是 running：终态只需原地改写该行，不再追加新行。
			row.ID = id
			if i == lastAssistantIdx {
				if err := l.deps.Sessions.UpdateNativeMessage(ctx, row); err != nil {
					l.warnf(ctx, "turns: finalize intermediate message failed: %v", err)
				}
			}
			lastMessageID = id
			if i == lastAssistantIdx {
				lastAssistantID = id
			}
			continue
		}

		appended, err := l.deps.Sessions.AppendNativeMessage(ctx, row)
		if err != nil {
			l.warnf(ctx, "turns: append intermediate message failed: %v", err)
			continue
		}
		lastMessageID = appended.ID
		if i == lastAssistantIdx {
			lastAssistantID = appended.ID
		}
	}
	return lastMessageID, lastAssistantID
}

// ensureAnchor 创建锚点 assistant 消息，用于在任何 assistant 消息发出
// 之前就发生中断的情况。
func (l *genericSessionLoop[M]) ensureAnchor(ctx context.Context, sess *modelsai.AgentSession) uint {
	// 锚点不携带原生内容：它只把挂起的交互/运行绑定到一条 assistant 记录上，
	// 因此历史重放会跳过它。
	row := &modelsai.AgentMessage{
		SessionID:   sess.ID,
		TenantName:  sess.TenantName,
		UserUnionID: sess.UserUnionID,
		Role:        models.MessageRoleAssistant,
		MessageKind: messaging.APIModeOf[M](),
		Payload:     serializer.NewCrypto(nil),
		Phase:       models.AgentRunPhaseSuspended,
	}
	appended, err := l.deps.Sessions.AppendNativeMessage(ctx, row)
	if err != nil {
		l.warnf(ctx, "turns: append anchor message failed: %v", err)
		return 0
	}
	return appended.ID
}

// persistInteractions 存储投影产生的审批/问卷/next_steps 卡片，
// 并关联到 assistant 锚点消息。
func (l *genericSessionLoop[M]) persistInteractions(ctx context.Context, sess *modelsai.AgentSession, interactions []contract.Interaction, lastAssistantID, lastMessageID uint) {
	messageID := lastAssistantID
	if messageID == 0 {
		messageID = lastMessageID
	}
	for _, interaction := range interactions {
		payload, err := json.Marshal(interaction.Payload)
		if err != nil {
			l.warnf(ctx, "turns: marshal interaction failed: %v", err)
			continue
		}
		row := &modelsai.AgentInteraction{
			SessionID:   sess.ID,
			TenantName:  sess.TenantName,
			UserUnionID: sess.UserUnionID,
			MessageID:   messageID,
			Kind:        interactionKind(interaction.Kind),
			Status:      interactionStatus(interaction),
			Payload:     serializer.NewCrypto(payload),
		}
		if _, err := l.deps.Sessions.AppendInteraction(ctx, row); err != nil {
			l.warnf(ctx, "turns: append interaction failed: %v", err)
		}
	}
}

// saveSuspendedRun 记录业务挂起状态。权威的恢复状态是 TurnLoop
// 检查点；该记录携带待处理调用、引用、锚点消息和
// 检查点键。
func (l *genericSessionLoop[M]) saveSuspendedRun(ctx context.Context, sess *modelsai.AgentSession, res StreamResult[M], anchorMessageID uint, interruptIDs []string) {
	pending, err := json.Marshal(res.PendingCalls)
	if err != nil {
		l.warnf(ctx, "turns: marshal pending calls failed: %v", err)
		return
	}
	citations, err := json.Marshal(res.Citations)
	if err != nil {
		citations = nil
	}
	// 块水位线取挂起前该助手消息已分配的最大块序号：与检查点同批落库，进程重启后的续跑据此
	// 从原位继续编号（审批 / 问卷块原位回填，而不是重排到末尾）。
	watermark := 0
	if binding, ok := turnBindingFrom(ctx); ok && binding.stream != nil {
		watermark = binding.stream.BlockSeq()
	}
	run := &modelsai.AgentRun{
		TenantName:       sess.TenantName,
		UserUnionID:      sess.UserUnionID,
		SessionID:        sess.ID,
		Status:           models.AgentRunStatusPending,
		Slot:             l.handle.Slot,
		PendingCallsJSON: serializer.NewCrypto(pending),
		CheckpointID:     l.checkpointID,
		BlockWatermark:   watermark,
	}
	if len(citations) > 0 {
		run.CitationsJSON = serializer.NewCrypto(citations)
	}
	run.AnchorMessageID = anchorMessageID
	if err := l.deps.Sessions.SaveAgentRun(ctx, run); err != nil {
		l.warnf(ctx, "turns: save suspended run failed: %v", err)
		return
	}
	if run.ID != 0 && anchorMessageID != 0 {
		if err := l.deps.Sessions.SetAgentRunAnchor(ctx, run.ID, anchorMessageID); err != nil {
			l.warnf(ctx, "turns: set agent run anchor failed: %v", err)
		}
	}
	_ = interruptIDs
}

// selectQueryItem 选出第一个带查询文本的元素作为本轮查询，其余元素按原顺序留待后续轮次。
func selectQueryItem(items []*ChatItem) (*ChatItem, []*ChatItem) {
	var (
		queryItem *ChatItem
		remaining []*ChatItem
	)
	for _, item := range items {
		if item == nil {
			continue
		}
		if queryItem == nil && strings.TrimSpace(item.Query) != "" {
			queryItem = item
			continue
		}
		remaining = append(remaining, item)
	}
	return queryItem, remaining
}

// turnBinding 把一个 ChatItem 与它使用的轮次流（以及之后的知识收集器）
// 关联起来。它通过运行上下文传递。
type turnBinding struct {
	stream    *turnStream
	collector *knowledge.Collector
	resume    bool
	// userMessage 是本轮提问落库后的事实，供 turn.started 替换前端本地回显。
	userMessage *contract.UserMessageSnapshot
}

type turnBindingKey struct{}

func withTurnBinding(ctx context.Context, binding *turnBinding) context.Context {
	return context.WithValue(ctx, turnBindingKey{}, binding)
}

func turnBindingFrom(ctx context.Context) (*turnBinding, bool) {
	binding, ok := ctx.Value(turnBindingKey{}).(*turnBinding)
	return binding, ok && binding != nil
}
