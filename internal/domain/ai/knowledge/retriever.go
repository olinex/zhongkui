// 本文件承载知识库检索器 Retriever 及其全部方法：检索选项、混合检索与重排、small-to-big 展开、
// 试运行评估与使用统计回写；面向内置工具的检索适配器 Searcher 亦在此声明。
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
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/textsearch"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// RetrieveOptions 是 Retriever.Retrieve 的实现专属调用参数，经 retriever.Option 注入。
type RetrieveOptions struct {
	// TenantName 限定检索的租户（多租户隔离）
	TenantName string
	// DocIDs 限定检索的文档 ID 列表，为空表示不限定
	DocIDs []uint
	// Format 限定检索的知识文档格式分区（如 native_api / schema / capability / generated），
	// 为空表示不限定分区。
	Format docconv.Format
	// TopK LLM 重排后保留的最终条数
	TopK int
	// Candidates 融合后送入重排的候选条数
	Candidates int
	// Fusion 融合策略：rrf 或 weighted
	Fusion string
	// Weights weighted 融合权重
	Weights retrieval.FusionWeights
	// SkipRerank 跳过 LLM 重排，直接返回融合排序前 TopK：供离线基准等需要低成本、
	// 可复现检索口径的调用方使用；为零值时保持原有「尝试重排、失败降级」的行为。
	SkipRerank bool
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

// WithRetrieveTopK 设置重排后保留的最终条数。
func WithRetrieveTopK(topK int) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.TopK = topK
	})
}

// WithSkipRerank 跳过 LLM 重排：融合与去重后直接按分数取 TopK，不再调用 flash 档位模型。
func WithSkipRerank() retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.SkipRerank = true
	})
}

// WithCandidates 设置融合后送入重排的候选条数。
func WithCandidates(candidates int) retriever.Option {
	return retriever.WrapImplSpecificOptFn(func(o *RetrieveOptions) {
		o.Candidates = candidates
	})
}

