package tag

import (
	"gorm.io/datatypes"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// TagRule 表示标签识别规则。
// 每条规则绑定一个目标模型类型键（Model）与一个规则类别（Kind），
// 通过 Rego 源码声明在何种条件下为结构体实例打上标签（kind=tag）或提取客户端 / 用户标识
// （kind=client_identity / user_identity）。
// 规则归属租户（TenantName），不同租户的规则相互隔离。
type TagRule struct {
	database.BaseModel
	// Tenant 所属租户的关联模型，用于多租户隔离
	Tenant core.Tenant `gorm:"foreignKey:TenantName;references:Name"`
	// TenantName 所属租户名称，同一租户内的规则分组唯一
	TenantName string `gorm:"type:VARCHAR(32);uniqueIndex:uq_tag_rules_tenant_name_model_name"`
	// Model 可打标模型键（如 zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），
	// 取值来自 models.TaggableModelKey 子集，须为全局注册表（internal/domain/tagengine）中已登记的可打标模型
	Model models.TaggableModelKey `gorm:"type:VARCHAR(255);uniqueIndex:uq_tag_rules_tenant_name_model_name"`
	// Kind 规则类别（models.TagRuleKind）：tag 为普通标签规则，client_identity / user_identity
	// 为两类身份提取规则。kind 创建后不可变（更新与回滚只恢复名称、描述、模型与 Rego 内容）；
	// 身份规则在同一 (租户, 模型, kind) 内至多一条（部分唯一索引 uq_tag_rules_tenant_name_model_kind），
	// 标签规则仍按 (租户, 模型, 名称) 唯一。
	Kind models.TagRuleKind `gorm:"column:kind;type:VARCHAR(32);not null;default:'tag'"`
	// Name 规则名称，同一分组（tenant_name + model）内唯一
	Name string `gorm:"type:VARCHAR(128);uniqueIndex:uq_tag_rules_tenant_name_model_name"`
	// Description 规则描述，说明规则意图
	Description string `gorm:"type:VARCHAR(512)"`
	// Rego Rego 规则源码，遵循 package zki + tags contains 契约（身份规则为 package zki + identity 契约）
	Rego string `gorm:"type:TEXT"`
	// RevealFields 规则内 crypto.reveal(field) 显式声明的字段名集合（与 Rego 源码同步维护）。
	// 写入时按操作人在规则所属租户持有的 plaintext:{crypto|s3}:{model}:{field} READ
	// 逐字段授权，求值时只允许解密该集合内的字段：规则不能凭「规则写权限」读取明文，
	// 租户与字段权限在写入期一次性锁定，求值期（含后台识别）按集合 fail-closed。
	RevealFields datatypes.JSONSlice[string] `gorm:"column:reveal_fields;type:JSONB;not null;default:'[]'"`
	// Enabled 是否启用，引擎只读取启用规则
	Enabled bool `gorm:"type:BOOLEAN;default:true"`
}

// TableName 返回 TagRule 对应的数据库表名。
func (m *TagRule) TableName() string {
	return "tag_rules"
}
