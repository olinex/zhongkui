// 本文件守卫提示词分层边界：代码侧模板必须能完整渲染（无未注入变量残留），固定段落必须保留解析
// 契约标记，库内可编辑正文不得携带代码侧协议标记或模板变量。
package agent

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
)

// TestPromptTemplatesRenderAllSections 校验所有可选段落同时出现时模板仍能完整渲染：产物不得含
// 未注入变量的痕迹（<no value>）或残留模板语法。本测试是「模板变量漏传」的守卫。
func TestPromptTemplatesRenderAllSections(t *testing.T) {
	params := mustParams(t, nil)
	rc := RunContext[*schema.Message]{
		Request: Request{
			Query:            "如何排查这条告警？",
			AgentKind:        models.AgentKindGeneral,
			SessionID:        1,
			SkillName:        "traffic-triager",
			SkillDescription: "按五元组排查流量",
			SkillContent:     "先看五元组，再下钻 HTTP 传输",
			SystemHint:       "只输出 Markdown 正文",
			BusinessData:     contract.BusinessData{"flow": "tcp"},
		},
		Summary:  "既有摘要",
		Memories: []contract.MemoryHit{{Kind: models.MemoryKindFact, Title: "偏好", Content: "用户偏好中文"}},
		History:  []*schema.Message{schema.UserMessage("上一轮提问")},
	}
	messages, err := buildModelInput[*schema.Message](t.Context(), params, rc)
	if err != nil {
		t.Fatalf("buildModelInput() error = %v", err)
	}
	assertNoTemplateResidue(t, messages)

	joined := joinMessageContents(messages)
	for _, want := range []string{
		agentCapabilityHint,
		agentCitationHint,
		agentNextStepsHint,
		agentBusinessSectionTitle,
		agentQuestionSectionTitle,
		"## 当前技能",
		"## 会话摘要",
		"## 长期记忆",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("assembled messages miss the fixed section %q", want)
		}
	}
}

// TestNextStepsPromptsRenderWithoutResidue 校验推荐下一步的首次请求与重试请求模板都能完整渲染。
func TestNextStepsPromptsRenderWithoutResidue(t *testing.T) {
	userMessage, err := buildNextStepsPrompt[*schema.Message](
		t.Context(), "摘要", []*schema.Message{schema.UserMessage("hi")}, "提问", "回答")
	if err != nil {
		t.Fatalf("buildNextStepsPrompt() error = %v", err)
	}
	assertNoTemplateResidue(t, []*schema.Message{userMessage})

	retry, err := renderTemplateMessage[*schema.Message](t.Context(), false, nextStepsRetryPromptTemplate, map[string]any{
		"Cause":     "title too long",
		"TitleMax":  contract.NextStepTitleMaxLength,
		"ReasonMax": contract.NextStepReasonMaxLength,
		"TextMax":   contract.NextStepTextMaxLength,
	})
	if err != nil {
		t.Fatalf("next steps retry render error = %v", err)
	}
	assertNoTemplateResidue(t, []*schema.Message{retry})
}

// TestFixedPromptContracts 校验代码侧固定段落仍携带解析契约标记：内联下一步标记与来源编号约定
// 一旦被移除，解析器与引用清洗会静默失效，故由本测试锁定。
func TestFixedPromptContracts(t *testing.T) {
	if !strings.Contains(agentNextStepsHint, nextStepsInlineOpen) || !strings.Contains(agentNextStepsHint, nextStepsInlineClose) {
		t.Errorf("next steps hint lost the inline markers: %q", agentNextStepsHint)
	}
	if !strings.Contains(agentCitationHint, "[n]") {
		t.Errorf("citation hint lost the citation marker: %q", agentCitationHint)
	}
}

// fixturePromptPattern 匹配 002_fixtures.sql 中的提示词参数行：键以 SystemPrompt 结尾，正文用
// $$ 包裹，行结构固定为「( 键, $$正文$$ )」。
var fixturePromptPattern = regexp.MustCompile(`(?s)\(\s*'([a-zA-Z0-9_.]+SystemPrompt)',\s*\n\s*\$\$(.*?)\$\$\s*\n\s*\)`)

