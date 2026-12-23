// 本文件实现轮次输出的环形缓冲区 turnStream 及其全部方法：写入流事件、按序号重放与订阅、按容量
// 淘汰旧条目、关闭与终态收敛，以及续跑现场的记录（块序号、工具调用定位与挂起交互块）。
package turns

import (
	"sort"
	"sync"
	"time"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
)

// defaultBufferCapacity 是每轮次为断线重放保留的输出条目数量。
// 较旧的条目会从环形缓冲区中淘汰；/render 会从会话存储重建
// 持久历史。
const defaultBufferCapacity = 512

// indexedItem 是一条带重放索引的缓冲条目。
type indexedItem struct {
	index int
	item  *contract.Event
}

// subscriber 是一条实时订阅：通道满时丢弃事件并记下被丢弃的游标区间，待通道腾空后先补发一条
// stream.gap，客户端据此知道该区间不会再到达。
type subscriber struct {
	// ch 是实时事件通道。
	ch chan *contract.Event
	// gapFrom 是待补发区间的首个游标；0 表示没有待补发的丢弃。
	gapFrom int
	// gapTo 是待补发区间的末个游标。
	gapTo int
	// gapLast 是区间内最后一条被丢弃的事件，补发时以其信封为模板。
	gapLast *contract.Event
}

// noteDropped 把一条被丢弃的事件并入待补发区间。
func (sub *subscriber) noteDropped(item *contract.Event) {
	if sub.gapFrom == 0 {
		sub.gapFrom = item.Seq
	}
	sub.gapTo = item.Seq
	sub.gapLast = item
}

// clearGap 清空待补发区间。
func (sub *subscriber) clearGap() {
	sub.gapFrom = 0
	sub.gapTo = 0
	sub.gapLast = nil
}

// turnStream 是一轮次内输出条目的缓冲区。它是有界环形缓冲区，并向实时
// 订阅者扇出。索引在每个轮次内单调递增（从 1 开始，与事件游标一致），
// 订阅者可用 after=<最后看到的索引> 重连。
type turnStream struct {
	mu        sync.Mutex
	capacity  int
	sessionID uint
	runID     string
	createdAt time.Time
	emitter   *Emitter

	items     []indexedItem
	nextIndex int
	subs      map[uint64]*subscriber
	nextSub   uint64
	closed    bool
	// aborting 表示「订阅者归零宽限到期」已决定中止该轮次；置位后拒绝新订阅，
	// 避免竞态中又接入一个即将被中止的流。
	aborting bool
	// onIdle / onActive 是订阅者数量在 0 与非 0 之间切换时的回调，用于启停宽限计时器。
	onIdle   func()
	onActive func()

	// 以下字段是事件投影跨轮续接所需的状态，受 mu 保护。
	blockSeq      int
	round         int
	toolSeqs      map[string]int
	toolCalls     map[string]contract.ToolCallRecord
	pendingBlocks map[contract.InteractionSubstate]resumeBlock
	resumeUpdates []resumeBlockUpdate
	resumeIDs     []string
}

func newTurnStream(capacity int, sessionID uint, runID string) *turnStream {
	if capacity <= 0 {
		capacity = defaultBufferCapacity
	}
	return &turnStream{
		capacity:      capacity,
		sessionID:     sessionID,
		runID:         runID,
		createdAt:     time.Now(),
		emitter:       NewEmitter(sessionID, runID),
		items:         make([]indexedItem, 0, capacity),
		nextIndex:     1,
		subs:          make(map[uint64]*subscriber),
		toolSeqs:      make(map[string]int),
		toolCalls:     make(map[string]contract.ToolCallRecord),
		pendingBlocks: make(map[contract.InteractionSubstate]resumeBlock),
	}
}

// RunID 返回该轮次的运行 ID。
func (s *turnStream) RunID() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runID
}

