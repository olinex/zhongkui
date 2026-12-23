package turns

// 本文件覆盖历史快照的按提问轮次分页：统一分页参数（page / pageSize）的页窗口、分页拼接等价
// 全量、页窗口元信息与越界页收敛。

import (
	"context"
	"fmt"
	"testing"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/messaging"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// TestPlanRenderWindow 验证统一分页参数的页窗口：全量、最近一页、向前翻页、越界收敛与空会话。
func TestPlanRenderWindow(t *testing.T) {
	cases := []struct {
		name     string
		total    int
		page     int
		pageSize int
		want     renderWindow
	}{
		{name: "空会话", total: 0, page: 1, pageSize: 20, want: renderWindow{}},
		{name: "不足一页", total: 5, page: 1, pageSize: 20, want: renderWindow{Start: 1, End: 5, Total: 5}},
		{name: "全量", total: 5, page: 1, pageSize: 0, want: renderWindow{Start: 1, End: 5, Total: 5}},
		{name: "最近一页", total: 5, page: 1, pageSize: 2, want: renderWindow{Start: 4, End: 5, Total: 5}},
		{name: "向前一页", total: 5, page: 2, pageSize: 2, want: renderWindow{Start: 2, End: 3, Total: 5}},
		{name: "最早一页", total: 5, page: 3, pageSize: 2, want: renderWindow{Start: 1, End: 1, Total: 5}},
		{name: "页码越界收敛到最早页", total: 5, page: 99, pageSize: 2, want: renderWindow{Start: 1, End: 1, Total: 5}},
		{name: "页码非正按最近一页", total: 5, page: 0, pageSize: 2, want: renderWindow{Start: 4, End: 5, Total: 5}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := planRenderWindow(tc.total, tc.page, tc.pageSize)
			if got != tc.want {
				t.Fatalf("planRenderWindow(%d, %d, %d) = %+v, want %+v", tc.total, tc.page, tc.pageSize, got, tc.want)
			}
		})
	}

	if (renderWindow{Start: 2, End: 3, Total: 5}).hasEarlier() != true {
		t.Error("中间页应存在更早的页")
	}
	if (renderWindow{Start: 1, End: 5, Total: 5}).hasEarlier() != false {
		t.Error("最早页不应存在更早的页")
	}
	if (renderWindow{Start: 4, End: 5, Total: 5}).hasLater() != false {
		t.Error("最近页不应存在更晚的页")
	}
	if (renderWindow{Start: 2, End: 3, Total: 5}).hasLater() != true {
		t.Error("中间页应存在更晚的页")
	}
}

// snapshotBegin 取出历史快照流的开始载荷。
func snapshotBegin(t *testing.T, stream *Stream) contract.SnapshotBeginPayload {
	t.Helper()
	for _, item := range stream.Replay {
		if item != nil && item.Type == contract.EventTypeSnapshotBegin {
			return item.Payload.(contract.SnapshotBeginPayload)
		}
	}
	t.Fatal("历史快照缺少 snapshot.begin")
	return contract.SnapshotBeginPayload{}
}

