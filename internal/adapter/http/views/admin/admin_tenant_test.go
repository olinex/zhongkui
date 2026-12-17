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
	"gorm.io/gorm"
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// createTenantTestDB 创建用于租户路由测试的共享 PostgreSQL 测试数据库
func createTenantTestDB(t *testing.T) *database.DB {
	return testdb.Core(t)
}

// setupTenantTestRouter 创建用于租户路由测试的 Gin 路由引擎
func setupTenantTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	return r
}

// setupTenantTestRouterWithDB 创建带有数据库、策略引擎与操作者上下文的测试路由引擎。
// 创建租户以当前操作者作为 created_by，并把创建者加入该租户的 tenant-admin 组，
// 因此需要同时注入用户上下文与 RBAC 策略引擎（引擎经 views.Deps 在注册期注入，
// 见 newAdminTestDeps；此处只注入用户与租户等请求级事实）。
func setupTenantTestRouterWithDB(db *database.DB) *gin.Engine {
	r := setupTenantTestRouter()
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.UserCtxName, &core.User{UnionID: serializer.NewHexUUIDv4()})
		c.Next()
	})
	return r
}

// TestTenantUpdateIn_Struct 测试 TenantUpdateIn 结构体
func TestTenantUpdateIn_Struct(t *testing.T) {
	Convey("测试 TenantUpdateIn 结构体", t, func() {
		update := TenantUpdateIn{
			Description: "更新后的租户描述",
		}
		So(update.Description, ShouldEqual, "更新后的租户描述")
	})
}

// TestTenantCreateIn_Struct 测试 TenantCreateIn 结构体
func TestTenantCreateIn_Struct(t *testing.T) {
	Convey("测试 TenantCreateIn 结构体", t, func() {
		create := TenantCreateIn{
			TenantUpdateIn: TenantUpdateIn{
				Description: "新创建的租户",
			},
			Name: "test-tenant",
		}
		So(create.Name, ShouldEqual, "test-tenant")
		So(create.Description, ShouldEqual, "新创建的租户")
	})
}

// TestTenantDetailOut_Struct 测试 TenantDetailOut 结构体
func TestTenantDetailOut_Struct(t *testing.T) {
	Convey("测试 TenantDetailOut 结构体", t, func() {
		now := time.Now()
		detail := TenantDetailOut{
			BaseItemOut: utils.BaseItemOut{
				ID:        1,
				CreatedAt: now,
				UpdatedAt: now,
			},
			Name:        "default",
			Description: "默认租户",
		}
		So(detail.ID, ShouldEqual, 1)
		So(detail.Name, ShouldEqual, "default")
		So(detail.Description, ShouldEqual, "默认租户")
	})
}

