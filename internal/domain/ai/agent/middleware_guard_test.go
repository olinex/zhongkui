// 本文件是运行期上下文降级的单元测试：超预算时先结构化裁剪最旧工具结果、保留最近轮次，仍超预算
// 再折叠最旧完整轮次；未超预算时入参原样保留。

package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/models"
)

// newGuardTestExecutor 构造只带容量与参数的 Executor：预算 = 容量 − 输出预留 − 工具预留。
func newGuardTestExecutor(t *testing.T, capacity int) *Executor {
	t.Helper()
	return &Executor{
		deps: Deps{SlotContextLimit: func(models.Slot) int { return capacity }},
		params: mustParams(t, map[string]string{
			"context.budgetRatio": "1",
			"agent.maxToolRounds": "1",
		}),
		overhead: newPromptOverhead(0),
	}
}

// toolCallMessage 构造一条带单个工具调用的助手消息。
func toolCallMessage(callID string) *schema.Message {
	index := 0
	return &schema.Message{
		Role: schema.Assistant,
		ToolCalls: []schema.ToolCall{{
			ID:       callID,
			Index:    &index,
			Function: schema.FunctionCall{Name: "search", Arguments: `{}`},
		}},
	}
}

// toolResultMessage 构造一条工具结果消息。
func toolResultMessage(callID, content string) *schema.Message {
	return &schema.Message{Role: schema.Tool, ToolCallID: callID, ToolName: "search", Content: content}
}

// TestContextGuardTrimsOldestToolResults 校验工具密集入参超预算时，最旧工具结果被替换为结构化
// 占位（含 truncated 标记），最近两轮工具结果原样保留。
func TestContextGuardTrimsOldestToolResults(t *testing.T) {
	runtime := newGuardTestExecutor(t, 12000)
	middleware := newContextGuardMiddleware[*schema.Message](runtime, models.SlotStandard)
	large := strings.Repeat("工具结果内容。", 1400)
	messages := []*schema.Message{
		schema.SystemMessage("system"),
		schema.UserMessage("第一轮"),
		toolCallMessage("call-a"),
		toolResultMessage("call-a", large),
		toolCallMessage("call-b"),
		toolResultMessage("call-b", "ok-b"),
		toolCallMessage("call-c"),
		toolResultMessage("call-c", "ok-c"),
		schema.UserMessage("本轮提问"),
	}
	state := &adk.TypedChatModelAgentState[*schema.Message]{Messages: messages}
	_, next, err := middleware.BeforeModelRewriteState(context.Background(), state, nil)
	if err != nil {
		t.Fatalf("BeforeModelRewriteState error = %v", err)
	}
	trimmed := next.Messages[3]
	if messaging.RoleLabel[*schema.Message](trimmed) != "Tool" {
		t.Fatalf("第 3 条消息角色 = %q, want Tool", messaging.RoleLabel[*schema.Message](trimmed))
	}
	if !strings.Contains(trimmed.Content, `"truncated":true`) {
		t.Fatalf("最旧工具结果未替换为占位: %s", trimmed.Content)
	}
	if !strings.Contains(trimmed.Content, `"callID":"call-a"`) {
		t.Fatalf("占位缺少调用 ID: %s", trimmed.Content)
	}
	// 最近两轮的工具结果原样保留。
	if next.Messages[5].Content != "ok-b" || next.Messages[7].Content != "ok-c" {
		t.Fatalf("最近两轮工具结果被裁剪: %q / %q", next.Messages[5].Content, next.Messages[7].Content)
	}
}

// TestContextGuardFoldsOldestRounds 校验无工具结果可裁剪时把最旧完整轮次替换为折叠说明，且本轮
// 提问始终保留。
func TestContextGuardFoldsOldestRounds(t *testing.T) {
	runtime := newGuardTestExecutor(t, 12000)
	middleware := newContextGuardMiddleware[*schema.Message](runtime, models.SlotStandard)
	large := strings.Repeat("历史正文。", 700)
	messages := []*schema.Message{schema.SystemMessage("system")}
	for i := 0; i < 4; i++ {
		messages = append(messages, schema.UserMessage("历史提问"), schema.AssistantMessage(large, nil))
	}
	messages = append(messages, schema.UserMessage("本轮提问"))
	state := &adk.TypedChatModelAgentState[*schema.Message]{Messages: messages}
	_, next, err := middleware.BeforeModelRewriteState(context.Background(), state, nil)
	if err != nil {
		t.Fatalf("BeforeModelRewriteState error = %v", err)
	}
	foundFold := false
	for _, msg := range next.Messages {
		if strings.Contains(msg.Content, "已折叠") {
			foundFold = true
		}
	}
	if !foundFold {
		t.Fatalf("未找到折叠占位说明")
	}
	last := next.Messages[len(next.Messages)-1]
	if last.Content != "本轮提问" {
		t.Fatalf("本轮提问被折叠: %q", last.Content)
	}
	if got := messaging.EstimateMessagesTokens(next.Messages); got > 12000 {
		t.Fatalf("降级后估算 = %d, want 不超过容量量级", got)
	}
}

// TestContextGuardKeepsInputWithinBudget 校验未超预算时入参原样保留。
func TestContextGuardKeepsInputWithinBudget(t *testing.T) {
	runtime := newGuardTestExecutor(t, 1000000)
	middleware := newContextGuardMiddleware[*schema.Message](runtime, models.SlotStandard)
	messages := []*schema.Message{
		schema.SystemMessage("system"),
		schema.UserMessage("q"),
		schema.AssistantMessage("a", nil),
	}
	state := &adk.TypedChatModelAgentState[*schema.Message]{Messages: messages}
	_, next, err := middleware.BeforeModelRewriteState(context.Background(), state, nil)
	if err != nil {
		t.Fatalf("BeforeModelRewriteState error = %v", err)
	}
	if len(next.Messages) != len(messages) || next.Messages[1].Content != "q" {
		t.Fatalf("未超预算时入参被修改: %+v", next.Messages)
	}
}
