// 本文件是 turns 的集成测试脚手架：把上下文预算用例所需的可注入项（档位容量、对话模型真实用量、
// 摘要模型用量、记忆服务）收敛为同一个装配入口，并提供按消息播种真实用量与估算标记的会话夹具，
// 使后续预算规划、固定开销校准与运行期降级的用例不必各自重复拼装 agent 与 manager。

package turns

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/agent"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/memory"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// usageTurn 是一次对话模型调用应上报的真实用量。
type usageTurn struct {
	// PromptTokens 是本次调用的输入 token 数。
	PromptTokens int
	// CompletionTokens 是本次调用的输出 token 数。
	CompletionTokens int
}

// harnessOptions 是集成装配的可注入项；零值即一套最小可用装配（单档位、无工具、无记忆服务）。
type harnessOptions struct {
	// Params 覆盖 aitest.Params 的出厂参数。
	Params map[string]string
	// SlotLimit 是档位上下文容量（token）；非正数时不注入容量回调，压缩判定不生效。
	SlotLimit int
	// Answer 是替身对话模型的回答文本。
	Answer string
	// Chat 覆盖替身对话模型；非 nil 时忽略 Answer 与 Usage（供需要按调用次数脚本化回答或记录入参的用例）。
	Chat model.BaseModel[*schema.Message]
	// Usage 是替身对话模型逐次调用上报的真实用量；用尽后沿用末项，空表表示不携带用量。
	Usage []usageTurn
	// SummaryAnswer 是摘要（flash 档位）模型返回的文本；与 SummaryUsage 任一非空即装配记忆服务。
	SummaryAnswer string
	// SummaryUsage 是摘要模型每次调用上报的真实用量；nil 表示摘要不携带用量。
	SummaryUsage *schema.TokenUsage
	// Memory 覆盖记忆服务；非 nil 时忽略 SummaryAnswer / SummaryUsage。
	Memory agent.MemoryService
	// Tools 与 ToolInfos 为档位挂载的工具及其 schema。
	Tools     []tool.BaseTool
	ToolInfos []*schema.ToolInfo
}

// harness 是一套可注入的 turns 集成装配与已创建的会话。
type harness struct {
	// t 是所属用例。
	t *testing.T
	// Store 是会话存储。
	Store *session.Store
	// Session 是新建的空会话。
	Session *modelsai.AgentSession
	// Params 是生效的行为参数。
	Params *config.Params
	// Runtime 是构建好的 agent 运行时。
	Runtime *agent.Executor
	// Manager 是会话轮次管理器。
	Manager *Manager
	// Memory 是装配的记忆服务（未装配时为 nil）。
	Memory agent.MemoryService
	// chat 是按 Usage 上报用量的替身对话模型。
	chat *usageChatModel
}

