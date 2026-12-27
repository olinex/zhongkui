// 本文件实现 L3「LLM as judge」定性指标：按窗口从 raw 库抽样识别产物、从 core 库抽样规则配置，
// 把样本交给对话模型按统一口径打分或判定，再把结果收敛为与 L2 同表的窗口快照
// （identification_metric_rollups，layer=qualitative）。
//
// 与 L2 的差异只在「值从哪来」：L2 由 L1 埋点计数聚合，L3 由模型对样本的定性判定聚合。
// 指标键与口径以 internal/domain/metrics 注册表为唯一来源，本文件直接引用其键常量。
// 抽样、检索、模型调用任一环节失败只降级为单指标 unavailable 快照，绝不影响识别主链路。
// 判定成本与读数口径（抽样条数、批大小、上下文上限与可解读样本门槛）由调度任务的载荷
// 经 JudgeParams 静态传入，本包不持有任何缺省值，保证同一窗口的重算结果可复现。
package feedbackloop

import (
	// 标准库
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	// 第三方
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// JudgeParams 是单次定性判定的运行口径，由调用方从任务载荷解析后传入。
// 全部取值必须为正整数，缺省值与取值范围由任务载荷的 default / binding 标签声明。
type JudgeParams struct {
	// SampleSize 单指标单租户的主样本抽样条数（有标签请求 / 无标签请求 / 事件 / API 归属）。
	SampleSize int
	// BatchSize 单次模型调用的样本条数上限：一次 Generate 最多判定这么多条样本。
	BatchSize int
	// MinSamples 指标可解读的最小有效样本量：低于该值时快照状态为 insufficient_data。
	MinSamples int
	// MaxTenants 单次任务最多抽样的租户数：按窗口内 L1 受检量降序取前若干，控制模型调用成本。
	MaxTenants int
	// ContextSampleSize 规则 / 标签对 / API 元信息等上下文型样本集的抽样条数。
	ContextSampleSize int
	// RuleContextLimit 漏判候选提示词里附带的启用标签规则最大条数。
	RuleContextLimit int
	// APIContextLimit 漏判候选提示词里附带的 API 元信息最大条数。
	APIContextLimit int
	// RegoLimit 规则源码进提示词时的截断长度：完整 Rego 过长且对判定意图帮助有限。
	RegoLimit int
	// TagRulesLimit 标签来源 JSON 进提示词时的截断长度。
	TagRulesLimit int
	// HitLimit 单条事件命中明细进提示词时的最大条数。
	HitLimit int
}

// judgePromptVersion 是定性判定提示词版本：写入快照 detail，便于判定口径变更后追溯历史分数。
const judgePromptVersion = "identification-judge-v1"

// 判定字面量：模型的 verdict 只能落在这组取值内，未知取值一律归一为 uncertain（不计入比率分母）。
const (
	// judgeVerdictShouldHit 应当命中：用于漏判候选判定。
	judgeVerdictShouldHit = "should_hit"
	// judgeVerdictShouldNotHit 不应当命中：用于漏判候选判定。
	judgeVerdictShouldNotHit = "should_not_hit"
	// judgeVerdictUncertain 无法判定：不计入比率分母，评分指标同样不采信该样本的分值。
	judgeVerdictUncertain = "uncertain"
	// judgeVerdictOverfit 过拟合：路径模板把具体值当成固定片段。
	judgeVerdictOverfit = "overfit"
	// judgeVerdictNotOverfit 未过拟合。
	judgeVerdictNotOverfit = "not_overfit"
	// judgeVerdictCorrect 判定正确。
	judgeVerdictCorrect = "correct"
	// judgeVerdictIncorrect 判定不正确。
	judgeVerdictIncorrect = "incorrect"
	// judgeVerdictConflict 标签语义重叠 / 冲突。
	judgeVerdictConflict = "conflict"
	// judgeVerdictNoConflict 标签语义不冲突。
	judgeVerdictNoConflict = "no_conflict"
)

// judgeVerdictSpace 是合法判定字面量集合。
var judgeVerdictSpace = map[string]struct{}{
	judgeVerdictShouldHit:    {},
	judgeVerdictShouldNotHit: {},
	judgeVerdictUncertain:    {},
	judgeVerdictOverfit:      {},
	judgeVerdictNotOverfit:   {},
	judgeVerdictCorrect:      {},
	judgeVerdictIncorrect:    {},
	judgeVerdictConflict:     {},
	judgeVerdictNoConflict:   {},
}

// judgeSystemPrompt 是全部定性判定的系统提示：只要求 JSON 数组输出，字段与取值由用户提示逐批说明。
const judgeSystemPrompt = `你是资深的安全识别效果评审员。你只依据给定样本做质量判定，不臆造样本外的事实。
判定结果必须且只能是 JSON 数组，不要输出任何解释性文字、标题或 Markdown 代码围栏。
数组元素形如 {"id":"<样本id>","score":0-100,"verdict":"<判定>","reason":"<不超过50字的理由>"}：
- id 必须原样回填输入样本的 id；
- score 为 0 到 100 的整数，越大表示质量越好；
- verdict 必须取自本批样本允许的取值；
- reason 只陈述判断依据，不重复样本内容。`

// 各样本集的判定口径说明，直接拼进用户提示词。
const (
	// judgeTagCorrectInstruction 有标签样本的正确性评分口径。
	judgeTagCorrectInstruction = `判定下列 HTTP 请求记录上已命中的标签是否正确：结合请求方法、主机、路径、响应状态码与标签名，
判断标签语义是否与该请求的实际行为吻合（例如正常登录被标为暴力破解即为不正确）。
verdict 取 correct 或 incorrect；score 为该记录标签正确性的得分（100 表示完全吻合）。`
	// judgeTagMissInstruction 无标签样本的漏判候选判定口径。
	judgeTagMissInstruction = `下列 HTTP 请求记录当前没有任何标签。结合请求本身与该租户启用的标签规则（名称与描述），
判断这条请求是否本应被某个规则命中（存在明确的漏判）。
verdict 取 should_hit、should_not_hit 或 uncertain；score 表示「应当被命中」的把握程度（100 表示确定漏判）。`
	// judgeTagRuleIntentInstruction 标签规则意图评分口径。
	judgeTagRuleIntentInstruction = `判定下列标签识别规则的意图质量：结合规则名称、描述与 Rego 源码，
判断规则意图是否清晰、是否可由源码正确实现、是否与描述一致。
verdict 取 correct 或 incorrect（意图与实现一致为 correct）；score 为该规则意图质量的得分。`
	// judgeTagConflictInstruction 标签对冲突判定口径。
	judgeTagConflictInstruction = `判断下列标签对在语义上是否重叠或冲突：若同一请求同时命中这两个标签会造成语义矛盾、
含义重复或重复计量，则视为冲突。
verdict 取 conflict 或 no_conflict；score 表示冲突程度（100 表示严重冲突）。`
	// judgeRiskEventInstruction 标签事件正确性评分口径。
	judgeRiskEventInstruction = `判定下列标签事件是否正确：结合规则名与命中明细（条件名、模型、维度、取值、命中次数、阈值、窗口），
判断事件是否真实成立、量级与阈值是否自洽（例如命中次数远低于阈值却产出事件即为不正确）。
verdict 取 correct 或 incorrect；score 为事件正确性的得分。`
	// judgeRiskThresholdInstruction 标签事件规则阈值合理性评分口径。
	judgeRiskThresholdInstruction = `判定下列标签事件规则的阈值与窗口是否合理：结合规则描述、各条件的阈值、窗口与窗口内事件数，
判断阈值是否过松（噪声告警）或过紧（明显漏报）。
verdict 取 correct 或 incorrect；score 为阈值合理性的得分。`
	// judgeRiskMissInstruction 近阈值未命中条件的漏判候选判定口径。
	judgeRiskMissInstruction = `下列标签事件条件在当前窗口内已有流量命中，但命中次数未达到阈值。
结合规则名、条件表达式、模型 / 维度 / 取值、窗口、阈值与实际最大命中次数，判断该条件是否本应触发（阈值过紧、窗口过短或表达式过窄导致的漏判）。
verdict 取 should_hit、should_not_hit 或 uncertain；score 表示「应当触发」的把握程度（100 表示确定漏判）。`
	// judgeAPIAssignmentInstruction 已归属记录的 API 归属评分口径。
	judgeAPIAssignmentInstruction = `判定下列已归属 API 的请求记录的归属是否正确：结合方法、主机、路径与命中的 API 路径模板，
判断模板是否恰当（过宽、过窄或路径语义不符均视为不正确）。
verdict 取 correct 或 incorrect；score 为归属正确性的得分。`
	// judgeAPIMissInstruction 未归属记录的漏判候选判定口径。
	judgeAPIMissInstruction = `下列请求记录尚未识别出所属 API。结合该租户已有的 API 元信息（方法 + 路径模板），
判断这条请求是否本应归属于其中某个 API（存在明确的漏判）。
verdict 取 should_hit、should_not_hit 或 uncertain；score 表示「应当被识别」的把握程度。`
	// judgeAPIMetaInstruction API 元信息质量与模板过拟合的判定口径。
	judgeAPIMetaInstruction = `判定下列 API 元信息（方法、路径模板、协议、命中次数、状态码集合）的质量：
1) 路径模板是否稳定、是否剔除了易变值（对象 ID、时间戳、随机串），能否代表一类真实 API；
2) 路径模板是否过拟合单条具体请求（把具体值当作模板的固定片段）。
verdict 取 overfit 或 not_overfit；score 为元信息质量的得分（100 表示模板稳定且代表性强）。`
)

// raw 库抽样谓词：全部作为常量拼进 SQL，避免把调用方输入当 SQL 片段。
const (
	// judgePredicateWithTags 有标签样本：标签数组非空。
	judgePredicateWithTags = "length(tags) > 0"
	// judgePredicateWithoutTags 无标签样本：标签数组为空（漏判候选）。
	judgePredicateWithoutTags = "length(tags) = 0"
	// judgePredicateWithAPI 已归属 API 的样本。
	judgePredicateWithAPI = "api != ''"
	// judgePredicateWithoutAPI 未归属 API 的样本（漏判候选）。
	judgePredicateWithoutAPI = "api = ''"
)

// JudgeChat 是定性判定所需的最小对话模型接口，便于单测注入假实现。
type JudgeChat interface {
	// Generate 以给定消息与选项调用对话模型，返回模型回复。
	Generate(ctx context.Context, messages []*schema.Message, opts ...model.Option) (*schema.Message, error)
}

// ChatProvider 惰性提供对话模型：每次任务执行取当前可用客户端，运行时重建后仍取最新实例。
// 返回错误表示当前没有可用模型，调用方据此把相关指标落为 unavailable。
type ChatProvider func() (JudgeChat, error)

// JudgeService 是 L3 定性判定服务：抽样 -> 模型判定 -> 收敛为定性窗口快照。
// 单个租户、单个指标失败只降级为 unavailable 快照，不影响其余租户与域。
type JudgeService struct {
	// core core 库连接，用于抽样规则配置、事件记录与读写窗口快照。
	core *database.DB
	// raw raw 库连接，用于抽样 HTTP 请求明细与 API 元信息。
	raw *database.DB
	// logger 记录抽样 / 判定失败告警，可为 nil。
	logger *logging.Logger
	// chat 惰性提供对话模型，可为 nil（此时全部指标落 unavailable）。
	chat ChatProvider
	// now 当前时间来源，测试可替换。
	now func() time.Time
	// modelLabel 是判定所用对话模型的展示标识，写入快照 detail 供追溯；空串表示未知。
	modelLabel string
}

// NewJudgeService 创建 L3 定性判定服务；core 与 raw 均为必填，任一缺失时 Judge 返回错误。
func NewJudgeService(core, raw *database.DB, logger *logging.Logger, chat ChatProvider) *JudgeService {
	return &JudgeService{core: core, raw: raw, logger: logger, chat: chat, now: time.Now}
}

// SetModelLabel 设置定性判定所用对话模型的展示标识，写入快照 detail 供追溯。
func (s *JudgeService) SetModelLabel(label string) {
	if s == nil {
		return
	}
	s.modelLabel = label
}

// Judge 对窗口 [from, to) 的识别产物与规则配置做定性抽样判定，生成或更新定性窗口快照。
//
// 租户清单取自窗口内 L1 受检量（最多 params.MaxTenants 个，平台级空租户同样是一个租户）；
// 抽样与判定口径全部由调用方的任务载荷经 params 传入，本包不持有缺省值。
// 单个租户内的抽样、检索或模型调用失败只把该指标降级为 unavailable 并告警，继续处理其余指标。
// 返回值为窗口内全部定性快照的库内权威记录（含主键），按租户、域与指标键排序。
func (s *JudgeService) Judge(ctx context.Context, from, to time.Time,
	params JudgeParams) ([]*core.IdentificationMetricRollup, error) {
	if s == nil || s.core == nil {
		return nil, errors.New("feedbackloop: judge service has no core database")
	}
	if s.raw == nil {
		return nil, errors.New("feedbackloop: judge service has no raw database")
	}
	if !to.After(from) {
		return nil, errors.Newf("feedbackloop: invalid judge window %s ~ %s",
			from.Format(time.RFC3339), to.Format(time.RFC3339))
	}
	windowStart, windowEnd := from.UTC(), to.UTC()

	tenants, err := s.tenants(ctx, windowStart, windowEnd, params.MaxTenants)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if len(tenants) == 0 {
		return nil, nil
	}

	generatedAt := s.currentTime()
	chat, chatErr := s.resolveChat()
	if chatErr != nil {
		s.warnf(ctx, "feedbackloop judge: chat provider is unavailable, all qualitative metrics degrade: %v", chatErr)
	}

	rows := make([]*core.IdentificationMetricRollup, 0, len(tenants)*len(metrics.MetricKeysQualitative))
	for _, tenant := range tenants {
		rows = append(rows, s.judgeTenant(ctx, chat, chatErr, tenant, windowStart, windowEnd, generatedAt, params)...)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	if err := upsertRollups(ctx, s.core, rows); err != nil {
		return nil, errors.WithStack(err)
	}
	return s.reload(ctx, windowStart, windowEnd)
}

// currentTime 返回服务当前时间，now 未注入时回落标准库。
func (s *JudgeService) currentTime() time.Time {
	if s.now == nil {
		return time.Now().UTC()
	}
	return s.now().UTC()
}

// resolveChat 取当前对话模型：未配置、取用失败或返回空实现均视为不可用。
func (s *JudgeService) resolveChat() (JudgeChat, error) {
	if s.chat == nil {
		return nil, errors.New("feedbackloop: judge chat provider is not configured")
	}
	chat, err := s.chat()
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if chat == nil {
		return nil, errors.New("feedbackloop: judge chat provider returned no client")
	}
	return chat, nil
}

// warnf 在 logger 可用时输出告警，服务允许以 nil logger 运行。
func (s *JudgeService) warnf(ctx context.Context, format string, args ...any) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.Ctx(ctx).Warnf(format, args...)
}

// reload 回读窗口内的全部定性快照：upsert 的冲突分支不会带回主键，故以库内记录作为返回值。
func (s *JudgeService) reload(ctx context.Context, from, to time.Time) ([]*core.IdentificationMetricRollup, error) {
	rows := make([]*core.IdentificationMetricRollup, 0, 64)
	err := s.core.WithContext(ctx).Table(rollupTable).
		Where("layer = ? AND window_start = ? AND window_end = ?",
			models.IdentificationMetricLayerQualitative, from, to).
		Order("tenant_name ASC, domain ASC, metric_key ASC").
		Find(&rows).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: reload qualitative metric rollups failed")
	}
	return rows, nil
}

