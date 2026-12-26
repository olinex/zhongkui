// 本文件实现报告聚合：把分类后的各基准报告组织成「全链路环节视图」、异常查询清单与门禁总览。
// 聚合只读取报告里已有的字段，不重新计算任何指标，保证 HTML 与终端、基线使用同一份数值。
package report

import (
	// 标准库
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"time"

	// 项目内部
	capturebench "zhongkuisec.com/zhongkui/internal/tooling/benchmark/capture"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/chunking"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
) // 链路环节的文案键后缀（展示顺序即声明顺序）。
const (
	// StageIndex 索引与切片
	StageIndex = "index"
	// StageRetrieval 检索分路
	StageRetrieval = "retrieval"
	// StageFusion 融合与归因
	StageFusion = "fusion"
	// StageRerank 精细重排
	StageRerank = "rerank"
	// StageRewrite 查询改写
	StageRewrite = "rewrite"
	// StageAdaptive 自适应条数
	StageAdaptive = "adaptive"
	// StageInjection 注入载荷
	StageInjection = "injection"
	// StageAnswer 答案生成
	StageAnswer = "answer"
	// StageCost 成本
	StageCost = "cost"
	// StagePerformance 性能
	StagePerformance = "performance"
	// StageStability 稳定性
	StageStability = "stability"
)

// stageOrder 是环节视图的展示顺序。
var stageOrder = []string{
	StageIndex, StageRetrieval, StageFusion, StageRerank, StageRewrite,
	StageAdaptive, StageInjection, StageAnswer, StageCost, StagePerformance, StageStability,
}

// Document 是聚合后的基准报告：分类输入 + 派生的环节视图、异常清单与门禁总览。
type Document struct {
	// GeneratedAt 报告生成时间
	GeneratedAt time.Time
	// Sources 输入文件清单（按输入顺序，已去重）
	Sources []Source
	// RAG 端到端报告
	RAG []rag.Report
	// Arms 基准臂报告
	Arms []rag.ArmReport
	// Chunking 切片基准报告
	Chunking []chunking.Report
	// Capture 抓包基准报告
	Capture []capturebench.Report
	// Stages 全链路环节视图
	Stages []Stage
	// Anomalies 异常查询清单（按严重度排序）
	Anomalies []Anomaly
	// GateSummary 门禁结论计数
	GateSummary GateSummary

	// ragPaths 与 RAG 一一对应的来源文件名
	ragPaths []string
	// armPaths 与 Arms 一一对应的来源文件名
	armPaths []string
	// chunkingPaths 与 Chunking 一一对应的来源文件名
	chunkingPaths []string
	// capturePaths 与 Capture 一一对应的来源文件名
	capturePaths []string
}

// Fact 是一条环节事实：Key 为文案键后缀，Value 为已格式化的取值。
type Fact struct {
	// Key 文案键后缀（report.fact.<Key>）
	Key string
	// Value 已格式化的取值
	Value string
}

// Stage 是全链路环节视图的一行。
type Stage struct {
	// Key 环节键（report.stage.<Key>）
	Key string
	// Covered 本次是否有报告覆盖该环节
	Covered bool
	// Sources 覆盖该环节的来源文件名
	Sources []string
	// Facts 该环节的关键指标
	Facts []Fact
	// Gate 该环节涉及的门禁状态（取最严重的一个）
	Gate corpus.GateStatus
	// HintKey 未覆盖时的补齐提示键后缀（report.hint.<HintKey>）
	HintKey string
}

// Anomaly 是一条异常查询：Reason 为文案键后缀（report.anomaly.<Reason>），按严重度排序。
type Anomaly struct {
	// Source 产生该查询的报告标识（数据集/规模/维度/臂）
	Source string
	// QueryID 查询 ID
	QueryID string
	// Severity 严重度（0 最高）
	Severity int
	// Reasons 异常原因（文案键后缀）
	Reasons []string
	// Items 注入条目数
	Items int
	// ContentTokens 注入正文 token
	ContentTokens int
	// RetrieveMs 检索耗时（毫秒）
	RetrieveMs float64
	// HitRank 首个相关文档排名（0 表示未命中）
	HitRank int
	// RelevantDocs 相关文档数
	RelevantDocs int
	// Recall 该查询召回率
	Recall float64
}

