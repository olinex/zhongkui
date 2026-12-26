// 本文件以 Settings 结构声明全部可调参数的分组、类型与顺序，并提供解码、单键校验与跨字段
// 关系校验。
package config

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"

	govalidator "github.com/go-playground/validator/v10"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// Text 是多行文本参数（提示词原文等）的值类型：与 string 同内核，仅用于让注册表派生
// kind=text，前端据此渲染多行输入框。
type Text string

// Settings 是全部可调参数的确定性声明：分组结构体名（小写）即参数分组，字段声明顺序即
// 注册表顺序（即前端展示顺序），字段类型即参数类型，key 标签即库内参数键。单键取值与同组
// 关系由 binding 标签声明并随 validator.Check 一次性校验；标签无法表达的约束见 DecodeSettings。
type Settings struct {
	// Agent Agent 对话的提示词、消息分节标题与上下文截断
	Agent AgentSettings
	// Retrieval 混合检索融合与 LLM 重排
	Retrieval RetrievalSettings
	// Session 会话上下文注入上限
	Session SessionSettings
	// Context 上下文预算占比与各类预留
	Context ContextSettings
	// Memory 长期记忆与会话摘要
	Memory MemorySettings
	// Chunking 切片模式与 token 预算
	Chunking ChunkingSettings
	// Eval RAG 评估 judge 提示词与参数
	Eval EvalSettings
	// Sanitize 业务数据注入前的清洗限界
	Sanitize SanitizeSettings
	// Skill 技能的正文长度上限
	Skill SkillSettings
}

// AgentSettings 是 agent 分组的参数：Agent 对话的提示词、消息分节标题与上下文截断。
type AgentSettings struct {
	// SystemPrompt 结构化对话 Agent 的系统提示词
	SystemPrompt Text `key:"agent.systemPrompt" binding:"required"`
	// GeneralSystemPrompt 通用对话 Agent 的系统提示词，要求直接输出 Markdown 正文
	GeneralSystemPrompt Text `key:"agent.generalSystemPrompt" binding:"required"`
	// AuditLevelSystemPrompt 客户端工具调用「审核重要级」评估器的系统提示词，要求仅输出 JSON
	AuditLevelSystemPrompt Text `key:"agent.auditLevelSystemPrompt" binding:"required"`
	// AuditFallback 审核分级模型（flash 档位）不可用时的降级策略：followValve 按会话阀门判定，
	// forceMust 一律升级为人工审核；取值类型归契约包（contract.AuditFallbackStrategy）
	AuditFallback contract.AuditFallbackStrategy `key:"agent.auditFallback"`
	// McpCatalogTTLSeconds MCP 工具清单与会话的缓存有效期（秒）：重建运行时在有效期内复用已握手的
	// 会话与已取回的工具，不再全量拨号；0 表示不缓存（每次重建重新拨号）
	McpCatalogTTLSeconds int `key:"agent.mcpCatalogTTLSeconds" binding:"gte=0"`
	// SkillReserveTokens 技能正文在上下文预算中的预留 token 上限：本轮技能段的估算占用按此封顶，
	// 同时也是创建技能时正文估算 token 的上限
	SkillReserveTokens int `key:"agent.skillReserveTokens" binding:"gte=0"`
	// PromptOptimizeSystemPrompt 提示词优化（把用户诉求改写为更清晰提问）的系统提示词
	PromptOptimizeSystemPrompt Text `key:"agent.promptOptimizeSystemPrompt" binding:"required"`
	// NextStepsSystemPrompt 回答完成后生成「推荐的下一步」的系统提示词，要求仅输出 JSON
	NextStepsSystemPrompt Text `key:"agent.nextStepsSystemPrompt" binding:"required"`
	// NextStepsEnabled 是否在每条回答完成后自动生成「推荐的下一步」
	NextStepsEnabled bool `key:"agent.nextStepsEnabled"`
	// DefaultSlot 未显式指定档位时的默认对话档位：直接使用 models.Slot，取值清单为 llmSlot
	// 枚举类的对话档位子集（embedding 不可作默认档位），取值空间登记见 params.go 的
	// externalValueSpaces
	DefaultSlot models.Slot `key:"agent.defaultSlot"`
	// MaxToolRounds 工具调用循环的最大轮数：人工审批 / 问卷挂起后的续跑重新计数
	MaxToolRounds int `key:"agent.maxToolRounds"`
	// RunDetachGraceSeconds 驻留运行退订宽限秒数；<=0 表示关闭自动取消
	RunDetachGraceSeconds int `key:"agent.runDetachGraceSeconds"`
	// LlmTimeoutRetryEnabled 非流式模型调用是否在超时时自动重试
	LlmTimeoutRetryEnabled bool `key:"agent.llmTimeoutRetryEnabled"`
	// LlmTimeoutRetryMaxRetries 超时重试的最大次数（不含首次请求）
	LlmTimeoutRetryMaxRetries int `key:"agent.llmTimeoutRetryMaxRetries"`
	// LlmTimeoutRetryMultiplier 超时重试的截止时间倍数；<=0 时按 2 处理
	LlmTimeoutRetryMultiplier int `key:"agent.llmTimeoutRetryMultiplier"`
}

