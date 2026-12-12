package hotsync

import (
	// 标准库
	"context"
	"encoding/json"
	"testing"
	"time"

	// 第三方
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// runBus 在后台启动总线，返回取消函数与 Start 返回通道。
func runBus(bus *Bus) (context.CancelFunc, <-chan error) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- bus.Start(ctx)
	}()
	return cancel, done
}

// stopBus 取消总线上下文并等待 Start 退出，随后执行关闭。
func stopBus(t *testing.T, bus *Bus, cancel context.CancelFunc, done <-chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("bus start returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bus start did not return after context cancel")
	}
	if err := bus.Shutdown(context.Background()); err != nil {
		t.Fatalf("bus shutdown failed: %v", err)
	}
}

// TestBusBindValidation 覆盖绑定的启动期校验：重复 scope、非法绑定与启动后绑定。
func TestBusBindValidation(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test Bus Bind validation", t, func() {
		Convey("同一批次内重复 scope 返回错误且不生效", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("rbac")
			err := bus.Bind(
				NewBinding(ScopeRBAC, rec),
				NewBinding(ScopeRBAC, rec),
			)
			So(err, ShouldNotBeNil)
			So(bus.Snapshot(), ShouldBeEmpty)
		})

		Convey("与已绑定 scope 重复返回错误", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding(ScopeRBAC, rec)), ShouldBeNil)
			So(bus.Bind(NewBinding(ScopeRBAC, rec)), ShouldNotBeNil)
			So(bus.Snapshot(), ShouldHaveLength, 1)
		})

		Convey("Reconciler 为空的绑定返回错误", func() {
			bus := New(nil, logger, "web-1", "web")
			So(bus.Bind(NewBinding(ScopeRBAC, nil)), ShouldNotBeNil)
			So(bus.Snapshot(), ShouldBeEmpty)
		})

		Convey("scope 为空或未注册的绑定返回错误", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding("", rec)), ShouldNotBeNil)
			So(bus.Bind(NewBinding(Scope("unknown"), rec)), ShouldNotBeNil)
		})

		Convey("启动之后禁止绑定", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding(ScopeRBAC, rec, WithoutResync())), ShouldBeNil)
			cancel, done := runBus(bus)
			// 首轮全量收敛在 start 内同步执行，以其完成判定启动已完成
			So(waitFor(func() bool { return rec.calls("") == 1 }, 3*time.Second), ShouldBeTrue)
			So(bus.Bind(NewBinding(ScopeAI, newFakeReconciler("ai"))), ShouldNotBeNil)
			stopBus(t, bus, cancel, done)
		})

		Convey("重复启动返回错误", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding(ScopeRBAC, rec, WithoutResync())), ShouldBeNil)
			cancel, done := runBus(bus)
			So(waitFor(func() bool { return rec.calls("") == 1 }, 3*time.Second), ShouldBeTrue)
			So(bus.Start(context.Background()), ShouldNotBeNil)
			stopBus(t, bus, cancel, done)
		})
	})
}

// TestBusStartInitialResync 覆盖首轮全量收敛：成功记录时间，失败仅标记降级且不阻断启动。
func TestBusStartInitialResync(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test Bus Start initial resync", t, func() {
		Convey("首轮收敛成功并记录兜底时间与订阅者数量", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding(ScopeRBAC, rec, WithoutResync())), ShouldBeNil)
			cancel, done := runBus(bus)
			So(waitFor(func() bool { return rec.calls("") == 1 }, 3*time.Second), ShouldBeTrue)
			statuses := bus.Snapshot()
			So(statuses, ShouldHaveLength, 1)
			So(statuses[0].Scope, ShouldEqual, ScopeRBAC)
			So(statuses[0].Role, ShouldEqual, "web")
			So(statuses[0].Subscribers, ShouldEqual, 1)
			So(statuses[0].Degraded, ShouldBeFalse)
			So(statuses[0].LastResyncAt.IsZero(), ShouldBeFalse)
			stopBus(t, bus, cancel, done)
		})

		Convey("首轮收敛失败只标记降级并继续运行", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("rbac")
			rec.setErrFor(func(string) error { return errors.New("db down") })
			So(bus.Bind(NewBinding(ScopeRBAC, rec, WithoutResync())), ShouldBeNil)
			cancel, done := runBus(bus)
			So(waitFor(func() bool { return rec.calls("") == 1 }, 3*time.Second), ShouldBeTrue)
			statuses := bus.Snapshot()
			So(statuses, ShouldHaveLength, 1)
			So(statuses[0].Degraded, ShouldBeTrue)
			So(statuses[0].ConsecutiveErr, ShouldEqual, 1)
			So(statuses[0].LastError, ShouldEqual, "db down")
			stopBus(t, bus, cancel, done)
		})

		Convey("无 etcd 客户端时跳过 watch 与心跳但仍执行首轮收敛", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding(ScopeRBAC, rec, WithoutResync())), ShouldBeNil)
			cancel, done := runBus(bus)
			So(waitFor(func() bool { return rec.calls("") == 1 }, 3*time.Second), ShouldBeTrue)
			stopBus(t, bus, cancel, done)
			So(rec.calls(""), ShouldEqual, 1)
		})
	})
}

