package pipeline

import (
	// 标准库
	"encoding/json"
	"time"

	// 第三方
	"github.com/creasty/defaults"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// NoPayload 表示任务没有固定参数，只消费游标时间点；配合 DecodeCursorTaskPayload 统一校验 triggerAt。
type NoPayload struct{}

// DecodeCursorTaskPayload 解析游标任务载荷，并把固定参数解码到带 default / binding 标签的 T：
// 先 defaults.Set 填入 default 标签声明的默认值，再用载荷中的固定参数覆盖，最后经 validator.Check
// 校验 binding 标签。空载荷、缺失 triggerAt、参数形态非法或校验失败均返回错误，调用方不得静默回退。
func DecodeCursorTaskPayload[T any](raw []byte) (time.Time, T, error) {
	var out T
	if len(raw) == 0 {
		return time.Time{}, out, errors.New("cursor task payload is empty")
	}
	triggerAt, params, err := ParseCursorTaskPayload(raw)
	if err != nil {
		return triggerAt, out, errors.WithStack(err)
	}
	if triggerAt.IsZero() {
		return triggerAt, out, errors.New("cursor task payload is missing triggerAt")
	}
	if err := defaults.Set(&out); err != nil {
		return triggerAt, out, errors.WithStack(err)
	}
	if len(params) > 0 {
		encoded, err := json.Marshal(params)
		if err != nil {
			return triggerAt, out, errors.WithStack(err)
		}
		if err := json.Unmarshal(encoded, &out); err != nil {
			return triggerAt, out, errors.WithStack(err)
		}
	}
	if err := validator.Check(&out); err != nil {
		return triggerAt, out, errors.WithStack(err)
	}
	return triggerAt, out, nil
}
