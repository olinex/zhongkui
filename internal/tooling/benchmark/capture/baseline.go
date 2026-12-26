// 本文件定义抓包性能基准的黄金基线：按平台与架构记录每个用例的发送量、丢包率与吞吐，并以
// 固定容差比较——吞吐只允许下降 ThroughputTolerance，丢包率只允许上升 LossTolerancePoints 个
// 百分点。基线按平台与架构隔离，因为可用 wire 与内核收包路径随两者变化；同一平台内的机型差异
// 由吞吐容差吸收，不提供隐式的跨平台比较。

package bench

import (
	// 标准库
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// 基线比较容差。
const (
	// ThroughputTolerance 是 PPS / BPS 允许的下降比例。
	ThroughputTolerance = 0.20
	// LossTolerancePoints 是丢包率允许上升的百分点（1 表示 1 个百分点）。
	LossTolerancePoints = 2.0
)

// baselineDir 是黄金基线的目录（相对仓库根目录）。
const baselineDir = "internal/tooling/benchmark/capture/testdata/golden"

// BaselinePlatform 返回当前运行的基线平台标识（GOOS-GOARCH），用于基线文件名与可比性校验。
func BaselinePlatform() string {
	return runtime.GOOS + "-" + runtime.GOARCH
}

// DefaultBaselinePath 返回给定平台标识的黄金基线路径。
func DefaultBaselinePath(platform string) string {
	return filepath.Join(baselineDir, "capture-"+platform+".json")
}

// Baseline 是抓包性能基准的黄金基线：记录平台标识与逐用例指标。
type Baseline struct {
	// Platform 基线采集时的平台标识（GOOS-GOARCH）
	Platform string `json:"platform"`
	// Cases 逐用例基线（按用例名升序）
	Cases []CaseBaseline `json:"cases"`
}

// CaseBaseline 是单个用例的基线指标。
type CaseBaseline struct {
	// Name 用例名称
	Name string `json:"name"`
	// Wire 抓包实现
	Wire string `json:"wire"`
	// Level 流量档位
	Level string `json:"level"`
	// Mode 抓取侧口径
	Mode string `json:"mode"`
	// Replay 发包口径
	Replay string `json:"replay"`
	// SentCount 发送包数
	SentCount int `json:"sentCount"`
	// CapturedCount 捕获包数
	CapturedCount int `json:"capturedCount"`
	// LossRate 丢包率（百分比，负数表示捕获量大于发送量）
	LossRate float64 `json:"lossRate"`
	// PPS 每秒包数
	PPS float64 `json:"pps"`
	// BPS 每秒字节数
	BPS float64 `json:"bps"`
	// DurationMs 抓包持续时间（毫秒）
	DurationMs int64 `json:"durationMs"`
}

// NewBaseline 由一次基准报告生成基线：只收录成功用例（跳过用例没有指标），按用例名排序，
// 使基线文件的人工 diff 稳定。
func NewBaseline(report Report) Baseline {
	cases := make([]CaseBaseline, 0, len(report.Outcomes))
	for _, out := range report.Outcomes {
		if out.Status != StatusOK {
			continue
		}
		cases = append(cases, CaseBaseline{
			Name:          out.Name,
			Wire:          out.Wire,
			Level:         out.Level,
			Mode:          out.Mode,
			Replay:        out.Replay,
			SentCount:     out.SentCount,
			CapturedCount: out.CapturedCount,
			LossRate:      roundBaselineRate(out.LossRate),
			PPS:           roundBaselineRate(out.PPS),
			BPS:           roundBaselineRate(out.BPS),
			DurationMs:    out.DurationMs,
		})
	}
	sort.Slice(cases, func(i, j int) bool { return cases[i].Name < cases[j].Name })
	return Baseline{Platform: BaselinePlatform(), Cases: cases}
}

// roundBaselineRate 把指标四舍五入到两位小数：基线只用于容差比较，过细的小数会让 diff 噪声变大。
func roundBaselineRate(value float64) float64 {
	return math.Round(value*100) / 100
}

// LoadBaseline 读取基线文件；文件不存在时返回 exists=false，由调用方决定跳过或提示生成。
func LoadBaseline(path string) (Baseline, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Baseline{}, false, nil
		}
		return Baseline{}, false, errors.Wrapf(err, "bench: read baseline file %s", path)
	}
	var baseline Baseline
	if err := json.Unmarshal(data, &baseline); err != nil {
		return Baseline{}, false, errors.Wrapf(err, "bench: parse baseline file %s", path)
	}
	return baseline, true, nil
}

