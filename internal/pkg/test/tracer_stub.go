//go:build !profile
// +build !profile

// 本文件提供非 profile 构建下的阶段耗时空实现：Begin/End/Report 均不做任何工作。
package test

// NewStageTracer 创建一个 StageTracer 实例（非 profile 构建下的空实现）。
func NewStageTracer() *StageTracer { return &StageTracer{} }

// beginStage 非 profile 构建下不记录阶段计时。
func beginStage(t *StageTracer, name string) {}

// endStage 非 profile 构建下不累计阶段耗时。
func endStage(t *StageTracer) {}

// reportStages 非 profile 构建下不输出统计报告。
func reportStages(t *StageTracer) {}
