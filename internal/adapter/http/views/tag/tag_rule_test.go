package tag

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/gin-gonic/gin"
	en2 "github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/pelletier/go-toml/v2"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/zap"
	"golang.org/x/text/language"
	"gorm.io/datatypes"

	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/sqlitevtab/vtab"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// tagRuleTargetModel 引擎识别测试用的目标模型，其字段经 BuildInput 序列化为输入文档。
// ID 字段为共享类型锚点 serializer.HexUUID，满足注册表的 ID 约束。
type tagRuleTargetModel struct {
	ID     serializer.HexUUID `json:"id"`
	Tenant string             `json:"tenant"`
	Method string             `json:"method"`
	Path   string             `json:"path"`
}

// tagRuleValidRego 通过语法与契约校验的合法 Rego 规则源码。
const tagRuleValidRego = `package zki

tags contains "admin-login" if {
	input.method == "POST"
}`

// tagRuleClientIdentityRego 通过身份契约校验的合法 Rego 规则源码（kind=client_identity）。
// 身份契约产出 identity 值，允许引用动态字段（标签规则不允许动态标签值）。
const tagRuleClientIdentityRego = `package zki

identity := input.user_agent if {
	input.user_agent != ""
}`

// tagRuleModel 目标模型类型键，作为规则创建的 model 入参。
var tagRuleModel = func() models.TaggableModelKey {
	t, err := utils.TypeKey(&tagRuleTargetModel{})
	if err != nil {
		panic("failed to compute tag rule target model: " + err.Error())
	}
	return models.TaggableModelKey(t)
}()

// httpTransportTypeKey *network.HttpTransport 的类型键，作为模型选项/元信息/样例接口的入参。
var httpTransportTypeKey = func() models.TaggableModelKey {
	t, err := utils.TypeKey(&network.HttpTransport{})
	if err != nil {
		panic("failed to compute http transport type key: " + err.Error())
	}
	return models.TaggableModelKey(t)
}()

// init 将测试用目标模型注册进引擎注册表，使写路径的模型注册校验（未注册即拒绝）放行。
// 注册表为包级全局状态且重复注册会 panic，故仅在此 init 注册一次。
func init() {
	tagengine.Register(tagengine.Target{Type: &tagRuleTargetModel{}})
}

// newTagRuleTestLogger 创建测试用日志记录器。
func newTagRuleTestLogger() *logging.Logger {
	config := zap.NewProductionConfig()
	config.OutputPaths = []string{}
	zapLogger, _ := config.Build()
	return &logging.Logger{SugaredLogger: zapLogger.Sugar()}
}

// createTagRuleTestDB 返回共享 PostgreSQL 测试库（testdb.Core 迁移并清空全部业务表）。
func createTagRuleTestDB(t *testing.T) *database.DB {
	return testdb.Core(t)
}

// newTagTestLocalizer 返回测试专用的 go-i18n Localizer，
// 内置本包测试所需的最小错误消息键，供 handlers 的错误渲染使用。
func newTagTestLocalizer() *i18n.Localizer {
	bundle := i18n.NewBundle(language.English)
	bundle.RegisterUnmarshalFunc("toml", toml.Unmarshal)
	bundle.MustParseMessageFileBytes([]byte(`
code.200 = "ok"
code.404 = "not found"
code.1000 = "unknown error"
code.1001 = "user not exist"
code.1002 = "bad body"
code.1003 = "bad query"
code.1004 = "bad url param"
code.1005 = "bad jwt token"
code.1006 = "timeout jwt token"
code.1007 = "authorize blank full path"
code.1008 = "authorize failed"
code.1009 = "tenant not exist"
code.1010 = "cannot delete cause relate record"
code.1100 = "username or password check failed"
code.1101 = "old password check failed"
code.1102 = "username or password check failed"
code.1103 = "username or email already exist"
code.1200 = "too many access key"
code.1201 = "tag event rule invalid"
code.1202 = "tag rule runtime invalid"
code.1203 = "tag rule target model not registered"
code.1400 = "frontend config conflict"
code.1401 = "frontend config sync disabled"
code.1204 = "tag rule sample input invalid"
code.1205 = "tag rule reveal field not authorized"
code.1206 = "identity rule of the same kind already exists"
code.1207 = "tag event rule subject already exists"
code.1402 = "notification send failed"
code.1403 = "scheduler task config invalid"
code.1104 = "password reset unavailable"
code.1105 = "password reset token invalid"
error.emptyUrlParam = "empty url param: %s"
error.badUrlParam = "bad url param: %s"
error.schedulerScheduleConflict = "cronSpec and interval are mutually exclusive, set only one"
error.schedulerScheduleEmpty = "either cronSpec or interval must be set"
error.tagRuleRevealForbidden = "The rule reads sensitive field %s via crypto.reveal but you have no plaintext permission"
error.tagRuleKindConflict = "An identity rule of this kind already exists for this model in the current tenant"
tagrule.rego-invalid = "Rego rule violates the tag rule contract: it must be package zki with a tags rule"
tagrule.identity-rego-invalid = "Rego rule violates the identity rule contract: it must be package zki with an identity rule"
tagrule.tag-not-literal = "Tag values must be string literals"
tagrule.lint-field-not-exist = "Field %s does not exist in the input document of this model, please check the spelling"
tagrule.lint-field-hint = "Please choose a valid field from the input field panel or the completion list"
["input.zhongkuisec.com/zhongkui/internal/models/network.HttpTransport.method"]
other = "HTTP request method"
["input.zhongkuisec.com/zhongkui/internal/models/network.HttpTransport.client_ip"]
other = "Client IP address"
["input.zhongkuisec.com/zhongkui/internal/models/network.HttpTransport.tags"]
other = "Risk tag combination"
["input.zhongkuisec.com/zhongkui/internal/models/network.HttpTransport.fpTcpClientSig"]
other = "Client TCP signature"
["input.zhongkuisec.com/zhongkui/internal/models/network.HttpTransport.fpTcpServerSig"]
other = "Server TCP signature"
`), "en.toml")
	return i18n.NewLocalizer(bundle, "en")
}

// newTagTestTranslator 返回测试专用的 universal-translator。
func newTagTestTranslator() ut.Translator {
	uni := ut.New(en2.New())
	trans, _ := uni.GetTranslator("en")
	return trans
}

// setupI18nMiddleware 返回一个注入 Localizer 和 Translator 的 Gin 中间件。
func setupI18nMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Set(response.LocalizerCtxName, newTagTestLocalizer())
		c.Set(response.TranslatorCtxName, newTagTestTranslator())
		c.Next()
	}
}

