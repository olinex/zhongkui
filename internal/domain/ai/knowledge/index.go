// 本文件是知识库服务主体 Knowledge 及其全部方法：文档入库与重建索引时的清洗、分块、向量化落库，
// 生成知识文档的分区同步，以及删除与按租户重建。
package knowledge

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/eino/schema"
	"gorm.io/gorm"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/docclean"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/textsearch"
)

// Knowledge 是知识库索引的入口：负责文档清洗、切块、向量化落库（knowledge_chunks）与
// 文档/分块删除。持有 gorm DB、向量化客户端、对话解析回调与行为参数解析器。
// 切片器不在构造期缓存：每次索引按当前参数与文档来源重建，使切片模式与 token 预算的
// 参数热更新无需重启服务即生效。
type Knowledge struct {
	// db core 库连接（knowledge_chunks / knowledge_documents 读写）。
	db *database.DB
	// embed 向量化客户端（把分块检索文本转为向量）。
	embed llmaccess.Embedder
	// chats 按档位解析对话模型（semantic 模式取 flash 档位）；可空，为空时该模式回落 recursive。
	chats llmaccess.ChatResolver
	// params 行为参数解析器（切片模式与 token 预算）。
	params *config.Params
	// logger 可空：为 nil 时跳过清洗报告与语义回落告警日志。
	logger *logging.Logger
}

// NewKnowledge 构造 Knowledge；db/embed/params 任一为空时返回英文错误。chats 可为 nil，
// 此时语义切片没有可用对话模型，索引按回落策略改用 recursive 模式；logger 可为 nil
// （内部判空后再用）。
func NewKnowledge(db *database.DB, embed llmaccess.Embedder, chats llmaccess.ChatResolver, params *config.Params, logger *logging.Logger) (*Knowledge, error) {
	if db == nil {
		return nil, errors.New("knowledge: nil database")
	}
	if embed == nil {
		return nil, errors.New("knowledge: nil embedder")
	}
	if params == nil {
		return nil, errors.New("knowledge: nil params")
	}
	return &Knowledge{db: db, embed: embed, chats: chats, params: params, logger: logger}, nil
}

// IndexDocument 对文档执行切片与向量化，并在单事务内删除该文档旧分块后插入新分块，
// 最后更新 doc.ChunkCount 与 doc.Hash。分块索引文本的两种用途分别取值：文本向量化用
// 「标题路径 + 正文」原文，search 列则用该原文经 textsearch.IndexText 词元化后的词元串，
// 再经 to_tsvector('simple', ...) SQL 表达式写入。中文没有空格分词，必须词元化才能被
// simple 配置切出可检索的 lexeme，直接写入原文会整段成为单个超长 lexeme 而恒不命中。
func (k *Knowledge) IndexDocument(ctx context.Context, doc *ai.KnowledgeDocument) error {
	_, err := k.indexDocument(ctx, doc)
	return errors.WithStack(err)
}

