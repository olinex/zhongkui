package recognizer

import (
	"context"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"

	apithttp "zhongkuisec.com/zhongkui/internal/apitree/http"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/testdb"
)

// runFallbackScenario 运行一次兜底轮询场景：
// 启动刷新器 → 首轮对齐初始批次 → 落库新批次但「不广播」→ 断言仍能经周期轮询对齐并识别新 API。
// disableWatcher 为 true 时移除 watcher，模拟 watch 中断/不可用、不再有任何事件送达。
func runFallbackScenario(t *testing.T, disableWatcher bool) {
	t.Helper()
	client := newEtcdTestClient(t)
	isolateSnapshotPrefix(t, client)
	core := testdb.Core(t)

	cfg := runtimeTestConfig(t)
	cfg.RefreshInterval = 200 * time.Millisecond
	cfg.LockJitter = 0
	cfg.LockTTL = 5 * time.Second
	cfg.BarrierTimeout = 5 * time.Second

	logger, err := logging.NewDebugLogger()
	So(err, ShouldBeNil)
	engine := New(cfg)
	refresher := NewSnapshotRefresher(core, logger, cfg, engine, client)
	if disableWatcher {
		refresher.watcher = nil
	}

	firstAt := apithttp.BatchTime(apithttp.BatchOf(time.Now().UTC().Add(-3 * time.Hour)))
	firstBatch := dumpTestTree(t, core, cfg, firstAt, "/users/123")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan error, 1)
	go func() { started <- refresher.Start(ctx) }()

	So(waitUntil(t, 10*time.Second, func() bool {
		current := engine.Current()
		return current != nil && current.Batch == firstBatch
	}), ShouldBeTrue)

	// 新批次只落库、不广播：事件丢失 / watch 不可用时只能依赖周期兜底轮询
	secondAt := apithttp.BatchTime(apithttp.BatchOf(time.Now().UTC().Add(-2 * time.Hour)))
	secondBatch := dumpTestTree(t, core, cfg, secondAt, "/orders/456")
	So(secondBatch, ShouldNotEqual, firstBatch)
	So(waitUntil(t, 10*time.Second, func() bool {
		current := engine.Current()
		return current != nil && current.Batch == secondBatch
	}), ShouldBeTrue)

	result, err := engine.Match(HTTP1Input(newMatchedTransport("/orders/456")))
	So(err, ShouldBeNil)
	So(result.Api, ShouldContainSubstring, "/orders/456")
	So(result.Batch, ShouldEqual, secondBatch)

	cancel()
	select {
	case err := <-started:
		So(err, ShouldBeNil)
	case <-time.After(10 * time.Second):
		t.Error("snapshot refresher did not stop after context canceled")
	}
}

// TestSnapshotRefresherFallbackOnLostEvent 验证广播事件丢失时，周期兜底轮询仍能对齐最新批次。
func TestSnapshotRefresherFallbackOnLostEvent(t *testing.T) {
	Convey("广播事件丢失时兜底轮询对齐最新批次", t, func() {
		runFallbackScenario(t, false)
	})
}

// TestSnapshotRefresherFallbackOnWatchUnavailable 验证 watch 中断/不可用（无任何事件送达）时，
// 周期兜底轮询仍能对齐最新批次并刷新识别结果。
func TestSnapshotRefresherFallbackOnWatchUnavailable(t *testing.T) {
	Convey("watch 不可用时兜底轮询对齐最新批次", t, func() {
		runFallbackScenario(t, true)
	})
}
