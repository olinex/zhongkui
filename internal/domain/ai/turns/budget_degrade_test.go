// 本文件是上下文不变量与降级分支的集成用例：无真实测量时按估算触发折叠，以及回合内工具结果
// 超预算时由运行期降级结构化裁剪最旧工具结果、保留最近轮次与本轮提问。

package turns

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/models"
)

// TestTurnFoldsByEstimateWhenUnmeasured 校验无真实测量时的估算分支：会话从未落过带用量的助手
// 消息时，按窗口消息估算占用触发折叠，检查点以 tokens_before_estimated 标注估算，并记录本次预算。
func TestTurnFoldsByEstimateWhenUnmeasured(t *testing.T) {
	h := newHarness(t, harnessOptions{
		SlotLimit: 20000,
		Params: map[string]string{
			"context.budgetRatio":             "0.5",
			"context.outputReserveTokens":     "2048",
			"context.toolResultReserveTokens": "2048",
			"agent.maxToolRounds":             "1",
		},
		SummaryAnswer: "累计摘要",
		Answer:        "ok",
	})
	content := strings.Repeat("历史内容。", 800)
	for i := 0; i < 3; i++ {
		h.seedUserMessage(content)
		// 不带真实用量：模拟提问全部被取消 / 挂起，供应商从未回传用量帧。
		h.seedAssistantMessage(content, 0)
	}

	h.runChat("新的问题")

	sess := h.reloadSession()
	if sess.SummaryUptoSeq == 0 {
		t.Fatalf("summary_upto_seq = 0, want 按估算折叠后推进到窗口起点前一条")
	}
	compactions, err := h.Store.ListCompactions(context.Background(), sess.ID, sess.UserUnionID)
	if err != nil {
		t.Fatalf("list compactions: %v", err)
	}
	if len(compactions) != 1 {
		t.Fatalf("压缩检查点数 = %d, want 1", len(compactions))
	}
	if !compactions[0].TokensBeforeEstimated {
		t.Fatalf("tokens_before_estimated = false, want true（会话无真实测量）")
	}
	if compactions[0].TokensBefore <= 0 {
		t.Fatalf("tokens_before = %d, want 估算出的正占用", compactions[0].TokensBefore)
	}
	if compactions[0].BudgetTokens <= 0 {
		t.Fatalf("budget_tokens = %d, want 本次预算", compactions[0].BudgetTokens)
	}

	// 折叠只推进游标：历史行保留，且本轮提问与回答照常落库（生成未被中断）。
	rows := h.messages()
	if len(rows) != 8 {
		t.Fatalf("消息数 = %d, want 8（六条历史 + 本轮提问 + 回答）", len(rows))
	}
	foundQuestion := false
	for _, row := range rows {
		if row.Content != nil && strings.Contains(string(row.Content.Value()), "新的问题") {
			foundQuestion = true
		}
	}
	if !foundQuestion {
		t.Fatal("本轮提问未落库")
	}
	if rows[len(rows)-1].Role != models.MessageRoleAssistant {
		t.Fatalf("末条消息角色 = %q, want assistant", rows[len(rows)-1].Role)
	}
}

// budgetProbeModel 是按调用次数脚本化的对话模型：前两次返回工具调用，之后返回最终回答；同时记录
// 每次调用收到的完整入参，供断言降级后的上下文仍保留本轮提问与最近轮次。
type budgetProbeModel struct {
	// mu 保护 calls 与 inputs。
	mu sync.Mutex
	// calls 记录已发生的调用次数。
	calls int
	// inputs 记录每次调用的入参消息快照。
	inputs [][]*schema.Message
}

// next 记录入参并给出本次回答。
func (m *budgetProbeModel) next(msgs []*schema.Message) *schema.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.inputs = append(m.inputs, append([]*schema.Message(nil), msgs...))
	m.calls++
	switch m.calls {
	case 1:
		return toolCallMessage("big-1")
	case 2:
		return toolCallMessage("big-2")
	default:
		return &schema.Message{Role: schema.Assistant, Content: "done"}
	}
}

// toolCallMessage 构造一次对 big 工具的调用。
func toolCallMessage(callID string) *schema.Message {
	index := 0
	return &schema.Message{
		Role: schema.Assistant,
		ToolCalls: []schema.ToolCall{{
			ID:       callID,
			Index:    &index,
			Function: schema.FunctionCall{Name: "big", Arguments: `{}`},
		}},
	}
}

