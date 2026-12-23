package turns

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// appendNative 追加一条原生消息并返回落库行。
func appendNative(t *testing.T, store *session.Store, row *modelsai.AgentMessage) *modelsai.AgentMessage {
	t.Helper()
	out, err := store.AppendNativeMessage(context.Background(), row)
	if err != nil {
		t.Fatalf("append native message: %v", err)
	}
	return out
}

// nativeRow 构造一条原生消息行。
func nativeRow(sess *modelsai.AgentSession, role models.MessageRole, msg any) *modelsai.AgentMessage {
	payload, _ := json.Marshal(msg)
	return &modelsai.AgentMessage{
		SessionID:   sess.ID,
		TenantName:  sess.TenantName,
		UserUnionID: sess.UserUnionID,
		Role:        role,
		MessageKind: llm.APIModeChat,
		Payload:     serializer.NewCrypto(payload),
	}
}

func TestRenderAssistantSnapshots(t *testing.T) {
	store, sess := newTestStore(t)
	ctx := context.Background()

	userRow := nativeRow(sess, models.MessageRoleUser, messaging.NewUser[*schema.Message]("what is zhongkui"))
	skillID := uint(7)
	userRow.SkillID = &skillID
	userRow.SkillName = "periodic_report_cocreate"
	appendNative(t, store, userRow)

	answer := &schema.Message{Role: schema.Assistant, ReasoningContent: "think", Content: "hello answer"}
	answerRow := appendNative(t, store, nativeRow(sess, models.MessageRoleAssistant, answer))
	answerRow.PromptTokens = 10
	answerRow.CompletionTokens = 5
	answerRow.TotalTokens = 15
	answerRow.ElapsedMs = 120
	answerRow.Phase = models.AgentRunPhaseDone
	citationsJSON, _ := json.Marshal([]retrieval.RetrievalResult{{DocumentID: "doc-1", Title: "Doc", TenantName: "default"}})
	answerRow.CitationsJSON = serializer.NewCrypto(citationsJSON)
	if err := store.UpdateNativeMessage(ctx, answerRow); err != nil {
		t.Fatalf("update answer usage: %v", err)
	}
	if err := store.UpdateSummaryAndCheckpoint(ctx, sess, "summary", uint(answerRow.Seq), "rolling", contract.CompactionMetrics{
		TokensBefore: 100,
		FoldedCount:  2,
		TokensAfter:  50,
	}); err != nil {
		t.Fatalf("save compaction: %v", err)
	}

	idx := 0
	toolCall := &schema.Message{
		Role: schema.Assistant,
		ToolCalls: []schema.ToolCall{{
			ID:       "call_1",
			Index:    &idx,
			Function: schema.FunctionCall{Name: "danger", Arguments: `{}`},
		}},
	}
	callRow := appendNative(t, store, nativeRow(sess, models.MessageRoleAssistant, toolCall))
	resultRow := appendNative(t, store, nativeRow(sess, models.MessageRole("tool"), &schema.Message{
		Role:       schema.Tool,
		ToolCallID: "call_1",
		ToolName:   "danger",
		Content:    "danger executed",
	}))

	approvalPayload, _ := json.Marshal(contract.ApprovalPayload{
		Calls:     []contract.PendingCall{{CallID: "call_1", ToolName: "danger", InterruptID: "root-1", ApprovalRequired: true}},
		Decisions: []contract.ApprovalDecision{{CallID: "call_1", Approved: true, Result: "ok"}},
	})
	if _, err := store.AppendInteraction(ctx, &modelsai.AgentInteraction{
		SessionID: sess.ID, TenantName: sess.TenantName, UserUnionID: sess.UserUnionID,
		MessageID: callRow.ID, Kind: models.InteractionKindApproval,
		Status: models.InteractionStatusAnswered, Payload: serializer.NewCrypto(approvalPayload),
	}); err != nil {
		t.Fatalf("append approval: %v", err)
	}

	questionnairePayload, _ := json.Marshal(contract.QuestionnairePayload{
		Questions:    []contract.QuestionnaireQuestion{{ID: "q1", Question: "Which one?"}},
		Awaiting:     true,
		InterruptIDs: []string{"root-q"},
	})
	if _, err := store.AppendInteraction(ctx, &modelsai.AgentInteraction{
		SessionID: sess.ID, TenantName: sess.TenantName, UserUnionID: sess.UserUnionID,
		MessageID: resultRow.ID, Kind: models.InteractionKindQuestionnaire,
		Status: models.InteractionStatusPending, Payload: serializer.NewCrypto(questionnairePayload),
	}); err != nil {
		t.Fatalf("append questionnaire: %v", err)
	}
	pending, _ := json.Marshal([]contract.PendingCall{{
		CallID:      "ask_1",
		ToolName:    contract.AskUserToolName,
		InterruptID: "root-q",
		ExecOwner:   contract.ToolExecOwnerClient,
	}})
	if err := store.SaveAgentRun(ctx, &modelsai.AgentRun{
		TenantName: sess.TenantName, UserUnionID: sess.UserUnionID, SessionID: sess.ID,
		Status: models.AgentRunStatusPending, Slot: models.SlotStandard,
		PendingCallsJSON: serializer.NewCrypto(pending),
		CheckpointID:     "cp-1",
		AnchorMessageID:  resultRow.ID,
	}); err != nil {
		t.Fatalf("save run: %v", err)
	}

	manager, err := New(ctx, Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	stream, err := manager.RenderAssistant(ctx, fullRender(sess))
	if err != nil {
		t.Fatalf("render assistant: %v", err)
	}
	events := make([]contract.Event, 0, len(stream.Replay))
	for _, item := range stream.Replay {
		if item != nil {
			events = append(events, *item)
		}
	}
	if len(events) != 4 {
		t.Fatalf("事件数 = %d, types = %v", len(events), eventTypes(events))
	}
	if events[0].Type != contract.EventTypeSnapshotBegin || events[len(events)-1].Type != contract.EventTypeSnapshotEnd {
		t.Fatalf("快照边界 = %v", eventTypes(events))
	}

	var messages []contract.MessageSnapshot
	for _, event := range events {
		if event.Type != contract.EventTypeSnapshotMessage {
			continue
		}
		messages = append(messages, event.Payload.(contract.SnapshotMessagePayload).Message)
	}
	if len(messages) != 2 {
		t.Fatalf("消息数 = %d", len(messages))
	}
	user, answerSnapshot := messages[0], messages[1]
	if user.Role != "user" || user.UserMessageIndex != 1 || user.Content != "what is zhongkui" {
		t.Fatalf("用户消息 = %+v", user)
	}
	if user.SkillID != 7 || user.SkillName != "periodic_report_cocreate" {
		t.Fatalf("用户消息技能 = (%d, %q)", user.SkillID, user.SkillName)
	}
	if answerSnapshot.Role != "assistant" {
		t.Fatalf("助手消息 = %+v", answerSnapshot)
	}
	if answerSnapshot.ID != resultRow.ID {
		t.Fatalf("助手消息 ID = %d, want %d", answerSnapshot.ID, resultRow.ID)
	}
	if answerSnapshot.PromptTokens != 10 || answerSnapshot.CompletionTokens != 5 || answerSnapshot.TotalTokens != 15 {
		t.Fatalf("用量 = %+v", answerSnapshot)
	}
	if answerSnapshot.Phase != models.AgentRunPhaseDone {
		t.Fatalf("phase = %q", answerSnapshot.Phase)
	}
	if answerSnapshot.Content != "hello answer" {
		t.Fatalf("content = %q", answerSnapshot.Content)
	}
	if len(answerSnapshot.Citations) != 1 || answerSnapshot.Citations[0].DocumentID != "doc-1" {
		t.Fatalf("citations = %+v", answerSnapshot.Citations)
	}
	if answerSnapshot.Compress == nil ||
		answerSnapshot.Compress.Phase != contract.CompressPhaseDone ||
		answerSnapshot.Compress.TokensBefore != 100 ||
		answerSnapshot.Compress.FoldedCount != 2 ||
		answerSnapshot.Compress.TokensAfter != 50 ||
		answerSnapshot.Compress.Summary != "summary" {
		t.Fatalf("compress = %+v", answerSnapshot.Compress)
	}

	kinds := make([]contract.BlockKind, 0, len(answerSnapshot.Blocks))
	for _, block := range answerSnapshot.Blocks {
		kinds = append(kinds, block.Kind)
		if block.Seq == 0 {
			t.Fatalf("块缺少 seq: %+v", block)
		}
	}
	want := []contract.BlockKind{
		contract.BlockKindReasoning,
		contract.BlockKindContent,
		contract.BlockKindToolCalls,
		contract.BlockKindApproval,
		contract.BlockKindQuestionnaire,
	}
	if len(kinds) != len(want) {
		t.Fatalf("块序列 = %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("第 %d 块 = %s, want %s", i, kinds[i], want[i])
		}
	}
	toolBlock := answerSnapshot.Blocks[2].Payload.(contract.ToolCallsBlockPayload)
	if len(toolBlock.Calls) != 1 || toolBlock.Calls[0].Status != contract.ToolCallStatusDone || toolBlock.Calls[0].Result != "danger executed" {
		t.Fatalf("tool_calls 块 = %+v", toolBlock)
	}
	approvalBlock := answerSnapshot.Blocks[3].Payload.(contract.ApprovalBlockPayload)
	if len(approvalBlock.Calls) != 1 || approvalBlock.Calls[0].Decision == nil || !*approvalBlock.Calls[0].Decision {
		t.Fatalf("approval 块 = %+v", approvalBlock)
	}
	questionnaireBlock := answerSnapshot.Blocks[4].Payload.(contract.QuestionnaireBlockPayload)
	if !questionnaireBlock.Awaiting || len(questionnaireBlock.Questions) != 1 {
		t.Fatalf("questionnaire 块 = %+v", questionnaireBlock)
	}
	if len(answerSnapshot.PendingCalls) != 1 || answerSnapshot.PendingCalls[0].CallID != "ask_1" ||
		answerSnapshot.PendingCalls[0].InterruptID != "root-q" {
		t.Fatalf("pendingCalls = %+v", answerSnapshot.PendingCalls)
	}

	// 快照事件不携带块创建标记（历史块是终态）。
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatalf("marshal events: %v", err)
	}
	if strings.Contains(string(raw), `"created"`) {
		t.Fatalf("快照不应携带 created: %s", raw)
	}
}

