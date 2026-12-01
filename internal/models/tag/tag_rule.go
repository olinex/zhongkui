package tag

import (
	"gorm.io/datatypes"

	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// TagRule 表示标签识别规则。
// 每条规则绑定一个目标模型类型键（Model），
// 通过 Rego 源码声明在何种条件下为结构体实例打上标签。
// 规则归属命名空间（NamespaceName），不同租户的规则相互隔离。
type TagRule struct {
	database.BaseModel
	// Namespace 所属命名空间的关联模型，用于多租户隔离
	Namespace core.Namespace `gorm:"foreignKey:NamespaceName;references:Name"`
	// NamespaceName 所属命名空间名称，同一命名空间内的规则分组唯一
	NamespaceName string `gorm:"type:VARCHAR(32);uniqueIndex:uq_tag_rules_namespace_name_model_name"`
	// Model 目标模型类型键（如 zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），
	// 取值须为全局注册表（internal/tagengine）中已登记的可打标模型
	Model string `gorm:"type:VARCHAR(255);uniqueIndex:uq_tag_rules_namespace_name_model_name"`
	// Name 规则名称，同一分组（namespace_name + model）内唯一
	Name string `gorm:"type:VARCHAR(128);uniqueIndex:uq_tag_rules_namespace_name_model_name"`
	// Description 规则描述，说明规则意图
	Description string `gorm:"type:VARCHAR(512)"`
	// Rego Rego 规则源码，遵循 package zki + tags contains 契约
	Rego string `gorm:"type:TEXT"`
	// RevealFields 规则内 crypto.reveal(field) 显式声明的字段名集合（与 Rego 源码同步维护）。
	// 写入时按操作人在规则所属命名空间持有的 plaintext:{crypto|s3}:{model}:{field} READ
	// 逐字段授权，求值时只允许解密该集合内的字段：规则不能凭「规则写权限」读取明文，
	// 命名空间与字段权限在写入期一次性锁定，求值期（含后台识别）按集合 fail-closed。
	RevealFields datatypes.JSONSlice[string] `gorm:"column:reveal_fields;type:JSONB;not null;default:'[]'"`
	// Enabled 是否启用，引擎只读取启用规则
	Enabled bool `gorm:"type:BOOLEAN;default:true"`
}
