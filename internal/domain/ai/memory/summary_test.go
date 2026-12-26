package memory

import (
	"context"
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// TestMemoryPromptBuildersCarryNoTemplateResidue 校验摘要与转录模板渲染后不留未注入变量：
// 出现 <no value> 或模板语法残留即说明模板变量漏传。
func TestMemoryPromptBuildersCarryNoTemplateResidue(t *testing.T) {
	ctx := context.Background()
	evicted := []*ai.AgentMessage{evictedMessage("hello world")}
	summaryMessage, err := buildSummaryPrompt(ctx, "既有摘要", evicted, 100)
	if err != nil {
		t.Fatalf("buildSummaryPrompt() error = %v", err)
	}
	transcriptMessage, err := buildMessageTranscript(ctx, evicted, 100)
	if err != nil {
		t.Fatalf("buildMessageTranscript() error = %v", err)
	}
	for name, content := range map[string]string{
		"summary":    summaryMessage.Content,
		"transcript": transcriptMessage.Content,
	} {
		for _, token := range []string{"<no value>", "{{", "}}"} {
			if strings.Contains(content, token) {
				t.Errorf("%s carries the template residue %q: %q", name, token, content)
			}
		}
	}
}

// evictedMessage 构造一条带明文正文的持久化消息，供字节折算估算使用。
func evictedMessage(content string) *ai.AgentMessage {
	return &ai.AgentMessage{Role: models.MessageRoleUser, Content: serializer.NewCrypto([]byte(content))}
}

// TestEstimatedTokensByBytesUsesRatio 校验字节折算使用传入的折算比，非正数时回落默认经验比：
// 折叠内容渲染为「role: content\n」（18 字节），与新摘要（12 字节）差 −6 字节。
func TestEstimatedTokensByBytesUsesRatio(t *testing.T) {
	evicted := []*ai.AgentMessage{evictedMessage("hello world")}
	summary := "summary text"
	cases := []struct {
		name          string
		bytesPerToken float64
		want          int
	}{
		// −6 字节 ÷ 3 = −2 token
		{name: "按 3 字节折算", bytesPerToken: 3, want: 998},
		// −6 字节 ÷ 6 = −1 token
		{name: "按 6 字节折算", bytesPerToken: 6, want: 999},
		// 非正数回落默认经验比 3
		{name: "折算比缺省", bytesPerToken: 0, want: 998},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := EstimatedTokensByBytes(1000, evicted, summary, 0, c.bytesPerToken); got != c.want {
				t.Errorf("EstimatedTokensByBytes() = %d, want %d", got, c.want)
			}
		})
	}
}

// TestEstimatedTokensByBytesRejectsNonReduction 校验不构成缩减的折算返回 0（不给出无意义估值），
// 与折算比的取值无关。
func TestEstimatedTokensByBytesRejectsNonReduction(t *testing.T) {
	evicted := []*ai.AgentMessage{evictedMessage("hi")}
	if got := EstimatedTokensByBytes(1000, evicted, "a much longer summary text than the folded content", 0, 3); got != 0 {
		t.Errorf("EstimatedTokensByBytes() = %d, want 0 when the summary is not shorter than the folded content", got)
	}
	if got := EstimatedTokensByBytes(0, evicted, "", 0, 3); got != 0 {
		t.Errorf("EstimatedTokensByBytes() = %d, want 0 without a baseline", got)
	}
}
