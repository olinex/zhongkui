package pipeline

import (
	// 第三方
	"github.com/hibiken/asynq"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// taskStateValues 按接口约定的顺序输出 Asynq 任务状态字符串。
func taskStateValues(states ...asynq.TaskState) []string {
	values := make([]string, 0, len(states))
	for _, state := range states {
		values = append(values, state.String())
	}
	return values
}

// init 注册任务查询、批量删除与重新运行各自允许的状态集合。
// 三类接口的操作语义不同，不能共用全量状态枚举而放宽原有入参边界。
func init() {
	allStates := taskStateValues(
		asynq.TaskStatePending,
		asynq.TaskStateActive,
		asynq.TaskStateAggregating,
		asynq.TaskStateScheduled,
		asynq.TaskStateRetry,
		asynq.TaskStateArchived,
		asynq.TaskStateCompleted,
	)
	deletableStates := taskStateValues(
		asynq.TaskStatePending,
		asynq.TaskStateAggregating,
		asynq.TaskStateScheduled,
		asynq.TaskStateRetry,
		asynq.TaskStateArchived,
		asynq.TaskStateCompleted,
	)
	runnableStates := taskStateValues(
		asynq.TaskStateAggregating,
		asynq.TaskStateScheduled,
		asynq.TaskStateRetry,
		asynq.TaskStateArchived,
	)

	enum.Register(enum.Type{Name: "pipelineTaskState", Entries: enum.EntriesOf(allStates)})
	enum.Register(enum.Type{Name: "pipelineDeletableTaskState", Entries: enum.EntriesOf(deletableStates)})
	enum.Register(enum.Type{Name: "pipelineRunnableTaskState", Entries: enum.EntriesOf(runnableStates)})
}
