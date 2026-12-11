// Package apitree 提供 API 识别树相关的 asynq 任务处理器。
// LearnHandler 消费游标调度器投递的 apitree:http:learn 任务：
// 以任务载荷中的游标时间点所在小时为目标批次，加载上一批次树、
// 追加窗口内入库的 HTTP 流量并写回新批次，实现 API 树随流量反馈生长；
// 任务只由 etcd 选主成功的调度器实例触发，保证树数据单写。
package apitree

import (
	"context"

	"github.com/samber/do/v2"

	"zhongkuisec.com/zhongkui/internal/apitree/recognizer"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/etl"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
	"zhongkuisec.com/zhongkui/internal/provider"
)

const (
	// LearnTask API 树批次学习任务类型，由游标调度器按 cron/interval 触发。
	LearnTask = "apitree:http:learn"
)

// 编译期断言：确保 LearnHandler 实现了 etl.Handler 接口。
var _ etl.Handler = (*LearnHandler)(nil)

// LearnHandler API 树批次学习处理器。
// 流程：解析任务载荷中的游标时间点 -> 定位目标批次 -> 加载上一批次树
// -> 追加窗口内流量 -> 写回目标批次并广播快照变更事件。
type LearnHandler struct {
	// learner API 树学习器
	learner *recognizer.Learner
	// logger 日志记录器
	logger *logging.Logger
}

// NewLearnHandler 从 do.Injector 解析依赖并创建 API 树学习处理器。
func NewLearnHandler(i do.Injector) *LearnHandler {
	return &LearnHandler{
		learner: provider.MustInvokeApiLearner(i),
		logger:  provider.MustInvokeDatabaseLogger(i),
	}
}

// Do 执行一次批次学习。
// 学习时间取自任务载荷中的游标时间点（CursorTaskPayload.TriggerAt），
// 即使积压补投或重试也按同一时间点计算批次，配合批次幂等保证不重复学习。
// 载荷解析失败或缺失 triggerAt 时返回错误触发任务重试。
func (h *LearnHandler) Do(ctx context.Context, task etl.Task) error {
	triggerAt, _, err := pipeline.ParseCursorTaskPayload(task.Payload())
	if err != nil {
		return errors.WithStack(err)
	}
	if triggerAt.IsZero() {
		return errors.New("apitree learn: the cursor task payload is missing triggerAt")
	}
	return h.learner.Learn(ctx, triggerAt)
}
