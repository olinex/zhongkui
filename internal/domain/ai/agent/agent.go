// Package agent 是 AI 助手的 eino 原生执行核心：按对话档位构建 ADK Agent 与 Runner，装配
// 审核/审批/工具/容错中间件与检查点，并承载工具调用审核分级。
//
// 使用的 eino 原生能力：
//
//   - adk.TypedChatModelAgent[M] / adk.TypedRunner[M]：ReAct 循环、工具执行、中断与基于
//     检查点的恢复；
//   - compose.ToolsNode：工具分发，含部分执行后的恢复语义（已完成的工具不会重跑）；
//   - tool.StatefulInterrupt / tool.GetInterruptContext：ask_user、api_invoke 与后端审批关卡；
//   - adk.TypedChatModelAgentMiddleware：审核批处理、审批、工具结果安全/截断与模型容错；
//   - schema / prompt 辅助函数：消息构造与提示词渲染；
//   - callbacks：token 与耗时指标。
//
// 保留在 eino 之外的业务行为：工具审核分级与 ReviewValve 策略（本包 audit*.go）、知识引用
// （knowledge 的 Collector）、长期记忆与滚动摘要/压缩（memory）、内联 next_steps 解析与 flash
// 模型兜底、提示词优化。会话驱动与实时事件投影不在本包：前者归 turns，后者是 UI 协议。
//
// 有意不使用 deep.NewTyped（它捆绑文件系统/shell/子 agent 工具与内置提示词，会与库内管理的
// 提示词与工具清单冲突），也不使用 adk/middlewares/summarization（摘要需落在
// agent_sessions / agent_session_compactions 并驱动 message.compress 事件）。
package agent

