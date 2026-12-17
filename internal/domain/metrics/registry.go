// 本文件承载识别指标注册表：把 L1 埋点、L2 趋势与 L3 定性指标的口径（分层、适用识别域、单位、
// 统计方式、阈值来源、直方图分桶、样本门槛与符号公式）收敛为一份可枚举的声明。
//
// 注册表是「指标目录接口」、双语文案与指标看板的唯一口径来源：指标键、单位与公式只在此处声明，
// 展示名与定义经 metricSpec.<key>.title / .definition 文案键按需本地化，不放任何文案副本。
// 守卫测试校验条目完整性、公式不得夹带未声明的数字常量、且每个条目的双语文案齐备。
package metrics

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// Layer 是识别指标的分层标识：L1 埋点、L2 趋势与 L3 定性评估。
// 三层语义不同——L1 是原始观测、L2 由 L1 按窗口聚合、L3 依赖抽样人工评分，故不可混用同一份口径。
type Layer string

// 识别指标分层常量。
const (
	// LayerBase L1 埋点层：识别链路直接记录的计数、分布与仪表值。
	LayerBase Layer = "base"
	// LayerTrend L2 趋势层：由 L1 按窗口聚合并做跨模型 / 跨规则 / 跨协议归并的比率与分位。
	LayerTrend Layer = "trend"
	// LayerQualitative L3 定性层：抽样人工评分得到的得分与比例，样本量小且依赖评审口径。
	LayerQualitative Layer = "qualitative"
)

// ThresholdSource 是判定阈值的来源标识：指标是否依赖系统参数、用户配置或统计推断。
// 注册表只声明阈值来自何处，具体取值由各域参数与快照承载，不在指标口径中固化数字常量。
type ThresholdSource string

// 判定阈值来源常量。
const (
	// ThresholdNone 无阈值：指标是纯观测值（计数、分布或纯统计比率）。
	ThresholdNone ThresholdSource = "none"
	// ThresholdSystemParam 系统参数阈值：取自系统级参数（如风险规则阈值、相似度阈值）。
	ThresholdSystemParam ThresholdSource = "system_param"
	// ThresholdUserConfig 用户配置阈值：取自租户或用户的显式配置项。
	ThresholdUserConfig ThresholdSource = "user_config"
	// ThresholdStatistical 统计阈值：由样本分布推断（分位、置信区间），不含固定常数。
	ThresholdStatistical ThresholdSource = "statistical"
)

// Stat 是指标的统计方式标识：决定该指标应作为计数器、仪表值、比率、分位还是评分来聚合与展示。
type Stat string

// 指标统计方式常量。
const (
	// StatCounter 计数：对事件个数累加。
	StatCounter Stat = "counter"
	// StatGauge 仪表值：某一时刻的最新取值（阈值、滞后、存量数）。
	StatGauge Stat = "gauge"
	// StatRatio 比率：两个计数的商，取值受分母约束。
	StatRatio Stat = "ratio"
	// StatQuantile 分位：由直方图桶或样本分布插值得到的分布统计量。
	StatQuantile Stat = "quantile"
	// StatScore 评分：人工或模型给出的无量纲分值。
	StatScore Stat = "score"
	// StatIndex 指数：由多个分量合成的集中度或综合指数。
	StatIndex Stat = "index"
)

// 分位点：识别指标统一用 P10 / P50 / P90 描述分布，分位点取值全局唯一。
// 直方图桶内插值、样本分位与表格展示一律引用同一组常量，避免各处重复写死 0.10 / 0.50 / 0.90。
const (
	// QuantileP10 分布低分位点。
	QuantileP10 = 0.10
	// QuantileP50 分布中位分位点。
	QuantileP50 = 0.50
	// QuantileP90 分布高分位点。
	QuantileP90 = 0.90
)

// 样本量门槛：分布型指标需足够样本才能稳定插值分位，比率 / 评分型需一定样本量才可解读，
// 计数与仪表值不依赖分布形状，无需门槛。
const (
	// sampleDistribution 分布型指标（分位）的样本门槛。
	sampleDistribution = 20
	// sampleRate 比率 / 评分 / 指数型指标的样本门槛。
	sampleRate = 30
	// sampleNone 计数与仪表值不设样本门槛。
	sampleNone = 0
)

// resolutionDurationSeconds 是 L1 识别耗时直方图的分桶边界（秒），覆盖亚毫秒到十秒量级，
// 桶边界在十分位与二点五分位处加密，保证插值出的 P95 / P99 不失真。
const resolutionDurationSeconds = "0.0005,0.001,0.0025,0.005,0.01,0.025,0.05,0.1,0.25,0.5,1,2.5,5,10"

