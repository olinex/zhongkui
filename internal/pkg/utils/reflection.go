package utils

import (
	"reflect"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/fieldtag"
)

// SetField 设置结构体字段的值（字段不可导出时经 unsafe 反射写入）。
func SetField(obj any, name string, value any) {
	rv := reflect.ValueOf(obj)
	if rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	field := rv.FieldByName(name)
	if !field.CanSet() {
		field = reflect.NewAt(field.Type(), field.Addr().UnsafePointer()).Elem()
	}
	field.Set(reflect.ValueOf(value))
}

// FindField 解析结构体字段路径并返回对应的 reflect.StructField 指针，
// 具体语义见 internal/pkg/fieldtag.FindField。
func FindField(model any, path, nameTag string) (*reflect.StructField, error) {
	return fieldtag.FindField(model, path, nameTag)
}

// ExtractFieldTag 提取字段路径对应字段的指定标签值，
// 具体语义见 internal/pkg/fieldtag.ExtractFieldTag。
func ExtractFieldTag(model any, path, nameTag, tagKey string) (string, error) {
	return fieldtag.ExtractFieldTag(model, path, nameTag, tagKey)
}

// TypeKeyOf 返回具名类型的完整类型键（包路径 + 类型名，即 pkgpath.TypeName，
// 如 zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），指针自动解引用；
// 匿名类型（无包路径或类型名）返回空串。模型类型键的唯一推导入口，调用方不得就地拼接。
func TypeKeyOf(t reflect.Type) string {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.PkgPath() == "" || t.Name() == "" {
		return ""
	}
	return t.PkgPath() + "." + t.Name()
}

// TypeKey 返回模型类型的完整类型键（pkgpath.TypeName），target 为类型实例或其指针；
// 目标为 nil 或非结构体时返回错误。拼接规则见 TypeKeyOf。
func TypeKey(target any) (string, error) {
	t := structTypeOf(target)
	if t == nil {
		return "", errors.Newf("reflection: %T is not a struct", target)
	}
	key := TypeKeyOf(t)
	if key == "" {
		return "", errors.Newf("reflection: %T has no package or type name", target)
	}
	return key, nil
}

// MustTypeKey 返回模型类型的完整类型键，目标非法时 panic：
// 类型键写错属编程缺陷，启动期直接暴露，避免运行期按错误的模型标识静默失配。
func MustTypeKey(target any) string {
	key, err := TypeKey(target)
	if err != nil {
		panic(err)
	}
	return key
}

// structTypeOf 返回模型的结构体反射类型（自动解引用指针）；非结构体返回 nil
func structTypeOf(model any) reflect.Type {
	t := reflect.TypeOf(model)
	if t == nil {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil
	}
	return t
}
