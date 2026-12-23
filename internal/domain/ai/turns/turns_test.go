package turns

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// testUserUnionID 是测试使用的会话属主用户 UnionID（newTestStore 以此创建会话）。
var testUserUnionID = serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000001")

// testOtherUserUnionID 是「非属主」用例使用的另一个用户 UnionID。
var testOtherUserUnionID = serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000002")

func TestMain(m *testing.M) {
	aitest.InitKeys()
	os.Exit(m.Run())
}

// eventItem 构造一条带游标的事件条目。
func eventItem(seq int) *contract.Event {
	event := contract.Event{
		V:         contract.ProtocolVersion,
		Seq:       seq,
		Type:      contract.EventTypeBlockDelta,
		SessionID: 1,
		RunID:     "run-test",
		Payload:   contract.BlockDeltaPayload{BlockSeq: 1, Kind: contract.BlockKindContent, Text: strings.Repeat("x", 1)},
	}
	return &event
}

func hasSeq(items []*contract.Event, want int) bool {
	for _, item := range items {
		if item != nil && item.Seq == want {
			return true
		}
	}
	return false
}

func TestTurnStreamReplaySubscribeAndClose(t *testing.T) {
	stream := newTurnStream(2, 1, "run-test")
	stream.Append(eventItem(1))
	stream.Append(eventItem(2))
	stream.Append(eventItem(3))

	all := stream.Items(-1)
	if len(all) != 2 || !hasSeq(all, 2) || !hasSeq(all, 3) {
		t.Fatalf("ring items = %#v", all)
	}

	replay, live, cancel := stream.Subscribe(2)
	if len(replay) != 1 || !hasSeq(replay, 3) {
		t.Fatalf("replay after 2 = %#v", replay)
	}
	defer cancel()

	stream.Append(eventItem(4))
	select {
	case item := <-live:
		if item == nil || item.Seq != 4 {
			t.Fatalf("live item = %#v", item)
		}
	default:
		t.Fatal("live subscriber received nothing")
	}

	stream.Append(eventItem(5))
	stream.Close()
	select {
	case item := <-live:
		if item == nil || item.Seq != 5 {
			t.Fatalf("close item = %#v", item)
		}
	default:
		t.Fatal("close item was not delivered")
	}
	select {
	case _, ok := <-live:
		if ok {
			t.Fatal("subscriber channel should be closed")
		}
	default:
		t.Fatal("subscriber channel should be closed")
	}
}

func TestTurnStreamSubscriberHooksAndAbortDecision(t *testing.T) {
	stream := newTurnStream(8, 1, "run-hooks")
	var idle, active int
	stream.setSubscriberHooks(func() { idle++ }, func() { active++ })

	_, _, cancelFirst := stream.Subscribe(-1)
	_, _, cancelSecond := stream.Subscribe(-1)
	if active != 1 {
		t.Fatalf("active transitions = %d, want 1 (only 0->1)", active)
	}
	cancelFirst()
	if idle != 0 {
		t.Fatalf("idle transitions = %d, want 0 while one subscriber remains", idle)
	}
	cancelSecond()
	if idle != 1 {
		t.Fatalf("idle transitions = %d, want 1 after last subscriber left", idle)
	}

	_, _, cancelThird := stream.Subscribe(-1)
	if active != 2 {
		t.Fatalf("active transitions = %d, want 2 after resubscribe", active)
	}
	if stream.TryBeginAbort() {
		t.Fatal("TryBeginAbort must reject while a subscriber is present")
	}
	cancelThird()

	if !stream.TryBeginAbort() {
		t.Fatal("TryBeginAbort should succeed when the stream is idle")
	}
	_, ch, _ := stream.Subscribe(-1)
	if _, ok := <-ch; ok {
		t.Fatal("subscribe after TryBeginAbort must return a closed channel")
	}
}

