// 本文件实现运行期上下文降级中间件：每次模型调用前用同一估算口径检查完整入参，超预算时按阶梯降级
// ——结构化裁剪最旧工具结果 → 运行内折叠最旧完整轮次 → 告警与指标，绝不静默丢弃整轮历史。
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"

	"github.com/cloudwego/eino/adk"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

const (
	// guardToolHeadBytes 是工具结果占位保留的原文前缀字节数。
	guardToolHeadBytes = 512
	// guardFoldNoteTemplate 是运行内折叠占位说明：确定性文本，不调用模型、不写会话摘要。
	guardFoldNoteTemplate = "[已折叠 %d 条较早消息（工具调用 %d 次，约 %d token）：为控制上下文占用，详细内容已省略]"
)

// contextGuardMiddleware 在每次模型调用前按档位预算降级入参。
type contextGuardMiddleware[M adk.MessageType] struct {
	*adk.TypedBaseChatModelAgentMiddleware[M]
	// runtime 提供档位预算与固定开销。
	runtime *Executor
	// slot 本次运行档位。
	slot models.Slot
	// retainToolRounds 原样保留的最近工具轮数（参数 context.retainToolRounds）。
	retainToolRounds int
	// logger 日志器（可空）。
	logger *logging.Logger
}

// newContextGuardMiddleware 构造运行期降级中间件。
func newContextGuardMiddleware[M adk.MessageType](r *Executor, slot models.Slot) adk.TypedChatModelAgentMiddleware[M] {
	middleware := &contextGuardMiddleware[M]{
		TypedBaseChatModelAgentMiddleware: &adk.TypedBaseChatModelAgentMiddleware[M]{},
		runtime:                           r,
		slot:                              slot,
	}
	if r != nil {
		middleware.logger = r.logger
		middleware.retainToolRounds = r.params.Get().Context.RetainToolRounds
	}
	return middleware
}

// BeforeModelRewriteState 在模型调用前检查 state.Messages + 固定开销：超预算时先结构化裁剪最旧
// 工具结果（保留最近 retainToolRounds 轮），仍超预算再把最旧完整轮次替换为折叠占位说明；
// 降级后仍超预算只告警并记指标，本轮继续，由供应商侧最终裁决。
func (m *contextGuardMiddleware[M]) BeforeModelRewriteState(ctx context.Context, state *adk.TypedChatModelAgentState[M], _ *adk.TypedModelContext[M]) (context.Context, *adk.TypedChatModelAgentState[M], error) {
	if m == nil || m.runtime == nil || state == nil || len(state.Messages) == 0 {
		return ctx, state, nil
	}
	limits := m.runtime.BudgetLimits(m.slot)
	// 本轮选了技能时把技能段占用计入固定开销：与 turns 的窗口规划同口径，避免两侧预算不一致。
	if rc, ok := RunContextFrom[M](ctx); ok {
		limits = m.runtime.BudgetLimitsFor(m.slot, rc.Request.SkillContent)
	}
	limit := limits.Budget()
	if limit <= 0 {
		return ctx, state, nil
	}
	estimate := messaging.EstimateMessagesTokens(state.Messages) + limits.Overhead
	if estimate <= limit {
		return ctx, state, nil
	}
	original := estimate

	messages, freed := m.trimToolResults(state.Messages, limit, limits.Overhead)
	if freed > 0 {
		state.Messages = messages
		estimate -= freed
		recordGuardDegraded(ctx, "trim", freed)
	}
	if estimate > limit {
		if folded, foldedFreed := m.foldOldestRounds(state.Messages, limit, limits.Overhead); foldedFreed > 0 {
			state.Messages = folded
			estimate -= foldedFreed
			freed += foldedFreed
			recordGuardDegraded(ctx, "fold", foldedFreed)
		}
	}
	if estimate > limit {
		recordGuardExceeded(ctx)
		m.warnf(ctx, "agent: model input still exceeds the context budget after degradation (estimated=%d, budget=%d, freed=%d)", estimate, limit, freed)
		return ctx, state, nil
	}
	m.warnf(ctx, "agent: model input degraded to fit the context budget (estimated %d -> %d, budget=%d)", original, estimate, limit)
	return ctx, state, nil
}

// trimToolResults 把可裁剪区间内的单结果工具消息替换为结构化占位：保留调用 ID、工具名、原文字节数
// 与前 guardToolHeadBytes 字节原文；最近 retainToolRounds 轮工具结果原样保留。返回新消息切片
// 与释放的 token 数（不修改入参底层数组）。
func (m *contextGuardMiddleware[M]) trimToolResults(messages []M, limit, overhead int) ([]M, int) {
	boundary := toolTrimBoundary(messages, m.retainToolRounds)
	if boundary <= 0 {
		return messages, 0
	}
	out := append([]M(nil), messages...)
	estimate := messaging.EstimateMessagesTokens(out) + overhead
	freed := 0
	for i := 0; i < boundary && estimate > limit; i++ {
		results := messaging.ToolResults(out[i])
		// 一条消息承载多个工具结果（agentic 合并）时保留原样：整体替换会丢失其他调用的配对关系，
		// 交给运行内折叠处理。
		if len(results) != 1 {
			continue
		}
		result := results[0]
		replacement := messaging.NewToolResult[M](result.ID, result.Name, toolPlaceholder(result.ID, result.Name, result.Content))
		before := messaging.EstimateTokens(out[i])
		after := messaging.EstimateTokens(replacement)
		if after >= before {
			continue
		}
		out[i] = replacement
		freed += before - after
		estimate -= before - after
	}
	return out, freed
}

