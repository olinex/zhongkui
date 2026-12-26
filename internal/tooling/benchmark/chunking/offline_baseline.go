// 本文件定义切片基准的离线基线（清洗 + 切片 + 确定性词法检索）：可比性指纹、基线读写与容差
// 比较。基线只保留汇总指标，并以数据集名称、档位、规模与评估深度作为指纹——指纹不一致时指标
// 不可比，调用方应显式刷新基线，而不是把不同口径的数字放在一起比较。
package chunking

import (
	// 标准库
	"encoding/json"
	"os"
	"path/filepath"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// DefaultOfflineBaselineDir 是离线基线的根目录（相对仓库根目录）：文件名按数据集与规模隔离，
// 使不同口径各自可比、互不覆盖。
const DefaultOfflineBaselineDir = "internal/tooling/benchmark/chunking/testdata/golden"

// OfflineBaselinePath 返回离线基线的默认路径：<数据集>-<规模>.json，两段先收敛为安全路径段。
func OfflineBaselinePath(dataset, scale string) string {
	return filepath.Join(DefaultOfflineBaselineDir, corpus.PathSegment(dataset)+"-"+corpus.PathSegment(scale)+".json")
}

// BaselineKey 是基线的可比性指纹：数据集、档位、规模与评估深度一致时指标才可比较。
type BaselineKey struct {
	// Dataset 数据集名称
	Dataset string `json:"dataset"`
	// Scale 规模档位（small / medium / large）
	Scale string `json:"scale"`
	// TotalDocs 数据集文档总数
	TotalDocs int `json:"totalDocs"`
	// UsedDocs 参与评测的文档数
	UsedDocs int `json:"usedDocs"`
	// TotalQueries 数据集查询总数
	TotalQueries int `json:"totalQueries"`
	// UsedQueries 参与评测的查询数
	UsedQueries int `json:"usedQueries"`
	// TopK 评估截断深度
	TopK int `json:"topK"`
}

// Baseline 是一次离线确定性评测的基线：指纹 + 逐模式汇总指标。
type Baseline struct {
	// Key 可比性指纹
	Key BaselineKey `json:"key"`
	// Modes 逐模式汇总指标（顺序与 Modes() 一致）
	Modes []ModeSummary `json:"modes"`
}

// NewOfflineBaseline 由本次评测的数据集信息与汇总指标生成基线：比率四舍五入到四位小数，使基线
// 文件的评审 diff 稳定；切块数与规模一并保留，便于诊断差异来源。
func NewOfflineBaseline(info corpus.DatasetInfo, topK int, modes []ModeSummary) Baseline {
	rounded := make([]ModeSummary, 0, len(modes))
	for _, mode := range modes {
		mode.RecallAtK = corpus.RoundRate(mode.RecallAtK)
		mode.MRRAtK = corpus.RoundRate(mode.MRRAtK)
		mode.NDCGAtK = corpus.RoundRate(mode.NDCGAtK)
		mode.PrecisionAtK = corpus.RoundRate(mode.PrecisionAtK)
		mode.StructureFidelity = corpus.RoundRate(mode.StructureFidelity)
		mode.NoiseClearance = corpus.RoundRate(mode.NoiseClearance)
		mode.TooShortRate = corpus.RoundRate(mode.TooShortRate)
		mode.TooLongRate = corpus.RoundRate(mode.TooLongRate)
		mode.ZeroRelevanceRate = corpus.RoundRate(mode.ZeroRelevanceRate)
		rounded = append(rounded, mode)
	}
	return Baseline{Key: baselineKeyOf(info, topK), Modes: rounded}
}

// baselineKeyOf 由数据集信息与评估深度构造可比性指纹。
func baselineKeyOf(info corpus.DatasetInfo, topK int) BaselineKey {
	return BaselineKey{
		Dataset:      info.Name,
		Scale:        info.Scale,
		TotalDocs:    info.TotalDocs,
		UsedDocs:     info.UsedDocs,
		TotalQueries: info.TotalQueries,
		UsedQueries:  info.UsedQueries,
		TopK:         topK,
	}
}

// LoadOfflineBaseline 读取基线文件：文件不存在或格式非法时返回英文错误（提示先用 --baseline 生成）。
func LoadOfflineBaseline(path string) (Baseline, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Baseline{}, errors.Newf("rag: baseline file %s does not exist, run with --baseline first", path)
		}
		return Baseline{}, errors.Wrapf(err, "rag: read baseline file %s", path)
	}
	var baseline Baseline
	if err := json.Unmarshal(raw, &baseline); err != nil {
		return Baseline{}, errors.Wrapf(err, "rag: parse baseline file %s", path)
	}
	if len(baseline.Modes) == 0 {
		return Baseline{}, errors.Newf("rag: baseline file %s has no mode metrics", path)
	}
	return baseline, nil
}