// resolutionUnitShare 是 [0,1] 比例型分布（规则命中占比、路径模板相似度）的分桶边界，
// 步长 0.05，使占比类分位在小样本下仍可读出细粒度差异。
const resolutionUnitShare = "0,0.05,0.1,0.15,0.2,0.25,0.3,0.35,0.4,0.45,0.5,0.55,0.6,0.65,0.7,0.75,0.8,0.85,0.9,0.95,1"

// MetricSpec 描述一条识别指标的口径声明。
// 仅承载「指标是什么」的静态事实，不承载文案与当前取值：文案走 metricSpec.<key>.* 文案键，
// 取值走 L1 埋点与 L2 聚合结果。
type MetricSpec struct {
	// Key 指标键，全局唯一；取值来自枚举类 identificationMetricKey（models.IdentificationMetricKey）。
	Key models.IdentificationMetricKey
	// Layer 指标分层（L1 埋点 / L2 趋势 / L3 定性）。
	Layer Layer
	// Domains 适用识别域；空切片表示 tag / risk / api 三域通用。
	Domains []models.IdentificationDomain
	// Unit 展示单位，取值来自枚举类 metricUnit（base.Unit* 常量）。
	Unit base.Unit
	// Stat 统计方式，取值见 Stat* 常量。
	Stat Stat
	// ThresholdSource 判定阈值来源；非 ThresholdNone 时公式中允许出现阈值常量。
	ThresholdSource ThresholdSource
	// Resolution 直方图分桶边界（逗号分隔的升序边界）；仅 L1 分布指标必填。
	Resolution string
	// SampleRequirement 计算该指标所需的样本量门槛，低于门槛时指标只展示不解读。
	SampleRequirement int
	// Comparable 是否可在三个识别域之间横向比较同一指标取值。
	Comparable bool
	// Nullable 取值是否允许缺失（窗口无样本时为空而非零）。
	Nullable bool
	// Formula 纯符号表达式，说明分子分母与聚合方式；只允许变量、函数与运算符，
	// 所有记号必须在 formulaVariables 登记，自然语言说明见 metricSpec.<key>.definition。
	Formula string
}

// FormulaVariable 是符号公式中的一个变量或函数记号：Symbol 为公式中出现的原文，
// LabelKey 为本地化说明的 i18n 键（metricVar.<Symbol>）。
type FormulaVariable struct {
	// Symbol 公式中出现的记号（变量或函数名）。
	Symbol string
	// LabelKey 记号说明的 i18n 键。
	LabelKey string
}

