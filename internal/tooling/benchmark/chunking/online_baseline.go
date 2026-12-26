// 本文件定义切片基准的在线基线（导入真实索引后按检索路评测）：按数据集与检索路隔离的路径
// 规则、可比性指纹、读写与容差比较。在线基线只在关闭重排时参与自动比较——重排引入模型
// 不确定性，同一份语料两次运行的名次可能不同。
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

// OnlineBaselineDir 是在线基线文件的根目录（相对仓库根目录）。
const OnlineBaselineDir = "internal/tooling/benchmark/chunking/testdata/golden"

// OnlineBaselinePath 返回在线基线的默认路径：按数据集与检索路隔离
// （<OnlineBaselineDir>/<数据集>/<检索路>.json），使混合、纯向量、纯关键词三份基线各自可比，
// 不会因跑法切换而互相覆盖。数据集名与检索路先收敛为安全的单层路径段。
func OnlineBaselinePath(dataset, paths string) string {
	return filepath.Join(OnlineBaselineDir, corpus.PathSegment(dataset), corpus.PathSegment(paths)+".json")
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
func NewOnlineBaseline(info corpus.DatasetInfo, topK int, report OnlineReport) OnlineBaseline {
	report.RecallAtK = corpus.RoundRate(report.RecallAtK)
	report.MRRAtK = corpus.RoundRate(report.MRRAtK)
	report.NDCGAtK = corpus.RoundRate(report.NDCGAtK)
	report.PrecisionAtK = corpus.RoundRate(report.PrecisionAtK)
	report.KeywordCoverage = corpus.RoundRate(report.KeywordCoverage)
	report.ElapsedMs = 0
	return OnlineBaseline{Key: onlineBaselineKeyOf(info, topK, report), Report: report}
}

// onlineBaselineKeyOf 由数据集信息、评估深度与报告口径构造在线基线指纹。
func onlineBaselineKeyOf(info corpus.DatasetInfo, topK int, report OnlineReport) OnlineBaselineKey {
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
// 可比时按容差检查四个检索指标——低于基线减 corpus.RetrievalTolerance 即视为退化。
// 返回的差异用 Target 承载检索路，供调用方本地化展示。
func CompareOnlineBaseline(base OnlineBaseline, info corpus.DatasetInfo, topK int,
	report OnlineReport) (diffs []corpus.Diff, comparable bool) {
	if onlineBaselineKeyOf(info, topK, report) != base.Key {
		return nil, false
	}
	tolerance := corpus.RetrievalToleranceFor(info.UsedQueries)
	check := func(kind corpus.DiffKind, current, baseline float64) {
		if floor := baseline - tolerance; current < floor {
			diffs = append(diffs, corpus.Diff{
				Kind: kind, Target: report.SearchPath, TopK: topK, Current: current,
				Baseline: baseline, Tolerance: tolerance, Direction: corpus.DiffHigherIsBetter,
			})
		}
	}
	check(DiffRecall, report.RecallAtK, base.Report.RecallAtK)
	check(DiffMRR, report.MRRAtK, base.Report.MRRAtK)
	check(DiffNDCG, report.NDCGAtK, base.Report.NDCGAtK)
	check(DiffPrecision, report.PrecisionAtK, base.Report.PrecisionAtK)
	return diffs, true
}
