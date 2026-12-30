// Package instrument 提供依赖 gin / gorm / redis / asynq 的 OpenTelemetry 埋点辅助，
// 与核心 otel 包隔离，避免仅需 OTel 客户端能力的进程链接这些重依赖。
package instrument

import (
	"context"
	"fmt"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/extra/redisotel/v9"
	"go.opentelemetry.io/contrib/instrumentation/github.com/gin-gonic/gin/otelgin"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"
	"gorm.io/plugin/opentelemetry/tracing"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/redis"
)

// AsynqServerMiddleware 返回 Asynq 任务处理中间件，为每个任务执行创建 trace span。
//
// span name 格式为 "asynq.task/{taskType}"，包含 taskType，taskID 等 attribute。
func AsynqServerMiddleware() asynq.MiddlewareFunc {
	tracer := otel.Tracer(fmt.Sprintf(`%s-asynq-server`, base.GlobalPrefix))
	return func(next asynq.Handler) asynq.Handler {
		return asynq.HandlerFunc(func(ctx context.Context, task *asynq.Task) error {
			spanName := fmt.Sprintf(`task.process.%s`, task.Type())
			ctx, span := tracer.Start(ctx, spanName)
			defer span.End()

			span.SetAttributes(
				attribute.String("task.id", task.ResultWriter().TaskID()),
				attribute.Int("task.payload_size", len(task.Payload())),
			)

			err := next.ProcessTask(ctx, task)
			if err != nil {
				span.RecordError(err)
				span.SetStatus(codes.Error, err.Error())
			}
			return errors.WithStack(err)
		})
	}
}

// TracedAsynqClient 包装 asynq.Client，在任务入队时自动创建追踪 span。
type TracedAsynqClient struct {
	*asynq.Client
	// tracer 用于为任务入队创建追踪 span 的 Tracer。
	tracer trace.Tracer
}

// WrapAsynqClient 把 asynq.Client 包装为带追踪能力的 TracedAsynqClient。
func WrapAsynqClient(cli *asynq.Client) *TracedAsynqClient {
	return &TracedAsynqClient{
		Client: cli,
		tracer: otel.Tracer(fmt.Sprintf(`%s-asynq-client`, base.GlobalPrefix)),
	}
}

// EnqueueContext 包装 asynq.Client.EnqueueContext，为带上下文的任务入队创建追踪 span。
func (c *TracedAsynqClient) EnqueueContext(ctx context.Context, task *asynq.Task, opts ...asynq.Option) (*asynq.TaskInfo, error) {
	spanName := fmt.Sprintf(`task.enqueue.%s`, task.Type())
	_, span := c.tracer.Start(ctx, spanName)
	defer span.End()

	info, err := c.Client.EnqueueContext(ctx, task, opts...)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return info, errors.WithStack(err)
	}
	span.SetAttributes(
		attribute.String("task.id", info.ID),
		attribute.String("task.group", info.Group),
		attribute.String("task.queue", info.Queue),
		attribute.String("task.state", info.State.String()),
		attribute.String("task.timeout", info.Timeout.String()),
		attribute.String("task.deadline", info.Deadline.Format(time.RFC3339)),
		attribute.String("task.completed_at", info.CompletedAt.Format(time.RFC3339)),
		attribute.Bool("task.is_orphaned", info.IsOrphaned),
		attribute.Int("task.max_retry", info.MaxRetry),
		attribute.Int("task.retried", info.Retried),
		attribute.Int("task.payload_size", len(info.Payload)),
	)
	return info, errors.WithStack(err)
}

// InjectRedisClient 为 Redis 客户端注入 OpenTelemetry 的链路追踪与指标采集。
func InjectRedisClient(client *redis.Client) error {
	if err := redisotel.InstrumentTracing(client.Client); err != nil {
		return errors.WithStack(err)
	}
	if err := redisotel.InstrumentMetrics(client.Client); err != nil {
		return errors.WithStack(err)
	}

	return nil
}

// GormPlugin 返回 GORM 的 OTEL 插件，自动为数据库操作创建 trace span。
func GormPlugin() gorm.Plugin {
	return tracing.NewPlugin()
}

// GinMiddleware 返回基于 otelgin 的 Gin 中间件，为 HTTP 请求创建追踪 span。
func GinMiddleware(name string) gin.HandlerFunc {
	return otelgin.Middleware(name)
}
