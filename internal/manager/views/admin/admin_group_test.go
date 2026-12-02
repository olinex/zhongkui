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

	"zhongkuisec.com/zhongkui/internal/manager/middlewares"
	"zhongkuisec.com/zhongkui/internal/manager/views"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/testdb"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// createGroupTestDB 创建用于用户组路由测试的共享 PostgreSQL 测试数据库
func createGroupTestDB(t *testing.T) *database.DB {
	return testdb.Core(t)
}

// setupGroupTestRouter 创建用于用户组路由测试的 Gin 路由引擎：
// 注入 i18n、固定命名空间与数据库 / 策略引擎，供 handler 直接调用 GetNamespace / GetRbacPolicy。
func setupGroupTestRouter(db *database.DB, namespace string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.NamespaceCtxName, namespace)
		c.Next()
	})
	r.Use(middlewares.RbacPolicyMiddleware(newTestRbacEnforcer(db)))
	return r
}

// TestGroupCreateIn_Struct 测试用户组创建输入结构体。
func TestGroupCreateIn_Struct(t *testing.T) {
	Convey("测试 GroupCreateIn 结构体", t, func() {
		create := GroupCreateIn{
			GroupUpdateIn: GroupUpdateIn{Description: "新创建的用户组"},
			Name:          "developers",
		}
		So(create.Name, ShouldEqual, "developers")
		So(create.Description, ShouldEqual, "新创建的用户组")

		data, err := json.Marshal(create)
		So(err, ShouldBeNil)
		So(string(data), ShouldContainSubstring, `"name":"developers"`)
		So(string(data), ShouldContainSubstring, `"description":"新创建的用户组"`)
	})
}

// TestGroupRoleIn_Struct 测试用户组关联角色输入结构体。
func TestGroupRoleIn_Struct(t *testing.T) {
	Convey("测试 GroupRoleIn 结构体", t, func() {
		in := GroupRoleIn{RoleName: "auditor"}
		So(in.RoleName, ShouldEqual, "auditor")

		data, err := json.Marshal(in)
		So(err, ShouldBeNil)
		So(string(data), ShouldContainSubstring, `"roleName":"auditor"`)
	})
}

// TestGroupBaseDetailOut_Struct 测试用户组基础输出结构体字段。
func TestGroupBaseDetailOut_Struct(t *testing.T) {
	Convey("测试 GroupBaseDetailOut 结构体", t, func() {
		detail := GroupBaseDetailOut{
			BaseItemOut: utils.BaseItemOut{
				ID:        1,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			},
			OwnerNamespace: base.DefaultNamespace,
			Name:           "audit",
			Description:    "审计用户组",
			Builtin:        false,
		}
		So(detail.OwnerNamespace, ShouldEqual, base.DefaultNamespace)
		So(detail.Name, ShouldEqual, "audit")
		So(detail.Builtin, ShouldBeFalse)
	})
}

// TestGroupListGet 测试用户组列表按命名空间过滤并返回关联角色。
func TestGroupListGet(t *testing.T) {
	Convey("测试 GroupListGet 函数", t, func() {
		db := createGroupTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupGroupTestRouter(db, base.DefaultNamespace)
		r.POST("/api/v1/admin/group/list", views.Bind(newAdminTestDeps(db, nil), GroupListGet))

		Convey("应只返回本命名空间与共享用户组", func() {
			db.Create(&core.Group{OwnerNamespace: base.DefaultNamespace, Name: "zk-test-group-own"})
			db.Create(&core.Group{OwnerNamespace: base.WideMatchLabel, Name: "zk-test-group-shared"})
			db.Create(&core.Group{OwnerNamespace: "other", Name: "zk-test-group-other"})

			body, _ := json.Marshal(map[string]any{
				"page":     1,
				"pageSize": 10,
				"filterBy": map[string]any{
					"name": map[string]any{"action": "pfx", "value": "zk-test-group-"},
				},
			})
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/group/list", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data utils.SearchProjectedOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Total, ShouldEqual, 2)
		})
	})
}

