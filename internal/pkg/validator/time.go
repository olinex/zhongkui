package validator

import (
	"reflect"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
)

const (
	// TagGreaterThanCurrentTime 是自定义验证标签，用于验证时间字段是否大于当前时间。
	// 该标签在结构体字段的 binding 标签中使用（本校验器以 binding 为标签名），例如：`binding:"gtCurrentTime"`
	// 验证规则：检查时间字段的值是否在当前时间之后（未来时间）
	TagGreaterThanCurrentTime = "gtCurrentTime"

	// TagLesserThanCurrentTime 是自定义验证标签，用于验证时间字段是否小于当前时间。
	// 该标签在结构体字段的 binding 标签中使用（本校验器以 binding 为标签名），例如：`binding:"ltCurrentTime"`
	// 验证规则：检查时间字段的值是否在当前时间之前（过去时间）
	TagLesserThanCurrentTime = "ltCurrentTime"

	// TagMaxTimeSpan 是自定义验证标签，用于验证时间字段与同一结构体内参照时间字段的跨度不超过上限。
	// 该标签在结构体字段的 binding 标签中使用，参数格式为「参照字段名 空格 最大跨度」，
	// 例如：`binding:"maxTimeSpan=TimestampFrom 720h"` 表示该字段与 TimestampFrom 的跨度不得超过 30 天。
	// 验证规则：两侧时间都按 time.Time 解析后取跨度绝对值与参数上限比较，顺序问题交给 gtfield 等标签负责。
	TagMaxTimeSpan = "maxTimeSpan"
)

// compareWithCurrentTime 是时间比较的核心函数，用于比较字段值与当前时间的关系。
// 该函数支持两种时间类型：time.Time 和 *time.Time（指针类型），
// 通过类型断言获取字段的实际值，然后使用提供的比较函数进行判断。
//
// 参数：
//   - fl: validator.FieldLevel 接口，提供对字段值的访问
//   - comparer: 比较函数，接受两个 time.Time 参数并返回布尔值，定义比较逻辑
//
// 返回值：
//   - bool: 如果字段值满足比较条件则返回 true，否则返回 false
//
// 注意事项：
//   - 如果字段类型不是 time.Time 或 *time.Time，函数返回 false
//   - 当前时间在函数调用时动态获取，使用 time.Now()
//   - 该函数是 validateGtCurrentTime 和 validateLtCurrentTime 的公共实现
func compareWithCurrentTime(fl validator.FieldLevel, comparer func(a, b time.Time) bool) bool {
	// 处理 time.Time 类型的字段值
	if v, ok := fl.Field().Interface().(time.Time); ok {
		currentTime := time.Now()
		return comparer(v, currentTime)
	}

	// 处理 *time.Time 类型的字段值（指针类型）
	if v, ok := fl.Field().Interface().(*time.Time); ok {
		currentTime := time.Now()
		return comparer(*v, currentTime)
	}

	// 如果字段类型不是时间类型，返回验证失败
	return false
}

// validateGtCurrentTime 是 gtCurrentTime 标签的验证函数，用于验证时间字段是否大于当前时间。
// 该函数检查字段值是否在当前时间之后，即是否为未来时间。
//
// 使用场景：
//   - 验证预约时间、截止时间等未来时间字段
//   - 确保时间字段不会早于当前时间
//
// 参数：
//   - fl: validator.FieldLevel 接口，提供对字段值的访问
//
// 返回值：
//   - bool: 如果字段值在当前时间之后返回 true，否则返回 false
//
// 示例：
//
//	type Event struct {
//	    StartTime time.Time `binding:"gtCurrentTime"` // 必须晚于当前时间
//	}
func ValidateGtCurrentTime(fl validator.FieldLevel) bool {
	return compareWithCurrentTime(fl, func(a, b time.Time) bool {
		return a.After(b)
	})
}

// ValidateLtCurrentTime 是 ltCurrentTime 标签的验证函数，用于验证时间字段是否小于当前时间。
// 该函数检查字段值是否在当前时间之前，即是否为过去时间。
//
// 使用场景：
//   - 验证出生日期、历史事件时间等过去时间字段
//   - 确保时间字段不会晚于当前时间
//
// 参数：
//   - fl: validator.FieldLevel 接口，提供对字段值的访问
//
// 返回值：
//   - bool: 如果字段值在当前时间之前返回 true，否则返回 false
//
// 示例：
//
//	type User struct {
//	    BirthDate time.Time `binding:"ltCurrentTime"` // 必须早于当前时间
//	}
func ValidateLtCurrentTime(fl validator.FieldLevel) bool {
	return compareWithCurrentTime(fl, func(a, b time.Time) bool {
		return b.After(a)
	})
}

// ValidateMaxTimeSpan 是 maxTimeSpan 标签的验证函数，用于校验字段与参照时间字段的跨度上限。
//
// 参数取自 fl.Param()，形如 "TimestampFrom 720h"：前半段为同一结构体内的参照字段名，
// 后半段为 time.ParseDuration 可解析的最大跨度。两侧字段都只接受 time.Time 与 *time.Time，
// 类型不符、字段缺失或参数非法时一律判定为校验失败，避免静默放行。
//
// 示例：
//
//	type Query struct {
//	    TimestampFrom time.Time `binding:"required"`
//	    TimestampTo   time.Time `binding:"required,gtfield=TimestampFrom,maxTimeSpan=TimestampFrom 720h"`
//	}
func ValidateMaxTimeSpan(fl validator.FieldLevel) bool {
	refField, maxSpan, ok := parseMaxTimeSpanParam(fl.Param())
	if !ok {
		return false
	}
	fieldTime, ok := asTime(fl.Field())
	if !ok {
		return false
	}
	parent := fl.Parent()
	for parent.Kind() == reflect.Pointer {
		if parent.IsNil() {
			return false
		}
		parent = parent.Elem()
	}
	if parent.Kind() != reflect.Struct {
		return false
	}
	refTime, ok := asTime(parent.FieldByName(refField))
	if !ok {
		return false
	}
	span := fieldTime.Sub(refTime)
	if span < 0 {
		span = -span
	}
	return span <= maxSpan
}

// parseMaxTimeSpanParam 解析 maxTimeSpan 的参数，返回参照字段名与最大跨度。
func parseMaxTimeSpanParam(param string) (string, time.Duration, bool) {
	parts := strings.Fields(param)
	if len(parts) != 2 || parts[0] == "" {
		return "", 0, false
	}
	maxSpan, err := time.ParseDuration(parts[1])
	if err != nil || maxSpan < 0 {
		return "", 0, false
	}
	return parts[0], maxSpan, true
}

// asTime 把字段值按 time.Time 或 *time.Time 解析，其他类型与空指针返回 false。
func asTime(field reflect.Value) (time.Time, bool) {
	if !field.IsValid() {
		return time.Time{}, false
	}
	if field.Kind() == reflect.Pointer {
		if field.IsNil() {
			return time.Time{}, false
		}
		field = field.Elem()
	}
	if field.Kind() != reflect.Struct || !field.Type().ConvertibleTo(reflect.TypeOf(time.Time{})) {
		return time.Time{}, false
	}
	return field.Convert(reflect.TypeOf(time.Time{})).Interface().(time.Time), true
}
