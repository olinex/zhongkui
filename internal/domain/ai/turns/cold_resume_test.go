// 本文件验证冷续跑（进程重启）按块水位线原位回填审批 / 问卷块：内存现场丢失后，续跑仍从挂起时
// 已分配的最大块序号继续，审批块以同一序号原位更新而不是重排到消息末尾。

package turns

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/agent"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	sessionstore "zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// newRestartableRuntime 构造只含单档位与一个危险工具的运行时；检查点存储随运行时共享，
// 使「重启」前后的管理器看到同一份引擎现场。
func newRestartableRuntime(t *testing.T) (*agent.Executor, *config.Params) {
	t.Helper()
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
	return rt, params
}

// newRestartableManager 用同一份运行时与检查点存储构造管理器：模拟进程重启时内存里的挂起现场
// 丢失，但数据库与检查点仍在。
func newRestartableManager(t *testing.T, store *sessionstore.Store, rt *agent.Executor, params *config.Params) *Manager {
	t.Helper()
	manager, err := New(context.Background(), Deps{
		Agents:      func() *agent.Executor { return rt },
		Sessions:    store,
		Params:      params,
		Checkpoints: rt.Checkpoints(),
	})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	return manager
}

// drainStream 收集一条流的全部事件（重放 + 实时），直到通道关闭或超时。
func drainStream(t *testing.T, stream *Stream) []*contract.Event {
	t.Helper()
	events := append([]*contract.Event(nil), stream.Replay...)
	deadline := time.After(5 * time.Second)
	for {
		select {
		case event, ok := <-stream.Events:
			if !ok {
				return events
			}
			if event != nil {
				events = append(events, event)
			}
		case <-deadline:
			t.Fatalf("等待事件流关闭超时，已收到 %d 条事件", len(events))
		}
	}
}

// waitSuspendedCheckpoint 等待挂起现场检查点落定：ADK 在 OnAgentEvents 返回之后才写入检查点，而
// state.Interrupted 在回调内部就已置位；测试若立即切换管理器会读到上一时刻的现场。连续两次读取
// 一致即视为已落定。
func waitSuspendedCheckpoint(t *testing.T, rt *agent.Executor, checkpointID string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var previous []byte
	for time.Now().Before(deadline) {
		data, ok, err := rt.Checkpoints().Get(context.Background(), checkpointID)
		if err != nil {
			t.Fatalf("读取挂起检查点失败: %v", err)
		}
		if ok && len(data) > 0 && len(previous) > 0 && bytes.Equal(previous, data) {
			return
		}
		previous = data
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等待挂起检查点落定超时")
}

// TestColdResumeBackfillsPendingBlocksByWatermark 校验冷续跑：重启后审批块以挂起时的块水位线
// 原位更新（决策回填、序号不变），续跑照常完成。
func TestColdResumeBackfillsPendingBlocksByWatermark(t *testing.T) {
	store, sess := newTestStore(t)
	rt, params := newRestartableRuntime(t)
	manager := newRestartableManager(t, store, rt, params)

	ctx := context.Background()
	if _, err := manager.Chat(ctx, ChatInput{
		SessionID:   sess.ID,
		UserUnionID: sess.UserUnionID,
		TenantName:  sess.TenantName,
		Query:       "do the dangerous thing",
	}); err != nil {
		t.Fatalf("chat: %v", err)
	}
	waitFor(t, 5*time.Second, func() bool {
		state, err := manager.State(ctx, sess.ID, sess.UserUnionID, sess.TenantName)
		return err == nil && state.Interrupted
	})
	pending, err := manager.State(ctx, sess.ID, sess.UserUnionID, sess.TenantName)
	if err != nil || len(pending.PendingInterruptIDs) == 0 {
		t.Fatalf("挂起中断 ID = %v, err = %v", pending.PendingInterruptIDs, err)
	}

	interactions, err := store.ListInteractions(ctx, sess.ID, sess.UserUnionID)
	if err != nil || len(interactions) != 1 {
		t.Fatalf("interactions = %v, err = %v", interactions, err)
	}
	run, err := store.LatestRunByAnchor(ctx, sess.ID, sess.UserUnionID, interactions[0].MessageID)
	if err != nil {
		t.Fatalf("latest run by anchor: %v", err)
	}
	if run.BlockWatermark <= 0 {
		t.Fatalf("block_watermark = %d, want 挂起时已分配的最大块序号", run.BlockWatermark)
	}
	waitSuspendedCheckpoint(t, rt, run.CheckpointID)

	// 模拟进程重启：旧管理器的内存现场不再可见（其轮次循环保持挂起、不参与后续），新管理器只依赖
	// 持久化现场与检查点完成续跑。
	t.Cleanup(func() { manager.Shutdown(context.Background()) })
	restarted := newRestartableManager(t, store, rt, params)
	t.Cleanup(func() { restarted.Shutdown(context.Background()) })

	stream, err := restarted.Action(ctx, ActionInput{
		SessionID:   sess.ID,
		UserUnionID: sess.UserUnionID,
		TenantName:  sess.TenantName,
		Action: contract.ActionRequest{
			Action:      models.AgentActionApprovalDecide,
			InterruptID: pending.PendingInterruptIDs[0],
			Decisions: []contract.ApprovalDecision{{
				CallID:   "call_1",
				Approved: true,
			}},
		},
	})
	if err != nil {
		t.Fatalf("action: %v", err)
	}
	events := drainStream(t, stream)

	var approvalUpdated bool
	for _, event := range events {
		if event == nil || event.Type != contract.EventTypeBlockUpdated {
			continue
		}
		payload, ok := event.Payload.(contract.BlockUpdatedPayload)
		if !ok || payload.Kind != contract.BlockKindApproval {
			continue
		}
		if payload.BlockSeq != run.BlockWatermark {
			t.Fatalf("审批块原位更新序号 = %d, want 水位线 %d", payload.BlockSeq, run.BlockWatermark)
		}
		approval, ok := payload.Payload.(contract.ApprovalBlockPayload)
		if !ok || len(approval.Calls) == 0 {
			t.Fatalf("审批块载荷 = %+v", payload.Payload)
		}
		if decision := approval.Calls[0].Decision; decision == nil || !*decision {
			t.Fatalf("审批块决策未回填：%+v", approval.Calls[0])
		}
		approvalUpdated = true
	}
	if !approvalUpdated {
		t.Fatalf("冷续跑未下发审批块的原位更新，事件数 = %d", len(events))
	}

	// 续跑完成：最终助手消息落库且交互转为已作答。
	rows, err := store.ListNativeMessages(ctx, sess.ID, sess.TenantName, sess.UserUnionID, 0)
	if err != nil || len(rows) == 0 {
		t.Fatalf("list messages = %v, err = %v", rows, err)
	}
	if last := rows[len(rows)-1]; last.Phase != models.AgentRunPhaseDone {
		t.Fatalf("最终助手阶段 = %q, want done", last.Phase)
	}
	updated, err := store.ListInteractions(ctx, sess.ID, sess.UserUnionID)
	if err != nil || len(updated) != 1 || updated[0].Status != models.InteractionStatusAnswered {
		t.Fatalf("交互状态 = %v, err = %v, want answered", updated, err)
	}
}
