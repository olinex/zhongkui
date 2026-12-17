package worker

import (
	"slices"
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/pkg/jobs"
)

// TestTaskTypesMatchesJobs 守卫 worker 的可消费清单与 domain/jobs 的任务类型注册表一致：
// 集合相等且排序一致，避免消费侧登记与投递侧共享字面量之间出现遗漏、重复或顺序漂移。
func TestTaskTypesMatchesJobs(t *testing.T) {
	Convey("TaskTypes 与 jobs.TaskTypes 集合相等且排序一致", t, func() {
		got := TaskTypes()
		want := jobs.TaskTypes()

		So(got, ShouldResemble, want)
		So(slices.IsSorted(got), ShouldBeTrue)
		So(slices.Contains(got, jobs.FeedbackLoopEvaluate), ShouldBeTrue)
	})
}
