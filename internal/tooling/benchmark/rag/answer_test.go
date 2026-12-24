// 本文件覆盖答案级评测的纯逻辑：答案归一化、数值抽取、金标匹配与答案指标聚合。全部用例不依赖
// 模型与数据库。
package rag

import "testing"

// TestNormalizeAnswer 校验归一化去掉空白与中英文标点、统一小写。
func TestNormalizeAnswer(t *testing.T) {
	cases := map[string]string{
		" 1,030 立方米每小时 ": "1030立方米每小时",
		"答案：1030。":       "答案1030",
		"ABC-12":         "abc12",
	}
	for input, want := range cases {
		if got := normalizeAnswer(input); got != want {
			t.Errorf("normalizeAnswer(%q) = %q, want %q", input, got, want)
		}
	}
}

// TestNumbersOf 校验数值抽取：千分位分隔符不切断数值、单位与说明被跳过、小数保留。
func TestNumbersOf(t *testing.T) {
	values := numbersOf("主泵与备用泵之和为 1,030 立方米每小时（约 1030.0）")
	if len(values) != 2 || values[0] != 1030 || values[1] != 1030 {
		t.Fatalf("numbersOf() = %v, want [1030 1030]", values)
	}
	if len(numbersOf("无法确定")) != 0 {
		t.Errorf("numbersOf() = %v, want no number", numbersOf("无法确定"))
	}
}

// TestAnswerMatches 校验金标匹配：文本相等、数值相等（允许附带单位与说明）命中，其余不命中。
func TestAnswerMatches(t *testing.T) {
	cases := []struct {
		name   string
		answer string
		gold   string
		want   bool
	}{
		{name: "exact", answer: "1030", gold: "1030", want: true},
		{name: "with unit", answer: "1030 立方米每小时", gold: "1030", want: true},
		{name: "with prefix", answer: "两者之和为 1,030 立方米每小时。", gold: "1030", want: true},
		{name: "decimal form", answer: "1030.0", gold: "1030", want: true},
		{name: "wrong number", answer: "1200 立方米每小时", gold: "1030", want: false},
		{name: "cannot answer", answer: "无法确定", gold: "1030", want: false},
		{name: "empty answer", answer: "   ", gold: "1030", want: false},
		{name: "empty gold", answer: "1030", gold: "", want: false},
		{name: "substring trap", answer: "10300", gold: "1030", want: false},
	}
	for _, tc := range cases {
		if got := answerMatches(tc.answer, tc.gold); got != tc.want {
			t.Errorf("%s: answerMatches(%q, %q) = %v, want %v", tc.name, tc.answer, tc.gold, got, tc.want)
		}
	}
}

// TestSummarizeAnswerMetrics 校验答案级指标聚合：准确率的分母是成功生成的查询数，失败只计数。
func TestSummarizeAnswerMetrics(t *testing.T) {
	correct := goldenSampleOf(10, 20, 1, 0, 5)
	correct.answer = "1030"
	correct.answerCorrect = true
	correct.answerPromptTokens = 100
	correct.answerCompletionTokens = 4
	correct.answerMs = 30

	wrong := goldenSampleOf(10, 20, 1, 0, 5)
	wrong.answer = "无法确定"
	wrong.answerPromptTokens = 200
	wrong.answerCompletionTokens = 6
	wrong.answerMs = 50

	failed := goldenSampleOf(10, 20, 1, 0, 5)
	failed.answerErr = "model unavailable"

	metrics := summarizeMetrics([]sample{correct, wrong, failed})
	if metrics.Quality.AnswerAccuracy != 0.5 {
		t.Errorf("answer accuracy = %v, want 0.5 (one hit over two generated answers)", metrics.Quality.AnswerAccuracy)
	}
	if metrics.Cost.AnswerPromptTokensPerQuery != 150 {
		t.Errorf("answer prompt tokens = %v, want 150", metrics.Cost.AnswerPromptTokensPerQuery)
	}
	if metrics.Cost.AnswerCompletionTokensPerQuery != 5 {
		t.Errorf("answer completion tokens = %v, want 5", metrics.Cost.AnswerCompletionTokensPerQuery)
	}
	if metrics.Performance.AnswerMs.MeanMs != 40 {
		t.Errorf("answer mean ms = %v, want 40", metrics.Performance.AnswerMs.MeanMs)
	}
	if metrics.Health.AnswerErrors != 1 {
		t.Errorf("answer errors = %d, want 1", metrics.Health.AnswerErrors)
	}

	// 未启用答案级评测：准确率为 0、失败数为 0，避免把「未评测」读成「全部答错」
	disabled := summarizeMetrics([]sample{goldenSampleOf(10, 20, 1, 0, 5)})
	if disabled.Quality.AnswerAccuracy != 0 || disabled.Health.AnswerErrors != 0 {
		t.Errorf("disabled arm = %v / %d, want zeros",
			disabled.Quality.AnswerAccuracy, disabled.Health.AnswerErrors)
	}
}
