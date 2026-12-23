package turns

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/agent"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// newScriptedApprovalFixture 装配一套「危险工具 → 审批挂起」的可续跑集成夹具，并发起一轮对话直到
// 会话进入等待审批：返回会话存储、已创建的会话、管理器与挂起状态，供补偿重开用例复用。
func newScriptedApprovalFixture(t *testing.T) (*session.Store, *modelsai.AgentSession, *Manager, State) {
	t.Helper()
	return newScriptedApprovalFixtureWith(t, nil)
}

// newScriptedApprovalFixtureWith 与 newScriptedApprovalFixture 相同，但允许注入自定义 checkpoint 存储
// （用例需要观测键的写入与删除）；checkpoints 为 nil 时使用进程内存储。
func newScriptedApprovalFixtureWith(t *testing.T, checkpoints adk.CheckPointStore) (*session.Store, *modelsai.AgentSession, *Manager, State) {
	t.Helper()
	store, sess := newTestStore(t)
	params := aitest.Params(t, nil)
	if checkpoints == nil {
		checkpoints = agent.NewMemoryCheckPointStore()
	}
	rt, err := agent.New(context.Background(), agent.Deps{
		Models: agent.ModelSet{
			Chat:  map[models.Slot]model.BaseModel[*schema.Message]{models.SlotStandard: &scriptedToolModel{}},
			Kinds: map[models.Slot]llm.APIMode{models.SlotStandard: llm.APIModeChat},
		},
		Params:           params,
		Tools:            []tool.BaseTool{dangerTool{}},
		ToolInfos:        []*schema.ToolInfo{{Name: "danger", Desc: "a dangerous backend operation"}},
		Checkpoints:      checkpoints,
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

	ctx := context.Background()
	if _, err := manager.Chat(ctx, ChatInput{
		SessionID:   sess.ID,
		UserUnionID: sess.UserUnionID,
		TenantName:  sess.TenantName,
		Query:       "do the dangerous thing",
	}); err != nil {
		t.Fatalf("chat: %v", err)
	}
	var pending State
	waitFor(t, 5*time.Second, func() bool {
		state, err := manager.State(ctx, sess.ID, sess.UserUnionID, sess.TenantName)
		if err != nil || !state.Interrupted {
			return false
		}
		pending = state
		return true
	})
	return store, sess, manager, pending
}

// pendingApproval 返回会话内唯一一条待处理审批交互。
func pendingApproval(t *testing.T, store *session.Store, sess *modelsai.AgentSession) *modelsai.AgentInteraction {
	t.Helper()
	interactions, err := store.ListInteractions(context.Background(), sess.ID, sess.UserUnionID)
	if err != nil {
		t.Fatalf("list interactions: %v", err)
	}
	if len(interactions) != 1 || interactions[0].Status != models.InteractionStatusPending {
		t.Fatalf("interactions = %+v, want one pending interaction", interactions)
	}
	return interactions[0]
}

// runsOfSession 返回会话内的全部运行现场（按 id 升序）。
func runsOfSession(t *testing.T, store *session.Store, sessionID uint) []modelsai.AgentRun {
	t.Helper()
	var rows []modelsai.AgentRun
	if err := store.DB().Where("session_id = ?", sessionID).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("list agent runs: %v", err)
	}
	return rows
}

// TestReopenConsumedRunCopiesCheckpoint 验证补偿重开现场：新行审计列指向被消费的来源行、复制档位 /
// 锚点 / 块水位线，图现场写入新键且字节与来源一致，原检查点键与来源行一律不被改写，已有 pending
// 现场时不重复建行。
func TestReopenConsumedRunCopiesCheckpoint(t *testing.T) {
	store, sess, manager, _ := newScriptedApprovalFixture(t)
	ctx := context.Background()
	interaction := pendingApproval(t, store, sess)

	claimed, err := store.ClaimAgentRun(ctx, sess.ID, sess.TenantName, sess.UserUnionID)
	if err != nil {
		t.Fatalf("claim agent run: %v", err)
	}
	// 复现「决策后回退」留下的现场快照，使重开优先复用该快照（生产链路由认领续跑时的
	// snapshotRedoCheckpoint 写入）。
	manager.snapshotRedoCheckpoint(ctx, sess, claimed.CheckpointID, 0)

	checkpoints := manager.checkpointStore()
	redoKey := session.RedoCheckpointID(sess.ID, interaction.ID)
	redoBytes, redoOK, err := checkpoints.Get(ctx, redoKey)
	if err != nil || !redoOK {
		t.Fatalf("get redo checkpoint: ok = %v, err = %v", redoOK, err)
	}
	originalRedo := append([]byte(nil), redoBytes...)
	sourceBytes, sourceOK, err := checkpoints.Get(ctx, claimed.CheckpointID)
	if err != nil || !sourceOK {
		t.Fatalf("get source checkpoint: ok = %v, err = %v", sourceOK, err)
	}
	originalSource := append([]byte(nil), sourceBytes...)

	reopened, err := manager.reopenConsumedRun(ctx, sess)
	if err != nil {
		t.Fatalf("reopen consumed run: %v", err)
	}
	if reopened.ID == claimed.ID || reopened.Status != models.AgentRunStatusPending {
		t.Fatalf("reopened = (id=%d, status=%q), want a new pending run", reopened.ID, reopened.Status)
	}
	if reopened.ReopenedFromID != claimed.ID {
		t.Errorf("reopened.ReopenedFromID = %d, want the consumed run %d", reopened.ReopenedFromID, claimed.ID)
	}
	if reopened.Slot != claimed.Slot || reopened.AnchorMessageID != claimed.AnchorMessageID || reopened.BlockWatermark != claimed.BlockWatermark {
		t.Errorf("reopened = (slot=%q, anchor=%d, watermark=%d), want the source values (%q, %d, %d)",
			reopened.Slot, reopened.AnchorMessageID, reopened.BlockWatermark, claimed.Slot, claimed.AnchorMessageID, claimed.BlockWatermark)
	}
	if !strings.HasPrefix(reopened.CheckpointID, reopenCheckpointPrefix) {
		t.Errorf("reopened checkpoint = %q, want the %q prefix", reopened.CheckpointID, reopenCheckpointPrefix)
	}
	copied, copiedOK, err := checkpoints.Get(ctx, reopened.CheckpointID)
	if err != nil || !copiedOK {
		t.Fatalf("get reopened checkpoint: ok = %v, err = %v", copiedOK, err)
	}
	if !bytes.Equal(copied, originalRedo) {
		t.Error("reopened checkpoint bytes differ from the redo snapshot")
	}
	// 原键保持不变：续跑覆盖的是副本，回退快照仍可重复使用。
	unchangedRedo, unchangedOK, err := checkpoints.Get(ctx, redoKey)
	if err != nil || !unchangedOK || !bytes.Equal(unchangedRedo, originalRedo) {
		t.Errorf("redo checkpoint changed after reopen: ok = %v, err = %v", unchangedOK, err)
	}
	unchangedSource, unchangedSourceOK, err := checkpoints.Get(ctx, claimed.CheckpointID)
	if err != nil || !unchangedSourceOK || !bytes.Equal(unchangedSource, originalSource) {
		t.Errorf("source checkpoint changed after reopen: ok = %v, err = %v", unchangedSourceOK, err)
	}
	rows := runsOfSession(t, store, sess.ID)
	if len(rows) != 2 {
		t.Fatalf("agent runs = %d, want 2 (source + one reopened)", len(rows))
	}
	if rows[0].ID != claimed.ID || rows[0].Status != models.AgentRunStatusConsumed || rows[0].CheckpointID != claimed.CheckpointID {
		t.Errorf("source run = (id=%d, status=%q, checkpoint=%q), want it left consumed and untouched",
			rows[0].ID, rows[0].Status, rows[0].CheckpointID)
	}
	// 再次重开命中已有 pending 现场：直接复用该行，不重复建行。
	again, err := manager.reopenConsumedRun(ctx, sess)
	if err != nil {
		t.Fatalf("reopen consumed run again: %v", err)
	}
	if again.ID != reopened.ID {
		t.Errorf("second reopen ID = %d, want the existing pending run %d", again.ID, reopened.ID)
	}
	if got := len(runsOfSession(t, store, sess.ID)); got != 2 {
		t.Errorf("agent runs after second reopen = %d, want 2", got)
	}
}

// TestActionResumesReopenedConsumedRun 验证挂起现场被手动消费后 /action 仍能续跑到完成：来源行保持
// consumed，新行以 reopened_from_id 指向它，审批被作答且会话回到空闲。
func TestActionResumesReopenedConsumedRun(t *testing.T) {
	store, sess, manager, pending := newScriptedApprovalFixture(t)
	ctx := context.Background()
	if len(pending.PendingInterruptIDs) == 0 {
		t.Fatal("suspended state has no pending interrupt id")
	}
	claimed, err := store.ClaimAgentRun(ctx, sess.ID, sess.TenantName, sess.UserUnionID)
	if err != nil {
		t.Fatalf("claim agent run: %v", err)
	}

	if _, err := manager.Action(ctx, ActionInput{
		SessionID:   sess.ID,
		UserUnionID: sess.UserUnionID,
		TenantName:  sess.TenantName,
		Action: contract.ActionRequest{
			Action:      models.AgentActionApprovalDecide,
			InterruptID: pending.PendingInterruptIDs[0],
			Decisions:   []contract.ApprovalDecision{{CallID: "call_1", Approved: true}},
		},
	}); err != nil {
		t.Fatalf("action after consumed run: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		state, err := manager.State(ctx, sess.ID, sess.UserUnionID, sess.TenantName)
		if err != nil || state.Running || state.Interrupted {
			return false
		}
		interactions, err := store.ListInteractions(ctx, sess.ID, sess.UserUnionID)
		return err == nil && len(interactions) == 1 && interactions[0].Status == models.InteractionStatusAnswered
	})

	rows := runsOfSession(t, store, sess.ID)
	if len(rows) != 2 {
		t.Fatalf("agent runs = %d, want 2 (consumed source + reopened)", len(rows))
	}
	if rows[0].ID != claimed.ID || rows[0].Status != models.AgentRunStatusConsumed {
		t.Errorf("source run = (id=%d, status=%q), want it left consumed", rows[0].ID, rows[0].Status)
	}
	if rows[1].ReopenedFromID != claimed.ID {
		t.Errorf("reopened run reopened_from_id = %d, want %d", rows[1].ReopenedFromID, claimed.ID)
	}
	if rows[1].Status != models.AgentRunStatusConsumed {
		t.Errorf("reopened run status = %q, want it consumed by the resumed claim", rows[1].Status)
	}
	if !strings.HasPrefix(rows[1].CheckpointID, reopenCheckpointPrefix) {
		t.Errorf("reopened run checkpoint = %q, want the %q prefix", rows[1].CheckpointID, reopenCheckpointPrefix)
	}
	messages, err := store.ListNativeMessages(ctx, sess.ID, sess.TenantName, sess.UserUnionID, 0)
	if err != nil {
		t.Fatalf("list messages: %v", err)
	}
	if len(messages) < 2 {
		t.Fatalf("messages = %d, want the user question and the final answer", len(messages))
	}
}

// TestActionWithoutPendingInteractionReturnsNoPendingRun 验证不存在待处理审批 / 问卷时无法补偿重开，
// /action 按「无挂起现场」返回 ErrNoPendingRun。
func TestActionWithoutPendingInteractionReturnsNoPendingRun(t *testing.T) {
	store, sess, manager, pending := newScriptedApprovalFixture(t)
	ctx := context.Background()
	interaction := pendingApproval(t, store, sess)
	if _, err := store.ClaimAgentRun(ctx, sess.ID, sess.TenantName, sess.UserUnionID); err != nil {
		t.Fatalf("claim agent run: %v", err)
	}
	// 把交互标记为已作答：锚点上不再有待处理交互，重开无从续跑。
	if err := store.UpdateInteractionStatus(ctx, interaction.ID, sess.UserUnionID, models.InteractionStatusAnswered, nil); err != nil {
		t.Fatalf("update interaction status: %v", err)
	}
	_, err := manager.Action(ctx, ActionInput{
		SessionID:   sess.ID,
		UserUnionID: sess.UserUnionID,
		TenantName:  sess.TenantName,
		Action: contract.ActionRequest{
			Action:      models.AgentActionApprovalDecide,
			InterruptID: pending.PendingInterruptIDs[0],
			Decisions:   []contract.ApprovalDecision{{CallID: "call_1", Approved: true}},
		},
	})
	if !errors.Is(err, ErrNoPendingRun) {
		t.Fatalf("action error = %v, want ErrNoPendingRun", err)
	}
	if rows := runsOfSession(t, store, sess.ID); len(rows) != 1 {
		t.Fatalf("agent runs = %d, want 1 (no reopened row without a pending interaction)", len(rows))
	}
}

// recordingCheckpointStore 在进程内 checkpoint 存储之上记录被写入的键，供用例观测补偿重开写入的
// 键是否被清理；读取与删除行为与底层存储一致。
type recordingCheckpointStore struct {
	*agent.MemoryCheckPointStore
	// mu 保护 setKeys
	mu sync.Mutex
	// setKeys 按写入顺序记录被写入的键
	setKeys []string
}

// Set 记录键后写入底层存储。
func (s *recordingCheckpointStore) Set(ctx context.Context, id string, data []byte) error {
	s.mu.Lock()
	s.setKeys = append(s.setKeys, id)
	s.mu.Unlock()
	return s.MemoryCheckPointStore.Set(ctx, id, data)
}

// Delete 删除底层存储中的键（幂等），键记录保留以便断言写入过的键确实被清理。
func (s *recordingCheckpointStore) Delete(ctx context.Context, id string) error {
	return s.MemoryCheckPointStore.Delete(ctx, id)
}

// lastSetKey 返回最近一次写入的键；从未写入时返回空串。
func (s *recordingCheckpointStore) lastSetKey() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.setKeys) == 0 {
		return ""
	}
	return s.setKeys[len(s.setKeys)-1]
}

