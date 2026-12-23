// 本文件定义离线确定性评测的黄金基线：可比性指纹、基线读写与容差比较。基线只保留汇总指标，
// 并以数据集名称、档位、规模与评估深度作为指纹——指纹不一致时指标不可比，调用方应显式刷新基线，
// 而不是把不同口径的数字放在一起比较。
package rag

import (
	// 标准库
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// DefaultBaselinePath 是黄金基线文件的默认路径（相对仓库根目录）。
const DefaultBaselinePath = "internal/tooling/benchmark/rag/testdata/golden/scifact-large.json"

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

// Baseline 是一次离线确定性评测的黄金基线：指纹 + 逐模式汇总指标。
type Baseline struct {
	// Key 可比性指纹
	Key BaselineKey `json:"key"`
	// Modes 逐模式汇总指标（顺序与 Modes() 一致）
	Modes []ModeSummary `json:"modes"`
}

// NewBaseline 由本次评测的数据集信息与汇总指标生成基线：比率四舍五入到四位小数，使基线文件的
// 评审 diff 稳定；切块数与规模一并保留，便于诊断差异来源。
func NewBaseline(info DatasetInfo, topK int, modes []ModeSummary) Baseline {
	rounded := make([]ModeSummary, 0, len(modes))
	for _, mode := range modes {
		mode.RecallAtK = roundRate(mode.RecallAtK)
		mode.MRRAtK = roundRate(mode.MRRAtK)
		mode.NDCGAtK = roundRate(mode.NDCGAtK)
		mode.PrecisionAtK = roundRate(mode.PrecisionAtK)
		mode.StructureFidelity = roundRate(mode.StructureFidelity)
		mode.NoiseClearance = roundRate(mode.NoiseClearance)
		mode.TooShortRate = roundRate(mode.TooShortRate)
		mode.TooLongRate = roundRate(mode.TooLongRate)
		mode.ZeroRelevanceRate = roundRate(mode.ZeroRelevanceRate)
		rounded = append(rounded, mode)
	}
	return Baseline{Key: baselineKeyOf(info, topK), Modes: rounded}
}

// roundRate 把比率四舍五入到四位小数。
func roundRate(value float64) float64 {
	return math.Round(value*10000) / 10000
}

// baselineKeyOf 由数据集信息与评估深度构造可比性指纹。
func baselineKeyOf(info DatasetInfo, topK int) BaselineKey {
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

// LoadBaseline 读取基线文件：文件不存在或格式非法时返回英文错误（提示先用 --baseline 生成）。
func LoadBaseline(path string) (Baseline, error) {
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

// SaveBaseline 以两空格缩进写出基线文件（末尾补一个换行），字段顺序与结构声明一致；父目录
// 不存在时自动创建。
func SaveBaseline(path string, baseline Baseline) error {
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

// BaselineDiffKind 是基线差异的类型：同时作为 CLI i18n 文案键 cli.benchmark.baseline-diff.<Kind>
// 的后缀。它只用于选择终端展示文案，不落库、不进入 API 契约。
type BaselineDiffKind string

// 基线差异类型取值。
const (
	// BaselineDiffMissingMode 基线包含某模式、本次评测缺少该模式
	BaselineDiffMissingMode BaselineDiffKind = "missingMode"
	// BaselineDiffExtraMode 本次评测新增某模式、基线中不存在
	BaselineDiffExtraMode BaselineDiffKind = "extraMode"
	// BaselineDiffStructure 结构保真率未达到 1（硬门槛）
	BaselineDiffStructure BaselineDiffKind = "structureFidelity"
	// BaselineDiffNoise 噪声清除率未达到 1（硬门槛）
	BaselineDiffNoise BaselineDiffKind = "noiseClearance"
	// BaselineDiffRecall Recall@K 低于基线
	BaselineDiffRecall BaselineDiffKind = "recallAtK"
	// BaselineDiffMRR MRR@K 低于基线
	BaselineDiffMRR BaselineDiffKind = "mrrAtK"
	// BaselineDiffNDCG NDCG@K 低于基线
	BaselineDiffNDCG BaselineDiffKind = "ndcgAtK"
	// BaselineDiffPrecision Precision@K 低于基线
	BaselineDiffPrecision BaselineDiffKind = "precisionAtK"
	// BaselineDiffZeroRelevance 零相关命中率高于基线
	BaselineDiffZeroRelevance BaselineDiffKind = "zeroRelevanceRate"
	// BaselineDiffTooShort 过短率高于基线
	BaselineDiffTooShort BaselineDiffKind = "tooShortRate"
	// BaselineDiffTooLong 超长率高于基线
	BaselineDiffTooLong BaselineDiffKind = "tooLongRate"
)

// BaselineDiff 是一条基线差异（语言无关）：CLI 按 Kind 选文案键，并用 Mode/TopK/Current/Baseline
// 填充模板参数；模式存在性差异（缺失/新增）只用 Mode。
type BaselineDiff struct {
	// Kind 差异类型
	Kind BaselineDiffKind
	// Mode 切片模式
	Mode string
	// TopK 评估深度（指标类差异用于 @K）
	TopK int
	// Current 本次值（指标与硬门槛类差异）
	Current float64
	// Baseline 基线值（指标类差异；模式存在性差异为 0）
	Baseline float64
}

// CompareBaseline 把本次评测与基线比较：返回不达标项与是否可比。指纹不一致时视为不可比
// （comparable=false，diffs 为空），由调用方决定跳过还是提示刷新；可比时按容差逐模式检查——
// 检索指标（含零相关命中率）允许下降 RetrievalTolerance，长度指标允许上升
// LengthTolerance，结构保真率与噪声清除率是硬门槛（必须为 1）。返回的差异不含文案，
// 由调用方按 Kind 本地化后展示。
func CompareBaseline(base Baseline, info DatasetInfo, topK int, modes []ModeSummary) (diffs []BaselineDiff, comparable bool) {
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
			diffs = append(diffs, BaselineDiff{Kind: BaselineDiffMissingMode, Mode: baseMode.Mode})
			continue
		}
		diffs = append(diffs, compareMode(baseMode, mode)...)
	}
	for _, mode := range modes {
		if _, ok := seen[mode.Mode]; !ok {
			diffs = append(diffs, BaselineDiff{Kind: BaselineDiffExtraMode, Mode: mode.Mode})
		}
	}
	return diffs, true
}

// compareMode 比较单个模式的指标，返回不达标项。
func compareMode(base, current ModeSummary) []BaselineDiff {
	var diffs []BaselineDiff
	if current.StructureFidelity < 1 {
		diffs = append(diffs, BaselineDiff{Kind: BaselineDiffStructure, Mode: current.Mode, Current: current.StructureFidelity})
	}
	if current.NoiseClearance < 1 {
		diffs = append(diffs, BaselineDiff{Kind: BaselineDiffNoise, Mode: current.Mode, Current: current.NoiseClearance})
	}
	if floor := base.RecallAtK - RetrievalTolerance; current.RecallAtK < floor {
		diffs = append(diffs, BaselineDiff{Kind: BaselineDiffRecall, Mode: current.Mode, TopK: current.TopK, Current: current.RecallAtK, Baseline: base.RecallAtK})
	}
	if floor := base.MRRAtK - RetrievalTolerance; current.MRRAtK < floor {
		diffs = append(diffs, BaselineDiff{Kind: BaselineDiffMRR, Mode: current.Mode, TopK: current.TopK, Current: current.MRRAtK, Baseline: base.MRRAtK})
	}
	if floor := base.NDCGAtK - RetrievalTolerance; current.NDCGAtK < floor {
		diffs = append(diffs, BaselineDiff{Kind: BaselineDiffNDCG, Mode: current.Mode, TopK: current.TopK, Current: current.NDCGAtK, Baseline: base.NDCGAtK})
	}
	if floor := base.PrecisionAtK - RetrievalTolerance; current.PrecisionAtK < floor {
		diffs = append(diffs, BaselineDiff{Kind: BaselineDiffPrecision, Mode: current.Mode, TopK: current.TopK, Current: current.PrecisionAtK, Baseline: base.PrecisionAtK})
	}
	if ceiling := base.ZeroRelevanceRate + RetrievalTolerance; current.ZeroRelevanceRate > ceiling {
		diffs = append(diffs, BaselineDiff{Kind: BaselineDiffZeroRelevance, Mode: current.Mode, TopK: current.TopK, Current: current.ZeroRelevanceRate, Baseline: base.ZeroRelevanceRate})
	}
	if ceiling := base.TooShortRate + LengthTolerance; current.TooShortRate > ceiling {
		diffs = append(diffs, BaselineDiff{Kind: BaselineDiffTooShort, Mode: current.Mode, Current: current.TooShortRate, Baseline: base.TooShortRate})
	}
	if ceiling := base.TooLongRate + LengthTolerance; current.TooLongRate > ceiling {
		diffs = append(diffs, BaselineDiff{Kind: BaselineDiffTooLong, Mode: current.Mode, Current: current.TooLongRate, Baseline: base.TooLongRate})
	}
	return diffs
}

// OnlineBaselineDir 是在线基线文件的根目录（相对仓库根目录）。
const OnlineBaselineDir = "internal/tooling/benchmark/rag/testdata/golden"

// OnlineBaselinePath 返回在线基线的默认路径：按数据集与检索路隔离
// （<OnlineBaselineDir>/<数据集>/<检索路>.json），使混合、纯向量、纯关键词三份基线各自可比，
// 不会因跑法切换而互相覆盖。数据集名与检索路先收敛为安全的单层路径段。
func OnlineBaselinePath(dataset, paths string) string {
	return filepath.Join(OnlineBaselineDir, baselineSegment(dataset), baselineSegment(paths)+".json")
}

// baselineSegment 把数据集名或检索路收敛为安全的路径段：只保留字母、数字、连字符与下划线，
// 其余替换为下划线；空值与纯分隔符退化为 unknown，避免数据集名（可能取自目录名）逃出基线目录。
func baselineSegment(raw string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	switch base {
	case "", ".", "..", string(filepath.Separator):
		return "unknown"
	}
	seg := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '_'
		}
	}, base)
	if seg == "" {
		return "unknown"
	}
	return seg
}