// TestBusPublish 覆盖写路径：本地收敛失败上抛且不广播，成功时广播并记录审计。
func TestBusPublish(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test Bus Publish", t, func() {
		Convey("本地收敛失败直接返回错误且不写事件键", func() {
			fake := newFakeTransport()
			bus := New(nil, logger, "web-1", "web")
			bus.transport = fake
			rec := newFakeReconciler("tagrule")
			rec.setErrFor(func(string) error { return errors.New("compile failed") })
			So(bus.Bind(NewBinding(ScopeTagRule, rec)), ShouldBeNil)
			err := bus.Publish(context.Background(), ScopeTagRule, "tenant-a", "tenant-a/model", "tag-rule-updated")
			So(err, ShouldNotBeNil)
			So(fake.putCount(), ShouldEqual, 0)
			So(rec.calls("tenant-a/model"), ShouldEqual, 1)
		})

		Convey("本地收敛成功后广播并记录审计", func() {
			fake := newFakeTransport()
			audit := &fakeAuditSink{}
			bus := New(nil, logger, "web-1", "web", WithAuditSink(audit))
			bus.transport = fake
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding(ScopeRBAC, rec)), ShouldBeNil)
			So(bus.Publish(context.Background(), ScopeRBAC, "tenant-a", "", "role-updated"), ShouldBeNil)
			So(rec.calls(""), ShouldEqual, 1)
			payload, ok := fake.value(ChangeKey(ScopeRBAC))
			So(ok, ShouldBeTrue)
			envelope, err := decodeEnvelope([]byte(payload))
			So(err, ShouldBeNil)
			So(envelope.Scope, ShouldEqual, ScopeRBAC)
			So(envelope.Tenant, ShouldEqual, "tenant-a")
			So(envelope.Key, ShouldEqual, "")
			So(envelope.Source, ShouldEqual, "web-1")
			So(envelope.Reason, ShouldEqual, "role-updated")
			So(envelope.At.IsZero(), ShouldBeFalse)
			So(audit.count(), ShouldEqual, 1)
			recorded, role := audit.last()
			So(role, ShouldEqual, "web")
			So(recorded.Tenant, ShouldEqual, "tenant-a")
			So(recorded.Rev, ShouldEqual, 1)
		})

		Convey("本地收敛失败时写入 revision 仍用于审计", func() {
			fake := newFakeTransport()
			audit := &fakeAuditSink{}
			bus := New(nil, logger, "web-1", "worker", WithAuditSink(audit))
			bus.transport = fake
			So(bus.Bind(NewBinding(ScopeAPITree, newFakeReconciler("apitree"))), ShouldBeNil)
			So(bus.Publish(context.Background(), ScopeAPITree, "", "batch-1", "snapshot"), ShouldBeNil)
			payload, ok := fake.value(ChangeKey(ScopeAPITree))
			So(ok, ShouldBeTrue)
			envelope, err := decodeEnvelope([]byte(payload))
			So(err, ShouldBeNil)
			// 平台级变更：租户留空串，面板按「平台级」展示
			So(envelope.Tenant, ShouldEqual, "")
			recorded, _ := audit.last()
			So(recorded.Tenant, ShouldEqual, "")
			So(recorded.Rev, ShouldEqual, fake.snapshotRevision())
		})

		Convey("未绑定 scope 时退化为仅广播", func() {
			fake := newFakeTransport()
			bus := New(nil, logger, "cli-1", "cli")
			bus.transport = fake
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding(ScopeTagRule, rec)), ShouldBeNil)
			So(bus.Publish(context.Background(), ScopeRBAC, "", "", "cli-sync"), ShouldBeNil)
			So(rec.all(), ShouldBeEmpty)
			_, ok := fake.value(ChangeKey(ScopeRBAC))
			So(ok, ShouldBeTrue)
		})

		Convey("广播失败只累计状态并返回 nil", func() {
			fake := newFakeTransport()
			fake.putErr = errors.New("etcd unavailable")
			bus := New(nil, logger, "web-1", "web")
			bus.transport = fake
			So(bus.Bind(NewBinding(ScopeRBAC, newFakeReconciler("rbac"))), ShouldBeNil)
			So(bus.Publish(context.Background(), ScopeRBAC, "", "", "role-updated"), ShouldBeNil)
			statuses := bus.Snapshot()
			So(statuses, ShouldHaveLength, 1)
			So(statuses[0].Failures, ShouldEqual, 1)
			So(statuses[0].LastError, ShouldContainSubstring, "etcd unavailable")
		})

		Convey("未注册 scope 返回错误", func() {
			bus := New(nil, logger, "web-1", "web")
			bus.transport = newFakeTransport()
			So(bus.Publish(context.Background(), Scope("unknown"), "", "", ""), ShouldNotBeNil)
		})
	})
}