// indexDocument 是 IndexDocument 的实现体，同时返回本次向量化的 token 用量（contract.EmbedUsage）：
// 逐块计算索引文本后经 embedStringsWithUsage 向量化，其余切片、hash 计算与事务落库逻辑与
// IndexDocument 完全一致。供需要上报用量的同步链路（ReindexTenant、SyncGeneratedDocs）复用。
func (k *Knowledge) indexDocument(ctx context.Context, doc *ai.KnowledgeDocument) (contract.EmbedUsage, error) {
	if doc == nil {
		return contract.EmbedUsage{}, errors.New("knowledge: nil document")
	}
	plaintext := string(doc.Content.Value())
	chunks, err := k.chunkDocument(ctx, doc)
	if err != nil {
		return contract.EmbedUsage{}, errors.WithStack(err)
	}
	// 每块索引原文 = 标题路径 + 正文，只用于文本向量化；同一原文另经 textsearch.IndexText
	// 词元化为 searchTexts 供 search 列使用，两者不再共用同一变量：词元串会污染向量语义，
	// 而原文直接写入 tsvector 时中文无法被 simple 配置切分。
	texts := make([]string, len(chunks))
	searchTexts := make([]string, len(chunks))
	for i, c := range chunks {
		path, _ := c.MetaData["headingPath"].(string)
		texts[i] = strings.TrimSpace(path + "\n" + c.Content)
		searchTexts[i] = textsearch.IndexText(texts[i])
	}
	vectors := make([][]float64, len(chunks))
	var usage contract.EmbedUsage
	if len(texts) > 0 {
		if vectors, usage, err = llmaccess.EmbedStringsWithUsage(ctx, k.embed, texts); err != nil {
			return contract.EmbedUsage{}, errors.WithStack(err)
		}
	}
	// 内容摘要为带密钥的 HMAC-SHA256：明文不落库，同时摘要确定可比，供过期判定使用
	hash, err := crypto.DigestForField(&ai.KnowledgeDocument{}, "hash", "json", []byte(plaintext))
	if err != nil {
		return contract.EmbedUsage{}, errors.WithStack(err)
	}
	return usage, k.db.Transaction(func(tx *gorm.DB) error {
		// 单事务内先清旧块再插入新块，保证索引原子替换
		if err := tx.Where("document_id = ?", doc.ID).Delete(&ai.KnowledgeChunk{}).Error; err != nil {
			return errors.WithStack(err)
		}
		for i, c := range chunks {
			path, _ := c.MetaData["headingPath"].(string)
			// 标题路径与正文经 crypto 序列化器加密落库（Create 走结构体路径，序列化器生效）
			chunk := &ai.KnowledgeChunk{
				DocumentID:  doc.ID,
				TenantName:  doc.TenantName,
				ChunkIndex:  i,
				HeadingPath: serializer.NewCrypto([]byte(path)),
				Content:     serializer.NewCrypto([]byte(c.Content)),
				Embedding:   retrieval.ToFloat32(vectors[i]),
			}
			if err := tx.Create(chunk).Error; err != nil {
				return errors.WithStack(err)
			}
			// search 列为 tsvector，入参必须是 textsearch 词元化后的词元串（原文无法被 simple 配置切分）
			if err := tx.Model(&ai.KnowledgeChunk{}).
				Where("id = ?", chunk.ID).
				Updates(map[string]any{"search": gorm.Expr("to_tsvector('simple', ?)", searchTexts[i])}).Error; err != nil {
				return errors.WithStack(err)
			}
		}
		// 采用结构体 + Select 更新而非 map：hash 经 hash 序列化器落库，
		// map 更新走 clause.Assignment 直写会绕过序列化器
		return tx.Model(&ai.KnowledgeDocument{}).
			Where("id = ?", doc.ID).
			Select("chunk_count", "hash").
			Updates(&ai.KnowledgeDocument{
				ChunkCount: len(chunks),
				Hash:       serializer.NewHashDigest(hash),
			}).Error
	})
}

// Reindex 重新切片并重建文档的分块索引。IndexDocument 本身即在事务内先清旧块，
// 因此 Reindex 直接复用 IndexDocument。
func (k *Knowledge) Reindex(ctx context.Context, doc *ai.KnowledgeDocument) error {
	return k.IndexDocument(ctx, doc)
}

// cleanProfile 按文档来源格式返回清洗画像：markdown / txt / pdf / docx 各用本来源画像；
// generated / native_api / schema / capability 由代码渲染为 markdown 形态，按 markdown 画像清洗
// （只整理行尾空白、控制字符、宽空格与连续空行，围栏代码块与表格等结构块受保护零改写）；
// 其余未知格式走直通画像（原文返回、零改写）。
func cleanProfile(format docconv.Format) docclean.Profile {
	switch format {
	case docconv.FormatGenerated, docconv.FormatNativeApi, docconv.FormatSchema, docconv.FormatCapability:
		profile, _ := docclean.ProfileFor(docclean.SourceMarkdown)
		return profile
	}
	// 已知来源与未知来源都由 ProfileFor 给出画像：未知来源返回直通画像
	profile, _ := docclean.ProfileFor(docclean.Source(format))
	return profile
}

// chunkSource 组装切片输入文档：正文为清洗后文本，MetaData 携带租户、文档标识与标题供分块继承。
func chunkSource(doc *ai.KnowledgeDocument, content string) *schema.Document {
	id := strconv.FormatUint(uint64(doc.ID), 10)
	return &schema.Document{
		ID:      id,
		Content: content,
		MetaData: map[string]any{
			"tenant":     doc.TenantName,
			"documentID": id,
			"title":      doc.Title,
		},
	}
}

// transformRecursive 用当前预算执行一次递归降级切片：recursive 模式与语义模式的整篇回落共用。
func transformRecursive(ctx context.Context, source llm.Source, src *schema.Document, sizeTokens, overlapTokens, minSizeTokens int) ([]*schema.Document, error) {
	return llm.NewRecursiveChunker(source, sizeTokens, overlapTokens, minSizeTokens).
		Transform(ctx, []*schema.Document{src})
}

