// 本文件实现答案级评测：把检索载荷与问题一起送入与重排同档位的对话模型生成答案，再按归一化
// 精确匹配给金标答案打分。答案级指标只回答「注入的上下文是否足以支撑正确答案」，不引入额外的
// LLM judge，故评测结果可复现、可门禁。
package rag

import (
	// 标准库
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	// 第三方
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

const (
	// answerSystemPrompt 是答案级评测的系统提示：只依据检索上下文作答、只输出答案本身。
	answerSystemPrompt = "你是知识库问答助手。只能依据用户给出的检索上下文作答，不得使用上下文之外的知识，" +
		"不得推测或编造；上下文不足以回答时只输出“无法确定”。只输出答案本身（一个数值或短语），" +
		"不要解释、不要重复问题、不要输出推导过程。"
	// answerUserTemplate 是答案级评测的用户消息模板：第一段为工具结果载荷原文（与注入模型上下文
	// 完全同一口径），第二段为问题。
	answerUserTemplate = "检索上下文：\n%s\n\n问题：%s"
)

// answerResult 是一次答案生成的产出：答案原文、token 用量、耗时与用量是否来自估算。
type answerResult struct {
	// text 模型输出（已去首尾空白）
	text string
	// promptTokens 提示词 token
	promptTokens int
	// completionTokens 回复 token
	completionTokens int
	// estimated 用量是否为估算值（模型未回传 usage）
	estimated bool
	// elapsed 模型调用耗时
	elapsed time.Duration
}

// generateAnswer 调用对话模型生成一次答案：温度固定为 0 以压掉采样抖动，payload 为
// tools.RenderKnowledgeSearchResult 产出的载荷原文，与注入生产模型的上下文同一口径。
func generateAnswer(ctx context.Context, chat llmaccess.ChatGenerator, question, payload string) (answerResult, error) {
	messages := []*schema.Message{
		schema.SystemMessage(answerSystemPrompt),
		schema.UserMessage(fmt.Sprintf(answerUserTemplate, payload, question)),
	}
	start := time.Now()
	resp, err := chat.Generate(ctx, messages, append([]model.Option{model.WithTemperature(0)}, llm.NoThinkingOptions(chat)...)...)
	if err != nil {
		return answerResult{elapsed: time.Since(start)}, errors.WithStack(err)
	}
	result := answerResult{elapsed: time.Since(start)}
	if resp == nil {
		return result, errors.New("rag: answer model returned no message")
	}
	result.text = strings.TrimSpace(resp.Content)
	if resp.ResponseMeta != nil && resp.ResponseMeta.Usage != nil {
		result.promptTokens = resp.ResponseMeta.Usage.PromptTokens
		result.completionTokens = resp.ResponseMeta.Usage.CompletionTokens
		return result, nil
	}
	// 模型未回传 usage 时按提示词与实际回复估算，与重排的用量估算口径一致
	result.estimated = true
	for _, message := range messages {
		if message != nil {
			result.promptTokens += llm.EstimateTokens(message.Content)
		}
	}
	result.completionTokens = llm.EstimateTokens(result.text)
	return result, nil
}

// answerMatches 判定模型答案是否命中金标答案：归一化后相等即算命中；金标为纯数值时再按答案中的
// 数值精确比对（允许模型附带单位与说明），避免因表述差异把正确数值判错。
func answerMatches(answer, gold string) bool {
	if strings.TrimSpace(answer) == "" || strings.TrimSpace(gold) == "" {
		return false
	}
	if normalizeAnswer(answer) == normalizeAnswer(gold) {
		return true
	}
	goldValue, ok := parseAnswerNumber(gold)
	if !ok {
		return false
	}
	for _, value := range numbersOf(answer) {
		if value == goldValue {
			return true
		}
	}
	return false
}

// normalizeAnswer 归一化答案文本：转小写并去掉空白与标点符号，使「1,030 立方米每小时」与
// 「1030」在文本层面可比。
func normalizeAnswer(text string) string {
	var builder strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

// numbersOf 抽取文本中的数值 token（连续数字，可含小数点与千分位分隔符），其余字符一律跳过。
func numbersOf(text string) []float64 {
	runes := []rune(text)
	values := make([]float64, 0, 2)
	var builder strings.Builder
	flush := func() {
		if builder.Len() == 0 {
			return
		}
		if value, err := strconv.ParseFloat(builder.String(), 64); err == nil {
			values = append(values, value)
		}
		builder.Reset()
	}
	for i, r := range runes {
		switch {
		case unicode.IsDigit(r):
			builder.WriteRune(r)
		case r == '.' && builder.Len() > 0:
			builder.WriteRune(r)
		case isThousandsSeparator(r) && builder.Len() > 0 && i+1 < len(runes) && unicode.IsDigit(runes[i+1]):
			// 千分位分隔符（1,030）：后面紧跟数字时视为同一数值的一部分，不断开
		default:
			flush()
		}
	}
	flush()
	return values
}

// isThousandsSeparator 报告 r 是否为数值中的千分位分隔符（半角或全角逗号）。
func isThousandsSeparator(r rune) bool {
	return r == ',' || r == '，'
}

// parseAnswerNumber 把金标答案解析为数值：只接受「可选负号 + 数字 + 可选小数」的纯数值形态，
// 带单位或文字的答案返回 ok=false（此时只按文本归一化比对）。
func parseAnswerNumber(gold string) (float64, bool) {
	trimmed := strings.TrimSpace(gold)
	if trimmed == "" {
		return 0, false
	}
	value, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}
