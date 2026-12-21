// 本文件承载报告计划的准入资格判定与输入值编解码：偏置键类型校验、技能资格判定、必填输入检查，
// 以及技能输入实参与 input_values JSON 列之间的相互转换。
package report

import (
	"encoding/json"
	"strings"

	"gorm.io/datatypes"

	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// ValidatePlanBias 校验计划偏置输入：键必须在技能固定参数或输入字段内，禁止覆盖运行时的
// nowTime，值须与原字段的 JSON 类型一致（输入字段按字段类型，固定字段按现有值的 JSON 类型），
// timeOffset/timeWindow 覆盖后仍须能解析为合法时长且 timeWindow > 0。违规返回包装后的
// ErrInputInvalid，供创建/更新计划与运行期复用。
func ValidatePlanBias(skill *modelsai.AgentSkill, values map[string]json.RawMessage) error {
	if skill == nil {
		return ErrInputInvalid
	}
	fixedFields, err := modelsai.ParseSkillFixedFields(skill.FixedFields)
	if err != nil {
		return ErrInputInvalid
	}
	inputFields, err := modelsai.ParseSkillInputFields(skill.InputFields)
	if err != nil {
		return ErrInputInvalid
	}
	inputByName := make(map[string]modelsai.SkillInputField, len(inputFields))
	for _, field := range inputFields {
		inputByName[field.Name] = field
	}
	for key, value := range values {
		if key == modelsai.SkillInputFieldNameNowTime {
			return errors.Wrapf(ErrInputInvalid, "input key %q is injected at runtime and cannot be overridden", key)
		}
		if field, ok := inputByName[key]; ok {
			if !modelsai.InputFieldAcceptsJSON(field.Type, value) {
				kind, kindErr := validator.JSONValueKind(value)
				if kindErr != nil {
					kind = validator.JSONKindInvalid
				}
				return errors.Wrapf(ErrInputInvalid,
					"input key %q expects a %s value, got %s", key, field.Type, kind)
			}
			continue
		}
		existing, ok := fixedFields[key]
		if !ok {
			return errors.Wrapf(ErrInputInvalid, "input key %q is neither a fixed field nor an input field of the skill", key)
		}
		kind, err := validator.JSONValueKind(value)
		if err != nil {
			return errors.Wrapf(ErrInputInvalid, "input key %q has an invalid JSON value", key)
		}
		existingKind, err := validator.JSONValueKind(existing)
		if err != nil {
			return ErrInputInvalid
		}
		if kind != existingKind {
			return errors.Wrapf(ErrInputInvalid,
				"input key %q expects a %s value, got %s", key, existingKind, kind)
		}
	}
	merged := modelsai.MergeParameters(fixedFields, values)
	if _, err := modelsai.ParsePeriodicWindowFromFields(merged); err != nil {
		return errors.Wrapf(ErrInputInvalid, "merged periodic window is invalid: %v", err)
	}
	return nil
}

// skillEligible 判断技能是否满足周期报告资格：固定参数能解析出合法的 timeOffset/timeWindow，
// 且输入字段恰好含一个 name=nowTime、type=date 的字段。解析失败视为不合格。
func skillEligible(skill *modelsai.AgentSkill) bool {
	fixedFields, err := modelsai.ParseSkillFixedFields(skill.FixedFields)
	if err != nil {
		return false
	}
	if _, err := modelsai.ParsePeriodicWindowFromFields(fixedFields); err != nil {
		return false
	}
	inputFields, err := modelsai.ParseSkillInputFields(skill.InputFields)
	if err != nil {
		return false
	}
	count := 0
	for _, field := range inputFields {
		if field.Name != modelsai.SkillInputFieldNameNowTime {
			continue
		}
		if field.Type != models.SkillInputFieldTypeDate {
			return false
		}
		count++
	}
	return count == 1
}

// requiredInputPresent 判断必填输入是否已提供：缺失或 JSON null 视为未提供；string 类型还要求
// 非空字符串（非字符串值交由偏置类型校验拒绝），其余类型只要存在且非 null 即视为已提供。
func requiredInputPresent(field modelsai.SkillInputField, values map[string]json.RawMessage) bool {
	raw, ok := values[field.Name]
	if !ok {
		return false
	}
	kind, err := validator.JSONValueKind(raw)
	if err != nil || kind == validator.JSONKindNull {
		return false
	}
	if field.Type == models.SkillInputFieldTypeString {
		var text string
		if err := json.Unmarshal(raw, &text); err == nil {
			return strings.TrimSpace(text) != ""
		}
	}
	return true
}

// DecodeInputValues 把报告计划 input_values 列的 JSON 解码为带类型的键值映射：空值（nil 或空串）
// 与 JSON null 返回非 nil 的空 map；非 JSON 对象或非法 JSON 返回英文错误。值以 json.RawMessage
// 承载，保留数字、布尔、字符串、对象与数组的原始类型。
func DecodeInputValues(raw datatypes.JSON) (map[string]json.RawMessage, error) {
	values := make(map[string]json.RawMessage)
	if _, err := validator.DecodeOptionalObject(string(raw), &values); err != nil {
		return nil, errors.Newf("periodic-report: input values must be a JSON object: %v", err)
	}
	if values == nil {
		values = make(map[string]json.RawMessage)
	}
	return values, nil
}

// encodeInputValues 把技能输入实参编码为 JSON 对象；nil 或空映射编码为空对象。
func encodeInputValues(values map[string]json.RawMessage) (datatypes.JSON, error) {
	if len(values) == 0 {
		return datatypes.JSON([]byte("{}")), nil
	}
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return datatypes.JSON(raw), nil
}
