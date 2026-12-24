// 本文件实现在线黄金标准评测：复用 BEIR / 内置数据集的获取与裁剪结果导入基准租户（真实清洗、
// 切片与向量化），在同一份索引与同一组查询上执行一次生产口径的检索，逐查询采集质量、上下文质量、
// 成本、性能与稳定性指标；启用答案级评测时再基于注入载荷生成答案并按金标打分。评测只读取外部
// 注入的组件与 core 库，不修改任何行为参数。
package rag

import (
	// 标准库
	"context"
	"sort"
	"strings"
	"time"

	// 第三方
	"github.com/cloudwego/eino/components/retriever"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// Options 是在线黄金评测选项。
type Options struct {
	// Dataset 数据集名称（用于报告与基线指纹）
	Dataset string
	// Scale 数据集规模档位（报告与基线指纹）
	Scale string
	// Tenant 导入目标租户名；为空时由 corpus.Dataset 派生 bench-<dataset>
	Tenant string
	// TopK 检索最终条数与评估截断深度：由调用方保证为正数（命令行层统一校验并提供默认值）
	TopK int
	// Rerank 是否启用 LLM 重排（默认关闭，保证可复现与可比较）
	Rerank bool
	// Warmup 先执行后丢弃的查询条数（预热模型与连接池）
	Warmup int
	// ReuseIndex 复用基准租户已有索引：校验通过时跳过导入与向量化，仅用于不改索引的重复评测；
	// 切片参数或 embedding 模型变更后必须关闭该选项以重建索引。
	ReuseIndex bool
	// Answer 启用答案级评测：检索之后用对话模型基于注入载荷生成答案，并按金标答案精确匹配
	// 打分。要求数据集为每条查询提供金标答案（内置 longdoc 提供，BEIR 不提供），且
	// IndexDeps.Chat 非空。
	Answer bool
}

// sample 是单条查询的逐查询度量：既保留聚合所需的原始计数，也保留逐查询明细（后者只在报告输出
// 时转成 QueryRecord）。
type sample struct {
	// queryID 查询 ID
	queryID string
	// ranked 最终结果映射回 BEIR corpus ID 后的文档序列（已去重、截断到 topK）
	ranked []string
	// items 注入载荷中的命中条数
	items int
	// contentTokens 注入正文 token 之和
	contentTokens int
	// payloadTokens 载荷 JSON token 数
	payloadTokens int
	// payloadBytes 载荷 JSON 字节数
	payloadBytes int
	// goldTokens 命中相关文档的正文 token 之和
	goldTokens int
	// truncatedItems 被 SnippetLimit 截短的条数
	truncatedItems int
	// payloadTrimmed 载荷是否被结构化裁剪
	payloadTrimmed bool
	// lowConfidence 结果集是否整体低置信度
	lowConfidence bool
	// empty 最终结果是否为空
	empty bool
	// recall 该查询的文档级召回率
	recall float64
	// precision 该查询的文档级精确率（分母固定 topK）
	precision float64
	// mrr 首个相关文档的倒数排名
	mrr float64
	// ndcg 分级增益 NDCG
	ndcg float64
	// averagePrecision 该查询的平均精确率
	averagePrecision float64
	// hit 是否命中了至少一篇相关文档
	hit bool
	// embedTokens 查询侧向量化输入 token 估算
	embedTokens int
	// answer 答案级评测下模型输出的答案原文（未启用时为空）
	answer string
	// answerCorrect 答案是否命中金标答案（未启用时为 false）
	answerCorrect bool
	// answerPromptTokens 答案生成的提示词 token
	answerPromptTokens int
	// answerCompletionTokens 答案生成的回复 token
	answerCompletionTokens int
	// answerEstimated 答案用量是否靠估算（模型未回传 usage）
	answerEstimated bool
	// answerMs 答案生成耗时（毫秒）
	answerMs float64
	// answerErr 答案生成失败的错误文本（空表示成功或未启用）
	answerErr string
	// trace 检索观测快照
	trace knowledge.RetrieveTrace
	// err 检索失败的错误文本（空表示成功）
	err string
}

// relevanceOf 取出该查询的相关文档集合与分级增益：增益取 BEIR qrels 得分，缺失或非正数按 1。
func relevanceOf(ds corpus.Dataset, query corpus.Query) (relevant map[string]bool, gains map[string]float64) {
	relevant = make(map[string]bool, len(query.DocIDs))
	gains = make(map[string]float64, len(query.DocIDs))
	scores := ds.Qrels[query.ID]
	for _, id := range query.DocIDs {
		relevant[id] = true
		gain := float64(scores[id])
		if gain <= 0 {
			gain = 1
		}
		gains[id] = gain
	}
	return relevant, gains
}

// chunkStats 是索引完成后的分块规模：分块总数与全部正文 token 之和，用于索引侧成本口径。
type chunkStats struct {
	// chunks 分块总数
	chunks int
	// totalTokens 全部分块正文 token 之和
	totalTokens int
}

// loadChunkStats 统计基准租户的全部分块数与正文 token：正文按「标题路径 + 正文」拼接，与检索
// 返回的分块文本形态一致。
func loadChunkStats(ctx context.Context, db *database.DB, tenant string) (chunkStats, error) {
	var rows []ai.KnowledgeChunk
	if err := db.WithContext(ctx).
		Select("heading_path", "content").
		Where("tenant_name = ?", tenant).
		Find(&rows).Error; err != nil {
		return chunkStats{}, errors.Wrapf(err, "rag: load chunks for tenant %s", tenant)
	}
	out := chunkStats{chunks: len(rows)}
	for _, row := range rows {
		text := strings.TrimSpace(string(row.HeadingPath.Value()) + "\n" + string(row.Content.Value()))
		out.totalTokens += llm.EstimateTokens(text)
	}
	return out, nil
}

// runGoldenQuery 执行一条查询并采集逐查询度量：检索经 Searcher（与生产工具同一条适配路径）完成，
// 载荷经 RenderKnowledgeSearchResult 渲染（与工具同一口径）；启用答案级评测时再以同一份载荷
// 生成答案并按金标打分。
func runGoldenQuery(ctx context.Context, deps corpus.IndexDeps, tenant string, query corpus.Query, opts Options,
	relevant map[string]bool, gains map[string]float64, mapping map[string]string,
	snippetLimit, budgetBytes, topK int) sample {
	sample := sample{embedTokens: llm.EstimateTokens(query.Text)}
	searcher := &knowledge.Searcher{
		Retriever:  deps.Retriever,
		TenantName: tenant,
		Collector:  knowledge.NewCollector(nil),
	}
	options := []retriever.Option{knowledge.WithRetrieveTrace(&sample.trace)}
	if !opts.Rerank {
		options = append(options, knowledge.WithSkipRerank())
	}
	searcher.Options = options
	hits, err := searcher.Search(ctx, query.Text, "")
	if err != nil {
		sample.err = err.Error()
		return sample
	}
	payload, err := tools.RenderKnowledgeSearchResult(hits, snippetLimit, budgetBytes)
	if err != nil {
		sample.err = err.Error()
		return sample
	}
	sample.items = len(hits)
	sample.contentTokens = payload.ContentTokens
	sample.payloadTokens = payload.PayloadTokens
	sample.payloadBytes = payload.Bytes
	sample.truncatedItems = payload.TruncatedItems
	sample.payloadTrimmed = payload.Trimmed
	sample.empty = len(hits) == 0
	for _, hit := range hits {
		if hit.LowConfidence {
			sample.lowConfidence = true
			break
		}
	}
	for _, entry := range payload.Entries {
		if corpusID, ok := mapping[entry.DocumentID]; ok && relevant[corpusID] {
			sample.goldTokens += entry.ContentTokens
		}
	}
	sample.ranked = rankCorpusIDsFromHits(hits, mapping, topK)
	hitRank := 0
	for pos, id := range sample.ranked {
		if !relevant[id] {
			continue
		}
		sample.hit = true
		if hitRank == 0 {
			hitRank = pos + 1
		}
		sample.averagePrecision += float64(countRelevantUpTo(sample.ranked, pos, relevant)) / float64(pos+1)
	}
	if len(relevant) > 0 {
		hitsCount := 0.0
		for _, id := range sample.ranked {
			if relevant[id] {
				hitsCount++
			}
		}
		sample.recall = hitsCount / float64(len(relevant))
		sample.precision = hitsCount / float64(topK)
		sample.averagePrecision /= float64(len(relevant))
	}
	if hitRank > 0 {
		sample.mrr = 1 / float64(hitRank)
	}
	sample.ndcg = corpus.NDCGAtK(sample.ranked, gains, topK)
	// 答案级评测：用同一份注入载荷生成答案并按金标精确匹配；生成失败只记失败数，不污染准确率
	// 的分母（分母是成功生成的查询数）
	if opts.Answer {
		answer, answerErr := generateAnswer(ctx, deps.Chat, query.Text, payload.Text)
		if answerErr != nil {
			sample.answerErr = answerErr.Error()
		} else {
			sample.answer = answer.text
			sample.answerCorrect = answerMatches(answer.text, query.Answer)
			sample.answerPromptTokens = answer.promptTokens
			sample.answerCompletionTokens = answer.completionTokens
			sample.answerEstimated = answer.estimated
			sample.answerMs = float64(answer.elapsed.Microseconds()) / 1000
		}
	}
	return sample
}

// countRelevantUpTo 统计按排名序列前 pos+1 条中的相关文档数，供 MAP 计算。
func countRelevantUpTo(ranked []string, pos int, relevant map[string]bool) int {
	count := 0
	for i := 0; i <= pos && i < len(ranked); i++ {
		if relevant[ranked[i]] {
			count++
		}
	}
	return count
}

// rankCorpusIDsFromHits 把命中映射回 BEIR corpus ID：按顺序去重并截断到 topK。
func rankCorpusIDsFromHits(hits []tools.KnowledgeHit, mapping map[string]string, topK int) []string {
	seen := make(map[string]bool, len(hits))
	out := make([]string, 0, topK)
	for _, hit := range hits {
		corpusID, ok := mapping[hit.DocumentID]
		if !ok || seen[corpusID] {
			continue
		}
		seen[corpusID] = true
		out = append(out, corpusID)
		if len(out) == topK {
			break
		}
	}
	return out
}

// latencyStatsOf 汇总一组耗时样本（毫秒）：均值、P50、P95（最近秩）与最大值。
func latencyStatsOf(values []float64) LatencyStats {
	if len(values) == 0 {
		return LatencyStats{}
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	sum := 0.0
	for _, value := range sorted {
		sum += value
	}
	return LatencyStats{
		MeanMs: roundTo(sum/float64(len(sorted)), 2),
		P50Ms:  roundTo(percentileOf(sorted, 0.5), 2),
		P95Ms:  roundTo(percentileOf(sorted, 0.95), 2),
		MaxMs:  roundTo(sorted[len(sorted)-1], 2),
	}
}

// percentileOf 在已升序的样本上取最近秩分位值。
func percentileOf(sorted []float64, ratio float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(float64(len(sorted)) * ratio)
	if float64(rank) < float64(len(sorted))*ratio {
		rank++
	}
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

// roundTo 把数值保留指定小数位。
func roundTo(value float64, digits int) float64 {
	factor := 1.0
	for i := 0; i < digits; i++ {
		factor *= 10
	}
	return float64(int64(value*factor+0.5)) / factor
}

// ratioOf 返回 numerator/denominator：分母非正数时返回 0。
func ratioOf(numerator, denominator float64) float64 {
	if denominator <= 0 {
		return 0
	}
	return numerator / denominator
}

// summarizeMetrics 把全部逐查询样本聚合为质量、成本、性能与稳定性四段指标。
func summarizeMetrics(samples []sample) Metrics {
	metrics := Metrics{Health: Health{Queries: len(samples)}}
	if len(samples) == 0 {
		return metrics
	}
	var (
		contentTokens, payloadTokens, payloadBytes, goldTokens []float64
		embedTokens                                            []float64
		retrieveMs, embedMs, vectorMs, keywordMs, fuseMs       []float64
		rerankMs, answerMs                                     []float64
	)
	n := float64(len(samples))
	var (
		recall, precision, mrr, ndcg, averagePrecision, hitRate, zeroRelevance float64
		distinctDocs                                                           float64
		contextPrecision, evidencePresence                                     float64
		truncation, payloadTrim, lowConfidence, empty                          float64
		rerankCalls, rerankPrompt, rerankCompletion, modelTokens               float64
		errorsCount, rerankFallback, rerankSkipped, rerankEstimated            float64
		answerCorrect, answerEvaluated, answerPrompt, answerCompletion         float64
		answerErrors, answerEstimated                                          float64
	)
	for _, sample := range samples {
		if sample.err != "" {
			errorsCount++
			continue
		}
		recall += sample.recall
		precision += sample.precision
		mrr += sample.mrr
		ndcg += sample.ndcg
		averagePrecision += sample.averagePrecision
		if sample.hit {
			hitRate++
		} else {
			zeroRelevance++
		}
		distinctDocs += float64(len(sample.ranked))
		content := float64(sample.contentTokens)
		gold := float64(sample.goldTokens)
		contextPrecision += ratioOf(gold, content)
		if gold > 0 {
			evidencePresence++
		}
		if sample.items > 0 {
			truncation += ratioOf(float64(sample.truncatedItems), float64(sample.items))
		}
		if sample.payloadTrimmed {
			payloadTrim++
		}
		if sample.lowConfidence {
			lowConfidence++
		}
		if sample.empty {
			empty++
		}
		contentTokens = append(contentTokens, content)
		payloadTokens = append(payloadTokens, float64(sample.payloadTokens))
		payloadBytes = append(payloadBytes, float64(sample.payloadBytes))
		goldTokens = append(goldTokens, gold)
		embedTokens = append(embedTokens, float64(sample.embedTokens))
		retrieveMs = append(retrieveMs, sample.trace.TotalMs)
		embedMs = append(embedMs, sample.trace.EmbedMs)
		vectorMs = append(vectorMs, sample.trace.VectorMs)
		keywordMs = append(keywordMs, sample.trace.KeywordMs)
		fuseMs = append(fuseMs, sample.trace.FuseMs)
		rerankMs = append(rerankMs, sample.trace.RerankMs)
		rerankCalls += float64(sample.trace.RerankCalls)
		rerankPrompt += float64(sample.trace.RerankPromptTokens)
		rerankCompletion += float64(sample.trace.RerankCompletionTokens)
		modelTokens += float64(sample.embedTokens+sample.trace.RerankPromptTokens+sample.trace.RerankCompletionTokens) + content
		if sample.trace.RerankFallback {
			rerankFallback++
		}
		if sample.trace.RerankSkipped {
			rerankSkipped++
		}
		if sample.trace.RerankTokensEstimated {
			rerankEstimated++
		}
		// 答案级评测只统计成功生成的样本：失败数单列，避免把「模型不可用」算成「答错」
		switch {
		case sample.answerErr != "":
			answerErrors++
		case sample.answer != "":
			answerEvaluated++
			answerPrompt += float64(sample.answerPromptTokens)
			answerCompletion += float64(sample.answerCompletionTokens)
			answerMs = append(answerMs, sample.answerMs)
			if sample.answerCorrect {
				answerCorrect++
			}
			if sample.answerEstimated {
				answerEstimated++
			}
		}
	}
	// 相关文档集合为空的查询无法定义召回率，按成功查询数归一
	evaluated := n - errorsCount
	if evaluated <= 0 {
		evaluated = 1
	}
	metrics.Quality = Quality{
		RecallAtK:            corpus.RoundRate(recall / evaluated),
		PrecisionAtK:         corpus.RoundRate(precision / evaluated),
		MRRAtK:               corpus.RoundRate(mrr / evaluated),
		NDCGAtK:              corpus.RoundRate(ndcg / evaluated),
		MAPAtK:               corpus.RoundRate(averagePrecision / evaluated),
		HitRateAtK:           corpus.RoundRate(hitRate / evaluated),
		ZeroRelevanceRate:    corpus.RoundRate(zeroRelevance / evaluated),
		DistinctDocsAtK:      roundTo(distinctDocs/evaluated, 2),
		ContextPrecision:     corpus.RoundRate(contextPrecision / evaluated),
		NoiseRatio:           corpus.RoundRate(1 - contextPrecision/evaluated),
		EvidencePresenceRate: corpus.RoundRate(evidencePresence / evaluated),
		TruncationRate:       corpus.RoundRate(truncation / evaluated),
		PayloadTrimRate:      corpus.RoundRate(payloadTrim / evaluated),
		LowConfidenceRate:    corpus.RoundRate(lowConfidence / evaluated),
		EmptyResultRate:      corpus.RoundRate(empty / evaluated),
		AnswerAccuracy:       corpus.RoundRate(ratioOf(answerCorrect, answerEvaluated)),
	}
	metrics.Cost = Cost{
		EmbedTokensPerQuery:            roundTo(meanOf(embedTokens), 2),
		ContentTokensPerQuery:          roundTo(meanOf(contentTokens), 2),
		PayloadTokensPerQuery:          roundTo(meanOf(payloadTokens), 2),
		PayloadBytesPerQuery:           roundTo(meanOf(payloadBytes), 2),
		GoldDocTokensPerQuery:          roundTo(meanOf(goldTokens), 2),
		RerankCallsPerQuery:            corpus.RoundRate(ratioOf(rerankCalls, evaluated)),
		RerankPromptTokensPerQuery:     roundTo(ratioOf(rerankPrompt, evaluated), 2),
		RerankCompletionTokensPerQuery: roundTo(ratioOf(rerankCompletion, evaluated), 2),
		ModelTokensPerQuery:            roundTo(ratioOf(modelTokens, evaluated), 2),
		AnswerPromptTokensPerQuery:     roundTo(ratioOf(answerPrompt, answerEvaluated), 2),
		AnswerCompletionTokensPerQuery: roundTo(ratioOf(answerCompletion, answerEvaluated), 2),
		ContentTokensP50:               roundTo(percentileOf(sortedCopy(contentTokens), 0.5), 2),
		ContentTokensP95:               roundTo(percentileOf(sortedCopy(contentTokens), 0.95), 2),
		ContentTokensMax:               roundTo(maxOf(contentTokens), 2),
		PayloadTokensP95:               roundTo(percentileOf(sortedCopy(payloadTokens), 0.95), 2),
	}
	metrics.Performance = Performance{
		RetrieveMs: latencyStatsOf(retrieveMs),
		EmbedMs:    latencyStatsOf(embedMs),
		VectorMs:   latencyStatsOf(vectorMs),
		KeywordMs:  latencyStatsOf(keywordMs),
		FuseMs:     latencyStatsOf(fuseMs),
		RerankMs:   latencyStatsOf(rerankMs),
		AnswerMs:   latencyStatsOf(answerMs),
	}
	metrics.Health = Health{
		Queries:                     len(samples),
		Errors:                      int(errorsCount),
		RerankFallbackRate:          corpus.RoundRate(ratioOf(rerankFallback, evaluated)),
		RerankSkippedRate:           corpus.RoundRate(ratioOf(rerankSkipped, evaluated)),
		RerankTokenEstimatedQueries: int(rerankEstimated),
		AnswerErrors:                int(answerErrors),
		AnswerTokenEstimatedQueries: int(answerEstimated),
	}
	return metrics
}

// meanOf 返回样本均值（空样本为 0）。
func meanOf(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sum := 0.0
	for _, value := range values {
		sum += value
	}
	return sum / float64(len(values))
}

// maxOf 返回样本最大值（空样本为 0）。
func maxOf(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	max := values[0]
	for _, value := range values[1:] {
		if value > max {
			max = value
		}
	}
	return max
}

// sortedCopy 返回升序副本，供分位计算使用。
func sortedCopy(values []float64) []float64 {
	out := append([]float64(nil), values...)
	sort.Float64s(out)
	return out
}

// queryRecords 把逐查询样本转成报告明细（不含分块或文档正文）。
func queryRecords(samples []sample) []QueryRecord {
	out := make([]QueryRecord, 0, len(samples))
	for _, sample := range samples {
		out = append(out, QueryRecord{
			QueryID:        sample.queryID,
			RankedDocs:     sample.ranked,
			Items:          sample.items,
			ContentTokens:  sample.contentTokens,
			GoldDocTokens:  sample.goldTokens,
			PayloadTokens:  sample.payloadTokens,
			PayloadBytes:   sample.payloadBytes,
			TruncatedItems: sample.truncatedItems,
			PayloadTrimmed: sample.payloadTrimmed,
			LowConfidence:  sample.lowConfidence,
			Empty:          sample.empty,
			RetrieveMs:     roundTo(sample.trace.TotalMs, 2),
			EmbedMs:        roundTo(sample.trace.EmbedMs, 2),
			VectorMs:       roundTo(sample.trace.VectorMs, 2),
			KeywordMs:      roundTo(sample.trace.KeywordMs, 2),
			RerankMs:       roundTo(sample.trace.RerankMs, 2),
			Answer:         sample.answer,
			AnswerCorrect:  sample.answerCorrect,
			AnswerError:    sample.answerErr,
			AnswerMs:       roundTo(sample.answerMs, 2),
			Error:          sample.err,
		})
	}
	return out
}

// Evaluate 执行在线黄金标准评测：导入并索引语料 → 逐查询检索与度量 → 聚合报告。
// importProgress 与 queryProgress 可为 nil（不上报进度）。
func Evaluate(ctx context.Context, deps corpus.IndexDeps, ds corpus.Dataset, info corpus.DatasetInfo, opts Options,
	importProgress, queryProgress corpus.CountProgress) (Report, error) {
	if deps.Core == nil || deps.Knowledge == nil || deps.Retriever == nil || deps.Params == nil {
		return Report{}, errors.New("rag: golden benchmark requires core database, knowledge indexer, retriever and params")
	}
	if len(ds.Queries) == 0 {
		return Report{}, errors.New("rag: golden benchmark requires at least one query")
	}
	// 答案级评测的前提：有对话客户端，且每条查询都带金标答案（BEIR 只标注相关性，没有答案）
	if opts.Answer {
		if deps.Chat == nil {
			return Report{}, errors.New("rag: answer-level evaluation requires a chat model")
		}
		for _, query := range ds.Queries {
			if strings.TrimSpace(query.Answer) == "" {
				return Report{}, errors.Newf("rag: answer-level evaluation requires a gold answer, query %s has none", query.ID)
			}
		}
	}
	topK := opts.TopK
	warmup := opts.Warmup
	if warmup < 0 {
		warmup = 0
	}
	if warmup >= len(ds.Queries) {
		return Report{}, errors.Newf("rag: warmup %d leaves no query to evaluate (queries=%d)", warmup, len(ds.Queries))
	}
	tenant, err := corpus.ResolveTenant(opts.Tenant, opts.Dataset)
	if err != nil {
		return Report{}, err
	}
	start := time.Now()
	if err := corpus.EnsureTenant(ctx, deps.Core, tenant, opts.Dataset); err != nil {
		return Report{}, err
	}
	// 复用已有索引：仅在不改索引的重复评测（调 topK / rerank / 查询集合）时跳过导入与 embedding。
	// 校验不通过时不静默使用旧索引，而是回落到清空重建，保证口径与数据集一致。
	var (
		mapping       map[string]string
		importElapsed time.Duration
		reused        bool
	)
	if opts.ReuseIndex {
		reusable, existing, err := corpus.IndexReusable(ctx, deps.Core, tenant, ds)
		if err != nil {
			return Report{}, err
		}
		if reusable {
			mapping = existing
			reused = true
		}
	}
	if !reused {
		if err := corpus.ClearTenantDocuments(ctx, deps.Core, tenant); err != nil {
			return Report{}, err
		}
		importStart := time.Now()
		mapping, err = corpus.ImportDocuments(ctx, deps, tenant, ds, importProgress)
		if err != nil {
			return Report{}, err
		}
		importElapsed = time.Since(importStart)
	}
	chunks, err := loadChunkStats(ctx, deps.Core, tenant)
	if err != nil {
		return Report{}, err
	}
	settings := deps.Params.Get()
	indexStats := IndexStats{
		Documents:     len(ds.Documents),
		Chunks:        chunks.chunks,
		ContentTokens: chunks.totalTokens,
		ElapsedMs:     importElapsed.Milliseconds(),
		Reused:        reused,
	}
	if chunks.chunks > 0 {
		indexStats.ChunksPerDoc = roundTo(float64(chunks.chunks)/float64(len(ds.Documents)), 2)
	}
	if importElapsed > 0 {
		indexStats.DocsPerSecond = roundTo(float64(len(ds.Documents))/importElapsed.Seconds(), 2)
		indexStats.TokensPerSecond = roundTo(float64(chunks.totalTokens)/importElapsed.Seconds(), 2)
	}

	totalQueries := len(ds.Queries) - warmup
	done := 0
	report := Report{
		Dataset:   info,
		Tenant:    tenant,
		ChunkMode: string(settings.Chunking.Mode),
		Rerank:    opts.Rerank,
		Answer:    opts.Answer,
		TopK:      topK,
		Index:     indexStats,
	}
	// 预热：先跑若干查询后丢弃，避免模型与连接池冷启动污染指标
	for _, query := range ds.Queries[:warmup] {
		relevant, gains := relevanceOf(ds, query)
		_ = runGoldenQuery(ctx, deps, tenant, query, opts, relevant, gains, mapping,
			settings.Agent.RetrievedDocSnippetLimit, settings.Context.ToolResultTrimBytes, topK)
	}
	measureStart := time.Now()
	samples := make([]sample, 0, totalQueries)
	for _, query := range ds.Queries[warmup:] {
		relevant, gains := relevanceOf(ds, query)
		sample := runGoldenQuery(ctx, deps, tenant, query, opts, relevant, gains, mapping,
			settings.Agent.RetrievedDocSnippetLimit, settings.Context.ToolResultTrimBytes, topK)
		sample.queryID = query.ID
		samples = append(samples, sample)
		done++
		if queryProgress != nil {
			queryProgress(done, totalQueries)
		}
	}
	report.Metrics = summarizeMetrics(samples)
	report.Metrics.Performance.QueriesPerSecond = roundTo(ratioOf(float64(len(samples)), time.Since(measureStart).Seconds()), 2)
	report.Queries = queryRecords(samples)
	report.ElapsedMs = time.Since(start).Milliseconds()
	return report, nil
}