// CreatedAt 返回该轮次流的创建时刻，用于计算终态耗时。
func (s *turnStream) CreatedAt() time.Time {
	if s == nil {
		return time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.createdAt
}

// SetMessageID 回填后续事件携带的助手消息 ID。
func (s *turnStream) SetMessageID(messageID uint) {
	if s == nil || messageID == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.emitter.SetMessageID(messageID)
}

// MessageID 返回当前事件所属助手消息 ID。
func (s *turnStream) MessageID() uint {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.emitter.MessageID()
}

// appendLocked 记录一条条目并扇出。调用方需持有 mu。
func (s *turnStream) appendLocked(item *contract.Event) {
	if s.closed {
		return
	}
	event := indexedItem{index: s.nextIndex, item: item}
	s.nextIndex++
	if len(s.items) >= s.capacity {
		copy(s.items, s.items[1:])
		s.items[len(s.items)-1] = event
	} else {
		s.items = append(s.items, event)
	}
	for _, sub := range s.subs {
		// 先补发上次丢弃区间的 stream.gap：通道腾空后客户端才知道哪些游标不会再到达。
		if sub.gapFrom > 0 {
			gap := streamGapEvent(sub.gapFrom, sub.gapTo, sub.gapLast)
			select {
			case sub.ch <- gap:
				sub.clearGap()
			default:
				sub.noteDropped(item)
				recordStreamDropped(1)
				continue
			}
		}
		select {
		case sub.ch <- item:
		default:
			// 订阅者过慢：丢弃这条条目并记账，通道腾空后补发 stream.gap，
			// 客户端也可以带上 after 重连并重放环形缓冲区，而不是阻塞 agent。
			sub.noteDropped(item)
			recordStreamDropped(1)
		}
	}
}

// streamGapEvent 以区间内最后一条被丢弃事件的信封为模板构造 stream.gap：游标取区间末值，
// 使客户端看到的游标顺序保持单调（gap 之后的下一条实时事件游标必然更大）。
func streamGapEvent(from, to int, last *contract.Event) *contract.Event {
	event := *last
	event.Seq = to
	event.Type = contract.EventTypeStreamGap
	event.TS = time.Now().UTC()
	event.Payload = contract.StreamGapPayload{FromSeq: from, ToSeq: to, Dropped: to - from + 1}
	return &event
}

// Append 记录一条输出条目并扇出给实时订阅者。
func (s *turnStream) Append(item *contract.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.appendLocked(item)
}

// AppendEvent 记录一条事件。
func (s *turnStream) AppendEvent(event contract.Event) {
	s.Append(&event)
}

// Emit 生成并追加一条实时事件：游标分配与入队在同一临界区完成，
// 保证重放顺序与事件 seq 一致。
func (s *turnStream) Emit(build func(*Emitter) contract.Event) contract.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	event := build(s.emitter)
	s.appendLocked(&event)
	return event
}

// Closed 报告流是否已关闭（回合已收敛）。
func (s *turnStream) Closed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Items 返回索引大于 after 的缓冲条目（-1 返回全部）。
func (s *turnStream) Items(after int) []*contract.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*contract.Event, 0, len(s.items))
	for _, event := range s.items {
		if event.index > after {
			out = append(out, event.item)
		}
	}
	return out
}

// Range 返回当前缓冲的最小索引（空缓冲时等于 NextIndex）与下一个待分配索引。
func (s *turnStream) Range() (first, next int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next = s.nextIndex
	if len(s.items) == 0 {
		return next, next
	}
	return s.items[0].index, next
}

// Subscribe 返回索引大于 after 的缓冲条目以及一个实时通道。返回的
// cancel 函数会解除订阅并关闭通道。
func (s *turnStream) Subscribe(after int) ([]*contract.Event, <-chan *contract.Event, func()) {
	s.mu.Lock()

	replay := make([]*contract.Event, 0, len(s.items))
	for _, event := range s.items {
		if event.index > after {
			replay = append(replay, event.item)
		}
	}

	ch := make(chan *contract.Event, 64)
	if s.closed || s.aborting {
		close(ch)
		s.mu.Unlock()
		return replay, ch, func() {}
	}

	id := s.nextSub
	s.nextSub++
	wasEmpty := len(s.subs) == 0
	s.subs[id] = &subscriber{ch: ch}
	onActive := s.onActive
	s.mu.Unlock()

	if wasEmpty && onActive != nil {
		onActive()
	}

	cancel := func() {
		s.mu.Lock()
		existing, ok := s.subs[id]
		if ok {
			delete(s.subs, id)
			close(existing.ch)
		}
		becameIdle := ok && len(s.subs) == 0
		onIdle := s.onIdle
		s.mu.Unlock()
		if becameIdle && onIdle != nil {
			onIdle()
		}
	}
	return replay, ch, cancel
}

// setSubscriberHooks 设置订阅者数量在 0 与非 0 之间切换时的回调。回调在流锁之外执行，
// 可在内部做计时器操作或调用管理器。
func (s *turnStream) setSubscriberHooks(onIdle, onActive func()) {
	s.mu.Lock()
	s.onIdle = onIdle
	s.onActive = onActive
	s.mu.Unlock()
}

// TryBeginAbort 在「仍无订阅者且流未关闭」时原子地置位 aborting，供宽限计时器决定是否中止
// 本轮次。返回 false 表示订阅者已回来、流已收敛或已有人在处理中止。
func (s *turnStream) TryBeginAbort() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.aborting || len(s.subs) > 0 {
		return false
	}
	s.aborting = true
	return true
}

// Close 关闭流以及所有实时订阅者通道。之后的写入会被
// 忽略。
func (s *turnStream) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLocked()
}

// ClosePreempted 以被抢占事件收敛流。
func (s *turnStream) ClosePreempted(byRunID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	event := s.emitter.Next(contract.EventTypeTurnPreempted, contract.TurnPreemptedPayload{ByRunID: byRunID})
	s.appendLocked(&event)
	s.closeLocked()
}

