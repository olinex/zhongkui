// 本文件定义在线黄金标准评测的基线：可比性指纹、读写与容差比较。基线只保留汇总指标（质量、
// 成本与稳定性），性能与时延是运行环境噪声，落盘前丢弃且不参与比较。
package rag

import (
	// 标准库
	"encoding/json"
	"os"
	"path/filepath"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// DefaultBaselineDir 是在线黄金基线的根目录（相对仓库根目录）：按数据集分目录，规模写进
// 文件名，使不同数据集与规模各自可比、互不覆盖。
const DefaultBaselineDir = "internal/tooling/benchmark/rag/testdata/golden"

// CostTolerance 是成本类指标的相对容差：允许在基线值的 (1 + CostTolerance) 以内波动，
// 超过即视为成本回退（token 计数受切片与语料微小差异影响，留出 10% 余量）。
const CostTolerance = 0.10

// AnswerTolerance 是答案准确率的绝对容差：答案由模型生成，即便温度为 0 也可能因服务端实现
// 出现个别样本的翻转，故允许相对基线下降 5 个百分点以内。
const AnswerTolerance = 0.05

// BaselinePath 返回黄金基线的默认路径：<数据集>/golden-<规模>.json，两段先收敛为安全路径段。
func BaselinePath(dataset, scale string) string {
	return filepath.Join(DefaultBaselineDir, corpus.PathSegment(dataset), "golden-"+corpus.PathSegment(scale)+".json")
}

// BaselineKey 是黄金基线的可比性指纹：数据集、规模、评估深度、切片模式、重排与答案级开关
// 一致时指标才可比较。重排引入模型不确定性，rerank=true 的基线由调用方降级为告警。
type BaselineKey struct {
	// Dataset 数据集名称
	Dataset string `json:"dataset"`
	// Scale 规模档位
	Scale string `json:"scale"`
	// UsedDocs 参与评测的文档数
	UsedDocs int `json:"usedDocs"`
	// UsedQueries 参与评测的查询数
	UsedQueries int `json:"usedQueries"`
	// TopK 评估截断深度
	TopK int `json:"topK"`
	// ChunkMode 切片模式
	ChunkMode string `json:"chunkMode"`
	// Rerank 是否启用 LLM 重排
	Rerank bool `json:"rerank"`
	// Answer 是否启用答案级评测：启用与否的答案准确率不可互比，故进指纹
	Answer bool `json:"answer"`
	// MaxTopK 检索条数上限（retrieval.maxTopK）
	MaxTopK int `json:"maxTopK"`
	// AdaptiveTopK 是否启用自适应条数（retrieval.adaptiveTopK）
	AdaptiveTopK bool `json:"adaptiveTopK"`
}

// Baseline 是一次在线黄金评测的基线：租户名（审计）+ 指纹 + 质量、成本与稳定性指标。
type Baseline struct {
	// Tenant 生成基线时索引所在的租户名：只用于审计「这批指标来自哪个索引」，不参与可比性
	Tenant string `json:"tenant"`
	// Key 可比性指纹
	Key BaselineKey `json:"key"`
	// Metrics 质量、成本与稳定性指标（性能段不落盘）
	Metrics
}

// NewBaseline 由本次评测的数据集信息与报告生成基线：比率与均值四舍五入到四位小数使
// 评审 diff 稳定；性能段丢弃（环境噪声）后保存。
func NewBaseline(info corpus.DatasetInfo, report Report) Baseline {
	return Baseline{Tenant: report.Tenant, Key: baselineKeyOf(info, report), Metrics: roundMetrics(report.Metrics)}
}

// roundMetrics 收敛汇总指标的精度：比率与均值四舍五入到四位小数，性能段整体丢弃，稳定性保留计数。
func roundMetrics(metrics Metrics) Metrics {
	metrics.Quality = Quality{
		RecallAtK:            corpus.RoundRate(metrics.Quality.RecallAtK),
		PrecisionAtK:         corpus.RoundRate(metrics.Quality.PrecisionAtK),
		MRRAtK:               corpus.RoundRate(metrics.Quality.MRRAtK),
		NDCGAtK:              corpus.RoundRate(metrics.Quality.NDCGAtK),
		MAPAtK:               corpus.RoundRate(metrics.Quality.MAPAtK),
		HitRateAtK:           corpus.RoundRate(metrics.Quality.HitRateAtK),
		ZeroRelevanceRate:    corpus.RoundRate(metrics.Quality.ZeroRelevanceRate),
		DistinctDocsAtK:      corpus.RoundRate(metrics.Quality.DistinctDocsAtK),
		ContextPrecision:     corpus.RoundRate(metrics.Quality.ContextPrecision),
		NoiseRatio:           corpus.RoundRate(metrics.Quality.NoiseRatio),
		EvidencePresenceRate: corpus.RoundRate(metrics.Quality.EvidencePresenceRate),
		TruncationRate:       corpus.RoundRate(metrics.Quality.TruncationRate),
		PayloadTrimRate:      corpus.RoundRate(metrics.Quality.PayloadTrimRate),
		LowConfidenceRate:    corpus.RoundRate(metrics.Quality.LowConfidenceRate),
		EmptyResultRate:      corpus.RoundRate(metrics.Quality.EmptyResultRate),
		AnswerAccuracy:       corpus.RoundRate(metrics.Quality.AnswerAccuracy),
	}
	metrics.Cost = Cost{
		EmbedTokensPerQuery:            corpus.RoundRate(metrics.Cost.EmbedTokensPerQuery),
		ContentTokensPerQuery:          corpus.RoundRate(metrics.Cost.ContentTokensPerQuery),
		PayloadTokensPerQuery:          corpus.RoundRate(metrics.Cost.PayloadTokensPerQuery),
		PayloadBytesPerQuery:           corpus.RoundRate(metrics.Cost.PayloadBytesPerQuery),
		GoldDocTokensPerQuery:          corpus.RoundRate(metrics.Cost.GoldDocTokensPerQuery),
		RerankCallsPerQuery:            corpus.RoundRate(metrics.Cost.RerankCallsPerQuery),
		RerankPromptTokensPerQuery:     corpus.RoundRate(metrics.Cost.RerankPromptTokensPerQuery),
		RerankCompletionTokensPerQuery: corpus.RoundRate(metrics.Cost.RerankCompletionTokensPerQuery),
		ModelTokensPerQuery:            corpus.RoundRate(metrics.Cost.ModelTokensPerQuery),
		AnswerPromptTokensPerQuery:     corpus.RoundRate(metrics.Cost.AnswerPromptTokensPerQuery),
		AnswerCompletionTokensPerQuery: corpus.RoundRate(metrics.Cost.AnswerCompletionTokensPerQuery),
		ContentTokensP50:               corpus.RoundRate(metrics.Cost.ContentTokensP50),
		ContentTokensP95:               corpus.RoundRate(metrics.Cost.ContentTokensP95),
		ContentTokensMax:               corpus.RoundRate(metrics.Cost.ContentTokensMax),
		PayloadTokensP95:               corpus.RoundRate(metrics.Cost.PayloadTokensP95),
	}
	metrics.Performance = Performance{}
	// 检索条数分布是环境与查询相关的观测量，只随报告输出，不进入基线比较
	metrics.RetrievalTopK = TopKStats{}
	metrics.Health = Health{
		Queries:                     metrics.Health.Queries,
		Errors:                      metrics.Health.Errors,
		RerankFallbackRate:          corpus.RoundRate(metrics.Health.RerankFallbackRate),
		RerankSkippedRate:           corpus.RoundRate(metrics.Health.RerankSkippedRate),
		RerankTokenEstimatedQueries: metrics.Health.RerankTokenEstimatedQueries,
		AnswerErrors:                metrics.Health.AnswerErrors,
		AnswerTokenEstimatedQueries: metrics.Health.AnswerTokenEstimatedQueries,
	}
	return metrics
}

// baselineKeyOf 由数据集信息与报告口径构造可比性指纹。
func baselineKeyOf(info corpus.DatasetInfo, report Report) BaselineKey {
	return BaselineKey{
		Dataset:      info.Name,
		Scale:        info.Scale,
		UsedDocs:     info.UsedDocs,
		UsedQueries:  info.UsedQueries,
		TopK:         report.TopK,
		ChunkMode:    report.ChunkMode,
		Rerank:       report.Rerank,
		Answer:       report.Answer,
		MaxTopK:      report.MaxTopK,
		AdaptiveTopK: report.AdaptiveTopK,
	}
}

// LoadBaseline 读取黄金基线：文件不存在或格式非法时返回英文错误（提示先用 --baseline 生成）。
func LoadBaseline(path string) (Baseline, error) {
	raw, err := readBaselineFile(path)
	if err != nil {
		return Baseline{}, err
	}
	var baseline Baseline
	if err := json.Unmarshal(raw, &baseline); err != nil {
		return Baseline{}, errors.Wrapf(err, "rag: parse golden baseline file %s", path)
	}
	if baseline.Key.Dataset == "" {
		return Baseline{}, errors.Newf("rag: golden baseline file %s has no dataset key", path)
	}
	return baseline, nil
}

// SaveBaseline 以两空格缩进写出黄金基线（末尾补一个换行），父目录不存在时自动创建。
func SaveBaseline(path string, baseline Baseline) error {
	return writeBaselineFile(path, baseline)
}

// readBaselineFile 读取基线文件原始字节：文件不存在时返回带「先用 --baseline 生成」提示的
// 英文错误，其余读取失败按栈包装。
func readBaselineFile(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errors.Newf("rag: golden baseline file %s does not exist, run with --baseline first", path)
		}
		return nil, errors.Wrapf(err, "rag: read golden baseline file %s", path)
	}
	return raw, nil
}

