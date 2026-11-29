// Package metaroute 登记「接口元信息（OPTIONS）路由」的声明路径。
//
// 授权中间件对 OPTIONS 请求只做认证、不做 RBAC 校验（权限点只有 api:{FullPath} + POST，
// OPTIONS 不注册权限模板）。为避免有人把业务处理器挂到 OPTIONS 上、从而绕过授权，
// 该放行必须限定在「元信息路由」范围内：views.RegisterApi / RegisterListApi 在注册
// OPTIONS 元信息路由时调用 Mark 登记路径，Authorize 仅对已登记的路径放行；
// 未登记的 OPTIONS 请求按普通请求走完整鉴权（fail-closed）。
//
// 登记集合是进程内只写一次的路由声明，读取发生在请求期，故用读写锁保护。
package metaroute

import (
	"sort"
	"sync"
)

var (
	// mu 保护 paths 的并发读写。
	mu sync.RWMutex
	// paths 已登记的元信息路由完整路径集合。
	paths = make(map[string]struct{})
)

// Mark 登记一条元信息路由的完整路径（幂等）。
//
// 参数:
//   - fullPath: 含 /api/v1 前缀与 :param 占位符的完整路径
func Mark(fullPath string) {
	if fullPath == "" {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	paths[fullPath] = struct{}{}
}

// IsMarked 报告指定完整路径是否已登记为元信息路由。
//
// 参数:
//   - fullPath: 请求命中的完整路由路径（gin 的 c.FullPath()）
//
// 返回值:
//   - bool: true 表示该路径的 OPTIONS 只返回接口元信息，可仅认证放行
func IsMarked(fullPath string) bool {
	if fullPath == "" {
		return false
	}
	mu.RLock()
	defer mu.RUnlock()
	_, ok := paths[fullPath]
	return ok
}

// Snapshot 返回当前已登记的全部路径，按字典序排序，供守卫测试比对。
//
// 返回值:
//   - []string: 已登记的元信息路由完整路径
func Snapshot() []string {
	mu.RLock()
	defer mu.RUnlock()
	out := make([]string, 0, len(paths))
	for path := range paths {
		out = append(out, path)
	}
	sort.Strings(out)
	return out
}