// formulaVariables 是符号公式的变量与函数字典：公式中出现的每个记号都必须在此登记，
// 目录接口据此下发本地化说明，守卫测试据此拒绝未登记记号与中文散文。
var formulaVariables = []FormulaVariable{
	{Symbol: "E", LabelKey: "metricVar.E"},
	{Symbol: "H", LabelKey: "metricVar.H"},
	{Symbol: "M", LabelKey: "metricVar.M"},
	{Symbol: "X", LabelKey: "metricVar.X"},
	{Symbol: "K", LabelKey: "metricVar.K"},
	{Symbol: "F", LabelKey: "metricVar.F"},
	{Symbol: "FC", LabelKey: "metricVar.FC"},
	{Symbol: "FW", LabelKey: "metricVar.FW"},
	{Symbol: "Wv", LabelKey: "metricVar.Wv"},
	{Symbol: "Wm", LabelKey: "metricVar.Wm"},
	{Symbol: "A", LabelKey: "metricVar.A"},
	{Symbol: "P", LabelKey: "metricVar.P"},
	{Symbol: "RuleHits", LabelKey: "metricVar.RuleHits"},
	{Symbol: "RuleHits_i", LabelKey: "metricVar.RuleHits_i"},
	{Symbol: "MatchedRules", LabelKey: "metricVar.MatchedRules"},
	{Symbol: "EnabledRules", LabelKey: "metricVar.EnabledRules"},
	{Symbol: "Tags", LabelKey: "metricVar.Tags"},
	{Symbol: "TagsPerRecord", LabelKey: "metricVar.TagsPerRecord"},
	{Symbol: "RuleHitShare", LabelKey: "metricVar.RuleHitShare"},
	{Symbol: "Actual", LabelKey: "metricVar.Actual"},
	{Symbol: "Threshold", LabelKey: "metricVar.Threshold"},
	{Symbol: "CurrentBatch", LabelKey: "metricVar.CurrentBatch"},
	{Symbol: "SnapshotBatch", LabelKey: "metricVar.SnapshotBatch"},
	{Symbol: "Similarity", LabelKey: "metricVar.Similarity"},
	{Symbol: "Matches", LabelKey: "metricVar.Matches"},
	{Symbol: "SnapshotMetas", LabelKey: "metricVar.SnapshotMetas"},
	{Symbol: "Duration", LabelKey: "metricVar.Duration"},
	{Symbol: "Lag", LabelKey: "metricVar.Lag"},
	{Symbol: "ActiveAPIs", LabelKey: "metricVar.ActiveAPIs"},
	{Symbol: "Score", LabelKey: "metricVar.Score"},
	{Symbol: "Judged", LabelKey: "metricVar.Judged"},
	{Symbol: "Conflicts", LabelKey: "metricVar.Conflicts"},
	{Symbol: "ShouldHit", LabelKey: "metricVar.ShouldHit"},
	{Symbol: "Overfit", LabelKey: "metricVar.Overfit"},
	{Symbol: "HitExcessRatio", LabelKey: "metricVar.HitExcessRatio"},
	{Symbol: "MissProximity", LabelKey: "metricVar.MissProximity"},
	{Symbol: "Σ", LabelKey: "metricVar.Sigma"},
	{Symbol: "avg", LabelKey: "metricVar.avg"},
	{Symbol: "max", LabelKey: "metricVar.max"},
	{Symbol: "quantile", LabelKey: "metricVar.quantile"},
	{Symbol: "median_by_model", LabelKey: "metricVar.median_by_model"},
	{Symbol: "median_by_rule", LabelKey: "metricVar.median_by_rule"},
	{Symbol: "median_by_protocol", LabelKey: "metricVar.median_by_protocol"},
	{Symbol: "sq", LabelKey: "metricVar.sq"},
}

// FormulaVariables 返回符号公式字典的副本，供目录接口下发本地化说明。
func FormulaVariables() []FormulaVariable {
	return append([]FormulaVariable(nil), formulaVariables...)
}

// FormulaVariableLabelKey 返回记号对应的 i18n 说明键，未登记时返回 false。
func FormulaVariableLabelKey(symbol string) (string, bool) {
	for _, variable := range formulaVariables {
		if variable.Symbol == symbol {
			return variable.LabelKey, true
		}
	}
	return "", false
}

// only 返回只含单个识别域的适用域集合，供域内特有指标声明使用。
func only(domain models.IdentificationDomain) []models.IdentificationDomain {
	return []models.IdentificationDomain{domain}
}

// 识别类指标名：与注册表 L1 条目一一对应，注册表与业务包都只引用这些常量，不写字面量。
const (
	// MetricEvaluations 受检单元识别结果计数（按 zk.outcome 拆分）。
	MetricEvaluations = "zk.identification.evaluations"
	// MetricSkips 识别跳过计数（按 zk.reason 拆分）。
	MetricSkips = "zk.identification.skips"
	// MetricFindings 识别产出量（标签数 / 事件数 / 命中 API 数）。
	MetricFindings = "zk.identification.findings"
	// MetricDuration 受检单元耗时（秒）。
	MetricDuration = "zk.identification.duration"
	// MetricRuleHits 规则命中量（按规则标识与名称拆分）。
	MetricRuleHits = "zk.identification.rule_hits"
	// MetricFeedback 反馈量（按判定拆分）。
	MetricFeedback = "zk.identification.feedback"
	// MetricTagRuleHitShare 标签域规则命中占比（命中规则数 / 组内规则数）。
	MetricTagRuleHitShare = "zk.identification.tag.rule_hit_share"
	// MetricTagTagsPerRecord 标签域单条记录的标签数分布。
	MetricTagTagsPerRecord = "zk.identification.tag.tags_per_record"
	// MetricRiskHitExcessRatio 风险域命中超出阈值的相对余量分布。
	MetricRiskHitExcessRatio = "zk.identification.risk.hit_excess_ratio"
	// MetricRiskMissProximity 风险域未命中的阈值贴近度分布。
	MetricRiskMissProximity = "zk.identification.risk.miss_proximity"
	// MetricRiskRuleThreshold 风险规则当前阈值（供阈值变更追溯）。
	MetricRiskRuleThreshold = "zk.identification.risk.rule_threshold"
	// MetricAPISimilarity API 命中记录的路径模板相似度分布。
	MetricAPISimilarity = "zk.identification.api.similarity"
	// MetricAPISimilarityThreshold API 匹配器当前相似度阈值。
	MetricAPISimilarityThreshold = "zk.identification.api.similarity_threshold"
	// MetricAPIMatches API 命中量（按 zk.api.id 拆分）。
	MetricAPIMatches = "zk.identification.api.matches"
	// MetricAPILag API 快照滞后批次。
	MetricAPILag = "zk.identification.api.lag"
	// MetricAPISnapshotMetaCount 快照覆盖的 API 元信息数量。
	MetricAPISnapshotMetaCount = "zk.identification.api.snapshot_meta_count"
)