// SaveBaseline 写出基线文件（两空格缩进、末尾补换行），父目录不存在时创建。
func SaveBaseline(path string, baseline Baseline) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return errors.Wrapf(err, "bench: create baseline directory %s", dir)
	}
	data, err := json.MarshalIndent(baseline, "", "  ")
	if err != nil {
		return errors.Wrapf(err, "bench: marshal baseline %s", path)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0o644); err != nil {
		return errors.Wrapf(err, "bench: write baseline %s", path)
	}
	return nil
}

// BaselineDiffKind 是基线差异的类型。
type BaselineDiffKind string

// 基线差异类型取值。
const (
	// BaselineDiffPlatform 平台或架构与基线不一致，指标不可比
	BaselineDiffPlatform BaselineDiffKind = "platform"
	// BaselineDiffMissingCase 本用例在基线中不存在，需要刷新基线
	BaselineDiffMissingCase BaselineDiffKind = "missing-case"
	// BaselineDiffSent 发送包数与基线不一致，说明用例数据或口径变了
	BaselineDiffSent BaselineDiffKind = "sent"
	// BaselineDiffLoss 丢包率超出基线加容差
	BaselineDiffLoss BaselineDiffKind = "loss"
	// BaselineDiffPPS 每秒包数低于基线减容差
	BaselineDiffPPS BaselineDiffKind = "pps"
	// BaselineDiffBPS 每秒字节数低于基线减容差
	BaselineDiffBPS BaselineDiffKind = "bps"
)

// BaselineDiff 是一条基线差异：Kind 说明差异类型，Current / Baseline 为参与比较的两个数值，
// CurrentText / BaselineText 承载平台类差异的文本取值（其余类型为空）。
type BaselineDiff struct {
	// Kind 差异类型
	Kind BaselineDiffKind
	// Case 用例名称（平台差异时为空）
	Case string
	// Current 本次指标
	Current float64
	// Baseline 基线指标
	Baseline float64
	// CurrentText 本次平台标识（仅平台差异使用）
	CurrentText string
	// BaselineText 基线平台标识（仅平台差异使用）
	BaselineText string
}

// BaselineComparison 是一次基线比较的结果。
type BaselineComparison struct {
	// Comparable 平台与架构是否与基线一致；false 时 Diffs 只含平台差异
	Comparable bool
	// NotRun 基线中存在、但本次未成功执行的用例（例如环境不支持被跳过）
	NotRun []string
	// Diffs 指标不达标的差异
	Diffs []BaselineDiff
}

// CompareBaseline 按容差比较本次报告与基线：只比较本次成功执行的用例；基线中存在而本次未成功
// 执行的用例记入 NotRun，由调用方决定是告警还是失败。
func CompareBaseline(baseline Baseline, report Report) BaselineComparison {
	result := BaselineComparison{Comparable: true}
	platform := BaselinePlatform()
	if baseline.Platform != "" && baseline.Platform != platform {
		result.Comparable = false
		result.Diffs = append(result.Diffs, BaselineDiff{
			Kind:         BaselineDiffPlatform,
			CurrentText:  platform,
			BaselineText: baseline.Platform,
		})
		return result
	}

	byName := make(map[string]CaseBaseline, len(baseline.Cases))
	for _, item := range baseline.Cases {
		byName[item.Name] = item
	}
	executed := make(map[string]struct{}, len(report.Outcomes))
	for _, out := range report.Outcomes {
		if out.Status != StatusOK {
			continue
		}
		executed[out.Name] = struct{}{}
		item, ok := byName[out.Name]
		if !ok {
			result.Diffs = append(result.Diffs, BaselineDiff{
				Kind: BaselineDiffMissingCase,
				Case: out.Name,
			})
			continue
		}
		result.Diffs = append(result.Diffs, compareCase(item, out)...)
	}
	for _, item := range baseline.Cases {
		if _, ok := executed[item.Name]; !ok {
			result.NotRun = append(result.NotRun, item.Name)
		}
	}
	sort.Strings(result.NotRun)
	return result
}

