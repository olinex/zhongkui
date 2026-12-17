// Package feedbackloop 提供反馈闭环相关的 asynq 任务处理器。
// EvaluateHandler 消费普通 cron 定时任务 feedbackloop:evaluate：按窗口把 L1 埋点聚合成
// L2 指标窗口快照；任务只做「读指标 + 写快照」，失败仅告警等待下个周期，
// 绝不重试风暴式冲击数据库。
package feedbackloop

import (
	// 标准库
	"context"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps"
	domain "zhongkuisec.com/zhongkui/internal/domain/feedbackloop"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// evaluateTaskPayload 是评估任务的固定参数：缺省值与取值范围由 default / binding 标签声明，
// 不以包内常量兜底；窗口长度必须为正，回看偏移允许 0（表示不偏移）。
type evaluateTaskPayload struct {
	TrendStatsPayload
	// Window 评估窗口长度。
	Window serializer.DurationNS `json:"window" default:"15m" binding:"required,gt=0"`
	// Lookback 窗口右边界相对当前时刻的回看偏移。
	Lookback serializer.DurationNS `json:"lookback" default:"5m" binding:"gte=0"`
	// QuantileMinSamples 分位型指标的最小样本量门槛：低于该值时插值不可靠，快照状态落 insufficient_data。
	QuantileMinSamples int `json:"quantileMinSamples" default:"20" binding:"required,min=1"`
	// RatioMinSamples 比率 / 索引型指标的最小样本量门槛：低于该值时只展示不解读，快照状态落 insufficient_data。
	RatioMinSamples int `json:"ratioMinSamples" default:"30" binding:"required,min=1"`
}

// evaluateWindow 是一次评估的时间窗口 [From, To)。
type evaluateWindow struct {
	// From 窗口起始时刻（含）。
	From time.Time
	// To 窗口结束时刻（不含）。
	To time.Time
}

// EvaluateHandler 周期评估处理器，消费 feedbackloop:evaluate 任务。
// 流程：解析窗口参数 -> 计算窗口 -> 聚合生成/更新 L2 指标窗口快照。
type EvaluateHandler struct {
	// logger 日志记录器。
	logger *logging.Logger
	// rollups L2 指标窗口聚合服务（内部持有 core 库与 raw 库连接）。
	rollups *domain.RollupService
}

// 编译期断言：确保 EvaluateHandler 实现了 etl.Handler 接口。
var _ etl.Handler = (*EvaluateHandler)(nil)

// NewEvaluateHandler 由显式依赖创建周期评估处理器。
// 库连接缺失时构造仍成功，由 Do 记录告警并跳过本轮，
// 避免单个库不可用导致 worker 启动失败或任务持续重试。
func NewEvaluateHandler(d *handlerdeps.Deps) *EvaluateHandler {
	logger := d.DatabaseLogger
	return &EvaluateHandler{
		logger:  logger,
		rollups: domain.NewRollupService(d.CoreDB, d.RawDB, logger),
	}
}

// Do 执行一次周期评估：计算窗口 -> 聚合 L2 指标快照。
//
// 平台级任务：上下文租户显式置空，使埋点与快照归属平台级，租户维度由服务层按聚合结果拆分。
// 失败语义为「仅告警」：库不可用、窗口聚合失败均记录告警后返回 nil，等待下个 cron 周期重新评估。
// 每次执行记录一次评估阶段耗时（Domain 留空：评估横跨三个识别域）。
func (h *EvaluateHandler) Do(ctx context.Context, task etl.Task) error {
	ctx = metrics.WithTenant(ctx, "")
	start := time.Now()
	ev := metrics.Event{Stage: metrics.StageEvaluate}
	defer func() {
		metrics.Duration(ctx, ev, time.Since(start))
	}()

	payload, err := parseEvaluateTaskParams(task.Payload())
	if err != nil {
		// 载荷非法属配置错误：返回错误交由调度重试与告警，不静默使用缺省窗口。
		h.logger.Ctx(ctx).Warnf("feedbackloop evaluate: parse task payload failed: %v", err)
		return errors.WithStack(err)
	}
	window := computeEvaluateWindow(time.Now(), payload.Window.Std(), payload.Lookback.Std())

	rows, err := h.rollups.Evaluate(ctx, window.From, window.To,
		payload.QuantileMinSamples, payload.RatioMinSamples, payload.BaselineDays)
	if err != nil {
		h.logger.Ctx(ctx).Warnf("feedbackloop evaluate: rollup window %s ~ %s failed: %v",
			window.From.Format(time.RFC3339), window.To.Format(time.RFC3339), err)
		return nil
	}

	h.logger.Ctx(ctx).Infof(
		"feedbackloop evaluate: window %s ~ %s rollups=%d",
		window.From.Format(time.RFC3339), window.To.Format(time.RFC3339),
		len(rows))
	return nil
}

// computeEvaluateWindow 计算评估窗口：右边界取 now 前移 lookback 并截断到分钟，
// 左边界为右边界前移 window，保证窗口左闭右开且 From 早于 To。
// 纯函数，便于单测覆盖截断与边界。
func computeEvaluateWindow(now time.Time, window, lookback time.Duration) evaluateWindow {
	to := now.Add(-lookback).Truncate(time.Minute)
	return evaluateWindow{From: to.Add(-window), To: to}
}

// parseEvaluateTaskParams 从游标任务载荷解码评估参数：default 标签填默认值，binding 标签校验。
func parseEvaluateTaskParams(raw []byte) (evaluateTaskPayload, error) {
	_, payload, err := pipeline.DecodeCursorTaskPayload[evaluateTaskPayload](raw)
	return payload, err
}
