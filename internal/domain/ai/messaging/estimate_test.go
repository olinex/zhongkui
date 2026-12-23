package messaging

import (
	"testing"

	"github.com/cloudwego/eino/schema"
)

// TestEstimateTokens 校验消息级估算口径：正文与工具调用的名称 / 参数计入，工具结果只按正文计一次
// （Text 已覆盖工具结果文本，不得因 ToolResults 再计一遍），空消息为 0。
func TestEstimateTokens(t *testing.T) {
	cases := []struct {
		name string
		msg  *schema.Message
		want int
	}{
		{
			name: "空消息",
			msg:  &schema.Message{},
			want: 0,
		},
		{
			name: "中文正文按字计",
			msg:  &schema.Message{Role: schema.User, Content: "你好世界"},
			want: 4,
		},
		{
			name: "工具调用计入名称与参数",
			msg: &schema.Message{
				Role: schema.Assistant,
				ToolCalls: []schema.ToolCall{{
					ID:       "call-1",
					Function: schema.FunctionCall{Name: "search", Arguments: `{"q":"abcd"}`},
				}},
			},
			// search 6 字符 → 2；参数 12 字符 → 3
			want: 5,
		},
		{
			name: "工具结果只计一次",
			msg:  &schema.Message{Role: schema.Tool, ToolCallID: "call-1", Content: "工具结果一"},
			// 正文 5 个中文字符 → 5
			want: 5,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := EstimateTokens(c.msg); got != c.want {
				t.Errorf("EstimateTokens() = %d, want %d", got, c.want)
			}
		})
	}
}

// TestEstimateMessagesTokens 校验批量合计按条累加，空切片为 0。
func TestEstimateMessagesTokens(t *testing.T) {
	if got := EstimateMessagesTokens[*schema.Message](nil); got != 0 {
		t.Errorf("EstimateMessagesTokens(nil) = %d, want 0", got)
	}
	msgs := []*schema.Message{
		{Role: schema.User, Content: "你好"},
		{Role: schema.User, Content: "世界"},
	}
	if got := EstimateMessagesTokens(msgs); got != 4 {
		t.Errorf("EstimateMessagesTokens() = %d, want 4", got)
	}
}
