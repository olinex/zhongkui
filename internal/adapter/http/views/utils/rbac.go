// 本文件提供视图层共用的 RBAC 元数据解析工具：用户组按名解析的归属优先级与查询。
//
// 放在视图层的 utils 子包而不是某个具体视图域，是因为解析规则被多个视图域共用
// （管理端账号治理与个人端邀请兑换都要按同一规则把「组名」解析成「用户组行」），
// 规则本身必须只有一份。
package utils

import (
	// 第三方
	"gorm.io/gorm"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// ResolveGroupOwnerCandidates 返回在指定请求租户下可解析的用户组归属优先级：
// 请求租户本身优先，其次共享内置组 "*"；system 租户只解析 system 组。
//
// 参数:
//   - tenant: 请求租户
//
// 返回值:
//   - []string: 按优先级排列的候选归属
func ResolveGroupOwnerCandidates(tenant string) []string {
	if tenant == base.SystemTenant {
		return []string{base.SystemTenant}
	}
	return []string{tenant, base.WideMatchLabel}
}

// FindGroupByName 在请求租户下按名称解析用户组（本租户优先，其次共享内置组）。
//
// 单次查询完成「本租户优先、共享组兜底」：WHERE 收窄到候选归属，再按是否命中
// 请求租户排序取首行，避免按候选归属逐个回库（N 次往返）。
// 未命中时返回 gorm.ErrRecordNotFound，由调用方决定转为 404 或越权拒绝。
//
// 参数:
//   - db: 数据库连接
//   - tenant: 请求租户
//   - name: 用户组名称
//
// 返回值:
//   - *core.Group: 命中的用户组
//   - error: 未命中或查询失败时返回错误
func FindGroupByName(db *database.DB, tenant, name string) (*core.Group, error) {
	var group core.Group
	err := db.Where("owner_tenant IN ? AND name = ?", ResolveGroupOwnerCandidates(tenant), name).
		Order(gorm.Expr("owner_tenant = ? DESC", tenant)).
		Take(&group).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, gorm.ErrRecordNotFound
		}
		return nil, errors.WithStack(err)
	}
	return &group, nil
}
