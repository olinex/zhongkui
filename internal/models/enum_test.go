package models_test

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TestTagRuleKindEnumClass 守卫 tagRuleKind 枚举类的取值空间与常量声明一致：
// 条目顺序即前端下拉展示顺序（标签规则在前，两类身份规则随后），key 与 value 均取存储值。
func TestTagRuleKindEnumClass(t *testing.T) {
	class, ok := enum.Get("tagRuleKind")
	if !ok {
		t.Fatal("枚举类 tagRuleKind 未注册")
	}

	want := []models.TagRuleKind{
		models.TagRuleKindTag,
		models.TagRuleKindClientIdentity,
		models.TagRuleKindUserIdentity,
	}
	if len(class.Entries) != len(want) {
		t.Fatalf("tagRuleKind 条目数 %d，期望 %d", len(class.Entries), len(want))
	}
	for i, kind := range want {
		entry := class.Entries[i]
		if entry.Key != string(kind) || entry.Value != string(kind) {
			t.Errorf("条目 %d = %+v，期望 key / value 均为 %q", i, entry, kind)
		}
	}
}

// TestDeviceCategoryEnumClass 守卫 deviceCategory 枚举类的取值空间与常量声明一致：
// 条目顺序即前端展示顺序，key 与 value 均取存储值，且不含零值条目。
func TestDeviceCategoryEnumClass(t *testing.T) {
	class, ok := enum.Get("deviceCategory")
	if !ok {
		t.Fatal("枚举类 deviceCategory 未注册")
	}

	want := []models.DeviceCategory{
		models.DeviceCategoryMobile,
		models.DeviceCategoryDesktop,
		models.DeviceCategoryServer,
		models.DeviceCategoryIoT,
		models.DeviceCategoryUnknown,
	}
	if len(class.Entries) != len(want) {
		t.Fatalf("deviceCategory 条目数 %d，期望 %d", len(class.Entries), len(want))
	}
	for i, category := range want {
		entry := class.Entries[i]
		if entry.Key != string(category) || entry.Value != string(category) {
			t.Errorf("条目 %d = %+v，期望 key / value 均为 %q", i, entry, category)
		}
	}
}

// TestTagEventDimensionIdentityValues 守卫标签维度取值空间：包含 clientId / userId 两个标识维度、
// 条目按取值升序，且指纹维度枚举类不含标识维度（指纹列表只服务指纹相关下拉）。
func TestTagEventDimensionIdentityValues(t *testing.T) {
	class, ok := enum.Get("tagEventDimension")
	if !ok {
		t.Fatal("枚举类 tagEventDimension 未注册")
	}

	values := make([]string, 0, len(class.Entries))
	for _, entry := range class.Entries {
		if entry.Key != entry.Value {
			t.Errorf("tagEventDimension 条目 key %q 与 value %q 不一致", entry.Key, entry.Value)
		}
		values = append(values, entry.Value)
	}
	for i := 1; i < len(values); i++ {
		if values[i-1] >= values[i] {
			t.Errorf("tagEventDimension 取值未按升序排列: %v", values)
			break
		}
	}
	for _, want := range []string{string(models.DimensionClientID), string(models.DimensionUserID)} {
		if _, ok := class.EntryByValue(want); !ok {
			t.Errorf("tagEventDimension 缺少标识维度 %q", want)
		}
	}

	fingerprint, ok := enum.Get("fingerprintDimension")
	if !ok {
		t.Fatal("枚举类 fingerprintDimension 未注册")
	}
	for _, unwanted := range []string{string(models.DimensionClientID), string(models.DimensionUserID)} {
		if _, ok := fingerprint.EntryByValue(unwanted); ok {
			t.Errorf("fingerprintDimension 不应包含标识维度 %q", unwanted)
		}
	}
}
