package tag

import (
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// MaxTagRuleVersions 每条规则最多保留的历史版本数。
// 超出上限时自动裁剪最旧版本，保留最新版本。
const MaxTagRuleVersions = 30

// TagRuleVersion 表示标签识别规则的历史版本快照。
// 规则内容变更（更新/回滚）前，将当前内容以新版本号快照入库；
// 版本号按规则内 1..N 递增，同一规则最多保留 MaxTagRuleVersions 条历史版本。
// 快照同时记录所属租户，保证跨租户访问时数据可溯源与隔离。
type TagRuleVersion struct {
	database.BaseModel
	// Tenant 所属租户的关联模型，用于多租户隔离
	Tenant core.Tenant `gorm:"foreignKey:TenantName;references:Name"`
	// TenantName 快照时所属租户名称
	TenantName string `gorm:"type:VARCHAR(32)"`
	// RuleID 所属规则的 ID，删除规则时级联删除其历史版本
	RuleID uint `gorm:"column:rule_id;type:INT;index;uniqueIndex:uq_tag_rule_versions_rule_id_version;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`
	// Version 规则内的递增版本号，从 1 开始
	Version uint `gorm:"column:version;type:INT;uniqueIndex:uq_tag_rule_versions_rule_id_version"`
	// Name 快照时的规则名称
	Name string `gorm:"type:VARCHAR(128)"`
	// Description 快照时的规则描述
	Description string `gorm:"type:VARCHAR(512)"`
	// Model 快照时的可打标模型键（如 zhongkuisec.com/zhongkui/internal/models/network.HttpTransport），
	// 取值来自 models.TaggableModelKey 子集
	Model models.TaggableModelKey `gorm:"type:VARCHAR(255)"`
	// Rego 快照时的 Rego 规则源码
	Rego string `gorm:"type:TEXT"`
}

// TableName 返回 TagRuleVersion 对应的数据库表名。
func (m *TagRuleVersion) TableName() string {
	return "tag_rule_versions"
}
