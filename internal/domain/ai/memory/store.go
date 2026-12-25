// 本文件是长期记忆存储 Store 及其全部方法：单条记忆的读取与状态切换、批量软删除与使用统计回写、
// 按当前 embedding 模型重嵌入租户全部 active 记忆、向量与关键词双路召回及融合、写入侧的归一化去重
// 与事务落库，以及面向 memory_write 工具的写入适配器；本包共用的常量（字节折算比、主题字节上限与
// 重嵌入批量）也在此声明。记忆正文经 crypto 序列化器加密存储（列类型 BYTEA）。

package memory

import (
	"context"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/textsearch"
)

// approxBytesPerToken 估算压缩后占用时「字节 → token」折算比的默认值：中英文混合的提示词大致
// 每 3 字节 1 token（英文偏 4、中文偏 2）。该折算只服务压缩完成即刻展示的估算，后续生成由供应商
// 测得的真实 prompt tokens 到达后即被覆盖（见 session.Store.ContextUsage）；摘要模型回传真实用量后
// 由 byteRatio 在进程内按样本校准，默认值只在尚无有效样本时使用。
const approxBytesPerToken = 3.0

// SessionTopicByteLimit 是会话短主题的字节上限（按 UTF-8 rune 边界截断，不产生残缺字符）。
const SessionTopicByteLimit = 64

// memoryReindexBatchSize 是长期记忆重嵌入时单批提交的最大条数：避免一次性向量化全部记忆导致
// 单请求过大，同时让进度上报以批为粒度推进。
const memoryReindexBatchSize = 20

// usageTouchTimeout 是使用统计异步回写的超时：回写是增强信息，必须有明确上界，避免慢库长期
// 持有连接。
const usageTouchTimeout = 5 * time.Second

// ErrMemoryNotFound 表示在指定租户下未找到目标记忆。
var ErrMemoryNotFound = errors.New("memory: not found")

// Store 是长期记忆的存储与检索入口：持有一个 gorm DB、向量化客户端、行为参数解析器与
// 日志记录器，负责记忆的 CRUD、向量/全文混合检索与去重落库。
type Store struct {
	// db core 库连接（agent_memories 读写）。
	db *database.DB
	// embed 向量化客户端（把记忆检索文本转为向量）。
	embed llmaccess.Embedder
	// params 行为参数解析器（去重阈值、候选数、topK 与截断上限）。
	params *config.Params
	logger *logging.Logger // 可空：为 nil 时跳过告警日志
}

// NewStore 构造 Store；db/embed/params 任一为空时返回英文错误，logger 允许为 nil
// （内部判空后再用）。
func NewStore(db *database.DB, embed llmaccess.Embedder, params *config.Params, logger *logging.Logger) (*Store, error) {
	if db == nil {
		return nil, errors.New("memory: nil database")
	}
	if embed == nil {
		return nil, errors.New("memory: nil embedder")
	}
	if params == nil {
		return nil, errors.New("memory: nil params")
	}
	return &Store{db: db, embed: embed, params: params, logger: logger}, nil
}

// memoryReindexRow 是记忆重嵌入的读取行：内嵌 AgentMemory 以复用其字段的 crypto 序列化器标签
// （本地结构体的同名字段无标签，会把原始密文字节扫入 string，静默得到密文而非明文）。
type memoryReindexRow struct {
	ai.AgentMemory
}

