package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/manager/views"

	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/testdb"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// createRbacTestDB 创建用于 RBAC 路由测试的共享 PostgreSQL 测试数据库
func createRbacTestDB(t *testing.T) *database.DB {
	return testdb.Core(t)
}

// setupRbacTestRouterWithDB 创建带有数据库中间件的测试路由引擎
func setupRbacTestRouterWithDB(db *database.DB) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.NamespaceCtxName, base.DefaultNamespace)
		c.Next()
	})
	return r
}

// TestRbacPolicyTemplateListGet 测试RBAC策略模板列表查询。
func TestRbacPolicyTemplateListGet(t *testing.T) {
	db := createRbacTestDB(t)
	testTemplates := []*core.RbacPolicyTemplate{
		core.NewRbacPolicyTemplate("user", "read", base.ScopeNamespace),
		core.NewRbacPolicyTemplate("user", "write", base.ScopeNamespace),
		core.NewRbacPolicyTemplate("document", "read", base.ScopeNamespace),
	}
	for _, template := range testTemplates {
		if err := db.Create(template).Error; err != nil {
			t.Fatalf("failed to create test template: %v", err)
		}
	}

	Convey("测试RBAC策略模板列表获取", t, func() {
		r := setupRbacTestRouterWithDB(db)
		r.POST("/rbac-policy-template/list", views.Bind(newAdminTestDeps(db, nil), RbacPolicyTemplateListGet))

		Convey("成功获取策略模板", func() {
			body, _ := json.Marshal(map[string]any{"page": 1, "pageSize": 10})
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("POST", "/rbac-policy-template/list", bytes.NewBuffer(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("处理无效的分页参数", func() {
			body, _ := json.Marshal(map[string]any{"page": 1, "pageSize": 5})
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("POST", "/rbac-policy-template/list", bytes.NewBuffer(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

// TestRbacPolicyTemplateListKeywordIsolation 验证关键词检索不会突破 scope 固定条件：
// 关键字同时命中 system 与 namespace 模板时，只返回 namespace 模板；旧客户端携带
// greedy 时也不放宽（未知字段被忽略）。
func TestRbacPolicyTemplateListKeywordIsolation(t *testing.T) {
	db := createRbacTestDB(t)
	Convey("关键词检索不突破 RBAC 模板 scope 约束", t, func() {
		templates := []*core.RbacPolicyTemplate{
			core.NewRbacPolicyTemplate("web:/api/v1/admin/role/create", "POST", base.ScopeNamespace),
			core.NewRbacPolicyTemplate("web:/api/v1/admin/namespace/create", "POST", base.ScopeSystem),
		}
		for _, template := range templates {
			// 迁移种子已覆盖同名模板，用 FirstOrCreate 避免重复插入违反唯一约束
			So(db.Where(&core.RbacPolicyTemplate{Target: template.Target, Action: template.Action}).
				FirstOrCreate(template).Error, ShouldBeNil)
		}
		r := setupRbacTestRouterWithDB(db)
		r.POST("/rbac-policy-template/list", views.Bind(newAdminTestDeps(db, nil), RbacPolicyTemplateListGet))

		list := func(body map[string]any) map[string]any {
			data, _ := json.Marshal(body)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest("POST", "/rbac-policy-template/list", bytes.NewBuffer(data))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data struct {
					Total int              `json:"total"`
					Items []map[string]any `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			return map[string]any{"total": resp.Data.Total, "items": resp.Data.Items}
		}

		result := list(map[string]any{
			"page":     1,
			"pageSize": 10,
			"keyword": map[string]any{"value": "create", "fields": []map[string]any{
				{"name": "target", "action": "ctn"},
				{"name": "action", "action": "ictn"},
			}},
		})
		// 测试库可能自带 fixture 模板，故不断言总数，只断言「system 模板不会随关键词带出」。
		items := result["items"].([]map[string]any)
		So(items, ShouldNotBeEmpty)
		for _, item := range items {
			So(item["scope"], ShouldEqual, base.ScopeNamespace)
			So(item["target"], ShouldNotEqual, "web:/api/v1/admin/namespace/create")
		}

		// 旧客户端仍传真贪心标志：不得因此带出 system 模板
		legacy := list(map[string]any{
			"page":     1,
			"pageSize": 10,
			"greedy":   true,
			"keyword":  map[string]any{"value": "create"},
		})
		So(legacy["total"], ShouldEqual, result["total"])
	})
}

// TestUserRbacPolicyDetailOut 测试用户成员关系输出结构体。
func TestUserRbacPolicyDetailOut(t *testing.T) {
	Convey("测试UserRbacPolicyDetailOut结构体", t, func() {
		policy := &UserRbacPolicyDetailOut{
			BaseItemOut: utils.BaseItemOut{
				ID:        456,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			},
			V1: core.GroupKey(base.DefaultNamespace, "audit"),
			V2: base.DefaultNamespace,
		}
		So(policy.V1, ShouldEqual, "group:default/audit")

		data, err := json.Marshal(policy)
		So(err, ShouldBeNil)
		var result map[string]any
		So(json.Unmarshal(data, &result), ShouldBeNil)
		So(result["name"], ShouldEqual, "group:default/audit")
		So(result["namespace"], ShouldEqual, base.DefaultNamespace)
	})
}

// TestRbacPolicyTemplateDetailOut 测试RBAC策略模板详情输出结构体。
func TestRbacPolicyTemplateDetailOut(t *testing.T) {
	Convey("测试RbacPolicyTemplateDetailOut结构体", t, func() {
		template := &RbacPolicyTemplateDetailOut{
			BaseItemOut: utils.BaseItemOut{ID: 789},
			Target:      "settings",
			Action:      "update",
		}
		data, err := json.Marshal(template)
		So(err, ShouldBeNil)
		var result map[string]any
		So(json.Unmarshal(data, &result), ShouldBeNil)
		So(result["target"], ShouldEqual, "settings")
		So(result["action"], ShouldEqual, "update")
	})
}

// TestRoleListOut_Struct 测试角色列表输出结构体字段。
func TestRoleListOut_Struct(t *testing.T) {
	Convey("测试RoleListOut结构体", t, func() {
		out := RoleListOut{
			RoleBaseDetailOut: RoleBaseDetailOut{
				BaseItemOut:    utils.BaseItemOut{ID: 1},
				OwnerNamespace: base.DefaultNamespace,
				Name:           "auditor",
				Builtin:        false,
			},
			Permissions: []RolePermissionDetailOut{
				{Target: "web:/api/v1/traffic/http-transport/list", Action: "POST", Scope: base.ScopeNamespace},
			},
			BaseTotalOut: utils.BaseTotalOut{Total: 3},
		}
		So(out.Name, ShouldEqual, "auditor")
		So(len(out.Permissions), ShouldEqual, 1)
		So(out.GetTotal(), ShouldEqual, 3)
	})
}