// OnlineBaselineKey 是在线基线的可比性指纹：数据集、规模、评估深度、检索路与重排开关一致时
// 指标才可比较。重排引入模型不确定性，故 rerank=true 的基线不参与自动比较（由调用方跳过）。
type OnlineBaselineKey struct {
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
	// Paths 检索路（hybrid / vector / keyword）
	Paths string `json:"paths"`
	// Rerank 是否启用 LLM 重排
	Rerank bool `json:"rerank"`
}

// OnlineBaseline 是在线端到端评测的基线：指纹 + 本次运行的完整报告（含分路归因）。
type OnlineBaseline struct {
	// Key 可比性指纹
	Key OnlineBaselineKey `json:"key"`
	// Report 本次运行的报告
	Report OnlineReport `json:"report"`
}

// NewOnlineBaseline 由本次运行的数据集信息与报告生成基线：比率四舍五入到四位小数，使基线文件
// 的评审 diff 稳定；耗时是运行环境噪声、不参与比较，落盘前清零。
func NewOnlineBaseline(info DatasetInfo, topK int, report OnlineReport) OnlineBaseline {
	report.RecallAtK = roundRate(report.RecallAtK)
	report.MRRAtK = roundRate(report.MRRAtK)
	report.NDCGAtK = roundRate(report.NDCGAtK)
	report.PrecisionAtK = roundRate(report.PrecisionAtK)
	report.KeywordCoverage = roundRate(report.KeywordCoverage)
	report.ElapsedMs = 0
	return OnlineBaseline{Key: onlineBaselineKeyOf(info, topK, report), Report: report}
}