// judgeTenantRow 是租户清单查询结果的一行。
type judgeTenantRow struct {
	// Tenant 租户名，空串表示平台级。
	Tenant string `gorm:"column:tenant"`
}

// tenants 取窗口内 L1 受检量最高的租户清单（最多 limit 个）。
// 平台级埋点的 tenant 为空串，同样作为独立租户返回。
func (s *JudgeService) tenants(ctx context.Context, from, to time.Time, limit int) ([]string, error) {
	query := fmt.Sprintf(`
SELECT tenant, sum(value) AS total
FROM %s
WHERE timestamp >= ? AND timestamp < ? AND metric_name = ?
GROUP BY tenant
ORDER BY total DESC
LIMIT %d`, base.TableOtelMetricPoints, limit)

	rows := make([]judgeTenantRow, 0, limit)
	err := s.raw.WithContext(ctx).Raw(query,
		database.ToUTCDatetime64(from, 6), database.ToUTCDatetime64(to, 6), metrics.MetricEvaluations).Scan(&rows).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: load judge tenant list failed")
	}
	tenants := make([]string, 0, len(rows))
	for _, row := range rows {
		tenants = append(tenants, row.Tenant)
	}
	return tenants, nil
}

// judgeSample 是一条待判定样本：ID 用于把模型输出对齐回样本，Fields 是喂给模型的关键字段。
type judgeSample struct {
	// ID 样本标识，同一批次内唯一；模型须原样回填。
	ID string
	// Fields 样本关键字段的单行描述。
	Fields string
}

