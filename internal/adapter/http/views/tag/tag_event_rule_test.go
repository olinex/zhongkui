package tag

import (
	// 标准库
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	// 第三方
	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// tagEventRuleValidExpr 可通过 has(tags, ?) 命中的单标签合法表达式。
const tagEventRuleValidExpr = "admin-login"

// tagEventRuleInvalidExpr 语法非法的表达式（括号未闭合），用于创建/更新/dry-run 的拒绝场景。
const tagEventRuleInvalidExpr = "admin AND ("

// tagEventRuleWindow dry-run 检测使用的默认时间窗口。
const tagEventRuleWindow = 10 * time.Minute

// tagEventRuleSubdivideItem 标识细分 dry-run 用例使用的维度取值（与默认 item 区分，互不干扰）。
const tagEventRuleSubdivideItem = "i2"

// tagEventRuleInstanceItem 主体维度值不限用例的第二组维度取值，
// 与 tagEventRuleCondItem 同属默认维度但属于不同主体实例。
const tagEventRuleInstanceItem = "m3"

// tagEventRuleDryRunNow dry-run 测试的检测时间点（UTC），相对当前时刻向后偏移并分钟对齐。
// raw 库 tag_summings 表带 30 天 TTL，种子数据 minute 须落在当前时刻附近，
// 否则插入即被 TTL 清除导致任何条件都不命中；dry-run 请求显式携带该时间，保证窗口边界确定性。
var tagEventRuleDryRunNow = time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Minute)

// createTagEventRuleTestDB 返回共享 PostgreSQL 测试库（testdb.Core 迁移并清空全部业务表）。
func createTagEventRuleTestDB(t *testing.T) *database.DB {
	return testdb.Core(t)
}

// createTagEventRuleRawDB 返回共享 ClickHouse 测试库（testdb.Raw 迁移并清空全部业务表），
// 含 raw 迁移定义的 tag_summings 表，供 dry-run 接口的真实检测 SQL 执行。
func createTagEventRuleRawDB(t *testing.T) *database.DB {
	return testdb.Raw(t)
}

// registerTagEventRuleTestRoutes 注册标签事件规则管理路由（与 router.go 的注册保持一致），
// dry-run 需要 raw 库中间件注入 tag_summings 查询连接。
func registerTagEventRuleTestRoutes(r *gin.Engine, deps views.Deps) {
	admin := r.Group("/tag-event")
	{
		admin.POST("/tag-event-rule/list", views.Bind(deps, TagEventRuleListGet))
		admin.OPTIONS("/tag-event-rule/list", views.ListMetaGinHandler[*views.TagEventRuleListGetSearchIn, *TagEventRuleListOut]())
		admin.POST("/tag-event-rule/create", views.Bind(deps, TagEventRuleCreate))
		admin.POST("/tag-event-rule/:id/get", views.Bind(deps, TagEventRuleDetailGet))
		admin.POST("/tag-event-rule/:id/update", views.Bind(deps, TagEventRuleUpdate))
		admin.POST("/tag-event-rule/delete", views.Bind(deps, TagEventRuleBatchDelete))
		admin.POST("/tag-event-rule/enable", views.Bind(deps, TagEventRuleBatchSetEnabled(true)))
		admin.POST("/tag-event-rule/disable", views.Bind(deps, TagEventRuleBatchSetEnabled(false)))
		admin.POST("/tag-event-rule/validate", TagEventRuleValidate)
		admin.POST("/tag-event-rule/dry-run", views.Bind(deps, TagEventRuleDryRun))
		admin.POST("/tag-event-rule/:id/version/list", views.Bind(deps, TagEventRuleVersionList))
		admin.POST("/tag-event-rule/:id/version/:version/rollback", views.Bind(deps, TagEventRuleVersionRollback))
		admin.POST("/record/close", views.Bind(deps, TagEventRecordBatchClose))
		admin.POST("/record/:id/get", views.Bind(deps, TagEventRecordDetailGet))
		admin.POST("/record/hit/records", views.Bind(deps, TagEventRecordHitRecordsGet))
	}
}

// setupTagEventRuleTestRouter 创建测试路由引擎，注入 i18n、日志、数据库与固定 default 租户。
func setupTagEventRuleTestRouter(db, rawDB *database.DB) *gin.Engine {
	return setupTagEventRuleTestRouterWithTenant(db, rawDB, middlewares.DefaultTenant)
}

// setupTagEventRuleTestRouterWithTenant 创建测试路由引擎，注入指定租户，
// 用于验证多租户隔离。
func setupTagEventRuleTestRouterWithTenant(db, rawDB *database.DB, tenant string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	r.Use(middlewares.ZapLoggerMiddleware(newTagRuleTestLogger()))
	// 模拟生产环境 TenantResolveMiddleware：固定注入指定租户
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.TenantCtxName, tenant)
		c.Next()
	})
	// 核心库与 raw 库经注册期依赖注入，与生产装配一致
	registerTagEventRuleTestRoutes(r, views.Deps{Core: views.NewDBDeps(db), Raw: views.NewDBDeps(rawDB)})
	return r
}

// doTagEventRuleRequest 执行一次标签事件规则 HTTP 请求并返回响应记录器。
func doTagEventRuleRequest(r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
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

// tagEventRuleSubjectFields 构造规则主体的请求体片段：模型与维度取默认枚举值，
// item 为该维度下的具体取值，两个开关控制事件实例的标识细分轴。
func tagEventRuleSubjectFields(item string, clientID, userID bool) map[string]any {
	return map[string]any{
		"model":             tagEventRuleCondModel,
		"dimension":         tagEventRuleCondDimension,
		"item":              item,
		"subdivideClientID": clientID,
		"subdivideUserID":   userID,
	}
}

// tagEventRuleCreateBody 组装创建请求体：主体片段 + 规则头 + 条件集合。
func tagEventRuleCreateBody(name string, matchAll, enabled bool, subject map[string]any, conds []map[string]any) map[string]any {
	body := map[string]any{
		"name":        name,
		"description": "test rule",
		"matchAll":    matchAll,
		"enabled":     enabled,
		"conditions":  conds,
	}
	for key, value := range subject {
		body[key] = value
	}
	return body
}

// createTagEventRuleWithSubject 通过创建接口落库指定主体与条件的规则，返回规则 ID。
func createTagEventRuleWithSubject(t *testing.T, db *database.DB, r *gin.Engine, name string, matchAll, enabled bool, subject map[string]any, conds []map[string]any) uint {
	t.Helper()
	w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/create",
		tagEventRuleCreateBody(name, matchAll, enabled, subject, conds))
	So(w.Code, ShouldEqual, http.StatusOK)
	var rule tag.TagEventRule
	So(db.Where("name = ?", name).First(&rule).Error, ShouldBeNil)
	return rule.ID
}

// createTagEventRule 以默认主体（维度取值 i1、两个细分开关关闭）落库一条规则，返回规则 ID。
func createTagEventRule(t *testing.T, db *database.DB, r *gin.Engine, name string, matchAll, enabled bool, conds []map[string]any) uint {
	t.Helper()
	return createTagEventRuleWithSubject(t, db, r, name, matchAll, enabled,
		tagEventRuleSubjectFields(tagEventRuleCondItem, false, false), conds)
}

// tagEventRuleCondModel 规则主体的目标模型键：取静态注册的 h1 模型（属于枚举类 tagRuleModel）。
// tagEventRuleCondDimension 规则主体的标签维度；tagEventRuleCondItem 维度内的具体取值。
const (
	tagEventRuleCondModel     = models.TaggableModelKeyHttpTransport
	tagEventRuleCondDimension = models.DimensionFPTcpClientSig
	tagEventRuleCondItem      = "i1"
)

// tagEventRuleCondition 构造一条合法条件请求体（名称固定 cond-1，
// 窗口/阈值/启用状态固定；主体字段不属于条件）。
func tagEventRuleCondition(expr string) map[string]any {
	return tagEventRuleConditionNamed("cond-1", expr)
}