// writeBaselineFile 以两空格缩进写出基线（末尾补一个换行），父目录不存在时自动创建。
func writeBaselineFile(path string, value any) error {
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return errors.Wrapf(err, "rag: marshal golden baseline %s", path)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return errors.Wrapf(err, "rag: create golden baseline directory %s", dir)
		}
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
		return errors.Wrapf(err, "rag: write golden baseline %s", path)
	}
	return nil
}

// 端到端基线差异类型取值。
const (
	// DiffRecall Recall@K 低于基线
	DiffRecall corpus.DiffKind = "recallAtK"
	// DiffPrecision Precision@K 低于基线
	DiffPrecision corpus.DiffKind = "precisionAtK"
	// DiffMRR MRR@K 低于基线
	DiffMRR corpus.DiffKind = "mrrAtK"
	// DiffNDCG NDCG@K 低于基线
	DiffNDCG corpus.DiffKind = "ndcgAtK"
	// DiffMAP MAP@K 低于基线
	DiffMAP corpus.DiffKind = "mapAtK"
	// DiffHitRate HitRate@K 低于基线
	DiffHitRate corpus.DiffKind = "hitRateAtK"
	// DiffContextPrecision 上下文精确率低于基线
	DiffContextPrecision corpus.DiffKind = "contextPrecision"
	// DiffEvidencePresence 证据命中率低于基线
	DiffEvidencePresence corpus.DiffKind = "evidencePresenceRate"
	// DiffAnswerAccuracy 答案级准确率低于基线
	DiffAnswerAccuracy corpus.DiffKind = "answerAccuracy"
	// DiffZeroRelevance 零相关命中率高于基线
	DiffZeroRelevance corpus.DiffKind = "zeroRelevanceRate"
	// DiffLowConfidence 低置信度查询占比高于基线
	DiffLowConfidence corpus.DiffKind = "lowConfidenceRate"
	// DiffEmptyResult 空结果查询占比高于基线
	DiffEmptyResult corpus.DiffKind = "emptyResultRate"
	// DiffNoiseRatio 噪声占比高于基线
	DiffNoiseRatio corpus.DiffKind = "noiseRatio"
	// DiffContentTokens 注入正文 token 高于基线
	DiffContentTokens corpus.DiffKind = "contentTokens"
	// DiffPayloadTokens 载荷 token 高于基线
	DiffPayloadTokens corpus.DiffKind = "payloadTokens"
	// DiffPayloadBytes 载荷字节高于基线
	DiffPayloadBytes corpus.DiffKind = "payloadBytes"
	// DiffModelTokens 模型侧总 token 高于基线
	DiffModelTokens corpus.DiffKind = "modelTokens"
	// DiffRerankPromptTokens 重排提示词 token 高于基线
	DiffRerankPromptTokens corpus.DiffKind = "rerankPromptTokens"
	// DiffErrors 存在检索失败的查询
	DiffErrors corpus.DiffKind = "errors"
)

