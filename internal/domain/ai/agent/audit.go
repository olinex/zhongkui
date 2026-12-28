// 本文件实现调用审核器 auditor 及其全部方法、分级提示词模板与人工审核判定矩阵：在一次运行挂起前
// 把全部待执行调用批量分类为审核重要级，构造待评估调用的提示词，解析模型返回的分类结果，并给出
// 重要级与会话级审核阀门合成的判定矩阵。
package agent

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// auditUserPromptTemplate 是重要级评估请求的用户消息模板。
const auditUserPromptTemplate = `待评估的工具调用：
{{range .Calls}}- callID: {{.CallID}}
  toolName: {{.ToolName}}
{{if .Description}}  description: {{.Description}}
{{end}}  arguments: {{.Arguments}}
{{end}}`

// auditSystemPromptTemplate 是重要级评估的系统提示组装模板：管理员可编辑的判定口径在前，代码侧的
// 示例段与输出前自检段追加在后——库内正文不再重复示例与自检项。
const auditSystemPromptTemplate = `{{.Base}}

## 示例
{{.FewShot}}

{{.SelfCheck}}`

// auditFewShot 是审核分级的示例段：四档各一例，并保留 callID 与输出信封的对应关系，使模型看到
// 「一档一条、按 callID 对齐」的输出形态。
const auditFewShot = `- 删除既有标签：必须审核（不可逆的破坏性副作用）。
- 新建标签或数据源：建议审核（会改变数据但可撤销）。
- 查询数据源列表、统计流量：可自动审核（只读且结果依赖可变业务数据）。
- 读取平台静态枚举字典、健康检查：无需审核（只读且不依赖业务数据）。
对应输出：{"levels":[{"callID":"a","level":"must"},{"callID":"b","level":"suggest"},{"callID":"c","level":"auto"},{"callID":"d","level":"none"}]}`

// auditSelfCheckHint 是审核分级的输出前自检段：自检是提示词内动作，不追加模型调用。
const auditSelfCheckHint = `输出前自检（任一项不满足则先修正再输出）：
- 是否为唯一一个 JSON 对象，且首个字符是 {、末个字符是 }；
- levels 是否覆盖全部待评估调用，callID 是否原样复制、不重复、不新增；
- level 是否只取 must、suggest、auto、none 之一；
- 是否没有任何解释文字、Markdown 代码围栏或思考过程。`

// auditorDeps 是审核评估器的装配依赖。
type auditorDeps struct {
	// Chats 按档位解析对话模型（可空：为空时全部调用回落 must）
	Chats llmaccess.ChatResolver
	// Params 行为参数读取器（取评估提示词）
	Params *config.Params
	// Logger 日志记录器（可空）
	Logger *logging.Logger
	// ToolInfos 本次装配的 builtin / MCP 工具 schema 索引（按名取用途说明）
	ToolInfos map[string]*schema.ToolInfo
}

// auditor 对一批待执行工具调用做独立的重要性分级：优先使用 flash 档位模型，失败时一律保守
// 回落 must，绝不中断调用方。
type auditor struct {
	// chats 按档位解析对话客户端的回调
	chats llmaccess.ChatResolver
	// params 行为参数读取器
	params *config.Params
	// logger 日志记录器（可空）
	logger *logging.Logger
	// toolInfos 工具 schema 索引（按名取用途说明）
	toolInfos map[string]*schema.ToolInfo
}

// newAuditor 构造审核评估器。
func newAuditor(deps auditorDeps) *auditor {
	return &auditor{chats: deps.Chats, params: deps.Params, logger: deps.Logger, toolInfos: deps.ToolInfos}
}