// WithFusion 设置融合策略（rrf 或 weighted）。
func WithFusion(fusion string) retriever.Option {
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

// Retriever 是知识库的混合检索器，实现 eino retriever.Retriever 接口：
// 向量路（pgvector 余弦距离）与关键词路（tsvector 全文检索）各取 candidates 条，
// 经 RRF / weighted 融合后送入 LLM 重排取 TopK。重排按调用点声明的 flash 档位经
// resolver 解析对话客户端；resolver 缺失（未注入）时跳过重排，直接返回融合排序前
// TopK，flash 档位未绑定时返回明确英文错误而不切换到其他档位（见 Retrieve 注释）。
// 每次检索命中后异步回写命中文档的使用统计（use_count / last_used_at），供知识库
// 运营判断哪些文档真正被用到。
type Retriever struct {
	// db core 库连接（knowledge_chunks / knowledge_documents 读取）。
	db *database.DB
	// embed 向量化客户端（把查询文本转为向量）。
	embed    llmaccess.Embedder
	resolver llmaccess.ChatResolver // 可空：为空时跳过 LLM 重排与评估
	params   *config.Params         // 行为参数解析器（检索条数、融合、重排提示词与温度）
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

// retrieveOptions 解析本次检索实际生效的参数：先以行为参数（retrieval.*）为默认值，再叠加
// 调用方经 opts 注入的覆盖，最后做两处归一化（Candidates 非正数时取 TopK；TopK 非正数或
// 超过 Candidates 时取 Candidates）。Retrieve 与 DryRun 共用本方法，保证 dry-run 的改进建议
// 引用的参数与实际检索完全一致。
func (r *Retriever) retrieveOptions(opts ...retriever.Option) *RetrieveOptions {
	settings := r.params.Get()
	o := retriever.GetImplSpecificOptions(&RetrieveOptions{
		TopK:       settings.Retrieval.TopK,
		Candidates: settings.Retrieval.Candidates,
		Fusion:     string(settings.Retrieval.Fusion),
		Weights: retrieval.FusionWeights{
			Vector:  settings.Retrieval.WeightVector,
			Keyword: settings.Retrieval.WeightKeyword,
		},
	}, opts...)
	if o.Candidates <= 0 {
		o.Candidates = o.TopK
	}
	if o.TopK <= 0 || o.TopK > o.Candidates {
		o.TopK = o.Candidates
	}
	return o
}

// Retrieve 执行混合检索：向量路 + 关键词路 → 融合 → 内容去重 → LLM 重排。
// 档位语义：重排声明使用 flash 档位（rerankSlot），该档位未绑定时直接返回英文错误，
// 不切换到其他档位。降级策略：未注入 resolver（重排未启用）或重排调用/解析失败时，
// 回退为融合排序前 TopK（英文注释说明降级行为），检索仍可用。
func (r *Retriever) Retrieve(ctx context.Context, query string, opts ...retriever.Option) ([]*schema.Document, error) {
	o := r.retrieveOptions(opts...)
	if strings.TrimSpace(query) == "" {
		return nil, errors.New("retriever: empty query")
	}

	queryVec, err := r.embed.EmbedStrings(ctx, []string{query})
	if err != nil {
		return nil, errors.WithStack(err)
	}
	vectorHits, err := r.vectorRetrieve(ctx, o, queryVec[0])
	if err != nil {
		return nil, errors.WithStack(err)
	}
	keywordHits, err := r.keywordRetrieve(ctx, o, query)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	cands := retrieval.FuseRetrievalResults(vectorHits, keywordHits, o.Fusion, o.Weights)
	// 内容去重先于候选截断与重排：重复命中会占掉 candidates/topK 名额、把真正独立的候选
	// 挤出短名单，还会让重排在同一段文本的多个副本上重复判定（见 dedupeSimilarResults）
	cands = retrieval.DedupeSimilarResults(cands)
	cands = retrieval.SelectTopK(cands, o.Candidates)

	// 解析重排使用的对话客户端（调用点声明 flash 档位）：未注入 resolver 时跳过重排，
	// 直接返回融合排序前 TopK；档位未绑定时返回英文错误，不切换到其他档位。
	// SkipRerank 为真时连解析都跳过，供基准等需要固定检索口径的调用方使用。
	var final []*retrieval.RetrievalResult
	if o.SkipRerank {
		final = retrieval.SelectTopK(cands, o.TopK)
	} else {
		chat, err := r.resolveRerankChat()
		if err != nil {
			return nil, errors.WithStack(err)
		}
		switch {
		case chat == nil:
			final = retrieval.SelectTopK(cands, o.TopK)
		default:
			if ranked, rerankErr := r.rerank(ctx, chat, query, cands, o.TopK); rerankErr != nil {
				// 重排失败（调用错误或 JSON 解析失败）：降级为融合排序前 TopK。
				final = retrieval.SelectTopK(cands, o.TopK)
			} else {
				final = ranked
			}
		}
	}
	// small-to-big：命中分块所属文档整篇并入结果（见 expandDocuments）。展开发生在重排之后，
	// 使向量/关键词/重排都作用于语义聚焦的小分块，仅最终返回的内容提升为整篇。
	final = r.expandDocuments(ctx, final)
	docs := toSchemaDocuments(final)
	// 命中回写使用统计：仅统计最终返回的文档，异步执行且失败仅告警，不影响检索结果
	r.touchUsageAsync(ctx, docs)
	return docs, nil
}

// rerank 将候选块发给 chat 模型按相关度排序：模型须返回 JSON 数组（按相关度降序的
// 候选序号），解析失败或返回无效序号时返回错误（上层降级为融合排序）。chat 由调用方
// 经 resolveRerankChat 按声明的 flash 档位解析后传入。prompt 与系统指令均为中文，
// 要求模型仅输出 JSON。
func (r *Retriever) rerank(ctx context.Context, chat llmaccess.ChatGenerator, query string, cands []*retrieval.RetrievalResult, topK int) ([]*retrieval.RetrievalResult, error) {
	settings := r.params.Get()
	userMessage, err := buildRerankPrompt(ctx, query, cands, settings.Retrieval.RerankSnippetLimit)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	messages := []*schema.Message{
		schema.SystemMessage(string(settings.Retrieval.RerankSystemPrompt)),
		userMessage,
	}
	// 重排使用低温度（参数 retrieval.rerankTemperature），使排序结果更确定
	resp, err := chat.Generate(ctx, messages, model.WithTemperature(float32(settings.Retrieval.RerankTemperature)))
	if err != nil {
		return nil, errors.WithStack(err)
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
// title、chunkIndex、score 与 complete（内容是否为整篇展开结果），Content 为该块检索文本。
func toSchemaDocuments(results []*retrieval.RetrievalResult) []*schema.Document {
	out := make([]*schema.Document, 0, len(results))
	for _, r := range results {
		out = append(out, &schema.Document{
			ID:      r.DocumentID,
			Content: r.Content,
			MetaData: map[string]any{
				"documentID": r.DocumentID,
				"tenantName": r.TenantName,
				"title":      r.Title,
				"chunkIndex": r.ChunkIndex,
				"score":      r.Score,
				"complete":   r.Complete,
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
}

// Search 按 query 与可选分区对当前租户的知识库执行一次混合检索：租户与文档限定由
// Searcher 持有，模型只能选择分区（format）；检索失败以 errors.WithStack 包装返回（英文），
// 成功时把命中记入采集器并转换为 tools.KnowledgeHit 列表返回。
func (s *Searcher) Search(ctx context.Context, query string, format docconv.Format) ([]tools.KnowledgeHit, error) {
	opts := []retriever.Option{WithTenant(s.TenantName), WithDocIDs(s.DocIDs)}
	if format != "" {
		opts = append(opts, WithFormat(format))
	}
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
			DocumentID: r.DocumentID,
			Title:      r.Title,
			ChunkIndex: r.ChunkIndex,
			Content:    r.Content,
			Score:      r.Score,
			Complete:   r.Complete,
			Citation:   citation,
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

// keywordRetrieve 执行关键词路检索：索引与查询同源词元化（CJK 相邻二元组 + 拉丁词元），
// 查询串中 CJK 二元组按 OR 召回、拉丁词项按 AND 约束，search @@ to_tsquery 过滤且按
// ts_rank 降序取 candidates 条；查询没有任何词元（如纯标点）时跳过本路返回空结果。
func (r *Retriever) keywordRetrieve(ctx context.Context, o *RetrieveOptions, query string) ([]*retrieval.RetrievalResult, error) {
	if o.Candidates <= 0 {
		return nil, nil
	}
	// to_tsquery 不接受空串：无词元时直接跳过关键词路，不构造 SQL
	tsQuery, ok := textsearch.QueryText(query)
	if !ok {
		return nil, nil
	}
	q := r.db.Table("knowledge_chunks AS c").
		Select("c.document_id, c.tenant_name, c.chunk_index, c.heading_path, c.content, d.title, ts_rank(c.search, to_tsquery('simple', ?)) AS score", tsQuery).
		Joins("JOIN knowledge_documents AS d ON d.id = c.document_id AND d.deleted_at IS NULL").
		Where("c.tenant_name IN ?", base.TenantScope(o.TenantName)).
		Where("c.search @@ to_tsquery('simple', ?)", tsQuery)
	if len(o.DocIDs) > 0 {
		q = q.Where("c.document_id IN ?", o.DocIDs)
	}
	if o.Format != "" {
		q = q.Where("d.format = ?", string(o.Format))
	}
	q = q.Order(clause.OrderBy{Expression: gorm.Expr("ts_rank(c.search, to_tsquery('simple', ?)) DESC", tsQuery)}).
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

// expandDocuments 对最终检索结果做 small-to-big 展开（父块 = 整篇文档）：命中分块所属文档整篇
// 拼回后替换该文档首条命中的内容并标记 Complete，同文档的其余命中删除，从而在保持检索粒度
// 的同时让消费方拿到完整规格（分块内容在工具与评估侧会被截断，整篇展开则不再截断）。
// 展开受 retrieval.expandDocLimit 限制（整篇 rune 数超限的文档保持原分块结果）；取数失败仅告警，
// 与使用统计回写同策略：增强逻辑失败绝不中断检索。
func (r *Retriever) expandDocuments(ctx context.Context, results []*retrieval.RetrievalResult) []*retrieval.RetrievalResult {
	if len(results) == 0 {
		return results
	}
	limit := r.params.Get().Retrieval.ExpandDocLimit
	if limit <= 0 {
		return results
	}
	docIDs := resultDocumentIDs(results)
	if len(docIDs) == 0 {
		return results
	}
	fullTexts, err := r.loadDocFullTexts(ctx, docIDs)
	if err != nil {
		r.warnf(ctx, "retriever: load documents for small-to-big expansion failed: %v", err)
		return results
	}
	return mergeExpandedResults(results, fullTexts, limit)
}

// loadDocFullTexts 读取给定文档的整篇检索文本：按分块序号升序拼接「标题路径 + 正文」，
// 与单条命中返回的文本形态一致（见 rowsToResults）。仅读取未软删除的文档；无分块的文档不出现。
func (r *Retriever) loadDocFullTexts(ctx context.Context, docIDs []uint) (map[uint]string, error) {
	var alive []uint
	// KnowledgeDocument 使用 gorm.Model（含 DeletedAt），软删除文档由 GORM 默认作用域自动排除
	if err := r.db.WithContext(ctx).Model(&ai.KnowledgeDocument{}).
		Where("id IN ?", docIDs).
		Pluck("id", &alive).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	if len(alive) == 0 {
		return nil, nil
	}
	var chunks []ai.KnowledgeChunk
	if err := r.db.WithContext(ctx).
		Select("document_id", "chunk_index", "heading_path", "content").
		Where("document_id IN ?", alive).
		Order("document_id, chunk_index").
		Find(&chunks).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	full := make(map[uint]string, len(alive))
	for _, chunk := range chunks {
		full[chunk.DocumentID] += strings.TrimSpace(string(chunk.HeadingPath.Value())+"\n"+string(chunk.Content.Value())) + "\n\n"
	}
	for id, text := range full {
		full[id] = strings.TrimSpace(text)
	}
	return full, nil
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

// touchUsageAsync 以命中文档 ID 异步回写使用统计（每篇命中文档一次自增）：无 ID 时直接返回，
// 写入失败仅告警、绝不中断或影响检索结果。长期记忆与知识库采用同一策略：使用统计是增强信息，
// 不能因它失败而让生成/检索失败。
func (r *Retriever) touchUsageAsync(ctx context.Context, docs []*schema.Document) {
	ids := documentIDsOf(docs)
	if len(ids) == 0 {
		return
	}
	go func() {
		if err := r.TouchUsage(ctx, ids); err != nil {
			r.warnf(ctx, "retriever: touch document usage failed: %v", err)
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
