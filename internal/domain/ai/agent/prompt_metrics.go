// 本文件声明提示词组装的健康指标：技能正文被截断的次数。未装配 MeterProvider 时指标为 no-op，
// 不影响主流程。
package agent

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

var (
	// promptMetricsOnce 保证指标只注册一次。
	promptMetricsOnce sync.Once
	// skillTruncated 统计技能正文因超出长度上限被截断的次数。
	skillTruncated metric.Int64Counter
)

// initPromptMetrics 惰性注册提示词组装指标。
func initPromptMetrics() {
	promptMetricsOnce.Do(func() {
		meter := otel.Meter("zhongkuisec.com/zhongkui/ai/agent")
		skillTruncated, _ = meter.Int64Counter("agent.prompt.skill_truncated_total",
			metric.WithDescription("技能正文超出长度上限而被截断的次数"))
	})
}

// recordSkillTruncated 记录一次技能正文截断。
func recordSkillTruncated(ctx context.Context) {
	initPromptMetrics()
	if skillTruncated != nil {
		skillTruncated.Add(ctx, 1)
	}
}