// judgeTarget 是一个样本集支撑的指标：Verdicts 为空表示评分指标，否则为比例指标。
type judgeTarget struct {
	// MetricKey 指标键，取值必须是注册表 L3 定性层的键（metrics.MetricKeysQualitative 之一）。
	MetricKey string
	// Verdicts 视为「判定成立」的 verdict 集合；为空表示按样本 score 聚合成评分指标。
	Verdicts map[string]struct{}
}

// judgeSet 是一批同口径样本及其支撑的指标：同一批样本可同时支撑评分与比例两个指标
// （如 API 元信息同时支撑质量评分与模板过拟合率），避免重复调用模型。
type judgeSet struct {
	// Domain 样本归属的识别域。
	Domain models.IdentificationDomain
	// Instruction 判定口径说明，拼进用户提示词。
	Instruction string
	// Context 附带的上下文（启用规则、API 元信息等），可为空。
	Context string
	// Samples 本轮抽样得到的样本。
	Samples []judgeSample
	// Targets 该样本集支撑的指标。
	Targets []judgeTarget
}

// judgeFailure 是一个无法完成的指标：样本源不可用或抽样失败，直接落 unavailable 快照。
type judgeFailure struct {
	// Domain 指标归属的识别域。
	Domain models.IdentificationDomain
	// MetricKey 指标键。
	MetricKey string
	// Reason 降级原因，写入快照 detail。
	Reason string
}

// judgePlan 是单个租户在三个识别域上的待判定样本集与降级指标清单。
type judgePlan struct {
	// Tenant 归属租户，空串表示平台级。
	Tenant string
	// Sets 待判定的样本集，按 tag / risk / api 顺序排列。
	Sets []*judgeSet
	// Failures 已确定无法判定的指标。
	Failures []judgeFailure
}

// addFailure 记录一个无法抽样的指标：该指标以 unavailable 落库并写明原因。
func (p *judgePlan) addFailure(domain models.IdentificationDomain, key, reason string) {
	p.Failures = append(p.Failures, judgeFailure{Domain: domain, MetricKey: key, Reason: reason})
}

// judgeTenant 完成单个租户的抽样与判定，返回该租户全部定性快照行（含降级行）。
func (s *JudgeService) judgeTenant(ctx context.Context, chat JudgeChat, chatErr error, tenant string,
	windowStart, windowEnd, generatedAt time.Time, params JudgeParams) []*core.IdentificationMetricRollup {
	plan := &judgePlan{Tenant: tenant}
	s.collectTag(ctx, plan, windowStart, windowEnd, params)
	s.collectRisk(ctx, plan, windowStart, windowEnd, params)
	s.collectAPI(ctx, plan, windowStart, windowEnd, params)

	rows := make([]*core.IdentificationMetricRollup, 0, len(metrics.MetricKeysQualitative))
	for _, set := range plan.Sets {
		verdicts, cause := s.evaluateSet(ctx, chat, chatErr, set, params.BatchSize)
		rows = append(rows, s.judgeSetRows(tenant, set, verdicts, cause, windowStart, windowEnd, generatedAt, params.MinSamples)...)
	}
	for _, failure := range plan.Failures {
		row := newJudgeRollup(tenant, failure.Domain, failure.MetricKey, windowStart, windowEnd, generatedAt)
		row.Status = models.IdentificationMetricRollupStatusUnavailable
		row.Detail = detailJSON(map[string]any{"reason": failure.Reason})
		rows = append(rows, row)
	}
	s.applyJudgeMeta(rows)
	return rows
}

// applyJudgeMeta 把提示词版本与判定模型标识并入每行快照的 detail：
// 同一份 detail 在评分、比例与降级路径下都能追溯「这批评分由谁、按哪版口径给出」。
func (s *JudgeService) applyJudgeMeta(rows []*core.IdentificationMetricRollup) {
	for _, row := range rows {
		if row == nil {
			continue
		}
		detail := make(map[string]any, 3)
		if len(row.Detail) > 0 {
			if err := json.Unmarshal(row.Detail, &detail); err != nil {
				detail = make(map[string]any, 3)
			}
		}
		detail["promptVersion"] = judgePromptVersion
		if s.modelLabel != "" {
			detail["judgeModel"] = s.modelLabel
		}
		row.Detail = detailJSON(detail)
	}
}

// evaluateSet 判定一个样本集：模型不可用、调用失败或输出不可解析时返回空判定与原因，
// 由调用方把该样本集支撑的指标落为 unavailable。
func (s *JudgeService) evaluateSet(ctx context.Context, chat JudgeChat, chatErr error,
	set *judgeSet, batchSize int) (map[string]judgeVerdict, string) {
	if chatErr != nil {
		return nil, chatErr.Error()
	}
	verdicts, err := s.judgeSet(ctx, chat, set, batchSize)
	if err != nil {
		s.warnf(ctx, "feedbackloop judge: judge %s samples failed: %v", set.Domain, err)
		return nil, err.Error()
	}
	return verdicts, ""
}

// judgeSetRows 把单个样本集的判定结果展开为指标行：cause 非空表示判定不可用，
// 该样本集的全部指标都落 unavailable 快照并写明原因；minSamples 是快照状态的可解读门槛。
func (s *JudgeService) judgeSetRows(tenant string, set *judgeSet, verdicts map[string]judgeVerdict, cause string,
	windowStart, windowEnd, generatedAt time.Time, minSamples int) []*core.IdentificationMetricRollup {
	rows := make([]*core.IdentificationMetricRollup, 0, len(set.Targets))
	for _, target := range set.Targets {
		row := newJudgeRollup(tenant, set.Domain, target.MetricKey, windowStart, windowEnd, generatedAt)
		if cause != "" {
			row.Status = models.IdentificationMetricRollupStatusUnavailable
			row.Detail = detailJSON(map[string]any{"reason": cause})
		} else {
			s.fillJudgeTarget(row, target, set.Samples, verdicts, minSamples)
		}
		rows = append(rows, row)
	}
	return rows
}