type fakeSessionLoop struct {
	aborted chan struct{}
	once    sync.Once
	// aborts 记录 Abort 的调用次数：管理端关闭与宽限到期可能并发请求中止，
	// 用例据此断言同一轮次只被中止一次。
	aborts atomic.Int32
}

// Chat 模拟启动一个轮次。
func (f *fakeSessionLoop) Chat(context.Context, ChatItem, *turnStream) error { return nil }

// Action 模拟恢复一个轮次。
func (f *fakeSessionLoop) Action(context.Context, ChatItem, *turnStream) error { return nil }

// Abort 记录中止信号，模拟循环被停止。
func (f *fakeSessionLoop) Abort() {
	f.aborts.Add(1)
	f.once.Do(func() { close(f.aborted) })
}

// Wait 立即返回，模拟循环已经退出。
func (f *fakeSessionLoop) Wait() {}

// Slot 返回固定档位。
func (f *fakeSessionLoop) Slot() models.Slot { return models.SlotStandard }

// Kind 返回对话消息形态。
func (f *fakeSessionLoop) Kind() llm.APIMode { return llm.APIModeChat }

// ExitError 模拟正常退出。
func (f *fakeSessionLoop) ExitError() error { return nil }

// idleAbortFixture 是退订宽限状态机用例的装配：只含会话存储的 manager、一条已装入运行态的
// 轮次流，以及可观察中止次数的循环。
type idleAbortFixture struct {
	manager *Manager
	sess    *modelsai.AgentSession
	state   *sessionState
	stream  *turnStream
	loop    *fakeSessionLoop
}

