// 本文件定义重排基准的基线：按「数据集 / 规模 / 臂（off|on）」隔离的路径、可比性指纹、读写与
// 容差比较。各项容差复用端到端基准的常量，避免同一套门禁出现两种口径。
package rag

import (
	// 标准库
	"encoding/json"
	"path/filepath"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// RerankBaselinePath 返回重排基准的默认基线路径：<数据集>/rerank-<规模>-<off|on>.json，
// 三段先收敛为安全路径段，使不同数据集、规模与臂各自可比、互不覆盖。
func RerankBaselinePath(dataset, scale string, fineRerank bool) string {
	arm := "off"
	if fineRerank {
		arm = "on"
	}
	return filepath.Join(DefaultBaselineDir, corpus.PathSegment(dataset),
		"rerank-"+corpus.PathSegment(scale)+"-"+arm+".json")
}

// RerankBaselineKey 是重排基线的可比性指纹：数据集、规模、评估深度、切片模式、精细重排开关与
// 答案级开关一致时指标才可比较。
type RerankBaselineKey struct {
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
	// FineRerank 该基线是否开启精细重排
	FineRerank bool `json:"fineRerank"`
	// Answer 是否启用答案级评测
	Answer bool `json:"answer"`
	// MaxTopK 检索条数上限（retrieval.maxTopK）
	MaxTopK int `json:"maxTopK"`
	// AdaptiveTopK 是否启用自适应条数（retrieval.adaptiveTopK）
	AdaptiveTopK bool `json:"adaptiveTopK"`
}

// RerankBaseline 是单个臂的基线：指纹 + 质量、成本与稳定性指标（性能段不落盘）。
type RerankBaseline struct {
	// Tenant 生成基线时索引所在的租户名：只用于审计，不参与可比性
	Tenant string `json:"tenant"`
	// Key 可比性指纹
	Key RerankBaselineKey `json:"key"`
	// Metrics 质量、成本与稳定性指标
	Metrics
}

// NewRerankBaseline 由本次评测的数据集信息、报告口径与单一臂的结果生成基线：比率与均值
// 四舍五入到四位小数使评审 diff 稳定，性能段丢弃（环境噪声）。
func NewRerankBaseline(info corpus.DatasetInfo, report RerankReport, arm RerankArmReport) RerankBaseline {
	return RerankBaseline{Tenant: report.Tenant, Key: rerankBaselineKeyOf(info, report, arm), Metrics: roundMetrics(arm.Metrics)}
}

// rerankBaselineKeyOf 由数据集信息、报告口径与臂结果构造可比性指纹。
func rerankBaselineKeyOf(info corpus.DatasetInfo, report RerankReport, arm RerankArmReport) RerankBaselineKey {
	return RerankBaselineKey{
		Dataset:      info.Name,
		Scale:        info.Scale,
		UsedDocs:     info.UsedDocs,
		UsedQueries:  info.UsedQueries,
		TopK:         report.TopK,
		ChunkMode:    report.ChunkMode,
		FineRerank:   arm.FineRerank,
		Answer:       report.Answer,
		MaxTopK:      report.MaxTopK,
		AdaptiveTopK: report.AdaptiveTopK,
	}
}

// LoadRerankBaseline 读取重排基线：文件不存在或格式非法时返回英文错误（提示先用 --baseline 生成）。
func LoadRerankBaseline(path string) (RerankBaseline, error) {
	raw, err := readBaselineFile(path)
	if err != nil {
		return RerankBaseline{}, err
	}
	var baseline RerankBaseline
	if err := json.Unmarshal(raw, &baseline); err != nil {
		return RerankBaseline{}, errors.Wrapf(err, "rag: parse rerank baseline file %s", path)
	}
	if baseline.Key.Dataset == "" {
		return RerankBaseline{}, errors.Newf("rag: rerank baseline file %s has no dataset key", path)
	}
	return baseline, nil
}

// SaveRerankBaseline 以两空格缩进写出重排基线（末尾补一个换行），父目录不存在时自动创建。
func SaveRerankBaseline(path string, baseline RerankBaseline) error {
	return writeBaselineFile(path, baseline)
}

// CompareRerankBaseline 把本次单一臂的评测与基线比较：指纹不一致时不可比（comparable=false），
// 可比时检查质量下限、成本上限与稳定性硬门槛，返回不达标的差异（不含文案，由调用方本地化）。
func CompareRerankBaseline(base RerankBaseline, info corpus.DatasetInfo, report RerankReport,
	arm RerankArmReport) (diffs []corpus.Diff, comparable bool) {
	if rerankBaselineKeyOf(info, report, arm) != base.Key {
		return nil, false
	}
	return compareMetrics(base.Metrics, arm.Metrics, report.TopK, report.Answer, base.Key.UsedQueries), true
}
