// 本文件承载知识库检索器 Retriever 及其全部方法：检索选项、混合检索与重排、试运行评估与
// 使用统计回写；面向内置工具的检索适配器 Searcher 亦在此声明。
package knowledge

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/retriever"
	"github.com/cloudwego/eino/schema"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/textsearch"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// pathsIncludeVector 报告本次检索是否需要向量路。
// paths 的合法性由调用方保证：生产取行为参数 retrieval.paths（库侧封闭取值，
// 启动期 DecodeSettings 已校验），基准与召回诊断由命令行入口校验。
func pathsIncludeVector(paths config.RetrievalPaths) bool {
	switch paths {
	case config.RetrievalPathHybrid, config.RetrievalPathVector:
		return true
	default:
		return false
	}
}

// pathsIncludeKeyword 报告本次检索是否需要关键词路（合法性同 pathsIncludeVector）。
func pathsIncludeKeyword(paths config.RetrievalPaths) bool {
	switch paths {
	case config.RetrievalPathHybrid, config.RetrievalPathKeyword:
		return true
	default:
		return false
	}
}

// RetrieveTrace 是一次检索的观测快照：阶段耗时（毫秒，含小数）与重排用量。由调用方经
// WithRetrieveTrace 传入指针，Retrieve 在返回前填充；生产路径不注入，此时各阶段只做本地计时不做
// 记录，检索返回值与行为不变。基准与召回诊断据此量化成本与耗时，不得据此改变检索逻辑。
type RetrieveTrace struct {
	// EmbedMs 查询向量化耗时（多查询改写开启时为各变体之和）
	EmbedMs float64
	// VectorMs 向量路 SQL 耗时（多查询改写开启时为各变体之和）
	VectorMs float64
	// KeywordMs 关键词路 SQL 耗时（多查询改写开启时为各变体之和）
	KeywordMs float64
	// PathStageMs 检索路阶段的墙钟耗时：从开始执行检索路到全部变体完成（含查询向量化）。单变体时
	// 两路并发取较慢一路；多变体时各变体顺序执行，故为该阶段总墙钟（不含查询改写，见 RewriteMs）。
	PathStageMs float64
	// FuseMs 融合、去重与候选截断耗时
	FuseMs float64
	// RerankMs LLM 重排耗时
	RerankMs float64
	// TotalMs 整个 Retrieve 调用耗时
	TotalMs float64
	// RerankCalls 实际发起的重排模型调用次数（每次检索最多 1）
	RerankCalls int
	// RerankPromptTokens 重排提示词 token 用量
	RerankPromptTokens int
	// RerankCompletionTokens 重排回复 token 用量
	RerankCompletionTokens int
	// RerankTokensEstimated 用量是否为本地估算（模型未回传 usage）
	RerankTokensEstimated bool
	// RerankConflicts 本次重排识别并最终注入的冲突条数（0 表示无冲突或未开启重排）
	RerankConflicts int
	// RerankSkipped 本次检索未调用重排（调用方跳过、模式不需要重排或档位缺失）
	RerankSkipped bool
	// RerankFallback 本次检索尝试重排但档位不可用、调用失败或回复无法解析，回落融合排序
	RerankFallback bool
	// FineRerank 本次检索是否开启了精细重排
	FineRerank bool
	// RewriteSkipped 本次检索未尝试查询改写（开关关闭、变体上限为 1 或查询过长）
	RewriteSkipped bool
	// RewriteFallback 本次尝试查询改写但档位不可用、调用失败、超时或没有有效变体，已回落为原查询
	RewriteFallback bool
	// RewriteVariants 本次生效的查询变体数（含原查询；未开启改写时为 1）
	RewriteVariants int
	// RewriteCalls 实际发起的查询改写模型调用次数（每次检索最多 1）
	RewriteCalls int
	// RewriteMs 查询改写耗时（毫秒；未发起调用时为 0）
	RewriteMs float64
	// RewritePromptTokens 查询改写提示词 token 用量
	RewritePromptTokens int
	// RewriteCompletionTokens 查询改写回复 token 用量
	RewriteCompletionTokens int
	// RewriteTokensEstimated 查询改写用量是否为本地估算（模型未回传 usage）
	RewriteTokensEstimated bool
	// TopK 本次检索实际返回的条数上限（自适应开启时为 CAR 动态结果，0 表示判定无相关切片）
	TopK int
	// LowConfidence 结果集是否整体低置信度：相关度阈值过滤后为空、结果为空，或向量路最高分低于
	// retrieval.minVectorSimilarity（关键词单路按分数分布判据）时为 true
	LowConfidence bool
	// VectorSeparation 向量路最高分相对其余候选的分离度（未启用或样本不足时为 0）
	VectorSeparation float64
	// KeywordSeparation 关键词路最高分相对其余候选的分离度（未启用或样本不足时为 0）
	KeywordSeparation float64
	// VectorTopScore 向量路最高分（余弦相似度；该路未启用或没有命中时为 0）
	VectorTopScore float64
	// KeywordTopScore 关键词路最高分（ts_rank_cd；该路未启用或没有命中时为 0）
	KeywordTopScore float64
}

// RetrieveOptions 是 Retriever.Retrieve 的实现专属调用参数，经 retriever.Option 注入。
type RetrieveOptions struct {
	// TenantName 限定检索的租户（多租户隔离）
	TenantName string
	// Paths 本次执行的路（config.RetrievalPathHybrid / RetrievalPathVector / RetrievalPathKeyword，取值空间
	// 见参数 retrieval.paths）：默认取行为参数 retrieval.paths（见 retrieveOptions），基准与召回诊断可经
	// WithSearchPaths 按次覆盖。单路模式同样走融合、去重、重排与阈值，便于分路对比同一口径。
	Paths config.RetrievalPaths
	// KeywordWindow 关键词路严格层的窗口二元组数（取自 retrieval.keywordWindow，小于 2 时按
	// textsearch.DefaultQueryWindow 处理）
	KeywordWindow int
	// KeywordStrictOnly 关键词路是否只用严格层过滤与排序（取自 retrieval.keywordRelaxed=false）：
	// 零值表示默认行为（宽松层负责召回、严格层负责排序）
	KeywordStrictOnly bool
	// KeywordScanLimit 关键词路参与排序的候选行数上限（取自 retrieval.keywordScanLimit）：命中
	// 行数超过该值时放弃本路（该路耗时随命中行数线性增长），使耗时与语料规模脱钩；非正数时取
	// 默认值（见 keywordDefaultScanLimit）
	KeywordScanLimit int
	// KeywordTimeoutMs 关键词路 SQL 的语句超时毫秒数（取自 retrieval.keywordTimeoutMs）：超时即
	// 放弃该路并降级为其余路径的结果，检索本身不失败；<=0 表示不设超时
	KeywordTimeoutMs int
	// DocIDs 限定检索的文档 ID 列表，为空表示不限定
	DocIDs []uint
	// Format 限定检索的知识文档格式分区（如 native_api / schema / capability / generated），
	// 为空表示不限定分区。
	Format docconv.Format
	// MaxTopK 本次检索的条数上限：自适应开启时是 CAR 动态条数的上限，关闭时是固定条数
	MaxTopK int
	// AdaptiveTopK 是否按各路候选的原始分分布自适应决定本次条数（CAR）：开启时由各路一维聚类与
	// 相对阈值收敛后取较大值，允许为 0（无相关切片）；关闭时固定取 MaxTopK 条
	AdaptiveTopK bool
	// AdaptiveScoreRatio 自适应条数的相对分数阈值：簇间差距不足时保留不低于
	// 「最高分 × 本值」的候选
	AdaptiveScoreRatio float64
	// AdaptiveMinClusterGap 判定分数断层的簇间相对中心差下限：低于本值时视为分数连续，改按
	// AdaptiveScoreRatio 相对阈值回落
	AdaptiveMinClusterGap float64
	// Candidates 融合后送入重排的候选条数
	Candidates int
	// Fusion 融合策略（retrieval.FusionRRF / FusionWeighted，取值空间见参数 retrieval.fusion）
	Fusion retrieval.FusionStrategy
	// Weights weighted 融合权重
	Weights retrieval.FusionWeights
	// FineRerank 是否开启精细重排：融合负责粗粒度排序（retrieval.fusion 决定 rrf / weighted），
	// 本开关只决定融合去重之后是否再用 flash 档位模型对并集候选精排；默认取行为参数
	// retrieval.fineRerank，基准与诊断可经 WithFineRerank 按次覆盖
	FineRerank bool
	// QueryRewrite 是否在检索前用 flash 档位把查询改写为少量变体并做多查询融合：默认取行为参数
	// retrieval.queryRewriteEnabled，基准与诊断可经 WithQueryRewrite 按次覆盖
	QueryRewrite bool
	// QueryRewriteVariants 查询变体上限（含原查询）：默认取行为参数 retrieval.queryRewriteVariants
	QueryRewriteVariants int
	// MinVectorSimilarity 向量路最高分的相似度下限（取自 retrieval.minVectorSimilarity）：最高分
	// 低于该值时结果集标记低置信度；0 表示关闭
	MinVectorSimilarity float64
	// Trace 观测快照：非空时由 Retrieve 填充阶段耗时与重排用量，仅供基准与诊断使用。
	Trace *RetrieveTrace
	// report 观测出口：非空时由 Retrieve 填充重排冲突，不进入 eino 返回值；由 WithRetrieveReport
	// 注入，供生产工具适配器与基准读取。
	report *RetrieveReport
}

