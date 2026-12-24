package chunking

import (
	"math"
	"testing"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// TestNDCGAtKChunkLevel 校验分块级（下标标识）NDCG 口径：完美排序为 1、无命中为 0、分级增益按折损累加。
func TestNDCGAtKChunkLevel(t *testing.T) {
	cases := []struct {
		name   string
		ranked []int
		gains  map[int]float64
		want   float64
	}{
		{name: "perfect", ranked: []int{1, 2}, gains: map[int]float64{1: 2, 2: 1}, want: 1},
		{name: "no-hit", ranked: []int{3}, gains: map[int]float64{1: 1}, want: 0},
		{name: "graded-reversed", ranked: []int{2, 1}, gains: map[int]float64{1: 2, 2: 1}, want: 0.8597},
	}
	for _, c := range cases {
		got := corpus.NDCGAtK(c.ranked, c.gains, 5)
		if math.Abs(got-c.want) > 1e-4 {
			t.Errorf("%s: corpus.NDCGAtK() = %.4f, want %.4f", c.name, got, c.want)
		}
	}
}
