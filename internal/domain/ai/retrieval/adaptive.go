// 本文件实现检索条数的自适应决策（CAR，Cluster-based Adaptive Retrieval）：对已按相关度降序
// 排列的融合分做一维 2-means，用高相关簇的条数作为本次最终条数；簇间差距不足以分辨时按相对
// 分数阈值回落。本文件是纯算法，不访问数据库、不调用模型。
package retrieval

import "math"

const (
	// adaptiveMaxIterations 一维 2-means 的最大迭代轮数
	adaptiveMaxIterations = 20
	// adaptiveConvergence 中心变化小于该值即视为收敛
	adaptiveConvergence = 1e-9
)

// AdaptiveTopK 依据融合分分布决定本次检索的最终条数：
//   - scores 必须已按相关度降序排列（融合后的候选顺序）；maxTopK 为上限，非正数时返回 0；
//   - 候选为空或最高分不大于 0 时返回 0（没有可用的相关依据）；
//   - 候选不超过 2 条时不聚类，直接返回候选数；
//   - 一维 2-means 分出高、低两簇且簇间相对中心差不低于 minClusterGap（参数
//     retrieval.adaptiveMinClusterGap）时，返回高簇条数（裁剪到 maxTopK）；
//   - 只有一簇，或簇间差距不足时，按 scoreRatio 相对阈值回落：保留不低于「最高分 ×
//     scoreRatio」的候选并裁剪到 maxTopK。
//
// 返回值可以为 0，表示本次没有可分辨的相关切片，由调用方按空结果处理。
func AdaptiveTopK(scores []float64, maxTopK int, scoreRatio, minClusterGap float64) int {
	if len(scores) == 0 || maxTopK <= 0 {
		return 0
	}
	top := scores[0]
	if top <= 0 {
		return 0
	}
	if len(scores) <= 2 {
		return min(len(scores), maxTopK)
	}
	high, low := splitTwoClusters(scores)
	if !separableClusters(high, low, minClusterGap) {
		return min(countAtLeast(scores, top*scoreRatio), maxTopK)
	}
	return min(len(high), maxTopK)
}

// splitTwoClusters 用一维 2-means 把分数序列分成高、低两簇（组内保持原顺序）：以序列最小 /
// 最大值为初始中心，按最近中心分组后迭代求均值，直到中心收敛或达到迭代上限。全部分数相等时
// 只有一簇，返回 (全部, nil)。
func splitTwoClusters(scores []float64) (high, low []float64) {
	lowCenter, highCenter := scores[len(scores)-1], scores[0]
	if lowCenter == highCenter {
		return scores, nil
	}
	for range adaptiveMaxIterations {
		var lowSum, highSum float64
		var lowCount, highCount int
		for _, score := range scores {
			if math.Abs(score-lowCenter) <= math.Abs(score-highCenter) {
				lowSum += score
				lowCount++
				continue
			}
			highSum += score
			highCount++
		}
		// 全部落到同一中心：无法再分簇，保持当前中心
		if lowCount == 0 || highCount == 0 {
			break
		}
		nextLow, nextHigh := lowSum/float64(lowCount), highSum/float64(highCount)
		converged := math.Abs(nextLow-lowCenter) < adaptiveConvergence &&
			math.Abs(nextHigh-highCenter) < adaptiveConvergence
		lowCenter, highCenter = nextLow, nextHigh
		if converged {
			break
		}
	}
	for _, score := range scores {
		if math.Abs(score-lowCenter) <= math.Abs(score-highCenter) {
			low = append(low, score)
			continue
		}
		high = append(high, score)
	}
	return high, low
}

// separableClusters 报告两簇是否构成可分辨的断层：低簇非空、高簇中心为正，且相对中心差
// 不低于 minClusterGap。
func separableClusters(high, low []float64, minClusterGap float64) bool {
	if len(high) == 0 || len(low) == 0 {
		return false
	}
	highCenter := average(high)
	if highCenter <= 0 {
		return false
	}
	return (highCenter-average(low))/highCenter >= minClusterGap
}

// average 返回序列均值（空序列为 0）。
func average(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sum := 0.0
	for _, value := range values {
		sum += value
	}
	return sum / float64(len(values))
}

// countAtLeast 统计序列中不低于 threshold 的条数：序列已降序，遇到首个低于阈值的元素即停止。
func countAtLeast(scores []float64, threshold float64) int {
	count := 0
	for _, score := range scores {
		if score < threshold {
			break
		}
		count++
	}
	return count
}
