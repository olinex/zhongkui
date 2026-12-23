// 本文件实现工具结果的结构化裁剪：按字节预算保留可解析的 JSON 骨架与 truncated 标记，数组按元素
// 丢弃而不是切断字符串。运行期降级与检索展开预算共用这一实现，保证任何被裁剪的载荷仍可被模型解析。
package budget

import (
	"encoding/json"
)

// truncateHeadBytes 是裁剪占位携带的原文前缀长度上限（字节）。
const truncateHeadBytes = 512

// TrimJSON 按字节预算裁剪一段 JSON 工具结果：
//   - 未超预算时原样返回；
//   - 数组按元素丢弃（每次丢弃最大数组的末尾一半），对象保留键骨架并补 truncated / originalBytes；
//   - 数组根被包成 {truncated, originalBytes, items}，标量根退化为带 value 的占位对象；
//   - 输入不是合法 JSON、或对象内没有可丢弃的数组时，退化为带说明与 head 的占位对象。
//
// 返回值恒为合法 JSON；预算非正数时视为不裁剪。预算过小、连占位都放不下时返回最小占位
// {"truncated":true}，仍保持可解析。
func TrimJSON(raw string, budget int) string {
	if budget <= 0 || len(raw) <= budget {
		return raw
	}
	var value any
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return marshalPlaceholder(raw, budget)
	}
	value = markTruncated(value, len(raw))
	for {
		encoded, err := json.Marshal(value)
		if err == nil && len(encoded) <= budget {
			return string(encoded)
		}
		next, dropped := dropLargestArray(value)
		if !dropped {
			break
		}
		value = next
	}
	return marshalPlaceholder(raw, budget)
}

// markTruncated 给已解析的值补截断标记：对象根就地加字段，数组根包一层 items，标量根包成 value。
func markTruncated(value any, originalBytes int) any {
	root, ok := value.(map[string]any)
	if !ok {
		if items, isArray := value.([]any); isArray {
			root = map[string]any{"items": items}
		} else {
			root = map[string]any{"value": value}
		}
	}
	root["truncated"] = true
	root["originalBytes"] = originalBytes
	return root
}

// dropLargestArray 深度优先找到第一个非空数组并丢弃其后一半元素，返回改造后的值与是否发生丢弃。
func dropLargestArray(value any) (any, bool) {
	switch node := value.(type) {
	case []any:
		if len(node) == 0 {
			return value, false
		}
		return node[:len(node)/2], true
	case map[string]any:
		for key, child := range node {
			trimmed, dropped := dropLargestArray(child)
			if dropped {
				node[key] = trimmed
				return node, true
			}
		}
	}
	return value, false
}

// marshalPlaceholder 为非 JSON 或无法结构化的输入构造占位对象：保留截断标记、原文字节数与 head；
// 预算过小时先去掉 head，再退化为最小占位。
func marshalPlaceholder(raw string, budget int) string {
	head := raw
	if len(head) > truncateHeadBytes {
		head = head[:truncateHeadBytes]
	}
	placeholder := map[string]any{
		"truncated":     true,
		"originalBytes": len(raw),
		"head":          head,
	}
	if encoded, err := json.Marshal(placeholder); err == nil && len(encoded) <= budget {
		return string(encoded)
	}
	delete(placeholder, "head")
	if encoded, err := json.Marshal(placeholder); err == nil && len(encoded) <= budget {
		return string(encoded)
	}
	return `{"truncated":true}`
}
