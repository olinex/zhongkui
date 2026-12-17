package demo

import (
	"context"
	"time"

	airuntime "zhongkuisec.com/zhongkui/internal/domain/ai"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

const (
	// knowledgeDocFormat 手工录入知识文档的来源格式。
	knowledgeDocFormat = "markdown"
)

// aiCountKeys 是 AI 相关统计的键名：注入前统一归零，实际写入时逐步累加，
// 使 AI 未启用或中途失败时统计不虚高。
var aiCountKeys = []string{"aiDocs", "aiSessions", "aiMessages", "aiMemories"}

// aiSessionRef 记录已创建的 AI 会话及其属主用户，供消息与记忆写入复用。
type aiSessionRef struct {
	// id 会话 ID。
	id uint
	// userUnionID 会话属主用户 UnionID（users.union_id）。
	userUnionID serializer.HexUUID
}

// writeAI 按需写入 AI 演示数据：知识库文档、会话消息与长期记忆。
// AI 运行时未启用或组件不完整时只记录 Skipped 并把相关统计归零，不返回错误；
// 已启用时的写入失败由调用方决定是否降级为告警。
func writeAI(ctx context.Context, deps Deps, p *Plan, seed *coreSeed, result *Result, now time.Time) error {
	for _, key := range aiCountKeys {
		result.Counts[key] = 0
	}
	if deps.AI == nil || !deps.AI.Enabled() {
		result.Skipped = appendUnique(result.Skipped, skipNoAI)
		return nil
	}
	comps := deps.AI.Current()
	if comps == nil || comps.Knowledge == nil || comps.Sessions == nil || comps.Memory == nil {
		result.Skipped = appendUnique(result.Skipped, skipNoAI)
		return nil
	}
	if err := writeKnowledgeDocs(ctx, deps, p, comps, result, now); err != nil {
		return err
	}
	sessions, err := writeAISessions(ctx, deps, p, seed, comps, result, now)
	if err != nil {
		return err
	}
	return writeAIMemories(ctx, deps, p, comps, sessions, result, now)
}

// writeKnowledgeDocs 写入知识库文档并建立向量索引，随后回填使用次数与最近使用时间。
func writeKnowledgeDocs(ctx context.Context, deps Deps, p *Plan, comps *airuntime.Components, result *Result, now time.Time) error {
	for _, plan := range p.AIDocs {
		doc := &modelsai.KnowledgeDocument{
			TenantName: p.Tenant,
			Title:      plan.Title,
			Content:    serializer.NewCrypto([]byte(plan.Content)),
			Format:     knowledgeDocFormat,
			Status:     models.KnowledgeDocStatusReady,
		}
		if err := deps.Core.WithContext(ctx).Create(doc).Error; err != nil {
			return errors.Wrapf(err, "failed to create knowledge document %q", plan.Title)
		}
		if err := comps.Knowledge.IndexDocument(ctx, doc); err != nil {
			return errors.Wrapf(err, "failed to index knowledge document %q", plan.Title)
		}
		result.Counts["aiDocs"]++
		// 使用统计是展示用元数据，索引完成后按计划回填。
		// 从未被引用且没有使用偏移的文档不应显示「刚刚使用过」，此时 last_used_at 写 NULL。
		updates := map[string]interface{}{
			"use_count": plan.UseCount,
		}
		if plan.UseCount > 0 || plan.LastUsedOffset > 0 {
			updates["last_used_at"] = now.Add(-plan.LastUsedOffset)
		} else {
			updates["last_used_at"] = nil
		}
		if err := deps.Core.WithContext(ctx).Model(&modelsai.KnowledgeDocument{}).
			Where("id = ?", doc.ID).Updates(updates).Error; err != nil {
			return errors.Wrapf(err, "failed to backfill usage stats for knowledge document %q", plan.Title)
		}
	}
	return nil
}

// writeAISessions 创建 AI 会话并按计划顺序逐条追加消息（seq 由 AppendMessage 原子分配），
// 返回会话引用供记忆写入复用。
func writeAISessions(ctx context.Context, deps Deps, p *Plan, seed *coreSeed, comps *airuntime.Components, result *Result, now time.Time) ([]aiSessionRef, error) {
	refs := make([]aiSessionRef, len(p.AISessions))
	for i, plan := range p.AISessions {
		if plan.UserIndex < 0 || plan.UserIndex >= len(seed.users) {
			return nil, errors.Newf("AI session %d has out-of-range user index %d", i, plan.UserIndex)
		}
		unionID := seed.users[plan.UserIndex].UnionID
		session, err := comps.Sessions.CreateSession(
			ctx, p.Tenant, plan.Title, models.SlotStandard, models.AgentKindKnowledge, unionID,
		)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to create AI session %q", plan.Title)
		}
		refs[i] = aiSessionRef{id: session.ID, userUnionID: unionID}
		result.Counts["aiSessions"]++
		if err := appendAIMessages(ctx, deps, p, comps, session.ID, unionID, plan.Messages, result, now); err != nil {
			return nil, err
		}
	}
	return refs, nil
}

