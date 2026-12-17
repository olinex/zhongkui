// Package traffic 提供流量审计域（IPv4-TCP / IPv6-TCP / HTTP 传输 / 网络栈）的 API 处理器与
// 视图 In/Out 结构体。
//
// RegisterRoutes 注册 /api/v1/traffic 原始流量审计接口路由。
// 只读查询 raw 库（ClickHouse）中的原始流量数据。
// 四种数据类型（ipv4-tcp / ipv6-tcp / http-transport / http2-transport）的数据结构与业务逻辑差异较大，
// 拆分为多组独立路由各自演进；认证 / RBAC / raw 库 / S3 / 租户等公共中间件挂在父组上继承。
// 每组仅提供：
//   - POST /list      分页查询流量全字段（payload/body 已转存 S3，单条返回字节量可控）
//   - POST /detail    按中间件租户 + id 查询单条全字段记录（行详情/收藏样例/堆栈下钻用）
//
// 三种流量数据均带行唯一 ID（uuid），列表投影后仅返回可见列 + id，
// 行详情、收藏样例、堆栈下钻等消费方经 detail 接口按中间件租户 + id 补齐全量字段；
// 加密字段以 base64 密文、S3 body 以对象键形式返回，
// 明文查看走全局通用接口 /api/v1/plaintext/crypto 与 /api/v1/plaintext/s3（见 plaintext.go）。
package traffic

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
)