// newJudgeRollup 构造一行定性快照：状态缺省 unavailable，由判定结果或降级路径改写。
func newJudgeRollup(tenant string, domain models.IdentificationDomain, key string,
	windowStart, windowEnd, generatedAt time.Time) *core.IdentificationMetricRollup {
	return &core.IdentificationMetricRollup{
		TenantName:  tenant,
		Domain:      domain,
		Layer:       models.IdentificationMetricLayerQualitative,
		MetricKey:   models.IdentificationMetricKey(key),
		WindowStart: windowStart,
		WindowEnd:   windowEnd,
		Status:      models.IdentificationMetricRollupStatusUnavailable,
		Detail:      detailJSON(map[string]any{}),
		GeneratedAt: generatedAt,
	}
}

// collectTag 抽样标签域的四组样本：有标签记录、无标签记录、启用规则、标签对。
func (s *JudgeService) collectTag(ctx context.Context, plan *judgePlan, from, to time.Time, params JudgeParams) {
	domain := models.IdentificationDomainTag
	tenant := plan.Tenant

	labeled, labeledErr := s.sampleTransports(ctx, tenant, from, to, judgePredicateWithTags, params.SampleSize)
	if labeledErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeTagCorrectScore, labeledErr.Error())
		plan.addFailure(domain, metrics.MetricJudgeTagConflictRate, labeledErr.Error())
	} else {
		plan.Sets = append(plan.Sets, &judgeSet{
			Domain:      domain,
			Instruction: judgeTagCorrectInstruction,
			Samples:     judgeSamples("tag-labeled", judgeTransportSamples(labeled, params.TagRulesLimit)),
			Targets:     []judgeTarget{{MetricKey: metrics.MetricJudgeTagCorrectScore}},
		})
		plan.Sets = append(plan.Sets, &judgeSet{
			Domain:      domain,
			Instruction: judgeTagConflictInstruction,
			Samples:     judgeSamples("tag-pair", tagPairs(labeled, params.ContextSampleSize)),
			Targets: []judgeTarget{{
				MetricKey: metrics.MetricJudgeTagConflictRate,
				Verdicts:  verdictSet(judgeVerdictConflict, judgeVerdictOverfit),
			}},
		})
	}

	unlabeled, unlabeledErr := s.sampleTransports(ctx, tenant, from, to, judgePredicateWithoutTags, params.SampleSize)
	rules, rulesErr := s.sampleEnabledTagRules(ctx, tenant, params)
	if unlabeledErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeTagMissCandidateRate, unlabeledErr.Error())
	} else if rulesErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeTagMissCandidateRate, rulesErr.Error())
	} else {
		plan.Sets = append(plan.Sets, &judgeSet{
			Domain:      domain,
			Instruction: judgeTagMissInstruction,
			Context:     tagRuleContext(rules, params.RuleContextLimit),
			Samples:     judgeSamples("tag-unlabeled", judgeTransportSamples(unlabeled, params.TagRulesLimit)),
			Targets: []judgeTarget{{
				MetricKey: metrics.MetricJudgeTagMissCandidateRate,
				Verdicts:  verdictSet(judgeVerdictShouldHit),
			}},
		})
	}

	if rulesErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeTagRuleIntentScore, rulesErr.Error())
		return
	}
	plan.Sets = append(plan.Sets, &judgeSet{
		Domain:      domain,
		Instruction: judgeTagRuleIntentInstruction,
		Samples:     judgeSamples("tag-rule", tagRuleSamples(rules, params.RegoLimit)),
		Targets:     []judgeTarget{{MetricKey: metrics.MetricJudgeTagRuleIntentScore}},
	})
}

// collectRisk 抽样风险域的两组样本（事件、规则），并把漏判候选指标固定为降级行。
func (s *JudgeService) collectRisk(ctx context.Context, plan *judgePlan, from, to time.Time, params JudgeParams) {
	domain := models.IdentificationDomainRisk
	tenant := plan.Tenant

	events, eventErr := s.sampleRiskEvents(ctx, tenant, from, to, params)
	if eventErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeRiskEventCorrectScore, eventErr.Error())
	} else {
		plan.Sets = append(plan.Sets, &judgeSet{
			Domain:      domain,
			Instruction: judgeRiskEventInstruction,
			Samples:     judgeSamples("risk-event", events),
			Targets:     []judgeTarget{{MetricKey: metrics.MetricJudgeRiskEventCorrectScore}},
		})
	}

	rules, ruleErr := s.sampleRiskRules(ctx, tenant, from, to, params.ContextSampleSize)
	if ruleErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeRiskThresholdFitScore, ruleErr.Error())
	} else {
		plan.Sets = append(plan.Sets, &judgeSet{
			Domain:      domain,
			Instruction: judgeRiskThresholdInstruction,
			Samples:     judgeSamples("risk-rule", rules),
			Targets:     []judgeTarget{{MetricKey: metrics.MetricJudgeRiskThresholdFitScore}},
		})
	}

	// 漏判候选：抽取「窗口内已有流量命中、但未达阈值」的条件，
	// 让模型判断阈值 / 窗口 / 表达式是否过紧导致本应触发而未触发。
	nearMiss, nearMissErr := s.sampleRiskNearMiss(ctx, tenant, to, params.SampleSize)
	if nearMissErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeRiskMissCandidateRate, nearMissErr.Error())
	} else {
		plan.Sets = append(plan.Sets, &judgeSet{
			Domain:      domain,
			Instruction: judgeRiskMissInstruction,
			Samples:     judgeSamples("risk-near-miss", nearMiss),
			Targets: []judgeTarget{{
				MetricKey: metrics.MetricJudgeRiskMissCandidateRate,
				Verdicts:  map[string]struct{}{judgeVerdictShouldHit: {}},
			}},
		})
	}
}

// collectAPI 抽样 API 域的三组样本：已归属记录、未归属记录、API 元信息。
func (s *JudgeService) collectAPI(ctx context.Context, plan *judgePlan, from, to time.Time, params JudgeParams) {
	domain := models.IdentificationDomainAPI
	tenant := plan.Tenant

	assigned, assignedErr := s.sampleTransports(ctx, tenant, from, to, judgePredicateWithAPI, params.SampleSize)
	if assignedErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeAPIAssignmentScore, assignedErr.Error())
	} else {
		plan.Sets = append(plan.Sets, &judgeSet{
			Domain:      domain,
			Instruction: judgeAPIAssignmentInstruction,
			Samples:     judgeSamples("api-assigned", judgeTransportSamples(assigned, params.TagRulesLimit)),
			Targets:     []judgeTarget{{MetricKey: metrics.MetricJudgeAPIAssignmentScore}},
		})
	}

	unassigned, unassignedErr := s.sampleTransports(ctx, tenant, from, to, judgePredicateWithoutAPI, params.SampleSize)
	metas, metaErr := s.sampleAPIMetas(ctx, tenant, params.APIContextLimit)
	if unassignedErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeAPIMissCandidateRate, unassignedErr.Error())
	} else if metaErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeAPIMissCandidateRate, metaErr.Error())
	} else {
		plan.Sets = append(plan.Sets, &judgeSet{
			Domain:      domain,
			Instruction: judgeAPIMissInstruction,
			Context:     apiMetaContext(metas),
			Samples:     judgeSamples("api-unassigned", judgeTransportSamples(unassigned, params.TagRulesLimit)),
			Targets: []judgeTarget{{
				MetricKey: metrics.MetricJudgeAPIMissCandidateRate,
				Verdicts:  verdictSet(judgeVerdictShouldHit),
			}},
		})
	}

	if metaErr != nil {
		plan.addFailure(domain, metrics.MetricJudgeAPIMetaQualityScore, metaErr.Error())
		plan.addFailure(domain, metrics.MetricJudgeAPITemplateOverfitRate, metaErr.Error())
		return
	}
	plan.Sets = append(plan.Sets, &judgeSet{
		Domain:      domain,
		Instruction: judgeAPIMetaInstruction,
		Samples:     judgeSamples("api-meta", apiMetaSamples(metas, params.ContextSampleSize)),
		Targets: []judgeTarget{
			{MetricKey: metrics.MetricJudgeAPIMetaQualityScore},
			{MetricKey: metrics.MetricJudgeAPITemplateOverfitRate, Verdicts: verdictSet(judgeVerdictOverfit)},
		},
	})
}