// L2 趋势指标键：由 L1 埋点按窗口聚合出的趋势口径（含跨模型 / 跨规则 / 跨协议的归并），
// 注册表条目与聚合服务共用同一组常量，保证「登记口径」与「聚合落库」指向同一个键。
const (
	// MetricTrendHitRate 命中率 H / E。
	MetricTrendHitRate = "zk.identification.trend.hit_rate"
	// MetricTrendErrorRate 错误率 X / E。
	MetricTrendErrorRate = "zk.identification.trend.error_rate"
	// MetricTrendDurationMs 受检单元耗时分位（毫秒，主值取 P50）。
	MetricTrendDurationMs = "zk.identification.trend.duration_ms"
	// MetricTrendDataCompleteness 数据完整度：窗口内有评估覆盖的分钟数 / 窗口总分钟数。
	MetricTrendDataCompleteness = "zk.identification.trend.data_completeness"
	// MetricTrendFeedbackVolume 反馈量 FC + FW。
	MetricTrendFeedbackVolume = "zk.identification.trend.feedback_volume"
	// MetricTrendFeedbackToHit 反馈覆盖率 (FC + FW) / H。
	MetricTrendFeedbackToHit = "zk.identification.trend.feedback_to_hit"
	// MetricTrendFeedbackAgreement 反馈一致率 FC / (FC + FW)。
	MetricTrendFeedbackAgreement = "zk.identification.trend.feedback_agreement"

	// MetricTrendTagRuleHitShare 标签域规则命中占比（模型层内分位，跨模型取中位）。
	MetricTrendTagRuleHitShare = "zk.identification.trend.tag_rule_hit_share"
	// MetricTrendTagTagsPerRecord 标签域单条记录的标签数（模型层内分位，跨模型取中位）。
	MetricTrendTagTagsPerRecord = "zk.identification.trend.tag_tags_per_record"
	// MetricTrendTagRuleFindingHHI 标签域产出的规则集中度（HHI）。
	MetricTrendTagRuleFindingHHI = "zk.identification.trend.tag_rule_finding_hhi"
	// MetricTrendTagTop1RuleShare 标签域产出最高的单个规则占比。
	MetricTrendTagTop1RuleShare = "zk.identification.trend.tag_top1_rule_share"
	// MetricTrendTagRuleActiveRate 标签域启用规则中窗口内有产出的比例。
	MetricTrendTagRuleActiveRate = "zk.identification.trend.tag_rule_active_rate"
	// MetricTrendTagSilentRuleCount 标签域窗口内无产出的启用规则数。
	MetricTrendTagSilentRuleCount = "zk.identification.trend.tag_silent_rule_count"

	// MetricTrendRiskConditionHitRate 风险域条件命中率 H / E。
	MetricTrendRiskConditionHitRate = "zk.identification.trend.risk_condition_hit_rate"
	// MetricTrendRiskHitExcessRatio 风险域命中相对阈值的余量分布（规则层内分位）。
	MetricTrendRiskHitExcessRatio = "zk.identification.trend.risk_hit_excess_ratio"
	// MetricTrendRiskMissProximity 风险域未命中的阈值贴近度（规则层内 P90）。
	MetricTrendRiskMissProximity = "zk.identification.trend.risk_miss_proximity"
	// MetricTrendRiskEventsPerHitCondition 风险域每命中条件产出的事件数 F / H。
	MetricTrendRiskEventsPerHitCondition = "zk.identification.trend.risk_events_per_hit_condition"
	// MetricTrendRiskRuleFindingHHI 风险域产出的规则集中度（HHI）。
	MetricTrendRiskRuleFindingHHI = "zk.identification.trend.risk_rule_finding_hhi"
	// MetricTrendRiskTop1RuleShare 风险域产出最高的单个规则占比。
	MetricTrendRiskTop1RuleShare = "zk.identification.trend.risk_top1_rule_share"
	// MetricTrendRiskRuleActiveRate 风险域启用规则中窗口内有产出的比例。
	MetricTrendRiskRuleActiveRate = "zk.identification.trend.risk_rule_active_rate"
	// MetricTrendRiskSilentRuleCount 风险域窗口内无产出的启用规则数。
	MetricTrendRiskSilentRuleCount = "zk.identification.trend.risk_silent_rule_count"
	// MetricTrendRiskSkipRate 风险域跳过率 K / (E + K)。
	MetricTrendRiskSkipRate = "zk.identification.trend.risk_skip_rate"

	// MetricTrendAPIHitRate API 域命中率 H / E。
	MetricTrendAPIHitRate = "zk.identification.trend.api_hit_rate"
	// MetricTrendAPIMissRate API 域漏判率 M / E。
	MetricTrendAPIMissRate = "zk.identification.trend.api_miss_rate"
	// MetricTrendAPISimilarity API 命中记录的路径模板相似度（协议层内分位）。
	MetricTrendAPISimilarity = "zk.identification.trend.api_similarity"
	// MetricTrendAPIActiveRate API 元信息中有命中的比例。
	MetricTrendAPIActiveRate = "zk.identification.trend.api_active_rate"
	// MetricTrendAPILagAvg API 快照滞后批次的平均值。
	MetricTrendAPILagAvg = "zk.identification.trend.api_lag_avg"
	// MetricTrendAPILagMax API 快照滞后批次的最大值。
	MetricTrendAPILagMax = "zk.identification.trend.api_lag_max"
	// MetricTrendAPISkipRateByReason API 域按跳过原因拆分的跳过率。
	MetricTrendAPISkipRateByReason = "zk.identification.trend.api_skip_rate_by_reason"
)

