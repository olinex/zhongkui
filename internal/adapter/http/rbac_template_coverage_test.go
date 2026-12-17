package manager

import (
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// requiresAuthorization 报告某个接口路径是否需要 RBAC 授权。
//
// 仅认证路由：这些路由在注册时不挂载授权中间件，因此不要求权限模板。
// 清单与路由注册保持一致：OPTIONS 由 CORS 处理，用户自助、枚举查询与登录相关接口仅认证。
// 公共接口仅认证或完全公开，其余接口均以 web:{FullPath} + HTTP 方法作为授权权限点。
func requiresAuthorization(path string) bool {
	switch path {
	case "/api/v1/features/list",
		"/api/v1/user/password/login",
		"/api/v1/user/password/forgot",
		"/api/v1/user/password/reset",
		"/api/v1/user/jwt/refresh",
		"/api/v1/user/sign-out",
		"/api/v1/admin/enum/get",
		"/api/v1/admin/enum/list":
		return false
	}
	return !strings.HasPrefix(path, "/api/v1/user/self/")
}

// TestAuthorizedRoutesCoveredByTemplates 守卫「需授权路由 ↔ 权限模板」的一致性：
// 接口目录中每一条需要授权的接口，都必须在 rbac_policy_templates 中存在对应的
// (target=web:{FullPath}, action=HTTP 方法) 模板，否则该接口无法被授予任何角色。
//
// 测试库不可用时由 testdb 自动跳过。
func TestAuthorizedRoutesCoveredByTemplates(t *testing.T) {
	db := testdb.Core(t)

	type templateRow struct {
		Target string
		Action string
	}
	rows := make([]templateRow, 0)
	if err := db.Table("rbac_policy_templates").
		Select("target", "action").
		Scan(&rows).Error; err != nil {
		t.Fatalf("query rbac policy templates: %v", err)
	}
	templates := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		templates[row.Target+"\x00"+row.Action] = struct{}{}
	}

	missing := make([]string, 0)
	for _, descriptor := range CollectApiCatalog() {
		if !requiresAuthorization(descriptor.Path) {
			continue
		}
		key := base.WebPrefix + ":" + descriptor.Path + "\x00" + descriptor.Method
		if _, ok := templates[key]; !ok {
			missing = append(missing, descriptor.Method+" "+descriptor.Path)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("以下需授权接口缺少对应的权限模板：\n%s", strings.Join(missing, "\n"))
	}
}
