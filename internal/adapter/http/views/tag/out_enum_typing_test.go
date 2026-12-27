package tag

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
)

// 编译期守卫：Out 结构体的模型键字段必须使用可打标模型子集类型（models.TaggableModelKey），
// 任一字段回退为基础类型（如 string）都会使本文件编译失败，从而阻止枚举语义在视图层丢失。
var (
	_ models.TaggableModelKey = TagRuleListOut{}.Model
	_ models.TaggableModelKey = TagRuleDetailOut{}.Model
	_ models.TaggableModelKey = TagRuleVersionOut{}.Model
	_ models.TaggableModelKey = TagRuleModelMetadataOut{}.Model
	_ models.TaggableModelKey = TagRuleModelSamplesOut{}.Model
	_ models.TaggableModelKey = TagRuleSampleBaseDetailOut{}.Model
	_ models.TaggableModelKey = TagEventRecordHitOut{}.Model
	_ models.TaggableModelKey = TagEventRuleBaseDetailOut{}.Model
)
