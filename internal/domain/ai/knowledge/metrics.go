// 本文件声明知识检索的健康指标：重排档位不可用而降级的次数、结果集被判为低置信度的次数，
// 以及关键词路候选条数（中文关键词召回能力的线上直接观测量）。未装配 MeterProvider 时指标为
// no-op，不影响主流程。
package knowledge

import (
	"context"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
)

var (
	// retrievalMetricsOnce 保证指标只注册一次。
	retrievalMetricsOnce sync.Once
	// rerankUnavailable 统计重排档位（flash）不可用、检索降级为融合排序的次数。
	rerankUnavailable metric.Int64Counter
	// lowConfidence 统计结果集整体低于相关度阈值（无可用依据）的次数。
	lowConfidence metric.Int64Counter
	// keywordHits 记录每次检索的关键词路候选条数（含 0）。
	keywordHits metric.Int64Histogram
	// keywordTimeouts 统计关键词路 SQL 超时、该路被放弃的次数。
	keywordTimeouts metric.Int64Counter
	// keywordExceeded 统计命中行数超过候选上限、该路被放弃的次数。
	keywordExceeded metric.Int64Counter
	// rewriteFallback 统计查询改写失败（档位缺失 / 调用失败 / 超时 / 解析失败）并回落原查询的次数。
	rewriteFallback metric.Int64Counter
	// rewriteVariants 记录每次成功改写的实际变体数（含原查询）。
	rewriteVariants metric.Int64Histogram
)

// initRetrievalMetrics 惰性注册知识检索指标。
func initRetrievalMetrics() {
	retrievalMetricsOnce.Do(func() {
		meter := otel.Meter("zhongkuisec.com/zhongkui/ai/knowledge")
		rerankUnavailable, _ = meter.Int64Counter("knowledge.rerank.unavailable_total",
			metric.WithDescription("重排档位不可用而跳过重排、降级为融合排序的次数"))
		lowConfidence, _ = meter.Int64Counter("knowledge.retrieval.low_confidence_total",
			metric.WithDescription("检索结果整体低于相关度阈值（最高分不足、无可用依据）的次数"))
		keywordHits, _ = meter.Int64Histogram("knowledge.retrieval.keyword_hits",
			metric.WithDescription("单次检索的关键词路候选条数，0 表示本轮关键词路没有任何召回"),
			metric.WithUnit("1"))
		keywordTimeouts, _ = meter.Int64Counter("knowledge.keyword.timeout_total",
			metric.WithDescription("关键词路 SQL 超过 retrieval.keywordTimeoutMs 被放弃、检索降级为其余路径的次数"))
		keywordExceeded, _ = meter.Int64Counter("knowledge.keyword.exceeded_total",
			metric.WithDescription("关键词路命中行数超过 retrieval.keywordScanLimit 被放弃、检索降级为其余路径的次数"))
		rewriteFallback, _ = meter.Int64Counter("knowledge.rewrite.fallback_total",
			metric.WithDescription("查询改写失败（档位缺失、调用失败、超时或解析失败）并回落为原查询的次数"))
		rewriteVariants, _ = meter.Int64Histogram("knowledge.rewrite.variants",
			metric.WithDescription("每次成功改写的查询变体数（含原查询）"),
			metric.WithUnit("1"))
	})
}

// recordRerankUnavailable 记录一次重排不可用降级。
func recordRerankUnavailable(ctx context.Context) {
	initRetrievalMetrics()
	if rerankUnavailable != nil {
		rerankUnavailable.Add(ctx, 1)
	}
}

// recordLowConfidence 记录一次低置信度检索结果。
func recordLowConfidence(ctx context.Context) {
	initRetrievalMetrics()
	if lowConfidence != nil {
		lowConfidence.Add(ctx, 1)
	}
}

// recordKeywordHits 记录一次关键词路候选条数。
func recordKeywordHits(ctx context.Context, hits int) {
	initRetrievalMetrics()
	if keywordHits != nil {
		keywordHits.Record(ctx, int64(hits))
	}
}

// recordKeywordTimeout 记录一次关键词路超时降级。
func recordKeywordTimeout(ctx context.Context) {
	initRetrievalMetrics()
	if keywordTimeouts != nil {
		keywordTimeouts.Add(ctx, 1)
	}
}

// recordKeywordExceeded 记录一次关键词路命中行数超过候选上限而降级。
func recordKeywordExceeded(ctx context.Context) {
	initRetrievalMetrics()
	if keywordExceeded != nil {
		keywordExceeded.Add(ctx, 1)
	}
}

// recordRewriteFallback 记录一次查询改写失败回落。
func recordRewriteFallback(ctx context.Context) {
	initRetrievalMetrics()
	if rewriteFallback != nil {
		rewriteFallback.Add(ctx, 1)
	}
}

// recordRewriteVariants 记录一次成功改写的变体数。
func recordRewriteVariants(ctx context.Context, variants int) {
	initRetrievalMetrics()
	if rewriteVariants != nil {
		rewriteVariants.Record(ctx, int64(variants))
	}
}
