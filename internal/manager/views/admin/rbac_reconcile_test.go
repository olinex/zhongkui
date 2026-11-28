package admin

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/testdb"
	"zhongkuisec.com/zhongkui/internal/rbac"
)

// TestReconcileAllGroupsIdempotent 验证重建命令的幂等性：
// 迁移种子已按「用户组 → 角色 → 模板」生成 p 行，首次重算不应产生变更，
// 连续第二次同样无变更。
func TestReconcileAllGroupsIdempotent(t *testing.T) {
	Convey("重建命令在种子基线上幂等", t, func() {
		db := testdb.Core(t)
		enforcer := newTestRbacEnforcer(db)

		first, err := rbac.ReconcileAllGroups(db, enforcer)
		So(err, ShouldBeNil)
		So(first.Added, ShouldEqual, 0)
		So(first.Removed, ShouldEqual, 0)

		second, err := rbac.ReconcileAllGroups(db, enforcer)
		So(err, ShouldBeNil)
		So(second.Added, ShouldEqual, 0)
		So(second.Removed, ShouldEqual, 0)
	})
}

// TestReconcileAllGroupsRepairsDrift 验证人工删除用户组 p 行后，
// 重建命令能按关联角色恢复为正确并集。
func TestReconcileAllGroupsRepairsDrift(t *testing.T) {
	Convey("重建命令可修复 p 行漂移", t, func() {
		db := testdb.Core(t)
		enforcer := newTestRbacEnforcer(db)

		groupKey := core.GroupKey(base.WideMatchLabel, base.TenantAdminGroup)
		rows, err := enforcer.GetFilteredPolicy(0, groupKey)
		So(err, ShouldBeNil)
		So(len(rows), ShouldBeGreaterThan, 0)

		target, action, nsp, effect := rows[0][1], rows[0][2], rows[0][3], rows[0][4]
		removed, err := enforcer.RemovePolicy(groupKey, target, action, nsp, effect)
		So(err, ShouldBeNil)
		So(removed, ShouldBeTrue)

		result, err := rbac.ReconcileAllGroups(db, enforcer)
		So(err, ShouldBeNil)
		So(result.Added, ShouldEqual, 1)
		So(result.Removed, ShouldEqual, 0)

		restored, err := enforcer.HasPolicy(groupKey, target, action, nsp, effect)
		So(err, ShouldBeNil)
		So(restored, ShouldBeTrue)
	})
}
