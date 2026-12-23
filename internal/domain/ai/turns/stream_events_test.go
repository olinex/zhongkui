// 本文件验证阶段 2 的两类显式流事件：订阅通道满时的 stream.gap 补偿，以及无在途运行时的
// run.idle 控制事件。

package turns

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// TestTurnStreamEmitsGapWhenSubscriberLags 校验慢订阅者：通道满时事件被丢弃并记账，通道腾空后
// 先补发一条 stream.gap，区间覆盖全部被丢弃的游标与条数。
func TestTurnStreamEmitsGapWhenSubscriberLags(t *testing.T) {
	stream := newTurnStream(256, 1, "run-gap")
	_, live, cancel := stream.Subscribe(-1)
	defer cancel()

	seq := 0
	emit := func() {
		seq++
		stream.Emit(func(e *Emitter) contract.Event {
			return e.Next(contract.EventTypeBlockDelta, contract.BlockDeltaPayload{
				BlockSeq: 1,
				Kind:     contract.BlockKindContent,
				Text:     "x",
			})
		})
	}
	// 订阅通道容量为 64：前 64 条入队，其后的条目被丢弃；第 65 条之后的补发尝试因通道仍满而
	// 并入同一丢弃区间。
	for i := 0; i < 70; i++ {
		emit()
	}
	// 第 71 条：通道仍满，gap 补发失败，继续并入区间。
	emit()
	for i := 0; i < 64; i++ {
		event := <-live
		if event == nil {
			t.Fatalf("第 %d 条已入队事件为 nil", i+1)
		}
		if event.Type == contract.EventTypeStreamGap {
			t.Fatalf("gap 必须排在此前已入队的事件之后，实际第 %d 条即 gap", i+1)
		}
	}
	// 通道已腾空：第 72 条事件先补发 gap（覆盖 65..71），再入队自身。
	emit()
	gap := <-live
	if gap == nil || gap.Type != contract.EventTypeStreamGap {
		t.Fatalf("通道腾空后的首条事件 = %+v, want stream.gap", gap)
	}
	payload, ok := gap.Payload.(contract.StreamGapPayload)
	if !ok {
		t.Fatalf("stream.gap 载荷类型 = %T", gap.Payload)
	}
	if payload.FromSeq != 65 || payload.ToSeq != 71 || payload.Dropped != 7 {
		t.Fatalf("stream.gap 区间 = %+v, want fromSeq=65 toSeq=71 dropped=7", payload)
	}
	if gap.Seq != 71 {
		t.Fatalf("stream.gap 游标 = %d, want 区间末值 71", gap.Seq)
	}
	next := <-live
	if next == nil || next.Seq != 72 {
		t.Fatalf("gap 之后的事件 = %+v, want seq=72", next)
	}
}

// TestManagerEventsReturnsIdleWhenNoLiveRun 校验无在途运行时 /events 返回单条 run.idle 控制事件：
// 阶段取会话最近一条助手消息的终态，客户端据此区分「空闲」与「刚结束」。
func TestManagerEventsReturnsIdleWhenNoLiveRun(t *testing.T) {
	store, sess := newTestStore(t)
	manager, err := New(context.Background(), Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	row := nativeRow(sess, models.MessageRoleAssistant, &schema.Message{Role: schema.Assistant, Content: "answer"})
	row.Phase = models.AgentRunPhaseDone
	appendNative(t, store, row)

	stream, err := manager.Events(context.Background(), sess.ID, sess.UserUnionID, sess.TenantName, 0)
	if err != nil {
		t.Fatalf("Events error = %v", err)
	}
	if stream == nil {
		t.Fatal("Events 返回 nil，want 单条 run.idle 的流")
	}
	if len(stream.Replay) != 0 {
		t.Fatalf("空闲流不应携带重放条目：%d", len(stream.Replay))
	}
	event, ok := <-stream.Events
	if !ok || event == nil {
		t.Fatal("空闲流未下发 run.idle")
	}
	if event.Type != contract.EventTypeRunIdle {
		t.Fatalf("事件类型 = %q, want run.idle", event.Type)
	}
	payload, ok := event.Payload.(contract.RunIdlePayload)
	if !ok || payload.Phase != models.AgentRunPhaseDone {
		t.Fatalf("run.idle 载荷 = %+v, want phase=done", event.Payload)
	}
	if _, ok := <-stream.Events; ok {
		t.Fatal("run.idle 之后流应立即关闭")
	}
}