// L3 定性指标键：LLM as judge 抽样评审产出的 11 个定性指标。注册表条目与判定服务共用同一组
// 常量，保证「登记口径」与「判定落库」指向同一个键，且键字面量只在此处出现一次。
const (
	// MetricJudgeTagCorrectScore 抽样标签的正确性得分均值。
	MetricJudgeTagCorrectScore = "zk.identification.judge.tag_correct_score"
	// MetricJudgeTagRuleIntentScore 抽样标签规则的意图吻合度得分均值。
	MetricJudgeTagRuleIntentScore = "zk.identification.judge.tag_rule_intent_score"
	// MetricJudgeTagConflictRate 抽样标签对中语义重叠 / 冲突的比例。
	MetricJudgeTagConflictRate = "zk.identification.judge.tag_conflict_rate"
	// MetricJudgeTagMissCandidateRate 抽样无标签记录中被判为漏判候选的比例。
	MetricJudgeTagMissCandidateRate = "zk.identification.judge.tag_miss_candidate_rate"

	// MetricJudgeRiskEventCorrectScore 抽样标签事件正确性得分均值。
	MetricJudgeRiskEventCorrectScore = "zk.identification.judge.risk_event_correct_score"
	// MetricJudgeRiskThresholdFitScore 抽样标签事件规则阈值合理性得分均值。
	MetricJudgeRiskThresholdFitScore = "zk.identification.judge.risk_threshold_fit_score"
	// MetricJudgeRiskMissCandidateRate 抽样近阈值未命中条件中被判为漏判候选的比例。
	MetricJudgeRiskMissCandidateRate = "zk.identification.judge.risk_miss_candidate_rate"

	// MetricJudgeAPIAssignmentScore 抽样已归属记录的 API 归属正确性得分均值。
	MetricJudgeAPIAssignmentScore = "zk.identification.judge.api_assignment_score"
	// MetricJudgeAPIMetaQualityScore 抽样 API 元信息质量得分均值。
	MetricJudgeAPIMetaQualityScore = "zk.identification.judge.api_meta_quality_score"
	// MetricJudgeAPITemplateOverfitRate 抽样 API 元信息被判为模板过拟合的比例。
	MetricJudgeAPITemplateOverfitRate = "zk.identification.judge.api_template_overfit_rate"
	// MetricJudgeAPIMissCandidateRate 抽样未归属记录中被判为漏判候选的比例。
	MetricJudgeAPIMissCandidateRate = "zk.identification.judge.api_miss_candidate_rate"
)

