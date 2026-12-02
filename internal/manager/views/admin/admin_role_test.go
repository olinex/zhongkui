package admin

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/manager/views"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/testdb"
)

// TestRoleCreateWithPermissions 创建角色时可同时提交权限模板：角色与关联模板在同一事务内写入，
// 免去「先建空角色、再逐个添加模板」的两步操作；任一模板不可授予时整体回滚。
func TestRoleCreateWithPermissions(t *testing.T) {
	Convey("创建角色时直接赋予权限模板", t, func() {
		db := testdb.Core(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})

		actor := &core.User{UnionID: serializer.NewHexUUIDv4(), OwnerNamespace: base.DefaultNamespace}
		// 权限模板由迁移种子化（002_fixtures.sql）：取三条租户模板，前两条授予操作者、第三条不授予
		templates := make([]core.RbacPolicyTemplate, 0, 3)
		So(db.Where("scope = ?", base.ScopeNamespace).Order("id").Limit(3).Find(&templates).Error, ShouldBeNil)
		So(len(templates), ShouldEqual, 3)
		first, second, denied := templates[0], templates[1], templates[2]
		// 操作者经用户组持有模板权限（鉴权链：用户 → 用户组 → p 行），enforcer 在路由装配时加载策略
		groupKey := core.GroupKey(base.DefaultNamespace, "role-test")
		So(db.Create(core.NewUserPolicy(actor.UnionID, groupKey, base.DefaultNamespace)).Error, ShouldBeNil)
		So(db.Create(core.NewGroupPolicy(groupKey, first.Target, first.Action, base.DefaultNamespace)).Error, ShouldBeNil)
		So(db.Create(core.NewGroupPolicy(groupKey, second.Target, second.Action, base.DefaultNamespace)).Error, ShouldBeNil)

		r := setupUserTestRouterWithActor(db, base.DefaultNamespace, actor)
		r.POST("/api/v1/admin/role/create", views.Bind(newAdminTestDeps(db, nil), RoleCreate))

		post := func(body string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/role/create", bytes.NewReader([]byte(body)))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			return w
		}

		Convey("提交的权限模板随角色一并落库且重复项去重", func() {
			// 同一条模板重复提交两次：批量写入后只应剩一行关联
			w := post(fmt.Sprintf(`{"name":"auditor","description":"审计角色描述","permissions":[`+
				`{"target":%q,"action":%q},{"target":%q,"action":%q},{"target":%q,"action":%q}]}`,
				first.Target, first.Action, second.Target, second.Action, first.Target, first.Action))
			So(w.Code, ShouldEqual, http.StatusOK)

			var role core.Role
			So(db.First(&role, "owner_namespace = ? AND name = ?", base.DefaultNamespace, "auditor").Error, ShouldBeNil)
			links := make([]core.RolePermission, 0)
			So(db.Where("role_id = ?", role.ID).Order("template_id").Find(&links).Error, ShouldBeNil)
			So(len(links), ShouldEqual, 2)
			So(links[0].TemplateID, ShouldEqual, first.ID)
			So(links[1].TemplateID, ShouldEqual, second.ID)
		})

		Convey("模板不可授予时整体回滚", func() {
			// 操作者未持有该模板：角色不应被创建
			w := post(fmt.Sprintf(`{"name":"denied","description":"越权角色描述","permissions":[{"target":%q,"action":%q}]}`,
				denied.Target, denied.Action))
			So(w.Code, ShouldEqual, http.StatusForbidden)

			var count int64
			So(db.Model(&core.Role{}).
				Where("owner_namespace = ? AND name = ?", base.DefaultNamespace, "denied").
				Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})
	})
}

// TestDetailEmptyCollectionsAreArrays 守卫详情接口的集合字段恒为数组：角色权限、用户组角色、
// 用户成员关系在为空时必须下发 `[]` 而非 `null`，否则前端把详情直接绑定到表格时整页崩溃
// （曾出现 `TypeError: Cannot read properties of null (reading 'map')`）。
func TestDetailEmptyCollectionsAreArrays(t *testing.T) {
	Convey("详情中的空集合恒为数组", t, func() {
		db := testdb.Core(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupGroupTestRouter(db, base.DefaultNamespace)
		r.POST("/api/v1/admin/role/:name/get", views.Bind(newAdminTestDeps(db, nil), RoleDetailGet))
		r.POST("/api/v1/admin/group/:name/get", views.Bind(newAdminTestDeps(db, nil), GroupDetailGet))
		r.POST("/api/v1/admin/user/:unionID/get", views.Bind(newAdminTestDeps(db, nil), UserDetailGet))

		post := func(path string) *httptest.ResponseRecorder {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(nil))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			return w
		}

		Convey("角色无权限模板时 permissions 为空数组", func() {
			So(db.Create(&core.Role{
				OwnerNamespace: base.DefaultNamespace,
				Name:           "empty-role",
			}).Error, ShouldBeNil)

			w := post("/api/v1/admin/role/empty-role/get")
			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldContainSubstring, `"permissions":[]`)
			So(w.Body.String(), ShouldNotContainSubstring, `"permissions":null`)
		})

		Convey("用户组无关联角色时 roles 为空数组", func() {
			So(db.Create(&core.Group{
				OwnerNamespace: base.DefaultNamespace,
				Name:           "empty-group",
			}).Error, ShouldBeNil)

			w := post("/api/v1/admin/group/empty-group/get")
			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldContainSubstring, `"roles":[]`)
			So(w.Body.String(), ShouldNotContainSubstring, `"roles":null`)
		})

		Convey("用户无成员关系时 groups 为空数组", func() {
			user := &core.User{
				UnionID:        serializer.NewHexUUIDv4(),
				OwnerNamespace: base.DefaultNamespace,
				NickleName:     "无组成员",
				Username:       "nogroups",
				Password:       serializer.NewCrypto([]byte("hashed_password")),
				Email:          "nogroups@example.com",
				Active:         true,
			}
			So(db.Create(user).Error, ShouldBeNil)

			w := post("/api/v1/admin/user/" + user.UnionID.String() + "/get")
			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldContainSubstring, `"groups":[]`)
			So(w.Body.String(), ShouldNotContainSubstring, `"groups":null`)
		})
	})
}
