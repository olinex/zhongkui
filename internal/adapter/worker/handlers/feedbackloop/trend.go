package feedbackloop

import (
	// 标准库
	"context"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/worker/handlerdeps"
	domain "zhongkuisec.com/zhongkui/internal/domain/feedbackloop"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// TrendStatsPayload 是写入趋势字段所需的统计口径：评估任务在写主值后立即补写本窗口趋势字段，
// 趋势任务补算历史窗口，两者必须同口径，故默认值与取值范围只在此声明一次。
type TrendStatsPayload struct {
	// BaselineDays 趋势字段回看的历史天数：决定相邻窗口变化率、7 日滚动均值 / 斜率与基线
	// z 分数的数据范围。
	BaselineDays int `json:"baselineDays" default:"28" binding:"required,min=1,max=365"`
}

// trendTaskPayload 是趋势重算任务的固定参数：缺省值与取值范围由 default / binding 标签声明。
type trendTaskPayload struct {
	TrendStatsPayload
	// Window 趋势重算窗口长度，覆盖最近若干小时的窗口快照。
	Window serializer.DurationNS `json:"window" default:"24h" binding:"required,gt=0"`
}

// TrendHandler 趋势字段重算处理器，消费 identification:trend 任务：
// 对最近窗口内已落库的 L2 快照重算趋势字段，不回写指标主值。
type TrendHandler struct {
	// logger 日志记录器。
	logger *logging.Logger
	// rollups L2 指标窗口聚合服务（内部持有 core 库与 raw 库连接）。
	rollups *domain.RollupService
}

// 编译期断言：确保 TrendHandler 实现了 etl.Handler 接口。
var _ etl.Handler = (*TrendHandler)(nil)

// NewTrendHandler 由显式依赖创建趋势重算处理器。
// 库连接缺失时构造仍成功，由 Do 记录告警并跳过本轮，
// 避免单个库不可用导致 worker 启动失败或任务持续重试。
func NewTrendHandler(d *handlerdeps.Deps) *TrendHandler {
	logger := d.DatabaseLogger
	return &TrendHandler{
		logger:  logger,
		rollups: domain.NewRollupService(d.CoreDB, d.RawDB, logger),
	}
}

// Do 执行一次趋势重算：计算最近 24h 窗口并重算窗口内快照的趋势字段。
//
// 失败语义为「仅告警」：raw 库缺失、快照加载或回写失败均记录告警后返回 nil，
// 等待下个 cron 周期重新计算。每次执行记录一次耗时日志。
func (h *TrendHandler) Do(ctx context.Context, task etl.Task) error {
	_, payload, err := pipeline.DecodeCursorTaskPayload[trendTaskPayload](task.Payload())
	if err != nil {
		h.logger.Ctx(ctx).Warnf("identification trend: parse task payload failed: %v", err)
		return errors.WithStack(err)
	}
	start := time.Now()
	from, to := computeTrendWindow(time.Now(), payload.Window.Std())

	if err := h.rollups.RefreshTrends(ctx, from, to, payload.BaselineDays); err != nil {
		h.logger.Ctx(ctx).Warnf("identification trend: refresh trends of window %s ~ %s failed after %s: %v",
			from.Format(time.RFC3339), to.Format(time.RFC3339), time.Since(start), err)
		return nil
	}

	h.logger.Ctx(ctx).Infof("identification trend: window %s ~ %s baselineDays=%d refreshed in %s",
		from.Format(time.RFC3339), to.Format(time.RFC3339), payload.BaselineDays, time.Since(start))
	return nil
}

// computeTrendWindow 计算趋势重算窗口：右边界取当前时刻截断到分钟（保证窗口终点已落库），
// 左边界为右边界前移 window。纯函数，便于单测覆盖截断与边界。
func computeTrendWindow(now time.Time, window time.Duration) (time.Time, time.Time) {
	to := now.Truncate(time.Minute)
	return to.Add(-window), to
}
