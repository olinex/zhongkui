// 本文件以 eino 工具形式实现客户端侧能力 ask_user 与 api_invoke，并在工具注册表中单点声明其
// 名称、来源、版本、分组与参数 schema：首次调用校验入参后挂起，续跑时回灌用户答案或调用结果。
package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// clientSpecs 返回 client 工具的登记项（由注册表 init 统一登记，声明顺序即前端展示顺序）。
func clientSpecs() []Spec {
	return []Spec{
		{
			Name:    contract.AskUserToolName,
			Source:  models.ToolSourceClient,
			Version: "1",
			Group:   "client",
			Schema:  newAskUserToolInfo(),
			Build:   buildAskUserTool,
			Client:  true,
		},
		{
			Name:    contract.ApiInvokeToolName,
			Source:  models.ToolSourceClient,
			Version: "1",
			Group:   "client",
			Schema:  newApiInvokeToolInfo(),
			Build:   buildApiInvokeTool,
			Client:  true,
		},
	}
}

// buildAskUserTool 构造 ask_user 的执行器。
func buildAskUserTool(_ context.Context, deps Deps) (tool.BaseTool, error) {
	return &askUserTool{lookup: deps.DecisionLookup}, nil
}

// buildApiInvokeTool 构造 api_invoke 的执行器。
func buildApiInvokeTool(_ context.Context, deps Deps) (tool.BaseTool, error) {
	return &apiInvokeTool{capabilities: deps.Capabilities, lookup: deps.DecisionLookup}, nil
}

// askUserTool 把 ask_user 实现为 eino 一等工具：首次调用以工具级中断挂起并携带问卷载荷，
// 续跑时读取前端回传的作答结果。
type askUserTool struct {
	// lookup 取回本次运行的审核结论（用于问卷块轮次），可空。
	lookup DecisionLookup
}

// Info 返回 ask_user 的入参 schema。
func (t *askUserTool) Info(_ context.Context) (*schema.ToolInfo, error) {
	return newAskUserToolInfo(), nil
}

// InvokableRun 首次调用校验入参并挂起；续跑时按 ToolResumeResult 回灌答案。
func (t *askUserTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	// 后台无人值守：没有可交互的前端，直接返回固定降级提示，不校验参数、不挂起。
	if _, ok := AutomationFrom(ctx); ok {
		return AskUserUnattendedNotice, nil
	}
	wasInterrupted, hasState, storedArguments := tool.GetInterruptState[string](ctx)
	if !hasState || storedArguments == "" {
		storedArguments = argumentsInJSON
	}
	if !wasInterrupted {
		payload, err := parseQuestionnaireArgs(argumentsInJSON)
		if err != nil {
			return "invalid ask_user arguments: " + err.Error(), nil
		}
		decision, _ := decisionOf(ctx, t.lookup, compose.GetToolCallID(ctx))
		request := &contract.QuestionnaireRequest{
			CallID:    compose.GetToolCallID(ctx),
			Questions: payload.Questions,
			Round:     decision.Round,
			Arguments: argumentsInJSON,
		}
		return "", tool.StatefulInterrupt(ctx, request, argumentsInJSON)
	}

	isTarget, hasData, data := tool.GetResumeContext[*contract.ToolResumeResult](ctx)
	if isTarget && hasData {
		return clientToolResumeResult(data), nil
	}
	if !isTarget {
		payload, err := parseQuestionnaireArgs(storedArguments)
		if err != nil {
			// 续跑参数已不可解析（不应发生）：按无结果回灌，避免再次挂起一个残缺问卷。
			return NoToolResultText, nil
		}
		decision, _ := decisionOf(ctx, t.lookup, compose.GetToolCallID(ctx))
		request := &contract.QuestionnaireRequest{
			CallID:    compose.GetToolCallID(ctx),
			Questions: payload.Questions,
			Round:     decision.Round,
			Arguments: storedArguments,
		}
		return "", tool.StatefulInterrupt(ctx, request, storedArguments)
	}
	return NoToolResultText, nil
}

