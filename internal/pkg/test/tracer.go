// Package test 提供测试与基准测试的通用辅助设施：阶段耗时追踪（StageTracer）
// 与基准运行、性能剖析工具。
package test

import (
	"sync"
	"time"
)

// Tracer 全局阶段耗时追踪器实例，供各包在热点路径埋点。
var Tracer = NewStageTracer()

// stageRecord 记录单个阶段的调用次数与耗时分布。
type stageRecord struct {
	name      string
	callCount int64
	totalNs   int64
	minNs     int64
	maxNs     int64
}

// stackEntry 记录一个尚未结束的阶段及其开始时刻。
type stackEntry struct {
	name  string
	start time.Time
}

// StageTracer 阶段耗时追踪器：以 Begin/End 配对记录各阶段的调用次数与耗时分布。
// 行为由构建标签决定：profile 构建下真实记录并输出统计报告，非 profile 构建下各方法为空操作。
type StageTracer struct {
	// mu 保护 records 与 stack 的互斥锁。
	mu sync.Mutex
	// records 各阶段名称到耗时记录的映射。
	records map[string]*stageRecord
	// stack 未结束阶段的嵌套计时栈。
	stack []stackEntry
	// written 标记报告是否已输出。
	written bool
}

// Begin 开始一个命名阶段的计时，支持嵌套调用。
func (t *StageTracer) Begin(name string) {
	beginStage(t, name)
}

// End 结束最近一次 Begin 开启的阶段并累计其耗时。
func (t *StageTracer) End() {
	endStage(t)
}

// Report 汇总各阶段的调用次数与耗时并输出统计报告。
func (t *StageTracer) Report() {
	reportStages(t)
}
