package feedbackloop

import (
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
)

// TestParseTrendTaskParams 验证趋势重算参数解析：default 标签兜底、显式覆盖与 binding 校验。
func TestParseTrendTaskParams(t *testing.T) {
	Convey("Test ParseTrendTaskParams", t, func() {
		Convey("空载荷缺少 triggerAt 时返回错误", func() {
			_, _, err := pipeline.DecodeCursorTaskPayload[trendTaskPayload](nil)
			So(err, ShouldNotBeNil)
		})

		Convey("载荷无 payload 段时使用 default 标签缺省值", func() {
			_, params, err := pipeline.DecodeCursorTaskPayload[trendTaskPayload](
				[]byte(`{"triggerAt":"2026-01-01T00:00:00Z"}`))
			So(err, ShouldBeNil)
			So(params.Window.Std(), ShouldResemble, 24*time.Hour)
			So(params.BaselineDays, ShouldEqual, 28)
		})

		Convey("固定参数显式覆盖窗口与基线天数", func() {
			_, params, err := pipeline.DecodeCursorTaskPayload[trendTaskPayload](
				cursorTaskRaw(t, map[string]any{"window": "6h", "baselineDays": 14}))
			So(err, ShouldBeNil)
			So(params.Window.Std(), ShouldResemble, 6*time.Hour)
			So(params.BaselineDays, ShouldEqual, 14)
		})

		Convey("非正窗口或越界基线天数返回校验错误", func() {
			for _, params := range []map[string]any{
				{"window": "0s"},
				{"window": "-1h"},
				{"baselineDays": 0},
				{"baselineDays": -1},
				{"baselineDays": 366},
			} {
				_, _, err := pipeline.DecodeCursorTaskPayload[trendTaskPayload](cursorTaskRaw(t, params))
				So(err, ShouldNotBeNil)
			}
		})
	})
}