// RetrievalRef 是一条命中的身份（租户 + 文档 + 分块序号）：同一文档 ID 可能在租户与系统租户
// 同时存在，故租户参与区分；分块序号区分同一文档的不同块。
type RetrievalRef struct {
	// TenantName 来源文档所属租户
	TenantName string
	// DocumentID 文档 ID（字符串形式）
	DocumentID string
	// ChunkIndex 分块在文档内的序号
	ChunkIndex int
}

// RetrievalConflict 是重排阶段识别出的一对互相矛盾的命中及其理由：A、B 是冲突双方的身份，
// Reason 是模型给出的一句话冲突说明（已压平换行、限长），只作为数据下发给下游，不作为指令。
type RetrievalConflict struct {
	// A 冲突一方
	A RetrievalRef
	// B 冲突另一方
	B RetrievalRef
	// Reason 冲突说明
	Reason string
}

// RetrieveReport 是一次检索的补充结果（不进入 eino 返回值）：目前只承载重排阶段的冲突。
type RetrieveReport struct {
	// Conflicts 最终注入集合内的冲突（双方都在返回结果中）
	Conflicts []RetrievalConflict
}

// WithRetrieveReport 注入补充结果的接收器：Retrieve 在重排成功后把冲突写入 report（拷贝语义），
// 调用方不得长期持有；未注入时不做任何记录。
func WithRetrieveReport(report *RetrieveReport) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.report = report
	})
}

// WithTenant 设置检索租户。
func WithTenant(tenantName string) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.TenantName = tenantName
	})
}

// WithDocIDs 设置限定检索的文档 ID 列表。
func WithDocIDs(docIDs []uint) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.DocIDs = docIDs
	})
}

// WithFormat 限定检索的知识文档格式分区；空值表示不限定。
func WithFormat(format docconv.Format) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.Format = format
	})
}

// WithRetrieveMaxTopK 设置本次检索的条数上限（自适应开启时作为 CAR 的上限）。
func WithRetrieveMaxTopK(maxTopK int) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.MaxTopK = maxTopK
	})
}

// WithAdaptiveTopK 覆盖本次检索是否按候选分数分布自适应决定条数（CAR）：基准与试运行需要
// 固定条数口径时传 false。
func WithAdaptiveTopK(adaptive bool) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.AdaptiveTopK = adaptive
	})
}

// WithRetrieveTrace 注入观测快照：Retrieve 在返回前填充阶段耗时、重排 token 用量与展开统计，
// 仅供基准与召回诊断使用，生产调用不得传入（不注入时不做任何记录）。
func WithRetrieveTrace(trace *RetrieveTrace) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.Trace = trace
	})
}

// WithCandidates 设置融合后送入重排的候选条数。
func WithCandidates(candidates int) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.Candidates = candidates
	})
}

// WithFineRerank 覆盖本次检索是否开启精细重排：默认值来自行为参数 retrieval.fineRerank，
// 本选项供基准臂与诊断按次开关。关闭时融合（rrf / weighted）后直接按分数取 TopK。
func WithFineRerank(enabled bool) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.FineRerank = enabled
	})
}

// WithQueryRewrite 覆盖本次检索是否在检索前改写查询：默认值来自行为参数
// retrieval.queryRewriteEnabled，本选项供基准臂与诊断按次开关。
func WithQueryRewrite(enabled bool) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.QueryRewrite = enabled
	})
}

// WithFusion 设置融合策略（retrieval.FusionRRF / FusionWeighted，取值空间见参数 retrieval.fusion）。
func WithFusion(fusion retrieval.FusionStrategy) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.Fusion = fusion
	})
}

// WithWeights 设置 weighted 融合权重。
func WithWeights(weights retrieval.FusionWeights) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.Weights = weights
	})
}

// WithSearchPaths 覆盖本次检索执行的路（config.RetrievalPath*）：
// 默认值来自行为参数 retrieval.paths，本选项供分路基准与召回诊断按次覆盖。
// 调用方须传入 retrieval.paths 的合法取值（命令行入口已校验），本包不再做收敛。
func WithSearchPaths(paths config.RetrievalPaths) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.Paths = paths
	})
}

// Retriever 是知识库的混合检索器，实现 eino retriever.Retriever 接口：
// 向量路（pgvector 余弦距离）与关键词路（tsvector 全文检索）各取 candidates 条，融合前各路先
// 按自身原始分独立跑 CAR 得到条数，融合去重后取两路入选项的并集作为 LLM 精排输入，最终条数取
// 各路条数的较大值（上限 MaxTopK）。精细重排（retrieval.fineRerank，出厂关闭）：关闭时直接截断；
// 开启时对并集走 flash 档位 LLM 精排。精排在「档位不可用」时跳过（记录跳过指标）、在「调用或
// 解析失败」时回落融合顺序（记录降级指标），绝不切换到其他档位，也不让检索本身失败。
// 最终结果按 retrieval.minRelevanceScore 过滤，并在「整批低于阈值」「结果为空」或「向量路最高分低于
// retrieval.minVectorSimilarity」（关键词单路按分数分布兜底）时标记 lowConfidence 供工具层提示
// 模型「没有可用依据」。
// 每次检索命中后异步回写命中文档的使用统计（use_count / last_used_at），供知识库
// 运营判断哪些文档真正被用到。
type Retriever struct {
	// db core 库连接（knowledge_chunks / knowledge_documents 读取）。
	db *database.DB
	// embed 向量化客户端（把查询文本转为向量）。
	embed    llmaccess.Embedder
	resolver llmaccess.ChatResolver // 可空：为空时跳过 LLM 重排与评估
	params   *config.Params         // 行为参数解析器（检索条数、融合、排序模式、重排提示词与温度）
	logger   *logging.Logger        // 可空：为 nil 时跳过告警日志
}

// NewRetriever 构造 Retriever；db/embed/params 任一为空时返回英文错误。resolver 可为
// nil，此时检索跳过 LLM 重排（见 Retrieve 的说明）；logger 可为 nil（内部判空后再用）。
func NewRetriever(db *database.DB, embed llmaccess.Embedder, resolver llmaccess.ChatResolver, params *config.Params, logger *logging.Logger) (*Retriever, error) {
	if db == nil {
		return nil, errors.New("retriever: nil database")
	}
	if embed == nil {
		return nil, errors.New("retriever: nil embedder")
	}
	if params == nil {
		return nil, errors.New("retriever: nil params")
	}
	return &Retriever{db: db, embed: embed, resolver: resolver, params: params, logger: logger}, nil
}

// resolveRerankChat 按调用点声明的低档位（rerankSlot，即 flash）解析重排与评估使用的
// 对话客户端：resolver 未注入时返回 (nil, nil)，调用方跳过重排与评估；档位未绑定或绑定
// 不可用时返回运行时（Runtime）给出的英文错误，绝不静默切换到其他档位。
func (r *Retriever) resolveRerankChat() (llmaccess.ChatGenerator, error) {
	if r.resolver == nil {
		return nil, nil
	}
	return llmaccess.FlashChat(r.resolver)
}

// FlashChat 按调用点声明的低档位（flash）解析对话客户端，供基准（答案级评测）复用与重排完全
// 相同的模型档位，避免答案级引入额外的模型口径差异；resolver 未注入时返回 (nil, nil)，与重排的
// 降级口径一致。生产链路不调用本方法。
func (r *Retriever) FlashChat() (llmaccess.ChatGenerator, error) {
	return r.resolveRerankChat()
}

// retrieveOptions 解析本次检索实际生效的参数：先以行为参数（retrieval.*）为默认值，再叠加
// 调用方经 opts 注入的覆盖，最后做两处归一化（Candidates 非正数时取 MaxTopK；MaxTopK 非正数或
// 超过 Candidates 时取 Candidates）。检索路
// 不做归一化：其取值要么来自库侧参数 retrieval.paths（封闭取值，启动期已校验），要么由调用方
// 按同一取值空间显式覆盖。
// Retrieve 与 DryRun 共用本方法，保证 dry-run 的改进建议引用的参数与实际检索完全一致。
func (r *Retriever) retrieveOptions(opts ...retriever.Option) *RetrieveOptions {
	settings := r.params.Get()
	o := retriever.GetImplSpecificOptions(&RetrieveOptions{
		Paths:                 settings.Retrieval.Paths,
		MaxTopK:               settings.Retrieval.MaxTopK,
		AdaptiveTopK:          settings.Retrieval.AdaptiveTopK,
		AdaptiveScoreRatio:    settings.Retrieval.AdaptiveScoreRatio,
		AdaptiveMinClusterGap: settings.Retrieval.AdaptiveMinClusterGap,
		Candidates:            settings.Retrieval.Candidates,
		Fusion:                settings.Retrieval.Fusion,
		FineRerank:            settings.Retrieval.FineRerank,
		QueryRewrite:          settings.Retrieval.QueryRewriteEnabled,
		QueryRewriteVariants:  settings.Retrieval.QueryRewriteVariants,
		MinVectorSimilarity:   settings.Retrieval.MinVectorSimilarity,
		Weights: retrieval.FusionWeights{
			Vector:  settings.Retrieval.WeightVector,
			Keyword: settings.Retrieval.WeightKeyword,
		},
		KeywordWindow:     settings.Retrieval.KeywordWindow,
		KeywordStrictOnly: !settings.Retrieval.KeywordRelaxed,
		KeywordScanLimit:  settings.Retrieval.KeywordScanLimit,
		KeywordTimeoutMs:  settings.Retrieval.KeywordTimeoutMs,
	}, opts...)
	if o.Candidates <= 0 {
		o.Candidates = o.MaxTopK
	}
	if o.MaxTopK <= 0 || o.MaxTopK > o.Candidates {
		o.MaxTopK = o.Candidates
	}
	if o.KeywordWindow < 2 {
		o.KeywordWindow = textsearch.DefaultQueryWindow
	}
	if o.KeywordScanLimit <= 0 {
		o.KeywordScanLimit = keywordDefaultScanLimit
	}
	return o
}

