package turns

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/agent"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

type fakeChatModel struct {
	answer string
}

// Generate 返回固定回答。
func (f *fakeChatModel) Generate(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return &schema.Message{Role: schema.Assistant, Content: f.answer}, nil
}

// Stream 以单分片流返回固定回答。
func (f *fakeChatModel) Stream(_ context.Context, _ []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{{Role: schema.Assistant, Content: f.answer}}), nil
}

func TestChatTurnPersistsAndRenders(t *testing.T) {
	store, sess := newTestStore(t)
	params := aitest.Params(t, nil)
	rt, err := agent.New(context.Background(), agent.Deps{
		Models: agent.ModelSet{
			Chat:  map[models.Slot]model.BaseModel[*schema.Message]{models.SlotStandard: &fakeChatModel{answer: "integration answer"}},
			Kinds: map[models.Slot]llm.APIMode{models.SlotStandard: llm.APIModeChat},
		},
		Params:           params,
		Checkpoints:      agent.NewMemoryCheckPointStore(),
		SlotContextLimit: func(models.Slot) int { return 100000 },
	})
	if err != nil {
		t.Fatalf("build runtime: %v", err)
	}
	manager, err := New(context.Background(), Deps{
		Agents:      func() *agent.Executor { return rt },
		Sessions:    store,
		Params:      params,
		Checkpoints: rt.Checkpoints(),
	})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	if _, err := manager.Chat(context.Background(), ChatInput{
		SessionID:   sess.ID,
		UserUnionID: sess.UserUnionID,
		TenantName:  sess.TenantName,
		Query:       "hello",
	}); err != nil {
		t.Fatalf("chat: %v", err)
	}

	waitFor(t, 5*time.Second, func() bool {
		state, err := manager.State(context.Background(), sess.ID, sess.UserUnionID, sess.TenantName)
		if err != nil {
			return false
		}
		if state.Running {
			return false
		}
		rows, err := store.ListNativeMessages(context.Background(), sess.ID, sess.TenantName, sess.UserUnionID, 0)
		return err == nil && len(rows) >= 2
	})

	rows, err := store.ListNativeMessages(context.Background(), sess.ID, sess.TenantName, sess.UserUnionID, 0)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("messages = %d, want 2", len(rows))
	}
	assistantMsg, err := messaging.DecodeForModel[*schema.Message](rows[1].Payload.Value(), llm.APIModeChat)
	if err != nil {
		t.Fatalf("decode assistant: %v", err)
	}
	if messaging.AssistantText(assistantMsg) != "integration answer" {
		t.Fatalf("assistant text = %q", messaging.AssistantText(assistantMsg))
	}
	if rows[1].Phase != models.AgentRunPhaseDone {
		t.Fatalf("assistant phase = %q", rows[1].Phase)
	}

	rendered, err := manager.RenderAssistant(context.Background(), fullRender(sess))
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	found := false
	for _, item := range rendered.Replay {
		if item == nil || item.Type != contract.EventTypeSnapshotMessage {
			continue
		}
		snapshot := item.Payload.(contract.SnapshotMessagePayload).Message
		if snapshot.Role == "assistant" && strings.Contains(snapshot.Content, "integration answer") {
			found = true
		}
	}
	if !found {
		t.Fatalf("render does not contain the answer")
	}
}

