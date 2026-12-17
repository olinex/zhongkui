package admin

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views/user"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// createUserTestDB 创建用于用户路由测试的共享 PostgreSQL 测试数据库
func createUserTestDB(t *testing.T) *database.DB {
	return testdb.Core(t)
}

// setupUserTestRouterWithActor 创建带有数据库、租户与当前操作者的测试路由引擎。
// 策略引擎经 views.Deps（newAdminTestDeps）注入，不再经中间件放入请求上下文。
func setupUserTestRouterWithActor(db *database.DB, tenant string, actor *core.User) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.TenantCtxName, tenant)
		if actor != nil {
			c.Set(middlewares.UserCtxName, actor)
		}
		c.Next()
	})
	return r
}

// TestUserGroupIn_Struct 测试用户加入 / 移出用户组输入结构体。
func TestUserGroupIn_Struct(t *testing.T) {
	Convey("测试 UserGroupIn 结构体", t, func() {
		in := UserGroupIn{GroupName: "audit"}
		So(in.GroupName, ShouldEqual, "audit")

		data, err := json.Marshal(in)
		So(err, ShouldBeNil)
		So(string(data), ShouldContainSubstring, `"groupName":"audit"`)
		So(string(data), ShouldNotContainSubstring, `"tenant"`)
	})
}

// TestUserBaseDetailOut_Struct 测试用户基础输出结构体。
func TestUserBaseDetailOut_Struct(t *testing.T) {
	Convey("测试 UserBaseDetailOut 结构体", t, func() {
		detail := UserBaseDetailOut{
			BaseSoftDeleteItemOut: utils.BaseSoftDeleteItemOut{
				BaseItemOut: utils.BaseItemOut{ID: 1001, CreatedAt: time.Now(), UpdatedAt: time.Now()},
			},
			UnionID:     serializer.NewHexUUIDv4(),
			OwnerTenant: base.DefaultTenant,
			NickleName:  "测试用户",
			Username:    "testuser",
			Email:       "test@example.com",
			Active:      true,
		}
		So(detail.OwnerTenant, ShouldEqual, base.DefaultTenant)

		data, err := json.Marshal(detail)
		So(err, ShouldBeNil)
		So(string(data), ShouldContainSubstring, `"ownerTenant":"default"`)
	})
}

// TestUserDetailOut_Struct 测试用户详情输出结构体。
func TestUserDetailOut_Struct(t *testing.T) {
	Convey("测试 UserDetailOut 结构体", t, func() {
		detail := UserDetailOut{
			UserBaseDetailOut: UserBaseDetailOut{
				UnionID:    serializer.NewHexUUIDv4(),
				NickleName: "李四",
				Username:   "lisi",
				Email:      "lisi@example.com",
				Active:     true,
			},
			Groups: []UserRbacPolicyDetailOut{
				{V1: core.GroupKey(base.DefaultTenant, "audit"), V2: base.DefaultTenant},
			},
		}
		So(len(detail.Groups), ShouldEqual, 1)
	})
}

// TestUserListOut_Struct 测试用户列表输出结构体。
func TestUserListOut_Struct(t *testing.T) {
	Convey("测试 UserListOut 结构体", t, func() {
		item := UserListOut{
			UserBaseDetailOut: UserBaseDetailOut{
				UnionID:     serializer.NewHexUUIDv4(),
				OwnerTenant: base.DefaultTenant,
				NickleName:  "赵六",
				Username:    "zhaoliu",
				Email:       "zhaoliu@example.com",
				Active:      true,
			},
			BaseTotalOut: utils.BaseTotalOut{Total: 150},
		}
		So(item.GetTotal(), ShouldEqual, 150)
	})
}

// TestUserCreateIn_Struct 测试用户创建输入结构体。
func TestUserCreateIn_Struct(t *testing.T) {
	Convey("测试 UserCreateIn 结构体", t, func() {
		in := UserCreateIn{
			UserProfileChangeIn: user.UserProfileChangeIn{
				NickleName: "测试昵称",
				Email:      "test@example.com",
			},
			UserPasswordLoginIn: user.UserPasswordLoginIn{
				Username: "testuser",
				Password: "password123",
			},
		}
		So(in.NickleName, ShouldEqual, "测试昵称")
		So(in.Username, ShouldEqual, "testuser")
	})
}

