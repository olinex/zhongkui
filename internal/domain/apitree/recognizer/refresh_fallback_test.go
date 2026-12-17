package recognizer

import (
	"context"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// TestSnapshotRefresherFallbackResync 验证变更信号丢失（无任何事件送达）时，
// 总线的周期兜底（空键全量收敛）仍能把快照对齐到最新批次并识别新 API。
func TestSnapshotRefresherFallbackResync(t *testing.T) {
	Convey("事件丢失时全量兜底对齐最新批次", t, func() {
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

		firstAt := apithttp.BatchTime(apithttp.BatchOf(time.Now().UTC().Add(-3 * time.Hour)))
		firstBatch := dumpTestTree(t, core, cfg, firstAt, "/users/123")

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started := make(chan error, 1)
		go func() { started <- refresher.Start(ctx) }()

		So(refresher.Reconcile(ctx, ""), ShouldBeNil)
		So(engine.Current(), ShouldNotBeNil)
		So(engine.Current().Batch, ShouldEqual, firstBatch)

		// 新批次只落库、不发布任何变更信号：事件丢失时只能依赖周期兜底（空键全量收敛）
		secondAt := apithttp.BatchTime(apithttp.BatchOf(time.Now().UTC().Add(-2 * time.Hour)))
		secondBatch := dumpTestTree(t, core, cfg, secondAt, "/orders/456")
		So(secondBatch, ShouldNotEqual, firstBatch)
		So(refresher.Reconcile(ctx, ""), ShouldBeNil)
		So(engine.Current().Batch, ShouldEqual, secondBatch)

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
	})
}