// GateCount 是一种门禁状态的计数。
type GateCount struct {
	// Status 门禁状态
	Status corpus.GateStatus
	// Count 数量
	Count int
}

// GateSummary 是全部报告的门禁结论计数（按固定状态顺序，只列出非零项）。
type GateSummary struct {
	// Counts 逐状态计数
	Counts []GateCount
}

// Datasets 返回纳入报告的数据集标识（去重、升序）：终端摘要与页面概览共用同一份口径。
func (d Document) Datasets() []string {
	return datasetList(d)
}

// gateStatusOrder 是门禁状态的展示顺序：先看退化，再看未比较，最后是通过。
var gateStatusOrder = []corpus.GateStatus{
	corpus.GateRegressed, corpus.GateIncomparable, corpus.GatePartial,
	corpus.GateObservationOnly, corpus.GateBaselineMissing, corpus.GatePassed,
	corpus.GateRefreshed, corpus.GateSkipped, corpus.GateUnknown,
}

// buildStages 生成全链路环节视图：每个环节标注是否被本次报告覆盖、依据哪些文件、关键指标与
// 门禁状态；未覆盖环节给出补齐命令提示键，避免把「没评测」读成「通过」。
func buildStages(doc Document) []Stage {
	stages := make([]Stage, 0, len(stageOrder))
	for _, key := range stageOrder {
		stages = append(stages, buildStage(doc, key))
	}
	return stages
}

// buildStage 构造单个环节视图。
func buildStage(doc Document, key string) Stage {
	stage := Stage{Key: key, Gate: corpus.GateUnknown}
	switch key {
	case StageIndex:
		stage.Covered = len(doc.RAG) > 0 || len(doc.Chunking) > 0
		stage.Sources = mergeSources(doc.ragPaths, doc.chunkingPaths)
		stage.Facts = indexFacts(doc)
		stage.Gate = worstStatus(concatGates(ragGates(doc.RAG), chunkingGates(doc.Chunking))...)
		stage.HintKey = "chunking"
	case StageRetrieval:
		stage.Covered = hasOnlineChunking(doc.Chunking) || hasArmDimension(doc.Arms, rag.ArmDimensionPaths)
		stage.Sources = mergeSources(onlineChunkingPaths(doc), armPathsOf(doc, rag.ArmDimensionPaths))
		stage.Facts = retrievalFacts(doc)
		stage.Gate = worstStatus(concatGates(onlineChunkingGates(doc.Chunking), armGatesOf(doc, rag.ArmDimensionPaths))...)
		stage.HintKey = "paths"
	case StageFusion:
		covered := false
		for _, item := range doc.Arms {
			if item.Dimension == rag.ArmDimensionPaths && item.Attribution != nil {
				covered = true
			}
		}
		stage.Covered = covered
		stage.Sources = armPathsOf(doc, rag.ArmDimensionPaths)
		stage.Facts = fusionFacts(doc)
		stage.Gate = worstStatus(armGatesOf(doc, rag.ArmDimensionPaths)...)
		stage.HintKey = "paths"
	case StageRerank:
		stage.Covered = hasArmDimension(doc.Arms, rag.ArmDimensionRerank) || anyFineRerank(doc) || anyOnlineRerank(doc.Chunking)
		stage.Sources = mergeSources(armPathsOf(doc, rag.ArmDimensionRerank), onlineChunkingPaths(doc))
		stage.Facts = rerankFacts(doc)
		stage.Gate = worstStatus(armGatesOf(doc, rag.ArmDimensionRerank)...)
		stage.HintKey = "rerank"
	case StageRewrite:
		stage.Covered = hasArmDimension(doc.Arms, rag.ArmDimensionRewrite) || anyRewrite(doc)
		stage.Sources = armPathsOf(doc, rag.ArmDimensionRewrite)
		stage.Facts = rewriteFacts(doc)
		stage.Gate = worstStatus(armGatesOf(doc, rag.ArmDimensionRewrite)...)
		stage.HintKey = "rewrite"
	case StageAdaptive:
		stage.Covered = hasArmDimension(doc.Arms, rag.ArmDimensionAdaptive) || anyAdaptive(doc)
		stage.Sources = armPathsOf(doc, rag.ArmDimensionAdaptive)
		stage.Facts = adaptiveFacts(doc)
		stage.Gate = worstStatus(armGatesOf(doc, rag.ArmDimensionAdaptive)...)
		stage.HintKey = "adaptive"
	case StageInjection:
		stage.Covered = len(doc.RAG) > 0
		stage.Sources = doc.ragPaths
		stage.Facts = injectionFacts(doc)
		stage.Gate = worstStatus(ragGates(doc.RAG)...)
		stage.HintKey = "e2e"
	case StageAnswer:
		stage.Covered = anyAnswer(doc)
		stage.Sources = answerPaths(doc)
		stage.Facts = answerFacts(doc)
		stage.Gate = worstStatus(ragGatesByAnswer(doc.RAG)...)
		stage.HintKey = "answer"
	case StageCost:
		stage.Covered = len(doc.RAG) > 0
		stage.Sources = doc.ragPaths
		stage.Facts = costFacts(doc)
		stage.Gate = worstStatus(ragGates(doc.RAG)...)
		stage.HintKey = "e2e"
	case StagePerformance:
		stage.Covered = len(doc.RAG) > 0
		stage.Sources = doc.ragPaths
		stage.Facts = performanceFacts(doc)
		stage.Gate = worstStatus(ragGates(doc.RAG)...)
		stage.HintKey = "e2e"
	case StageStability:
		stage.Covered = len(doc.RAG) > 0
		stage.Sources = doc.ragPaths
		stage.Facts = stabilityFacts(doc)
		stage.Gate = worstStatus(ragGates(doc.RAG)...)
		stage.HintKey = "e2e"
	}
	return stage
}