// RetrievalSettings 是 retrieval 分组的参数：混合检索融合与 LLM 重排。
type RetrievalSettings struct {
	// MaxTopK 注入上下文的检索命中条数上限：自适应开启时它是 CAR 动态条数的上限，关闭时是
	// 固定条数；必须为正数
	MaxTopK int `key:"retrieval.maxTopK" binding:"gt=0"`
	// AdaptiveTopK 是否按候选分数分布自适应决定本次条数（CAR）：开启时由一维聚类与相对阈值
	// 收敛，允许为 0（无相关切片）；关闭时固定取 MaxTopK 条
	AdaptiveTopK bool `key:"retrieval.adaptiveTopK"`
	// AdaptiveScoreRatio 自适应条数的相对分数阈值（0, 1]：簇间差距不足时保留不低于
	// 「最高分 × 本值」的候选
	AdaptiveScoreRatio float64 `key:"retrieval.adaptiveScoreRatio" binding:"gte=0,lte=1"`
	// AdaptiveMinClusterGap 自适应条数判定「分数断层」的簇间相对中心差下限 [0, 1]：(高中心-
	// 低中心)/高中心 低于本值时视为分数连续、无可分辨断层，改按 AdaptiveScoreRatio 相对阈值回落；
	// 调高会让更多查询走回落分支，调低会让更多查询直接取高簇条数
	AdaptiveMinClusterGap float64 `key:"retrieval.adaptiveMinClusterGap" binding:"gte=0,lte=1"`
	// Candidates 向量路与关键词路各自的候选条数
	Candidates int `key:"retrieval.candidates"`
	// Paths 一次检索执行哪些路（hybrid / vector / keyword）：hybrid 同时跑向量路与关键词路并融合；
	// keyword 单路不调用 embedding 模型（embedding 不可用时的降级口径，也用于召回诊断）；
	// vector 单路丢弃中文关键词召回，仅在确知语料以语义匹配为主时使用。分路基准与召回诊断
	// 可经 knowledge.WithSearchPaths 按次覆盖，不改变本参数
	Paths RetrievalPaths `key:"retrieval.paths"`
	// Fusion 融合策略：直接使用融合算法包的类型 retrieval.FusionStrategy（rrf / weighted），
	// 取值空间登记见 params.go 的 externalValueSpaces
	Fusion retrieval.FusionStrategy `key:"retrieval.fusion"`
	// FineRerank 是否开启精细重排：融合负责粗粒度排序（rrf / weighted 由 retrieval.fusion 决定），
	// 本开关独立控制融合之后是否再用 flash 档位模型对候选精排；出厂关闭
	FineRerank bool `key:"retrieval.fineRerank"`
	// WeightVector 向量路权重（weighted 融合使用），不得为负
	WeightVector float64 `key:"retrieval.weightVector" binding:"gte=0"`
	// WeightKeyword 关键词路权重（weighted 融合使用），不得为负
	WeightKeyword float64 `key:"retrieval.weightKeyword" binding:"gte=0"`
	// RerankSystemPrompt LLM 重排的系统提示词
	RerankSystemPrompt Text `key:"retrieval.rerankSystemPrompt" binding:"required"`
	// RerankSnippetLimit 重排提示词中单条候选的截断长度
	RerankSnippetLimit int `key:"retrieval.rerankSnippetLimit"`
	// RerankTemperature LLM 重排的采样温度
	RerankTemperature float64 `key:"retrieval.rerankTemperature"`
	// MinRelevanceScore 最终结果的相关度阈值（0, 1]：分数低于该值的命中被丢弃，全部丢弃时结果集
	// 标记为低置信度并记录指标；0 表示关闭阈值（保留全部 TopK）。阈值作用于融合后的分数，
	// rrf 融合分数量级远小于 1，故与 rrf 搭配时应取很小的值或改用 weighted 融合
	MinRelevanceScore float64 `key:"retrieval.minRelevanceScore" binding:"gte=0,lte=1"`
	// MinVectorSimilarity 向量路最高分的相似度下限（0, 1]：最高分低于该值时结果集标记为低置信度，
	// 提示模型不要据此编造答案；0 表示关闭该判据。它是绝对量级、须按 embedding 模型定标（换模型
	// 后重新定标），与作用于融合分的 MinRelevanceScore 相互独立；关键词单路没有余弦分数，仍按
	// 分数分布判据兜底
	MinVectorSimilarity float64 `key:"retrieval.minVectorSimilarity" binding:"gte=0,lte=1"`
	// KeywordWindow 关键词路严格层的窗口二元组数（2–8）：窗口内允许漏一个二元组，数值越大判定
	// 越宽松；它只影响查询串构造（排序加权），不改变索引
	KeywordWindow int `key:"retrieval.keywordWindow" binding:"gte=2,lte=8"`
	// KeywordRelaxed 关键词路是否启用宽松召回层：true（默认）时宽松层负责过滤召回、严格层只做
	// 排序加权；false 时只用严格层过滤与排序（召回更窄），作为对照口径与回滚开关
	KeywordRelaxed bool `key:"retrieval.keywordRelaxed"`
	// KeywordScanLimit 关键词路参与排序的命中行数上限：该路耗时随命中行数线性增长（20 万行约
	// 1.5s），命中行数超过上限即放弃本路，使耗时与语料规模脱钩。取值越大越能覆盖大语料，代价是
	// 延迟线性上升；0 表示取内置默认值
	KeywordScanLimit int `key:"retrieval.keywordScanLimit" binding:"gte=0,lte=100000"`
	// KeywordTimeoutMs 关键词路 SQL 的语句超时（毫秒）：超时即放弃该路并降级为其余路径的结果
	// （记录 knowledge.keyword.timeout_total，检索本身不失败）；0 表示不设超时。它是「命中率低
	// 但租户极大」这类无法被候选上限覆盖的场景的延迟兜底
	KeywordTimeoutMs int `key:"retrieval.keywordTimeoutMs" binding:"gte=0,lte=5000"`
	// QueryRewriteEnabled 是否在检索前用 flash 档位把查询改写为少量变体并做多查询融合：出厂关闭，
	// 关闭时不发起任何模型调用、检索口径与未引入本能力时逐项一致
	QueryRewriteEnabled bool `key:"retrieval.queryRewriteEnabled"`
	// QueryRewriteVariants 查询变体上限（含原查询，1–4）：原查询始终保留且排第一，其余为模型改写
	QueryRewriteVariants int `key:"retrieval.queryRewriteVariants" binding:"gte=1,lte=4"`
	// QueryRewriteSystemPrompt 查询改写的系统提示词：要求模型只输出 JSON 字符串数组
	QueryRewriteSystemPrompt Text `key:"retrieval.queryRewriteSystemPrompt" binding:"required"`
	// QueryRewriteTemperature 查询改写的采样温度
	QueryRewriteTemperature float64 `key:"retrieval.queryRewriteTemperature" binding:"gte=0,lte=2"`
	// QueryRewriteTimeoutMs 查询改写的单次调用超时（毫秒）：超时即回落为原查询并记录降级；
	// 0 表示不设超时
	QueryRewriteTimeoutMs int `key:"retrieval.queryRewriteTimeoutMs" binding:"gte=0,lte=5000"`
}

