package periodicreport

import (
	// 标准库
	"encoding/json"
	"strings"
	"testing"
	"time"

	// 项目内部
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
)

// TestParsePlanRunTask 验证计划运行任务：合法 planId 解码、必填/正整数校验与 triggerAt 必填。
func TestParsePlanRunTask(t *testing.T) {
	trigger := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		// name 用例名称
		name string
		// triggerAt 触发时间
		triggerAt time.Time
		// params 任务固定参数
		params map[string]any
		// want 期望计划 ID
		want uint
		// wantErr 是否期望错误
		wantErr bool
	}{
		{"float64 正整数", trigger, map[string]any{"planId": float64(42)}, 42, false},
		{"uint 正整数", trigger, map[string]any{"planId": uint(5)}, 5, false},
		{"int 正整数", trigger, map[string]any{"planId": 11}, 11, false},
		{"float64 非整数", trigger, map[string]any{"planId": float64(3.5)}, 0, true},
		{"零值", trigger, map[string]any{"planId": float64(0)}, 0, true},
		{"负值", trigger, map[string]any{"planId": -1}, 0, true},
		{"字符串", trigger, map[string]any{"planId": "9"}, 0, true},
		{"缺失", trigger, map[string]any{}, 0, true},
		{"缺少 triggerAt", time.Time{}, map[string]any{"planId": uint(7)}, 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(pipeline.CursorTaskPayload{TriggerAt: tc.triggerAt, Payload: tc.params})
			if err != nil {
				t.Fatalf("marshal payload: %v", err)
			}
			_, got, err := parsePlanRunTask(raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parsePlanRunTask(%v) = %d, want an error", tc.params, got.PlanID)
				}
				return
			}
			if err != nil || got.PlanID != tc.want {
				t.Fatalf("parsePlanRunTask(%v) = %d, %v, want %d", tc.params, got.PlanID, err, tc.want)
			}
		})
	}
}

// TestBuildPeriodicReportQuery 验证提示词包含计划、技能、触发时间、有效参数（保留类型）与三个
// 运行时时间，并保留输出约束。
func TestBuildPeriodicReportQuery(t *testing.T) {
	triggerAt := time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)
	plan := &modelsai.PeriodicReportPlan{Name: "每周安全周报"}
	skill := &modelsai.AgentSkill{Name: "安全周报技能"}
	fixedFields := map[string]json.RawMessage{
		"timeOffset": json.RawMessage(`"-24h"`),
		"timeWindow": json.RawMessage(`"24h"`),
		"threshold":  json.RawMessage(`0.5`),
		"region":     json.RawMessage(`"cn"`),
	}
	bias := map[string]json.RawMessage{
		"threshold": json.RawMessage(`0.75`),
		"note":      json.RawMessage(`"重点看高危事件"`),
	}
	effective, err := buildEffectiveParameters(fixedFields, bias, triggerAt)
	if err != nil {
		t.Fatalf("buildEffectiveParameters error = %v", err)
	}
	query := buildPeriodicReportQuery(plan, skill, triggerAt, effective)
	for _, want := range []string{
		plan.Name,
		skill.Name,
		triggerAt.Format(time.RFC3339),
		`"threshold":0.75`,
		`"note":"重点看高危事件"`,
		"nowTime：2026-10-30T08:00:00Z",
		"startTime：2026-10-29T08:00:00Z",
		"endTime：2026-10-30T08:00:00Z",
		"只回复一个 JSON 对象",
	} {
		if !strings.Contains(query, want) {
			t.Fatalf("buildPeriodicReportQuery() = %q, want it to contain %q", query, want)
		}
	}
}

// TestPeriodicReportTitle 验证从 Markdown 一级标题提取标题、无标题回退与超长标题按 UTF-8 边界截断。
func TestPeriodicReportTitle(t *testing.T) {
	plan := &modelsai.PeriodicReportPlan{Name: "周报"}
	triggerAt := time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)
	if got := periodicReportTitle("# 2026 年第 44 周安全周报\n\n正文", plan, triggerAt); got != "2026 年第 44 周安全周报" {
		t.Fatalf("periodicReportTitle() = %q, want the Markdown heading", got)
	}
	if got := periodicReportTitle("没有标题\n正文", plan, triggerAt); got != "周报 2026-10-30 08:00" {
		t.Fatalf("periodicReportTitle() = %q, want the fallback title", got)
	}
	long := "# " + strings.Repeat("长", 200)
	got := periodicReportTitle(long, plan, triggerAt)
	if len(got) > periodicReportTitleMaxBytes {
		t.Fatalf("periodicReportTitle() length = %d, want <= %d", len(got), periodicReportTitleMaxBytes)
	}
	if !strings.HasPrefix(got, "长") {
		t.Fatalf("periodicReportTitle() = %q, want a valid UTF-8 truncated title", got)
	}
}
