package provider

import (
	// 第三方
	"github.com/samber/do/v2"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/datasource"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// newDatasourceReconcilerProvider 创建数据源配置域本地收敛器（datasource.Reconciler）provider。
// 依赖方向为 provider → datasource.Reconciler →（core 库 / sqlitevtab / logging）：
// db 用于按 (tenant,name) 重读数据源配置，pools 用于收敛 vtable，logger 记录收敛告警。
// 收敛器不自行监听 etcd，由进程入口绑定到统一配置变更总线的 ScopeDatasource 通道，
// 广播与订阅关系统一由 internal/pkg/hotsync 承担。
func newDatasourceReconcilerProvider() do.Provider[*datasource.Reconciler] {
	return func(i do.Injector) (*datasource.Reconciler, error) {
		if db, err := InvokeCoreDatabase(i); err != nil {
			return nil, errors.WithStack(err)
		} else if logger, err := InvokeDatabaseLogger(i); err != nil {
			return nil, errors.WithStack(err)
		} else if pools, err := InvokeSQLiteVTabPools(i); err != nil {
			return nil, errors.WithStack(err)
		} else {
			return datasource.NewReconciler(db, pools, logger), nil
		}
	}
}

// InjectDatasourceReconciler 注册数据源配置域本地收敛器 provider。
func InjectDatasourceReconciler(i do.Injector) {
	do.Provide(i, newDatasourceReconcilerProvider())
}

// InvokeDatasourceReconciler 取得数据源配置域本地收敛器。
func InvokeDatasourceReconciler(i do.Injector) (*datasource.Reconciler, error) {
	return do.Invoke[*datasource.Reconciler](i)
}

// MustInvokeDatasourceReconciler panic 版本取得数据源配置域本地收敛器。
func MustInvokeDatasourceReconciler(i do.Injector) *datasource.Reconciler {
	return do.MustInvoke[*datasource.Reconciler](i)
}