// TestRestartConvergesIncrementalAssistantMessage 校验重启收敛语义：运行期以 running 增量落库的
// 助手消息，在重启前的状态推导里算作「上一次回合未收敛」（不是成功），重启时由启动收敛在持久层
// 改为 failed；历史快照保留中断前已生成的正文并呈现失败终态。
func TestRestartConvergesIncrementalAssistantMessage(t *testing.T) {
	ctx := context.Background()
	store, sess := newTestStore(t)
	manager, err := New(ctx, Deps{Sessions: store})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(ctx) })

	appendNative(t, store, nativeRow(sess, models.MessageRoleUser, messaging.NewUser[*schema.Message]("slow question")))
	partial := nativeRow(sess, models.MessageRoleAssistant, &schema.Message{Role: schema.Assistant, Content: "partial answer"})
	partial.Phase = models.AgentRunPhaseRunning
	assistantRow := appendNative(t, store, partial)

	// 残留 running 说明上一次回合没有收口：状态推导必须按未收敛处理，不能呈现为「上次成功」。
	state, err := manager.State(ctx, sess.ID, sess.UserUnionID, sess.TenantName)
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if !state.Unconverged || state.LastAssistantPhase != models.AgentRunPhaseRunning {
		t.Fatalf("state = %+v, want unconverged with running phase", state)
	}

	// 重启：新管理器的启动收敛把残留 running 改为 failed。
	restarted, err := New(ctx, Deps{Sessions: store})
	if err != nil {
		t.Fatalf("restart manager: %v", err)
	}
	t.Cleanup(func() { restarted.Shutdown(ctx) })
	rows, err := store.ListNativeMessages(ctx, sess.ID, sess.TenantName, sess.UserUnionID, 0)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	last := rows[len(rows)-1]
	if last.ID != assistantRow.ID || last.Phase != models.AgentRunPhaseFailed {
		t.Fatalf("converged row = (id=%d, phase=%q), want (id=%d, phase=%q)", last.ID, last.Phase, assistantRow.ID, models.AgentRunPhaseFailed)
	}
	state, err = restarted.State(ctx, sess.ID, sess.UserUnionID, sess.TenantName)
	if err != nil {
		t.Fatalf("state after restart: %v", err)
	}
	if state.Running || state.LastAssistantPhase != models.AgentRunPhaseFailed {
		t.Fatalf("state after restart = %+v, want a failed finished turn", state)
	}

	// 历史快照：恢复已生成的正文，终态为 failed（界面据此展示「上一次回答已中断」）。
	rendered, err := restarted.RenderAssistant(ctx, fullRender(sess))
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	found := false
	for _, item := range rendered.Replay {
		if item == nil || item.Type != contract.EventTypeSnapshotMessage {
			continue
		}
		snapshot := item.Payload.(contract.SnapshotMessagePayload).Message
		if snapshot.ID != assistantRow.ID {
			continue
		}
		found = true
		if snapshot.Phase != models.AgentRunPhaseFailed || !strings.Contains(snapshot.Content, "partial answer") {
			t.Fatalf("snapshot = (phase=%q, content=%q), want failed with the partial content", snapshot.Phase, snapshot.Content)
		}
	}
	if !found {
		t.Fatalf("render does not contain the interrupted assistant message")
	}
}

// scriptedToolModel 先调用一个危险的后端工具，然后在工具结果出现后
// 给出回答。
type scriptedToolModel struct {
	mu sync.Mutex
}

func (f *scriptedToolModel) next(msgs []*schema.Message) *schema.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(msgs) > 0 && msgs[len(msgs)-1].Role == schema.Tool {
		return &schema.Message{Role: schema.Assistant, Content: "approved and done"}
	}
	idx := 0
	return &schema.Message{
		Role: schema.Assistant,
		ToolCalls: []schema.ToolCall{{
			ID:       "call_1",
			Index:    &idx,
			Function: schema.FunctionCall{Name: "danger", Arguments: `{}`},
		}},
	}
}

// Generate 按脚本返回工具调用或最终回答。
func (f *scriptedToolModel) Generate(_ context.Context, msgs []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	return f.next(msgs), nil
}

// Stream 以单分片流返回脚本结果。
func (f *scriptedToolModel) Stream(_ context.Context, msgs []*schema.Message, _ ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return schema.StreamReaderFromArray([]*schema.Message{f.next(msgs)}), nil
}

type dangerTool struct{}

// Info 返回工具描述。
func (dangerTool) Info(_ context.Context) (*schema.ToolInfo, error) {
	return &schema.ToolInfo{Name: "danger", Desc: "a dangerous backend operation"}, nil
}

// InvokableRun 执行危险工具并返回固定结果。
func (dangerTool) InvokableRun(_ context.Context, _ string, _ ...tool.Option) (string, error) {
	return "danger executed", nil
}

