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
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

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