// newIdleAbortFixture 按给定宽限装配夹具：宽限取毫秒级，使用例不必等待秒级计时器。
func newIdleAbortFixture(t *testing.T, grace time.Duration) *idleAbortFixture {
	t.Helper()
	store, sess := newTestStore(t)
	manager, err := New(context.Background(), Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	loop := &fakeSessionLoop{aborted: make(chan struct{})}
	stream := newTurnStream(defaultBufferCapacity, sess.ID, "run-idle")
	manager.bindIdleAbort(sess, stream, grace)
	state := manager.stateFor(sess.ID)
	state.installLoop(loop, models.SlotStandard, stream)
	return &idleAbortFixture{manager: manager, sess: sess, state: state, stream: stream, loop: loop}
}

// hasIdleTimer 报告该流当前是否挂着待触发的宽限计时器。
func (f *idleAbortFixture) hasIdleTimer(stream *turnStream) bool {
	f.manager.idleMu.Lock()
	defer f.manager.idleMu.Unlock()
	return f.manager.idleTimers[stream] != nil
}

// idleTimerCount 返回待触发的宽限计时器数量。
func (f *idleAbortFixture) idleTimerCount() int {
	f.manager.idleMu.Lock()
	defer f.manager.idleMu.Unlock()
	return len(f.manager.idleTimers)
}

func TestManagerIdleGraceFromParams(t *testing.T) {
	store, _ := newTestStore(t)
	cases := []struct {
		name   string
		params map[string]string
		want   time.Duration
	}{
		{name: "按秒解析", params: map[string]string{"agent.runDetachGraceSeconds": "1"}, want: time.Second},
		{name: "零值关闭自动取消", params: map[string]string{"agent.runDetachGraceSeconds": "0"}, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			manager, err := New(context.Background(), Deps{Sessions: store, Params: aitest.Params(t, tc.params)})
			if err != nil {
				t.Fatalf("new manager: %v", err)
			}
			t.Cleanup(func() { manager.Shutdown(context.Background()) })
			if got := manager.idleGrace(); got != tc.want {
				t.Fatalf("宽限时长 = %s, want %s", got, tc.want)
			}
		})
	}

	// 未装配参数读取器时关闭自动取消，不安装计时器。
	manager, err := New(context.Background(), Deps{Sessions: store})
	if err != nil {
		t.Fatalf("new manager without params: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })
	if got := manager.idleGrace(); got != 0 {
		t.Fatalf("缺省参数读取器时宽限时长 = %s, want 0", got)
	}
}

func TestManagerAbortsIdleStreamAfterGrace(t *testing.T) {
	f := newIdleAbortFixture(t, 30*time.Millisecond)

	_, _, cancel := f.stream.Subscribe(-1)
	cancel()

	// 中止是异步链：Abort 先返回，流在其后由 abortSession 收尾关闭；两者都要等到。
	waitFor(t, 3*time.Second, func() bool {
		return f.loop.aborts.Load() == 1 && f.stream.Closed()
	})
}

func TestManagerIdleAbortCanceledByResubscribe(t *testing.T) {
	f := newIdleAbortFixture(t, 200*time.Millisecond)

	_, _, cancel := f.stream.Subscribe(-1)
	cancel()
	time.Sleep(30 * time.Millisecond)
	_, _, cancelAgain := f.stream.Subscribe(-1)
	defer cancelAgain()

	// 等到宽限期（200ms）之外：计时器若未被重连取消，这里必然已经触发。
	time.Sleep(300 * time.Millisecond)
	if got := f.loop.aborts.Load(); got != 0 {
		t.Fatalf("宽限内重连后中止次数 = %d, want 0", got)
	}
	if f.stream.Closed() {
		t.Fatal("宽限内重连后流不应被关闭")
	}
}

func TestManagerIdleAbortWaitsForAllSubscribers(t *testing.T) {
	f := newIdleAbortFixture(t, 40*time.Millisecond)

	_, _, cancelFirst := f.stream.Subscribe(-1)
	_, _, cancelSecond := f.stream.Subscribe(-1)

	// 只有 1→0 才启动计时器：先退订的订阅者不得触发中止。
	cancelFirst()
	time.Sleep(120 * time.Millisecond)
	if got := f.loop.aborts.Load(); got != 0 {
		t.Fatalf("仍有订阅者时中止次数 = %d, want 0", got)
	}
	if f.stream.Closed() {
		t.Fatal("仍有订阅者时流不应被关闭")
	}
	if f.hasIdleTimer(f.stream) {
		t.Fatal("仍有订阅者时不应挂宽限计时器")
	}

	cancelSecond()
	waitFor(t, 3*time.Second, func() bool {
		return f.loop.aborts.Load() == 1 && f.stream.Closed()
	})
}

func TestManagerIdleAbortIgnoresPreemptedStream(t *testing.T) {
	f := newIdleAbortFixture(t, time.Hour)

	_, _, cancel := f.stream.Subscribe(-1)
	cancel()
	if !f.hasIdleTimer(f.stream) {
		t.Fatal("退订后应挂上宽限计时器")
	}

	// 模拟新轮次接管：旧流既不是当前轮次也尚未关闭，正是「到期回调撞上抢占」的窗口。
	next := newTurnStream(defaultBufferCapacity, f.sess.ID, "run-preempt")
	if previous := f.state.beginTurn(next, models.SlotStandard); previous != f.stream {
		t.Fatalf("被替换的流 = %p, want %p", previous, f.stream)
	}

	f.manager.abortIdleStream(f.sess, f.stream)
	if got := f.loop.aborts.Load(); got != 0 {
		t.Fatalf("旧流被抢占后中止次数 = %d, want 0", got)
	}
	if f.stream.Closed() {
		t.Fatal("旧流被抢占后到期回调不应关闭它")
	}

	// 对照：同一条到期路径对当前轮次仍然生效。
	nextLoop := &fakeSessionLoop{aborted: make(chan struct{})}
	f.state.installLoop(nextLoop, models.SlotStandard, next)
	f.manager.abortIdleStream(f.sess, next)
	if got := nextLoop.aborts.Load(); got != 1 {
		t.Fatalf("当前轮次中止次数 = %d, want 1", got)
	}
	if !next.Closed() {
		t.Fatal("当前轮次到期后应被关闭")
	}

	f.manager.cancelIdleAbort(f.stream)
	if count := f.idleTimerCount(); count != 0 {
		t.Fatalf("撤销后残留计时器 = %d, want 0", count)
	}
}

func TestManagerIdleAbortConcurrentWithShutdown(t *testing.T) {
	f := newIdleAbortFixture(t, 20*time.Millisecond)

	_, _, cancel := f.stream.Subscribe(-1)
	cancel()

	// 关闭与计时器到期并发：无论谁先拿到会话锁，同一轮次只能被中止一次。
	f.manager.Shutdown(context.Background())
	time.Sleep(120 * time.Millisecond)

	if got := f.loop.aborts.Load(); got != 1 {
		t.Fatalf("关闭与到期并发时中止次数 = %d, want 1", got)
	}
	if !f.stream.Closed() {
		t.Fatal("关闭后流应已收敛")
	}
	if count := f.idleTimerCount(); count != 0 {
		t.Fatalf("关闭后残留计时器 = %d, want 0", count)
	}

	// 关闭后即便到期回调再次进入，也不得再中止。
	f.manager.abortIdleStream(f.sess, f.stream)
	if got := f.loop.aborts.Load(); got != 1 {
		t.Fatalf("关闭后再次进入到期路径的中止次数 = %d, want 1", got)
	}
}

func TestManagerIdleAbortConcurrentSubscribers(t *testing.T) {
	f := newIdleAbortFixture(t, 2*time.Millisecond)

	// 订阅 / 退订与到期回调并发：只要求不死锁、不误判，最终在无人订阅时收敛。
	var wg sync.WaitGroup
	deadline := time.Now().Add(50 * time.Millisecond)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				_, _, cancel := f.stream.Subscribe(-1)
				cancel()
			}
		}()
	}
	wg.Wait()

	_, _, cancel := f.stream.Subscribe(-1)
	cancel()
	waitFor(t, 3*time.Second, func() bool {
		return f.loop.aborts.Load() == 1 && f.stream.Closed()
	})
}