// registerTagRuleTestRoutes 注册标签规则管理路由（与 router.go 的注册保持一致）。
// 静态依赖（核心库 / sqlite vtable 池 / 标签引擎）经 views.Bind 在注册期注入，
// 与生产装配一致；测试未注入配置变更总线（Deps.HotSync 为 nil），写路径的变更发布
// 直接跳过，用于验证缺少总线不阻断已提交的写响应。
func registerTagRuleTestRoutes(r *gin.Engine, deps views.Deps) {
	admin := r.Group("/tag-event")
	{
		admin.POST("/tag-rule/list", views.Bind(deps, TagRuleListGet))
		admin.OPTIONS("/tag-rule/list", views.ListMetaGinHandler[*views.TagRuleListGetSearchIn, *TagRuleListOut]())
		admin.POST("/tag-rule/create", views.Bind(deps, TagRuleCreate))
		admin.POST("/tag-rule/:id/get", views.Bind(deps, TagRuleDetailGet))
		admin.POST("/tag-rule/:id/update", views.Bind(deps, TagRuleUpdate))
		admin.POST("/tag-rule/delete", views.Bind(deps, TagRuleBatchDelete))
		admin.POST("/tag-rule/enable", views.Bind(deps, TagRuleBatchSetEnabled(true)))
		admin.POST("/tag-rule/disable", views.Bind(deps, TagRuleBatchSetEnabled(false)))
		admin.POST("/tag-rule/validate", TagRuleValidate)
		admin.POST("/tag-rule/model/metadata", TagRuleModelMetadata)
		admin.POST("/tag-rule/model/samples", views.Bind(deps, TagRuleModelSamples))
		admin.POST("/tag-rule/single/dry-run", views.Bind(deps, TagRuleDryRun))
		admin.POST("/tag-rule/group/dry-run", views.Bind(deps, TagRuleDryRunGroup))
		admin.POST("/tag-rule/:id/version/list", views.Bind(deps, TagRuleVersionList))
		admin.POST("/tag-rule/:id/version/:version/rollback", views.Bind(deps, TagRuleVersionRollback))
	}
}

// setupTagRuleTestRouter 创建测试路由引擎，注入 i18n、日志、数据库、
// 租户（固定 default）、sqlite vtable 池与标签引擎（均经注册期依赖注入）。
// 写路径运行期样例校验（withTagRuleSQLitePool）依赖请求租户的数据源池，
// 池未装配时按零值处理；测试未注册任何数据源，池保持空，
// sqlite.query 按未绑池语义处理。
// 同时注入测试用户与「全部权限点放行」的 RBAC 策略：dry-run 的 crypto.reveal 需按字段
// 明文查看权限过滤，未注入用户 / 策略时一律拒绝。字段级拒绝语义见 setupTagRuleTestRouterWithAuthz。
func setupTagRuleTestRouter(db *database.DB, engine *tagengine.Engine) *gin.Engine {
	user := newTagRuleTestUser()
	return setupTagRuleTestRouterWithAuthz(db, engine, user, newTagRuleAuthzEnforcer(user, base.WideMatchLabel))
}

// newTagRuleTestUser 构造注入上下文所需的测试用户（随机 UnionID）。
func newTagRuleTestUser() *core.User {
	return &core.User{UnionID: serializer.NewHexUUIDv4()}
}

// newTagRuleAuthzEnforcer 基于内存策略创建 casbin enforcer（模型与生产一致 base.RbacModel），
// 授予 user 经组节点访问 objects 各权限点的 READ 权限（租户通配）。
// 通配 object 即全字段放行；未列出的 object 一律不授权（dry-run 侧 fail-closed）。
func newTagRuleAuthzEnforcer(user *core.User, objects ...string) *casbin.SyncedEnforcer {
	mdl, err := model.NewModelFromString(base.RbacModel)
	if err != nil {
		panic("failed to create rbac model: " + err.Error())
	}
	enforcer, err := casbin.NewSyncedEnforcer(mdl)
	if err != nil {
		panic("failed to create rbac enforcer: " + err.Error())
	}
	group := "group:*/tag-rule-test"
	if _, err := enforcer.AddGroupingPolicy(user.UnionID.String(), group, base.WideMatchLabel); err != nil {
		panic("failed to add grouping policy: " + err.Error())
	}
	for _, object := range objects {
		if _, err := enforcer.AddPolicy(group, object, base.ActionRead, base.WideMatchLabel); err != nil {
			panic("failed to add policy: " + err.Error())
		}
	}
	return enforcer
}

// setupTagRuleTestRouterWithAuthz 在 setupTagRuleTestRouter 的基础上使用指定用户与策略引擎，
// 用于验证 dry-run 敏感字段按字段权限过滤（放行 / 拒绝）的差异。
func setupTagRuleTestRouterWithAuthz(db *database.DB, engine *tagengine.Engine, user *core.User, enforcer *casbin.SyncedEnforcer) *gin.Engine {
	return setupTagRuleTestRouterWithDeps(db, engine, user, enforcer, nil)
}

// setupTagRuleTestRouterWithBus 在 setupTagRuleTestRouter 的基础上注入配置变更总线，
// 用于验证写路径发布变更信号后本进程标签引擎缓存被同步收敛。
func setupTagRuleTestRouterWithBus(db *database.DB, engine *tagengine.Engine, bus *hotsync.Bus) *gin.Engine {
	user := newTagRuleTestUser()
	return setupTagRuleTestRouterWithDeps(db, engine, user, newTagRuleAuthzEnforcer(user, base.WideMatchLabel), bus)
}

// setupTagRuleTestRouterWithDeps 按指定用户、策略引擎与配置变更总线装配测试路由。
// bus 为 nil 时写路径的变更发布直接跳过（验证缺少总线不阻断已提交的写响应）。
func setupTagRuleTestRouterWithDeps(
	db *database.DB, engine *tagengine.Engine, user *core.User, enforcer *casbin.SyncedEnforcer, bus *hotsync.Bus,
) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	r.Use(middlewares.ZapLoggerMiddleware(newTagRuleTestLogger()))
	pools := vtab.NewPools(nil)
	// 模拟生产环境 TenantResolveMiddleware：固定使用 default 租户
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.TenantCtxName, middlewares.DefaultTenant)
		c.Next()
	})
	// 策略引擎经注册期依赖注入（views.Deps.Rbac），dry-run 的敏感字段过滤据此判定字段权限
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.UserCtxName, user)
		c.Next()
	})
	registerTagRuleTestRoutes(r, views.Deps{
		Core:            views.NewDBDeps(db),
		SQLiteVTabPools: pools,
		TagRuleEngine:   engine,
		Rbac:            enforcer,
		HotSync:         bus,
	})
	return r
}

// doTagRuleRequest 执行一次标签规则 HTTP 请求并返回响应记录器。
func doTagRuleRequest(r *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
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

// createTagRule 通过创建接口落库一条规则，返回规则 ID。
func createTagRule(t *testing.T, db *database.DB, r *gin.Engine, name, rego string) uint {
	t.Helper()
	w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
		"name":        name,
		"description": "test rule",
		"model":       tagRuleModel,
		"rego":        rego,
		"enabled":     true,
	})
	So(w.Code, ShouldEqual, http.StatusOK)
	var rule tag.TagRule
	So(db.Where("name = ?", name).First(&rule).Error, ShouldBeNil)
	return rule.ID
}

// createTagRuleWithKind 通过创建接口落库一条指定类别的规则，返回规则 ID。
// 身份规则的目标模型同样为测试用 tagRuleModel（该模型未预置验证样例，运行期校验降级放行）。
func createTagRuleWithKind(t *testing.T, db *database.DB, r *gin.Engine, name string, kind models.TagRuleKind, rego string) uint {
	t.Helper()
	w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
		"name":        name,
		"description": "test rule",
		"model":       tagRuleModel,
		"kind":        string(kind),
		"rego":        rego,
		"enabled":     true,
	})
	So(w.Code, ShouldEqual, http.StatusOK)
	var rule tag.TagRule
	So(db.Where("name = ?", name).First(&rule).Error, ShouldBeNil)
	return rule.ID
}

// ruleIDPath 拼接规则路由路径。
func ruleIDPath(action string, id uint) string {
	return "/tag-event/tag-rule/" + strconv.FormatUint(uint64(id), 10) + action
}

