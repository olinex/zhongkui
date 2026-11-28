package admin

import (
	"testing"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// newMemoryEnforcer 基于 RBAC 模型创建不落盘的内存 enforcer，供守卫 / 物化纯逻辑测试使用。
func newMemoryEnforcer() *casbin.SyncedEnforcer {
	mdl, err := model.NewModelFromString(base.RbacModel)
	if err != nil {
		panic("failed to create rbac model: " + err.Error())
	}
	enforcer, err := casbin.NewSyncedEnforcer(mdl)
	if err != nil {
		panic("failed to create memory enforcer: " + err.Error())
	}
	return enforcer
}

// TestRoleLinkableByGroup 测试用户组与角色的归属关联规则。
func TestRoleLinkableByGroup(t *testing.T) {
	Convey("测试 roleLinkableByGroup", t, func() {
		Convey("system 用户组只能关联 system 角色", func() {
			So(roleLinkableByGroup(base.SystemNamespace, base.SystemNamespace), ShouldBeTrue)
			So(roleLinkableByGroup(base.SystemNamespace, "tenant-a"), ShouldBeFalse)
			So(roleLinkableByGroup(base.SystemNamespace, base.WideMatchLabel), ShouldBeFalse)
		})
		Convey("共享用户组只能关联共享角色", func() {
			So(roleLinkableByGroup(base.WideMatchLabel, base.WideMatchLabel), ShouldBeTrue)
			So(roleLinkableByGroup(base.WideMatchLabel, base.SystemNamespace), ShouldBeFalse)
			So(roleLinkableByGroup(base.WideMatchLabel, "tenant-a"), ShouldBeFalse)
		})
		Convey("租户用户组可关联同命名空间或共享角色", func() {
			So(roleLinkableByGroup("tenant-a", "tenant-a"), ShouldBeTrue)
			So(roleLinkableByGroup("tenant-a", base.WideMatchLabel), ShouldBeTrue)
			So(roleLinkableByGroup("tenant-a", "tenant-b"), ShouldBeFalse)
			So(roleLinkableByGroup("tenant-a", base.SystemNamespace), ShouldBeFalse)
		})
	})
}

// TestEnsureNotSelfModification 测试禁止修改自身成员关系。
func TestEnsureNotSelfModification(t *testing.T) {
	Convey("测试 ensureNotSelfModification", t, func() {
		So(ensureNotSelfModification("u1", "u2"), ShouldBeNil)
		So(ensureNotSelfModification("u1", "u1"), ShouldEqual, response.ErrPrivilegeEscalationDenied)
	})
}

// TestEnsureGroupAssignable 测试用户组可操作性归属规则。
func TestEnsureGroupAssignable(t *testing.T) {
	Convey("测试 ensureGroupAssignable", t, func() {
		Convey("system 命名空间仅允许 system 用户组", func() {
			So(ensureGroupAssignable(&core.Group{OwnerNamespace: base.SystemNamespace}, base.SystemNamespace), ShouldBeNil)
			So(ensureGroupAssignable(&core.Group{OwnerNamespace: "tenant-a"}, base.SystemNamespace), ShouldEqual, response.ErrPrivilegeEscalationDenied)
		})
		Convey("租户命名空间允许本租户与共享用户组", func() {
			So(ensureGroupAssignable(&core.Group{OwnerNamespace: "tenant-a"}, "tenant-a"), ShouldBeNil)
			So(ensureGroupAssignable(&core.Group{OwnerNamespace: base.WideMatchLabel}, "tenant-a"), ShouldBeNil)
			So(ensureGroupAssignable(&core.Group{OwnerNamespace: "tenant-b"}, "tenant-a"), ShouldEqual, response.ErrPrivilegeEscalationDenied)
			So(ensureGroupAssignable(&core.Group{OwnerNamespace: base.SystemNamespace}, "tenant-a"), ShouldEqual, response.ErrPrivilegeEscalationDenied)
		})
	})
}

// TestMembershipNamespace 测试成员关系命名空间规则。
func TestMembershipNamespace(t *testing.T) {
	Convey("测试 membershipNamespace", t, func() {
		So(membershipNamespace(&core.Group{OwnerNamespace: base.SystemNamespace}, base.SystemNamespace), ShouldEqual, base.WideMatchLabel)
		So(membershipNamespace(&core.Group{OwnerNamespace: base.WideMatchLabel}, "tenant-a"), ShouldEqual, "tenant-a")
		So(membershipNamespace(&core.Group{OwnerNamespace: "tenant-a"}, "tenant-a"), ShouldEqual, "tenant-a")
	})
}

// TestIsSuperuser 测试超级管理员判定。
func TestIsSuperuser(t *testing.T) {
	Convey("测试 isSuperuser", t, func() {
		enforcer := newMemoryEnforcer()
		superuserKey := core.GroupKey(base.SystemNamespace, base.SuperuserGroup)
		if _, err := enforcer.AddGroupingPolicy("u1", superuserKey, base.WideMatchLabel); err != nil {
			t.Fatalf("add grouping policy: %v", err)
		}
		So(isSuperuser(enforcer, "u1"), ShouldBeTrue)
		So(isSuperuser(enforcer, "u2"), ShouldBeFalse)
	})
}

// TestEnsureBuiltinProtected 测试内置对象保护。
func TestEnsureBuiltinProtected(t *testing.T) {
	Convey("测试 ensureBuiltinProtected", t, func() {
		So(ensureBuiltinProtected(false), ShouldBeNil)
		So(ensureBuiltinProtected(true), ShouldEqual, response.ErrProtectedAccount)
	})
}

// TestEnsureCanGrantTemplate 测试角色权限模板授予守卫。
func TestEnsureCanGrantTemplate(t *testing.T) {
	Convey("测试 ensureCanGrantTemplate", t, func() {
		enforcer := newMemoryEnforcer()
		groupKey := core.GroupKey("tenant-a", "ops")
		if _, err := enforcer.AddGroupingPolicy("actor", groupKey, "tenant-a"); err != nil {
			t.Fatalf("add grouping policy: %v", err)
		}
		if _, err := enforcer.AddPolicy(groupKey, "api:x", "POST", "tenant-a", base.EffectAllow); err != nil {
			t.Fatalf("add policy: %v", err)
		}

		tenantRole := &core.Role{OwnerNamespace: "tenant-a"}
		template := &core.RbacPolicyTemplate{Target: "api:x", Action: "POST", Scope: base.ScopeNamespace}

		Convey("操作者具备模板权限时允许", func() {
			So(ensureCanGrantTemplate(enforcer, "actor", tenantRole, template), ShouldBeNil)
		})
		Convey("操作者不具备模板权限时拒绝", func() {
			So(ensureCanGrantTemplate(enforcer, "other", tenantRole, template), ShouldEqual, response.ErrPrivilegeEscalationDenied)
		})
		Convey("scope=system 模板不得进入租户角色", func() {
			systemTemplate := &core.RbacPolicyTemplate{Target: "api:x", Action: "POST", Scope: base.ScopeSystem}
			So(ensureCanGrantTemplate(enforcer, "actor", tenantRole, systemTemplate), ShouldEqual, response.ErrPrivilegeEscalationDenied)
		})
		Convey("内置角色只读", func() {
			builtinRole := &core.Role{OwnerNamespace: base.SystemNamespace, Builtin: true}
			So(ensureCanGrantTemplate(enforcer, "actor", builtinRole, template), ShouldEqual, response.ErrProtectedAccount)
		})
	})
}
