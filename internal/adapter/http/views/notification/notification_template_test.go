package notification

import (
	// 标准库
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	// 第三方
	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/message"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// createNotificationTemplateTestDB 返回共享 PostgreSQL 测试库（testdb.Core 迁移并清空全部业务表）。
func createNotificationTemplateTestDB(t *testing.T) *database.DB {
	return testdb.Core(t)
}

// registerNotificationTemplateTestRoutes 注册通知模板管理路由（与 router.go 的注册保持一致）。
func registerNotificationTemplateTestRoutes(admin *gin.RouterGroup, deps views.Deps) {
	group := admin.Group("/notification/template")
	{
		group.POST("/list", views.Bind(deps, NotificationTemplateListGet))
		group.POST("/create", views.Bind(deps, NotificationTemplateCreate))
		group.POST("/update", views.Bind(deps, NotificationTemplateUpdate))
		group.POST("/restore-default", views.Bind(deps, NotificationTemplateRestoreDefault))
		group.POST("/render-test", views.Bind(deps, NotificationTemplateRenderTest))
	}
}

// setupNotificationTemplateTestRouter 创建测试路由引擎，注入指定租户。
func setupNotificationTemplateTestRouter(db *database.DB, tenant string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	r.Use(middlewares.ZapLoggerMiddleware(newTagRuleTestLogger()))
	// 模拟生产环境 TenantResolveMiddleware：固定注入指定租户
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.TenantCtxName, tenant)
		c.Next()
	})
	// 核心库与消息池经注册期依赖注入，与生产装配一致
	registerNotificationTemplateTestRoutes(r.Group(""), views.Deps{
		Core:        views.NewDBDeps(db),
		MessagePool: message.NewPool(),
	})
	return r
}

// doNotificationTemplateRequest 执行一次通知模板 HTTP 请求并返回响应记录器。
func doNotificationTemplateRequest(r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			panic("failed to marshal test request body: " + err.Error())
		}
		reader = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// notificationTemplateListItems 将列表响应解析为输出项，供断言使用。
func notificationTemplateListItems(r *gin.Engine, body map[string]any) (total uint, items []*NotificationTemplateListOut) {
	w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/list", body)
	So(w.Code, ShouldEqual, http.StatusOK)
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			Total uint                           `json:"total"`
			Items []*NotificationTemplateListOut `json:"items"`
		} `json:"data"`
	}
	So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
	So(resp.Code, ShouldEqual, http.StatusOK)
	return resp.Data.Total, resp.Data.Items
}

// TestNotificationTemplateList 列表查询与事件/来源过滤。
func TestNotificationTemplateList(t *testing.T) {
	Convey("测试通知模板列表查询", t, func() {
		db := createNotificationTemplateTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		ns := middlewares.DefaultTenant
		r := setupNotificationTemplateTestRouter(db, ns)
		// 手工创建默认模板行（source=default，zh-Hans 与 en 两行），模拟历史落库数据以验证列表过滤
		So(db.Create(&core.NotificationTemplate{
			TenantName:  ns,
			Event:       models.EventTypeTagEventRecord,
			ChannelType: "*",
			Language:    "zh-Hans",
			Title:       "标签事件告警: {{.RuleName}}",
			Content:     "租户: {{.Tenant}}\n事件规则: {{.RuleName}}",
			Source:      models.TemplateSourceDefault,
		}).Error, ShouldBeNil)
		So(db.Create(&core.NotificationTemplate{
			TenantName:  ns,
			Event:       models.EventTypeTagEventRecord,
			ChannelType: "*",
			Language:    "en",
			Title:       "Tag Event Alert: {{.RuleName}}",
			Content:     "Tenant: {{.Tenant}}\nEvent rule: {{.RuleName}}",
			Source:      models.TemplateSourceDefault,
		}).Error, ShouldBeNil)

		Convey("默认列表返回全部默认模板行", func() {
			total, items := notificationTemplateListItems(r, map[string]any{"pageSize": 100})
			So(total, ShouldEqual, 2)
			So(items, ShouldHaveLength, 2)
			for _, item := range items {
				So(item.Source, ShouldEqual, models.TemplateSourceDefault)
				So(item.Event, ShouldEqual, models.EventTypeTagEventRecord)
			}
		})

		Convey("按事件过滤", func() {
			total, _ := notificationTemplateListItems(r, map[string]any{
				"pageSize": 100,
				"filterBy": map[string]any{
					"event": map[string]any{"action": "eq", "value": models.EventTypeTagEventRecord},
				},
			})
			So(total, ShouldEqual, 2)
		})

		Convey("按事件 + 来源过滤返回若干默认模板", func() {
			total, items := notificationTemplateListItems(r, map[string]any{
				"pageSize": 100,
				"filterBy": map[string]any{
					"event":  map[string]any{"action": "eq", "value": models.EventTypeTagEventRecord},
					"source": map[string]any{"action": "eq", "value": models.TemplateSourceDefault},
				},
			})
			So(total, ShouldEqual, 2)
			So(items, ShouldHaveLength, 2)
		})

		Convey("创建来源为 override 的模板后可按来源过滤", func() {
			w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/create", map[string]any{
				"event":       models.EventTypeTagEventRecord,
				"channelType": "*",
				"language":    "*",
				"title":       "覆盖标题 {{.RuleName}}",
				"content":     "覆盖正文",
			})
			So(w.Code, ShouldEqual, http.StatusOK)

			total, items := notificationTemplateListItems(r, map[string]any{
				"pageSize": 100,
				"filterBy": map[string]any{
					"source": map[string]any{"action": "eq", "value": models.TemplateSourceOverride},
				},
			})
			So(total, ShouldEqual, 1)
			So(items[0].Language.String(), ShouldEqual, "*")
			So(items[0].Source, ShouldEqual, models.TemplateSourceOverride)
		})
	})
}

