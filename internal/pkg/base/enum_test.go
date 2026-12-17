package base

import (
	// 标准库
	"testing"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TestTemplateScopeValuesMatchEnumClass 守卫权限模板适用范围的具名类型清单与 templateScope 枚举类一致：
// 新增范围常量时两者同步，避免视图层字段的取值空间与注册表漂移。
func TestTemplateScopeValuesMatchEnumClass(t *testing.T) {
	values := TemplateScopeValues()
	class, ok := enum.Get("templateScope")
	if !ok {
		t.Fatal("枚举类 templateScope 未注册")
	}
	if len(values) != len(class.Entries) {
		t.Fatalf("TemplateScopeValues 有 %d 个取值，枚举类有 %d 个条目", len(values), len(class.Entries))
	}
	for i, value := range values {
		if class.Entries[i].Value != string(value) {
			t.Errorf("第 %d 个取值 %q 与枚举条目 %q 不一致", i, value, class.Entries[i].Value)
		}
	}
}
