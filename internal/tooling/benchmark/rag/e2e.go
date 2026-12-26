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
	"zhongkuisec.com/zhongkui/internal/domain/ai/budget"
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
	// Scale 数据集规模档位（用于派生基准租户名与索引未就绪提示；报告里的规模取 DatasetInfo.Scale）
	Scale corpus.Scale
	// Tenant 显式指定的基准租户名（可空）：为空时由绑定文件决定——准备阶段可生成随机名并写入
	// 绑定文件，评测阶段则要求绑定文件已存在
	Tenant string
	// TopK 检索最终条数与评估截断深度：由调用方保证为正数（命令行层统一校验并提供默认值）
	TopK int
	// FineRerank 端到端评测覆盖的重排开关：是否开启精细重排（自适应条数取行为参数当前值）；
	// 基准臂评测由调用方按 ArmFor 构造臂，不读本字段
	FineRerank bool
	// Rewrite 端到端评测覆盖的查询改写开关：是否在检索前改写查询并做多查询融合
	Rewrite bool
	// Warmup 先执行后丢弃的查询条数（预热模型与连接池）
	Warmup int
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
	// ranked 实际注入载荷的条目映射回 BEIR corpus ID 后的文档序列（已去重，不按固定深度截断）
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
	// omittedItems 因注入预算不足未注入的条数
	omittedItems int
	// conflicts 实际注入的冲突条数
	conflicts int
	// payloadTrimmed 载荷是否被结构化裁剪
	payloadTrimmed bool
	// lowConfidence 结果集是否整体低置信度
	lowConfidence bool
	// empty 注入载荷是否为空（没有命中，或命中全部未注入）
	empty bool
	// recall 该查询的文档级召回率
	recall float64
	// precision 该查询的文档级精确率（分母是实际注入的文档数）
	precision float64
	// mrr 首个相关文档的倒数排名
	mrr float64
	// ndcg 分级增益 NDCG
	ndcg float64
	// averagePrecision 该查询的平均精确率
	averagePrecision float64
	// hit 是否命中了至少一篇相关文档
	hit bool
	// hitRank 首个相关文档在注入集合中的排名（1 起；0 表示未命中）
	hitRank int
	// relevantDocs 该查询标注的相关文档数
	relevantDocs int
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
	// rewriteCalls 查询改写模型调用次数
	rewriteCalls int
	// rewritePromptTokens 查询改写提示词 token
	rewritePromptTokens int
	// rewriteCompletionTokens 查询改写回复 token
	rewriteCompletionTokens int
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
// 生成答案并按金标打分。臂开关（精细重排 / 自适应条数 / 固定条数）按次覆盖检索器默认值；注入
// 预算与检索条数上限取自评测口径（见 injectionTokensOf、budget.RetrievalCap 与 retrievalCapFor）。
// 质量指标的评估集合是实际注入载荷的条目，而不是按固定深度截断：否则第 K 条之后的注入内容只计
// 成本不计质量。
func runGoldenQuery(ctx context.Context, deps corpus.IndexDeps, tenant string, query corpus.Query, opts Options,
	arm Arm, relevant map[string]bool, gains map[string]float64, mapping map[string]string, docIDs []uint,
	injectTokens, retrievalCap, budgetBytes int) sample {
	sample := sample{embedTokens: llm.EstimateTokens(query.Text)}
	searcher := &knowledge.Searcher{
		Retriever:  deps.Retriever,
		TenantName: tenant,
		MaxTopK:    retrievalCap,
		Collector:  knowledge.NewCollector(nil),
	}
	searcher.Options = []retriever.Option{
		knowledge.WithRetrieveTrace(&sample.trace),
		knowledge.WithFineRerank(arm.FineRerank),
		knowledge.WithAdaptiveTopK(arm.AdaptiveTopK),
		knowledge.WithQueryRewrite(arm.Rewrite),
		// 只评测本次导入的语料：系统租户与其他租户的文档不参与候选，否则会占用 topK 名额
		knowledge.WithDocIDs(docIDs),
	}
	// 检索路维度显式覆盖本次执行的路；其余维度保持空以沿用行为参数 retrieval.paths
	if arm.Paths != "" {
		searcher.Options = append(searcher.Options, knowledge.WithSearchPaths(arm.Paths))
	}
	outcome, err := searcher.Search(ctx, query.Text, "")
	if err != nil {
		sample.err = err.Error()
		return sample
	}
	hits := outcome.Hits
	// 低置信度取检索快照的结果集级事实：空结果也计入（工具层同样把无命中视为低置信度）
	sample.lowConfidence = sample.trace.LowConfidence
	payload, err := tools.RenderKnowledgeSearchResult(hits, outcome.Conflicts, injectTokens, budgetBytes)
	if err != nil {
		sample.err = err.Error()
		return sample
	}
	sample.items = len(hits)
	sample.contentTokens = payload.ContentTokens
	sample.payloadTokens = payload.PayloadTokens
	sample.payloadBytes = payload.Bytes
	sample.omittedItems = payload.OmittedItems
	sample.conflicts = payload.Conflicts
	sample.payloadTrimmed = payload.Trimmed
	sample.rewriteCalls = sample.trace.RewriteCalls
	sample.rewritePromptTokens = sample.trace.RewritePromptTokens
	sample.rewriteCompletionTokens = sample.trace.RewriteCompletionTokens
	sample.applyPayloadMetrics(payload, mapping, relevant, gains)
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

// applyPayloadMetrics 按实际注入载荷填充相关性指标与相关文档 token：评估集合是注入条目（注入顺序
// 即排名顺序），因注入预算未注入的命中不在模型上下文里、不计入任何指标；注入集合为空时长度相关
// 分母取 0 的路径一律返回 0（见 ratioOf 与 corpus.NDCGAtK 的零深度处理），不产生除零或 NaN。
func (s *sample) applyPayloadMetrics(payload tools.KnowledgePayload, mapping map[string]string,
	relevant map[string]bool, gains map[string]float64) {
	s.empty = len(payload.Entries) == 0
	s.ranked = rankCorpusIDsFromEntries(payload.Entries, mapping)
	for _, entry := range payload.Entries {
		if corpusID, ok := mapping[entry.DocumentID]; ok && relevant[corpusID] {
			s.goldTokens += entry.ContentTokens
		}
	}
	hitRank := 0
	for pos, id := range s.ranked {
		if !relevant[id] {
			continue
		}
		s.hit = true
		if hitRank == 0 {
			hitRank = pos + 1
		}
		s.averagePrecision += float64(countRelevantUpTo(s.ranked, pos, relevant)) / float64(pos+1)
	}
	if len(relevant) > 0 {
		s.relevantDocs = len(relevant)
		hitsCount := 0.0
		for _, id := range s.ranked {
			if relevant[id] {
				hitsCount++
			}
		}
		s.recall = hitsCount / float64(len(relevant))
		// 精确率分母是本次注入的文档数：注入集合为空时 ratioOf 返回 0
		s.precision = ratioOf(hitsCount, float64(len(s.ranked)))
		s.averagePrecision /= float64(len(relevant))
	}
	s.hitRank = hitRank
	if hitRank > 0 {
		s.mrr = 1 / float64(hitRank)
	}
	s.ndcg = corpus.NDCGAtK(s.ranked, gains, len(s.ranked))
}

// rankCorpusIDsFromEntries 把注入载荷的条目映射回 BEIR corpus ID：按注入顺序去重、跳过映射缺失的
// 条目，不按固定深度截断——评估集合就是模型真正看到的上下文，注入几条就评几条。
func rankCorpusIDsFromEntries(entries []tools.KnowledgePayloadEntry, mapping map[string]string) []string {
	seen := make(map[string]bool, len(entries))
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		corpusID, ok := mapping[entry.DocumentID]
		if !ok || seen[corpusID] {
			continue
		}
		seen[corpusID] = true
		out = append(out, corpusID)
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
		pathStageMs                                            []float64
		rerankMs, answerMs                                     []float64
	)
	n := float64(len(samples))
	var (
		recall, precision, mrr, ndcg, averagePrecision, hitRate, zeroRelevance float64
		distinctDocs                                                           float64
		contextPrecision, evidencePresence                                     float64
		budgetOmit, payloadTrim, lowConfidence, empty                          float64
		noiseFlagged, hitFlagged, conflictQueries                              float64
		rerankCalls, rerankPrompt, rerankCompletion, modelTokens               float64
		rewriteCalls, rewritePrompt, rewriteCompletion                         float64
		retrievalTopKs                                                         []float64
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
			if sample.lowConfidence {
				hitFlagged++
			}
		} else {
			zeroRelevance++
			if sample.lowConfidence {
				noiseFlagged++
			}
		}
		distinctDocs += float64(len(sample.ranked))
		content := float64(sample.contentTokens)
		gold := float64(sample.goldTokens)
		contextPrecision += ratioOf(gold, content)
		if gold > 0 {
			evidencePresence++
		}
		if sample.items > 0 {
			budgetOmit += ratioOf(float64(sample.omittedItems), float64(sample.items))
		}
		if sample.conflicts > 0 {
			conflictQueries++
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
		pathStageMs = append(pathStageMs, sample.trace.PathStageMs)
		fuseMs = append(fuseMs, sample.trace.FuseMs)
		rerankMs = append(rerankMs, sample.trace.RerankMs)
		rerankCalls += float64(sample.trace.RerankCalls)
		rerankPrompt += float64(sample.trace.RerankPromptTokens)
		rerankCompletion += float64(sample.trace.RerankCompletionTokens)
		rewriteCalls += float64(sample.rewriteCalls)
		rewritePrompt += float64(sample.rewritePromptTokens)
		rewriteCompletion += float64(sample.rewriteCompletionTokens)
		retrievalTopKs = append(retrievalTopKs, float64(sample.trace.TopK))
		modelTokens += float64(sample.embedTokens+sample.trace.RerankPromptTokens+sample.trace.RerankCompletionTokens+
			sample.rewritePromptTokens+sample.rewriteCompletionTokens) + content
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
		Recall:                  corpus.RoundRate(recall / evaluated),
		Precision:               corpus.RoundRate(precision / evaluated),
		MRR:                     corpus.RoundRate(mrr / evaluated),
		NDCG:                    corpus.RoundRate(ndcg / evaluated),
		MAP:                     corpus.RoundRate(averagePrecision / evaluated),
		HitRate:                 corpus.RoundRate(hitRate / evaluated),
		ZeroRelevanceRate:       corpus.RoundRate(zeroRelevance / evaluated),
		DistinctDocs:            roundTo(distinctDocs/evaluated, 2),
		ContextPrecision:        corpus.RoundRate(contextPrecision / evaluated),
		NoiseRatio:              corpus.RoundRate(1 - contextPrecision/evaluated),
		EvidencePresenceRate:    corpus.RoundRate(evidencePresence / evaluated),
		BudgetOmitRate:          corpus.RoundRate(budgetOmit / evaluated),
		ConflictRate:            corpus.RoundRate(conflictQueries / evaluated),
		PayloadTrimRate:         corpus.RoundRate(payloadTrim / evaluated),
		LowConfidenceRate:       corpus.RoundRate(lowConfidence / evaluated),
		NoiseFlagRate:           corpus.RoundRate(ratioOf(noiseFlagged, zeroRelevance)),
		NoiseFlagFalseAlarmRate: corpus.RoundRate(ratioOf(hitFlagged, hitRate)),
		EmptyResultRate:         corpus.RoundRate(empty / evaluated),
		AnswerAccuracy:          corpus.RoundRate(ratioOf(answerCorrect, answerEvaluated)),
	}
	metrics.Cost = Cost{
		EmbedTokensPerQuery:             roundTo(meanOf(embedTokens), 2),
		ContentTokensPerQuery:           roundTo(meanOf(contentTokens), 2),
		PayloadTokensPerQuery:           roundTo(meanOf(payloadTokens), 2),
		PayloadBytesPerQuery:            roundTo(meanOf(payloadBytes), 2),
		GoldDocTokensPerQuery:           roundTo(meanOf(goldTokens), 2),
		RerankCallsPerQuery:             corpus.RoundRate(ratioOf(rerankCalls, evaluated)),
		RerankPromptTokensPerQuery:      roundTo(ratioOf(rerankPrompt, evaluated), 2),
		RerankCompletionTokensPerQuery:  roundTo(ratioOf(rerankCompletion, evaluated), 2),
		RewriteCallsPerQuery:            corpus.RoundRate(ratioOf(rewriteCalls, evaluated)),
		RewritePromptTokensPerQuery:     roundTo(ratioOf(rewritePrompt, evaluated), 2),
		RewriteCompletionTokensPerQuery: roundTo(ratioOf(rewriteCompletion, evaluated), 2),
		ModelTokensPerQuery:             roundTo(ratioOf(modelTokens, evaluated), 2),
		AnswerPromptTokensPerQuery:      roundTo(ratioOf(answerPrompt, answerEvaluated), 2),
		AnswerCompletionTokensPerQuery:  roundTo(ratioOf(answerCompletion, answerEvaluated), 2),
		ContentTokensP50:                roundTo(percentileOf(sortedCopy(contentTokens), 0.5), 2),
		ContentTokensP95:                roundTo(percentileOf(sortedCopy(contentTokens), 0.95), 2),
		ContentTokensMax:                roundTo(maxOf(contentTokens), 2),
		PayloadTokensP95:                roundTo(percentileOf(sortedCopy(payloadTokens), 0.95), 2),
	}
	metrics.Performance = Performance{
		RetrieveMs:  latencyStatsOf(retrieveMs),
		EmbedMs:     latencyStatsOf(embedMs),
		VectorMs:    latencyStatsOf(vectorMs),
		KeywordMs:   latencyStatsOf(keywordMs),
		PathStageMs: latencyStatsOf(pathStageMs),
		FuseMs:      latencyStatsOf(fuseMs),
		RerankMs:    latencyStatsOf(rerankMs),
		AnswerMs:    latencyStatsOf(answerMs),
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
	metrics.RetrievalTopK = TopKStats{
		Mean: roundTo(meanOf(retrievalTopKs), 2),
		P50:  roundTo(percentileOf(sortedCopy(retrievalTopKs), 0.5), 2),
		P95:  roundTo(percentileOf(sortedCopy(retrievalTopKs), 0.95), 2),
		Max:  roundTo(maxOf(retrievalTopKs), 2),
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
			QueryID:          sample.queryID,
			RankedDocs:       sample.ranked,
			RelevantDocs:     sample.relevantDocs,
			HitRank:          sample.hitRank,
			Recall:           corpus.RoundRate(sample.recall),
			Precision:        corpus.RoundRate(sample.precision),
			MRR:              corpus.RoundRate(sample.mrr),
			NDCG:             corpus.RoundRate(sample.ndcg),
			AveragePrecision: corpus.RoundRate(sample.averagePrecision),
			ZeroRelevance:    sample.err == "" && !sample.hit,
			VectorTopScore:   sample.trace.VectorTopScore,
			KeywordTopScore:  sample.trace.KeywordTopScore,
			Items:            sample.items,
			ContentTokens:    sample.contentTokens,
			GoldDocTokens:    sample.goldTokens,
			PayloadTokens:    sample.payloadTokens,
			PayloadBytes:     sample.payloadBytes,
			OmittedItems:     sample.omittedItems,
			PayloadTrimmed:   sample.payloadTrimmed,
			LowConfidence:    sample.lowConfidence,
			Empty:            sample.empty,
			RetrieveMs:       roundTo(sample.trace.TotalMs, 2),
			EmbedMs:          roundTo(sample.trace.EmbedMs, 2),
			VectorMs:         roundTo(sample.trace.VectorMs, 2),
			KeywordMs:        roundTo(sample.trace.KeywordMs, 2),
			PathStageMs:      roundTo(sample.trace.PathStageMs, 2),
			RerankMs:         roundTo(sample.trace.RerankMs, 2),
			Answer:           sample.answer,
			AnswerCorrect:    sample.answerCorrect,
			AnswerError:      sample.answerErr,
			AnswerMs:         roundTo(sample.answerMs, 2),
			Error:            sample.err,
		})
	}
	return out
}

