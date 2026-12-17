// Package otel（本文件）负责构建 OpenTelemetry 资源信息，汇聚 SDK、进程、
// 系统、容器、主机及部署环境等属性。
package otel

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	sdkresource "go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/version"
)

// NewResource 构建 OpenTelemetry 资源，自动采集环境、SDK、进程与主机等属性。
// serviceName 非空时作为 service.name 的默认值（进程角色，如 web / worker / grpc / capture），
// 仍可被环境变量 OTEL_SERVICE_NAME 覆盖。
func NewResource(ctx context.Context, serviceName string) (*sdkresource.Resource, error) {
	attrs := []attribute.KeyValue{
		semconv.DeploymentEnvironment(base.Env.Environment),
		semconv.ServiceVersion(version.Short()),
	}
	if serviceName != "" {
		attrs = append(attrs, semconv.ServiceName(serviceName))
	}

	res, err := sdkresource.New(
		ctx,
		// 进程内声明的属性排在环境变量探测之前：资源属性按探测顺序合并、后者覆盖前者，
		// 这样 OTEL_RESOURCE_ATTRIBUTES 与 OTEL_SERVICE_NAME 始终优先于代码默认值。
		sdkresource.WithAttributes(attrs...),
		sdkresource.WithFromEnv(),      // 从环境变量 OTEL_RESOURCE_ATTRIBUTES 和 OTEL_SERVICE_NAME 中发现并提供属性。
		sdkresource.WithTelemetrySDK(), // 发现并提供所使用的 OpenTelemetry SDK 信息。
		sdkresource.WithProcess(),      // 发现并提供当前进程信息。
		sdkresource.WithOS(),           // 发现并提供操作系统信息。
		sdkresource.WithContainer(),    // 发现并提供容器信息。
		sdkresource.WithHost(),         // 发现并提供主机信息。
	)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return res, nil
}
