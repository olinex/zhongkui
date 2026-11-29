package middlewares

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/manager/metaroute"
	"zhongkuisec.com/zhongkui/internal/manager/response"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// newTestAuthorizeEnforcer 基于内存 adapter 创建 Casbin enforcer（使用 base.RbacModel）。
// 与 provider/rbac.go 使用同一模型定义，仅以内存策略代替数据库 adapter，
// 便于在中间件单测中自由注入/清空策略。
func newTestAuthorizeEnforcer() *casbin.SyncedEnforcer {
	mdl, err := model.NewModelFromString(base.RbacModel)
	if err != nil {
		panic("failed to create rbac model: " + err.Error())
	}
	enforcer, err := casbin.NewSyncedEnforcer(mdl)
	if err != nil {
		panic("failed to create rbac enforcer: " + err.Error())
	}
	return enforcer
}

// newTestUser 构造注入上下文所需的测试用户（随机 UnionID）
func newTestUser() *core.User {
	return &core.User{UnionID: serializer.NewHexUUIDv4()}
}

// setupAuthorizeTestRouter 构造用于授权中间件测试的 Gin 路由。
// 中间件链：注入 policy / namespace / user → RbacPolicyAuthorizeMiddleware → 处理函数；
// 同时注入 Localizer / Translator / Logger，支撑 AbortWithGinH 与授权失败日志。
func setupAuthorizeTestRouter(enforcer *casbin.SyncedEnforcer, user *core.User, namespace string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(response.LocalizerCtxName, newTestLocalizer())
		c.Set(response.TranslatorCtxName, newTestTranslator())
		if logger, err := logging.NewDebugLogger(); err == nil {
			c.Set(LoggerCtxName, &ApiLogger{logger: logger})
		}
		c.Next()
	})
	router.Use(RbacPolicyMiddleware(enforcer))
	router.Use(func(c *gin.Context) {
		c.Set(NamespaceCtxName, namespace)
		c.Next()
	})
	router.Use(func(c *gin.Context) {
		c.Set(UserCtxName, user)
		c.Next()
	})
	router.Use(RbacPolicyAuthorizeMiddleware())
	router.POST("/test/get", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})
	// 元信息路由：模拟 views.RegisterApi 的登记动作后，OPTIONS 应仅认证放行。
	metaroute.Mark("/test/meta")
	router.OPTIONS("/test/meta", func(c *gin.Context) {
		c.String(http.StatusOK, "meta")
	})
	// 误把业务处理器挂到 OPTIONS 且未登记：必须与普通请求一样走完整鉴权。
	router.OPTIONS("/test/business", func(c *gin.Context) {
		c.String(http.StatusOK, "business")
	})
	return router
}

// TestAuthorize 测试 Authorize 动态授权函数
func TestAuthorize(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("测试 Authorize 动态授权函数", t, func() {
		Convey("当请求缺失命名空间时应返回命名空间错误", func() {
			enforcer := newTestAuthorizeEnforcer()
			user := newTestUser()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set(RbacPolicyCtxName, enforcer)
			c.Set(UserCtxName, user)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/test/get", nil)
			_, span := StartMiddlewareSpan(c, "test-authorize")
			defer span.End()

			err := Authorize(c, span)
			So(err, ShouldEqual, response.ErrNampspaceDoesNotExist)
		})

		Convey("当请求路径为空时应返回空白路径错误", func() {
			enforcer := newTestAuthorizeEnforcer()
			user := newTestUser()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set(RbacPolicyCtxName, enforcer)
			c.Set(NamespaceCtxName, base.DefaultNamespace)
			c.Set(UserCtxName, user)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/test/get", nil)
			_, span := StartMiddlewareSpan(c, "test-authorize")
			defer span.End()

			err := Authorize(c, span)
			So(err, ShouldEqual, response.ErrAuthorizeBlankFullPath)
		})

		Convey("当请求缺失用户时应返回用户错误", func() {
			enforcer := newTestAuthorizeEnforcer()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set(RbacPolicyCtxName, enforcer)
			c.Set(NamespaceCtxName, base.DefaultNamespace)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/test/get", nil)
			_, span := StartMiddlewareSpan(c, "test-authorize")
			defer span.End()

			err := Authorize(c, span)
			So(err, ShouldNotBeNil)
			So(err, ShouldEqual, response.ErrUserNotExist)
		})
		Convey("已登记的 OPTIONS 元信息路由应仅认证放行", func() {
			router := setupAuthorizeTestRouter(newTestAuthorizeEnforcer(), newTestUser(), base.DefaultNamespace)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodOptions, "/test/meta", nil)
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "meta")
		})

		Convey("未登记的 OPTIONS 路由不得绕过授权", func() {
			router := setupAuthorizeTestRouter(newTestAuthorizeEnforcer(), newTestUser(), base.DefaultNamespace)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodOptions, "/test/business", nil)
			router.ServeHTTP(w, req)

			// 无策略 → 403，证明门禁不是按方法一律放行
			So(w.Code, ShouldEqual, http.StatusForbidden)
		})
	})
}

