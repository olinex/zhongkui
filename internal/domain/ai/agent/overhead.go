// 本文件承载「非消息固定开销」的校准器与静态上界：每次模型调用都必然占用的系统提示、工具 schema
// 与模板 token 由真实用量反推，并按档位做指数平滑，供上下文预算使用。校准结果只用于预算，不写入
// 会话摘要的上次估算基线。
package agent

import (
	"encoding/json"
	"sync"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// overheadSmoothingFactor 是新样本在指数平滑中的权重。
const overheadSmoothingFactor = 0.3

// overheadTemplateMargin 是静态上界中为模板渲染、分节标题等固定结构预留的 token 余量。
const overheadTemplateMargin = 256

// overheadSample 是一个档位的固定开销样本。
type overheadSample struct {
	// tokens 是平滑后的固定开销估计。
	tokens int
	// samples 是已采纳的样本数；0 表示尚未校准。
	samples int
}

// promptOverhead 按档位维护「非消息固定开销」的指数平滑值：首个样本直接采用，其后按
// overheadSmoothingFactor 收敛；无样本的档位回退到静态上界。
type promptOverhead struct {
	// mu 保护 bySlot。
	mu sync.Mutex
	// static 是无样本时使用的静态上界。
	static int
	// bySlot 是各档位的校准结果。
	bySlot map[models.Slot]overheadSample
}

// newPromptOverhead 构造校准器；static 为无样本时使用的静态上界。
func newPromptOverhead(static int) *promptOverhead {
	return &promptOverhead{static: static, bySlot: make(map[models.Slot]overheadSample)}
}

// observe 采纳一次真实用量样本：sample = 真实 prompt tokens − 估算的消息 token。负值（估算偏大）
// 与超过档位容量的异常样本直接丢弃，避免把预算带偏。
func (p *promptOverhead) observe(slot models.Slot, actualPrompt, estimatedMessages, capacity int) {
	if p == nil || actualPrompt <= 0 {
		return
	}
	sample := actualPrompt - estimatedMessages
	if sample < 0 || (capacity > 0 && sample > capacity) {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	current := p.bySlot[slot]
	if current.samples == 0 {
		p.bySlot[slot] = overheadSample{tokens: sample, samples: 1}
		return
	}
	smoothed := current.tokens + int(float64(sample-current.tokens)*overheadSmoothingFactor)
	p.bySlot[slot] = overheadSample{tokens: smoothed, samples: current.samples + 1}
}

// estimate 返回档位当前的固定开销：已有样本时取平滑值，否则回退静态上界。
func (p *promptOverhead) estimate(slot models.Slot) int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if sample, ok := p.bySlot[slot]; ok && sample.samples > 0 {
		return sample.tokens
	}
	return p.static
}

// staticOverheadTokens 计算固定开销的静态上界：各 Agent 类型系统提示的最大值、恒随系统提示注入的
// 固定段落、模板余量与全部工具 schema。首轮无真实用量时据此预留，随校准收敛。
func staticOverheadTokens(settings config.Settings, toolInfos []*schema.ToolInfo) int {
	base := max(
		llm.EstimateTokens(string(settings.Agent.SystemPrompt)),
		llm.EstimateTokens(string(settings.Agent.GeneralSystemPrompt)),
	)
	fixed := llm.EstimateTokens(agentCapabilityHint) +
		llm.EstimateTokens(agentCitationHint) +
		llm.EstimateTokens(agentNextStepsHint)
	return base + fixed + schemaTokens(toolInfos) + overheadTemplateMargin
}

// schemaTokens 估算全部工具 schema 下发给模型时的 token 占用：整体序列化为 JSON 后按同一口径估算，
// 比逐字段累加更接近实际请求体。
func schemaTokens(toolInfos []*schema.ToolInfo) int {
	if len(toolInfos) == 0 {
		return 0
	}
	raw, err := json.Marshal(toolInfos)
	if err != nil {
		return 0
	}
	return llm.EstimateTokens(string(raw))
}

// messageUsage 从任一种消息表示中提取本次调用的 token 用量；未携带用量时返回 nil。
func messageUsage[M adk.MessageType](msg M) *schema.TokenUsage {
	switch m := any(msg).(type) {
	case *schema.Message:
		if m == nil || m.ResponseMeta == nil {
			return nil
		}
		return m.ResponseMeta.Usage
	case *schema.AgenticMessage:
		if m == nil || m.ResponseMeta == nil {
			return nil
		}
		return m.ResponseMeta.TokenUsage
	default:
		return nil
	}
}
