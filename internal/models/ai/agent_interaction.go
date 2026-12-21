package ai

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// AgentInteraction 保存业务交互：审批、问卷与推荐的下一步各落一行，供刷新 / 重进会话时重建
// 可交互块（块本身由消息载荷与交互类型重新投影，不落库）。Seq 在所属会话内单调递增（从 1 起），
// 即交互的真实产生顺序；Payload 为业务 JSON（审批调用清单与决策 / 问卷题目与作答 / 下一步列表），
// 经 crypto 序列化器加密落库。对应表为 agent_interactions。
type AgentInteraction struct {
	database.BaseModel // 内嵌基础模型，包含 ID、CreatedAt、UpdatedAt 字段（表无 deleted_at 列）

	// Tenant 所属的租户实体，用于 GORM 关联（foreignKey:TenantName;references:Name；级联删除）
	Tenant core.Tenant `gorm:"foreignKey:TenantName;references:Name;onDelete:CASCADE"`
	// TenantName 所属租户名称，多租户隔离字段
	TenantName string `gorm:"type:VARCHAR(32)"`
	// UserUnionID 数据属主用户 UnionID（users.union_id），用于跨用户隔离
	UserUnionID serializer.HexUUID `gorm:"column:user_union_id;type:UUID;not null"`
	// SessionID 所属会话 ID（真外键，随会话级联删除），与 Seq 共同构成会话内排序索引
	SessionID uint `gorm:"type:BIGINT;not null;index:idx_agent_interactions_session_seq,priority:1"`
	// MessageID 交互所属的助手消息 ID（agent_messages.id），0 表示尚未或无需绑定消息；
	// 历史回放据此把交互挂到对应消息卡片上
	MessageID uint `gorm:"type:BIGINT;not null;default:0;index:idx_agent_interactions_message_id"`
	// Seq 交互在所属会话内的单调递增序号（从 1 起），即交互的真实产生顺序
	Seq uint64 `gorm:"type:BIGINT;not null;index:idx_agent_interactions_session_seq,priority:2"`
	// Kind 交互类型：approval | questionnaire | next_steps（取值见 InteractionKind）
	Kind models.InteractionKind `gorm:"type:VARCHAR(16);not null"`
	// Status 交互生命周期状态：pending | answered | cancelled（取值见 InteractionStatus）
	Status models.InteractionStatus `gorm:"type:VARCHAR(16);not null;default:pending"`
	// Payload 交互业务 JSON（审批调用清单与决策 / 问卷题目与作答 / 下一步列表），经 crypto
	// 序列化器加密落库；offset 12822 为本次新增分配（12821 已分配予 agent_messages.payload）
	Payload *serializer.Crypto `gorm:"type:BYTEA;serializer:crypto" crypto:"mode=\"aes-gcm\",offset=12822,length=32"`
}

// TableName 返回 AgentInteraction 对应的数据库表名。
func (m *AgentInteraction) TableName() string {
	return "agent_interactions"
}
