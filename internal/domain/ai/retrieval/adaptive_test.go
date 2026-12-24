// 本文件覆盖 CAR 动态条数的纯算法部分：断层收敛、连续分数回落、边界与退化输入。
package retrieval

import "testing"

// TestAdaptiveTopK 测试各种分数分布下的条数决策。
func TestAdaptiveTopK(t *testing.T) {
	cases := []struct {
		name          string
		scores        []float64
		maxTopK       int
		scoreRatio    float64
		minClusterGap float64
		want          int
	}{
		{
			name:          "无可分辨断层时按相对阈值回落",
			scores:        []float64{0.90, 0.89, 0.88, 0.87, 0.86},
			maxTopK:       10,
			scoreRatio:    0.5,
			minClusterGap: 0.2,
			want:          5,
		},
		{
			name:          "两路命中的明显断层收敛到高簇",
			scores:        []float64{0.0328, 0.0328, 0.0166, 0.0161, 0.0083},
			maxTopK:       10,
			scoreRatio:    0.5,
			minClusterGap: 0.2,
			want:          2,
		},
		{
			name:          "断层下限调高后同一分布改走回落分支",
			scores:        []float64{0.0328, 0.0328, 0.0166},
			maxTopK:       10,
			scoreRatio:    0.5,
			minClusterGap: 0.6,
			want:          3,
		},
		{
			name:          "断层下限调低后同一分布取高簇条数",
			scores:        []float64{0.0328, 0.0328, 0.0166},
			maxTopK:       10,
			scoreRatio:    0.5,
			minClusterGap: 0.45,
			want:          2,
		},
		{
			name:          "高簇只有一条明显更高的切片",
			scores:        []float64{0.9, 0.5, 0.45, 0.4},
			maxTopK:       10,
			scoreRatio:    0.5,
			minClusterGap: 0.2,
			want:          1,
		},
		{
			name:          "高簇超过上限时裁剪到上限",
			scores:        []float64{0.9, 0.88, 0.86, 0.84, 0.82, 0.2, 0.18},
			maxTopK:       2,
			scoreRatio:    0.5,
			minClusterGap: 0.2,
			want:          2,
		},
		{
			name:          "分数全部相同只有一簇时取上限",
			scores:        []float64{0.5, 0.5, 0.5, 0.5},
			maxTopK:       3,
			scoreRatio:    0.5,
			minClusterGap: 0.2,
			want:          3,
		},
		{
			name:          "候选不足三条不聚类",
			scores:        []float64{0.9, 0.1},
			maxTopK:       10,
			scoreRatio:    0.5,
			minClusterGap: 0.2,
			want:          2,
		},
		{
			name:          "最高分非正数视为无相关依据",
			scores:        []float64{0, -0.1, -0.2},
			maxTopK:       10,
			scoreRatio:    0.5,
			minClusterGap: 0.2,
			want:          0,
		},
		{
			name:          "候选为空返回零",
			scores:        nil,
			maxTopK:       10,
			scoreRatio:    0.5,
			minClusterGap: 0.2,
			want:          0,
		},
		{
			name:          "上限非正数返回零",
			scores:        []float64{0.9, 0.5},
			maxTopK:       0,
			scoreRatio:    0.5,
			minClusterGap: 0.2,
			want:          0,
		},
		{
			name:          "相对阈值为零时保留全部候选并裁剪",
			scores:        []float64{0.90, 0.89, 0.88, 0.87},
			maxTopK:       10,
			scoreRatio:    0,
			minClusterGap: 0.2,
			want:          4,
		},
		{
			name:          "相对阈值为一仅保留最高分",
			scores:        []float64{0.90, 0.89, 0.88, 0.87},
			maxTopK:       10,
			scoreRatio:    1,
			minClusterGap: 0.2,
			want:          1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AdaptiveTopK(tc.scores, tc.maxTopK, tc.scoreRatio, tc.minClusterGap); got != tc.want {
				t.Errorf("AdaptiveTopK(%v, %d, %v, %v) = %d, want %d", tc.scores, tc.maxTopK, tc.scoreRatio, tc.minClusterGap, got, tc.want)
			}
		})
	}
}

// TestAdaptiveTopKNeverExceedsMax 测试任何分布下结果都不超过上限且不为负。
func TestAdaptiveTopKNeverExceedsMax(t *testing.T) {
	distributions := [][]float64{
		{1, 1, 1, 1, 1, 1, 1, 1},
		{1, 0.9, 0.8, 0.7, 0.6, 0.5, 0.4, 0.3},
		{0.9, 0.1, 0.09, 0.08, 0.07},
		{0.5, 0.4, 0.3, 0.2, 0.1},
	}
	for _, scores := range distributions {
		for maxTopK := 1; maxTopK <= 5; maxTopK++ {
			got := AdaptiveTopK(scores, maxTopK, 0.5, 0.2)
			if got < 0 || got > maxTopK {
				t.Errorf("AdaptiveTopK(%v, %d) = %d, want within [0, %d]", scores, maxTopK, got, maxTopK)
			}
		}
	}
}
