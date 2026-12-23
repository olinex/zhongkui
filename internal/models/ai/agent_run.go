package ai

import (
	// 第三方
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// AgentRun 表示一次 Agent 运行在挂起时刻的运行现场：命中客户端工具后，
// 后端把待执行调用列表、检索引用与档位落库，结束本次流等待前端回传
// 审批决定与执行结果，再据该现场从中断处续跑。挂起时没有大模型调用在跑，故现场不设
// 过期时间：只要会话未删除，任意时间都可恢复或回退。对应表为 agent_runs。
//
// 本表是「业务现场」，与「引擎现场」agent_checkpoints（AgentCheckpoint）成对存在：后者由
// eino 直接序列化 graphState，续跑优先按 checkpoint_id 恢复图现场并跳过已完成节点。slot 在两处
// 有意重叠，用于回退续跑时构造运行入参；pending_calls 与 citations 只存在于本表：前者是审批 /
// 展示与回灌的领域数据，后者来自运行期采集器，均不在图状态内。
type AgentRun struct {
	gorm.Model // 内嵌 gorm.Model，包含 ID、CreatedAt、UpdatedAt、DeletedAt 字段

	// Tenant 所属的租户实体，用于 GORM 关联（foreignKey:TenantName;references:Name；级联删除）
	Tenant core.Tenant `gorm:"foreignKey:TenantName;references:Name;onDelete:CASCADE"`
	// TenantName 所属租户名称，多租户隔离字段
	TenantName string `json:"tenantName" gorm:"type:VARCHAR(32)"`
	// UserUnionID 数据属主用户 UnionID（users.union_id），用于跨用户隔离
	UserUnionID serializer.HexUUID `json:"userUnionID" gorm:"column:user_union_id;type:UUID;not null"`
	// SessionID 所属会话 ID（真外键，随会话级联删除，无哨兵值），恢复请求据此校验运行现场归属
	SessionID uint `json:"sessionID" gorm:"type:BIGINT"`
	// Status 运行现场状态，取值来自枚举类 agentRunStatus（pending/consumed）
	Status models.AgentRunStatus `json:"status" gorm:"type:VARCHAR(16)"`
	// PendingCallsJSON 待执行调用列表 JSON：callID、工具名与调用入参文本
	// （工具入参可能携带凭据，经 crypto 序列化器加密落库）
	PendingCallsJSON *serializer.Crypto `json:"pendingCalls" gorm:"column:pending_calls;type:BYTEA;serializer:crypto" crypto:"mode=\"aes-gcm\",offset=12815,length=32"`
	// CitationsJSON 检索引用列表 JSON，用于恢复后的最终轮产出引用
	// （引用携带知识库正文，经 crypto 序列化器加密落库）
	CitationsJSON *serializer.Crypto `json:"citations" gorm:"column:citations;type:BYTEA;serializer:crypto" crypto:"mode=\"aes-gcm\",offset=12816,length=32"`
	// Slot 本次运行使用的档位，取值来自枚举类 llmSlot。
	// 与 checkpoint 的 graphState.Slot 重叠，用于回退续跑时构造运行入参。
	Slot models.Slot `json:"slot" gorm:"type:VARCHAR(255)"`
	// AnchorMessageID 本现场的挂起锚点消息 ID（agent_messages.id）：挂起时承载本回合最终回答（问卷挂起
	// 还承载问卷载荷）的助手消息行；续跑据此原地终态化该行而非新增。旁路调用（运行期共享状态缺失）为 0
	AnchorMessageID uint `json:"anchorMessageID" gorm:"type:BIGINT"`
	// CheckpointID 本次运行在 eino checkpoint 存储中的键：挂起时写入，续跑据此恢复图现场并跳过已完成的
	// 上游节点；为空表示旧现场或未启用 checkpoint，续跑回落为按 ResumeMessages 重放开图。
	CheckpointID string `json:"checkpointID" gorm:"type:VARCHAR(64);not null;default:''"`
	// BlockWatermark 挂起时该助手消息已分配的最大块序号：续跑从该值继续编号，使审批 / 问卷块在原位
	// 回填而不是重新编号；0 表示该运行未产生块或来自未记录水位线的装配。
	BlockWatermark int `json:"blockWatermark" gorm:"type:INT;not null;default:0"`
	// ReopenedFromID 补偿重开来源：指向被重开的已消费运行行（agent_runs.id），仅审计用途；
	// 0 表示非重开
	ReopenedFromID uint `json:"reopenedFromID" gorm:"type:BIGINT;not null;default:0"`
}

// TableName 返回 AgentRun 对应的数据库表名。
func (m *AgentRun) TableName() string {
	return "agent_runs"
}
