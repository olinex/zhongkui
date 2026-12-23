package turns

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"
	"github.com/google/uuid"

	"zhongkuisec.com/zhongkui/internal/domain/ai/agent"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	sessionstore "zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// 本文件承载会话轮次管理器 Manager 及其全部方法：构造与生命周期、对外查询与订阅、对话轮次的启动、
// 审批与问卷操作的续跑、中止与停止、每会话运行态与检查点维护、交互回退与历史快照渲染。

// sessionCheckpointPrefix 是 TurnLoop 使用的检查点键前缀。完整键为
// "session:<id>"。
const sessionCheckpointPrefix = "session:"

// reopenCheckpointPrefix 是补偿重开挂起现场使用的检查点键前缀。完整键为
// "reopen:<UUID>"：重开时把来源现场另存为新键，使续跑覆盖的是副本而不是原键。
const reopenCheckpointPrefix = "reopen:"

// Manager 为每个会话持有一个活跃的 TurnLoop，并管理内存中的实时领域事件
// 缓冲区。
type Manager struct {
	// deps 是装配依赖集合。
	deps Deps

	// ctx 是脱离请求取消的管理器上下文。
	ctx context.Context
	// cancel 取消管理器上下文。
	cancel context.CancelFunc

	// mu 保护 states 与 closed。
	mu sync.Mutex
	// states 是每会话的生命周期与缓冲区状态。
	states map[uint]*sessionState
	// closed 表示管理器已关闭。
	closed bool

	// idleMu 保护 idleTimers。
	idleMu sync.Mutex
	// idleTimers 是「订阅者归零」后等待宽限期的中止计时器，按轮次流索引。
	idleTimers map[*turnStream]*time.Timer
}

// New 构建会话轮次管理器。
func New(ctx context.Context, deps Deps) (*Manager, error) {
	if deps.Sessions == nil {
		return nil, errors.New("turns: nil session store")
	}
	// 启动期校验动作常量集合与续跑目标映射覆盖一致：新增动作漏补映射在此失败，而不是运行期返回 400。
	if err := validateActionRegistry(); err != nil {
		return nil, errors.WithStack(err)
	}
	mctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	m := &Manager{
		deps:       deps,
		ctx:        mctx,
		cancel:     cancel,
		states:     make(map[uint]*sessionState),
		idleTimers: make(map[*turnStream]*time.Timer),
	}
	// 启动收敛：本进程还没有任何在途回合，持久层里仍为 running 的助手行必然是上一次进程生命周期里
	// 中断的回合（运行期中间消息以 running 增量落库）。收敛失败不阻断启动：状态推导同样把残留
	// running 视为未收敛，界面与模型历史仍按「上一次回答已中断」呈现。
	if converged, err := deps.Sessions.ConvergeInterruptedMessages(mctx); err != nil {
		if deps.Logger != nil {
			deps.Logger.Ctx(mctx).Warnf("turns: converge interrupted messages failed: %v", err)
		}
	} else if converged > 0 && deps.Logger != nil {
		deps.Logger.Ctx(mctx).Infof("turns: converged %d interrupted assistant message(s) to failed", converged)
	}
	return m, nil
}

func (m *Manager) runtime() *agent.Executor {
	if m.deps.Agents == nil {
		return nil
	}
	return m.deps.Agents()
}

func (m *Manager) checkpointStore() adk.CheckPointStore {
	if m.deps.Checkpoints != nil {
		return m.deps.Checkpoints
	}
	if rt := m.runtime(); rt != nil {
		return rt.Checkpoints()
	}
	return nil
}

func (m *Manager) ensureOpen() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrManagerClosed
	}
	return nil
}

func (m *Manager) stateFor(sessionID uint) *sessionState {
	m.mu.Lock()
	defer m.mu.Unlock()
	state, ok := m.states[sessionID]
	if !ok {
		state = &sessionState{}
		m.states[sessionID] = state
	}
	return state
}

func (m *Manager) peekState(sessionID uint) *sessionState {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.states[sessionID]
}

// liveStream 返回会话当前仍在途的轮次流；无在途轮次或流已收敛时返回 nil。历史重建据此区分
// 「末条提问正在本进程生成」与「末条提问在上一次进程生命周期里中断」。
func (m *Manager) liveStream(sessionID uint) *turnStream {
	state := m.peekState(sessionID)
	if state == nil {
		return nil
	}
	current := state.currentStream()
	if current == nil || current.Closed() {
		return nil
	}
	return current
}

func sessionCheckpointID(sessionID uint) string {
	return fmt.Sprintf("%s%d", sessionCheckpointPrefix, sessionID)
}

// Events 返回给定索引之后的当前轮次缓冲区重放内容以及一个实时订阅。无在途回合时返回一条
// run.idle 控制事件后即关闭的流，由视图层以 200 + SSE 下发，客户端据此区分「空闲」与「刚结束」。
func (m *Manager) Events(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, tenantName string, after int) (*Stream, error) {
	if _, err := m.deps.Sessions.GetSession(ctx, sessionID, tenantName, userUnionID); err != nil {
		return nil, errors.WithStack(err)
	}
	state := m.peekState(sessionID)
	if state == nil {
		return idleStream(ctx, m, sessionID, tenantName, userUnionID), nil
	}
	stream := state.currentStream()
	if stream == nil || stream.Closed() {
		// 已收敛的轮次不再回放其缓冲：以 run.idle 告知客户端当前空闲，持久历史仍以 /render 为准。
		return idleStream(ctx, m, sessionID, tenantName, userUnionID), nil
	}
	first, next := stream.Range()
	if after < first-1 || after > next-1 {
		// 游标已超出环形缓冲区（或来自上一轮运行）：要求客户端重新 /render。
		recordReplayMiss()
		return &Stream{
			SessionID: sessionID,
			Events:    closedEvents(),
			Close:     func() {},
			Resume:    &ResumeInfo{RunID: stream.RunID(), FromSeq: after, Reset: "gap"},
		}, nil
	}
	replay, live, cancel := stream.Subscribe(after)
	if len(replay) > 0 {
		recordReplayHit()
	}
	return &Stream{
		SessionID: sessionID,
		Replay:    replay,
		Events:    live,
		Close:     cancel,
		Resume:    &ResumeInfo{RunID: stream.RunID(), FromSeq: after},
	}, nil
}