// metricSpecs 是识别指标注册表，按 L1 / L2 / L3 分组、组内按域排列。
// 声明顺序即接口返回顺序；新增指标必须在此登记并补齐双语文案，否则守卫测试失败。
var metricSpecs = []MetricSpec{
	// ========== 通用 L1 埋点（tag / risk / api 三域通用） ==========
	{
		Key:               MetricEvaluations,
		Layer:             LayerBase,
		Unit:              base.UnitCount,
		Stat:              StatCounter,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          false,
		Formula:           "H + M + X",
	},
	{
		Key:               MetricSkips,
		Layer:             LayerBase,
		Unit:              base.UnitCount,
		Stat:              StatCounter,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          false,
		Formula:           "K",
	},
	{
		Key:               MetricFindings,
		Layer:             LayerBase,
		Unit:              base.UnitItem,
		Stat:              StatCounter,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          false,
		Formula:           "F",
	},
	{
		Key:               MetricDuration,
		Layer:             LayerBase,
		Unit:              base.UnitSecond,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdNone,
		Resolution:        resolutionDurationSeconds,
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "Σ Duration",
	},
	{
		Key:               MetricRuleHits,
		Layer:             LayerBase,
		Unit:              base.UnitCount,
		Stat:              StatCounter,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          false,
		Formula:           "Σ RuleHits",
	},
	{
		Key:               MetricFeedback,
		Layer:             LayerBase,
		Unit:              base.UnitItem,
		Stat:              StatCounter,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          false,
		Formula:           "FC + FW",
	},

	// ========== 标签域 L1 埋点 ==========
	{
		Key:               MetricTagRuleHitShare,
		Layer:             LayerBase,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitRatio,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdNone,
		Resolution:        resolutionUnitShare,
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "MatchedRules / EnabledRules",
	},
	{
		Key:               MetricTagTagsPerRecord,
		Layer:             LayerBase,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitPiece,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdNone,
		Resolution:        "1,2,3,5,10,20,50",
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "Tags",
	},

	// ========== 风险域 L1 埋点 ==========
	{
		Key:               MetricRiskHitExcessRatio,
		Layer:             LayerBase,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitRatio,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdSystemParam,
		Resolution:        "1,1.05,1.1,1.2,1.3,1.5,2,3,5,10",
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "(Actual - Threshold) / Threshold",
	},
	{
		Key:               MetricRiskMissProximity,
		Layer:             LayerBase,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitRatio,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdSystemParam,
		Resolution:        "0,0.1,0.2,0.3,0.4,0.5,0.6,0.7,0.8,0.9,1",
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "Actual / Threshold",
	},
	{
		Key:               MetricRiskRuleThreshold,
		Layer:             LayerBase,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitScore,
		Stat:              StatGauge,
		ThresholdSource:   ThresholdSystemParam,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          true,
		Formula:           "Threshold",
	},

	// ========== API 域 L1 埋点 ==========
	{
		Key:               MetricAPISimilarity,
		Layer:             LayerBase,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitRatio,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdSystemParam,
		Resolution:        resolutionUnitShare,
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "Similarity",
	},
	{
		Key:               MetricAPISimilarityThreshold,
		Layer:             LayerBase,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitRatio,
		Stat:              StatGauge,
		ThresholdSource:   ThresholdSystemParam,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          true,
		Formula:           "Threshold",
	},
	{
		Key:               MetricAPIMatches,
		Layer:             LayerBase,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitCount,
		Stat:              StatCounter,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          false,
		Formula:           "Σ Matches",
	},
	{
		Key:               MetricAPILag,
		Layer:             LayerBase,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitBatch,
		Stat:              StatGauge,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          true,
		Formula:           "CurrentBatch - SnapshotBatch",
	},
	{
		Key:               MetricAPISnapshotMetaCount,
		Layer:             LayerBase,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitPiece,
		Stat:              StatGauge,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          true,
		Formula:           "SnapshotMetas",
	},

	// ========== 通用 L2 趋势（三域同口径，可横向比较） ==========
	{
		Key:               MetricTrendHitRate,
		Layer:             LayerTrend,
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        true,
		Nullable:          true,
		Formula:           "H / E",
	},
	{
		Key:               MetricTrendErrorRate,
		Layer:             LayerTrend,
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        true,
		Nullable:          true,
		Formula:           "X / E",
	},
	{
		Key:               MetricTrendDurationMs,
		Layer:             LayerTrend,
		Unit:              base.UnitMillisecond,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleDistribution,
		Comparable:        true,
		Nullable:          true,
		Formula:           "quantile(Duration)",
	},
	{
		Key:               MetricTrendDataCompleteness,
		Layer:             LayerTrend,
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        true,
		Nullable:          true,
		Formula:           "Wv / Wm",
	},
	{
		Key:               MetricTrendFeedbackVolume,
		Layer:             LayerTrend,
		Unit:              base.UnitItem,
		Stat:              StatCounter,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        true,
		Nullable:          true,
		Formula:           "FC + FW",
	},
	{
		Key:               MetricTrendFeedbackToHit,
		Layer:             LayerTrend,
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        true,
		Nullable:          true,
		Formula:           "(FC + FW) / H",
	},
	{
		Key:               MetricTrendFeedbackAgreement,
		Layer:             LayerTrend,
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        true,
		Nullable:          true,
		Formula:           "FC / (FC + FW)",
	},

	// ========== 标签域 L2 趋势 ==========
	{
		Key:               MetricTrendTagRuleHitShare,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitRatio,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "median_by_model(quantile(RuleHitShare))",
	},
	{
		Key:               MetricTrendTagTagsPerRecord,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitPiece,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "median_by_model(quantile(TagsPerRecord))",
	},
	{
		Key:               MetricTrendTagRuleFindingHHI,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitRatio,
		Stat:              StatIndex,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "Σ(sq(RuleHits_i / Σ RuleHits))",
	},
	{
		Key:               MetricTrendTagTop1RuleShare,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "max(RuleHits_i) / Σ RuleHits",
	},
	{
		Key:               MetricTrendTagRuleActiveRate,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "A / P",
	},
	{
		Key:               MetricTrendTagSilentRuleCount,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitPiece,
		Stat:              StatGauge,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          true,
		Formula:           "P - A",
	},

	// ========== 风险域 L2 趋势 ==========
	{
		Key:               MetricTrendRiskConditionHitRate,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "H / E",
	},
	{
		Key:               MetricTrendRiskHitExcessRatio,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitRatio,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "median_by_rule(quantile(HitExcessRatio))",
	},
	{
		Key:               MetricTrendRiskMissProximity,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitRatio,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "median_by_rule(quantile(MissProximity))",
	},
	{
		Key:               MetricTrendRiskEventsPerHitCondition,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitPiece,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "F / H",
	},
	{
		Key:               MetricTrendRiskRuleFindingHHI,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitRatio,
		Stat:              StatIndex,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "Σ(sq(RuleHits_i / Σ RuleHits))",
	},
	{
		Key:               MetricTrendRiskTop1RuleShare,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "max(RuleHits_i) / Σ RuleHits",
	},
	{
		Key:               MetricTrendRiskRuleActiveRate,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "A / P",
	},
	{
		Key:               MetricTrendRiskSilentRuleCount,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitPiece,
		Stat:              StatGauge,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          true,
		Formula:           "P - A",
	},
	{
		Key:               MetricTrendRiskSkipRate,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "K / (E + K)",
	},

	// ========== API 域 L2 趋势 ==========
	{
		Key:               MetricTrendAPIHitRate,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "H / E",
	},
	{
		Key:               MetricTrendAPIMissRate,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "M / E",
	},
	{
		Key:               MetricTrendAPISimilarity,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitRatio,
		Stat:              StatQuantile,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleDistribution,
		Comparable:        false,
		Nullable:          true,
		Formula:           "median_by_protocol(quantile(Similarity))",
	},
	{
		Key:               MetricTrendAPIActiveRate,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "ActiveAPIs / SnapshotMetas",
	},
	{
		Key:               MetricTrendAPILagAvg,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitBatch,
		Stat:              StatGauge,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          true,
		Formula:           "avg(Lag)",
	},
	{
		Key:               MetricTrendAPILagMax,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitBatch,
		Stat:              StatGauge,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleNone,
		Comparable:        false,
		Nullable:          true,
		Formula:           "max(Lag)",
	},
	{
		Key:               MetricTrendAPISkipRateByReason,
		Layer:             LayerTrend,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdNone,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "K / (E + K)",
	},

	// ========== 标签域 L3 定性评估 ==========
	{
		Key:               MetricJudgeTagCorrectScore,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitScore,
		Stat:              StatScore,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "avg(Score)",
	},
	{
		Key:               MetricJudgeTagRuleIntentScore,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitScore,
		Stat:              StatScore,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "avg(Score)",
	},
	{
		Key:               MetricJudgeTagConflictRate,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "Conflicts / Judged",
	},
	{
		Key:               MetricJudgeTagMissCandidateRate,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainTag),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "ShouldHit / Judged",
	},

	// ========== 风险域 L3 定性评估 ==========
	{
		Key:               MetricJudgeRiskEventCorrectScore,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitScore,
		Stat:              StatScore,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "avg(Score)",
	},
	{
		Key:               MetricJudgeRiskThresholdFitScore,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitScore,
		Stat:              StatScore,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "avg(Score)",
	},
	{
		Key:               MetricJudgeRiskMissCandidateRate,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainRisk),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "ShouldHit / Judged",
	},

	// ========== API 域 L3 定性评估 ==========
	{
		Key:               MetricJudgeAPIAssignmentScore,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitScore,
		Stat:              StatScore,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "avg(Score)",
	},
	{
		Key:               MetricJudgeAPIMetaQualityScore,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitScore,
		Stat:              StatScore,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "avg(Score)",
	},
	{
		Key:               MetricJudgeAPITemplateOverfitRate,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "Overfit / Judged",
	},
	{
		Key:               MetricJudgeAPIMissCandidateRate,
		Layer:             LayerQualitative,
		Domains:           only(models.IdentificationDomainAPI),
		Unit:              base.UnitRatio,
		Stat:              StatRatio,
		ThresholdSource:   ThresholdStatistical,
		SampleRequirement: sampleRate,
		Comparable:        false,
		Nullable:          true,
		Formula:           "ShouldHit / Judged",
	},
}

