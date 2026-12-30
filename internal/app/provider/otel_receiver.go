package provider

import (
	"github.com/samber/do/v2"
	otlpgrpc "zhongkuisec.com/zhongkui/internal/adapter/grpc/otlp"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/config"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/grpc"
	"zhongkuisec.com/zhongkui/internal/pkg/otel"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// OtelGrpcServerLabel 是 OTLP 指标接收端 gRPC 服务器在依赖注入器中的命名标签。
const OtelGrpcServerLabel = "grpc.server." + base.OtelGrpcName

// newOtelGrpcServerProvider 构建 OTLP 指标接收端 gRPC 服务器。
// 接收端必须面向标准 OTLP 客户端，不挂载项目访问密钥认证拦截器；配置显式启用认证时拒绝启动。
func newOtelGrpcServerProvider() do.Provider[*grpc.Server] {
	return func(i do.Injector) (*grpc.Server, error) {
		viper, err := InvokeViper(i)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		cfg, err := grpc.ExtractServerConfig(viper, validator.Validate, base.OtelGrpcName)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		if cfg == nil || cfg.Auth.AccessKeyEnabled {
			return nil, errors.Newf(
				"otel gRPC receiver does not support access key authentication (grpc.server.%s.auth.accessKeyEnabled must be false)",
				base.OtelGrpcName,
			)
		}
		server, err := grpc.NewServerWithoutAuth(cfg, otel.GrpcServerOptions()...)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		return server, nil
	}
}

// NewOtelGrpcServer 返回 OTLP 指标接收端 gRPC 服务器的 provider 工厂。
func NewOtelGrpcServer() do.Provider[*grpc.Server] {
	return newOtelGrpcServerProvider()
}

// InjectOtelGrpcServer 向依赖注入器注册 OTLP 指标接收端 gRPC 服务器 provider。
func InjectOtelGrpcServer(i do.Injector) {
	do.ProvideNamed(i, OtelGrpcServerLabel, NewOtelGrpcServer())
}

// InvokeOtelGrpcServer 从依赖注入器解析 OTLP 指标接收端 gRPC 服务器，错误交由调用方处理。
func InvokeOtelGrpcServer(i do.Injector) (*grpc.Server, error) {
	return do.InvokeNamed[*grpc.Server](i, OtelGrpcServerLabel)
}

// MustInvokeOtelGrpcServer 从依赖注入器解析 OTLP 指标接收端 gRPC 服务器，失败时 panic。
func MustInvokeOtelGrpcServer(i do.Injector) *grpc.Server {
	return do.MustInvokeNamed[*grpc.Server](i, OtelGrpcServerLabel)
}

// newOtelReceiverProvider 构建 OTLP 指标接收服务：注入 raw 库、数据库日志器与 gRPC 服务器。
func newOtelReceiverProvider() do.Provider[*otlpgrpc.Service] {
	return func(i do.Injector) (*otlpgrpc.Service, error) {
		rawDB, err := InvokeRawDatabase(i)
		if err != nil {
			return nil, errors.Wrapf(err, "otel receiver: raw database unavailable")
		}
		logger, err := InvokeDatabaseLogger(i)
		if err != nil {
			return nil, errors.Wrapf(err, "otel receiver: database logger unavailable")
		}
		grpcServer, err := InvokeOtelGrpcServer(i)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		viper, err := InvokeViper(i)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		cfg, err := otel.ExtractConfig(viper, validator.Validate)
		if err != nil {
			return nil, errors.Wrapf(err, "otel receiver: extract config failed")
		}
		writer := metrics.NewIngestWriter(rawDB, logger, cfg.Metrics.BatchSize)
		if writer == nil {
			return nil, errors.New("otel receiver: raw database is nil")
		}
		service, err := otlpgrpc.NewService(otlpgrpc.Deps{
			GrpcServer: grpcServer,
			Writer:     writer,
			Logger:     logger,
		})
		if err != nil {
			return nil, errors.WithStack(err)
		}
		return service, nil
	}
}

// NewOtelReceiver 返回 OTLP 指标接收服务的 provider 工厂。
func NewOtelReceiver() do.Provider[*otlpgrpc.Service] {
	return newOtelReceiverProvider()
}

// InjectOtelReceiver 向依赖注入器注册 OTLP 指标接收服务 provider。
func InjectOtelReceiver(i do.Injector) {
	do.Provide(i, NewOtelReceiver())
}

// InvokeOtelReceiver 从依赖注入器解析 OTLP 指标接收服务，错误交由调用方处理。
func InvokeOtelReceiver(i do.Injector) (*otlpgrpc.Service, error) {
	return do.Invoke[*otlpgrpc.Service](i)
}

// MustInvokeOtelReceiver 从依赖注入器解析 OTLP 指标接收服务，失败时 panic。
func MustInvokeOtelReceiver(i do.Injector) *otlpgrpc.Service {
	return do.MustInvoke[*otlpgrpc.Service](i)
}

// DescribeOtelConfig 返回 OpenTelemetry 配置项描述。
func DescribeOtelConfig() config.ConfigDescriptions {
	return otel.DescribeConfig()
}
