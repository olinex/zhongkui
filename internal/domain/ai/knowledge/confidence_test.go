// 本文件覆盖检索器一侧的置信度判定：向量路按绝对相似度下限、关键词单路按分布判据兜底，
// 阈值关闭或没有候选时不误报。
package knowledge

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
)

// resultsWithScores 按给定分数构造检索结果（降序由调用方保证），只填置信度判定用到的分数。
func resultsWithScores(scores ...float64) []*retrieval.RetrievalResult {
	out := make([]*retrieval.RetrievalResult, 0, len(scores))
	for _, score := range scores {
		out = append(out, &retrieval.RetrievalResult{Score: score})
	}
	return out
}

// cloudScores 构造 n 条候选分：首条为 top，其余从 base 起按 step 递减。
func cloudScores(top, base, step float64, n int) []float64 {
	scores := make([]float64, 0, n)
	scores = append(scores, top)
	for i := 0; i < n-1; i++ {
		scores = append(scores, base-float64(i)*step)
	}
	return scores
}

// TestTopScoreOf 校验最高分取值：取首个非 nil 命中的分数（该路已按相关度降序），没有命中时为 0。
func TestTopScoreOf(t *testing.T) {
	hits := []*retrieval.RetrievalResult{nil, {Score: 0.62}, {Score: 0.5}}
	if got := topScoreOf(hits); got != 0.62 {
		t.Errorf("topScoreOf() = %v, want 0.62", got)
	}
	if got := topScoreOf(nil); got != 0 {
		t.Errorf("topScoreOf(nil) = %v, want 0", got)
	}
}

// TestPathConfidence 校验判据选择：向量路以绝对相似度下限为准（分数分布平坦但分数高时不标记，
// 这是形状判据被替换的直接回归），阈值关闭或无候选时不标记；关键词单路回落到分布判据，
// 显著突出的最高分视为有依据，样本不足时不误报。
func TestPathConfidence(t *testing.T) {
	lowTop := cloudScores(0.42, 0.40, 0.001, 30)
	highTop := cloudScores(0.60, 0.58, 0.001, 30)
	flatKeyword := cloudScores(0.550, 0.548, 0.001, 30)
	outlierKeyword := cloudScores(0.70, 0.50, 0.001, 30)
	tooFew := cloudScores(0.9, 0.2, 0, 3)

	cases := []struct {
		name      string
		paths     config.RetrievalPaths
		threshold float64
		vector    []float64
		keyword   []float64
		wantLow   bool
	}{
		{
			name: "向量最高分低于下限", paths: config.RetrievalPathHybrid, threshold: 0.47,
			vector: lowTop, keyword: flatKeyword, wantLow: true,
		},
		{
			name: "向量最高分高于下限", paths: config.RetrievalPathHybrid, threshold: 0.47,
			vector: highTop, keyword: flatKeyword, wantLow: false,
		},
		{
			name: "分布平坦但分数达标不标记", paths: config.RetrievalPathHybrid, threshold: 0.47,
			vector: cloudScores(0.55, 0.549, 0.0001, 30), wantLow: false,
		},
		{
			name: "阈值关闭不标记", paths: config.RetrievalPathHybrid, threshold: 0,
			vector: lowTop, wantLow: false,
		},
		{
			name: "向量路无候选不标记", paths: config.RetrievalPathHybrid, threshold: 0.47,
			vector: nil, keyword: flatKeyword, wantLow: false,
		},
		{
			name: "关键词单路分布连续", paths: config.RetrievalPathKeyword,
			keyword: flatKeyword, wantLow: true,
		},
		{
			name: "关键词单路显著突出", paths: config.RetrievalPathKeyword,
			keyword: outlierKeyword, wantLow: false,
		},
		{
			name: "关键词单路样本不足", paths: config.RetrievalPathKeyword,
			keyword: tooFew, wantLow: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := &RetrieveOptions{Paths: tc.paths, MinVectorSimilarity: tc.threshold}
			low, vectorSeparation, keywordSeparation := pathConfidence(
				o, resultsWithScores(tc.vector...), resultsWithScores(tc.keyword...))
			if low != tc.wantLow {
				t.Errorf("low = %v, want %v", low, tc.wantLow)
			}
			if !pathsIncludeVector(tc.paths) && vectorSeparation != 0 {
				t.Errorf("vector separation = %v, want 0 when the vector path is disabled", vectorSeparation)
			}
			if !pathsIncludeKeyword(tc.paths) && keywordSeparation != 0 {
				t.Errorf("keyword separation = %v, want 0 when the keyword path is disabled", keywordSeparation)
			}
		})
	}
}