// TestNotificationTemplateCreate 创建成功、重复 400 与非法事件/渠道 400。
func TestNotificationTemplateCreate(t *testing.T) {
	Convey("测试通知模板创建", t, func() {
		db := createNotificationTemplateTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		ns := middlewares.DefaultTenant
		r := setupNotificationTemplateTestRouter(db, ns)

		createBody := func() map[string]any {
			return map[string]any{
				"event":       models.EventTypeTagEventRecord,
				"channelType": "*",
				"language":    "en",
				"title":       "Tag Event Alert: {{.RuleName}}",
				"content":     "Override content",
				"description": "custom",
			}
		}

		Convey("创建成功且来源为 override", func() {
			w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/create", createBody())
			So(w.Code, ShouldEqual, http.StatusOK)
			var template core.NotificationTemplate
			So(db.Where("tenant_name = ? AND language = ?", ns, "en").First(&template).Error, ShouldBeNil)
			So(template.Event, ShouldEqual, models.EventTypeTagEventRecord)
			So(template.Title, ShouldContainSubstring, "Tag Event Alert")
			So(template.Source, ShouldEqual, models.TemplateSourceOverride)
		})

		Convey("重复组合（事件/渠道/语言）返回 400", func() {
			So(doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/create", createBody()).Code, ShouldEqual, http.StatusOK)
			w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/create", createBody())
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("未知事件返回 400 且不落库", func() {
			body := createBody()
			body["event"] = "no-such-event"
			w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/create", body)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var count int64
			So(db.Model(&core.NotificationTemplate{}).Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})

		Convey("不支持的渠道类型返回 400", func() {
			body := createBody()
			body["channelType"] = "no-such-channel"
			w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/create", body)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

// TestNotificationTemplateUpdate 更新生效且强制 override，不存在的模板返回 404。
func TestNotificationTemplateUpdate(t *testing.T) {
	Convey("测试通知模板更新", t, func() {
		db := createNotificationTemplateTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		ns := middlewares.DefaultTenant
		r := setupNotificationTemplateTestRouter(db, ns)
		// 手工创建一条默认模板行供更新测试
		So(db.Create(&core.NotificationTemplate{
			TenantName:  ns,
			Event:       models.EventTypeTagEventRecord,
			ChannelType: "*",
			Language:    "zh-Hans",
			Title:       "标签事件告警: {{.RuleName}}",
			Content:     "租户: {{.Tenant}}",
			Source:      models.TemplateSourceDefault,
		}).Error, ShouldBeNil)

		var defaultTmpl core.NotificationTemplate
		So(db.Where("tenant_name = ? AND language = ?", ns, "zh-Hans").First(&defaultTmpl).Error, ShouldBeNil)
		So(defaultTmpl.Source, ShouldEqual, models.TemplateSourceDefault)

		Convey("更新标题/正文/描述并强制 override", func() {
			w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/update", map[string]any{
				"id":          defaultTmpl.ID,
				"title":       "新标题 {{.RuleName}}",
				"content":     "新正文",
				"description": "updated",
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var updated core.NotificationTemplate
			So(db.First(&updated, defaultTmpl.ID).Error, ShouldBeNil)
			So(updated.Title, ShouldContainSubstring, "新标题")
			So(updated.Content, ShouldEqual, "新正文")
			So(updated.Description, ShouldEqual, "updated")
			So(updated.Source, ShouldEqual, models.TemplateSourceOverride)
		})

		Convey("不存在的模板返回 404", func() {
			w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/update", map[string]any{
				"id":      99999,
				"title":   "x",
				"content": "y",
			})
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})
	})
}

// TestNotificationTemplateRestoreDefault 恢复默认将事件模板重置为代码内置默认。
func TestNotificationTemplateRestoreDefault(t *testing.T) {
	Convey("测试通知模板恢复默认", t, func() {
		db := createNotificationTemplateTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		ns := middlewares.DefaultTenant
		r := setupNotificationTemplateTestRouter(db, ns)
		// 手工创建一条 override 模板行，验证恢复默认会将其删除
		So(db.Create(&core.NotificationTemplate{
			TenantName:  ns,
			Event:       models.EventTypeTagEventRecord,
			ChannelType: "*",
			Language:    "en",
			Title:       "CUSTOM TITLE {{.RuleName}}",
			Content:     "custom content",
			Source:      models.TemplateSourceOverride,
		}).Error, ShouldBeNil)

		w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/restore-default", map[string]any{
			"event":    models.EventTypeTagEventRecord,
			"language": "zh-Hans",
		})
		So(w.Code, ShouldEqual, http.StatusOK)

		// 恢复后该事件全部持久化模板行被删除，渲染回退到 i18n 默认（不再落库）
		var count int64
		So(db.Model(&core.NotificationTemplate{}).Where("tenant_name = ? AND event = ?",
			ns, models.EventTypeTagEventRecord).Count(&count).Error, ShouldBeNil)
		So(count, ShouldEqual, 0)

		// 无 override 残留
		var overrideCount int64
		So(db.Model(&core.NotificationTemplate{}).Where("tenant_name = ? AND event = ? AND source = ?",
			ns, models.EventTypeTagEventRecord, models.TemplateSourceOverride).Count(&overrideCount).Error, ShouldBeNil)
		So(overrideCount, ShouldEqual, 0)
	})
}

// TestNotificationTemplateRenderTest 渲染预览成功与失败路径。
func TestNotificationTemplateRenderTest(t *testing.T) {
	Convey("测试通知模板渲染预览", t, func() {
		db := createNotificationTemplateTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		ns := middlewares.DefaultTenant
		r := setupNotificationTemplateTestRouter(db, ns)

		Convey("成功路径：按默认语言渲染内置 i18n 默认模板", func() {
			w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/render-test", map[string]any{
				"event":  models.EventTypeTagEventRecord,
				"params": map[string]any{"RuleName": "告警规则", "Tenant": ns},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                                `json:"code"`
				Data *NotificationTemplateRenderTestOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data.ChannelType, ShouldEqual, message.ChannelType("*")) // 缺省渠道回退 "*"
			So(resp.Data.Language, ShouldNotBeEmpty)                         // 缺省语言回退平台默认
			So(resp.Data.Title, ShouldContainSubstring, "告警规则")
			So(resp.Data.Content, ShouldContainSubstring, "告警规则")
		})

		Convey("未知事件在绑定阶段被拒绝（400 + CodeBadBody）", func() {
			w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/render-test", map[string]any{
				"event": "no-such-event",
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
		})

		Convey("非法模板返回 400 + CodeNotificationSendFailed", func() {
			// 插入一条非法的 en 覆盖模板（无需先删默认行，默认模板不落库）
			So(db.Create(&core.NotificationTemplate{
				TenantName:  ns,
				Event:       models.EventTypeTagEventRecord,
				ChannelType: "*",
				Language:    "en",
				Title:       "bad {{template syntax", // 非法 Go 模板，渲染失败
				Content:     "content",
				Source:      models.TemplateSourceOverride,
			}).Error, ShouldBeNil)

			w := doNotificationTemplateRequest(r, http.MethodPost, "/notification/template/render-test", map[string]any{
				"event":       models.EventTypeTagEventRecord,
				"channelType": "*",
				"language":    "en",
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeNotificationSendFailed)
		})
	})
}