// TestRbacPolicyAuthorizeMiddleware 测试 RbacPolicyAuthorizeMiddleware 中间件
func TestRbacPolicyAuthorizeMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("测试 RbacPolicyAuthorizeMiddleware 中间件", t, func() {
		Convey("拥有权限点的用户应通过授权并到达处理函数", func() {
			enforcer := newTestAuthorizeEnforcer()
			user := newTestUser()
			userID := user.UnionID.String()
			groupKey := core.GroupKey(base.SystemNamespace, base.DefaultGroup)
			// 系统用户组策略物化在 "*"，成员关系命名空间为 "*"，在任意命名空间生效
			_, err := enforcer.AddPolicy(groupKey, "api:/test/get", http.MethodPost, base.WideMatchLabel, base.EffectAllow)
			So(err, ShouldBeNil)
			_, err = enforcer.AddGroupingPolicy(userID, groupKey, base.WideMatchLabel)
			So(err, ShouldBeNil)

			router := setupAuthorizeTestRouter(enforcer, user, base.DefaultNamespace)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodPost, "/test/get", nil)
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
			So(w.Body.String(), ShouldEqual, "ok")
		})

		Convey("无权限点的用户应被拒绝并返回 403", func() {
			enforcer := newTestAuthorizeEnforcer()
			user := newTestUser()
			// 未添加任何策略与分组规则

			router := setupAuthorizeTestRouter(enforcer, user, base.DefaultNamespace)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodPost, "/test/get", nil)
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusForbidden)

			var body map[string]any
			So(json.Unmarshal(w.Body.Bytes(), &body), ShouldBeNil)
			So(body["code"], ShouldEqual, float64(response.CodeAuthorizeFailed))
		})

		Convey("HTTP 方法不匹配时应被拒绝", func() {
			enforcer := newTestAuthorizeEnforcer()
			user := newTestUser()
			userID := user.UnionID.String()
			groupKey := core.GroupKey(base.SystemNamespace, base.DefaultGroup)
			// 仅授予 POST，请求 GET 应失败
			_, err := enforcer.AddPolicy(groupKey, "api:/test/get", http.MethodPost, base.WideMatchLabel, base.EffectAllow)
			So(err, ShouldBeNil)
			_, err = enforcer.AddGroupingPolicy(userID, groupKey, base.WideMatchLabel)
			So(err, ShouldBeNil)

			router := setupAuthorizeTestRouter(enforcer, user, base.DefaultNamespace)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodGet, "/test/get", nil)
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusForbidden)
		})

		Convey("其他命名空间的策略与成员关系不应放行默认命名空间请求", func() {
			enforcer := newTestAuthorizeEnforcer()
			user := newTestUser()
			userID := user.UnionID.String()
			groupKey := core.GroupKey("tenant-a", "ops")
			_, err := enforcer.AddPolicy(groupKey, "api:/test/get", http.MethodPost, "tenant-a", base.EffectAllow)
			So(err, ShouldBeNil)
			// 用户组与成员关系都在 tenant-a，请求 default 命名空间应被拒绝
			_, err = enforcer.AddGroupingPolicy(userID, groupKey, "tenant-a")
			So(err, ShouldBeNil)

			router := setupAuthorizeTestRouter(enforcer, user, base.DefaultNamespace)
			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodPost, "/test/get", nil)
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusForbidden)
		})

		Convey("租户用户组策略在本命名空间内应放行", func() {
			enforcer := newTestAuthorizeEnforcer()
			user := newTestUser()
			userID := user.UnionID.String()
			groupKey := core.GroupKey("tenant-a", "ops")
			_, err := enforcer.AddPolicy(groupKey, "api:/test/get", http.MethodPost, "tenant-a", base.EffectAllow)
			So(err, ShouldBeNil)
			_, err = enforcer.AddGroupingPolicy(userID, groupKey, "tenant-a")
			So(err, ShouldBeNil)

			router := setupAuthorizeTestRouter(enforcer, user, "tenant-a")
			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodPost, "/test/get", nil)
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("系统用户组（nsp=*）应在任意命名空间放行", func() {
			enforcer := newTestAuthorizeEnforcer()
			user := newTestUser()
			userID := user.UnionID.String()
			groupKey := core.GroupKey(base.SystemNamespace, base.AdminGroup)
			_, err := enforcer.AddPolicy(groupKey, "api:/test/get", http.MethodPost, base.WideMatchLabel, base.EffectAllow)
			So(err, ShouldBeNil)
			_, err = enforcer.AddGroupingPolicy(userID, groupKey, base.WideMatchLabel)
			So(err, ShouldBeNil)

			router := setupAuthorizeTestRouter(enforcer, user, "tenant-a")
			w := httptest.NewRecorder()
			req, _ := http.NewRequest(http.MethodPost, "/test/get", nil)
			router.ServeHTTP(w, req)

			So(w.Code, ShouldEqual, http.StatusOK)
		})
	})
}