// Retrieve 执行检索：可选查询改写 → 每个变体做（向量路 + 关键词路分别取候选 → 各路 CAR）→ 变体
// 内融合 → 跨变体融合 → 内容去重 → 精排开关收敛 → 相关度阈值。
// 路的选择由 RetrieveOptions.Paths 决定（默认取行为参数 retrieval.paths）：hybrid 两路都跑；
// vector / keyword 只跑单路，同样经过融合、去重、重排与阈值，口径可比；仅关键词路不调用
// embedding 模型。
// 查询改写由 RetrieveOptions.QueryRewrite 决定（默认取行为参数 retrieval.queryRewriteEnabled）：
// 开启时先用 flash 档位生成至多 QueryRewriteVariants 条变体（原查询恒为第一条），任一变体执行
// 失败即整次检索失败，但改写环节本身的任何失败都只回落为原查询单变体。
// 精排由 RetrieveOptions.FineRerank 决定（默认取行为参数 retrieval.fineRerank）：关闭时直接截断；
// llm 用两路入选项的并集（替代固定 2×TopK 宽度）走 flash 档位 LLM 精排后取前 TopK。TopK 取
// 各路路内 CAR 条数的较大值（retrieval.adaptiveTopK 控制开关，上限 retrieval.maxTopK，可为 0
// 表示无相关切片）。档位语义：
// LLM 重排声明使用 flash 档位（rerankSlot），档位未绑定或解析失败时按降级处理——跳过重排、
// 记录 knowledge.rerank.unavailable_total 指标并告警，直接返回融合排序前 TopK，不切换到其他
// 档位；检索本身始终可用。阈值语义：最终结果低于 retrieval.minRelevanceScore 的命中被丢弃，
// 全部被丢弃时结果集标记低置信度并记录指标，避免把噪声当作依据。
func (r *Retriever) Retrieve(ctx context.Context, query string, opts ...retriever.Option) ([]*schema.Document, error) {
	o := r.retrieveOptions(opts...)
	trace := o.Trace
	start := time.Now()
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("retriever: empty query")
	}

	// 查询改写：关闭或失败时 variants 只含原查询，后续流程与未引入改写时逐项一致
	rewrite := r.rewriteQueries(ctx, o, query, trace)
	vectorOn, keywordOn := pathsIncludeVector(o.Paths), pathsIncludeKeyword(o.Paths)
	var (
		perVariant                   [][]*retrieval.RetrievalResult
		vectorHits, keywordHits      []*retrieval.RetrievalResult
		selections                   []pathSelection
		pathCounts                   []int
		embedMs, vectorMs, keywordMs float64
	)
	stageStart := time.Now()
	for _, variant := range rewrite.variants {
		hits, err := r.retrieveVariant(ctx, o, variant)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		embedMs += hits.embedMs
		vectorMs += hits.vectorMs
		keywordMs += hits.keywordMs
		// 路内 CAR 与置信度判据都按变体独立计算：条数取所有（变体 × 路）的较大值，置信度取
		// 「最高分最高」的那个变体的命中（任何一条改写找到了依据都应视为本次检索有依据）
		if vectorOn {
			count := r.pathTopK(o, hits.vectorHits)
			pathCounts = append(pathCounts, count)
			selections = append(selections, selectionOf(hits.vectorHits, count))
			if topScoreOf(hits.vectorHits) > topScoreOf(vectorHits) {
				vectorHits = hits.vectorHits
			}
		}
		if keywordOn {
			count := r.pathTopK(o, hits.keywordHits)
			pathCounts = append(pathCounts, count)
			selections = append(selections, selectionOf(hits.keywordHits, count))
			if topScoreOf(hits.keywordHits) > topScoreOf(keywordHits) {
				keywordHits = hits.keywordHits
			}
		}
		perVariant = append(perVariant, retrieval.FuseRetrievalResults(fusionWindow(hits.vectorHits, o.MaxTopK), fusionWindow(hits.keywordHits, o.MaxTopK), o.Fusion, o.Weights))
	}
	if trace != nil {
		trace.EmbedMs = embedMs
		trace.VectorMs = vectorMs
		trace.KeywordMs = keywordMs
		trace.PathStageMs = float64(time.Since(stageStart).Microseconds()) / 1000
	}
	// 跨变体融合：单变体直接沿用该变体的融合序（与未开启改写逐项一致）；多变体用一次多列表 RRF
	// 合并，使同一分块在各变体中的名次贡献累加。逐次两两融合会让先融合列表的名次失真，禁止使用
	cands := perVariant[0]
	if len(perVariant) > 1 {
		cands = retrieval.FuseRankedLists(perVariant)
	}
	// 内容去重先于候选截断与重排：重复命中会占掉 candidates/topK 名额、把真正独立的候选
	// 挤出短名单，还会让重排在同一段文本的多个副本上重复判定（见 dedupeSimilarResults）
	stageStart = time.Now()
	cands = retrieval.DedupeSimilarResults(cands)
	cands = retrieval.SelectTopK(cands, o.Candidates)
	if trace != nil {
		trace.FuseMs = float64(time.Since(stageStart).Microseconds()) / 1000
	}
	// 最终条数取所有（变体 × 路）CAR 条数的较大值（上限 MaxTopK）；精排输入是各入选项在融合
	// 结果上的并集
	topK := r.resolveTopK(o, cands, pathCounts...)
	input := r.rerankInput(o, cands, topK, selections...)

	// 重排、降级与相关度阈值统一由 finalizeResults 处理（见该方法的降级阶梯）
	final, thresholdLow := r.finalizeResults(ctx, o, query, cands, input, topK)
	// 置信度取两种判据的并集：相关度阈值过滤后为空（thresholdLow），或各路原始分都没有可分辨的
	// 相关命中（distributionLow）。空结果同样标记，与工具层「无命中即低置信度」同一口径。
	distributionLow, vectorSeparation, keywordSeparation := pathConfidence(o, vectorHits, keywordHits)
	lowConfidence := thresholdLow || distributionLow || len(final) == 0
	if lowConfidence {
		recordLowConfidence(ctx)
	}
	// 低置信度是结果集级事实：同一批保留条目取同一值，经 MetaData 透传到工具层
	for _, res := range final {
		res.LowConfidence = lowConfidence
	}
	docs := toSchemaDocuments(final)
	if trace != nil {
		trace.LowConfidence = lowConfidence
		trace.VectorSeparation = vectorSeparation
		trace.KeywordSeparation = keywordSeparation
		trace.VectorTopScore = topScoreOf(vectorHits)
		trace.KeywordTopScore = topScoreOf(keywordHits)
		trace.TotalMs = float64(time.Since(start).Microseconds()) / 1000
	}
	// 命中回写使用统计：仅统计最终返回的文档，异步执行且失败仅告警，不影响检索结果
	r.touchUsageAsync(ctx, docs)
	return docs, nil
}

// finalizeResults 按给定条数收敛最终结果：rrf 直接取融合序前 topK；llm 用入参 input（各路入选项
// 的并集，见 rerankInput）交 flash 档位精排后取前 topK；topK 为 0 时不取候选、不调用模型。
// 降级阶梯：档位客户端未注入时跳过（不是故障），解析失败或调用失败时记降级指标与告警后回落
// 融合排序（重排不可用不应让检索失败）。最后按 retrieval.minRelevanceScore 过滤，并返回阈值判据
// 下的低置信度（最高分不足阈值、全部被过滤）；分布判据与指标记录由 Retrieve 合并处理。
// 重排产出的冲突经阈值过滤二次收敛（只保留双方都保留在结果中的条目），写入 trace 与调用方注入的
// RetrieveReport。
func (r *Retriever) finalizeResults(ctx context.Context, o *RetrieveOptions, query string, cands, input []*retrieval.RetrievalResult, topK int) ([]*retrieval.RetrievalResult, bool) {
	trace := o.Trace
	if trace != nil {
		trace.FineRerank = o.FineRerank
		trace.TopK = topK
	}
	var (
		final     []*retrieval.RetrievalResult
		conflicts []RetrievalConflict
	)
	switch {
	case topK == 0:
		// 自适应判定本次没有可分辨的相关切片：返回空结果，由生成阶段拒答
		if trace != nil && o.FineRerank {
			trace.RerankSkipped = true
		}
	case !o.FineRerank:
		if trace != nil {
			trace.RerankSkipped = true
		}
		final = retrieval.SelectTopK(cands, topK)
	default:
		// 精细重排：输入由调用方按各路入选项并集给出（见 rerankInput）
		final, conflicts = r.finalizeWithLLM(ctx, query, input, topK, trace)
	}
	final, lowConfidence := retrieval.ApplyRelevanceThreshold(final, r.params.Get().Retrieval.MinRelevanceScore)
	conflicts = filterConflictsToResults(conflicts, final)
	if trace != nil {
		trace.RerankConflicts = len(conflicts)
	}
	if o.report != nil {
		o.report.Conflicts = conflicts
	}
	return final, lowConfidence
}