// ReindexEmbeddings 以当前 embedding 模型为准，重算租户下全部 active 长期记忆的向量表示：
// 读取标题与正文（经 crypto 序列化器解密），按 MemorySearchText 约定拼出检索文本并按
// memoryReindexBatchSize 分批向量化（经 embedStringsWithUsage 同时取回 token 用量），再逐行更新
// embedding 列。记忆正文与标题未变，故不改 content 与 search（全文检索）列，仅让向量与当前模型
// 对齐。供更换 embedding 模型（维度或语义变化）后使用；返回实际重算条数，中途失败即返回已完成
// 条数与错误。report 为进度上报入口（为 nil 时不上报）：查询后立即上报一次 Start(记忆总数)
// （空租户亦上报 Start(0)），每批成功后上报一次 Step（Action=contract.SyncActionMemory，Title 为空），
// 结束（含提前失败）时经 defer 上报一次 Finish。tenantName 为空时返回英文错误。
func (s *Store) ReindexEmbeddings(ctx context.Context, tenantName string, report contract.SyncReporter) (int, error) {
	tenantName = strings.TrimSpace(tenantName)
	if tenantName == "" {
		return 0, errors.New("memory: empty tenant name")
	}
	var rows []memoryReindexRow
	if err := s.db.WithContext(ctx).Table("agent_memories").
		Select("id", "title", "content").
		Where("tenant_name = ? AND status = ? AND deleted_at IS NULL", tenantName, models.MemoryStatusActive).
		Order("id ASC").
		Scan(&rows).Error; err != nil {
		return 0, errors.WithStack(err)
	}
	contract.ReportStart(report, len(rows))
	defer contract.ReportFinish(report)
	if len(rows) == 0 {
		return 0, nil
	}
	for start := 0; start < len(rows); start += memoryReindexBatchSize {
		end := start + memoryReindexBatchSize
		if end > len(rows) {
			end = len(rows)
		}
		batch := rows[start:end]
		batchStart := time.Now()
		texts := make([]string, len(batch))
		for i, row := range batch {
			texts[i] = MemorySearchText(row.Title, string(row.Content.Value()))
		}
		vectors, usage, err := llmaccess.EmbedStringsWithUsage(ctx, s.embed, texts)
		if err != nil {
			return start, errors.WithStack(err)
		}
		if len(vectors) != len(batch) {
			return start, errors.Newf("memory: embedder returned %d vectors for %d memories", len(vectors), len(rows))
		}
		for i, row := range batch {
			// 采用结构体 + Select 更新，保证 embedding 字段经 serializer 落库
			if err := s.db.WithContext(ctx).Model(&ai.AgentMemory{}).Where("id = ?", row.ID).
				Select("embedding").
				Updates(&ai.AgentMemory{Embedding: retrieval.ToFloat32(vectors[i])}).Error; err != nil {
				return start + i, errors.WithStack(err)
			}
		}
		contract.ReportStep(report, contract.SyncProgressItem{
			Action:    contract.SyncActionMemory,
			Count:     len(batch),
			ElapsedMs: time.Since(batchStart).Milliseconds(),
			Usage:     usage,
		})
	}
	return len(rows), nil
}

// TouchUsage 递增给定记忆的 use_count 与 last_used_at；ids 为空直接返回 nil。
func (s *Store) TouchUsage(ctx context.Context, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	if err := s.db.WithContext(ctx).Model(&ai.AgentMemory{}).
		Where("id IN ?", ids).
		Updates(map[string]any{
			"use_count":    gorm.Expr("use_count + 1"),
			"last_used_at": gorm.Expr("NOW()"),
		}).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// Get 读取指定租户下、属于该用户的一条记忆；不存在时返回 ErrMemoryNotFound。
func (s *Store) Get(ctx context.Context, tenantName string, userUnionID serializer.HexUUID, id uint) (*ai.AgentMemory, error) {
	tenantName = strings.TrimSpace(tenantName)
	if tenantName == "" {
		return nil, errors.New("memory: empty tenant name")
	}
	var mem ai.AgentMemory
	if err := s.db.WithContext(ctx).
		Where("tenant_name = ? AND user_union_id = ? AND id = ?", tenantName, userUnionID, id).
		First(&mem).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrMemoryNotFound
		}
		return nil, errors.WithStack(err)
	}
	return &mem, nil
}

