package provider

import (
	"github.com/samber/do/v2"

	"zhongkuisec.com/zhongkui/internal/pkg/config"
	"zhongkuisec.com/zhongkui/internal/pkg/egress"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// newMessagePoolProvider 创建进程级消息渠道连接池单例。
//
// 出网策略在此装配：Webhook 渠道的 HTTP 客户端由 [egress] 配置段派生的守卫客户端替换。
// 之所以放在 provider 而不是 message 包内：消息包不该依赖配置包，配置来源（Viper）属于
// 装配层职责；而 message 与 provider 都被 API 进程与 worker 进程共用，在这里注入可保证
// 两个进程使用同一份出网超时策略。
func newMessagePoolProvider() do.Provider[*message.Pool] {
	return func(i do.Injector) (*message.Pool, error) {
		viper, err := InvokeViper(i)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		cfg, err := egress.ExtractConfig(viper, validator.Validate)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		message.SetWebhookHTTPClient(egress.NewClient(*cfg))
		return message.NewPool(), nil
	}
}

// InjectMessagePool 注册消息渠道连接池 provider。
// *message.Pool 自身实现 do.ShutdownerWithContextAndError（Shutdown 转发
// CloseAll），故启动期经 MustInvokeMessagePool 预解析后，优雅关闭阶段由
// samber/do 直接驱动池自身关闭，无需额外的关闭器 provider。
func InjectMessagePool(i do.Injector) {
	do.Provide(i, newMessagePoolProvider())
}

// InvokeMessagePool 取得消息渠道连接池（供通知投递 / 邮件直发 / 测试发送使用）。
func InvokeMessagePool(i do.Injector) (*message.Pool, error) {
	return do.Invoke[*message.Pool](i)
}

// MustInvokeMessagePool panic 版本取得消息渠道连接池
// （用于启动期预解析，确保池被实例化后其 Shutdown 在优雅关闭阶段被 samber/do 驱动）。
func MustInvokeMessagePool(i do.Injector) *message.Pool {
	return do.MustInvoke[*message.Pool](i)
}

// DescribeEgressConfig 返回服务端出网守卫（[egress]）配置的结构化描述信息（供 describe config 渲染）。
func DescribeEgressConfig() config.ConfigDescriptions {
	return egress.DescribeConfig()
}