// preparedIndex 是导入完成后的索引上下文：基准租户、corpus ID 映射与索引侧规模统计。
// 同一份索引可被多个排序模式复用（重排基准的核心前提：各模式差异只能归因于排序模式本身）。
type preparedIndex struct {
	// tenant 导入的基准租户名
	tenant string
	// mapping 知识文档 ID → corpus 文档 ID
	mapping map[string]string
	// stats 索引侧规模与耗时统计
	stats IndexStats
}

// ErrIndexNotReady 表示基准租户没有可直接复用的索引：评测默认只复用已向量化的数据，缺索引时
// 返回本错误，由命令行提示先执行准备命令（--prepare-index），避免隐式触发耗时的全量向量化。
var ErrIndexNotReady = errors.New("rag: benchmark index is not ready")

// resolveTenantForEvaluate 解析评测使用的租户：显式指定优先；否则读取绑定文件，缺失或索引未就绪
// 时返回 ErrIndexNotReady，提示先执行准备命令。绑定文件把「语料 → 租户」的事实落盘，评测不再
// 依据数据集与档位推导名称。
func resolveTenantForEvaluate(explicit, dataset string, scale corpus.Scale) (string, error) {
	if tenant := strings.TrimSpace(explicit); tenant != "" {
		if err := corpus.ValidateTenantName(tenant); err != nil {
			return "", err
		}
		return tenant, nil
	}
	binding, ok, err := LoadTenantBinding(TenantBindingPath(dataset, string(scale)))
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.Wrapf(ErrIndexNotReady,
			"no tenant binding for dataset %s (%s); run --prepare-index first", dataset, scale)
	}
	if err := corpus.ValidateTenantName(binding.Tenant); err != nil {
		return "", err
	}
	return binding.Tenant, nil
}

