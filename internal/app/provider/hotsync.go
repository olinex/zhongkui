package provider

import (
	// 第三方
	"github.com/samber/do/v2"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/configsync"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
)

// newHotSyncProvider 创建统一配置变更总线（hotsync.Bus）provider。
// 依赖方向为 provider → hotsync.Bus →（etcd / logging）：
// client 承载事件键读写与状态心跳租约（缺 etcd 客户端时总线退化为仅本地收敛），
// logger 输出总线运行日志；instance 为「主机名-进程号」，role 为进程角色。
// core 库承载变更审计（configsync.AuditSink），广播成功的每次变更写入一行，
// 供管理端「配置同步」面板查询事件时间线。
func newHotSyncProvider(role string) do.Provider[*hotsync.Bus] {
	return func(i do.Injector) (*hotsync.Bus, error) {
		if client, err := InvokeEtcdClient(i); err != nil {
			return nil, errors.WithStack(err)
		} else if logger, err := InvokeApiLogger(i); err != nil {
			return nil, errors.WithStack(err)
		} else if coreDB, err := InvokeCoreDatabase(i); err != nil {
			return nil, errors.WithStack(err)
		} else {
			// 实例标识与 internal/pkg/health 的服务目录一致，统一由 base.InstanceID 生成，
			// 保证同一主机上不同进程的实例唯一且随进程退出自然失效。
			instance := base.InstanceID()
			return hotsync.New(
				client,
				logger,
				instance,
				role,
				hotsync.WithAuditSink(configsync.NewAuditSink(coreDB)),
			), nil
		}
	}
}

// InjectHotSync 注册统一配置变更总线 provider。
// role 由入口传入子命令名（web / worker 等），随事件的 source 与状态心跳上报，
// 供管理端面板聚合各进程的订阅关系与落后量。
func InjectHotSync(role string, i do.Injector) {
	do.Provide(i, newHotSyncProvider(role))
}

// InvokeHotSync 取得统一配置变更总线。
func InvokeHotSync(i do.Injector) (*hotsync.Bus, error) {
	return do.Invoke[*hotsync.Bus](i)
}

// MustInvokeHotSync panic 版本取得统一配置变更总线（用于启动关键路径）。
func MustInvokeHotSync(i do.Injector) *hotsync.Bus {
	return do.MustInvoke[*hotsync.Bus](i)
}
