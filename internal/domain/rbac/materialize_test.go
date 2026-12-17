package rbac

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// TestMaterializeTenant 测试物化租户规则。
func TestMaterializeTenant(t *testing.T) {
	Convey("测试 MaterializeTenant", t, func() {
		So(MaterializeTenant(base.SystemTenant), ShouldEqual, base.WideMatchLabel)
		So(MaterializeTenant(base.WideMatchLabel), ShouldEqual, base.WideMatchLabel)
		So(MaterializeTenant("tenant-a"), ShouldEqual, "tenant-a")
	})
}

// TestPlanGroupPolicies 测试用户组 p 行差量计划。
func TestPlanGroupPolicies(t *testing.T) {
	Convey("测试 planGroupPolicies", t, func() {
		groupKey := core.GroupKey("tenant-a", "ops")
		Convey("保留匹配行、删除多余行并补齐缺失行", func() {
			desired := []groupPolicyTuple{
				{Target: "api:a", Action: "POST"},
				{Target: "api:b", Action: "POST"},
			}
			existing := [][]string{
				{groupKey, "api:a", "POST", "tenant-a"},
				{groupKey, "api:c", "POST", "tenant-a"},
				{groupKey, "api:b", "POST", base.WideMatchLabel},
			}
			add, remove := planGroupPolicies("tenant-a", desired, existing)
			So(len(add), ShouldEqual, 1)
			So(add[0].Target, ShouldEqual, "api:b")
			So(len(remove), ShouldEqual, 2)
		})

		Convey("完全一致时不产生变更（幂等）", func() {
			desired := []groupPolicyTuple{{Target: "api:a", Action: "POST"}}
			existing := [][]string{
				{groupKey, "api:a", "POST", "tenant-a"},
			}
			add, remove := planGroupPolicies("tenant-a", desired, existing)
			So(add, ShouldBeEmpty)
			So(remove, ShouldBeEmpty)
		})

		Convey("重复目标去重后只新增一次", func() {
			desired := []groupPolicyTuple{
				{Target: "api:a", Action: "POST"},
				{Target: "api:a", Action: "POST"},
			}
			add, remove := planGroupPolicies("tenant-a", desired, nil)
			So(len(add), ShouldEqual, 1)
			So(remove, ShouldBeEmpty)
		})
	})
}
