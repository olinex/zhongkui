// 本文件实现在线端到端基准：把裁剪后的 BEIR 语料导入知识库专用租户（真实切片与向量化），
// 再逐查询走 Retriever 的混合检索链路，按 qrels 计算文档级 Recall@K、MRR@K、NDCG@K 与
// Precision@K。评测只读取外部注入的 AI 组件与 core 库，不修改全局行为参数。

package chunking

import (
	// 标准库
	"context"
	"strings"
	"time"

	// 第三方
	"github.com/cloudwego/eino/components/retriever"
	"github.com/cloudwego/eino/schema"
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// OnlineOptions 是在线基准选项。
type OnlineOptions struct {
	// Tenant 导入目标租户名；为空时由 corpus.Dataset 与档位派生 bench-<dataset>-<scale>
	Tenant string
	// Dataset 数据集名称（用于租户描述）
	Dataset string
	// Rerank 是否启用 LLM 重排
	Rerank bool
	// TopK 检索截断深度：由调用方保证为正数（命令行层统一校验并提供默认值）
	TopK int
	// Paths 本次评测执行的路（config.RetrievalPathHybrid / RetrievalPathVector / RetrievalPathKeyword）：
	// 调用方须传入 retrieval.paths 的合法取值（命令行入口已校验）；混合模式额外统计关键词路对
	// 最终结果的贡献归因。
	Paths config.RetrievalPaths
}

// resolveOnlineTenant 解析在线基准使用的租户：显式 --tenant 优先并校验合法性，否则生成随机名。
// 在线基准每次运行都会清空并重建语料，租户不承载跨轮次的索引归属，因此不需要绑定文件。
func resolveOnlineTenant(explicit string) (string, error) {
	if tenant := strings.TrimSpace(explicit); tenant != "" {
		if err := corpus.ValidateTenantName(tenant); err != nil {
			return "", err
		}
		return tenant, nil
	}
	return corpus.NewTenantName()
}

// EvaluateOnline 执行在线端到端基准：确保基准租户存在并清空旧数据，逐篇导入并索引，再逐查询
// 检索并按 qrels 计算文档级指标。importProgress 与 queryProgress 可为 nil（不上报进度）。
func EvaluateOnline(ctx context.Context, deps corpus.IndexDeps, ds corpus.Dataset, opts OnlineOptions,
	importProgress, queryProgress corpus.CountProgress) (OnlineReport, error) {
	if deps.Core == nil || deps.Knowledge == nil || deps.Retriever == nil || deps.Params == nil {
		return OnlineReport{}, errors.New("rag: online benchmark requires core database, knowledge indexer, retriever and params")
	}
	tenant, err := resolveOnlineTenant(opts.Tenant)
	if err != nil {
		return OnlineReport{}, err
	}
	topK := opts.TopK

	start := time.Now()
	if err := corpus.EnsureTenant(ctx, deps.Core, tenant, opts.Dataset); err != nil {
		return OnlineReport{}, err
	}
	if err := corpus.ClearTenantDocuments(ctx, deps.Core, tenant); err != nil {
		return OnlineReport{}, err
	}
	internalToCorpus, err := corpus.ImportDocuments(ctx, deps, tenant, ds, importProgress)
	if err != nil {
		return OnlineReport{}, err
	}

	var chunkCount int64
	if err := deps.Core.WithContext(ctx).Model(&modelsai.KnowledgeChunk{}).
		Where("tenant_name = ?", tenant).Count(&chunkCount).Error; err != nil {
		return OnlineReport{}, errors.Wrapf(err, "rag: count benchmark chunks for tenant %s", tenant)
	}

	metrics, attribution, err := evaluateQueries(ctx, deps, tenant, ds, internalToCorpus, topK, opts, queryProgress)
	if err != nil {
		return OnlineReport{}, err
	}
	chunkMode := string(deps.Params.Get().Chunking.Mode)
	return OnlineReport{
		Tenant:          tenant,
		ChunkMode:       chunkMode,
		Rerank:          opts.Rerank,
		SearchPath:      string(opts.Paths),
		Documents:       len(ds.Documents),
		Chunks:          int(chunkCount),
		Queries:         len(ds.Queries),
		TopK:            topK,
		RecallAtK:       metrics.recall,
		MRRAtK:          metrics.mrr,
		NDCGAtK:         metrics.ndcg,
		PrecisionAtK:    metrics.precision,
		KeywordCoverage: attribution.coverage(),
		KeywordOnly:     attribution.keyword,
		VectorOnly:      attribution.vector,
		Both:            attribution.both,
		ElapsedMs:       time.Since(start).Milliseconds(),
	}, nil
}

// onlineMetrics 是全部查询的文档级指标平均值。
type onlineMetrics struct {
	// recall 文档级 Recall@K 平均值
	recall float64
	// mrr 文档级 MRR@K 平均值
	mrr float64
	// ndcg 文档级 NDCG@K 平均值
	ndcg float64
	// precision 文档级 Precision@K 平均值（分母固定为 K）
	precision float64
}

// onlineAttribution 是最终结果按检索路的归因计数：逐查询把最终 topK 的文档按「出现在哪一路的
// topK 候选里」分类。它回答「关键词路为最终结果贡献了多少」——混合检索的收益无法从单次指标
// 反推，只能靠三路候选集合求交。
type onlineAttribution struct {
	// keyword 仅关键词路召回的文档数
	keyword int
	// vector 仅向量路召回的文档数
	vector int
	// both 两路都召回的文档数
	both int
}

// coverage 返回最终结果中被关键词路覆盖的比例（仅关键词路 + 两路都召回）；没有任何最终结果
// 时为 0。
func (a onlineAttribution) coverage() float64 {
	total := a.keyword + a.vector + a.both
	if total == 0 {
		return 0
	}
	return float64(a.keyword+a.both) / float64(total)
}

// add 把一条查询的最终排名与两路候选并入归因统计：每条最终文档按是否命中关键词路 / 向量路
// 各自计数一次。
func (a *onlineAttribution) add(ranked, keyword, vector []string) {
	keywordSet := idSet(keyword)
	vectorSet := idSet(vector)
	for _, id := range ranked {
		_, inKeyword := keywordSet[id]
		_, inVector := vectorSet[id]
		switch {
		case inKeyword && inVector:
			a.both++
		case inKeyword:
			a.keyword++
		case inVector:
			a.vector++
		}
	}
}

// idSet 把 ID 序列转为集合。
func idSet(ids []string) map[string]struct{} {
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

// evaluateQueries 逐查询执行检索并按 qrels 计算文档级 Recall@K、MRR@K、NDCG@K 与
// Precision@K 的平均值。paths 决定执行哪一路；混合模式额外跑一次单路检索以统计归因
// （关键词路不调用 embedding，向量路复用同一查询）。
func evaluateQueries(ctx context.Context, deps corpus.IndexDeps, tenant string, ds corpus.Dataset,
	mapping map[string]string, topK int, opts OnlineOptions, progress corpus.CountProgress) (onlineMetrics, onlineAttribution, error) {
	if len(ds.Queries) == 0 {
		return onlineMetrics{}, onlineAttribution{}, errors.New("rag: online benchmark requires at least one query")
	}
	paths := opts.Paths
	baseOptions := []retriever.Option{
		knowledge.WithTenant(tenant),
		knowledge.WithFormat(docconv.FormatMarkdown),
		knowledge.WithRetrieveMaxTopK(topK),
		// 基准按固定 K 条评估指标：关闭自适应，保证每次检索的返回条数与 @K 口径一致
		knowledge.WithAdaptiveTopK(false),
		// 只评测本次导入的语料：系统租户与其他租户的文档不参与候选，否则会占用 topK 名额
		knowledge.WithDocIDs(corpus.CorpusDocIDs(mapping)),
	}
	// 精细重排默认关闭：只有显式开启时才对基准结果精排
	baseOptions = append(baseOptions, knowledge.WithFineRerank(opts.Rerank))
	pathOptions := func(path config.RetrievalPaths) []retriever.Option {
		return append(append([]retriever.Option{}, baseOptions...), knowledge.WithSearchPaths(path))
	}
	selected := pathOptions(paths)
	// 归因只在混合模式下有意义：单路模式没有「另一路」可对比
	attribute := paths == config.RetrievalPathHybrid
	// 归因用的单路调用一律关闭精排：这里要的是「候选来自哪一路」，精排只影响顺序，还会让每次
	// 归因多付两次模型调用
	attributionOptions := func(path config.RetrievalPaths) []retriever.Option {
		options := pathOptions(path)
		return append(options, knowledge.WithFineRerank(false))
	}
	keywordOptions := attributionOptions(config.RetrievalPathKeyword)
	vectorOptions := attributionOptions(config.RetrievalPathVector)

	total := len(ds.Queries)
	var sums onlineMetrics
	var attribution onlineAttribution
	for i, query := range ds.Queries {
		relevant := make(map[string]bool, len(query.DocIDs))
		gains := make(map[string]float64, len(query.DocIDs))
		scores := ds.Qrels[query.ID]
		for _, id := range query.DocIDs {
			relevant[id] = true
			gain := float64(scores[id])
			if gain <= 0 {
				gain = 1
			}
			gains[id] = gain
		}
		if len(relevant) == 0 {
			continue
		}
		docs, retrieveErr := deps.Retriever.Retrieve(ctx, query.Text, selected...)
		if retrieveErr != nil {
			return onlineMetrics{}, onlineAttribution{}, errors.Wrapf(retrieveErr, "rag: retrieve query %s", query.ID)
		}
		ranked := rankCorpusIDs(docs, mapping, topK)
		hits := 0
		hitRank := 0
		for pos, id := range ranked {
			if !relevant[id] {
				continue
			}
			hits++
			if hitRank == 0 {
				hitRank = pos + 1
			}
		}
		sums.recall += float64(hits) / float64(len(relevant))
		sums.precision += float64(hits) / float64(topK)
		if hitRank > 0 {
			sums.mrr += 1 / float64(hitRank)
		}
		sums.ndcg += corpus.NDCGAtK(ranked, gains, topK)
		if attribute {
			keywordIDs, keywordErr := singlePathCorpusIDs(ctx, deps, query.Text, keywordOptions, mapping, topK)
			if keywordErr != nil {
				return onlineMetrics{}, onlineAttribution{}, errors.Wrapf(keywordErr, "rag: retrieve query %s on keyword path", query.ID)
			}
			vectorIDs, vectorErr := singlePathCorpusIDs(ctx, deps, query.Text, vectorOptions, mapping, topK)
			if vectorErr != nil {
				return onlineMetrics{}, onlineAttribution{}, errors.Wrapf(vectorErr, "rag: retrieve query %s on vector path", query.ID)
			}
			attribution.add(ranked, keywordIDs, vectorIDs)
		}
		if progress != nil {
			progress(i+1, total)
		}
	}
	n := float64(total)
	return onlineMetrics{
		recall:    sums.recall / n,
		mrr:       sums.mrr / n,
		ndcg:      sums.ndcg / n,
		precision: sums.precision / n,
	}, attribution, nil
}

// singlePathCorpusIDs 执行一次单路检索并返回其 topK 的 corpus ID 序列（已去重）。
func singlePathCorpusIDs(ctx context.Context, deps corpus.IndexDeps, query string, options []retriever.Option,
	mapping map[string]string, topK int) ([]string, error) {
	docs, err := deps.Retriever.Retrieve(ctx, query, options...)
	if err != nil {
		return nil, err
	}
	return rankCorpusIDs(docs, mapping, topK), nil
}

// rankCorpusIDs 把检索结果按顺序映射回 BEIR corpus ID 并按文档去重，截断到 topK。
func rankCorpusIDs(docs []*schema.Document, mapping map[string]string, topK int) []string {
	seen := make(map[string]bool, len(docs))
	out := make([]string, 0, topK)
	for _, doc := range docs {
		if doc == nil {
			continue
		}
		corpusID, ok := mapping[doc.ID]
		if !ok || seen[corpusID] {
			continue
		}
		seen[corpusID] = true
		out = append(out, corpusID)
		if len(out) == topK {
			break
		}
	}
	return out
}