// TestTagRuleCreateIdentityRule 身份规则（kind=client_identity / user_identity）的创建语义：
// 按身份契约校验、kind 落库并经详情 / 列表输出、同 (租户, 模型, kind) 内唯一（重复创建返回 1206），
// 契约不满足（缺 identity 规则）返回 1200；标签规则不受该唯一性限制。
func TestTagRuleCreateIdentityRule(t *testing.T) {
	Convey("测试身份规则的创建与唯一性", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("创建客户端标识规则成功且详情与列表输出 kind", func() {
			ruleID := createTagRuleWithKind(t, db, r, "ident-client", models.TagRuleKindClientIdentity, tagRuleClientIdentityRego)

			var rule tag.TagRule
			So(db.Where("id = ?", ruleID).First(&rule).Error, ShouldBeNil)
			So(rule.Kind, ShouldEqual, models.TagRuleKindClientIdentity)

			w := doTagRuleRequest(r, http.MethodPost, ruleIDPath("/get", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagRuleDetailOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Kind, ShouldEqual, models.TagRuleKindClientIdentity)

			w = doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/list", map[string]any{
				"filterBy": map[string]any{
					"kind": map[string]any{"action": "eq", "value": string(models.TagRuleKindClientIdentity)},
				},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var listResp struct {
				Data *struct {
					Total uint              `json:"total"`
					Items []*TagRuleListOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &listResp), ShouldBeNil)
			So(listResp.Data.Total, ShouldEqual, 1)
			So(listResp.Data.Items[0].Name, ShouldEqual, "ident-client")
			So(listResp.Data.Items[0].Kind, ShouldEqual, models.TagRuleKindClientIdentity)
		})

		Convey("同模型重复创建同类身份规则返回 1206 且不落库", func() {
			createTagRuleWithKind(t, db, r, "ident-dup-1", models.TagRuleKindClientIdentity, tagRuleClientIdentityRego)
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "ident-dup-2",
				"model":   tagRuleModel,
				"kind":    string(models.TagRuleKindClientIdentity),
				"rego":    tagRuleClientIdentityRego,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int    `json:"code"`
				Summary string `json:"summary"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleKindConflict)
			// 本地化摘要来自错误码文案（code.1206），不是裸键
			So(resp.Summary, ShouldEqual, "identity rule of the same kind already exists")

			var count int64
			So(db.Model(&tag.TagRule{}).
				Where("kind = ?", models.TagRuleKindClientIdentity).Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 1)
		})

		Convey("不同类别的身份规则互不冲突", func() {
			createTagRuleWithKind(t, db, r, "ident-both-client", models.TagRuleKindClientIdentity, tagRuleClientIdentityRego)
			createTagRuleWithKind(t, db, r, "ident-both-user", models.TagRuleKindUserIdentity, tagRuleClientIdentityRego)
		})

		Convey("标签规则不受身份规则唯一性限制", func() {
			createTagRuleWithKind(t, db, r, "ident-tag-a", models.TagRuleKindTag, tagRuleValidRego)
			createTagRuleWithKind(t, db, r, "ident-tag-b", models.TagRuleKindTag, tagRuleValidRego)
		})

		Convey("身份规则缺少 identity 契约返回 1200", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "ident-bad-contract",
				"model":   tagRuleModel,
				"kind":    string(models.TagRuleKindClientIdentity),
				"rego":    tagRuleValidRego,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int                   `json:"code"`
				Details []tagengine.RegoError `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleInvalid)
			So(len(resp.Details), ShouldBeGreaterThan, 0)
			So(resp.Details[0].Message, ShouldContainSubstring, "identity rule contract")

			var count int64
			So(db.Model(&tag.TagRule{}).Where("name = ?", "ident-bad-contract").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})

		Convey("kind 取值不在枚举类内被请求体校验拒绝", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "ident-bad-kind",
				"model":   tagRuleModel,
				"kind":    "device_identity",
				"rego":    tagRuleClientIdentityRego,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
		})
	})
}