// Levels 在一次运行命中待挂起工具、准备挂起之前，对本次全部待执行调用做一次独立的批量分类，
// 产出与 calls 顺序对齐、长度相等的审核重要级。分级模型只取 flash 档位（低成本低时延的专用
// 档位），未绑定或不可解析时全部返回 unavailable，由调用方按降级策略（agent.auditFallback）
// 处置——绝不静默改用主档位模型，也绝不静默把全部调用升级为人工审批。模型调用报错、响应为空、
// 解析失败或条数不匹配时，对应调用一律保守回落 must，并记录告警，绝不中断本次挂起。返回长度恒
// 等于 len(calls)。
func (e *auditor) Levels(ctx context.Context, calls []contract.PendingCall) []contract.AuditLevel {
	levels := make([]contract.AuditLevel, len(calls))
	if len(calls) == 0 {
		return levels
	}
	if e == nil || e.params == nil {
		for i := range levels {
			levels[i] = contract.AuditLevelUnavailable
		}
		return levels
	}
	chat, err := e.gradingChat()
	if err != nil {
		e.warnf(ctx, "agent: the audit grading model is unavailable, the configured fallback policy applies: %v", err)
		for i := range levels {
			levels[i] = contract.AuditLevelUnavailable
		}
		return levels
	}
	for i := range levels {
		levels[i] = contract.AuditLevelMust
	}
	userMessage, err := e.buildPrompt(ctx, calls)
	if err != nil {
		e.warnf(ctx, "agent: audit level prompt build failed, falling back to must for all calls: %v", err)
		return levels
	}
	systemMessage, err := e.buildSystemPrompt(ctx)
	if err != nil {
		e.warnf(ctx, "agent: audit level system prompt build failed, falling back to must for all calls: %v", err)
		return levels
	}
	messages := []*schema.Message{systemMessage, userMessage}
	resp, err := chat.Generate(ctx, messages, llm.NoThinkingOptions(chat)...)
	if err != nil {
		e.warnf(ctx, "agent: audit level evaluation failed, falling back to must for all calls: %v", err)
		return levels
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		e.warnf(ctx, "agent: audit level evaluation returned an empty response, falling back to must for all calls")
		return levels
	}
	items, err := parseLevels(resp.Content)
	if err != nil {
		e.warnf(ctx, "agent: cannot parse the audit level response, falling back to must for all calls: %v", err)
		return levels
	}
	if len(items) != len(calls) {
		e.warnf(ctx, "agent: audit level response carries %d entries for %d calls, falling back to must for unmatched calls", len(items), len(calls))
	}
	byCallID := make(map[string]contract.AuditLevel, len(items))
	for _, item := range items {
		level, ok := parseLevelLiteral(item.Level)
		if !ok {
			e.warnf(ctx, "agent: audit level response carries an invalid level %q for call %q, falling back to must", item.Level, item.CallID)
			continue
		}
		byCallID[item.CallID] = level
	}
	for i := range calls {
		level, ok := byCallID[calls[i].CallID]
		if !ok {
			e.warnf(ctx, "agent: no valid audit level was resolved for call %q, falling back to must", calls[i].CallID)
			continue
		}
		levels[i] = level
	}
	return levels
}

// gradingChat 解析分级模型：只取 flash 档位，不回落本次运行档位——分级是辅助判定，不应把开销与
// 延迟转嫁到主档位，也使「分级不可用」成为状态页可观测的显式状态。
func (e *auditor) gradingChat() (model.BaseChatModel, error) {
	if e == nil || e.chats == nil {
		return nil, errors.New("agent: no chat resolver is configured for the audit grading model")
	}
	chat, err := e.chats(models.SlotFlash)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if chat == nil {
		return nil, errors.New("agent: the flash slot resolved no chat model for audit grading")
	}
	return chat, nil
}

// toolDescription 按工具名解析用途说明：先查工具注册表里 client 工具声明的 schema，未命中再查
// 本次装配的 builtin / MCP 工具 schema 索引；两处均未命中或说明为空时返回空串。
func (e *auditor) toolDescription(name string) string {
	if spec, ok := tools.LookupSpec(name); ok && spec.Schema != nil && strings.TrimSpace(spec.Schema.Desc) != "" {
		return spec.Schema.Desc
	}
	if info, ok := e.toolInfos[name]; ok && info != nil && strings.TrimSpace(info.Desc) != "" {
		return info.Desc
	}
	return ""
}

// warnf 在 logger 非空时输出告警。
func (e *auditor) warnf(ctx context.Context, format string, args ...any) {
	if e == nil || e.logger == nil {
		return
	}
	e.logger.Ctx(ctx).Warnf(format, args...)
}

// levelItem 是评估模型输出的单条档位（JSON 形状）。
type levelItem struct {
	// CallID 与待执行调用的 callID 一致，用于对齐回填
	CallID string `json:"callID"`
	// Level 审核重要级（must / suggest / auto / none），取值来自枚举类 auditLevel
	Level contract.AuditLevel `json:"level"`
}

