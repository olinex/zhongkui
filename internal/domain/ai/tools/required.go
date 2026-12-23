// 本文件提供工具调用的必填参数校验：按装配时下发给模型的 schema 的 required 列表，在执行前拒绝
// 缺参或半截参数的调用，并以结构化错误回灌给模型自行重试。参数完整性不再依赖模型自声明字段。
package tools

import (
	"encoding/json"
	"strings"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// ValidateRequired 按工具 schema 的顶层 required 列表校验一次调用的入参：入参不是 JSON 对象，
// 或任一必填键缺失 / 为空值（null、空串、空数组、空对象）时返回结构化英文错误；无必填项或工具
// 无 schema 时直接通过。schema 自身非法属编程缺陷，同样以错误返回（不静默放行）。
func ValidateRequired(info *schema.ToolInfo, arguments string) error {
	if info == nil || info.ParamsOneOf == nil {
		return nil
	}
	js, err := info.ParamsOneOf.ToJSONSchema()
	if err != nil {
		return errors.Wrapf(err, "tool %q: the declared parameter schema is invalid", info.Name)
	}
	if js == nil || len(js.Required) == 0 {
		return nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(arguments), &object); err != nil {
		return errors.Newf("tool %q: the arguments are not a valid JSON object: %v", info.Name, err)
	}
	missing := make([]string, 0, len(js.Required))
	for _, key := range js.Required {
		raw, ok := object[key]
		if !ok || isBlankJSON(raw) {
			missing = append(missing, key)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return errors.Newf("tool %q: missing required arguments: %s; re-issue the same call with every required field in full",
		info.Name, strings.Join(missing, ", "))
}

// isBlankJSON 判断一个 JSON 片段是否为空值：null、空串、空数组与空对象都视为「未提供」。
func isBlankJSON(raw json.RawMessage) bool {
	switch strings.TrimSpace(string(raw)) {
	case "", "null", `""`, "[]", "{}":
		return true
	default:
		return false
	}
}
