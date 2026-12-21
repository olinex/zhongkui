// 本文件实现推荐模型输出的解析与归一化：ParseNextSteps 先剥离代码围栏再按 {"steps":[...]} 或裸数组
// 解码条目，NormalizeNextSteps 统一清洗字段、按文本去重、限制条数并做契约校验。
package agent

import (
	"encoding/json"
	"strings"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// nextStepsMaxItems 单条回答最多保留的推荐项数量
const nextStepsMaxItems = 3

// errNextStepsParse 推荐响应无法解析为 JSON
var errNextStepsParse = errors.New("agent: cannot parse the next step response as JSON")

// nextStepsPayload 是推荐模型输出的 JSON 形状：
// {"steps":[{"title":"...","reason":"...","text":"..."}]}。
type nextStepsPayload struct {
	Steps []json.RawMessage `json:"steps"`
}

// ParseNextSteps 容错解析推荐模型输出：先去掉 ```json 代码围栏，再按 {"steps":[...]} 解析；
// 失败时退回裸数组解析。条目既接受 {"title","reason","text"} 对象，也接受纯字符串。
func ParseNextSteps(content string) ([]contract.NextStep, error) {
	trimmed := validator.StripJSONFence(content)
	if strings.TrimSpace(trimmed) == "" {
		return nil, errNextStepsEmpty
	}
	var payload nextStepsPayload
	if err := json.Unmarshal([]byte(trimmed), &payload); err == nil {
		return nextStepsFromRaw(payload.Steps), nil
	}
	var bare []json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &bare); err == nil {
		return nextStepsFromRaw(bare), nil
	}
	return nil, errNextStepsParse
}

// nextStepsFromRaw 把原始 JSON 条目解码为推荐项：字符串直接作为文本，对象取 title / reason /
// text 字段；无法识别的条目跳过，不使整份响应失败。
func nextStepsFromRaw(raw []json.RawMessage) []contract.NextStep {
	out := make([]contract.NextStep, 0, len(raw))
	for _, item := range raw {
		var text string
		if err := json.Unmarshal(item, &text); err == nil {
			out = append(out, contract.NextStep{Text: text})
			continue
		}
		var obj struct {
			Title  string `json:"title"`
			Text   string `json:"text"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(item, &obj); err != nil {
			continue
		}
		out = append(out, contract.NextStep{Title: obj.Title, Text: obj.Text, Reason: obj.Reason})
	}
	return out
}

// nextStepsFromContent 解析并归一化一次推荐输出：解析失败与契约校验失败都返回英文错误，由调用方
// 回传给模型重新生成。
func nextStepsFromContent(content string) ([]contract.NextStep, error) {
	items, err := ParseNextSteps(content)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return NormalizeNextSteps(items)
}

// NormalizeNextSteps 归一化推荐项：标题 / 文本 / 理由分别去首尾空白与包裹引号、折叠换行与连续空白，
// 文本为空时回退标题，按文本精确去重，最多保留 nextStepsMaxItems 条。归一化**不做长度截断**：任一
// 非空条目不满足 contract.NextStep 的 binding 标签（Text / Reason 必填，Title ≤ 24、Reason ≤ 64、
// Text ≤ 200 个字符）时返回英文错误，由调用方把错误回传给模型重新生成。首条标记为最推荐。
func NormalizeNextSteps(items []contract.NextStep) ([]contract.NextStep, error) {
	out := make([]contract.NextStep, 0, nextStepsMaxItems)
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		text := normalizeNextStepField(item.Text)
		title := normalizeNextStepField(item.Title)
		reason := normalizeNextStepField(item.Reason)
		if text == "" {
			text = title
		}
		// 完全空的条目是模型输出噪声（如空字符串），直接跳过；其余不合法取值一律报错。
		if text == "" && reason == "" && title == "" {
			continue
		}
		candidate := contract.NextStep{Title: title, Text: text, Reason: reason}
		if err := validator.Check(&candidate); err != nil {
			return nil, errors.Wrapf(err, "agent: next step #%d violates the contract", i+1)
		}
		if seen[text] {
			continue
		}
		seen[text] = true
		out = append(out, candidate)
		if len(out) >= nextStepsMaxItems {
			break
		}
	}
	if len(out) > 0 {
		out[0].Recommended = true
	}
	return out, nil
}

// normalizeNextStepField 规范化标题 / 文本 / 理由：去首尾空白、去包裹引号 / 反引号，折叠所有空白为
// 单空格；不做长度截断，长度约束由 contract.NextStep 的 binding 标签经 validator.Check 判定。
func normalizeNextStepField(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, "\"'`")
	value = strings.Join(strings.Fields(value), " ")
	return strings.TrimSpace(value)
}