// SaveOfflineBaseline 以两空格缩进写出基线文件（末尾补一个换行），字段顺序与结构声明一致；
// 父目录不存在时自动创建。
func SaveOfflineBaseline(path string, baseline Baseline) error {
	raw, err := json.MarshalIndent(baseline, "", "  ")
	if err != nil {
		return errors.Wrapf(err, "rag: marshal baseline %s", path)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return errors.Wrapf(err, "rag: create baseline directory %s", dir)
		}
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
		return errors.Wrapf(err, "rag: write baseline %s", path)
	}
	return nil
}

// 基线差异类型取值（离线与在线基线共用；Target 承载切片模式或检索路）。
const (
	// DiffMissingMode 基线包含某模式、本次评测缺少该模式
	DiffMissingMode corpus.DiffKind = "missingMode"
	// DiffExtraMode 本次评测新增某模式、基线中不存在
	DiffExtraMode corpus.DiffKind = "extraMode"
	// DiffStructure 结构保真率未达到 1（硬门槛）
	DiffStructure corpus.DiffKind = "structureFidelity"
	// DiffNoise 噪声清除率未达到 1（硬门槛）
	DiffNoise corpus.DiffKind = "noiseClearance"
	// DiffRecall Recall@K 低于基线
	DiffRecall corpus.DiffKind = "recallAtK"
	// DiffMRR MRR@K 低于基线
	DiffMRR corpus.DiffKind = "mrrAtK"
	// DiffNDCG NDCG@K 低于基线
	DiffNDCG corpus.DiffKind = "ndcgAtK"
	// DiffPrecision Precision@K 低于基线
	DiffPrecision corpus.DiffKind = "precisionAtK"
	// DiffZeroRelevance 零相关命中率高于基线
	DiffZeroRelevance corpus.DiffKind = "zeroRelevanceRate"
	// DiffTooShort 过短率高于基线
	DiffTooShort corpus.DiffKind = "tooShortRate"
	// DiffTooLong 超长率高于基线
	DiffTooLong corpus.DiffKind = "tooLongRate"
)

// CompareOfflineBaseline 把本次评测与基线比较：返回不达标项与是否可比。指纹不一致时视为不可比
// （comparable=false，diffs 为空），由调用方决定跳过还是提示刷新；可比时按容差逐模式检查——
// 检索指标（含零相关命中率）允许下降 corpus.RetrievalTolerance，长度指标允许上升 corpus.LengthTolerance，
// 结构保真率与噪声清除率是硬门槛（必须为 1）。返回的差异不含文案，由调用方按 Kind 本地化后展示。
func CompareOfflineBaseline(base Baseline, info corpus.DatasetInfo, topK int,
	modes []ModeSummary) (diffs []corpus.Diff, comparable bool) {
	key := baselineKeyOf(info, topK)
	if key != base.Key {
		return nil, false
	}
	current := make(map[string]ModeSummary, len(modes))
	for _, mode := range modes {
		current[mode.Mode] = mode
	}
	seen := make(map[string]struct{}, len(base.Modes))
	for _, baseMode := range base.Modes {
		seen[baseMode.Mode] = struct{}{}
		mode, ok := current[baseMode.Mode]
		if !ok {
			diffs = append(diffs, corpus.Diff{Kind: DiffMissingMode, Target: baseMode.Mode, Direction: corpus.DiffExact})
			continue
		}
		diffs = append(diffs, compareMode(baseMode, mode)...)
	}
	for _, mode := range modes {
		if _, ok := seen[mode.Mode]; !ok {
			diffs = append(diffs, corpus.Diff{Kind: DiffExtraMode, Target: mode.Mode, Direction: corpus.DiffExact})
		}
	}
	return diffs, true
}

