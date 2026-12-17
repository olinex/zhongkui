// 本文件提供限流器的进程内兜底实现：Redis 不可用时，登录与找回密码等入口仍需保留
// “单实例内可计数”的最低防线，避免缓存故障直接退化为完全不限流。
package middlewares

import (
	"sync"
	"time"
)

// localBucket 是进程内固定窗口的计数桶。
type localBucket struct {
	// count 当前窗口内已发生的请求次数。
	count int
	// resetAt 当前窗口的结束时刻，超过后计数从零重新起算。
	resetAt time.Time
}

// localFixedWindowLimiter 是基于进程内存的固定窗口限流器。
//
// 它只在 Redis 故障时作为降级通道使用：多实例部署下各节点计数互不共享，
// 因此它能抑制单节点上的暴力尝试，但不能替代 Redis 的全局计数。
type localFixedWindowLimiter struct {
	// limit 单个窗口内允许的请求次数上限。
	limit int
	// window 窗口时长。
	window time.Duration
	// mu 保护 buckets 与 lastSweep。
	mu sync.Mutex
	// buckets 维度键到计数桶的映射。
	buckets map[string]localBucket
	// lastSweep 上次清理过期桶的时间，避免映射无界增长。
	lastSweep time.Time
}

// newLocalFixedWindowLimiter 创建进程内固定窗口限流器。
func newLocalFixedWindowLimiter(limit int, window time.Duration) *localFixedWindowLimiter {
	return &localFixedWindowLimiter{
		limit:   limit,
		window:  window,
		buckets: make(map[string]localBucket),
	}
}

// Allow 以 key 为维度统计当前窗口内的请求次数并判断是否放行。
func (l *localFixedWindowLimiter) Allow(key string) bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()

	// 每个窗口周期清理一次过期桶：只清理已过期的键，未过期桶保持原计数。
	if now.Sub(l.lastSweep) >= l.window {
		for k, b := range l.buckets {
			if now.After(b.resetAt) {
				delete(l.buckets, k)
			}
		}
		l.lastSweep = now
	}

	bucket := l.buckets[key]
	if bucket.resetAt.IsZero() || now.After(bucket.resetAt) {
		bucket = localBucket{resetAt: now.Add(l.window)}
	}
	bucket.count++
	l.buckets[key] = bucket
	return bucket.count <= l.limit
}