// apiInvokeTool 把 api_invoke 实现为 eino 一等工具：首次调用按能力白名单解析出规范入参并挂起
// 等待人工审批与前端执行，续跑时回灌前端结果。
type apiInvokeTool struct {
	// capabilities 返回平台能力快照。
	capabilities func() []capability.Capability
	// lookup 取回本次运行的审核结论（用于审批块轮次），可空。
	lookup DecisionLookup
}

// Info 返回 api_invoke 的入参 schema。
func (t *apiInvokeTool) Info(_ context.Context) (*schema.ToolInfo, error) {
	return newApiInvokeToolInfo(), nil
}

// InvokableRun 首次调用校验并规范化入参后挂起；续跑时按 ToolResumeResult 回灌结果。
func (t *apiInvokeTool) InvokableRun(ctx context.Context, argumentsInJSON string, _ ...tool.Option) (string, error) {
	// 后台无人值守：没有前端可审批与执行，由服务端回调执行并回灌结果，不产生挂起。
	if automation, ok := AutomationFrom(ctx); ok {
		return t.invokeUnattended(ctx, automation, argumentsInJSON), nil
	}
	wasInterrupted, hasState, storedArguments := tool.GetInterruptState[string](ctx)
	if !hasState || storedArguments == "" {
		storedArguments = argumentsInJSON
	}
	if !wasInterrupted {
		canonical, err := prepareApiInvokeCall(argumentsInJSON, t.capabilityItems())
		if err != nil {
			return err.Error(), nil
		}
		callID := compose.GetToolCallID(ctx)
		decision, _ := decisionOf(ctx, t.lookup, callID)
		return "", tool.StatefulInterrupt(ctx, apiInvokeApprovalRequest(decision, callID, canonical), canonical)
	}

	isTarget, hasData, data := tool.GetResumeContext[*contract.ToolResumeResult](ctx)
	if isTarget && hasData {
		return clientToolResumeResult(data), nil
	}
	if !isTarget {
		callID := compose.GetToolCallID(ctx)
		decision, _ := decisionOf(ctx, t.lookup, callID)
		return "", tool.StatefulInterrupt(ctx, apiInvokeApprovalRequest(decision, callID, storedArguments), storedArguments)
	}
	return NoToolResultText, nil
}

// invokeUnattended 在无人值守运行中执行一次 api_invoke：先按能力白名单解析规范入参，再交给服务端
// 回调执行。任何失败都只作为工具结果文本回灌给模型，不产生中断。
func (t *apiInvokeTool) invokeUnattended(ctx context.Context, automation *Automation, argumentsInJSON string) string {
	canonicalJSON, err := prepareApiInvokeCall(argumentsInJSON, t.capabilityItems())
	if err != nil {
		return err.Error()
	}
	var canonical apiInvokeCanonicalArgs
	if err := json.Unmarshal([]byte(canonicalJSON), &canonical); err != nil {
		return ApiInvokeFailedPrefix + err.Error()
	}
	if automation.InvokeAPI == nil {
		return ApiInvokeUnavailableNotice
	}
	result, err := automation.InvokeAPI(ctx, canonical.Method, canonical.Path, canonical.Params)
	if err != nil {
		return ApiInvokeFailedPrefix + err.Error()
	}
	return result
}

// capabilityItems 返回当前能力快照；为空时视为无能力。
func (t *apiInvokeTool) capabilityItems() []capability.Capability {
	if t == nil || t.capabilities == nil {
		return nil
	}
	return t.capabilities()
}

// decisionOf 经注入的查询函数取回审核结论；查询函数为空时返回零值（按最严档兜底）。
func decisionOf(ctx context.Context, lookup DecisionLookup, callID string) (Decision, bool) {
	if lookup == nil {
		return Decision{}, false
	}
	return lookup(ctx, callID)
}

// apiInvokeApprovalRequest 构造 api_invoke 的审批载荷；审核结论缺失时默认 must / 无需审批。
func apiInvokeApprovalRequest(decision Decision, callID, canonicalArguments string) *contract.ApprovalRequest {
	level := decision.AuditLevel
	if level == "" {
		level = contract.AuditLevelMust
	}
	return &contract.ApprovalRequest{
		CallID:           callID,
		ToolName:         contract.ApiInvokeToolName,
		Arguments:        canonicalArguments,
		AuditLevel:       level,
		ApprovalRequired: decision.ApprovalRequired,
		ExecOwner:        contract.ToolExecOwnerClient,
		Round:            decision.Round,
	}
}

