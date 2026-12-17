package feedbackloop

import (
	"encoding/json"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
)

// TestParseEvaluateTaskParams 验证窗口参数解析：default 标签兜底、显式覆盖与 binding 校验。
func TestParseEvaluateTaskParams(t *testing.T) {
	Convey("Test ParseEvaluateTaskParams", t, func() {
		Convey("空载荷缺少 triggerAt 时返回错误", func() {
			_, err := parseEvaluateTaskParams(nil)
			So(err, ShouldNotBeNil)
		})

		Convey("载荷无 payload 段时使用 default 标签缺省值", func() {
			params, err := parseEvaluateTaskParams([]byte(`{"triggerAt":"2026-01-01T00:00:00Z"}`))
			So(err, ShouldBeNil)
			So(params.Window.Std(), ShouldResemble, 15*time.Minute)
			So(params.Lookback.Std(), ShouldResemble, 5*time.Minute)
			So(params.QuantileMinSamples, ShouldEqual, 20)
			So(params.RatioMinSamples, ShouldEqual, 30)
			So(params.BaselineDays, ShouldEqual, 28)
		})

		Convey("固定参数显式覆盖窗口、回看偏移与统计口径", func() {
			raw := cursorTaskRaw(t, map[string]any{
				"window": "30m", "lookback": "2m",
				"quantileMinSamples": 50, "ratioMinSamples": 60, "baselineDays": 14,
			})
			params, err := parseEvaluateTaskParams(raw)
			So(err, ShouldBeNil)
			So(params.Window.Std(), ShouldResemble, 30*time.Minute)
			So(params.Lookback.Std(), ShouldResemble, 2*time.Minute)
			So(params.QuantileMinSamples, ShouldEqual, 50)
			So(params.RatioMinSamples, ShouldEqual, 60)
			So(params.BaselineDays, ShouldEqual, 14)
		})

		Convey("仅声明窗口时回看偏移与统计口径仍为缺省值", func() {
			raw := cursorTaskRaw(t, map[string]any{"window": "1h"})
			params, err := parseEvaluateTaskParams(raw)
			So(err, ShouldBeNil)
			So(params.Window.Std(), ShouldResemble, time.Hour)
			So(params.Lookback.Std(), ShouldResemble, 5*time.Minute)
			So(params.QuantileMinSamples, ShouldEqual, 20)
			So(params.RatioMinSamples, ShouldEqual, 30)
			So(params.BaselineDays, ShouldEqual, 28)
		})

		Convey("回看偏移显式置 0 表示不偏移", func() {
			raw := cursorTaskRaw(t, map[string]any{"lookback": "0"})
			params, err := parseEvaluateTaskParams(raw)
			So(err, ShouldBeNil)
			So(params.Lookback.Std(), ShouldResemble, time.Duration(0))
		})

		Convey("非正窗口、负回看偏移、非法统计口径或非字符串时长返回校验错误", func() {
			for _, params := range []map[string]any{
				{"window": "0s"},
				{"window": "-1h"},
				{"lookback": "-1s"},
				{"lookback": "not-a-duration"},
				{"quantileMinSamples": 0},
				{"quantileMinSamples": -1},
				{"ratioMinSamples": 0},
				{"ratioMinSamples": -1},
				{"baselineDays": 0},
				{"baselineDays": 366},
			} {
				_, err := parseEvaluateTaskParams(cursorTaskRaw(t, params))
				So(err, ShouldNotBeNil)
			}
		})

		Convey("载荷不是合法 JSON 时返回错误", func() {
			_, err := parseEvaluateTaskParams([]byte("not-json"))
			So(err, ShouldNotBeNil)
		})
	})
}

// TestComputeEvaluateWindow 验证窗口计算：右边界按 lookback 前移并截断到分钟，左边界为窗口长度前移。
func TestComputeEvaluateWindow(t *testing.T) {
	Convey("Test ComputeEvaluateWindow", t, func() {
		Convey("右边界截断到分钟且左边界早于右边界", func() {
			now := time.Date(2026, 12, 12, 10, 7, 42, 900_000_000, time.Local)
			window := computeEvaluateWindow(now, 15*time.Minute, 5*time.Minute)

			So(window.To, ShouldResemble, time.Date(2026, 12, 12, 10, 2, 0, 0, time.Local))
			So(window.From, ShouldResemble, time.Date(2026, 12, 12, 9, 47, 0, 0, time.Local))
			So(window.From.Before(window.To), ShouldBeTrue)
			So(window.To.Sub(window.From), ShouldResemble, 15*time.Minute)
		})

		Convey("回看偏移为 0 时右边界为当前分钟", func() {
			now := time.Date(2026, 12, 12, 10, 7, 42, 0, time.UTC)
			window := computeEvaluateWindow(now, 5*time.Minute, 0)

			So(window.To, ShouldResemble, time.Date(2026, 12, 12, 10, 7, 0, 0, time.UTC))
			So(window.From, ShouldResemble, time.Date(2026, 12, 12, 10, 2, 0, 0, time.UTC))
		})
	})
}

// cursorTaskRaw 构造携带固定参数的调度任务载荷，复现调度器的嵌套结构。
func cursorTaskRaw(t *testing.T, params map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(pipeline.CursorTaskPayload{
		TriggerAt: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC),
		Payload:   params,
	})
	if err != nil {
		t.Fatalf("序列化任务载荷失败: %v", err)
	}
	return raw
}
