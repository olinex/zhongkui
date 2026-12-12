package hotsync

import (
	// 标准库
	"context"
	"fmt"
	"testing"
	"time"

	// 第三方
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// TestChannelWatchResume 覆盖 watch 断线续传：重建会话从已消费 revision+1 开始。
func TestChannelWatchResume(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test channel watch resume", t, func() {
		fake := newFakeTransport()
		fake.revision = 5
		rec := newFakeReconciler("rbac")
		bus := New(nil, logger, "web-1", "web")
		bus.transport = fake
		bus.watchRetry = time.Millisecond
		So(bus.Bind(NewBinding(ScopeRBAC, rec, WithoutResync(), WithCoalesceWindow(time.Millisecond))), ShouldBeNil)
		cancel, done := runBus(bus)

		Convey("首次会话从当前 revision+1 开始", func() {
			So(waitFor(func() bool { return fake.watchCount() == 1 }, 3*time.Second), ShouldBeTrue)
			So(fake.watchRev(0), ShouldEqual, 6)
		})

		stream := fake.stream(0)
		stream <- putEvent(9, encodeEnvelope(t, Envelope{Scope: ScopeRBAC, Key: "tenant/model"}))
		So(waitFor(func() bool { return rec.calls("tenant/model") == 1 }, 3*time.Second), ShouldBeTrue)
		close(stream)
		So(waitFor(func() bool { return fake.watchCount() == 2 }, 3*time.Second), ShouldBeTrue)
		So(fake.watchRev(1), ShouldEqual, 10)
		So(bus.Snapshot()[0].AppliedRev, ShouldEqual, 9)
		So(bus.Snapshot()[0].LastEventAt.IsZero(), ShouldBeFalse)

		stopBus(t, bus, cancel, done)
	})
}

// TestChannelWatchCompacted 覆盖 revision 压缩：回退全量收敛并以最新 revision 继续监听。
func TestChannelWatchCompacted(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test channel watch compacted fallback", t, func() {
		fake := newFakeTransport()
		fake.revision = 3
		rec := newFakeReconciler("rbac")
		bus := New(nil, logger, "web-1", "web")
		bus.transport = fake
		bus.watchRetry = time.Millisecond
		So(bus.Bind(NewBinding(ScopeRBAC, rec, WithoutResync(), WithCoalesceWindow(time.Millisecond))), ShouldBeNil)
		cancel, done := runBus(bus)

		So(waitFor(func() bool { return fake.watchCount() == 1 }, 3*time.Second), ShouldBeTrue)
		fake.setRevision(30)
		fake.failStream(0, errCompacted)
		So(waitFor(func() bool { return fake.watchCount() == 2 }, 3*time.Second), ShouldBeTrue)
		So(rec.calls(""), ShouldEqual, 2)
		So(fake.watchRev(1), ShouldEqual, 31)

		stopBus(t, bus, cancel, done)
	})
}

// TestChannelCoalesce 覆盖合并窗口：窗口内同一键的多个事件只收敛一次。
func TestChannelCoalesce(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test channel coalesce window", t, func() {
		fake := newFakeTransport()
		rec := newFakeReconciler("tagrule")
		bus := New(nil, logger, "web-1", "web")
		bus.transport = fake
		So(bus.Bind(NewBinding(ScopeTagRule, rec, WithoutResync(), WithCoalesceWindow(50*time.Millisecond))), ShouldBeNil)
		cancel, done := runBus(bus)
		So(waitFor(func() bool { return fake.watchCount() == 1 }, 3*time.Second), ShouldBeTrue)

		stream := fake.stream(0)
		envelope := encodeEnvelope(t, Envelope{Scope: ScopeTagRule, Key: "tenant/model"})
		stream <- putEvent(1, envelope)
		stream <- putEvent(2, envelope)
		stream <- putEvent(3, envelope)
		So(waitFor(func() bool { return rec.calls("tenant/model") >= 1 }, 3*time.Second), ShouldBeTrue)
		// 合并窗口覆盖全部三个事件，同一键只收敛一次
		time.Sleep(100 * time.Millisecond)
		So(rec.calls("tenant/model"), ShouldEqual, 1)
		So(rec.calls(""), ShouldEqual, 1)

		stopBus(t, bus, cancel, done)
	})
}

// TestChannelQueueFold 覆盖队列积压折叠：积压超过上限时折叠为一次全量收敛。
func TestChannelQueueFold(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test channel queue fold to full signal", t, func() {
		rec := newFakeReconciler("ai")
		bus := New(nil, logger, "web-1", "web")
		So(bus.Bind(NewBinding(ScopeAI, rec, WithoutResync(), WithCoalesceWindow(time.Millisecond))), ShouldBeNil)
		ch, ok := bus.channel(ScopeAI)
		So(ok, ShouldBeTrue)
		for i := 0; i < signalBuffer+1; i++ {
			ch.enqueue(fmt.Sprintf("key-%d", i))
		}
		So(ch.snapshot().PendingKeys, ShouldBeGreaterThan, 0)

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go ch.processLoop(ctx)
		So(waitFor(func() bool { return rec.calls("") == 1 }, 3*time.Second), ShouldBeTrue)
	})
}

