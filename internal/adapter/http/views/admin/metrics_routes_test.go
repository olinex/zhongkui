package admin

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

// metricRoutePaths 是 /api/v1/admin/metrics 下全部指标序列接口路径（不含 OPTIONS）。
var metricRoutePaths = []string{
	"/api/v1/admin/metrics/names",
	"/api/v1/admin/metrics/summary",
	"/api/v1/admin/metrics/timeseries",
}

// TestMetricRoutesAndOptionsRegistered 守卫指标序列路由注册：每个接口都必须同时注册 POST 与
// OPTIONS（元信息）路由，避免前端自省 404 或接口漏挂。
func TestMetricRoutesAndOptionsRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	// 访问控制链在注册期只被展开，空链即可覆盖路由表形态。
	RegisterRoutes(engine.Group("/api/v1"), views.Deps{}, views.AccessControl{Tenant: views.NewChain()})

	registered := make(map[string]map[string]struct{}, len(metricRoutePaths))
	for _, route := range engine.Routes() {
		methods, ok := registered[route.Path]
		if !ok {
			methods = make(map[string]struct{}, 2)
			registered[route.Path] = methods
		}
		methods[route.Method] = struct{}{}
	}

	for _, path := range metricRoutePaths {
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

// TestRBACTemplatesCoverMetricRoutes 守卫权限模板一致性：每个指标序列接口都必须在 fixtures
// 的 rbac_policy_templates 中存在 (target=web:{FullPath}, action=POST, scope=...) 模板行。
func TestRBACTemplatesCoverMetricRoutes(t *testing.T) {
	fixtures, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "migrations", "core", "002_fixtures.sql"))
	if err != nil {
		t.Fatalf("读取权限模板 fixtures 失败：%v", err)
	}
	content := string(fixtures)
	for _, path := range metricRoutePaths {
		want := "('web:" + path + "', 'POST', 'tenant')"
		if !strings.Contains(content, want) {
			t.Errorf("权限模板缺少 %s", want)
		}
	}
}
