// 本文件承载基准索引的复用校验：在不重新向量化的前提下判断基准租户现有索引是否仍然对应当前
// 数据集，从而让调参、对比 arm 等不改索引的重复评测跳过导入与 embedding 开销。
package corpus

import (
	// 标准库
	"context"
	"strconv"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// IndexReusable 报告基准租户的现有索引能否直接复用，并返回「内部文档 ID → 数据集文档 ID」映射：
// 文档数与标题集合必须与数据集一致，每篇文档的内容 HMAC 摘要必须与数据集正文一致、且分块数大于 0，
// 全部文档的分块数之和必须等于库内实际分块数。任一条件不满足即返回可复用=false 与空映射。
// 切片参数与 embedding 模型的变化无法从库内状态推断，调用方须在口径变更后强制重建。
func IndexReusable(ctx context.Context, coreDB *database.DB, tenant string, ds Dataset) (bool, map[string]string, error) {
	var rows []ai.KnowledgeDocument
	if err := coreDB.WithContext(ctx).
		Select("id", "title", "hash", "chunk_count").
		Where("tenant_name = ?", tenant).
		Find(&rows).Error; err != nil {
		return false, nil, errors.Wrapf(err, "rag: load indexed documents of tenant %s", tenant)
	}
	if len(rows) != len(ds.Documents) || len(rows) == 0 {
		return false, nil, nil
	}
	contents := make(map[string]string, len(ds.Documents))
	for _, doc := range ds.Documents {
		contents[doc.ID] = doc.Text
	}
	mapping := make(map[string]string, len(rows))
	expectedChunks := 0
	for _, row := range rows {
		text, ok := contents[row.Title]
		if !ok || row.ChunkCount <= 0 {
			return false, nil, nil
		}
		want, err := crypto.DigestForField(&ai.KnowledgeDocument{}, "hash", "json", []byte(text))
		if err != nil {
			return false, nil, errors.WithStack(err)
		}
		if row.Hash.Digest() != want {
			return false, nil, nil
		}
		mapping[strconv.FormatUint(uint64(row.ID), 10)] = row.Title
		expectedChunks += row.ChunkCount
	}
	var actualChunks int64
	if err := coreDB.WithContext(ctx).Model(&ai.KnowledgeChunk{}).
		Where("tenant_name = ?", tenant).Count(&actualChunks).Error; err != nil {
		return false, nil, errors.Wrapf(err, "rag: count indexed chunks of tenant %s", tenant)
	}
	if actualChunks != int64(expectedChunks) {
		return false, nil, nil
	}
	return true, mapping, nil
}