// SessionSettings 是 session 分组的参数：会话上下文注入上限。
type SessionSettings struct {
	// MaxContextBytes 注入上下文的字节上限
	MaxContextBytes int `key:"session.maxContextBytes"`
	// TopicSystemPrompt 会话短主题生成的系统提示词
	TopicSystemPrompt Text `key:"session.topicSystemPrompt" binding:"required"`
	// MaxUserTurns 会话的交互轮次上限；<=0 视为不设上限
	MaxUserTurns int `key:"session.maxUserTurns"`
	// MaxSessions 会话数量上限（每租户每用户的活跃普通会话数）；<=0 视为不设上限
	MaxSessions int `key:"session.maxSessions"`
}

// ContextSettings 是 context 分组的参数：上下文预算的占比与各类预留。预算公式为
// 「档位容量 × 占比 − 固定开销 − 输出预留 − 工具结果预留」，历史窗口与自动压缩按该预算规划。
type ContextSettings struct {
	// BudgetRatio 预算占比（0, 1]：档位容量按该比例折算为可用于历史与本轮提问的预算
	BudgetRatio float64 `key:"context.budgetRatio" binding:"gt=0,lte=1"`
	// OutputReserveTokens 每次模型调用预留的输出 token，从预算中扣除
	OutputReserveTokens int `key:"context.outputReserveTokens" binding:"gt=0"`
	// ToolResultReserveTokens 回合内工具结果累积预留的 token，从预算中扣除
	ToolResultReserveTokens int `key:"context.toolResultReserveTokens" binding:"gt=0"`
	// ToolResultTrimBytes 单条工具结果注入模型上下文前的字节上限，超限按结构化裁剪保留 JSON 骨架
	ToolResultTrimBytes int `key:"context.toolResultTrimBytes" binding:"gt=0"`
	// RetainToolRounds 运行期降级时原样保留的最近工具轮数
	RetainToolRounds int `key:"context.retainToolRounds" binding:"gt=0"`
}

