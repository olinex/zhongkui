package tagengine

import (
	"encoding/json"
	"reflect"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// extractTenant 从目标实例中提取所属租户。
// 优先读取 TenantName 字符串字段（GORM 模型以嵌入 Struct 形式表达 Tenant 关联，
// 真正的租户字符串在 TenantName 列上）；其次尝试 Tenant 字段若其本身为字符串
// （无 TenantName 的简单模型），任一字段缺失/为空串时回退到全局默认租户
// base.DefaultTenant，保证未显式归属租户的数据落入默认租户的规则分组。
func extractTenant(target any) string {
	v := reflect.ValueOf(target)
	for v.IsValid() && (v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface) {
		if v.IsNil() {
			return base.DefaultTenant
		}
		v = v.Elem()
	}
	if !v.IsValid() || v.Kind() != reflect.Struct {
		return base.DefaultTenant
	}
	for _, name := range []string{"TenantName", "Tenant"} {
		field := v.FieldByName(name)
		if field.IsValid() && field.Kind() == reflect.String {
			if ns := field.String(); ns != "" {
				return ns
			}
		}
	}
	return base.DefaultTenant
}

// BuildInput 构建规则评估的输入文档。
// 目标模型实现 Inputer 接口时使用其自定义文档；否则将结构体 JSON 序列化
// 后反序列化为 map 作为输入文档（字段名即 json tag）。
// 敏感字段不出现在规则可见的输入文档中（从 map 中剔除），明文只能经内置函数
// crypto.reveal(field) 获取：
//   - serializer.Crypto（crypto tag）：密文 / 明文均不暴露；
//   - serializer.S3Crypto（s3crypto tag）：S3 对象键不暴露；
//   - serializer.Hash 保持不可解密的 HMAC 摘要（不属于敏感明文）。
func BuildInput(target any) (map[string]any, error) {
	if inputer, ok := target.(Inputer); ok {
		return inputer.TagRecogInput()
	}
	raw, err := json.Marshal(target)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	var input map[string]any
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, errors.WithStack(err)
	}
	typeKey, err := utils.TypeKey(target)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 类型键由反射推导，可能是任意模型：按全局模型键传入，敏感字段计划对未注册模型降级为空计划，
	// 不做收窄（收窄会在语义上断言「它一定是可打标模型」）。
	return WithoutSensitiveFields(models.ModelKey(typeKey), input), nil
}