// Generate 按脚本返回工具调用或最终回答。
func (m *budgetProbeModel) Generate(_ context.Context, msgs []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return m.next(msgs), nil
}

// Stream 以单分片流返回与 Generate 相同的脚本回答。
func (m *budgetProbeModel) Stream(_ context.Context, msgs []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{m.next(msgs)}), nil
}

// snapshot 返回已记录的入参快照。
func (m *budgetProbeModel) snapshot() [][]*schema.Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([][]*schema.Message(nil), m.inputs...)
}

// hugeResultTool 首次调用返回远超预算的 JSON，之后返回小结果：用于构造「最旧工具结果超预算、
// 最近一轮正常」的工具密集回合。
type hugeResultTool struct {
	// mu 保护 calls。
	mu sync.Mutex
	// calls 记录已发生的调用次数。
	calls int
}

// Info 返回工具描述。
func (*hugeResultTool) Info(_ context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "big", Desc: "returns a large payload"}, nil
}

// InvokableRun 首次返回超大 JSON，其余返回小 JSON。
func (t *hugeResultTool) InvokableRun(_ context.Context, _ string, _ ...tool.Option) (string, error) {
	t.mu.Lock()
	t.calls++
	calls := t.calls
	t.mu.Unlock()
	if calls == 1 {
		return `{"items":["` + strings.Repeat("x", 40000) + `"]}`, nil
	}
	return `{"items":["ok"]}`, nil
}

// TestTurnDegradesOversizedToolResults 校验超预算降级：最旧工具结果被替换为带 truncated 标记的
// 结构化占位，最近一轮工具结果原样保留，本轮提问与全部工具调用不丢（不丢整轮）。
func TestTurnDegradesOversizedToolResults(t *testing.T) {
	chat := &budgetProbeModel{}
	h := newHarness(t, harnessOptions{
		SlotLimit: 4000,
		Chat:      chat,
		Tools:     []tool.BaseTool{&hugeResultTool{}},
		ToolInfos: []*schema.ToolInfo{{Name: "big", Desc: "returns a large payload"}},
		// 审核评估器复用摘要模型：显式把两次工具调用判为无需审核，避免用例走人工审批挂起。
		SummaryAnswer: `{"levels":[{"callID":"big-1","level":"none"},{"callID":"big-2","level":"none"}]}`,
		Params: map[string]string{
			"context.budgetRatio":             "1",
			"context.outputReserveTokens":     "512",
			"context.toolResultReserveTokens": "512",
			"context.toolResultTrimBytes":     "200000",
			"context.retainToolRounds":        "1",
			"agent.maxToolRounds":             "3",
		},
	})

	h.runChat("本轮提问")

	inputs := chat.snapshot()
	if len(inputs) != 3 {
		t.Fatalf("模型调用次数 = %d, want 3", len(inputs))
	}
	final := inputs[2]
	var (
		trimmedOldest bool
		recentKept    bool
		questionKept  bool
		callIDs       = map[string]bool{}
	)
	for _, msg := range final {
		switch msg.Role {
		case schema.User:
			if strings.Contains(msg.Content, "本轮提问") {
				questionKept = true
			}
		case schema.Assistant:
			for _, call := range msg.ToolCalls {
				callIDs[call.ID] = true
			}
		case schema.Tool:
			switch msg.ToolCallID {
			case "big-1":
				if !strings.Contains(msg.Content, `"truncated":true`) {
					t.Fatalf("最旧工具结果未替换为结构化占位：%q", msg.Content)
				}
				if !strings.Contains(msg.Content, `"originalBytes":`) {
					t.Fatalf("占位缺少原文字节数：%q", msg.Content)
				}
				if len(msg.Content) > 2000 {
					t.Fatalf("最旧工具结果未被裁剪：%d 字节", len(msg.Content))
				}
				trimmedOldest = true
			case "big-2":
				if msg.Content != `{"items":["ok"]}` {
					t.Fatalf("最近一轮工具结果被裁剪：%q", msg.Content)
				}
				recentKept = true
			}
		}
	}
	if !trimmedOldest || !recentKept {
		t.Fatalf("降级结果不符：trimmedOldest=%v recentKept=%v", trimmedOldest, recentKept)
	}
	if !questionKept {
		t.Fatal("本轮提问未保留")
	}
	if !callIDs["big-1"] || !callIDs["big-2"] {
		t.Fatalf("工具调用被丢弃：%v", callIDs)
	}
}
