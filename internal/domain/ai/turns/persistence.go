// 本文件提供一轮运行结果落库所需的纯转换辅助：中断标识与待处理调用解码、存储消息到模型消息的
// 还原、结果到运行阶段 / 交互状态 / 消息角色的映射，以及取消判定与引用解码。
package turns

import (
	"context"
	"encoding/json"

	"github.com/cloudwego/eino/adk"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	sessionstore "zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// intermediateSink 是投影期中间消息的增量落库器：投影每产生一条 assistant/tool 消息就立即追加
// 一行，使「已完成的片段」不再只存在于内存缓冲，进程重启后仍可由 /render 回放。
//
// 落库阶段口径：assistant 行取 running（回合收口时原地改成终态），tool 行不承载阶段取 none。
// 写入失败不阻断回合——该条不记录 ID，由收口按普通追加补写，宁可晚落库也不丢内容。
type intermediateSink[M adk.MessageType] struct {
	ctx   context.Context
	store *sessionstore.Store
	sess  *modelsai.AgentSession
	warnf func(format string, args ...any)
	// ids 与 StreamResult.Intermediates 下标对齐：0 表示该条未落库。
	ids []uint
	// runningID 是当前仍以 running 落库的中间助手行：新助手行落库后，上一行已确定不再生成，
	// 立即回落为 none，保证任何时刻只有正在生成的那一行是 running。
	runningID uint
}

// newIntermediateSink 构造增量落库器；warnf 为 nil 时丢弃告警。
func newIntermediateSink[M adk.MessageType](ctx context.Context, store *sessionstore.Store, sess *modelsai.AgentSession, warnf func(format string, args ...any)) *intermediateSink[M] {
	return &intermediateSink[M]{ctx: ctx, store: store, sess: sess, warnf: warnf}
}

// persist 立即追加一条中间消息行并记录其 ID。
func (s *intermediateSink[M]) persist(message M) {
	payload, err := json.Marshal(message)
	if err != nil {
		s.warn("turns: marshal incremental message failed: %v", err)
		s.ids = append(s.ids, 0)
		return
	}
	role := persistedRole[M](message)
	phase := models.AgentRunPhaseNone
	if role == models.MessageRoleAssistant {
		phase = models.AgentRunPhaseRunning
	}
	appended, err := s.store.AppendNativeMessage(s.ctx, &modelsai.AgentMessage{
		SessionID:   s.sess.ID,
		TenantName:  s.sess.TenantName,
		UserUnionID: s.sess.UserUnionID,
		Role:        role,
		MessageKind: messaging.APIModeOf[M](),
		Payload:     serializer.NewCrypto(payload),
		Phase:       phase,
	})
	if err != nil {
		s.warn("turns: append incremental message failed: %v", err)
		s.ids = append(s.ids, 0)
		return
	}
	s.ids = append(s.ids, appended.ID)
	if role == models.MessageRoleAssistant {
		// 新的助手行已经开始生成：上一行确定不再在途，回落为 none，避免已完成的片段被当成中断。
		if s.runningID != 0 {
			if demoteErr := s.store.SetMessagePhase(s.ctx, s.sess.ID, s.sess.TenantName, s.sess.UserUnionID, s.runningID, models.AgentRunPhaseNone); demoteErr != nil {
				s.warn("turns: demote intermediate assistant message failed: %v", demoteErr)
			}
		}
		s.runningID = appended.ID
	}
}

// idAt 返回第 index 条中间消息的已落库消息 ID；越界或未落库返回 0。
func (s *intermediateSink[M]) idAt(index int) uint {
	if s == nil || index < 0 || index >= len(s.ids) {
		return 0
	}
	return s.ids[index]
}

// warn 在未装配告警回调时静默丢弃。
func (s *intermediateSink[M]) warn(format string, args ...any) {
	if s.warnf != nil {
		s.warnf(format, args...)
	}
}

// interruptIDsForResult 返回根中断 ID；当投影未返回任何 ID 时，
// 回退使用待处理调用携带的 ID。
func interruptIDsForResult[M adk.MessageType](res StreamResult[M]) []string {
	ids := make([]string, 0, len(res.InterruptIDs))
	seen := make(map[string]bool, len(res.InterruptIDs))
	for _, id := range res.InterruptIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) > 0 {
		return ids
	}
	for _, call := range res.PendingCalls {
		if call.InterruptID == "" || seen[call.InterruptID] {
			continue
		}
		seen[call.InterruptID] = true
		ids = append(ids, call.InterruptID)
	}
	return ids
}