// Delete 软删除指定租户下、属于该用户的若干记忆；ids 为空直接返回 nil。
func (s *Store) Delete(ctx context.Context, tenantName string, userUnionID serializer.HexUUID, ids []uint) error {
	if len(ids) == 0 {
		return nil
	}
	tenantName = strings.TrimSpace(tenantName)
	if tenantName == "" {
		return errors.New("memory: empty tenant name")
	}
	if err := s.db.WithContext(ctx).
		Where("tenant_name = ? AND user_union_id = ? AND id IN ?", tenantName, userUnionID, ids).
		Delete(&ai.AgentMemory{}).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// SetStatus 设置指定租户下、属于该用户的一条记忆的状态；状态取值的合法性由视图层绑定校验保证。
func (s *Store) SetStatus(ctx context.Context, tenantName string, userUnionID serializer.HexUUID, id uint, status models.MemoryStatus) error {
	tenantName = strings.TrimSpace(tenantName)
	if tenantName == "" {
		return errors.New("memory: empty tenant name")
	}
	res := s.db.WithContext(ctx).Model(&ai.AgentMemory{}).
		Where("tenant_name = ? AND user_union_id = ? AND id = ?", tenantName, userUnionID, id).
		Update("status", string(status))
	if res.Error != nil {
		return errors.WithStack(res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrMemoryNotFound
	}
	return nil
}

// memoryStoreWriter 把 Store 适配为 internal/domain/ai/tools 的写入器接口：该包的
// memory_write 工具在工具循环中经 ctx 取回本适配器，把模型给出的内容落库。适配器的入参即
// tools.MemoryWriteInput，直接透传给 Store.Write，规范化、去重与语义合并全部由其承担。
// 适配器声明在本包内是因为 internal/domain/ai/tools 不能引用本包（导入环），故由本包单向满足其接口。
type memoryStoreWriter struct {
	// store 底层长期记忆存储（nil 时 WriteMemory 返回英文错误）
	store *Store
}

// WriteMemory 落库一条由 memory_write 工具提交的记忆并返回其 ID：store 缺失、租户为空或
// 内容为空时返回英文错误，其余校验与落库语义完全委托 Store.Write。
func (w memoryStoreWriter) WriteMemory(ctx context.Context, in tools.MemoryWriteInput) (uint, error) {
	if w.store == nil {
		return 0, errors.New("memory: nil store")
	}
	mem, err := w.store.Write(ctx, in)
	if err != nil {
		return 0, errors.WithStack(err)
	}
	return mem.ID, nil
}

// MemorySearchText 计算记忆的检索文本：标题 + 正文（与知识库同一约定）。该文本是向量化输入
// 的原文（Retrieve、ReindexEmbeddings 直接送入 embedder），写入 search 全文检索列前另经
// textsearch 词元化，故本函数不做分词处理。
func MemorySearchText(title, content string) string {
	return strings.TrimSpace(title + "\n" + content)
}

// NormalizeMemoryContent 规范化记忆正文：折叠全部空白串为单个空格并去除首尾空白，使排版差异
// 不影响带密钥 HMAC-SHA256 摘要的精确去重。
func NormalizeMemoryContent(content string) string {
	return strings.TrimSpace(strings.Join(strings.Fields(content), " "))
}

// Retrieve 执行长期记忆的混合检索：向量路 + 关键词路各取 memory.candidates 条 → RRF 融合 →
// 按 memory.dedupeThreshold 内容去重 → 取 memory.topK，再受 memory.maxItems 约束；限定
// tenant + agent_kind + session_id + status='active'，即记忆只在其来源会话内可见。
// memory.enabled=false、租户为空、会话为 0 或查询空白时返回 (nil, nil) 且不报错。
// 命中后异步回写使用统计（失败仅告警，不影响返回）。
func (s *Store) Retrieve(ctx context.Context, tenantName string, agentKind models.AgentKind, sessionID uint, userUnionID serializer.HexUUID, query string) ([]contract.MemoryHit, error) {
	settings := s.params.Get()
	if !settings.Memory.Enabled {
		return nil, nil
	}
	tenantName = strings.TrimSpace(tenantName)
	if tenantName == "" || sessionID == 0 || strings.TrimSpace(query) == "" {
		return nil, nil
	}
	candidates := settings.Memory.Candidates
	if candidates <= 0 {
		return nil, nil
	}
	vectors, err := s.embed.EmbedStrings(ctx, []string{query})
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if len(vectors) == 0 {
		return nil, errors.New("memory: embedder returned no vector")
	}
	vecHits, vecKinds, err := s.vectorSearch(ctx, tenantName, agentKind, sessionID, userUnionID, vectors[0], candidates)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	kwHits, kwKinds, err := s.keywordSearch(ctx, tenantName, agentKind, sessionID, userUnionID, query, candidates)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	fused := retrieval.FuseRRF(vecHits, kwHits)
	fused = retrieval.DedupeSimilarResultsWithCutoff(fused, settings.Memory.DedupeThreshold)
	fused = retrieval.SelectTopK(fused, settings.Memory.TopK)
	if maxItems := settings.Memory.MaxItems; maxItems > 0 && len(fused) > maxItems {
		fused = fused[:maxItems]
	}
	maxBytes := settings.Memory.MaxItemBytes
	hits := make([]contract.MemoryHit, 0, len(fused))
	ids := make([]uint, 0, len(fused))
	for _, hit := range fused {
		id64, err := strconv.ParseUint(hit.DocumentID, 10, 64)
		if err != nil {
			continue
		}
		kind, ok := vecKinds[hit.DocumentID]
		if !ok {
			kind = kwKinds[hit.DocumentID]
		}
		hits = append(hits, contract.MemoryHit{
			ID:      uint(id64),
			Kind:    kind,
			Title:   hit.Title,
			Content: contract.TruncateBytes(hit.Content, maxBytes),
			Score:   hit.Score,
		})
		ids = append(ids, uint(id64))
	}
	if len(ids) > 0 {
		// 使用统计脱离请求取消（context.WithoutCancel）并加短超时：调用方断开时统计仍应完成，
		// 但异步回写必须有明确上界，不能无限期悬挂
		detached := context.WithoutCancel(ctx)
		go func() {
			touchCtx, cancel := context.WithTimeout(detached, usageTouchTimeout)
			defer cancel()
			if err := s.TouchUsage(touchCtx, ids); err != nil {
				s.warnf(touchCtx, "memory: touch usage failed: %v", err)
			}
		}()
	}
	return hits, nil
}

// vectorSearch 执行向量路检索：在「租户 + Agent 类型 + 会话」范围内按余弦距离升序取前
// limit 条 active 记忆，返回检索结果与 DocumentID → 记忆类别的映射。
func (s *Store) vectorSearch(ctx context.Context, tenantName string, agentKind models.AgentKind, sessionID uint, userUnionID serializer.HexUUID, vec []float64, limit int) ([]*retrieval.RetrievalResult, map[string]models.MemoryKind, error) {
	if limit <= 0 || len(vec) == 0 {
		return nil, nil, nil
	}
	lit := retrieval.VectorLiteral(vec)
	var rows []memorySearchRow
	if err := s.db.WithContext(ctx).Table("agent_memories").
		Select("id, kind, title, content, (1 - (embedding <=> ?::vector)) AS score", lit).
		Where("tenant_name = ? AND user_union_id = ? AND agent_kind = ? AND session_id = ? AND status = ? AND deleted_at IS NULL",
			tenantName, userUnionID, agentKind, sessionID, models.MemoryStatusActive).
		Order(clause.OrderBy{Expression: gorm.Expr("embedding <=> ?::vector", lit)}).
		Limit(limit).Scan(&rows).Error; err != nil {
		return nil, nil, errors.WithStack(err)
	}
	hits, kinds := memoryRowsToResults(rows)
	return hits, kinds, nil
}

// keywordSearch 执行关键词路检索：在「租户 + Agent 类型 + 会话」范围内以
// search @@ to_tsquery 过滤，按「严格层是否成立」优先、ts_rank_cd 降序取前 limit 条。查询串由
// textsearch.BuildQuery 构造（与知识库同一口径：宽松层 CJK 二元组全 OR、拉丁词元按覆盖率门槛、
// 严格层 CJK 窗口内允许漏一个二元组且拉丁词元全部命中），因 PostgreSQL 的 simple 配置不识别 CJK
// 词边界；窗口大小与是否只跑严格层读 retrieval.keywordWindow / retrieval.keywordRelaxed，与知识库
// 共用同一参数，避免两处召回口径分叉。过滤与排序都用 Relaxed——它的结果集与知识库用的 Coverage
// 计数形态完全相同，而记忆条目按「租户 + 用户 + 会话」限定后规模很小，不需要为 O(n²) 组求值做
// 计数形态改写。查询无任何词元时直接返回空结果（to_tsquery 不接受空串）。
func (s *Store) keywordSearch(ctx context.Context, tenantName string, agentKind models.AgentKind, sessionID uint, userUnionID serializer.HexUUID, query string, limit int) ([]*retrieval.RetrievalResult, map[string]models.MemoryKind, error) {
	if limit <= 0 {
		return nil, nil, nil
	}
	settings := s.params.Get().Retrieval
	tsQuery, ok := textsearch.BuildQuery(query, settings.KeywordWindow)
	if !ok {
		return nil, nil, nil
	}
	filterQuery := tsQuery.Relaxed
	if !settings.KeywordRelaxed {
		filterQuery = tsQuery.Strict
	}
	var rows []memorySearchRow
	if err := s.db.WithContext(ctx).Table("agent_memories").
		Select("id, kind, title, content, ts_rank_cd(search, to_tsquery('simple', ?), ?) AS score", filterQuery, keywordMemoryRankNormalization).
		Where("tenant_name = ? AND user_union_id = ? AND agent_kind = ? AND session_id = ? AND status = ? AND deleted_at IS NULL",
			tenantName, userUnionID, agentKind, sessionID, models.MemoryStatusActive).
		Where("search @@ to_tsquery('simple', ?)", filterQuery).
		Order(clause.OrderBy{Expression: gorm.Expr(
			"(search @@ to_tsquery('simple', ?)) DESC, ts_rank_cd(search, to_tsquery('simple', ?), ?) DESC",
			tsQuery.Strict, filterQuery, keywordMemoryRankNormalization)}).
		Limit(limit).Scan(&rows).Error; err != nil {
		return nil, nil, errors.WithStack(err)
	}
	hits, kinds := memoryRowsToResults(rows)
	return hits, kinds, nil
}

// keywordMemoryRankNormalization 是长期记忆关键词路的 ts_rank_cd 长度归一化位：与知识库同一取值
// （按 1+log(文档词元数) 归一），使两处关键词召回的排序口径一致。
const keywordMemoryRankNormalization = 1

// Write 写入一条长期记忆：先做规范化正文的带密钥 HMAC-SHA256 精确去重，未命中再按 pgvector
// 余弦相似度做语义合并，仍无则新增；三条路径均在同一事务内完成并同步 search/embedding 列。
// 精确去重与语义合并都命中同一行时刷新该行（正文/标题/类别/向量/全文表示/状态/时间）而非新增。
// 记忆按「租户 + Agent 类型 + 会话」归属与隔离，故 SessionID 为 0（无会话运行）时拒绝写入，
// 避免落进任何会话都检索不到的孤儿桶。
//
// 实现按步骤串起：newMemoryWriteDraft 归一化并校验入参，embedMemoryDraft 在事务外向量化并填好
// 字段载体，persistMemory 在事务内依次尝试三步落库，最后事务内重读整行作为返回值。
func (s *Store) Write(ctx context.Context, in tools.MemoryWriteInput) (*ai.AgentMemory, error) {
	draft, err := newMemoryWriteDraft(in)
	if err != nil {
		return nil, err
	}
	if err := s.embedMemoryDraft(ctx, draft); err != nil {
		return nil, err
	}
	var out *ai.AgentMemory
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return s.persistMemory(tx, draft, &out)
	}); err != nil {
		return nil, errors.WithStack(err)
	}
	return out, nil
}

