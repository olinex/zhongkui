package feedbackloop

import (
	// 标准库
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	// 第三方
	"github.com/gin-gonic/gin"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
)

// feedbackLoopRoutePaths 是 /api/v1/feedback-loop 下全部业务接口路径（不含 OPTIONS）。
var feedbackLoopRoutePaths = []string{
	"/api/v1/feedback-loop/feedback/list",
	"/api/v1/feedback-loop/feedback/create",
	"/api/v1/feedback-loop/feedback/subjects",
	"/api/v1/feedback-loop/metrics/catalog",
	"/api/v1/feedback-loop/metrics/rollups/list",
}

// registerFeedbackLoopTestRoutes 在独立引擎上注册反馈闭环路由（静态依赖取零值：
// 处理器只在请求期读取依赖），并返回注册后的引擎。
func registerFeedbackLoopTestRoutes(t *testing.T) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// 访问控制链在注册期只被展开，空链即可覆盖路由表形态。
	RegisterRoutes(engine.Group("/api/v1"), views.Deps{}, views.AccessControl{Tenant: views.NewChain()})
	return engine
}

// TestRoutesAndOptionsRegistered 守卫路由注册：每个业务接口都必须同时注册 POST 与
// OPTIONS（元信息）路由，避免前端自省 404 或接口漏挂。
func TestRoutesAndOptionsRegistered(t *testing.T) {
	engine := registerFeedbackLoopTestRoutes(t)

	registered := make(map[string]map[string]struct{}, len(feedbackLoopRoutePaths))
	for _, route := range engine.Routes() {
		methods, ok := registered[route.Path]
		if !ok {
			methods = make(map[string]struct{}, 2)
			registered[route.Path] = methods
		}
		methods[route.Method] = struct{}{}
	}

	for _, path := range feedbackLoopRoutePaths {
		methods, ok := registered[path]
		if !ok {
			t.Errorf("路由未注册：%s", path)
			continue
		}
		if _, ok := methods[http.MethodPost]; !ok {
			t.Errorf("路由缺少 POST 方法：%s", path)
		}
		if _, ok := methods[http.MethodOptions]; !ok {
			t.Errorf("路由缺少 OPTIONS 元信息：%s", path)
		}
	}
}

// TestRBACTemplatesCoverFeedbackLoopRoutes 守卫权限模板一致性：每个业务接口都必须在
// fixtures 的 rbac_policy_templates 中存在 (target=web:{FullPath}, action=POST, scope=tenant)
// 模板行，且路径（含 :id 占位符）逐字一致；否则该接口无法被授予任何角色。
func TestRBACTemplatesCoverFeedbackLoopRoutes(t *testing.T) {
	registerFeedbackLoopTestRoutes(t)

	fixtures, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "migrations", "core", "002_fixtures.sql"))
	if err != nil {
		t.Fatalf("读取权限模板 fixtures 失败：%v", err)
	}
	content := string(fixtures)
	for _, path := range feedbackLoopRoutePaths {
		want := "('web:" + path + "', 'POST', 'tenant')"
		if !strings.Contains(content, want) {
			t.Errorf("权限模板缺少 %s", want)
		}
	}
}