// TestStaticAuthorize 测试 StaticAuthorize 静态授权函数
func TestStaticAuthorize(t *testing.T) {
	gin.SetMode(gin.TestMode)

	Convey("测试 StaticAuthorize 静态授权函数", t, func() {
		Convey("拥有静态权限点的用户应授权成功", func() {
			enforcer := newTestAuthorizeEnforcer()
			user := newTestUser()
			userID := user.UnionID.String()
			groupKey := core.GroupKey(base.SystemNamespace, base.DefaultGroup)
			_, err := enforcer.AddPolicy(groupKey, "plaintext:crypto:http-transport:reqHdrCookie", base.ActionRead, base.WideMatchLabel, base.EffectAllow)
			So(err, ShouldBeNil)
			_, err = enforcer.AddGroupingPolicy(userID, groupKey, base.WideMatchLabel)
			So(err, ShouldBeNil)

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set(RbacPolicyCtxName, enforcer)
			c.Set(UserCtxName, user)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/plaintext/crypto", nil)
			_, span := StartMiddlewareSpan(c, "test-static-authorize")
			defer span.End()

			err = StaticAuthorize(
				c, span, base.DefaultNamespace,
				"plaintext:crypto:http-transport:reqHdrCookie", base.ActionRead,
			)
			So(err, ShouldBeNil)
		})

		Convey("无静态权限点的用户应授权失败", func() {
			enforcer := newTestAuthorizeEnforcer()
			user := newTestUser()

			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Set(RbacPolicyCtxName, enforcer)
			c.Set(UserCtxName, user)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/plaintext/crypto", nil)
			_, span := StartMiddlewareSpan(c, "test-static-authorize")
			defer span.End()

			err := StaticAuthorize(
				c, span, base.DefaultNamespace,
				"plaintext:crypto:http-transport:reqHdrCookie", base.ActionRead,
			)
			So(err, ShouldEqual, response.ErrAuthorizeFailed)
		})
	})
}