// compareCase 比较单个用例：发送量必须一致，丢包率不得高于基线加容差，PPS / BPS 不得低于
// 基线减容差。
func compareCase(item CaseBaseline, out Outcome) []BaselineDiff {
	var diffs []BaselineDiff
	if out.SentCount != item.SentCount {
		diffs = append(diffs, BaselineDiff{
			Kind:     BaselineDiffSent,
			Case:     out.Name,
			Current:  float64(out.SentCount),
			Baseline: float64(item.SentCount),
		})
	}
	if ceiling := item.LossRate + LossTolerancePoints; out.LossRate > ceiling {
		diffs = append(diffs, BaselineDiff{
			Kind:     BaselineDiffLoss,
			Case:     out.Name,
			Current:  out.LossRate,
			Baseline: item.LossRate,
		})
	}
	if item.PPS > 0 {
		if floor := item.PPS * (1 - ThroughputTolerance); out.PPS < floor {
			diffs = append(diffs, BaselineDiff{
				Kind:     BaselineDiffPPS,
				Case:     out.Name,
				Current:  out.PPS,
				Baseline: item.PPS,
			})
		}
	}
	if item.BPS > 0 {
		if floor := item.BPS * (1 - ThroughputTolerance); out.BPS < floor {
			diffs = append(diffs, BaselineDiff{
				Kind:     BaselineDiffBPS,
				Case:     out.Name,
				Current:  out.BPS,
				Baseline: item.BPS,
			})
		}
	}
	return diffs
}

// GateOf 把抓包基线比较结果投影为跨基准共用的门禁结论：平台不一致判不可比，存在指标差异判
// 退化，仅「基线用例本次未执行」判部分完成，其余为通过。path 为本次使用的基线文件路径。
func GateOf(comparison BaselineComparison, path string) corpus.Gate {
	gate := corpus.Gate{
		BaselinePath: path,
		Comparable:   comparison.Comparable,
		NotRun:       comparison.NotRun,
		Diffs:        make([]corpus.Diff, 0, len(comparison.Diffs)),
	}
	for _, diff := range comparison.Diffs {
		gate.Diffs = append(gate.Diffs, corpus.Diff{
			Kind:      corpus.DiffKind(diff.Kind),
			Target:    diff.Case,
			Current:   diff.Current,
			Baseline:  diff.Baseline,
			Tolerance: captureToleranceOf(diff),
			Direction: captureDirectionOf(diff.Kind),
		})
	}
	switch {
	case !comparison.Comparable:
		gate.Status = corpus.GateIncomparable
	case len(gate.Diffs) > 0:
		gate.Status = corpus.GateRegressed
	case len(gate.NotRun) > 0:
		gate.Status = corpus.GatePartial
	default:
		gate.Status = corpus.GatePassed
	}
	return gate
}

// captureToleranceOf 返回差异项本次生效的容差：丢包率用百分点容差，吞吐用相对容差折算的绝对量，
// 其余（平台、缺用例、发送量）没有容差概念，返回 0。
func captureToleranceOf(diff BaselineDiff) float64 {
	switch diff.Kind {
	case BaselineDiffLoss:
		return LossTolerancePoints
	case BaselineDiffPPS:
		return diff.Baseline * ThroughputTolerance
	case BaselineDiffBPS:
		return diff.Baseline * ThroughputTolerance
	default:
		return 0
	}
}

// captureDirectionOf 返回差异项的比较方向：吞吐与丢包有明确的好坏方向，发送量与存在性差异
// 只要求一致。
func captureDirectionOf(kind BaselineDiffKind) corpus.DiffDirection {
	switch kind {
	case BaselineDiffPPS, BaselineDiffBPS:
		return corpus.DiffHigherIsBetter
	case BaselineDiffLoss:
		return corpus.DiffLowerIsBetter
	default:
		return corpus.DiffExact
	}
}
