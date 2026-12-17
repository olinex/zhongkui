package provider

import (
	"github.com/samber/do/v2"

	managerconfig "zhongkuisec.com/zhongkui/internal/adapter/http/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/reports"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// newReportEndpointProvider 从 Viper 提取 HTTP 层配置，构造报告运行所需的内部端点参数。
// 端点值（内部基址与租户请求头名）属于 HTTP 层配置，由本 provider 统一读取后以领域契约
// reports.Endpoint 暴露，消费侧无需 import manager/config。
func newReportEndpointProvider() do.Provider[reports.Endpoint] {
	return func(i do.Injector) (reports.Endpoint, error) {
		v, err := InvokeViper(i)
		if err != nil {
			return reports.Endpoint{}, errors.WithStack(err)
		}
		cfg := managerconfig.MustExtractConfig(v, validator.Validate)
		return reports.Endpoint{
			BaseURL:      cfg.InternalBaseURL,
			TenantHeader: cfg.Tenant.HeaderName,
		}, nil
	}
}

// InjectReportEndpoint 注册报告运行端点 provider。
func InjectReportEndpoint(i do.Injector) {
	do.Provide(i, newReportEndpointProvider())
}

// InvokeReportEndpoint 取得报告运行端点，错误在调用方处理。
func InvokeReportEndpoint(i do.Injector) (reports.Endpoint, error) {
	return do.Invoke[reports.Endpoint](i)
}

// MustInvokeReportEndpoint panic 版本取得报告运行端点（启动期装配使用）。
func MustInvokeReportEndpoint(i do.Injector) reports.Endpoint {
	return do.MustInvoke[reports.Endpoint](i)
}
