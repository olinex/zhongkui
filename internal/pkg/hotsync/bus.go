package hotsync

import (
	// 标准库
	"context"
	"sort"
	"sync"
	"time"

	// 第三方
	"go.uber.org/zap"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

const (
	// busName 总线服务名称，用于运行时编排的服务标识。
	busName = "hotsync"
	// defaultHeartbeatInterval 状态心跳的默认间隔。
	defaultHeartbeatInterval = 15 * time.Second
	// defaultHeartbeatTTL 状态键租约的默认时长。
	defaultHeartbeatTTL = 45 * time.Second
)

// Bus 配置变更总线：承载事件发布、通道生命周期与状态上报，实现 runtime.Service 语义。
// Publish / Broadcast / Resync / Snapshot 可被 HTTP 请求并发调用，
// 状态读写均在通道锁内完成，持锁期间不执行任何 IO。
type Bus struct {
	// client etcd 客户端，nil 时只有本地收敛能力（无广播与状态心跳）
	client *etcd.EtcdClient
	// logger 日志记录器
	logger *logging.Logger
	// instance 实例标识，写入事件的 source 与状态键路径
	instance string
	// role 进程角色，随状态上报供面板聚合
	role string
	// transport etcd 读写抽象，默认基于 client，测试可注入 fake
	transport transport
	// audit 变更审计落库实现，nil 时不记录
	audit AuditSink
	// metrics 运行指标，nil 或仪器为空时记录被丢弃
	metrics *metrics
	// heartbeatInterval 状态心跳间隔
	heartbeatInterval time.Duration
	// heartbeatTTL 状态键租约时长
	heartbeatTTL time.Duration
	// watchRetry watch 会话中断后的重连间隔
	watchRetry time.Duration
	// retryBase 收敛失败重试的初始退避间隔
	retryBase time.Duration
	// retryAttempts 单次收敛的最大尝试次数
	retryAttempts int
	// retryCap 单次退避的上限
	retryCap time.Duration

	// mu 保护绑定集合与生命周期状态
	mu sync.RWMutex
	// channels 已绑定通道，键为 scope
	channels map[Scope]*channel
	// started 是否已执行 Start，启动后禁止 Bind
	started bool
	// cancel 取消内部运行上下文，由 Start 设置
	cancel context.CancelFunc
	// lease 状态心跳租约 ID，0 表示未创建
	lease leaseID
	// wg 跟踪后台 goroutine 与在途收敛
	wg sync.WaitGroup
}

// Option 定义 Bus 的可选参数。
type Option func(*Bus)

// WithAuditSink 注入变更审计落库实现。
func WithAuditSink(s AuditSink) Option {
	return func(b *Bus) {
		b.audit = s
	}
}

// WithHeartbeat 覆盖状态心跳间隔与状态键租约时长，非正值保持默认。
func WithHeartbeat(interval, ttl time.Duration) Option {
	return func(b *Bus) {
		if interval > 0 {
			b.heartbeatInterval = interval
		}
		if ttl > 0 {
			b.heartbeatTTL = ttl
		}
	}
}

// New 创建配置变更总线。
// client 为 nil 表示当前离线单进程模式（仅本地收敛，无广播与状态心跳）；
// logger 为 nil 时使用丢弃输出的空日志记录器。
func New(client *etcd.EtcdClient, logger *logging.Logger, instance, role string, opts ...Option) *Bus {
	if logger == nil {
		logger = nopLogger()
	}
	bus := &Bus{
		client:            client,
		logger:            logger,
		instance:          instance,
		role:              role,
		heartbeatInterval: defaultHeartbeatInterval,
		heartbeatTTL:      defaultHeartbeatTTL,
		watchRetry:        defaultWatchRetryInterval,
		retryBase:         defaultRetryBase,
		retryAttempts:     defaultRetryAttempts,
		retryCap:          defaultRetryCap,
		metrics:           newMetrics(),
		channels:          make(map[Scope]*channel),
	}
	if client != nil {
		bus.transport = &etcdTransport{client: client}
	}
	for _, opt := range opts {
		opt(bus)
	}
	return bus
}

// nopLogger 返回丢弃全部输出的日志记录器。
func nopLogger() *logging.Logger {
	return &logging.Logger{SugaredLogger: zap.NewNop().Sugar()}
}

// Name 返回总线服务名称。
func (b *Bus) Name() string {
	return busName
}

// Bind 绑定配置域收敛器，可在 Start 前多次调用。
// 重复 scope、非法绑定（scope 未注册、Reconciler 为空、兜底或合并窗口非法）与 Start 之后的调用
// 均返回错误；一次调用内的全部绑定要么全部生效，要么全部不生效。
func (b *Bus) Bind(bindings ...Binding) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.started {
		return errors.New("hotsync: bind is not allowed after bus started")
	}
	seen := make(map[Scope]struct{}, len(b.channels)+len(bindings))
	for scope := range b.channels {
		seen[scope] = struct{}{}
	}
	for _, binding := range bindings {
		if err := binding.validate(); err != nil {
			return err
		}
		if _, ok := seen[binding.scope]; ok {
			return errors.Newf("hotsync: duplicate binding for scope %s", binding.scope)
		}
		seen[binding.scope] = struct{}{}
	}
	for _, binding := range bindings {
		b.channels[binding.scope] = newChannel(b, binding)
	}
	return nil
}

