// 本文件实现在线端到端基准：把裁剪后的 BEIR 语料导入知识库专用租户（真实切片与向量化），
// 再逐查询走 Retriever 的混合检索链路，按 qrels 计算文档级 Recall@K、MRR@K、NDCG@K 与
// Precision@K。评测只读取外部注入的 AI 组件与 core 库，不修改全局行为参数。

package rag

import (
	// 标准库
	"context"
	"strconv"
	"strings"
	"time"

	// 第三方
	"github.com/cloudwego/eino/components/retriever"
	"github.com/cloudwego/eino/schema"
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	coremodel "zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

const (
	// tenantPrefix 是基准租户名称前缀。
	tenantPrefix = "bench-"
	// tenantNameMax 是租户名列宽（VARCHAR(32)）。
	tenantNameMax = 32
)

// OnlineDeps 是在线基准所需的外部依赖，由命令层从 AI 运行时与 core 库注入。
type OnlineDeps struct {
	// Core core 库连接（基准租户与知识文档读写）
	Core *database.DB
	// Knowledge 知识库索引器（清洗、切片、向量化与落库）
	Knowledge *knowledge.Knowledge
	// Retriever 知识库混合检索器（真实检索链路）
	Retriever *knowledge.Retriever
	// Params 行为参数读取器（读取当前切片模式用于报告）
	Params *config.Params
}

// OnlineOptions 是在线基准选项。
type OnlineOptions struct {
	// Tenant 导入目标租户名；为空时由 Dataset 派生 bench-<dataset>
	Tenant string
	// Dataset 数据集名称（用于派生租户名与租户描述）
	Dataset string
	// Rerank 是否启用 LLM 重排
	Rerank bool
	// TopK 检索截断深度，非正数时按 DefaultTopK
	TopK int
	// Paths 本次评测执行的路（config.RetrievalPathHybrid / RetrievalPathVector / RetrievalPathKeyword）：
	// 调用方须传入 retrieval.paths 的合法取值（命令行入口已校验）；混合模式额外统计关键词路对
	// 最终结果的贡献归因。
	Paths config.RetrievalPaths
}

// CountProgress 是按条数的进度回调：done 为已完成数，total 为总数。
type CountProgress func(done, total int)

// BenchmarkTenantName 由数据集名称派生基准租户名：bench-<名称>，名称只保留小写字母、数字与
// 连字符并截断到租户列宽；派生结果为空或等于 system 时返回错误。
func BenchmarkTenantName(dataset string) (string, error) {
	var builder strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(dataset)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
			builder.WriteRune(r)
		default:
			builder.WriteRune('-')
		}
	}
	name := strings.Trim(builder.String(), "-")
	if name == "" {
		return "", errors.New("rag: dataset name is empty after normalization")
	}
	tenant := tenantPrefix + name
	if len(tenant) > tenantNameMax {
		tenant = strings.TrimRight(tenant[:tenantNameMax], "-")
	}
	if tenant == tenantPrefix || tenant == "system" {
		return "", errors.Newf("rag: derived tenant name %q is invalid", tenant)
	}
	return tenant, nil
}