// TestBusBroadcast 覆盖仅广播路径：返回广播错误，且不要求绑定与启动。
func TestBusBroadcast(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test Bus Broadcast", t, func() {
		Convey("写入事件键并返回 nil", func() {
			fake := newFakeTransport()
			bus := New(nil, logger, "cli-1", "cli")
			bus.transport = fake
			So(bus.Broadcast(context.Background(), ScopeRBAC, "", "", "cli-sync"), ShouldBeNil)
			payload, ok := fake.value(ChangeKey(ScopeRBAC))
			So(ok, ShouldBeTrue)
			envelope, err := decodeEnvelope([]byte(payload))
			So(err, ShouldBeNil)
			So(envelope.Reason, ShouldEqual, "cli-sync")
			So(envelope.Source, ShouldEqual, "cli-1")
			// CLI 全量重建属平台级变更，租户留空
			So(envelope.Tenant, ShouldEqual, "")
		})

		Convey("租户级广播把租户写入负载", func() {
			fake := newFakeTransport()
			bus := New(nil, logger, "cli-1", "cli")
			bus.transport = fake
			So(bus.Broadcast(context.Background(), ScopeDatasource, "tenant-a", "tenant-a/redis-1", "demo-inject"), ShouldBeNil)
			payload, ok := fake.value(ChangeKey(ScopeDatasource))
			So(ok, ShouldBeTrue)
			envelope, err := decodeEnvelope([]byte(payload))
			So(err, ShouldBeNil)
			So(envelope.Tenant, ShouldEqual, "tenant-a")
			So(envelope.Key, ShouldEqual, "tenant-a/redis-1")
			// 事件键仍为每 scope 单键，租户不参与键布局
			So(fake.putCount(), ShouldEqual, 1)
		})

		Convey("广播失败返回错误", func() {
			fake := newFakeTransport()
			fake.putErr = errors.New("etcd unavailable")
			bus := New(nil, logger, "cli-1", "cli")
			bus.transport = fake
			So(bus.Broadcast(context.Background(), ScopeRBAC, "", "", "cli-sync"), ShouldNotBeNil)
		})

		Convey("未注册 scope 返回错误", func() {
			bus := New(nil, logger, "cli-1", "cli")
			bus.transport = newFakeTransport()
			So(bus.Broadcast(context.Background(), Scope("unknown"), "", "", ""), ShouldNotBeNil)
		})

		Convey("无 etcd 客户端返回错误", func() {
			bus := New(nil, logger, "cli-1", "cli")
			So(bus.Broadcast(context.Background(), ScopeRBAC, "", "", ""), ShouldNotBeNil)
		})
	})
}