// TestUserCreate 测试创建用户时写入账号归属租户。
func TestUserCreate(t *testing.T) {
	Convey("测试 UserCreate 函数", t, func() {
		db := createUserTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := setupUserTestRouterWithActor(db, base.DefaultTenant, nil)
		r.POST("/api/v1/admin/user/create", views.Bind(newAdminTestDeps(db, nil), UserCreate))

		Convey("应写入账号归属租户且默认激活", func() {
			body := []byte(`{"username":"newuser","password":"Str0ngP@ssw0rd","nickleName":"新用户昵称测试","email":"new@example.com"}`)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/user/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			var created core.User
			So(db.First(&created, "username = ?", "newuser").Error, ShouldBeNil)
			So(created.OwnerTenant, ShouldEqual, base.DefaultTenant)
			So(created.Active, ShouldBeTrue)
		})

		Convey("应验证请求体格式", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/user/create",
				bytes.NewReader([]byte(`{"username":"nofield","password":"password123","email":"nofield@example.com"}`)))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("昵称与登录用户名相同时应拒绝创建", func() {
			body := []byte(`{"username":"sameuser","password":"Str0ngP@ssw0rd","nickleName":"sameuser","email":"same@example.com"}`)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/user/create", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusBadRequest)

			var count int64
			So(db.Model(&core.User{}).Where("username = ?", "sameuser").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})
	})
}

// TestUserUpdate 测试更新用户资料时昵称不得等于目标账号的登录用户名。
func TestUserUpdate(t *testing.T) {
	Convey("测试 UserUpdate 函数", t, func() {
		db := createUserTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		actor := &core.User{UnionID: serializer.NewHexUUIDv4(), OwnerTenant: base.DefaultTenant}
		target := &core.User{
			UnionID:     serializer.NewHexUUIDv4(),
			OwnerTenant: base.DefaultTenant,
			NickleName:  "原始昵称",
			Username:    "targetuser",
			Password:    serializer.NewCrypto([]byte("hashed_password")),
			Email:       "target@example.com",
			Active:      true,
		}
		So(db.Create(target).Error, ShouldBeNil)

		r := setupUserTestRouterWithActor(db, base.DefaultTenant, actor)
		r.POST("/api/v1/admin/user/:unionID/update", views.Bind(newAdminTestDeps(db, nil), UserUpdate))

		Convey("昵称等于目标账号用户名时应拒绝且不落库", func() {
			body := []byte(`{"nickleName":"targetuser","email":"target@example.com"}`)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/user/"+target.UnionID.String()+"/update", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusBadRequest)

			var stored core.User
			So(db.First(&stored, "union_id = ?", target.UnionID).Error, ShouldBeNil)
			So(stored.NickleName, ShouldEqual, "原始昵称")
		})

		Convey("昵称与用户名不同时应正常更新", func() {
			body := []byte(`{"nickleName":"新的昵称测试","email":"target@example.com"}`)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/user/"+target.UnionID.String()+"/update", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			var stored core.User
			So(db.First(&stored, "union_id = ?", target.UnionID).Error, ShouldBeNil)
			So(stored.NickleName, ShouldEqual, "新的昵称测试")
		})
	})
}

// TestUserDetailGet 测试用户详情可见性与成员关系租户过滤。
func TestUserDetailGet(t *testing.T) {
	Convey("测试 UserDetailGet 函数", t, func() {
		db := createUserTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		actor := &core.User{UnionID: serializer.NewHexUUIDv4(), OwnerTenant: base.SystemTenant}
		r := setupUserTestRouterWithActor(db, base.DefaultTenant, actor)
		r.POST("/api/v1/admin/user/:unionID/get", views.Bind(newAdminTestDeps(db, nil), UserDetailGet))

		Convey("归属本租户的用户可见，且只返回本租户成员关系", func() {
			target := &core.User{
				UnionID:     serializer.NewHexUUIDv4(),
				OwnerTenant: base.DefaultTenant,
				NickleName:  "测试用户详情",
				Username:    "userdetail",
				Password:    serializer.NewCrypto([]byte("hashed_password")),
				Email:       "detail@example.com",
				Active:      true,
			}
			db.Create(target)
			db.Create(core.NewUserPolicy(target.UnionID, core.GroupKey(base.DefaultTenant, "audit"), base.DefaultTenant))
			db.Create(core.NewUserPolicy(target.UnionID, core.GroupKey(base.SystemTenant, "audit"), base.SystemTenant))

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/user/"+target.UnionID.String()+"/get", nil)
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			var resp struct {
				Data UserDetailOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.OwnerTenant, ShouldEqual, base.DefaultTenant)
			So(len(resp.Data.Groups), ShouldEqual, 1)
			So(resp.Data.Groups[0].V2, ShouldEqual, base.DefaultTenant)
		})

		Convey("其他租户且无成员关系的用户不可见", func() {
			target := &core.User{
				UnionID:     serializer.NewHexUUIDv4(),
				OwnerTenant: base.SystemTenant,
				NickleName:  "不可见用户",
				Username:    "invisible",
				Password:    serializer.NewCrypto([]byte("hashed_password")),
				Email:       "invisible@example.com",
				Active:      true,
			}
			db.Create(target)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/user/"+target.UnionID.String()+"/get", nil)
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})
	})
}

// TestUserSetActive 测试批量启停用户附加归属租户条件。
func TestUserSetActive(t *testing.T) {
	Convey("测试 UserBatchSetActive 函数", t, func() {
		db := createUserTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		actor := &core.User{UnionID: serializer.NewHexUUIDv4(), OwnerTenant: base.DefaultTenant}
		r := setupUserTestRouterWithActor(db, base.DefaultTenant, actor)
		r.POST("/api/v1/admin/user/deactivate", views.Bind(newAdminTestDeps(db, nil), UserBatchSetActive(false)))

		Convey("应停用归属本租户的用户", func() {
			target := &core.User{
				UnionID:     serializer.NewHexUUIDv4(),
				OwnerTenant: base.DefaultTenant,
				NickleName:  "待禁用用户",
				Username:    "activeuser",
				Password:    serializer.NewCrypto([]byte("hashed_password")),
				Email:       "active@example.com",
				Active:      true,
			}
			db.Create(target)

			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/user/deactivate",
				bytes.NewReader([]byte(`{"unionIDs":["`+target.UnionID.String()+`"]}`)))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			var updated core.User
			So(db.First(&updated, "union_id = ?", target.UnionID).Error, ShouldBeNil)
			So(updated.Active, ShouldBeFalse)
		})
	})
}

