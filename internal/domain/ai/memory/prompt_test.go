package memory

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// TestPromptsCarryOptimizationSections 校验摘要、会话主题与记忆抽取的系统提示都带上了代码侧固定
// 段落（输出格式控制、冲突处理、示例与输出前自检），且渲染后不留模板残留：段落缺失即说明模板被改坏。
func TestPromptsCarryOptimizationSections(t *testing.T) {
	ctx := context.Background()
	params := aitest.Params(t, nil)
	cases := []struct {
		// name 环节名
		name string
		// build 构造系统提示
		build func() (string, error)
		// wants 必须出现的固定段落
		wants []string
	}{
		{
			name:  "summary",
			build: func() (string, error) { return systemText(summarySystemPrompt(ctx, params)) },
			wants: []string{"## 输出格式"},
		},
		{
			name:  "topic",
			build: func() (string, error) { return systemText(topicSystemPrompt(ctx, params)) },
			wants: []string{"## 输出格式"},
		},
		{
			name:  "extract",
			build: func() (string, error) { return systemText(extractSystemPrompt(ctx, params)) },
			wants: []string{extractFewShot, extractConflictHint, extractSelfCheckHint},
		},
	}
	for _, c := range cases {
		content, err := c.build()
		if err != nil {
			t.Fatalf("%s system prompt error = %v", c.name, err)
		}
		for _, want := range c.wants {
			if !strings.Contains(content, want) {
				t.Errorf("%s system prompt misses the fixed section %q", c.name, want)
			}
		}
		for _, token := range []string{"<no value>", "{{", "}}"} {
			if strings.Contains(content, token) {
				t.Errorf("%s system prompt carries the template residue %q", c.name, token)
			}
		}
	}
}

// TestExtractRetryPromptRenders 校验记忆抽取的重试消息模板能完整渲染：它把本次校验错误原样回传，
// 要求模型重写完整 JSON。
func TestExtractRetryPromptRenders(t *testing.T) {
	message, err := buildExtractRetryPrompt(context.Background(), "memories[0].content is empty")
	if err != nil {
		t.Fatalf("buildExtractRetryPrompt() error = %v", err)
	}
	for _, want := range []string{"memories[0].content is empty", `{"memories":[{"kind":"fact"`} {
		if !strings.Contains(message.Content, want) {
			t.Errorf("extract retry prompt missing %q: %q", want, message.Content)
		}
	}
	for _, token := range []string{"<no value>", "{{", "}}"} {
		if strings.Contains(message.Content, token) {
			t.Errorf("extract retry prompt carries the template residue %q", token)
		}
	}
}

// systemText 取出系统消息正文，便于断言固定段落。
func systemText(message *schema.Message, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return message.Content, nil
}