// tagEventRuleConditionNamed 构造指定名称的合法条件请求体。
func tagEventRuleConditionNamed(name, expr string) map[string]any {
	return map[string]any{
		"name":       name,
		"window":     tagEventRuleWindow,
		"threshold":  3,
		"expression": expr,
		"enabled":    true,
	}
}

// tagEventRuleIDPath 拼接标签事件规则路由路径。
func tagEventRuleIDPath(action string, id uint) string {
	return "/tag-event/tag-event-rule/" + strconv.FormatUint(uint64(id), 10) + action
}

// TestTagEventRuleCreateAndDetail 创建与详情查询全链路。
func TestTagEventRuleCreateAndDetail(t *testing.T) {
	Convey("测试标签事件规则创建与详情查询", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)

		Convey("合法规则创建成功且详情返回主体、嵌套条件与零版本统计", func() {
			ruleID := createTagEventRuleWithSubject(t, db, r, "rule-a", false, true,
				tagEventRuleSubjectFields(tagEventRuleCondItem, true, false), []map[string]any{
					tagEventRuleCondition(tagEventRuleValidExpr),
				})

			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/get", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                    `json:"code"`
				Data *TagEventRuleDetailOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data, ShouldNotBeNil)
			So(resp.Data.Name, ShouldEqual, "rule-a")
			// 主体由规则承载
			So(resp.Data.Model, ShouldEqual, tagEventRuleCondModel)
			So(resp.Data.Dimension, ShouldEqual, tagEventRuleCondDimension)
			So(resp.Data.Item, ShouldEqual, tagEventRuleCondItem)
			So(resp.Data.SubdivideClientID, ShouldBeTrue)
			So(resp.Data.SubdivideUserID, ShouldBeFalse)
			So(resp.Data.MatchAll, ShouldBeFalse)
			So(resp.Data.Enabled, ShouldBeTrue)
			So(resp.Data.Version, ShouldEqual, 0)
			So(resp.Data.VersionCount, ShouldEqual, 0)
			So(resp.Data.Conditions, ShouldHaveLength, 1)
			So(resp.Data.Conditions[0].Name, ShouldEqual, "cond-1")
			So(resp.Data.Conditions[0].Expression, ShouldEqual, tagEventRuleValidExpr)
			So(resp.Data.Conditions[0].Threshold, ShouldEqual, 3)
			So(resp.Data.Conditions[0].Window, ShouldEqual, tagEventRuleWindow)
			So(resp.Data.Conditions[0].Enabled, ShouldBeTrue)
			// 条件不再携带主体字段（JSON 契约层面不存在这些键）
			condJSON := w.Body.String()[strings.Index(w.Body.String(), `"conditions":`):]
			So(strings.Contains(condJSON, `"model"`), ShouldBeFalse)
			So(strings.Contains(condJSON, `"dimension"`), ShouldBeFalse)
			So(strings.Contains(condJSON, `"subdivideClientID"`), ShouldBeFalse)
		})

		Convey("条件名称必填由 binding 拦截，详情键带条件下标", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/create",
				tagEventRuleCreateBody("bad-cond-name", false, true,
					tagEventRuleSubjectFields(tagEventRuleCondItem, false, false), []map[string]any{{
						"name":       "",
						"window":     tagEventRuleWindow,
						"threshold":  1,
						"expression": tagEventRuleValidExpr,
						"enabled":    true,
					}}))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int               `json:"code"`
				Details map[string]string `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
			_, ok := resp.Details["Conditions[0].Name"]
			So(ok, ShouldBeTrue)
		})

		Convey("缺少主体必填字段被拒绝", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/create", map[string]any{
				"name":       "no-subject",
				"conditions": []map[string]any{tagEventRuleCondition(tagEventRuleValidExpr)},
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var count int64
			So(db.Model(&tag.TagEventRule{}).Where("name = ?", "no-subject").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})
	})
}

// TestTagEventRuleSubjectConflict 同租户同主体唯一：重复主体创建返回 1207，主体不同的规则可共存。
func TestTagEventRuleSubjectConflict(t *testing.T) {
	Convey("测试标签事件规则主体唯一性", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)

		Convey("完全相同的模型/维度/维度值/细分开关再次创建返回 1207 且不落库", func() {
			createTagEventRule(t, db, r, "subject-a", false, true, []map[string]any{
				tagEventRuleCondition(tagEventRuleValidExpr),
			})
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/create",
				tagEventRuleCreateBody("subject-a-dup", false, true,
					tagEventRuleSubjectFields(tagEventRuleCondItem, false, false), []map[string]any{
						tagEventRuleCondition(tagEventRuleValidExpr),
					}))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagEventRuleSubjectConflict)
			var count int64
			So(db.Model(&tag.TagEventRule{}).Where("name = ?", "subject-a-dup").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})

		Convey("维度值不同视为不同主体、可共存", func() {
			createTagEventRule(t, db, r, "subject-b1", false, true, []map[string]any{
				tagEventRuleCondition(tagEventRuleValidExpr),
			})
			createTagEventRuleWithSubject(t, db, r, "subject-b2", false, true,
				tagEventRuleSubjectFields("i2", false, false), []map[string]any{
					tagEventRuleCondition(tagEventRuleValidExpr),
				})
			var count int64
			So(db.Model(&tag.TagEventRule{}).Where("name IN ?", []string{"subject-b1", "subject-b2"}).Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 2)
		})

		Convey("细分开关不同视为不同主体、可共存", func() {
			createTagEventRule(t, db, r, "subject-c1", false, true, []map[string]any{
				tagEventRuleCondition(tagEventRuleValidExpr),
			})
			createTagEventRuleWithSubject(t, db, r, "subject-c2", false, true,
				tagEventRuleSubjectFields(tagEventRuleCondItem, false, true), []map[string]any{
					tagEventRuleCondition(tagEventRuleValidExpr),
				})
			var count int64
			So(db.Model(&tag.TagEventRule{}).Where("name IN ?", []string{"subject-c1", "subject-c2"}).Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 2)
		})
	})
}

// TestTagEventRuleConditionValidation 条件集合校验：单字段必填与范围由 binding 拦截（1002，
// 详情键带条件下标），跨条件重名与表达式可解析性由语义校验返回 1201；两类失败都不落库。
func TestTagEventRuleConditionValidation(t *testing.T) {
	Convey("测试条件集合校验", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)

		// createWith 用给定条件集合发起创建并返回响应，同时断言规则未落库
		createWith := func(name string, conds []map[string]any) *httptest.ResponseRecorder {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/create",
				tagEventRuleCreateBody(name, false, true,
					tagEventRuleSubjectFields(tagEventRuleCondItem, false, false), conds))
			var count int64
			So(db.Model(&tag.TagEventRule{}).Where("name = ?", name).Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
			return w
		}
		// detailsOf 解析 1201 的逐条件错误详情
		detailsOf := func(w *httptest.ResponseRecorder) []TagEventRuleValidationError {
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int                           `json:"code"`
				Details []TagEventRuleValidationError `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagEventRuleInvalid)
			return resp.Details
		}
		// bindingDetailsOf 解析 1002 的字段→消息映射（键形如 Conditions[0].Window）
		bindingDetailsOf := func(w *httptest.ResponseRecorder) map[string]string {
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int               `json:"code"`
				Details map[string]string `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
			return resp.Details
		}

		Convey("条件集合为空由 binding 拦截并指向 Conditions", func() {
			details := bindingDetailsOf(createWith("cond-empty", []map[string]any{}))
			_, ok := details["Conditions"]
			So(ok, ShouldBeTrue)
		})

		Convey("同一规则内条件名重复返回 1201 且下标指向重复项", func() {
			details := detailsOf(createWith("cond-dup", []map[string]any{
				tagEventRuleConditionNamed("dup", tagEventRuleValidExpr),
				tagEventRuleConditionNamed("dup", "risk"),
			}))
			So(details, ShouldHaveLength, 1)
			So(details[0].Index, ShouldEqual, 1)
		})

		Convey("窗口非正由 binding 拦截并指向具体条件", func() {
			details := bindingDetailsOf(createWith("cond-window-zero", []map[string]any{{
				"name": "cond-1", "window": 0, "threshold": 1,
				"expression": tagEventRuleValidExpr, "enabled": true,
			}}))
			_, ok := details["Conditions[0].Window"]
			So(ok, ShouldBeTrue)
		})

		Convey("阈值非正由 binding 拦截并指向具体条件", func() {
			details := bindingDetailsOf(createWith("cond-threshold-zero", []map[string]any{{
				"name": "cond-1", "window": tagEventRuleWindow, "threshold": 0,
				"expression": tagEventRuleValidExpr, "enabled": true,
			}}))
			_, ok := details["Conditions[0].Threshold"]
			So(ok, ShouldBeTrue)
		})
	})
}

// TestTagEventRuleConditionBoundsRejected 条件窗口/阈值超出上限由 binding 拦截。
func TestTagEventRuleConditionBoundsRejected(t *testing.T) {
	Convey("测试条件窗口与阈值上下限校验", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)

		Convey("窗口超过 7 天上限由 binding 拦截", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/create",
				tagEventRuleCreateBody("bad-window", false, true,
					tagEventRuleSubjectFields(tagEventRuleCondItem, false, false), []map[string]any{{
						"name":       "cond-1",
						"window":     (8 * 24 * time.Hour).Nanoseconds(),
						"threshold":  1,
						"expression": tagEventRuleValidExpr,
						"enabled":    true,
					}}))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int               `json:"code"`
				Details map[string]string `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
			_, ok := resp.Details["Conditions[0].Window"]
			So(ok, ShouldBeTrue)
		})

		Convey("阈值超过 1000000 上限由 binding 拦截", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/create",
				tagEventRuleCreateBody("bad-threshold", false, true,
					tagEventRuleSubjectFields(tagEventRuleCondItem, false, false), []map[string]any{{
						"name":       "cond-1",
						"window":     tagEventRuleWindow,
						"threshold":  1000001,
						"expression": tagEventRuleValidExpr,
						"enabled":    true,
					}}))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int               `json:"code"`
				Details map[string]string `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
			_, ok := resp.Details["Conditions[0].Threshold"]
			So(ok, ShouldBeTrue)
		})
	})
}

// TestTagEventRuleCreateInvalidExpressionRejected 非法表达式被拒绝落库。
func TestTagEventRuleCreateInvalidExpressionRejected(t *testing.T) {
	Convey("测试非法表达式的创建拒绝逻辑", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)

		Convey("表达式语法非法返回带下标与消息的错误详情且不落库", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/create",
				tagEventRuleCreateBody("bad-expr", false, true,
					tagEventRuleSubjectFields(tagEventRuleCondItem, false, false), []map[string]any{{
						"name":       "cond-1",
						"window":     tagEventRuleWindow,
						"threshold":  1,
						"expression": tagEventRuleInvalidExpr,
						"enabled":    true,
					}}))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int                           `json:"code"`
				Details []TagEventRuleValidationError `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagEventRuleInvalid)
			So(resp.Details, ShouldHaveLength, 1)
			So(resp.Details[0].Index, ShouldEqual, 0)
			So(resp.Details[0].Message, ShouldNotBeEmpty)

			var count int64
			So(db.Model(&tag.TagEventRule{}).Where("name = ?", "bad-expr").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})

		Convey("对照：合法表达式创建成功", func() {
			createTagEventRule(t, db, r, "good-expr", false, true, []map[string]any{
				tagEventRuleCondition(tagEventRuleValidExpr),
			})
			var count int64
			So(db.Model(&tag.TagEventRule{}).Where("name = ?", "good-expr").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 1)
		})
	})
}