// TestUserBatchSetActiveFailureReason 锁定批量停用的失败明细结构：
// 受保护账号的拒绝原因以 {code, summary, details} 结构化下发，而非投递内部错误文本。
func TestUserBatchSetActiveFailureReason(t *testing.T) {
	Convey("停用超级管理员时返回结构化失败原因", t, func() {
		db := createUserTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		// 操作者非超级管理员，目标为超级管理员：账号级操作被拒绝
		actor := &core.User{UnionID: serializer.NewHexUUIDv4(), OwnerTenant: base.DefaultTenant}
		target := &core.User{
			UnionID:     serializer.NewHexUUIDv4(),
			OwnerTenant: base.DefaultTenant,
			NickleName:  "超级管理员",
			Username:    "superuser",
			Password:    serializer.NewCrypto([]byte("hashed_password")),
			Email:       "superuser@example.com",
			Active:      true,
		}
		So(db.Create(target).Error, ShouldBeNil)
		// enforcer 在路由装配时加载策略，故成员关系须先于路由创建
		So(db.Create(&core.RbacPolicy{
			Ptype: base.GroupLabel,
			V0:    target.UnionID.String(),
			V1:    core.GroupKey(base.SystemTenant, base.SuperuserGroup),
			V2:    base.WideMatchLabel,
		}).Error, ShouldBeNil)

		r := setupUserTestRouterWithActor(db, base.DefaultTenant, actor)
		r.POST("/api/v1/admin/user/deactivate", views.Bind(newAdminTestDeps(db, nil), UserBatchSetActive(false)))

		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/user/deactivate",
			bytes.NewReader([]byte(`{"unionIDs":["`+target.UnionID.String()+`"]}`)))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)

		So(w.Code, ShouldEqual, http.StatusOK)
		var resp struct {
			Data views.BatchResultOut `json:"data"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Data.Succeeded, ShouldEqual, 0)
		So(len(resp.Data.Failed), ShouldEqual, 1)
		So(resp.Data.Failed[0].ID, ShouldEqual, target.UnionID.String())
		So(resp.Data.Failed[0].Reason.Code, ShouldEqual, response.CodeProtectedAccount)
		So(resp.Data.Failed[0].Reason.Summary, ShouldNotBeEmpty)

		// 目标未被停用
		var updated core.User
		So(db.First(&updated, "union_id = ?", target.UnionID).Error, ShouldBeNil)
		So(updated.Active, ShouldBeTrue)
	})
}

// TestUserFrontendConfigReset 测试管理员重置用户前端配置。
func TestUserFrontendConfigReset(t *testing.T) {
	Convey("测试 UserFrontendConfigReset 函数", t, func() {
		db := createUserTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		actor := &core.User{UnionID: serializer.NewHexUUIDv4(), OwnerTenant: base.DefaultTenant}
		target := &core.User{
			UnionID:                   serializer.NewHexUUIDv4(),
			OwnerTenant:               base.DefaultTenant,
			NickleName:                "重置配置用户",
			Username:                  "fcresetuser",
			Password:                  serializer.NewCrypto([]byte("hashedpassword")),
			Email:                     "fcreset@example.com",
			Active:                    true,
			FrontendConfig:            `{"theme":"dark"}`,
			FrontendConfigHash:        frontendConfigHash(`{"theme":"dark"}`),
			FrontendConfigVersion:     3,
			FrontendConfigSyncEnabled: true,
		}
		So(db.Create(target).Error, ShouldBeNil)

		r := setupUserTestRouterWithActor(db, base.DefaultTenant, actor)
		r.POST("/api/v1/admin/user/:unionID/frontend-config/reset", views.Bind(newAdminTestDeps(db, nil), UserFrontendConfigReset))

		Convey("应清空配置并保留同步开关", func() {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/user/"+target.UnionID.String()+"/frontend-config/reset", nil)
			r.ServeHTTP(w, req)
			So(w.Code, ShouldEqual, http.StatusOK)

			var updated core.User
			So(db.First(&updated, "union_id = ?", target.UnionID.String()).Error, ShouldBeNil)
			So(updated.FrontendConfig, ShouldEqual, "")
			So(strings.TrimSpace(updated.FrontendConfigHash), ShouldEqual, "")
			So(updated.FrontendConfigVersion, ShouldEqual, uint64(0))
			So(updated.FrontendConfigSyncEnabled, ShouldBeTrue)
		})
	})
}
