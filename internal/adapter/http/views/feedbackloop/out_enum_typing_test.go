package feedbackloop

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
)

// 编译期守卫：反馈与主体候选的模型键字段必须使用各自的模型键枚举类型，
// 任一字段回退为基础类型（如 string）都会使本文件编译失败。
var (
	_ models.IdentificationRelatedModelKey = FeedbackOut{}.RelatedModel
	_ models.IdentificationTargetModelKey  = FeedbackOut{}.TargetModel
	_ models.ModelKey                      = FeedbackSubjectOut{}.Model
)