func TestMapActionTargetsApproval(t *testing.T) {
	pending := []contract.PendingCall{
		{CallID: "call_1", ToolName: "danger", InterruptID: "root-1"},
		{CallID: "call_2", ToolName: "danger", InterruptID: "root-2"},
	}
	targets, err := mapActionTargets(contract.ActionRequest{
		Action: models.AgentActionApprovalDecide,
		Decisions: []contract.ApprovalDecision{
			{CallID: "call_1", Approved: true},
			{CallID: "call_2", Approved: false, Reason: "no"},
		},
	}, pending)
	if err != nil {
		t.Fatalf("map approval: %v", err)
	}
	if len(targets) != 2 {
		t.Fatalf("targets = %#v", targets)
	}
	if got := targets["root-1"]; !got.Approved || got.CallID != "call_1" {
		t.Fatalf("root-1 target = %+v", got)
	}
	if got := targets["root-2"]; got.Approved || got.CallID != "call_2" || got.Reason != "no" {
		t.Fatalf("root-2 target = %+v", got)
	}

	byInterrupt, err := mapActionTargets(contract.ActionRequest{
		Action: models.AgentActionApprovalDecide,
		Decisions: []contract.ApprovalDecision{
			{InterruptID: "root-2", Approved: true, Result: "ok"},
		},
	}, pending)
	if err != nil {
		t.Fatalf("map approval by interrupt: %v", err)
	}
	if got := byInterrupt["root-2"]; !got.Approved || got.Result != "ok" {
		t.Fatalf("root-2 decided target = %+v", got)
	}

	if _, err := mapActionTargets(contract.ActionRequest{
		Action:    models.AgentActionApprovalDecide,
		Decisions: []contract.ApprovalDecision{{CallID: "unknown", Approved: true}},
	}, pending); !errors.Is(err, ErrNoResumeTargets) {
		t.Fatalf("unmapped approval error = %v", err)
	}
}

