// 本文件实现检索路维度的跨臂归因：在同一份索引、同一组查询与同一评估深度下，把关键词单路、
// 向量单路与混合三臂按查询逐一对齐，统计各单路的独占命中、混合相对单路的 Recall 增量，以及
// 混合最终条目分别来自哪一路——三者共同回答「混合的收益究竟由哪一路贡献」。
package rag

import (
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
)

// PathAttribution 是检索路维度下各单路对混合结果的贡献：命中分布按查询计，条目归属按混合最终
// 结果逐条计，增量是混合与单路在同一批查询上的 Recall 之差（正数表示混合更好）。
type PathAttribution struct {
	// Queries 参与归因的查询数（三臂都有结果时才计入）
	Queries int `json:"queries"`
	// KeywordHits 关键词单路命中相关文档的查询数
	KeywordHits int `json:"keywordHits"`
	// VectorHits 向量单路命中相关文档的查询数
	VectorHits int `json:"vectorHits"`
	// HybridHits 混合命中相关文档的查询数
	HybridHits int `json:"hybridHits"`
	// BothHits 两路都命中的查询数
	BothHits int `json:"bothHits"`
	// KeywordOnlyHits 只有关键词路命中的查询数（混合对关键词路独有收益的来源）
	KeywordOnlyHits int `json:"keywordOnlyHits"`
	// VectorOnlyHits 只有向量路命中的查询数
	VectorOnlyHits int `json:"vectorOnlyHits"`
	// NeitherHits 两路都未命中的查询数（混合也几乎无法补救）
	NeitherHits int `json:"neitherHits"`
	// HybridRecallGainOverKeyword 混合相对关键词单路的 Recall 增量
	HybridRecallGainOverKeyword float64 `json:"hybridRecallGainOverKeyword"`
	// HybridRecallGainOverVector 混合相对向量单路的 Recall 增量
	HybridRecallGainOverVector float64 `json:"hybridRecallGainOverVector"`
	// HybridItemsKeywordOnly 混合最终条目中只出现在关键词单路 topK 的条数
	HybridItemsKeywordOnly int `json:"hybridItemsKeywordOnly"`
	// HybridItemsVectorOnly 混合最终条目中只出现在向量单路 topK 的条数
	HybridItemsVectorOnly int `json:"hybridItemsVectorOnly"`
	// HybridItemsBoth 混合最终条目中两路 topK 都有的条数
	HybridItemsBoth int `json:"hybridItemsBoth"`
	// HybridItemsOther 混合最终条目中两路 topK 都没有的条数（去重、重排或阈值引入的差异）
	HybridItemsOther int `json:"hybridItemsOther"`
}

// computePathAttribution 计算检索路维度的归因：三臂缺任一（如 --arms keyword,vector）时返回 nil，
// 因为缺少的臂无法对齐，任何部分归因都会误导。各臂按 queryID 对齐；同一 queryID 缺失的样本跳过，
// 保证分母只统计三臂都完成评测的查询。
func computePathAttribution(arms map[config.RetrievalPaths][]sample) *PathAttribution {
	keyword, okKeyword := arms[config.RetrievalPathKeyword]
	vector, okVector := arms[config.RetrievalPathVector]
	hybrid, okHybrid := arms[config.RetrievalPathHybrid]
	if !okKeyword || !okVector || !okHybrid {
		return nil
	}
	keywordByID := samplesByQueryID(keyword)
	vectorByID := samplesByQueryID(vector)
	attribution := &PathAttribution{}
	for _, hybridSample := range hybrid {
		keywordSample, okK := keywordByID[hybridSample.queryID]
		vectorSample, okV := vectorByID[hybridSample.queryID]
		if !okK || !okV {
			continue
		}
		attribution.Queries++
		if hybridSample.hit {
			attribution.HybridHits++
		}
		switch {
		case keywordSample.hit && vectorSample.hit:
			attribution.KeywordHits++
			attribution.VectorHits++
			attribution.BothHits++
		case keywordSample.hit:
			attribution.KeywordHits++
			attribution.KeywordOnlyHits++
		case vectorSample.hit:
			attribution.VectorHits++
			attribution.VectorOnlyHits++
		default:
			attribution.NeitherHits++
		}
		attribution.HybridRecallGainOverKeyword += hybridSample.recall - keywordSample.recall
		attribution.HybridRecallGainOverVector += hybridSample.recall - vectorSample.recall
		keywordRanked := rankedSet(keywordSample.ranked)
		vectorRanked := rankedSet(vectorSample.ranked)
		for _, corpusID := range hybridSample.ranked {
			switch {
			case keywordRanked[corpusID] && vectorRanked[corpusID]:
				attribution.HybridItemsBoth++
			case keywordRanked[corpusID]:
				attribution.HybridItemsKeywordOnly++
			case vectorRanked[corpusID]:
				attribution.HybridItemsVectorOnly++
			default:
				attribution.HybridItemsOther++
			}
		}
	}
	if attribution.Queries == 0 {
		return nil
	}
	attribution.HybridRecallGainOverKeyword /= float64(attribution.Queries)
	attribution.HybridRecallGainOverVector /= float64(attribution.Queries)
	return attribution
}

// samplesByQueryID 把逐查询样本按 queryID 建索引；空 queryID 不参与对齐（预热样本没有 ID）。
func samplesByQueryID(samples []sample) map[string]sample {
	out := make(map[string]sample, len(samples))
	for _, item := range samples {
		if item.queryID == "" {
			continue
		}
		out[item.queryID] = item
	}
	return out
}

// rankedSet 把结果文档序列转为集合，用于判断混合条目是否出现在某单路的 topK 里。
func rankedSet(ranked []string) map[string]bool {
	out := make(map[string]bool, len(ranked))
	for _, id := range ranked {
		out[id] = true
	}
	return out
}