// resolveTenantForPrepare 解析准备索引使用的租户：显式指定优先；否则复用绑定文件里的既有租户
// （保证 --prepare-index 幂等）；两者都没有时生成随机名并返回 generated=true，由调用方在导入
// 成功后写入绑定文件。
func resolveTenantForPrepare(explicit, dataset string, scale corpus.Scale) (tenant string, generated bool, err error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		if err := corpus.ValidateTenantName(trimmed); err != nil {
			return "", false, err
		}
		return trimmed, false, nil
	}
	binding, ok, err := LoadTenantBinding(TenantBindingPath(dataset, string(scale)))
	if err != nil {
		return "", false, err
	}
	if ok {
		if err := corpus.ValidateTenantName(binding.Tenant); err != nil {
			return "", false, err
		}
		return binding.Tenant, false, nil
	}
	tenant, err = corpus.NewTenantName()
	if err != nil {
		return "", false, err
	}
	return tenant, true, nil
}

// prepareIndex 确保基准租户存在并复用已就绪索引，随后统计分块规模：默认评测不再隐式导入与
// 向量化，索引缺失或与数据集不一致时返回 ErrIndexNotReady（先执行 Prepare）。
func prepareIndex(ctx context.Context, deps corpus.IndexDeps, ds corpus.Dataset, opts Options) (preparedIndex, error) {
	tenant, err := resolveTenantForEvaluate(opts.Tenant, opts.Dataset, opts.Scale)
	if err != nil {
		return preparedIndex{}, err
	}
	if err := corpus.EnsureTenant(ctx, deps.Core, tenant, opts.Dataset); err != nil {
		return preparedIndex{}, err
	}
	reusable, mapping, err := corpus.IndexReusable(ctx, deps.Core, tenant, ds)
	if err != nil {
		return preparedIndex{}, err
	}
	if !reusable {
		return preparedIndex{}, errors.Wrapf(ErrIndexNotReady,
			"tenant %s has no reusable index for dataset %s (%s)", tenant, opts.Dataset, opts.Scale)
	}
	// 复用路径与重建路径必须共享同一份统计：没有统计时向量检索的执行计划会在「索引扫描 / 顺序
	// 扫描」之间漂移，同一份索引返回略有差异的近邻，基线与复跑因此出现在容差之内的无归因抖动
	if err := corpus.AnalyzeIndexTables(ctx, deps.Core); err != nil {
		return preparedIndex{}, err
	}
	chunks, err := loadChunkStats(ctx, deps.Core, tenant)
	if err != nil {
		return preparedIndex{}, err
	}
	stats := IndexStats{
		Documents:     len(ds.Documents),
		Chunks:        chunks.chunks,
		ContentTokens: chunks.totalTokens,
		Reused:        true,
	}
	if chunks.chunks > 0 {
		stats.ChunksPerDoc = roundTo(float64(chunks.chunks)/float64(len(ds.Documents)), 2)
	}
	return preparedIndex{tenant: tenant, mapping: mapping, stats: stats}, nil
}