// MemorySettings 是 memory 分组的参数：长期记忆与会话摘要。
type MemorySettings struct {
	// Enabled 长期记忆总开关：关闭时跳过记忆检索与注入
	Enabled bool `key:"memory.enabled"`
	// TopK 注入提示词的记忆条数
	TopK int `key:"memory.topK"`
	// Candidates 向量路与关键词路各自的候选条数
	Candidates int `key:"memory.candidates"`
	// MaxItems 注入条数的硬上限
	MaxItems int `key:"memory.maxItems"`
	// MaxItemBytes 单条记忆注入的字节上限，超出部分被截断
	MaxItemBytes int `key:"memory.maxItemBytes"`
	// DedupeThreshold 语义去重 / 合并阈值（余弦相似度）
	DedupeThreshold float64 `key:"memory.dedupeThreshold"`
	// SummarySystemPrompt 会话滚动摘要的系统提示词
	SummarySystemPrompt Text `key:"memory.summarySystemPrompt" binding:"required"`
	// EvictedMessageByteLimit 滚动摘要与记忆抽取提示词中单条被折叠消息正文的字节上限
	EvictedMessageByteLimit int `key:"memory.evictedMessageByteLimit"`
	// ExtractSystemPrompt 压缩时抽取长期记忆的系统提示词
	ExtractSystemPrompt Text `key:"memory.extractSystemPrompt" binding:"required"`
	// ExtractMaxItems 单次压缩最多抽取的记忆条数
	ExtractMaxItems int `key:"memory.extractMaxItems"`
}