// State 返回会话推导出的生命周期状态。
func (m *Manager) State(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, tenantName string) (State, error) {
	sess, err := m.deps.Sessions.GetSession(ctx, sessionID, tenantName, userUnionID)
	if err != nil {
		return State{}, errors.WithStack(err)
	}
	pending, err := m.deps.Sessions.GetPendingInterrupt(ctx, sess.ID, sess.UserUnionID)
	if err != nil {
		pending = ""
	}
	ids := splitInterruptIDs(pending)

	userTurns := 0
	if count, err := m.deps.Sessions.CountUserTurns(ctx, sess.ID, sess.TenantName, sess.UserUnionID); err == nil {
		userTurns = count
	}

	running := false
	lastErr := ""
	runID := ""
	if state := m.peekState(sess.ID); state != nil {
		running, lastErr = state.snapshot()
		// 在途轮次的运行标识：刷新 / 重开抽屉后前端据此订阅 /events?after= 续播；已收敛的流不再暴露。
		if running {
			if current := state.currentStream(); current != nil && !current.Closed() {
				runID = current.RunID()
			}
		}
	}

	// 无在途回合时，收敛事实必须从持久层读取：进程重启后内存里的 running / lastErr 已丢失，
	// 若只看内存，最近一条停在用户提问、或已落库为 failed 的助手消息都会被误判为成功。
	// 未收敛形态：末条消息仍是用户提问（回合没有任何助手产出），或最近一条助手消息没有终局阶段
	// （none / running / suspended——运行期中间消息以 running 增量落库，重启后残留 running 即中断）。
	var unconverged bool
	lastPhase := models.AgentRunPhaseNone
	if !running {
		if role, phase, tailErr := m.deps.Sessions.ConversationTail(ctx, sess.ID, sess.TenantName, sess.UserUnionID); tailErr == nil {
			lastPhase = phase
			unconverged = role == models.MessageRoleUser ||
				phase == models.AgentRunPhaseNone ||
				phase == models.AgentRunPhaseRunning ||
				phase == models.AgentRunPhaseSuspended
		}
	}

	return State{
		Running:             running,
		RunID:               runID,
		Interrupted:         len(ids) > 0,
		PendingInterruptIDs: ids,
		UserTurns:           userTurns,
		LastErr:             lastErr,
		Unconverged:         unconverged,
		LastAssistantPhase:  lastPhase,
	}, nil
}

// Shutdown 停止全部会话循环并释放管理器。
func (m *Manager) Shutdown(ctx context.Context) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	states := make([]*sessionState, 0, len(m.states))
	for _, state := range m.states {
		states = append(states, state)
	}
	m.mu.Unlock()

	m.cancelAllIdleAborts()
	for _, state := range states {
		state.turnMu.Lock()
		loop := state.takeLoop()
		stream := state.currentStream()
		state.setRunning(false)
		state.turnMu.Unlock()
		if loop != nil {
			loop.Abort()
		}
		if stream != nil {
			stream.Close()
		}
	}
	m.cancel()
}

func closedEvents() <-chan *contract.Event {
	ch := make(chan *contract.Event)
	close(ch)
	return ch
}

// idleStream 构造只含一条 run.idle 的流：无在途运行时客户端据此确认当前空闲并结束订阅，
// 不必再补一次 /render。阶段取会话最近一条助手消息的终态，使「刚结束」与「从未运行」可区分。
func idleStream(ctx context.Context, m *Manager, sessionID uint, tenantName string, userUnionID serializer.HexUUID) *Stream {
	phase := models.AgentRunPhaseNone
	if _, tailPhase, err := m.deps.Sessions.ConversationTail(ctx, sessionID, tenantName, userUnionID); err == nil {
		phase = tailPhase
	}
	emitter := NewSnapshotEmitter(sessionID)
	event := emitter.Next(contract.EventTypeRunIdle, contract.RunIdlePayload{Phase: phase})
	ch := make(chan *contract.Event, 1)
	ch <- &event
	close(ch)
	return &Stream{SessionID: sessionID, Events: ch, Close: func() {}}
}

// bindIdleAbort 给轮次流安装「最后一名订阅者退订后宽限中止」的计时器。grace 由调用方
// 经 idleGrace 解析，<=0 表示关闭自动取消，不安装任何回调。
func (m *Manager) bindIdleAbort(sess *modelsai.AgentSession, stream *turnStream, grace time.Duration) {
	if sess == nil || stream == nil || grace <= 0 {
		return
	}
	stream.setSubscriberHooks(
		func() {
			if !stream.Closed() {
				m.scheduleIdleAbort(sess, stream, grace)
			}
		},
		func() { m.cancelIdleAbort(stream) },
	)
}

// idleGrace 解析退订宽限时长：取 agent.runDetachGraceSeconds，<=0 表示关闭自动取消。
func (m *Manager) idleGrace() time.Duration {
	if m.deps.Params == nil {
		return 0
	}
	seconds := m.deps.Params.Get().Agent.RunDetachGraceSeconds
	if seconds <= 0 {
		return 0
	}
	return time.Duration(seconds) * time.Second
}

func (m *Manager) scheduleIdleAbort(sess *modelsai.AgentSession, stream *turnStream, grace time.Duration) {
	m.idleMu.Lock()
	if existing := m.idleTimers[stream]; existing != nil {
		existing.Stop()
	}
	m.idleTimers[stream] = time.AfterFunc(grace, func() {
		m.idleMu.Lock()
		delete(m.idleTimers, stream)
		m.idleMu.Unlock()
		m.abortIdleStream(sess, stream)
	})
	m.idleMu.Unlock()
}

func (m *Manager) cancelIdleAbort(stream *turnStream) {
	m.idleMu.Lock()
	if timer := m.idleTimers[stream]; timer != nil {
		timer.Stop()
		delete(m.idleTimers, stream)
	}
	m.idleMu.Unlock()
}

func (m *Manager) cancelAllIdleAborts() {
	m.idleMu.Lock()
	for stream, timer := range m.idleTimers {
		timer.Stop()
		delete(m.idleTimers, stream)
	}
	m.idleMu.Unlock()
}

// abortIdleStream 在宽限期到期后中止指定轮次：必须在会话 turnMu 内再次确认该流仍是当前
// running 轮次，并通过 TryBeginAbort 原子拒绝新订阅，避免误杀已经续订或已被新轮次替换的运行。
func (m *Manager) abortIdleStream(sess *modelsai.AgentSession, stream *turnStream) {
	m.mu.Lock()
	closed := m.closed
	m.mu.Unlock()
	if closed || stream.Closed() {
		return
	}
	if err := m.abortSession(m.ctx, sess, stream); err != nil && m.deps.Logger != nil {
		m.deps.Logger.Ctx(m.ctx).Warnf("turns: auto abort idle run failed (session=%d): %v", sess.ID, err)
		return
	}
	if stream.Closed() && m.deps.Logger != nil {
		m.deps.Logger.Ctx(m.ctx).Infof("turns: auto aborted idle run (session=%d, run=%s)", sess.ID, stream.RunID())
	}
}

// Abort 立即停止活跃循环，并用一张 cancelled 卡片关闭
// 轮次流。
func (m *Manager) Abort(ctx context.Context, sessionID uint, userUnionID serializer.HexUUID, tenantName string) error {
	sess, err := m.deps.Sessions.GetSession(ctx, sessionID, tenantName, userUnionID)
	if err != nil {
		return errors.WithStack(err)
	}
	return m.abortSession(ctx, sess, nil)
}

