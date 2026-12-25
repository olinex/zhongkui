// 本文件覆盖检索置信度判据：标准化偏离的计算、显著偏离的判定与无判据场景的返回约定。
package retrieval

import "testing"

// scoreCloud 构造 n 条候选分：首条为 top，其余从 base 起按 step 递减，用于模拟真实候选分布。
func scoreCloud(top, base, step float64, n int) []float64 {
	scores := make([]float64, 0, n)
	scores = append(scores, top)
	for i := 0; i < n-1; i++ {
		scores = append(scores, base-float64(i)*step)
	}
	return scores
}

// TestSeparationOf 校验判据：最高分显著偏离时判定有可分辨命中，分数连续或全部并列时判定没有，
// 样本不足时给出「无判据」而不是低置信度。
func TestSeparationOf(t *testing.T) {
	cases := []struct {
		name         string
		scores       []float64
		wantJudged   bool
		wantDistinct bool
	}{
		{
			name:         "最高分显著偏离",
			scores:       scoreCloud(0.70, 0.50, 0.001, 30),
			wantJudged:   true,
			wantDistinct: true,
		},
		{
			name:         "候选分连续下降",
			scores:       scoreCloud(0.550, 0.548, 0.001, 30),
			wantJudged:   true,
			wantDistinct: false,
		},
		{
			name:         "全部分数并列",
			scores:       scoreCloud(0.42, 0.42, 0, 30),
			wantJudged:   true,
			wantDistinct: false,
		},
		{
			name:         "样本不足无判据",
			scores:       []float64{0.9, 0.2, 0.2, 0.2, 0.2, 0.2, 0.2},
			wantJudged:   false,
			wantDistinct: false,
		},
		{
			name:         "空候选无判据",
			scores:       nil,
			wantJudged:   false,
			wantDistinct: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			separation, judged, distinct := SeparationOf(tc.scores)
			if judged != tc.wantJudged || distinct != tc.wantDistinct {
				t.Errorf("SeparationOf(%d scores) = (%v, %v, %v), want judged=%v distinct=%v",
					len(tc.scores), separation, judged, distinct, tc.wantJudged, tc.wantDistinct)
			}
			if !judged && separation != 0 {
				t.Errorf("separation = %v, want 0 when there is no judgement", separation)
			}
			if distinct && separation < DistinctHitSeparation {
				t.Errorf("separation = %v, want at least %v when distinct", separation, DistinctHitSeparation)
			}
		})
	}
}