// CompareBaseline 把本次评测与基线比较：指纹不一致时不可比（comparable=false），可比时检查
// 质量下限、成本上限与稳定性硬门槛，返回不达标的差异（不含文案，由调用方本地化）。
func CompareBaseline(base Baseline, info corpus.DatasetInfo, report Report) (diffs []corpus.Diff, comparable bool) {
	if baselineKeyOf(info, report) != base.Key {
		return nil, false
	}
	return compareMetrics(base.Metrics, report.Metrics, report.TopK, report.Answer, base.Key.UsedQueries), true
}

// compareMetrics 比较一次评测的指标，返回不达标项：质量类允许下降按查询数放宽的检索容差
// （corpus.RetrievalToleranceFor），占比类异常只允许上浮同一容差，成本类允许上浮 CostTolerance
// 的相对容差，检索失败是硬门槛。answer 为 true 时额外比较答案准确率（用 AnswerTolerance，
// 模型生成有不确定成分）。
func compareMetrics(base, current Metrics, topK int, answer bool, queries int) []corpus.Diff {
	var diffs []corpus.Diff
	tolerance := corpus.RetrievalToleranceFor(queries)
	floor := func(kind corpus.DiffKind, currentValue, baseValue float64) {
		if currentValue < baseValue-tolerance {
			diffs = append(diffs, corpus.Diff{Kind: kind, TopK: topK, Current: currentValue, Baseline: baseValue})
		}
	}
	ceiling := func(kind corpus.DiffKind, currentValue, baseValue float64) {
		if currentValue > baseValue+tolerance {
			diffs = append(diffs, corpus.Diff{Kind: kind, TopK: topK, Current: currentValue, Baseline: baseValue})
		}
	}
	costCeiling := func(kind corpus.DiffKind, currentValue, baseValue float64) {
		if currentValue > baseValue*(1+CostTolerance) {
			diffs = append(diffs, corpus.Diff{Kind: kind, TopK: topK, Current: currentValue, Baseline: baseValue})
		}
	}
	floor(DiffRecall, current.Quality.RecallAtK, base.Quality.RecallAtK)
	floor(DiffPrecision, current.Quality.PrecisionAtK, base.Quality.PrecisionAtK)
	floor(DiffMRR, current.Quality.MRRAtK, base.Quality.MRRAtK)
	floor(DiffNDCG, current.Quality.NDCGAtK, base.Quality.NDCGAtK)
	floor(DiffMAP, current.Quality.MAPAtK, base.Quality.MAPAtK)
	floor(DiffHitRate, current.Quality.HitRateAtK, base.Quality.HitRateAtK)
	floor(DiffContextPrecision, current.Quality.ContextPrecision, base.Quality.ContextPrecision)
	floor(DiffEvidencePresence, current.Quality.EvidencePresenceRate, base.Quality.EvidencePresenceRate)
	if answer && current.Quality.AnswerAccuracy < base.Quality.AnswerAccuracy-AnswerTolerance {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffAnswerAccuracy, TopK: topK,
			Current: current.Quality.AnswerAccuracy, Baseline: base.Quality.AnswerAccuracy,
		})
	}
	ceiling(DiffZeroRelevance, current.Quality.ZeroRelevanceRate, base.Quality.ZeroRelevanceRate)
	ceiling(DiffLowConfidence, current.Quality.LowConfidenceRate, base.Quality.LowConfidenceRate)
	ceiling(DiffEmptyResult, current.Quality.EmptyResultRate, base.Quality.EmptyResultRate)
	costCeiling(DiffNoiseRatio, current.Quality.NoiseRatio, base.Quality.NoiseRatio)
	costCeiling(DiffContentTokens, current.Cost.ContentTokensPerQuery, base.Cost.ContentTokensPerQuery)
	costCeiling(DiffPayloadTokens, current.Cost.PayloadTokensPerQuery, base.Cost.PayloadTokensPerQuery)
	costCeiling(DiffPayloadBytes, current.Cost.PayloadBytesPerQuery, base.Cost.PayloadBytesPerQuery)
	costCeiling(DiffModelTokens, current.Cost.ModelTokensPerQuery, base.Cost.ModelTokensPerQuery)
	costCeiling(DiffRerankPromptTokens, current.Cost.RerankPromptTokensPerQuery, base.Cost.RerankPromptTokensPerQuery)
	if current.Health.Errors > 0 {
		diffs = append(diffs, corpus.Diff{Kind: DiffErrors, TopK: topK, Current: float64(current.Health.Errors)})
	}
	return diffs
}