// Prepare 重建基准索引（清空租户 → 导入 → 向量化）并返回索引统计：把耗时的向量化与评测分离，
// 评测默认只复用已就绪索引，索引缺失时要求先执行本步骤。importProgress 可为 nil。
// Prepare 重建基准索引（清空租户 → 导入 → 向量化）并返回索引统计与实际使用的租户名：把耗时的
// 向量化与评测分离，评测默认只复用已就绪索引，索引缺失时要求先执行本步骤。租户解析顺序为
// 显式 --tenant → 绑定文件既有租户 → 随机生成；导入成功后写回绑定文件，供后续评测定位索引。
// importProgress 可为 nil。
func Prepare(ctx context.Context, deps corpus.IndexDeps, ds corpus.Dataset, opts Options,
	importProgress corpus.CountProgress) (IndexStats, string, error) {
	if deps.Core == nil || deps.Knowledge == nil {
		return IndexStats{}, "", errors.New("rag: index preparation requires core database and knowledge indexer")
	}
	if len(ds.Documents) == 0 {
		return IndexStats{}, "", errors.New("rag: index preparation requires at least one document")
	}
	tenant, _, err := resolveTenantForPrepare(opts.Tenant, opts.Dataset, opts.Scale)
	if err != nil {
		return IndexStats{}, "", err
	}
	if err := corpus.EnsureTenant(ctx, deps.Core, tenant, opts.Dataset); err != nil {
		return IndexStats{}, "", err
	}
	if err := corpus.ClearTenantDocuments(ctx, deps.Core, tenant); err != nil {
		return IndexStats{}, "", err
	}
	importStart := time.Now()
	if _, err := corpus.ImportDocuments(ctx, deps, tenant, ds, importProgress); err != nil {
		return IndexStats{}, "", err
	}
	importElapsed := time.Since(importStart)
	// 导入后立即统计信息：新写入的行尚未被 autovacuum 收集时，向量检索的执行计划可能在
	// 「索引扫描 / 顺序扫描」之间漂移，使同一份索引在不同进程里返回略有差异的近邻，基线因此
	// 出现无法解释的抖动；在此显式 ANALYZE 让后续评测固定在同一份统计上。
	if err := corpus.AnalyzeIndexTables(ctx, deps.Core); err != nil {
		return IndexStats{}, "", err
	}
	chunks, err := loadChunkStats(ctx, deps.Core, tenant)
	if err != nil {
		return IndexStats{}, "", err
	}
	stats := IndexStats{
		Documents:     len(ds.Documents),
		Chunks:        chunks.chunks,
		ContentTokens: chunks.totalTokens,
		ElapsedMs:     importElapsed.Milliseconds(),
	}
	if chunks.chunks > 0 {
		stats.ChunksPerDoc = roundTo(float64(chunks.chunks)/float64(len(ds.Documents)), 2)
	}
	if importElapsed > 0 {
		stats.DocsPerSecond = roundTo(float64(len(ds.Documents))/importElapsed.Seconds(), 2)
		stats.TokensPerSecond = roundTo(float64(chunks.totalTokens)/importElapsed.Seconds(), 2)
	}
	if err := SaveTenantBinding(TenantBindingPath(opts.Dataset, string(opts.Scale)), TenantBinding{
		Dataset:   opts.Dataset,
		Scale:     string(opts.Scale),
		Tenant:    tenant,
		Documents: stats.Documents,
		Chunks:    stats.Chunks,
	}); err != nil {
		return IndexStats{}, "", err
	}
	return stats, tenant, nil
}

