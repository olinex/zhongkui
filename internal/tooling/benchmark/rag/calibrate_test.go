// 本文件校验向量相似度下限标定的纯算法：分位摘要、推荐阈值的可分性判定、阈值扫描的约束选取。
// 采样与检索依赖数据库与模型，由命令层的集成路径覆盖，这里只锁口径。
package rag

import "testing"

// TestDistributionOf 校验分位摘要：空样本返回零值，非空样本按最近秩取分位。
func TestDistributionOf(t *testing.T) {
	if got := distributionOf(nil); got != (ScoreDistribution{}) {
		t.Errorf("空样本应返回零值，实际 %+v", got)
	}
	scores := []float64{0.9, 0.1, 0.5, 0.3, 0.7}
	got := distributionOf(scores)
	if got.Count != 5 {
		t.Errorf("Count = %d，期望 5", got.Count)
	}
	// 升序 0.1 0.3 0.5 0.7 0.9：最近秩下 P10 取第 1 个、P50 取第 3 个、P95 取第 5 个
	if got.P10 != 0.1 || got.P50 != 0.5 || got.P95 != 0.9 {
		t.Errorf("分位 = (%v, %v, %v)，期望 (0.1, 0.5, 0.9)", got.P10, got.P50, got.P95)
	}
	if scores[0] != 0.9 {
		t.Error("分位计算不得改动入参顺序")
	}
}

// TestRecommendThreshold 校验推荐阈值：可分时取正样本 P10 与负样本 P95 的中点并保留两位小数，
// 两组重叠或任一组为空时不给值。
func TestRecommendThreshold(t *testing.T) {
	positive := ScoreDistribution{Count: 10, P10: 0.62, P50: 0.71, P95: 0.82}
	negative := ScoreDistribution{Count: 10, P10: 0.18, P50: 0.31, P95: 0.44}
	threshold, ok := recommendThreshold(positive, negative)
	if !ok {
		t.Fatal("两组分布不重叠时应给出推荐阈值")
	}
	if threshold != 0.53 {
		t.Errorf("推荐阈值 = %v，期望 0.53", threshold)
	}
	if _, ok := recommendThreshold(positive, ScoreDistribution{Count: 10, P10: 0.5, P50: 0.6, P95: 0.62}); ok {
		t.Error("正样本 P10 不高于负样本 P95 时应判定不可分")
	}
	if _, ok := recommendThreshold(ScoreDistribution{}, negative); ok {
		t.Error("缺少正样本时不应给出推荐阈值")
	}
}

// TestRateBelow 校验阈值以下比例：空样本为 0，严格小于阈值才计数。
func TestRateBelow(t *testing.T) {
	if got := rateBelow(nil, 0.5); got != 0 {
		t.Errorf("空样本比例 = %v，期望 0", got)
	}
	if got := rateBelow([]float64{0.4, 0.5, 0.6, 0.45}, 0.5); got != 0.5 {
		t.Errorf("比例 = %v，期望 0.5（0.5 与 0.6 不算低于）", got)
	}
}

// TestScanThresholds 校验阈值扫描：取满足「零相关召回达标且误标率达标」的最小阈值，并核对该点上
// 的标记率、精确率与召回。
func TestScanThresholds(t *testing.T) {
	records := []QueryRecord{
		{ZeroRelevance: true, VectorTopScore: 0.10},
		{ZeroRelevance: true, VectorTopScore: 0.20},
		{ZeroRelevance: true, VectorTopScore: 0.30},
		{ZeroRelevance: true, VectorTopScore: 0.40},
		{VectorTopScore: 0.50},
		{VectorTopScore: 0.60},
		{VectorTopScore: 0.70},
		{VectorTopScore: 0.80},
		{VectorTopScore: 0.85},
		{VectorTopScore: 0.90},
	}
	got := ScanThresholds(records, 0.6, 0.15)
	if got.Queries != 10 || got.ZeroQueries != 4 {
		t.Fatalf("口径 = (%d, %d)，期望 (10, 4)", got.Queries, got.ZeroQueries)
	}
	if len(got.Points) != 81 {
		t.Errorf("扫描点 = %d，期望 81（0.10 到 0.90 步长 0.01）", len(got.Points))
	}
	if !got.Satisfied || got.Chosen == nil {
		t.Fatal("该样本应存在满足约束的阈值")
	}
	// 零相关召回需 3/4 = 0.75，即阈值要越过 0.30；有依据的查询最低分 0.50，故 0.31 处零误标
	if got.Recommended != float64(31)/100 {
		t.Errorf("推荐阈值 = %v，期望 0.31", got.Recommended)
	}
	if got.Chosen.ZeroRecall != 0.75 {
		t.Errorf("零相关召回 = %v，期望 0.75", got.Chosen.ZeroRecall)
	}
	if got.Chosen.MarkRate != 0.3 {
		t.Errorf("标记率 = %v，期望 0.3（仅 0.10 / 0.20 / 0.30 三条低于阈值）", got.Chosen.MarkRate)
	}
	if got.Chosen.Precision != 1 {
		t.Errorf("标记精确率 = %v，期望 1（被标记的三条都是零相关查询）", got.Chosen.Precision)
	}
	if got.Chosen.FalseMarkRate != 0 {
		t.Errorf("误标率 = %v，期望 0", got.Chosen.FalseMarkRate)
	}
}

// TestScanThresholdsNoSolution 校验约束无法满足的情形：零相关查询的分数全部高于有依据查询时，
// 任何阈值都不能同时兼顾召回与误标，结果只给出扫描点。
func TestScanThresholdsNoSolution(t *testing.T) {
	records := []QueryRecord{
		{ZeroRelevance: true, VectorTopScore: 0.80},
		{ZeroRelevance: true, VectorTopScore: 0.85},
		{VectorTopScore: 0.20},
		{VectorTopScore: 0.30},
	}
	got := ScanThresholds(records, 0.6, 0.15)
	if got.Satisfied || got.Chosen != nil || got.Recommended != 0 {
		t.Errorf("无解时应 Satisfied=false 且不给阈值，实际 %+v", got.Chosen)
	}
	if len(got.Points) != 81 {
		t.Errorf("无解时仍应输出扫描点，实际 %d 个", len(got.Points))
	}
}

// TestScanThresholdsEmpty 校验空明细：直接返回零值口径，不做扫描。
func TestScanThresholdsEmpty(t *testing.T) {
	got := ScanThresholds(nil, 0.6, 0.15)
	if got.Queries != 0 || got.Satisfied || len(got.Points) != 0 {
		t.Errorf("空明细应返回零值，实际 %+v", got)
	}
}