// judgeTransportRow 是 raw 库 http_transports 抽样得到的一行。
type judgeTransportRow struct {
	// Tenant 归属租户。
	Tenant string `gorm:"column:tenant"`
	// ID 行唯一标识。
	ID string `gorm:"column:id"`
	// Method 请求方法。
	Method string `gorm:"column:method"`
	// Host 请求主机。
	Host string `gorm:"column:host"`
	// Path 请求路径。
	Path string `gorm:"column:path"`
	// API 已归属的 API 路径模板，未识别时为空串。
	API string `gorm:"column:api"`
	// StatusCode 响应状态码。
	StatusCode int `gorm:"column:rsp_status_code"`
	// Tags 已命中的标签，逗号分隔。
	Tags string `gorm:"column:tags"`
	// TagRules 标签来源（tag -> rule ids 的 JSON 文本）。
	TagRules string `gorm:"column:tag_rules"`
}

// sampleTransports 从 raw 库随机抽样指定谓词下的一批请求记录。
// 谓词只接受本文件常量，租户与时间窗口均为绑定参数，抽样条数取自任务载荷。
func (s *JudgeService) sampleTransports(ctx context.Context, tenant string, from, to time.Time,
	predicate string, sampleSize int) ([]judgeTransportRow, error) {
	query := fmt.Sprintf(`
SELECT tenant, toString(id) AS id, method, host, path, api, rsp_status_code,
       arrayStringConcat(tags, ',') AS tags, tag_rules
FROM http_transports
WHERE tenant = ? AND timestamp >= ? AND timestamp < ? AND %s
ORDER BY rand()
LIMIT %d`, predicate, sampleSize)

	rows := make([]judgeTransportRow, 0, sampleSize)
	err := s.raw.WithContext(ctx).Raw(query,
		tenant, database.ToUTCDatetime64(from, 6), database.ToUTCDatetime64(to, 6)).Scan(&rows).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: sample http transports of tenant %q failed", tenant)
	}
	return rows, nil
}

// judgeAPIMetaRow 是 raw 库 http_api_meta 抽样得到的一行。
type judgeAPIMetaRow struct {
	// Tenant 归属租户。
	Tenant string `gorm:"column:tenant"`
	// Method 请求方法。
	Method string `gorm:"column:method"`
	// API API 路径模板。
	API string `gorm:"column:api"`
	// Protocol API 协议（http1 / http2）。
	Protocol string `gorm:"column:protocol"`
	// Hits 该 API 的命中次数。
	Hits uint64 `gorm:"column:hits"`
	// StatusCodes 状态码集合，逗号分隔。
	StatusCodes string `gorm:"column:status_codes"`
}

// sampleAPIMetas 从 raw 库随机抽样该租户的 API 元信息：既作为判定样本，
// 也作为未归属记录漏判判定的上下文，条数上限取自任务载荷。
func (s *JudgeService) sampleAPIMetas(ctx context.Context, tenant string, limit int) ([]judgeAPIMetaRow, error) {
	query := fmt.Sprintf(`
SELECT DISTINCT tenant, method, api, protocol, hits,
       arrayStringConcat(arrayMap(x -> toString(x), status_codes), ',') AS status_codes
FROM http_api_meta
WHERE tenant = ?
LIMIT %d`, limit)

	rows := make([]judgeAPIMetaRow, 0, limit)
	err := s.raw.WithContext(ctx).Raw(query, tenant).Scan(&rows).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: sample http api metas of tenant %q failed", tenant)
	}
	return rows, nil
}

// sampleEnabledTagRules 随机抽样该租户的启用标签规则，供规则意图评分与漏判上下文复用。
func (s *JudgeService) sampleEnabledTagRules(ctx context.Context, tenant string,
	params JudgeParams) ([]tag.TagRule, error) {
	rules := make([]tag.TagRule, 0, params.ContextSampleSize)
	err := s.core.WithContext(ctx).
		Where("tenant_name = ? AND enabled = ?", tenant, true).
		Order("random()").
		Limit(params.RuleContextLimit).
		Find(&rules).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: sample enabled tag rules of tenant %q failed", tenant)
	}
	return rules, nil
}

// judgeRuleHitRow 是窗口内每条标签事件规则产出的事件数。
type judgeRuleHitRow struct {
	// RuleID 标签事件规则 ID。
	RuleID uint `gorm:"column:rule_id"`
	// Total 窗口内该规则产出的事件数。
	Total int64 `gorm:"column:total"`
}

// sampleRiskEvents 抽样窗口内的标签事件记录（含命中明细），供事件正确性评分。
func (s *JudgeService) sampleRiskEvents(ctx context.Context, tenant string, from, to time.Time,
	params JudgeParams) ([]string, error) {
	records := make([]tag.TagEventRecord, 0, params.SampleSize)
	err := s.core.WithContext(ctx).
		Preload("Hits").
		Where("tenant_name = ? AND detected_at >= ? AND detected_at < ?", tenant, from, to).
		Order("detected_at DESC").
		Limit(params.SampleSize).
		Find(&records).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: sample tag event records of tenant %q failed", tenant)
	}
	lines := make([]string, 0, len(records))
	for _, record := range records {
		lines = append(lines, riskEventLine(record, params.HitLimit))
	}
	return lines, nil
}

// sampleRiskRules 抽样该租户的启用标签事件规则及其条件与窗口内事件数，
// 供阈值合理性评分：判定需要「阈值 / 窗口 / 命中次数」三者同屏。
func (s *JudgeService) sampleRiskRules(ctx context.Context, tenant string, from, to time.Time,
	sampleSize int) ([]string, error) {
	rules := make([]tag.TagEventRule, 0, sampleSize)
	err := s.core.WithContext(ctx).
		Where("tenant_name = ? AND enabled = ?", tenant, true).
		Order("random()").
		Limit(sampleSize).
		Find(&rules).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: sample tag event rules of tenant %q failed", tenant)
	}
	if len(rules) == 0 {
		return nil, nil
	}
	ids := make([]uint, 0, len(rules))
	for _, rule := range rules {
		ids = append(ids, rule.ID)
	}
	conditions := make([]tag.TagEventCondition, 0, len(rules)*3)
	err = s.core.WithContext(ctx).
		Where("tag_event_rule_id IN ?", ids).
		Order("tag_event_rule_id ASC, id ASC").
		Find(&conditions).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: sample tag event conditions of tenant %q failed", tenant)
	}
	hits := make([]judgeRuleHitRow, 0, len(rules))
	err = s.core.WithContext(ctx).Model(&tag.TagEventRecord{}).
		Select("rule_id", "COUNT(*) AS total").
		Where("rule_id IN ? AND detected_at >= ? AND detected_at < ?", ids, from, to).
		Group("rule_id").
		Scan(&hits).Error
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: count tag events of tenant %q failed", tenant)
	}
	eventCounts := make(map[uint]int64, len(hits))
	for _, row := range hits {
		eventCounts[row.RuleID] = row.Total
	}
	return riskRuleSamples(rules, conditions, eventCounts), nil
}

