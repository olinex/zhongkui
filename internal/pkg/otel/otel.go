// Package otel（本文件）提供 OpenTelemetry 的初始化入口：装配上下文传播器、
// 资源及各 Provider，并返回统一的关闭函数。
package otel

import (
	"context"
	"sort"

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
	// config 是 [otel] 配置，提供指标导出目标集合与导出周期。
	config Config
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

// WithConfig 设置 OpenTelemetry 配置（[otel] 配置段），
// 用于按 [otel.metrics.exporters.<name>] 装配多个指标导出目标。
func WithConfig(cfg Config) Option {
	return func(o *options) {
		o.config = cfg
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
// 指标导出目标由 [otel.metrics.exporters.<name>] 配置：为每个启用的目标建立独立
// 周期 reader；未启用任何目标时不设置 MeterProvider（保持 no-op 行为）。
// trace / log 外部导出由 Env.ExportExternal 控制：开启时创建 OTLP / 标准输出导出器，
// 关闭时不设置 Tracer / Logger Provider。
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

	// 初始化 meter provider：按配置为每个启用的导出目标建立独立周期 reader
	metricExporters, err := buildMetricExporters(ctx, cfg.config.Metrics.Exporters)
	if err != nil {
		handleErr(err)
		return shutdown, errors.WithStack(err)
	}
	if len(metricExporters) > 0 {
		for _, exp := range metricExporters {
			shutdownFuncs = append(shutdownFuncs, exp.Shutdown)
		}
		otel.SetMeterProvider(NewMeterProvider(metricExporters, res, cfg.config.Metrics.Interval))
	}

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

// buildMetricExporters 按目标名排序构建全部启用的指标导出器。
// 排序保证装配顺序与 shutdown 顺序确定，便于测试与排障。
func buildMetricExporters(ctx context.Context, exporters map[string]ExporterConfig) ([]sdkmetric.Exporter, error) {
	names := make([]string, 0, len(exporters))
	for name, cfg := range exporters {
		if cfg.Enabled {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	built := make([]sdkmetric.Exporter, 0, len(names))
	for _, name := range names {
		exp, err := newMetricExporter(ctx, exporters[name])
		if err != nil {
			for _, created := range built {
				_ = created.Shutdown(ctx)
			}
			return nil, errors.Wrapf(err, "otel: create metric exporter %s failed", name)
		}
		built = append(built, exp)
	}
	return built, nil
}