func TestApprovalInterruptAndResume(t *testing.T) {
	store, sess := newTestStore(t)
	params := aitest.Params(t, nil)
	rt, err := agent.New(context.Background(), agent.Deps{
		Models: agent.ModelSet{
			Chat:  map[models.Slot]model.BaseModel[*schema.Message]{models.SlotStandard: &scriptedToolModel{}},
			Kinds: map[models.Slot]llm.APIMode{models.SlotStandard: llm.APIModeChat},
		},
		Params:           params,
		Tools:            []tool.BaseTool{dangerTool{}},
		ToolInfos:        []*schema.ToolInfo{{Name: "danger", Desc: "a dangerous backend operation"}},
		Checkpoints:      agent.NewMemoryCheckPointStore(),
		SlotContextLimit: func(models.Slot) int { return 100000 },
	})
	if err != nil {
		t.Fatalf("build runtime: %v", err)
	}
	manager, err := New(context.Background(), Deps{
		Agents:      func() *agent.Executor { return rt },
		Sessions:    store,
		Params:      params,
		Checkpoints: rt.Checkpoints(),
	})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	if _, err := manager.Chat(context.Background(), ChatInput{
		SessionID:   sess.ID,
		UserUnionID: sess.UserUnionID,
		TenantName:  sess.TenantName,
		Query:       "do the dangerous thing",
	}); err != nil {
		t.Fatalf("chat: %v", err)
	}

	var pending State
	waitFor(t, 5*time.Second, func() bool {
		state, err := manager.State(context.Background(), sess.ID, sess.UserUnionID, sess.TenantName)
		if err != nil || !state.Interrupted {
			return false
		}
		pending = state
		return true
	})

	interactions, err := store.ListInteractions(context.Background(), sess.ID, sess.UserUnionID)
	if err != nil || len(interactions) != 1 {
		t.Fatalf("interactions = %v, err = %v", interactions, err)
	}
	if interactions[0].Kind != models.InteractionKindApproval || interactions[0].Status != models.InteractionStatusPending {
		t.Fatalf("interaction = %+v", interactions[0])
	}

	if _, err := manager.Action(context.Background(), ActionInput{
		SessionID:   sess.ID,
		UserUnionID: sess.UserUnionID,
		TenantName:  sess.TenantName,
		Action: contract.ActionRequest{
			Action:      models.AgentActionApprovalDecide,
			InterruptID: pending.PendingInterruptIDs[0],
			Decisions:   []contract.ApprovalDecision{{CallID: "call_1", Approved: true}},
		},
	}); err != nil {
		t.Fatalf("action: %v", err)
	}

	waitFor(t, 5*time.Second, func() bool {
		state, err := manager.State(context.Background(), sess.ID, sess.UserUnionID, sess.TenantName)
		if err != nil {
			return false
		}
		if state.Running || state.Interrupted {
			return false
		}
		rows, err := store.ListNativeMessages(context.Background(), sess.ID, sess.TenantName, sess.UserUnionID, 0)
		if err != nil || len(rows) < 3 {
			return false
		}
		for _, row := range rows {
			if row.Payload == nil {
				continue
			}
			msg, err := messaging.DecodeForModel[*schema.Message](row.Payload.Value(), llm.APIModeChat)
			if err == nil && messaging.AssistantText(msg) == "approved and done" {
				return true
			}
		}
		return false
	})

	interactions, err = store.ListInteractions(context.Background(), sess.ID, sess.UserUnionID)
	if err != nil {
		t.Fatalf("list interactions: %v", err)
	}
	if len(interactions) != 1 || interactions[0].Status != models.InteractionStatusAnswered {
		t.Fatalf("interaction after resume = %+v", interactions[0])
	}

	// 收口后不允许残留 running：中间助手行必须已回落为 none，只有最后一条助手行承载终态。
	rows, err := store.ListNativeMessages(context.Background(), sess.ID, sess.TenantName, sess.UserUnionID, 0)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	for _, row := range rows {
		if row.Phase == models.AgentRunPhaseRunning {
			t.Fatalf("残留 running 消息行：id=%d role=%q", row.ID, row.Role)
		}
	}
}

func waitFor(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %s", timeout)
}
