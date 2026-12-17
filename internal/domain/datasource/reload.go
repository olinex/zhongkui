// Package datasource 提供第三方数据源（通用能力）的本地加载与收敛：扫描已启用数据源并注册到
// 各自租户的 SQLite vtable 池，按 (Tenant, Name) 收敛本地池。
//
// 变更信号由统一配置变更总线（internal/pkg/hotsync）提供，本包不再自行实现 etcd 广播与监听；
// 写路径经总线发布 tenant/name 精准键，本包的 Reconciler 在订阅端据此收敛本地池。
//
// 新增数据源插件的分步清单见 docs/curated/how-to/add-datasource-plugin.md；本包注释只描述
// 重载、同步与租户隔离的职责边界。
package datasource

import (
	// 标准库
	"context"

	// 第三方
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab/vtab"
)

// Reload 扫描全部已启用的第三方数据源并逐个注册到其租户的 SQLite vtable 池。
// 逐行按 (TenantName, Name, Type, 明文 Config) 调用 pools.Register，注册身份为
// 该租户池内的裸名 {name}。单个租户注册失败不中断后续数据源，错误聚合并返回
// （with stack），由启动路径按既有错误处理上报。
//
// 本函数只注册当前库中启用的数据源，不清理进程重启/Down 期间已不存在的陈旧 vtable
// （存量注册身份在重新注册/注销时自然收敛）；若后续需要主动 diff 清理，可在此处扩展。
func Reload(ctx context.Context, db *gorm.DB, pools *vtab.Pools) error {
	var rows []core.Datasource
	if err := db.WithContext(ctx).Where("enabled = ?", true).Find(&rows).Error; err != nil {
		return errors.WithStack(err)
	}
	var errs []error
	for i := range rows {
		row := &rows[i]
		if err := pools.Register(ctx, row.TenantName, row.Name, row.Type, row.ConfigData()); err != nil {
			errs = append(errs, errors.WithStack(errors.Newf(
				"tag datasource: reload failed for tenant %q name %q (type %s): %v",
				row.TenantName, row.Name, row.Type, err,
			)))
		}
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	return nil
}

// SyncOne 按租户 + 裸名从数据库重读单个数据源并收敛本地池：
// 记录存在且启用 → pools.Register 覆盖注册（配置解析/建连接失败返回错误）；
// 记录不存在或停用 → pools.Unregister 幂等注销。
// 由 Reconciler 在收到总线精准变更信号时调用，避免全量重载的成本，
// 同时保证停用/删除条目即时从池中移除。
func SyncOne(ctx context.Context, db *gorm.DB, pools *vtab.Pools, tenant, name string) error {
	var row core.Datasource
	if err := db.WithContext(ctx).Where("tenant_name = ? AND name = ?", tenant, name).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return pools.Unregister(ctx, tenant, name)
		}
		return errors.WithStack(err)
	}
	if !row.Enabled {
		return pools.Unregister(ctx, tenant, name)
	}
	return pools.Register(ctx, row.TenantName, row.Name, row.Type, row.ConfigData())
}