// indexFacts 汇总索引与切片环节的事实：规模、切片口径与 embedding 标识。
func indexFacts(doc Document) []Fact {
	facts := make([]Fact, 0, 6)
	if len(doc.RAG) > 0 {
		item := doc.RAG[0]
		facts = append(facts,
			Fact{"documents", formatInt(item.Index.Documents)},
			Fact{"chunks", formatInt(item.Index.Chunks)},
			Fact{"chunks-per-doc", formatFloat(item.Index.ChunksPerDoc)},
			Fact{"content-tokens", formatInt(item.Index.ContentTokens)},
			Fact{"chunk-mode", item.Profile.Chunking.Mode},
			Fact{"embedding", item.Profile.Embedding.Model},
		)
		return facts
	}
	for _, item := range doc.Chunking {
		if item.Offline != nil && len(item.Offline.Modes) > 0 {
			mode := item.Offline.Modes[0]
			facts = append(facts,
				Fact{"documents", formatInt(mode.Documents)},
				Fact{"chunks", formatInt(mode.Chunks)},
				Fact{"queries", formatInt(mode.Queries)},
				Fact{"chunk-mode", mode.Mode},
			)
			return facts
		}
		if item.Online != nil {
			facts = append(facts,
				Fact{"documents", formatInt(item.Online.Documents)},
				Fact{"chunks", formatInt(item.Online.Chunks)},
				Fact{"queries", formatInt(item.Online.Queries)},
				Fact{"chunk-mode", item.Online.ChunkMode},
			)
			return facts
		}
	}
	return facts
}