// abortSession 是 Abort 的内部实现。only 非空时只中止该轮次流：在会话 turnMu 内确认它仍是
// 当前 running 轮次，并用 TryBeginAbort 原子拒绝新订阅，避免宽限计时器误杀已经续订、已被
// 新轮次替换或已经收敛的运行。
func (m *Manager) abortSession(ctx context.Context, sess *modelsai.AgentSession, only *turnStream) error {
	state := m.peekState(sess.ID)
	if state == nil {
		if only != nil {
			return nil
		}
		// 等待中中止：先为待处理审批留底图现场快照，再作废现场。
		m.snapshotRedoCheckpoint(ctx, sess, sessionCheckpointID(sess.ID), 0)
		if err := m.deps.Sessions.AbortPendingRun(ctx, sess.ID, sess.UserUnionID); err != nil && m.deps.Logger != nil {
			m.deps.Logger.Ctx(ctx).Warnf("turns: abort pending run failed: %v", err)
		}
		if err := m.deps.Sessions.SetPendingInterrupt(ctx, sess.ID, sess.UserUnionID, ""); err != nil && m.deps.Logger != nil {
			m.deps.Logger.Ctx(ctx).Warnf("turns: clear pending interrupt failed: %v", err)
		}
		m.cancelPendingInteractions(ctx, sess)
		m.deleteCheckpoint(ctx, sessionCheckpointID(sess.ID))
		return nil
	}

	state.turnMu.Lock()
	defer state.turnMu.Unlock()
	if only != nil {
		if state.currentStream() != only || !only.TryBeginAbort() {
			return nil
		}
	}
	state.takeSuspended()

	loop := state.takeLoop()
	if loop != nil {
		loop.Abort()
		// 等待循环持久化其部分轮次，然后再清除待处理状态并删除
		// 检查点。
		loop.Wait()
	}
	stream := state.currentStream()
	if stream != nil {
		stream.CloseNotice("cancelled", "the turn was aborted")
	}
	state.setRunning(false)
	state.mu.Lock()
	state.lastErr = ""
	state.mu.Unlock()

	// 等待中中止：先为待处理审批留底图现场快照，再作废现场。
	m.snapshotRedoCheckpoint(ctx, sess, sessionCheckpointID(sess.ID), 0)
	if err := m.deps.Sessions.AbortPendingRun(ctx, sess.ID, sess.UserUnionID); err != nil && m.deps.Logger != nil {
		m.deps.Logger.Ctx(ctx).Warnf("turns: abort pending run failed: %v", err)
	}
	if err := m.deps.Sessions.SetPendingInterrupt(ctx, sess.ID, sess.UserUnionID, ""); err != nil {
		return errors.WithStack(err)
	}
	m.cancelPendingInteractions(ctx, sess)
	m.deleteCheckpoint(ctx, sessionCheckpointID(sess.ID))
	return nil
}

// StopSession 停止并遗忘会话的循环。它会在删除会话记录
// 之前被调用。
func (m *Manager) StopSession(ctx context.Context, sessionID uint) error {
	m.mu.Lock()
	state := m.states[sessionID]
	delete(m.states, sessionID)
	m.mu.Unlock()
	if state == nil {
		return nil
	}

	state.turnMu.Lock()
	loop := state.takeLoop()
	stream := state.currentStream()
	state.setRunning(false)
	state.turnMu.Unlock()

	if loop != nil {
		loop.Abort()
		done := make(chan struct{})
		go func() {
			loop.Wait()
			close(done)
		}()
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		case <-ctx.Done():
		}
	}
	if stream != nil {
		m.cancelIdleAbort(stream)
		stream.Close()
	}
	return nil
}

// Action 通过审批/问卷操作恢复一个挂起的运行。
func (m *Manager) Action(ctx context.Context, in ActionInput) (*Stream, error) {
	if err := m.validateAction(in); err != nil {
		return nil, err
	}
	turn, err := m.claimActionTurn(ctx, in)
	if err != nil {
		return nil, err
	}
	stream, err := m.startResumedTurn(ctx, turn)
	if err != nil {
		return nil, err
	}
	return m.streamFor(stream), nil
}

// validateAction 做操作请求的前置检查：管理器可用、会话 ID 齐备、负载合法且不是下一步发送。
func (m *Manager) validateAction(in ActionInput) error {
	if err := m.ensureOpen(); err != nil {
		return errors.WithStack(err)
	}
	if in.SessionID == 0 {
		return errors.New("turns: session id is required")
	}
	if err := contract.ValidateActionRequest(in.Action); err != nil {
		return errors.WithStack(err)
	}
	// /action 只接受审批与问卷提交；下一步发送（chat.send）统一走 /chat。
	if in.Action.Action == models.AgentActionChatSend {
		return contract.ErrInvalidAction
	}
	return nil
}

// claimActionTurn 认领挂起现场并把操作负载映射为续跑元素：认领后先清空持久化的待处理中断，
// 为即将被覆盖的现场留底图现场快照，再把审批 / 问卷操作映射为恢复目标并解析档位。
func (m *Manager) claimActionTurn(ctx context.Context, in ActionInput) (*resumedTurn, error) {
	sess, err := m.deps.Sessions.GetSession(ctx, in.SessionID, in.TenantName, in.UserUnionID)
	if err != nil {
		return nil, errors.WithStack(err)
	}

	rt := m.runtime()
	if rt == nil {
		return nil, errors.New("turns: agent runtime is not configured")
	}
	run, err := m.deps.Sessions.ClaimAgentRun(ctx, sess.ID, sess.TenantName, sess.UserUnionID)
	// 挂起现场已被消费（并发续跑已认领、或调用方手动认领过）：补偿重开一条 pending 现场后重新认领，
	// 使仍待处理的审批 / 问卷交互可以继续续跑。重开失败时保持原错误，按「无挂起现场」返回业务码 1300。
	if errors.Is(err, contract.ErrAgentRunConsumed) {
		if _, reopenErr := m.reopenConsumedRun(ctx, sess); reopenErr != nil {
			if m.deps.Logger != nil {
				m.deps.Logger.Ctx(ctx).Warnf("turns: reopen consumed run for session %d failed: %v", sess.ID, reopenErr)
			}
		} else {
			run, err = m.deps.Sessions.ClaimAgentRun(ctx, sess.ID, sess.TenantName, sess.UserUnionID)
		}
	}
	if err != nil {
		if errors.Is(err, contract.ErrAgentRunNotFound) || errors.Is(err, contract.ErrAgentRunConsumed) {
			return nil, ErrNoPendingRun
		}
		return nil, errors.WithStack(err)
	}
	// 挂起现场已被本次动作认领，会话随即离开「等待授权」：先清空持久化的 pending 中断 ID。
	// 续跑若再次挂起会由 loop 重新写入；而续跑若在事件投影前就结束（如 GenResume / PrepareAgent
	// 失败、动作目标无法映射），没有这步清空会让状态接口一直据残留 ID 推导为 waiting，
	// 前端输入区便永久停在「等待授权」，停止按钮也一直可点。
	if err := m.deps.Sessions.SetPendingInterrupt(ctx, sess.ID, sess.UserUnionID, ""); err != nil {
		if m.deps.Logger != nil {
			m.deps.Logger.Ctx(ctx).Warnf("turns: clear pending interrupt after action claim failed: %v", err)
		}
	}
	if run.CheckpointID == "" {
		return nil, ErrCheckpointMissing
	}
	if err := m.waitCheckpoint(ctx, run.CheckpointID); err != nil {
		return nil, errors.WithStack(err)
	}
	// 续跑会覆盖同一检查点键：先为本次待处理审批留底图现场快照，供用户决策后「重新审批」回退。
	m.snapshotRedoCheckpoint(ctx, sess, run.CheckpointID, run.AnchorMessageID)

	pending := decodePendingCalls(run)
	targets, err := mapActionTargets(in.Action, pending)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if err := m.resolvePendingInteractions(ctx, sess, in.Action); err != nil {
		if m.deps.Logger != nil {
			m.deps.Logger.Ctx(ctx).Warnf("turns: mark pending interactions resolved failed: %v", err)
		}
	}
	slot, err := m.effectiveSlot(run.Slot, sess.TargetModel)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	kind, ok := rt.Kind(slot)
	if !ok {
		return nil, errors.Newf("turns: slot %q has no configured agent", slot)
	}

	return &resumedTurn{
		sess:    sess,
		slot:    slot,
		kind:    kind,
		run:     run,
		request: in.Action,
		item: ChatItem{
			UserUnionID: sess.UserUnionID,
			TenantName:  sess.TenantName,
			Slot:        slot,
			InterruptID: actionInterruptID(in.Action, pending),
			Action: &TurnAction{
				Kind:    in.Action.Action,
				Targets: targets,
			},
		},
	}, nil
}

