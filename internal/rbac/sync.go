package rbac

import (
	// 标准库
	"context"
	"encoding/json"
	"sync"
	"time"

	// 第三方
	"github.com/casbin/casbin/v2"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/etcd"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

const (
	// fallbackReloadInterval 兜底全量重载间隔。
	// 广播负责毫秒级同步，本间隔是广播丢失、etcd 短时不可用或事件无法解析时的
	// 最终收敛上界；策略行数量有限，单次 LoadPolicy 仅为一次全表读取。
	fallbackReloadInterval = 5 * time.Minute
)

// ChangeKey RBAC 策略变更广播在 etcd 中的全局键。
// 写路径在 DB 提交并向本进程 enforcer 物化后向该键写入变更事件，
// 各副本的 *Sync 监听该键并全量重载策略，保证多副本 web 进程下
// 策略变更（尤其撤权）即时可见；键前缀与 datasource / tagengine 一致。
var ChangeKey = etcd.WithPrefix("rbac/") + "change"

// ChangeEvent RBAC 策略变更事件负载。
// 仅承载触发来源用于日志与排障，不承载策略内容：消费方收到事件后一律
// 从共享存储全量重载，避免事件乱序或丢失导致内存与 DB 不一致。
type ChangeEvent struct {
	// Reason 触发本次变更的写路径标识
	Reason string `json:"reason"`
}

// Sync RBAC 策略同步器，后台监听 etcd 变更键并在收到事件后于进程级策略写锁内
// 全量重载策略，使任意副本的写入即时对其余副本可见；另以固定间隔无条件全量重载，
// 兜住广播不可靠的场景。底层复用 etcd 通用 Watcher（断线自动重连、ctx 取消退出、
// 单事件回调失败仅告警），未绑定 etcd 客户端时退化为纯兜底重载。
//
// 生命周期由依赖注入容器统一管理：装配期调用 Start 启动后台协程（非阻塞），
// 容器关闭时经 Shutdown 取消并等待退出。
type Sync struct {
	// enforcer Casbin 策略引擎（p 行的唯一写入口与鉴权读取方）
	enforcer *casbin.SyncedEnforcer
	// client etcd 客户端（可为 nil，此时无广播与监听能力）
	client *etcd.EtcdClient
	// logger 日志记录器，记录重载结果与告警
	logger *logging.Logger
	// watcher 通用 etcd 变更监听器（未绑定客户端时为 nil）
	watcher *etcd.Watcher
	// fallbackPeriod 兜底全量重载间隔，默认 fallbackReloadInterval，测试可覆盖
	fallbackPeriod time.Duration

	// mu 保护后台运行状态，保证 Start 与 Shutdown 并发安全
	mu sync.Mutex
	// cancel 后台监听与兜底重载的取消函数（未启动时为 nil）
	cancel context.CancelFunc
	// done 后台协程退出信号（未启动时为 nil）
	done chan struct{}
}

// New 创建 RBAC 策略同步器。
// client 为 nil（本地/测试未配置 etcd）时不构造监听器，Start 仅运行兜底重载，
// 使无 etcd 部署仍具备周期性收敛能力。
//
// 参数:
//   - enforcer: Casbin 策略引擎
//   - client: etcd 客户端（可为 nil）
//   - logger: 日志记录器
//
// 返回值:
//   - *Sync: 初始化完成的同步器实例
func New(enforcer *casbin.SyncedEnforcer, client *etcd.EtcdClient, logger *logging.Logger) *Sync {
	s := &Sync{
		enforcer:       enforcer,
		client:         client,
		logger:         logger,
		fallbackPeriod: fallbackReloadInterval,
	}
	if client != nil {
		s.watcher = etcd.NewWatcher(client, ChangeKey, &changeHandler{sync: s}, logger)
	}
	return s
}

// Start 启动后台策略变更监听与兜底重载，立即返回；重复调用无副作用。
// 由依赖注入容器在装配期调用，后台协程的生命周期经 Shutdown 结束；
// 未绑定 etcd 客户端时仅运行兜底重载（记录跳过监听信息）。
//
// 参数:
//   - ctx: 生命周期上下文，取消后监听与兜底重载均退出
//
// 返回值:
//   - error: 保留的错误返回位，当前恒为 nil
func (s *Sync) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.cancel != nil {
		s.mu.Unlock()
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	s.cancel, s.done = cancel, done
	s.mu.Unlock()

	go func() {
		defer close(done)
		s.run(runCtx)
	}()
	return nil
}

// Shutdown 取消后台监听与兜底重载并等待其退出，实现依赖注入容器的关闭生命周期。
// 未启动时直接返回 nil。
//
// 参数:
//   - ctx: 关闭上下文，超时后放弃等待
//
// 返回值:
//   - error: 等待超时时返回 ctx 的错误
func (s *Sync) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.mu.Unlock()
	if cancel == nil {
		return nil
	}
	cancel()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// run 运行后台主体：并发执行兜底重载与 etcd 变更监听，直到 ctx 取消。
//
// 参数:
//   - ctx: 后台运行上下文
func (s *Sync) run(ctx context.Context) {
	if s.watcher == nil {
		s.logger.Ctx(ctx).Info("rbac change watch skipped: no etcd client")
		s.fallbackLoop(ctx)
		return
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.fallbackLoop(ctx)
	}()
	err := s.watcher.Start(ctx)
	wg.Wait()
	if err != nil {
		s.logger.Ctx(ctx).Errorf("rbac change watcher exited: %v", err)
	}
}

// Broadcast 广播策略变更事件（供不持有 Sync 的场景，如 CLI 重建命令）。
// 在元数据写入与本地物化均已完成（DB 已提交）后调用；未绑定 etcd 客户端时
// 返回 etcd.ErrChangeUnavailable，由调用方按降级处理（通常仅记录告警）。
//
// 参数:
//   - ctx: 上下文
//   - client: etcd 客户端（可为 nil）
//   - reason: 触发本次变更的写路径标识
//
// 返回值:
//   - error: 广播失败时返回错误
func Broadcast(ctx context.Context, client *etcd.EtcdClient, reason string) error {
	return etcd.BroadcastChange(ctx, client, ChangeKey, &ChangeEvent{Reason: reason})
}

// Broadcast 广播策略变更事件，通知其它副本重载策略。
// 在元数据写入与本地物化均已完成（DB 已提交）后调用；未绑定 etcd 客户端时
// 返回 etcd.ErrChangeUnavailable，由调用方按降级处理（通常仅记录告警）。
//
// 参数:
//   - ctx: 上下文
//   - reason: 触发本次变更的写路径标识
//
// 返回值:
//   - error: 广播失败时返回错误
func (s *Sync) Broadcast(ctx context.Context, reason string) error {
	return Broadcast(ctx, s.client, reason)
}

// Reload 在进程级策略写锁内从共享存储全量重载策略。
// 与本地「读现有行 → 增删」的物化序列互斥，避免内存模型被半程覆盖；
// 重载失败时仅返回错误，由调用方决定记录或上抛（监听层会记录告警且不中断后续事件）。
//
// 参数:
//   - ctx: 上下文
//   - reason: 触发重载的来源标识（事件原因或 fallback）
//
// 返回值:
//   - error: 重载失败时返回错误
func (s *Sync) Reload(ctx context.Context, reason string) error {
	if err := WithWriteLock(func() error {
		return s.enforcer.LoadPolicy()
	}); err != nil {
		return err
	}
	// 命名空间缓存与策略同一广播通道收敛：租户的生命周期状态（暂停 / 恢复）同样落在这条
	// 「租户元数据变更」广播上，故在重载策略时一并刷新，避免暂停操作只在接收请求的副本生效。
	// 刷新失败仅告警：命名空间缓存不可用不应连带阻断策略生效。
	if err := core.Cache.Refresh(ctx); err != nil {
		s.logger.Ctx(ctx).Warnf("namespace cache refresh failed: %v", err)
	}
	s.logger.Ctx(ctx).Infof("rbac policies reloaded, reason=%s", reason)
	return nil
}

// fallbackLoop 按固定间隔无条件全量重载策略，直到 ctx 取消。
// 覆盖广播丢失、etcd 短时不可用与事件无法解析等场景，是跨副本收敛的上界。
//
// 参数:
//   - ctx: 生命周期上下文
func (s *Sync) fallbackLoop(ctx context.Context) {
	ticker := time.NewTicker(s.fallbackPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.Reload(ctx, "fallback"); err != nil {
				s.logger.Ctx(ctx).Warnf("rbac fallback reload failed: %v", err)
			}
		}
	}
}

// changeHandler RBAC 策略变更事件处理器，实现 etcd.ChangeHandler。
// 负载仅用于日志与排障；解析失败同样执行全量重载，保证任何事件都不遗漏。
type changeHandler struct {
	// sync 策略同步器，负责实际重载
	sync *Sync
}

// HandleChange 处理单条策略变更事件负载。
// 负载无法解析时记录告警并按「事件触发」全量重载（与 datasource 的回退策略同向），
// 重载失败时上抛错误由通用监听层记录告警且不中断后续事件。
//
// 参数:
//   - ctx: 上下文
//   - value: 事件负载（JSON）
//
// 返回值:
//   - error: 重载失败时返回错误
func (h *changeHandler) HandleChange(ctx context.Context, value []byte) error {
	event := &ChangeEvent{}
	if err := json.Unmarshal(value, event); err != nil {
		h.sync.logger.Ctx(ctx).Warnf("rbac change event unparsable, fallback to full reload: %v", err)
		return h.sync.Reload(ctx, "event-unparsable")
	}
	return h.sync.Reload(ctx, event.Reason)
}
