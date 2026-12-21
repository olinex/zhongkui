// 本文件声明生成知识文档分区同步的载体与规划：派生文档与库内既有文档的比对结构、重建计划，
// 以及文档内容摘要的计算。
package knowledge

import (
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// GeneratedKnowledgeDoc 是由代码注释派生的生成知识文档的通用载体（叙述页等）：Key/Title 均为稳定键
// （Title 作为入库与去重的稳定键），Content 为 Markdown 正文。文档集由调用方从注释抽取模型派生后
// 传入，本包不自行派生。
type GeneratedKnowledgeDoc struct {
	// Key 生成条目的稳定键（同一包内唯一）
	Key string
	// Title 文档标题，同时作为入库与同步判定的稳定键
	Title string
	// Content 文档正文（Markdown）
	Content string
}

// 注释生成文档（叙述页等）在知识库中按 format 分区隔离：以 docconv.FormatGenerated 落库，与
// 人工导入/手工录入的业务文档可区分。同步某一分区只读取、创建、更新与删除该 format 的文档，
// 绝不触碰其余格式的文档。

// existingGeneratedDoc 是已入库生成文档的摘要视图：仅取同步判定所需的 ID、标题与内容摘要，
// 不载入正文密文与向量。
type existingGeneratedDoc struct {
	// ID 文档 ID。
	ID uint
	// Title 文档标题，为分区内的稳定键。
	Title string
	// Hash 文档内容摘要（IndexDocument 写入的 HMAC-SHA256），与派生内容摘要比对判定是否需更新。
	Hash string
}

// partitionUpdate 描述一条需更新正文的生成文档。
type partitionUpdate struct {
	// DocID 既有文档 ID。
	DocID uint
	// Title 稳定标题（同时作为文档标题）。
	Title string
	// Content 新正文（Markdown）。
	Content string
}

// partitionRebuildPlan 是一次分区同步的差异计划：需新增、需更新正文、需删除的文档。
type partitionRebuildPlan struct {
	// create 生成集合中新增、库中不存在的文档。
	create []GeneratedKnowledgeDoc
	// update 库中已存在但正文摘要变化的文档。
	update []partitionUpdate
	// delete 库中存在但生成集合已移除的文档 ID。
	delete []uint
}

// empty 报告计划是否为空（无需任何写入），用于幂等短路。
func (p partitionRebuildPlan) empty() bool {
	return len(p.create) == 0 && len(p.update) == 0 && len(p.delete) == 0
}

// buildPartitionRebuildPlan 比较派生文档与已入库文档，产出新增/更新/删除差异（纯函数，不触达
// 数据库）：标题为稳定键；既有摘要与派生摘要一致即视为未变而跳过；库中存在但生成集合已无的标题
// 进入删除集。派生内容摘要不可计算时返回错误。
func buildPartitionRebuildPlan(derived []GeneratedKnowledgeDoc, existing []existingGeneratedDoc) (partitionRebuildPlan, error) {
	byTitle := make(map[string]existingGeneratedDoc, len(existing))
	for _, doc := range existing {
		byTitle[doc.Title] = doc
	}
	var plan partitionRebuildPlan
	seen := make(map[string]struct{}, len(derived))
	for _, item := range derived {
		seen[item.Title] = struct{}{}
		hash, err := contentDigest(item.Content)
		if err != nil {
			return partitionRebuildPlan{}, errors.WithStack(err)
		}
		doc, ok := byTitle[item.Title]
		switch {
		case !ok:
			plan.create = append(plan.create, item)
		case doc.Hash != hash:
			plan.update = append(plan.update, partitionUpdate{
				DocID:   doc.ID,
				Title:   item.Title,
				Content: item.Content,
			})
		}
	}
	for _, doc := range existing {
		if _, ok := seen[doc.Title]; !ok {
			plan.delete = append(plan.delete, doc.ID)
		}
	}
	return plan, nil
}

// contentDigest 计算生成文档正文的内容摘要，复用文档 hash 字段的密钥与算法，使派生摘要与
// IndexDocument 落库的摘要可直接等值比对。
func contentDigest(content string) (string, error) {
	return crypto.DigestForField(&ai.KnowledgeDocument{}, "hash", "json", []byte(content))
}