// TestTagEventRuleUpdateAndVersion 更新生成版本快照且内容正确。
func TestTagEventRuleUpdateAndVersion(t *testing.T) {
	Convey("测试标签事件规则更新与版本快照", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)
		ruleID := createTagEventRule(t, db, r, "rule-up", false, true, []map[string]any{
			tagEventRuleCondition(tagEventRuleValidExpr),
		})

		w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/update", ruleID), map[string]any{
			"description": "updated description",
			"matchAll":    true,
			"enabled":     true,
			"conditions": []map[string]any{
				tagEventRuleConditionNamed("cond-1", "risk"),
				tagEventRuleConditionNamed("cond-2", "geo"),
			},
		})
		So(w.Code, ShouldEqual, http.StatusOK)

		Convey("更新前内容被快照为版本 1 且含旧条件", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/version/list", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data struct {
					Items []*TagEventRuleVersionOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Items, ShouldHaveLength, 1)
			So(resp.Data.Items[0].Version, ShouldEqual, 1)
			So(resp.Data.Items[0].Name, ShouldEqual, "rule-up")
			So(resp.Data.Items[0].MatchAll, ShouldBeFalse)
			So(resp.Data.Items[0].Conditions, ShouldHaveLength, 1)
			So(resp.Data.Items[0].Conditions[0].Name, ShouldEqual, "cond-1")
			So(resp.Data.Items[0].Conditions[0].Expression, ShouldEqual, tagEventRuleValidExpr)
		})

		Convey("版本快照 JSON 只含规则头与条件字段、不含主体", func() {
			var version tag.TagEventRuleVersion
			So(db.Where("rule_id = ? AND version = ?", ruleID, 1).First(&version).Error, ShouldBeNil)
			So(strings.Contains(version.Conditions, `"model"`), ShouldBeFalse)
			So(strings.Contains(version.Conditions, `"dimension"`), ShouldBeFalse)
			So(strings.Contains(version.Conditions, `"item"`), ShouldBeFalse)
			So(strings.Contains(version.Conditions, `"subdivideClientID"`), ShouldBeFalse)
			So(strings.Contains(version.Conditions, `"subdivideUserID"`), ShouldBeFalse)
			So(strings.Contains(version.Conditions, `"name"`), ShouldBeTrue)
			So(strings.Contains(version.Conditions, `"threshold"`), ShouldBeTrue)
		})

		Convey("详情返回最新版本号、版本数、主体与新条件集合", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/get", ruleID), nil)
			var resp struct {
				Data *TagEventRuleDetailOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Description, ShouldEqual, "updated description")
			So(resp.Data.MatchAll, ShouldBeTrue)
			So(resp.Data.Version, ShouldEqual, 1)
			So(resp.Data.VersionCount, ShouldEqual, 1)
			// 更新不改主体
			So(resp.Data.Model, ShouldEqual, tagEventRuleCondModel)
			So(resp.Data.Dimension, ShouldEqual, tagEventRuleCondDimension)
			So(resp.Data.Item, ShouldEqual, tagEventRuleCondItem)
			So(resp.Data.Conditions, ShouldHaveLength, 2)
			So(resp.Data.Conditions[0].Expression, ShouldEqual, "risk")
			So(resp.Data.Conditions[1].Expression, ShouldEqual, "geo")
		})

		Convey("非法表达式更新被拒绝且不产生版本", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/update", ruleID), map[string]any{
				"conditions": []map[string]any{{
					"name":       "cond-bad",
					"window":     tagEventRuleWindow,
					"threshold":  1,
					"expression": tagEventRuleInvalidExpr,
					"enabled":    true,
				}},
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagEventRuleInvalid)

			var count int64
			So(db.Model(&tag.TagEventRuleVersion{}).Where("rule_id = ?", ruleID).Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 1)
		})
	})
}

