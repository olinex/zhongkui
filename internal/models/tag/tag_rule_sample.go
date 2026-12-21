package tag

import (
	"gorm.io/datatypes"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// TagRuleSample 表示标签识别规则的验证样例数据。
// 存储目标模型实例的 JSON 序列化文档（可反序列化回目标类型），
// 供规则运行期合法性校验（第二层）使用：将规则组作用于样例输入，
// 任一样例评估报错即判定规则运行期不合法。
// 样例归属租户（TenantName），与标签规则同租户隔离，按 (租户, 模型, 名称) 唯一索引。
type TagRuleSample struct {
	database.BaseModel
	// Tenant 所属租户的关联模型，用于多租户隔离
	Tenant core.Tenant `gorm:"foreignKey:TenantName;references:Name"`
	// TenantName 所属租户名称，同一租户内按 (模型, 名称) 唯一
	TenantName string `gorm:"type:VARCHAR(32);uniqueIndex:uq_tag_rule_samples_tenant_name_model_name"`
	// Model 可打标模型键（如 zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），
	// 取值来自 models.TaggableModelKey 子集
	Model models.TaggableModelKey `gorm:"type:VARCHAR(255);uniqueIndex:uq_tag_rule_samples_tenant_name_model_name"`
	// Name 样例名称，同一租户同一模型内唯一
	Name string `gorm:"type:VARCHAR(128);uniqueIndex:uq_tag_rule_samples_tenant_name_model_name"`
	// Input 样例输入文档（目标模型实例的 JSON 序列化）
	Input datatypes.JSON `gorm:"type:JSONB"`
	// Description 样例说明
	Description string `gorm:"type:VARCHAR(512)"`
}

// TableName 返回 TagRuleSample 对应的数据库表名。
func (m *TagRuleSample) TableName() string {
	return "tag_rule_samples"
}
