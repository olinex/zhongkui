// 本文件是记忆服务的门面 Service 及其全部方法：长期记忆的检索、读写与状态管理逐一转交 Store 执行，
// 折叠消息的摘要、主题与压缩（含逐块回调增量的流式版本）由 flash 档位模型在此完成，被折叠消息的
// 记忆抽取同样在此发起。此处也声明 memory_write 工具所需的写入器工厂 Writer，以及记忆服务依赖的
// 会话窄接口 Sessions（读待折叠消息、读上下文用量、写回摘要游标），使记忆层不反向依赖会话持久化实现。

package memory

import (
	"context"
	"strings"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// Service 是会话记忆服务：短期记忆（滚动摘要 / 会话压缩）与长期记忆（检索 / 抽取写入）的读
// 写入口。它持有一个 Store（长期记忆落库与检索）、会话存储（摘要读写用）、按档位解析
// 对话客户端的回调与行为参数解析器。视图层的会话压缩接口与 Agent 的滚动摘要均经它执行。
type Service struct {
	// store 长期记忆存储（落库与检索）。
	store *Store
	// sessions 会话读写（摘要压缩用），由装配层注入
	sessions Sessions
	resolver llmaccess.ChatResolver // 可空：Summarize/抽取时缺失即返回英文错误
	// params 行为参数解析器（滚动摘要、记忆抽取与记忆开关等）。
	params *config.Params
	// ratio 「字节 → token」折算比的在线校准结果（摘要模型回传真实用量后更新，只服务压缩后占用估算）
	ratio  *byteRatio
	logger *logging.Logger // 可空：为 nil 时跳过告警日志
}

// NewService 构造 Service 服务：store/sessions/params 为空时返回英文错误，resolver 与 logger
// 允许为 nil（resolver 缺失在调用 Summarize/抽取时才报错）。会话能力由装配层注入，记忆层不
// 自行构造会话存储。
func NewService(store *Store, sessions Sessions, resolver llmaccess.ChatResolver, params *config.Params, logger *logging.Logger) (*Service, error) {
	if store == nil {
		return nil, errors.New("memory: nil store")
	}
	if sessions == nil {
		return nil, errors.New("memory: nil sessions")
	}
	if params == nil {
		return nil, errors.New("memory: nil params")
	}
	return &Service{store: store, sessions: sessions, resolver: resolver, params: params, ratio: newByteRatio(), logger: logger}, nil
}

// warnf 在 logger 非空时输出告警。
func (m *Service) warnf(ctx context.Context, format string, args ...any) {
	if m.logger == nil {
		return
	}
	m.logger.Ctx(ctx).Warnf(format, args...)
}

// debugf 在 logger 非空时输出调试日志。
func (m *Service) debugf(ctx context.Context, format string, args ...any) {
	if m.logger == nil {
		return
	}
	m.logger.Ctx(ctx).Debugf(format, args...)
}

// Recall 以查询文本在「租户 + Agent 类型 + 会话」范围内检索长期记忆，记忆只在其来源会话内
// 可见；语义完全委托 Store.Retrieve（memory.enabled=false 时返回空且不报错）。
func (m *Service) Recall(ctx context.Context, tenantName string, agentKind models.AgentKind, sessionID uint, userUnionID serializer.HexUUID, query string) ([]contract.MemoryHit, error) {
	return m.store.Retrieve(ctx, tenantName, agentKind, sessionID, userUnionID, query)
}

// 以下薄委托方法把长期记忆的管理接口（详情/删除/启停）暴露给视图层，使视图层经
// Components.Service 直接复用 Store 的落库与去重语义，无需自己持有 store 或重写任何
// SQL。语义与参数完全等同 Store 的同名方法。

// Get 读取指定租户下属于该用户的一条长期记忆，未找到时返回 ErrMemoryNotFound。
func (m *Service) Get(ctx context.Context, tenantName string, userUnionID serializer.HexUUID, id uint) (*ai.AgentMemory, error) {
	return m.store.Get(ctx, tenantName, userUnionID, id)
}

// Write 写入一条长期记忆（向量化 + 精确哈希去重 + 语义合并），语义完全委托 Store.Write。
func (m *Service) Write(ctx context.Context, in tools.MemoryWriteInput) (*ai.AgentMemory, error) {
	return m.store.Write(ctx, in)
}

// Delete 软删除指定租户下属于该用户的若干长期记忆，语义完全委托 Store.Delete。
func (m *Service) Delete(ctx context.Context, tenantName string, userUnionID serializer.HexUUID, ids []uint) error {
	return m.store.Delete(ctx, tenantName, userUnionID, ids)
}

// SetStatus 设置指定租户下属于该用户的一条长期记忆的状态（active/archived），语义完全委托
// Store.SetStatus。
func (m *Service) SetStatus(ctx context.Context, tenantName string, userUnionID serializer.HexUUID, id uint, status models.MemoryStatus) error {
	return m.store.SetStatus(ctx, tenantName, userUnionID, id, status)
}

// ReindexEmbeddings 以当前 embedding 模型为准重算租户下全部 active 长期记忆的向量表示，
// 委托长期记忆存储执行（见 Store.ReindexEmbeddings）；report 为进度上报入口，原样透传。
func (m *Service) ReindexEmbeddings(ctx context.Context, tenantName string, report contract.SyncReporter) (int, error) {
	return m.store.ReindexEmbeddings(ctx, tenantName, report)
}

// Writer 返回长期记忆写入器（供 memory_write 工具使用），归属信息由运行上下文注入。
func (s *Service) Writer() tools.MemoryWriter {
	return NewWriter(s.store)
}

// NewWriter 构造长期记忆写入器（供 memory_write 工具使用）。
func NewWriter(store *Store) tools.MemoryWriter {
	return memoryStoreWriter{store: store}
}

// Sessions 是记忆服务所需的会话读写能力：摘要压缩时读取待折叠消息、读取上下文用量并写回
// 摘要游标。由 *session.Store 实现，生产装配在根包传入；声明为窄接口使记忆层不反向依赖
// 会话持久化实现。
type Sessions interface {
	// ListMessagesAfter 读取会话内序号大于 afterSeq 的消息
	ListMessagesAfter(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID, afterSeq uint) ([]*ai.AgentMessage, error)
	// ContextTokens 读取会话上下文已测得的 token 总量
	ContextTokens(ctx context.Context, sessionID uint, tenantName string, userUnionID serializer.HexUUID) (int, error)
	// UpdateSummaryAndCheckpoint 写回滚动摘要并推进摘要游标
	UpdateSummaryAndCheckpoint(ctx context.Context, session *ai.AgentSession, summary string, uptoSeq uint, reason string, metrics contract.CompactionMetrics) error
}

// memoryExtractMaxAttempts 是记忆抽取的最大尝试次数：首次失败后回传校验错误重写一次，仍失败即
// 放弃本次抽取（压缩路径只告警，绝不影响摘要结果）。
const memoryExtractMaxAttempts = 2

// extract 从被摘要的消息中抽取长期记忆并落库：用 flash 档位生成结果、容错解析 JSON，逐条经
// Store.Write 落库（归属取自会话）。返回成功条数与非致命告警；任何失败都不返回错误，
// 以告警形式由 Compact 汇总，从而绝不影响摘要结果。
func (m *Service) extract(ctx context.Context, session *ai.AgentSession, msgs []*ai.AgentMessage) (int, []string) {
	chat, err := m.resolveFlashChat()
	if err != nil {
		return 0, []string{"memory: extraction skipped: " + err.Error()}
	}
	userMessage, err := buildMessageTranscript(ctx, msgs, m.params.Get().Memory.EvictedMessageByteLimit)
	if err != nil {
		return 0, []string{"memory: build extraction prompt failed: " + err.Error()}
	}
	systemMessage, err := extractSystemPrompt(ctx, m.params)
	if err != nil {
		return 0, []string{"memory: build extraction system prompt failed: " + err.Error()}
	}
	messages := []*schema.Message{systemMessage, userMessage}
	var items []ExtractedMemory
	for attempt := 0; attempt < memoryExtractMaxAttempts; attempt++ {
		resp, callErr := chat.Generate(ctx, messages, llm.NoThinkingOptions(chat)...)
		if callErr != nil {
			return 0, []string{"memory: extraction model call failed: " + callErr.Error()}
		}
		if resp == nil {
			return 0, []string{"memory: extraction model returned no response"}
		}
		items, err = ParseExtractedMemories(resp.Content, m.params.Get().Memory.ExtractMaxItems)
		if err == nil {
			break
		}
		// 解析失败：把具体校验错误回传给模型要求重写，不在本地修补输出。
		if attempt == memoryExtractMaxAttempts-1 {
			return 0, []string{"memory: cannot parse the extraction response: " + err.Error()}
		}
		retry, renderErr := buildExtractRetryPrompt(ctx, err.Error())
		if renderErr != nil {
			return 0, []string{"memory: build extraction retry prompt failed: " + renderErr.Error()}
		}
		messages = append(messages, schema.AssistantMessage(resp.Content, nil), retry)
	}
	agentKind := session.AgentKind
	count := 0
	var warnings []string
	for _, item := range items {
		content := strings.TrimSpace(item.Content)
		if content == "" {
			continue
		}
		// Kind 缺失按 fact 兜底（models.ParseMemoryKind），非法取值跳过该条并记 warning。
		kind, kerr := models.ParseMemoryKind(item.Kind)
		if kerr != nil {
			warnings = append(warnings, "memory: extraction skipped an item with an invalid kind: "+string(item.Kind))
			continue
		}
		if _, werr := m.store.Write(ctx, tools.MemoryWriteInput{
			TenantName:  session.TenantName,
			UserUnionID: session.UserUnionID,
			AgentKind:   agentKind,
			SessionID:   session.ID,
			Kind:        kind,
			Title:       strings.TrimSpace(item.Title),
			Content:     content,
		}); werr != nil {
			warnings = append(warnings, "memory: extraction write failed: "+werr.Error())
			continue
		}
		count++
	}
	return count, warnings
}

// resolveFlashChat 经 resolver 解析 flash 档位的对话客户端；resolver 为 nil、档位未绑定或解析
// 失败均返回英文错误（滚动摘要与记忆抽取共用低档位，绝不静默切换到其他档位）。
func (m *Service) resolveFlashChat() (model.BaseChatModel, error) {
	return llmaccess.FlashChat(m.resolver)
}

// SummarizeStream 与 Summarize 语义一致，但经 onDelta 逐块回调摘要生成的增量文本：
// onDelta 非空时用 flash 档位 Stream 逐块读取并回调（回调返回错误即中止并透传）；
// 为空时退回一次性 Generate。返回（新摘要, 新游标, 本次摘要模型调用的 token 用量, 错误）；
// 用量取自响应元信息，供应商未返回时该值为 nil（调用方据此跳过任何依赖用量的估算）。
func (m *Service) SummarizeStream(ctx context.Context, session *ai.AgentSession, evicted []*ai.AgentMessage, onDelta func(string) error) (string, uint, *schema.TokenUsage, error) {
	if session == nil {
		return "", 0, nil, errors.New("memory: nil session")
	}
	if len(evicted) == 0 {
		return string(session.Summary.Value()), session.SummaryUptoSeq, nil, nil
	}
	chat, err := m.resolveFlashChat()
	if err != nil {
		return "", 0, nil, errors.WithStack(err)
	}
	settings := m.params.Get()
	userMessage, err := buildSummaryPrompt(ctx, string(session.Summary.Value()), evicted, settings.Memory.EvictedMessageByteLimit)
	if err != nil {
		return "", 0, nil, errors.WithStack(err)
	}
	systemMessage, err := summarySystemPrompt(ctx, m.params)
	if err != nil {
		return "", 0, nil, errors.WithStack(err)
	}
	messages := []*schema.Message{systemMessage, userMessage}
	var content string
	var usage *schema.TokenUsage
	if onDelta == nil {
		resp, gerr := chat.Generate(ctx, messages, llm.NoThinkingOptions(chat)...)
		if gerr != nil {
			return "", 0, nil, errors.WithStack(gerr)
		}
		if resp != nil {
			content = resp.Content
			usage = responseUsage(resp)
		}
	} else {
		streamed, streamUsage, _, serr := llmaccess.StreamChat(ctx, chat, messages, onDelta, llm.NoThinkingOptions(chat)...)
		if serr != nil {
			return "", 0, nil, errors.WithStack(serr)
		}
		content, usage = streamed, streamUsage
	}
	if strings.TrimSpace(content) == "" {
		return "", 0, nil, errors.New("memory: summary model returned an empty response")
	}
	summary := contract.TruncateBytes(strings.TrimSpace(content), settings.Session.MaxContextBytes)
	return summary, uint(evicted[len(evicted)-1].Seq), usage, nil
}

// Summarize 用 flash 档位把「既有摘要 + 被挤出消息」重写为新的滚动摘要：返回新摘要与被挤出
// 消息的最后一条会话内 seq（即新的 summary_upto_seq）。evicted 为空时原样返回既有摘要与游标。
// resolver 为 nil、档位未绑定或解析失败、模型返回空内容时均返回英文错误（由调用方降级为不推进
// 游标）。摘要自身按 session.maxContextBytes 截断，避免摘要膨胀。
func (m *Service) Summarize(ctx context.Context, session *ai.AgentSession, evicted []*ai.AgentMessage) (string, uint, error) {
	summary, upto, _, err := m.SummarizeStream(ctx, session, evicted, nil)
	return summary, upto, errors.WithStack(err)
}

// GenerateTopic 用 flash 档位据首个用户问题生成会话短主题，结果按 SessionTopicByteLimit 截断。
// query 为空时返回空串；resolver 缺失、档位未绑定或解析失败、模型调用失败、空响应一律告警并回退
// SessionTopicFallback，绝不返回错误，以免阻断会话创建。
func (m *Service) GenerateTopic(ctx context.Context, query string) string {
	query = strings.TrimSpace(query)
	if query == "" {
		return ""
	}
	fallback := SessionTopicFallback(query)
	chat, err := m.resolveFlashChat()
	if err != nil {
		m.warnf(ctx, "memory: session topic generation skipped, using the query as the topic: %v", err)
		return fallback
	}
	systemMessage, err := topicSystemPrompt(ctx, m.params)
	if err != nil {
		m.warnf(ctx, "memory: session topic system prompt build failed, using the query as the topic: %v", err)
		return fallback
	}
	messages := []*schema.Message{
		systemMessage,
		schema.UserMessage(query),
	}
	resp, err := chat.Generate(ctx, messages, llm.NoThinkingOptions(chat)...)
	if err != nil {
		m.warnf(ctx, "memory: session topic generation failed, using the query as the topic: %v", err)
		return fallback
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		m.warnf(ctx, "memory: session topic model returned an empty response, using the query as the topic")
		return fallback
	}
	return contract.TruncateBytes(strings.TrimSpace(resp.Content), SessionTopicByteLimit)
}

// CompactStream 折叠给定 evicted（seq 升序、均 > 当前游标）进滚动摘要并落库，再按 memory.enabled
// 抽取长期记忆；onDelta 经 SummarizeStream 逐块回调摘要增量。语义与 Compact 等价，区别是折叠集合
// 由调用方给定且摘要可流式产出。reason 为本次推进的原因（rolling / auto / manual），metrics 为该次
// 推进的真实度量（压缩前占用与折叠条数），二者随摘要落库一并写入压缩检查点——reason 供回滚恢复更早
// 的上下文起点、并供读取侧判定是否回显，metrics 供刷新后回显历史压缩记录。
func (m *Service) CompactStream(ctx context.Context, session *ai.AgentSession, evicted []*ai.AgentMessage, reason string, metrics contract.CompactionMetrics, onDelta func(string) error) (*contract.CompactResult, error) {
	if session == nil {
		return nil, errors.New("memory: nil session")
	}
	result := &contract.CompactResult{Summary: string(session.Summary.Value())}
	if len(evicted) == 0 {
		return result, nil
	}
	summary, upto, usage, err := m.SummarizeStream(ctx, session, evicted, onDelta)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 压缩后占用的即时估算：优先取摘要模型用量算出的估值，用量缺失或该估值不合理时回落为按字节折算
	// 的估值（见 EstimatedCompactedTokens）。折算比先按本次摘要的真实用量校准，再用于估算，使没有
	// 用量的压缩也沿用实测口径；该估值随检查点一并落库，故刷新 / 重进会话后仍可回显前后对比；后续
	// 生成由供应商测得的真实 prompt tokens 到达后即被覆盖。
	m.observeByteRatio(ctx, summary, usage)
	metrics.TokensAfter = EstimatedCompactedTokens(metrics.TokensBefore, usage, evicted, summary,
		m.params.Get().Memory.EvictedMessageByteLimit, m.ratio.bytesPerToken())
	if err := m.sessions.UpdateSummaryAndCheckpoint(ctx, session, summary, upto, reason, metrics); err != nil {
		return nil, errors.WithStack(err)
	}
	session.Summary = serializer.NewCrypto([]byte(summary))
	session.SummaryUptoSeq = upto
	result.Summary = summary
	result.TokensAfter = metrics.TokensAfter
	if !m.params.Get().Memory.Enabled {
		result.Warnings = append(result.Warnings, "memory: long-term memory is disabled, extraction skipped")
		return result, nil
	}
	extracted, warnings := m.extract(ctx, session, evicted)
	result.Extracted = extracted
	result.Warnings = append(result.Warnings, warnings...)
	return result, nil
}

// observeByteRatio 用摘要调用的真实 completion tokens 校准「字节 → token」折算比：摘要文本被
// session.maxContextBytes 截断时字节数与 token 数不再对应，标记为截断样本跳过。无论采纳与否都把
// 采样结果交给 recordByteRatioSample 记录指标与日志。
func (m *Service) observeByteRatio(ctx context.Context, summary string, usage *schema.TokenUsage) {
	if m.ratio == nil {
		return
	}
	completionTokens := 0
	if usage != nil {
		completionTokens = usage.CompletionTokens
	}
	truncated := false
	if limit := m.params.Get().Session.MaxContextBytes; limit > 0 && len(summary) >= limit {
		truncated = true
	}
	m.recordByteRatioSample(ctx, m.ratio.observe(len(summary), completionTokens, truncated))
}

// recordByteRatioSample 记录一次折算采样：先写指标（采样次数按结果分类，并回写当前折算比与已采纳
// 样本数），再按结果留日志。越界样本用告警级并附原始比值与当前值——它意味着用量口径或样本文本
// 有问题（如把 total tokens 当 completion tokens、摘要与用量不是同一份文本），不能静默丢弃；其余
// 跳过原因（过短、无用量、截断）属预期情况，只记调试日志。
func (m *Service) recordByteRatioSample(ctx context.Context, sample byteRatioSample) {
	recordByteRatioSampleMetric(ctx, sample.Reason, m.ratio.bytesPerToken(), m.ratio.samplesCount())
	if sample.Adopted {
		return
	}
	switch sample.Reason {
	case byteRatioResultBelowMin, byteRatioResultAboveMax:
		m.warnf(ctx,
			"memory: byte-ratio sample dropped (reason=%s, bytes=%d, completionTokens=%d, ratio=%.3f, current=%.3f); check how completion tokens and summary bytes are measured",
			sample.Reason, sample.SampleBytes, sample.CompletionTokens, sample.Ratio, m.ratio.bytesPerToken())
	default:
		m.debugf(ctx, "memory: byte-ratio sample skipped (reason=%s, bytes=%d, completionTokens=%d)",
			sample.Reason, sample.SampleBytes, sample.CompletionTokens)
	}
}

// Compact 压缩一个会话：先把 summary_upto_seq 之后的全部消息折叠进滚动摘要并落库，再
// 用 flash 从中抽取不超过 memory.extractMaxItems 条长期记忆写入记忆库。摘要失败（flash 不可用
// 或模型空响应）返回 (nil, err)；长期记忆抽取或落库失败只追加进 Warnings、不影响摘要结果，函数
// 仍返回 (result, nil)。memory.enabled=false 时仍刷新摘要，但跳过长期记忆抽取（Extracted=0）。
func (m *Service) Compact(ctx context.Context, session *ai.AgentSession) (*contract.CompactResult, error) {
	if session == nil {
		return nil, errors.New("memory: nil session")
	}
	msgs, err := m.sessions.ListMessagesAfter(ctx, session.ID, session.TenantName, session.UserUnionID, session.SummaryUptoSeq)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 度量口径见 ContextTokens（末次真实测量；会话尚无任何测量时为 0，表示「尚无测量」而非
	// 「占用为 0」）：与是否展示无关，三种推进原因均落值，读取侧再按 reason 决定是否回显。
	contextTokens, err := m.sessions.ContextTokens(ctx, session.ID, session.TenantName, session.UserUnionID)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return m.CompactStream(ctx, session, msgs, "manual", contract.CompactionMetrics{TokensBefore: contextTokens, FoldedCount: len(msgs)}, nil)
}