// TestTagEventRulePruneVersions 历史版本超过上限时裁剪最旧版本。
func TestTagEventRulePruneVersions(t *testing.T) {
	Convey("测试历史版本裁剪", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)
		ruleID := createTagEventRule(t, db, r, "rule-prune", false, true, []map[string]any{
			tagEventRuleCondition(tagEventRuleValidExpr),
		})

		// 连续更新 32 次，产生 32 个版本，应仅保留最新 30 个
		for i := 0; i < 32; i++ {
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/update", ruleID), map[string]any{
				"conditions": []map[string]any{tagEventRuleCondition("tag-" + strconv.Itoa(i))},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
		}

		var count int64
		So(db.Model(&tag.TagEventRuleVersion{}).Where("rule_id = ?", ruleID).Count(&count).Error, ShouldBeNil)
		So(count, ShouldEqual, tag.MaxTagEventRuleVersions)

		w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/version/list", ruleID), nil)
		var resp struct {
			Data struct {
				Items []*TagEventRuleVersionOut `json:"items"`
			} `json:"data"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Data.Items, ShouldHaveLength, tag.MaxTagEventRuleVersions)
		// 版本号倒序，保留的是最新 30 个（3..32），最早的 1、2 被裁剪
		So(resp.Data.Items[0].Version, ShouldEqual, 32)
		So(resp.Data.Items[len(resp.Data.Items)-1].Version, ShouldEqual, 3)
	})
}

// TestTagEventRuleRollback 回滚恢复目标版本内容，且回滚前内容成为新版本。
func TestTagEventRuleRollback(t *testing.T) {
	Convey("测试标签事件规则回滚", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)
		ruleID := createTagEventRule(t, db, r, "rule-rb", false, true, []map[string]any{
			tagEventRuleCondition(tagEventRuleValidExpr),
		})

		// 第一次更新：产生版本 1（快照创建时内容）
		w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/update", ruleID), map[string]any{
			"description": "v2-content",
			"matchAll":    false,
			"enabled":     true,
			"conditions":  []map[string]any{tagEventRuleCondition("risk")},
		})
		So(w.Code, ShouldEqual, http.StatusOK)
		// 第二次更新：产生版本 2（快照第一次更新后内容）
		w = doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/update", ruleID), map[string]any{
			"description": "v3-content",
			"matchAll":    false,
			"enabled":     true,
			"conditions":  []map[string]any{tagEventRuleCondition("geo")},
		})
		So(w.Code, ShouldEqual, http.StatusOK)

		Convey("回滚到版本 1 恢复规则头与条件且主体不变", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/version/1/rollback", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)

			// 规则头恢复为版本 1（创建时）内容
			var rule tag.TagEventRule
			So(db.First(&rule, ruleID).Error, ShouldBeNil)
			So(rule.Description, ShouldEqual, "test rule")
			So(rule.MatchAll, ShouldBeFalse)
			So(rule.Enabled, ShouldBeTrue)
			// 主体不可变：回滚不改主体字段
			So(rule.Model, ShouldEqual, tagEventRuleCondModel)
			So(rule.Dimension, ShouldEqual, tagEventRuleCondDimension)
			So(rule.Item, ShouldEqual, tagEventRuleCondItem)
			So(rule.SubdivideClientID, ShouldBeFalse)
			So(rule.SubdivideUserID, ShouldBeFalse)

			// 条件恢复为版本 1 内容
			var conds []*tag.TagEventCondition
			So(db.Where("tag_event_rule_id = ?", ruleID).Order("id ASC").Find(&conds).Error, ShouldBeNil)
			So(conds, ShouldHaveLength, 1)
			So(conds[0].Expression, ShouldEqual, tagEventRuleValidExpr)

			// 版本总数 3：v3（回滚前内容）、v2、v1
			var count int64
			So(db.Model(&tag.TagEventRuleVersion{}).Where("rule_id = ?", ruleID).Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 3)

			w = doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/version/list", ruleID), nil)
			var resp struct {
				Data struct {
					Items []*TagEventRuleVersionOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Items, ShouldHaveLength, 3)
			So(resp.Data.Items[0].Version, ShouldEqual, 3)
			So(resp.Data.Items[0].Description, ShouldEqual, "v3-content")
			So(resp.Data.Items[0].Conditions, ShouldHaveLength, 1)
			So(resp.Data.Items[0].Conditions[0].Expression, ShouldEqual, "geo")
			So(resp.Data.Items[1].Version, ShouldEqual, 2)
			So(resp.Data.Items[2].Version, ShouldEqual, 1)
		})

		Convey("目标版本不存在返回 404", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/version/99/rollback", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})
	})
}

// TestTagEventRuleDeleteCascade 删除规则时级联删除其全部条件与历史版本。
func TestTagEventRuleDeleteCascade(t *testing.T) {
	Convey("测试标签事件规则删除级联", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)
		ruleID := createTagEventRule(t, db, r, "rule-del", false, true, []map[string]any{
			tagEventRuleCondition(tagEventRuleValidExpr),
		})

		// 更新产生一条历史版本
		w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/update", ruleID), map[string]any{
			"conditions": []map[string]any{tagEventRuleCondition("risk")},
		})
		So(w.Code, ShouldEqual, http.StatusOK)

		w = doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/delete", map[string]any{"ids": []uint64{uint64(ruleID)}})
		So(w.Code, ShouldEqual, http.StatusOK)
		var resp struct {
			Code int                  `json:"code"`
			Data views.BatchResultOut `json:"data"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Code, ShouldEqual, http.StatusOK)
		So(resp.Data.Succeeded, ShouldEqual, 1)
		So(len(resp.Data.Failed), ShouldEqual, 0)

		var ruleCount, condCount, versionCount int64
		So(db.Model(&tag.TagEventRule{}).Where("id = ?", ruleID).Count(&ruleCount).Error, ShouldBeNil)
		So(db.Model(&tag.TagEventCondition{}).Where("tag_event_rule_id = ?", ruleID).Count(&condCount).Error, ShouldBeNil)
		So(db.Model(&tag.TagEventRuleVersion{}).Where("rule_id = ?", ruleID).Count(&versionCount).Error, ShouldBeNil)
		So(ruleCount, ShouldEqual, 0)
		So(condCount, ShouldEqual, 0)
		So(versionCount, ShouldEqual, 0)

		Convey("重复删除幂等成功", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/delete", map[string]any{"ids": []uint64{uint64(ruleID)}})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                  `json:"code"`
				Data views.BatchResultOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data.Succeeded, ShouldEqual, 1)
		})
	})
}