// Publish 发布配置变更：绑定该 scope 时先同步执行本地收敛，随后写入事件键。
// 本地收敛失败直接返回错误，调用方据此判定本次变更未生效；广播失败只累计状态与日志，
// 不返回错误，避免阻断已提交的业务响应。未绑定该 scope 的进程退化为仅广播（视为无本地状态）。
//
// tenant 为本次变更的受影响租户：租户级写路径传受影响租户，平台级变更与 CLI 传空字符串。
// 租户只随事件负载与审计记录落库，不参与事件键布局，也不改变按 key 合并与收敛的语义。
func (b *Bus) Publish(ctx context.Context, scope Scope, tenant, key, reason string) error {
	if !scope.registered() {
		return errors.Newf("hotsync: unknown scope %q", scope)
	}
	ch, bound := b.channel(scope)
	if bound {
		if err := ch.apply(ctx, key); err != nil {
			return errors.Wrapf(err, "hotsync: local reconcile of scope %s key %q failed", scope, key)
		}
	}
	if err := b.broadcast(ctx, scope, tenant, key, reason); err != nil {
		if bound {
			ch.recordFailure(err)
		}
		b.logger.Ctx(ctx).Warnf("hotsync: broadcast of scope %s key %q failed: %v", scope, key, err)
	}
	return nil
}

// Broadcast 只广播不收敛，用于 CLI、演示数据等无本地状态的进程。
// 与 Publish 不同，广播失败直接返回错误；该路径不要求 Bus 已启动，也不要求绑定该 scope。
//
// tenant 语义与 Publish 一致：租户级写路径传受影响租户，平台级变更与 CLI 传空字符串。
func (b *Bus) Broadcast(ctx context.Context, scope Scope, tenant, key, reason string) error {
	if !scope.registered() {
		return errors.Newf("hotsync: unknown scope %q", scope)
	}
	return b.broadcast(ctx, scope, tenant, key, reason)
}

// Resync 对已绑定通道执行一次全量收敛（key 为空）；scope 未绑定或收敛失败返回错误。
func (b *Bus) Resync(ctx context.Context, scope Scope) error {
	ch, ok := b.channel(scope)
	if !ok {
		return errors.Newf("hotsync: scope %s is not bound", scope)
	}
	if err := ch.apply(ctx, ""); err != nil {
		return errors.Wrapf(err, "hotsync: full resync of scope %s failed", scope)
	}
	return nil
}

// Snapshot 返回各绑定通道的状态副本，按 scope 字典序稳定排序。
func (b *Bus) Snapshot() []ChannelStatus {
	channels := b.channelList()
	statuses := make([]ChannelStatus, 0, len(channels))
	for _, ch := range channels {
		statuses = append(statuses, ch.snapshot())
	}
	return statuses
}