// reopenConsumedRun 为「已消费」的挂起现场补偿重开一条 pending 现场，使仍待处理的审批 / 问卷交互
// 可以被 /action 续跑：以该会话最新一条已消费现场为模板，取锚点消息上仍待处理的第一条审批 / 问卷
// 交互，优先复用其回退快照（缺失时回退到模板现场自身的检查点键），把图现场复制到新键
// "reopen:<UUID>" 后插入重开行（reopened_from_id 记录模板行）。原检查点键与原行一律不改动：原行
// 保持 consumed，重开行只做续跑入口。任一前置事实缺失（无已消费现场、无锚点、无待处理交互、
// 快照与模板检查点都缺失）返回 ErrRedoUnavailable；新键写入后落库失败时删除该键补偿，避免留下
// 孤儿检查点。并发重开已由另一方建成 pending 现场时沿用该行（不使用本次新键），新键一并删除。
func (m *Manager) reopenConsumedRun(ctx context.Context, sess *modelsai.AgentSession) (*modelsai.AgentRun, error) {
	source, err := m.deps.Sessions.LatestConsumedRun(ctx, sess.ID, sess.TenantName, sess.UserUnionID)
	if err != nil {
		if errors.Is(err, contract.ErrAgentRunNotFound) {
			return nil, ErrRedoUnavailable
		}
		return nil, errors.WithStack(err)
	}
	if source.AnchorMessageID == 0 {
		return nil, ErrRedoUnavailable
	}
	store := m.checkpointStore()
	if store == nil {
		return nil, ErrRedoUnavailable
	}
	rows, err := m.deps.Sessions.ListInteractionsByAnchors(ctx, sess.ID, sess.UserUnionID, []uint{source.AnchorMessageID}, false)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	var target *modelsai.AgentInteraction
	for _, row := range rows {
		if row == nil || row.Status != models.InteractionStatusPending {
			continue
		}
		if row.Kind != models.InteractionKindApproval && row.Kind != models.InteractionKindQuestionnaire {
			continue
		}
		target = row
		break
	}
	if target == nil {
		return nil, ErrRedoUnavailable
	}
	data, ok, err := store.Get(ctx, sessionstore.RedoCheckpointID(sess.ID, target.ID))
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if !ok {
		if source.CheckpointID == "" {
			return nil, ErrRedoUnavailable
		}
		data, ok, err = store.Get(ctx, source.CheckpointID)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		if !ok {
			return nil, ErrRedoUnavailable
		}
	}
	// 复制字节后写入新键：续跑会覆盖自己的检查点键，副本保证原键（回退快照与模板现场）字节不变。
	key := reopenCheckpointPrefix + uuid.NewString()
	if err := store.Set(ctx, key, append([]byte(nil), data...)); err != nil {
		return nil, errors.WithStack(err)
	}
	calls := decodePendingCalls(source)
	pendingJSON, err := json.Marshal(calls)
	if err != nil {
		m.deleteCheckpoint(ctx, key)
		return nil, errors.WithStack(err)
	}
	run, err := m.deps.Sessions.ReopenRun(ctx, source, key, pendingJSON, strings.Join(interruptIDsOfCalls(calls), ","))
	if err != nil {
		m.deleteCheckpoint(ctx, key)
		return nil, errors.WithStack(err)
	}
	// 并发重开的另一方已建成 pending 现场时，ReopenRun 直接沿用该行而不使用本次新键：此时新键无人引用，
	// 必须删除，否则留下孤儿检查点（续跑不会覆盖、清理也不会触及它）。
	if run.CheckpointID != key {
		m.deleteCheckpoint(ctx, key)
		if m.deps.Logger != nil {
			m.deps.Logger.Ctx(ctx).Infof("turns: reused the pending run %d of session %d, discarded the redundant reopened checkpoint", run.ID, sess.ID)
		}
		return run, nil
	}
	if m.deps.Logger != nil {
		m.deps.Logger.Ctx(ctx).Infof("turns: reopened consumed run %d as run %d for session %d", source.ID, run.ID, sess.ID)
	}
	return run, nil
}

// interruptIDsOfCalls 返回调用清单中非空的根中断 ID（去重、保持原序），拼成会话的挂起中断 ID 串。
func interruptIDsOfCalls(calls []contract.PendingCall) []string {
	ids := make([]string, 0, len(calls))
	seen := make(map[string]struct{}, len(calls))
	for _, call := range calls {
		if call.InterruptID == "" {
			continue
		}
		if _, ok := seen[call.InterruptID]; ok {
			continue
		}
		seen[call.InterruptID] = struct{}{}
		ids = append(ids, call.InterruptID)
	}
	return ids
}

// startResumedTurn 在会话 turnMu 内退役旧循环、承接挂起轮次的流状态，并装配续跑循环把操作
// 项推入其中。
func (m *Manager) startResumedTurn(ctx context.Context, turn *resumedTurn) (*turnStream, error) {
	state := m.stateFor(turn.sess.ID)
	state.turnMu.Lock()
	defer state.turnMu.Unlock()

	// 在安装新轮次之前退役旧循环：其退出回调不得把新轮次的流
	// 误认为自己的流。
	if loop := state.takeLoop(); loop != nil {
		loop.Abort()
		loop.Wait()
	}
	// 退役旧循环后，挂起的检查点必须仍然存在。
	if err := m.waitCheckpoint(ctx, turn.run.CheckpointID); err != nil {
		state.setRunning(false)
		return nil, errors.WithStack(err)
	}

	stream := m.resumeTurnStream(ctx, state, turn)
	loop, err := m.buildLoop(ctx, turn.sess, turn.slot, turn.kind, turn.run.CheckpointID, decodeCitations(turn.run))
	if err != nil {
		stream.Close()
		state.setRunning(false)
		return nil, errors.WithStack(err)
	}
	state.installLoop(loop, turn.slot, stream)
	if err := loop.Action(ctx, turn.item, stream); err != nil {
		state.clearLoop(loop)
		state.setRunning(false)
		stream.Close()
		return nil, errors.WithStack(err)
	}
	m.watchLoop(state, loop)
	return stream, nil
}

