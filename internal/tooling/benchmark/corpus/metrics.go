// 本文件声明跨基准共用的检索指标口径：评估深度默认值、基线容差、NDCG 计算、比率舍入与基线
// 路径段收敛。切片基准与 RAG 端到端基准复用同一份实现，避免两处各写一遍数值。
package corpus

import (
	// 标准库
	"math"
	"path/filepath"
	"sort"
	"strings"
)

// 检索评估与基线容差口径。
const (
	// RetrievalTolerance 检索指标（含零相关命中率）的容差
	RetrievalTolerance = 0.001
	// LengthTolerance 长度指标的容差
	LengthTolerance = 0.005
)

// RetrievalToleranceFor 按查询数给出检索指标的容差：基础值为 RetrievalTolerance，但检索存在
// 「个别查询抖动」——查询向量的微小差异经自适应条数阈值放大，会让命中条数在相邻取值间跳变，
// 从而以 1/查询数 的粒度改变召回类指标。因此容差至少覆盖 2 条查询的指标份额，避免把正常的
// 单条查询波动判成退化；查询数缺失时退回基础值。切片基准与 RAG 基准共用本口径。
func RetrievalToleranceFor(queries int) float64 {
	if queries <= 0 {
		return RetrievalTolerance
	}
	if scaled := 2.0 / float64(queries); scaled > RetrievalTolerance {
		return scaled
	}
	return RetrievalTolerance
}

// NDCGAtK 计算排名前 k 条的 NDCG：ranked 为排名顺序的标识序列，gains 为标识到增益的映射
// （非正增益不计入 DCG），IDCG 取全部正增益按降序排列的前 k 条；没有任何正增益时返回 0。
func NDCGAtK[T comparable](ranked []T, gains map[T]float64, k int) float64 {
	dcg := 0.0
	for pos, index := range ranked {
		if pos >= k {
			break
		}
		gain := gains[index]
		if gain <= 0 {
			continue
		}
		dcg += gain / math.Log2(float64(pos)+2)
	}
	ideal := make([]float64, 0, len(gains))
	for _, gain := range gains {
		if gain > 0 {
			ideal = append(ideal, gain)
		}
	}
	if len(ideal) == 0 {
		return 0
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(ideal)))
	if len(ideal) > k {
		ideal = ideal[:k]
	}
	idcg := 0.0
	for pos, gain := range ideal {
		idcg += gain / math.Log2(float64(pos)+2)
	}
	if idcg == 0 {
		return 0
	}
	return dcg / idcg
}

// RoundRate 把比率四舍五入到四位小数，使基线文件的评审 diff 稳定。
func RoundRate(value float64) float64 {
	return math.Round(value*10000) / 10000
}

// PathSegment 把数据集名、规模或检索路收敛为安全的单层路径段：只保留字母、数字、连字符与
// 下划线，其余替换为下划线；空值与纯分隔符退化为 unknown，避免取值逃出基线目录。
func PathSegment(raw string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	switch base {
	case "", ".", "..", string(filepath.Separator):
		return "unknown"
	}
	seg := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, base)
	if seg == "" {
		return "unknown"
	}
	return seg
}