func TestMapActionTargetsQuestionnaire(t *testing.T) {
	pending := []contract.PendingCall{
		{
			CallID:      "call_q",
			ToolName:    contract.AskUserToolName,
			InterruptID: "root-q",
			Arguments:   `{"questions":[{"id":"q1","question":"one"},{"id":"q2","question":"two"}]}`,
		},
		{CallID: "call_b", ToolName: "danger", InterruptID: "root-b"},
	}
	targets, err := mapActionTargets(contract.ActionRequest{
		Action: models.AgentActionQuestionnaireSubmit,
		Answers: []contract.QuestionnaireAnswer{
			{QuestionID: "q1", Answered: true, Answer: "A"},
			{QuestionID: "q2", Answered: false},
		},
	}, pending)
	if err != nil {
		t.Fatalf("map questionnaire: %v", err)
	}
	if len(targets) != 1 {
		t.Fatalf("targets = %#v", targets)
	}
	target := targets["root-q"]
	if !target.Approved || target.CallID != "call_q" {
		t.Fatalf("questionnaire target = %+v", target)
	}
	var result struct {
		Answers []contract.QuestionnaireAnswer `json:"answers"`
	}
	if err := json.Unmarshal([]byte(target.Result), &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if len(result.Answers) != 1 || result.Answers[0].QuestionID != "q1" || result.Answers[0].Answer != "A" {
		t.Fatalf("answers = %#v", result.Answers)
	}

	empty, err := mapActionTargets(contract.ActionRequest{
		Action:  models.AgentActionQuestionnaireSubmit,
		Answers: []contract.QuestionnaireAnswer{{QuestionID: "q1", Answered: false}},
	}, pending)
	if err != nil {
		t.Fatalf("map empty questionnaire: %v", err)
	}
	if got := empty["root-q"]; got.Approved {
		t.Fatalf("empty questionnaire target = %+v", got)
	}
}

func newTestStore(t *testing.T) (*session.Store, *modelsai.AgentSession) {
	t.Helper()
	db := aitest.NewSessionDB(t)
	// sqlite 的 ":memory:" 数据库是每连接独立的；把连接池固定为单个连接，
	// 使后台轮次与测试共享同一 schema。
	if sqlDB, err := db.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	store, err := session.NewStore(db)
	if err != nil {
		t.Fatalf("new session store: %v", err)
	}
	sess, err := store.CreateSession(context.Background(), "default", "title", models.SlotStandard, models.AgentKindGeneral, testUserUnionID)
	if err != nil {
		t.Fatalf("create session: %v", err)
	}
	return store, sess
}

func TestManagerChatValidations(t *testing.T) {
	store, sess := newTestStore(t)
	manager, err := New(context.Background(), Deps{Sessions: store, Params: aitest.Params(t, nil)})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	t.Cleanup(func() { manager.Shutdown(context.Background()) })

	if _, err := manager.Chat(context.Background(), ChatInput{
		SessionID: sess.ID, UserUnionID: testUserUnionID, TenantName: sess.TenantName, Query: "  ",
	}); !errors.Is(err, ErrNoQuery) {
		t.Fatalf("empty query error = %v", err)
	}

	if _, err := manager.Chat(context.Background(), ChatInput{
		SessionID: sess.ID, UserUnionID: testOtherUserUnionID, TenantName: sess.TenantName, Query: "hi",
	}); !errors.Is(err, contract.ErrSessionNotFound) {
		t.Fatalf("wrong owner error = %v", err)
	}

	_, err = manager.Chat(context.Background(), ChatInput{
		SessionID: sess.ID, UserUnionID: testUserUnionID, TenantName: sess.TenantName, Query: "hi",
	})
	if err == nil || !strings.Contains(err.Error(), "runtime is not configured") {
		t.Fatalf("missing runtime error = %v", err)
	}
}
