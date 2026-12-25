// 本文件实现检索结果集的分布判据：以「最高分相对候选分布的标准化偏离」判断该路是否存在可分辨
// 的相关命中。主判据是绝对相似度下限（retrieval.minVectorSimilarity，按 embedding 模型定标）；
// 本判据只服务没有绝对量级的关键词单路（ts_rank_cd 不可跨语料比较）与观测输出。判据只看分数分布
// 形状，不需要按模型或语料定标。本文件是纯算法，不访问数据库、不调用模型。
package retrieval

import "math"

// 置信度判据的两个定标点。
const (
	// DistinctHitSeparation 判定「最高分显著偏离候选分布」的标准差倍数：最高分与候选均值的差
	// 不足该数量标准差时，认为本次召回没有可分辨的相关命中。取 2 对应统计上常用的显著偏离口径。
	DistinctHitSeparation = 2.0
	// ConfidenceMinSamples 判定所需的最小候选条数：样本更少时标准差不可靠，不做判定（不误报）。
	ConfidenceMinSamples = 8
)

// SeparationOf 判定一组按相关度降序的候选分的分布形态，返回 (标准化偏离, 是否有判据, 是否存在
// 可分辨的相关命中)。标准化偏离为（最高分 − 候选均值）/ 候选标准差；以下情形没有判据，后两项均
// 为 false：候选少于 ConfidenceMinSamples 条。候选分没有离散度时（全部分数并列）有判据但不构成
// 偏离，第二项为 true、第三项为 false。
func SeparationOf(scores []float64) (separation float64, judged bool, distinct bool) {
	if len(scores) < ConfidenceMinSamples {
		return 0, false, false
	}
	mean, std := meanStdOf(scores)
	if std == 0 {
		return 0, true, false
	}
	separation = (scores[0] - mean) / std
	return separation, true, separation >= DistinctHitSeparation
}

// meanStdOf 返回序列的均值与总体标准差（分母为样本数）。
func meanStdOf(values []float64) (mean, std float64) {
	if len(values) == 0 {
		return 0, 0
	}
	mean = average(values)
	var squareSum float64
	for _, value := range values {
		delta := value - mean
		squareSum += delta * delta
	}
	return mean, math.Sqrt(squareSum / float64(len(values)))
}