// newHarness 构建一套 turns 集成装配：档位容量、对话模型真实用量、摘要模型用量与记忆服务均可注入，
// 用例结束时自动关闭管理器。
func newHarness(t *testing.T, opts harnessOptions) *harness {
	t.Helper()
	store, sess := newTestStore(t)
	params := aitest.Params(t, opts.Params)
	ctx := context.Background()

	chat := &usageChatModel{answer: opts.Answer, usage: opts.Usage}
	var chatModel model.BaseModel[*schema.Message] = chat
	if opts.Chat != nil {
		chatModel = opts.Chat
	}
	summary := &usageChatModel{answer: opts.SummaryAnswer}
	if opts.SummaryUsage != nil {
		summary.usage = []usageTurn{{
			PromptTokens:     opts.SummaryUsage.PromptTokens,
			CompletionTokens: opts.SummaryUsage.CompletionTokens,
		}}
	}
	resolver := func(models.Slot) (model.BaseChatModel, error) { return summary, nil }

	memoryService := opts.Memory
	if memoryService == nil && (opts.SummaryAnswer != "" || opts.SummaryUsage != nil) {
		memoryStore, err := memory.NewStore(store.DB(), aitest.StubEmbedder{}, params, nil)
		if err != nil {
			t.Fatalf("new memory store: %v", err)
		}
		service, err := memory.NewService(memoryStore, store, resolver, params, nil)
		if err != nil {
			t.Fatalf("new memory service: %v", err)
		}
		memoryService = service
	}

	deps := agent.Deps{
		Models: agent.ModelSet{
			Chat: map[models.Slot]model.BaseModel[*schema.Message]{
				models.SlotStandard: chatModel,
			},
			Kinds: map[models.Slot]llm.APIMode{models.SlotStandard: llm.APIModeChat},
		},
		Params:       params,
		Memory:       memoryService,
		Tools:        opts.Tools,
		ToolInfos:    opts.ToolInfos,
		ChatResolver: resolver,
		Checkpoints:  agent.NewMemoryCheckPointStore(),
	}
	if opts.SlotLimit > 0 {
		deps.SlotContextLimit = func(models.Slot) int { return opts.SlotLimit }
	}
	runtime, err := agent.New(ctx, deps)
	if err != nil {
		t.Fatalf("build runtime: %v", err)
	}
	manager, err := New(ctx, Deps{
		Agents:      func() *agent.Executor { return runtime },
		Sessions:    store,
		Params:      params,
		Memory:      memoryService,
		Checkpoints: runtime.Checkpoints(),
	})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	return &harness{
		t:       t,
		Store:   store,
		Session: sess,
		Params:  params,
		Runtime: runtime,
		Manager: manager,
		Memory:  memoryService,
		chat:    chat,
	}
}

// runChat 发起一次对话并等待回合收敛。
func (h *harness) runChat(query string) {
	h.t.Helper()
	if _, err := h.Manager.Chat(context.Background(), ChatInput{
		SessionID:   h.Session.ID,
		UserUnionID: h.Session.UserUnionID,
		TenantName:  h.Session.TenantName,
		Query:       query,
	}); err != nil {
		h.t.Fatalf("chat: %v", err)
	}
	waitFor(h.t, 5*time.Second, func() bool {
		state, err := h.Manager.State(context.Background(), h.Session.ID, h.Session.UserUnionID, h.Session.TenantName)
		return err == nil && !state.Running && !state.Interrupted
	})
}

// fullRender 构造全量历史回放输入（PageSize=0）：历史重建用例关注快照内容本身，不分页。
func fullRender(sess *modelsai.AgentSession) RenderInput {
	return RenderInput{Session: sess, PageSize: 0}
}

// messages 返回会话全部原生消息（按 seq 升序）。
func (h *harness) messages() []*modelsai.AgentMessage {
	h.t.Helper()
	rows, err := h.Store.ListNativeMessages(context.Background(), h.Session.ID, h.Session.TenantName, h.Session.UserUnionID, 0)
	if err != nil {
		h.t.Fatalf("list messages: %v", err)
	}
	return rows
}

// seedUserMessage 追加一条用户提问。
func (h *harness) seedUserMessage(content string) *modelsai.AgentMessage {
	h.t.Helper()
	return h.seedMessage(models.MessageRoleUser, messaging.NewUser[*schema.Message](content), 0)
}

// seedAssistantMessage 追加一条已完成回合的助手回答，promptTokens 非正数时不写真实用量
// （模拟供应商未返回用量）。
func (h *harness) seedAssistantMessage(content string, promptTokens int) *modelsai.AgentMessage {
	h.t.Helper()
	return h.seedMessage(models.MessageRoleAssistant, &schema.Message{Role: schema.Assistant, Content: content}, promptTokens)
}

// seedMessage 追加一条原生消息，并按需写入真实用量与 done 阶段，返回落库行。
func (h *harness) seedMessage(role models.MessageRole, msg any, promptTokens int) *modelsai.AgentMessage {
	h.t.Helper()
	row := nativeRow(h.Session, role, msg)
	if role == models.MessageRoleAssistant {
		row.Phase = models.AgentRunPhaseDone
		if promptTokens > 0 {
			row.PromptTokens = promptTokens
			row.CompletionTokens = promptTokens / 10
			row.TotalTokens = row.PromptTokens + row.CompletionTokens
		}
	}
	return appendNative(h.t, h.Store, row)
}