// TestReopenConsumedRunDiscardsRedundantCheckpoint 验证并发重开分支：会话已存在另一条 pending 现场时，
// ReopenRun 沿用该行而不使用本次新写入的检查点键，补偿重开必须删除该键（否则留下孤儿现场），且既有
// pending 行不被改写、不新增第二条 pending 行。
func TestReopenConsumedRunDiscardsRedundantCheckpoint(t *testing.T) {
	checkpoints := &recordingCheckpointStore{MemoryCheckPointStore: agent.NewMemoryCheckPointStore()}
	store, sess, manager, _ := newScriptedApprovalFixtureWith(t, checkpoints)
	ctx := context.Background()
	pendingApproval(t, store, sess)

	// 夹具挂起产生的现场本身保持 pending，即「并发重开的另一方已建成」的那一行。
	rows := runsOfSession(t, store, sess.ID)
	if len(rows) != 1 || rows[0].Status != models.AgentRunStatusPending {
		t.Fatalf("agent runs = %+v, want the single suspended pending run", rows)
	}
	existing := rows[0]
	if existing.AnchorMessageID == 0 {
		t.Fatal("the suspended run has no anchor message")
	}
	// 已消费模板行：锚点、档位与待执行调用与既有现场一致，供 LatestConsumedRun 取用。
	template := &modelsai.AgentRun{
		TenantName:       existing.TenantName,
		UserUnionID:      existing.UserUnionID,
		SessionID:        existing.SessionID,
		Status:           models.AgentRunStatusConsumed,
		Slot:             existing.Slot,
		AnchorMessageID:  existing.AnchorMessageID,
		BlockWatermark:   existing.BlockWatermark,
		CheckpointID:     existing.CheckpointID,
		PendingCallsJSON: serializer.NewCrypto(existing.PendingCallsJSON.Value()),
	}
	if err := store.SaveAgentRun(ctx, template); err != nil {
		t.Fatalf("seed consumed template run: %v", err)
	}

	reopened, err := manager.reopenConsumedRun(ctx, sess)
	if err != nil {
		t.Fatalf("reopen consumed run: %v", err)
	}
	if reopened.ID != existing.ID || reopened.CheckpointID != existing.CheckpointID {
		t.Fatalf("reopened = (id=%d, checkpoint=%q), want the existing pending run (%d, %q)",
			reopened.ID, reopened.CheckpointID, existing.ID, existing.CheckpointID)
	}
	key := checkpoints.lastSetKey()
	if !strings.HasPrefix(key, reopenCheckpointPrefix) {
		t.Fatalf("last written checkpoint = %q, want the %q prefix", key, reopenCheckpointPrefix)
	}
	if _, ok, getErr := checkpoints.Get(ctx, key); getErr != nil || ok {
		t.Errorf("redundant checkpoint %q still present: ok = %v, err = %v", key, ok, getErr)
	}
	// 既有 pending 现场未被改写，也不存在第二条 pending 行。
	rows = runsOfSession(t, store, sess.ID)
	pending := 0
	for _, row := range rows {
		if row.Status != models.AgentRunStatusPending {
			continue
		}
		pending++
		if row.ID != existing.ID || row.CheckpointID != existing.CheckpointID {
			t.Errorf("pending run = (id=%d, checkpoint=%q), want the untouched run (%d, %q)",
				row.ID, row.CheckpointID, existing.ID, existing.CheckpointID)
		}
	}
	if pending != 1 {
		t.Errorf("pending runs = %d, want 1 (no duplicated pending row)", pending)
	}
	if len(rows) != 2 {
		t.Errorf("agent runs = %d, want 2 (consumed template + existing pending)", len(rows))
	}
}