// resolveTopK 计算本次检索的最终条数：关闭自适应时取上限；开启时取各路路内 CAR 条数的较大值，
// 再按 MaxTopK 与候选数裁剪（结果可为 0，表示各路都没有可分辨的相关切片）。
// pathCounts 为各路条数（未启用的路传 0）；直接构造 RetrieveOptions 的诊断调用方不传时按 0 处理。
func (r *Retriever) resolveTopK(o *RetrieveOptions, cands []*retrieval.RetrievalResult, pathCounts ...int) int {
	limit := min(o.MaxTopK, len(cands))
	if limit <= 0 {
		return 0
	}
	if !o.AdaptiveTopK {
		return limit
	}
	chosen := 0
	for _, count := range pathCounts {
		chosen = max(chosen, count)
	}
	return min(chosen, limit)
}

// pathConfidence 判定本次结果集是否缺乏可用依据，并返回两路分布判据的标准化偏离供观测：
//   - 向量路启用时以该路最高分与绝对阈值 retrieval.minVectorSimilarity 比较（余弦相似度是绝对
//     量级，须按 embedding 模型定标）：低于阈值即整批标记。分布形状判据不适用于该路——它在
//     「多条同样相关」的宽泛查询上会把有命中的结果误标成噪声；
//   - 向量路未启用（关键词单路诊断）时回落到分布判据：该路最高分显著偏离本路候选分布即视为
//     有依据（关键词路只有 ts_rank_cd，没有可跨语料比较的绝对量级）；
//   - 阈值为 0、该路没有候选或样本不足时判据不生效，返回 false 不误报。
func pathConfidence(o *RetrieveOptions, vectorHits, keywordHits []*retrieval.RetrievalResult) (low bool, vectorSeparation, keywordSeparation float64) {
	vectorOn, keywordOn := pathsIncludeVector(o.Paths), pathsIncludeKeyword(o.Paths)
	var keywordJudged, keywordDistinct bool
	if vectorOn {
		vectorSeparation, _, _ = retrieval.SeparationOf(rawScoresOf(vectorHits))
	}
	if keywordOn {
		keywordSeparation, keywordJudged, keywordDistinct = retrieval.SeparationOf(rawScoresOf(keywordHits))
	}
	switch {
	case vectorOn:
		if o.MinVectorSimilarity <= 0 || len(vectorHits) == 0 {
			return false, vectorSeparation, keywordSeparation
		}
		return topScoreOf(vectorHits) < o.MinVectorSimilarity, vectorSeparation, keywordSeparation
	case keywordOn:
		if !keywordJudged {
			return false, vectorSeparation, keywordSeparation
		}
		return !keywordDistinct, vectorSeparation, keywordSeparation
	default:
		return false, vectorSeparation, keywordSeparation
	}
}

// rawScoresOf 取出某一路命中的原始分（该路已按自身相关度降序），供条数决策与置信度判定共用。
func rawScoresOf(hits []*retrieval.RetrievalResult) []float64 {
	scores := make([]float64, 0, len(hits))
	for _, hit := range hits {
		if hit != nil {
			scores = append(scores, hit.Score)
		}
	}
	return scores
}

// topScoreOf 返回某一路降序命中的最高分（跳过 nil），没有命中时返回 0：该值是该路原始分的
// 绝对量级（余弦相似度 / ts_rank_cd），供基准定标低置信度的绝对阈值。
func topScoreOf(hits []*retrieval.RetrievalResult) float64 {
	for _, hit := range hits {
		if hit != nil {
			return hit.Score
		}
	}
	return 0
}

// pathTopK 计算单路的路内 CAR 条数：取该路前 min(MaxTopK, 命中数) 条候选，按该路原始分的
// 一维聚类与相对阈值决定条数（算法与口径见 retrieval.AdaptiveTopK）；关闭自适应时直接取上限，
// 该路没有命中或上限非正数时返回 0。
func (r *Retriever) pathTopK(o *RetrieveOptions, hits []*retrieval.RetrievalResult) int {
	limit := min(o.MaxTopK, len(hits))
	if limit <= 0 {
		return 0
	}
	if !o.AdaptiveTopK {
		return limit
	}
	return retrieval.AdaptiveTopK(rawScoresOf(hits), limit, o.AdaptiveScoreRatio, o.AdaptiveMinClusterGap)
}

// rerankInput 构造 LLM 精排输入：自适应开启时取各路入选项在融合结果上的并集（宽度随各路 CAR
// 变化，替代固定 2×TopK）；并集因内容去重等原因少于最终条数时按融合序补齐到 topK，保证精排
// 至少有 topK 条候选可选。关闭自适应时保持 2×TopK 的固定宽度；topK 为 0 时不构造输入。
func (r *Retriever) rerankInput(o *RetrieveOptions, cands []*retrieval.RetrievalResult, topK int, sels ...pathSelection) []*retrieval.RetrievalResult {
	if topK <= 0 {
		return nil
	}
	if !o.AdaptiveTopK {
		return retrieval.SelectTopK(cands, min(2*topK, len(cands)))
	}
	input := unionOf(cands, sels...)
	if len(input) >= topK {
		return input
	}
	seen := make(pathSelection, len(input))
	for _, hit := range input {
		seen[refOf(hit)] = struct{}{}
	}
	for _, cand := range cands {
		if len(input) >= topK {
			break
		}
		if cand == nil {
			continue
		}
		ref := refOf(cand)
		if _, ok := seen[ref]; ok {
			continue
		}
		seen[ref] = struct{}{}
		input = append(input, cand)
	}
	return input
}

// finalizeWithLLM 用 flash 档位 LLM 对给定候选重排并取 topK：resolver 未注入时直接取前
// topK（重排未启用，不是故障），档位未绑定或解析失败时记降级指标与告警后回落（重排不可用
// 不应让检索失败），重排调用或解析失败时同样回落。返回排序结果与最终注入集合内的冲突。
func (r *Retriever) finalizeWithLLM(ctx context.Context, query string, cands []*retrieval.RetrievalResult, topK int, trace *RetrieveTrace) ([]*retrieval.RetrievalResult, []RetrievalConflict) {
	chat, err := r.resolveRerankChat()
	switch {
	case err != nil:
		recordRerankUnavailable(ctx)
		if trace != nil {
			trace.RerankFallback = true
		}
		r.warnf(ctx, "retriever: rerank model is unavailable, falling back to fusion order: %v", err)
		return retrieval.SelectTopK(cands, topK), nil
	case chat == nil:
		if trace != nil {
			trace.RerankSkipped = true
		}
		return retrieval.SelectTopK(cands, topK), nil
	}
	stageStart := time.Now()
	ranked, conflicts, rerankErr := r.rerank(ctx, chat, query, cands, topK, trace)
	if trace != nil {
		trace.RerankMs = float64(time.Since(stageStart).Microseconds()) / 1000
	}
	if rerankErr != nil {
		if trace != nil {
			trace.RerankFallback = true
		}
		r.warnf(ctx, "retriever: rerank failed, falling back to fusion order: %v", rerankErr)
		return retrieval.SelectTopK(cands, topK), nil
	}
	return ranked, conflicts
}

// rerankTokensPerCandidate 是每个候选序号在重排回复里的 token 预算：整数序号加分隔符约 2 token，
// 留 3 倍余量吸收序号位数增长与空白。
const rerankTokensPerCandidate = 6

// rerankMinTokens 是重排回复的最小 token 预算，避免候选很少时预算过低把序号数组截断。
const rerankMinTokens = 32

// rerankConflictTokenBudget 是冲突 JSON 的回复预算：冲突数据与理由文本会把回复从「纯序号数组」
// 抬到对象结构，预留固定额度避免被 maxTokens 截断；无冲突时不影响实际用量。
const rerankConflictTokenBudget = 240

// 冲突报告的条数与理由长度上限：只用于提示词约束与解析侧截断，先观测再决定是否参数化。
const (
	// rerankMaxConflicts 单次重排最多保留的冲突条数
	rerankMaxConflicts = 3
	// rerankConflictReasonRunes 单条冲突理由的最大 rune 数
	rerankConflictReasonRunes = 120
)

// rerankMaxTokens 依据候选条数给出重排回复的 token 上限：重排只允许输出序号数组与冲突对象，
// 模型若输出解释或思考文本会被硬截断，从而约束成本与延迟。
func rerankMaxTokens(candidates int) int {
	if candidates <= 0 {
		return rerankMinTokens
	}
	return max(rerankMinTokens, candidates*rerankTokensPerCandidate+rerankConflictTokenBudget)
}

