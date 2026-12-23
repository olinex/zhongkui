package turns

import (
	"encoding/json"
	"strings"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// 本文件承载管理器操作链路的辅助：续跑现场结构、交互负载映射与回退判定——认领后的续跑事实、
// 交互行解码、操作到工具恢复目标的映射、问卷答案与决策的匹配、交互行状态与载荷的原地更新，
// 以及挂起调用可续跑性与中断标识串拆分的判定。

// resumedTurn 汇总一次续跑所需的事实：会话、档位与消息形态、推入循环的操作元素、被认领的
// 挂起运行以及触发本次续跑的操作负载。
type resumedTurn struct {
	sess    *modelsai.AgentSession
	slot    models.Slot
	kind    llm.APIMode
	item    ChatItem
	run     *modelsai.AgentRun
	request contract.ActionRequest
}

func decodeInteraction(row *modelsai.AgentInteraction) (contract.Interaction, bool) {
	kind := contract.InteractionKind(row.Kind)
	status := contract.InteractionStatus(row.Status)
	raw := []byte(nil)
	if row.Payload != nil {
		raw = row.Payload.Value()
	}
	if len(raw) == 0 {
		return contract.Interaction{}, false
	}

	var payload any
	switch kind {
	case contract.InteractionApproval:
		var value contract.ApprovalPayload
		if err := json.Unmarshal(raw, &value); err != nil {
			return contract.Interaction{}, false
		}
		payload = value
	case contract.InteractionQuestionnaire:
		var value contract.QuestionnairePayload
		if err := json.Unmarshal(raw, &value); err != nil {
			return contract.Interaction{}, false
		}
		if status == contract.InteractionAnswered {
			value.Awaiting = false
		}
		payload = value
	case contract.InteractionNextSteps:
		var value contract.NextStepsPayload
		if err := json.Unmarshal(raw, &value); err != nil {
			return contract.Interaction{}, false
		}
		payload = value
	default:
		return contract.Interaction{}, false
	}
	return contract.Interaction{Kind: kind, Status: status, Payload: payload, MessageID: row.MessageID}, true
}

// errActionUnmapped 表示动作常量已登记但续跑目标映射未显式处理它：启动期校验据此报错，避免新增
// 动作后运行期静默返回 400。
var errActionUnmapped = errors.New("turns: action is not mapped")

// mapActionTargets 使用挂起时持久化的待处理调用，把审批 / 问卷操作请求
// 映射为 ResumeParams targets。switch 必须覆盖全部助手动作常量：产生续跑目标的动作逐个处理，
// 不产生目标的动作显式拒绝，未登记取值落到 errActionUnmapped 供启动期校验捕获。
func mapActionTargets(request contract.ActionRequest, pending []contract.PendingCall) (map[string]contract.ToolResumeResult, error) {
	targets := make(map[string]contract.ToolResumeResult)
	switch request.Action {
	case models.AgentActionApprovalDecide:
		for _, decision := range request.Decisions {
			call, found := findPendingCallForDecision(pending, decision)
			interruptID := decision.InterruptID
			if interruptID == "" && found {
				interruptID = call.InterruptID
			}
			if interruptID == "" {
				interruptID = requestInterruptID(request)
			}
			if interruptID == "" {
				continue
			}
			callID := decision.CallID
			if callID == "" && found {
				callID = call.CallID
			}
			targets[interruptID] = contract.ToolResumeResult{
				CallID:   callID,
				Approved: decision.Approved,
				Reason:   decision.Reason,
				Result:   decision.Result,
				Error:    decision.Error,
			}
		}
	case models.AgentActionQuestionnaireSubmit:
		for _, call := range pending {
			if call.ToolName != contract.AskUserToolName || call.InterruptID == "" {
				continue
			}
			subset := answersForCall(call, request.Answers)
			if len(subset) == 0 {
				targets[call.InterruptID] = contract.ToolResumeResult{
					CallID:   call.CallID,
					Approved: false,
				}
				continue
			}
			result, err := json.Marshal(map[string]any{"answers": subset})
			if err != nil {
				continue
			}
			targets[call.InterruptID] = contract.ToolResumeResult{
				CallID:   call.CallID,
				Approved: true,
				Result:   string(result),
			}
		}
	case models.AgentActionChatSend,
		models.AgentActionMessageCopy,
		models.AgentActionMessageRollback,
		models.AgentActionMessageBranch,
		models.AgentActionMessageCompact:
		// 这些动作不产生续跑目标：chat.send 统一走 /chat，message.* 属于前端本地行为。
		return nil, contract.ErrInvalidAction
	default:
		return nil, errActionUnmapped
	}
	if len(targets) == 0 {
		return nil, ErrNoResumeTargets
	}
	return targets, nil
}

// validateActionRegistry 校验动作常量集合与续跑目标映射覆盖一致：每个已登记的助手动作都必须被
// mapActionTargets 显式处理（映射或显式拒绝），否则返回错误。管理器构造期与守卫测试共用。
func validateActionRegistry() error {
	for _, action := range models.AllAgentActions() {
		if _, err := mapActionTargets(contract.ActionRequest{Action: action}, nil); errors.Is(err, errActionUnmapped) {
			return errors.Newf("turns: action %q is not handled by mapActionTargets", action)
		}
	}
	return nil
}

func findPendingCallForDecision(pending []contract.PendingCall, decision contract.ApprovalDecision) (contract.PendingCall, bool) {
	if decision.CallID != "" {
		for _, call := range pending {
			if call.CallID == decision.CallID {
				return call, true
			}
		}
	}
	if decision.InterruptID != "" {
		for _, call := range pending {
			if call.InterruptID == decision.InterruptID {
				return call, true
			}
		}
	}
	return contract.PendingCall{}, false
}

// answersForCall 按待处理 ask_user 调用参数中携带的问题 ID 过滤
// 提交的答案。
func answersForCall(call contract.PendingCall, answers []contract.QuestionnaireAnswer) []contract.QuestionnaireAnswer {
	ids := questionIDs(call.Arguments)
	if len(ids) == 0 {
		out := make([]contract.QuestionnaireAnswer, 0, len(answers))
		for _, answer := range answers {
			if answer.Answered && strings.TrimSpace(answer.Answer) != "" {
				out = append(out, answer)
			}
		}
		return out
	}
	out := make([]contract.QuestionnaireAnswer, 0, len(answers))
	for _, answer := range answers {
		if _, ok := ids[answer.QuestionID]; !ok {
			continue
		}
		if !answer.Answered && strings.TrimSpace(answer.Answer) == "" {
			continue
		}
		answer.Answered = true
		out = append(out, answer)
	}
	return out
}

func questionIDs(arguments string) map[string]struct{} {
	if strings.TrimSpace(arguments) == "" {
		return nil
	}
	var args struct {
		Questions []struct {
			ID string `json:"id"`
		} `json:"questions"`
	}
	if err := json.Unmarshal([]byte(arguments), &args); err != nil {
		return nil
	}
	ids := make(map[string]struct{}, len(args.Questions))
	for _, question := range args.Questions {
		if question.ID != "" {
			ids[question.ID] = struct{}{}
		}
	}
	return ids
}

func updatedInteractionPayload(row *modelsai.AgentInteraction, request contract.ActionRequest) (models.InteractionStatus, []byte, bool) {
	if row.Payload == nil {
		return "", nil, false
	}
	raw := row.Payload.Value()
	switch {
	case request.Action == models.AgentActionApprovalDecide && row.Kind == models.InteractionKindApproval:
		var payload contract.ApprovalPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return "", nil, false
		}
		payload.Decisions = request.Decisions
		status := models.InteractionStatusAnswered
		if len(request.Decisions) == 0 {
			status = models.InteractionStatusCancelled
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return "", nil, false
		}
		return status, data, true
	case request.Action == models.AgentActionQuestionnaireSubmit && row.Kind == models.InteractionKindQuestionnaire:
		var payload contract.QuestionnairePayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return "", nil, false
		}
		payload.Answers = request.Answers
		payload.Awaiting = false
		status := models.InteractionStatusAnswered
		answered := false
		for _, answer := range request.Answers {
			if answer.Answered || strings.TrimSpace(answer.Answer) != "" {
				answered = true
				break
			}
		}
		if !answered {
			status = models.InteractionStatusCancelled
		}
		data, err := json.Marshal(payload)
		if err != nil {
			return "", nil, false
		}
		return status, data, true
	default:
		return "", nil, false
	}
}

func actionInterruptID(request contract.ActionRequest, pending []contract.PendingCall) string {
	if id := requestInterruptID(request); id != "" {
		return id
	}
	for _, call := range pending {
		if call.InterruptID != "" {
			return call.InterruptID
		}
	}
	return ""
}

func requestInterruptID(request contract.ActionRequest) string {
	if request.InterruptID != "" {
		return request.InterruptID
	}
	if len(request.InterruptIDs) > 0 && request.InterruptIDs[0] != "" {
		return request.InterruptIDs[0]
	}
	return ""
}

// resumableCalls 报告调用清单是否至少携带一个根中断 ID：续跑以中断 ID 为 ResumeParams.Targets 的键。
func resumableCalls(calls []contract.PendingCall) bool {
	for _, call := range calls {
		if call.InterruptID != "" {
			return true
		}
	}
	return false
}

func splitInterruptIDs(pending string) []string {
	if strings.TrimSpace(pending) == "" {
		return nil
	}
	parts := strings.Split(pending, ",")
	ids := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part != "" {
			ids = append(ids, part)
		}
	}
	return ids
}
