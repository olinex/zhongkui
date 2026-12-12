package rbac

import (
	// 标准库
	"context"

	// 第三方
	"github.com/casbin/casbin/v2"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// Sync 是 RBAC 策略域在统一变更总线（internal/pkg/hotsync）上的本地收敛器，
// 实现 hotsync.Reconciler：收到 ScopeRBAC 的变更信号后在进程级策略写锁内全量重载策略，
// 并刷新租户缓存，使任意副本的写入（尤其撤权与租户暂停）即时对其余副本可见。
// 本类型不再自行监听 etcd，也不承担广播职责——广播、订阅与周期兜底均由总线统一承载。
type Sync struct {
	// enforcer Casbin 策略引擎（p 行的唯一写入口与鉴权读取方）
	enforcer *casbin.SyncedEnforcer
	// logger 日志记录器，记录重载结果与告警
	logger *logging.Logger
}

// New 创建 RBAC 策略同步器。
//
// 参数:
//   - enforcer: Casbin 策略引擎
//   - logger: 日志记录器
//
// 返回值:
//   - *Sync: 初始化完成的同步器实例
func New(enforcer *casbin.SyncedEnforcer, logger *logging.Logger) *Sync {
	return &Sync{enforcer: enforcer, logger: logger}
}

// Name 返回收敛器名称，用于总线日志与状态上报标识。
func (s *Sync) Name() string {
	return "rbac"
}

// Reconcile 收敛本进程的策略内存模型，实现 hotsync.Reconciler。
// 策略是一份常驻内存的全量模型，任何信号（含精准键）都只能以全量重载收敛，
// 故忽略 key 并按「全部策略行重新加载」处理。
//
// 参数:
//   - ctx: 上下文
//   - key: 总线下发的收敛键（本域无精准语义，忽略）
//
// 返回值:
//   - error: 重载失败时返回错误，由总线记录并按退避重试
func (s *Sync) Reconcile(ctx context.Context, _ string) error {
	return s.Reload(ctx, "hotsync-event")
}

// Reload 在进程级策略写锁内从共享存储全量重载策略。
// 与本地「读现有行 → 增删」的物化序列互斥，避免内存模型被半程覆盖；
// 重载失败时仅返回错误，由调用方决定记录或上抛（总线会记录告警并按退避重试）。
//
// 参数:
//   - ctx: 上下文
//   - reason: 触发重载的来源标识（事件原因或兜底）
//
// 返回值:
//   - error: 重载失败时返回错误
func (s *Sync) Reload(ctx context.Context, reason string) error {
	if err := WithWriteLock(func() error {
		return s.enforcer.LoadPolicy()
	}); err != nil {
		return err
	}
	// 租户缓存与策略同一广播通道收敛：租户的生命周期状态（暂停 / 恢复）同样落在这条
	// 「租户元数据变更」广播上，故在重载策略时一并刷新，避免暂停操作只在接收请求的副本生效。
	// 刷新失败仅告警：租户缓存不可用不应连带阻断策略生效。
	if err := core.Cache.Refresh(ctx); err != nil {
		s.logger.Ctx(ctx).Warnf("tenant cache refresh failed: %v", err)
	}
	s.logger.Ctx(ctx).Infof("rbac policies reloaded, reason=%s", reason)
	return nil
}