import (
	"context"
	"sort"
	"strings"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/compose"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/budget"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	"zhongkuisec.com/zhongkui/internal/domain/ai/skill"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// Executor 是 agent 的装配态：每个对话档位一个 ADK Agent + Runner，以及审核评估器、
// checkpoint 存储与行为参数。构造后整体只读，可被 turns 并发取用。
type Executor struct {
	// deps 装配依赖集合。
	deps Deps
	// params 行为参数读取器。
	params *config.Params
	// memory 长期记忆与上下文压缩服务。
	memory MemoryService
	// logger 日志器。
	logger *logging.Logger

	// evaluator 工具调用审核重要级评估器
	evaluator *auditor
	// overhead 「非消息固定开销」校准器（系统提示 / 工具 schema / 模板），按档位平滑
	overhead *promptOverhead
	// tools 本次装配的全部工具（builtin / MCP / client）
	tools []tool.BaseTool
	// toolInfos builtin / MCP 工具 schema 索引（审核评估按名取用途说明）
	toolInfos map[string]*schema.ToolInfo
	// toolRefs 工具来源引用索引（审核日志按名记录来源 / MCP 服务器 / 版本）
	toolRefs map[string]tools.Ref
	// toolBlacklist 工具级租户黑名单（工具名 → 被拉黑租户集合）：中间件按运行租户过滤 schema
	// 并拦截执行
	toolBlacklist tools.TenantBlacklist

	// maxToolRounds 工具调用轮数上限
	maxToolRounds int

	// kinds 各档位的消息表示
	kinds map[models.Slot]llm.APIMode
	// chatHandles chat 档位
	chatHandles map[models.Slot]*SlotHandle[*schema.Message]
	// agenticHandles responses 档位
	agenticHandles map[models.Slot]*SlotHandle[*schema.AgenticMessage]
}

// New 构造 agent Executor：校验依赖、为每个档位构建一个 TypedChatModelAgent 与 Runner。
func New(ctx context.Context, deps Deps) (*Executor, error) {
	if deps.Params == nil {
		return nil, errors.New("agent: nil params")
	}
	if len(deps.Models.Kinds) == 0 && len(deps.Models.Chat) == 0 && len(deps.Models.Agentic) == 0 {
		return nil, errors.New("agent: no model slots configured")
	}

	toolInfoIndex := make(map[string]*schema.ToolInfo, len(deps.ToolInfos))
	for _, info := range deps.ToolInfos {
		if info == nil {
			continue
		}
		toolInfoIndex[info.Name] = info
	}

	// client 工具的执行器与 schema 同源装配：执行器由工具注册表（tools.Specs）按名构建，
	// llm_tools 中该行停用后 schema 不再下发、执行器也不得挂载，避免模型在不可用工具上产生调用
	// 或在恢复现场中执行已停用工具。ClientTools 为 nil 表示未提供门控（嵌入式 / 测试装配），
	// 沿用全部挂载。
	mounted := append([]tool.BaseTool(nil), deps.Tools...)
	clientDeps := tools.Deps{Capabilities: deps.Capabilities, DecisionLookup: clientDecisionLookup}
	for _, spec := range tools.SpecsBySource(models.ToolSourceClient) {
		if !clientToolEnabled(deps.ClientTools, spec.Name) {
			continue
		}
		built, err := tools.Build(ctx, spec.Name, clientDeps)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		mounted = append(mounted, built)
	}

	settings := deps.Params.Get()
	rt := &Executor{
		deps:           deps,
		params:         deps.Params,
		memory:         deps.Memory,
		logger:         deps.Logger,
		tools:          mounted,
		toolInfos:      toolInfoIndex,
		toolRefs:       deps.ToolRefs,
		toolBlacklist:  deps.ToolBlacklist,
		maxToolRounds:  settings.Agent.MaxToolRounds,
		kinds:          map[models.Slot]llm.APIMode{},
		chatHandles:    map[models.Slot]*SlotHandle[*schema.Message]{},
		agenticHandles: map[models.Slot]*SlotHandle[*schema.AgenticMessage]{},
	}
	rt.evaluator = newAuditor(auditorDeps{
		Chats:     deps.ChatResolver,
		Params:    deps.Params,
		Logger:    deps.Logger,
		ToolInfos: toolInfoIndex,
	})
	rt.overhead = newPromptOverhead(staticOverheadTokens(settings, deps.ToolInfos))
	if rt.maxToolRounds <= 0 {
		rt.maxToolRounds = 1
	}

	for _, slot := range orderedSlots(deps.Models) {
		kind, ok := rt.resolveKind(slot)
		if !ok {
			continue
		}
		rt.kinds[slot] = kind
		switch kind {
		case llm.APIModeResponses:
			handle, err := rt.buildAgenticHandle(ctx, slot)
			if err != nil {
				return nil, errors.WithStack(err)
			}
			rt.agenticHandles[slot] = handle
		case llm.APIModeChat:
			handle, err := rt.buildChatHandle(ctx, slot)
			if err != nil {
				return nil, errors.WithStack(err)
			}
			rt.chatHandles[slot] = handle
		}
	}
	if len(rt.chatHandles)+len(rt.agenticHandles) == 0 {
		return nil, errors.New("agent: no chat model slots could be built")
	}
	return rt, nil
}

// clientToolEnabled 判断 client 工具执行器是否应挂载：未提供门控集合时按全部启用处理，
// 提供时只认集合中显式启用的工具。
func clientToolEnabled(enabled map[string]bool, name string) bool {
	if enabled == nil {
		return true
	}
	return enabled[name]
}

// orderedSlots 按固定档位顺序列出需要构建的槽位，并追加注册表中未在固定清单内的额外档位。
func orderedSlots(set ModelSet) []models.Slot {
	seen := make(map[models.Slot]bool, len(set.Kinds))
	var slots []models.Slot
	for _, slot := range models.AllSlots {
		if slot == models.SlotEmbedding {
			continue
		}
		if _, ok := set.Kinds[slot]; ok {
			slots = append(slots, slot)
			seen[slot] = true
			continue
		}
		if _, ok := set.Chat[slot]; ok {
			slots = append(slots, slot)
			seen[slot] = true
			continue
		}
		if _, ok := set.Agentic[slot]; ok {
			slots = append(slots, slot)
			seen[slot] = true
		}
	}
	var extra []models.Slot
	for slot := range set.Kinds {
		if !seen[slot] {
			extra = append(extra, slot)
		}
	}
	sort.Slice(extra, func(i, j int) bool { return extra[i] < extra[j] })
	return append(slots, extra...)
}

// resolveKind 返回档位的消息表示：优先取 ModelSet.Kinds，其次按已构建模型表推断。
func (r *Executor) resolveKind(slot models.Slot) (llm.APIMode, bool) {
	if kind, ok := r.deps.Models.Kinds[slot]; ok && kind != "" {
		return kind, true
	}
	if _, ok := r.deps.Models.Chat[slot]; ok {
		return llm.APIModeChat, true
	}
	if _, ok := r.deps.Models.Agentic[slot]; ok {
		return llm.APIModeResponses, true
	}
	return "", false
}

// buildChatHandle 构建一个 chat 档位。
func (r *Executor) buildChatHandle(ctx context.Context, slot models.Slot) (*SlotHandle[*schema.Message], error) {
	base := r.deps.Models.Chat[slot]
	if base == nil {
		return nil, errors.Newf("agent: chat slot %q has no model", slot)
	}
	agent, err := adk.NewTypedChatModelAgent(ctx, &adk.TypedChatModelAgentConfig[*schema.Message]{
		Name:          agentName(slot),
		Description:   "zhongkui AI assistant (" + string(slot) + ")",
		Model:         base,
		ToolsConfig:   r.toolsConfig(),
		GenModelInput: newGenModelInput[*schema.Message](r),
		MaxIterations: r.maxIterations(),
		Handlers:      newHandlers[*schema.Message](r, slot, false),
		ModelRetryConfig: &adk.TypedModelRetryConfig[*schema.Message]{
			MaxRetries:  modelRetryAttempts,
			IsRetryAble: func(_ context.Context, err error) bool { return isTransientModelError(err) },
		},
	})
	if err != nil {
		return nil, errors.Wrapf(err, "agent: build chat agent for slot %q", slot)
	}
	runner := adk.NewTypedRunner(adk.TypedRunnerConfig[*schema.Message]{
		Agent:           agent,
		EnableStreaming: true,
		CheckPointStore: r.deps.Checkpoints,
	})
	return &SlotHandle[*schema.Message]{
		Slot:    slot,
		Kind:    llm.APIModeChat,
		Agent:   agent,
		Runner:  runner,
		Options: r.modelOptionsFn(slot),
	}, nil
}

// buildAgenticHandle 构建一个 responses 档位。
func (r *Executor) buildAgenticHandle(ctx context.Context, slot models.Slot) (*SlotHandle[*schema.AgenticMessage], error) {
	base := r.deps.Models.Agentic[slot]
	if base == nil {
		return nil, errors.Newf("agent: responses slot %q has no model", slot)
	}
	agent, err := adk.NewTypedChatModelAgent(ctx, &adk.TypedChatModelAgentConfig[*schema.AgenticMessage]{
		Name:          agentName(slot),
		Description:   "zhongkui AI assistant (" + string(slot) + ")",
		Model:         base,
		ToolsConfig:   r.toolsConfig(),
		GenModelInput: newGenModelInput[*schema.AgenticMessage](r),
		MaxIterations: r.maxIterations(),
		Handlers:      newHandlers[*schema.AgenticMessage](r, slot, true),
	})
	if err != nil {
		return nil, errors.Wrapf(err, "agent: build responses agent for slot %q", slot)
	}
	runner := adk.NewTypedRunner(adk.TypedRunnerConfig[*schema.AgenticMessage]{
		Agent:           agent,
		EnableStreaming: true,
		CheckPointStore: r.deps.Checkpoints,
	})
	return &SlotHandle[*schema.AgenticMessage]{
		Slot:    slot,
		Kind:    llm.APIModeResponses,
		Agent:   agent,
		Runner:  runner,
		Options: r.modelOptionsFn(slot),
	}, nil
}

// toolsConfig 返回所有档位共享的工具配置（builtin / MCP + client 工具）。
func (r *Executor) toolsConfig() adk.ToolsConfig {
	return adk.ToolsConfig{
		ToolsNodeConfig: compose.ToolsNodeConfig{Tools: r.tools},
	}
}

// newHandlers 返回某个消息表示的中间件链：租户工具门禁 / 上下文降级 / 韧性 / 审核 / 工具结果
// 包装（注册顺序即外层到内层，租户门禁最先看到模型输入并拦在被拉黑工具的审批与执行之前，降级
// 最先看到完整入参）。agentic 模型没有原生 ModelRetryConfig，由韧性中间件承担瞬时重试；chat
// 由原生配置承担。Go 方法不支持类型参数，故以包级泛型函数接收 Executor 参数。
func newHandlers[M adk.MessageType](r *Executor, slot models.Slot, retry bool) []adk.TypedChatModelAgentMiddleware[M] {
	return []adk.TypedChatModelAgentMiddleware[M]{
		newTenantToolGateMiddleware[M](r.toolBlacklist),
		newContextGuardMiddleware[M](r, slot),
		newResilientMiddleware[M](r, slot, retry),
		newAuditMiddleware[M](r.evaluator, r.logger, r.toolRefs, r.params.Get().Agent.AuditFallback),
		newToolExecMiddleware[M](r.params.Get().Context.ToolResultTrimBytes, r.toolInfos),
	}
}

// adkIterationCeiling 是交给 ADK 的生成循环上界：ADK 的剩余轮数随检查点跨挂起累计，会把同一次
// 用户提问内的多轮人工审批也算进额度，导致「只有一轮对话、交互较多」时误触上限。实际工具轮数
// 由 RunOptions 在每次 run 段内单独计数（见 maxToolRounds），这里只保留一个足够大的硬上界。
const adkIterationCeiling = 1 << 20

// maxIterations 返回 ADK 的生成循环硬上界；真正的工具轮数约束由 RunOptions 施加。
func (r *Executor) maxIterations() int {
	return adkIterationCeiling
}

// RunOptions 返回一次 agent run 的工具轮数闸门：只统计本次 run 内已完成的工具轮，达到
// agent.maxToolRounds 后以 ErrExceedMaxIterations 中止。人工审批 / 问卷挂起时工具轮并未完成，
// 续跑会开启新的 run 段并重新计数，因此交互次数不会耗尽额度；纯自主循环仍受该上限约束。
func (r *Executor) RunOptions() []adk.AgentRunOption {
	limit := r.maxToolRounds
	if limit <= 0 {
		limit = 1
	}
	rounds := 0
	return []adk.AgentRunOption{adk.WithAfterToolCallsHook(func(context.Context) error {
		rounds++
		if rounds > limit {
			return adk.ErrExceedMaxIterations
		}
		return nil
	})}
}

// agentName 返回档位稳定的 Agent 名。
func agentName(slot models.Slot) string {
	return "zhongkui-ai-" + string(slot)
}

// Kind 返回档位的消息表示；未知档位返回 false。
func (r *Executor) Kind(slot models.Slot) (llm.APIMode, bool) {
	if r == nil {
		return "", false
	}
	kind, ok := r.kinds[slot]
	return kind, ok
}

// ChatHandle 返回 chat 档位的构建结果；该档位不是 chat 时返回 false。
func (r *Executor) ChatHandle(slot models.Slot) (*SlotHandle[*schema.Message], bool) {
	if r == nil {
		return nil, false
	}
	handle, ok := r.chatHandles[slot]
	return handle, ok
}

// AgenticHandle 返回 responses 档位的构建结果；该档位不是 responses 时返回 false。
func (r *Executor) AgenticHandle(slot models.Slot) (*SlotHandle[*schema.AgenticMessage], bool) {
	if r == nil {
		return nil, false
	}
	handle, ok := r.agenticHandles[slot]
	return handle, ok
}

// Checkpoints 返回 eino checkpoint 存储。
func (r *Executor) Checkpoints() adk.CheckPointStore {
	if r == nil {
		return nil
	}
	return r.deps.Checkpoints
}

// Params 返回行为参数读取器。
func (r *Executor) Params() *config.Params {
	if r == nil {
		return nil
	}
	return r.params
}

// Memory 返回长期记忆/压缩服务。
func (r *Executor) Memory() MemoryService {
	if r == nil {
		return nil
	}
	return r.memory
}

// Logger 返回日志记录器。
func (r *Executor) Logger() *logging.Logger {
	if r == nil {
		return nil
	}
	return r.logger
}

// ContextLimit 返回档位的上下文窗口容量；未注入容量回调时返回 0。
func (r *Executor) ContextLimit(slot models.Slot) int {
	if r == nil || r.deps.SlotContextLimit == nil {
		return 0
	}
	return r.deps.SlotContextLimit(slot)
}

// BudgetLimits 返回档位的上下文预算输入：容量、预算占比、输出与工具结果预留，以及按档位校准后的
// 非消息固定开销。turns 不再自行估算系统提示与工具 schema。
func (r *Executor) BudgetLimits(slot models.Slot) budget.Limits {
	if r == nil || r.params == nil {
		return budget.Limits{}
	}
	settings := r.params.Get()
	return budget.Limits{
		Capacity:      r.ContextLimit(slot),
		Ratio:         settings.Context.BudgetRatio,
		OutputReserve: settings.Context.OutputReserveTokens,
		ToolReserve:   settings.Context.ToolResultReserveTokens,
		Overhead:      r.overhead.estimate(slot),
	}
}

// BudgetLimitsFor 返回带本轮技能段预留的预算输入：技能正文的估算 token 计入固定开销，并以参数
// agent.skillReserveTokens 封顶——正文超限时先在组装处被截断，故技能段不会挤占历史预算。
func (r *Executor) BudgetLimitsFor(slot models.Slot, skillContent string) budget.Limits {
	limits := r.BudgetLimits(slot)
	content := strings.TrimSpace(skillContent)
	if content == "" {
		return limits
	}
	reserve := llm.EstimateTokens(content)
	if limit := r.params.Get().Agent.SkillReserveTokens; limit > 0 && reserve > limit {
		reserve = limit
	}
	limits.Overhead += reserve
	return limits
}

// skillLimits 返回技能正文的双阈值：rune 上限取参数 skill.maxContentRunes，估算 token 上限取
// agent.skillReserveTokens（同一取值同时作为预算中的技能段预留）。
func (r *Executor) skillLimits() skill.ContentLimits {
	settings := r.params.Get()
	return skill.ContentLimits{
		MaxRunes:  settings.Skill.MaxContentRunes,
		MaxTokens: settings.Agent.SkillReserveTokens,
	}
}

// truncateSkillContent 按双阈值截断本轮技能正文：发生截断时记录告警与指标，返回截断后的正文。
// 截断发生在送入模型之前，是本轮技能段占用的唯一收敛点。
func (r *Executor) truncateSkillContent(ctx context.Context, content string) string {
	truncated, wasTruncated := skill.TruncateContent(content, r.skillLimits())
	if !wasTruncated {
		return content
	}
	recordSkillTruncated(ctx)
	if r.logger != nil {
		r.logger.Ctx(ctx).Warnf("agent: the selected skill content was truncated to the configured limits (runes=%d, original runes=%d)",
			r.skillLimits().MaxRunes, len([]rune(content)))
	}
	return truncated
}

// ModelOptions 返回档位的每请求模型选项（思考开关 / extra body）。
func (r *Executor) ModelOptions(slot models.Slot, thinking llm.ThinkingMode) []model.Option {
	if r == nil || r.deps.Models.Options == nil {
		return nil
	}
	optionFn, ok := r.deps.Models.Options[slot]
	if !ok || optionFn == nil {
		return nil
	}
	return optionFn(thinking)
}

// modelOptionsFn 把 ModelOptions 收拢为 SlotHandle 需要的函数形态。
func (r *Executor) modelOptionsFn(slot models.Slot) func(thinking llm.ThinkingMode) []model.Option {
	return func(thinking llm.ThinkingMode) []model.Option {
		return r.ModelOptions(slot, thinking)
	}
}

// warnf 在 logger 非空时输出告警。
func (r *Executor) warnf(ctx context.Context, format string, args ...any) {
	if r == nil || r.logger == nil {
		return
	}
	r.logger.Ctx(ctx).Warnf(format, args...)
}

// CompressSession 执行一次流式上下文压缩：把 evicted 折叠进滚动摘要并落库，按需抽取长期记忆，
// 过程经 report 依次上报 compress_start / compress_delta / compress_done。失败仅告警（上报
// foldedCount=0 的 compress_done），不返回错误、不推进游标。reason 取 auto / manual。
// slot 为本次运行的有效档位，为空时依次回退到会话档位 session.TargetModel 与参数
// agent.defaultSlot，据此取该档位的上下文容量。
//
// agent 的 Deps 不持有会话存储，读不到压缩前占用，故本方法以 tokensBefore=0 记录度量；
// 需要真实占用时使用 CompressSessionWithMetrics。
func (r *Executor) CompressSession(ctx context.Context, session *modelsai.AgentSession, evicted []*modelsai.AgentMessage, reason string, slot models.Slot, report contract.CompressReporter) *contract.CompactResult {
	return r.CompressSessionWithMetrics(ctx, session, evicted, reason, slot,
		contract.CompactionMetrics{TokensBefore: 0, FoldedCount: len(evicted)}, report)
}

// CompressSessionWithMetrics 与 CompressSession 语义一致，但接受完整的压缩度量（含压缩前占用）。
func (r *Executor) CompressSessionWithMetrics(ctx context.Context, session *modelsai.AgentSession, evicted []*modelsai.AgentMessage, reason string, slot models.Slot, metrics contract.CompactionMetrics, report contract.CompressReporter) *contract.CompactResult {
	if session == nil || r.memory == nil {
		return nil
	}
	if slot == "" {
		slot = session.TargetModel
	}
	settings := r.params.Get()
	if slot == "" {
		slot = settings.Agent.DefaultSlot
	}
	limit := r.ContextLimit(slot)
	threshold := settings.Context.BudgetRatio
	if report != nil {
		if err := report(contract.CompressEvent{
			Type:      contract.CompressEventStart,
			Reason:    reason,
			Tokens:    metrics.TokensBefore,
			Limit:     limit,
			Threshold: threshold,
		}); err != nil {
			return nil
		}
	}
	if len(evicted) == 0 {
		if report != nil {
			if err := report(contract.CompressEvent{Type: contract.CompressEventDone, FoldedCount: 0}); err != nil {
				r.warnf(ctx, "agent: report compression done failed: %v", err)
			}
		}
		return &contract.CompactResult{Summary: string(session.Summary.Value())}
	}
	metrics.FoldedCount = len(evicted)
	result, err := r.memory.CompactStream(ctx, session, evicted, reason, metrics, func(delta string) error {
		if report == nil {
			return nil
		}
		return report(contract.CompressEvent{Type: contract.CompressEventDelta, Delta: delta})
	})
	if err != nil {
		r.warnf(ctx, "agent: session compression failed, keeping the previous summary: %v", err)
		if report != nil {
			if reportErr := report(contract.CompressEvent{Type: contract.CompressEventDone, FoldedCount: 0}); reportErr != nil {
				r.warnf(ctx, "agent: report compression failure done event failed: %v", reportErr)
			}
		}
		return nil
	}
	if report != nil {
		if err := report(contract.CompressEvent{
			Type:           contract.CompressEventDone,
			Reason:         reason,
			TokensBefore:   metrics.TokensBefore,
			TokensAfter:    result.TokensAfter,
			FoldedCount:    len(evicted),
			Summary:        result.Summary,
			SummaryUptoSeq: session.SummaryUptoSeq,
		}); err != nil {
			r.warnf(ctx, "agent: report compression done failed: %v", err)
		}
	}
	return result
}

// RecallMemories 实现全新运行使用的长期记忆召回语义。服务缺失、记忆
// 关闭或无会话时均返回 nil；检索失败会降级为 nil
// 并记录警告，绝不中断生成。
func (r *Executor) RecallMemories(ctx context.Context, req Request) []contract.MemoryHit {
	if r == nil || r.memory == nil || !r.params.Get().Memory.Enabled || req.SessionID == 0 {
		return nil
	}
	hits, err := r.memory.Recall(ctx, req.TenantName, req.AgentKind, req.SessionID, req.UserUnionID, req.Query)
	if err != nil {
		r.warnf(ctx, "agent: long-term memory retrieval failed, skipping the memory section: %v", err)
		return nil
	}
	return hits
}

// resolveFlashChat 经 resolver 解析 flash 档位的对话客户端：优先 flash，失败回退本次运行档位；
// 两者都失败返回英文错误。用于审核评估与推荐下一步等辅助模型调用。
func (r *Executor) resolveFlashChat(runSlot models.Slot) (model.BaseChatModel, error) {
	return llmaccess.FlashOrFallbackChat(r.deps.ChatResolver, runSlot)
}

// OptimizePrompt 使用 flash 槽位把用户查询改写为更清晰的
// 提示词。它是供提示词优化接口使用的单轮、无状态
// 辅助函数。
func (r *Executor) OptimizePrompt(ctx context.Context, query string) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("agent: empty prompt to optimize")
	}
	chat, err := r.resolveFlashChat(models.SlotFlash)
	if err != nil {
		return "", errors.WithStack(err)
	}
	resp, err := chat.Generate(ctx, []*schema.Message{
		schema.SystemMessage(string(r.params.Get().Agent.PromptOptimizeSystemPrompt)),
		schema.UserMessage(query),
	}, llm.NoThinkingOptions(chat)...)
	if err != nil {
		return "", errors.WithStack(err)
	}
	if resp == nil {
		return "", errors.New("agent: prompt optimization model returned no response")
	}
	out := strings.TrimSpace(resp.Content)
	if out == "" {
		return "", errors.New("agent: prompt optimization model returned an empty response")
	}
	return out, nil
}

// TrimMessagesByBytes 按字节预算从最旧开始丢弃整条消息，直到剩余消息的正文字节总数不超过
// maxBytes；至少保留最新一条（只丢整条消息，故不会切断多字节字符），maxBytes 非正数或
// 未超预算时原样返回。
func TrimMessagesByBytes(messages []*modelsai.AgentMessage, maxBytes int) []*modelsai.AgentMessage {
	if maxBytes <= 0 || len(messages) == 0 {
		return messages
	}
	total := 0
	for _, message := range messages {
		if message != nil {
			total += len(message.Content.Value())
		}
	}
	if total <= maxBytes {
		return messages
	}
	cut := 0
	for cut < len(messages)-1 && total > maxBytes {
		if messages[cut] != nil {
			total -= len(messages[cut].Content.Value())
		}
		cut++
	}
	return messages[cut:]
}