// TestTagRuleCreateAndDetail 创建与详情查询全链路。
func TestTagRuleCreateAndDetail(t *testing.T) {
	Convey("测试标签规则创建与详情查询", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("合法规则创建成功且不产生历史版本", func() {
			ruleID := createTagRule(t, db, r, "rule-a", tagRuleValidRego)

			w := doTagRuleRequest(r, http.MethodPost, ruleIDPath("/get", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int               `json:"code"`
				Data *TagRuleDetailOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data, ShouldNotBeNil)
			So(resp.Data.Name, ShouldEqual, "rule-a")
			So(resp.Data.Model, ShouldEqual, tagRuleModel)
			So(resp.Data.Enabled, ShouldBeTrue)
			So(resp.Data.Rego, ShouldContainSubstring, "package zki")
			So(resp.Data.Version, ShouldEqual, 0)
			So(resp.Data.VersionCount, ShouldEqual, 0)
		})

		Convey("规则名不合法被拒绝", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "bad name!",
				"model":   tagRuleModel,
				"rego":    tagRuleValidRego,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

// TestTagRuleRevealFieldAuthorization 规则内 crypto.reveal 引用的字段按操作人
// 在规则租户的明文查看权限逐字段授权：未授权拒绝落库（1205），
// 已授权放行并把声明集合写入规则（供识别期收敛解密范围）。
func TestTagRuleRevealFieldAuthorization(t *testing.T) {
	Convey("测试标签规则 crypto.reveal 字段授权", t, func() {
		db := createTagRuleTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		user := newTagRuleTestUser()
		revealRego := `package zki

tags contains "reveal-auth" if {
	startswith(crypto.reveal("reqHdrAuthorization"), "Bearer ")
}`

		Convey("缺少字段明文查看权限时拒绝落库", func() {
			// 仅授权 reqHdrCookie：规则引用 reqHdrAuthorization 应被拒绝
			enforcer := newTagRuleAuthzEnforcer(user, "plaintext:crypto:http-transport:reqHdrCookie")
			r := setupTagRuleTestRouterWithAuthz(db, engine, user, enforcer)
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "reveal-denied",
				"model":   httpTransportTypeKey,
				"rego":    revealRego,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleRevealForbidden)

			var count int64
			So(db.Model(&tag.TagRule{}).Where("name = ?", "reveal-denied").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})

		Convey("持有字段明文查看权限时放行并落库声明集合", func() {
			enforcer := newTagRuleAuthzEnforcer(user, "plaintext:crypto:http-transport:reqHdrAuthorization")
			r := setupTagRuleTestRouterWithAuthz(db, engine, user, enforcer)
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "reveal-allowed",
				"model":   httpTransportTypeKey,
				"rego":    revealRego,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusOK)

			var rule tag.TagRule
			So(db.Where("name = ?", "reveal-allowed").First(&rule).Error, ShouldBeNil)
			So([]string(rule.RevealFields), ShouldResemble, []string{"reqHdrAuthorization"})

			// 更新路径同样重算并写入声明集合（Updates 走 JSONB 序列化）
			w = doTagRuleRequest(r, http.MethodPost, ruleIDPath("/update", rule.ID), map[string]any{
				"description": "updated",
				"rego":        revealRego,
				"enabled":     true,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var updated tag.TagRule
			So(db.Where("id = ?", rule.ID).First(&updated).Error, ShouldBeNil)
			So([]string(updated.RevealFields), ShouldResemble, []string{"reqHdrAuthorization"})
			So(updated.Description, ShouldEqual, "updated")
		})

		Convey("编辑人无该字段权限但声明未变化时允许更新", func() {
			// 规则属租户产物：作者具备 reqHdrAuthorization 权限，
			// 后续编辑人只改描述、不引入新的解密读取时，不应被个人权限卡住
			author := newTagRuleTestUser()
			authorRouter := setupTagRuleTestRouterWithAuthz(db, engine, author,
				newTagRuleAuthzEnforcer(author, "plaintext:crypto:http-transport:reqHdrAuthorization"))
			w := doTagRuleRequest(authorRouter, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "reveal-keep",
				"model":   httpTransportTypeKey,
				"rego":    revealRego,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var rule tag.TagRule
			So(db.Where("name = ?", "reveal-keep").First(&rule).Error, ShouldBeNil)

			editor := newTagRuleTestUser()
			editorRouter := setupTagRuleTestRouterWithAuthz(db, engine, editor, newTagRuleAuthzEnforcer(editor))
			w = doTagRuleRequest(editorRouter, http.MethodPost, ruleIDPath("/update", rule.ID), map[string]any{
				"description": "edited by another user",
				"rego":        revealRego,
				"enabled":     true,
			})
			So(w.Code, ShouldEqual, http.StatusOK)

			var updated tag.TagRule
			So(db.Where("id = ?", rule.ID).First(&updated).Error, ShouldBeNil)
			So(updated.Description, ShouldEqual, "edited by another user")
			So([]string(updated.RevealFields), ShouldResemble, []string{"reqHdrAuthorization"})
		})

		Convey("新增 reveal 字段时按编辑人权限拒绝", func() {
			author := newTagRuleTestUser()
			authorRouter := setupTagRuleTestRouterWithAuthz(db, engine, author,
				newTagRuleAuthzEnforcer(author, "plaintext:crypto:http-transport:reqHdrAuthorization"))
			w := doTagRuleRequest(authorRouter, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "reveal-extend",
				"model":   httpTransportTypeKey,
				"rego":    revealRego,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var rule tag.TagRule
			So(db.Where("name = ?", "reveal-extend").First(&rule).Error, ShouldBeNil)

			// 无权限的编辑人新增 reqHdrCookie 的解密读取：必须被拒绝，原规则不受影响
			editor := newTagRuleTestUser()
			editorRouter := setupTagRuleTestRouterWithAuthz(db, engine, editor, newTagRuleAuthzEnforcer(editor))
			w = doTagRuleRequest(editorRouter, http.MethodPost, ruleIDPath("/update", rule.ID), map[string]any{
				"description": "try to extend",
				"rego": `package zki

tags contains "reveal-auth" if {
	startswith(crypto.reveal("reqHdrAuthorization"), "Bearer ")
	contains(crypto.reveal("reqHdrCookie"), "sid=")
}`,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleRevealForbidden)

			var current tag.TagRule
			So(db.Where("id = ?", rule.ID).First(&current).Error, ShouldBeNil)
			So(current.Description, ShouldBeEmpty)
			So([]string(current.RevealFields), ShouldResemble, []string{"reqHdrAuthorization"})
		})

		Convey("标签值由 crypto.reveal 生成时拒绝落库", func() {
			// 标签会进入下游（tag_summings / 通知 / AI 上下文），
			// 允许 crypto.reveal 直接作为标签等于把明文外传，契约要求在语法层就拒绝
			enforcer := newTagRuleAuthzEnforcer(user, base.WideMatchLabel)
			r := setupTagRuleTestRouterWithAuthz(db, engine, user, enforcer)
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":  "reveal-as-tag",
				"model": httpTransportTypeKey,
				"rego": `package zki

tags contains crypto.reveal("reqHdrAuthorization") if {
	true
}`,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int                   `json:"code"`
				Details []tagengine.RegoError `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleInvalid)
			So(resp.Details, ShouldHaveLength, 1)
			So(resp.Details[0].Type, ShouldEqual, "error")

			var count int64
			So(db.Model(&tag.TagRule{}).Where("name = ?", "reveal-as-tag").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})

		Convey("crypto.reveal 参数非字面量时拒绝", func() {
			enforcer := newTagRuleAuthzEnforcer(user, base.WideMatchLabel)
			r := setupTagRuleTestRouterWithAuthz(db, engine, user, enforcer)
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":  "reveal-dynamic-arg",
				"model": httpTransportTypeKey,
				"rego": `package zki

tags contains "dynamic" if {
	crypto.reveal(input.field) == "v"
}`,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int                   `json:"code"`
				Details []tagengine.RegoError `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleInvalid)
			So(resp.Details, ShouldHaveLength, 1)
		})
	})
}

// TestTagRuleCreateInvalidRegoRejected 非法语法与组级冲突的规则被拒绝落库。
func TestTagRuleCreateInvalidRegoRejected(t *testing.T) {
	Convey("测试非法规则的拒绝逻辑", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("语法非法返回带行列号的错误详情", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "bad-syntax",
				"model":   tagRuleModel,
				"rego":    "package zki\n\ntags contains if {",
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int                   `json:"code"`
				Details []tagengine.RegoError `json:"details"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleInvalid)
			So(len(resp.Details), ShouldBeGreaterThan, 0)
			So(resp.Details[0].Message, ShouldNotBeEmpty)

			var count int64
			So(db.Model(&tag.TagRule{}).Where("name = ?", "bad-syntax").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})

		Convey("组级冲突（tags := 与 tags contains 并存）被拒绝", func() {
			createTagRule(t, db, r, "full-assign", "package zki\n\ntags := {\"a\"}")
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "partial",
				"model":   tagRuleModel,
				"rego":    "package zki\n\ntags contains \"b\"",
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleInvalid)

			var count int64
			So(db.Model(&tag.TagRule{}).Where("name = ?", "partial").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})

		Convey("Rego 超过 64KiB 上限被拒绝", func() {
			// 合法的 Rego 头部 + 超长注释撑满 64KiB，触发 binding max=65536
			oversized := "package zki\n\ntags contains \"a\" if {\n\t# " + strings.Repeat("x", 65536) + "\n}"
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "oversized",
				"model":   tagRuleModel,
				"rego":    oversized,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)

			var count int64
			So(db.Model(&tag.TagRule{}).Where("name = ?", "oversized").Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 0)
		})
	})
}

// TestTagRuleUpdateAndVersion 更新生成版本快照且内容正确。
func TestTagRuleUpdateAndVersion(t *testing.T) {
	Convey("测试标签规则更新与版本快照", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)
		ruleID := createTagRule(t, db, r, "rule-up", tagRuleValidRego)

		newRego := `package zki

tags contains "admin-updated" if {
	input.path == "/admin"
}`
		w := doTagRuleRequest(r, http.MethodPost, ruleIDPath("/update", ruleID), map[string]any{
			"description": "updated description",
			"rego":        newRego,
			"enabled":     true,
		})
		So(w.Code, ShouldEqual, http.StatusOK)

		Convey("更新前内容被快照为版本 1", func() {
			var versions []*TagRuleVersionOut
			w := doTagRuleRequest(r, http.MethodPost, ruleIDPath("/version/list", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data struct {
					Items []*TagRuleVersionOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			versions = resp.Data.Items
			So(len(versions), ShouldEqual, 1)
			So(versions[0].Version, ShouldEqual, 1)
			So(versions[0].Rego, ShouldEqual, tagRuleValidRego)
			So(versions[0].Name, ShouldEqual, "rule-up")
		})

		Convey("详情返回最新版本号与版本数", func() {
			w := doTagRuleRequest(r, http.MethodPost, ruleIDPath("/get", ruleID), nil)
			var resp struct {
				Data *TagRuleDetailOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Rego, ShouldEqual, newRego)
			So(resp.Data.Description, ShouldEqual, "updated description")
			So(resp.Data.Version, ShouldEqual, 1)
			So(resp.Data.VersionCount, ShouldEqual, 1)
		})

		Convey("非法内容更新被拒绝且不产生版本", func() {
			w := doTagRuleRequest(r, http.MethodPost, ruleIDPath("/update", ruleID), map[string]any{
				"rego":    "package zki\n\nbroken",
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var count int64
			So(db.Model(&tag.TagRuleVersion{}).Where("rule_id = ?", ruleID).Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 1)
		})
	})
}

// TestTagRulePruneVersions 历史版本超过上限时裁剪最旧版本。
func TestTagRulePruneVersions(t *testing.T) {
	Convey("测试历史版本裁剪", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)
		ruleID := createTagRule(t, db, r, "rule-prune", tagRuleValidRego)

		// 连续更新 32 次，产生 32 个版本，应仅保留最新 30 个
		for i := 0; i < 32; i++ {
			rego := "package zki\n\ntags contains \"v" + strconv.Itoa(i) + "\" if {\n\tinput.method == \"POST\"\n}"
			w := doTagRuleRequest(r, http.MethodPost, ruleIDPath("/update", ruleID), map[string]any{
				"rego":    rego,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
		}

		var count int64
		So(db.Model(&tag.TagRuleVersion{}).Where("rule_id = ?", ruleID).Count(&count).Error, ShouldBeNil)
		So(count, ShouldEqual, tag.MaxTagRuleVersions)

		var versions []*TagRuleVersionOut
		w := doTagRuleRequest(r, http.MethodPost, ruleIDPath("/version/list", ruleID), nil)
		var resp struct {
			Data struct {
				Items []*TagRuleVersionOut `json:"items"`
			} `json:"data"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		versions = resp.Data.Items
		So(len(versions), ShouldEqual, tag.MaxTagRuleVersions)
		// 版本号倒序，保留的是最新 30 个（3..32），最早的 1、2 被裁剪
		So(versions[0].Version, ShouldEqual, 32)
		So(versions[len(versions)-1].Version, ShouldEqual, 3)
	})
}

// TestTagRuleRollback 回滚恢复目标版本内容，且回滚前内容成为新版本。
func TestTagRuleRollback(t *testing.T) {
	Convey("测试标签规则回滚", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)
		ruleID := createTagRule(t, db, r, "rule-rb", tagRuleValidRego)

		secondRego := "package zki\n\ntags contains \"second\" if {\n\tinput.method == \"POST\"\n}"
		doTagRuleRequest(r, http.MethodPost, ruleIDPath("/update", ruleID), map[string]any{
			"rego":    secondRego,
			"enabled": true,
		})

		Convey("回滚到版本 1 恢复原始内容", func() {
			w := doTagRuleRequest(r, http.MethodPost, ruleIDPath("/version/1/rollback", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusOK)

			var rule tag.TagRule
			So(db.First(&rule, ruleID).Error, ShouldBeNil)
			So(rule.Rego, ShouldEqual, tagRuleValidRego)

			// 回滚前内容被快照为新版本 2，当前恢复为版本 1 的内容
			var count int64
			So(db.Model(&tag.TagRuleVersion{}).Where("rule_id = ?", ruleID).Count(&count).Error, ShouldBeNil)
			So(count, ShouldEqual, 2)

			var versions []*TagRuleVersionOut
			w = doTagRuleRequest(r, http.MethodPost, ruleIDPath("/version/list", ruleID), nil)
			var resp struct {
				Data struct {
					Items []*TagRuleVersionOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			versions = resp.Data.Items
			So(len(versions), ShouldEqual, 2)
			So(versions[0].Version, ShouldEqual, 2)
			So(versions[0].Rego, ShouldEqual, secondRego)
			So(versions[1].Version, ShouldEqual, 1)
			So(versions[1].Rego, ShouldEqual, tagRuleValidRego)
		})

		Convey("目标版本不存在返回业务错误", func() {
			w := doTagRuleRequest(r, http.MethodPost, ruleIDPath("/version/99/rollback", ruleID), nil)
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})
	})
}

// TestTagRuleDeleteCascade 删除规则时级联删除其全部历史版本。
func TestTagRuleDeleteCascade(t *testing.T) {
	Convey("测试标签规则删除级联", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)
		ruleID := createTagRule(t, db, r, "rule-del", tagRuleValidRego)

		doTagRuleRequest(r, http.MethodPost, ruleIDPath("/update", ruleID), map[string]any{
			"rego":    "package zki\n\ntags contains \"v2\" if {\n\tinput.method == \"POST\"\n}",
			"enabled": true,
		})

		w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/delete", map[string]any{"ids": []uint64{uint64(ruleID)}})
		So(w.Code, ShouldEqual, http.StatusOK)
		var resp struct {
			Code int                  `json:"code"`
			Data views.BatchResultOut `json:"data"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Code, ShouldEqual, http.StatusOK)
		So(resp.Data.Succeeded, ShouldEqual, 1)
		So(len(resp.Data.Failed), ShouldEqual, 0)

		var ruleCount, versionCount int64
		So(db.Model(&tag.TagRule{}).Where("id = ?", ruleID).Count(&ruleCount).Error, ShouldBeNil)
		So(db.Model(&tag.TagRuleVersion{}).Where("rule_id = ?", ruleID).Count(&versionCount).Error, ShouldBeNil)
		So(ruleCount, ShouldEqual, 0)
		So(versionCount, ShouldEqual, 0)
	})
}

// TestTagRuleEnableDisable 启用/停用规则状态切换。
func TestTagRuleEnableDisable(t *testing.T) {
	Convey("测试标签规则启停", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)
		ruleID := createTagRule(t, db, r, "rule-io", tagRuleValidRego)

		w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/disable", map[string]any{"ids": []uint64{uint64(ruleID)}})
		So(w.Code, ShouldEqual, http.StatusOK)
		var resp struct {
			Code int                  `json:"code"`
			Data views.BatchResultOut `json:"data"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Data.Succeeded, ShouldEqual, 1)
		var rule tag.TagRule
		So(db.First(&rule, ruleID).Error, ShouldBeNil)
		So(rule.Enabled, ShouldBeFalse)

		// 重复停用幂等返回成功
		w = doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/disable", map[string]any{"ids": []uint64{uint64(ruleID)}})
		So(w.Code, ShouldEqual, http.StatusOK)

		w = doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/enable", map[string]any{"ids": []uint64{uint64(ruleID)}})
		So(w.Code, ShouldEqual, http.StatusOK)
		So(db.First(&rule, ruleID).Error, ShouldBeNil)
		So(rule.Enabled, ShouldBeTrue)
	})
}

// TestTagRuleValidateByKind 语法校验接口按 kind 选择契约：同一份源码在标签契约与身份契约下结论不同，
// 且不携带 model 时同样按 kind 选契约（不依赖字段感知 lint）。
func TestTagRuleValidateByKind(t *testing.T) {
	Convey("测试标签规则语法校验按 kind 选择契约", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("身份源码按身份契约校验通过", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/validate", map[string]any{
				"rego": tagRuleClientIdentityRego,
				"kind": string(models.TagRuleKindClientIdentity),
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagRuleValidateOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Valid, ShouldBeTrue)
			So(len(resp.Data.Errors), ShouldEqual, 0)
		})

		Convey("身份源码按标签契约（缺省 kind）校验不通过", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/validate", map[string]any{
				"rego": tagRuleClientIdentityRego,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagRuleValidateOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Valid, ShouldBeFalse)
			So(len(resp.Data.Errors), ShouldBeGreaterThan, 0)
			So(resp.Data.Errors[0].Message, ShouldContainSubstring, "tag rule contract")
		})

		Convey("标签源码按身份契约校验不通过", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/validate", map[string]any{
				"rego": tagRuleValidRego,
				"kind": string(models.TagRuleKindUserIdentity),
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagRuleValidateOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Valid, ShouldBeFalse)
			So(len(resp.Data.Errors), ShouldBeGreaterThan, 0)
			So(resp.Data.Errors[0].Message, ShouldContainSubstring, "identity rule contract")
		})

		Convey("kind 取值不在枚举类内被请求体校验拒绝", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/validate", map[string]any{
				"rego": tagRuleValidRego,
				"kind": "device_identity",
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
		})
	})
}