// onlineBaselineKeyOf 由数据集信息、评估深度与报告口径构造在线基线指纹。
func onlineBaselineKeyOf(info DatasetInfo, topK int, report OnlineReport) OnlineBaselineKey {
	return OnlineBaselineKey{
		Dataset:     info.Name,
		Scale:       info.Scale,
		UsedDocs:    info.UsedDocs,
		UsedQueries: info.UsedQueries,
		TopK:        topK,
		Paths:       report.SearchPath,
		Rerank:      report.Rerank,
	}
}

// LoadOnlineBaseline 读取在线基线文件：文件不存在或格式非法时返回英文错误（提示先用 --baseline 生成）。
func LoadOnlineBaseline(path string) (OnlineBaseline, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return OnlineBaseline{}, errors.Newf("rag: online baseline file %s does not exist, run with --baseline first", path)
		}
		return OnlineBaseline{}, errors.Wrapf(err, "rag: read online baseline file %s", path)
	}
	var baseline OnlineBaseline
	if err := json.Unmarshal(raw, &baseline); err != nil {
		return OnlineBaseline{}, errors.Wrapf(err, "rag: parse online baseline file %s", path)
	}
	if baseline.Key.Dataset == "" {
		return OnlineBaseline{}, errors.Newf("rag: online baseline file %s has no dataset key", path)
	}
	return baseline, nil
}

// SaveOnlineBaseline 以两空格缩进写出在线基线文件（末尾补一个换行），父目录不存在时自动创建。
func SaveOnlineBaseline(path string, baseline OnlineBaseline) error {
	raw, err := json.MarshalIndent(baseline, "", "  ")
	if err != nil {
		return errors.Wrapf(err, "rag: marshal online baseline %s", path)
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return errors.Wrapf(err, "rag: create baseline directory %s", dir)
		}
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil {
		return errors.Wrapf(err, "rag: write online baseline %s", path)
	}
	return nil
}

// CompareOnlineBaseline 把本次在线评测与基线比较：指纹不一致时不可比（comparable=false），
// 可比时按容差检查四个检索指标——低于基线减 RetrievalTolerance 即视为退化。
// 返回的差异用 Mode 承载检索路，供调用方本地化展示。
func CompareOnlineBaseline(base OnlineBaseline, info DatasetInfo, topK int, report OnlineReport) (diffs []BaselineDiff, comparable bool) {
	if onlineBaselineKeyOf(info, topK, report) != base.Key {
		return nil, false
	}
	check := func(kind BaselineDiffKind, current, baseline float64) {
		if floor := baseline - RetrievalTolerance; current < floor {
			diffs = append(diffs, BaselineDiff{Kind: kind, Mode: report.SearchPath, TopK: topK, Current: current, Baseline: baseline})
		}
	}
	check(BaselineDiffRecall, report.RecallAtK, base.Report.RecallAtK)
	check(BaselineDiffMRR, report.MRRAtK, base.Report.MRRAtK)
	check(BaselineDiffNDCG, report.NDCGAtK, base.Report.NDCGAtK)
	check(BaselineDiffPrecision, report.PrecisionAtK, base.Report.PrecisionAtK)
	return diffs, true
}