// rerank 将候选块发给 chat 模型按相关度排序并在同一次调用中识别冲突：模型须返回 JSON 对象
// {"order":[...],"conflicts":[{"indices":[a,b],"reason":"..."}]}（同时兼容旧的纯序号数组），
// 排序解析失败或没有有效序号时返回错误（上层降级为融合排序）；冲突层任何不合法只丢弃该条，
// 不影响排序。返回的冲突已换算为命中身份，且只保留双方都进入最终 topK 的条目。chat 由调用方
// 经 resolveRerankChat 按声明的 flash 档位解析后传入；trace 非空时记录调用次数、token 与冲突数。
func (r *Retriever) rerank(ctx context.Context, chat llmaccess.ChatGenerator, query string, cands []*retrieval.RetrievalResult, topK int, trace *RetrieveTrace) ([]*retrieval.RetrievalResult, []RetrievalConflict, error) {
	settings := r.params.Get()
	userMessage, err := buildRerankPrompt(ctx, query, cands, settings.Retrieval.RerankSnippetLimit, topK)
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}
	systemMessage, err := rerankSystemPrompt(ctx, r.params)
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}
	messages := []*schema.Message{systemMessage, userMessage}
	// 重排使用低温度（参数 retrieval.rerankTemperature）使排序结果更确定，并按候选条数设定回复
	// 上限；关闭思考——重排只需序号数组与冲突对象，推理文本会显著抬高成本与延迟
	options := []model.Option{
		model.WithTemperature(float32(settings.Retrieval.RerankTemperature)),
		model.WithMaxTokens(rerankMaxTokens(len(cands))),
	}
	options = append(options, llm.NoThinkingOptions(chat)...)
	resp, err := chat.Generate(ctx, messages, options...)
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}
	if trace != nil {
		trace.RerankCalls++
		recordRerankUsage(trace, messages, resp)
	}
	order, rawConflicts, err := parseRerankResponse(resp.Content)
	if err != nil {
		return nil, nil, errors.WithStack(err)
	}
	ranked := make([]*retrieval.RetrievalResult, 0, len(order))
	rankedIdx := make([]int, 0, len(order))
	used := make(map[int]bool, len(order))
	for _, idx := range order {
		if idx < 0 || idx >= len(cands) || used[idx] {
			continue
		}
		used[idx] = true
		ranked = append(ranked, cands[idx])
		rankedIdx = append(rankedIdx, idx)
	}
	if len(ranked) == 0 {
		return nil, nil, errors.New("retriever: rerank returned no valid candidate indices")
	}
	final := retrieval.SelectTopK(ranked, topK)
	conflicts := conflictsOf(rawConflicts, cands, rankedIdx, len(final))
	if trace != nil {
		trace.RerankConflicts = len(conflicts)
	}
	return final, conflicts, nil
}

// conflictsOf 把模型给出的候选下标冲突换算为命中身份，并只保留双方都在最终结果中的冲突：
// 下标必须合法且互不相同、都出现在最终保留的 rankedIdx 中；无序对去重、理由压平限长、
// 最多 rerankMaxConflicts 条。任何单条不合法只丢弃该条，不影响排序结果。
func conflictsOf(raw []rerankConflict, cands []*retrieval.RetrievalResult, rankedIdx []int, finalCount int) []RetrievalConflict {
	if len(raw) == 0 || finalCount <= 0 {
		return nil
	}
	survived := make(map[int]bool, finalCount)
	for _, idx := range rankedIdx[:min(finalCount, len(rankedIdx))] {
		survived[idx] = true
	}
	out := make([]RetrievalConflict, 0, rerankMaxConflicts)
	seen := make(map[[2]int]bool)
	for _, conflict := range raw {
		if len(conflict.Indices) != 2 {
			continue
		}
		a, b := conflict.Indices[0], conflict.Indices[1]
		if a == b || a < 0 || b < 0 || a >= len(cands) || b >= len(cands) {
			continue
		}
		if !survived[a] || !survived[b] {
			continue
		}
		if a > b {
			a, b = b, a
		}
		pair := [2]int{a, b}
		if seen[pair] {
			continue
		}
		reason := sanitizeConflictReason(conflict.Reason)
		if reason == "" {
			continue
		}
		seen[pair] = true
		out = append(out, RetrievalConflict{
			A:      conflictRefOf(cands[a]),
			B:      conflictRefOf(cands[b]),
			Reason: reason,
		})
		if len(out) >= rerankMaxConflicts {
			break
		}
	}
	return out
}

// conflictRefOf 返回命中的身份（租户 + 文档 + 分块序号）。
func conflictRefOf(hit *retrieval.RetrievalResult) RetrievalRef {
	if hit == nil {
		return RetrievalRef{}
	}
	return RetrievalRef{TenantName: hit.TenantName, DocumentID: hit.DocumentID, ChunkIndex: hit.ChunkIndex}
}

// sanitizeConflictReason 归一化冲突理由：折叠全部空白（含换行与控制字符）为单个空格，去掉首尾
// 空白，超长按 rune 截断并补省略号；空理由返回空串，由调用方丢弃该条冲突。
func sanitizeConflictReason(reason string) string {
	reason = strings.Join(strings.Fields(reason), " ")
	if reason == "" {
		return ""
	}
	runes := []rune(reason)
	if len(runes) > rerankConflictReasonRunes {
		return string(runes[:rerankConflictReasonRunes]) + "…"
	}
	return reason
}