// retrievalFacts 汇总分路检索的关键指标。
func retrievalFacts(doc Document) []Fact {
	facts := make([]Fact, 0, 6)
	for _, item := range doc.Chunking {
		if item.Online == nil {
			continue
		}
		facts = append(facts, Fact{"path-" + item.Online.SearchPath, formatRate(item.Online.RecallAtK)})
	}
	for _, item := range doc.Arms {
		if item.Dimension != rag.ArmDimensionPaths {
			continue
		}
		for _, arm := range item.Arms {
			facts = append(facts, Fact{"path-" + arm.Arm.ID(item.Dimension), formatRate(arm.Quality.Recall)})
		}
	}
	return facts
}

// fusionFacts 汇总检索路维度的归因事实。
func fusionFacts(doc Document) []Fact {
	for _, item := range doc.Arms {
		if item.Dimension != rag.ArmDimensionPaths || item.Attribution == nil {
			continue
		}
		attribution := item.Attribution
		return []Fact{
			{"fusion-queries", formatInt(attribution.Queries)},
			{"keyword-only", formatInt(attribution.KeywordOnlyHits)},
			{"vector-only", formatInt(attribution.VectorOnlyHits)},
			{"both-hits", formatInt(attribution.BothHits)},
			{"neither-hits", formatInt(attribution.NeitherHits)},
			{"gain-over-keyword", formatRate(attribution.HybridRecallGainOverKeyword)},
			{"gain-over-vector", formatRate(attribution.HybridRecallGainOverVector)},
			{"items-keyword-only", formatInt(attribution.HybridItemsKeywordOnly)},
			{"items-vector-only", formatInt(attribution.HybridItemsVectorOnly)},
		}
	}
	return nil
}

// rerankFacts 汇总重排环节的事实：调用次数、回落率与耗时。
func rerankFacts(doc Document) []Fact {
	for _, item := range doc.RAG {
		if !item.Profile.Retrieval.FineRerank {
			continue
		}
		return []Fact{
			{"rerank-calls", formatFloat(item.Cost.RerankCallsPerQuery)},
			{"rerank-prompt-tokens", formatFloat(item.Cost.RerankPromptTokensPerQuery)},
			{"rerank-fallback-rate", formatRate(item.Health.RerankFallbackRate)},
			{"rerank-skipped-rate", formatRate(item.Health.RerankSkippedRate)},
			{"rerank-p95", formatMs(item.Performance.RerankMs.P95Ms)},
		}
	}
	for _, item := range doc.Arms {
		if item.Dimension != rag.ArmDimensionRerank {
			continue
		}
		for _, arm := range item.Arms {
			if !arm.Arm.FineRerank {
				continue
			}
			return []Fact{
				{"rerank-calls", formatFloat(arm.Cost.RerankCallsPerQuery)},
				{"rerank-prompt-tokens", formatFloat(arm.Cost.RerankPromptTokensPerQuery)},
				{"rerank-fallback-rate", formatRate(arm.Health.RerankFallbackRate)},
				{"rerank-p95", formatMs(arm.Performance.RerankMs.P95Ms)},
			}
		}
	}
	return nil
}

// rewriteFacts 汇总查询改写环节的事实。
func rewriteFacts(doc Document) []Fact {
	for _, item := range doc.RAG {
		if !item.Profile.Retrieval.QueryRewrite {
			continue
		}
		return []Fact{
			{"rewrite-calls", formatFloat(item.Cost.RewriteCallsPerQuery)},
			{"rewrite-prompt-tokens", formatFloat(item.Cost.RewritePromptTokensPerQuery)},
			{"rewrite-completion-tokens", formatFloat(item.Cost.RewriteCompletionTokensPerQuery)},
		}
	}
	for _, item := range doc.Arms {
		if item.Dimension != rag.ArmDimensionRewrite {
			continue
		}
		for _, arm := range item.Arms {
			if !arm.Arm.Rewrite {
				continue
			}
			return []Fact{
				{"rewrite-calls", formatFloat(arm.Cost.RewriteCallsPerQuery)},
				{"rewrite-prompt-tokens", formatFloat(arm.Cost.RewritePromptTokensPerQuery)},
			}
		}
	}
	return nil
}