// TestTagEventRuleSetEnabled 启用/停用规则状态切换且幂等。
func TestTagEventRuleSetEnabled(t *testing.T) {
	Convey("测试标签事件规则启停", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)
		ruleID := createTagEventRule(t, db, r, "rule-io", false, true, []map[string]any{
			tagEventRuleCondition(tagEventRuleValidExpr),
		})

		w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/disable", map[string]any{"ids": []uint64{uint64(ruleID)}})
		So(w.Code, ShouldEqual, http.StatusOK)
		var resp struct {
			Code int                  `json:"code"`
			Data views.BatchResultOut `json:"data"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Data.Succeeded, ShouldEqual, 1)
		var rule tag.TagEventRule
		So(db.First(&rule, ruleID).Error, ShouldBeNil)
		So(rule.Enabled, ShouldBeFalse)

		// 重复停用幂等返回成功
		w = doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/disable", map[string]any{"ids": []uint64{uint64(ruleID)}})
		So(w.Code, ShouldEqual, http.StatusOK)

		w = doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/enable", map[string]any{"ids": []uint64{uint64(ruleID)}})
		So(w.Code, ShouldEqual, http.StatusOK)
		So(db.First(&rule, ruleID).Error, ShouldBeNil)
		So(rule.Enabled, ShouldBeTrue)

		// 重复启用幂等返回成功
		w = doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/enable", map[string]any{"ids": []uint64{uint64(ruleID)}})
		So(w.Code, ShouldEqual, http.StatusOK)
	})
}

// TestTagEventRuleList 列表查询与分页过滤。
func TestTagEventRuleList(t *testing.T) {
	Convey("测试标签事件规则列表查询", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)
		// 三条规则主体互不相同（维度 / 模型不同），既满足主体唯一约束，也便于验证主体筛选
		listSubjectA := tagEventRuleSubjectFields(tagEventRuleCondItem, false, false)
		listSubjectB := map[string]any{
			"model":             tagEventRuleCondModel,
			"dimension":         models.DimensionFPTcpServerSig,
			"item":              tagEventRuleCondItem,
			"subdivideClientID": false,
			"subdivideUserID":   false,
		}
		listSubjectC := map[string]any{
			"model":             models.TaggableModelKeyHttp2Transport,
			"dimension":         models.DimensionFPTcpServerSig,
			"item":              tagEventRuleCondItem,
			"subdivideClientID": false,
			"subdivideUserID":   false,
		}
		createTagEventRuleWithSubject(t, db, r, "rule-a", false, true, listSubjectA, []map[string]any{tagEventRuleCondition(tagEventRuleValidExpr)})
		createTagEventRuleWithSubject(t, db, r, "rule-b", true, false, listSubjectB, []map[string]any{tagEventRuleCondition("risk")})
		createTagEventRuleWithSubject(t, db, r, "rule-c", false, true, listSubjectC, []map[string]any{tagEventRuleCondition("geo")})

		Convey("按名称等值过滤", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/list", map[string]any{
				"filterBy": map[string]any{
					"name": map[string]any{"action": "eq", "value": "rule-a"},
				},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *struct {
					Total uint                   `json:"total"`
					Items []*TagEventRuleListOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Total, ShouldEqual, 1)
			So(resp.Data.Items, ShouldHaveLength, 1)
			So(resp.Data.Items[0].Name, ShouldEqual, "rule-a")
		})

		Convey("按启用状态等值过滤", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/list", map[string]any{
				"filterBy": map[string]any{
					"enabled": map[string]any{"action": "eq", "value": true},
				},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *struct {
					Total uint                   `json:"total"`
					Items []*TagEventRuleListOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Total, ShouldEqual, 2)
		})

		Convey("按匹配策略等值过滤", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/list", map[string]any{
				"filterBy": map[string]any{
					"matchAll": map[string]any{"action": "eq", "value": true},
				},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *struct {
					Total uint                   `json:"total"`
					Items []*TagEventRuleListOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Total, ShouldEqual, 1)
			So(resp.Data.Items[0].Name, ShouldEqual, "rule-b")
		})

		Convey("默认分页返回全量列表且 total 来自 items 嵌入的 BaseTotalOut", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/list", map[string]any{
				"pageSize": 10,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *struct {
					Total uint                   `json:"total"`
					Items []*TagEventRuleListOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Total, ShouldEqual, 3)
			So(resp.Data.Items, ShouldHaveLength, 3)
			// 列表项携带主体字段，便于前端展示主体列
			var ruleA *TagEventRuleListOut
			for _, item := range resp.Data.Items {
				if item.Name == "rule-a" {
					ruleA = item
				}
			}
			So(ruleA, ShouldNotBeNil)
			So(ruleA.Model, ShouldEqual, tagEventRuleCondModel)
			So(ruleA.Dimension, ShouldEqual, tagEventRuleCondDimension)
			So(ruleA.Item, ShouldEqual, tagEventRuleCondItem)
			So(ruleA.SubdivideClientID, ShouldBeFalse)
			So(ruleA.SubdivideUserID, ShouldBeFalse)
		})

		Convey("按模型等值过滤", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/list", map[string]any{
				"filterBy": map[string]any{
					"model": map[string]any{"action": "eq", "value": models.TaggableModelKeyHttp2Transport},
				},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *struct {
					Total uint                   `json:"total"`
					Items []*TagEventRuleListOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Total, ShouldEqual, 1)
			So(resp.Data.Items[0].Name, ShouldEqual, "rule-c")
		})

		Convey("按维度等值过滤", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/list", map[string]any{
				"filterBy": map[string]any{
					"dimension": map[string]any{"action": "eq", "value": models.DimensionFPTcpClientSig},
				},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *struct {
					Total uint                   `json:"total"`
					Items []*TagEventRuleListOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Total, ShouldEqual, 1)
			So(resp.Data.Items[0].Name, ShouldEqual, "rule-a")
		})

		Convey("列表选项接口返回过滤与列元数据", func() {
			w := doTagEventRuleRequest(r, http.MethodOptions, "/tag-event/tag-event-rule/list", nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *views.ListMeta `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(len(resp.Data.OrderBy), ShouldEqual, 2)
			So(len(resp.Data.FilterBy), ShouldBeGreaterThan, 0)
			So(len(resp.Data.Headers), ShouldBeGreaterThan, 0)
			// 模型 / 维度筛选已登记为可过滤字段
			filterNames := make(map[string]bool, len(resp.Data.FilterBy))
			for _, field := range resp.Data.FilterBy {
				filterNames[field.Name] = true
			}
			So(filterNames["model"], ShouldBeTrue)
			So(filterNames["dimension"], ShouldBeTrue)
		})
	})
}

// TestTagEventRuleValidate 表达式语法校验接口返回结构化结果。
func TestTagEventRuleValidate(t *testing.T) {
	Convey("测试标签事件规则表达式校验接口", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)

		Convey("合法表达式返回 valid=true 且 refined 不含多余空格", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/validate", map[string]any{
				"expression": "A AND B OR NOT C",
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagEventRuleValidateOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Valid, ShouldBeTrue)
			So(resp.Data.Refined, ShouldEqual, "A AND B OR NOT C")
			So(resp.Data.Refined, ShouldNotContainSubstring, "  ")
			So(resp.Data.Error, ShouldBeEmpty)
		})

		Convey("非法表达式返回 valid=false 且 error 非空", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/validate", map[string]any{
				"expression": tagEventRuleInvalidExpr,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagEventRuleValidateOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Valid, ShouldBeFalse)
			So(resp.Data.Error, ShouldNotBeEmpty)
		})
	})
}

