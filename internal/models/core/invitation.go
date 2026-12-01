// Package core 提供平台核心领域的持久化模型。本文件定义命名空间邀请（NamespaceInvitation）：
// 把「已有账号」拉进某个租户指定用户组的一次性凭据。
//
// 与「创建用户即绑定归属」互补：账号的 owner_namespace 不变，跨租户协作只通过成员关系完成，
// 因此无需放开 username / email 的全局唯一约束。
package core

import (
	// 标准库
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// NamespaceInvitation 表示一条命名空间邀请。
//
// 兑换时按「邀请所属命名空间 + group_name」重新解析用户组（本命名空间优先、其次共享内置组），
// 不在创建时快照用户组主键——否则用户组改归属或重建后会绑到错误的组。
type NamespaceInvitation struct {
	database.BaseModel

	// NamespaceName 邀请所属命名空间，受邀账号兑换后加入该命名空间；随命名空间级联删除
	NamespaceName string `gorm:"column:namespace_name;type:VARCHAR(32);index:idx_namespace_invitations_namespace_name"`
	// Code 一次性兑换码；库内只存随机串本身，便于列表回显与人工转达
	Code string `gorm:"type:VARCHAR(64);uniqueIndex"`
	// GroupName 兑换后加入的用户组名，按邀请所属命名空间解析
	GroupName string `gorm:"column:group_name;type:VARCHAR(32)"`
	// InvitedUnionID 指定受邀账号；为空表示「持码即可兑换」
	InvitedUnionID *serializer.HexUUID `gorm:"column:invited_union_id;type:UUID"`
	// ExpiresAt 过期时间；为空表示永不过期
	ExpiresAt *time.Time `gorm:"column:expires_at;type:TIMESTAMPTZ"`
	// UsedAt 兑换时间；非空即已使用（一次性凭据）
	UsedAt *time.Time `gorm:"column:used_at;type:TIMESTAMPTZ"`
	// UsedByUnionID 实际兑换的账号，用于审计
	UsedByUnionID *serializer.HexUUID `gorm:"column:used_by_union_id;type:UUID"`
	// RevokedAt 管理员撤销时间；非空即已撤销。撤销不删行，保留审计痕迹
	RevokedAt *time.Time `gorm:"column:revoked_at;type:TIMESTAMPTZ"`
	// CreatedBy 创建者账号
	CreatedBy serializer.HexUUID `gorm:"column:created_by;type:UUID;not null"`
}

// IsRedeemed 判断邀请是否已被兑换（一次性凭据）。
func (n *NamespaceInvitation) IsRedeemed() bool {
	return n.UsedAt != nil
}

// IsRevoked 判断邀请是否已被管理员撤销。
func (n *NamespaceInvitation) IsRevoked() bool {
	return n.RevokedAt != nil
}

// IsExpired 判断邀请在给定时点是否已过期；未设置过期时间视为永不过期。
//
// 参数:
//   - now: 判定时点
func (n *NamespaceInvitation) IsExpired(now time.Time) bool {
	return n.ExpiresAt != nil && !now.Before(*n.ExpiresAt)
}

// RedeemableBy 判断给定账号在当前时点能否兑换该邀请。
// 已兑换 / 已撤销 / 已过期 / 指定了其他受邀账号时一律不可兑换。
//
// 参数:
//   - unionID: 发起兑换的账号 UnionID
//   - now: 判定时点
func (n *NamespaceInvitation) RedeemableBy(unionID string, now time.Time) bool {
	if n.IsRedeemed() || n.IsRevoked() || n.IsExpired(now) {
		return false
	}
	if n.InvitedUnionID != nil && n.InvitedUnionID.String() != unionID {
		return false
	}
	return true
}