// chunkDocument 对文档正文执行「按来源清洗 → 按当前参数选切片模式 → 切片」：
//   - 清洗画像按 doc.Format 选择，清洗文本只用于切片与向量化，文档 hash 仍基于未清洗原文
//     （见 indexDocument），因此正文未变时索引不会因清洗判定过期；
//   - 切片模式每次索引时读取 chunking.mode：structural 走结构感知、recursive 走多级分隔符
//     降级、semantic 走对话模型断点；预算取 chunking.sizeTokens / overlapTokens / minSizeTokens，
//     语义模式另取 chunking.semanticWindowTokens 与 chunking.semanticSystemPrompt；
//   - 语义模式没有可解析的对话模型时整篇回落 recursive 并计一次回落，模型在部分窗口失败时由
//     切片器按窗口回落，两种情况都不中断索引；
//   - 清洗报告、生效模式与语义回落窗口数记入 debug 日志（logger 为 nil 时跳过）：逐篇明细
//     属于排障信息，批量导入时输出到 info 会把进度条与汇总刷成大量噪声。
func (k *Knowledge) chunkDocument(ctx context.Context, doc *ai.KnowledgeDocument) ([]*schema.Document, error) {
	if doc == nil {
		return nil, errors.New("knowledge: nil document")
	}
	plaintext := string(doc.Content.Value())
	cleaned, report := docclean.Clean(plaintext, cleanProfile(doc.Format))
	if k.logger != nil {
		k.logger.Ctx(ctx).Debugf("knowledge: cleaned document %d (format %q): runes %d -> %d, "+
			"trimmedLineEnds %d, collapsedBlankRuns %d, removedControlChars %d, removedZeroWidth %d, "+
			"normalizedSpaces %d, removedRepeatedLines %d, removedPageNumbers %d, mergedSoftLines %d",
			doc.ID, doc.Format, report.RunesBefore, report.RunesAfter, report.TrimmedLineEnds,
			report.CollapsedBlankRuns, report.RemovedControlChars, report.RemovedZeroWidth,
			report.NormalizedSpaces, report.RemovedRepeatedLines, report.RemovedPageNumbers,
			report.MergedSoftLines)
	}
	src := chunkSource(doc, cleaned)
	source := llm.Source(doc.Format)
	settings := k.params.Get()
	sizeTokens := settings.Chunking.SizeTokens
	overlapTokens := settings.Chunking.OverlapTokens
	minSizeTokens := settings.Chunking.MinSizeTokens
	requested := settings.Chunking.Mode
	effective := requested
	fallbackWindows := 0
	var (
		chunks []*schema.Document
		err    error
	)
	switch requested {
	case llm.ChunkModeRecursive:
		chunks, err = transformRecursive(ctx, source, src, sizeTokens, overlapTokens, minSizeTokens)
	case llm.ChunkModeSemantic:
		chat, chatErr := llmaccess.FlashChat(k.chats)
		if chatErr != nil {
			// 没有可解析的对话模型：整篇回落 recursive 并计一次回落，索引不中断
			effective, fallbackWindows = llm.ChunkModeRecursive, 1
			k.warnf(ctx, "knowledge: document %d falls back to recursive chunking, no chat model: %v", doc.ID, chatErr)
			chunks, err = transformRecursive(ctx, source, src, sizeTokens, overlapTokens, minSizeTokens)
			break
		}
		result := llm.NewSemanticChunker(source, chat, llm.SemanticOptions{
			SizeTokens:    sizeTokens,
			OverlapTokens: overlapTokens,
			MinSizeTokens: minSizeTokens,
			WindowTokens:  settings.Chunking.SemanticWindowTokens,
			SystemPrompt:  string(settings.Chunking.SemanticSystemPrompt),
		}).Split(ctx, src)
		chunks, fallbackWindows = result.Chunks, result.FallbackWindows
		if fallbackWindows > 0 {
			k.warnf(ctx, "knowledge: document %d semantic chunking fell back to recursive for %d window(s)", doc.ID, fallbackWindows)
		}
	default:
		// structural：结构感知切片（chunking.mode 为封闭取值，仅含 structural/recursive/semantic）
		chunks, err = llm.NewMarkdownChunker(source, sizeTokens, overlapTokens, minSizeTokens).
			Transform(ctx, []*schema.Document{src})
	}
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if k.logger != nil {
		k.logger.Ctx(ctx).Debugf("knowledge: document %d chunked with mode %q (requested %q): "+
			"sizeTokens %d, overlapTokens %d, minSizeTokens %d, chunks %d, semantic fallback windows %d",
			doc.ID, effective, requested, sizeTokens, overlapTokens, minSizeTokens, len(chunks), fallbackWindows)
	}
	return chunks, nil
}