// cloneSpec 复制一条注册条目，连带复制其 Domains 切片，
// 使调用方改动返回值不会回写到注册表内部状态。
func cloneSpec(spec MetricSpec) MetricSpec {
	if len(spec.Domains) > 0 {
		spec.Domains = append([]models.IdentificationDomain(nil), spec.Domains...)
	}
	return spec
}

// 按层聚合的指标键：由注册表条目派生，供各层服务遍历本层指标，不必各自维护键清单。
// 派生而非手工枚举，保证分组与注册表严格同集、同序，不会因新增指标而漂移。
var (
	// MetricKeysBase 是 L1 埋点层的全部指标键。
	MetricKeysBase = metricKeysOfLayer(LayerBase)
	// MetricKeysTrend 是 L2 趋势层的全部指标键。
	MetricKeysTrend = metricKeysOfLayer(LayerTrend)
	// MetricKeysQualitative 是 L3 定性层的全部指标键。
	MetricKeysQualitative = metricKeysOfLayer(LayerQualitative)
)

// metricKeysOfLayer 按声明顺序收集指定分层的指标键。
func metricKeysOfLayer(layer Layer) []models.IdentificationMetricKey {
	keys := make([]models.IdentificationMetricKey, 0, len(metricSpecs))
	for _, spec := range metricSpecs {
		if spec.Layer == layer {
			keys = append(keys, spec.Key)
		}
	}
	return keys
}

