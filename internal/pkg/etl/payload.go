package etl

import (
	// 标准库
	"encoding/json"

	// 第三方
	"github.com/creasty/defaults"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// DecodePayload 把直投任务载荷反序列化到带 default / binding 标签的 T：
// 先 defaults.Set 填入 default 标签声明的默认值，再用载荷覆盖，最后经 validator.Check 校验 binding 标签。
// 空载荷视为全部使用默认值；必填字段缺失或取值非法时返回错误，调用方不得静默回退。
func DecodePayload[T any](raw []byte) (T, error) {
	var out T
	if err := defaults.Set(&out); err != nil {
		return out, errors.WithStack(err)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			return out, errors.WithStack(err)
		}
	}
	if err := validator.Check(&out); err != nil {
		return out, errors.WithStack(err)
	}
	return out, nil
}