// TestTagRuleDryRunIdentity 身份规则的 dry-run 语义：按身份契约编译并输出提取到的标识值
// （identity），标签字段固定为空数组；标签规则 dry-run 的 identity 为空串。
func TestTagRuleDryRunIdentity(t *testing.T) {
	Convey("测试身份规则 dry-run 输出标识值", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("单规则 dry-run 命中标识", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": tagRuleModel,
				"name":  "ident-solo",
				"kind":  string(models.TagRuleKindClientIdentity),
				"rego":  tagRuleClientIdentityRego,
				"input": map[string]any{"user_agent": "curl/8.4.0"},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Identity, ShouldEqual, "curl/8.4.0")
			So(resp.Data.Tags, ShouldBeEmpty)
			So(resp.Data.Rules["ident-solo"].Identity, ShouldEqual, "curl/8.4.0")
			So(resp.Data.Rules["ident-solo"].Error, ShouldBeEmpty)
		})

		Convey("单规则 dry-run 未命中时标识为空串", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": tagRuleModel,
				"name":  "ident-miss",
				"kind":  string(models.TagRuleKindUserIdentity),
				"rego":  tagRuleClientIdentityRego,
				"input": map[string]any{"method": "POST"},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Identity, ShouldBeEmpty)
			So(resp.Data.Rules["ident-miss"].Error, ShouldBeEmpty)
		})

		Convey("规则组 dry-run 按身份契约输出标识", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/group/dry-run", map[string]any{
				"model": tagRuleModel,
				"kind":  string(models.TagRuleKindClientIdentity),
				"rules": []map[string]any{
					{"name": "ident-group", "rego": tagRuleClientIdentityRego},
				},
				"input": map[string]any{"user_agent": "Mozilla/5.0"},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Identity, ShouldEqual, "Mozilla/5.0")
			So(resp.Data.Tags, ShouldBeEmpty)
			So(resp.Data.Rules, ShouldContainKey, "ident-group")
		})

		Convey("标签规则 dry-run 的 identity 为空串", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": tagRuleModel,
				"name":  "tag-solo",
				"rego":  tagRuleValidRego,
				"input": map[string]any{"method": "POST"},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Tags, ShouldResemble, []string{"admin-login"})
			So(resp.Data.Identity, ShouldBeEmpty)
			So(resp.Data.Rules["tag-solo"].Identity, ShouldBeEmpty)
		})

		Convey("身份源码按标签契约 dry-run 被拒绝（语法契约失败返回 1200）", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": tagRuleModel,
				"name":  "ident-as-tag",
				"rego":  tagRuleClientIdentityRego,
				"input": map[string]any{"user_agent": "curl"},
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleInvalid)
		})
	})
}