// compareMode 比较单个模式的指标，返回不达标项；每项带本次生效的容差与比较方向，供展示层画
// 容差带并判断「变好还是变坏」。
func compareMode(base, current ModeSummary) []corpus.Diff {
	var diffs []corpus.Diff
	if current.StructureFidelity < 1 {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffStructure, Target: current.Mode, Current: current.StructureFidelity,
			Baseline: 1, Direction: corpus.DiffHigherIsBetter,
		})
	}
	if current.NoiseClearance < 1 {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffNoise, Target: current.Mode, Current: current.NoiseClearance,
			Baseline: 1, Direction: corpus.DiffHigherIsBetter,
		})
	}
	if floor := base.RecallAtK - corpus.RetrievalTolerance; current.RecallAtK < floor {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffRecall, Target: current.Mode, TopK: current.TopK, Current: current.RecallAtK,
			Baseline: base.RecallAtK, Tolerance: corpus.RetrievalTolerance, Direction: corpus.DiffHigherIsBetter,
		})
	}
	if floor := base.MRRAtK - corpus.RetrievalTolerance; current.MRRAtK < floor {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffMRR, Target: current.Mode, TopK: current.TopK, Current: current.MRRAtK,
			Baseline: base.MRRAtK, Tolerance: corpus.RetrievalTolerance, Direction: corpus.DiffHigherIsBetter,
		})
	}
	if floor := base.NDCGAtK - corpus.RetrievalTolerance; current.NDCGAtK < floor {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffNDCG, Target: current.Mode, TopK: current.TopK, Current: current.NDCGAtK,
			Baseline: base.NDCGAtK, Tolerance: corpus.RetrievalTolerance, Direction: corpus.DiffHigherIsBetter,
		})
	}
	if floor := base.PrecisionAtK - corpus.RetrievalTolerance; current.PrecisionAtK < floor {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffPrecision, Target: current.Mode, TopK: current.TopK, Current: current.PrecisionAtK,
			Baseline: base.PrecisionAtK, Tolerance: corpus.RetrievalTolerance, Direction: corpus.DiffHigherIsBetter,
		})
	}
	if ceiling := base.ZeroRelevanceRate + corpus.RetrievalTolerance; current.ZeroRelevanceRate > ceiling {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffZeroRelevance, Target: current.Mode, TopK: current.TopK, Current: current.ZeroRelevanceRate,
			Baseline: base.ZeroRelevanceRate, Tolerance: corpus.RetrievalTolerance, Direction: corpus.DiffLowerIsBetter,
		})
	}
	if ceiling := base.TooShortRate + corpus.LengthTolerance; current.TooShortRate > ceiling {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffTooShort, Target: current.Mode, Current: current.TooShortRate,
			Baseline: base.TooShortRate, Tolerance: corpus.LengthTolerance, Direction: corpus.DiffLowerIsBetter,
		})
	}
	if ceiling := base.TooLongRate + corpus.LengthTolerance; current.TooLongRate > ceiling {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffTooLong, Target: current.Mode, Current: current.TooLongRate,
			Baseline: base.TooLongRate, Tolerance: corpus.LengthTolerance, Direction: corpus.DiffLowerIsBetter,
		})
	}
	return diffs
}