// clientToolResumeResult 把前端回传的工具执行结果转成回灌给模型的文本。
func clientToolResumeResult(result *contract.ToolResumeResult) string {
	switch {
	case result == nil:
		return NoToolResultText
	case !result.Approved:
		return DeclinedToolCallText
	case result.Error != "":
		return result.Error
	case result.NoResult:
		return NoToolResultText
	default:
		return result.Result
	}
}

// askUserOptionRule 是问卷候选项的校验视图。
type askUserOptionRule struct {
	// Text 候选答案文本
	Text string `json:"text" binding:"notBlank"`
	// Detail 候选答案的可选说明
	Detail string `json:"detail"`
}

// askUserQuestionRule 是单个问卷题目的校验视图。
type askUserQuestionRule struct {
	// ID 题目在本轮问卷内的唯一标识
	ID string `json:"id" binding:"notBlank"`
	// Question 题面
	Question string `json:"question" binding:"notBlank"`
	// Options 候选答案，至少 1 条、最多 contract.MaxQuestionnaireOptions 条（上限由解析侧按常量校验）
	Options []askUserOptionRule `json:"options" binding:"required,min=1,dive"`
}

// askUserArgs 是 ask_user 工具入参的校验视图。
type askUserArgs struct {
	// Questions 问卷题目，至少 1 题
	Questions []askUserQuestionRule `json:"questions" binding:"required,min=1,dive"`
}

// parseQuestionnaireArgs 把模型给出的 ask_user 调用入参解析为问卷载荷并按校验视图校验（至少 1 题，每题需
// 有非空 id / question 与至少 1 条、至多 contract.MaxQuestionnaireOptions 条非空 text 的候选项）。
// 候选上限不在 binding 标签里写死，而是按契约常量校验，避免常量调整后提示词与校验口径失配。
// 解析或校验失败返回英文错误，调用方据此按工具失败回灌、让模型修正后重试，而不是挂起一个空问卷。
func parseQuestionnaireArgs(arguments string) (*contract.QuestionnairePayload, error) {
	var args askUserArgs
	if err := validator.DecodeObject(arguments, &args); err != nil {
		return nil, errors.WithStack(err)
	}
	if err := validator.Check(&args); err != nil {
		return nil, errors.Newf("ask_user questionnaire is invalid: %s", validator.Describe(err))
	}
	questions := make([]contract.QuestionnaireQuestion, 0, len(args.Questions))
	for _, q := range args.Questions {
		if len(q.Options) > contract.MaxQuestionnaireOptions {
			return nil, errors.Newf("ask_user: question %q carries %d options, more than the limit %d",
				q.ID, len(q.Options), contract.MaxQuestionnaireOptions)
		}
		options := make([]contract.QuestionnaireOption, 0, len(q.Options))
		for _, o := range q.Options {
			options = append(options, contract.QuestionnaireOption{Text: o.Text, Detail: o.Detail})
		}
		questions = append(questions, contract.QuestionnaireQuestion{
			ID:       q.ID,
			Question: q.Question,
			Options:  options,
		})
	}
	return &contract.QuestionnairePayload{Questions: questions}, nil
}

