// 本文件承载基准语料的导入装置：把语料逐篇写入知识库后调用真实索引器，并在导入后收集表统计。
// 切片基准与 RAG 端到端基准共用同一套导入口径，保证两侧的语料与切片完全一致；租户命名与清空
// 见 tenant.go。
package corpus

import (
	// 标准库
	"context"
	"sort"
	"strconv"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// EmbeddingIdentity 是基准索引所用 embedding 模型的标识：模型与向量维度一致时向量口径才可比，
// 因此它与检索、切片参数一起进入基线指纹。
type EmbeddingIdentity struct {
	// Name 模型在注册表中的本地标识（llm_models.name）
	Name string `json:"name"`
	// Model 供应商侧的模型名
	Model string `json:"model"`
	// Dimensions 向量维度
	Dimensions int `json:"dimensions"`
}

// IndexDeps 是基准导入与在线检索所需的外部依赖，由命令层从 AI 运行时与 core 库注入。
type IndexDeps struct {
	// Core core 库连接（基准租户与知识文档读写）
	Core *database.DB
	// Knowledge 知识库索引器（清洗、切片、向量化与落库）
	Knowledge *knowledge.Knowledge
	// Retriever 知识库混合检索器（真实检索链路）
	Retriever *knowledge.Retriever
	// Params 行为参数读取器（读取当前切片模式与预算用于报告）
	Params *config.Params
	// Chat 答案级评测使用的对话客户端（可空）：只在启用答案级评测时用到，由调用方按检索重排
	// 同一档位解析后注入。
	Chat llmaccess.ChatGenerator
	// Embedding 索引所用 embedding 模型的标识（进入基线指纹）：由命令层从 AI 运行时快照读取
	Embedding EmbeddingIdentity
}

// CountProgress 是按条数的进度回调：done 为已完成数，total 为总数。
type CountProgress func(done, total int)

// AnalyzeIndexTables 立即收集知识文档与分块表的统计信息：基准导入是一次性大批量写入，若等
// autovacuum 自动 ANALYZE，前后两次评测可能落在不同的执行计划上（向量检索走索引扫描或顺序扫描会
// 给出略有差异的近邻），使基线与复跑之间出现无法归因的指标抖动。因此评测入口在重建索引后与
// 复用既有索引前都显式收集统计，让「生成基线」与「复跑比较」共享同一份计划前提。
func AnalyzeIndexTables(ctx context.Context, coreDB *database.DB) error {
	for _, table := range []string{"knowledge_documents", "knowledge_chunks"} {
		if err := coreDB.WithContext(ctx).Exec("ANALYZE " + table).Error; err != nil {
			return errors.Wrapf(err, "rag: analyze %s", table)
		}
	}
	return nil
}

// ImportDocuments 清空后导入并索引全部文档，返回「内部文档 ID → 数据集文档 ID」映射。
func ImportDocuments(ctx context.Context, deps IndexDeps, tenant string, ds Dataset,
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

// CorpusDocIDs 从导入映射中取出本批次的知识文档 ID（升序）：基准只评测本次导入的语料，
// 检索时用它限定文档范围，避免系统租户或其他租户的文档占用候选、注入正文与 topK 名额。
func CorpusDocIDs(mapping map[string]string) []uint {
	ids := make([]uint, 0, len(mapping))
	for raw := range mapping {
		id, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			continue
		}
		ids = append(ids, uint(id))
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
