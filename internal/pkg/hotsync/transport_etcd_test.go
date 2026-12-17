package hotsync

import (
	// 标准库
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	// 第三方
	clientv3 "go.etcd.io/etcd/client/v3"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// newEtcdTestTransport 连接测试 etcd 并返回适配层实例、原始客户端与本次测试专属键前缀。
// 未启用集成测试或 etcd 不可达时跳过；端点默认 127.0.0.1:2379，
// 可用 ZKI_ETCD_TEST_ENDPOINTS（逗号分隔）覆盖。
//
// 该测试用于校验 etcd 适配层与包内 fake 的语义一致性：fake 能模拟续传、合并与重试，
// 但无法证明 clientv3 的响应转换（revision、租约、压缩错误）实现正确。
func newEtcdTestTransport(t *testing.T) (transport, *etcd.EtcdClient, string) {
	t.Helper()
	if !testdb.IntegrationEnabled() {
		t.Skip("integration test skipped: etcd required; set ZKI_TEST_INTEGRATION=1 and ZKI_ETCD_TEST_ENDPOINTS to run it")
	}
	endpoints := []string{"127.0.0.1:2379"}
	if raw := os.Getenv("ZKI_ETCD_TEST_ENDPOINTS"); raw != "" {
		endpoints = strings.Split(raw, ",")
	}
	client, err := clientv3.New(clientv3.Config{Endpoints: endpoints, DialTimeout: 3 * time.Second})
	if err != nil {
		t.Fatalf("connect test etcd failed: %v", err)
	}
	probeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := client.Get(probeCtx, "/"); err != nil {
		_ = client.Close()
		t.Skipf("test etcd %v not reachable: %v", endpoints, err)
	}
	prefix := fmt.Sprintf("/hotsync-test-%d/", time.Now().UnixNano())
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if _, err := client.Delete(cleanupCtx, prefix, clientv3.WithPrefix()); err != nil {
			t.Logf("cleanup test prefix failed: %v", err)
		}
		_ = client.Close()
	})
	return &etcdTransport{client: client}, client, prefix
}

// TestEtcdTransportPutWatchLease 校验适配层在真实 etcd 上的写入、revision、watch 与租约语义：
// Put 返回的 revision 必须等于后续 watch 事件的 ModRevision，租约撤销后状态键必须消失。
func TestEtcdTransportPutWatchLease(t *testing.T) {
	tr, client, prefix := newEtcdTestTransport(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	key := prefix + "change"
	payload := `{"scope":"rbac","key":"tenant/model"}`
	rev, err := tr.Put(ctx, key, payload)
	if err != nil {
		t.Fatalf("put key failed: %v", err)
	}
	if rev <= 0 {
		t.Fatalf("put returned non-positive revision %d", rev)
	}
	if got, err := tr.Revision(ctx, key); err != nil {
		t.Fatalf("read revision failed: %v", err)
	} else if got != rev {
		t.Fatalf("Revision() = %d, want put revision %d", got, rev)
	}

	stream := tr.Watch(ctx, key, rev)
	resp, err := stream.Next(ctx)
	if err != nil {
		t.Fatalf("watch next failed: %v", err)
	}
	if resp.rev < rev {
		t.Fatalf("watch response revision = %d, want >= %d", resp.rev, rev)
	}
	if len(resp.events) != 1 {
		t.Fatalf("watch events = %d, want 1", len(resp.events))
	}
	if got := string(resp.events[0].value); got != payload {
		t.Fatalf("watch event value = %q, want %q", got, payload)
	}
	if resp.events[0].rev != rev {
		t.Fatalf("watch event ModRevision = %d, want put revision %d", resp.events[0].rev, rev)
	}

	lease, err := tr.GrantLease(ctx, 5)
	if err != nil {
		t.Fatalf("grant lease failed: %v", err)
	}
	statusKey := prefix + "status"
	if err := tr.PutWithLease(ctx, statusKey, "ok", lease); err != nil {
		t.Fatalf("put with lease failed: %v", err)
	}

	keepAliveCtx, stopKeepAlive := context.WithCancel(ctx)
	keepAliveDone := make(chan error, 1)
	go func() {
		keepAliveDone <- tr.KeepAlive(keepAliveCtx, lease)
	}()
	time.Sleep(50 * time.Millisecond)
	stopKeepAlive()
	select {
	case err := <-keepAliveDone:
		if err != nil {
			t.Fatalf("keepalive returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("keepalive did not stop after context cancel")
	}

	if err := tr.RevokeLease(ctx, lease); err != nil {
		t.Fatalf("revoke lease failed: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		rsp, err := client.Get(ctx, statusKey)
		if err != nil {
			t.Fatalf("get status key failed: %v", err)
		}
		if len(rsp.Kvs) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("status key still exists after lease revoke")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestEtcdTransportCompactedMapping 校验压缩错误映射：从已被压缩的 revision 建立 watch 时，
// 适配层必须返回 errCompacted，供上层回退全量收敛。
//
// etcd 的 compaction 是集群级操作，会清理所有客户端的历史 revision，因此默认跳过；
// 只有显式设置 ZKI_ETCD_TEST_COMPACT=1 并在专用测试集群上运行时才执行。
func TestEtcdTransportCompactedMapping(t *testing.T) {
	if os.Getenv("ZKI_ETCD_TEST_COMPACT") != "1" {
		t.Skip("compaction test skipped: set ZKI_ETCD_TEST_COMPACT=1 against a dedicated etcd")
	}
	tr, client, prefix := newEtcdTestTransport(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	key := prefix + "change"
	rev, err := tr.Put(ctx, key, "v")
	if err != nil {
		t.Fatalf("put key failed: %v", err)
	}
	if _, err := client.Compact(ctx, rev); err != nil {
		t.Fatalf("compact revision %d failed: %v", rev, err)
	}
	stream := tr.Watch(ctx, key, 1)
	_, err = stream.Next(ctx)
	if !errors.Is(err, errCompacted) {
		t.Fatalf("watch from compacted revision error = %v, want errCompacted", err)
	}
}
