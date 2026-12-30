package otel

import (
	"context"
	"net/http"

	"go.opentelemetry.io/contrib/bridges/otelzap"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.opentelemetry.io/otel/log/global"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	g "google.golang.org/grpc"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
)

// contextStrippingCore 从 zap 字段中过滤掉 context.Context 类型的值，
// 避免这些字段被序列化到 stdout/控制台输出中产生冗余信息。
// context 仅保留给 otelzap core 用于 trace 关联。
type contextStrippingCore struct {
	zapcore.Core
}

// With 返回携带过滤后字段的新 Core，剔除 context.Context 字段。
func (c *contextStrippingCore) With(fields []zapcore.Field) zapcore.Core {
	return &contextStrippingCore{c.Core.With(stripContextFields(fields))}
}

// Check 透传底层 Core，判断该日志条目是否需要记录。
func (c *contextStrippingCore) Check(ent zapcore.Entry, ce *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	return c.Core.Check(ent, ce)
}

// Write 剔除 context.Context 字段后写入底层 Core。
func (c *contextStrippingCore) Write(ent zapcore.Entry, fields []zapcore.Field) error {
	return c.Core.Write(ent, stripContextFields(fields))
}

func stripContextFields(fields []zapcore.Field) []zapcore.Field {
	if len(fields) == 0 {
		return fields
	}
	filtered := make([]zapcore.Field, 0, len(fields))
	for _, f := range fields {
		if _, ok := f.Interface.(context.Context); ok {
			continue
		}
		filtered = append(filtered, f)
	}
	return filtered
}

// WrapLogger 将已有的 *zap.Logger 包装，使其通过 OpenTelemetry 导出日志。
//
// name 参数对应 otelzap 的 logger name，用于在 log.LoggerProvider 中区分不同 logger。
func WrapLogger(logger *zap.Logger, name string) *zap.Logger {
	otelCore := otelzap.NewCore(name, otelzap.WithLoggerProvider(global.GetLoggerProvider()))
	// 原始 console core 用 contextStrippingCore 包裹，去掉 context.Context 字段避免 stdout 冗余
	consoleCore := &contextStrippingCore{logger.Core()}
	return logger.WithOptions(zap.WrapCore(func(_ zapcore.Core) zapcore.Core {
		return zapcore.NewTee(consoleCore, otelCore)
	}))
}

// WrapSugaredLogger 将已有的 *logging.Logger 包装，使其通过 OTEL 导出日志。
// 同时启用 logging.EnableCtx()，使 logger.Ctx(ctx) 将 context 注入日志字段供 otelzap trace 关联。
func WrapSugaredLogger(logger *logging.Logger, name string) *logging.Logger {
	logging.EnableCtx()
	wrapped := WrapLogger(logger.Desugar(), name).Sugar()
	return &logging.Logger{SugaredLogger: wrapped}
}

// GrpcServerOptions 返回 gRPC Server 的 OTEL stats handler 选项。
func GrpcServerOptions() []g.ServerOption {
	return []g.ServerOption{
		g.StatsHandler(otelgrpc.NewServerHandler()),
	}
}

// GrpcClientOptions 返回 gRPC Client 的 OTEL stats handler 拨号选项。
func GrpcClientOptions() []g.DialOption {
	return []g.DialOption{
		g.WithStatsHandler(otelgrpc.NewClientHandler()),
	}
}

// EtcdDialOptions 返回 etcd 客户端使用的 OTEL gRPC 拨号选项。
//
// etcd client/v3 底层使用 gRPC 通信，通过注入 otelgrpc 拦截器实现链路追踪。
func EtcdDialOptions() []g.DialOption {
	return []g.DialOption{
		g.WithStatsHandler(otelgrpc.NewClientHandler()),
	}
}

// S3ClientOptions 返回 S3 客户端的 OTEL 追踪选项（经自定义 RoundTripper 埋点）。
func S3ClientOptions() []s3.ClientOption {
	return []s3.ClientOption{
		s3.WithTransport(s3.NewOtelRoundTripper(http.DefaultTransport)),
	}
}