// TestTagRuleValidate 语法校验接口返回结构化结果。
func TestTagRuleValidate(t *testing.T) {
	Convey("测试标签规则语法校验接口", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("合法规则返回 valid=true 且 errors 为空数组", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/validate", map[string]any{
				"rego": tagRuleValidRego,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagRuleValidateOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Valid, ShouldBeTrue)
			So(len(resp.Data.Errors), ShouldEqual, 0)
		})

		Convey("非法规则返回 valid=false 且错误带行列号", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/validate", map[string]any{
				"rego": "package zki\n\ntags contains if {",
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagRuleValidateOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Valid, ShouldBeFalse)
			So(len(resp.Data.Errors), ShouldBeGreaterThan, 0)
			So(resp.Data.Errors[0].Line, ShouldBeGreaterThan, 0)
			So(resp.Data.Errors[0].Message, ShouldNotBeEmpty)
		})

		Convey("携带 model 时未知 input 字段进入 warnings 且不阻断合法结果", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/validate", map[string]any{
				"rego":  "package zki\n\ntags contains \"admin-login\" if {\n\tinput.methodd == \"POST\"\n}",
				"model": tagRuleModel,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagRuleValidateOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Valid, ShouldBeTrue)
			So(len(resp.Data.Errors), ShouldEqual, 0)
			So(len(resp.Data.Warnings), ShouldEqual, 1)
			So(resp.Data.Warnings[0].Type, ShouldEqual, "warning")
			// 告警明细经接口层按请求语言（测试 localizer 为 en）翻译为英文
			So(resp.Data.Warnings[0].Message, ShouldEqual, "Field methodd does not exist in the input document of this model, please check the spelling")
			So(resp.Data.Warnings[0].Hint, ShouldEqual, "Please choose a valid field from the input field panel or the completion list")
		})

		Convey("不携带 model 时 warnings 为空数组", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/validate", map[string]any{
				"rego": "package zki\n\ntags contains \"admin-login\" if {\n\tinput.methodd == \"POST\"\n}",
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagRuleValidateOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Valid, ShouldBeTrue)
			So(resp.Data.Warnings, ShouldNotBeNil)
			So(len(resp.Data.Warnings), ShouldEqual, 0)
		})
	})
}

// TestTagRuleModelMetadata 目标模型元信息接口返回字段列表，未注册模型返回错误码 1203。
func TestTagRuleModelMetadata(t *testing.T) {
	Convey("测试标签规则目标模型元信息接口", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("HttpTransport 返回字段列表且含 method", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/model/metadata", map[string]any{
				"model": httpTransportTypeKey,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagRuleModelMetadataOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Model, ShouldEqual, httpTransportTypeKey)
			So(len(resp.Data.Fields), ShouldBeGreaterThan, 0)
			var found bool
			for _, field := range resp.Data.Fields {
				if field.Field == "method" {
					found = true
					So(field.Type, ShouldEqual, "string")
					// Description 由接口层按请求语言（测试 localizer 为 en）翻译 DescriptionKey 填充
					So(field.Description, ShouldEqual, "HTTP request method")
				}
				if field.Field == "client_ip" {
					So(field.Description, ShouldEqual, "Client IP address")
				}
				if field.Field == "tags" {
					So(field.Description, ShouldEqual, "Risk tag combination")
				}
			}
			So(found, ShouldBeTrue)
			// 合法标签维度来自 tagengine 注册表（与物化视图展开列一致），
			// 仅返回维度的 Value（snake_case 列名），展示名由前端按模型 i18n 租户 + Value 拼键翻译
			So(resp.Data.Dimensions, ShouldResemble, []TagRuleModelDimensionOut{
				{Value: "fpTcpClientSig"},
				{Value: "fpTcpServerSig"},
				{Value: "api"},
				{Value: "clientId"},
				{Value: "userId"},
			})
		})

		Convey("未注册模型被请求体校验拒绝（枚举类 tagRuleModel）", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/model/metadata", map[string]any{
				"model": "zhongkuisec.com/zhongkui/internal/models/network.NotExist",
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
		})
	})
}