// Specs 返回注册表全部指标条目的副本，顺序与声明顺序一致（L1 → L2 → L3）。
func Specs() []MetricSpec {
	out := make([]MetricSpec, 0, len(metricSpecs))
	for _, spec := range metricSpecs {
		out = append(out, cloneSpec(spec))
	}
	return out
}

// SpecFor 按指标键查找注册条目；未登记时首个返回值为零值、第二个返回 false。
func SpecFor(key string) (MetricSpec, bool) {
	for _, spec := range metricSpecs {
		if spec.Key == models.IdentificationMetricKey(key) {
			return cloneSpec(spec), true
		}
	}
	return MetricSpec{}, false
}

// SpecsByDomain 返回适用于指定识别域的指标条目；domain 为空表示不按域过滤，返回全部。
// Domains 为空的条目三个域通用，任何非空域查询都会包含它们。
func SpecsByDomain(domain models.IdentificationDomain) []MetricSpec {
	if domain == "" {
		return Specs()
	}
	out := make([]MetricSpec, 0, len(metricSpecs))
	for _, spec := range metricSpecs {
		if !spec.appliesTo(domain) {
			continue
		}
		out = append(out, cloneSpec(spec))
	}
	return out
}

// appliesTo 判断条目是否适用于指定识别域：通用条目不设域限制，域内条目按 Domains 名单匹配。
func (s MetricSpec) appliesTo(domain models.IdentificationDomain) bool {
	if len(s.Domains) == 0 {
		return true
	}
	for _, candidate := range s.Domains {
		if candidate == domain {
			return true
		}
	}
	return false
}

// TitleKey 返回指标展示名的 i18n 文案键，形如 metricSpec.<key>.title。
func TitleKey(key string) string {
	return "metricSpec." + key + ".title"
}

// DefinitionKey 返回指标定义的 i18n 文案键，形如 metricSpec.<key>.definition。
func DefinitionKey(key string) string {
	return "metricSpec." + key + ".definition"
}
