// Package ginbinding 将 gin 的请求体绑定校验器指向全局 validator.Validate，
// 使 HTTP 绑定校验与进程内配置/输入校验共享同一份自定义规则实例。
// 单独成包可让不依赖 gin 的进程（如独立采集二进制）避免引入 gin。
package ginbinding

import (
	"reflect"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin/binding"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// sliceValidationError 汇总切片元素校验错误，格式与 gin 默认实现一致。
type sliceValidationError []error

// Error 按 gin 默认格式汇总各切片元素的校验错误。
func (err sliceValidationError) Error() string {
	if len(err) == 0 {
		return ""
	}
	var b strings.Builder
	for i := range len(err) {
		if err[i] != nil {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString("[" + strconv.Itoa(i) + "]: " + err[i].Error())
		}
	}
	return b.String()
}

// structValidator 实现 gin binding.StructValidator，底层复用全局 validator.Validate。
type structValidator struct{}

var _ binding.StructValidator = structValidator{}

// ValidateStruct 对结构体或其指针 / 切片执行校验。
func (structValidator) ValidateStruct(obj any) error {
	if obj == nil {
		return nil
	}
	value := reflect.ValueOf(obj)
	switch value.Kind() {
	case reflect.Ptr:
		if value.Elem().Kind() != reflect.Struct {
			return (structValidator{}).ValidateStruct(value.Elem().Interface())
		}
		return validator.Validate.Struct(obj)
	case reflect.Struct:
		return validator.Validate.Struct(obj)
	case reflect.Slice, reflect.Array:
		count := value.Len()
		validateRet := make(sliceValidationError, 0)
		for i := range count {
			if err := (structValidator{}).ValidateStruct(value.Index(i).Interface()); err != nil {
				validateRet = append(validateRet, err)
			}
		}
		if len(validateRet) == 0 {
			return nil
		}
		return validateRet
	default:
		return nil
	}
}

// Engine 返回底层 validator.Validate 实例。
func (structValidator) Engine() any {
	return validator.Validate
}

func init() {
	binding.Validator = structValidator{}
}