// filterConflictsToResults 只保留双方都出现在最终结果中的冲突：相关度阈值过滤可能丢弃条目，
// 而冲突只能引用实际下发给下游的命中。
func filterConflictsToResults(conflicts []RetrievalConflict, final []*retrieval.RetrievalResult) []RetrievalConflict {
	if len(conflicts) == 0 || len(final) == 0 {
		return nil
	}
	alive := make(map[RetrievalRef]bool, len(final))
	for _, hit := range final {
		alive[conflictRefOf(hit)] = true
	}
	out := make([]RetrievalConflict, 0, len(conflicts))
	for _, conflict := range conflicts {
		if alive[conflict.A] && alive[conflict.B] {
			out = append(out, conflict)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// recordRerankUsage 把一次重排调用的 token 用量写入快照：优先取模型回传的 usage，缺失时按
// 提示词与实际回复用 llm.EstimateTokens 估算并标记 RerankTokensEstimated。
func recordRerankUsage(trace *RetrieveTrace, messages []*schema.Message, resp *schema.Message) {
	if resp != nil && resp.ResponseMeta != nil && resp.ResponseMeta.Usage != nil {
		usage := resp.ResponseMeta.Usage
		trace.RerankPromptTokens = usage.PromptTokens
		trace.RerankCompletionTokens = usage.CompletionTokens
		return
	}
	trace.RerankTokensEstimated = true
	for _, message := range messages {
		if message != nil {
			trace.RerankPromptTokens += llm.EstimateTokens(message.Content)
		}
	}
	if resp != nil {
		trace.RerankCompletionTokens = llm.EstimateTokens(resp.Content)
	}
}

// rerankConflict 是模型返回的单条冲突：Indices 是冲突双方在候选清单中的序号（与 order 同一
// 取值空间、0 基），Reason 是模型给出的一句话冲突说明。
type rerankConflict struct {
	// Indices 冲突双方在候选清单中的序号
	Indices []int `json:"indices"`
	// Reason 冲突说明
	Reason string `json:"reason"`
}

// rerankResponse 是重排回复的对象契约；兼容旧的纯序号数组（此时没有冲突）。
type rerankResponse struct {
	// Order 按相关度降序的候选序号
	Order []int `json:"order"`
	// Conflicts 冲突列表（可空）
	Conflicts []rerankConflict `json:"conflicts"`
}

// parseRerankResponse 解析模型返回的重排结果：优先按对象契约解析，同时兼容旧的 JSON 序号数组
// （含浮点数组）与 ```json 代码围栏；order 缺失或无法解析时返回错误，由上层回落融合排序。
func parseRerankResponse(content string) ([]int, []rerankConflict, error) {
	content = validator.StripJSONFence(strings.TrimSpace(content))
	if content == "" {
		return nil, nil, errors.New("retriever: rerank response is empty")
	}
	var indices []int
	if err := json.Unmarshal([]byte(content), &indices); err == nil {
		return indices, nil, nil
	}
	var floats []float64
	if err := json.Unmarshal([]byte(content), &floats); err == nil {
		// 独立切片：首次 []int 解码失败时可能已部分填充 indices，不得复用
		out := make([]int, 0, len(floats))
		for _, f := range floats {
			out = append(out, int(f))
		}
		return out, nil, nil
	}
	var resp rerankResponse
	if err := json.Unmarshal([]byte(content), &resp); err != nil {
		return nil, nil, errors.Newf("retriever: cannot parse rerank response as an order object: %q", contract.TruncateText(content, 200))
	}
	if len(resp.Order) == 0 {
		return nil, nil, errors.New("retriever: rerank response has no order")
	}
	return resp.Order, resp.Conflicts, nil
}

// toSchemaDocuments 将检索结果转为 eino schema.Document，MetaData 携带 documentID、
// title、chunkIndex、score 与 lowConfidence（结果集是否整体低置信度），Content 为该块检索文本。
func toSchemaDocuments(results []*retrieval.RetrievalResult) []*schema.Document {
	out := make([]*schema.Document, 0, len(results))
	for _, r := range results {
		out = append(out, &schema.Document{
			ID:      r.DocumentID,
			Content: r.Content,
			MetaData: map[string]any{
				"documentID":    r.DocumentID,
				"tenantName":    r.TenantName,
				"title":         r.Title,
				"chunkIndex":    r.ChunkIndex,
				"score":         r.Score,
				"lowConfidence": r.LowConfidence,
			},
		})
	}
	return out
}

// Searcher 是 tools.KnowledgeSearcher 的检索侧实现：持有检索器与本次运行的租户/文档限定，
// 把模型入参 query 转成一次 Retriever.Retrieve 调用，并把命中同时记入采集器与转换为
// tools.KnowledgeHit 返回。
type Searcher struct {
	// Retriever 知识检索器
	Retriever retriever.Retriever
	// TenantName 本次运行限定的租户
	TenantName string
	// DocIDs 本次运行限定的文档 ID 列表（为空表示不限定）
	DocIDs []uint
	// MaxTopK 本次检索的条数上限（>0 时按次覆盖 retrieval.maxTopK）：运行期按模型上下文预算推导，
	// 0 表示沿用行为参数
	MaxTopK int
	// Collector 命中采集器（可空）
	Collector *Collector
	// Options 追加给底层检索器的按次选项（如观测快照）：仅供基准与诊断注入，
	// 生产构造不传，保证生产检索口径不受影响。
	Options []retriever.Option
}

// Search 按 query 与可选分区对当前租户的知识库执行一次混合检索：租户与文档限定由
// Searcher 持有，模型只能选择分区（format）；MaxTopK 为正时按次覆盖条数上限（由运行期按模型
// 上下文预算推导）；检索失败以 errors.WithStack 包装返回（英文），成功时把命中记入采集器并转换为
// tools.KnowledgeHit 列表返回。Options 追加在租户与限定选项之后，供基准注入观测快照。
func (s *Searcher) Search(ctx context.Context, query string, format docconv.Format) (tools.KnowledgeSearchOutcome, error) {
	report := &RetrieveReport{}
	opts := []retriever.Option{WithTenant(s.TenantName), WithDocIDs(s.DocIDs), WithRetrieveReport(report)}
	if s.MaxTopK > 0 {
		opts = append(opts, WithRetrieveMaxTopK(s.MaxTopK))
	}
	if format != "" {
		opts = append(opts, WithFormat(format))
	}
	opts = append(opts, s.Options...)
	docs, err := s.Retriever.Retrieve(ctx, query, opts...)
	if err != nil {
		return tools.KnowledgeSearchOutcome{}, errors.WithStack(err)
	}
	results := retrieval.ToRetrievalResults(docs)
	numbers := s.Collector.Add(results)
	hits := make([]tools.KnowledgeHit, 0, len(results))
	for i, r := range results {
		citation := 0
		if i < len(numbers) {
			citation = numbers[i]
		}
		hits = append(hits, tools.KnowledgeHit{
			DocumentID:    r.DocumentID,
			Title:         r.Title,
			ChunkIndex:    r.ChunkIndex,
			Content:       r.Content,
			Score:         r.Score,
			LowConfidence: r.LowConfidence,
			Citation:      citation,
		})
	}
	return tools.KnowledgeSearchOutcome{
		Hits:      hits,
		Conflicts: conflictsToTools(report.Conflicts, results, numbers),
	}, nil
}

// conflictsToTools 把按命中身份定位的冲突翻译为 citation 编号：只保留双方都在本次命中里的条目，
// 编号升序规范化并按无序对去重；编号缺失（采集器为空）的条目直接丢弃。
func conflictsToTools(conflicts []RetrievalConflict, results []retrieval.RetrievalResult, numbers []int) []tools.KnowledgeConflict {
	if len(conflicts) == 0 || len(results) == 0 {
		return nil
	}
	citations := make(map[RetrievalRef]int, len(results))
	for i, result := range results {
		if i >= len(numbers) || numbers[i] <= 0 {
			continue
		}
		citations[RetrievalRef{TenantName: result.TenantName, DocumentID: result.DocumentID, ChunkIndex: result.ChunkIndex}] = numbers[i]
	}
	out := make([]tools.KnowledgeConflict, 0, len(conflicts))
	seen := make(map[[2]int]bool, len(conflicts))
	for _, conflict := range conflicts {
		a, okA := citations[conflict.A]
		b, okB := citations[conflict.B]
		if !okA || !okB || a == b {
			continue
		}
		if a > b {
			a, b = b, a
		}
		pair := [2]int{a, b}
		if seen[pair] {
			continue
		}
		seen[pair] = true
		out = append(out, tools.KnowledgeConflict{CitationA: a, CitationB: b, Reason: conflict.Reason})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// canRunPathsConcurrently 报告两路能否并发：只有连接池才能为两条查询各分配一条连接；事务句柄
// （Statement.ConnPool 为 *sql.Tx，例如测试用事务或调用方显式开启的事务）只有一条连接，并发
// 使用会让同一连接被同时读写，因此这类情况退化为顺序执行。
func (r *Retriever) canRunPathsConcurrently() bool {
	if r.db == nil || r.db.Statement == nil {
		return false
	}
	if _, inTx := r.db.Statement.ConnPool.(*sql.Tx); inTx {
		return false
	}
	return true
}

// retrieveVectorPath 执行向量路并返回查询向量化与向量 SQL 两段耗时：先取查询向量（向量化失败即
// 返回错误），再按余弦距离检索。供并发与顺序两条执行路径复用，计时口径一致。
func (r *Retriever) retrieveVectorPath(ctx context.Context, o *RetrieveOptions, query string) ([]*retrieval.RetrievalResult, float64, float64, error) {
	embedStart := time.Now()
	queryVec, err := r.embed.EmbedStrings(ctx, []string{query})
	embedMs := float64(time.Since(embedStart).Microseconds()) / 1000
	if err != nil {
		return nil, embedMs, 0, errors.WithStack(err)
	}
	sqlStart := time.Now()
	hits, err := r.vectorRetrieve(ctx, o, queryVec[0])
	vectorMs := float64(time.Since(sqlStart).Microseconds()) / 1000
	if err != nil {
		return nil, embedMs, vectorMs, errors.WithStack(err)
	}
	return hits, embedMs, vectorMs, nil
}

// retrieveKeywordPath 执行关键词路并返回该路耗时：不调用 embedding，因此可与向量化并发。
func (r *Retriever) retrieveKeywordPath(ctx context.Context, o *RetrieveOptions, query string) ([]*retrieval.RetrievalResult, float64, error) {
	sqlStart := time.Now()
	hits, err := r.keywordRetrieve(ctx, o, query)
	keywordMs := float64(time.Since(sqlStart).Microseconds()) / 1000
	if err != nil {
		return nil, keywordMs, errors.WithStack(err)
	}
	return hits, keywordMs, nil
}

// variantHits 是一条查询变体在各检索路上的命中与分段耗时。
type variantHits struct {
	// vectorHits 向量路命中（该路未启用时为空）
	vectorHits []*retrieval.RetrievalResult
	// keywordHits 关键词路命中（该路未启用时为空）
	keywordHits []*retrieval.RetrievalResult
	// embedMs 查询向量化耗时
	embedMs float64
	// vectorMs 向量路 SQL 耗时
	vectorMs float64
	// keywordMs 关键词路 SQL 耗时
	keywordMs float64
}

// fusionWindow 限制单路参与融合的候选条数：接近的尾部候选会同时出现在两路里，RRF 名次分叠加
// 后会把只在一路高位的唯一命中挤下去；只取每路前 MaxTopK 条参与融合，候选池仍保留完整列表
// 供 CAR、置信度与重排输入使用。
func fusionWindow(hits []*retrieval.RetrievalResult, maxTopK int) []*retrieval.RetrievalResult {
	if maxTopK <= 0 || len(hits) <= maxTopK {
		return hits
	}
	return hits[:maxTopK]
}

// retrieveVariant 按给定查询变体执行一次检索路：hybrid 时向量路与关键词路并发（连接不足以支撑
// 并发时退化为顺序执行），单路模式只跑该路。计时与「关键词路候选条数」观测口径与改造前一致，
// 每条变体各记一次。
func (r *Retriever) retrieveVariant(ctx context.Context, o *RetrieveOptions, query string) (variantHits, error) {
	var hits variantHits
	vectorOn, keywordOn := pathsIncludeVector(o.Paths), pathsIncludeKeyword(o.Paths)
	switch {
	case vectorOn && keywordOn && r.canRunPathsConcurrently():
		// 两路并发：关键词路不依赖查询向量，与向量化同时起跑；向量路 SQL 依赖向量化结果，故在同一个
		// goroutine 内串行。两路各自只写自己的返回变量，Wait 之后再统一写 trace，避免并发写共享状态。
		// 两路都启用时该阶段墙钟取较慢的一路，而不是两路相加。
		var (
			wg         sync.WaitGroup
			vectorErr  error
			keywordErr error
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			hits.vectorHits, hits.embedMs, hits.vectorMs, vectorErr = r.retrieveVectorPath(ctx, o, query)
		}()
		go func() {
			defer wg.Done()
			hits.keywordHits, hits.keywordMs, keywordErr = r.retrieveKeywordPath(ctx, o, query)
		}()
		wg.Wait()
		if vectorErr != nil {
			return variantHits{}, errors.WithStack(vectorErr)
		}
		if keywordErr != nil {
			return variantHits{}, errors.WithStack(keywordErr)
		}
		// 关键词路候选条数是「中文关键词召回是否变弱」的唯一线上直接观测量（见 metrics.go）
		recordKeywordHits(ctx, len(hits.keywordHits))
	default:
		// 单路模式，或连接不足以支撑并发（见 canRunPathsConcurrently）：向量路、关键词路顺序执行
		if vectorOn {
			var err error
			if hits.vectorHits, hits.embedMs, hits.vectorMs, err = r.retrieveVectorPath(ctx, o, query); err != nil {
				return variantHits{}, errors.WithStack(err)
			}
		}
		if keywordOn {
			var err error
			if hits.keywordHits, hits.keywordMs, err = r.retrieveKeywordPath(ctx, o, query); err != nil {
				return variantHits{}, errors.WithStack(err)
			}
			// 关键词路候选条数是「中文关键词召回是否变弱」的线上直接观测量（见 metrics.go）
			recordKeywordHits(ctx, len(hits.keywordHits))
		}
	}
	return hits, nil
}

// vectorIterativeScanGUC 是 pgvector 0.8 引入的 HNSW 迭代扫描开关：设为 relaxed_order 后，
// 带过滤条件的 ANN 查询会继续扫描索引直到凑满候选，而不是只取一次 ef_search 条再过滤。
// 旧版本不认识该参数时按 PostgreSQL 自定义占位参数接受（值为惰性设置），不影响检索。
const vectorIterativeScanGUC = "hnsw.iterative_scan"

// enableIterativeScan 在向量检索事务内开启迭代索引扫描：HNSW 先按全局近邻取 ef_search 条，
// 再应用租户 / 格式过滤；多租户语料下候选可能被其他租户占满，只靠固定 ef_search 会让本租户
// 召回为空。SET LOCAL 只作用于当前事务，不污染连接池中的其他会话。
func enableIterativeScan(ctx context.Context, tx *gorm.DB) error {
	// 参数名与取值为固定常量，SET LOCAL 不支持绑定参数，不存在注入面
	return tx.WithContext(ctx).Exec("SET LOCAL " + vectorIterativeScanGUC + " = relaxed_order").Error
}

// vectorRetrieve 执行向量路检索：在事务内开启迭代索引扫描后，按余弦距离（embedding <=> ?）
// 升序取 candidates 条。事务只为承载 SET LOCAL，查询结束即提交。
func (r *Retriever) vectorRetrieve(ctx context.Context, o *RetrieveOptions, vec []float64) ([]*retrieval.RetrievalResult, error) {
	if o.Candidates <= 0 || len(vec) == 0 {
		return nil, nil
	}
	lit := retrieval.VectorLiteral(vec)
	var rows []struct {
		ai.KnowledgeChunk
		Title string
		Score float64
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := enableIterativeScan(ctx, tx); err != nil {
			return err
		}
		q := tx.Table("knowledge_chunks AS c").
			Select("c.document_id, c.tenant_name, c.chunk_index, c.heading_path, c.content, d.title, (1 - (c.embedding <=> ?::vector)) AS score", lit).
			Joins("JOIN knowledge_documents AS d ON d.id = c.document_id AND d.deleted_at IS NULL").
			Where("c.tenant_name IN ?", base.TenantScope(o.TenantName))
		if len(o.DocIDs) > 0 {
			q = q.Where("c.document_id IN ?", o.DocIDs)
		}
		if o.Format != "" {
			q = q.Where("d.format = ?", string(o.Format))
		}
		q = q.Order(clause.OrderBy{Expression: gorm.Expr("c.embedding <=> ?::vector", lit)}).
			Limit(o.Candidates)
		return q.Scan(&rows).Error
	})
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return retrieval.RowsToResults(rows), nil
}

// keywordRankNormalization 是 ts_rank_cd 的长度归一化位：1 表示按 1+log(文档词元数) 归一，
// 压制「长块靠反复出现个别二元组刷分」；覆盖密度本身已按命中间距衰减，与长度归一配合即可在
// 不做语料统计的前提下近似「既紧致又不偏爱长块」。
const keywordRankNormalization = 1

// keywordDefaultScanLimit 是关键词路候选行数上限的默认值：该路的耗时随命中行数线性增长
// （20 万行约 1.5s），而 medium 语料（3535 行）的命中行数约 500 行，故该上限对中小语料等价于
// 全量排序；命中行数超过上限时放弃本路（见 keywordRetrieve），把耗时收敛为常数。
const keywordDefaultScanLimit = 1000

// keywordRetrieve 执行关键词路检索：索引与查询同源词元化（CJK 相邻二元组 + 拉丁词元），查询串
// 由 textsearch.BuildQuery 一次构造出过滤、排序与严格层三部分——宽松层过滤召回（CJK 二元组 OR
// 池、拉丁词元「至少命中任意两个实词」、两侧 AND），Rank 只做排序加权（两侧词元各并成一个 OR
// 池，命中词元越多越紧致分越高），严格层作为首选排序键（CJK 窗口内允许漏一个二元组、拉丁词元
// 全部命中）。命中按「严格层是否成立」优先、ts_rank_cd 降序取 candidates 条。
// 过滤条件取 Coverage 的逐词计数形态（见 keywordFilterClause）：结果集与纯 tsquery 形态的
// Relaxed 完全一致，但每个拉丁词元只求值一次，避免两两组合把逐行过滤成本抬到 O(n²)。
// 规模化收敛分两步、且只做「精确或放弃」，不做近似取样：
//   - **候选行数上限**（KeywordScanLimit）：先只取主键探测命中行数，超过上限即放弃本路并记
//     knowledge.keyword.exceeded_total。上限之内则对**全部**命中行精确排序，质量与不设上限时
//     逐条相同；之所以不截断取样，是因为取样按物理顺序取前若干行，在长断言上等于随机候选，
//     会以噪声形式污染 RRF 名次（比不跑更糟）。
//   - **语句超时**（KeywordTimeoutMs）：兜住候选上限覆盖不到的「命中率低但租户极大」场景——
//     此时扫描全表本身就很贵，超时即放弃该路并记 knowledge.keyword.timeout_total。
//
// 两种放弃都只让关键词路缺席、检索降级为其余路径（与重排不可用的降级口径一致），检索本身不失败。
// 查询没有任何词元（如纯标点）时同样跳过本路返回空结果。
func (r *Retriever) keywordRetrieve(ctx context.Context, o *RetrieveOptions, query string) ([]*retrieval.RetrievalResult, error) {
	if o.Candidates <= 0 {
		return nil, nil
	}
	// to_tsquery 不接受空串：无词元时直接跳过关键词路，不构造 SQL
	tsQuery, ok := textsearch.BuildQuery(query, o.KeywordWindow)
	if !ok {
		return nil, nil
	}
	filterExpr, filterArgs := keywordFilterClause(tsQuery, o.KeywordStrictOnly)
	// 回滚口径（只用严格层）下排序同样只用严格层查询串，保持与过滤一致的对照语义
	rankQuery := tsQuery.Rank
	if o.KeywordStrictOnly {
		rankQuery = tsQuery.Strict
	}
	// 直接构造 RetrieveOptions 的诊断调用方可能不填该值，这里与 retrieveOptions 用同一默认值兜底
	scanLimit := o.KeywordScanLimit
	if scanLimit <= 0 {
		scanLimit = keywordDefaultScanLimit
	}

	ids, exceeded, err := r.keywordCandidateIDs(ctx, o, filterExpr, filterArgs, scanLimit)
	if err != nil {
		if isStatementTimeout(err) {
			recordKeywordTimeout(ctx)
			return nil, nil
		}
		return nil, errors.WithStack(err)
	}
	if exceeded {
		recordKeywordExceeded(ctx)
		return nil, nil
	}
	if len(ids) == 0 {
		return nil, nil
	}

	var rows []struct {
		ai.KnowledgeChunk
		Title string
		Score float64
	}
	run := func(tx *gorm.DB) error {
		return tx.Table("knowledge_chunks AS c").
			Select("c.document_id, c.tenant_name, c.chunk_index, c.heading_path, c.content, d.title, ts_rank_cd(c.search, to_tsquery('simple', ?), ?) AS score", rankQuery, keywordRankNormalization).
			Joins("JOIN knowledge_documents AS d ON d.id = c.document_id AND d.deleted_at IS NULL").
			Where("c.id IN ?", ids).
			Order(clause.OrderBy{Expression: gorm.Expr(
				"(c.search @@ to_tsquery('simple', ?)) DESC, ts_rank_cd(c.search, to_tsquery('simple', ?), ?) DESC",
				tsQuery.Strict, rankQuery, keywordRankNormalization)}).
			Limit(o.Candidates).
			Scan(&rows).Error
	}
	if err := r.withKeywordTimeout(ctx, o.KeywordTimeoutMs, run); err != nil {
		if isStatementTimeout(err) {
			recordKeywordTimeout(ctx)
			return nil, nil
		}
		return nil, errors.WithStack(err)
	}
	return retrieval.RowsToResults(rows), nil
}

// keywordCandidateIDs 取关键词路的候选主键：只探测 scanLimit+1 条命中行，返回首行数是否超过上限。
// 超过上限时调用方放弃本路——不做近似取样，避免以物理顺序截断把无关分块带进融合名次。
func (r *Retriever) keywordCandidateIDs(ctx context.Context, o *RetrieveOptions, filterExpr string, filterArgs []any, scanLimit int) ([]uint, bool, error) {
	var ids []uint
	run := func(tx *gorm.DB) error {
		q := tx.Table("knowledge_chunks AS c").
			Select("c.id").
			Joins("JOIN knowledge_documents AS d ON d.id = c.document_id AND d.deleted_at IS NULL").
			Where("c.tenant_name IN ?", base.TenantScope(o.TenantName)).
			Where(filterExpr, filterArgs...).
			Where(formatClause(o), formatArgs(o)...)
		if len(o.DocIDs) > 0 {
			q = q.Where("c.document_id IN ?", o.DocIDs)
		}
		return q.Limit(scanLimit + 1).Scan(&ids).Error
	}
	if err := r.withKeywordTimeout(ctx, o.KeywordTimeoutMs, run); err != nil {
		return nil, false, err
	}
	if len(ids) > scanLimit {
		return nil, true, nil
	}
	return ids, false, nil
}

// formatClause 返回限定检索格式分区的附加条件：未指定 Format 时条件恒真，避免调用方在 GORM
// 链上分支拼接。
func formatClause(o *RetrieveOptions) string {
	if o.Format == "" {
		return "TRUE"
	}
	return "d.format = ?"
}

// formatArgs 返回 tenantFormatClause 对应的参数。
func formatArgs(o *RetrieveOptions) []any {
	if o.Format == "" {
		return nil
	}
	return []any{string(o.Format)}
}

// withKeywordTimeout 在事务内执行关键词路查询，并按需设置语句级超时：SET LOCAL 只在当前事务
// 生效，不会污染连接池。timeoutMs <= 0 时直接执行，不额外开启事务开销以上的语义变化。
func (r *Retriever) withKeywordTimeout(ctx context.Context, timeoutMs int, run func(tx *gorm.DB) error) error {
	if timeoutMs <= 0 {
		return run(r.db.WithContext(ctx))
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// SET LOCAL 不接受绑定参数，这里拼的是受结构体 binding 约束在 0–5000 的整数，无注入面
		if err := tx.Exec("SET LOCAL statement_timeout = " + strconv.Itoa(timeoutMs)).Error; err != nil {
			return errors.WithStack(err)
		}
		return run(tx)
	})
}

// isStatementTimeout 报告错误是否由 PostgreSQL 的 statement_timeout 取消语句引起（SQLSTATE
// 57014，query_canceled）：只有这一类错误按「降级为其余路径」处理，其余错误照常上抛。
func isStatementTimeout(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "57014"
	}
	return false
}

// keywordFilterClause 把查询串翻译成关键词路的过滤表达式与参数：常规口径用 Coverage 的逐词计数
// 形态——CJK 部分是 OR 池、拉丁部分要求命中词元数不少于 LatinMinHits，两者 AND；它与纯 tsquery
// 形态的 Relaxed 结果集完全一致，但每个拉丁词元在查询树里只出现一次，逐行过滤成本从 C(n,2) 组
// 降到 n 次单词元查找。回滚口径（只用严格层）直接返回严格层 tsquery 条件。
func keywordFilterClause(q textsearch.Query, strictOnly bool) (string, []any) {
	if strictOnly {
		return "c.search @@ to_tsquery('simple', ?)", []any{q.Strict}
	}
	conds := make([]string, 0, 2)
	args := make([]any, 0, len(q.Coverage.Latin)+2)
	if q.Coverage.CJK != "" {
		conds = append(conds, "c.search @@ to_tsquery('simple', ?)")
		args = append(args, q.Coverage.CJK)
	}
	if len(q.Coverage.Latin) > 0 {
		hits := make([]string, 0, len(q.Coverage.Latin))
		for _, term := range q.Coverage.Latin {
			hits = append(hits, "(c.search @@ to_tsquery('simple', ?))::int")
			args = append(args, term)
		}
		conds = append(conds, "(("+strings.Join(hits, " + ")+") >= ?)")
		args = append(args, q.Coverage.LatinMinHits)
	}
	return strings.Join(conds, " AND "), args
}

// DryRun 执行知识库 RAG dry-run：混合检索（参数可覆盖）→ 基于上下文生成回答 →
// RAGAS 风格量化评估 → 改进建议。全流程经 report 实时上报阶段状态与模型增量输出（为 nil 时
// 不上报）；report 返回错误（SSE 写失败/客户端断开）时立即中止并向上返回该错误。
// languageTag 为请求语言标签（BCP-47），用于要求模型以该语言输出改进建议正文，为空时不
// 下发语言指令。检索失败或 flash 档位未绑定（重排与评估的声明档位）时返回错误；评估客户端
// 缺失或检索结果为空时返回带检索结果与 evalError 的结果（evaluation 为空）。结果中的 Meta
// 汇总检索耗时、各次调用明细、总计耗时与 token。
func (r *Retriever) DryRun(ctx context.Context, query string, report contract.EvalReporter, languageTag string, opts ...retriever.Option) (*DryRunResult, error) {
	totalStart := time.Now()
	// reportErr 记录上报写失败（客户端断开），与「评估前置条件不满足」的降级错误区分开
	var reportErr error
	emit := func(ev contract.StageEvent) error {
		if report == nil || reportErr != nil {
			return errors.WithStack(reportErr)
		}
		reportErr = report(ev)
		return errors.WithStack(reportErr)
	}

	if err := emit(contract.StageEvent{Stage: contract.EvalStageRetrieve, Status: contract.EvalStatusStart}); err != nil {
		return nil, errors.WithStack(err)
	}
	retrieveStart := time.Now()
	docs, err := r.Retrieve(ctx, query, opts...)
	retrieveElapsed := time.Since(retrieveStart).Milliseconds()
	if err != nil {
		_ = emit(contract.StageEvent{Stage: contract.EvalStageRetrieve, Status: contract.EvalStatusFailed, ElapsedMs: retrieveElapsed, Err: err.Error()})
		return nil, errors.WithStack(err)
	}
	results := retrieval.ToRetrievalResults(docs)
	if err := emit(contract.StageEvent{Stage: contract.EvalStageRetrieve, Status: contract.EvalStatusDone, ElapsedMs: retrieveElapsed}); err != nil {
		return nil, errors.WithStack(err)
	}

	out := &DryRunResult{
		Query:   query,
		Results: results,
		Meta: DryRunMeta{
			RetrieveElapsedMs: retrieveElapsed,
			// 空 slice 而非 nil，保证 JSON 序列化为 [] 而不是 null
			Calls: []contract.CallMeta{},
		},
	}
	// 评估 judge 同样声明使用 flash 档位；档位未绑定时返回英文错误（不切换到其他档位），
	// 由调用方以 SSE error 事件明确告知用户。
	chat, err := r.resolveRerankChat()
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 改进建议需引用本次实际生效的检索参数（与 Retrieve 走上完全相同的默认值与归一化），
	// 并需要请求语言标签
	diag := diagnosisContext{Options: *r.retrieveOptions(opts...), Language: languageTag}
	ev, calls, evalErr := evaluate(ctx, r.params, chat, r.embed, query, results, diag, emit)
	if reportErr != nil {
		return nil, errors.WithStack(reportErr)
	}
	if evalErr != nil {
		out.EvalError = evalErr.Error()
	} else {
		out.Evaluation = ev
	}
	if calls != nil {
		out.Meta.Calls = calls
	}
	modelName := chatModelName(chat)
	for i := range out.Meta.Calls {
		out.Meta.Calls[i].Model = modelName
		out.Meta.Usage.PromptTokens += out.Meta.Calls[i].Usage.PromptTokens
		out.Meta.Usage.CompletionTokens += out.Meta.Calls[i].Usage.CompletionTokens
		out.Meta.Usage.TotalTokens += out.Meta.Calls[i].Usage.TotalTokens
	}
	out.Meta.TotalElapsedMs = time.Since(totalStart).Milliseconds()
	return out, nil
}

// TouchUsage 递增给定知识文档的 use_count 与 last_used_at；ids 为空直接返回 nil。
// 语义与长期记忆的 MemoryStore.TouchUsage 一致，供检索命中后回写使用统计。
func (r *Retriever) TouchUsage(ctx context.Context, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	if err := r.db.WithContext(ctx).Model(&ai.KnowledgeDocument{}).
		Where("id IN ?", ids).
		Updates(map[string]any{
			"use_count":    gorm.Expr("use_count + 1"),
			"last_used_at": gorm.Expr("NOW()"),
		}).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// usageTouchTimeout 使用统计回写的超时：回写是异步增强信息，必须有明确上界，避免慢库长期
// 持有连接。
const usageTouchTimeout = 5 * time.Second

// touchUsageAsync 以命中文档 ID 异步回写使用统计（每篇命中文档一次自增）：无 ID 时直接返回，
// 写入失败仅告警、绝不中断或影响检索结果。回写使用脱离请求取消的 ctx（context.WithoutCancel）
// 加短超时：调用方取消或断开时统计仍应完成，但绝不能无限期悬挂。长期记忆与知识库采用同一策略：
// 使用统计是增强信息，不能因它失败而让生成/检索失败。
func (r *Retriever) touchUsageAsync(ctx context.Context, docs []*schema.Document) {
	ids := documentIDsOf(docs)
	if len(ids) == 0 {
		return
	}
	detached := context.WithoutCancel(ctx)
	go func() {
		touchCtx, cancel := context.WithTimeout(detached, usageTouchTimeout)
		defer cancel()
		if err := r.TouchUsage(touchCtx, ids); err != nil {
			r.warnf(touchCtx, "retriever: touch document usage failed: %v", err)
		}
	}()
}

// warnf 在 logger 非空时输出告警。
func (r *Retriever) warnf(ctx context.Context, format string, args ...any) {
	if r.logger == nil {
		return
	}
	r.logger.Ctx(ctx).Warnf(format, args...)
}

// documentIDsOf 从检索结果中提取去重后的文档 ID：MetaData 的 documentID 为字符串形式，
// 解析失败或缺失的条目直接跳过，保证非数字 ID 不会污染统计。
func documentIDsOf(docs []*schema.Document) []uint {
	ids := make([]uint, 0, len(docs))
	seen := make(map[uint]struct{}, len(docs))
	for _, doc := range docs {
		if doc == nil || doc.MetaData == nil {
			continue
		}
		raw, ok := doc.MetaData["documentID"].(string)
		if !ok {
			continue
		}
		id, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || id == 0 {
			continue
		}
		if _, dup := seen[uint(id)]; dup {
			continue
		}
		seen[uint(id)] = struct{}{}
		ids = append(ids, uint(id))
	}
	return ids
}
