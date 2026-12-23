// 本文件定义基准报告的结构与落盘方式：终端表格与 JSON 报告共用同一份汇总结构，
// 报告只保留指标与规模，不携带逐块正文，避免大语料产出体积失控的文件。

package rag

import (
	// 标准库
	"encoding/json"
	"os"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// DatasetInfo 描述本次基准使用的数据集与裁剪规模。
type DatasetInfo struct {
	// Name 数据集名称
	Name string `json:"name"`
	// Source 来源：local / cache / download
	Source string `json:"source"`
	// Dir 实际读取的 BEIR 目录
	Dir string `json:"dir"`
	// Scale 规模档位
	Scale string `json:"scale"`
	// TotalDocs 数据集文档总数
	TotalDocs int `json:"totalDocs"`
	// UsedDocs 参与基准的文档数
	UsedDocs int `json:"usedDocs"`
	// TotalQueries 数据集查询总数
	TotalQueries int `json:"totalQueries"`
	// UsedQueries 参与基准的查询数
	UsedQueries int `json:"usedQueries"`
}

// ModeSummary 是单个确定性切片模式的汇总指标。
type ModeSummary struct {
	// Mode 切片模式
	Mode string `json:"mode"`
	// Documents 参与评测的文档数
	Documents int `json:"documents"`
	// Chunks 分块总数
	Chunks int `json:"chunks"`
	// Queries 参与检索评估的查询数
	Queries int `json:"queries"`
	// TopK 本次评测的截断深度 K
	TopK int `json:"topK"`
	// RecallAtK 检索召回率
	RecallAtK float64 `json:"recallAtK"`
	// MRRAtK 首个相关分块的平均倒数排名
	MRRAtK float64 `json:"mrrAtK"`
	// NDCGAtK 归一化折损累计增益（qrels 分级增益）
	NDCGAtK float64 `json:"ndcgAtK"`
	// PrecisionAtK 前 K 个分块中相关分块的占比（分母固定为 K）
	PrecisionAtK float64 `json:"precisionAtK"`
	// StructureFidelity 结构保真率
	StructureFidelity float64 `json:"structureFidelity"`
	// NoiseClearance 噪声清除率
	NoiseClearance float64 `json:"noiseClearance"`
	// TooShortRate 非原子分块的过短率
	TooShortRate float64 `json:"tooShortRate"`
	// TooLongRate 非原子分块中的超长率
	TooLongRate float64 `json:"tooLongRate"`
	// ZeroRelevanceRate 零相关命中率（前 K 条中没有任何相关分块的查询占比）
	ZeroRelevanceRate float64 `json:"zeroRelevanceRate"`
	// StructureFailures 结构保真失败明细条数
	StructureFailures int `json:"structureFailures"`
	// NoiseFailures 噪声未清除明细条数
	NoiseFailures int `json:"noiseFailures"`
}

// SummarizeModes 把质量回归报告收敛为不携带逐块正文的汇总指标。
func SummarizeModes(reports []ModeReport) []ModeSummary {
	out := make([]ModeSummary, 0, len(reports))
	for _, report := range reports {
		out = append(out, ModeSummary{
			Mode:              string(report.Mode),
			Documents:         report.Metrics.Documents,
			Chunks:            report.Metrics.ChunkCount,
			Queries:           report.Metrics.QueryCount,
			TopK:              report.Metrics.TopK,
			RecallAtK:         report.Metrics.RecallAtK,
			MRRAtK:            report.Metrics.MRRAtK,
			NDCGAtK:           report.Metrics.NDCGAtK,
			PrecisionAtK:      report.Metrics.PrecisionAtK,
			StructureFidelity: report.Metrics.StructureFidelity,
			NoiseClearance:    report.Metrics.NoiseClearance,
			TooShortRate:      report.Metrics.TooShortRate,
			TooLongRate:       report.Metrics.TooLongRate,
			ZeroRelevanceRate: zeroRelevanceRate(report.Queries),
			StructureFailures: len(report.StructureFailures),
			NoiseFailures:     len(report.NoiseFailures),
		})
	}
	return out
}

// zeroRelevanceRate 计算零相关命中率：前 K 条中没有任何相关分块（HitRank 为 0）的查询占比；
// 没有可评估查询时为 0。
func zeroRelevanceRate(results []QueryResult) float64 {
	if len(results) == 0 {
		return 0
	}
	zero := 0
	for _, result := range results {
		if result.HitRank == 0 {
			zero++
		}
	}
	return float64(zero) / float64(len(results))
}

// OfflineReport 是离线确定性评测结果。
type OfflineReport struct {
	// Modes 按 Modes() 顺序的逐模式汇总
	Modes []ModeSummary `json:"modes"`
}

// OnlineReport 是在线端到端评测结果。
type OnlineReport struct {
	// Tenant 导入的目标租户
	Tenant string `json:"tenant"`
	// ChunkMode 本次索引用到的切片模式（取自 chunking.mode）
	ChunkMode string `json:"chunkMode"`
	// Rerank 是否启用了 LLM 重排
	Rerank bool `json:"rerank"`
	// SearchPath 本次执行的检索路：hybrid / vector / keyword
	SearchPath string `json:"searchPath"`
	// Documents 导入的文档数
	Documents int `json:"documents"`
	// Chunks 导入产生的分块总数
	Chunks int `json:"chunks"`
	// Queries 参与检索评估的查询数
	Queries int `json:"queries"`
	// TopK 本次评测的截断深度 K
	TopK int `json:"topK"`
	// RecallAtK 文档级召回率
	RecallAtK float64 `json:"recallAtK"`
	// MRRAtK 文档级首个相关文档的平均倒数排名
	MRRAtK float64 `json:"mrrAtK"`
	// NDCGAtK 文档级归一化折损累计增益（qrels 分级增益）
	NDCGAtK float64 `json:"ndcgAtK"`
	// PrecisionAtK 文档级前 K 个文档中相关文档的占比（分母固定为 K）
	PrecisionAtK float64 `json:"precisionAtK"`
	// KeywordCoverage 最终结果中被关键词路覆盖的比例（混合模式统计；单路模式为 0）。归因按本次
	// 运行的向量路 topK 求交，向量路在近分处有轻微排序抖动，故该比例只用于趋势观察，不进基线比较
	KeywordCoverage float64 `json:"keywordCoverage"`
	// KeywordOnly 最终结果中仅关键词路召回的文档数（混合模式统计，同上只用于趋势观察）
	KeywordOnly int `json:"keywordOnly"`
	// VectorOnly 最终结果中仅向量路召回的文档数（混合模式统计）
	VectorOnly int `json:"vectorOnly"`
	// Both 最终结果中两路都召回的文档数（混合模式统计）
	Both int `json:"both"`
	// ElapsedMs 在线评测总耗时（毫秒）
	ElapsedMs int64 `json:"elapsedMs"`
}

// Report 是一次基准运行的完整报告。
type Report struct {
	// Dataset 数据集与裁剪规模
	Dataset DatasetInfo `json:"dataset"`
	// Offline 离线确定性评测结果（未执行时为 nil）
	Offline *OfflineReport `json:"offline,omitempty"`
	// Online 在线端到端评测结果（未执行时为 nil）
	Online *OnlineReport `json:"online,omitempty"`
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
