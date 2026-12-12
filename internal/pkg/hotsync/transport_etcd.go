package hotsync

import (
	// 标准库
	"context"

	// 第三方
	"go.etcd.io/etcd/api/v3/v3rpc/rpctypes"
	clientv3 "go.etcd.io/etcd/client/v3"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
)

// 本文件是 transport 的 etcd 适配层，也是 hotsync 包内唯一出现 etcd client 具体类型的文件：
// 上层的 channel / heartbeat 只依赖 transport.go 中的总线语义类型。该边界用于隔离 SDK 类型
// 并提供测试接缝，不表示支持替换其他存储；适配层与 fake 的语义一致性由真实 etcd 集成测试兜底。

// etcdTransport 是基于 etcd 客户端的 transport 实现。
type etcdTransport struct {
	// client etcd 客户端
	client *etcd.EtcdClient
}

// Put 写入键值并返回 Put 响应头 revision。
func (t *etcdTransport) Put(ctx context.Context, key, value string) (int64, error) {
	resp, err := t.client.Put(ctx, key, value)
	if err != nil {
		return 0, errors.WithStack(err)
	}
	return resp.Header.Revision, nil
}

// Watch 从 rev 开始监听键并返回总线语义的响应流；rev 小于等于 0 时从当前时刻开始监听。
func (t *etcdTransport) Watch(ctx context.Context, key string, rev int64) watchStream {
	if rev > 0 {
		return &etcdWatchStream{stream: t.client.Watch(ctx, key, clientv3.WithRev(rev))}
	}
	return &etcdWatchStream{stream: t.client.Watch(ctx, key)}
}

// Revision 返回键所在 etcd 的当前 revision。
func (t *etcdTransport) Revision(ctx context.Context, key string) (int64, error) {
	resp, err := t.client.Get(ctx, key)
	if err != nil {
		return 0, errors.WithStack(err)
	}
	return resp.Header.Revision, nil
}

// GrantLease 创建租约并返回总线内部使用的租约标识。
func (t *etcdTransport) GrantLease(ctx context.Context, ttl int64) (leaseID, error) {
	resp, err := t.client.Grant(ctx, ttl)
	if err != nil {
		return 0, errors.WithStack(err)
	}
	return leaseID(resp.ID), nil
}

// PutWithLease 写入带租约的键值。
func (t *etcdTransport) PutWithLease(ctx context.Context, key, value string, lease leaseID) error {
	if _, err := t.client.Put(ctx, key, value, clientv3.WithLease(clientv3.LeaseID(lease))); err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// KeepAlive 持续续约租约直到 ctx 取消。
func (t *etcdTransport) KeepAlive(ctx context.Context, lease leaseID) error {
	stream, err := t.client.KeepAlive(ctx, clientv3.LeaseID(lease))
	if err != nil {
		return errors.WithStack(err)
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case resp, ok := <-stream:
			if !ok {
				return errors.New("hotsync: etcd lease keepalive channel closed")
			}
			// resp 为 nil 表示客户端已放弃续约，等待通道关闭后由调用方告警
			if resp == nil {
				return errors.New("hotsync: etcd lease keepalive stopped")
			}
		}
	}
}

// RevokeLease 撤销租约。
func (t *etcdTransport) RevokeLease(ctx context.Context, lease leaseID) error {
	if _, err := t.client.Revoke(ctx, clientv3.LeaseID(lease)); err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// Delete 删除键。
func (t *etcdTransport) Delete(ctx context.Context, key string) error {
	if _, err := t.client.Delete(ctx, key); err != nil {
		return errors.WithStack(err)
	}
	return nil
}

// etcdWatchStream 把 etcd 的 watch 通道适配为总线的 watchStream。
type etcdWatchStream struct {
	// stream etcd 客户端返回的 watch 通道
	stream clientv3.WatchChan
}

// Next 读取下一条 watch 响应并转换为总线语义；压缩与会话错误在此统一映射。
func (s *etcdWatchStream) Next(ctx context.Context) (watchResponse, error) {
	select {
	case <-ctx.Done():
		return watchResponse{}, ctx.Err()
	case resp, ok := <-s.stream:
		if !ok {
			return watchResponse{}, errWatchClosed
		}
		if err := resp.Err(); err != nil {
			if errors.Is(err, rpctypes.ErrCompacted) {
				return watchResponse{}, errCompacted
			}
			return watchResponse{}, errors.WithStack(err)
		}
		out := watchResponse{rev: resp.Header.Revision}
		for _, event := range resp.Events {
			if event.Kv == nil {
				continue
			}
			out.events = append(out.events, watchEvent{value: event.Kv.Value, rev: event.Kv.ModRevision})
		}
		return out, nil
	}
}