// CloseNotice 以中止 / 错误提示收敛流：下发 turn.error（仅 error）与 turn.completed。
func (s *turnStream) CloseNotice(kind, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if kind == "error" {
		event := s.emitter.TurnError(text, models.AgentTurnErrorCodeProviderError)
		s.appendLocked(&event)
	}
	phase := models.AgentRunPhaseCancelled
	if kind == "error" {
		phase = models.AgentRunPhaseFailed
	}
	event := s.emitter.TurnCompleted(phase, s.emitter.MessageID(), nil)
	s.appendLocked(&event)
	s.closeLocked()
}

// CloseTurn 以 turn.completed 收敛一条流；已关闭时忽略。
func (s *turnStream) CloseTurn(phase models.AgentRunPhase, messageID uint, usage *contract.Usage) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if messageID == 0 {
		// 本轮未产生新的助手消息时沿用续跑锚点，便于前端把终态归到同一条气泡。
		messageID = s.emitter.MessageID()
	}
	if messageID != 0 {
		s.emitter.SetMessageID(messageID)
	}
	event := s.emitter.TurnCompleted(phase, messageID, usage)
	s.appendLocked(&event)
	s.closeLocked()
}

func (s *turnStream) closeLocked() {
	if s.closed {
		return
	}
	s.closed = true
	for id, sub := range s.subs {
		delete(s.subs, id)
		close(sub.ch)
	}
}

// ProjectionSeed 返回事件投影起始状态的安全副本。
func (s *turnStream) ProjectionSeed() projectionSeed {
	s.mu.Lock()
	defer s.mu.Unlock()
	seed := projectionSeed{
		BlockSeq:   s.blockSeq,
		Round:      s.round,
		ToolSeqs:   make(map[string]int, len(s.toolSeqs)),
		ToolCalls:  make(map[string]contract.ToolCallRecord, len(s.toolCalls)),
		Pending:    make(map[contract.InteractionSubstate]resumeBlock, len(s.pendingBlocks)),
		Updates:    append([]resumeBlockUpdate(nil), s.resumeUpdates...),
		Interrupts: append([]string(nil), s.resumeIDs...),
	}
	for callID, seq := range s.toolSeqs {
		seed.ToolSeqs[callID] = seq
	}
	for callID, record := range s.toolCalls {
		seed.ToolCalls[callID] = record
	}
	for substate, block := range s.pendingBlocks {
		seed.Pending[substate] = block
	}
	return seed
}

// ResumeFrom 承接上一轮投影状态，并写入续跑要更新的块与消费的中断 ID。上一轮状态缺失（冷续跑：
// 进程重启后内存现场已丢失）时以空映射起步，保证后续写入工具调用定位不会落进 nil map。
func (s *turnStream) ResumeFrom(previous *turnStream, updates []resumeBlockUpdate, interrupts []string) {
	seed := projectionSeed{}
	if previous != nil {
		seed = previous.ProjectionSeed()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.blockSeq = seed.BlockSeq
	s.round = seed.Round
	s.toolSeqs = seed.ToolSeqs
	if s.toolSeqs == nil {
		s.toolSeqs = make(map[string]int)
	}
	s.toolCalls = seed.ToolCalls
	if s.toolCalls == nil {
		s.toolCalls = make(map[string]contract.ToolCallRecord)
	}
	s.pendingBlocks = seed.Pending
	if s.pendingBlocks == nil {
		s.pendingBlocks = make(map[contract.InteractionSubstate]resumeBlock)
	}
	s.resumeUpdates = updates
	s.resumeIDs = interrupts
	// 本次续跑会消费的挂起块已原位更新，不能再留给下一轮续跑重复下发。
	for substate, block := range s.pendingBlocks {
		for _, update := range updates {
			if update.Seq == block.Seq {
				delete(s.pendingBlocks, substate)
				break
			}
		}
	}
}

// PendingBlocks 返回挂起交互块，供续跑时构建原位更新。
func (s *turnStream) PendingBlocks() []resumeBlock {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]resumeBlock, 0, len(s.pendingBlocks))
	for _, block := range s.pendingBlocks {
		out = append(out, block)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq < out[j].Seq })
	return out
}

// BlockSeq 返回已分配的最大块序号，供挂起时把水位线随运行现场一并落库。
func (s *turnStream) BlockSeq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.blockSeq
}

// NoteBlockSeq 记录已分配的最大块序号。
func (s *turnStream) NoteBlockSeq(seq int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if seq > s.blockSeq {
		s.blockSeq = seq
	}
}

// NoteRound 记录已使用的最大工具轮次。
func (s *turnStream) NoteRound(round int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if round > s.round {
		s.round = round
	}
}

// NoteToolCall 记录调用所属的 tool_calls 块与最新事实。
func (s *turnStream) NoteToolCall(callID string, seq int, record contract.ToolCallRecord) {
	if callID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.toolSeqs[callID] = seq
	s.toolCalls[callID] = record
}

// NoteInteraction 记录挂起交互块的位置与载荷，供续跑原位更新。
func (s *turnStream) NoteInteraction(substate contract.InteractionSubstate, block resumeBlock) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingBlocks[substate] = block
}
