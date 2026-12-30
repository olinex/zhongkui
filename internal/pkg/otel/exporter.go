// Package otel（本文件）负责按配置创建 Trace / Log 的 OTLP 或标准输出导出器，
// 以及按 [otel.metrics.exporters.<name>] 创建指标导出器。
package otel

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutlog"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutmetric"
	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"

	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

var (
	errInvalidProvider     = errors.New("invalid provider")
	errInvalidOTLPProtocol = errors.New("invalid OTLP protocol")
)

// NewTraceExporter 按配置创建链路导出器，支持标准输出与 OTLP（http/grpc）两种方式。
func NewTraceExporter(ctx context.Context) (sdktrace.SpanExporter, error) {
	switch Env.Provider {
	case ProviderStdout:
		return stdouttrace.New(
			stdouttrace.WithPrettyPrint(),
		)
	case ProviderOtlp:
		switch Env.OtlpProtocol {
		case Http:
			return otlptracehttp.New(ctx)
		case Grpc:
			return otlptracegrpc.New(ctx)
		default:
			return nil, errInvalidOTLPProtocol
		}
	default:
		return nil, errInvalidProvider
	}
}

// deltaTemporalitySelector 对全部仪器类型返回 delta 时序，使接收端与区间求和均不重复计数。
func deltaTemporalitySelector(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.DeltaTemporality
}

// newMetricExporter 按单个导出目标配置创建指标导出器。
// 全部协议均强制 delta 时序，避免累计值在接收端或区间聚合时重复计数。
func newMetricExporter(ctx context.Context, cfg ExporterConfig) (sdkmetric.Exporter, error) {
	switch cfg.Protocol {
	case Grpc:
		opts := []otlpmetricgrpc.Option{
			otlpmetricgrpc.WithTemporalitySelector(deltaTemporalitySelector),
		}
		if strings.Contains(cfg.Endpoint, "://") {
			opts = append(opts, otlpmetricgrpc.WithEndpointURL(cfg.Endpoint))
		} else {
			opts = append(opts, otlpmetricgrpc.WithEndpoint(cfg.Endpoint))
		}
		if cfg.Insecure {
			opts = append(opts, otlpmetricgrpc.WithInsecure())
		}
		if cfg.Timeout > 0 {
			opts = append(opts, otlpmetricgrpc.WithTimeout(cfg.Timeout))
		}
		if cfg.Compression == CompressionGzip {
			opts = append(opts, otlpmetricgrpc.WithCompressor(cfg.Compression))
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlpmetricgrpc.WithHeaders(cfg.Headers))
		}
		return otlpmetricgrpc.New(ctx, opts...)
	case Http:
		opts := []otlpmetrichttp.Option{
			otlpmetrichttp.WithTemporalitySelector(deltaTemporalitySelector),
		}
		if strings.Contains(cfg.Endpoint, "://") {
			opts = append(opts, otlpmetrichttp.WithEndpointURL(cfg.Endpoint))
		} else {
			opts = append(opts, otlpmetrichttp.WithEndpoint(cfg.Endpoint))
		}
		if cfg.Insecure {
			opts = append(opts, otlpmetrichttp.WithInsecure())
		}
		if cfg.Timeout > 0 {
			opts = append(opts, otlpmetrichttp.WithTimeout(cfg.Timeout))
		}
		if cfg.Compression == CompressionGzip {
			opts = append(opts, otlpmetrichttp.WithCompression(otlpmetrichttp.GzipCompression))
		}
		if len(cfg.Headers) > 0 {
			opts = append(opts, otlpmetrichttp.WithHeaders(cfg.Headers))
		}
		return otlpmetrichttp.New(ctx, opts...)
	case ProviderStdout:
		return stdoutmetric.New(
			stdoutmetric.WithPrettyPrint(),
			stdoutmetric.WithTemporalitySelector(deltaTemporalitySelector),
		)
	default:
		return nil, errors.Newf("invalid metric exporter protocol %q", cfg.Protocol)
	}
}

// NewLogExporter 按配置创建日志导出器，支持标准输出与 OTLP（http/grpc）两种方式。
func NewLogExporter(ctx context.Context) (sdklog.Exporter, error) {
	switch Env.Provider {
	case ProviderStdout:
		return stdoutlog.New(
			stdoutlog.WithPrettyPrint(),
		)
	case ProviderOtlp:
		switch Env.OtlpProtocol {
		case Http:
			return otlploghttp.New(ctx)
		case Grpc:
			return otlploggrpc.New(ctx)
		default:
			return nil, errInvalidOTLPProtocol
		}
	default:
		return nil, errInvalidProvider
	}
}
