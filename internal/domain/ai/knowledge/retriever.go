// 本文件承载知识库检索器 Retriever 及其全部方法：检索选项、混合检索与重排、试运行评估与
// 使用统计回写；面向内置工具的检索适配器 Searcher 亦在此声明。
package knowledge

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/retriever"
	"github.com/cloudwego/eino/schema"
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
	// EmbedMs 查询向量化耗时
	EmbedMs float64
	// VectorMs 向量路 SQL 耗时
	VectorMs float64
	// KeywordMs 关键词路 SQL 耗时
	KeywordMs float64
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
	// RerankSkipped 本次检索未调用重排（调用方跳过、模式不需要重排或档位缺失）
	RerankSkipped bool
	// RerankFallback 本次检索尝试重排但档位不可用、调用失败或回复无法解析，回落融合排序
	RerankFallback bool
	// FineRerank 本次检索是否开启了精细重排
	FineRerank bool
	// TopK 本次检索实际返回的条数上限（自适应开启时为 CAR 动态结果，0 表示判定无相关切片）
	TopK int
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
	// Trace 观测快照：非空时由 Retrieve 填充阶段耗时与重排用量，仅供基准与诊断使用。
	Trace *RetrieveTrace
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
// 本选项供重排基准与诊断按次开关。关闭时融合（rrf / weighted）后直接按分数取 TopK。
func WithFineRerank(enabled bool) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.FineRerank = enabled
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
// 最终结果按 retrieval.minRelevanceScore 过滤，整批低于阈值时标记 lowConfidence 供工具层
// 提示模型「没有可用依据」。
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
		Weights: retrieval.FusionWeights{
			Vector:  settings.Retrieval.WeightVector,
			Keyword: settings.Retrieval.WeightKeyword,
		},
		KeywordWindow:     settings.Retrieval.KeywordWindow,
		KeywordStrictOnly: !settings.Retrieval.KeywordRelaxed,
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
	return o
}

// Retrieve 执行检索：向量路 + 关键词路分别取候选 → 各路 CAR → 融合 → 内容去重 → 精排开关
// 收敛 → 相关度阈值。
// 路的选择由 RetrieveOptions.Paths 决定（默认取行为参数 retrieval.paths）：hybrid 两路都跑；
// vector / keyword 只跑单路，同样经过融合、去重、重排与阈值，口径可比；仅关键词路不调用
// embedding 模型。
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

	var (
		vectorHits  []*retrieval.RetrievalResult
		keywordHits []*retrieval.RetrievalResult
	)
	if pathsIncludeVector(o.Paths) {
		stageStart := time.Now()
		queryVec, err := r.embed.EmbedStrings(ctx, []string{query})
		if err != nil {
			return nil, errors.WithStack(err)
		}
		if trace != nil {
			trace.EmbedMs = float64(time.Since(stageStart).Microseconds()) / 1000
		}
		stageStart = time.Now()
		var vectorErr error
		if vectorHits, vectorErr = r.vectorRetrieve(ctx, o, queryVec[0]); vectorErr != nil {
			return nil, errors.WithStack(vectorErr)
		}
		if trace != nil {
			trace.VectorMs = float64(time.Since(stageStart).Microseconds()) / 1000
		}
	}
	if pathsIncludeKeyword(o.Paths) {
		stageStart := time.Now()
		var keywordErr error
		if keywordHits, keywordErr = r.keywordRetrieve(ctx, o, query); keywordErr != nil {
			return nil, errors.WithStack(keywordErr)
		}
		if trace != nil {
			trace.KeywordMs = float64(time.Since(stageStart).Microseconds()) / 1000
		}
		// 关键词路候选条数是「中文关键词召回是否变弱」的唯一线上直接观测量（见 metrics.go）
		recordKeywordHits(ctx, len(keywordHits))
	}
	// 路内 CAR：在融合之前按各路的原始分（余弦相似度 / ts_rank_cd）独立决定条数。融合分的
	// RRF 名次分只由名次决定（k=60），两路命中会形成差异不足 2% 的平台，直接对融合分聚类无法
	// 分出小于上限的高簇；各路原始分有真实幅度，路内聚类可保留区分度
	var vectorTopK, keywordTopK int
	if pathsIncludeVector(o.Paths) {
		vectorTopK = r.pathTopK(o, vectorHits)
	}
	if pathsIncludeKeyword(o.Paths) {
		keywordTopK = r.pathTopK(o, keywordHits)
	}
	stageStart := time.Now()
	cands := retrieval.FuseRetrievalResults(vectorHits, keywordHits, o.Fusion, o.Weights)
	// 内容去重先于候选截断与重排：重复命中会占掉 candidates/topK 名额、把真正独立的候选
	// 挤出短名单，还会让重排在同一段文本的多个副本上重复判定（见 dedupeSimilarResults）
	cands = retrieval.DedupeSimilarResults(cands)
	cands = retrieval.SelectTopK(cands, o.Candidates)
	if trace != nil {
		trace.FuseMs = float64(time.Since(stageStart).Microseconds()) / 1000
	}
	// 最终条数取各路条数的较大值（上限 MaxTopK）；精排输入是两路入选项在融合结果上的并集
	topK := r.resolveTopK(o, cands, vectorTopK, keywordTopK)
	input := r.rerankInput(o, cands, topK,
		selectionOf(vectorHits, vectorTopK), selectionOf(keywordHits, keywordTopK))

	// 重排、降级与相关度阈值统一由 finalizeResults 处理（见该方法的降级阶梯）
	final, lowConfidence := r.finalizeResults(ctx, o, query, cands, input, topK)
	// 低置信度是结果集级事实：同一批保留条目取同一值，经 MetaData 透传到工具层
	for _, res := range final {
		res.LowConfidence = lowConfidence
	}
	docs := toSchemaDocuments(final)
	if trace != nil {
		trace.TotalMs = float64(time.Since(start).Microseconds()) / 1000
	}
	// 命中回写使用统计：仅统计最终返回的文档，异步执行且失败仅告警，不影响检索结果
	r.touchUsageAsync(ctx, docs)
	return docs, nil
}

