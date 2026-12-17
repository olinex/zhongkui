package http

import (
	"net/url"
	"time"

	"zhongkuisec.com/zhongkui/internal/models"
)

// 协议标识取值来自平台模型层（models.ProtocolHTTP1 / models.ProtocolHTTP2），API 树中协议
// 节点的 Key 只能取这两个值：它们是协议节点的取值空间，也是 HTTP/1.x 与 HTTP/2 两条采集链路
// 的分界——同一路径模板在两者下成为两个独立 API，命中与状态码互不混合。
// 协议标识的合法取值由枚举类 apiProtocol（注册于 internal/models/enum.go）发布：后端按该枚举
// 校验、文案按 key 翻译、前端经枚举注册表解析。
// 常量取值即 ClickHouse protocol 列的存储值，改动会破坏历史数据的可读性，不可更名。

// Transport 表示一条待学习或待匹配的 HTTP 流量数据。
// 它是对原始请求/响应的抽象，API 树通过这些字段逐层构建节点：
// 租户 -> 端点 -> 路径段 -> 协议 -> 方法 -> 状态码 -> 查询参数名/请求头名/响应头名。
type Transport struct {
	// Tenant 是流量所属租户，是建树与匹配的租户分区依据：
	// 根节点下先按租户精确匹配租户节点，不命中的租户不会回退到其它租户的子树。
	// 调用方必须保证其非空（识别与学习入口统一校验），树内部不再重复判断。
	Tenant string
	// Protocol 是流量所属协议标识，取 models.ProtocolHTTP1 或 models.ProtocolHTTP2，不允许为空。
	// HTTP/1.x 采集链路的适配层固定填 http1，HTTP/2 采集链路的适配层固定填 http2；
	// 树按协议分批隔离，协议不匹配即视为未识别，不跨协议回退。
	Protocol models.Protocol
	// Method 是 HTTP 请求方法，如 GET、POST、PUT 等。
	Method models.HTTPMethod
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

// protocolKey 返回流量的协议节点 Key。
// 协议标识必须由适配层显式给出；空值统一按 models.ProtocolHTTP1 处理，使 HTTP/1.x 适配层
// 在补齐显式赋值前仍落到同一个协议子树，树结构不会因空值另立子树。
func (t *Transport) protocolKey() models.Protocol {
	if t.Protocol == "" {
		return models.ProtocolHTTP1
	}
	return t.Protocol
}