// resumeTurnStream 建立续跑的轮次流：承接挂起轮次的块序号与工具调用定位，并把上一轮次流标记为
// 被抢占。内存现场缺失（进程重启）时按运行记录里的块水位线与持久化待处理交互重建原位更新。
// 调用方必须已持有会话的 turnMu。
func (m *Manager) resumeTurnStream(ctx context.Context, state *sessionState, turn *resumedTurn) *turnStream {
	previous := state.currentStream()
	suspended := state.takeSuspended()
	if previous == nil {
		previous = suspended
	}
	stream := newTurnStream(defaultBufferCapacity, turn.sess.ID, uuid.NewString())
	m.bindIdleAbort(turn.sess, stream, m.idleGrace())
	if previous != nil {
		// 续跑承接挂起轮次的块序号与工具调用定位：审批 / 问卷块原位更新，后续内容
		// 与挂起前同属一条助手消息。
		stream.ResumeFrom(previous, buildResumeUpdates(previous.PendingBlocks(), turn.request), sortedKeys(turn.item.Action.Targets))
	} else {
		// 冷续跑：内存里的挂起块已随进程重启丢失，按块水位线把持久化的待处理交互重建为
		// 同序号的原位更新，续跑从水位线之后继续编号。
		blocks := m.coldResumeBlocks(ctx, turn.sess, turn.run, turn.request)
		updates := buildResumeUpdates(blocks, turn.request)
		stream.ResumeFrom(nil, updates, sortedKeys(turn.item.Action.Targets))
		stream.NoteBlockSeq(turn.run.BlockWatermark)
	}
	if prev := state.beginTurn(stream, turn.slot); prev != nil {
		m.cancelIdleAbort(prev)
		prev.ClosePreempted(stream.RunID())
	} else if previous != nil {
		m.cancelIdleAbort(previous)
		previous.ClosePreempted(stream.RunID())
	}
	stream.SetMessageID(turn.run.AnchorMessageID)
	return stream
}

// coldResumeBlocks 在内存现场缺失（进程重启）时按块水位线重建续跑要原位更新的交互块：挂起时该助手
// 消息的块序号止于 run.BlockWatermark，待处理交互块即其末尾若干块，故按待处理交互数量回推各自的
// 块序号，使续跑在原位回填而不是把卡片重排到消息末尾。待处理交互可能在认领现场时已被标记为
// 已作答，故同时接受「本次操作正要解决」的交互。无水位线或无匹配交互时返回 nil。
func (m *Manager) coldResumeBlocks(ctx context.Context, sess *modelsai.AgentSession, run *modelsai.AgentRun, request contract.ActionRequest) []resumeBlock {
	if sess == nil || run == nil || run.BlockWatermark <= 0 || run.AnchorMessageID == 0 {
		return nil
	}
	rows, err := m.deps.Sessions.ListInteractions(ctx, sess.ID, sess.UserUnionID)
	if err != nil {
		if m.deps.Logger != nil {
			m.deps.Logger.Ctx(ctx).Warnf("turns: list pending interactions for cold resume failed: %v", err)
		}
		return nil
	}
	blocks := make([]resumeBlock, 0, 2)
	for _, row := range rows {
		if row == nil || row.MessageID != run.AnchorMessageID {
			continue
		}
		if !coldResumeInteraction(row, request) {
			continue
		}
		interaction, ok := decodeInteraction(row)
		if !ok {
			continue
		}
		switch interaction.Kind {
		case contract.InteractionApproval:
			if payload, ok := approvalBlockFromInteraction(interaction); ok {
				blocks = append(blocks, resumeBlock{
					Substate: contract.InteractionSubstateApproval,
					Kind:     contract.BlockKindApproval,
					Payload:  payload,
				})
			}
		case contract.InteractionQuestionnaire:
			if payload, ok := questionnaireBlockFromInteraction(interaction); ok {
				blocks = append(blocks, resumeBlock{
					Substate: contract.InteractionSubstateAnswer,
					Kind:     contract.BlockKindQuestionnaire,
					Payload:  payload,
				})
			}
		}
	}
	if len(blocks) == 0 {
		return nil
	}
	// 交互块是挂起前最后创建的块，水位线即其中最晚一块的序号。
	start := run.BlockWatermark - len(blocks) + 1
	if start < 1 {
		start = 1
	}
	for i := range blocks {
		blocks[i].Seq = start + i
	}
	return blocks
}

// coldResumeInteraction 判断一条交互是否属于本次冷续跑要原位更新的挂起块：仍待处理，或正是本次
// 操作要解决的问题（认领现场时已被标记为已作答 / 已取消）。
func coldResumeInteraction(row *modelsai.AgentInteraction, request contract.ActionRequest) bool {
	if row.Status == models.InteractionStatusPending {
		return true
	}
	_, _, ok := updatedInteractionPayload(row, request)
	return ok
}

// cancelPendingInteractions 在轮次被放弃或中止时使待处理卡片失效
// （被抢占的运行只会由新的 chat/abort 显式中止）。
func (m *Manager) cancelPendingInteractions(ctx context.Context, sess *modelsai.AgentSession) {
	rows, err := m.deps.Sessions.ListInteractions(ctx, sess.ID, sess.UserUnionID)
	if err != nil {
		return
	}
	for _, row := range rows {
		if row == nil || row.Status != models.InteractionStatusPending {
			continue
		}
		if err := m.deps.Sessions.UpdateInteractionStatus(ctx, row.ID, sess.UserUnionID, models.InteractionStatusCancelled, nil); err != nil && m.deps.Logger != nil {
			m.deps.Logger.Ctx(ctx).Warnf("turns: cancel pending interaction %d failed: %v", row.ID, err)
		}
	}
}

// resolvePendingInteractions 把匹配的持久交互标记为已作答（或已取消），
// 并为历史回填提交的决定/答案。
func (m *Manager) resolvePendingInteractions(ctx context.Context, sess *modelsai.AgentSession, request contract.ActionRequest) error {
	rows, err := m.deps.Sessions.ListInteractions(ctx, sess.ID, sess.UserUnionID)
	if err != nil {
		return errors.WithStack(err)
	}
	for _, row := range rows {
		if row == nil || row.Status != models.InteractionStatusPending {
			continue
		}
		status, payload, ok := updatedInteractionPayload(row, request)
		if !ok {
			continue
		}
		if err := m.deps.Sessions.UpdateInteractionStatus(ctx, row.ID, sess.UserUnionID, status, payload); err != nil {
			return errors.WithStack(err)
		}
	}
	return nil
}

// effectiveSlot 解析本轮使用的对话档位：显式指定 → 会话记录 → 参数 agent.defaultSlot。
// 参数值为封闭取值（启动期已校验），此处不再判空；Params 未装配（测试）时按 standard 兜底。
func (m *Manager) effectiveSlot(requested, declared models.Slot) (models.Slot, error) {
	fallback := models.SlotStandard
	if m.deps.Params != nil {
		fallback = m.deps.Params.Get().Agent.DefaultSlot
	}
	return models.ResolveSlot(requested, declared, fallback)
}

