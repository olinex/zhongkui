package pipeline

import (
	// 标准库
	"slices"

	// 第三方
	"github.com/hibiken/asynq"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TaskState 是异步任务状态的具名类型：取值空间即 asynq 的任务状态字符串。
// 状态字面量仍以 asynq 为唯一来源，视图层等消费方经本类型声明字段，
// 避免用裸 string 承载枚举取值。
type TaskState string

// taskStateValues 按接口约定的顺序把 asynq 任务状态转换为具名类型取值。
func taskStateValues(states ...asynq.TaskState) []TaskState {
	values := make([]TaskState, 0, len(states))
	for _, state := range states {
		values = append(values, TaskState(state.String()))
	}
	return values
}

var (
	// allTaskStates 任务查询允许的全部状态。
	allTaskStates = taskStateValues(
		asynq.TaskStatePending,
		asynq.TaskStateActive,
		asynq.TaskStateAggregating,
		asynq.TaskStateScheduled,
		asynq.TaskStateRetry,
		asynq.TaskStateArchived,
		asynq.TaskStateCompleted,
	)
	// deletableTaskStates 批量删除允许的状态：运行中的任务不可删除。
	deletableTaskStates = taskStateValues(
		asynq.TaskStatePending,
		asynq.TaskStateAggregating,
		asynq.TaskStateScheduled,
		asynq.TaskStateRetry,
		asynq.TaskStateArchived,
		asynq.TaskStateCompleted,
	)
	// runnableTaskStates 重新运行允许的状态：仅处于可重放阶段的任务可重跑。
	runnableTaskStates = taskStateValues(
		asynq.TaskStateAggregating,
		asynq.TaskStateScheduled,
		asynq.TaskStateRetry,
		asynq.TaskStateArchived,
	)
)

// TaskStateValues 返回任务查询允许的全部状态（副本）。
func TaskStateValues() []TaskState {
	return slices.Clone(allTaskStates)
}

// DeletableTaskStateValues 返回批量删除允许的状态（副本）。
func DeletableTaskStateValues() []TaskState {
	return slices.Clone(deletableTaskStates)
}

// RunnableTaskStateValues 返回重新运行允许的状态（副本）。
func RunnableTaskStateValues() []TaskState {
	return slices.Clone(runnableTaskStates)
}

// init 注册任务查询、批量删除与重新运行各自允许的状态集合。
// 三类接口的操作语义不同，不能共用全量状态枚举而放宽原有入参边界。
func init() {
	enum.Register(enum.Type{Name: "pipelineTaskState", Entries: enum.EntriesOf(TaskStateValues())})
	enum.Register(enum.Type{Name: "pipelineDeletableTaskState", Entries: enum.EntriesOf(DeletableTaskStateValues())})
	enum.Register(enum.Type{Name: "pipelineRunnableTaskState", Entries: enum.EntriesOf(RunnableTaskStateValues())})
}
