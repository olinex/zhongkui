package recognizer

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	clientv3 "go.etcd.io/etcd/client/v3"

	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// newEtcdTestClient 连接测试 etcd，未启用集成测试或 etcd 不可达时跳过用例。
// 端点默认取本机 127.0.0.1:2379，可用 ZKI_ETCD_TEST_ENDPOINTS（逗号分隔）覆盖。
func newEtcdTestClient(t *testing.T) *etcd.EtcdClient {
	t.Helper()
	if !testdb.IntegrationEnabled() {
		t.Skipf("integration test skipped: etcd required; set ZKI_TEST_INTEGRATION=1 and ZKI_ETCD_TEST_ENDPOINTS to run it")
	}
	endpoints := []string{"127.0.0.1:2379"}
	if raw := os.Getenv("ZKI_ETCD_TEST_ENDPOINTS"); raw != "" {
		endpoints = strings.Split(raw, ",")
	}
	client, err := clientv3.New(clientv3.Config{Endpoints: endpoints, DialTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("connect test etcd failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := client.Get(ctx, snapshotRoot()); err != nil {
		_ = client.Close()
		t.Skipf("test etcd %v not reachable: %v", endpoints, err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// isolateSnapshotPrefix 把快照键根前缀替换为本次测试专属前缀，用例结束后清理并还原。
func isolateSnapshotPrefix(t *testing.T, client *etcd.EtcdClient) {
	t.Helper()
	previous := snapshotPrefix
	snapshotPrefix = fmt.Sprintf("apitree-test-%d/", time.Now().UnixNano())
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := client.Delete(ctx, snapshotRoot(), clientv3.WithPrefix()); err != nil {
			t.Logf("cleanup test prefix failed: %v", err)
		}
		snapshotPrefix = previous
	})
}

// newLockTestRefresher 构造只用于锁/屏障逻辑的刷新器（不涉及数据库与识别器）。
func newLockTestRefresher(t *testing.T, client *etcd.EtcdClient, memberID string, lockTTL, barrierTimeout time.Duration) *SnapshotRefresher {
	t.Helper()
	logger, err := logging.NewDebugLogger()
	if err != nil {
		t.Fatalf("create logger failed: %v", err)
	}
	return &SnapshotRefresher{
		cfg: &Config{
			LockTTL:        lockTTL,
			BarrierTimeout: barrierTimeout,
		},
		client:   client,
		memberID: memberID,
		logger:   logger,
	}
}

// newTestBatch 返回本次测试专属的批次号，避免与其它用例的锁键冲突。
func newTestBatch() uint32 {
	return uint32(time.Now().UnixNano() % 1_000_000_000)
}

// TestSnapshotLockMutualExclusion 验证同一批次并发抢锁时只有一个实例成功。
func TestSnapshotLockMutualExclusion(t *testing.T) {
	Convey("并发抢同一批次快照刷新锁", t, func() {
		client := newEtcdTestClient(t)
		isolateSnapshotPrefix(t, client)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		batch := newTestBatch()

		const workers = 8
		type lockResult struct {
			locked bool
			key    string
			lease  clientv3.LeaseID
		}
		results := make(chan lockResult, workers)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for index := 0; index < workers; index++ {
			wg.Add(1)
			go func(index int) {
				defer wg.Done()
				refresher := newLockTestRefresher(t, client, fmt.Sprintf("member-%d", index), 5*time.Second, 5*time.Second)
				<-start
				locked, key, lease, err := refresher.acquireLock(ctx, batch)
				if err != nil {
					t.Errorf("acquire lock failed: %v", err)
					return
				}
				results <- lockResult{locked: locked, key: key, lease: lease}
			}(index)
		}
		close(start)
		wg.Wait()
		close(results)

		var holder lockResult
		lockedCount := 0
		for result := range results {
			if result.locked {
				lockedCount++
				holder = result
			}
		}
		So(lockedCount, ShouldEqual, 1)
		So(holder.key, ShouldEqual, lockKey(batch))

		// 释放后其它实例应能重新抢到锁
		refresher := newLockTestRefresher(t, client, "member-after-release", 5*time.Second, 5*time.Second)
		_, err := client.Revoke(ctx, holder.lease)
		So(err, ShouldBeNil)
		locked, key, lease, err := refresher.acquireLock(ctx, batch)
		So(err, ShouldBeNil)
		So(locked, ShouldBeTrue)
		So(key, ShouldEqual, lockKey(batch))
		_, _ = client.Revoke(ctx, lease)
	})
}

// TestSnapshotLockWaitReleased 验证抢锁失败方在锁被删除后能继续。
func TestSnapshotLockWaitReleased(t *testing.T) {
	Convey("等待锁释放", t, func() {
		client := newEtcdTestClient(t)
		isolateSnapshotPrefix(t, client)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		batch := newTestBatch()

		holder := newLockTestRefresher(t, client, "member-holder", 5*time.Second, 5*time.Second)
		locked, key, lease, err := holder.acquireLock(ctx, batch)
		So(err, ShouldBeNil)
		So(locked, ShouldBeTrue)

		waiter := newLockTestRefresher(t, client, "member-waiter", 5*time.Second, 5*time.Second)
		waitErr := make(chan error, 1)
		go func() {
			waitErr <- waiter.waitLockReleased(ctx, key)
		}()
		// 持锁方完成加载后删除锁键，等待方应立即返回
		time.Sleep(100 * time.Millisecond)
		_, err = client.Delete(ctx, key)
		So(err, ShouldBeNil)
		So(<-waitErr, ShouldBeNil)

		locked, key, lease, err = waiter.acquireLock(ctx, batch)
		So(err, ShouldBeNil)
		So(locked, ShouldBeTrue)
		So(key, ShouldEqual, lockKey(batch))
		_, _ = client.Revoke(ctx, lease)
	})
}

// TestSnapshotLockWaitTimeout 验证锁长期未释放时等待方按配置超时返回错误。
func TestSnapshotLockWaitTimeout(t *testing.T) {
	Convey("等待锁释放超时", t, func() {
		client := newEtcdTestClient(t)
		isolateSnapshotPrefix(t, client)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		batch := newTestBatch()
		key := lockKey(batch)
		_, err := client.Put(ctx, key, "other-holder")
		So(err, ShouldBeNil)
		defer func() { _, _ = client.Delete(ctx, key) }()

		refresher := newLockTestRefresher(t, client, "member-waiter", 5*time.Second, 200*time.Millisecond)
		startedAt := time.Now()
		waitErr := refresher.waitLockReleased(ctx, key)
		So(waitErr, ShouldNotBeNil)
		So(time.Since(startedAt) >= 200*time.Millisecond, ShouldBeTrue)
	})
}

// TestSnapshotBarrier 验证完成屏障：全部在线实例标记完成后才移除锁与标记。
func TestSnapshotBarrier(t *testing.T) {
	Convey("完成屏障按在线实例数收敛", t, func() {
		client := newEtcdTestClient(t)
		isolateSnapshotPrefix(t, client)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		batch := newTestBatch()

		first := newLockTestRefresher(t, client, "member-first", 30*time.Second, 5*time.Second)
		second := newLockTestRefresher(t, client, "member-second", 30*time.Second, 5*time.Second)
		// 模拟两个在线实例注册
		for _, memberID := range []string{first.memberID, second.memberID} {
			_, err := client.Put(ctx, snapshotRoot()+instanceKeyPrefix+memberID, "test-host")
			So(err, ShouldBeNil)
		}

		locked, key, lease, err := first.acquireLock(ctx, batch)
		So(err, ShouldBeNil)
		So(locked, ShouldBeTrue)
		defer func() { _, _ = client.Revoke(ctx, lease) }()

		// 第一个实例完成：仍有一个实例未完成，锁必须保留
		So(first.markRefreshed(ctx, batch), ShouldBeNil)
		first.finishBarrier(ctx, batch, key)
		lockResp, err := client.Get(ctx, key)
		So(err, ShouldBeNil)
		So(lockResp.Count, ShouldEqual, 1)

		// 第二个实例完成：全部就绪，锁与完成标记被移除
		So(second.markRefreshed(ctx, batch), ShouldBeNil)
		second.finishBarrier(ctx, batch, key)
		lockResp, err = client.Get(ctx, key)
		So(err, ShouldBeNil)
		So(lockResp.Count, ShouldEqual, 0)
		refreshed, err := client.Get(ctx, refreshedPrefix(batch), clientv3.WithPrefix())
		So(err, ShouldBeNil)
		So(refreshed.Count, ShouldEqual, 0)
	})
}

// TestSnapshotLockTTLExpiry 验证持锁实例崩溃后锁键随租约 TTL 自动失效。
func TestSnapshotLockTTLExpiry(t *testing.T) {
	Convey("锁随租约 TTL 自动失效", t, func() {
		client := newEtcdTestClient(t)
		isolateSnapshotPrefix(t, client)
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		batch := newTestBatch()

		crashed := newLockTestRefresher(t, client, "member-crashed", time.Second, 5*time.Second)
		locked, _, _, err := crashed.acquireLock(ctx, batch)
		So(err, ShouldBeNil)
		So(locked, ShouldBeTrue)

		// 崩溃实例不再续约：锁键应在 TTL 后失效，其它实例可重新抢到
		revival := newLockTestRefresher(t, client, "member-revival", 5*time.Second, 5*time.Second)
		deadline := time.Now().Add(10 * time.Second)
		acquired := false
		var lease clientv3.LeaseID
		for time.Now().Before(deadline) {
			locked, _, lease, err = revival.acquireLock(ctx, batch)
			So(err, ShouldBeNil)
			if locked {
				acquired = true
				break
			}
			time.Sleep(200 * time.Millisecond)
		}
		So(acquired, ShouldBeTrue)
		_, _ = client.Revoke(ctx, lease)
	})
}
