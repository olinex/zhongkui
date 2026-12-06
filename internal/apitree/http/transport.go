package http

import (
	"net/url"
	"time"
)

// Transport 表示一条待学习或待匹配的 HTTP 流量数据。
// 它是对原始请求/响应的抽象，API 树通过这些字段逐层构建节点：
// 租户 -> 端点 -> 路径段 -> 方法 -> 状态码 -> 查询参数名/请求头名/响应头名。
type Transport struct {
	// Tenant 是流量所属租户，是建树与匹配的租户分区依据：
	// 根节点下先按租户精确匹配租户节点，不命中的租户不会回退到其它租户的子树。
	// 调用方必须保证其非空（识别与学习入口统一校验），树内部不再重复判断。
	Tenant string
	// Method 是 HTTP 请求方法，如 GET、POST、PUT 等。
	Method string
	// UrlParsed 是解析后的请求 URL，用于提取端点、路径段和查询参数名。
	UrlParsed *url.URL
	// StatusCode 是 HTTP 响应状态码，如 200、404 等。
	StatusCode uint64
	// ReqHeaderNames、RspHeaderNames 是请求头名、响应头名列表。
	// 只有头名参与建树（作为名称集合节点的变体），取值不影响树的生长与命中，故不保留。
	ReqHeaderNames, RspHeaderNames []string
	// ReqTime 是请求发生时间，用于记录节点的创建时间和最后命中时间。
	ReqTime time.Time
}
