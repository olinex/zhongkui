package hotsync

import (
	// 标准库
	"context"
	"sort"
	"sync"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

const (
	// signalBuffer 单通道串行队列的缓冲上限，积压超过该值后折叠为一次全量信号。
	signalBuffer = 1024
	// defaultWatchRetryInterval watch 会话异常中断后的默认重连间隔。
	defaultWatchRetryInterval = 3 * time.Second
	// defaultRetryBase 收敛失败重试的初始退避间隔。
	defaultRetryBase = 200 * time.Millisecond
	// defaultRetryAttempts 单次收敛的最大尝试次数。
	defaultRetryAttempts = 5
	// defaultRetryCap 单次退避的上限。
	defaultRetryCap = 5 * time.Second
	// etcdRequestTimeout 单次 etcd 请求的超时上限。
	etcdRequestTimeout = 3 * time.Second
)

// channel 单个 scope 的运行时：串行队列 + 合并窗口 + 失败重试 + watch 续传 + 周期兜底 + 状态统计。
type channel struct {
	// binding 绑定声明，Start 时二次校验其合法性
	binding Binding
	// logger 日志记录器
	logger *logging.Logger
	// metrics 运行指标，与总线共用
	metrics *metrics
	// signal 串行队列，空字符串表示全量信号。
	// 队列只按 key 合并，不拼接事件的租户：租户仅是事件负载与审计的元数据，不参与收敛语义。
	// 键本身已含租户的域（datasource 的 tenant/name、tagrule 的 tenant/model）天然按租户隔离；
	// rbac / ai / apitree 是全量收敛，合并与否不影响结果。
	signal chan string
	// watchRetry watch 会话中断后的重连间隔
	watchRetry time.Duration
	// retryBase 收敛失败重试的初始退避间隔
	retryBase time.Duration
	// retryAttempts 单次收敛的最大尝试次数
	retryAttempts int
	// retryCap 单次退避的上限
	retryCap time.Duration

	// mu 保护以下状态字段
	mu sync.Mutex
	// status 状态快照来源
	status ChannelStatus
	// folded 队列积压已折叠为全量信号的标记
	folded bool
	// latestRev 最近一次 watch 响应报告的集群 revision，用于计算收敛完成后的落后量
	latestRev int64
	// running 通道是否已随总线启动
	running bool
}

// newChannel 依据绑定声明与总线默认参数构造通道运行时。
func newChannel(bus *Bus, binding Binding) *channel {
	return &channel{
		binding:       binding,
		logger:        bus.logger,
		metrics:       bus.metrics,
		signal:        make(chan string, signalBuffer),
		watchRetry:    bus.watchRetry,
		retryBase:     bus.retryBase,
		retryAttempts: bus.retryAttempts,
		retryCap:      bus.retryCap,
		status: ChannelStatus{
			Scope: binding.scope,
			Role:  bus.role,
		},
	}
}

// snapshot 返回通道状态副本，pending 数量与订阅者数量按当前运行态补齐。
func (c *channel) snapshot() ChannelStatus {
	c.mu.Lock()
	status := c.status
	running := c.running
	folded := c.folded
	c.mu.Unlock()
	if running {
		status.Subscribers = 1
	}
	status.PendingKeys = len(c.signal)
	if folded {
		status.PendingKeys++
	}
	return status
}

// setRunning 记录通道是否已随总线启动。
func (c *channel) setRunning(running bool) {
	c.mu.Lock()
	c.running = running
	c.mu.Unlock()
}

// enqueue 把待收敛键放入串行队列；队列积压超过上限时折叠为一次全量信号。
func (c *channel) enqueue(key string) {
	select {
	case c.signal <- key:
		return
	default:
		c.mu.Lock()
		c.folded = true
		c.mu.Unlock()
	}
}

// takeFolded 取走并清除全量折叠标记。
func (c *channel) takeFolded() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	folded := c.folded
	c.folded = false
	return folded
}

// appliedRev 返回已从 watch 消费的最大 revision。
func (c *channel) appliedRev() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status.AppliedRev
}

// advance 把已消费 revision 推进到 rev（只前进不后退）。
func (c *channel) advance(rev int64) {
	c.mu.Lock()
	if rev > c.status.AppliedRev {
		c.status.AppliedRev = rev
	}
	c.mu.Unlock()
}

