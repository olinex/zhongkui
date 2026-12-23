// 本文件实现实时事件构造器 Emitter：把领域事实包装为带版本、游标、时间戳的协议事件信封。
// 协议类型与载荷结构由 contract 唯一定义，本包只负责构造与投递。
package turns

import (
	"sync"
	"time"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
)

// Emitter 生成带版本、游标与时间戳的事件信封；同一实例内 Seq 单调递增。
type Emitter struct {
	// mu 保护 Seq 与 MessageID 的并发读写。
	mu sync.Mutex
	// sessionID 会话 ID。
	sessionID uint
	// runID 实时运行 ID；快照构造时为空。
	runID string
	// messageID 当前事件所属助手消息 ID。
	messageID uint
	// seq 已分配的最大游标。
	seq int
	// now 时间源，便于测试注入。
	now func() time.Time
}

// NewEmitter 创建实时事件构造器：Seq 从 1 开始。
func NewEmitter(sessionID uint, runID string) *Emitter {
	return &Emitter{
		sessionID: sessionID,
		runID:     runID,
		now:       time.Now,
	}
}

// NewSnapshotEmitter 创建历史快照构造器：不携带 runID，Seq 仅用于回放排序。
func NewSnapshotEmitter(sessionID uint) *Emitter {
	return &Emitter{
		sessionID: sessionID,
		now:       time.Now,
	}
}

// SetMessageID 设置后续事件携带的助手消息 ID；落库后回填。
func (e *Emitter) SetMessageID(messageID uint) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.messageID = messageID
}

// MessageID 返回当前事件所属助手消息 ID。
func (e *Emitter) MessageID() uint {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.messageID
}

// Seq 返回已分配的最大游标。
func (e *Emitter) Seq() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.seq
}

// Next 生成一条事件：分配游标、写入版本、会话 / 运行 / 消息标识与时间戳。
func (e *Emitter) Next(eventType contract.EventType, payload any) contract.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seq++
	return contract.Event{
		V:         contract.ProtocolVersion,
		Seq:       e.seq,
		Type:      eventType,
		SessionID: e.sessionID,
		RunID:     e.runID,
		MessageID: e.messageID,
		TS:        e.now().UTC(),
		Payload:   payload,
	}
}

// SnapshotBegin 生成历史快照开始事件；载荷由渲染侧按页窗口组装（含块水位线与提问轮次区间）。
func (e *Emitter) SnapshotBegin(payload contract.SnapshotBeginPayload) contract.Event {
	e.mu.Lock()
	e.messageID = 0
	e.mu.Unlock()
	return e.Next(contract.EventTypeSnapshotBegin, payload)
}

// SnapshotMessage 生成历史快照消息事件：信封 messageID 同步为该消息主键。
func (e *Emitter) SnapshotMessage(message contract.MessageSnapshot) contract.Event {
	e.mu.Lock()
	e.messageID = message.ID
	e.mu.Unlock()
	return e.Next(contract.EventTypeSnapshotMessage, contract.SnapshotMessagePayload{Message: message})
}

// SnapshotEnd 生成历史快照结束事件。
func (e *Emitter) SnapshotEnd() contract.Event {
	e.mu.Lock()
	e.messageID = 0
	e.mu.Unlock()
	return e.Next(contract.EventTypeSnapshotEnd, contract.SnapshotEndPayload{})
}

// BlockCreated 生成新建内容块事件。
func (e *Emitter) BlockCreated(blockSeq int, kind contract.BlockKind, payload any) contract.Event {
	return e.Next(contract.EventTypeBlockCreated, contract.BlockCreatedPayload{
		BlockSeq: blockSeq,
		Kind:     kind,
		Payload:  payload,
	})
}

// BlockDelta 生成思考 / 正文增量事件。
func (e *Emitter) BlockDelta(blockSeq int, kind contract.BlockKind, text string) contract.Event {
	return e.Next(contract.EventTypeBlockDelta, contract.BlockDeltaPayload{
		BlockSeq: blockSeq,
		Kind:     kind,
		Text:     text,
	})
}

// BlockUpdated 生成块收敛或原位更新事件。
func (e *Emitter) BlockUpdated(blockSeq int, kind contract.BlockKind, payload any) contract.Event {
	return e.Next(contract.EventTypeBlockUpdated, contract.BlockUpdatedPayload{
		BlockSeq: blockSeq,
		Kind:     kind,
		Payload:  payload,
	})
}

// ToolCallUpdated 生成单条工具调用状态变化事件。
func (e *Emitter) ToolCallUpdated(blockSeq int, call contract.ToolCallRecord) contract.Event {
	return e.Next(contract.EventTypeToolCallUpdated, contract.ToolCallUpdatedPayload{
		BlockSeq: blockSeq,
		Call:     call,
	})
}

// InteractionWaiting 生成进入待审批 / 待作答事件。
func (e *Emitter) InteractionWaiting(substate contract.InteractionSubstate, interruptIDs []string, blockSeq int) contract.Event {
	return e.Next(contract.EventTypeInteractionWaiting, contract.InteractionWaitingPayload{
		Substate:     substate,
		InterruptIDs: interruptIDs,
		BlockSeq:     blockSeq,
	})
}

// InteractionResumed 生成交互提交后续跑事件。
func (e *Emitter) InteractionResumed(interruptIDs []string) contract.Event {
	return e.Next(contract.EventTypeInteractionResumed, contract.InteractionResumedPayload{InterruptIDs: interruptIDs})
}

// TurnCompleted 生成回合终态事件。
func (e *Emitter) TurnCompleted(phase models.AgentRunPhase, messageID uint, usage *contract.Usage) contract.Event {
	return e.Next(contract.EventTypeTurnCompleted, contract.TurnCompletedPayload{
		Phase:     phase,
		MessageID: messageID,
		Usage:     usage,
	})
}

// TurnError 生成请求或生成失败事件。
func (e *Emitter) TurnError(message string, code models.AgentTurnErrorCode) contract.Event {
	return e.Next(contract.EventTypeTurnError, contract.TurnErrorPayload{Message: message, Code: code})
}