// decodeStoredMessages 解码全部持久化消息（跳过缺失载荷或解码失败的行）。
func decodeStoredMessages[M adk.MessageType](stored []*modelsai.AgentMessage) []M {
	out := make([]M, 0, len(stored))
	for _, row := range stored {
		if msg, ok := decodeStoredMessage[M](row); ok {
			out = append(out, msg)
		}
	}
	return out
}

// decodeStoredMessage 解码单条持久化消息；缺载荷或解码失败时返回 false。
func decodeStoredMessage[M adk.MessageType](row *modelsai.AgentMessage) (M, bool) {
	var zero M
	if row == nil || row.Payload == nil || len(row.Payload.Value()) == 0 {
		return zero, false
	}
	kind := messaging.APIModeOf[M]()
	if row.MessageKind != "" {
		if parsed, err := llm.ParseAPIMode(row.MessageKind); err == nil {
			kind = parsed
		}
	}
	msg, err := messaging.DecodeForModel[M](row.Payload.Value(), kind)
	if err != nil {
		return zero, false
	}
	return msg, true
}

func persistedRole[M adk.MessageType](msg M) models.MessageRole {
	switch messaging.RoleLabel[M](msg) {
	case "You":
		return models.MessageRoleUser
	case "System":
		return models.MessageRoleSystem
	case "Tool":
		return models.MessageRole("tool")
	default:
		return models.MessageRoleAssistant
	}
}

func phaseForResult[M adk.MessageType](res StreamResult[M]) models.AgentRunPhase {
	switch {
	case res.Interrupted:
		return models.AgentRunPhaseSuspended
	case res.Err == nil:
		return models.AgentRunPhaseDone
	case isCancellation(res.Err):
		return models.AgentRunPhaseCancelled
	default:
		return models.AgentRunPhaseFailed
	}
}

func isCancellation(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	var cancel *adk.CancelError
	return errors.As(err, &cancel)
}

func interactionKind(kind contract.InteractionKind) models.InteractionKind {
	switch kind {
	case contract.InteractionApproval:
		return models.InteractionKindApproval
	case contract.InteractionQuestionnaire:
		return models.InteractionKindQuestionnaire
	case contract.InteractionNextSteps:
		return models.InteractionKindNextSteps
	default:
		return models.InteractionKind(kind)
	}
}

func interactionStatus(interaction contract.Interaction) models.InteractionStatus {
	if interaction.Kind == contract.InteractionNextSteps {
		return models.InteractionStatusAnswered
	}
	switch interaction.Status {
	case contract.InteractionPending:
		return models.InteractionStatusPending
	case contract.InteractionAnswered:
		return models.InteractionStatusAnswered
	case contract.InteractionCancelled:
		return models.InteractionStatusCancelled
	default:
		return models.InteractionStatusPending
	}
}

func decodePendingCalls(run *modelsai.AgentRun) []contract.PendingCall {
	if run == nil || run.PendingCallsJSON == nil {
		return nil
	}
	var calls []contract.PendingCall
	if err := json.Unmarshal(run.PendingCallsJSON.Value(), &calls); err != nil {
		return nil
	}
	return calls
}

func decodeCitations(run *modelsai.AgentRun) []retrieval.RetrievalResult {
	if run == nil || run.CitationsJSON == nil {
		return nil
	}
	var citations []retrieval.RetrievalResult
	if err := json.Unmarshal(run.CitationsJSON.Value(), &citations); err != nil {
		return nil
	}
	return citations
}