// Chat 启动一个轮次，当会话循环繁忙时抢占当前轮次。
func (m *Manager) Chat(ctx context.Context, in ChatInput) (*Stream, error) {
	if err := m.validateChat(in); err != nil {
		return nil, err
	}
	sess, err := m.chatSession(ctx, in)
	if err != nil {
		return nil, err
	}
	// 只在本次运行的 context 上携带无人值守上下文：新建与复用循环都经同一个 ctx 启动，
	// 前端聊天传入的 Automation 为空时，工具层按常规交互路径处理。
	ctx = agent.WithAutomation(ctx, in.Automation)
	slot, kind, err := m.resolveChatTarget(sess, in.Slot)
	if err != nil {
		return nil, err
	}
	item, err := newChatItem(in, sess, slot)
	if err != nil {
		return nil, err
	}
	stream, err := m.startChatTurn(ctx, sess, slot, kind, item)
	if err != nil {
		return nil, err
	}
	return m.streamFor(stream), nil
}

// validateChat 做对话请求的前置检查：管理器可用、会话 ID 与会话文本齐备。
func (m *Manager) validateChat(in ChatInput) error {
	if err := m.ensureOpen(); err != nil {
		return errors.WithStack(err)
	}
	if in.SessionID == 0 {
		return errors.New("turns: session id is required")
	}
	if strings.TrimSpace(in.Query) == "" {
		return ErrNoQuery
	}
	return nil
}

// chatSession 加载会话，并把存储错误统一包上调用栈。
func (m *Manager) chatSession(ctx context.Context, in ChatInput) (*modelsai.AgentSession, error) {
	sess, err := m.deps.Sessions.GetSession(ctx, in.SessionID, in.TenantName, in.UserUnionID)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return sess, nil
}

// resolveChatTarget 解析本轮档位与消息形态：运行时空缺、档位未配置 agent 时返回错误。
func (m *Manager) resolveChatTarget(sess *modelsai.AgentSession, requested models.Slot) (models.Slot, llm.APIMode, error) {
	rt := m.runtime()
	if rt == nil {
		return "", "", errors.New("turns: agent runtime is not configured")
	}
	slot, err := m.effectiveSlot(requested, sess.TargetModel)
	if err != nil {
		return "", "", errors.WithStack(err)
	}
	kind, ok := rt.Kind(slot)
	if !ok {
		return "", "", errors.Newf("turns: slot %q has no configured agent", slot)
	}
	return slot, kind, nil
}

// startChatTurn 在会话 turnMu 内启动轮次：同档位且无挂起运行时可复用现有循环，否则退役旧
// 循环、作废挂起现场并装配新循环。
func (m *Manager) startChatTurn(ctx context.Context, sess *modelsai.AgentSession, slot models.Slot, kind llm.APIMode, item ChatItem) (*turnStream, error) {
	state := m.stateFor(sess.ID)
	state.turnMu.Lock()
	defer state.turnMu.Unlock()

	// 新提问会作废挂起现场：丢弃上一轮保留的事件投影状态。
	state.takeSuspended()
	existing, reuse := m.retireChatLoop(ctx, state, sess, slot, kind)

	stream := newTurnStream(defaultBufferCapacity, sess.ID, uuid.NewString())
	m.bindIdleAbort(sess, stream, m.idleGrace())
	if previous := state.beginTurn(stream, slot); previous != nil {
		m.cancelIdleAbort(previous)
		previous.ClosePreempted(stream.RunID())
	}

	if reuse {
		if err := existing.Chat(ctx, item, stream); err == nil {
			return stream, nil
		}
		state.clearLoop(existing)
	}

	loop, err := m.buildLoop(ctx, sess, slot, kind, sessionCheckpointID(sess.ID), nil)
	if err != nil {
		stream.Close()
		state.setRunning(false)
		return nil, errors.WithStack(err)
	}
	state.installLoop(loop, slot, stream)
	if err := loop.Chat(ctx, item, stream); err != nil {
		state.clearLoop(loop)
		state.setRunning(false)
		stream.Close()
		return nil, errors.WithStack(err)
	}
	m.watchLoop(state, loop)
	return stream, nil
}

// retireChatLoop 判断能否复用已有循环，并在不能复用时退役旧循环、作废挂起现场：先为待处理
// 审批留底图现场快照，再放弃挂起运行与其检查点。调用方必须已持有 state.turnMu。
func (m *Manager) retireChatLoop(ctx context.Context, state *sessionState, sess *modelsai.AgentSession, slot models.Slot, kind llm.APIMode) (sessionLoop, bool) {
	pending, pendingErr := m.deps.Sessions.GetPendingInterrupt(ctx, sess.ID, sess.UserUnionID)
	hadPending := pendingErr == nil && pending != ""
	existing, existingSlot := state.loopInfo()
	reuse := existing != nil && existingSlot == slot && existing.Kind() == kind && !hadPending

	if !reuse && existing != nil {
		// 先退役上一个循环，使其清理逻辑无法在检查点被清除后覆盖或
		// 重建它。
		state.clearLoop(existing)
		existing.Abort()
		existing.Wait()
	}
	// 新查询会放弃之前的挂起运行：先在作废前为待处理审批留底图现场快照（供「重新审批」回退），
	// 再放弃现场；其检查点不得被新循环重放。
	if hadPending {
		m.snapshotRedoCheckpoint(ctx, sess, sessionCheckpointID(sess.ID), 0)
		if err := m.deps.Sessions.AbortPendingRun(ctx, sess.ID, sess.UserUnionID); err != nil && m.deps.Logger != nil {
			m.deps.Logger.Ctx(ctx).Warnf("turns: abort pending run before new turn failed: %v", err)
		}
		if err := m.deps.Sessions.SetPendingInterrupt(ctx, sess.ID, sess.UserUnionID, ""); err != nil && m.deps.Logger != nil {
			m.deps.Logger.Ctx(ctx).Warnf("turns: clear pending interrupt before new turn failed: %v", err)
		}
		m.cancelPendingInteractions(ctx, sess)
		m.deleteCheckpoint(ctx, sessionCheckpointID(sess.ID))
	}
	return existing, reuse
}

