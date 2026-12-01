// 本文件是「OPTIONS 元信息路由」的门禁测试。
//
// 授权中间件对 OPTIONS 只做认证、不做 RBAC 校验（权限点只有 web:{FullPath} + POST）。
// 该放行必须严格限定在「接口元信息路由」上，否则一旦有人把业务处理器挂到 OPTIONS，
// 就会绕过授权形成越权入口。故此处锁定三条不变量：
//   - 每个 OPTIONS 路由的处理函数必须来自 views 包的元信息处理器；
//   - 每个 OPTIONS 路由都必须经 RegisterApi / RegisterListApi 登记到 metaroute；
//   - 元信息处理器不得绑定到 OPTIONS 之外的方法。
//
// 路由装配复用与在线一致的 registerViewRoutes，避免两份清单漂移。
package manager

import (
	// 标准库
	"net/http"
	"strings"
	"testing"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/manager/metaroute"
)

// metadataHandlerMarker 是元信息处理器函数名中必然出现的标识（structMetaHandler /
// listMetaHandler / StructMetaGinHandler / ListMetaGinHandler）。
const metadataHandlerMarker = "MetaHandler"

// viewsPackageMarker 是元信息处理器所属包路径的标识，防止其它包的同名函数蒙混过关。
const viewsPackageMarker = "internal/manager/views."

// TestOptionsRoutesAreMetadataOnly 校验 OPTIONS 路由只能是接口元信息路由。
func TestOptionsRoutesAreMetadataOnly(t *testing.T) {
	engine, rc := newOfflineRegisterContext()
	registerViewRoutes(rc)

	optionsRoutes := make(map[string]struct{})
	for _, route := range engine.Routes() {
		// gin 的 RouteInfo.Handler 即处理函数的完整函数名（含包路径与泛型实参）。
		name := route.Handler
		isMetadataHandler := strings.Contains(name, viewsPackageMarker) &&
			strings.Contains(name, metadataHandlerMarker)

		if route.Method == http.MethodOptions {
			optionsRoutes[route.Path] = struct{}{}
			if !isMetadataHandler {
				t.Errorf(
					"OPTIONS %s 的处理函数不是接口元信息处理器：%s\n"+
						"OPTIONS 会被 Authorize 仅认证放行，禁止在 OPTIONS 上挂业务处理器；"+
						"业务接口请改用 POST 并注册权限点",
					route.Path, name,
				)
			}
			if !metaroute.IsMarked(route.Path) {
				t.Errorf(
					"OPTIONS %s 未在 metaroute 登记：Authorize 会按普通请求做 RBAC 校验，元信息接口将返回 403；"+
						"请改用 views.RegisterApi / RegisterListApi 注册",
					route.Path,
				)
			}
			continue
		}

		if isMetadataHandler {
			t.Errorf(
				"%s %s 绑定了接口元信息处理器：元信息处理器只能注册在 OPTIONS 上",
				route.Method, route.Path,
			)
		}
	}

	if len(optionsRoutes) == 0 {
		t.Fatal("未发现任何 OPTIONS 元信息路由，路由装配可能失败")
	}

	for _, path := range metaroute.Snapshot() {
		if _, ok := optionsRoutes[path]; !ok {
			t.Errorf("metaroute 登记的路径 %s 没有对应的 OPTIONS 路由（陈旧登记）", path)
		}
	}
}