// TestRenderAssistantUsageUsesLastRun 验证挂起 + 续跑的多条助手行只保留续跑终态的用量，
// 避免历史 token 数比实时 turn.completed 翻倍。
func TestRenderAssistantUsageUsesLastRun(t *testing.T) {
	store, sess := newTestStore(t)
	ctx := context.Background()
	appendNative(t, store, nativeRow(sess, models.MessageRoleUser, messaging.NewUser[*schema.Message]("query")))

	suspended := appendNative(t, store, nativeRow(sess, models.MessageRoleAssistant, &schema.Message{
		Role:    schema.Assistant,
		Content: "partial",
	}))
	suspended.PromptTokens = 20
	suspended.CompletionTokens = 5
	suspended.TotalTokens = 25
	suspended.Phase = models.AgentRunPhaseSuspended
	if err := store.UpdateNativeMessage(ctx, suspended); err != nil {
		t.Fatalf("update suspended usage: %v", err)
	}

	done := appendNative(t, store, nativeRow(sess, models.MessageRoleAssistant, &schema.Message{
		Role:    schema.Assistant,
		Content: "final",
	}))
	done.PromptTokens = 10
	done.CompletionTokens = 5
	done.TotalTokens = 15
	done.Phase = models.AgentRunPhaseDone
	if err := store.UpdateNativeMessage(ctx, done); err != nil {
		t.Fatalf("update done usage: %v", err)
	}

	manager, err := New(ctx, Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	stream, err := manager.RenderAssistant(ctx, fullRender(sess))
	if err != nil {
		t.Fatalf("render assistant: %v", err)
	}
	var assistantSnapshot contract.MessageSnapshot
	for _, item := range stream.Replay {
		if item == nil || item.Type != contract.EventTypeSnapshotMessage {
			continue
		}
		message := item.Payload.(contract.SnapshotMessagePayload).Message
		if message.Role == "assistant" {
			assistantSnapshot = message
		}
	}
	if assistantSnapshot.TotalTokens != 15 || assistantSnapshot.PromptTokens != 10 || assistantSnapshot.CompletionTokens != 5 {
		t.Fatalf("用量 = %+v，want 10/5/15（续跑终态）", assistantSnapshot)
	}
	if assistantSnapshot.ID != done.ID {
		t.Fatalf("消息 ID = %d, want %d", assistantSnapshot.ID, done.ID)
	}
	if assistantSnapshot.Content != "partial\n\nfinal" {
		t.Fatalf("content = %q", assistantSnapshot.Content)
	}
}

// TestBuildAssistantSnapshotsDropsInteractionsWithMissingAnchor 验证锚点消息已删除的交互不再回放：
// 回退截断后会话为空时，残留的「推荐的下一步」交互不得合成一条空助手回答。
func TestBuildAssistantSnapshotsDropsInteractionsWithMissingAnchor(t *testing.T) {
	interactions := []contract.Interaction{{
		MessageID: 404,
		Kind:      contract.InteractionNextSteps,
		Status:    contract.InteractionAnswered,
		Payload:   contract.NextStepsPayload{Steps: []contract.NextStep{{Title: "下一步", Text: "继续查询"}}},
	}}
	snapshots := buildAssistantSnapshots[*schema.Message](nil, interactions, nil, nil, 0, false)
	if len(snapshots) != 0 {
		t.Fatalf("快照数 = %d, want 0（锚点缺失的交互应跳过）", len(snapshots))
	}
}

func TestRenderAssistantAppendsActiveTurnEvents(t *testing.T) {
	store, sess := newTestStore(t)
	ctx := context.Background()
	appendNative(t, store, nativeRow(sess, models.MessageRoleUser, messaging.NewUser[*schema.Message]("hi")))

	manager, err := New(ctx, Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	live := newTurnStream(8, sess.ID, "run-live")
	live.Emit(func(e *Emitter) contract.Event {
		return e.BlockCreated(1, contract.BlockKindContent, contract.ContentBlockPayload{Text: "streaming"})
	})
	state := manager.stateFor(sess.ID)
	state.beginTurn(live, models.SlotStandard)

	stream, err := manager.RenderAssistant(ctx, fullRender(sess))
	if err != nil {
		t.Fatalf("render assistant: %v", err)
	}
	types := make([]contract.EventType, 0, len(stream.Replay))
	for _, item := range stream.Replay {
		if item != nil {
			types = append(types, item.Type)
		}
	}
	if len(types) < 4 || types[len(types)-1] != contract.EventTypeBlockCreated {
		t.Fatalf("事件序列 = %v", types)
	}
}

// snapshotMessages 取出历史快照流中的消息快照，供断言角色与阶段。
func snapshotMessages(t *testing.T, stream *Stream) []contract.MessageSnapshot {
	t.Helper()
	out := make([]contract.MessageSnapshot, 0, len(stream.Replay))
	for _, item := range stream.Replay {
		if item == nil || item.Type != contract.EventTypeSnapshotMessage {
			continue
		}
		out = append(out, item.Payload.(contract.SnapshotMessagePayload).Message)
	}
	return out
}

// TestRenderAssistantMarksUnconvergedTurnFailed 验证进程重启后的未收敛回合：末条是用户提问且本
// 进程无在途回合时，状态快照给出 Unconverged，历史快照在该提问之后补一条 failed 终态的助手快照，
// 界面据此显示「上一次回答已中断」而不必等用户再发一条新提问。
func TestRenderAssistantMarksUnconvergedTurnFailed(t *testing.T) {
	store, sess := newTestStore(t)
	ctx := context.Background()
	appendNative(t, store, nativeRow(sess, models.MessageRoleUser, messaging.NewUser[*schema.Message]("crashed turn")))

	manager, err := New(ctx, Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	state, err := manager.State(ctx, sess.ID, sess.UserUnionID, sess.TenantName)
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if !state.Unconverged || state.Running {
		t.Fatalf("state = %+v, want unconverged and not running", state)
	}

	stream, err := manager.RenderAssistant(ctx, fullRender(sess))
	if err != nil {
		t.Fatalf("render assistant: %v", err)
	}
	messages := snapshotMessages(t, stream)
	if len(messages) != 2 || messages[0].Role != "user" || messages[1].Role != "assistant" {
		t.Fatalf("快照角色序列 = %+v, want user → assistant（补中断终态）", messages)
	}
	if messages[1].Phase != models.AgentRunPhaseFailed || messages[1].ID != 0 {
		t.Fatalf("中断快照 = %+v, want phase=%q 且不携带消息 ID", messages[1], models.AgentRunPhaseFailed)
	}
}

// TestRenderAssistantMarksUnterminatedAssistantFailed 验证停在没有终局阶段的助手行（空 / running）
// 在历史回放中按失败终态展示，与进程重启前尚未收尾的回合一致。
func TestRenderAssistantMarksUnterminatedAssistantFailed(t *testing.T) {
	store, sess := newTestStore(t)
	ctx := context.Background()
	appendNative(t, store, nativeRow(sess, models.MessageRoleUser, messaging.NewUser[*schema.Message]("hi")))
	appendNative(t, store, nativeRow(sess, models.MessageRoleAssistant, &schema.Message{Role: schema.Assistant, Content: "partial answer"}))

	manager, err := New(ctx, Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	stream, err := manager.RenderAssistant(ctx, fullRender(sess))
	if err != nil {
		t.Fatalf("render assistant: %v", err)
	}
	messages := snapshotMessages(t, stream)
	if len(messages) != 2 || messages[1].Role != "assistant" {
		t.Fatalf("快照 = %+v, want user → assistant", messages)
	}
	if messages[1].Phase != models.AgentRunPhaseFailed {
		t.Fatalf("助手快照阶段 = %q, want %q", messages[1].Phase, models.AgentRunPhaseFailed)
	}
}

// TestBuildAssistantSnapshotsKeepsSuspendedAnchor 验证无原生载荷的挂起锚点只由兜底交互承载时，
// 不被当成未收敛回合补 failed 终态：等待审批 / 作答的会话不应显示「上一次回答已中断」。
func TestBuildAssistantSnapshotsKeepsSuspendedAnchor(t *testing.T) {
	userPayload, err := json.Marshal(messaging.NewUser[*schema.Message]("hi"))
	if err != nil {
		t.Fatalf("marshal user message: %v", err)
	}
	userRow := &modelsai.AgentMessage{
		Seq:         1,
		Role:        models.MessageRoleUser,
		MessageKind: llm.APIModeChat,
		Payload:     serializer.NewCrypto(userPayload),
	}
	userRow.ID = 1
	anchorRow := &modelsai.AgentMessage{
		Seq:         2,
		Role:        models.MessageRoleAssistant,
		MessageKind: llm.APIModeChat,
		Payload:     serializer.NewCrypto(nil),
		Phase:       models.AgentRunPhaseSuspended,
	}
	anchorRow.ID = 2
	stored := []*modelsai.AgentMessage{userRow, anchorRow}
	interactions := []contract.Interaction{{
		MessageID: anchorRow.ID,
		Kind:      contract.InteractionQuestionnaire,
		Status:    contract.InteractionPending,
		Payload: contract.QuestionnairePayload{
			Questions:    []contract.QuestionnaireQuestion{{ID: "q1", Question: "继续？"}},
			Awaiting:     true,
			InterruptIDs: []string{"int-1"},
		},
	}}
	snapshots := buildAssistantSnapshots[*schema.Message](stored, interactions, nil, nil, 0, false)
	if len(snapshots) != 2 || snapshots[1].Role != "assistant" {
		t.Fatalf("快照 = %+v, want user → assistant（挂起锚点由交互承载）", snapshots)
	}
	if snapshots[1].Phase == models.AgentRunPhaseFailed {
		t.Fatalf("挂起锚点阶段 = %q, 不应被标记为中断", snapshots[1].Phase)
	}
	found := false
	for _, block := range snapshots[1].Blocks {
		if block.Kind == contract.BlockKindQuestionnaire {
			found = true
		}
	}
	if !found {
		t.Fatalf("挂起快照缺少问卷块: %+v", snapshots[1].Blocks)
	}
}

// TestRenderAssistantSkipsInterruptedMarkerWhileRunning 验证末条提问仍由本进程在途回合生成时不补
// 中断快照：此时回合正在执行，历史区不能把它误标为上一次回答已中断。
func TestRenderAssistantSkipsInterruptedMarkerWhileRunning(t *testing.T) {
	store, sess := newTestStore(t)
	ctx := context.Background()
	appendNative(t, store, nativeRow(sess, models.MessageRoleUser, messaging.NewUser[*schema.Message]("streaming")))

	manager, err := New(ctx, Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	live := newTurnStream(8, sess.ID, "run-live")
	state := manager.stateFor(sess.ID)
	state.beginTurn(live, models.SlotStandard)
	t.Cleanup(func() {
		state.setRunning(false)
		live.Close()
	})

	stream, err := manager.RenderAssistant(ctx, fullRender(sess))
	if err != nil {
		t.Fatalf("render assistant: %v", err)
	}
	messages := snapshotMessages(t, stream)
	if len(messages) != 1 || messages[0].Role != "user" {
		t.Fatalf("快照 = %+v, want 仅用户提问（在途回合不补中断快照）", messages)
	}
}