// newAskUserToolInfo 构造 ask_user 的工具元信息与参数 JSON schema，供模型决定何时调用。参数经
// eino 的 ParameterInfo 形式描述（questions 必填，每题含 id / question / options）。
func newAskUserToolInfo() *schema.ToolInfo {
	return &schema.ToolInfo{
		Name: contract.AskUserToolName,
		Desc: fmt.Sprintf("当信息不足、需要用户补充细节，或需要用户在多个方案间抉择时，调用本工具向用户提问，"+
			"并等待其作答后再继续。可一次提出多个问题；每个问题给出 1~%d 条候选答案，并为候选答案附上"+
			"可选说明。不要把「其他」作为候选项——界面会为每个问题统一提供「其他」与自定义输入。"+
			"用户作答后结果以 JSON 回传，形如 "+
			`{"answers":[{"questionID":"q1","answered":true,"answer":"用户选择的答案","custom":false}]}：`+
			"answered=false 表示用户未作答（此时 answer 为空），custom=true 表示用户选择了自定义输入而非某个候选项。",
			contract.MaxQuestionnaireOptions),
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"questions": {
				Type:     schema.Array,
				Desc:     "要向用户提出的问题列表，至少 1 条。",
				Required: true,
				ElemInfo: &schema.ParameterInfo{
					Type: schema.Object,
					SubParams: map[string]*schema.ParameterInfo{
						"id": {
							Type:     schema.String,
							Desc:     "问题的唯一标识（如 q1），用于在回传答案中定位对应问题。",
							Required: true,
						},
						"question": {
							Type:     schema.String,
							Desc:     "要向用户提问的问题文本。",
							Required: true,
						},
						"options": {
							Type:     schema.Array,
							Desc:     fmt.Sprintf("该问题的候选答案列表，1~%d 条。不要把「其他」作为候选项——界面会统一提供「其他」与自定义输入。", contract.MaxQuestionnaireOptions),
							Required: true,
							ElemInfo: &schema.ParameterInfo{
								Type: schema.Object,
								SubParams: map[string]*schema.ParameterInfo{
									"text": {
										Type:     schema.String,
										Desc:     "候选答案的文本，必填。",
										Required: true,
									},
									"detail": {
										Type: schema.String,
										Desc: "候选答案的可选说明，用于补充其含义或后果。",
									},
								},
							},
						},
					},
				},
			},
		}),
	}
}

// newApiInvokeToolInfo 构造 api_invoke 的工具元信息与参数 JSON schema：模型只给能力 ID 与请求体，
// 不能指定任意 URL；HTTP 方法与路径由后端按能力快照白名单解析并写入挂起现场，前端只执行该
// 已解析的调用。只读与写入能力共用同一工具，是否可调用由能力的 Invokable 属性决定。
//
// 参数完整性不再依赖模型自声明：必填字段由装配层按下发 schema 的 required 列表在执行前校验，
// 被截断的半截参数会被拒绝并回灌结构化错误，故本 schema 不含任何完整性标志字段。
func newApiInvokeToolInfo() *schema.ToolInfo {
	return &schema.ToolInfo{
		Name: contract.ApiInvokeToolName,
		Desc: "在用户自身凭据下调用一个已登记的平台能力，并返回接口响应。能力清单可通过 " +
			"knowledge_search 并传 format=capability 查询。只允许调用平台能力中" +
			"登记且标记为可调用的能力，不得请求任意 URL。写入类能力会真实改变平台数据：" +
			"仅当用户明确要求并已确认要写入的具体内容（名称、字段值与影响范围）时才可以调用，" +
			"不得自行推测或批量写入。构造 params 前应先调用 knowledge_search " +
			"并传 format=native_api 核对入参字段名、嵌套结构与路径参数，不要凭字段语义自行拼装。pathParams 用于填充路径中的 :param 占位符，params 为请求体对象。" +
			"所有调用都需要用户在审批卡片上确认后才会执行；未获得成功结果前不得声称已执行或已保存。" +
			"调用必须一次输出完整参数：平台会按下发 schema 的必填字段拒绝缺参或半截调用，" +
			"若工具提示参数不完整，必须重新发起同一能力的完整调用，不要拆分、省略或改用其他能力。",
		ParamsOneOf: schema.NewParamsOneOfByParams(map[string]*schema.ParameterInfo{
			"capability": {
				Type:     schema.String,
				Desc:     "能力 ID，必须来自平台能力知识（knowledge_search 的 format=capability），例如 traffic.list。",
				Required: true,
			},
			"params": {
				Type: schema.Object,
				Desc: "请求体 JSON 对象；字段与校验规则可用 knowledge_search 并传 format=native_api 查询。无请求体时可省略或传空对象。",
			},
			"pathParams": {
				Type: schema.Object,
				Desc: "路径参数对象：键为路径中的 :param 名（如 id），值为非空字符串；仅当接口路径含占位符时必填。",
			},
		}),
	}
}