// finalizeResults 按给定条数收敛最终结果：rrf 直接取融合序前 topK；llm 用入参 input（各路入选项
// 的并集，见 rerankInput）交 flash 档位精排后取前 topK；topK 为 0 时不取候选、不调用模型。
// 降级阶梯：档位客户端未注入时跳过（不是故障），解析失败或调用失败时记降级指标与告警后回落
// 融合排序（重排不可用不应让检索失败）。最后按 retrieval.minRelevanceScore 过滤，并返回结果集
// 是否低置信度（最高分不足阈值、全部被过滤）。trace 非空时记录模式、动态条数、跳过 / 回落与用量。
func (r *Retriever) finalizeResults(ctx context.Context, o *RetrieveOptions, query string, cands, input []*retrieval.RetrievalResult, topK int) ([]*retrieval.RetrievalResult, bool) {
	trace := o.Trace
	if trace != nil {
		trace.FineRerank = o.FineRerank
		trace.TopK = topK
	}
	var final []*retrieval.RetrievalResult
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
		final = r.finalizeWithLLM(ctx, query, input, topK, trace)
	}
	final, lowConfidence := retrieval.ApplyRelevanceThreshold(final, r.params.Get().Retrieval.MinRelevanceScore)
	if lowConfidence {
		recordLowConfidence(ctx)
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
	scores := make([]float64, len(hits))
	for i, hit := range hits {
		if hit != nil {
			scores[i] = hit.Score
		}
	}
	return retrieval.AdaptiveTopK(scores, limit, o.AdaptiveScoreRatio, o.AdaptiveMinClusterGap)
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
// 不应让检索失败），重排调用或解析失败时同样回落。
func (r *Retriever) finalizeWithLLM(ctx context.Context, query string, cands []*retrieval.RetrievalResult, topK int, trace *RetrieveTrace) []*retrieval.RetrievalResult {
	chat, err := r.resolveRerankChat()
	switch {
	case err != nil:
		recordRerankUnavailable(ctx)
		if trace != nil {
			trace.RerankFallback = true
		}
		r.warnf(ctx, "retriever: rerank model is unavailable, falling back to fusion order: %v", err)
		return retrieval.SelectTopK(cands, topK)
	case chat == nil:
		if trace != nil {
			trace.RerankSkipped = true
		}
		return retrieval.SelectTopK(cands, topK)
	}
	stageStart := time.Now()
	ranked, rerankErr := r.rerank(ctx, chat, query, cands, topK, trace)
	if trace != nil {
		trace.RerankMs = float64(time.Since(stageStart).Microseconds()) / 1000
	}
	if rerankErr != nil {
		if trace != nil {
			trace.RerankFallback = true
		}
		r.warnf(ctx, "retriever: rerank failed, falling back to fusion order: %v", rerankErr)
		return retrieval.SelectTopK(cands, topK)
	}
	return ranked
}

// rerankTokensPerCandidate 是每个候选序号在重排回复里的 token 预算：整数序号加分隔符约 2 token，
// 留 3 倍余量吸收序号位数增长与空白。
const rerankTokensPerCandidate = 6

// rerankMinTokens 是重排回复的最小 token 预算，避免候选很少时预算过低把序号数组截断。
const rerankMinTokens = 32

// thinkingSwitcher 是可切换思考过程的对话客户端（*llm.ChatClient）：重排只需序号数组，关闭
// 思考可显著降低回复 token 与延迟；模型未配置思考字段时返回空选项，不影响调用。
type thinkingSwitcher interface {
	RequestOptions(thinking llm.ThinkingMode) []model.Option
}

// rerankMaxTokens 依据候选条数给出重排回复的 token 上限：重排只允许输出序号数组，模型若输出
// 解释或思考文本会被硬截断，从而约束成本与延迟。
func rerankMaxTokens(candidates int) int {
	if candidates <= 0 {
		return rerankMinTokens
	}
	return max(rerankMinTokens, candidates*rerankTokensPerCandidate)
}

// rerank 将候选块发给 chat 模型按相关度排序：模型须返回 JSON 数组（按相关度降序的
// 候选序号），解析失败或返回无效序号时返回错误（上层降级为融合排序）。chat 由调用方
// 经 resolveRerankChat 按声明的 flash 档位解析后传入。prompt 与系统指令均为中文，
// 要求模型仅输出 JSON。trace 非空时记录调用次数与 token 用量，模型未回传 usage 时按提示词
// 与实际回复估算并标记为估算值。
func (r *Retriever) rerank(ctx context.Context, chat llmaccess.ChatGenerator, query string, cands []*retrieval.RetrievalResult, topK int, trace *RetrieveTrace) ([]*retrieval.RetrievalResult, error) {
	settings := r.params.Get()
	userMessage, err := buildRerankPrompt(ctx, query, cands, settings.Retrieval.RerankSnippetLimit)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	messages := []*schema.Message{
		schema.SystemMessage(string(settings.Retrieval.RerankSystemPrompt)),
		userMessage,
	}
	// 重排使用低温度（参数 retrieval.rerankTemperature）使排序结果更确定，并按候选条数设定回复
	// 上限；客户端支持思考开关时关闭思考——重排只需序号数组，推理文本会显著抬高成本与延迟
	options := []model.Option{
		model.WithTemperature(float32(settings.Retrieval.RerankTemperature)),
		model.WithMaxTokens(rerankMaxTokens(len(cands))),
	}
	if switcher, ok := chat.(thinkingSwitcher); ok {
		options = append(options, switcher.RequestOptions(llm.ThinkingModeOff)...)
	}
	resp, err := chat.Generate(ctx, messages, options...)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if trace != nil {
		trace.RerankCalls++
		recordRerankUsage(trace, messages, resp)
	}
	indices, err := parseRerankIndices(resp.Content)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	ranked := make([]*retrieval.RetrievalResult, 0, len(indices))
	used := make(map[int]bool, len(indices))
	for _, idx := range indices {
		if idx < 0 || idx >= len(cands) || used[idx] {
			continue
		}
		used[idx] = true
		ranked = append(ranked, cands[idx])
	}
	if len(ranked) == 0 {
		return nil, errors.New("retriever: rerank returned no valid candidate indices")
	}
	return retrieval.SelectTopK(ranked, topK), nil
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

// parseRerankIndices 解析模型返回的 JSON 序号数组；容忍 ```json 代码围栏包裹。
func parseRerankIndices(content string) ([]int, error) {
	content = validator.StripJSONFence(content)
	if content == "" {
		return nil, errors.New("retriever: rerank response is empty")
	}
	var indices []int
	if err := json.Unmarshal([]byte(content), &indices); err == nil {
		return indices, nil
	}
	var floats []float64
	if err := json.Unmarshal([]byte(content), &floats); err == nil {
		// 独立切片：首次 []int 解码失败时可能已部分填充 indices，不得复用
		out := make([]int, 0, len(floats))
		for _, f := range floats {
			out = append(out, int(f))
		}
		return out, nil
	}
	return nil, errors.Newf("retriever: cannot parse rerank response as an index array: %q", contract.TruncateText(content, 200))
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
	// Collector 命中采集器（可空）
	Collector *Collector
	// Options 追加给底层检索器的按次选项（如观测快照）：仅供基准与诊断注入，
	// 生产构造不传，保证生产检索口径不受影响。
	Options []retriever.Option
}

// Search 按 query 与可选分区对当前租户的知识库执行一次混合检索：租户与文档限定由
// Searcher 持有，模型只能选择分区（format）；检索失败以 errors.WithStack 包装返回（英文），
// 成功时把命中记入采集器并转换为 tools.KnowledgeHit 列表返回。Options 追加在租户与限定
// 选项之后，供基准注入观测快照。
func (s *Searcher) Search(ctx context.Context, query string, format docconv.Format) ([]tools.KnowledgeHit, error) {
	opts := []retriever.Option{WithTenant(s.TenantName), WithDocIDs(s.DocIDs)}
	if format != "" {
		opts = append(opts, WithFormat(format))
	}
	opts = append(opts, s.Options...)
	docs, err := s.Retriever.Retrieve(ctx, query, opts...)
	if err != nil {
		return nil, errors.WithStack(err)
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
	return hits, nil
}

// vectorRetrieve 执行向量路检索：按余弦距离（embedding <=> ?）升序取 candidates 条。
func (r *Retriever) vectorRetrieve(ctx context.Context, o *RetrieveOptions, vec []float64) ([]*retrieval.RetrievalResult, error) {
	if o.Candidates <= 0 || len(vec) == 0 {
		return nil, nil
	}
	lit := retrieval.VectorLiteral(vec)
	q := r.db.Table("knowledge_chunks AS c").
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
	var rows []struct {
		ai.KnowledgeChunk
		Title string
		Score float64
	}
	if err := q.Scan(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return retrieval.RowsToResults(rows), nil
}

// keywordRankNormalization 是 ts_rank_cd 的长度归一化位：1 表示按 1+log(文档词元数) 归一，
// 压制「长块靠反复出现个别二元组刷分」；覆盖密度本身已按命中间距衰减，与长度归一配合即可在
// 不做语料统计的前提下近似「既紧致又不偏爱长块」。
const keywordRankNormalization = 1

// keywordRetrieve 执行关键词路检索：索引与查询同源词元化（CJK 相邻二元组 + 拉丁词元），查询串
// 由 textsearch.BuildQuery 构造为双层——宽松层负责过滤召回（段内二元组全 OR、段间 AND），严格层
// 负责排序加权（窗口内允许漏一个二元组）。命中按「严格层是否成立」优先、ts_rank_cd 降序取
// candidates 条：精确命中排在宽松命中之前，而只共享个别二元组的分块仍能进入候选但不占前排。
// 查询没有任何词元（如纯标点）时跳过本路返回空结果。
func (r *Retriever) keywordRetrieve(ctx context.Context, o *RetrieveOptions, query string) ([]*retrieval.RetrievalResult, error) {
	if o.Candidates <= 0 {
		return nil, nil
	}
	// to_tsquery 不接受空串：无词元时直接跳过关键词路，不构造 SQL
	tsQuery, ok := textsearch.BuildQuery(query, o.KeywordWindow)
	if !ok {
		return nil, nil
	}
	filterQuery := tsQuery.Relaxed
	if o.KeywordStrictOnly {
		filterQuery = tsQuery.Strict
	}
	q := r.db.Table("knowledge_chunks AS c").
		Select("c.document_id, c.tenant_name, c.chunk_index, c.heading_path, c.content, d.title, ts_rank_cd(c.search, to_tsquery('simple', ?), ?) AS score", filterQuery, keywordRankNormalization).
		Joins("JOIN knowledge_documents AS d ON d.id = c.document_id AND d.deleted_at IS NULL").
		Where("c.tenant_name IN ?", base.TenantScope(o.TenantName)).
		Where("c.search @@ to_tsquery('simple', ?)", filterQuery)
	if len(o.DocIDs) > 0 {
		q = q.Where("c.document_id IN ?", o.DocIDs)
	}
	if o.Format != "" {
		q = q.Where("d.format = ?", string(o.Format))
	}
	q = q.Order(clause.OrderBy{Expression: gorm.Expr(
		"(c.search @@ to_tsquery('simple', ?)) DESC, ts_rank_cd(c.search, to_tsquery('simple', ?), ?) DESC",
		tsQuery.Strict, filterQuery, keywordRankNormalization)}).
		Limit(o.Candidates)
	var rows []struct {
		ai.KnowledgeChunk
		Title string
		Score float64
	}
	if err := q.Scan(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return retrieval.RowsToResults(rows), nil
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