// TestRenderAssistantPagingMatchesFull 验证同一会话按页连续回放得到的消息序列与全量快照一致，
// 且每页的开始事件给出正确的窗口元信息与全局提问序号。
func TestRenderAssistantPagingMatchesFull(t *testing.T) {
	store, sess := newTestStore(t)
	ctx := context.Background()
	for i := 1; i <= 5; i++ {
		appendNative(t, store, nativeRow(sess, models.MessageRoleUser, messaging.NewUser[*schema.Message](fmt.Sprintf("q%d", i))))
		answerRow := appendNative(t, store, nativeRow(sess, models.MessageRoleAssistant, &schema.Message{Role: schema.Assistant, Content: fmt.Sprintf("a%d", i)}))
		answerRow.Phase = models.AgentRunPhaseDone
		if err := store.UpdateNativeMessage(ctx, answerRow); err != nil {
			t.Fatalf("update answer phase: %v", err)
		}
	}

	manager, err := New(ctx, Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	render := func(in RenderInput) (*Stream, contract.SnapshotBeginPayload, []contract.MessageSnapshot) {
		in.Session = sess
		stream, err := manager.RenderAssistant(ctx, in)
		if err != nil {
			t.Fatalf("render assistant: %v", err)
		}
		return stream, snapshotBegin(t, stream), snapshotMessages(t, stream)
	}

	_, fullBegin, fullMessages := render(RenderInput{PageSize: 0})
	if len(fullMessages) != 10 {
		t.Fatalf("全量消息数 = %d, want 10", len(fullMessages))
	}
	if fullBegin.FirstUserMessageIndex != 1 || fullBegin.LastUserMessageIndex != 5 || fullBegin.UserMessageCount != 5 {
		t.Fatalf("全量窗口 = %+v, want [1,5] / 5", fullBegin)
	}
	if fullBegin.HasEarlier || fullBegin.HasLater {
		t.Fatalf("全量窗口 hasEarlier/hasLater = %v/%v, want false/false", fullBegin.HasEarlier, fullBegin.HasLater)
	}

	_, lastBegin, lastMessages := render(RenderInput{Page: 1, PageSize: 2})
	if lastBegin.FirstUserMessageIndex != 4 || lastBegin.LastUserMessageIndex != 5 || lastBegin.UserMessageCount != 5 {
		t.Fatalf("最近页窗口 = %+v, want [4,5] / 5", lastBegin)
	}
	if !lastBegin.HasEarlier || lastBegin.HasLater {
		t.Fatalf("最近页 hasEarlier/hasLater = %v/%v, want true/false", lastBegin.HasEarlier, lastBegin.HasLater)
	}

	_, midBegin, midMessages := render(RenderInput{Page: 2, PageSize: 2})
	if midBegin.FirstUserMessageIndex != 2 || midBegin.LastUserMessageIndex != 3 {
		t.Fatalf("中间页窗口 = %+v, want [2,3]", midBegin)
	}
	if !midBegin.HasEarlier || !midBegin.HasLater {
		t.Fatalf("中间页 hasEarlier/hasLater = %v/%v, want true/true", midBegin.HasEarlier, midBegin.HasLater)
	}

	_, firstBegin, firstMessages := render(RenderInput{Page: 3, PageSize: 2})
	if firstBegin.FirstUserMessageIndex != 1 || firstBegin.LastUserMessageIndex != 1 {
		t.Fatalf("最早页窗口 = %+v, want [1,1]", firstBegin)
	}
	if firstBegin.HasEarlier || !firstBegin.HasLater {
		t.Fatalf("最早页 hasEarlier/hasLater = %v/%v, want false/true", firstBegin.HasEarlier, firstBegin.HasLater)
	}

	// 页码越界收敛到最早页：不返回空页，避免前端在最后一次「加载更早」后丢失内容。
	_, clampBegin, clampMessages := render(RenderInput{Page: 99, PageSize: 2})
	if clampBegin.FirstUserMessageIndex != 1 || clampBegin.LastUserMessageIndex != 1 || len(clampMessages) != 2 {
		t.Fatalf("越界页 = %+v（%d 条）, want 收敛到最早页 [1,1]", clampBegin, len(clampMessages))
	}

	// 按顺序拼接三页（最早页 → 中间页 → 最近页）后应与全量快照逐条一致：角色、主键、正文与全局
	// 提问序号都不能因分页而变化。
	concat := make([]contract.MessageSnapshot, 0, len(fullMessages))
	concat = append(concat, firstMessages...)
	concat = append(concat, midMessages...)
	concat = append(concat, lastMessages...)
	if len(concat) != len(fullMessages) {
		t.Fatalf("拼接消息数 = %d, want %d", len(concat), len(fullMessages))
	}
	for i := range fullMessages {
		want, got := fullMessages[i], concat[i]
		if want.ID != got.ID || want.Role != got.Role || want.Content != got.Content ||
			want.UserMessageIndex != got.UserMessageIndex || want.Phase != got.Phase {
			t.Fatalf("第 %d 条消息 = %+v, want %+v", i, got, want)
		}
	}
}

// TestRenderAssistantEmptySession 验证无提问的会话返回空页窗口，而不是错误或全量扫描。
func TestRenderAssistantEmptySession(t *testing.T) {
	store, sess := newTestStore(t)
	ctx := context.Background()
	manager, err := New(ctx, Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	stream, err := manager.RenderAssistant(ctx, RenderInput{
		Session: sess, Page: 1, PageSize: 20,
	})
	if err != nil {
		t.Fatalf("render assistant: %v", err)
	}
	begin := snapshotBegin(t, stream)
	if begin.FirstUserMessageIndex != 0 || begin.LastUserMessageIndex != 0 || begin.UserMessageCount != 0 {
		t.Fatalf("空会话窗口 = %+v, want [0,0] / 0", begin)
	}
	if begin.HasEarlier || begin.HasLater {
		t.Fatalf("空会话 hasEarlier/hasLater = %v/%v, want false/false", begin.HasEarlier, begin.HasLater)
	}
	if messages := snapshotMessages(t, stream); len(messages) != 0 {
		t.Fatalf("空会话消息数 = %d, want 0", len(messages))
	}
}