// embedMemoryDraft 把记忆检索文本向量化，并把结果写进字段载体与草稿：向量列取 float32 切片，
// SQL 比较用的字面量同步备好。向量化放在事务外，避免远程调用占住事务；embedder 返回空结果时
// 返回英文错误。
func (s *Store) embedMemoryDraft(ctx context.Context, draft *memoryWriteDraft) error {
	vectors, err := s.embed.EmbedStrings(ctx, []string{draft.searchText})
	if err != nil {
		return errors.WithStack(err)
	}
	if len(vectors) == 0 {
		return errors.New("memory: embedder returned no vector")
	}
	draft.lit = retrieval.VectorLiteral(vectors[0])
	draft.values.Embedding = retrieval.ToFloat32(vectors[0])
	return nil
}

// persistMemory 在事务内按「精确去重 → 语义合并 → 新增」的固定顺序落库：前两步命中即刷新该行，
// 均未命中才新增；每步命中后都在同一事务内重读整行回填 out，使返回值与库中最终状态一致。
func (s *Store) persistMemory(tx *gorm.DB, draft *memoryWriteDraft, out **ai.AgentMemory) error {
	if done, err := s.refreshMemoryByExactHash(tx, draft, out); err != nil || done {
		return err
	}
	if done, err := s.mergeMemoryByVector(tx, draft, out); err != nil || done {
		return err
	}
	return s.insertMemory(tx, draft, out)
}

