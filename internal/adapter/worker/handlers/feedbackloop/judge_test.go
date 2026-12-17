package feedbackloop

import (
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
)

// TestParseJudgeTaskParams 验证判定参数解析：default 标签兜底、显式覆盖与 binding 校验。
func TestParseJudgeTaskParams(t *testing.T) {
	Convey("Test ParseJudgeTaskParams", t, func() {
		Convey("载荷无 payload 段时使用 default 标签缺省值", func() {
			params, err := parseJudgeTaskParams([]byte(`{"triggerAt":"2026-01-01T00:00:00Z"}`))
			So(err, ShouldBeNil)
			So(params.Window.Std(), ShouldResemble, 24*time.Hour)
			So(params.SampleSize, ShouldEqual, 30)
			So(params.BatchSize, ShouldEqual, 20)
			So(params.MinSamples, ShouldEqual, 30)
			So(params.MaxTenants, ShouldEqual, 5)
			So(params.ContextSampleSize, ShouldEqual, 30)
			So(params.RuleContextLimit, ShouldEqual, 20)
			So(params.APIContextLimit, ShouldEqual, 50)
			So(params.RegoLimit, ShouldEqual, 2000)
			So(params.TagRulesLimit, ShouldEqual, 500)
			So(params.HitLimit, ShouldEqual, 5)
		})

		Convey("固定参数显式覆盖窗口与全部判定口径", func() {
			raw := cursorTaskRaw(t, map[string]any{
				"window": "12h", "sampleSize": 50, "batchSize": 10, "minSamples": 40,
				"maxTenants": 3, "contextSampleSize": 25, "ruleContextLimit": 15,
				"apiContextLimit": 60, "regoLimit": 1000, "tagRulesLimit": 200, "hitLimit": 8,
			})
			params, err := parseJudgeTaskParams(raw)
			So(err, ShouldBeNil)
			So(params.Window.Std(), ShouldResemble, 12*time.Hour)
			So(params.SampleSize, ShouldEqual, 50)
			So(params.BatchSize, ShouldEqual, 10)
			So(params.MinSamples, ShouldEqual, 40)
			So(params.MaxTenants, ShouldEqual, 3)
			So(params.ContextSampleSize, ShouldEqual, 25)
			So(params.RuleContextLimit, ShouldEqual, 15)
			So(params.APIContextLimit, ShouldEqual, 60)
			So(params.RegoLimit, ShouldEqual, 1000)
			So(params.TagRulesLimit, ShouldEqual, 200)
			So(params.HitLimit, ShouldEqual, 8)
		})

		Convey("非正窗口或非正判定口径返回校验错误", func() {
			for _, params := range []map[string]any{
				{"window": "0s"},
				{"window": "-1h"},
				{"sampleSize": 0},
				{"batchSize": -1},
				{"minSamples": 0},
				{"maxTenants": 0},
				{"contextSampleSize": 0},
				{"ruleContextLimit": 0},
				{"apiContextLimit": 0},
				{"regoLimit": 0},
				{"tagRulesLimit": 0},
				{"hitLimit": 0},
			} {
				_, err := parseJudgeTaskParams(cursorTaskRaw(t, params))
				So(err, ShouldNotBeNil)
			}
		})

		Convey("载荷不是合法 JSON 时返回错误", func() {
			_, err := parseJudgeTaskParams([]byte("not-json"))
			So(err, ShouldNotBeNil)
		})
	})
}
