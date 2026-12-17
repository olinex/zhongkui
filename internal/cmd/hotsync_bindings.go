package cmd

import (
	// 标准库
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/ai"
	"zhongkuisec.com/zhongkui/internal/domain/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/domain/datasource"
	"zhongkuisec.com/zhongkui/internal/domain/rbac"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
)

// 本文件是「进程 → 配置域订阅关系」的唯一声明点：入口（web / worker）只负责解析依赖、
// 调用对应函数取绑定集合并交给配置变更总线 Bind。任何新增配置域或调整某进程的订阅范围，
// 都必须在此显式登记；未在此声明的 scope 在该进程内退化为「仅广播、不收敛」，
// 周期兜底同样不会运行。

const (
	// hotSyncDefaultResync 常规配置域的周期兜底间隔：策略、标签规则与数据源域的收敛成本
	// 为「一次全表读取 + 内存替换」，5 分钟足以兜住事件丢失，又不会放大库读压力。
	hotSyncDefaultResync = 5 * time.Minute
	// hotSyncAiResync AI 运行时配置域的周期兜底间隔：单次收敛需重读模型注册表、重建客户端
	// 并拨号 MCP，成本高于常规域，故放宽到 2 分钟与热点写路径解耦。
	hotSyncAiResync = 2 * time.Minute
)

// webHotSyncBindings 返回 web 进程的配置域订阅绑定。
// web 承担管理端写路径与鉴权读取，故订阅策略域（RBAC）、AI 运行时配置域、
// 标签规则域与第三方数据源域：写路径发布信号后本进程立即收敛，避免读到旧内存模型。
//
// 参数:
//   - datasourceReconciler: 数据源域收敛器（本地 vtable 池）
//   - tagEngine: 标签规则域收敛器（编译缓存失效）
//   - rbacSync: 策略域收敛器（全量重载策略并刷新租户缓存）
//   - aiRuntime: AI 运行时配置域收敛器（整体重建运行时装配态）
//
// 返回值:
//   - []hotsync.Binding: 可直接交给 Bus.Bind 的绑定集合
func webHotSyncBindings(
	datasourceReconciler *datasource.Reconciler,
	tagEngine *tagengine.Engine,
	rbacSync *rbac.Sync,
	aiRuntime *ai.Runtime,
) []hotsync.Binding {
	return []hotsync.Binding{
		hotsync.NewBinding(hotsync.ScopeRBAC, rbacSync, hotsync.WithResyncEvery(hotSyncDefaultResync)),
		hotsync.NewBinding(hotsync.ScopeAI, aiRuntime, hotsync.WithResyncEvery(hotSyncAiResync)),
		hotsync.NewBinding(hotsync.ScopeTagRule, tagEngine, hotsync.WithResyncEvery(hotSyncDefaultResync)),
		hotsync.NewBinding(hotsync.ScopeDatasource, datasourceReconciler, hotsync.WithResyncEvery(hotSyncDefaultResync)),
	}
}

// workerHotSyncBindings 返回 worker 进程的配置域订阅绑定。
// worker 不注册 HTTP 路由，但执行标签识别、数据源查询、API 树快照对齐与 AI 能力调用，
// 故订阅标签规则域、数据源域、API 树快照域与 AI 运行时配置域；快照域的兜底周期取
// 识别域自身的刷新间隔（对齐成本由该域配置决定，而非总线默认值）。
//
// 参数:
//   - datasourceReconciler: 数据源域收敛器（本地 vtable 池）
//   - tagEngine: 标签规则域收敛器（编译缓存失效）
//   - apiSnapshotRefresher: API 树快照域收敛器（按批次加载快照）
//   - aiRuntime: AI 运行时配置域收敛器（整体重建运行时装配态）
//
// 返回值:
//   - []hotsync.Binding: 可直接交给 Bus.Bind 的绑定集合
func workerHotSyncBindings(
	datasourceReconciler *datasource.Reconciler,
	tagEngine *tagengine.Engine,
	apiSnapshotRefresher *recognizer.SnapshotRefresher,
	aiRuntime *ai.Runtime,
) []hotsync.Binding {
	return []hotsync.Binding{
		hotsync.NewBinding(hotsync.ScopeTagRule, tagEngine, hotsync.WithResyncEvery(hotSyncDefaultResync)),
		hotsync.NewBinding(hotsync.ScopeDatasource, datasourceReconciler, hotsync.WithResyncEvery(hotSyncDefaultResync)),
		hotsync.NewBinding(
			hotsync.ScopeAPITree,
			apiSnapshotRefresher,
			hotsync.WithResyncEvery(apiSnapshotRefresher.ResyncInterval()),
		),
		hotsync.NewBinding(hotsync.ScopeAI, aiRuntime, hotsync.WithResyncEvery(hotSyncAiResync)),
	}
}