// validateAnswers 校验答案级评测的前提：有对话客户端，且每条查询都带金标答案（BEIR 只标注
// 相关性，没有答案）。
func validateAnswers(deps corpus.IndexDeps, ds corpus.Dataset, opts Options) error {
	if !opts.Answer {
		return nil
	}
	if deps.Chat == nil {
		return errors.New("rag: answer-level evaluation requires a chat model")
	}
	for _, query := range ds.Queries {
		if strings.TrimSpace(query.Answer) == "" {
			return errors.Newf("rag: answer-level evaluation requires a gold answer, query %s has none", query.ID)
		}
	}
	return nil
}

// evaluateRanking 在已就绪的索引上按给定臂执行预热与逐查询评测，返回逐查询样本与本次评测耗时
// （不含导入与预热）。progress 可为 nil。
func evaluateRanking(ctx context.Context, deps corpus.IndexDeps, ds corpus.Dataset, prepared preparedIndex,
	opts Options, arm Arm, progress corpus.CountProgress) ([]sample, time.Duration, error) {
	warmup := opts.Warmup
	if warmup < 0 {
		warmup = 0
	}
	if warmup >= len(ds.Queries) {
		return nil, 0, errors.Newf("rag: warmup %d leaves no query to evaluate (queries=%d)", warmup, len(ds.Queries))
	}
	settings := deps.Params.Get()
	injectTokens := injectionTokensOf(settings)
	retrievalCap := retrievalCapFor(arm, budget.RetrievalCap(injectTokens, settings.Chunking.MinSizeTokens,
		settings.Retrieval.MaxTopK))
	budgetBytes := settings.Context.ToolResultTrimBytes
	docIDs := corpus.CorpusDocIDs(prepared.mapping)
	// 预热：先跑若干查询后丢弃，避免模型与连接池冷启动污染指标
	for _, query := range ds.Queries[:warmup] {
		relevant, gains := relevanceOf(ds, query)
		_ = runGoldenQuery(ctx, deps, prepared.tenant, query, opts, arm, relevant, gains, prepared.mapping, docIDs,
			injectTokens, retrievalCap, budgetBytes)
	}
	totalQueries := len(ds.Queries) - warmup
	done := 0
	measureStart := time.Now()
	samples := make([]sample, 0, totalQueries)
	for _, query := range ds.Queries[warmup:] {
		relevant, gains := relevanceOf(ds, query)
		sample := runGoldenQuery(ctx, deps, prepared.tenant, query, opts, arm, relevant, gains, prepared.mapping, docIDs,
			injectTokens, retrievalCap, budgetBytes)
		sample.queryID = query.ID
		samples = append(samples, sample)
		done++
		if progress != nil {
			progress(done, totalQueries)
		}
	}
	return samples, time.Since(measureStart), nil
}

