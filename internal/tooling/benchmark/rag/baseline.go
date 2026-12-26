// 本文件定义在线黄金评测的基线：可比性指纹（含检索、切片与 embedding 口径快照）、读写与容差
// 比较。基线只保留汇总指标（质量、成本与稳定性），性能与时延是运行环境噪声，落盘前丢弃且不参与
// 比较；检索条数分布只观测、不门禁。生成时间与构建标识只用于审计，不参与可比性。
package rag

import (
	// 标准库
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/version"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// 基线审计字段的取值口径：审计只用来说明「这份基线由哪次构建、什么时候生成」，不参与可比性，
// 因此取不到构建信息时给占位值而不是留空。
const (
	// baselineBuildUnknown 构建信息不可用时的审计占位值
	baselineBuildUnknown = "unknown"
	// baselineDirtySuffix 工作树有未提交改动时的审计后缀
	baselineDirtySuffix = "-dirty"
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

// BaselinePath 返回端到端黄金基线的默认路径：<数据集>/golden-<规模>.json，两段先收敛为安全路径段。
func BaselinePath(dataset, scale string) string {
	return filepath.Join(DefaultBaselineDir, corpus.PathSegment(dataset), "golden-"+corpus.PathSegment(scale)+".json")
}

// ArmBaselinePath 返回基准臂基线的默认路径：<数据集>/<维度>-<规模>-<off|on>.json；维度与规模
// 都收敛为安全路径段，使不同维度、规模与臂各自可比、互不覆盖。
func ArmBaselinePath(dataset, scale string, dimension ArmDimension, arm Arm) string {
	name := corpus.PathSegment(string(dimension)) + "-" + corpus.PathSegment(scale) + "-" + arm.ID(dimension)
	return filepath.Join(DefaultBaselineDir, corpus.PathSegment(dataset), name+".json")
}

// BaselineKey 是黄金基线的可比性指纹：数据集、规模、评估深度、答案级开关与口径快照。口径快照
// 覆盖检索、切片与 embedding 三条链路上决定质量的配置，任一项不同即不可比——否则换融合策略、
// 换切片预算或换 embedding 模型后仍会被当作「同一口径」比较。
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
	// Answer 是否启用答案级评测：启用与否的答案准确率不可互比，故进指纹
	Answer bool `json:"answer"`
	// Profile 检索、切片与 embedding 口径快照
	Profile Profile `json:"profile"`
}

// Baseline 是一次在线黄金评测的基线：租户名与生成审计信息（均属审计）+ 指纹 + 质量、成本与
// 稳定性指标。
type Baseline struct {
	// Tenant 生成基线时索引所在的租户名：只用于审计「这批指标来自哪个索引」，不参与可比性
	Tenant string `json:"tenant"`
	// GeneratedAt 基线生成时间（RFC3339、UTC）：只用于审计「同目录基线是否同批次生成」，不参与
	// 可比性——同一口径的分批生成会让质量与成本口径漂移而无从察觉
	GeneratedAt string `json:"generatedAt"`
	// Build 生成基线时的构建标识（VCS 修订短标识，脏工作树追加 -dirty，取不到时为 unknown）：
	// 只用于审计这份基线出自哪次构建，不参与可比性
	Build string `json:"build"`
	// Key 可比性指纹
	Key BaselineKey `json:"key"`
	// Metrics 质量、成本与稳定性指标（性能段不落盘）
	Metrics
}

// Target 是一次被测口径：口径快照、指标与评估口径。端到端基准传整份报告，基准臂传单一臂，
// 两者共用同一套指纹与门禁，避免同一口径出现两套比较规则。
type Target struct {
	// Profile 本次口径快照
	Profile Profile
	// Metrics 本次指标
	Metrics Metrics
	// TopK 评估截断深度
	TopK int
	// Answer 是否启用答案级评测
	Answer bool
}

// TargetOfReport 把整份端到端报告投影为被测口径：端到端基准与基准臂因此共用同一套指纹与门禁。
func TargetOfReport(report Report) Target {
	return Target{Profile: report.Profile, Metrics: report.Metrics, TopK: report.TopK, Answer: report.Answer}
}

// NewBaseline 由数据集信息、租户与本次口径生成基线：比率与均值四舍五入到四位小数使评审 diff
// 稳定；性能段丢弃（环境噪声）后保存；同时写入生成时间与构建标识供审计。
func NewBaseline(info corpus.DatasetInfo, tenant string, target Target) Baseline {
	return Baseline{
		Tenant:      tenant,
		GeneratedAt: generatedAtOf(),
		Build:       buildIdentity(),
		Key:         baselineKeyOf(info, target),
		Metrics:     roundMetrics(target.Metrics),
	}
}

// buildIdentity 返回构建标识：取构建期注入的 commit，缺失时复用 version 包的 git 短 commit 回退；
// 工作树存在未提交改动时追加 -dirty，取不到时返回占位值。只用于审计，不参与可比性。
func buildIdentity() string {
	commit := version.Get().Commit
	if commit == "" {
		return baselineBuildUnknown
	}
	if worktreeDirty() {
		return commit + baselineDirtySuffix
	}
	return commit
}

// worktreeDirty 报告工作树是否有未提交的已跟踪改动：`--untracked-files=no` 排除未跟踪文件，避免
// 构建产物或临时文件把基线标成 dirty；git 不可用（如从源码包构建）时按干净处理。
func worktreeDirty() bool {
	out, err := exec.Command("git", "status", "--porcelain", "--untracked-files=no").Output()
	if err != nil {
		return false
	}
	return len(strings.TrimSpace(string(out))) > 0
}

// generatedAtOf 返回基线生成时间（秒级精度、UTC、RFC3339）：只用于审计同目录基线是否同批次生成。
func generatedAtOf() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// roundMetrics 收敛汇总指标的精度：比率与均值四舍五入到四位小数，检索条数分布只观测不门禁、
// 但仍按同样精度保留（CAR 是否收敛到 0 条这类事实需要能从历史基线里读到），性能段整体丢弃。
func roundMetrics(metrics Metrics) Metrics {
	metrics.Quality = Quality{
		Recall:                  corpus.RoundRate(metrics.Quality.Recall),
		Precision:               corpus.RoundRate(metrics.Quality.Precision),
		MRR:                     corpus.RoundRate(metrics.Quality.MRR),
		NDCG:                    corpus.RoundRate(metrics.Quality.NDCG),
		MAP:                     corpus.RoundRate(metrics.Quality.MAP),
		HitRate:                 corpus.RoundRate(metrics.Quality.HitRate),
		ZeroRelevanceRate:       corpus.RoundRate(metrics.Quality.ZeroRelevanceRate),
		DistinctDocs:            corpus.RoundRate(metrics.Quality.DistinctDocs),
		ContextPrecision:        corpus.RoundRate(metrics.Quality.ContextPrecision),
		NoiseRatio:              corpus.RoundRate(metrics.Quality.NoiseRatio),
		EvidencePresenceRate:    corpus.RoundRate(metrics.Quality.EvidencePresenceRate),
		BudgetOmitRate:          corpus.RoundRate(metrics.Quality.BudgetOmitRate),
		ConflictRate:            corpus.RoundRate(metrics.Quality.ConflictRate),
		PayloadTrimRate:         corpus.RoundRate(metrics.Quality.PayloadTrimRate),
		LowConfidenceRate:       corpus.RoundRate(metrics.Quality.LowConfidenceRate),
		EmptyResultRate:         corpus.RoundRate(metrics.Quality.EmptyResultRate),
		NoiseFlagRate:           corpus.RoundRate(metrics.Quality.NoiseFlagRate),
		NoiseFlagFalseAlarmRate: corpus.RoundRate(metrics.Quality.NoiseFlagFalseAlarmRate),
		AnswerAccuracy:          corpus.RoundRate(metrics.Quality.AnswerAccuracy),
	}
	metrics.Cost = Cost{
		EmbedTokensPerQuery:             corpus.RoundRate(metrics.Cost.EmbedTokensPerQuery),
		ContentTokensPerQuery:           corpus.RoundRate(metrics.Cost.ContentTokensPerQuery),
		PayloadTokensPerQuery:           corpus.RoundRate(metrics.Cost.PayloadTokensPerQuery),
		PayloadBytesPerQuery:            corpus.RoundRate(metrics.Cost.PayloadBytesPerQuery),
		GoldDocTokensPerQuery:           corpus.RoundRate(metrics.Cost.GoldDocTokensPerQuery),
		RerankCallsPerQuery:             corpus.RoundRate(metrics.Cost.RerankCallsPerQuery),
		RerankPromptTokensPerQuery:      corpus.RoundRate(metrics.Cost.RerankPromptTokensPerQuery),
		RerankCompletionTokensPerQuery:  corpus.RoundRate(metrics.Cost.RerankCompletionTokensPerQuery),
		RewriteCallsPerQuery:            corpus.RoundRate(metrics.Cost.RewriteCallsPerQuery),
		RewritePromptTokensPerQuery:     corpus.RoundRate(metrics.Cost.RewritePromptTokensPerQuery),
		RewriteCompletionTokensPerQuery: corpus.RoundRate(metrics.Cost.RewriteCompletionTokensPerQuery),
		ModelTokensPerQuery:             corpus.RoundRate(metrics.Cost.ModelTokensPerQuery),
		AnswerPromptTokensPerQuery:      corpus.RoundRate(metrics.Cost.AnswerPromptTokensPerQuery),
		AnswerCompletionTokensPerQuery:  corpus.RoundRate(metrics.Cost.AnswerCompletionTokensPerQuery),
		ContentTokensP50:                corpus.RoundRate(metrics.Cost.ContentTokensP50),
		ContentTokensP95:                corpus.RoundRate(metrics.Cost.ContentTokensP95),
		ContentTokensMax:                corpus.RoundRate(metrics.Cost.ContentTokensMax),
		PayloadTokensP95:                corpus.RoundRate(metrics.Cost.PayloadTokensP95),
	}
	metrics.Performance = Performance{}
	metrics.RetrievalTopK = TopKStats{
		Mean: corpus.RoundRate(metrics.RetrievalTopK.Mean),
		P50:  corpus.RoundRate(metrics.RetrievalTopK.P50),
		P95:  corpus.RoundRate(metrics.RetrievalTopK.P95),
		Max:  corpus.RoundRate(metrics.RetrievalTopK.Max),
	}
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

// baselineKeyOf 由数据集信息与本次口径构造可比性指纹。
func baselineKeyOf(info corpus.DatasetInfo, target Target) BaselineKey {
	return BaselineKey{
		Dataset:     info.Name,
		Scale:       info.Scale,
		UsedDocs:    info.UsedDocs,
		UsedQueries: info.UsedQueries,
		TopK:        target.TopK,
		Answer:      target.Answer,
		Profile:     target.Profile,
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
	// DiffRecall Recall 低于基线
	DiffRecall corpus.DiffKind = "recall"
	// DiffPrecision Precision 低于基线
	DiffPrecision corpus.DiffKind = "precision"
	// DiffMRR MRR 低于基线
	DiffMRR corpus.DiffKind = "mrr"
	// DiffNDCG NDCG 低于基线
	DiffNDCG corpus.DiffKind = "ndcg"
	// DiffMAP MAP 低于基线
	DiffMAP corpus.DiffKind = "map"
	// DiffHitRate HitRate 低于基线
	DiffHitRate corpus.DiffKind = "hitRate"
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
	// DiffNoiseFalseAlarm 有命中的查询被误标低置信度的占比高于基线
	DiffNoiseFalseAlarm corpus.DiffKind = "noiseFlagFalseAlarmRate"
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

// CompareBaseline 把本次口径与基线比较：指纹不一致时不可比（comparable=false），可比时检查
// 质量下限、成本上限与稳定性硬门槛，返回不达标的差异（不含文案，由调用方本地化）。
func CompareBaseline(base Baseline, info corpus.DatasetInfo, target Target) (diffs []corpus.Diff, comparable bool) {
	if baselineKeyOf(info, target) != base.Key {
		return nil, false
	}
	return compareMetrics(base.Metrics, target.Metrics, target.TopK, target.Answer, base.Key.UsedQueries), true
}

// compareMetrics 比较一次评测的指标，返回不达标项：质量类允许下降按查询数放宽的检索容差
// （corpus.RetrievalToleranceFor），占比类异常只允许上浮同一容差，成本类允许上浮 CostTolerance
// 的相对容差，检索失败是硬门槛。answer 为 true 时额外比较答案准确率（用 AnswerTolerance，
// 模型生成有不确定成分）。低置信度标记只门禁「误标」：判据尚未定标，对噪声的召回（NoiseFlagRate）
// 只观测不门禁，否则任何提高精确率的调优都会撞下限。
func compareMetrics(base, current Metrics, topK int, answer bool, queries int) []corpus.Diff {
	var diffs []corpus.Diff
	tolerance := corpus.RetrievalToleranceFor(queries)
	floor := func(kind corpus.DiffKind, currentValue, baseValue float64) {
		if currentValue < baseValue-tolerance {
			diffs = append(diffs, corpus.Diff{
				Kind: kind, TopK: topK, Current: currentValue, Baseline: baseValue,
				Tolerance: tolerance, Direction: corpus.DiffHigherIsBetter,
			})
		}
	}
	ceiling := func(kind corpus.DiffKind, currentValue, baseValue float64) {
		if currentValue > baseValue+tolerance {
			diffs = append(diffs, corpus.Diff{
				Kind: kind, TopK: topK, Current: currentValue, Baseline: baseValue,
				Tolerance: tolerance, Direction: corpus.DiffLowerIsBetter,
			})
		}
	}
	costCeiling := func(kind corpus.DiffKind, currentValue, baseValue float64) {
		if currentValue > baseValue*(1+CostTolerance) {
			diffs = append(diffs, corpus.Diff{
				Kind: kind, TopK: topK, Current: currentValue, Baseline: baseValue,
				Tolerance: baseValue * CostTolerance, Direction: corpus.DiffLowerIsBetter,
			})
		}
	}
	floor(DiffRecall, current.Quality.Recall, base.Quality.Recall)
	floor(DiffPrecision, current.Quality.Precision, base.Quality.Precision)
	floor(DiffMRR, current.Quality.MRR, base.Quality.MRR)
	floor(DiffNDCG, current.Quality.NDCG, base.Quality.NDCG)
	floor(DiffMAP, current.Quality.MAP, base.Quality.MAP)
	floor(DiffHitRate, current.Quality.HitRate, base.Quality.HitRate)
	floor(DiffContextPrecision, current.Quality.ContextPrecision, base.Quality.ContextPrecision)
	floor(DiffEvidencePresence, current.Quality.EvidencePresenceRate, base.Quality.EvidencePresenceRate)
	if answer && current.Quality.AnswerAccuracy < base.Quality.AnswerAccuracy-AnswerTolerance {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffAnswerAccuracy, TopK: topK,
			Current: current.Quality.AnswerAccuracy, Baseline: base.Quality.AnswerAccuracy,
			Tolerance: AnswerTolerance, Direction: corpus.DiffHigherIsBetter,
		})
	}
	ceiling(DiffZeroRelevance, current.Quality.ZeroRelevanceRate, base.Quality.ZeroRelevanceRate)
	ceiling(DiffLowConfidence, current.Quality.LowConfidenceRate, base.Quality.LowConfidenceRate)
	ceiling(DiffNoiseFalseAlarm, current.Quality.NoiseFlagFalseAlarmRate, base.Quality.NoiseFlagFalseAlarmRate)
	ceiling(DiffEmptyResult, current.Quality.EmptyResultRate, base.Quality.EmptyResultRate)
	costCeiling(DiffNoiseRatio, current.Quality.NoiseRatio, base.Quality.NoiseRatio)
	costCeiling(DiffContentTokens, current.Cost.ContentTokensPerQuery, base.Cost.ContentTokensPerQuery)
	costCeiling(DiffPayloadTokens, current.Cost.PayloadTokensPerQuery, base.Cost.PayloadTokensPerQuery)
	costCeiling(DiffPayloadBytes, current.Cost.PayloadBytesPerQuery, base.Cost.PayloadBytesPerQuery)
	costCeiling(DiffModelTokens, current.Cost.ModelTokensPerQuery, base.Cost.ModelTokensPerQuery)
	costCeiling(DiffRerankPromptTokens, current.Cost.RerankPromptTokensPerQuery, base.Cost.RerankPromptTokensPerQuery)
	if current.Health.Errors > 0 {
		diffs = append(diffs, corpus.Diff{
			Kind: DiffErrors, TopK: topK, Current: float64(current.Health.Errors),
			Direction: corpus.DiffLowerIsBetter,
		})
	}
	return diffs
}