// Start 启动总线并阻塞到 ctx 取消，实现 runtime.Service 生命周期。
//
// 执行顺序：校验绑定 → 记录各通道续传起点 → 逐通道首轮全量收敛（失败仅标记 degraded 并继续）
// → 启动串行队列、周期兜底、watch 与状态心跳 goroutine → 阻塞等待 ctx 取消。
// 未注入 etcd 客户端时跳过 watch 与心跳，仍执行首轮全量收敛与周期兜底。
func (b *Bus) Start(ctx context.Context) error {
	channels, err := b.beginStart()
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	b.mu.Lock()
	b.cancel = cancel
	for _, ch := range channels {
		ch.setRunning(true)
	}
	b.mu.Unlock()

	// 续传起点先于首轮收敛记录：收敛期间产生的变更 revision 必然大于该起点，不会漏事件
	if b.transport != nil {
		for _, ch := range channels {
			ch.primeRevision(runCtx, b.transport)
		}
	}
	for _, ch := range channels {
		if err := ch.apply(runCtx, ""); err != nil {
			b.logger.Ctx(runCtx).Warnf(
				"hotsync channel %s: initial resync failed, degraded and retried by fallback: %v",
				ch.binding.scope,
				err,
			)
		}
	}

	for _, ch := range channels {
		b.wg.Add(1)
		go func(ch *channel) {
			defer b.wg.Done()
			ch.processLoop(runCtx)
		}(ch)
		if ch.binding.resyncInterval() > 0 {
			b.wg.Add(1)
			go func(ch *channel) {
				defer b.wg.Done()
				ch.resyncLoop(runCtx)
			}(ch)
		}
	}

	if b.transport == nil {
		b.logger.Ctx(runCtx).Info("hotsync: watch and status heartbeat skipped: no etcd client")
	} else {
		for _, ch := range channels {
			b.wg.Add(1)
			go func(ch *channel) {
				defer b.wg.Done()
				ch.watchLoop(runCtx, b.transport, ChangeKey(ch.binding.scope))
			}(ch)
		}
		b.startHeartbeat(runCtx)
	}

	<-runCtx.Done()
	return nil
}

// Shutdown 优雅关闭总线：取消内部上下文并等待全部 goroutine 与在途收敛退出，
// 随后撤销状态租约并删除状态键（尽力而为）。重复调用无副作用。
// 等待超过 ctx 时限时返回 ctx.Err()。
func (b *Bus) Shutdown(ctx context.Context) error {
	b.mu.Lock()
	cancel := b.cancel
	b.cancel = nil
	started := b.started
	channels := sortedChannels(b.channels)
	for _, ch := range channels {
		ch.setRunning(false)
	}
	lease := b.lease
	b.lease = 0
	b.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	waited := make(chan struct{})
	go func() {
		b.wg.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-ctx.Done():
		return ctx.Err()
	}
	if started {
		b.cleanupStatus(ctx, lease, channels)
	}
	return nil
}

// beginStart 校验绑定并标记启动，返回按 scope 排序的通道列表。
func (b *Bus) beginStart() ([]*channel, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.started {
		return nil, errors.New("hotsync: bus already started")
	}
	for _, ch := range b.channels {
		if err := ch.binding.validate(); err != nil {
			return nil, errors.WithStack(err)
		}
	}
	b.started = true
	return sortedChannels(b.channels), nil
}

// channel 返回指定 scope 的已绑定通道。
func (b *Bus) channel(scope Scope) (*channel, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	ch, ok := b.channels[scope]
	return ch, ok
}

// channelList 返回按 scope 排序的通道列表副本。
func (b *Bus) channelList() []*channel {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return sortedChannels(b.channels)
}

// sortedChannels 把通道映射转为按 scope 字典序排序的切片。
func sortedChannels(channels map[Scope]*channel) []*channel {
	list := make([]*channel, 0, len(channels))
	for _, ch := range channels {
		list = append(list, ch)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].binding.scope < list[j].binding.scope })
	return list
}