// retrievalCapFor 返回本次臂生效的检索条数上限：固定条数臂把上限直接收紧到该条数，其余臂沿用按
// 注入预算与行为参数推导的上限。它同时决定 Searcher.MaxTopK 与口径快照里的 maxTopK。
func retrievalCapFor(arm Arm, base int) int {
	if arm.FixedTopK > 0 {
		return min(arm.FixedTopK, base)
	}
	return base
}

// Evaluate 执行在线黄金标准评测：复用已就绪索引 → 按给定臂逐查询检索与度量 → 聚合报告。
// queryProgress 可为 nil（不上报进度）。
func Evaluate(ctx context.Context, deps corpus.IndexDeps, ds corpus.Dataset, info corpus.DatasetInfo, opts Options,
	queryProgress corpus.CountProgress) (Report, error) {
	if deps.Core == nil || deps.Knowledge == nil || deps.Retriever == nil || deps.Params == nil {
		return Report{}, errors.New("rag: golden benchmark requires core database, knowledge indexer, retriever and params")
	}
	if len(ds.Queries) == 0 {
		return Report{}, errors.New("rag: golden benchmark requires at least one query")
	}
	if err := validateAnswers(deps, ds, opts); err != nil {
		return Report{}, err
	}
	start := time.Now()
	prepared, err := prepareIndex(ctx, deps, ds, opts)
	if err != nil {
		return Report{}, err
	}
	settings := deps.Params.Get()
	// 端到端评测只翻转精细重排与查询改写（--rerank / --rewrite），自适应条数取行为参数当前值：
	// 报告口径与检索真正生效的值同源，基线指纹因此能拦住「换配置后仍当同一口径比较」。
	arm := Arm{
		FineRerank:   opts.FineRerank,
		AdaptiveTopK: settings.Retrieval.AdaptiveTopK,
		Rewrite:      opts.Rewrite,
	}
	report := Report{
		Dataset: info,
		Tenant:  prepared.tenant,
		Profile: profileOf(settings, deps.Embedding, arm),
		Answer:  opts.Answer,
		TopK:    opts.TopK,
		Index:   prepared.stats,
	}
	samples, measureElapsed, err := evaluateRanking(ctx, deps, ds, prepared, opts, arm, queryProgress)
	if err != nil {
		return Report{}, err
	}
	report.Metrics = summarizeMetrics(samples)
	report.Metrics.Performance.QueriesPerSecond = roundTo(ratioOf(float64(len(samples)), measureElapsed.Seconds()), 2)
	report.Queries = queryRecords(samples)
	report.ElapsedMs = time.Since(start).Milliseconds()
	return report, nil
}
