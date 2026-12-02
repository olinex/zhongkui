package etl

import (
	"net/http"

	"zhongkuisec.com/zhongkui/internal/ai/capability"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	// blank import：触发 worker 包 init 注册 taskType 枚举类（取值空间为任务处理器注册表），
	// 供任务列表的任务类型筛选与 /admin/enum 自省接口使用。
	_ "zhongkuisec.com/zhongkui/internal/worker"
)

// RegisterRoutes 注册 /api/v1/etl ETL管道监控接口路由。
// 提供ETL（Extract-Transform-Load）任务管道的监控和管理功能。
func RegisterRoutes(ctx *views.RegisterContext) {
	// 创建ETL接口组
	// ETL 为全局资源（无命名空间隔离需求），认证链挂载后命名空间中间件
	// 在无请求头/查询参数/Cookie 时回落默认命名空间 "default"，授权按该命名空间执行。
	etlGroup := ctx.V1Group.Group(
		"/etl", // ETL 接口路径前缀
		// ETL 是全局资源（队列 / 任务 / 定时任务不按命名空间过滤），固定在内置 system 命名空间：
		// 显式携带其他命名空间直接阻断，后续认证与 RBAC 均在 system 范围内判定。
		ctx.SystemTenantChain...,
	)
	{
		// ========== 检查器子组：/api/v1/etl/inspector ==========
		// 提供异步任务队列的监控和管理，需要管道检查器中间件

		// 静态依赖（管道检查器 / etcd / 投递客户端）改由 views.Bind 在注册期注入，
		// 子组不再挂载依赖注入中间件。
		inspectorGroup := etlGroup.Group("/inspector")

		// 服务器列表查询 - 获取所有任务队列服务器信息
		inspectorGroup.POST("/server/list", views.Bind(ctx.Deps, EtlPipelineInspectorServerListGet))
		// 服务器列表元信息
		views.RegisterApi(inspectorGroup, "/server/list", "服务器列表查询 - 获取所有任务队列服务器信息",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[PipelineServerInfo]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "etl.server.list",
				Domain:    "etl",
				Intent:    "查看异步任务服务器列表",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 调度器列表查询 - 获取所有任务调度器信息
		inspectorGroup.POST("/scheduler/list", views.Bind(ctx.Deps, EtlPipelineInspectorSchedulerListGet))
		// 调度器列表元信息
		views.RegisterApi(inspectorGroup, "/scheduler/list", "调度器列表查询 - 获取所有任务调度器信息",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[PipelineSchedulerInfo]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "etl.scheduler.list",
				Domain:    "etl",
				Intent:    "查看任务调度器列表",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 队列列表查询 - 获取所有任务队列信息
		inspectorGroup.POST("/queue/list", views.Bind(ctx.Deps, EtlPipelineInspectorQueueListGet))
		// 队列列表元信息
		views.RegisterApi(inspectorGroup, "/queue/list", "队列列表查询 - 获取所有任务队列信息",
			views.WithMethod(http.MethodPost),
			views.WithCapability(views.CapabilityMeta{
				ID:        "etl.queue.list",
				Domain:    "etl",
				Intent:    "查看任务队列列表",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 队列恢复运行 - 恢复指定队列的任务处理
		inspectorGroup.POST("/queue/:name/unpause", views.Bind(ctx.Deps, EtlPipelineInspectorQueueUnpause))
		// 队列恢复运行元信息
		views.RegisterApi(inspectorGroup, "/queue/:name/unpause", "队列恢复运行 - 恢复指定队列的任务处理", views.WithMethod(http.MethodPost))
		// 队列暂停 - 暂停指定队列的任务处理
		inspectorGroup.POST("/queue/:name/pause", views.Bind(ctx.Deps, EtlPipelineInspectorQueuePause))
		// 队列暂停元信息
		views.RegisterApi(inspectorGroup, "/queue/:name/pause", "队列暂停 - 暂停指定队列的任务处理", views.WithMethod(http.MethodPost))
		// 队列每日统计查询 - 获取队列的每日任务统计信息
		inspectorGroup.POST("/queue/daily-stat/list", views.Bind(ctx.Deps, EtlPipelineInspectorDailyStatListGet))
		// 队列每日统计元信息
		views.RegisterApi(inspectorGroup, "/queue/daily-stat/list", "队列每日统计查询 - 获取队列的每日任务统计信息",
			views.WithMethod(http.MethodPost, views.WithBodyInput[ETLPipelineInspectorDailyStatIn]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "etl.queue.daily-stat",
				Domain:    "etl",
				Intent:    "查看队列每日任务统计",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 任务列表查询 - 获取所有任务信息
		inspectorGroup.POST("/task/list", views.Bind(ctx.Deps, EtlPipelineInspectorTaskListGet))
		// 任务列表元信息
		views.RegisterApi(inspectorGroup, "/task/list", "任务列表查询 - 获取所有任务信息",
			views.WithMethod(http.MethodPost, views.WithBodyInput[ETLPipelineInspectorTaskListIn](), views.WithBodyOutput[ETLPipelineInspectorTaskListOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "etl.task.list",
				Domain:    "etl",
				Intent:    "查看异步任务列表",
				Entities:  []string{},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 按状态删除任务 - 删除指定状态的所有任务
		inspectorGroup.POST("/task/state/delete", views.Bind(ctx.Deps, EtlPipelineInspectorStateTaskDelete))
		// 按状态删除任务元信息
		views.RegisterApi(inspectorGroup, "/task/state/delete", "按状态删除任务 - 删除指定状态的所有任务", views.WithMethod(http.MethodPost, views.WithBodyInput[ETLPipelineInspectorStateTaskDeleteIn]()))
		// 按状态归档任务 - 归档指定状态的所有任务
		inspectorGroup.POST("/task/state/archive", views.Bind(ctx.Deps, EtlPipelineInspectorStateTaskArchive))
		// 按状态归档任务元信息
		views.RegisterApi(inspectorGroup, "/task/state/archive", "按状态归档任务 - 归档指定状态的所有任务", views.WithMethod(http.MethodPost, views.WithBodyInput[ETLPipelineInspectorStateTaskDeleteIn]()))
		// 按状态运行任务 - 运行指定状态的所有任务
		inspectorGroup.POST("/task/state/run", views.Bind(ctx.Deps, EtlPipelineInspectorStateTaskRun))
		// 按状态运行任务元信息
		views.RegisterApi(inspectorGroup, "/task/state/run", "按状态运行任务 - 运行指定状态的所有任务", views.WithMethod(http.MethodPost, views.WithBodyInput[ETLPipelineInspectorStateTaskRunIn]()))
		// 删除单个任务 - 删除指定ID的任务
		inspectorGroup.POST("/task/:id/delete", views.Bind(ctx.Deps, EtlPipelineInspectorTaskDelete))
		// 删除单个任务元信息
		views.RegisterApi(inspectorGroup, "/task/:id/delete", "删除单个任务 - 删除指定ID的任务", views.WithMethod(http.MethodPost, views.WithBodyInput[ETLPipelineInspectorSingleTaskIn]()))
		// 归档单个任务 - 归档指定ID的任务
		inspectorGroup.POST("/task/:id/archive", views.Bind(ctx.Deps, EtlPipelineInspectorTaskArchive))
		// 归档单个任务元信息
		views.RegisterApi(inspectorGroup, "/task/:id/archive", "归档单个任务 - 归档指定ID的任务", views.WithMethod(http.MethodPost, views.WithBodyInput[ETLPipelineInspectorSingleTaskIn]()))
		// 运行单个任务 - 运行指定ID的任务
		inspectorGroup.POST("/task/:id/run", views.Bind(ctx.Deps, EtlPipelineInspectorTaskRun))
		// 运行单个任务元信息
		views.RegisterApi(inspectorGroup, "/task/:id/run", "运行单个任务 - 运行指定ID的任务", views.WithMethod(http.MethodPost, views.WithBodyInput[ETLPipelineInspectorSingleTaskIn]()))
		// 取消处理中的任务 - 取消正在处理的任务
		inspectorGroup.POST("/task/:id/cancel-processing", views.Bind(ctx.Deps, EtlPipelineInspectorTaskCancelPorcessing))
		// 取消处理中的任务元信息
		views.RegisterApi(inspectorGroup, "/task/:id/cancel-processing", "取消处理中的任务 - 取消正在处理的任务", views.WithMethod(http.MethodPost))
	}

	// ========== 定时任务管理子组：/api/v1/etl/scheduler ==========
	// 提供定时任务(cron/interval)的增删改启停与"立即执行"，读写 etcd 配置。

	// 创建定时任务管理子组：静态依赖由 views.Bind 在注册期注入，子组不再挂载注入中间件
	schedulerGroup := etlGroup.Group("/scheduler")
	{
		// 创建定时任务
		schedulerGroup.POST("/task/create", views.Bind(ctx.Deps, EtlSchedulerTaskCreate))
		// 创建定时任务元信息
		views.RegisterApi(schedulerGroup, "/task/create", "创建定时任务", views.WithMethod(http.MethodPost, views.WithBodyInput[EtlSchedulerTaskIn]()))
		// 更新定时任务
		schedulerGroup.POST("/task/update", views.Bind(ctx.Deps, EtlSchedulerTaskUpdate))
		// 更新定时任务元信息
		views.RegisterApi(schedulerGroup, "/task/update", "更新定时任务", views.WithMethod(http.MethodPost, views.WithBodyInput[EtlSchedulerTaskIn]()))
		// 切换定时任务启用状态
		schedulerGroup.POST("/task/toggle", views.Bind(ctx.Deps, EtlSchedulerTaskToggle))
		// 切换定时任务启用状态元信息
		views.RegisterApi(schedulerGroup, "/task/toggle", "切换定时任务启用状态", views.WithMethod(http.MethodPost, views.WithBodyInput[EtlSchedulerTaskToggleIn]()))
		// 删除定时任务
		schedulerGroup.POST("/task/delete", views.Bind(ctx.Deps, EtlSchedulerTaskDelete))
		// 删除定时任务元信息
		views.RegisterApi(schedulerGroup, "/task/delete", "删除定时任务", views.WithMethod(http.MethodPost, views.WithBodyInput[EtlSchedulerTaskKeyIn]()))
		// 立即执行定时任务
		schedulerGroup.POST("/task/run", views.Bind(ctx.Deps, EtlSchedulerTaskRun))
		// 立即执行定时任务元信息
		views.RegisterApi(schedulerGroup, "/task/run", "立即执行定时任务", views.WithMethod(http.MethodPost, views.WithBodyInput[EtlSchedulerTaskKeyIn]()))
	}
}
