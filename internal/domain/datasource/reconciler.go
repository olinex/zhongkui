package datasource

import (
	// 标准库
	"context"
	"strings"

	// 第三方
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab/vtab"
)

// Reconciler 是数据源配置域在统一变更总线（internal/pkg/hotsync）上的本地收敛器，
// 实现 hotsync.Reconciler：收到 ScopeDatasource 的变更信号后从 core 库重读数据源，
// 收敛本进程内按租户隔离的 SQLite vtable 池。
// 本类型不再自行监听 etcd，也不承担广播职责——广播与订阅均由总线统一承载。
type Reconciler struct {
	// db core 库连接，用于按需重读数据源配置。
	db *gorm.DB
	// pools 按租户隔离的第三方数据源池，用于收敛本地 vtable。
	pools *vtab.Pools
	// logger 日志记录器，记录不可解析的收敛键等告警。
	logger *logging.Logger
}

// NewReconciler 创建数据源配置域收敛器。
// 依赖注入方向为 provider → datasource.Reconciler：db 用于重读数据源配置，
// pools 用于收敛 vtable，logger 记录收敛告警。
func NewReconciler(db *gorm.DB, pools *vtab.Pools, logger *logging.Logger) *Reconciler {
	return &Reconciler{db: db, pools: pools, logger: logger}
}

// Name 返回收敛器名称，用于总线日志与错误上下文标识。
func (r *Reconciler) Name() string {
	return "datasource"
}

// Reconcile 收敛指定键的本地数据源池。
// key 为空表示全量信号，扫描全部已启用数据源重新注册（Reload）；
// key 形如 "tenant/name" 表示精准信号，只重读并收敛该数据源（SyncOne，
// 记录不存在或已停用时幂等注销）；键无法解析时记录告警并回退全量重载，
// 保证任何异常信号都不会遗漏收敛。
func (r *Reconciler) Reconcile(ctx context.Context, key string) error {
	if key == "" {
		return Reload(ctx, r.db, r.pools)
	}
	tenant, name, ok := splitKey(key)
	if !ok {
		r.logger.Ctx(ctx).Warnf("datasource reconcile key %q unparsable, fallback to full reload", key)
		return Reload(ctx, r.db, r.pools)
	}
	return SyncOne(ctx, r.db, r.pools, tenant, name)
}

// ChangeKey 返回数据源变更的精准收敛键，形如 "tenant/name"。
// 写路径在 DB 提交后以该键发布变更信号，订阅端据此只收敛单个数据源，
// 避免全量重载的成本。
func ChangeKey(tenant, name string) string {
	return tenant + "/" + name
}

// splitKey 把精准收敛键解析为租户与数据源名称。
// 缺少分隔符或任一段为空时返回 false，由调用方回退全量重载。
func splitKey(key string) (string, string, bool) {
	tenant, name, ok := strings.Cut(key, "/")
	if !ok || tenant == "" || name == "" {
		return "", "", false
	}
	return tenant, name, true
}