// TestChannelRetryDegrade 覆盖重试耗尽后降级为全量收敛并保持 degraded。
func TestChannelRetryDegrade(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test channel retry and degrade", t, func() {
		fake := newFakeTransport()
		rec := newFakeReconciler("ai")
		rec.setErrFor(func(string) error { return errors.New("rebuild failed") })
		bus := New(nil, logger, "worker-1", "worker")
		bus.transport = fake
		bus.retryBase = time.Millisecond
		bus.retryCap = 2 * time.Millisecond
		bus.retryAttempts = 3
		So(bus.Bind(NewBinding(ScopeAI, rec, WithoutResync(), WithCoalesceWindow(time.Millisecond))), ShouldBeNil)
		cancel, done := runBus(bus)
		So(waitFor(func() bool { return fake.watchCount() == 1 }, 3*time.Second), ShouldBeTrue)

		stream := fake.stream(0)
		stream <- putEvent(2, encodeEnvelope(t, Envelope{Scope: ScopeAI, Key: "kind/name"}))
		// 首轮全量 1 次 + 精准收敛 3 次重试 + 降级全量 1 次，全部失败
		So(waitFor(func() bool { return rec.calls("kind/name") == 3 && rec.calls("") == 2 }, 3*time.Second), ShouldBeTrue)
		status := bus.Snapshot()[0]
		So(status.Degraded, ShouldBeTrue)
		So(status.ConsecutiveErr, ShouldEqual, 5)
		So(status.Failures, ShouldEqual, 5)
		So(status.LastError, ShouldEqual, "rebuild failed")

		// 失败不中断 watch 循环：后续事件仍被处理
		stream <- putEvent(3, encodeEnvelope(t, Envelope{Scope: ScopeAI, Key: "kind/other"}))
		So(waitFor(func() bool { return rec.calls("kind/other") == 3 }, 3*time.Second), ShouldBeTrue)

		stopBus(t, bus, cancel, done)
	})
}

// TestChannelRetryRecover 覆盖降级全量成功后解除降级。
func TestChannelRetryRecover(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test channel degrade recovery", t, func() {
		fake := newFakeTransport()
		rec := newFakeReconciler("tagrule")
		rec.setErrFor(func(key string) error {
			if key == "" {
				return nil
			}
			return errors.New("invalidate failed")
		})
		bus := New(nil, logger, "web-1", "web")
		bus.transport = fake
		bus.retryBase = time.Millisecond
		bus.retryCap = 2 * time.Millisecond
		bus.retryAttempts = 2
		So(bus.Bind(NewBinding(ScopeTagRule, rec, WithoutResync(), WithCoalesceWindow(time.Millisecond))), ShouldBeNil)
		cancel, done := runBus(bus)
		So(waitFor(func() bool { return fake.watchCount() == 1 }, 3*time.Second), ShouldBeTrue)

		fake.stream(0) <- putEvent(2, encodeEnvelope(t, Envelope{Scope: ScopeTagRule, Key: "tenant/model"}))
		So(waitFor(func() bool {
			status := bus.Snapshot()[0]
			return rec.calls("tenant/model") == 2 && status.LastResyncAt.After(time.Time{}) && !status.Degraded
		}, 3*time.Second), ShouldBeTrue)
		status := bus.Snapshot()[0]
		So(rec.calls(""), ShouldEqual, 2)
		So(status.ConsecutiveErr, ShouldEqual, 0)
		So(status.LastError, ShouldEqual, "")
		So(status.Degraded, ShouldBeFalse)

		stopBus(t, bus, cancel, done)
	})
}

// TestChannelPeriodicResync 覆盖周期兜底：无事件也会按周期执行全量收敛。
func TestChannelPeriodicResync(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test channel periodic resync", t, func() {
		rec := newFakeReconciler("rbac")
		bus := New(nil, logger, "web-1", "web")
		So(bus.Bind(NewBinding(ScopeRBAC, rec,
			WithResyncEvery(10*time.Millisecond),
			WithCoalesceWindow(time.Millisecond),
		)), ShouldBeNil)
		cancel, done := runBus(bus)
		So(waitFor(func() bool { return rec.calls("") >= 3 }, 3*time.Second), ShouldBeTrue)
		stopBus(t, bus, cancel, done)
	})
}

// TestChannelUnparsableEvent 覆盖无法解析的事件负载：按全量信号收敛，不中断监听。
func TestChannelUnparsableEvent(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test channel unparsable event", t, func() {
		fake := newFakeTransport()
		rec := newFakeReconciler("apitree")
		bus := New(nil, logger, "worker-1", "worker")
		bus.transport = fake
		So(bus.Bind(NewBinding(ScopeAPITree, rec, WithoutResync(), WithCoalesceWindow(time.Millisecond))), ShouldBeNil)
		cancel, done := runBus(bus)
		So(waitFor(func() bool { return fake.watchCount() == 1 }, 3*time.Second), ShouldBeTrue)

		fake.stream(0) <- putEvent(2, []byte("not-json"))
		So(waitFor(func() bool { return rec.calls("") == 2 }, 3*time.Second), ShouldBeTrue)

		stopBus(t, bus, cancel, done)
	})
}
