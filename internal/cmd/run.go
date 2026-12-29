package cmd

import (
	"context"
	"time"

	"github.com/pterm/pterm"
	"github.com/samber/do/v2"
	"github.com/spf13/cobra"
	"zhongkuisec.com/zhongkui/internal/adapter/capture"
	"zhongkuisec.com/zhongkui/internal/adapter/grpc"
	"zhongkuisec.com/zhongkui/internal/adapter/http"
	managerconfig "zhongkuisec.com/zhongkui/internal/adapter/http/config"
	"zhongkuisec.com/zhongkui/internal/adapter/worker"
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps"
	"zhongkuisec.com/zhongkui/internal/app/provider"
	"zhongkuisec.com/zhongkui/internal/domain/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/runtime"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/translate"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// startHealth 在独立 goroutine 中启动健康探针服务，与主服务主体并发运行。
// 服务名用于 etcd 服务目录标识；构建失败时仅记录日志，不影响主服务启动。
func startHealth(ctx context.Context, i do.Injector, serviceName string) {
	hs, err := provider.NewHealthService(ctx, i, serviceName)
	if err != nil {
		pterm.Error.Println(err.Error())
		return
	}
	go func() {
		if err := hs.Start(ctx); err != nil {
			pterm.Error.Println(err.Error())
		}
	}()
}

var webCmd = &cobra.Command{
	Use:   "web",
	Short: "cmd.run.web.short",
	Run: func(cmd *cobra.Command, args []string) {
		ctx, i := cmdToolBox(cmd)
		// 统一配置变更总线：web 订阅策略、AI 运行时、标签规则与数据源四个域
		// （装配矩阵见 hotsync_bindings.go），启动期全量收敛由总线首轮 Resync 承担。
		// 绑定必须在路由注册前完成，使首个请求到达时写路径已能命中本地收敛。
		datasourceReconciler, err := provider.InvokeDatasourceReconciler(i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		tagEngine, err := provider.InvokeTagEngine(i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		rbacSync, err := provider.InvokeRbacSync(i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		aiRuntime, err := provider.InvokeAi(ctx, i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		hotSync := provider.MustInvokeHotSync(i)
		if err := hotSync.Bind(webHotSyncBindings(datasourceReconciler, tagEngine, rbacSync, aiRuntime)...); err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		deps, err := newManagerDeps(i, aiRuntime)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		if err := manager.RouteRegister(ctx, deps); err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		startHealth(ctx, i, provider.HealthServiceNameWeb)
		go func() {
			if err := hotSync.Start(ctx); err != nil {
				pterm.Error.Println(err.Error())
			}
			// Start 返回即 ctx 已取消（web 进程退出）：立即关闭总线以撤销状态租约并删除状态键，
			// 避免面板在实例退出后仍按心跳残留展示；使用独立 context，防止已取消的 ctx 直接跳过清理。
			// worker 入口的总线由 runtime.Group 负责关闭，此处不得重复注册。
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			if err := hotSync.Shutdown(shutdownCtx); err != nil {
				pterm.Error.Println(err.Error())
			}
		}()
		if err := manager.RunHttpService(ctx, deps); err != nil {
			pterm.Error.Println(err.Error())
			return
		}
	},
}

var grpcCmd = &cobra.Command{
	Use:   "grpc",
	Short: "cmd.run.grpc.short",
	Run: func(cmd *cobra.Command, args []string) {
		ctx, i := cmdToolBox(cmd)
		_ = provider.MustInvokeKeyDerivation(i)
		startHealth(ctx, i, provider.HealthServiceNameGrpc)
		deps, err := newReporterDeps(i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		srv, err := reporter.NewReportService(deps)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		if err := srv.Run(ctx); err != nil {
			pterm.Error.Println(err.Error())
			return
		}
	},
}

var workerCmd = &cobra.Command{
	Use:   "worker",
	Short: "cmd.run.worker.short",
	Run: func(cmd *cobra.Command, args []string) {
		ctx, i := cmdToolBox(cmd)
		// worker 进程不注册 HTTP 路由，必须离线装配同一份能力目录并注入 AI 运行时，
		// 否则后台周期报告经 api_invoke 调用接口时白名单为空，全部能力调用被拒。
		aiRuntime, err := provider.InvokeAi(ctx, i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		worker.Registry(ctx, newHandlerDeps(i, aiRuntime))
		aiRuntime.SetCapabilities(manager.CollectCapabilities())
		server, err := provider.InvokePipelineServer(i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		scheduler, err := provider.InvokePipelineScheduler(i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		factories, err := provider.InvokePipelineProcessorFactoriesRegistry(i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		tagEngine, err := provider.InvokeTagEngine(i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		datasourceReconciler, err := provider.InvokeDatasourceReconciler(i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		apiSnapshotRefresher, err := provider.InvokeApiSnapshotRefresher(i)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		// 统一配置变更总线：worker 订阅标签规则、数据源、API 树快照与 AI 运行时四个域
		// （装配矩阵见 hotsync_bindings.go），启动期收敛（标签编译缓存失效、数据源注册、
		// 快照对齐、AI 运行时重建）由总线首轮 Resync 承担，运行期按各域精准键收敛。
		hotSync := provider.MustInvokeHotSync(i)
		if err := hotSync.Bind(
			workerHotSyncBindings(datasourceReconciler, tagEngine, apiSnapshotRefresher, aiRuntime)...,
		); err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		// 统一服务生命周期：任务队列 Server、etcd 选举 Scheduler、分布式常驻 Processor、
		// 配置变更总线（首轮全量收敛 + 各域变更信号订阅）与 API 快照刷新器（维护实例租约、
		// 供总线回调加载最新 API 树）均通过 runtime.Group 编排启动与关闭，
		// Redis 队列故障不再连带影响流式处理器。单个处理器创建失败仅记录并跳过。
		// 标签规则引擎与 AI 运行时只作为总线收敛器参与，不实现 runtime.Service，故不在此列表中。
		healthService, err := provider.NewHealthService(ctx, i, provider.HealthServiceNameWorker)
		if err != nil {
			pterm.Error.Println(err.Error())
			return
		}
		services := []runtime.Service{
			healthService,
			hotSync,
			apiSnapshotRefresher,
			runtime.NewPipelineService(server),
			runtime.NewElectionService(scheduler),
		}
		for name, factory := range factories {
			processor, err := factory(ctx)
			if err != nil {
				pterm.Error.Println(translate.T("cli.run.processor-create-failed", map[string]any{"Name": name, "Err": err}))
				continue
			}
			services = append(services, runtime.NewProcessorService(name, processor))
		}

		if err := runtime.NewGroup(services...).Run(ctx); err != nil {
			pterm.Error.Println(err.Error())
			return
		}
	},
}

var captureCmd = &cobra.Command{
	Use:   "capture",
	Short: "cmd.run.capture.short",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx, i := cmdToolBox(cmd)
		v := provider.MustInvokeViper(i)
		client := provider.MustInvokeCaptureClient(i)
		sessionID := serializer.NewHexUUIDv4()

		// 命令行调试统计：检查是否开启定时打印抓包指标到 stdout
		if sPrint := v.GetBool("stats-print"); sPrint {
			sInterval := v.GetDuration("stats-interval")
			client.EnableStats(sInterval)
			pterm.Debug.Println(translate.T("cli.run.capture-stats-enabled", map[string]any{"Interval": sInterval}))
		}

		if err := client.Run(ctx, sessionID); err != nil {
			// 致命错误（心跳超时、版本不一致）上抛给 Execute，以非零码退出，
			// 让编排层按重启策略重建采集进程与会话；其余错误沿用记录后正常退出，
			// 使 DI 关闭流程仍按 upload.shutdownGrace 收尾 outbox。
			if capture.IsFatal(err) {
				return err
			}
			pterm.Error.Println(err.Error())
			return nil
		}
		return nil
	},
}

func init() {
	captureCmd.Flags().Bool("stats-print", false, "flag.run.capture.stats-print")
	captureCmd.Flags().Duration("stats-interval", 5*time.Second, "flag.run.capture.stats-interval")
}

// newManagerDeps 从注入器解析 HTTP 适配器所需的显式依赖。
// 配置在此一次性提取并校验，路由注册与 HTTP 服务启动共用同一份实例。
func newManagerDeps(i do.Injector, aiRuntime *ai.Runtime) (manager.Deps, error) {
	viper := provider.MustInvokeViper(i)
	cfg, err := managerconfig.ExtractConfig(viper, validator.Validate)
	if err != nil {
		return manager.Deps{}, err
	}
	return manager.Deps{
		Viper:             viper,
		KeyDerivation:     provider.MustInvokeKeyDerivation(i),
		Etcd:              provider.MustInvokeEtcdClient(i),
		HotSync:           provider.MustInvokeHotSync(i),
		CoreDB:            provider.MustInvokeCoreDatabase(i),
		RawDB:             provider.MustInvokeRawDatabase(i),
		S3:                provider.MustInvokeS3(i),
		ObjectCache:       provider.MustInvokeObjectCache(i),
		HealthManager:     provider.MustInvokeHealthManager(i),
		SQLiteVTabPools:   provider.MustInvokeSQLiteVTabPools(i),
		Engine:            provider.MustInvokeGin(i),
		PipelineInspector: provider.MustInvokePipelineInspector(i),
		PipelineClient:    provider.MustInvokePipelineClient(i),
		ApiLogger:         provider.MustInvokeApiLogger(i),
		Rbac:              provider.MustInvokeRbac(i),
		TagEngine:         provider.MustInvokeTagEngine(i),
		FeatureRegistry:   provider.MustInvokeFeatureRegistry(i),
		MessagePool:       provider.MustInvokeMessagePool(i),
		AiRuntime:         aiRuntime,
		CacheRedis:        provider.MustInvokeCacheRedis(i),
		AccessKeyPool:     provider.MustInvokeAccessKeyPool(i),
		Config:            cfg,
	}, nil
}

// newHandlerDeps 从注入器解析 worker 处理器所需的显式依赖。
func newHandlerDeps(i do.Injector, aiRuntime *ai.Runtime) *handlerdeps.Deps {
	return &handlerdeps.Deps{
		CoreDB:         provider.MustInvokeCoreDatabase(i),
		RawDB:          provider.MustInvokeRawDatabase(i),
		DatabaseLogger: provider.MustInvokeDatabaseLogger(i),
		PipelineLogger: provider.MustInvokePipelineLogger(i),
		Viper:          provider.MustInvokeViper(i),
		PipelineClient: provider.MustInvokePipelineClient(i),
		MessagePool:    provider.MustInvokeMessagePool(i),
		MailSender:     provider.MustInvokeMailSender(i),
		Ai:             aiRuntime,
		ObjectCache:    provider.MustInvokeObjectCache(i),
		S3:             provider.MustInvokeS3(i),
		AccessKeyPool:  provider.MustInvokeAccessKeyPool(i),
		HotSync:        provider.MustInvokeHotSync(i),
		ReportEndpoint: provider.MustInvokeReportEndpoint(i),
		TagEngine:      provider.MustInvokeTagEngine(i),
		ApiRecognizer:  provider.MustInvokeApiRecognizer(i),
		ApiLearner:     provider.MustInvokeApiLearner(i),
		Etcd:           provider.MustInvokeEtcdClient(i),
	}
}

// newReporterDeps 从注入器解析上报 gRPC 服务所需的显式依赖。
// Reporter 服务端配置在此提取并校验，失败时由调用方打印并退出。
func newReporterDeps(i do.Injector) (reporter.Deps, error) {
	cfg, err := reporter.ExtractConfig(provider.MustInvokeViper(i), validator.Validate)
	if err != nil {
		return reporter.Deps{}, err
	}
	return reporter.Deps{
		Etcd:           provider.MustInvokeEtcdClient(i),
		PipelineClient: provider.MustInvokePipelineClient(i),
		GrpcLogger:     provider.MustInvokeGrpcLogger(i),
		GrpcServer:     provider.MustInvokeReporterGrpcServer(i),
		Config:         cfg,
		CoreDB:         provider.MustInvokeCoreDatabase(i),
		Rbac:           provider.MustInvokeRbac(i),
		AccessKeyPool:  provider.MustInvokeAccessKeyPool(i),
	}, nil
}