// refreshMemoryByExactHash 执行 sha256 精确去重：按唯一索引四列（租户 + 属主 + Agent 类型 +
// 会话 + hash）查既有行，命中即刷新该行并重读回填，返回 done=true。查询带 Unscoped，故被软删除
// 的行同样命中并被复活（软删除行的唯一 hash 仍占用唯一索引，复活可避免唯一约束冲突）；只有
// 记录不存在时返回 done=false 且不报错。
func (s *Store) refreshMemoryByExactHash(tx *gorm.DB, draft *memoryWriteDraft, out **ai.AgentMemory) (bool, error) {
	var existing ai.AgentMemory
	findErr := tx.Unscoped().
		Where("tenant_name = ? AND user_union_id = ? AND agent_kind = ? AND session_id = ? AND hash = ?",
			draft.tenantName, draft.userUnionID, draft.agentKind, draft.sessionID, draft.hash).
		Order("id ASC").First(&existing).Error
	if findErr == nil {
		if err := s.refreshMemory(tx, existing.ID, draft.userUnionID, true, draft.values, draft.searchText); err != nil {
			return true, errors.WithStack(err)
		}
		return true, s.reload(tx, draft.tenantName, draft.userUnionID, existing.ID, out)
	}
	if !errors.Is(findErr, gorm.ErrRecordNotFound) {
		return true, errors.WithStack(findErr)
	}
	return false, nil
}

