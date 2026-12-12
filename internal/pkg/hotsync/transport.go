package hotsync

import (
	// 标准库
	"context"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// leaseID 是总线内部的租约标识，由传输适配层映射到底层客户端的具体租约类型。
// 总线与测试替身只依赖该不透明标识，不感知 etcd client 的实现细节。
type leaseID uint64

// watchEvent 是单条 watch 变更：负载与发生 revision。
type watchEvent struct {
	// value 变更后的键值
	value []byte
	// rev 该键的 ModRevision
	rev int64
}

// watchResponse 是一次 watch 响应：变更集合与响应头报告的集群 revision。
type watchResponse struct {
	// events 本次响应携带的变更集合
	events []watchEvent
	// rev 响应头 revision，用于计算收敛落后量
	rev int64
}

// watchStream 是一次 watch 会话的响应流。
// 生命周期与创建它的 ctx 绑定：ctx 取消后 Next 返回 ctx.Err() 或流结束错误；
// 压缩错误以 errors.Is(err, errCompacted) 判定，由适配层完成底层错误到总线语义的映射。
type watchStream interface {
	// Next 阻塞返回下一条响应；流结束或失败时返回错误。
	Next(ctx context.Context) (watchResponse, error)
}

var (
	// errCompacted watch 起点 revision 已被 etcd 压缩，调用方应回退全量收敛并重置续传点。
	errCompacted = errors.New("hotsync: watch revision compacted")
	// errWatchClosed watch 流在 ctx 取消前意外关闭。
	errWatchClosed = errors.New("hotsync: watch stream closed")
)

// transport 抽象总线所需的 etcd 能力：事件写入、按 revision 监听、取当前 revision 与状态键租约。
//
// 该接口的定位是「测试接缝 + SDK 边界」，不是可替换存储的承诺：项目只使用 etcd。
// 抽出接口的目的有二：
//   - 让 channel / heartbeat 的时序逻辑（续传、合并、退避、心跳）能在无 etcd 环境下单测；
//   - 把 clientv3 / rpctypes 的具体类型限制在 transport_etcd.go 适配层，避免 SDK 类型外溢。
//
// 适配层与包内 fake 的语义一致性由 transport_etcd_test.go 的真实 etcd 集成测试兜底。
type transport interface {
	// Put 写入键值并返回写入后的集群 revision。
	Put(ctx context.Context, key, value string) (int64, error)
	// Watch 从 rev 开始监听键；rev 小于等于 0 表示从当前时刻开始。
	Watch(ctx context.Context, key string, rev int64) watchStream
	// Revision 返回键所在 etcd 的当前 revision（Get 响应头），用于压缩回退后的续传起点。
	Revision(ctx context.Context, key string) (int64, error)
	// GrantLease 创建租约并返回租约标识。
	GrantLease(ctx context.Context, ttl int64) (leaseID, error)
	// PutWithLease 写入带租约的键值。
	PutWithLease(ctx context.Context, key, value string, lease leaseID) error
	// KeepAlive 持续续约租约直到 ctx 取消；续约通道关闭时返回错误。
	KeepAlive(ctx context.Context, lease leaseID) error
	// RevokeLease 撤销租约，状态键随之失效。
	RevokeLease(ctx context.Context, lease leaseID) error
	// Delete 删除键。
	Delete(ctx context.Context, key string) error
}
