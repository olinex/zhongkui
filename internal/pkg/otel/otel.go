// Package otel（本文件）提供 OpenTelemetry 的初始化入口：装配上下文传播器、
// 资源及各 Provider，并返回统一的关闭函数。
package otel

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/log/global"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// options 是 Setup 的装配参数。
type options struct {
	// serviceName 进程角色名，作为资源 service.name 的默认值。
	serviceName string
	// metricExporter 内置指标导出器，与外部导出器并存。
	metricExporter sdkmetric.Exporter
}

// Option 定制 Setup 的装配行为。
type Option func(*options)

// WithServiceName 设置进程角色名（如 web / worker / grpc / capture），
// 写入资源 service.name，仍可被环境变量 OTEL_SERVICE_NAME 覆盖。
func WithServiceName(serviceName string) Option {
	return func(o *options) {
		o.serviceName = serviceName
	}
}

// WithMetricExporter 设置内置指标导出器（内置落库恒开启，由装配层传入）。
func WithMetricExporter(exp sdkmetric.Exporter) Option {
	return func(o *options) {
		o.metricExporter = exp
	}
}

func newPropagator() propagation.TextMapPropagator {
	return propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	)
}

// Setup 初始化 OpenTelemetry，注册文本映射传播器并设置各类 Provider，
// 返回用于释放资源的关闭函数。
//
// OpenTelemetry 与内置指标落库恒开启：指标恒装配内置导出器（通过 Option 传入）。
// 外部导出由 Env.ExportExternal 控制：开启时额外创建 OTLP / 标准输出的 trace、
// metric、log 导出器；关闭时仅保留内置指标落库，不设置 Tracer / Logger Provider。
func Setup(ctx context.Context, opts ...Option) (func(context.Context) error, error) {
	var cfg options
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	var shutdownFuncs []func(context.Context) error
	var err error

	// shutdown 会调用所有注册的清理函数。
	// 所有返回的错误都会被合并到一起。
	// 每个注册的清理函数仅会被调用一次。
	shutdown := func(ctx context.Context) error {
		var err error
		for _, fn := range shutdownFuncs {
			err = errors.Join(err, fn(ctx))
		}
		shutdownFuncs = nil
		return errors.WithStack(err)
	}

	// handleErr 用户调用 shutdown 并合并返回的错误。
	handleErr := func(inErr error) {
		err = errors.Join(inErr, shutdown(ctx))
	}

	// 设置上下文传播器（用于跨服务传递追踪信息）。
	prop := newPropagator()
	otel.SetTextMapPropagator(prop)

	// 初始化资源
	res, err := NewResource(ctx, cfg.serviceName)
	if err != nil {
		handleErr(err)
		return shutdown, errors.WithStack(err)
	}

	// 初始化 tracer provider：仅外部导出开启时装配
	if Env.ExportExternal {
		tracerExporter, err := NewTraceExporter(ctx)
		if err != nil {
			handleErr(err)
			return shutdown, errors.WithStack(err)
		}
		shutdownFuncs = append(shutdownFuncs, tracerExporter.Shutdown)
		otel.SetTracerProvider(NewTraceProvider(tracerExporter, res))
	}

	// 初始化 meter provider：内置导出器恒装配，外部导出器按开关追加
	var metricExporters []sdkmetric.Exporter
	if Env.ExportExternal {
		meterExporter, err := NewMeterExporter(ctx)
		if err != nil {
			handleErr(err)
			return shutdown, errors.WithStack(err)
		}
		shutdownFuncs = append(shutdownFuncs, meterExporter.Shutdown)
		metricExporters = append(metricExporters, meterExporter)
	}
	shutdownFuncs = append(shutdownFuncs, cfg.metricExporter.Shutdown)
	metricExporters = append(metricExporters, cfg.metricExporter)
	otel.SetMeterProvider(NewMeterProvider(metricExporters, res, Env.InternalInterval))

	// 初始化 log provider：仅外部导出开启时装配
	if Env.ExportExternal {
		logExporter, err := NewLogExporter(ctx)
		if err != nil {
			handleErr(err)
			return shutdown, errors.WithStack(err)
		}
		shutdownFuncs = append(shutdownFuncs, logExporter.Shutdown)
		global.SetLoggerProvider(NewLogProvider(logExporter, res))
	}

	return shutdown, nil
}
