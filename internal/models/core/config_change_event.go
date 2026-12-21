// Package core 提供平台核心领域的持久化模型。本文件定义配置变更审计事件
// （ConfigChangeEvent）模型：每次配置变更总线成功广播后写入一行，供管理端
// 「配置同步」面板查询事件时间线与 24 小时变更计数。
//
// 该表携带事件归属：tenant_name 为空字符串表示平台级变更，非空表示该变更影响的租户。
// 租户只用于审计与面板按租户过滤——事件描述的是「谁把哪个配置域推进到了哪个 revision」，
// 事件键仍是每 scope 单键，租户不改变收敛语义；租户维度的变更明细留在各业务表自身的审计字段中。
// 记录保留 30 天，由审计写入路径低频惰性清理（不新增调度任务）。
package core

import (
	// 标准库
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
)

// ConfigChangeEvent 表示一次配置变更广播的审计记录。
// 一行对应「某个 scope 的事件键被写入一次」，Revision 为 etcd Put 响应头 revision，
// 与面板的落后量计算口径（事件键 ModRevision − 实例 appliedRev）同源。
type ConfigChangeEvent struct {
	database.BaseModel

	// Scope 变更所属的配置域（datasource / tagrule / rbac / apitree / ai）
	Scope hotsync.Scope `json:"scope" gorm:"column:scope;type:VARCHAR(64)"`
	// TenantName 变更影响的租户名，空字符串表示平台级变更（仅作审计与面板过滤，不参与收敛）
	TenantName string `json:"tenantName" gorm:"type:VARCHAR(32)"`
	// ChangeKey 精准收敛键，空字符串表示全量信号
	ChangeKey string `json:"changeKey" gorm:"column:change_key;type:VARCHAR(256)"`
	// Revision 事件写入 etcd 后的 revision，用于与实例 appliedRev 对比
	Revision int64 `json:"revision" gorm:"column:revision;type:BIGINT"`
	// Source 事件来源实例标识（host-pid）
	Source string `json:"source" gorm:"column:source;type:VARCHAR(128)"`
	// Role 事件来源进程的角色（web / worker 等）
	Role string `json:"role" gorm:"column:role;type:VARCHAR(32)"`
	// Reason 变更原因，用于审计与排障
	Reason string `json:"reason" gorm:"column:reason;type:VARCHAR(128)"`
	// OccurredAt 事件发生时刻（etcd 写入成功的时间）
	OccurredAt time.Time `json:"occurredAt" gorm:"column:occurred_at;type:TIMESTAMPTZ"`
}

// TableName 返回 ConfigChangeEvent 对应的数据库表名。
func (m *ConfigChangeEvent) TableName() string {
	return "config_change_events"
}