// TestTagRuleModelSamples 目标模型样例接口懒供给样例并返回，未注册模型返回错误码 1203。
func TestTagRuleModelSamples(t *testing.T) {
	Convey("测试标签规则目标模型样例接口", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("HttpTransport 懒供给样例且含 http-example", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/model/samples", map[string]any{
				"model": httpTransportTypeKey,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data TagRuleModelSamplesOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Model, ShouldEqual, httpTransportTypeKey)
			So(len(resp.Data.Items), ShouldBeGreaterThan, 0)
			var found bool
			for _, item := range resp.Data.Items {
				if item.Name == "http-example" {
					found = true
					So(item.Input, ShouldNotBeNil)
					So(item.Input["method"], ShouldEqual, "POST")
				}
			}
			So(found, ShouldBeTrue)
		})

		Convey("未注册模型被请求体校验拒绝（枚举类 tagRuleModel）", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/model/samples", map[string]any{
				"model": "zhongkuisec.com/zhongkui/internal/models/network.NotExist",
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
		})
	})
}

// TestTagRuleDryRun 单规则 dry-run 接口对候选规则评估输入文档。
// 输出仅含错误消息不泄露堆栈。
func TestTagRuleDryRun(t *testing.T) {
	Convey("测试标签规则单规则 dry-run 接口", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("合法候选规则命中输入文档", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": tagRuleModel,
				"name":  "solo",
				"rego":  tagRuleValidRego,
				"input": map[string]any{"method": "POST"},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Tags, ShouldResemble, []string{"admin-login"})
			So(resp.Data.Error, ShouldBeEmpty)
			So(resp.Data.Rules, ShouldContainKey, "solo")
			So(resp.Data.Rules["solo"].Tags, ShouldResemble, []string{"admin-login"})
			So(resp.Data.Rules["solo"].Error, ShouldBeEmpty)
			So(resp.Data.Rules["solo"].Duration, ShouldBeGreaterThanOrEqualTo, int64(0))
		})

		Convey("crypto.reveal 可解密输入文档中的 Crypto 密文", func() {
			// 用 HttpTransport 的字段密钥现场生成合法 base64 密文
			m, err := crypto.ModeForField(&network.HttpTransport{}, "reqHdrAuthorization", "json")
			So(err, ShouldBeNil)
			ciphertext, err := m.Encrypt([]byte("Bearer demo-token"))
			So(err, ShouldBeNil)
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": httpTransportTypeKey,
				"name":  "reveal-auth",
				"rego": `package zki

tags contains "bearer-auth" if {
	startswith(crypto.reveal("reqHdrAuthorization"), "Bearer ")
}`,
				"input": map[string]any{
					"reqHdrAuthorization": base64.StdEncoding.EncodeToString(ciphertext),
				},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Tags, ShouldResemble, []string{"bearer-auth"})
			So(resp.Data.Rules["reveal-auth"].Error, ShouldBeEmpty)
		})

		Convey("未持有字段明文查看权限时 crypto.reveal 取不到明文", func() {
			// 仅授权 reqHdrCookie，未授权 reqHdrAuthorization：
			// dry-run 不得凭规则 dry-run 权限读取请求体密文背后的明文
			user := newTagRuleTestUser()
			enforcer := newTagRuleAuthzEnforcer(user, "plaintext:crypto:http-transport:reqHdrCookie")
			restricted := setupTagRuleTestRouterWithAuthz(db, engine, user, enforcer)
			m, err := crypto.ModeForField(&network.HttpTransport{}, "reqHdrAuthorization", "json")
			So(err, ShouldBeNil)
			ciphertext, err := m.Encrypt([]byte("Bearer demo-token"))
			So(err, ShouldBeNil)
			w := doTagRuleRequest(restricted, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": httpTransportTypeKey,
				"name":  "reveal-auth-denied",
				"rego": `package zki

tags contains "bearer-auth" if {
	startswith(crypto.reveal("reqHdrAuthorization"), "Bearer ")
}`,
				"input": map[string]any{
					"reqHdrAuthorization": base64.StdEncoding.EncodeToString(ciphertext),
				},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			// 被过滤字段在秘密表中缺失，reveal 返回空串：规则体不满足且不报错
			So(resp.Data.Tags, ShouldBeEmpty)
			So(resp.Data.Rules["reveal-auth-denied"].Error, ShouldBeEmpty)
		})

		Convey("缺少规则名时以占位名兜底并正常评估", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": tagRuleModel,
				"rego":  tagRuleValidRego,
				"input": map[string]any{"method": "POST"},
			})
			// dry-run 面向草稿阶段，规则可能尚未命名，name 允许为空，经 defaults 库以 "draft" 兜底
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Tags, ShouldResemble, []string{"admin-login"})
			So(resp.Data.Rules, ShouldContainKey, "draft")
		})

		Convey("语法非法的候选规则返回校验错误且不评估", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": tagRuleModel,
				"name":  "bad",
				"rego":  "package zki\n\ntags contains if {",
				"input": map[string]any{"method": "POST"},
			})
			// 候选规则语法非法导致编译失败，走 invalidTagRuleError（HTTP 400 + CodeTagRuleInvalid），
			// 不产出评估结果且不泄露错误堆栈
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleInvalid)
		})

		Convey("缺少 rego 被拒绝", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": tagRuleModel,
				"input": map[string]any{"method": "POST"},
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("违反契约（非 zki 包）的候选规则被拒绝，与写路径校验语义一致", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/single/dry-run", map[string]any{
				"model": tagRuleModel,
				"name":  "other-package",
				"rego":  "package other\n\ntags contains \"x\" if {\n\tinput.method == \"POST\"\n}",
				"input": map[string]any{"method": "POST"},
			})
			// 契约不满足（包名非 zki）走公共 Rego 校验失败，返回 400 + CodeTagRuleInvalid
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleInvalid)
		})
	})
}

// TestTagRuleDryRunGroup 规则组 dry-run 接口对候选规则集合评估输入文档。
// 输出逐规则详情与合并标签，错误仅含消息不泄露堆栈。
func TestTagRuleDryRunGroup(t *testing.T) {
	Convey("测试标签规则规则组 dry-run 接口", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("合法候选规则组命中输入文档并输出逐规则详情", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/group/dry-run", map[string]any{
				"model": tagRuleModel,
				"rules": []map[string]any{
					{"name": "rule-hit", "rego": tagRuleValidRego},
					{"name": "rule-miss", "rego": `package zki

tags contains "miss-tag" if {
    input.method == "DELETE"
}`},
				},
				"input": map[string]any{"method": "POST"},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *TagRuleDryRunOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Tags, ShouldResemble, []string{"admin-login"})
			So(resp.Data.Error, ShouldBeEmpty)
			So(resp.Data.Rules, ShouldContainKey, "rule-hit")
			So(resp.Data.Rules["rule-hit"].Tags, ShouldResemble, []string{"admin-login"})
			So(resp.Data.Rules["rule-hit"].Error, ShouldBeEmpty)
			So(resp.Data.Rules, ShouldContainKey, "rule-miss")
			So(resp.Data.Rules["rule-miss"].Tags, ShouldBeEmpty)
			So(resp.Data.Rules["rule-miss"].Error, ShouldBeEmpty)
		})

		Convey("语法非法的候选规则返回校验错误且不评估", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/group/dry-run", map[string]any{
				"model": tagRuleModel,
				"rules": []map[string]any{
					{"name": "bad", "rego": "package zki\n\ntags contains if {"},
				},
				"input": map[string]any{"method": "POST"},
			})
			// 候选规则语法非法导致组编译失败，走 invalidTagRuleError（HTTP 400 + CodeTagRuleInvalid），
			// 不产出评估结果且不泄露错误堆栈
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleInvalid)
		})

		Convey("空规则列表被拒绝", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/group/dry-run", map[string]any{
				"model": tagRuleModel,
				"rules": []map[string]any{},
				"input": map[string]any{"method": "POST"},
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

// TestTagRuleListGet 列表查询与过滤。
func TestTagRuleListGet(t *testing.T) {
	Convey("测试标签规则列表查询", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)
		createTagRule(t, db, r, "rule-a", tagRuleValidRego)
		createTagRule(t, db, r, "rule-b", "package zki\n\ntags contains \"b\" if {\n\tinput.method == \"GET\"\n}")

		Convey("按名称前缀过滤", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/list", map[string]any{
				"filterBy": map[string]any{
					"name": map[string]any{"action": "pfx", "value": "rule-a"},
				},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *struct {
					Total uint              `json:"total"`
					Items []*TagRuleListOut `json:"items"`
				} `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Data.Total, ShouldEqual, 1)
			So(resp.Data.Items[0].Name, ShouldEqual, "rule-a")
		})

		Convey("列表选项接口返回列与搜索元数据", func() {
			w := doTagRuleRequest(r, http.MethodOptions, "/tag-event/tag-rule/list", nil)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Data *views.ListMeta `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(len(resp.Data.OrderBy), ShouldEqual, 2)
			So(len(resp.Data.FilterBy), ShouldBeGreaterThan, 0)
			So(len(resp.Data.Headers), ShouldBeGreaterThan, 0)
		})
	})
}