// TestTenantListGet 测试 TenantListGet 函数
func TestTenantListGet(t *testing.T) {
	Convey("测试 TenantListGet 函数", t, func() {
		db := createTenantTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupTenantTestRouterWithDB(db)
		r.POST("/api/v1/admin/tenant/list", views.Bind(newAdminTestDeps(db, nil), TenantListGet))

		Convey("应返回空列表当数据库为空时", func() {
			reqBody := map[string]any{
				"page":     1,
				"pageSize": 10,
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/list", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("应返回包含数据的列表当数据库有记录时", func() {
			tenants := []core.Tenant{
				{Name: "staging", Description: "预发布环境"},
				{Name: "development", Description: "开发环境"},
			}
			for _, ns := range tenants {
				db.Create(&ns)
			}

			reqBody := map[string]any{
				"page":     1,
				"pageSize": 10,
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/list", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("应隐藏内置系统租户", func() {
			// system 行由迁移种子化，作为对照再建一个普通租户
			So(db.Create(&core.Tenant{Name: "visible-ns", Description: "可见租户"}).Error, ShouldBeNil)

			reqBody := map[string]any{
				"page":     1,
				"pageSize": 50,
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/list", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int `json:"code"`
				Data struct {
					Items []map[string]any `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			for _, item := range resp.Data.Items {
				So(item["name"], ShouldNotEqual, base.SystemTenant)
			}
		})
	})
}

// TestTenantDetailGet 测试 TenantDetailGet 函数
func TestTenantDetailGet(t *testing.T) {
	Convey("测试 TenantDetailGet 函数", t, func() {
		db := createTenantTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupTenantTestRouterWithDB(db)
		r.GET("/api/v1/admin/tenant/:name/get", views.Bind(newAdminTestDeps(db, nil), TenantDetailGet))

		Convey("应返回租户详情当租户存在时", func() {
			ns := core.Tenant{
				Name:        "development",
				Description: "开发环境",
			}
			db.Create(&ns)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenant/development/get", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("应返回错误当租户不存在时", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/v1/admin/tenant/nonexistent/get", nil)
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusInternalServerError)
		})
	})
}

// TestTenantCreate 测试 TenantCreate 函数
func TestTenantCreate(t *testing.T) {
	Convey("测试 TenantCreate 函数", t, func() {
		db := createTenantTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupTenantTestRouterWithDB(db)
		r.POST("/api/v1/admin/tenant/create", views.Bind(newAdminTestDeps(db, nil), TenantCreate))

		Convey("应成功创建租户", func() {
			reqBody := map[string]any{
				"name":        "test-tenant",
				"description": "测试租户描述",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			// 租户创建后应自动种子化全部占位符通知渠道（如 webhook），每个占位类型一条
			for _, typ := range message.PlaceholderTypes() {
				var channel core.NotificationChannel
				err := db.Where("tenant_name = ? AND type = ?", "test-tenant", typ).First(&channel).Error
				So(err, ShouldBeNil)
				So(channel.Name, ShouldEqual, string(typ))
				So(channel.Enabled, ShouldBeTrue)
			}
		})

		Convey("应返回错误当名称已存在时", func() {
			existingNs := core.Tenant{
				Name:        "existing-tenant",
				Description: "已存在的租户",
			}
			db.Create(&existingNs)

			reqBody := map[string]any{
				"name":        "existing-tenant",
				"description": "新的描述",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusInternalServerError)

			// 创建失败不应遗留任何占位渠道
			var count int64
			So(db.Model(&core.NotificationChannel{}).Where("tenant_name = ?", "existing-tenant").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})
	})
}

// TestTenantUpdate 测试 TenantUpdate 函数
func TestTenantUpdate(t *testing.T) {
	Convey("测试 TenantUpdate 函数", t, func() {
		db := createTenantTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupTenantTestRouterWithDB(db)
		r.POST("/api/v1/admin/tenant/:name/update", views.Bind(newAdminTestDeps(db, nil), TenantUpdate))

		Convey("应成功更新租户描述", func() {
			// 先创建测试数据
			ns := core.Tenant{
				Name:        "development",
				Description: "原始描述",
			}
			db.Create(&ns)

			// 准备更新请求
			reqBody := map[string]any{
				"description": "更新后的描述",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/development/update", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)

			// 验证数据库中的记录已更新
			var updatedNs core.Tenant
			db.First(&updatedNs, "name = ?", "development")
			So(updatedNs.Description, ShouldEqual, "更新后的描述")
		})

		Convey("应返回错误当租户不存在时", func() {
			reqBody := map[string]any{
				"description": "新的描述",
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/nonexistent/update", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusInternalServerError)
		})

		Convey("应返回错误当描述长度小于最小值时", func() {
			ns := core.Tenant{
				Name:        "test",
				Description: "原始描述",
			}
			db.Create(&ns)

			reqBody := map[string]any{
				"description": "ab", // 长度2，小于最小值3
			}
			body, _ := json.Marshal(reqBody)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/test/update", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

// TestTenantDelete 测试 TenantBatchDelete 函数
func TestTenantDelete(t *testing.T) {
	Convey("测试 TenantBatchDelete 函数", t, func() {
		db := createTenantTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupTenantTestRouterWithDB(db)
		r.POST("/api/v1/admin/tenant/delete", views.Bind(newAdminTestDeps(db, nil), TenantBatchDelete))

		Convey("应成功删除租户当没有引用时", func() {
			// 先创建测试数据
			ns := core.Tenant{
				Name:        "test-tenant",
				Description: "测试租户",
			}
			db.Create(&ns)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/delete",
				bytes.NewReader([]byte(`{"names":"test-tenant"}`)))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                  `json:"code"`
				Data views.BatchResultOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Succeeded, ShouldEqual, 1)
			So(len(resp.Data.Failed), ShouldEqual, 0)

			// 验证数据库中的记录已删除
			var deletedNs core.Tenant
			err := db.First(&deletedNs, "name = ?", "test-tenant").Error
			So(err, ShouldEqual, gorm.ErrRecordNotFound)
		})

		Convey("应记入失败当租户被RBAC策略引用时", func() {
			// 先创建租户
			ns := core.Tenant{
				Name:        "referenced-tenant",
				Description: "被引用的租户",
			}
			db.Create(&ns)

			// 创建引用该租户的RBAC策略
			policy := core.RbacPolicy{
				Ptype: base.GroupLabel,
				V0:    "group1",
				V1:    "role1",
				V2:    "referenced-tenant",
			}
			db.Create(&policy)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/delete",
				bytes.NewReader([]byte(`{"names":["referenced-tenant"]}`)))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                  `json:"code"`
				Data views.BatchResultOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Succeeded, ShouldEqual, 0)
			So(len(resp.Data.Failed), ShouldEqual, 1)
			So(resp.Data.Failed[0].ID, ShouldEqual, "referenced-tenant")
			So(resp.Data.Failed[0].Reason.Code, ShouldEqual, response.CodeCannotDeleteCauseRelateRecord)
			So(resp.Data.Failed[0].Reason.Summary, ShouldNotBeEmpty)
		})

		Convey("租户不存在时幂等成功", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/delete",
				bytes.NewReader([]byte(`{"names":"nonexistent"}`)))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                  `json:"code"`
				Data views.BatchResultOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Succeeded, ShouldEqual, 1)
		})

		Convey("应拒绝删除内置系统租户", func() {
			payload := []byte(`{"names":"` + base.SystemTenant + `"}`)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/tenant/delete",
				bytes.NewReader(payload))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                  `json:"code"`
				Data views.BatchResultOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Succeeded, ShouldEqual, 0)
			So(len(resp.Data.Failed), ShouldEqual, 1)
			So(resp.Data.Failed[0].ID, ShouldEqual, base.SystemTenant)

			// system 行仍存在（未被删除）
			var ns core.Tenant
			So(db.First(&ns, "name = ?", base.SystemTenant).Error, ShouldBeNil)
		})
	})
}