// EvaluateOnline 执行在线端到端基准：确保基准租户存在并清空旧数据，逐篇导入并索引，再逐查询
// 检索并按 qrels 计算文档级指标。importProgress 与 queryProgress 可为 nil（不上报进度）。
func EvaluateOnline(ctx context.Context, deps OnlineDeps, ds Dataset, opts OnlineOptions,
	importProgress, queryProgress CountProgress) (OnlineReport, error) {
	if deps.Core == nil || deps.Knowledge == nil || deps.Retriever == nil || deps.Params == nil {
		return OnlineReport{}, errors.New("rag: online benchmark requires core database, knowledge indexer, retriever and params")
	}
	tenant, err := resolveTenantName(opts)
	if err != nil {
		return OnlineReport{}, err
	}
	topK := opts.TopK
	if topK <= 0 {
		topK = DefaultTopK
	}

	start := time.Now()
	if err := ensureTenant(ctx, deps.Core, tenant, opts.Dataset); err != nil {
		return OnlineReport{}, err
	}
	if err := clearTenantDocuments(ctx, deps.Core, tenant); err != nil {
		return OnlineReport{}, err
	}
	internalToCorpus, err := importDocuments(ctx, deps, tenant, ds, importProgress)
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

// resolveTenantName 解析导入目标租户：显式指定优先，否则由数据集名称派生。
func resolveTenantName(opts OnlineOptions) (string, error) {
	if tenant := strings.TrimSpace(opts.Tenant); tenant != "" {
		if len(tenant) > tenantNameMax {
			return "", errors.Newf("rag: tenant name %q exceeds %d characters", tenant, tenantNameMax)
		}
		return tenant, nil
	}
	return BenchmarkTenantName(opts.Dataset)
}

// ensureTenant 确保基准租户存在：不存在时按「系统自身开通」创建一个可用租户。
func ensureTenant(ctx context.Context, coreDB *database.DB, tenant, dataset string) error {
	var existing coremodel.Tenant
	err := coreDB.WithContext(ctx).Where("name = ?", tenant).First(&existing).Error
	switch {
	case err == nil:
		return nil
	case errors.Is(err, gorm.ErrRecordNotFound):
		row := &coremodel.Tenant{
			Name:        tenant,
			Description: "RAG 基准数据集 " + dataset,
			Status:      models.TenantStatusActive,
			CreatedBy:   serializer.NewNilHexUUIDv4(),
		}
		if createErr := coreDB.WithContext(ctx).Create(row).Error; createErr != nil {
			return errors.Wrapf(createErr, "rag: create benchmark tenant %s", tenant)
		}
		return nil
	default:
		return errors.Wrapf(err, "rag: read benchmark tenant %s", tenant)
	}
}

// importDocuments 清空后导入并索引全部文档，返回「内部文档 ID → BEIR corpus ID」映射。
func importDocuments(ctx context.Context, deps OnlineDeps, tenant string, ds Dataset,
	progress CountProgress) (map[string]string, error) {
	mapping := make(map[string]string, len(ds.Documents))
	total := len(ds.Documents)
	for i, item := range ds.Documents {
		doc := &modelsai.KnowledgeDocument{
			TenantName: tenant,
			Title:      item.ID,
			Content:    serializer.NewCrypto([]byte(item.Text)),
			Format:     docconv.FormatMarkdown,
			Status:     models.KnowledgeDocStatusReady,
		}
		if err := deps.Core.WithContext(ctx).Create(doc).Error; err != nil {
			return nil, errors.Wrapf(err, "rag: create document %s", item.ID)
		}
		if err := deps.Knowledge.IndexDocument(ctx, doc); err != nil {
			return nil, errors.Wrapf(err, "rag: index document %s", item.ID)
		}
		mapping[strconv.FormatUint(uint64(doc.ID), 10)] = item.ID
		if progress != nil {
			progress(i+1, total)
		}
	}
	return mapping, nil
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
func evaluateQueries(ctx context.Context, deps OnlineDeps, tenant string, ds Dataset,
	mapping map[string]string, topK int, opts OnlineOptions, progress CountProgress) (onlineMetrics, onlineAttribution, error) {
	if len(ds.Queries) == 0 {
		return onlineMetrics{}, onlineAttribution{}, errors.New("rag: online benchmark requires at least one query")
	}
	paths := opts.Paths
	baseOptions := []retriever.Option{
		knowledge.WithTenant(tenant),
		knowledge.WithFormat(docconv.FormatMarkdown),
		knowledge.WithRetrieveTopK(topK),
	}
	if !opts.Rerank {
		baseOptions = append(baseOptions, knowledge.WithSkipRerank())
	}
	pathOptions := func(path config.RetrievalPaths) []retriever.Option {
		return append(append([]retriever.Option{}, baseOptions...), knowledge.WithSearchPaths(path))
	}
	selected := pathOptions(paths)
	// 归因只在混合模式下有意义：单路模式没有「另一路」可对比
	attribute := paths == config.RetrievalPathHybrid
	// 归因用的单路调用一律跳过重排：这里要的是「候选来自哪一路」，重排只影响顺序，还会让每次
	// 归因多付两次模型调用
	attributionOptions := func(path config.RetrievalPaths) []retriever.Option {
		options := pathOptions(path)
		if opts.Rerank {
			options = append(options, knowledge.WithSkipRerank())
		}
		return options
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
		sums.ndcg += ndcgAtK(ranked, gains, topK)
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
func singlePathCorpusIDs(ctx context.Context, deps OnlineDeps, query string, options []retriever.Option,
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

// clearTenantDocuments 硬删除基准租户的全部知识分块与文档（含软删除行），供重复运行前清空
// 与 --cleanup 复用；租户行本身保留，避免每次基准都重建租户。
func clearTenantDocuments(ctx context.Context, coreDB *database.DB, tenant string) error {
	return coreDB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Unscoped().Where("tenant_name = ?", tenant).Delete(&modelsai.KnowledgeChunk{}).Error; err != nil {
			return errors.Wrapf(err, "rag: clear chunks of tenant %s", tenant)
		}
		if err := tx.Unscoped().Where("tenant_name = ?", tenant).Delete(&modelsai.KnowledgeDocument{}).Error; err != nil {
			return errors.Wrapf(err, "rag: clear documents of tenant %s", tenant)
		}
		return nil
	})
}

// CleanupTenant 清理基准租户的文档与分块（保留租户行），供命令在 --cleanup 时调用。
func CleanupTenant(ctx context.Context, coreDB *database.DB, tenant string) error {
	if coreDB == nil {
		return errors.New("rag: cleanup requires a core database connection")
	}
	if strings.TrimSpace(tenant) == "" {
		return errors.New("rag: cleanup requires a tenant name")
	}
	return clearTenantDocuments(ctx, coreDB, tenant)
}
