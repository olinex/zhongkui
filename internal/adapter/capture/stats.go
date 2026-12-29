package capture

import (
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// CaptureStats 抓包统计收集器，使用原子操作保证并发安全
// 用于在命令行调试模式下实时追踪抓包的关键指标：
// - 累计写出的数据包数量（启用解密时为解密后的明文帧）
// - 累计写出的字节数
// - 累计完成的数据段（segment）数量
// - 抓包启动时间，用于计算速率（pps、mbps）
type CaptureStats struct {
	// packets 累计写出的数据包数量。
	packets atomic.Int64
	// bytes 累计写出的字节数。
	bytes atomic.Int64
	// segments 累计完成的数据段（segment）数量。
	segments atomic.Int64
	// startTime 统计启动时间，用于计算速率（pps、mbps）。
	startTime time.Time
	// lineMu 保护 extraLine；读写都是秒级频率，互斥锁开销可忽略。
	lineMu sync.RWMutex
	// extraLine 是当前采集会话注册的附加统计行，例如解密指标；nil 表示不输出。
	extraLine func() string
	// wireLine 是当前采集会话注册的抓包后端统计行，例如 XDP 丢包与队列数；nil 表示不输出。
	wireLine func() string
}

// NewCaptureStats 创建新的统计收集器实例，记录当前时间为启动时间
func NewCaptureStats() *CaptureStats {
	return &CaptureStats{
		startTime: time.Now(),
	}
}

// RecordSegment 记录一次 dumpOne 的结果，原子性地累加 segment 计数
// 该方法由 dump goroutine 在每次完成 segment 写入后调用
func (s *CaptureStats) RecordSegment() {
	s.segments.Add(1)
}

// SetExtraLine 注册附加统计行，由采集会话在初始化时调用；nil 表示取消该行。
// 回调返回完整可打印文本（含前缀），统计打印会将其单独输出为一行。
// 采集流程与统计器之间只通过回调交互，不依赖解密等具体子系统。
func (s *CaptureStats) SetExtraLine(fn func() string) {
	if s == nil {
		return
	}
	s.lineMu.Lock()
	s.extraLine = fn
	s.lineMu.Unlock()
}

// ExtraLine 返回当前附加统计行的文本；未注册时返回空字符串。
func (s *CaptureStats) ExtraLine() string {
	if s == nil {
		return ""
	}
	s.lineMu.RLock()
	fn := s.extraLine
	s.lineMu.RUnlock()
	if fn == nil {
		return ""
	}
	return fn()
}

// SetWireLine 注册抓包后端统计行，由采集会话在初始化时调用；nil 表示取消该行。
// 与附加统计行分开存放，便于解密指标与后端丢包指标各自独立输出。
func (s *CaptureStats) SetWireLine(fn func() string) {
	if s == nil {
		return
	}
	s.lineMu.Lock()
	s.wireLine = fn
	s.lineMu.Unlock()
}

// WireLine 返回当前抓包后端统计行的文本；未注册时返回空字符串。
func (s *CaptureStats) WireLine() string {
	if s == nil {
		return ""
	}
	s.lineMu.RLock()
	fn := s.wireLine
	s.lineMu.RUnlock()
	if fn == nil {
		return ""
	}
	return fn()
}

// RecordPacket 逐包记录写入 pcap 的一个数据包，原子性地累加包计数和字节数
// 该方法由 dump goroutine 在抓包循环内部调用，保证定时打印能看到实时变化的数据
// bytes 为该数据包实际写出的字节数（启用解密时为明文帧长度）
func (s *CaptureStats) RecordPacket(bytes int) {
	s.packets.Add(1)
	s.bytes.Add(int64(bytes))
}

// Snapshot 获取当前统计数据的原子快照，返回一份不可变的副本
// 用于定时打印线程安全地读取统计数据，避免数据竞争
func (s *CaptureStats) Snapshot() CaptureStatsSnapshot {
	return CaptureStatsSnapshot{
		Packets:  s.packets.Load(),
		Bytes:    s.bytes.Load(),
		Segments: s.segments.Load(),
		Elapsed:  time.Since(s.startTime),
	}
}

// CaptureStatsSnapshot 统计数据的不可变快照
type CaptureStatsSnapshot struct {
	// Packets 累计捕获的数据包数量
	Packets int64
	// Bytes 累计捕获的字节数
	Bytes int64
	// Segments 累计完成的数据段数量
	Segments int64
	// Elapsed 自统计启动以来经过的时间
	Elapsed time.Duration
}

// String 格式化统计快照为人类可读的单行输出。
// 基础字段按实际写出帧统计。
func (s CaptureStatsSnapshot) String() string {
	elapsedSec := s.Elapsed.Seconds()
	pps := float64(0)
	mbps := float64(0)
	if elapsedSec > 0 {
		pps = float64(s.Packets) / elapsedSec
		// 每字节 8 位，换算为兆比特每秒
		mbps = float64(s.Bytes) * 8 / elapsedSec / 1_000_000
	}
	mb := float64(s.Bytes) / 1_000_000
	return fmt.Sprintf(
		"packets: %d, bytes: %.2f MB, segments: %d, pps: %.1f, mbps: %.2f",
		s.Packets, mb, s.Segments, pps, mbps,
	)
}
