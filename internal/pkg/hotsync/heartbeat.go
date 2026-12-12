package hotsync

import (
	// 标准库
	"context"
	"time"
)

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