// broadcast 向 scope 的事件键写入 Envelope，并在写入成功后记录审计。
// tenant 原样写入负载（空字符串表示平台级变更），进入审计回调后落库为 tenant_name。
func (b *Bus) broadcast(ctx context.Context, scope Scope, tenant, key, reason string) error {
	if b.transport == nil {
		return errors.New("hotsync: broadcast unavailable: no etcd client")
	}
	envelope := Envelope{
		Scope:  scope,
		Tenant: tenant,
		Key:    key,
		At:     time.Now(),
		Source: b.instance,
		Reason: reason,
	}
	payload, err := envelope.encode()
	if err != nil {
		return errors.Wrapf(err, "hotsync: encode envelope of scope %s failed", scope)
	}
	putCtx, cancel := context.WithTimeout(ctx, etcdRequestTimeout)
	defer cancel()
	rev, err := b.transport.Put(putCtx, ChangeKey(scope), string(payload))
	if err != nil {
		// 广播失败只记日志与通道 Failures 状态，不计入 zk.hotsync.events，
		// 使事件计数恒为「成功写入事件键」的次数
		return errors.Wrapf(err, "hotsync: put change key of scope %s failed", scope)
	}
	envelope.Rev = rev
	b.metrics.recordEvent(ctx, scope, eventBroadcast)
	if b.audit == nil {
		return nil
	}
	if err := b.audit.Record(ctx, envelope, b.role); err != nil {
		b.logger.Ctx(ctx).Warnf("hotsync: audit record of scope %s rev %d failed: %v", scope, rev, err)
	}
	return nil
}

// startHeartbeat 启动状态心跳：先同步创建租约，再启动续约与写状态的 goroutine。
// 租约创建失败时仅告警并放弃状态上报，不影响事件通道。
func (b *Bus) startHeartbeat(ctx context.Context) {
	ttl := int64(b.heartbeatTTL / time.Second)
	if ttl < 1 {
		ttl = 1
	}
	lease, err := b.transport.GrantLease(ctx, ttl)
	if err != nil {
		b.logger.Ctx(ctx).Warnf("hotsync: status heartbeat skipped, grant lease failed: %v", err)
		return
	}
	b.mu.Lock()
	b.lease = lease
	b.mu.Unlock()
	b.wg.Add(2)
	go func() {
		defer b.wg.Done()
		b.keepAlive(ctx, lease)
	}()
	go func() {
		defer b.wg.Done()
		b.heartbeatLoop(ctx, lease)
	}()
}

// keepAlive 后台续约状态租约直到 ctx 取消；续约中断仅告警，状态键由租约过期兜底清理。
func (b *Bus) keepAlive(ctx context.Context, lease leaseID) {
	if err := b.transport.KeepAlive(ctx, lease); err != nil {
		b.logger.Ctx(ctx).Warnf("hotsync: status lease keepalive stopped: %v", err)
	}
}

// heartbeatLoop 按间隔为每个绑定通道写入一次状态键，直到 ctx 取消。
func (b *Bus) heartbeatLoop(ctx context.Context, lease leaseID) {
	b.writeStatus(ctx, lease)
	ticker := time.NewTicker(b.heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.writeStatus(ctx, lease)
		}
	}
}

// writeStatus 为每个绑定通道写入状态键；单个键写入失败只记录日志，不影响其他通道。
func (b *Bus) writeStatus(ctx context.Context, lease leaseID) {
	for _, status := range b.Snapshot() {
		payload, err := status.encode()
		if err != nil {
			b.logger.Ctx(ctx).Warnf("hotsync: encode status of scope %s failed: %v", status.Scope, err)
			continue
		}
		putCtx, cancel := context.WithTimeout(ctx, etcdRequestTimeout)
		err = b.transport.PutWithLease(putCtx, StatusKey(b.instance, status.Scope), string(payload), lease)
		cancel()
		if err != nil {
			b.logger.Ctx(ctx).Warnf("hotsync: write status of scope %s failed: %v", status.Scope, err)
		}
	}
}

// cleanupStatus 撤销状态租约并删除状态键，关闭路径上的失败只记录日志。
func (b *Bus) cleanupStatus(ctx context.Context, lease leaseID, channels []*channel) {
	if b.transport == nil {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), etcdRequestTimeout)
	defer cancel()
	if lease != 0 {
		if err := b.transport.RevokeLease(cleanupCtx, lease); err != nil {
			b.logger.Ctx(cleanupCtx).Warnf("hotsync: revoke status lease failed: %v", err)
		}
	}
	for _, ch := range channels {
		if err := b.transport.Delete(cleanupCtx, StatusKey(b.instance, ch.binding.scope)); err != nil {
			b.logger.Ctx(cleanupCtx).Warnf("hotsync: delete status key of scope %s failed: %v", ch.binding.scope, err)
		}
	}
}
