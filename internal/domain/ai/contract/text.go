// 本文件提供文本截断工具与模型 JSON 响应的统一解析入口：截断按 rune（TruncateText）或 UTF-8
// 字节（TruncateBytes）两种语义供各调用点复用；解析入口剥离首尾代码围栏后反序列化为目标类型，
// 失败时按调用点标签给出截断错误文案。
package contract

import (
	"encoding/json"
	"unicode/utf8"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// TruncateText 按 rune 截断字符串到不超过 max 个字符，超限时追加 "..."；max 非正数或未超限时原样返回。
func TruncateText(s string, max int) string {
	if max <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}

// TruncateBytes 把字符串按 UTF-8 rune 边界截断到不超过 max 字节（max 非正数时不截断），
// 发生截断时追加 "..."，保证不产生残缺的多字节字符。与 TruncateText（rune 语义）不同，
// 本函数以字节为限，用于限制工具结果对模型上下文的占用。
func TruncateBytes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	// 从 max 处向前回退到 rune 边界，避免切断多字节字符。
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}

// ParseJSONResponse 去掉首尾 ```json 代码围栏后把 content 解析为 T。label 描述调用点
// （如 "dry-run: cannot parse chunk relevance response"）；解析失败时返回的错误文本为
// "<label> as JSON: <响应前 200 字符>"，供各调用点统一容错文案。
func ParseJSONResponse[T any](content, label string) (T, error) {
	var out T
	body := validator.StripJSONFence(content)
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		// 错误文案回显的原始响应按 rune 截断到 200 字符，避免超长模型输出污染日志。
		return out, errors.Newf("%s as JSON: %q", label, TruncateText(body, 200))
	}
	return out, nil
}