// seedCompaction 写入一条压缩检查点；estimated 为真时标记「压缩前占用是估算值」。
func (h *harness) seedCompaction(uptoSeq uint, tokensBefore int, estimated bool) {
	h.t.Helper()
	if err := h.Store.UpdateSummaryAndCheckpoint(context.Background(), h.Session, "seeded summary", uptoSeq, "auto",
		contract.CompactionMetrics{
			TokensBefore:          tokensBefore,
			TokensBeforeEstimated: estimated,
			FoldedCount:           int(uptoSeq),
		}); err != nil {
		h.t.Fatalf("seed compaction: %v", err)
	}
}

// reloadSession 重新加载会话，使夹具写入的摘要与游标对后续调用可见。
func (h *harness) reloadSession() *modelsai.AgentSession {
	h.t.Helper()
	sess, err := h.Store.GetSession(context.Background(), h.Session.ID, h.Session.TenantName, h.Session.UserUnionID)
	if err != nil {
		h.t.Fatalf("reload session: %v", err)
	}
	return sess
}

// contextTokens 返回会话上下文已测得的 token 总量。
func (h *harness) contextTokens() int {
	h.t.Helper()
	tokens, err := h.Store.ContextTokens(context.Background(), h.Session.ID, h.Session.TenantName, h.Session.UserUnionID)
	if err != nil {
		h.t.Fatalf("context tokens: %v", err)
	}
	return tokens
}

// chatCalls 返回替身对话模型被调用的次数。
func (h *harness) chatCalls() int {
	h.chat.mu.Lock()
	defer h.chat.mu.Unlock()
	return h.chat.calls
}

// usageChatModel 是按预设序列上报真实用量的对话模型替身：每次调用取出一个用量样本，用尽后沿用
// 末项；样本为空表时不携带用量（模拟供应商未返回用量）。
type usageChatModel struct {
	// mu 保护 calls。
	mu sync.Mutex
	// calls 记录已发生的调用次数。
	calls int
	// answer 是固定回答文本。
	answer string
	// usage 是逐次调用上报的用量序列。
	usage []usageTurn
}

// nextUsage 取出本次调用应上报的用量并推进计数；未配置样本时返回 nil。
func (m *usageChatModel) nextUsage() *schema.TokenUsage {
	m.mu.Lock()
	defer m.mu.Unlock()
	index := m.calls
	m.calls++
	if len(m.usage) == 0 {
		return nil
	}
	if index >= len(m.usage) {
		index = len(m.usage) - 1
	}
	sample := m.usage[index]
	return &schema.TokenUsage{
		PromptTokens:     sample.PromptTokens,
		CompletionTokens: sample.CompletionTokens,
		TotalTokens:      sample.PromptTokens + sample.CompletionTokens,
	}
}

// Generate 返回固定回答与本次用量。
func (m *usageChatModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return m.message(), nil
}

// Stream 以单分片流返回固定回答与本次用量。
func (m *usageChatModel) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{m.message()}), nil
}

// message 构造携带本次用量的单条回答。
func (m *usageChatModel) message() *schema.Message {
	msg := &schema.Message{Role: schema.Assistant, Content: m.answer}
	if usage := m.nextUsage(); usage != nil {
		msg.ResponseMeta = &schema.ResponseMeta{Usage: usage}
	}
	return msg
}

