// 本文件承载技能正文的长度约束与截断原语：创建 / 更新技能、内置技能守卫与提示词组装处共用同一份
// ContentLimits（rune 与估算 token 双阈值），超限时创建被拒绝、组装被截断并告警。
package skill

import (
	"strings"
	"text/template"
	"unicode/utf8"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// ContentTruncationMarker 是技能正文被截断时追加的固定标记：让模型明确知道正文不完整，而不是
// 把截断处当作完整内容继续推理。标记本身不计入长度阈值。
const ContentTruncationMarker = "\n\n……（技能正文超出长度上限，已截断）"

// builtinContentVars 是内置技能正文模板的渲染数据：字段名即正文中的模板变量。
type builtinContentVars struct {
	// MaxContentRunes 技能正文的 rune 上限（参数 skill.maxContentRunes）
	MaxContentRunes int
}

// RenderBuiltinContent 渲染内置技能正文模板：正文是代码声明、语法由守卫测试校验，模板变量只有
// {{.MaxContentRunes}}；不含模板动作时原样返回。仅内置正文进入本函数，租户自定义正文不做模板解析。
// 模板语法错误或引用未知变量时返回英文错误。
func RenderBuiltinContent(content string, maxContentRunes int) (string, error) {
	if !strings.Contains(content, "{{") {
		return content, nil
	}
	tpl, err := template.New("builtin-skill-content").Option("missingkey=error").Parse(content)
	if err != nil {
		return "", errors.WithStack(err)
	}
	var out strings.Builder
	if err := tpl.Execute(&out, builtinContentVars{MaxContentRunes: maxContentRunes}); err != nil {
		return "", errors.WithStack(err)
	}
	return out.String(), nil
}

// ContentLimits 是技能正文的双阈值：rune 数上限与估算 token 上限。任一阈值非正数表示不限制该
// 维度；创建 / 更新与组装截断共用同一份取值，避免两处口径漂移。
type ContentLimits struct {
	// MaxRunes 正文的 rune 数上限（参数 skill.maxContentRunes）
	MaxRunes int
	// MaxTokens 正文的估算 token 上限（参数 agent.skillReserveTokens，并作为预算中的技能段预留）
	MaxTokens int
}

// ValidateContent 校验技能正文：空白视为未填写；rune 数超过 MaxRunes 或估算 token 超过 MaxTokens
// 时返回带实测值与上限的英文错误。创建 / 更新技能与内置技能守卫共用本函数。
func ValidateContent(content string, limits ContentLimits) error {
	if strings.TrimSpace(content) == "" {
		return errors.New("skill: the content must not be blank")
	}
	if limits.MaxRunes > 0 {
		if n := utf8.RuneCountInString(content); n > limits.MaxRunes {
			return errors.Newf("skill: the content carries %d runes, more than the limit %d", n, limits.MaxRunes)
		}
	}
	if limits.MaxTokens > 0 {
		if n := llm.EstimateTokens(content); n > limits.MaxTokens {
			return errors.Newf("skill: the content is estimated at %d tokens, more than the limit %d", n, limits.MaxTokens)
		}
	}
	return nil
}

// TruncateContent 按 ContentLimits 截断技能正文，返回截断后的正文与是否发生截断：先按 rune 上限
// 切（保持 UTF-8 边界），再按估算 token 上限切；任一处发生截断时追加 ContentTruncationMarker。
// 未超限时原样返回。
func TruncateContent(content string, limits ContentLimits) (string, bool) {
	truncated := false
	out := content
	if limits.MaxRunes > 0 {
		if runes := []rune(out); len(runes) > limits.MaxRunes {
			out = string(runes[:limits.MaxRunes])
			truncated = true
		}
	}
	if limits.MaxTokens > 0 && llm.EstimateTokens(out) > limits.MaxTokens {
		head, _ := llm.CutByTokenBudget(out, limits.MaxTokens)
		out = head
		truncated = true
	}
	if !truncated {
		return content, false
	}
	return strings.TrimRight(out, " \t\r\n") + ContentTruncationMarker, true
}