// adaptiveFacts 汇总自适应条数环节的事实：实际注入条数分布。
func adaptiveFacts(doc Document) []Fact {
	for _, item := range doc.RAG {
		if !item.Profile.Retrieval.AdaptiveTopK {
			continue
		}
		return topKFacts(item.RetrievalTopK)
	}
	for _, item := range doc.Arms {
		if item.Dimension != rag.ArmDimensionAdaptive {
			continue
		}
		for _, arm := range item.Arms {
			if arm.Arm.AdaptiveTopK {
				return topKFacts(arm.RetrievalTopK)
			}
		}
	}
	return nil
}

// topKFacts 把检索条数分布转成事实列表。
func topKFacts(stats rag.TopKStats) []Fact {
	return []Fact{
		{"top-k-mean", formatFloat(stats.Mean)},
		{"top-k-p50", formatFloat(stats.P50)},
		{"top-k-p95", formatFloat(stats.P95)},
		{"top-k-max", formatFloat(stats.Max)},
	}
}

// injectionFacts 汇总注入载荷环节的事实。
func injectionFacts(doc Document) []Fact {
	if len(doc.RAG) == 0 {
		return nil
	}
	item := doc.RAG[0]
	return []Fact{
		{"content-tokens", formatFloat(item.Cost.ContentTokensPerQuery)},
		{"payload-tokens", formatFloat(item.Cost.PayloadTokensPerQuery)},
		{"payload-bytes", formatFloat(item.Cost.PayloadBytesPerQuery)},
		{"budget-omit-rate", formatRate(item.Quality.BudgetOmitRate)},
		{"payload-trim-rate", formatRate(item.Quality.PayloadTrimRate)},
		{"conflict-rate", formatRate(item.Quality.ConflictRate)},
		{"low-confidence-rate", formatRate(item.Quality.LowConfidenceRate)},
		{"empty-result-rate", formatRate(item.Quality.EmptyResultRate)},
	}
}

// answerFacts 汇总答案生成环节的事实。
func answerFacts(doc Document) []Fact {
	for _, item := range doc.RAG {
		if !item.Answer {
			continue
		}
		return []Fact{
			{"answer-accuracy", formatRate(item.Quality.AnswerAccuracy)},
			{"answer-prompt-tokens", formatFloat(item.Cost.AnswerPromptTokensPerQuery)},
			{"answer-completion-tokens", formatFloat(item.Cost.AnswerCompletionTokensPerQuery)},
			{"answer-p95", formatMs(item.Performance.AnswerMs.P95Ms)},
			{"answer-errors", formatInt(item.Health.AnswerErrors)},
		}
	}
	return nil
}

// costFacts 汇总成本环节的事实。
func costFacts(doc Document) []Fact {
	if len(doc.RAG) == 0 {
		return nil
	}
	item := doc.RAG[0]
	return []Fact{
		{"model-tokens", formatFloat(item.Cost.ModelTokensPerQuery)},
		{"embed-tokens", formatFloat(item.Cost.EmbedTokensPerQuery)},
		{"gold-doc-tokens", formatFloat(item.Cost.GoldDocTokensPerQuery)},
		{"content-tokens-p95", formatFloat(item.Cost.ContentTokensP95)},
		{"payload-tokens-p95", formatFloat(item.Cost.PayloadTokensP95)},
	}
}

// performanceFacts 汇总性能环节的事实。
func performanceFacts(doc Document) []Fact {
	if len(doc.RAG) == 0 {
		return nil
	}
	item := doc.RAG[0]
	return []Fact{
		{"retrieve-mean", formatMs(item.Performance.RetrieveMs.MeanMs)},
		{"retrieve-p95", formatMs(item.Performance.RetrieveMs.P95Ms)},
		{"path-stage-p95", formatMs(item.Performance.PathStageMs.P95Ms)},
		{"fuse-p95", formatMs(item.Performance.FuseMs.P95Ms)},
		{"rerank-p95", formatMs(item.Performance.RerankMs.P95Ms)},
		{"queries-per-second", formatFloat(item.Performance.QueriesPerSecond)},
	}
}

