package provider

import (
	"context"

	"github.com/samber/do/v2"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/otel"
)

// OtelShutdowner 封装 OpenTelemetry 的关闭函数，供依赖注入器统一管理其生命周期。
type OtelShutdowner struct {
	// shutdown OpenTelemetry 关闭函数，由 Shutdown 调用以释放资源。
	shutdown func(context.Context) error
}

// Shutdown 调用底层关闭函数，释放 OpenTelemetry 相关资源。
func (s *OtelShutdowner) Shutdown(ctx context.Context) error {
	return s.shutdown(ctx)
}

func otelShutdownerProvider(ctx context.Context, serviceName string) do.Provider[*OtelShutdowner] {
	return func(i do.Injector) (*OtelShutdowner, error) {
		opt, err := internalMetricExporterOption(ctx, i)
		if err != nil {
			return nil, err
		}
		shutdown, err := otel.Setup(ctx, otel.WithServiceName(serviceName), opt)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		return &OtelShutdowner{shutdown: shutdown}, nil
	}
}

// internalMetricExporterOption 构造内置 ClickHouse 指标导出器的装配选项。
// 内置落库是识别闭环的强依赖：raw 库或数据库日志器不可用时返回错误，由装配层中止启动，
// 不做「仅外部导出」的降级。
func internalMetricExporterOption(ctx context.Context, i do.Injector) (otel.Option, error) {
	db, err := InvokeRawDatabase(i)
	if err != nil {
		return nil, errors.Wrapf(err, "metrics: raw database unavailable")
	}
	logger, err := InvokeDatabaseLogger(i)
	if err != nil {
		return nil, errors.Wrapf(err, "metrics: database logger unavailable")
	}
	return otel.WithMetricExporter(metrics.NewClickHouseMetricExporter(db, logger)), nil
}

// NewOtelShutdowner 返回 OpenTelemetry 关闭器的依赖注入 provider 工厂。
// serviceName 是进程角色名（如 web / worker / grpc / capture），写入资源 service.name。
func NewOtelShutdowner(ctx context.Context, serviceName string) do.Provider[*OtelShutdowner] {
	return otelShutdownerProvider(ctx, serviceName)
}

// InjectOtelShutdowner 向依赖注入器注册 OpenTelemetry 关闭器 provider。
func InjectOtelShutdowner(ctx context.Context, serviceName string, i do.Injector) {
	do.Provide(i, NewOtelShutdowner(ctx, serviceName))
}

// InvokeOtelShutdowner 从依赖注入器解析 OpenTelemetry 关闭器，错误由调用方处理。
func InvokeOtelShutdowner(ctx context.Context, i do.Injector) (*OtelShutdowner, error) {
	return do.Invoke[*OtelShutdowner](i)
}

// MustInvokeOtelShutdowner 从依赖注入器解析 OpenTelemetry 关闭器，失败时 panic（仅用于启动关键依赖）。
func MustInvokeOtelShutdowner(ctx context.Context, i do.Injector) *OtelShutdowner {
	return do.MustInvoke[*OtelShutdowner](i)
}