// foldOldestRounds 把最旧的完整轮次（用户消息起，含其后的助手与工具消息）替换为一条折叠说明系统
// 消息，直到落入预算或只剩本轮提问。返回新消息切片与释放的 token 数。
func (m *contextGuardMiddleware[M]) foldOldestRounds(messages []M, limit, overhead int) ([]M, int) {
	out := append([]M(nil), messages...)
	estimate := messaging.EstimateMessagesTokens(out) + overhead
	freed := 0
	for estimate > limit {
		start, end, toolCalls, ok := oldestFoldableRound(out)
		if !ok {
			break
		}
		oldTokens := messaging.EstimateMessagesTokens(out[start:end])
		note := messaging.NewSystem[M](fmt.Sprintf(guardFoldNoteTemplate, end-start, toolCalls, oldTokens))
		newTokens := messaging.EstimateTokens(note)
		if newTokens >= oldTokens {
			break
		}
		folded := make([]M, 0, len(out)-(end-start)+1)
		folded = append(folded, out[:start]...)
		folded = append(folded, note)
		folded = append(folded, out[end:]...)
		out = folded
		freed += oldTokens - newTokens
		estimate -= oldTokens - newTokens
	}
	return out, freed
}

// toolTrimBoundary 返回可裁剪工具结果的上界下标：最近 retainRounds 轮中最旧一轮的起点；
// 该下标之前的工具结果可被结构化裁剪。不足 retainRounds 轮时返回 0（不裁剪）。
func toolTrimBoundary[M adk.MessageType](messages []M, retainRounds int) int {
	rounds := 0
	for i := len(messages) - 1; i >= 0; i-- {
		if len(messaging.ToolCalls(messages[i])) == 0 {
			continue
		}
		rounds++
		if rounds == retainRounds {
			return i
		}
	}
	return 0
}

// oldestFoldableRound 定位最旧的可折叠完整轮次：从首条用户消息起到下一条用户消息之前；找不到下
// 一条用户消息（即只剩本轮提问）时返回 ok=false，保证本轮内容不被折叠。
func oldestFoldableRound[M adk.MessageType](messages []M) (start, end, toolCalls int, ok bool) {
	start = -1
	for i, msg := range messages {
		if messaging.RoleLabel[M](msg) == "You" {
			start = i
			break
		}
	}
	if start < 0 {
		return 0, 0, 0, false
	}
	end = len(messages)
	for i := start + 1; i < len(messages); i++ {
		if messaging.RoleLabel[M](messages[i]) == "You" {
			end = i
			break
		}
	}
	if end >= len(messages) {
		return 0, 0, 0, false
	}
	for _, msg := range messages[start:end] {
		toolCalls += len(messaging.ToolCalls(msg))
	}
	return start, end, toolCalls, true
}

// toolPlaceholder 构造工具结果的结构化占位：恒为合法 JSON，保留调用 ID、工具名、原文字节数与 head。
func toolPlaceholder(callID, name, content string) string {
	head := content
	if len(head) > guardToolHeadBytes {
		head = head[:guardToolHeadBytes]
	}
	payload, err := json.Marshal(map[string]any{
		"truncated":     true,
		"callID":        callID,
		"tool":          name,
		"originalBytes": len(content),
		"head":          head,
	})
	if err != nil {
		return `{"truncated":true}`
	}
	return string(payload)
}

// warnf 在 logger 非空时输出告警。
func (m *contextGuardMiddleware[M]) warnf(ctx context.Context, format string, args ...any) {
	if m.logger == nil {
		return
	}
	m.logger.Ctx(ctx).Warnf(format, args...)
}

// 运行期降级指标：未装配 MeterProvider 时为 no-op，不影响主流程。
var (
	guardMetricsOnce sync.Once
	guardDegraded    metric.Int64Counter
	guardFreed       metric.Int64Histogram
	guardExceeded    metric.Int64Counter
)

// initGuardMetrics 惰性初始化降级指标。
func initGuardMetrics() {
	guardMetricsOnce.Do(func() {
		meter := otel.Meter("zhongkuisec.com/zhongkui/ai/context")
		guardDegraded, _ = meter.Int64Counter("context.guard.degraded_total",
			metric.WithDescription("上下文降级次数，按动作区分 trim / fold"))
		guardFreed, _ = meter.Int64Histogram("context.guard.freed_tokens",
			metric.WithDescription("单次上下文降级释放的 token 数"))
		guardExceeded, _ = meter.Int64Counter("context.guard.exceeded_total",
			metric.WithDescription("降级后仍超预算的次数"))
	})
}

// recordGuardDegraded 记录一次降级动作与释放 token 数。
func recordGuardDegraded(ctx context.Context, action string, freed int) {
	initGuardMetrics()
	if guardDegraded != nil {
		guardDegraded.Add(ctx, 1, metric.WithAttributes(attribute.String("action", action)))
	}
	if guardFreed != nil && freed > 0 {
		guardFreed.Record(ctx, int64(freed))
	}
}

// recordGuardExceeded 记录一次「降级后仍超预算」。
func recordGuardExceeded(ctx context.Context) {
	initGuardMetrics()
	if guardExceeded != nil {
		guardExceeded.Add(ctx, 1)
	}
}