// stabilityFacts 汇总稳定性环节的事实。
func stabilityFacts(doc Document) []Fact {
	if len(doc.RAG) == 0 {
		return nil
	}
	item := doc.RAG[0]
	return []Fact{
		{"queries", formatInt(item.Health.Queries)},
		{"errors", formatInt(item.Health.Errors)},
		{"rerank-fallback-rate", formatRate(item.Health.RerankFallbackRate)},
		{"rerank-skipped-rate", formatRate(item.Health.RerankSkippedRate)},
		{"rerank-token-estimated", formatInt(item.Health.RerankTokenEstimatedQueries)},
		{"answer-errors", formatInt(item.Health.AnswerErrors)},
	}
}

// collectAnomalies 汇总所有逐查询明细中的异常：检索失败、空注入、零相关、预算丢弃与低置信度；
// 同一查询命中多项时按最严重的一项排序。没有异常时返回空清单。
func collectAnomalies(doc Document) []Anomaly {
	out := make([]Anomaly, 0)
	for index, item := range doc.RAG {
		source := datasetLabel(item.Dataset, doc.pathOf(doc.ragPaths, index))
		out = append(out, anomaliesOf(source, item.Queries)...)
	}
	for index, item := range doc.Arms {
		source := datasetLabel(item.Dataset, doc.pathOf(doc.armPaths, index))
		for _, arm := range item.Arms {
			label := source + " " + arm.Arm.ID(item.Dimension)
			out = append(out, anomaliesOf(label, arm.Queries)...)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Severity != out[j].Severity {
			return out[i].Severity < out[j].Severity
		}
		if out[i].QueryID != out[j].QueryID {
			return out[i].QueryID < out[j].QueryID
		}
		return out[i].Source < out[j].Source
	})
	return out
}

// anomaliesOf 从一份逐查询明细中提取异常项。
func anomaliesOf(source string, queries []rag.QueryRecord) []Anomaly {
	out := make([]Anomaly, 0)
	for _, query := range queries {
		reasons := make([]string, 0, 3)
		severity := 0
		switch {
		case query.Error != "":
			reasons = append(reasons, "failed")
			severity = 0
		case query.Empty:
			reasons = append(reasons, "empty")
			severity = 1
		case query.ZeroRelevance:
			reasons = append(reasons, "zero-relevance")
			severity = 2
		case query.OmittedItems > 0:
			reasons = append(reasons, "budget")
			severity = 3
		case query.LowConfidence:
			reasons = append(reasons, "low-confidence")
			severity = 4
		default:
			continue
		}
		out = append(out, Anomaly{
			Source:        source,
			QueryID:       query.QueryID,
			Severity:      severity,
			Reasons:       reasons,
			Items:         query.Items,
			ContentTokens: query.ContentTokens,
			RetrieveMs:    query.RetrieveMs,
			HitRank:       query.HitRank,
			RelevantDocs:  query.RelevantDocs,
			Recall:        query.Recall,
		})
	}
	return out
}

// summarizeGates 统计全部报告的门禁状态（无门禁段的报告不计入）。
func summarizeGates(doc Document) GateSummary {
	counts := make(map[corpus.GateStatus]int)
	for _, gate := range allGates(doc) {
		counts[gate.Status]++
	}
	summary := GateSummary{Counts: make([]GateCount, 0, len(counts))}
	for _, status := range gateStatusOrder {
		if count := counts[status]; count > 0 {
			summary.Counts = append(summary.Counts, GateCount{Status: status, Count: count})
		}
	}
	return summary
}