// TestGroupListKeywordIsolation 验证关键词检索不会突破用户组归属约束：
// 关键字同时命中本命名空间、共享与其它命名空间的组时，只返回可见的两个；
// 旧客户端携带 greedy 时同样不放宽。
func TestGroupListKeywordIsolation(t *testing.T) {
	Convey("关键词检索不突破用户组归属约束", t, func() {
		db := createGroupTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupGroupTestRouter(db, base.DefaultNamespace)
		r.POST("/api/v1/admin/group/list", views.Bind(newAdminTestDeps(db, nil), GroupListGet))

		db.Create(&core.Group{OwnerNamespace: base.DefaultNamespace, Name: "zk-kw-group-own"})
		db.Create(&core.Group{OwnerNamespace: base.WideMatchLabel, Name: "zk-kw-group-shared"})
		db.Create(&core.Group{OwnerNamespace: "other", Name: "zk-kw-group-other"})

		list := func(body map[string]any) utils.SearchProjectedOut {
			data, _ := json.Marshal(body)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/group/list", bytes.NewReader(data))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data utils.SearchProjectedOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			return resp.Data
		}

		result := list(map[string]any{
			"page":     1,
			"pageSize": 10,
			"keyword": map[string]any{"value": "zk-kw-group", "fields": []map[string]any{
				{"name": "name", "action": "ctn"},
			}},
		})
		So(result.Total, ShouldEqual, 2)
		for _, item := range result.Items {
			So(item["name"], ShouldNotEqual, "zk-kw-group-other")
		}

		legacy := list(map[string]any{
			"page":     1,
			"pageSize": 10,
			"greedy":   true,
			"keyword":  map[string]any{"value": "zk-kw-group"},
		})
		So(legacy.Total, ShouldEqual, 2)
	})
}

// TestGroupCreate 测试用户组创建归属请求命名空间。
func TestGroupCreate(t *testing.T) {
	Convey("测试 GroupCreate 函数", t, func() {
		db := createGroupTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupGroupTestRouter(db, base.DefaultNamespace)
		r.POST("/api/v1/admin/group/create", views.Bind(newAdminTestDeps(db, nil), GroupCreate))

		Convey("应创建归属请求命名空间的非内置用户组", func() {
			body := []byte(`{"name":"zk-test-group-new","description":"新创建的用户组"}`)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/group/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			var group core.Group
			So(db.First(&group, "name = ?", "zk-test-group-new").Error, ShouldBeNil)
			So(group.OwnerNamespace, ShouldEqual, base.DefaultNamespace)
			So(group.Builtin, ShouldBeFalse)
		})

		Convey("应验证请求体格式", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/group/create",
				bytes.NewReader([]byte(`{"description":"缺少组名的描述"}`)))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

// TestGroupDelete 测试批量删除用户组。
func TestGroupDelete(t *testing.T) {
	Convey("测试 GroupBatchDelete 函数", t, func() {
		db := createGroupTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupGroupTestRouter(db, base.DefaultNamespace)
		r.POST("/api/v1/admin/group/delete", views.Bind(newAdminTestDeps(db, nil), GroupBatchDelete))

		Convey("应删除本租户用户组并保持幂等", func() {
			db.Create(&core.Group{OwnerNamespace: base.DefaultNamespace, Name: "zk-test-group-del"})

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/group/delete",
				bytes.NewReader([]byte(`{"names":["zk-test-group-del","nonexistent"]}`)))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data views.BatchResultOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Succeeded, ShouldEqual, 2)
		})

		Convey("内置用户组应记入失败", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/group/delete",
				bytes.NewReader([]byte(`{"names":["`+base.TenantAdminGroup+`"]}`)))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data views.BatchResultOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Succeeded, ShouldEqual, 0)
			So(len(resp.Data.Failed), ShouldEqual, 1)
		})
	})
}
