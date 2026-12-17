// Package provider 集中管理依赖注入（samber/do/v2）的 provider 工厂与注入/调用函数。
// 本文件提供全局功能开关注册表（features.Registry）的依赖装配。
//
// ## 定位
//
// internal/app/provider 是全仓 samber/do/v2 依赖装配的唯一登记处：每一类外部依赖（配置、数据库、
// Redis、etcd、S3、gRPC、OTel、日志、RBAC、标签引擎、对象缓存、消息连接池、邮件、任务队列、
// SQLite 虚拟表池、数据源、AI 运行时、功能开关、加解密、抓包、健康检查、状态探测与 CLI 命令等）
// 各占一个 provider 文件，对外只暴露「如何登记」与「如何解析」，隐藏构造细节。业务包只经
// Invoke / MustInvoke 消费实例，不感知其创建过程，使依赖的替换与测试成为可能。
//
// ## 三层装配模式
//
// 每个依赖固定三层：私有工厂 newXxxProvider 返回 do.Provider（描述如何构造），注入函数 InjectXxx
// 调用 do.Provide 完成登记，解析函数 InvokeXxx（返回 (T, error)）与 MustInvokeXxx（panic 版）
// 从注入器取出实例。MustInvokeXxx 仅用于启动关键依赖——解析失败即中止启动；其余场景一律用
// InvokeXxx 显式处理错误。工厂与解析分离，既让「登记」与「取用」解耦，也让依赖可被同类型替身替换。
//
// ## 装配入口与顺序
//
// 全部 provider 统一在 RootCmd 的 PersistentPreRunE 中登记：先 do.New() 建立注入器，按 signal
// .NotifyContext 监听 SIGINT/SIGTERM 得到可取消的 ctx，随后依序调用 InjectXxx 登记全部依赖，最后
// 以 MustInvokeXxx 预解析那些「必须在启动完成前就绪」的关键依赖。由于 do.Provide 只登记工厂、
// 首次解析才执行，登记顺序本身不决定构造顺序；但接收 ctx 的 provider（如 InjectEtcdClient(ctx,i)、
// InjectPipelineScheduler(ctx,i)、InjectAi(ctx,i)、InjectUniversalTranslator(ctx,i)）需要在 ctx
// 就绪后登记，故顺序仍具意义。
//
// ## 惰性构造与预解析
//
// 依赖默认惰性：do.Provide 仅登记工厂，首次 Invoke 时才真正构造并缓存，未用到的依赖不会带来启动
// 开销。对「启动后须立即可用、且须在关闭阶段被回收」的依赖，则在 PersistentPreRunE 末尾以
// MustInvoke 主动预解析——密钥派生器（KeyDerivation）与翻译器（UniversalTranslator）保证全局可用，
// OTel Shutdowner、消息连接池（MessagePool）与 SQLite 虚拟表池（SQLiteVTabPools）保证其 Shutdown
// 会被 samber/do 驱动。首次装配失败与「可用但未启用」需区分：如 AI 运行时装配失败（embedding 维度
// 与库列不一致等）经 MustInvokeAi panic 中止启动，而模型注册表为空时装配为未启用状态、服务照常启动
// 等待前端注册模型。
//
// ## 生命周期与优雅关闭
//
// 依赖的生命周期与进程信号绑定：ctx 取消即关闭信号。PersistentPostRunE 用「独立的 shutdownCtx」
// （`context.WithTimeout(context.Background(), 10*time.Second)`）调用 i.ShutdownWithContext 驱动清理，
// 而非复用信号 ctx——信号 ctx 此时已被取消，会让 samber/do 跳过实际清理逻辑。关闭阶段 samber/do 会
// 按依赖实现的接口逐层调用 io.Closer / Shutdowner / ShutdownerWithError / ShutdownerWithContext /
// ShutdownerWithContextAndError（如 SQLiteVTabPools 的 Pools），10 秒超时兜底防止无限阻塞。
//
// ## 依赖探测旁路
//
// describe deps 命令（cmd/deps.go）自带 PersistentPreRunE 旁路根命令的全局 eager 启动，仅构建一个
// 含零网络依赖的轻量注入器（command / viper / key-derivation / database logger / etcd logger /
// universal translator），使外部依赖宕机时该命令仍可运行；随后经 NewDependencyRegistry 构造
// status.Registry，Run 探测各依赖连通性、Render 输出表格。这体现了注入器的可组合性：同一套 provider
// 既服务于全量启动，也能裁剪出最小可用子集。
//
// ## 本文件
//
// features.go 装配全局功能开关注册表：构建系统邮件直发器（Sender）并解析 AI 运行时，经
// features.NewRegistry(features.PasswordReset(sender), features.Ai(rt)) 聚合各功能开关，
// 供视图层与前端共用「功能是否可用」的单一事实来源。
//
// ## 扩展方式
//
// 新增一个外部依赖，即在本目录新增一个文件，按三层模式提供 newXxxProvider / InjectXxx /
// InvokeXxx（必要时 MustInvokeXxx），并在 RootCmd 的 PersistentPreRunE 中登记；若该依赖需在启动后
// 立即就绪或需被优雅关闭驱动，再补一行 MustInvoke 预解析。新增一个功能开关，则实现 domain/features
// 的 Feature 接口并在 newFeatureRegistryProvider 的 NewRegistry 参数中加入该功能。依赖关系由
// 构造函数的形参隐式表达——工厂内调用的 InvokeXxx 即声明了「本依赖依赖谁」，无需额外的依赖图配置。
package provider

import (
	// 标准库
	"context"

	// 第三方
	"github.com/samber/do/v2"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/domain/features"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// newFeatureRegistryProvider 装配全局功能开关注册表：构建系统邮件直发器（Sender）并解析
// AI 助手运行时（ai.Runtime），以提供各项功能开关（如密码重置依赖 Sender.Enabled、
// AI 助手委托运行时实时可用性 Runtime.Enabled），统一以一致的装配顺序聚合。
func newFeatureRegistryProvider() do.Provider[*features.Registry] {
	return func(i do.Injector) (*features.Registry, error) {
		sender, err := InvokeMailSender(i)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		// 功能注册表 provider 无 ctx（构造期不绑定具体请求），运行时装配用后台 context。
		rt, err := InvokeAi(context.Background(), i)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		return features.NewRegistry(
			features.PasswordReset(sender),
			features.Ai(rt),
		), nil
	}
}

// InjectFeatureRegistry 向依赖注入器注册功能开关注册表 provider。
func InjectFeatureRegistry(i do.Injector) {
	do.Provide(i, newFeatureRegistryProvider())
}

// InvokeFeatureRegistry 从依赖注入器解析功能开关注册表，错误在调用方处理。
func InvokeFeatureRegistry(i do.Injector) (*features.Registry, error) {
	return do.Invoke[*features.Registry](i)
}

// MustInvokeFeatureRegistry 从依赖注入器解析功能开关注册表；失败时 panic（仅用于启动关键依赖）。
func MustInvokeFeatureRegistry(i do.Injector) *features.Registry {
	return do.MustInvoke[*features.Registry](i)
}