// riskNearMissRow 是一条近阈值未命中样本：条件、实际最大命中次数与阈值贴近度。
type riskNearMissRow struct {
	// Stat 该条件的检测统计（实际最大命中次数与阈值）。
	Stat tagengine.ConditionStat
	// Proximity 贴近度 actual / threshold，越接近 1 表示越接近触发。
	Proximity float64
}

// riskNearMissCondition 是一条近阈值候选条件及其所属规则，用于渲染样本描述。
// 主体（模型 / 维度 / 取值）取自规则，条件只提供自身的判定口径。
type riskNearMissCondition struct {
	// Rule 条件所属规则，主体字段由其承载
	Rule tag.TagEventRule
	// Condition 条件自身
	Condition tag.TagEventCondition
}

// sampleRiskNearMiss 抽取窗口内已有流量命中、但未达阈值的标签事件条件，
// 供 L3 判定「阈值 / 窗口 / 表达式是否过紧导致本应触发而未触发」。
// 按规则组装检测入参（主体取规则字段、条件只取自身字段），复用检测查询一次取回全部条件的实际值，
// 不额外引入抽样阈值。
func (s *JudgeService) sampleRiskNearMiss(ctx context.Context, tenant string, to time.Time,
	sampleSize int) ([]string, error) {
	if s.raw == nil {
		return nil, errors.New("feedbackloop: judge has no raw database")
	}
	var rows []*tag.TagEventCondition
	if err := s.core.WithContext(ctx).
		Preload("TagEventRule").
		Where("enabled = ?", true).
		Find(&rows).Error; err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: load tag event conditions of tenant %q failed", tenant)
	}
	rules := make([]tagengine.DetectionRule, 0, len(rows))
	ruleIndex := make(map[uint]int, len(rows))
	meta := make(map[uint]riskNearMissCondition, len(rows))
	for _, row := range rows {
		if row == nil || !row.Enabled || row.TagEventRule.ID == 0 || !row.TagEventRule.Enabled ||
			row.TagEventRule.TenantName != tenant || row.Threshold <= 0 {
			continue
		}
		rule := row.TagEventRule
		index, ok := ruleIndex[rule.ID]
		if !ok {
			index = len(rules)
			ruleIndex[rule.ID] = index
			rules = append(rules, tagengine.DetectionRule{
				Tenant:         tenant,
				RuleID:         rule.ID,
				RuleName:       rule.Name,
				MatchAll:       rule.MatchAll,
				SuppressWindow: rule.SuppressWindow,
				Subject: tagengine.DetectionSubject{
					Model:             rule.Model,
					Dimension:         rule.Dimension,
					Item:              rule.Item,
					SubdivideClientID: rule.SubdivideClientID,
					SubdivideUserID:   rule.SubdivideUserID,
				},
			})
		}
		rules[index].Conditions = append(rules[index].Conditions, tagengine.DetectionCondition{
			ConditionID:   row.ID,
			ConditionName: row.Name,
			Window:        row.Window,
			Threshold:     row.Threshold,
			Expression:    row.Expression,
		})
		meta[row.ID] = riskNearMissCondition{Rule: rule, Condition: *row}
	}
	if len(rules) == 0 {
		return nil, nil
	}
	_, stats, err := tagengine.DetectWithStats(ctx, s.raw, rules, to)
	if err != nil {
		return nil, errors.Wrapf(err, "feedbackloop: detect near-miss conditions of tenant %q failed", tenant)
	}
	near := rankRiskNearMiss(stats, sampleSize)
	lines := make([]string, 0, len(near))
	for _, item := range near {
		entry, ok := meta[item.Stat.ConditionID]
		if !ok {
			continue
		}
		lines = append(lines, fmt.Sprintf(
			"规则=%s 条件=%s 模型=%s 维度=%s 取值=%s 表达式=%s 窗口=%s 阈值=%d 实际最大命中次数=%d 贴近度=%.2f",
			item.Stat.RuleName, entry.Condition.Name, entry.Rule.Model, entry.Rule.Dimension, entry.Rule.Item,
			entry.Condition.Expression, entry.Condition.Window.String(), item.Stat.Threshold, item.Stat.MaxTotal, item.Proximity))
	}
	return lines, nil
}

// rankRiskNearMiss 从条件检测统计中筛出「有流量但未达阈值」的条件，按贴近度降序取前 limit 条。
// 纯函数，便于单测覆盖过滤与排序边界。
func rankRiskNearMiss(stats []tagengine.ConditionStat, limit int) []riskNearMissRow {
	near := make([]riskNearMissRow, 0, len(stats))
	for _, stat := range stats {
		if stat.Hit || stat.MaxTotal == 0 || stat.Threshold <= 0 {
			continue
		}
		near = append(near, riskNearMissRow{
			Stat:      stat,
			Proximity: float64(stat.MaxTotal) / float64(stat.Threshold),
		})
	}
	slices.SortFunc(near, func(a, b riskNearMissRow) int {
		switch {
		case a.Proximity > b.Proximity:
			return -1
		case a.Proximity < b.Proximity:
			return 1
		default:
			return 0
		}
	})
	if limit > 0 && len(near) > limit {
		near = near[:limit]
	}
	return near
}

// riskEventLine 把一条事件记录渲染成单行样本描述，命中明细最多取 hitLimit 条。
func riskEventLine(record tag.TagEventRecord, hitLimit int) string {
	parts := make([]string, 0, hitLimit)
	for i, hit := range record.Hits {
		if i >= hitLimit {
			break
		}
		parts = append(parts, fmt.Sprintf("条件=%s 模型=%s 维度=%s 取值=%s 命中次数=%d 阈值=%d 窗口=%s",
			hit.ConditionName, hit.Model, hit.Dimension, hit.Item, hit.Count, hit.Threshold, hit.Window.String()))
	}
	if len(parts) == 0 {
		parts = append(parts, "无命中明细")
	}
	return fmt.Sprintf("规则=%s 全条件匹配=%t 命中明细=[%s]",
		record.RuleName, record.MatchAll, strings.Join(parts, "; "))
}

// riskRuleSamples 把标签事件规则、其条件与窗口内事件数渲染为单行样本描述。
func riskRuleSamples(rules []tag.TagEventRule, conditions []tag.TagEventCondition, eventCounts map[uint]int64) []string {
	byRule := make(map[uint][]tag.TagEventCondition, len(rules))
	for _, condition := range conditions {
		byRule[condition.TagEventRuleID] = append(byRule[condition.TagEventRuleID], condition)
	}
	lines := make([]string, 0, len(rules))
	for _, rule := range rules {
		parts := make([]string, 0, len(byRule[rule.ID]))
		for _, condition := range byRule[rule.ID] {
			parts = append(parts, fmt.Sprintf("条件名=%s 阈值=%d 窗口=%s 表达式=%s 描述=%s 启用=%t",
				condition.Name, condition.Threshold, condition.Window.String(),
				condition.Expression, condition.Description, condition.Enabled))
		}
		if len(parts) == 0 {
			parts = append(parts, "无条件")
		}
		lines = append(lines, fmt.Sprintf("规则=%s 描述=%s 全条件匹配=%t 窗口内事件数=%d 条件=[%s]",
			rule.Name, rule.Description, rule.MatchAll, eventCounts[rule.ID], strings.Join(parts, "; ")))
	}
	return lines
}

