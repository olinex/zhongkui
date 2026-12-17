// 本文件实现请求路径形态守卫：在进入任何业务处理器之前拒绝含点段（`.` / `..`）的请求路径。
//
// 为什么需要这一层：路径点段会被「发出方」折叠。浏览器按 URL 解析规则把 /a/b/../c 规范化成
// /a/c 后才发请求，反向代理也会在转发前做同样的事，于是服务端看到的路径与请求方最初书写的
// 路径并不是同一条。对以「路径 + 方法」作为权限点（web:{FullPath}）的系统，这意味着
// 「申请调用的端点」与「实际执行的端点」可能不一致——AI 能力调用、脚本、第三方客户端都可能
// 被这种折叠误导。
//
// 与授权层的关系：Authorize 以 gin 匹配到的路由模板（c.FullPath()）构造权限点，因此点段
// 折叠不会把权限放宽到另一条路由（执行哪条路由就校验哪条路由）。本中间件补的是另一半：
// 让「非规范路径」在边界处直接失败（400），而不是依赖各处理器的路径解析细节，也避免
// 依赖方（代理 / 客户端）的规范化行为成为隐式契约。
package middlewares

import (
	"strings"

	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
)

// CanonicalPathMiddleware 拒绝请求路径中包含 `.` 或 `..` 段（点段）的请求。
//
// 判定对象是 c.Request.URL.Path：net/url 已完成百分号解码，因此 %2e%2e 这类编码形式
// 同样会被识别为点段。合法的「含点」路径（如 /v1.2/list、a.b）不受影响——只拒绝整段
// 恰为 "." 或 ".." 的段。
//
// 返回:
//   - gin.HandlerFunc: 可直接注册到全局中间件链的处理器
func CanonicalPathMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if hasDotSegment(c.Request.URL.Path) {
			response.ErrBadUrlPath.AbortWithGinH(c)
			return
		}
		c.Next()
	}
}

// hasDotSegment 报告路径中是否存在整段为 "." 或 ".." 的点段。
//
// 参数:
//   - path: 已解码的请求路径
//
// 返回:
//   - bool: 存在点段返回 true
func hasDotSegment(path string) bool {
	if path == "" {
		return false
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return true
		}
	}
	return false
}