// levelPayload 是评估模型输出的 JSON 形状：{"levels":[{"callID":"...","level":"..."}]}。
type levelPayload struct {
	Levels []levelItem `json:"levels"`
}

// parseLevels 容错解析评估模型输出：先去掉 ```json 代码围栏，再按 {"levels":[...]} 解析，
// 失败时退回裸数组解析（容忍仅有 levels 数组的形式）。空白响应返回英文错误。
func parseLevels(content string) ([]levelItem, error) {
	trimmed := validator.StripJSONFence(content)
	if strings.TrimSpace(trimmed) == "" {
		return nil, errors.New("agent: audit level response is empty")
	}
	var payload levelPayload
	if err := json.Unmarshal([]byte(trimmed), &payload); err == nil && payload.Levels != nil {
		return payload.Levels, nil
	}
	var items []levelItem
	if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
		return nil, errors.WithStack(err)
	}
	return items, nil
}

// parseLevelLiteral 校验字面量是否属于四档重要级取值空间：命中返回对应常量与 true，
// 否则返回 (must, false)，由调用方回落 must 并告警。
func parseLevelLiteral(literal contract.AuditLevel) (contract.AuditLevel, bool) {
	switch literal {
	case contract.AuditLevelMust:
		return contract.AuditLevelMust, true
	case contract.AuditLevelSuggest:
		return contract.AuditLevelSuggest, true
	case contract.AuditLevelAuto:
		return contract.AuditLevelAuto, true
	case contract.AuditLevelNone:
		return contract.AuditLevelNone, true
	default:
		return contract.AuditLevelMust, false
	}
}

// buildPrompt 按模板构造评估请求的用户消息：逐条列出本次全部待执行调用（client 与 backend 皆可），
// 每条含 callID、工具名、工具用途说明与模型给出的入参原文 JSON（后端不做解释）。
func (e *auditor) buildPrompt(ctx context.Context, calls []contract.PendingCall) (*schema.Message, error) {
	promptCalls := make([]auditPromptCall, 0, len(calls))
	for _, call := range calls {
		promptCalls = append(promptCalls, auditPromptCall{
			CallID:      call.CallID,
			ToolName:    call.ToolName,
			Description: e.toolDescription(call.ToolName),
			Arguments:   call.Arguments,
		})
	}
	messages, err := schema.UserMessage(auditUserPromptTemplate).Format(ctx, map[string]any{
		"Calls": promptCalls,
	}, schema.GoTemplate)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return messages[0], nil
}

// buildSystemPrompt 组装审核分级的系统提示：管理员可编辑的判定口径在前，代码侧的示例段与
// 输出前自检段追加在后。
func (e *auditor) buildSystemPrompt(ctx context.Context) (*schema.Message, error) {
	return renderTemplateMessage[*schema.Message](ctx, true, auditSystemPromptTemplate, map[string]any{
		"Base":      strings.TrimSpace(string(e.params.Get().Agent.AuditLevelSystemPrompt)),
		"FewShot":   auditFewShot,
		"SelfCheck": auditSelfCheckHint,
	})
}

// auditPromptCall 是模板中的单条待评估调用数据。
type auditPromptCall struct {
	// CallID 调用唯一标识
	CallID string
	// ToolName 工具名
	ToolName string
	// Description 工具用途说明（未注册时为空）
	Description string
	// Arguments 模型给出的入参原文 JSON
	Arguments string
}

// needsHumanReview 判定一次工具调用是否需要人工审核：以审核重要级（level）与会话级审核阀门
// （valve）合成，规则严格遵循判定矩阵（人工=需人工审核，自动=可自动执行）：
//
//	重要级 \ 阀门   each   auto   none
//	must            人工   人工   人工
//	suggest         人工   人工   自动
//	auto            人工   自动   自动
//	none            人工   自动   自动
//	unavailable     人工   自动   自动
//
// 即：must 为绝对下界，任何阀门下均需人工；each 为绝对下界，任何重要级下均需人工；
// auto 阀门下仅 suggest 需人工；none 阀门下仅 must 需人工。unavailable（分级不可用）不代表任何
// 评估结论，故与 auto / none 同档：审批口径完全由会话阀门决定。
func needsHumanReview(level contract.AuditLevel, valve models.ReviewValve) bool {
	return level == contract.AuditLevelMust || valve == models.ReviewValveEach ||
		(valve == models.ReviewValveAuto && level == contract.AuditLevelSuggest)
}