// markEvent 记录最近一次收到事件的时间。
func (c *channel) markEvent() {
	c.mu.Lock()
	c.status.LastEventAt = time.Now()
	c.mu.Unlock()
}

// markResync 记录最近一次全量收敛成功的时间。
func (c *channel) markResync() {
	c.mu.Lock()
	c.status.LastResyncAt = time.Now()
	c.mu.Unlock()
}

// recordFailure 累计一次非收敛类失败（如广播失败），不影响降级判定。
func (c *channel) recordFailure(err error) {
	c.mu.Lock()
	c.status.Failures++
	c.status.LastError = err.Error()
	c.mu.Unlock()
}

// apply 执行一次收敛并更新失败计数与降级标记。
// 成功即清零连续失败计数并解除降级，失败则累计次数并标记降级。
// 无论成功与否都记录一次收敛次数与耗时；成功时追加记录 revision 落后量，
// 降级状态发生翻转时记录 0/1。
func (c *channel) apply(ctx context.Context, key string) error {
	started := time.Now()
	err := c.binding.reconciler.Reconcile(ctx, key)
	c.metrics.recordReconcile(ctx, c.binding.scope, time.Since(started))
	c.mu.Lock()
	previousDegraded := c.status.Degraded
	if err != nil {
		c.status.Failures++
		c.status.ConsecutiveErr++
		c.status.Degraded = true
		c.status.LastError = err.Error()
	} else {
		c.status.ConsecutiveErr = 0
		c.status.Degraded = false
		c.status.LastError = ""
	}
	degraded := c.status.Degraded
	c.mu.Unlock()
	if degraded != previousDegraded {
		c.metrics.recordDegraded(ctx, c.binding.scope, degraded)
	}
	if err != nil {
		c.logger.Ctx(ctx).Warnf(
			"hotsync channel %s: reconciler %s failed on key %q: %v",
			c.binding.scope,
			c.binding.reconciler.Name(),
			key,
			err,
		)
		return err
	}
	if key == "" {
		c.markResync()
	}
	c.recordLag(ctx)
	return nil
}

// recordLag 记录收敛完成后的 revision 落后量：最近一次 watch 响应 revision 与已消费 revision
// 任一未知时跳过（无法确定落后量），落后量不为负。
func (c *channel) recordLag(ctx context.Context) {
	c.mu.Lock()
	latest := c.latestRev
	applied := c.status.AppliedRev
	c.mu.Unlock()
	if latest <= 0 || applied <= 0 {
		return
	}
	c.metrics.recordLag(ctx, c.binding.scope, latest-applied)
}

// reconcileWithRetry 收敛单个键：失败按指数退避重试，耗尽后降级为一次全量收敛。
// 返回 false 表示重试耗尽且降级收敛同样失败，或 ctx 已取消。
func (c *channel) reconcileWithRetry(ctx context.Context, key string) bool {
	backoff := c.retryBase
	for attempt := 1; attempt <= c.retryAttempts; attempt++ {
		if err := c.apply(ctx, key); err == nil {
			return true
		}
		if attempt == c.retryAttempts || !sleep(ctx, backoff) {
			break
		}
		if backoff *= 2; backoff > c.retryCap {
			backoff = c.retryCap
		}
	}
	if ctx.Err() != nil {
		return false
	}
	if key == "" {
		// 全量收敛已无更高层级兜底，失败即保持 degraded，交由周期兜底重试
		return false
	}
	c.logger.Ctx(ctx).Warnf(
		"hotsync channel %s: reconcile of key %q exhausted %d attempts, degrade to full resync",
		c.binding.scope,
		key,
		c.retryAttempts,
	)
	return c.apply(ctx, "") == nil
}

// processLoop 串行消费队列：合并窗口内去重后逐个收敛。ctx 取消时返回。
func (c *channel) processLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case key := <-c.signal:
			keys := c.collect(ctx, key)
			if keys == nil {
				return
			}
			if !c.applyBatch(ctx, keys) {
				return
			}
		}
	}
}

// collect 在合并窗口内收集待收敛键并去重；命中全量折叠时只返回全量信号，ctx 取消时返回 nil。
// 去重口径只有 key：同一 key 上不同租户的事件合并为一次收敛（幂等），租户不参与合并判定。
func (c *channel) collect(ctx context.Context, first string) []string {
	keys := map[string]struct{}{first: {}}
	timer := time.NewTimer(c.binding.coalesce)
	defer timer.Stop()
	for {
		if c.takeFolded() {
			return []string{""}
		}
		select {
		case <-ctx.Done():
			return nil
		case key := <-c.signal:
			keys[key] = struct{}{}
		case <-timer.C:
			return orderKeys(keys)
		}
	}
}