// warnf 在 logger 非空时输出告警。
func (k *Knowledge) warnf(ctx context.Context, format string, args ...any) {
	if k.logger == nil {
		return
	}
	k.logger.Ctx(ctx).Warnf(format, args...)
}

// ReindexTenant 以当前 embedding 模型为准，重建租户下全部知识文档的分块与向量索引：
// 逐篇读取文档正文（经 crypto 序列化器解密）后复用 indexDocument 重新切片、向量化与落库，
// 供更换 embedding 模型（维度或语义变化）后让 knowledge_chunks 与当前模型对齐。仅处理未软删除
// 的文档，不改文档正文；返回实际重建的文档篇数，中途失败即返回该错误（已处理的文档不回滚，
// 再次执行按同一全集继续收敛）。查询必须带上 format：清洗画像与切片来源都由文档格式派生，
// 缺失格式会退回直通画像并改变分块口径。report 为进度上报入口（为 nil 时不上报）：查询文档后
// 上报一次 Start(文档总数)，每篇成功后上报一次 Step（Action=contract.SyncActionReindex，含标题、
// 耗时与 token 用量），结束（含提前失败）时经 defer 上报一次 Finish。tenantName 为空时返回英文错误。
func (k *Knowledge) ReindexTenant(ctx context.Context, tenantName string, report contract.SyncReporter) (int, error) {
	if strings.TrimSpace(tenantName) == "" {
		return 0, errors.New("knowledge: empty tenant for reindex")
	}
	var docs []ai.KnowledgeDocument
	if err := k.db.WithContext(ctx).
		Select("id", "tenant_name", "title", "content", "format").
		Where("tenant_name = ?", tenantName).
		Find(&docs).Error; err != nil {
		return 0, errors.WithStack(err)
	}
	contract.ReportStart(report, len(docs))
	defer contract.ReportFinish(report)
	for i := range docs {
		start := time.Now()
		usage, err := k.indexDocument(ctx, &docs[i])
		if err != nil {
			return i, errors.WithStack(err)
		}
		contract.ReportStep(report, contract.SyncProgressItem{
			Title:     docs[i].Title,
			Action:    contract.SyncActionReindex,
			Count:     1,
			ElapsedMs: time.Since(start).Milliseconds(),
			Usage:     usage,
		})
	}
	return len(docs), nil
}

// DeleteDocument 删除文档及其分块：先显式删除分块（文档为软删除，DB 级联不生效），
// 再软删除文档本身，两步在同一事务内完成。
func (k *Knowledge) DeleteDocument(ctx context.Context, docID uint) error {
	return k.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("document_id = ?", docID).Delete(&ai.KnowledgeChunk{}).Error; err != nil {
			return errors.WithStack(err)
		}
		if err := tx.Where("id = ?", docID).Delete(&ai.KnowledgeDocument{}).Error; err != nil {
			return errors.WithStack(err)
		}
		return nil
	})
}

// SyncGeneratedDocs 以传入的生成文档集为准，幂等同步指定租户下 format 分区的文档：新增文档集
// 中新出现的条目、更新正文变化的条目、删除库中已有但文档集已移除的条目；正文未变的条目原样保留
// （不重复向量化、不产生重复条目）。文档集由调用方从注释抽取模型派生后传入，本方法不自行派生。
// 全程逐条幂等，任一步失败即返回错误（已成功处理的条目不回滚，下次触发按同一差异计划继续收敛）。
// report 为进度上报入口（为 nil 时不上报）：计划构建后上报一次 Start(计划总条数)，每条成功后上报
// 一次 Step（含动作、标题、耗时与 token 用量），结束（含提前失败）时经 defer 上报一次 Finish。
// tenantName 为空时返回英文错误。
func (k *Knowledge) SyncGeneratedDocs(ctx context.Context, tenantName string, format docconv.Format, docs []GeneratedKnowledgeDoc, report contract.SyncReporter) error {
	if strings.TrimSpace(tenantName) == "" {
		return errors.New("knowledge: empty tenant for generated docs sync")
	}
	existing, err := k.loadPartitionDocuments(ctx, tenantName, format)
	if err != nil {
		return errors.WithStack(err)
	}
	plan, err := buildPartitionRebuildPlan(docs, existing)
	if err != nil {
		return errors.WithStack(err)
	}
	// 删除项在计划里只保留 ID，标题取自既有文档摘要，供删除 Step 上报条目名
	titles := make(map[uint]string, len(existing))
	for _, doc := range existing {
		titles[doc.ID] = doc.Title
	}
	total := len(plan.create) + len(plan.update) + len(plan.delete)
	contract.ReportStart(report, total)
	defer contract.ReportFinish(report)
	return k.applyPartitionRebuildPlan(ctx, tenantName, format, plan, titles, report)
}

