// Package contract 是 AI 域跨包共享的纯契约层：审批/问卷动作、交互卡片、进度、报告、
// 业务数据、记忆命中、工具续跑结果等载荷值类型，以及领域枚举注册、跨层错误哨兵与通用的
// JSON 响应解析、文本截断工具。
//
// 本包无状态、不访问数据库与模型，只描述线形状与语义；同一份数据在本域只允许一个类型定义，
// 任何被两个以上子包用到的值类型都归此处，禁止在能力包内另建平行结构。
package contract

import (
	"strings"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// ErrInvalidAction 表示被服务端拒绝的操作名或负载。
var ErrInvalidAction = errors.New("ai: invalid action")

// IsValidAction 判断 name 是否为服务端受理的动作：动作接口只接受审批、问卷与发送三类；其余动作
// （message.*）属于前端本地行为，不进入该接口。
func IsValidAction(name models.AgentAction) bool {
	switch name {
	case models.AgentActionApprovalDecide, models.AgentActionQuestionnaireSubmit, models.AgentActionChatSend:
		return true
	default:
		return false
	}
}

// ValidateActionRequest 校验操作名及其所需的负载。
func ValidateActionRequest(request ActionRequest) error {
	if !IsValidAction(request.Action) {
		return errors.Wrapf(ErrInvalidAction, "unknown action %q", request.Action)
	}

	switch request.Action {
	case models.AgentActionApprovalDecide:
		if len(request.Decisions) == 0 {
			return errors.Wrapf(ErrInvalidAction, "%s requires decisions", models.AgentActionApprovalDecide)
		}
		for _, decision := range request.Decisions {
			if strings.TrimSpace(decision.CallID) == "" {
				return errors.Wrapf(ErrInvalidAction, "%s requires a callID per decision", models.AgentActionApprovalDecide)
			}
		}
	case models.AgentActionQuestionnaireSubmit:
		if len(request.Answers) == 0 {
			return errors.Wrapf(ErrInvalidAction, "%s requires answers", models.AgentActionQuestionnaireSubmit)
		}
		for _, answer := range request.Answers {
			if strings.TrimSpace(answer.QuestionID) == "" {
				return errors.Wrapf(ErrInvalidAction, "%s requires a questionID per answer", models.AgentActionQuestionnaireSubmit)
			}
		}
	case models.AgentActionChatSend:
		if strings.TrimSpace(request.Text) == "" {
			return errors.Wrapf(ErrInvalidAction, "%s requires text", models.AgentActionChatSend)
		}
	}

	return nil
}

// ApprovalDecisions 把审批 ActionRequest 转换为规范化决定，
// 当某条决定缺少中断 ID 时用请求中的 ID 填充。
func ApprovalDecisions(request ActionRequest) ([]ApprovalDecision, error) {
	if request.Action != models.AgentActionApprovalDecide {
		return nil, errors.Wrapf(ErrInvalidAction, "%q is not %s", request.Action, models.AgentActionApprovalDecide)
	}
	if err := ValidateActionRequest(request); err != nil {
		return nil, errors.WithStack(err)
	}

	interruptID := request.InterruptID
	if interruptID == "" && len(request.InterruptIDs) > 0 {
		interruptID = request.InterruptIDs[0]
	}

	decisions := make([]ApprovalDecision, 0, len(request.Decisions))
	for _, decision := range request.Decisions {
		decision.CallID = strings.TrimSpace(decision.CallID)
		if decision.InterruptID == "" {
			decision.InterruptID = interruptID
		}
		decisions = append(decisions, decision)
	}
	return decisions, nil
}

// QuestionnaireAnswers 把问卷 ActionRequest 转换为规范化
// 答案。非空答案意味着 Answered；未作答的条目会丢弃其
// 文本。
func QuestionnaireAnswers(request ActionRequest) ([]QuestionnaireAnswer, error) {
	if request.Action != models.AgentActionQuestionnaireSubmit {
		return nil, errors.Wrapf(ErrInvalidAction, "%q is not %s", request.Action, models.AgentActionQuestionnaireSubmit)
	}
	if err := ValidateActionRequest(request); err != nil {
		return nil, errors.WithStack(err)
	}

	answers := make([]QuestionnaireAnswer, 0, len(request.Answers))
	for _, answer := range request.Answers {
		answer.QuestionID = strings.TrimSpace(answer.QuestionID)
		if answer.Answer != "" {
			answer.Answered = true
		}
		if !answer.Answered {
			answer.Answer = ""
			answer.Custom = false
		}
		answers = append(answers, answer)
	}
	return answers, nil
}
