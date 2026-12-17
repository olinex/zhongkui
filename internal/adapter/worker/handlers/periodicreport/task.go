// Package periodicreport 提供周期性报告计划的 asynq 任务处理器。
// DispatchHandler 消费 periodic-report:plan:dispatch 定时任务：每分钟扫描到期计划并投递 periodic-report:plan:run；
// RunHandler 消费 periodic-report:plan:run 任务：按触发时间点加载计划与技能，调用 Agent 生成 Markdown
// 报告并写入对象存储，最终收敛运行记录状态；CleanupHandler 消费 periodic-report:run:cleanup 定时任务：
// 按保留天数清理过期报告对象与运行记录，并停用已到期计划。
package periodicreport

import (
	// 标准库
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/pipeline"
)

// planRunTaskPayload 是 periodic-report:plan:run 的固定参数：计划 ID 必填且为正整数。
type planRunTaskPayload struct {
	// PlanID 报告计划主键。
	PlanID uint `json:"planID" binding:"required,gt=0"`
}

// parsePlanRunTask 解析计划运行任务：解码游标触发时间与带 default / binding 标签的固定参数。
func parsePlanRunTask(raw []byte) (time.Time, planRunTaskPayload, error) {
	return pipeline.DecodeCursorTaskPayload[planRunTaskPayload](raw)
}