// allGates 收集全部报告与臂的门禁结论。
func allGates(doc Document) []corpus.Gate {
	gates := make([]corpus.Gate, 0, len(doc.RAG)+len(doc.Chunking)+len(doc.Capture))
	for _, item := range doc.RAG {
		if item.Gate != nil {
			gates = append(gates, *item.Gate)
		}
	}
	for _, item := range doc.Arms {
		for _, arm := range item.Arms {
			if arm.Gate != nil {
				gates = append(gates, *arm.Gate)
			}
		}
	}
	for _, item := range doc.Chunking {
		if item.Gate != nil {
			gates = append(gates, *item.Gate)
		}
	}
	for _, item := range doc.Capture {
		if item.Gate != nil {
			gates = append(gates, *item.Gate)
		}
	}
	return gates
}

// ragGates 返回端到端报告的门禁结论。
func ragGates(items []rag.Report) []corpus.Gate {
	gates := make([]corpus.Gate, 0, len(items))
	for _, item := range items {
		if item.Gate != nil {
			gates = append(gates, *item.Gate)
		}
	}
	return gates
}

// ragGatesByAnswer 返回启用答案级评测的端到端报告的门禁结论。
func ragGatesByAnswer(items []rag.Report) []corpus.Gate {
	gates := make([]corpus.Gate, 0, len(items))
	for _, item := range items {
		if item.Answer && item.Gate != nil {
			gates = append(gates, *item.Gate)
		}
	}
	return gates
}

// chunkingGates 返回切片报告的门禁结论。
func chunkingGates(items []chunking.Report) []corpus.Gate {
	gates := make([]corpus.Gate, 0, len(items))
	for _, item := range items {
		if item.Gate != nil {
			gates = append(gates, *item.Gate)
		}
	}
	return gates
}

// onlineChunkingGates 返回在线切片报告的门禁结论。
func onlineChunkingGates(items []chunking.Report) []corpus.Gate {
	gates := make([]corpus.Gate, 0, len(items))
	for _, item := range items {
		if item.Online != nil && item.Gate != nil {
			gates = append(gates, *item.Gate)
		}
	}
	return gates
}

// armGatesOf 返回指定维度下各臂的门禁结论。
func armGatesOf(doc Document, dimension rag.ArmDimension) []corpus.Gate {
	gates := make([]corpus.Gate, 0)
	for _, item := range doc.Arms {
		if item.Dimension != dimension {
			continue
		}
		for _, arm := range item.Arms {
			if arm.Gate != nil {
				gates = append(gates, *arm.Gate)
			}
		}
	}
	return gates
}

// concatGates 拼接多组门禁结论。
func concatGates(groups ...[]corpus.Gate) []corpus.Gate {
	out := make([]corpus.Gate, 0)
	for _, group := range groups {
		out = append(out, group...)
	}
	return out
}

// gatePriority 是门禁严重度排序：数值越小越需要关注。
func gatePriority(status corpus.GateStatus) int {
	switch status {
	case corpus.GateRegressed:
		return 0
	case corpus.GateIncomparable:
		return 1
	case corpus.GatePartial:
		return 2
	case corpus.GateObservationOnly:
		return 3
	case corpus.GateBaselineMissing:
		return 4
	case corpus.GatePassed:
		return 5
	case corpus.GateRefreshed:
		return 6
	case corpus.GateSkipped:
		return 7
	default:
		return 8
	}
}

// worstStatus 返回最严重的门禁状态：无输入时返回未知，绝不默认通过。
func worstStatus(gates ...corpus.Gate) corpus.GateStatus {
	if len(gates) == 0 {
		return corpus.GateUnknown
	}
	worst := gates[0].Status
	if worst == "" {
		worst = corpus.GateUnknown
	}
	for _, gate := range gates[1:] {
		status := gate.Status
		if status == "" {
			status = corpus.GateUnknown
		}
		if gatePriority(status) < gatePriority(worst) {
			worst = status
		}
	}
	return worst
}

// hasArmDimension 报告本次是否收集了某个维度的臂。
func hasArmDimension(items []rag.ArmReport, dimension rag.ArmDimension) bool {
	for _, item := range items {
		if item.Dimension == dimension {
			return true
		}
	}
	return false
}

