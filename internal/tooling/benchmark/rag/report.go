// 本文件定义 RAG 端到端评测报告的结构与落盘方式：终端表格与 JSON 报告共用同一份结构，报告只
// 保留指标与文档编号，不携带分块或文档正文，避免大语料产出体积失控的文件。
package rag

import (
	// 标准库
	"encoding/json"
	"os"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// LatencyStats 是一组耗时样本（毫秒）的分布摘要。
type LatencyStats struct {
	// MeanMs 均值
	MeanMs float64 `json:"meanMs"`
	// P50Ms 中位数（最近秩）
	P50Ms float64 `json:"p50Ms"`
	// P95Ms 95 分位（最近秩）
	P95Ms float64 `json:"p95Ms"`
	// MaxMs 最大值
	MaxMs float64 `json:"maxMs"`
}

// Quality 是一次评测的质量指标：前半为检索相关性，后半为注入上下文的质量。相关性指标的评估集合
// 是每查询实际注入载荷的文档（不是按固定深度截断），因此成本与质量的度量口径同源。
type Quality struct {
	// Recall 文档级召回率
	Recall float64 `json:"recall"`
	// Precision 文档级精确率（分母是实际注入的文档数）
	Precision float64 `json:"precision"`
	// MRR 首个相关文档的平均倒数排名
	MRR float64 `json:"mrr"`
	// NDCG 归一化折损累计增益（qrels 分级增益）
	NDCG float64 `json:"ndcg"`
	// MAP 平均精确率均值
	MAP float64 `json:"map"`
	// HitRate 至少命中一篇相关文档的查询占比
	HitRate float64 `json:"hitRate"`
	// ZeroRelevanceRate 注入集合中无任何相关文档的查询占比
	ZeroRelevanceRate float64 `json:"zeroRelevanceRate"`
	// DistinctDocs 注入集合覆盖的不同文档数（均值）
	DistinctDocs float64 `json:"distinctDocs"`
	// ContextPrecision 相关文档正文 token 占注入正文 token 的比例
	ContextPrecision float64 `json:"contextPrecision"`
	// NoiseRatio 1 - ContextPrecision，注入正文中与相关文档无关的部分
	NoiseRatio float64 `json:"noiseRatio"`
	// EvidencePresenceRate 注入载荷含相关文档命中的查询占比
	EvidencePresenceRate float64 `json:"evidencePresenceRate"`
	// BudgetOmitRate 因注入预算不足未注入的条数占命中条数的比例（只记录、不门禁：预算确实成为
	// 约束时说明工具预留相对条数上限偏小，应由部署侧调整预留而不是恢复截断）
	BudgetOmitRate float64 `json:"budgetOmitRate"`
	// ConflictRate 注入结果中存在来源冲突的查询占比（只记录、不门禁：冲突由重排模型识别，
	// 依赖模型行为且仅在开启精排时有值）
	ConflictRate float64 `json:"conflictRate"`
	// PayloadTrimRate 工具结果被结构化裁剪的查询占比
	PayloadTrimRate float64 `json:"payloadTrimRate"`
	// LowConfidenceRate 结果集整体低置信度的查询占比
	LowConfidenceRate float64 `json:"lowConfidenceRate"`
	// NoiseFlagRate 零相关查询中被标记低置信度的比例（低置信度对噪声的召回，只观测不门禁：
	// 判据尚未定标，且分母只有少量零相关查询）
	NoiseFlagRate float64 `json:"noiseFlagRate"`
	// NoiseFlagFalseAlarmRate 有相关命中的查询被误标低置信度的占比（越低越好，参与门禁）
	NoiseFlagFalseAlarmRate float64 `json:"noiseFlagFalseAlarmRate"`
	// EmptyResultRate 最终结果为空的查询占比
	EmptyResultRate float64 `json:"emptyResultRate"`
	// AnswerAccuracy 答案级评测的精确匹配率（分母为答案生成成功的查询数；未启用时为 0）
	AnswerAccuracy float64 `json:"answerAccuracy"`
}

// Cost 是一次评测的成本指标：token 均值、分位与模型侧总用量。
type Cost struct {
	// EmbedTokensPerQuery 查询侧向量化输入 token（均值）
	EmbedTokensPerQuery float64 `json:"embedTokensPerQuery"`
	// ContentTokensPerQuery 注入正文 token（均值）
	ContentTokensPerQuery float64 `json:"contentTokensPerQuery"`
	// PayloadTokensPerQuery 工具结果 JSON token（均值）
	PayloadTokensPerQuery float64 `json:"payloadTokensPerQuery"`
	// PayloadBytesPerQuery 工具结果 JSON 字节（均值）
	PayloadBytesPerQuery float64 `json:"payloadBytesPerQuery"`
	// GoldDocTokensPerQuery 命中相关文档的正文 token（均值）
	GoldDocTokensPerQuery float64 `json:"goldDocTokensPerQuery"`
	// RerankCallsPerQuery 重排调用次数（均值）
	RerankCallsPerQuery float64 `json:"rerankCallsPerQuery"`
	// RerankPromptTokensPerQuery 重排提示词 token（均值）
	RerankPromptTokensPerQuery float64 `json:"rerankPromptTokensPerQuery"`
	// RerankCompletionTokensPerQuery 重排回复 token（均值）
	RerankCompletionTokensPerQuery float64 `json:"rerankCompletionTokensPerQuery"`
	// RewriteCallsPerQuery 查询改写调用次数（均值）
	RewriteCallsPerQuery float64 `json:"rewriteCallsPerQuery"`
	// RewritePromptTokensPerQuery 查询改写提示词 token（均值）
	RewritePromptTokensPerQuery float64 `json:"rewritePromptTokensPerQuery"`
	// RewriteCompletionTokensPerQuery 查询改写回复 token（均值）
	RewriteCompletionTokensPerQuery float64 `json:"rewriteCompletionTokensPerQuery"`
	// ModelTokensPerQuery 一次检索的模型侧总 token（embed + 重排 + 注入正文）
	ModelTokensPerQuery float64 `json:"modelTokensPerQuery"`
	// AnswerPromptTokensPerQuery 答案生成的提示词 token（均值，由上送载荷 + 模板组成）
	AnswerPromptTokensPerQuery float64 `json:"answerPromptTokensPerQuery"`
	// AnswerCompletionTokensPerQuery 答案生成的回复 token（均值）
	AnswerCompletionTokensPerQuery float64 `json:"answerCompletionTokensPerQuery"`
	// ContentTokensP50 单查询注入正文 token 的 P50
	ContentTokensP50 float64 `json:"contentTokensP50"`
	// ContentTokensP95 单查询注入正文 token 的 P95
	ContentTokensP95 float64 `json:"contentTokensP95"`
	// ContentTokensMax 单查询注入正文 token 的最大值
	ContentTokensMax float64 `json:"contentTokensMax"`
	// PayloadTokensP95 单查询载荷 token 的 P95
	PayloadTokensP95 float64 `json:"payloadTokensP95"`
}

// Performance 是一次评测的性能指标：各阶段耗时分布与串行吞吐。
type Performance struct {
	// RetrieveMs 整次检索耗时
	RetrieveMs LatencyStats `json:"retrieveMs"`
	// EmbedMs 查询向量化耗时
	EmbedMs LatencyStats `json:"embedMs"`
	// VectorMs 向量路 SQL 耗时
	VectorMs LatencyStats `json:"vectorMs"`
	// KeywordMs 关键词路 SQL 耗时
	KeywordMs LatencyStats `json:"keywordMs"`
	// PathStageMs 检索路阶段墙钟耗时：两路并发时取较慢一路，单路模式等于该路阶段耗时。
	// 两路 P95 不能相加当作阶段耗时，判读并发收益以本项为准
	PathStageMs LatencyStats `json:"pathStageMs"`
	// FuseMs 融合与去重耗时
	FuseMs LatencyStats `json:"fuseMs"`
	// RerankMs 重排耗时
	RerankMs LatencyStats `json:"rerankMs"`
	// AnswerMs 答案生成耗时（未启用答案级评测时为空样本）
	AnswerMs LatencyStats `json:"answerMs"`
	// QueriesPerSecond 串行评测吞吐（不含导入与预热）
	QueriesPerSecond float64 `json:"queriesPerSecond"`
}

// Health 是一次评测的稳定性观测。
type Health struct {
	// Queries 参与评测的查询数（含失败）
	Queries int `json:"queries"`
	// Errors 检索失败的查询数
	Errors int `json:"errors"`
	// RerankFallbackRate 重排不可用或失败而回落融合排序的查询占比
	RerankFallbackRate float64 `json:"rerankFallbackRate"`
	// RerankSkippedRate 未调用重排的查询占比
	RerankSkippedRate float64 `json:"rerankSkippedRate"`
	// RerankTokenEstimatedQueries 重排用量靠估算而非模型回传的查询数
	RerankTokenEstimatedQueries int `json:"rerankTokenEstimatedQueries"`
	// AnswerErrors 答案生成失败的查询数（检索成功但生成失败）
	AnswerErrors int `json:"answerErrors"`
	// AnswerTokenEstimatedQueries 答案用量靠估算而非模型回传的查询数
	AnswerTokenEstimatedQueries int `json:"answerTokenEstimatedQueries"`
}

// TopKStats 是一次评测的检索条数分布（自适应条数，0 表示该查询判定无相关切片）。
type TopKStats struct {
	// Mean 均值
	Mean float64 `json:"mean"`
	// P50 中位数（最近秩）
	P50 float64 `json:"p50"`
	// P95 95 分位（最近秩）
	P95 float64 `json:"p95"`
	// Max 最大值
	Max float64 `json:"max"`
}

// Metrics 是一次评测的汇总指标：质量、成本、性能与稳定性四段。
type Metrics struct {
	// Quality 质量指标
	Quality Quality `json:"quality"`
	// Cost 成本指标
	Cost Cost `json:"cost"`
	// Performance 性能指标（不参与基线门禁）
	Performance Performance `json:"performance"`
	// Health 稳定性观测
	Health Health `json:"health"`
	// RetrievalTopK 检索条数分布（只记录、不参与基线门禁）
	RetrievalTopK TopKStats `json:"retrievalTopK"`
}

// IndexStats 是评测的索引侧规模与耗时。
type IndexStats struct {
	// Documents 导入文档数
	Documents int `json:"documents"`
	// Chunks 产生的分块数
	Chunks int `json:"chunks"`
	// ChunksPerDoc 平均每篇文档分块数
	ChunksPerDoc float64 `json:"chunksPerDoc"`
	// ContentTokens 全部分块正文 token（embedding 输入成本当量）
	ContentTokens int `json:"contentTokens"`
	// ElapsedMs 导入与索引总耗时（毫秒）
	ElapsedMs int64 `json:"elapsedMs"`
	// DocsPerSecond 导入吞吐（文档/秒）
	DocsPerSecond float64 `json:"docsPerSecond"`
	// TokensPerSecond 索引入库吞吐（token/秒）
	TokensPerSecond float64 `json:"tokensPerSecond"`
	// Reused 本次是否复用了已有索引（true 时未执行导入与向量化）
	Reused bool `json:"reused"`
}

// QueryRecord 是单条查询的明细：只含指标与编号，不携带分块或文档正文。质量字段与汇总指标同源，
// 用于把一次退化定位到具体查询。
type QueryRecord struct {
	// QueryID 查询 ID
	QueryID string `json:"queryID"`
	// RankedDocs 最终结果的 corpus 文档序列（已去重、截断到 K）
	RankedDocs []string `json:"rankedDocs"`
	// RelevantDocs 该查询标注的相关文档数
	RelevantDocs int `json:"relevantDocs"`
	// HitRank 首个相关文档在注入集合中的排名（1 起；0 表示未命中）
	HitRank int `json:"hitRank"`
	// Recall 该查询的文档级召回率
	Recall float64 `json:"recall"`
	// Precision 该查询的文档级精确率（分母为实际注入的文档数）
	Precision float64 `json:"precision"`
	// MRR 首个相关文档的倒数排名
	MRR float64 `json:"mrr"`
	// NDCG 该查询的分级增益 NDCG
	NDCG float64 `json:"ndcg"`
	// AveragePrecision 该查询的平均精确率
	AveragePrecision float64 `json:"averagePrecision"`
	// ZeroRelevance 该查询前 K 条没有任何相关文档（检索失败不算）：与下面两项 top1 分数一起
	// 用于定标低置信度判据
	ZeroRelevance bool `json:"zeroRelevance"`
	// VectorTopScore 向量路最高分（余弦相似度；该路未启用或没有命中时为 0）
	VectorTopScore float64 `json:"vectorTopScore"`
	// KeywordTopScore 关键词路最高分（ts_rank_cd；该路未启用或没有命中时为 0）
	KeywordTopScore float64 `json:"keywordTopScore"`
	// Items 注入载荷中的命中条数
	Items int `json:"items"`
	// ContentTokens 注入正文 token
	ContentTokens int `json:"contentTokens"`
	// GoldDocTokens 相关文档正文 token
	GoldDocTokens int `json:"goldDocTokens"`
	// PayloadTokens 载荷 JSON token
	PayloadTokens int `json:"payloadTokens"`
	// PayloadBytes 载荷 JSON 字节
	PayloadBytes int `json:"payloadBytes"`
	// OmittedItems 因注入预算不足未注入的命中条数
	OmittedItems int `json:"omittedItems"`
	// PayloadTrimmed 载荷是否被结构化裁剪
	PayloadTrimmed bool `json:"payloadTrimmed"`
	// LowConfidence 结果集是否整体低置信度
	LowConfidence bool `json:"lowConfidence"`
	// Empty 最终结果是否为空
	Empty bool `json:"empty"`
	// RetrieveMs 整次检索耗时（毫秒）
	RetrieveMs float64 `json:"retrieveMs"`
	// EmbedMs 向量化耗时（毫秒）
	EmbedMs float64 `json:"embedMs"`
	// VectorMs 向量路耗时（毫秒）
	VectorMs float64 `json:"vectorMs"`
	// KeywordMs 关键词路耗时（毫秒）
	KeywordMs float64 `json:"keywordMs"`
	// PathStageMs 检索路阶段墙钟耗时（毫秒，两路并发时取较慢一路）
	PathStageMs float64 `json:"pathStageMs"`
	// RerankMs 重排耗时（毫秒）
	RerankMs float64 `json:"rerankMs"`
	// Answer 答案级评测下模型输出的答案原文（未启用时为空）
	Answer string `json:"answer,omitempty"`
	// AnswerCorrect 答案是否命中金标答案
	AnswerCorrect bool `json:"answerCorrect,omitempty"`
	// AnswerError 答案生成失败的错误文本（空表示成功或未启用）
	AnswerError string `json:"answerError,omitempty"`
	// AnswerMs 答案生成耗时（毫秒）
	AnswerMs float64 `json:"answerMs,omitempty"`
	// Error 检索失败的错误文本（空表示成功）
	Error string `json:"error,omitempty"`
}

// Report 是 RAG 端到端评测结果：一份索引、一组查询与一次生产口径检索的度量。
type Report struct {
	// Dataset 数据集与裁剪规模
	Dataset corpus.DatasetInfo `json:"dataset"`
	// Tenant 导入的基准租户
	Tenant string `json:"tenant"`
	// Profile 本次检索、切片与 embedding 的口径快照（与基线指纹同一份值）
	Profile Profile `json:"profile"`
	// Answer 是否启用答案级评测（生成答案并按金标精确匹配打分）
	Answer bool `json:"answer"`
	// TopK 本次评测的检索条数上限（命令行 --top-k）：只在固定条数臂里作为固定深度，不再截断
	// 质量指标的评估集合
	TopK int `json:"topK"`
	// Metrics 质量、成本、性能与稳定性四段汇总指标
	Metrics
	// Index 索引侧规模与耗时
	Index IndexStats `json:"index"`
	// Gate 本次基线门禁结论（只记录结论，不进入可比性指纹；未涉及基线时为 nil）
	Gate *corpus.Gate `json:"gate,omitempty"`
	// Queries 逐查询明细
	Queries []QueryRecord `json:"queries,omitempty"`
	// ElapsedMs 评测总耗时（毫秒）
	ElapsedMs int64 `json:"elapsedMs"`
}

// WriteReport 把报告写入 path（缩进 JSON）；父目录不存在或写入失败时返回错误。
func WriteReport(path string, report Report) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return errors.Wrapf(err, "rag: marshal report")
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return errors.Wrapf(err, "rag: write report %s", path)
	}
	return nil
}