// tagRuleContext 渲染漏判候选提示词里的启用标签规则上下文（名称 + 描述，最多 limit 条）。
func tagRuleContext(rules []tag.TagRule, limit int) string {
	if len(rules) == 0 {
		return "该租户当前没有启用的标签规则。"
	}
	lines := make([]string, 0, len(rules))
	for i, rule := range rules {
		if i >= limit {
			break
		}
		lines = append(lines, fmt.Sprintf("- 名称=%s 描述=%s", rule.Name, rule.Description))
	}
	return "该租户启用的标签规则（名称 / 描述）：\n" + strings.Join(lines, "\n")
}

// tagRuleSamples 把启用规则渲染为规则意图评分样本（Rego 源码按 regoLimit 截断）。
func tagRuleSamples(rules []tag.TagRule, regoLimit int) []string {
	lines := make([]string, 0, len(rules))
	for _, rule := range rules {
		lines = append(lines, fmt.Sprintf("名称=%s 描述=%s Rego=%s",
			rule.Name, rule.Description, truncate(rule.Rego, regoLimit)))
	}
	return lines
}

// apiMetaContext 渲染未归属记录漏判提示词里的 API 元信息上下文（方法 + 路径模板）。
func apiMetaContext(metas []judgeAPIMetaRow) string {
	if len(metas) == 0 {
		return "该租户当前没有已学习的 API 元信息。"
	}
	lines := make([]string, 0, len(metas))
	for _, meta := range metas {
		lines = append(lines, fmt.Sprintf("- %s %s", meta.Method, meta.API))
	}
	return "该租户已有 API 元信息（方法 + 路径模板）：\n" + strings.Join(lines, "\n")
}

// apiMetaSamples 把 API 元信息渲染为质量与过拟合判定样本（最多 limit 条）。
// 上下文复用同一次查询结果，样本只取前若干条，避免一次判定塞入过多样本。
func apiMetaSamples(metas []judgeAPIMetaRow, limit int) []string {
	lines := make([]string, 0, len(metas))
	for i, meta := range metas {
		if i >= limit {
			break
		}
		lines = append(lines, fmt.Sprintf("方法=%s 模板=%s 协议=%s 命中次数=%d 状态码=%s",
			meta.Method, meta.API, meta.Protocol, meta.Hits, meta.StatusCodes))
	}
	return lines
}

// judgeSamples 把样本描述文本按序号编号为样本：同一批次内 id 唯一即可，模型只需按 id 回填。
func judgeSamples(prefix string, lines []string) []judgeSample {
	samples := make([]judgeSample, 0, len(lines))
	for i, line := range lines {
		samples = append(samples, judgeSample{
			ID:     fmt.Sprintf("%s-%d", prefix, i+1),
			Fields: line,
		})
	}
	return samples
}

// tagPairs 从有标签样本的标签集合里构造去重后的标签对（最多 limit 对），
// 供标签冲突判定：标签对来自同一租户规则实际产出的标签，避免臆造组合。
func tagPairs(rows []judgeTransportRow, limit int) []string {
	seen := make(map[string]struct{}, 8)
	tags := make([]string, 0, 8)
	for _, row := range rows {
		for _, name := range strings.Split(row.Tags, ",") {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			seen[name] = struct{}{}
			tags = append(tags, name)
		}
	}
	slices.Sort(tags)

	pairs := make([]string, 0, limit)
	for i := 0; i < len(tags) && len(pairs) < limit; i++ {
		for j := i + 1; j < len(tags) && len(pairs) < limit; j++ {
			pairs = append(pairs, fmt.Sprintf("标签A=%s 标签B=%s", tags[i], tags[j]))
		}
	}
	return pairs
}

// judgeTransportSamples 把请求记录渲染为单行样本描述；标签与来源按需附带。
func judgeTransportSamples(rows []judgeTransportRow, tagRulesLimit int) []string {
	lines := make([]string, 0, len(rows))
	for _, row := range rows {
		lines = append(lines, judgeTransportLine(row, tagRulesLimit))
	}
	return lines
}

// judgeTransportLine 渲染单条请求记录，标签来源 JSON 按 tagRulesLimit 截断。
func judgeTransportLine(row judgeTransportRow, tagRulesLimit int) string {
	line := fmt.Sprintf("方法=%s 主机=%s 路径=%s 响应状态码=%d",
		row.Method, row.Host, row.Path, row.StatusCode)
	if row.API != "" {
		line += fmt.Sprintf(" 已归属API=%s", row.API)
	}
	if row.Tags != "" {
		line += fmt.Sprintf(" 标签=%s", row.Tags)
	}
	if row.TagRules != "" {
		line += fmt.Sprintf(" 标签来源=%s", truncate(row.TagRules, tagRulesLimit))
	}
	return line
}

// judgeVerdict 是模型对单条样本的判定：ID 对齐样本，Score 为 0-100 分（缺失为 nil），
// Verdict 为归一后的判定字面量，Reason 为模型给出的理由。
type judgeVerdict struct {
	// ID 样本标识，与输入样本一一对应。
	ID string `json:"id"`
	// Score 0-100 的评分；缺失或非数值时为 nil，评分指标不采信该样本。
	Score *float64 `json:"score"`
	// Verdict 判定字面量，取值见 judgeVerdictSpace。
	Verdict string `json:"verdict"`
	// Reason 判定理由。
	Reason string `json:"reason"`
}

// judgeSet 对单个样本集执行分批判定：每批最多 batchSize 条样本、一次 Generate，
// 返回按样本 ID 索引的判定结果。任一批次调用或解析失败即整批降级（返回错误）。
func (s *JudgeService) judgeSet(ctx context.Context, chat JudgeChat, set *judgeSet,
	batchSize int) (map[string]judgeVerdict, error) {
	if len(set.Samples) == 0 {
		// 无样本不调用模型：空集直接返回，由聚合侧落 insufficient_data。
		return map[string]judgeVerdict{}, nil
	}
	verdicts := make(map[string]judgeVerdict, len(set.Samples))
	for start := 0; start < len(set.Samples); start += batchSize {
		end := min(start+batchSize, len(set.Samples))
		batch := set.Samples[start:end]
		resp, err := chat.Generate(ctx, buildJudgeMessages(set, batch), llm.NoThinkingOptions(chat)...)
		if err != nil {
			return nil, errors.Wrapf(err, "feedbackloop: judge %d %s samples failed", len(batch), set.Domain)
		}
		if resp == nil || strings.TrimSpace(resp.Content) == "" {
			return nil, errors.Newf("feedbackloop: judge %d %s samples returned an empty response",
				len(batch), set.Domain)
		}
		items, err := parseJudgeVerdicts(resp.Content)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		for _, item := range items {
			if _, exists := verdicts[item.ID]; exists {
				continue
			}
			verdicts[item.ID] = item
		}
	}
	return verdicts, nil
}

// buildJudgeMessages 构造一次判定的消息序列：系统提示固定，用户提示为口径说明 + 上下文 + 本批样本。
func buildJudgeMessages(set *judgeSet, batch []judgeSample) []*schema.Message {
	var builder strings.Builder
	builder.WriteString(set.Instruction)
	if set.Context != "" {
		builder.WriteString("\n\n上下文：\n")
		builder.WriteString(set.Context)
	}
	builder.WriteString("\n\n待判定样本：\n")
	for _, sample := range batch {
		builder.WriteString("- id=")
		builder.WriteString(sample.ID)
		builder.WriteString(" ")
		builder.WriteString(sample.Fields)
		builder.WriteString("\n")
	}
	builder.WriteString("\n只输出 JSON 数组，元素形如 " +
		`{"id":"<样本id>","score":<0-100>,"verdict":"<判定>","reason":"<理由>"}。`)
	return []*schema.Message{schema.SystemMessage(judgeSystemPrompt), schema.UserMessage(builder.String())}
}