// armPathsOf 返回指定维度臂报告的来源文件名。
func armPathsOf(doc Document, dimension rag.ArmDimension) []string {
	out := make([]string, 0)
	for index, item := range doc.Arms {
		if item.Dimension == dimension {
			out = append(out, doc.pathOf(doc.armPaths, index))
		}
	}
	return out
}

// hasOnlineChunking 报告本次是否有在线切片评测。
func hasOnlineChunking(items []chunking.Report) bool {
	for _, item := range items {
		if item.Online != nil {
			return true
		}
	}
	return false
}

// onlineChunkingPaths 返回在线切片报告的来源文件名。
func onlineChunkingPaths(doc Document) []string {
	out := make([]string, 0)
	for index, item := range doc.Chunking {
		if item.Online != nil {
			out = append(out, doc.pathOf(doc.chunkingPaths, index))
		}
	}
	return out
}

// anyFineRerank 报告是否有开启精细重排的端到端报告。
func anyFineRerank(doc Document) bool {
	for _, item := range doc.RAG {
		if item.Profile.Retrieval.FineRerank {
			return true
		}
	}
	return false
}

// anyOnlineRerank 报告是否有开启重排的在线切片报告。
func anyOnlineRerank(items []chunking.Report) bool {
	for _, item := range items {
		if item.Online != nil && item.Online.Rerank {
			return true
		}
	}
	return false
}

// anyRewrite 报告是否有开启查询改写的端到端报告或臂。
func anyRewrite(doc Document) bool {
	for _, item := range doc.RAG {
		if item.Profile.Retrieval.QueryRewrite {
			return true
		}
	}
	for _, item := range doc.Arms {
		for _, arm := range item.Arms {
			if arm.Arm.Rewrite {
				return true
			}
		}
	}
	return false
}

// anyAdaptive 报告是否有开启自适应条数的端到端报告或臂。
func anyAdaptive(doc Document) bool {
	for _, item := range doc.RAG {
		if item.Profile.Retrieval.AdaptiveTopK {
			return true
		}
	}
	for _, item := range doc.Arms {
		for _, arm := range item.Arms {
			if arm.Arm.AdaptiveTopK {
				return true
			}
		}
	}
	return false
}

// anyAnswer 报告是否启用了答案级评测。
func anyAnswer(doc Document) bool {
	for _, item := range doc.RAG {
		if item.Answer {
			return true
		}
	}
	return false
}

// answerPaths 返回启用答案级评测的报告来源文件名。
func answerPaths(doc Document) []string {
	out := make([]string, 0)
	for index, item := range doc.RAG {
		if item.Answer {
			out = append(out, doc.pathOf(doc.ragPaths, index))
		}
	}
	return out
}

// mergeSources 合并来源文件名并去重（保持首次出现顺序）。
func mergeSources(groups ...[]string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0)
	for _, group := range groups {
		for _, name := range group {
			if seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, name)
		}
	}
	return out
}

// pathOf 返回与报告下标对应的来源文件名（缺失时返回空串）。
func (d Document) pathOf(paths []string, index int) string {
	if index < 0 || index >= len(paths) {
		return ""
	}
	return paths[index]
}

// datasetLabel 返回报告的数据集标识：优先「数据集/规模」，缺失时退回文件名。
func datasetLabel(info corpus.DatasetInfo, path string) string {
	switch {
	case info.Name != "" && info.Scale != "":
		return info.Name + "/" + info.Scale
	case info.Name != "":
		return info.Name
	default:
		return filepath.Base(path)
	}
}

// formatRate 把比率格式化为四位小数。
func formatRate(value float64) string {
	return strconv.FormatFloat(value, 'f', 4, 64)
}

// formatFloat 把普通数值格式化为两位小数。
func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'f', 2, 64)
}

// formatInt 格式化整数。
func formatInt(value int) string {
	return strconv.Itoa(value)
}

// formatMs 把毫秒数格式化为两位小数并带单位。
func formatMs(value float64) string {
	return fmt.Sprintf("%.2f ms", value)
}