// appendAIMessages 顺序追加一个会话的全部消息：用户消息不带阶段与 token，
// 助手消息带完成阶段、token 与耗时，并把消息创建时间按计划偏移回拨。
func appendAIMessages(ctx context.Context, deps Deps, p *Plan, comps *airuntime.Components, sessionID uint, userUnionID serializer.HexUUID, messages []AIMessagePlan, result *Result, now time.Time) error {
	for i, plan := range messages {
		message := &modelsai.AgentMessage{
			TenantName:  p.Tenant,
			SessionID:   sessionID,
			UserUnionID: userUnionID,
			Role:        models.MessageRole(plan.Role),
			MessageKind: llm.APIModeChat,
			Content:     serializer.NewCrypto([]byte(plan.Content)),
		}
		if plan.Role == string(models.MessageRoleAssistant) {
			// 助手消息的 token 拆分为输入/输出两部分，保证总量与分项自洽。
			prompt := plan.Tokens * 2 / 3
			message.Phase = models.AgentRunPhaseDone
			message.PromptTokens = prompt
			message.CompletionTokens = plan.Tokens - prompt
			message.TotalTokens = plan.Tokens
			message.ElapsedMs = plan.ElapsedMs
		}
		if _, err := comps.Sessions.AppendMessage(ctx, message); err != nil {
			return errors.Wrapf(err, "failed to append message %d to session", i)
		}
		created := now.Add(-plan.CreatedOffset).UTC()
		if err := deps.Core.WithContext(ctx).Model(&modelsai.AgentMessage{}).
			Where("id = ?", message.ID).UpdateColumn("created_at", created).Error; err != nil {
			return errors.Wrapf(err, "failed to adjust created time of session message %d", i)
		}
		result.Counts["aiMessages"]++
	}
	return nil
}

// writeAIMemories 通过记忆写入器落库长期记忆：归属信息（租户 / Agent 类型 / 会话 / 属主）
// 全部显式给出，规范化与去重由写入器负责；落库后按计划把创建时间回拨到过去。
func writeAIMemories(ctx context.Context, deps Deps, p *Plan, comps *airuntime.Components, sessions []aiSessionRef, result *Result, now time.Time) error {
	writer := comps.Memory.Writer()
	for i, plan := range p.AIMemories {
		if plan.SessionIndex < 0 || plan.SessionIndex >= len(sessions) {
			return errors.Newf("AI memory %d has out-of-range session index %d", i, plan.SessionIndex)
		}
		session := sessions[plan.SessionIndex]
		id, err := writer.WriteMemory(ctx, tools.MemoryWriteInput{
			TenantName:  p.Tenant,
			AgentKind:   models.AgentKindKnowledge,
			SessionID:   session.id,
			UserUnionID: session.userUnionID,
			Kind:        models.MemoryKind(plan.Kind),
			Title:       plan.Title,
			Content:     plan.Content,
		})
		if err != nil {
			return errors.Wrapf(err, "failed to write AI memory %d", i)
		}
		created := now.Add(-plan.CreatedOffset).UTC()
		if err := deps.Core.WithContext(ctx).Model(&modelsai.AgentMemory{}).
			Where("id = ?", id).UpdateColumn("created_at", created).Error; err != nil {
			return errors.Wrapf(err, "failed to adjust created time of AI memory %d", i)
		}
		result.Counts["aiMemories"]++
	}
	return nil
}
