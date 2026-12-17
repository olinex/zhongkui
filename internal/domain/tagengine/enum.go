// 本文件把目标模型注册为枚举类 tagRuleModel。取值空间取自本包的目标模型
// 注册表（registeredTargets）：Key 取 models.DisplayKey 推导的短展示键、Value 取完整类型键
// （数据库存储语义）。注册表由包级变量字面量构建，此处经 enum.RegisterSource 声明来源，
// 与 TypeKeys() 共用同一注册表作为单一来源。
//
// 标签维度枚举类 tagEventDimension 由维度常量的归属层 models/tag 注册（见 tag/dimension.go），
// 本包只通过共享维度常量保证两边取值一致。

package tagengine

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// init 注册 tagRuleModel 枚举类（来源为目标模型注册表，读取时派生）。
func init() {
	enum.RegisterSource("tagRuleModel", func() []enum.Entry {
		typeKeys := TypeKeys()
		entries := make([]enum.Entry, 0, len(typeKeys))
		for _, typeKey := range typeKeys {
			entries = append(entries, enum.Entry{Key: models.DisplayKey(models.ModelKey(typeKey)), Value: string(typeKey)})
		}
		return entries
	})
}