// parseJudgeVerdicts 容错解析模型输出：先去 ```json 围栏，再截取首个 '[' 到末个 ']' 之间的数组，
// 容忍前后多余文本；缺 id 的元素丢弃，缺 verdict 归一为 uncertain，分值夹到 [0,100]。
func parseJudgeVerdicts(content string) ([]judgeVerdict, error) {
	body := validator.StripJSONFence(content)
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("feedbackloop: judge response is empty")
	}
	start := strings.Index(body, "[")
	end := strings.LastIndex(body, "]")
	if start < 0 || end <= start {
		return nil, errors.New("feedbackloop: judge response carries no JSON array")
	}
	var items []judgeVerdict
	if err := json.Unmarshal([]byte(body[start:end+1]), &items); err != nil {
		return nil, errors.WithStack(err)
	}
	verdicts := make([]judgeVerdict, 0, len(items))
	for _, item := range items {
		item.ID = strings.TrimSpace(item.ID)
		if item.ID == "" {
			continue
		}
		item.Verdict = normalizeJudgeVerdict(item.Verdict)
		item.Score = clampJudgeScore(item.Score)
		item.Reason = strings.TrimSpace(item.Reason)
		verdicts = append(verdicts, item)
	}
	return verdicts, nil
}

// normalizeJudgeVerdict 归一判定字面量：大小写与连字符差异容忍，未知取值一律视为 uncertain。
func normalizeJudgeVerdict(literal string) string {
	normalized := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(literal)), "-", "_")
	if _, ok := judgeVerdictSpace[normalized]; ok {
		return normalized
	}
	return judgeVerdictUncertain
}

// clampJudgeScore 把评分夹到 [0,100]；缺失分值保持 nil，由聚合侧按「未评分」处理。
func clampJudgeScore(score *float64) *float64 {
	if score == nil {
		return nil
	}
	value := *score
	if math.IsNaN(value) {
		return nil
	}
	value = math.Max(0, math.Min(100, value))
	return &value
}

// fillJudgeTarget 按判定结果填充一行指标：评分指标取样本 score 的均值与 P10/P50/P90，
// 比例指标取「判定成立数 / 有效判定数」（uncertain 不计入分母）；minSamples 是可解读门槛。
func (s *JudgeService) fillJudgeTarget(row *core.IdentificationMetricRollup, target judgeTarget,
	samples []judgeSample, verdicts map[string]judgeVerdict, minSamples int) {
	// 定性指标不分层：有样本即视为单一层，与快照列「不分层指标为 1」的约定一致。
	if len(samples) > 0 {
		row.StrataCount = 1
	}
	if len(target.Verdicts) == 0 {
		scores := make([]float64, 0, len(samples))
		for _, sample := range samples {
			verdict, ok := verdicts[sample.ID]
			if !ok || verdict.Score == nil {
				continue
			}
			scores = append(scores, *verdict.Score)
		}
		row.SampleSize = int64(len(scores))
		row.Status = judgeStatus(len(scores), minSamples)
		detail := judgeDetail(len(samples), len(scores), nil)
		if len(scores) > 0 {
			low, high := meanConfidenceInterval(scores)
			detail["ciLow"] = low
			detail["ciHigh"] = high
		}
		row.Detail = detailJSON(detail)
		if len(scores) == 0 {
			return
		}
		aggregate := aggregateJudgeScores(scores)
		row.Value = float64Ptr(aggregate.mean)
		row.P10 = float64Ptr(aggregate.p10)
		row.P50 = float64Ptr(aggregate.p50)
		row.P90 = float64Ptr(aggregate.p90)
		return
	}

	hits, judged := 0, 0
	counts := make(map[string]int, 4)
	for _, sample := range samples {
		verdict, ok := verdicts[sample.ID]
		if !ok {
			continue
		}
		counts[verdict.Verdict]++
		if verdict.Verdict == judgeVerdictUncertain {
			continue
		}
		judged++
		if _, hit := target.Verdicts[verdict.Verdict]; hit {
			hits++
		}
	}
	row.Numerator = float64Ptr(float64(hits))
	row.Denominator = float64Ptr(float64(judged))
	row.SampleSize = int64(judged)
	row.Status = judgeStatus(judged, minSamples)
	detail := judgeDetail(len(samples), judged, counts)
	if judged > 0 {
		low, high := wilsonInterval(int64(hits), int64(judged))
		detail["ciLow"] = low
		detail["ciHigh"] = high
	}
	row.Detail = detailJSON(detail)
	if judged > 0 {
		row.Value = float64Ptr(ratio(float64(hits), float64(judged)))
	}
}

// meanConfidenceInterval 返回评分均值的置信区间（正态近似），置信水平与 Wilson 区间共用
// confidenceLevel；分位数取自 confidenceZ，不在计算式中写死。
func meanConfidenceInterval(values []float64) (float64, float64) {
	if len(values) == 0 {
		return 0, 0
	}
	var sum float64
	for _, value := range values {
		sum += value
	}
	mean := sum / float64(len(values))
	if len(values) < 2 {
		return mean, mean
	}
	var squares float64
	for _, value := range values {
		diff := value - mean
		squares += diff * diff
	}
	stddev := math.Sqrt(squares / float64(len(values)-1))
	margin := confidenceZ * stddev / math.Sqrt(float64(len(values)))
	return mean - margin, mean + margin
}

// judgeStatus 返回定性指标的快照状态：有效样本不足 minSamples（由任务载荷的 minSamples
// 提供）时为 insufficient_data。模型不可用或调用失败由调用方直接落 unavailable，不经此处。
func judgeStatus(samples, minSamples int) models.IdentificationMetricRollupStatus {
	if samples < minSamples {
		return models.IdentificationMetricRollupStatusInsufficient
	}
	return models.IdentificationMetricRollupStatusOK
}

// judgeDetail 生成快照附加信息：抽样条数、有效判定数与各判定字面量的计数。
func judgeDetail(sampled, judged int, counts map[string]int) map[string]any {
	detail := map[string]any{"sampled": sampled, "judged": judged}
	if len(counts) > 0 {
		detail["verdicts"] = counts
	}
	return detail
}

// judgeScoreAggregate 是一次评分类判定的聚合结果。
type judgeScoreAggregate struct {
	// mean 样本评分均值。
	mean float64
	// p10 样本评分的 P10。
	p10 float64
	// p50 样本评分的 P50（中位）。
	p50 float64
	// p90 样本评分的 P90。
	p90 float64
}

// aggregateJudgeScores 计算评分均值与 P10 / P50 / P90 分位。
func aggregateJudgeScores(scores []float64) judgeScoreAggregate {
	if len(scores) == 0 {
		return judgeScoreAggregate{}
	}
	sorted := append([]float64(nil), scores...)
	slices.Sort(sorted)
	return judgeScoreAggregate{
		mean: sum(scores) / float64(len(scores)),
		p10:  judgePercentile(sorted, metrics.QuantileP10),
		p50:  judgePercentile(sorted, metrics.QuantileP50),
		p90:  judgePercentile(sorted, metrics.QuantileP90),
	}
}

// judgePercentile 在已升序排序的样本上按线性插值计算分位：position = q * (n - 1)，
// 取相邻两点加权，与常见统计软件的默认口径一致。
func judgePercentile(sorted []float64, q float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	if len(sorted) == 1 {
		return sorted[0]
	}
	position := q * float64(len(sorted)-1)
	lower := int(math.Floor(position))
	if lower >= len(sorted)-1 {
		return sorted[len(sorted)-1]
	}
	weight := position - float64(lower)
	return sorted[lower]*(1-weight) + sorted[lower+1]*weight
}

// verdictSet 构造判定成立集合。
func verdictSet(verdicts ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(verdicts))
	for _, verdict := range verdicts {
		set[verdict] = struct{}{}
	}
	return set
}

// truncate 按字符边界截断长文本并追加省略号。
func truncate(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}