// applyBatch 按序收敛一批键；任一键重试耗尽后本批剩余精准键已被全量覆盖，直接结束本批。
func (c *channel) applyBatch(ctx context.Context, keys []string) bool {
	for _, key := range keys {
		if !c.reconcileWithRetry(ctx, key) {
			return ctx.Err() == nil
		}
		if key == "" {
			return ctx.Err() == nil
		}
	}
	return true
}

// resyncLoop 按周期向串行队列投递全量信号；未配置周期兜底时直接返回。
func (c *channel) resyncLoop(ctx context.Context) {
	interval := c.binding.resyncInterval()
	if interval <= 0 {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			c.enqueue("")
		}
	}
}

// primeRevision 以事件键当前 revision 初始化续传起点，取不到时保持原值（从当前时刻开始监听）。
func (c *channel) primeRevision(ctx context.Context, t transport) {
	rev, err := t.Revision(ctx, ChangeKey(c.binding.scope))
	if err != nil {
		c.logger.Ctx(ctx).Warnf("hotsync channel %s: read current revision failed: %v", c.binding.scope, err)
		return
	}
	c.advance(rev)
}

// watchLoop 监听事件键：会话中断按重连间隔从已消费 revision+1 续传，压缩时回退全量并重置续传点。
func (c *channel) watchLoop(ctx context.Context, t transport, key string) {
	for {
		if ctx.Err() != nil {
			return
		}
		err := c.watchOnce(ctx, t, key)
		if ctx.Err() != nil {
			return
		}
		if isCompactedErr(err) {
			c.logger.Ctx(ctx).Warnf(
				"hotsync channel %s: watch revision compacted, fallback to full resync: %v",
				c.binding.scope,
				err,
			)
			if c.reconcileWithRetry(ctx, "") {
				c.primeRevision(ctx, t)
				continue
			}
		}
		if err != nil {
			c.logger.Ctx(ctx).Warnf(
				"hotsync channel %s: watch interrupted, retry in %s: %v",
				c.binding.scope,
				c.watchRetry,
				err,
			)
		}
		if !sleep(ctx, c.watchRetry) {
			return
		}
	}
}

// watchOnce 运行一次 watch 会话：从已消费 revision+1 开始监听，直到会话结束并返回结束原因。
func (c *channel) watchOnce(ctx context.Context, t transport, key string) error {
	rev := c.appliedRev()
	if rev > 0 {
		rev++
	}
	stream := t.Watch(ctx, key, rev)
	for {
		resp, err := stream.Next(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		c.handleResponse(ctx, resp)
	}
}

// handleResponse 逐事件解析负载并入队；解析失败按全量信号入队以保证不遗漏，且不中断 watch 循环。
// 响应头携带的集群 revision 作为落后量的最新起点记录下来，供收敛完成后记录指标。
func (c *channel) handleResponse(ctx context.Context, resp watchResponse) {
	if resp.rev > 0 {
		c.mu.Lock()
		c.latestRev = resp.rev
		c.mu.Unlock()
	}
	for _, event := range resp.events {
		if event.rev > 0 {
			c.advance(event.rev)
		}
		envelope, err := decodeEnvelope(event.value)
		if err != nil {
			c.logger.Ctx(ctx).Warnf(
				"hotsync channel %s: unparsable event payload, enqueue full signal: %v",
				c.binding.scope,
				err,
			)
			c.enqueue("")
			continue
		}
		c.markEvent()
		c.enqueue(envelope.Key)
	}
}

// orderKeys 把收集到的键转为有序切片；含全量信号时只保留全量信号。
func orderKeys(keys map[string]struct{}) []string {
	if _, ok := keys[""]; ok {
		return []string{""}
	}
	ordered := make([]string, 0, len(keys))
	for key := range keys {
		ordered = append(ordered, key)
	}
	sort.Strings(ordered)
	return ordered
}

// isCompactedErr 判断 watch 会话是否因 revision 压缩而结束。
func isCompactedErr(err error) bool {
	return err != nil && errors.Is(err, errCompacted)
}

// sleep 等待指定时长，ctx 取消时返回 false。
func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