// TestBusResync 覆盖手动全量收敛：未绑定返回错误，绑定后执行并记录兜底时间。
func TestBusResync(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test Bus Resync", t, func() {
		Convey("未绑定 scope 返回错误", func() {
			bus := New(nil, logger, "web-1", "web")
			So(bus.Resync(context.Background(), ScopeAI), ShouldNotBeNil)
		})

		Convey("已绑定 scope 执行全量收敛", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("ai")
			So(bus.Bind(NewBinding(ScopeAI, rec, WithoutResync())), ShouldBeNil)
			So(bus.Resync(context.Background(), ScopeAI), ShouldBeNil)
			So(rec.calls(""), ShouldEqual, 1)
			statuses := bus.Snapshot()
			So(statuses, ShouldHaveLength, 1)
			So(statuses[0].LastResyncAt.IsZero(), ShouldBeFalse)
		})

		Convey("收敛失败返回错误并保持降级", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("ai")
			rec.setErrFor(func(string) error { return errors.New("rebuild failed") })
			So(bus.Bind(NewBinding(ScopeAI, rec, WithoutResync())), ShouldBeNil)
			So(bus.Resync(context.Background(), ScopeAI), ShouldNotBeNil)
			So(bus.Snapshot()[0].Degraded, ShouldBeTrue)
		})
	})
}

// TestBusSnapshotSorted 覆盖状态快照按 scope 字典序排序。
func TestBusSnapshotSorted(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test Bus Snapshot ordering", t, func() {
		bus := New(nil, logger, "web-1", "web")
		So(bus.Bind(
			NewBinding(ScopeTagRule, newFakeReconciler("tagrule"), WithoutResync()),
			NewBinding(ScopeAPITree, newFakeReconciler("apitree"), WithoutResync()),
			NewBinding(ScopeDatasource, newFakeReconciler("datasource"), WithoutResync()),
		), ShouldBeNil)
		statuses := bus.Snapshot()
		So(statuses, ShouldHaveLength, 3)
		So(statuses[0].Scope, ShouldEqual, ScopeAPITree)
		So(statuses[1].Scope, ShouldEqual, ScopeDatasource)
		So(statuses[2].Scope, ShouldEqual, ScopeTagRule)
	})
}

// TestBusShutdown 覆盖关闭幂等与状态键清理。
func TestBusShutdown(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test Bus Shutdown", t, func() {
		Convey("未启动时关闭无副作用", func() {
			bus := New(nil, logger, "web-1", "web")
			So(bus.Shutdown(context.Background()), ShouldBeNil)
			So(bus.Shutdown(context.Background()), ShouldBeNil)
		})

		Convey("重复关闭幂等", func() {
			bus := New(nil, logger, "web-1", "web")
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding(ScopeRBAC, rec, WithoutResync())), ShouldBeNil)
			cancel, done := runBus(bus)
			So(waitFor(func() bool { return rec.calls("") == 1 }, 3*time.Second), ShouldBeTrue)
			cancel()
			select {
			case err := <-done:
				So(err, ShouldBeNil)
			case <-time.After(5 * time.Second):
				t.Fatal("bus start did not return after context cancel")
			}
			So(bus.Shutdown(context.Background()), ShouldBeNil)
			So(bus.Shutdown(context.Background()), ShouldBeNil)
			So(bus.Snapshot()[0].Subscribers, ShouldEqual, 0)
		})

		Convey("带 transport 时连续关闭两次不 panic 且不阻塞", func() {
			fake := newFakeTransport()
			bus := New(nil, logger, "web-1", "web", WithHeartbeat(5*time.Millisecond, 30*time.Second))
			bus.transport = fake
			So(bus.Bind(NewBinding(ScopeRBAC, newFakeReconciler("rbac"), WithoutResync())), ShouldBeNil)
			cancel, done := runBus(bus)
			key := StatusKey("web-1", ScopeRBAC)
			So(waitFor(func() bool {
				_, ok := fake.value(key)
				return ok
			}, 3*time.Second), ShouldBeTrue)
			cancel()
			select {
			case err := <-done:
				So(err, ShouldBeNil)
			case <-time.After(5 * time.Second):
				t.Fatal("bus start did not return after context cancel")
			}

			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			So(func() { _ = bus.Shutdown(shutdownCtx) }, ShouldNotPanic)
			So(bus.Shutdown(shutdownCtx), ShouldBeNil)
			So(fake.deleted, ShouldContain, key)
		})
	})
}