// mergeMemoryByVector 执行 pgvector 余弦语义合并：取同租户 + 属主 + Agent 类型 + 会话下 active 的
// 最近邻一条，相似度（1 - 余弦距离）达到 memory.dedupeThreshold 即刷新该行并重读回填，返回
// done=true；无最近邻或相似度不达标时返回 done=false，交由新增路径处理。
func (s *Store) mergeMemoryByVector(tx *gorm.DB, draft *memoryWriteDraft, out **ai.AgentMemory) (bool, error) {
	var nearest struct {
		ID       uint
		Distance float64
	}
	if err := tx.Table("agent_memories").
		Select("id, (embedding <=> ?::vector) AS distance", draft.lit).
		Where("tenant_name = ? AND user_union_id = ? AND agent_kind = ? AND session_id = ? AND status = ? AND deleted_at IS NULL",
			draft.tenantName, draft.userUnionID, draft.agentKind, draft.sessionID, models.MemoryStatusActive).
		Order(clause.OrderBy{Expression: gorm.Expr("embedding <=> ?::vector", draft.lit)}).
		Limit(1).Scan(&nearest).Error; err != nil {
		return true, errors.WithStack(err)
	}
	if nearest.ID != 0 && 1-nearest.Distance >= s.params.Get().Memory.DedupeThreshold {
		if err := s.refreshMemory(tx, nearest.ID, draft.userUnionID, false, draft.values, draft.searchText); err != nil {
			return true, errors.WithStack(err)
		}
		return true, s.reload(tx, draft.tenantName, draft.userUnionID, nearest.ID, out)
	}
	return false, nil
}

// insertMemory 执行新增：唯一索引并发冲突时不报错（DoNothing），转而反查既有行并刷新（同一 hash
// 即同一规范化正文），与两条刷新路径共用同一字段载体与序列化链路。唯一索引四列为
// tenant_name / user_union_id / agent_kind / session_id / hash。
func (s *Store) insertMemory(tx *gorm.DB, draft *memoryWriteDraft, out **ai.AgentMemory) error {
	if err := tx.Clauses(clause.OnConflict{
		Columns: []clause.Column{
			{Name: "tenant_name"},
			{Name: "user_union_id"},
			{Name: "agent_kind"},
			{Name: "session_id"},
			{Name: "hash"},
		},
		DoNothing: true,
	}).Create(draft.values).Error; err != nil {
		return errors.WithStack(err)
	}
	if id := draft.values.ID; id != 0 {
		if err := s.writeMemorySearch(tx, id, draft.searchText); err != nil {
			return errors.WithStack(err)
		}
		return s.reload(tx, draft.tenantName, draft.userUnionID, id, out)
	}
	// 冲突改走刷新时部分方言不回填主键，按唯一索引四列反查
	var got ai.AgentMemory
	if err := tx.Unscoped().Where("tenant_name = ? AND user_union_id = ? AND agent_kind = ? AND session_id = ? AND hash = ?",
		draft.tenantName, draft.userUnionID, draft.agentKind, draft.sessionID, draft.hash).First(&got).Error; err != nil {
		return errors.WithStack(err)
	}
	if err := s.refreshMemory(tx, got.ID, draft.userUnionID, true, draft.values, draft.searchText); err != nil {
		return errors.WithStack(err)
	}
	return s.reload(tx, draft.tenantName, draft.userUnionID, got.ID, out)
}

