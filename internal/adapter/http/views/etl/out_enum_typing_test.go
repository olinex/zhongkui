package etl

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/jobs"
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
)

// 编译期守卫：任务类型与任务状态字段必须使用 jobs.TaskType / pipeline.TaskState
// （枚举类 taskType / pipelineTaskState），任一字段回退为基础类型（如 string）
// 都会使本文件编译失败。
var (
	_ jobs.TaskType      = PipelineTaskInfo{}.Type
	_ pipeline.TaskState = PipelineTaskInfo{}.State
	_ jobs.TaskType      = PipelineProcessingTaskInfo{}.Type
)
