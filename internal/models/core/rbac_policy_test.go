package core

import (
	"testing"

	"github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// TestRbacPolicy_Struct 测试 RbacPolicy 结构体的基本属性
func TestRbacPolicy_Struct(t *testing.T) {
	convey.Convey("Test RbacPolicy struct", t, func() {
		convey.Convey("Should embed database.BaseModel", func() {
			policy := &RbacPolicy{}
			// 验证 RbacPolicy 结构体嵌入了 BaseModel
			var _ *database.BaseModel = &policy.BaseModel
			convey.So(true, convey.ShouldBeTrue) // 如果上面没有编译错误，则测试通过
		})

		convey.Convey("Should have Ptype field with correct constraints", func() {
			policy := &RbacPolicy{}
			// Ptype 字段应该存在且为空字符串初始值
			convey.So(policy.Ptype, convey.ShouldEqual, "")
		})

		convey.Convey("Should have V0 field with correct constraints", func() {
			policy := &RbacPolicy{}
			convey.So(policy.V0, convey.ShouldEqual, "")
		})

		convey.Convey("Should have V1 field with correct constraints", func() {
			policy := &RbacPolicy{}
			convey.So(policy.V1, convey.ShouldEqual, "")
		})

		convey.Convey("Should have V2 field with correct constraints", func() {
			policy := &RbacPolicy{}
			convey.So(policy.V2, convey.ShouldEqual, "")
		})

		convey.Convey("Should have V3 field with correct default value", func() {
			policy := &RbacPolicy{}
			// V3 字段应该有默认空字符串值
			convey.So(policy.V3, convey.ShouldEqual, "")
		})
	})
}

// TestGroupKey 测试用户组节点键构造
func TestGroupKey(t *testing.T) {
	convey.Convey("Test GroupKey function", t, func() {
		convey.Convey("Should build system group node", func() {
			convey.So(GroupKey(base.SystemNamespace, base.AdminGroup), convey.ShouldEqual, "group:system/admin")
		})

		convey.Convey("Should build tenant group node", func() {
			convey.So(GroupKey("tenant-a", "ops"), convey.ShouldEqual, "group:tenant-a/ops")
		})

		convey.Convey("Should build shared group node", func() {
			convey.So(GroupKey(base.WideMatchLabel, base.TenantAdminGroup), convey.ShouldEqual, "group:*/tenant-admin")
		})
	})
}

// TestNewGroupPolicy 测试 NewGroupPolicy 函数
func TestNewGroupPolicy(t *testing.T) {
	convey.Convey("Test NewGroupPolicy function", t, func() {
		convey.Convey("Should create group policy with correct Ptype", func() {
			groupKey := "group:system/admin"
			target := "/api/users"
			action := "read"
			nsp := base.WideMatchLabel
			effect := base.EffectAllow

			policy := NewGroupPolicy(groupKey, target, action, nsp, effect)

			convey.So(policy, convey.ShouldNotBeNil)
			convey.So(policy.Ptype, convey.ShouldEqual, base.PolicyLabel)
			convey.So(policy.V0, convey.ShouldEqual, groupKey)
			convey.So(policy.V1, convey.ShouldEqual, target)
			convey.So(policy.V2, convey.ShouldEqual, action)
			convey.So(policy.V3, convey.ShouldEqual, nsp)
			convey.So(policy.V4, convey.ShouldEqual, effect)
			convey.So(policy.V5, convey.ShouldEqual, "")
		})

		convey.Convey("Should create group policy with deny effect", func() {
			groupKey := "group:tenant-a/guest"
			target := "/api/admin"
			action := "write"
			nsp := "tenant-a"
			effect := base.EffectDeny

			policy := NewGroupPolicy(groupKey, target, action, nsp, effect)

			convey.So(policy, convey.ShouldNotBeNil)
			convey.So(policy.Ptype, convey.ShouldEqual, base.PolicyLabel)
			convey.So(policy.V3, convey.ShouldEqual, nsp)
			convey.So(policy.V4, convey.ShouldEqual, effect)
		})

		convey.Convey("Should handle empty strings for all parameters", func() {
			policy := NewGroupPolicy("", "", "", "", "")

			convey.So(policy, convey.ShouldNotBeNil)
			convey.So(policy.Ptype, convey.ShouldEqual, base.PolicyLabel)
			convey.So(policy.V0, convey.ShouldEqual, "")
			convey.So(policy.V1, convey.ShouldEqual, "")
			convey.So(policy.V2, convey.ShouldEqual, "")
			convey.So(policy.V3, convey.ShouldEqual, "")
			convey.So(policy.V4, convey.ShouldEqual, "")
		})

		convey.Convey("Should handle long target names within limit", func() {
			// 创建接近长度限制的目标名
			longTarget := "/api/" + string(make([]byte, 500)) + "/resource"
			policy := NewGroupPolicy("group:system/test", longTarget, "read", base.WideMatchLabel, base.EffectAllow)

			convey.So(policy, convey.ShouldNotBeNil)
			convey.So(len(policy.V1), convey.ShouldBeGreaterThan, 500)
		})
	})
}

// TestNewUserPolicy 测试 NewUserPolicy 函数
func TestNewUserPolicy(t *testing.T) {
	convey.Convey("Test NewUserPolicy function", t, func() {
		convey.Convey("Should create user policy with correct Ptype", func() {
			unionID := serializer.HexUUID{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
				0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0x10}
			groupKey := "group:system/admin"
			nsp := base.WideMatchLabel

			policy := NewUserPolicy(unionID, groupKey, nsp)

			convey.So(policy, convey.ShouldNotBeNil)
			convey.So(policy.Ptype, convey.ShouldEqual, base.GroupLabel)
			convey.So(policy.V0, convey.ShouldEqual, unionID.String())
			convey.So(policy.V1, convey.ShouldEqual, groupKey)
			convey.So(policy.V2, convey.ShouldEqual, nsp)
			convey.So(policy.V3, convey.ShouldEqual, "")
			convey.So(policy.V4, convey.ShouldEqual, "")
		})

		convey.Convey("Should handle nil union ID", func() {
			var unionID serializer.HexUUID
			groupKey := "group:system/user"
			nsp := "test"

			policy := NewUserPolicy(unionID, groupKey, nsp)

			convey.So(policy, convey.ShouldNotBeNil)
			convey.So(policy.V0, convey.ShouldEqual, "00000000-0000-0000-0000-000000000000")
		})

		convey.Convey("Should handle empty group and namespace", func() {
			unionID := serializer.NewHexUUIDv4()
			policy := NewUserPolicy(unionID, "", "")

			convey.So(policy, convey.ShouldNotBeNil)
			convey.So(policy.V1, convey.ShouldEqual, "")
			convey.So(policy.V2, convey.ShouldEqual, "")
		})

		convey.Convey("Should handle built-in namespace", func() {
			unionID := serializer.NewHexUUIDv4()
			groupKey := GroupKey(base.SystemNamespace, base.DefaultGroup)
			nsp := base.SystemNamespace

			policy := NewUserPolicy(unionID, groupKey, nsp)

			convey.So(policy, convey.ShouldNotBeNil)
			convey.So(policy.V1, convey.ShouldEqual, "group:system/default")
			convey.So(policy.V2, convey.ShouldEqual, base.SystemNamespace)
		})
	})
}

// TestRbacPolicyTemplate_Struct 测试 RbacPolicyTemplate 结构体的基本属性
func TestRbacPolicyTemplate_Struct(t *testing.T) {
	convey.Convey("Test RbacPolicyTemplate struct", t, func() {
		convey.Convey("Should embed database.BaseModel", func() {
			template := &RbacPolicyTemplate{}
			// 验证 RbacPolicyTemplate 结构体嵌入了 BaseModel
			var _ *database.BaseModel = &template.BaseModel
			convey.So(true, convey.ShouldBeTrue) // 如果上面没有编译错误，则测试通过
		})

		convey.Convey("Should have Target field with correct constraints", func() {
			template := &RbacPolicyTemplate{}
			// Target 字段应该存在且为空字符串初始值
			convey.So(template.Target, convey.ShouldEqual, "")
		})

		convey.Convey("Should have Action field with correct constraints", func() {
			template := &RbacPolicyTemplate{}
			convey.So(template.Action, convey.ShouldEqual, "")
		})

		convey.Convey("Should have Scope field", func() {
			template := &RbacPolicyTemplate{}
			convey.So(template.Scope, convey.ShouldEqual, "")
		})
	})
}

// TestNewRbacPolicyTemplate 测试 NewRbacPolicyTemplate 函数
func TestNewRbacPolicyTemplate(t *testing.T) {
	convey.Convey("Test NewRbacPolicyTemplate function", t, func() {
		convey.Convey("Should create policy template with correct values", func() {
			target := "/api/users"
			action := "read"
			scope := base.ScopeNamespace

			template := NewRbacPolicyTemplate(target, action, scope)

			convey.So(template, convey.ShouldNotBeNil)
			convey.So(template.Target, convey.ShouldEqual, target)
			convey.So(template.Action, convey.ShouldEqual, action)
			convey.So(template.Scope, convey.ShouldEqual, scope)
		})

		convey.Convey("Should handle empty strings for parameters", func() {
			template := NewRbacPolicyTemplate("", "", "")

			convey.So(template, convey.ShouldNotBeNil)
			convey.So(template.Target, convey.ShouldEqual, "")
			convey.So(template.Action, convey.ShouldEqual, "")
			convey.So(template.Scope, convey.ShouldEqual, "")
		})

		convey.Convey("Should handle long target names within limit", func() {
			// 创建接近长度限制的目标名
			longTarget := "/api/" + string(make([]byte, 500)) + "/resource"
			template := NewRbacPolicyTemplate(longTarget, "write", base.ScopeNamespace)

			convey.So(template, convey.ShouldNotBeNil)
			convey.So(len(template.Target), convey.ShouldBeGreaterThan, 500)
		})

		convey.Convey("Should handle various action types", func() {
			testCases := []struct {
				name   string
				target string
				action string
			}{
				{"Read action", "/api/data", "read"},
				{"Write action", "/api/data", "write"},
				{"Delete action", "/api/data", "delete"},
				{"Execute action", "/api/scripts", "execute"},
				{"Admin action", "/api/admin", "admin"},
			}

			for _, tc := range testCases {
				convey.Convey(tc.name, func() {
					template := NewRbacPolicyTemplate(tc.target, tc.action, base.ScopeNamespace)

					convey.So(template, convey.ShouldNotBeNil)
					convey.So(template.Target, convey.ShouldEqual, tc.target)
					convey.So(template.Action, convey.ShouldEqual, tc.action)
				})
			}
		})
	})
}

// TestRbacPolicy_FieldMapping 测试 RbacPolicy 字段的正确映射
func TestRbacPolicy_FieldMapping(t *testing.T) {
	convey.Convey("Test RbacPolicy field mapping for policy type", t, func() {
		convey.Convey("Should correctly map fields for policy type 'p'", func() {
			policy := NewGroupPolicy("group:system/admin", "/api/users", "read", base.WideMatchLabel, base.EffectAllow)

			// 验证字段映射
			convey.So(policy.Ptype, convey.ShouldEqual, "p")
			convey.So(policy.V0, convey.ShouldEqual, "group:system/admin") // group node
			convey.So(policy.V1, convey.ShouldEqual, "/api/users")         // target object
			convey.So(policy.V2, convey.ShouldEqual, "read")               // action
			convey.So(policy.V3, convey.ShouldEqual, "*")                  // namespace
			convey.So(policy.V4, convey.ShouldEqual, "allow")              // effect
		})

		convey.Convey("Should correctly map fields for policy type 'g'", func() {
			unionID := serializer.NewHexUUIDv4()
			policy := NewUserPolicy(unionID, "group:system/admin", base.WideMatchLabel)

			// 验证字段映射
			convey.So(policy.Ptype, convey.ShouldEqual, "g")
			convey.So(policy.V0, convey.ShouldEqual, unionID.String())     // user union id
			convey.So(policy.V1, convey.ShouldEqual, "group:system/admin") // group node
			convey.So(policy.V2, convey.ShouldEqual, "*")                  // namespace
			convey.So(policy.V3, convey.ShouldEqual, "")                   // blank for group type
		})
	})
}

// TestRbacPolicy_Integration 测试 RbacPolicy 的集成场景
func TestRbacPolicy_Integration(t *testing.T) {
	convey.Convey("Test RbacPolicy integration scenarios", t, func() {
		convey.Convey("Should create complete RBAC policy system", func() {
			// 创建用户策略
			userID := serializer.NewHexUUIDv4()
			userPolicy := NewUserPolicy(userID, "group:tenant-a/admin", "tenant-a")

			// 创建组策略
			groupPolicy1 := NewGroupPolicy("group:tenant-a/admin", "/api/users", "read", "tenant-a", base.EffectAllow)
			groupPolicy2 := NewGroupPolicy("group:tenant-a/admin", "/api/users", "write", "tenant-a", base.EffectAllow)
			groupPolicy3 := NewGroupPolicy("group:tenant-a/admin", "/api/admin", "*", "tenant-a", base.EffectDeny)

			// 创建策略模板
			template1 := NewRbacPolicyTemplate("/api/users", "read", base.ScopeNamespace)
			template2 := NewRbacPolicyTemplate("/api/users", "write", base.ScopeNamespace)
			template3 := NewRbacPolicyTemplate("/api/admin", "admin", base.ScopeNamespace)

			// 验证所有对象都被正确创建
			convey.So(userPolicy, convey.ShouldNotBeNil)
			convey.So(groupPolicy1, convey.ShouldNotBeNil)
			convey.So(groupPolicy2, convey.ShouldNotBeNil)
			convey.So(groupPolicy3, convey.ShouldNotBeNil)
			convey.So(template1, convey.ShouldNotBeNil)
			convey.So(template2, convey.ShouldNotBeNil)
			convey.So(template3, convey.ShouldNotBeNil)

			// 验证策略类型
			convey.So(userPolicy.Ptype, convey.ShouldEqual, "g")
			convey.So(groupPolicy1.Ptype, convey.ShouldEqual, "p")
			convey.So(groupPolicy2.Ptype, convey.ShouldEqual, "p")
			convey.So(groupPolicy3.Ptype, convey.ShouldEqual, "p")

			// 验证效果字段
			convey.So(groupPolicy1.V4, convey.ShouldEqual, "allow")
			convey.So(groupPolicy2.V4, convey.ShouldEqual, "allow")
			convey.So(groupPolicy3.V4, convey.ShouldEqual, "deny")
			convey.So(userPolicy.V3, convey.ShouldEqual, "")
		})

		convey.Convey("Should handle wildcard matching in policies", func() {
			// 测试通配符策略
			wildcardPolicy := NewGroupPolicy("group:system/superuser", "*", "*", base.WideMatchLabel, base.EffectAllow)

			convey.So(wildcardPolicy, convey.ShouldNotBeNil)
			convey.So(wildcardPolicy.V1, convey.ShouldEqual, base.WideMatchLabel)
			convey.So(wildcardPolicy.V2, convey.ShouldEqual, base.WideMatchLabel)
			convey.So(wildcardPolicy.V3, convey.ShouldEqual, base.WideMatchLabel)
		})
	})
}