// TestBusHeartbeat 覆盖状态心跳写入与关闭清理。
func TestBusHeartbeat(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test Bus status heartbeat", t, func() {
		fake := newFakeTransport()
		bus := New(nil, logger, "web-1", "web", WithHeartbeat(5*time.Millisecond, 30*time.Second))
		bus.transport = fake
		So(bus.Bind(NewBinding(ScopeRBAC, newFakeReconciler("rbac"), WithoutResync())), ShouldBeNil)
		cancel, done := runBus(bus)
		key := StatusKey("web-1", ScopeRBAC)
		So(waitFor(func() bool {
			_, ok := fake.value(key)
			return ok
		}, 3*time.Second), ShouldBeTrue)
		payload, _ := fake.value(key)
		var status ChannelStatus
		So(json.Unmarshal([]byte(payload), &status), ShouldBeNil)
		So(status.Scope, ShouldEqual, ScopeRBAC)
		So(status.Role, ShouldEqual, "web")

		cancel()
		select {
		case err := <-done:
			So(err, ShouldBeNil)
		case <-time.After(5 * time.Second):
			t.Fatal("bus start did not return after context cancel")
		}
		So(bus.Shutdown(context.Background()), ShouldBeNil)
		So(fake.revoked, ShouldResemble, []leaseID{fake.leaseID})
		So(fake.deleted, ShouldContain, key)
	})
}

// TestBusName 覆盖服务名称。
func TestBusName(t *testing.T) {
	Convey("Test Bus Name", t, func() {
		So(New(nil, nil, "web-1", "web").Name(), ShouldEqual, "hotsync")
	})
}

// TestMetricsWiring 覆盖指标接线在无 OTEL 导出环境下的安全性：仪器创建、记录与空指标均不 panic。
func TestMetricsWiring(t *testing.T) {
	logger := newTestLogger(t)

	Convey("Test metrics wiring without OTEL", t, func() {
		Convey("空指标记录不 panic", func() {
			ctx := context.Background()
			var nilMetrics *metrics
			So(func() {
				nilMetrics.recordEvent(ctx, ScopeRBAC, eventBroadcast)
				nilMetrics.recordReconcile(ctx, ScopeRBAC, time.Millisecond)
				nilMetrics.recordLag(ctx, ScopeRBAC, 1)
				nilMetrics.recordDegraded(ctx, ScopeRBAC, true)
			}, ShouldNotPanic)
		})

		Convey("写路径与收敛路径的记录不 panic", func() {
			fake := newFakeTransport()
			bus := New(nil, logger, "web-1", "web")
			bus.transport = fake
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding(ScopeRBAC, rec, WithoutResync())), ShouldBeNil)
			So(func() {
				_ = bus.Publish(context.Background(), ScopeRBAC, "tenant-a", "tenant-a", "role-updated")
				_ = bus.Resync(context.Background(), ScopeRBAC)
				_ = bus.Broadcast(context.Background(), ScopeRBAC, "tenant-a", "tenant-a", "cli-sync")
			}, ShouldNotPanic)

			// 广播失败与收敛失败同样要经过指标记录分支
			fake.putErr = errors.New("etcd unavailable")
			rec.setErrFor(func(string) error { return errors.New("rebuild failed") })
			So(func() {
				_ = bus.Broadcast(context.Background(), ScopeRBAC, "", "tenant-a", "cli-sync")
				_ = bus.Resync(context.Background(), ScopeRBAC)
			}, ShouldNotPanic)
			So(bus.Snapshot()[0].Degraded, ShouldBeTrue)
		})

		Convey("落后量在起点未知时跳过", func() {
			fake := newFakeTransport()
			bus := New(nil, logger, "web-1", "web")
			bus.transport = fake
			rec := newFakeReconciler("rbac")
			So(bus.Bind(NewBinding(ScopeRBAC, rec, WithoutResync(), WithCoalesceWindow(time.Millisecond))), ShouldBeNil)
			cancel, done := runBus(bus)
			So(waitFor(func() bool { return fake.watchCount() == 1 }, 3*time.Second), ShouldBeTrue)

			fake.stream(0) <- putEvent(4, encodeEnvelope(t, Envelope{Scope: ScopeRBAC, Key: "tenant/model"}))
			So(waitFor(func() bool { return rec.calls("tenant/model") == 1 }, 3*time.Second), ShouldBeTrue)
			ch, ok := bus.channel(ScopeRBAC)
			So(ok, ShouldBeTrue)
			So(ch.snapshot().AppliedRev, ShouldEqual, 4)
			stopBus(t, bus, cancel, done)
		})
	})
}
