// Package captureapp 为独立采集二进制 zki-capture 装配最小依赖集合：
// 配置、抓包日志、reporter gRPC 客户端、仅上传 S3 客户端、抓包客户端与核心 OTel。
// 不初始化数据库、Redis、etcd、HTTP / worker / gRPC 服务端与 AI 等重依赖。
package captureapp

import (
	"context"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/adapter/capture"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/config"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/grpc"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/otel"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// App 保存独立采集二进制的运行依赖与关闭资源。
type App struct {
	// Viper 是当前进程的配置实例，供抓包命令读取命令行覆盖项。
	Viper *viper.Viper
	// Capture 是抓包客户端实例。
	Capture *capture.CaptureClient

	// grpcClient 是 reporter gRPC 客户端连接，关闭时需释放。
	grpcClient *grpc.Client
	// otelShutdown 关闭 OTel 各导出目标。
	otelShutdown func(context.Context) error
}

// New 基于执行中的命令构建最小采集运行依赖。
func New(ctx context.Context, cmd *cobra.Command) (*App, error) {
	return newFromViper(ctx, config.NewDefaultViperWithCmd(cmd))
}

func newFromViper(ctx context.Context, v *viper.Viper) (app *App, err error) {
	var cleanups []func() error
	defer func() {
		if err == nil {
			return
		}
		for i := len(cleanups) - 1; i >= 0; i-- {
			_ = cleanups[i]()
		}
	}()

	otelCfg, err := otel.ExtractConfig(v, validator.Validate)
	if err != nil {
		return nil, errors.Wrapf(err, "capture: extract otel config failed")
	}
	otelShutdown, err := otel.Setup(
		ctx,
		otel.WithServiceName(base.CaptureLoggerName),
		otel.WithConfig(*otelCfg),
	)
	if err != nil {
		return nil, errors.Wrapf(err, "capture: setup otel failed")
	}
	cleanups = append(cleanups, func() error { return otelShutdown(context.Background()) })

	loggerCfg, err := logging.ExtractConfig(v, validator.Validate, base.CaptureLoggerName)
	if err != nil {
		return nil, errors.Wrapf(err, "capture: extract logger config failed")
	}
	logger, err := logging.NewProductionLogger(loggerCfg.ToZapConfig())
	if err != nil {
		return nil, errors.Wrapf(err, "capture: create logger failed")
	}
	logger = otel.WrapSugaredLogger(logger, base.CaptureLoggerName)

	grpcCfg, err := grpc.ExtractClientConfig(v, validator.Validate, base.ReporterGrpcName)
	if err != nil {
		return nil, errors.Wrapf(err, "capture: extract reporter grpc config failed")
	}
	grpcClient, err := grpc.NewClient(grpcCfg, otel.GrpcClientOptions()...)
	if err != nil {
		return nil, errors.Wrapf(err, "capture: create reporter grpc client failed")
	}
	cleanups = append(cleanups, grpcClient.Shutdown)

	s3Cfg, err := s3.ExtractConfig(v, validator.Validate)
	if err != nil {
		return nil, errors.Wrapf(err, "capture: extract s3 config failed")
	}
	s3Client, err := s3.NewUploadOnlyS3Client(s3Cfg, otel.S3ClientOptions()...)
	if err != nil {
		return nil, errors.Wrapf(err, "capture: create s3 client failed")
	}

	captureCfg, err := capture.ExtractConfig(v, validator.Validate)
	if err != nil {
		return nil, errors.Wrapf(err, "capture: extract capture config failed")
	}
	client := capture.NewCaptureClient(
		logger,
		reporter_v1.NewReporterServiceClient(grpcClient),
		grpcClient,
		s3Client,
		captureCfg,
	)
	return &App{
		Viper:        v,
		Capture:      client,
		grpcClient:   grpcClient,
		otelShutdown: otelShutdown,
	}, nil
}

// Shutdown 按抓包客户端、gRPC 连接、OTel 的顺序释放资源。
func (a *App) Shutdown(ctx context.Context) error {
	var err error
	if a.Capture != nil {
		err = errors.Join(err, errors.WithStack(a.Capture.Shutdown()))
	}
	if a.grpcClient != nil {
		err = errors.Join(err, errors.WithStack(a.grpcClient.Shutdown()))
	}
	if a.otelShutdown != nil {
		err = errors.Join(err, a.otelShutdown(ctx))
	}
	return err
}