// loadPartitionDocuments 读取租户下指定 format 分区的文档摘要（仅 id/title/hash，含软删除过滤，
// 只取该 format，不触碰其余分区文档）。
func (k *Knowledge) loadPartitionDocuments(ctx context.Context, tenantName string, format docconv.Format) ([]existingGeneratedDoc, error) {
	var rows []existingGeneratedDoc
	if err := k.db.WithContext(ctx).
		Table("knowledge_documents").
		Select("id", "title", "hash").
		Where("tenant_name = ? AND format = ? AND deleted_at IS NULL", tenantName, string(format)).
		Find(&rows).Error; err != nil {
		return nil, errors.WithStack(err)
	}
	return rows, nil
}

// applyPartitionRebuildPlan 执行差异计划：新增文档按 format 落库后建索引；更新文档先落新正文再
// 重建索引；删除文档复用 DeleteDocument（同时清理分块）。每步计时并经 indexDocument 取回 token
// 用量，逐条上报进度（report 为 nil 时不上报）；titles 提供删除项（计划中仅有 ID）的条目名。
func (k *Knowledge) applyPartitionRebuildPlan(ctx context.Context, tenantName string, format docconv.Format, plan partitionRebuildPlan, titles map[uint]string, report contract.SyncReporter) error {
	for _, item := range plan.create {
		start := time.Now()
		doc := &ai.KnowledgeDocument{
			TenantName: tenantName,
			Title:      item.Title,
			Content:    serializer.NewCrypto([]byte(item.Content)),
			Format:     format,
			Status:     models.KnowledgeDocStatusReady,
		}
		if err := k.db.WithContext(ctx).Create(doc).Error; err != nil {
			return errors.WithStack(err)
		}
		usage, err := k.indexDocument(ctx, doc)
		if err != nil {
			return errors.WithStack(err)
		}
		contract.ReportStep(report, contract.SyncProgressItem{
			Title:     item.Title,
			Action:    contract.SyncActionCreate,
			Count:     1,
			ElapsedMs: time.Since(start).Milliseconds(),
			Usage:     usage,
		})
	}
	for _, item := range plan.update {
		start := time.Now()
		// 采用结构体 Select 更新以触发 crypto 序列化器加密存储（map 更新不会走序列化器）
		if err := k.db.WithContext(ctx).Model(&ai.KnowledgeDocument{}).Where("id = ?", item.DocID).
			Select("content").Updates(&ai.KnowledgeDocument{Content: serializer.NewCrypto([]byte(item.Content))}).Error; err != nil {
			return errors.WithStack(err)
		}
		doc := &ai.KnowledgeDocument{
			TenantName: tenantName,
			Title:      item.Title,
			Content:    serializer.NewCrypto([]byte(item.Content)),
			// 与新增路径一致地带上分区格式：清洗画像与切片来源都由文档格式派生
			Format: format,
		}
		doc.ID = item.DocID
		usage, err := k.indexDocument(ctx, doc)
		if err != nil {
			return errors.WithStack(err)
		}
		contract.ReportStep(report, contract.SyncProgressItem{
			Title:     item.Title,
			Action:    contract.SyncActionUpdate,
			Count:     1,
			ElapsedMs: time.Since(start).Milliseconds(),
			Usage:     usage,
		})
	}
	for _, docID := range plan.delete {
		start := time.Now()
		if err := k.DeleteDocument(ctx, docID); err != nil {
			return errors.WithStack(err)
		}
		contract.ReportStep(report, contract.SyncProgressItem{
			Title:     titles[docID],
			Action:    contract.SyncActionDelete,
			Count:     1,
			ElapsedMs: time.Since(start).Milliseconds(),
			Usage:     contract.EmbedUsage{},
		})
	}
	return nil
}
