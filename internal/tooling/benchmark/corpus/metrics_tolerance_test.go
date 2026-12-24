// 本文件覆盖基线检索容差按查询数放宽的口径：查询数越少，允许的单条查询抖动份额越大。
package corpus

import "testing"

// TestRetrievalToleranceFor 校验容差随查询数放宽：缺失查询数时退回基础值，样本越少容差越大，
// 且始终覆盖 2 条查询的指标份额。
func TestRetrievalToleranceFor(t *testing.T) {
	cases := []struct {
		queries int
		want    float64
	}{
		{queries: 0, want: RetrievalTolerance},
		{queries: -1, want: RetrievalTolerance},
		{queries: 89, want: 2.0 / 89},
		{queries: 100, want: 2.0 / 100},
		{queries: 5000, want: RetrievalTolerance},
	}
	for _, tc := range cases {
		if got := RetrievalToleranceFor(tc.queries); got != tc.want {
			t.Errorf("RetrievalToleranceFor(%d) = %v, want %v", tc.queries, got, tc.want)
		}
	}
}
