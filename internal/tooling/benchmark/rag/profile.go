// 本文件定义一次 RAG 评测的口径快照：检索、切片与 embedding 三条链路上决定质量的配置。
// 快照同时写进报告与基线指纹，避免不同口径下产生的指标被当成可比。
package rag

import (
	"zhongkuisec.com/zhongkui/internal/domain/ai/budget"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// RetrievalProfile 是本次检索生效的口径：融合、候选、条数决策与相关度阈值。
type RetrievalProfile struct {
	// Paths 本次执行的路（hybrid / vector / keyword）
	Paths string `json:"paths"`
	// Fusion 融合策略（rrf / weighted）
	Fusion string `json:"fusion"`
	// Candidates 每路候选条数
	Candidates int `json:"candidates"`
	// MaxTopK 条数上限
	MaxTopK int `json:"maxTopK"`
	// AdaptiveTopK 是否按候选分数分布自适应决定条数
	AdaptiveTopK bool `json:"adaptiveTopK"`
	// AdaptiveScoreRatio 自适应条数的相对分数阈值
	AdaptiveScoreRatio float64 `json:"adaptiveScoreRatio"`
	// AdaptiveMinClusterGap 自适应条数的簇间相对中心差下限
	AdaptiveMinClusterGap float64 `json:"adaptiveMinClusterGap"`
	// MinRelevanceScore 最终结果的相关度阈值（0 表示关闭）
	MinRelevanceScore float64 `json:"minRelevanceScore"`
	// MinVectorSimilarity 向量路最高分的相似度下限（0 表示关闭）
	MinVectorSimilarity float64 `json:"minVectorSimilarity"`
	// WeightVector 向量路权重（weighted 融合使用）
	WeightVector float64 `json:"weightVector"`
	// WeightKeyword 关键词路权重（weighted 融合使用）
	WeightKeyword float64 `json:"weightKeyword"`
	// FineRerank 是否开启精细重排
	FineRerank bool `json:"fineRerank"`
	// QueryRewrite 是否在检索前改写查询并做多查询融合
	QueryRewrite bool `json:"queryRewrite"`
	// QueryRewriteVariants 查询变体上限（含原查询）
	QueryRewriteVariants int `json:"queryRewriteVariants"`
	// InjectTokens 单次知识注入的 token 预算：运行期由档位上下文预算推导，基准在容量未知时按
	// 工具预留的 1/budget.InjectionSharesPerTurn 计
	InjectTokens int `json:"injectTokens"`
}

// ChunkingProfile 是本次索引的切片口径。
type ChunkingProfile struct {
	// Mode 切片模式
	Mode string `json:"mode"`
	// SizeTokens 单块 token 预算上限
	SizeTokens int `json:"sizeTokens"`
	// OverlapTokens 相邻块的接缝重叠 token
	OverlapTokens int `json:"overlapTokens"`
	// MinSizeTokens 单块 token 预算下限
	MinSizeTokens int `json:"minSizeTokens"`
}

// Profile 是一次评测的口径快照：三条链路上决定质量的配置，全部进入基线指纹。
type Profile struct {
	// Retrieval 检索口径
	Retrieval RetrievalProfile `json:"retrieval"`
	// Chunking 切片口径
	Chunking ChunkingProfile `json:"chunking"`
	// Embedding 索引所用 embedding 模型的标识
	Embedding corpus.EmbeddingIdentity `json:"embedding"`
}

// profileOf 由行为参数、embedding 标识与本次臂的开关生成口径快照：臂未覆盖的项取行为参数值，
// 保证报告里写的就是检索真正生效的值。浮点参数收敛到四位小数，使基线与报告 diff 稳定。
// 检索路维度会覆盖 Paths，因此三个臂各自拥有独立的指纹（否则三条路会被当成同一口径比较）；
// 固定条数臂会覆盖 MaxTopK，同理与 off / on 臂的指纹互不相同。
func profileOf(settings config.Settings, embedding corpus.EmbeddingIdentity, arm Arm) Profile {
	paths := settings.Retrieval.Paths
	if arm.Paths != "" {
		paths = arm.Paths
	}
	maxTopK := settings.Retrieval.MaxTopK
	if arm.FixedTopK > 0 {
		maxTopK = arm.FixedTopK
	}
	return Profile{
		Retrieval: RetrievalProfile{
			Paths:                 string(paths),
			Fusion:                string(settings.Retrieval.Fusion),
			Candidates:            settings.Retrieval.Candidates,
			MaxTopK:               maxTopK,
			AdaptiveTopK:          arm.AdaptiveTopK,
			AdaptiveScoreRatio:    corpus.RoundRate(settings.Retrieval.AdaptiveScoreRatio),
			AdaptiveMinClusterGap: corpus.RoundRate(settings.Retrieval.AdaptiveMinClusterGap),
			MinRelevanceScore:     corpus.RoundRate(settings.Retrieval.MinRelevanceScore),
			MinVectorSimilarity:   corpus.RoundRate(settings.Retrieval.MinVectorSimilarity),
			WeightVector:          corpus.RoundRate(settings.Retrieval.WeightVector),
			WeightKeyword:         corpus.RoundRate(settings.Retrieval.WeightKeyword),
			FineRerank:            arm.FineRerank,
			QueryRewrite:          arm.Rewrite,
			QueryRewriteVariants:  settings.Retrieval.QueryRewriteVariants,
			InjectTokens:          injectionTokensOf(settings),
		},
		Chunking: ChunkingProfile{
			Mode:          string(settings.Chunking.Mode),
			SizeTokens:    settings.Chunking.SizeTokens,
			OverlapTokens: settings.Chunking.OverlapTokens,
			MinSizeTokens: settings.Chunking.MinSizeTokens,
		},
		Embedding: embedding,
	}
}

// injectionTokensOf 返回评测口径下的单次知识注入 token 预算：与运行期同一份计算（预算包的
// ToolInjectionBudget），基准没有档位容量，故按容量未知口径取工具预留的 1/InjectionSharesPerTurn，
// 使基准的成本量级与生产一致。
func injectionTokensOf(settings config.Settings) int {
	limits := budget.Limits{ToolReserve: settings.Context.ToolResultReserveTokens}
	return limits.ToolInjectionBudget(budget.InjectionSharesPerTurn)
}