// refreshMemory 刷新既有记忆行：以结构体 Select 更新给定字段并重写 search 列。采用结构体
// 而非 map 是为了触发 crypto 序列化器加密 content（map 更新走 clause.Assignment 直写，会把
// 明文落库）。unscoped 为 true 时同时复活被软删除的行（软删除行的唯一 hash 仍占用唯一索引，
// 复活可避免唯一约束冲突）。
func (s *Store) refreshMemory(tx *gorm.DB, id uint, userUnionID serializer.HexUUID, unscoped bool, values *ai.AgentMemory, searchText string) error {
	q := tx.Model(&ai.AgentMemory{}).Where("id = ? AND user_union_id = ?", id, userUnionID)
	if unscoped {
		q = tx.Unscoped().Model(&ai.AgentMemory{}).Where("id = ? AND user_union_id = ?", id, userUnionID)
	}
	if err := q.
		Select("session_id", "kind", "title", "content", "embedding", "hash", "status", "deleted_at").
		Updates(values).Error; err != nil {
		return errors.WithStack(err)
	}
	return s.writeMemorySearch(tx, id, searchText)
}

// writeMemorySearch 经 to_tsvector('simple', ...) SQL 表达式写入 search 列（tsvector 列不能经
// 模型直接赋值）：入参检索文本先经 textsearch.IndexText 切成词元串，与知识库同一词元化口径。
// PostgreSQL 的 simple 配置不识别 CJK 词边界，不词元化时整句中文会成为单个 lexeme 而检索不命中。
func (s *Store) writeMemorySearch(tx *gorm.DB, id uint, searchText string) error {
	indexText := textsearch.IndexText(searchText)
	if err := tx.Model(&ai.AgentMemory{}).Where("id = ?", id).
		Update("search", gorm.Expr("to_tsvector('simple', ?)", indexText)).Error; err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// reload 按租户 + 属主用户 + ID 重新读取行到 out。
func (s *Store) reload(tx *gorm.DB, tenantName string, userUnionID serializer.HexUUID, id uint, out **ai.AgentMemory) error {
	var got ai.AgentMemory
	if err := tx.Where("tenant_name = ? AND user_union_id = ? AND id = ?", tenantName, userUnionID, id).First(&got).Error; err != nil {
		return errors.WithStack(err)
	}
	*out = &got
	return nil
}

// warnf 在 logger 非空时输出告警。
func (s *Store) warnf(ctx context.Context, format string, args ...any) {
	if s.logger == nil {
		return
	}
	s.logger.Ctx(ctx).Warnf(format, args...)
}

// 记忆检索 SQL 行：内嵌 AgentMemory 以复用其字段的 crypto 序列化器标签（本地结构体的
// 同名字段无标签，会把原始密文字节扫入 string，静默得到密文而非明文），查询仅 Select 检索
// 所需列，避免载入 embedding 大字段。
type memorySearchRow struct {
	ai.AgentMemory
	// Score 融合前的相关度分数（向量余弦相似度或 ts_rank）
	Score float64
}

// memoryRowsToResults 将检索 SQL 行转换为检索结果，并建立 DocumentID → 记忆类别的映射，
// 供融合后还原记忆类别（retrieval.RetrievalResult 本身不携带类别）。
func memoryRowsToResults(rows []memorySearchRow) ([]*retrieval.RetrievalResult, map[string]models.MemoryKind) {
	hits := make([]*retrieval.RetrievalResult, 0, len(rows))
	kinds := make(map[string]models.MemoryKind, len(rows))
	for _, row := range rows {
		id := strconv.FormatUint(uint64(row.ID), 10)
		hits = append(hits, &retrieval.RetrievalResult{
			DocumentID: id,
			Title:      row.Title,
			Content:    string(row.Content.Value()),
			Score:      row.Score,
		})
		kinds[id] = row.Kind
	}
	return hits, kinds
}