// ChunkingSettings 是 chunking 分组的参数：切片模式与 token 预算（合格区间 256-512 token）。
// 预算之间的三条关系用同组字段比较标签表达：接缝重叠小于上限、下限不超过上限、语义窗口
// 大于上限。
type ChunkingSettings struct {
	// Mode 切片模式（structural / recursive / semantic），取值类型归分块器包（llm.ChunkMode）
	Mode llm.ChunkMode `key:"chunking.mode"`
	// SizeTokens 单个分块的 token 预算上限，必须为正数
	SizeTokens int `key:"chunking.sizeTokens" binding:"gt=0"`
	// OverlapTokens 相邻分块的接缝重叠 token 数，须小于 SizeTokens
	OverlapTokens int `key:"chunking.overlapTokens" binding:"gte=0,ltfield=SizeTokens"`
	// MinSizeTokens 单个分块的 token 预算下限，须不大于 SizeTokens
	MinSizeTokens int `key:"chunking.minSizeTokens" binding:"gte=0,ltefield=SizeTokens"`
	// SemanticWindowTokens 语义模式单次模型调用的输入窗口预算，须大于 SizeTokens
	SemanticWindowTokens int `key:"chunking.semanticWindowTokens" binding:"gtfield=SizeTokens"`
	// SemanticSystemPrompt 语义模式的系统提示词（要求仅输出断点 JSON）
	SemanticSystemPrompt Text `key:"chunking.semanticSystemPrompt" binding:"required"`
}

// EvalSettings 是 eval 分组的参数：RAG 评估 judge 提示词与参数。
type EvalSettings struct {
	// AnswerSystemPrompt 回答质量评估的系统提示词
	AnswerSystemPrompt Text `key:"eval.answerSystemPrompt" binding:"required"`
	// ChunkRelevanceSystemPrompt 分块相关性评估的系统提示词
	ChunkRelevanceSystemPrompt Text `key:"eval.chunkRelevanceSystemPrompt" binding:"required"`
	// ClaimsSystemPrompt 答案声明拆解与核验的系统提示词
	ClaimsSystemPrompt Text `key:"eval.claimsSystemPrompt" binding:"required"`
	// ReverseQuestionsSystemPrompt 反向问题生成（由分块反推问题）的系统提示词
	ReverseQuestionsSystemPrompt Text `key:"eval.reverseQuestionsSystemPrompt" binding:"required"`
	// SuggestionsSystemPrompt 生成检索试运行改进建议的系统提示词
	SuggestionsSystemPrompt Text `key:"eval.suggestionsSystemPrompt" binding:"required"`
	// ReverseQuestionCount 每个分块生成的反向问题条数
	ReverseQuestionCount int `key:"eval.reverseQuestionCount"`
	// SnippetLimit 评估提示词中单条候选的截断长度
	SnippetLimit int `key:"eval.snippetLimit"`
}

// SanitizeSettings 是 sanitize 分组的参数：业务数据注入前的清洗限界。
type SanitizeSettings struct {
	// MaxItems 单次注入的业务数据条目上限
	MaxItems int `key:"sanitize.maxItems"`
	// MaxBytes 单次注入的业务数据字节上限
	MaxBytes int `key:"sanitize.maxBytes"`
}

// SkillSettings 是 skill 分组的参数：技能正文的长度上限。
type SkillSettings struct {
	// MaxContentRunes 技能正文的 rune 数上限（创建 / 更新技能时校验）
	MaxContentRunes int `key:"skill.maxContentRunes" binding:"gt=0"`
}

// DecodeSettings 把 agent_params 的「参数键 → 库内文本」映射收敛为类型化 Settings，并在同一次
// 调用内完成全部校验：逐键解析（类型与封闭取值）、binding 标签（必填与同组关系），以及无法用
// 标签表达的「融合权重不同时为零」。任一不满足即返回英文错误（含参数键），供启动期强校验与
// 参数写入接口复用。
func DecodeSettings(values map[string]string) (Settings, error) {
	var settings Settings
	target := reflect.ValueOf(&settings).Elem()
	for _, field := range fields {
		literal, ok := values[field.key]
		if !ok || literal == "" {
			return Settings{}, errors.Newf("ai: agent parameter %q is missing in the database", field.key)
		}
		kind, _ := scalarKindOf(field.spec.Kind)
		parsed, err := utils.ParseScalar(kind, literal)
		if err != nil {
			return Settings{}, errors.Newf("ai: parameter %q is not a valid %s: %q", field.key, string(field.spec.Kind), literal)
		}
		if !OptionAllowed(field.spec, literal) {
			return Settings{}, errors.Newf("ai: parameter %q is not one of %s: %q", field.key,
				strings.Join(field.spec.Options, ", "), literal)
		}
		fieldValue := target.FieldByIndex(field.index)
		fieldValue.Set(reflect.ValueOf(parsed).Convert(fieldValue.Type()))
	}
	if err := validator.Check(&settings); err != nil {
		return Settings{}, describeValidation(err)
	}
	// 融合权重允许单侧为零，但不允许同时为零：weighted 融合按两者加权，双零会让所有融合分为零；
	// 该约束是「两字段之和不为零」，validator 标签无法表达，故在此显式判断。
	if settings.Retrieval.WeightVector == 0 && settings.Retrieval.WeightKeyword == 0 {
		return Settings{}, errors.New("ai: retrieval.weightVector and retrieval.weightKeyword must not both be zero")
	}
	return settings, nil
}