// TestHarnessInjectsCapacityAndRealUsage 校验脚手架的两项核心注入：档位容量进入运行时，且对话模型
// 上报的真实用量原样落到持久化的助手消息上（上下文预算用例据此构造「有真实测量」的场景）。
func TestHarnessInjectsCapacityAndRealUsage(t *testing.T) {
	h := newHarness(t, harnessOptions{
		SlotLimit: 4096,
		Answer:    "harness answer",
		Usage:     []usageTurn{{PromptTokens: 1000, CompletionTokens: 20}},
	})
	if got := h.Runtime.ContextLimit(models.SlotStandard); got != 4096 {
		t.Fatalf("档位容量 = %d, want 4096", got)
	}

	h.runChat("hello")

	rows := h.messages()
	if len(rows) != 2 {
		t.Fatalf("消息数 = %d, want 2", len(rows))
	}
	assistant := rows[1]
	if assistant.PromptTokens != 1000 || assistant.CompletionTokens != 20 || assistant.TotalTokens != 1020 {
		t.Fatalf("真实用量 = (%d, %d, %d), want (1000, 20, 1020)",
			assistant.PromptTokens, assistant.CompletionTokens, assistant.TotalTokens)
	}
	if assistant.Phase != models.AgentRunPhaseDone {
		t.Fatalf("助手阶段 = %q, want %q", assistant.Phase, models.AgentRunPhaseDone)
	}
	if got := h.contextTokens(); got != 1000 {
		t.Fatalf("上下文测量 = %d, want 1000", got)
	}
	if got := h.chatCalls(); got == 0 {
		t.Fatalf("替身对话模型未被调用")
	}
	if limits := h.Runtime.BudgetLimits(models.SlotStandard); limits.Overhead <= 0 {
		t.Fatalf("固定开销校准未生效：overhead = %d", limits.Overhead)
	}
}

// TestHarnessSeedsUsageEstimatedCompactionAndSummaryUsage 校验会话夹具：按消息播种真实用量、播种
// 「压缩前占用是估算值」的检查点，以及摘要模型用量注入到压缩估值里。
func TestHarnessSeedsUsageEstimatedCompactionAndSummaryUsage(t *testing.T) {
	h := newHarness(t, harnessOptions{
		SlotLimit:     100000,
		SummaryAnswer: "概要",
		SummaryUsage:  &schema.TokenUsage{PromptTokens: 300, CompletionTokens: 12, TotalTokens: 312},
	})
	h.seedUserMessage("第一轮提问")
	h.seedAssistantMessage("第一轮回答", 800)
	h.seedUserMessage("第二轮提问")
	h.seedAssistantMessage("第二轮回答", 1200)

	if got := h.contextTokens(); got != 1200 {
		t.Fatalf("上下文测量 = %d, want 1200（取末次真实测量）", got)
	}
	h.seedCompaction(3, 900, true)

	compactions, err := h.Store.ListCompactions(context.Background(), h.Session.ID, h.Session.UserUnionID)
	if err != nil {
		t.Fatalf("list compactions: %v", err)
	}
	if len(compactions) != 1 {
		t.Fatalf("压缩检查点数 = %d, want 1", len(compactions))
	}
	if compactions[0].TokensBefore != 900 || !compactions[0].TokensBeforeEstimated {
		t.Fatalf("检查点 = (%d, estimated=%v), want (900, true)",
			compactions[0].TokensBefore, compactions[0].TokensBeforeEstimated)
	}

	sess := h.reloadSession()
	evicted, err := h.Store.ListMessagesAfter(context.Background(), sess.ID, sess.TenantName, sess.UserUnionID, 0)
	if err != nil {
		t.Fatalf("list evicted: %v", err)
	}
	result, err := h.Memory.CompactStream(context.Background(), sess, evicted, "auto",
		contract.CompactionMetrics{TokensBefore: 2000, FoldedCount: len(evicted)}, nil)
	if err != nil {
		t.Fatalf("compact: %v", err)
	}
	if result.Summary != "概要" {
		t.Fatalf("摘要 = %q, want %q（摘要模型回答）", result.Summary, "概要")
	}
	if result.TokensAfter <= 0 {
		t.Fatalf("压缩后估算 = %d, want 正值（摘要模型用量已注入）", result.TokensAfter)
	}
}
