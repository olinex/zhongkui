// 本文件实现「基准臂」评测：在同一份索引、同一组查询与同一 topK 下，仅翻转一个检索开关
// （精细重排或自适应条数）依次评测，逐臂输出与端到端基准同口径的指标。索引只导入一次，
// 因此各臂的差异只能归因到被翻转的那个开关本身。
package rag

import (
	// 标准库
	"context"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// ArmDimension 是基准臂变化的维度：一次评测只翻转一个维度的开关，其余口径取行为参数默认值，
// 否则无法把差异归因到具体开关。
type ArmDimension string

// 基准臂维度取值（声明顺序即展示顺序）。
const (
	// ArmDimensionRerank 精细重排开关（retrieval.fineRerank）
	ArmDimensionRerank ArmDimension = "rerank"
	// ArmDimensionAdaptive 自适应条数开关（retrieval.adaptiveTopK）
	ArmDimensionAdaptive ArmDimension = "adaptive"
	// ArmDimensionRewrite 查询改写开关（retrieval.queryRewriteEnabled）
	ArmDimensionRewrite ArmDimension = "rewrite"
	// ArmDimensionPaths 检索路（retrieval.paths）：关键词单路 / 向量单路 / 混合，三值而非开关；
	// 该维度额外输出各单路对混合的归因（见 PathAttribution）
	ArmDimensionPaths ArmDimension = "paths"
)

// ArmDimensionValues 返回基准臂维度取值清单（声明顺序即展示顺序）；命令行解析与文档均以本处
// 为唯一来源。
func ArmDimensionValues() []string {
	return []string{
		string(ArmDimensionRerank),
		string(ArmDimensionAdaptive),
		string(ArmDimensionRewrite),
		string(ArmDimensionPaths),
	}
}

// PathArmValues 返回检索路维度的臂取值（声明顺序即展示顺序）：两条单路在前、混合在后，便于
// 对比表按「单路 → 混合」阅读。它是命令行 --arms 在 paths 维度下的唯一取值来源。
func PathArmValues() []string {
	return []string{
		string(config.RetrievalPathKeyword),
		string(config.RetrievalPathVector),
		string(config.RetrievalPathHybrid),
	}
}

// 基准臂短名：命令行取值、基线文件名与本地化键都以本处为唯一来源。
const (
	// ArmIDOff 开关关闭臂
	ArmIDOff = "off"
	// ArmIDOn 开关开启臂
	ArmIDOn = "on"
	// ArmIDFixed 自适应条数维度的固定条数臂：关闭自适应并把最终条数固定为评估深度
	ArmIDFixed = "fixed"
)

// Arm 是一次被测的检索口径：各字段都是本次生效值，未被翻转的维度取行为参数默认值。
type Arm struct {
	// Paths 本次执行的检索路（config.RetrievalPath*）：空值表示沿用行为参数 retrieval.paths，
	// 仅检索路维度会显式赋值，其余维度保持空以不影响既有臂的口径指纹
	Paths config.RetrievalPaths
	// FineRerank 是否开启精细重排
	FineRerank bool
	// AdaptiveTopK 是否按候选分数分布自适应决定条数
	AdaptiveTopK bool
	// Rewrite 是否在检索前改写查询（多查询融合）
	Rewrite bool
	// FixedTopK 关闭自适应条数并把最终条数固定为该值（0 表示不固定）：只用于自适应条数维度的
	// 固定条数对照臂，与条数上限的区别是它把上限直接收紧到评估深度
	FixedTopK int
}

// ArmValues 返回某维度下合法的臂短名清单（声明顺序即展示顺序）：开关维度为 off / on，自适应
// 条数维度额外含固定条数臂 fixed；检索路维度按路取值（见 PathArmValues）。命令行解析与文档的
// 合法取值都以本函数为准。
func ArmValues(dimension ArmDimension) []string {
	switch dimension {
	case ArmDimensionPaths:
		return PathArmValues()
	case ArmDimensionAdaptive:
		return []string{ArmIDOff, ArmIDOn, ArmIDFixed}
	default:
		return []string{ArmIDOff, ArmIDOn}
	}
}

// ID 返回该臂在所属维度下的短名（off / on / fixed，检索路维度下为路径名），用于基线文件名与
// 逐臂标识。
func (a Arm) ID(dimension ArmDimension) string {
	if dimension == ArmDimensionPaths {
		if a.Paths == "" {
			return string(config.RetrievalPathHybrid)
		}
		return string(a.Paths)
	}
	if dimension == ArmDimensionAdaptive && a.FixedTopK > 0 {
		return ArmIDFixed
	}
	on := a.FineRerank
	switch dimension {
	case ArmDimensionAdaptive:
		on = a.AdaptiveTopK
	case ArmDimensionRewrite:
		on = a.Rewrite
	}
	if on {
		return ArmIDOn
	}
	return ArmIDOff
}

// ArmFor 返回某维度下翻转取值为 on（或 off）的臂：未被翻转的开关取行为参数当前值。维度取值
// 由调用方先按 ArmDimensionValues 校验，非法维度（含三值的检索路维度）返回零值臂——检索路维度
// 必须用 PathArm 构造。
func ArmFor(dimension ArmDimension, on bool, settings config.Settings) Arm {
	switch dimension {
	case ArmDimensionRerank:
		return Arm{FineRerank: on, AdaptiveTopK: settings.Retrieval.AdaptiveTopK, Rewrite: settings.Retrieval.QueryRewriteEnabled}
	case ArmDimensionAdaptive:
		return Arm{FineRerank: settings.Retrieval.FineRerank, AdaptiveTopK: on, Rewrite: settings.Retrieval.QueryRewriteEnabled}
	case ArmDimensionRewrite:
		return Arm{FineRerank: settings.Retrieval.FineRerank, AdaptiveTopK: settings.Retrieval.AdaptiveTopK, Rewrite: on}
	default:
		return Arm{}
	}
}

// PathArm 返回检索路维度的臂：只覆盖本次执行的路，精细重排与自适应条数取行为参数当前值，
// 使各臂之间只差「跑哪条路」这一项。
func PathArm(settings config.Settings, paths config.RetrievalPaths) Arm {
	return Arm{
		Paths:        paths,
		FineRerank:   settings.Retrieval.FineRerank,
		AdaptiveTopK: settings.Retrieval.AdaptiveTopK,
		Rewrite:      settings.Retrieval.QueryRewriteEnabled,
	}
}

// FixedArm 返回自适应条数维度的固定条数对照臂：关闭自适应条数并把最终条数固定为 topK，其余开关
// 取行为参数当前值。它把「自适应条数的断簇决策」与「单纯按固定深度截断」分离——与 off 臂相比只差
// 条数上限，与 on 臂相比只差是否自适应。
func FixedArm(settings config.Settings, topK int) Arm {
	return Arm{
		FineRerank:   settings.Retrieval.FineRerank,
		AdaptiveTopK: false,
		Rewrite:      settings.Retrieval.QueryRewriteEnabled,
		FixedTopK:    topK,
	}
}

// ArmGateable 报告该臂是否参与基线门禁：开启精细重排或查询改写都依赖模型生成、结果不确定，
// 只允许落盘基线，比较降级为告警；自适应条数、检索路与关闭改写的检索是确定性的，可以正常门禁。
func ArmGateable(dimension ArmDimension, arm Arm) bool {
	switch dimension {
	case ArmDimensionRerank:
		return !arm.FineRerank
	case ArmDimensionRewrite:
		return !arm.Rewrite
	default:
		return true
	}
}

// ArmMetrics 是单一基准臂的评测结果：臂口径、四段指标、逐查询明细与本次门禁结论。
type ArmMetrics struct {
	// Arm 该臂的开关取值
	Arm Arm `json:"arm"`
	// Profile 该臂的口径快照（进入基线指纹）
	Profile Profile `json:"profile"`
	// Metrics 质量、成本、性能与稳定性四段指标
	Metrics
	// Gate 该臂的基线门禁结论（不参与可比性；未涉及基线时为 nil）
	Gate *corpus.Gate `json:"gate,omitempty"`
	// Queries 逐查询明细（不携带分块或文档正文）
	Queries []QueryRecord `json:"queries,omitempty"`
}

// ArmReport 是基准臂评测结果：共享的索引与口径信息 + 逐臂指标。
type ArmReport struct {
	// Dataset 数据集与裁剪规模
	Dataset corpus.DatasetInfo `json:"dataset"`
	// Tenant 导入的基准租户
	Tenant string `json:"tenant"`
	// Dimension 本次评测翻转的维度
	Dimension ArmDimension `json:"dimension"`
	// Answer 是否启用答案级评测
	Answer bool `json:"answer"`
	// TopK 本次评测的检索条数上限（命令行 --top-k）：只在固定条数臂里作为固定深度
	TopK int `json:"topK"`
	// Index 索引侧规模与耗时
	Index IndexStats `json:"index"`
	// Arms 逐臂的指标（顺序即命令行请求顺序）
	Arms []ArmMetrics `json:"arms"`
	// Attribution 检索路维度的跨臂归因：只在 dimension=paths 且关键词 / 向量 / 混合三臂齐全时
	// 非空（缺臂时任何部分归因都会误导）
	Attribution *PathAttribution `json:"attribution,omitempty"`
	// ElapsedMs 评测总耗时（毫秒，含导入）
	ElapsedMs int64 `json:"elapsedMs"`
}

// EvaluateArms 执行基准臂评测：复用已就绪索引，对每个臂依次预热与评测并聚合指标；各臂共用同一
// 份索引与同一组查询，差异只能归因到被翻转的开关。queryProgress 可为 nil（不上报进度），它按
// 「查询数 × 臂数」的总量累计推进。
func EvaluateArms(ctx context.Context, deps corpus.IndexDeps, ds corpus.Dataset, info corpus.DatasetInfo,
	opts Options, dimension ArmDimension, arms []Arm, queryProgress corpus.CountProgress) (ArmReport, error) {
	if deps.Core == nil || deps.Knowledge == nil || deps.Retriever == nil || deps.Params == nil {
		return ArmReport{}, errors.New("rag: arms benchmark requires core database, knowledge indexer, retriever and params")
	}
	if len(ds.Queries) == 0 {
		return ArmReport{}, errors.New("rag: arms benchmark requires at least one query")
	}
	if len(arms) == 0 {
		return ArmReport{}, errors.New("rag: arms benchmark requires at least one arm")
	}
	if err := validateAnswers(deps, ds, opts); err != nil {
		return ArmReport{}, err
	}
	start := time.Now()
	prepared, err := prepareIndex(ctx, deps, ds, opts)
	if err != nil {
		return ArmReport{}, err
	}
	settings := deps.Params.Get()
	report := ArmReport{
		Dataset:   info,
		Tenant:    prepared.tenant,
		Dimension: dimension,
		Answer:    opts.Answer,
		TopK:      opts.TopK,
		Index:     prepared.stats,
		Arms:      make([]ArmMetrics, 0, len(arms)),
	}
	// 检索路维度需要按路保存逐查询样本，供评测结束后计算跨臂归因
	pathSamples := make(map[config.RetrievalPaths][]sample, len(arms))
	for _, arm := range arms {
		samples, measureElapsed, err := evaluateRanking(ctx, deps, ds, prepared, opts, arm, queryProgress)
		if err != nil {
			return ArmReport{}, err
		}
		if dimension == ArmDimensionPaths {
			pathSamples[arm.Paths] = samples
		}
		metrics := summarizeMetrics(samples)
		metrics.Performance.QueriesPerSecond = roundTo(ratioOf(float64(len(samples)), measureElapsed.Seconds()), 2)
		report.Arms = append(report.Arms, ArmMetrics{
			Arm:     arm,
			Profile: profileOf(settings, deps.Embedding, arm),
			Metrics: metrics,
			Queries: queryRecords(samples),
		})
	}
	if dimension == ArmDimensionPaths {
		report.Attribution = computePathAttribution(pathSamples)
	}
	report.ElapsedMs = time.Since(start).Milliseconds()
	return report, nil
}
