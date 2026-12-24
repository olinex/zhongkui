// 本文件实现重排基准：融合负责粗粒度排序，精细重排是可独立开关的后处理；基准在同一份索引、
// 同一组查询与同一 topK 下依次执行「关闭 / 开启精细重排」两个臂，逐臂输出与端到端基准同口径的
// 指标。索引只导入一次，因此两个臂的差异只能归因于精细重排本身。
package rag

import (
	// 标准库
	"context"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// RerankArmReport 是单一基准臂的评测结果：是否开启精细重排、四段指标与逐查询明细。
type RerankArmReport struct {
	// FineRerank 该臂是否开启精细重排
	FineRerank bool `json:"fineRerank"`
	// Metrics 质量、成本、性能与稳定性四段指标
	Metrics
	// Queries 逐查询明细（不携带分块或文档正文）
	Queries []QueryRecord `json:"queries,omitempty"`
}

// RerankReport 是重排基准结果：共享的索引与口径信息 + 逐臂指标。
type RerankReport struct {
	// Dataset 数据集与裁剪规模
	Dataset corpus.DatasetInfo `json:"dataset"`
	// Tenant 导入的基准租户
	Tenant string `json:"tenant"`
	// ChunkMode 本次索引使用的切片模式（取自 chunking.mode）
	ChunkMode string `json:"chunkMode"`
	// Answer 是否启用答案级评测
	Answer bool `json:"answer"`
	// TopK 本次评测的评估深度（命令行 --top-k，只决定指标 @K）
	TopK int `json:"topK"`
	// MaxTopK 本次评测的检索条数上限（取自 retrieval.maxTopK）
	MaxTopK int `json:"maxTopK"`
	// AdaptiveTopK 本次评测是否启用自适应条数（取自 retrieval.adaptiveTopK）
	AdaptiveTopK bool `json:"adaptiveTopK"`
	// Index 索引侧规模与耗时
	Index IndexStats `json:"index"`
	// Rankings 逐臂的指标（顺序即命令行请求顺序）
	Rankings []RerankArmReport `json:"rankings"`
	// ElapsedMs 评测总耗时（毫秒，含导入）
	ElapsedMs int64 `json:"elapsedMs"`
}

// RerankArmGateable 报告该臂是否参与基线门禁：开启精细重排依赖模型生成、排序结果不确定，
// 只允许落盘基线，比较降级为告警；关闭精细重排的臂可比较。
func RerankArmGateable(fineRerank bool) bool {
	return !fineRerank
}

// EvaluateRerank 执行重排基准：导入（或复用）索引一次，然后对每个臂依次预热与评测并聚合指标。
// queryProgress 可为 nil（不上报进度）；它按「查询数 × 臂数」的总量累计推进。
func EvaluateRerank(ctx context.Context, deps corpus.IndexDeps, ds corpus.Dataset, info corpus.DatasetInfo,
	opts Options, arms []bool, queryProgress corpus.CountProgress) (RerankReport, error) {
	if deps.Core == nil || deps.Knowledge == nil || deps.Retriever == nil || deps.Params == nil {
		return RerankReport{}, errors.New("rag: rerank benchmark requires core database, knowledge indexer, retriever and params")
	}
	if len(ds.Queries) == 0 {
		return RerankReport{}, errors.New("rag: rerank benchmark requires at least one query")
	}
	if len(arms) == 0 {
		return RerankReport{}, errors.New("rag: rerank benchmark requires at least one arm")
	}
	if err := validateAnswers(deps, ds, opts); err != nil {
		return RerankReport{}, err
	}
	start := time.Now()
	prepared, err := prepareIndex(ctx, deps, ds, opts)
	if err != nil {
		return RerankReport{}, err
	}
	settings := deps.Params.Get()
	report := RerankReport{
		Dataset:      info,
		Tenant:       prepared.tenant,
		ChunkMode:    string(settings.Chunking.Mode),
		Answer:       opts.Answer,
		TopK:         opts.TopK,
		MaxTopK:      settings.Retrieval.MaxTopK,
		AdaptiveTopK: settings.Retrieval.AdaptiveTopK,
		Index:        prepared.stats,
		Rankings:     make([]RerankArmReport, 0, len(arms)),
	}
	for _, fineRerank := range arms {
		samples, measureElapsed, err := evaluateRanking(ctx, deps, ds, prepared, opts, fineRerank, queryProgress)
		if err != nil {
			return RerankReport{}, err
		}
		metrics := summarizeMetrics(samples)
		metrics.Performance.QueriesPerSecond = roundTo(ratioOf(float64(len(samples)), measureElapsed.Seconds()), 2)
		report.Rankings = append(report.Rankings, RerankArmReport{
			FineRerank: fineRerank,
			Metrics:    metrics,
			Queries:    queryRecords(samples),
		})
	}
	report.ElapsedMs = time.Since(start).Milliseconds()
	return report, nil
}
