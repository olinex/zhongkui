package otlp

import (
	"context"
	"time"

	collectormetricsv1 "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/grpc"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// Deps 是 OTLP 指标接收服务的显式依赖集合。
type Deps struct {
	// GrpcServer gRPC 服务器实例，服务注册与启动均作用于该实例。
	GrpcServer *grpc.Server
	// Writer 指标明细写入器（写入 raw 库 otel_metric_points）。
	Writer MetricWriter
	// Logger 结构化日志记录器，用于记录写入失败等告警。
	Logger *logging.Logger
}

// NewService 由显式依赖装配 OTLP 指标接收服务并注册 MetricsService。
func NewService(deps Deps) (*Service, error) {
	if deps.GrpcServer == nil {
		return nil, errors.New("otlp receiver: gRPC server is required")
	}
	if deps.Writer == nil {
		return nil, errors.New("otlp receiver: metric writer is required")
	}
	srv := newService(deps.Writer, deps.Logger)
	srv.grpc = deps.GrpcServer
	collectormetricsv1.RegisterMetricsServiceServer(deps.GrpcServer, srv)
	return srv, nil
}

// Run 启动 gRPC 服务，等待上下文取消后优雅关闭或启动失败退出。
func (s *Service) Run(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() {
		if s.logger != nil {
			s.logger.Ctx(ctx).Info("otlp metrics receiver listening")
		}
		if err := s.grpc.Serve(); err != nil {
			errCh <- errors.WithStack(err)
		}
	}()

	select {
	case <-ctx.Done():
		if s.logger != nil {
			s.logger.Ctx(ctx).Info("otlp metrics receiver received shutdown signal")
		}
		timer := time.AfterFunc(5*time.Second, func() {
			if s.logger != nil {
				s.logger.Ctx(ctx).Warn("otlp metrics receiver graceful stop timeout")
			}
			s.grpc.Stop()
		})
		defer timer.Stop()
		s.grpc.GracefulStop()
		return nil
	case err := <-errCh:
		return errors.WithStack(err)
	}
}
