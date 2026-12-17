package jobs

import (
	// 标准库
	"testing"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TestTaskTypeValuesMatchEnumClass 守卫任务类型的具名类型清单与 taskType 枚举类双向一致：
// 新增任务类型只改 taskTypes 时两者同步，避免视图层字段的取值空间与注册表漂移。
func TestTaskTypeValuesMatchEnumClass(t *testing.T) {
	values := TaskTypeValues()
	class, ok := enum.Get(taskTypeEnumName)
	if !ok {
		t.Fatalf("枚举类 %s 未注册", taskTypeEnumName)
	}
	if len(values) != len(class.Entries) {
		t.Fatalf("TaskTypeValues 有 %d 个取值，枚举类 %s 有 %d 个条目", len(values), taskTypeEnumName, len(class.Entries))
	}
	for i, value := range values {
		if class.Entries[i].Value != string(value) {
			t.Errorf("第 %d 个取值 %q 与枚举条目 %q 不一致", i, value, class.Entries[i].Value)
		}
	}
}
