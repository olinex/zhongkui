package turns

import (
	"sync"

	"zhongkuisec.com/zhongkui/internal/models"
)

// 本文件承载每会话的运行态 sessionState 及其方法：轮次流的抢占与挂起、循环与运行标志的存取，
// 以及运行标志与末次错误的快照。

// sessionState 是由管理器拥有的每会话生命周期状态。
type sessionState struct {
	// turnMu 串行化同一会话的轮次启动/停止。
	turnMu sync.Mutex

	mu      sync.Mutex
	loop    sessionLoop
	current *turnStream
	// suspended 是挂起轮次的流：保留事件投影的块序号、工具调用定位与待更新块，
	// 供续跑在同一助手消息内原位更新。
	suspended *turnStream
	lastErr   string
	running   bool
	slot      models.Slot
	version   uint64
}

func (s *sessionState) beginTurn(stream *turnStream, slot models.Slot) *turnStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.current
	s.current = stream
	s.slot = slot
	s.running = true
	s.version++
	return previous
}

func (s *sessionState) currentStream() *turnStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// takeSuspended 取出并清除挂起轮次的流。
func (s *sessionState) takeSuspended() *turnStream {
	s.mu.Lock()
	defer s.mu.Unlock()
	stream := s.suspended
	s.suspended = nil
	return stream
}

func (s *sessionState) loopInfo() (sessionLoop, models.Slot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loop, s.slot
}

func (s *sessionState) takeLoop() sessionLoop {
	s.mu.Lock()
	defer s.mu.Unlock()
	loop := s.loop
	s.loop = nil
	return loop
}

func (s *sessionState) installLoop(loop sessionLoop, slot models.Slot, stream *turnStream) {
	s.mu.Lock()
	s.loop = loop
	s.slot = slot
	s.current = stream
	s.running = true
	s.version++
	s.mu.Unlock()
}

func (s *sessionState) clearLoop(loop sessionLoop) {
	s.mu.Lock()
	if s.loop == loop {
		s.loop = nil
	}
	s.mu.Unlock()
}

func (s *sessionState) setRunning(running bool) {
	s.mu.Lock()
	s.running = running
	s.mu.Unlock()
}

func (s *sessionState) snapshot() (running bool, lastErr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running, s.lastErr
}
