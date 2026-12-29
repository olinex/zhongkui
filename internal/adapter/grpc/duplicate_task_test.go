package reporter

import (
	"testing"

	"github.com/hibiken/asynq"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// TestIsDuplicateTaskErr 验证重复入队的判定：TaskID 冲突与 Unique 窗口内重复都被识别，
// 其他入队错误仍按失败处理，避免把真实故障吞掉。
func TestIsDuplicateTaskErr(t *testing.T) {
	Convey("isDuplicateTaskErr 只识别重复入队错误", t, func() {
		So(isDuplicateTaskErr(asynq.ErrDuplicateTask), ShouldBeTrue)
		So(isDuplicateTaskErr(asynq.ErrTaskIDConflict), ShouldBeTrue)
		So(isDuplicateTaskErr(errors.WithStack(asynq.ErrDuplicateTask)), ShouldBeTrue)

		So(isDuplicateTaskErr(nil), ShouldBeFalse)
		So(isDuplicateTaskErr(errors.New("redis is down")), ShouldBeFalse)
		So(isDuplicateTaskErr(asynq.ErrQueueNotFound), ShouldBeFalse)
	})
}
