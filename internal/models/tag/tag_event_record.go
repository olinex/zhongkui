// Package tag 提供标签事件相关的持久化模型，包括标签事件规则（TagEventRule）、
// 标签事件记录（TagEventRecord）及其命中明细（TagEventRecordHit）等。
// 本文件定义 TagEventRecord 与 TagEventRecordHit 模型，承载标签事件规则触发后产生的事件数据持久化。
package tag

import (
	// 标准库
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// TagEventRecord 表示一条标签事件记录，由标签事件规则（TagEventRule）触发产生。
// 记录触发时的规则快照（规则名称、MatchAll）、抑制指纹（DedupKey）与
// 事件状态（Status），并关联一组命中明细（TagEventRecordHit）。
// 对应表为 tag_event_records。
type TagEventRecord struct {
	database.BaseModel

	// Tenant 所属的租户实体，用于 GORM 关联（foreignKey:TenantName;references:Name；级联删除）
	Tenant core.Tenant `gorm:"foreignKey:TenantName;references:Name;onDelete:CASCADE"`
	// TenantName 租户名称，多租户隔离字段
	TenantName string `gorm:"column:tenant_name;type:VARCHAR(32)"`
	// RuleID 所属标签事件规则 ID
	RuleID uint `gorm:"column:rule_id;type:INT;index"`
	// TagEventRule 所属标签事件规则，规则删除时事件级联删除
	TagEventRule TagEventRule `gorm:"foreignKey:RuleID;references:ID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`
	// RuleName 规则名称快照
	RuleName string `gorm:"column:rule_name;type:VARCHAR(255)"`
	// MatchAll 规则 MatchAll 快照
	MatchAll bool `gorm:"column:match_all;type:BOOLEAN"`
	// DedupKey 抑制指纹（SHA-256 十六进制）
	DedupKey string `gorm:"column:dedup_key;type:CHAR(64)"`
	// Status 事件状态
	Status models.AlertStatus `gorm:"column:status;type:VARCHAR(16)"`
	// DetectedAt 检测时间
	DetectedAt time.Time `gorm:"column:detected_at;type:TIMESTAMPTZ"`
	// Hits 该事件记录下的全部命中明细，删除记录时级联删除
	Hits []TagEventRecordHit `gorm:"foreignKey:TagEventRecordID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`
}

// TableName 返回 TagEventRecord 对应的数据库表名。
func (m *TagEventRecord) TableName() string {
	return "tag_event_records"
}

// TagEventRecordHit 表示一条标签事件记录的一条命中明细，记录某条事件条件
// （TagEventCondition）在时间窗口内对特定维度值的命中统计。
// 对应表为 tag_event_record_hits。
type TagEventRecordHit struct {
	database.BaseModel
	// TagEventRecordID 所属事件记录 ID
	TagEventRecordID uint `gorm:"column:tag_event_record_id;type:BIGINT;index"`
	// TagEventRecord 所属标签事件记录，记录删除时命中明细级联删除
	TagEventRecord TagEventRecord `gorm:"foreignKey:TagEventRecordID;references:ID;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`
	// ConditionID 命中条件 ID
	ConditionID uint `gorm:"column:condition_id;type:INT"`
	// TagEventCondition 命中条件（仅 ORM 关联，不建数据库外键：规则更新会删除并重建条件，
	// 级联或限制删除都会破坏既有事件命中数据或阻断规则更新）
	TagEventCondition TagEventCondition `gorm:"foreignKey:ConditionID;references:ID"`
	// ConditionName 条件名称快照
	ConditionName string `gorm:"column:condition_name;type:VARCHAR(255)"`
	// Model 可打标模型键，取值来自 models.TaggableModelKey 子集
	Model models.TaggableModelKey `gorm:"column:model;type:VARCHAR(255)"`
	// Dimension 标签维度类型
	Dimension models.Dimension `gorm:"column:dimension;type:VARCHAR(128)"`
	// Item 维度具体值
	Item string `gorm:"column:item;type:VARCHAR(255)"`
	// ClientID 命中分组所属的客户端标识；取值恒非空，未提取到标识或该条件未开启客户端标识细分时为
	// network.IdentityAnonymous（anonymous），不以 NULL / 空串表达「无值」。
	ClientID string `gorm:"column:client_id;type:VARCHAR(255);not null;default:'anonymous'"`
	// UserID 命中分组所属的用户标识；取值恒非空，未提取到标识或该条件未开启用户标识细分时为
	// network.IdentityAnonymous（anonymous）
	UserID string `gorm:"column:user_id;type:VARCHAR(255);not null;default:'anonymous'"`
	// Count 分组命中次数
	Count uint64 `gorm:"column:count;type:BIGINT"`
	// Threshold 条件阈值
	Threshold int `gorm:"column:threshold;type:INT"`
	// Window 条件时间窗口
	Window serializer.DurationNS `gorm:"column:window;type:BIGINT"`
	// IDs 命中分组对应的原始记录 ID 列表（如 http_transports.id），
	// 由检测查询去重聚合而来，JSONB 序列化存储。
	IDs serializer.HexUUIDs `gorm:"type:JSONB;serializer:json" json:"ids"`
}

// TableName 返回 TagEventRecordHit 对应的数据库表名。
func (m *TagEventRecordHit) TableName() string {
	return "tag_event_record_hits"
}