func (m *Manager) waitCheckpoint(ctx context.Context, checkpointID string) error {
	store := m.checkpointStore()
	if store == nil {
		return ErrCheckpointMissing
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, ok, err := store.Get(ctx, checkpointID)
		if err == nil && ok {
			return nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return errors.Wrapf(ErrCheckpointMissing, "%v", err)
			}
			return ErrCheckpointMissing
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (m *Manager) buildLoop(ctx context.Context, sess *modelsai.AgentSession, slot models.Slot, kind llm.APIMode, checkpointID string, citations []retrieval.RetrievalResult) (sessionLoop, error) {
	rt := m.runtime()
	if rt == nil {
		return nil, errors.New("turns: agent runtime is not configured")
	}
	switch kind {
	case llm.APIModeResponses:
		handle, ok := rt.AgenticHandle(slot)
		if !ok {
			return nil, errors.Newf("turns: responses slot %q has no handle", slot)
		}
		return newGenericSessionLoop[*schema.AgenticMessage](m, handle, sess, checkpointID, citations, ctx), nil
	default:
		handle, ok := rt.ChatHandle(slot)
		if !ok {
			return nil, errors.Newf("turns: chat slot %q has no handle", slot)
		}
		return newGenericSessionLoop[*schema.Message](m, handle, sess, checkpointID, citations, ctx), nil
	}
}

func (m *Manager) streamFor(stream *turnStream) *Stream {
	replay, live, cancel := stream.Subscribe(-1)
	return &Stream{SessionID: stream.sessionID, Replay: replay, Events: live, Close: cancel}
}

// ReopenInteraction 回退到一条已作答 / 已决策的交互（审批或问卷）：删除该交互锚点之后的全部消息与
// 更晚交互，把该交互重置为待处理，并以挂起时的图现场重建挂起现场，使会话重新落「等待审批 / 等待
// 作答」——用户可重新选择，而无需重跑整轮回答。会话运行中（有在途回合）时由调用方守卫拒绝；目标
// 交互仍待处理时幂等。
func (m *Manager) ReopenInteraction(ctx context.Context, in ReopenInteractionInput) error {
	if err := m.ensureOpen(); err != nil {
		return errors.WithStack(err)
	}
	if in.SessionID == 0 {
		return errors.New("turns: session id is required")
	}
	sess, err := m.deps.Sessions.GetSession(ctx, in.SessionID, in.TenantName, in.UserUnionID)
	if err != nil {
		return errors.WithStack(err)
	}
	target, calls, payloadJSON, err := m.findInteractionTarget(ctx, sess, in.CallIDs, in.InterruptIDs)
	if err != nil {
		return errors.WithStack(err)
	}
	if target.Status == models.InteractionStatusPending {
		return nil
	}
	store := m.checkpointStore()
	if store == nil {
		return ErrRedoUnavailable
	}
	// 快照缺失（旧数据 / 进程重启前未留底 / 已随更晚交互清理）时无法恢复挂起时的图现场。
	data, ok, err := store.Get(ctx, sessionstore.RedoCheckpointID(sess.ID, target.ID))
	if err != nil || !ok {
		return ErrRedoUnavailable
	}
	// 沿用原回合使用的档位：挂起现场（含已消费行）记录着该次运行实际使用的 slot，避免回退后
	// 静默切换模型。
	requested := models.Slot("")
	if run, runErr := m.deps.Sessions.LatestRunByAnchor(ctx, sess.ID, sess.UserUnionID, target.MessageID); runErr == nil && run != nil {
		requested = run.Slot
	}
	slot, err := m.effectiveSlot(requested, sess.TargetModel)
	if err != nil {
		return errors.WithStack(err)
	}

	state := m.stateFor(sess.ID)
	state.turnMu.Lock()
	defer state.turnMu.Unlock()
	// 回退后本会话不应再有在途回合：先退役内存循环，避免其继续写回即将被删除的回合。
	if loop := state.takeLoop(); loop != nil {
		loop.Abort()
		loop.Wait()
	}
	// 先把挂起时的图现场写回会话检查点键：回退后状态即为等待输入，用户随即提交时续跑必须
	// 能读到该现场。写失败则不落库，避免出现「等待输入但无现场」的空档。
	previous, hadPrevious, getErr := store.Get(ctx, sessionCheckpointID(sess.ID))
	if getErr != nil {
		return errors.WithStack(getErr)
	}
	if err := store.Set(ctx, sessionCheckpointID(sess.ID), data); err != nil {
		return errors.WithStack(err)
	}
	rewind := sessionstore.InteractionRewind{
		Calls:        calls,
		PayloadJSON:  payloadJSON,
		Slot:         slot,
		CheckpointID: sessionCheckpointID(sess.ID),
	}
	if err := m.deps.Sessions.RewindToInteraction(ctx, sess.ID, sess.UserUnionID, target.ID, rewind); err != nil {
		// 落库失败即撤销刚写回的现场，避免留下「有现场却无挂起运行」的孤儿检查点。
		if hadPrevious {
			if restoreErr := store.Set(ctx, sessionCheckpointID(sess.ID), previous); restoreErr != nil && m.deps.Logger != nil {
				m.deps.Logger.Ctx(ctx).Warnf("turns: restore checkpoint after rewind failure failed: %v", restoreErr)
			}
		} else {
			m.deleteCheckpoint(ctx, sessionCheckpointID(sess.ID))
		}
		if errors.Is(err, contract.ErrInteractionRewindUnavailable) ||
			errors.Is(err, contract.ErrInteractionNotFound) ||
			errors.Is(err, contract.ErrMessageNotFound) {
			return ErrRedoUnavailable
		}
		return errors.WithStack(err)
	}
	state.setRunning(false)
	return nil
}

// findInteractionTarget 定位回退目标并给出重建现场所需的调用清单与重置后的交互载荷：
//   - 审批：按卡片上的调用 ID 定位（调用 ID 随卡片初版即下发，含已决策卡片），载荷保留调用清单、
//     清空决策；
//   - 问卷：按卡片上的根中断 ID 定位（已作答卡片不再渲染提交按钮，中断 ID 由卡片元信息下发），
//     调用清单取自该挂起现场，载荷保留题目、清空作答并置回待回答。
//
// 找不到目标、载荷缺少可续跑的中断 ID 或现场缺失时返回 ErrRedoUnavailable。
func (m *Manager) findInteractionTarget(ctx context.Context, sess *modelsai.AgentSession, callIDs, interruptIDs []string) (*modelsai.AgentInteraction, []contract.PendingCall, []byte, error) {
	if len(callIDs) > 0 {
		return m.findApprovalTarget(ctx, sess, callIDs)
	}
	if len(interruptIDs) > 0 {
		return m.findQuestionnaireTarget(ctx, sess, interruptIDs)
	}
	return nil, nil, nil, ErrRedoUnavailable
}

// findApprovalTarget 按审批卡片上的工具调用 ID 定位审批交互；匹配到多个时取最新一条。
func (m *Manager) findApprovalTarget(ctx context.Context, sess *modelsai.AgentSession, callIDs []string) (*modelsai.AgentInteraction, []contract.PendingCall, []byte, error) {
	wanted := make(map[string]struct{}, len(callIDs))
	for _, id := range callIDs {
		if id != "" {
			wanted[id] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil, nil, nil, ErrRedoUnavailable
	}
	rows, err := m.deps.Sessions.ListInteractionsByKind(ctx, sess.ID, sess.UserUnionID, models.InteractionKindApproval)
	if err != nil {
		return nil, nil, nil, errors.WithStack(err)
	}
	for _, row := range rows {
		if row == nil || row.Payload == nil {
			continue
		}
		var payload contract.ApprovalPayload
		if err := json.Unmarshal(row.Payload.Value(), &payload); err != nil || len(payload.Calls) == 0 {
			continue
		}
		matched := false
		for _, call := range payload.Calls {
			if _, ok := wanted[call.CallID]; ok {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		if !resumableCalls(payload.Calls) {
			return nil, nil, nil, ErrRedoUnavailable
		}
		payload.Decisions = nil
		data, err := json.Marshal(payload)
		if err != nil {
			return nil, nil, nil, errors.WithStack(err)
		}
		return row, payload.Calls, data, nil
	}
	return nil, nil, nil, ErrRedoUnavailable
}

// findQuestionnaireTarget 按问卷卡片上的根中断 ID 定位问卷交互；调用清单取自该审批挂起现场
// （问卷载荷本身不含调用），载荷重置为「保留题目与中断 ID、清空作答」。
func (m *Manager) findQuestionnaireTarget(ctx context.Context, sess *modelsai.AgentSession, interruptIDs []string) (*modelsai.AgentInteraction, []contract.PendingCall, []byte, error) {
	wanted := make(map[string]struct{}, len(interruptIDs))
	for _, id := range interruptIDs {
		if id != "" {
			wanted[id] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return nil, nil, nil, ErrRedoUnavailable
	}
	rows, err := m.deps.Sessions.ListInteractionsByKind(ctx, sess.ID, sess.UserUnionID, models.InteractionKindQuestionnaire)
	if err != nil {
		return nil, nil, nil, errors.WithStack(err)
	}
	for _, row := range rows {
		if row == nil || row.Payload == nil {
			continue
		}
		var payload contract.QuestionnairePayload
		if err := json.Unmarshal(row.Payload.Value(), &payload); err != nil || len(payload.Questions) == 0 {
			continue
		}
		matched := false
		for _, id := range payload.InterruptIDs {
			if _, ok := wanted[id]; ok {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		run, runErr := m.deps.Sessions.LatestRunByAnchor(ctx, sess.ID, sess.UserUnionID, row.MessageID)
		if runErr != nil || run == nil || run.PendingCallsJSON == nil {
			continue
		}
		var calls []contract.PendingCall
		if err := json.Unmarshal(run.PendingCallsJSON.Value(), &calls); err != nil || len(calls) == 0 {
			continue
		}
		if !resumableCalls(calls) {
			return nil, nil, nil, ErrRedoUnavailable
		}
		reset := contract.QuestionnairePayload{
			Questions:    payload.Questions,
			Awaiting:     true,
			InterruptIDs: payload.InterruptIDs,
		}
		data, err := json.Marshal(reset)
		if err != nil {
			return nil, nil, nil, errors.WithStack(err)
		}
		return row, calls, data, nil
	}
	return nil, nil, nil, ErrRedoUnavailable
}

// markRunningForStream 仅在 stream 仍是会话当前轮次时更新 running；
// 被抢占的轮次不得清除新轮次的 running 标志。
func (m *Manager) markRunningForStream(sessionID uint, stream *turnStream, running bool) {
	if state := m.peekState(sessionID); state != nil {
		state.mu.Lock()
		if state.current == stream {
			state.running = running
		}
		state.mu.Unlock()
	}
}

func (m *Manager) markLastErrForStream(sessionID uint, stream *turnStream, message string) {
	if state := m.peekState(sessionID); state != nil {
		state.mu.Lock()
		if state.current == stream {
			state.lastErr = message
		}
		state.mu.Unlock()
	}
}

func (m *Manager) deleteCheckpoint(ctx context.Context, checkpointID string) {
	if checkpointID == "" {
		return
	}
	store := m.checkpointStore()
	if store == nil {
		return
	}
	deleter, ok := store.(adk.CheckPointDeleter)
	if !ok {
		return
	}
	if err := deleter.Delete(ctx, checkpointID); err != nil && m.deps.Logger != nil {
		m.deps.Logger.Ctx(ctx).Warnf("turns: delete checkpoint failed: %v", err)
	}
}

func (m *Manager) watchLoop(state *sessionState, loop sessionLoop) {
	go func() {
		loop.Wait()
		// 检查点的清理归 TurnLoop 所有：正常收敛时其 cleanup 删除已加载的键，挂起 / 停止时另存新现场。
		// 此处不另行删除——否则本轮清理可能晚于「重新审批」写回的挂起快照，把刚恢复的现场删掉。
		var current *turnStream
		state.mu.Lock()
		if state.loop == loop {
			state.loop = nil
			state.running = false
			current = state.current
			// 挂起轮次保留其事件投影状态，供续跑原位更新审批 / 问卷块与工具调用。
			if current != nil && len(current.PendingBlocks()) > 0 {
				state.suspended = current
			}
			// 回合已结束：清空缓冲快照，避免 /render 继续回放这段已完成的流。
			// 否则刷新时会把运行期实时事件重新覆盖到由持久历史重建的块上，导致内容被截断 / 丢失。
			state.current = nil
		}
		state.mu.Unlock()
		m.cancelIdleAbort(current)
		if current != nil {
			// 循环在该轮次关闭流之前就退出了（例如 GenInput / GenResume / PrepareAgent 失败）：
			// 终止订阅者，而不是让它们永久阻塞。提示优先透出 TurnLoop 的真实退出原因，
			// 避免用户只看到一条与实际原因无关的泛化错误。
			notice := "the session loop exited before completing the turn"
			if err := loop.ExitError(); err != nil {
				notice = err.Error()
			}
			current.CloseNotice("error", notice)
		}
	}()
}

// snapshotRedoCheckpoint 为即将被续跑 / 放弃的审批或问卷挂起现场另存一份图现场快照（键
// redo:<会话ID>:<交互ID>），使交互被作答后仍能回退到该次挂起重来。必须在挂起现场被续跑覆盖或
// 删除之前调用。同一挂起可能同时落审批与问卷两条交互（它们共用同一图现场），故逐一留底；快照
// 已存在时不覆盖，先到者即挂起当时的现场。anchorMessageID 为 0 时不按锚点过滤。
func (m *Manager) snapshotRedoCheckpoint(ctx context.Context, sess *modelsai.AgentSession, checkpointID string, anchorMessageID uint) {
	store := m.checkpointStore()
	if store == nil {
		return
	}
	rows, err := m.deps.Sessions.ListInteractions(ctx, sess.ID, sess.UserUnionID)
	if err != nil {
		return
	}
	var targets []*modelsai.AgentInteraction
	for _, row := range rows {
		if row == nil {
			continue
		}
		if row.Kind != models.InteractionKindApproval && row.Kind != models.InteractionKindQuestionnaire {
			continue
		}
		if row.Status != models.InteractionStatusPending {
			continue
		}
		if anchorMessageID != 0 && row.MessageID != anchorMessageID {
			continue
		}
		targets = append(targets, row)
	}
	if len(targets) == 0 {
		return
	}
	data, ok, getErr := store.Get(ctx, checkpointID)
	if getErr != nil || !ok {
		return
	}
	for _, target := range targets {
		key := sessionstore.RedoCheckpointID(sess.ID, target.ID)
		if _, exists, getErr := store.Get(ctx, key); getErr == nil && exists {
			continue
		}
		if setErr := store.Set(ctx, key, data); setErr != nil && m.deps.Logger != nil {
			m.deps.Logger.Ctx(ctx).Warnf("turns: snapshot interaction checkpoint failed: %v", setErr)
		}
	}
}

// RenderAssistant 返回会话的历史快照流（含终态块与元信息）。按 in 的页窗口以用户提问轮次为
// 单位分页回放；PageSize <= 0 时回放全部历史。会话事实由视图层在鉴权与归属校验后传入。
func (m *Manager) RenderAssistant(ctx context.Context, in RenderInput) (*Stream, error) {
	sess := in.Session
	slot, err := m.effectiveSlot("", sess.TargetModel)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	kind := llm.APIModeChat
	if rt := m.runtime(); rt != nil {
		if resolved, ok := rt.Kind(slot); ok {
			kind = resolved
		}
	}
	switch kind {
	case llm.APIModeResponses:
		return renderAssistantFor[*schema.AgenticMessage](m, ctx, sess, in)
	default:
		return renderAssistantFor[*schema.Message](m, ctx, sess, in)
	}
}
