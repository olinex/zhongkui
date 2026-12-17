package pipeline

import (
	// 标准库
	"testing"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TestTaskStateValuesMatchEnumClasses 守卫三类任务状态的具名类型清单与对应枚举类一致：
// 状态取值由 asynq 派生，清单与注册表必须同源，避免视图层字段的取值空间与枚举条目漂移。
func TestTaskStateValuesMatchEnumClasses(t *testing.T) {
	cases := []struct {
		className string
		values    []TaskState
	}{
		{className: "pipelineTaskState", values: TaskStateValues()},
		{className: "pipelineDeletableTaskState", values: DeletableTaskStateValues()},
		{className: "pipelineRunnableTaskState", values: RunnableTaskStateValues()},
	}
	for _, c := range cases {
		class, ok := enum.Get(c.className)
		if !ok {
			t.Fatalf("枚举类 %s 未注册", c.className)
		}
		if len(c.values) != len(class.Entries) {
			t.Fatalf("%s：状态清单有 %d 个取值，枚举类有 %d 个条目", c.className, len(c.values), len(class.Entries))
		}
		for i, value := range c.values {
			if class.Entries[i].Value != string(value) {
				t.Errorf("%s：第 %d 个取值 %q 与枚举条目 %q 不一致", c.className, i, value, class.Entries[i].Value)
			}
		}
	}
}