// TestTagRuleInvalidateAfterWrite 写路径后本地引擎缓存被失效。
// 缓存失效经统一配置变更总线承载：写路径发布 ScopeTagRule 变更信号，
// 已绑定该域的进程在发布前同步收敛本地引擎缓存（未注入总线时不失效，见 setupTagRuleTestRouter）。
func TestTagRuleInvalidateAfterWrite(t *testing.T) {
	Convey("测试写路径后引擎缓存失效", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		bus := hotsync.New(nil, newTagRuleTestLogger(), "tag-rule-test", "web")
		So(bus.Bind(hotsync.NewBinding(hotsync.ScopeTagRule, engine)), ShouldBeNil)
		r := setupTagRuleTestRouterWithBus(db, engine, bus)
		createTagRule(t, db, r, "rule-cache", tagRuleValidRego)

		// 首次识别命中 rule-cache，并填充组编译缓存
		first, err := engine.RecognizeWithDetail(t.Context(), &tagRuleTargetModel{Tenant: "default", Method: "POST"})
		So(err, ShouldBeNil)
		So(first.Tags, ShouldResemble, []string{"admin-login"})

		// 经接口新增同组规则后，引擎应重新按 DB 最新规则编译
		w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
			"name":    "rule-cache-2",
			"model":   tagRuleModel,
			"rego":    "package zki\n\ntags contains \"admin-cache\" if {\n\tinput.method == \"POST\"\n}",
			"enabled": true,
		})
		So(w.Code, ShouldEqual, http.StatusOK)

		second, err := engine.RecognizeWithDetail(t.Context(), &tagRuleTargetModel{Tenant: "default", Method: "POST"})
		So(err, ShouldBeNil)
		So(second.Tags, ShouldResemble, []string{"admin-cache", "admin-login"})
	})
}

// TestTagRuleCreateRuntimeInvalidRejected 第二层运行期样例校验失败的规则被拒绝落库。
func TestTagRuleCreateRuntimeInvalidRejected(t *testing.T) {
	Convey("测试运行期样例校验的拒绝逻辑", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		// 预置一条 HttpTransport 验证样例（已注册模型），字段类型与真实模型一致；
		// 禁用与迁移种子同名的 browser-post（002_fixtures.sql 已种入 default 租户），
		// 避免撞 uq_tag_rule_samples_tenant_name_model_name 唯一约束
		targetType, err := utils.TypeKey(&network.HttpTransport{})
		So(err, ShouldBeNil)
		sample := &tag.TagRuleSample{
			TenantName: "default",
			Model:      models.TaggableModelKey(targetType),
			Name:       "runtime-spec-sample",
			Input: datatypes.JSON(`{
				"tenant": "default",
				"method": "POST",
				"path": "/v1/orders",
				"reqHdrUserAgent": "Mozilla/5.0",
				"reqHdrContentLength": 42
			}`),
			Description: "test sample",
		}
		So(db.Create(sample).Error, ShouldBeNil)

		Convey("运行期报错的规则创建被拒绝并返回错误码 1202", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "runtime-bad",
				"model":   targetType,
				"rego":    "package zki\n\ntags contains \"oops\" if {\n\tcount(input.reqHdrContentLength) > 10\n}",
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int    `json:"code"`
				Summary string `json:"summary"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeTagRuleRuntimeInvalid)
		})

		Convey("运行期合法的规则创建成功", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "runtime-ok",
				"model":   targetType,
				"rego":    "package zki\n\ntags contains \"post\" if {\n\tinput.method == \"POST\"\n}",
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
		})
	})
}

// TestTagRuleCreateModelNotRegisteredRejected 未注册目标模型的规则创建被拒绝（请求体校验，错误码 1002）。
// 目标模型取值来自枚举类 tagRuleModel（条目即 tagengine 注册表），未注册模型在绑定阶段即被拒绝。
func TestTagRuleCreateModelNotRegisteredRejected(t *testing.T) {
	Convey("测试未注册目标模型的拒绝逻辑", t, func() {
		db := createTagRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		engine := tagengine.NewEngine(db, newTagRuleTestLogger())
		r := setupTagRuleTestRouter(db, engine)

		Convey("未注册模型的规则创建被请求体校验拒绝", func() {
			w := doTagRuleRequest(r, http.MethodPost, "/tag-event/tag-rule/create", map[string]any{
				"name":    "unregistered-model",
				"model":   "unregistered.model.Type",
				"rego":    tagRuleValidRego,
				"enabled": true,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code    int    `json:"code"`
				Summary string `json:"summary"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
		})
	})
}

// TestSensitiveObjectAuthorizer 验证 dry-run 的对象键授权只放行本租户的对象键：
// 键末段以「{tenant}.」开头，解析出的租户必须等于请求租户；键形态不合约定
// （缺租户段、非正文前缀）一律拒绝。
func TestSensitiveObjectAuthorizer(t *testing.T) {
	Convey("dry-run 对象键授权", t, func() {
		c := trafficBodyAuthzContext(middlewares.DefaultTenant)
		authorize := sensitiveObjectAuthorizer(c)

		Convey("本租户的正文与样例对象键放行", func() {
			So(authorize("body/request/"+middlewares.DefaultTenant+".aaa.zkc"), ShouldBeNil)
			So(authorize("body/response/"+middlewares.DefaultTenant+".bbb.zkc"), ShouldBeNil)
			So(authorize("sample/http-transport/x/"+middlewares.DefaultTenant+".reqBody.zkc"), ShouldBeNil)
		})

		Convey("跨租户或不符合约定的对象键被拒", func() {
			So(authorize("body/request/other.aaa.zkc"), ShouldNotBeNil)
			// 旧式无租户段：解析出的段位不是本租户
			So(authorize("body/request/legacyhash.zkc"), ShouldNotBeNil)
			So(authorize("pcap/4444.pcap"), ShouldNotBeNil)
		})
	})
}