// describeValidation 把校验错误渲染为「参数键 + 标签表达式」的英文错误：同一结构体的不同分组
// 存在重名字段（如 TopK、MaxItems），故一律按结构体命名空间映射回参数键，不按字段名。
func describeValidation(err error) error {
	var validationErrors govalidator.ValidationErrors
	if !errors.As(err, &validationErrors) {
		return errors.WithStack(err)
	}
	parts := make([]string, 0, len(validationErrors))
	for _, fieldError := range validationErrors {
		rule := fieldError.Tag()
		if param := fieldError.Param(); param != "" {
			rule += "=" + param
		}
		parts = append(parts, fmt.Sprintf("parameter %q violates %q", keyOfNamespace(fieldError.StructNamespace()), rule))
	}
	return errors.Newf("ai: agent parameters are invalid: %s", strings.Join(parts, "; "))
}

// keyOfNamespace 把 validator 的结构体命名空间（如 Chunking.OverlapTokens）映射回参数键；
// 未登记的命名空间原样返回（注册表派生保证不会发生）。
func keyOfNamespace(namespace string) string {
	if key, ok := keyByNamespace[namespace]; ok {
		return key
	}
	return namespace
}

// promptContractTokens 是提示词正文禁止出现的代码侧协议片段：内联下一步标记、Go 模板动作、
// 未渲染痕迹与来源编号约定都属于代码固定段落，库内正文出现即说明提示词分层被打破。
var promptContractTokens = []string{"<!--next_steps", "{{", "<no value>", "[n]"}

// promptHardcodedLimitPatterns 匹配提示词正文里写死的数值上限：限制词后紧跟数字，或「数字 + 计量
// 单位」的条数 / 长度表述。条数与长度上限必须由代码按配置或契约常量注入，库内正文只描述口径。
var promptHardcodedLimitPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(不超过|最多|至多|上限|限制|控制在)[^\n。；]{0,8}?[0-9]+`),
	regexp.MustCompile(`[0-9]+\s*(个)?(字符|字节|字|条|次)`),
}

// PromptContractViolation 返回提示词正文违反分层契约的首个片段（解析标记 / 模板变量 / 未渲染痕迹 /
// 写死的数值上限），空串表示合规。参数写入接口据此在落库前拒绝，避免库内正文与代码固定段落各写
// 一份契约；出厂 fixture 由 params 守卫测试按同一函数校验。
func PromptContractViolation(value string) string {
	for _, token := range promptContractTokens {
		if strings.Contains(value, token) {
			return token
		}
	}
	for _, pattern := range promptHardcodedLimitPatterns {
		if match := strings.TrimSpace(pattern.FindString(value)); match != "" {
			return match
		}
	}
	return ""
}

// Params 是参数生效值的不可变视图：所有值在构造时已由 DecodeSettings 校验，读取期不再解析、
// 不再按键查表。调用方一律经 Get 取结构体后按字段读取（如 params.Get().Retrieval.TopK）。
type Params struct {
	// settings 已校验的参数生效值
	settings Settings
}

// NewParams 用已校验的参数结构构造读取器。
func NewParams(settings Settings) *Params {
	return &Params{settings: settings}
}

// Get 返回参数结构的副本；接收者为 nil（尚未装配参数）时返回零值，避免读取方各自判空。
func (p *Params) Get() Settings {
	if p == nil {
		return Settings{}
	}
	return p.settings
}
