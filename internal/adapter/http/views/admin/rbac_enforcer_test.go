package admin

import (
	"github.com/casbin/casbin/v2"

	"zhongkuisec.com/zhongkui/internal/domain/rbac"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// newTestRbacEnforcer 基于测试数据库创建 Casbin enforcer。
// 直接复用模块层 rbac.NewEnforcer，保证测试与生产走同一条装配路径。
func newTestRbacEnforcer(db *database.DB) *casbin.SyncedEnforcer {
	enforcer, err := rbac.NewEnforcer(db)
	if err != nil {
		panic("failed to create rbac enforcer: " + err.Error())
	}
	return enforcer
}