// TestFixturePromptsCarryNoProtocolTokens 校验库内可编辑提示词正文不携带代码侧协议：内联下一步
// 标记、模板变量语法与未渲染痕迹都必须留在代码固定段落，正文出现即说明分层被打破。
func TestFixturePromptsCarryNoProtocolTokens(t *testing.T) {
	raw, err := os.ReadFile("../../../migrations/core/002_fixtures.sql")
	if err != nil {
		t.Fatalf("read fixtures error = %v", err)
	}
	matches := fixturePromptPattern.FindAllStringSubmatch(string(raw), -1)
	if len(matches) < 10 {
		t.Fatalf("parsed %d prompt fixtures, want at least 10 (fixture format changed?)", len(matches))
	}
	for _, match := range matches {
		key, body := match[1], match[2]
		for _, token := range []string{nextStepsInlineOpen, "{{", "<no value>"} {
			if strings.Contains(body, token) {
				t.Errorf("fixture prompt %s carries the code-side token %q", key, token)
			}
		}
	}
}

// TestAgentPromptsCarryOptimizationSections 校验主对话、审核分级与下一步推荐的系统提示都带上了
// 输出格式控制、冲突处理、示例与输出前自检段：这些段落由代码侧固定维护，缺失即说明模板被改坏。
func TestAgentPromptsCarryOptimizationSections(t *testing.T) {
	params := mustParams(t, nil)
	for _, kind := range []models.AgentKind{models.AgentKindGeneral, models.AgentKindRego} {
		rc := RunContext[*schema.Message]{
			Request: Request{Query: "如何排查这条告警？", AgentKind: kind, SessionID: 1},
		}
		messages, err := buildModelInput[*schema.Message](t.Context(), params, rc)
		if err != nil {
			t.Fatalf("buildModelInput(%s) error = %v", kind, err)
		}
		joined := joinMessageContents(messages)
		for _, want := range []string{"## 输出格式", "## 冲突处理", "## 示例", "## 输出前自检"} {
			if !strings.Contains(joined, want) {
				t.Errorf("system prompt of %s misses the fixed section %q", kind, want)
			}
		}
		wantContract := outputContractForAgentKind(kind)
		if !strings.Contains(joined, wantContract) {
			t.Errorf("system prompt of %s misses the output contract of its kind", kind)
		}
	}

	auditor := newAuditor(auditorDeps{Params: params})
	auditMessage, err := auditor.buildSystemPrompt(t.Context())
	if err != nil {
		t.Fatalf("auditor.buildSystemPrompt() error = %v", err)
	}
	for _, want := range []string{auditFewShot, auditSelfCheckHint} {
		if !strings.Contains(auditMessage.Content, want) {
			t.Errorf("audit system prompt misses the fixed section %q", want)
		}
	}

	nextStepsMessage, err := buildNextStepsSystemPrompt(t.Context(), params)
	if err != nil {
		t.Fatalf("buildNextStepsSystemPrompt() error = %v", err)
	}
	for _, want := range []string{nextStepsFieldsHint, nextStepsFewShot, nextStepsSelfCheckHint} {
		if !strings.Contains(nextStepsMessage.Content, want) {
			t.Errorf("next steps system prompt misses the fixed section %q", want)
		}
	}
}

// assertNoTemplateResidue 校验消息内容不含未注入变量痕迹或残留模板语法。
func assertNoTemplateResidue(t *testing.T, messages []*schema.Message) {
	t.Helper()
	for _, message := range messages {
		if message == nil {
			continue
		}
		for _, token := range []string{"<no value>", "{{", "}}"} {
			if strings.Contains(message.Content, token) {
				t.Errorf("rendered message carries the template residue %q: %q", token, message.Content)
			}
		}
	}
}

// joinMessageContents 拼接全部消息正文，供跨消息的固定段落断言使用。
func joinMessageContents(messages []*schema.Message) string {
	var builder strings.Builder
	for _, message := range messages {
		if message == nil {
			continue
		}
		builder.WriteString(message.Content)
		builder.WriteString("\n")
	}
	return builder.String()
}