// RegisterRoutes 注册 /api/v1/traffic 原始流量审计接口路由。
func RegisterRoutes(group *gin.RouterGroup, deps views.Deps, access views.AccessControl) {
	trafficGroup := group.Group(
		"/traffic", // 流量审计接口路径前缀
		// 统一访问控制链：租户提取 → 租户校验 → 认证（租户范围内）→ RBAC → 授权
		access.Tenant...,
	)

	// ========== IPv4 TCP 包：/api/v1/traffic/ipv4-tcp ==========
	{
		ipv4TcpGroup := trafficGroup.Group("/ipv4-tcp")
		// 流量列表查询 - 分页查询 IPv4 TCP 包全字段
		ipv4TcpGroup.POST("/list", views.Bind(deps, Ipv4TcpListGet))
		// 流量列表元信息
		views.RegisterListApi[*views.Ipv4TcpListGetSearchIn, *Ipv4TcpListGetListItemOut](ipv4TcpGroup, "/list", "流量列表查询 - 分页查询 IPv4 TCP 包全字段",
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.ipv4.list",
				Domain:    "traffic",
				Intent:    "查询 IPv4 TCP 流量列表",
				Entities:  []string{"packet_ipv4_tcps"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 行详情查询 - 按中间件租户 + id 返回单条全字段记录
		ipv4TcpGroup.POST("/detail", views.Bind(deps, Ipv4TcpDetailGet))
		// 行详情元信息
		views.RegisterApi(ipv4TcpGroup, "/detail", "行详情查询 - 按中间件租户 + id 返回单条全字段记录",
			views.WithMethod(http.MethodPost, views.WithBodyInput[Ipv4TcpDetailGetIn](), views.WithBodyOutput[Ipv4TcpListGetListItemOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.ipv4.detail",
				Domain:    "traffic",
				Intent:    "查看单条 IPv4 TCP 流量的全字段详情",
				Entities:  []string{"packet_ipv4_tcps"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}

	// ========== IPv6 TCP 包：/api/v1/traffic/ipv6-tcp ==========
	{
		ipv6TcpGroup := trafficGroup.Group("/ipv6-tcp")
		// 流量列表查询 - 分页查询 IPv6 TCP 包全字段
		ipv6TcpGroup.POST("/list", views.Bind(deps, Ipv6TcpListGet))
		// 流量列表元信息
		views.RegisterListApi[*views.Ipv6TcpListGetSearchIn, *Ipv6TcpListGetListItemOut](ipv6TcpGroup, "/list", "流量列表查询 - 分页查询 IPv6 TCP 包全字段",
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.ipv6.list",
				Domain:    "traffic",
				Intent:    "查询 IPv6 TCP 流量列表",
				Entities:  []string{"packet_ipv6_tcps"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 行详情查询 - 按中间件租户 + id 返回单条全字段记录
		ipv6TcpGroup.POST("/detail", views.Bind(deps, Ipv6TcpDetailGet))
		// 行详情元信息
		views.RegisterApi(ipv6TcpGroup, "/detail", "行详情查询 - 按中间件租户 + id 返回单条全字段记录",
			views.WithMethod(http.MethodPost, views.WithBodyInput[Ipv6TcpDetailGetIn](), views.WithBodyOutput[Ipv6TcpListGetListItemOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.ipv6.detail",
				Domain:    "traffic",
				Intent:    "查看单条 IPv6 TCP 流量的全字段详情",
				Entities:  []string{"packet_ipv6_tcps"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}

	// ========== HTTP 传输：/api/v1/traffic/http-transport ==========
	{
		httpTransportGroup := trafficGroup.Group("/http-transport")
		// 流量列表查询 - 分页查询 HTTP 传输全字段
		httpTransportGroup.POST("/list", views.Bind(deps, HttpTransportListGet))
		// 流量列表元信息
		views.RegisterListApi[*views.HttpTransportListGetSearchIn, *HttpTransportListGetListItemOut](httpTransportGroup, "/list", "流量列表查询 - 分页查询 HTTP 传输全字段",
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.list",
				Domain:    "traffic",
				Intent:    "查询 HTTP 流量列表（按时间、主机、路径、方法等筛选）",
				Entities:  []string{"http_transports"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 行详情查询 - 按中间件租户 + id 返回单条全字段记录
		httpTransportGroup.POST("/detail", views.Bind(deps, HttpTransportDetailGet))
		// 行详情元信息
		views.RegisterApi(httpTransportGroup, "/detail", "行详情查询 - 按中间件租户 + id 返回单条全字段记录",
			views.WithMethod(http.MethodPost, views.WithBodyInput[HttpTransportDetailGetIn](), views.WithBodyOutput[HttpTransportListGetListItemOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.detail",
				Domain:    "traffic",
				Intent:    "查看单条 HTTP 流量的全字段详情",
				Entities:  []string{"http_transports"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 关联网络堆栈列表查询 - 以 HttpTransport 的 traceId 分页查询组成该 TCP 流的网络堆栈
		httpTransportGroup.POST("/stack/list", views.Bind(deps, HttpTransportStackListGet))
		// 关联网络堆栈列表元信息
		views.RegisterListApi[*views.NetworkStackListGetSearchIn, *NetworkStackListGetListItemOut](httpTransportGroup, "/stack/list", "关联网络堆栈列表查询 - 以 HttpTransport 的 traceId 分页查询组成该 TCP 流的网络堆栈",
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.stack",
				Domain:    "traffic",
				Intent:    "查询某条流量关联的网络协议栈",
				Entities:  []string{"network_stacks"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}

	// ========== 明文 HTTP/2 流：/api/v1/traffic/http2-transport ==========
	{
		http2TransportGroup := trafficGroup.Group("/http2-transport")
		// 流量列表查询 - 分页查询明文 HTTP/2 流全字段
		http2TransportGroup.POST("/list", views.Bind(deps, Http2TransportListGet))
		// 流量列表元信息
		views.RegisterListApi[*views.Http2TransportListGetSearchIn, *Http2TransportListGetListItemOut](http2TransportGroup, "/list", "流量列表查询 - 分页查询明文 HTTP/2 流全字段",
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.http2.list",
				Domain:    "traffic",
				Intent:    "查询明文 HTTP/2（h2c）流量列表（按时间、authority、路径、方法、状态码等筛选）",
				Entities:  []string{"http2_transports"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 行详情查询 - 按中间件租户 + id 返回单条全字段记录
		http2TransportGroup.POST("/detail", views.Bind(deps, Http2TransportDetailGet))
		// 行详情元信息
		views.RegisterApi(http2TransportGroup, "/detail", "行详情查询 - 按中间件租户 + id 返回单条明文 HTTP/2 流全字段记录",
			views.WithMethod(http.MethodPost, views.WithBodyInput[Http2TransportDetailGetIn](), views.WithBodyOutput[Http2TransportListGetListItemOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.http2.detail",
				Domain:    "traffic",
				Intent:    "查看单条明文 HTTP/2 流的全字段详情",
				Entities:  []string{"http2_transports"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}

	// ========== API 元信息：/api/v1/traffic/api-meta ==========
	{
		apiMetaGroup := trafficGroup.Group("/api-meta")
		// API 元信息列表查询 - 分页查询当前租户已识别的 API 元信息
		apiMetaGroup.POST("/list", views.Bind(deps, ApiMetaListGet))
		// API 元信息列表元信息
		views.RegisterListApi[*views.ApiMetaListGetSearchIn, *ApiMetaListOut](apiMetaGroup, "/list", "API 元信息列表查询 - 分页查询当前租户在 head 快照中的 API 元信息",
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.api-meta.list",
				Domain:    "traffic",
				Intent:    "查看当前租户已识别的 API 元信息列表",
				Entities:  []string{"http_api_meta_head"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 标签统计 - 一次请求返回标签词云与命中热度时序（同一次聚合扫描）
		apiMetaGroup.POST("/tag-stats", views.Bind(deps, ApiMetaTagStatsGet))
		views.RegisterApi(apiMetaGroup, "/tag-stats", "API 元信息标签统计 - 一次返回标签词云与标签命中次数时序热力图",
			views.WithMethod(http.MethodPost, views.WithBodyInput[ApiMetaTagStatsIn](), views.WithBodyOutput[ApiMetaTagStatsOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.api-meta.tag-stats",
				Domain:    "traffic",
				Intent:    "查看某个 API 元信息在时间窗口内的标签分布与命中时序热度",
				Entities:  []string{"tag_summings"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 页面级汇总 - 头部汇总卡片：API 总数、命中总次数、均值 / 最大值与方法数、活跃 API 数
		apiMetaGroup.POST("/summary", views.Bind(deps, ApiMetaSummaryGet))
		// 页面级汇总元信息
		views.RegisterApi(apiMetaGroup, "/summary", "API 元信息页面级汇总 - 返回当前租户 API 总数、命中总次数、平均 / 最大命中次数、HTTP 方法数与最近 24 小时内活跃的 API 数",
			views.WithMethod(http.MethodPost, views.WithBodyOutput[ApiMetaSummaryOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.api-meta.summary",
				Domain:    "traffic",
				Intent:    "查看当前租户 API 元信息的页面级汇总（总数、命中、活跃数）",
				Entities:  []string{"http_api_meta_head"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}

	// ========== 通用维度聚合：/api/v1/traffic/dimension ==========
	{
		dimensionGroup := trafficGroup.Group("/dimension")
		// 通用维度聚合列表 - 按维度分页查询当前租户的维度值命中统计（指纹 / API 共用同一接口）
		dimensionGroup.POST("/list", views.Bind(deps, DimensionListGet))
		// 通用维度聚合列表元信息：显式声明 POST 入参，使自省元信息包含必填 dimension
		views.RegisterListApi[*views.DimensionListGetSearchIn, *DimensionListOut](dimensionGroup, "/list", "通用维度聚合列表 - 按维度分页查询当前租户的维度值命中统计",
			views.WithMethod(http.MethodPost, views.WithBodyInput[views.DimensionListGetSearchIn](), views.WithBodyOutput[*DimensionListOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.dimension.list",
				Domain:    "traffic",
				Intent:    "查询当前租户某个维度下按维度值聚合的命中次数与首次 / 最近命中时间",
				Entities:  []string{"dimension_summings"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
		// 通用维度汇总 - 按维度返回维度值数量与命中总次数
		dimensionGroup.POST("/summary", views.Bind(deps, DimensionSummaryGet))
		// 通用维度汇总元信息
		views.RegisterApi(dimensionGroup, "/summary", "通用维度汇总 - 按维度返回维度值数量与命中总次数，未指定维度时汇总全部已注册维度",
			views.WithMethod(http.MethodPost, views.WithBodyInput[DimensionSummaryIn](), views.WithBodyOutput[DimensionSummaryOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.dimension.summary",
				Domain:    "traffic",
				Intent:    "查看当前租户各维度的维度值数量与命中总次数分布",
				Entities:  []string{"dimension_summings"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}

	// ========== 设备指纹：/api/v1/traffic/fingerprint ==========
	{
		fingerprintGroup := trafficGroup.Group("/fingerprint")
		// 指纹签名标签统计 - 一次请求返回标签词云与命中热度时序（同一次聚合扫描）
		fingerprintGroup.POST("/tag-stats", views.Bind(deps, FingerprintTagStatsGet))
		// 指纹签名标签统计元信息
		views.RegisterApi(fingerprintGroup, "/tag-stats", "设备指纹签名标签统计 - 一次返回某个签名的标签词云与标签命中次数时序热力图",
			views.WithMethod(http.MethodPost, views.WithBodyInput[FingerprintTagStatsIn](), views.WithBodyOutput[FingerprintTagStatsOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.fingerprint.stats",
				Domain:    "traffic",
				Intent:    "查看某个指纹签名在时间窗口内的标签分布与命中时序热度",
				Entities:  []string{"tag_summings"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}

	// ========== API 树：/api/v1/traffic/api-tree ==========
	{
		apiTreeGroup := trafficGroup.Group("/api-tree")
		// API 树子节点查询 - 按父节点懒加载当前租户子树下的直接子节点
		apiTreeGroup.POST("/children", views.Bind(deps, ApiTreeChildrenGet))
		// API 树子节点元信息
		views.RegisterApi(apiTreeGroup, "/children", "API 树子节点查询 - 按父节点懒加载当前租户子树下的直接子节点并标记是否仍有子节点",
			views.WithMethod(http.MethodPost, views.WithBodyInput[ApiTreeChildrenIn](), views.WithBodyOutput[ApiTreeChildrenOut]()),
			views.WithCapability(views.CapabilityMeta{
				ID:        "traffic.api-tree.children",
				Domain:    "traffic",
				Intent:    "按父节点懒加载 API 树的子节点",
				Entities:  []string{"http_api_nodes_head"},
				Access:    capability.AccessRead,
				Invokable: true,
			}),
		)
	}
}
