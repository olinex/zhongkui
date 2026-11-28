package provider

import (
	"context"

	"github.com/casbin/casbin/v2"
	"github.com/samber/do/v2"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/rbac"
)

// newRbacProvider 创建 RBAC 策略引擎 provider。
// 引擎的模型与适配器装配由模块层 rbac.NewEnforcer 承担，本 provider 只负责
// 解析核心库依赖并完成依赖注入。
func newRbacProvider() do.Provider[*casbin.SyncedEnforcer] {
	return func(i do.Injector) (*casbin.SyncedEnforcer, error) {
		if coreDB, err := InvokeCoreDatabase(i); err != nil {
			return nil, errors.WithStack(err)
		} else if enforcer, err := rbac.NewEnforcer(coreDB); err != nil {
			return nil, errors.WithStack(err)
		} else {
			return enforcer, nil
		}
	}
}

// NewRbac 返回基于 casbin 的 RBAC 执行器的依赖注入 provider。
func NewRbac() do.Provider[*casbin.SyncedEnforcer] {
	return newRbacProvider()
}

// InjectRbac 将 RBAC 执行器 provider 注册到依赖注入容器。
func InjectRbac(i do.Injector) {
	do.Provide(i, NewRbac())
}

// InvokeRbac 从依赖注入容器获取 RBAC 执行器实例。
func InvokeRbac(i do.Injector) (*casbin.SyncedEnforcer, error) {
	return do.Invoke[*casbin.SyncedEnforcer](i)
}

// MustInvokeRbac 从依赖注入容器获取 RBAC 执行器实例，失败时 panic。
func MustInvokeRbac(i do.Injector) *casbin.SyncedEnforcer {
	return do.MustInvoke[*casbin.SyncedEnforcer](i)
}

// newRbacSyncProvider 创建模块层 RBAC 策略同步器（rbac.Sync）provider。
// 依赖方向为 provider → rbac.Sync →（enforcer / etcd / 日志）：
// enforcer 用于全量重载，etcd 客户端用于广播与监听变更键（可为 nil，此时退化为兜底重载），
// 日志记录重载结果与告警。装配完成即在容器生命周期上下文内启动后台监听，
// 容器关闭时由 samber/do 调用其 Shutdown 统一取消并等待退出。
func newRbacSyncProvider(lifecycleCtx context.Context) do.Provider[*rbac.Sync] {
	return func(i do.Injector) (*rbac.Sync, error) {
		if enforcer, err := InvokeRbac(i); err != nil {
			return nil, errors.WithStack(err)
		} else if client, err := InvokeEtcdClient(i); err != nil {
			return nil, errors.WithStack(err)
		} else if logger, err := InvokeApiLogger(i); err != nil {
			return nil, errors.WithStack(err)
		} else {
			sync := rbac.New(enforcer, client, logger)
			if err := sync.Start(lifecycleCtx); err != nil {
				return nil, errors.WithStack(err)
			}
			return sync, nil
		}
	}
}

// NewRbacSync 返回 RBAC 策略同步器的依赖注入 provider 工厂。
// lifecycleCtx 为进程生命周期上下文，同步器后台协程随其取消而退出。
func NewRbacSync(lifecycleCtx context.Context) do.Provider[*rbac.Sync] {
	return newRbacSyncProvider(lifecycleCtx)
}

// InjectRbacSync 将 RBAC 策略同步器 provider 注册到依赖注入容器。
func InjectRbacSync(lifecycleCtx context.Context, i do.Injector) {
	do.Provide(i, NewRbacSync(lifecycleCtx))
}

// InvokeRbacSync 从依赖注入容器获取 RBAC 策略同步器实例。
func InvokeRbacSync(i do.Injector) (*rbac.Sync, error) {
	return do.Invoke[*rbac.Sync](i)
}

// MustInvokeRbacSync 从依赖注入容器获取 RBAC 策略同步器实例，失败时 panic。
func MustInvokeRbacSync(i do.Injector) *rbac.Sync {
	return do.MustInvoke[*rbac.Sync](i)
}