// TestTagEventRuleDryRun dry-run 接口对候选规则在 tag_summings 上执行真实检测。
// raw 库预置数据与请求时间对齐（固定 UTC 时刻），窗口边界由 minute 文本比较保证确定性。
func TestTagEventRuleDryRun(t *testing.T) {
	Convey("测试标签事件规则 dry-run 接口", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)

		// 在 raw 库种入 tag_summings 检测数据：同一 (model, dimension, item) 在检测窗口
		// （now-10min 内）累计命中 5 次，达到阈值 3 触发事件。testdb.Raw 每次调用都会 TRUNCATE，
		// 故需在每个叶子外层体重新种入。两行的 ids 含重叠的 v2，用于验证 dry-run 响应的命中 IDs 去重聚合。
		v1 := serializer.MustHexUUIDv4FromString("11111111-2222-3333-4444-555555555555")
		v2 := serializer.MustHexUUIDv4FromString("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
		v3 := serializer.MustHexUUIDv4FromString("bbbbbbbb-cccc-dddd-eeee-ffffffffffff")
		seedSummingIdentity := func(minute time.Time, model models.TaggableModelKey, dimension models.Dimension, item, clientID, userID string, cnt uint, ids []serializer.HexUUID) {
			sum := &tag.TagSumming{
				Tenant:    middlewares.DefaultTenant,
				Minute:    minute,
				Model:     model,
				Dimension: dimension,
				Item:      item,
				// 标识列带非空 CHECK：按传入的标识落库（未细分场景统一写入匿名标识）
				ClientID: clientID,
				UserID:   userID,
				Cnt:      cnt,
				IDs:      ids,
			}
			sum.Tags = []string{tagEventRuleValidExpr}
			So(rawDB.Create(sum).Error, ShouldBeNil)
		}
		seedSumming := func(minute time.Time, model models.TaggableModelKey, dimension models.Dimension, item string, cnt uint, ids []serializer.HexUUID) {
			seedSummingIdentity(minute, model, dimension, item, network.IdentityAnonymous, network.IdentityAnonymous, cnt, ids)
		}
		seedSumming(tagEventRuleDryRunNow.Add(-5*time.Minute), tagEventRuleCondModel, tagEventRuleCondDimension, tagEventRuleCondItem, 3, serializer.HexUUIDs{v1, v2})
		seedSumming(tagEventRuleDryRunNow.Add(-2*time.Minute), tagEventRuleCondModel, tagEventRuleCondDimension, tagEventRuleCondItem, 2, serializer.HexUUIDs{v2, v3})
		// 主体维度值不限用例的种子：同一（模型, 维度）下另一个维度取值 m3 命中 4 次，
		// 与 i1 属于不同主体实例，用于验证「主体 item 为空时按实际维度值分实例」
		seedSumming(tagEventRuleDryRunNow.Add(-4*time.Minute), tagEventRuleCondModel, tagEventRuleCondDimension, tagEventRuleInstanceItem, 4, serializer.HexUUIDs{v1, v3})
		// 标识细分用例的种子：服务端指纹维度下同一 item 分属两个用户（client-a/user-a 命中 4 次，
		// client-b/user-b 命中 1 次），与上面的匿名种子维度不同，互不干扰。
		seedSummingIdentity(tagEventRuleDryRunNow.Add(-5*time.Minute), tagEventRuleCondModel, models.DimensionFPTcpServerSig, tagEventRuleSubdivideItem, "client-a", "user-a", 2, serializer.HexUUIDs{v1})
		seedSummingIdentity(tagEventRuleDryRunNow.Add(-2*time.Minute), tagEventRuleCondModel, models.DimensionFPTcpServerSig, tagEventRuleSubdivideItem, "client-a", "user-a", 2, serializer.HexUUIDs{v2})
		seedSummingIdentity(tagEventRuleDryRunNow.Add(-3*time.Minute), tagEventRuleCondModel, models.DimensionFPTcpServerSig, tagEventRuleSubdivideItem, "client-b", "user-b", 1, serializer.HexUUIDs{v3})

		// defaultSubject 标准用例的主体：模型与维度取默认枚举值、item 为 i1、两个细分开关关闭
		defaultSubject := tagEventRuleSubjectFields(tagEventRuleCondItem, false, false)
		// serverSigSubject 构造服务端指纹维度下的主体片段，item 与两个细分开关按用例指定
		serverSigSubject := func(item string, clientID, userID bool) map[string]any {
			return map[string]any{
				"model":             tagEventRuleCondModel,
				"dimension":         models.DimensionFPTcpServerSig,
				"item":              item,
				"subdivideClientID": clientID,
				"subdivideUserID":   userID,
			}
		}
		// dryRun 构造一次 dry-run 请求：主体片段 + 规则头 + 条件集合，overrides 可覆盖顶层字段
		dryRun := func(subject map[string]any, conds []map[string]any, overrides map[string]any) *httptest.ResponseRecorder {
			body := map[string]any{
				"name":       "dry-run-rule",
				"matchAll":   false,
				"enabled":    true,
				"time":       tagEventRuleDryRunNow.Format(time.RFC3339),
				"conditions": conds,
			}
			for key, value := range subject {
				body[key] = value
			}
			for key, value := range overrides {
				body[key] = value
			}
			return doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/dry-run", body)
		}

		Convey("窗口内累计命中阈值触发事件且 hits 含分组详情", func() {
			w := dryRun(defaultSubject, []map[string]any{{
				"name": "cond-1", "window": tagEventRuleWindow, "threshold": 3,
				"expression": tagEventRuleValidExpr, "enabled": true,
			}}, nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.RuleName, ShouldEqual, "dry-run-rule")
			So(resp.Data.DetectedAt.Equal(tagEventRuleDryRunNow), ShouldBeTrue)
			So(resp.Data.Events, ShouldHaveLength, 1)
			So(resp.Data.Events[0].Hits, ShouldHaveLength, 1)
			hit := resp.Data.Events[0].Hits[0]
			So(hit.ConditionName, ShouldEqual, "cond-1")
			So(hit.Model, ShouldEqual, tagEventRuleCondModel)
			So(hit.Dimension, ShouldEqual, tagEventRuleCondDimension)
			So(hit.Item, ShouldEqual, tagEventRuleCondItem)
			So(hit.Count, ShouldEqual, uint64(5))
			So(hit.Count > uint64(hit.Threshold), ShouldBeTrue)
			// 命中 IDs 去重聚合：{v1,v2} + {v2,v3} -> {v1,v2,v3}，ClickHouse 不保证数组顺序，按集合断言
			So(hit.IDs, ShouldHaveLength, 3)
			hitIDs := make([]string, 0, len(hit.IDs))
			for _, id := range hit.IDs {
				hitIDs = append(hitIDs, id.String())
			}
			sort.Strings(hitIDs)
			So(hitIDs, ShouldResemble, []string{v1.String(), v2.String(), v3.String()})
		})

		Convey("多条件命中同一实例聚合为一条事件且命中明细逐条列出", func() {
			w := dryRun(serverSigSubject("", false, true), []map[string]any{
				tagEventRuleConditionNamed("cond-1", tagEventRuleValidExpr),
				tagEventRuleConditionNamed("cond-2", tagEventRuleValidExpr),
			}, nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			// 仅 user-a 实例越过阈值：两个条件命中汇总为一条事件
			So(resp.Data.Events, ShouldHaveLength, 1)
			So(resp.Data.Events[0].Hits, ShouldHaveLength, 2)
			for _, hit := range resp.Data.Events[0].Hits {
				So(hit.Item, ShouldEqual, tagEventRuleSubdivideItem)
				So(hit.UserID, ShouldEqual, "user-a")
				So(hit.Count, ShouldEqual, uint64(4))
			}
			So(resp.Data.Events[0].Hits[0].ConditionName, ShouldEqual, "cond-1")
			So(resp.Data.Events[0].Hits[1].ConditionName, ShouldEqual, "cond-2")
		})

		Convey("主体 item 为空时按实际维度值分实例且互不合并", func() {
			w := dryRun(tagEventRuleSubjectFields("", false, false), []map[string]any{{
				"name": "cond-1", "window": tagEventRuleWindow, "threshold": 3,
				"expression": tagEventRuleValidExpr, "enabled": true,
			}}, nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			// i1（5 次）与 m3（4 次）是两个主体实例，各自生成一条事件
			So(resp.Data.Events, ShouldHaveLength, 2)
			counts := make(map[string]uint64, 2)
			for _, event := range resp.Data.Events {
				So(event.Hits, ShouldHaveLength, 1)
				counts[event.Hits[0].Item] = event.Hits[0].Count
			}
			So(counts[tagEventRuleCondItem], ShouldEqual, uint64(5))
			So(counts[tagEventRuleInstanceItem], ShouldEqual, uint64(4))
		})

		Convey("未开启细分时按（维度, item）聚合，命中明细不带标识", func() {
			w := dryRun(serverSigSubject(tagEventRuleSubdivideItem, false, false), []map[string]any{{
				"name": "cond-sub-0", "window": tagEventRuleWindow, "threshold": 3,
				"expression": tagEventRuleValidExpr, "enabled": true,
			}}, nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			// 两个用户合计命中 5 次，未细分时收敛为一个分组
			So(resp.Data.Events, ShouldHaveLength, 1)
			So(resp.Data.Events[0].Hits, ShouldHaveLength, 1)
			hit := resp.Data.Events[0].Hits[0]
			So(hit.Count, ShouldEqual, uint64(5))
			// 未细分的轴落为匿名标识，命中明细标识列恒非空
			So(hit.ClientID, ShouldEqual, network.IdentityAnonymous)
			So(hit.UserID, ShouldEqual, network.IdentityAnonymous)
		})

		Convey("开启用户标识细分后按标识分组且命中明细透传 userId", func() {
			w := dryRun(serverSigSubject(tagEventRuleSubdivideItem, false, true), []map[string]any{
				tagEventRuleCondition(tagEventRuleValidExpr),
			}, nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			// 仅 user-a 的 4 次命中越过阈值 3，user-b 的 1 次命中不触发
			So(resp.Data.Events, ShouldHaveLength, 1)
			So(resp.Data.Events[0].Hits, ShouldHaveLength, 1)
			hit := resp.Data.Events[0].Hits[0]
			So(hit.Count, ShouldEqual, uint64(4))
			So(hit.UserID, ShouldEqual, "user-a")
			// 未开启客户端标识细分的轴落为匿名标识，标识列恒非空
			So(hit.ClientID, ShouldEqual, network.IdentityAnonymous)
		})

		Convey("同时开启两个细分开关时命中明细同时透传两个标识", func() {
			w := dryRun(serverSigSubject(tagEventRuleSubdivideItem, true, true), []map[string]any{
				tagEventRuleCondition(tagEventRuleValidExpr),
			}, nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Events, ShouldHaveLength, 1)
			So(resp.Data.Events[0].Hits, ShouldHaveLength, 1)
			hit := resp.Data.Events[0].Hits[0]
			So(hit.Count, ShouldEqual, uint64(4))
			So(hit.ClientID, ShouldEqual, "client-a")
			So(hit.UserID, ShouldEqual, "user-a")
		})

		Convey("matchAll=false 时任一条件命中即触发", func() {
			w := dryRun(defaultSubject, []map[string]any{
				tagEventRuleConditionNamed("cond-1", tagEventRuleValidExpr),
				{
					"name": "cond-2", "window": tagEventRuleWindow, "threshold": 100,
					"expression": tagEventRuleValidExpr, "enabled": true,
				},
			}, nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			// 仅命中条件 cond-1 产出事件
			So(resp.Data.Events, ShouldHaveLength, 1)
			So(resp.Data.Events[0].Hits, ShouldHaveLength, 1)
			So(resp.Data.Events[0].Hits[0].ConditionName, ShouldEqual, "cond-1")
		})

		Convey("matchAll=true 且部分条件未命中时不触发", func() {
			w := dryRun(defaultSubject, []map[string]any{
				tagEventRuleConditionNamed("cond-1", tagEventRuleValidExpr),
				{
					"name": "cond-2", "window": tagEventRuleWindow, "threshold": 100,
					"expression": tagEventRuleValidExpr, "enabled": true,
				},
			}, map[string]any{"matchAll": true})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Events, ShouldBeEmpty)
		})

		Convey("阈值高于累计命中数时不触发", func() {
			w := dryRun(defaultSubject, []map[string]any{{
				"name": "cond-3", "window": tagEventRuleWindow, "threshold": 100,
				"expression": tagEventRuleValidExpr, "enabled": true,
			}}, nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Events, ShouldBeEmpty)
		})

		Convey("主体 model 与预置数据不匹配时不触发", func() {
			w := dryRun(map[string]any{
				"model":             models.TaggableModelKeyHttp2Transport,
				"dimension":         tagEventRuleCondDimension,
				"item":              tagEventRuleCondItem,
				"subdivideClientID": false,
				"subdivideUserID":   false,
			}, []map[string]any{{
				"name": "cond-9", "window": tagEventRuleWindow, "threshold": 1,
				"expression": tagEventRuleValidExpr, "enabled": true,
			}}, nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Events, ShouldBeEmpty)
		})

		Convey("携带非法表达式返回 400 与业务错误码", func() {
			w := dryRun(defaultSubject, []map[string]any{{
				"name": "cond-bad", "window": tagEventRuleWindow, "threshold": 1,
				"expression": tagEventRuleInvalidExpr, "enabled": true,
			}}, nil)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int                           `json:"code"`
				Details []TagEventRuleValidationError `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagEventRuleInvalid)
			So(resp.Details, ShouldHaveLength, 1)
			So(resp.Details[0].Index, ShouldEqual, 0)
		})

		Convey("规则停用时直接返回空事件列表", func() {
			w := dryRun(defaultSubject, []map[string]any{{
				"name": "cond-1", "window": tagEventRuleWindow, "threshold": 3,
				"expression": tagEventRuleValidExpr, "enabled": true,
			}}, map[string]any{"enabled": false})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Events, ShouldBeEmpty)
		})
	})
}

// TestTagEventRuleTenantIsolation 规则按租户隔离，跨租户访问视为不存在。
func TestTagEventRuleTenantIsolation(t *testing.T) {
	Convey("测试标签事件规则租户隔离", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)
		ruleID := createTagEventRule(t, db, r, "ns-rule", false, true, []map[string]any{
			tagEventRuleCondition(tagEventRuleValidExpr),
		})

		// 使用其他租户的 router 访问 default 租户内的规则，均应视为不存在
		rOther := setupTagEventRuleTestRouterWithTenant(db, rawDB, "other-ns")

		Convey("详情查询跨租户返回 404", func() {
			w := doTagEventRuleRequest(rOther, http.MethodPost, tagEventRuleIDPath("/get", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})

		Convey("更新跨租户返回 404", func() {
			w := doTagEventRuleRequest(rOther, http.MethodPost, tagEventRuleIDPath("/update", ruleID), map[string]any{
				"conditions": []map[string]any{tagEventRuleCondition("risk")},
			})
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})

		Convey("版本列表跨租户返回 404", func() {
			w := doTagEventRuleRequest(rOther, http.MethodPost, tagEventRuleIDPath("/version/list", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})

		Convey("本租户内访问仍正常", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/get", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
		})
	})
}

// TestTagEventRuleSuppressWindowLifecycle 验证 suppressWindow 在创建/详情/更新/版本快照/回滚全链路保持一致。
func TestTagEventRuleSuppressWindowLifecycle(t *testing.T) {
	Convey("测试 suppressWindow 全链路一致性", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)

		Convey("创建时传 30m，详情返回 30m", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/create", map[string]any{
				"model":             tagEventRuleCondModel,
				"dimension":         tagEventRuleCondDimension,
				"item":              tagEventRuleCondItem,
				"subdivideClientID": false,
				"subdivideUserID":   false,
				"name":              "rule-sup-create",
				"description":       "test rule",
				"matchAll":          false,
				"enabled":           true,
				"suppressWindow":    (30 * time.Minute).Nanoseconds(),
				"conditions":        []map[string]any{tagEventRuleCondition(tagEventRuleValidExpr)},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var rule tag.TagEventRule
			So(db.Where("name = ?", "rule-sup-create").First(&rule).Error, ShouldBeNil)
			So(rule.SuppressWindow, ShouldEqual, serializer.DurationNS(30*time.Minute))

			w = doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/get", rule.ID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDetailOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.SuppressWindow, ShouldEqual, serializer.DurationNS(30*time.Minute))
		})

		Convey("更新 suppressWindow 为新值，详情返回新值", func() {
			ruleID := createTagEventRule(t, db, r, "rule-sup-update", false, true, []map[string]any{
				tagEventRuleCondition(tagEventRuleValidExpr),
			})
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/update", ruleID), map[string]any{
				"description":    "updated",
				"matchAll":       true,
				"enabled":        true,
				"suppressWindow": (90 * time.Minute).Nanoseconds(),
				"conditions":     []map[string]any{tagEventRuleCondition(tagEventRuleValidExpr)},
			})
			So(w.Code, ShouldEqual, http.StatusOK)

			var rule tag.TagEventRule
			So(db.First(&rule, ruleID).Error, ShouldBeNil)
			So(rule.SuppressWindow, ShouldEqual, serializer.DurationNS(90*time.Minute))

			w = doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/get", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDetailOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.SuppressWindow, ShouldEqual, serializer.DurationNS(90*time.Minute))
		})

		Convey("版本快照与回滚保持 suppressWindow 一致", func() {
			// 创建时 suppressWindow = 30m
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/tag-event-rule/create", map[string]any{
				"model":             tagEventRuleCondModel,
				"dimension":         tagEventRuleCondDimension,
				"item":              tagEventRuleCondItem,
				"subdivideClientID": false,
				"subdivideUserID":   false,
				"name":              "rule-sup-version",
				"description":       "test rule",
				"matchAll":          false,
				"enabled":           true,
				"suppressWindow":    (30 * time.Minute).Nanoseconds(),
				"conditions":        []map[string]any{tagEventRuleCondition(tagEventRuleValidExpr)},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var rule tag.TagEventRule
			So(db.Where("name = ?", "rule-sup-version").First(&rule).Error, ShouldBeNil)

			// 更新 suppressWindow = 90m，产生版本 1（快照创建时 30m）
			w = doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/update", rule.ID), map[string]any{
				"description":    "updated",
				"matchAll":       false,
				"enabled":        true,
				"suppressWindow": (90 * time.Minute).Nanoseconds(),
				"conditions":     []map[string]any{tagEventRuleCondition(tagEventRuleValidExpr)},
			})
			So(w.Code, ShouldEqual, http.StatusOK)

			// 版本 1 快照保持创建时 30m
			w = doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/version/list", rule.ID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data struct {
					Items []*TagEventRuleVersionOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Items, ShouldHaveLength, 1)
			So(resp.Data.Items[0].Version, ShouldEqual, 1)
			So(resp.Data.Items[0].SuppressWindow, ShouldEqual, serializer.DurationNS(30*time.Minute))

			// 回滚到版本 1，suppressWindow 恢复为 30m
			w = doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/version/1/rollback", rule.ID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			So(db.First(&rule, rule.ID).Error, ShouldBeNil)
			So(rule.SuppressWindow, ShouldEqual, serializer.DurationNS(30*time.Minute))
		})
	})
}

// TestTagEventRuleSubjectImmutable 验证主体不可变：创建后详情/更新/版本快照/回滚都不改变主体，
// 更新入参即使携带主体字段也不生效。
func TestTagEventRuleSubjectImmutable(t *testing.T) {
	Convey("测试规则主体不可变", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)
		// 创建时开启「按客户端标识细分」，关闭「按用户标识细分」
		ruleID := createTagEventRuleWithSubject(t, db, r, "rule-subject", false, true,
			tagEventRuleSubjectFields(tagEventRuleCondItem, true, false), []map[string]any{
				tagEventRuleCondition(tagEventRuleValidExpr),
			})
		// loadRule 读取规则当前内容
		loadRule := func() tag.TagEventRule {
			var rule tag.TagEventRule
			So(db.First(&rule, ruleID).Error, ShouldBeNil)
			return rule
		}

		Convey("创建后详情返回主体取值", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/get", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagEventRuleDetailOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Model, ShouldEqual, tagEventRuleCondModel)
			So(resp.Data.Dimension, ShouldEqual, tagEventRuleCondDimension)
			So(resp.Data.Item, ShouldEqual, tagEventRuleCondItem)
			So(resp.Data.SubdivideClientID, ShouldBeTrue)
			So(resp.Data.SubdivideUserID, ShouldBeFalse)
			So(resp.Data.Conditions, ShouldHaveLength, 1)
		})

		Convey("更新携带主体字段（未在契约中）不改变主体，版本快照亦不含主体", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/update", ruleID), map[string]any{
				"description":       "updated",
				"matchAll":          false,
				"enabled":           true,
				"model":             models.TaggableModelKeyHttp2Transport,
				"dimension":         models.DimensionFPTcpServerSig,
				"item":              "hijack",
				"subdivideClientID": false,
				"subdivideUserID":   true,
				"conditions":        []map[string]any{tagEventRuleCondition("risk")},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			rule := loadRule()
			So(rule.Model, ShouldEqual, tagEventRuleCondModel)
			So(rule.Dimension, ShouldEqual, tagEventRuleCondDimension)
			So(rule.Item, ShouldEqual, tagEventRuleCondItem)
			So(rule.SubdivideClientID, ShouldBeTrue)
			So(rule.SubdivideUserID, ShouldBeFalse)

			// 版本 1 快照只含规则头与条件字段，不含主体
			var version tag.TagEventRuleVersion
			So(db.Where("rule_id = ? AND version = ?", ruleID, 1).First(&version).Error, ShouldBeNil)
			So(strings.Contains(version.Conditions, `"subdivideClientID"`), ShouldBeFalse)

			// 回滚到版本 1 后主体仍保持创建时取值
			w = doTagEventRuleRequest(r, http.MethodPost, tagEventRuleIDPath("/version/1/rollback", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			rule = loadRule()
			So(rule.Model, ShouldEqual, tagEventRuleCondModel)
			So(rule.Dimension, ShouldEqual, tagEventRuleCondDimension)
			So(rule.Item, ShouldEqual, tagEventRuleCondItem)
			So(rule.SubdivideClientID, ShouldBeTrue)
			So(rule.SubdivideUserID, ShouldBeFalse)
			var conds []*tag.TagEventCondition
			So(db.Where("tag_event_rule_id = ?", ruleID).Order("id ASC").Find(&conds).Error, ShouldBeNil)
			So(conds, ShouldHaveLength, 1)
			So(conds[0].Expression, ShouldEqual, tagEventRuleValidExpr)
		})
	})
}

// insertTagEventRecordRow 直接落库一条标签事件（CreatedAt 由 GORM 自动填充），返回其 ID。
// ruleID 必须是当前事务内真实存在的标签事件规则（tag_event_records 对 rule_id 有级联外键约束）。
func insertTagEventRecordRow(db *database.DB, ruleID uint, tenant string, status models.AlertStatus) uint {
	ev := &tag.TagEventRecord{TenantName: tenant, RuleID: ruleID, RuleName: "rule", DedupKey: tenant + ":" + string(status), Status: status}
	So(db.Create(ev).Error, ShouldBeNil)
	return ev.ID
}

// tagEventRecordStatus 查询标签事件当前状态。
func tagEventRecordStatus(db *database.DB, id uint) models.AlertStatus {
	var status string
	So(db.Model(&tag.TagEventRecord{}).Where("id = ?", id).Pluck("status", &status).Error, ShouldBeNil)
	return models.AlertStatus(status)
}

// TestTagEventRecordBatchClose 验证标签事件批量关闭：批量关闭、幂等跳过与租户隔离。
func TestTagEventRecordBatchClose(t *testing.T) {
	Convey("测试标签事件批量关闭", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)
		// tag_event_records 表由共享测试库的 core 迁移提供（testdb.Core），无需手动建表
		// 事件记录对 rule_id 有级联外键约束，故先创建一条真实规则作为父行；
		// 租户 FK 要求 other-ns 租户真实存在，一并种入。
		ruleID := createTagEventRule(t, db, r, "record-rule", false, true, []map[string]any{tagEventRuleCondition(tagEventRuleValidExpr)})
		So(db.Create(&core.Tenant{Name: "other-ns"}).Error, ShouldBeNil)
		// 预置：当前租户 alerting 1 条、closed 1 条；其他租户 alerting 1 条
		alertID := insertTagEventRecordRow(db, ruleID, middlewares.DefaultTenant, models.EventStatusAlerting)
		closedID := insertTagEventRecordRow(db, ruleID, middlewares.DefaultTenant, models.EventStatusClosed)
		otherID := insertTagEventRecordRow(db, ruleID, "other-ns", models.EventStatusAlerting)

		Convey("批量关闭：alerting 事件被置为 closed 且返回成功汇总", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/record/close", map[string]any{"ids": []uint64{uint64(alertID)}})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                  `json:"code"`
				Data views.BatchResultOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data.Succeeded, ShouldEqual, 1)
			So(resp.Data.Failed, ShouldHaveLength, 0)
			So(tagEventRecordStatus(db, alertID), ShouldEqual, models.EventStatusClosed)
		})

		Convey("幂等跳过：已关闭与不存在的 ID 均返回成功", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/record/close", map[string]any{"ids": []uint64{uint64(closedID), 99999}})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                  `json:"code"`
				Data views.BatchResultOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data.Succeeded, ShouldEqual, 2)
			So(tagEventRecordStatus(db, closedID), ShouldEqual, models.EventStatusClosed)
		})

		Convey("租户隔离：其他租户的事件不被关闭", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/record/close", map[string]any{"ids": []uint64{uint64(otherID)}})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                  `json:"code"`
				Data views.BatchResultOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data.Succeeded, ShouldEqual, 1)
			So(tagEventRecordStatus(db, otherID), ShouldEqual, models.EventStatusAlerting)
		})
	})
}
