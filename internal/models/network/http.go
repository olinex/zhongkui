// Package network 提供网络协议数据包的持久化模型与构建器，覆盖以太网 / ARP / IPv4 /
// IPv6 / TCP / UDP 及 HTTP 传输等各层协议头与元数据，供抓包导入、组包与流量审计域复用。
package network

import (
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gopacket/gopacket/layers"
	"gorm.io/datatypes"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/combine"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// objectKey 构造流量正文对象键：{prefix}{tenant}.{内容标识}.{ext}。
// 租户写进文件名前缀，使读取授权只需解析键内租户（见 internal/pkg/s3/key.go），
// 同时保留按类型前缀（body/request/、body/response/）配置桶生命周期规则的能力。
func objectKey(tenant, name string, req bool) string {
	if req {
		return fmt.Sprintf(`%s%s.%s.%s`, s3.BodyRequestPrefix, tenant, name, combine.FileExt)
	}
	return fmt.Sprintf(`%s%s.%s.%s`, s3.BodyResponsePrefix, tenant, name, combine.FileExt)
}

// parseInt32 解析字符串为 int32，解析失败返回 0
func parseInt32(s string) int32 {
	if s == "" {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		return 0
	}
	return int32(v)
}

// parseInt64 解析字符串为 int64，解析失败返回 0
func parseInt64(s string) int64 {
	if s == "" {
		return 0
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return v
}

// decompressRequestBody 根据 HTTP 请求的 Content-Encoding 头部自动解压请求体
// 该方法支持 gzip 压缩格式，其他压缩格式将返回原始请求体
//
// 参数:
//   - req: HTTP 请求对象，包含请求头部和原始请求体
//
// 返回值:
//   - io.ReadCloser: 解压后的请求体读取器，调用者负责关闭
//   - error: 解压过程中发生的错误，如压缩格式不支持或解压失败
//
// 支持的压缩格式:
//   - "gzip": 使用 gzip.NewReader 解压请求体
//   - 其他: 返回原始请求体，不做解压处理
func decompressRequestBody(req *http.Request) (io.ReadCloser, error) {
	switch headerValue(req.Header, base.HdrContentEncoding) {
	case "gzip":
		return gzip.NewReader(req.Body)
	default:
		return req.Body, nil
	}
}

// decompressResponseBody 根据 HTTP 响应的 Content-Encoding 头部自动解压响应体
// 该方法支持 gzip 压缩格式，其他压缩格式将返回原始响应体
//
// 参数:
//   - resp: HTTP 响应对象，包含响应头部和原始响应体
//
// 返回值:
//   - io.ReadCloser: 解压后的响应体读取器，调用者负责关闭
//   - error: 解压过程中发生的错误，如压缩格式不支持或解压失败
//
// 支持的压缩格式:
//   - "gzip": 使用 gzip.NewReader 解压响应体
//   - 其他: 返回原始响应体，不做解压处理
func decompressResponseBody(resp *http.Response) (io.ReadCloser, error) {
	switch headerValue(resp.Header, base.HdrContentEncoding) {
	case "gzip":
		return gzip.NewReader(resp.Body)
	default:
		return resp.Body, nil
	}
}

// HttpBase 表示HTTP基本信息
// 包含HTTP通信的基础网络连接信息，用于标识通信的端点和协议版本
type HttpBase struct {
	// ClientIP 客户端IP地址，发起HTTP请求的源地址
	ClientIP serializer.IPAddr `gorm:"type:IPv6" json:"clientIp"`
	// ClientPort 客户端端口号，发起HTTP请求的源端口
	ClientPort layers.TCPPort `gorm:"type:UInt16 CODEC(ZSTD(3))" json:"clientPort"`
	// ClientISN 客户端ISN，TCP协议中的初始序列号，用于标识客户端的连接
	ClientISN uint32 `gorm:"type:UInt32 CODEC(ZSTD(3))" json:"clientIsn"`
	// ServerIP 服务器IP地址，HTTP服务的目标地址
	ServerIP serializer.IPAddr `gorm:"type:IPv6" json:"serverIp"`
	// ServerPort 服务器端口号，HTTP服务的目标端口
	ServerPort layers.TCPPort `gorm:"type:UInt16 CODEC(ZSTD(3))" json:"serverPort"`
	// ServerISN 服务器ISN，TCP协议中的初始序列号，用于标识服务器的连接
	ServerISN uint32 `gorm:"type:UInt32 CODEC(ZSTD(3))" json:"serverIsn"`
	// IPVersion IP协议版本，标识使用的IP协议（IPv4或IPv6）
	IPVersion layers.IPProtocol `gorm:"type:UInt8 CODEC(ZSTD(3))" json:"ipVersion"`
	// HttpVersion HTTP协议版本，如HTTP/1.0、HTTP/1.1、HTTP/2.0等
	HttpVersion models.HTTPVersion `gorm:"type:LowCardinality(String) CODEC(ZSTD(3))" json:"httpVersion"`
	// StreamIndex 流索引，用于标识当前HTTP请求或响应的流
	StreamIndex uint32 `gorm:"type:UInt32 CODEC(ZSTD(3))" json:"streamIndex"`
	// TCPStreamID TCP 流标识，与逐包表 tcp_stream_id 同算法双向一致，用于按流关联逐包表
	TCPStreamID string `gorm:"column:tcp_stream_id;type:FixedString(16) CODEC(ZSTD(3))" json:"tcpStreamID"`
}

// HttpResponseLine 表示HTTP响应行信息
// 承载响应状态行（状态码/原因短语/协议版本）。
// 响应缺失时字段保持零值，状态码 0 即表示未捕获到响应。
type HttpResponseLine struct {
	// RspStatusCode 响应状态码，如 200、404、500
	RspStatusCode uint16 `gorm:"column:rsp_status_code;type:UInt16 CODEC(ZSTD(3))" json:"rspStatusCode"`
	// RspStatusText 响应原因短语，如 OK、Not Found
	RspStatusText string `gorm:"column:rsp_status_text;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspStatusText"`
	// RspHttpVersion 响应协议版本，如 HTTP/1.0、HTTP/1.1，可与请求版本不同（协议降级）
	RspHttpVersion models.HTTPVersion `gorm:"column:rsp_http_version;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHttpVersion"`
}

// NewHttpResponseLine 从 HTTP 响应构建响应行信息，响应为 nil 时返回零值结构。
func NewHttpResponseLine(resp *http.Response) *HttpResponseLine {
	if resp == nil {
		return &HttpResponseLine{}
	}
	return &HttpResponseLine{
		RspStatusCode:  uint16(resp.StatusCode),
		RspStatusText:  strings.TrimSpace(strings.TrimPrefix(resp.Status, strconv.Itoa(resp.StatusCode))),
		RspHttpVersion: models.HTTPVersion(resp.Proto),
	}
}

// HttpTiming 表示HTTP事务的时序与延迟信息
// 由组包阶段的客户端/服务端起止时间戳推导，落库为可直接聚合与排序的毫秒级延迟列，
// 避免查询期对时间戳做运算而无法命中排序键。
//
// 口径说明:
//   - 起止时间戳取「本次消息首个/末个被消费字节所在 TCP 包」的捕获时间，
//     即消息窗口，而不是整条 TCP 流的首尾时间：keep-alive 连接上的每条消息各自独立计时
//   - 时间粒度为 TCP 包级：单包消息的发送耗时天然为 0；同一包承载多条消息时各消息起止时间相同
//   - TimingValid=false 表示起止时间戳无法可靠定位到具体 TCP 包（写侧刚刷入数据、
//     载荷边界记账尚未追加），此时四个耗时字段无意义，0 仅为占位，不可当作真实 0ms 统计
//   - 双向捕获时间戳乱序导致差值为负时按 0 处理，负值不落库
type HttpTiming struct {
	// RequestTimestamp 请求起始时刻，取客户端方向首个请求字节所在 TCP 包的捕获时间
	RequestTimestamp time.Time `gorm:"column:request_timestamp;type:DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(3))" json:"requestTimestamp"`
	// ReqDurationMs 请求发送耗时（客户端方向消息窗口的起止时间差，毫秒）
	ReqDurationMs float64 `gorm:"column:req_duration_ms;type:Float64 CODEC(ZSTD(3))" json:"reqDurationMs"`
	// RspDurationMs 响应发送耗时（服务端方向消息窗口的起止时间差，毫秒）
	RspDurationMs float64 `gorm:"column:rsp_duration_ms;type:Float64 CODEC(ZSTD(3))" json:"rspDurationMs"`
	// TTFBMs 首字节延迟，服务端首个字节所在包的时刻减去客户端末字节所在包的时刻（毫秒）
	TTFBMs float64 `gorm:"column:ttfb_ms;type:Float64 CODEC(ZSTD(3))" json:"ttfbMs"`
	// DurationMs 事务总耗时，服务端末字节所在包的时刻减去客户端首字节所在包的时刻（毫秒）
	DurationMs float64 `gorm:"column:duration_ms;type:Float64 CODEC(ZSTD(3))" json:"durationMs"`
	// TimingValid 耗时字段是否有效；false 时四个耗时字段仅为 0 占位，不参与统计
	TimingValid bool `gorm:"column:timing_valid;type:Bool" json:"timingValid"`
}

// NewHttpTiming 依据客户端/服务端方向的起止时间戳推导请求/响应耗时、TTFB 与事务总耗时。
// valid 为 false（任一侧时间戳无法定位）时只保留请求起始时刻，四个耗时字段留 0 并由
// TimingValid 标记为不可用；时间戳为零值或差值为负时对应耗时记 0。
func NewHttpTiming(clientStart, clientEnd, serverStart, serverEnd time.Time, valid bool) HttpTiming {
	timing := HttpTiming{
		RequestTimestamp: clientStart,
		TimingValid:      valid,
	}
	if !valid {
		return timing
	}
	millis := func(from, to time.Time) float64 {
		if from.IsZero() || to.IsZero() {
			return 0
		}
		if d := to.Sub(from); d > 0 {
			return float64(d.Microseconds()) / 1000
		}
		return 0
	}
	timing.ReqDurationMs = millis(clientStart, clientEnd)
	timing.RspDurationMs = millis(serverStart, serverEnd)
	timing.TTFBMs = millis(clientEnd, serverStart)
	timing.DurationMs = millis(clientStart, serverEnd)
	return timing
}

// HttpURI 表示HTTP URI信息
// 包含HTTP请求的统一资源标识符（URI）的各个组成部分
type HttpURI struct {
	// URL 完整的请求URL，包含协议、主机、路径、查询参数和片段
	URL string `gorm:"type:String CODEC(ZSTD(3))" json:"url"`
	// Scheme 协议方案，如http、https、ftp等
	Scheme string `gorm:"type:LowCardinality(String) CODEC(ZSTD(3))" json:"scheme"`
	// Host 主机名或IP地址，请求的目标服务器
	Host string `gorm:"type:String CODEC(ZSTD(3))" json:"host"`
	// Path 请求路径，URL中主机名之后的部分
	Path string `gorm:"type:String CODEC(ZSTD(3))" json:"path"`
	// FileExt 文件扩展名，当请求URL的资源类型为文件时（如 .js、.txt）提取文件后缀（不含点号，统一小写），否则为空字符串
	FileExt string `gorm:"type:LowCardinality(String) CODEC(ZSTD(3))" json:"fileExt"`
	// Queries 查询参数，URL中问号（?）后面的参数部分，以JSON格式存储
	Queries datatypes.JSON `gorm:"type:String CODEC(ZSTD(3))" json:"queries"`
	// Fragment 片段标识符，URL中井号（#）后面的部分
	Fragment string `gorm:"type:String CODEC(ZSTD(3))" json:"fragment"`
}

// NewHttpURI 构建HTTP URI信息
// 注意：使用 origin-form（如 GET /path HTTP/1.1）直接访问时，请求行中不含 scheme 和 host，
// 需要借助请求头中的 Host 字段补齐，否则生成的 URL 与 Path 完全相同
// （例如通过回环网络访问 127.0.0.1/localhost 的请求）
func NewHttpURI(req *http.Request) (*HttpURI, error) {
	// 复制 URL，避免修改请求对象本身
	uri := req.URL
	host := uri.Host
	// 补齐 origin-form 请求缺失的 host 和 scheme
	if host == "" {
		host = req.Host
	}
	scheme := uri.Scheme
	if scheme == "" {
		if req.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	query, err := json.Marshal(uri.Query())
	if err != nil {
		return nil, errors.WithStack(err)
	}
	// 重建完整 URL 时需带上原始查询串，否则 url 与 path 完全相同、查询参数只存在于 queries
	target := uri.Path
	if uri.RawQuery != "" {
		target = target + "?" + uri.RawQuery
	}
	return &HttpURI{
		URL:      fmt.Sprintf(`%s://%s%s`, scheme, host, target),
		Scheme:   scheme,
		Host:     host,
		Path:     uri.Path,
		FileExt:  utils.FileExtension(uri.Path),
		Queries:  datatypes.JSON(query),
		Fragment: uri.Fragment,
	}, nil
}

// HttpRequestHeaders 表示HTTP请求头信息
// 包含所有标准HTTP请求头字段，参考 MDN HTTP Headers 文档标准
// (https://developer.mozilla.org/zh-CN/docs/Web/HTTP/Reference/Headers)
// 该结构体以大宽表形式定义，每个字段对应一个标准HTTP请求头
//
// 头部分类:
//   - 认证 (Authentication): Authorization, Proxy-Authorization
//   - 缓存 (Caching): Cache-Control
//   - 条件请求 (Conditionals): If-Match, If-None-Match, If-Modified-Since, If-Unmodified-Since, If-Range
//   - 连接管理 (Connection Management): Connection, Keep-Alive
//   - 内容协商 (Content Negotiation): Accept, Accept-Encoding, Accept-Language
//   - 控制 (Control): Expect, Max-Forwards
//   - Cookie: Cookie
//   - CORS: Origin, Access-Control-Request-Headers, Access-Control-Request-Method
//   - 消息主体 (Message Body): Content-Type, Content-Length, Content-Encoding, Content-Language
//   - 代理 (Proxies): Forwarded, Via
//   - 范围请求 (Range Requests): Range
//   - 请求上下文 (Request Context): From, Host, Referer, Referrer-Policy, User-Agent
//   - 传输编码 (Transfer Coding): TE, Transfer-Encoding, Trailer
//   - WebSocket: Sec-WebSocket-Key, Sec-WebSocket-Version, Sec-WebSocket-Protocol, Sec-WebSocket-Extensions
//   - Fetch 元数据 (Fetch Metadata): Sec-Fetch-Site, Sec-Fetch-Mode, Sec-Fetch-User, Sec-Fetch-Dest, Sec-Purpose
//   - 客户端提示 (Client Hints): Sec-CH-UA 系列
//   - 摘要 (Digest): Want-Content-Digest, Want-Repr-Digest
//   - 安全 (Security): Upgrade-Insecure-Requests
//   - 其他 (Other): Date, Link, Upgrade, Priority, Alt-Used
//
// 使用场景:
//   - HTTP 请求流量分析和监控
//   - 安全审计与入侵检测
//   - Web 应用性能分析与调试
//
// 多值头处理:
//   - 同名头的多条取值以换行符 "\n" 合并存储（字段值不可能包含换行），可按换行无损切分回逐条取值
type HttpRequestHeaders struct {
	// ======================== 认证 (Authentication) ========================

	// ReqHdrAuthorization 认证信息，包含用于向服务器验证用户代理身份的凭据，如 Bearer token、Basic 认证等
	// 使用 Crypto 加密存储，防止涉敏信息泄露后被逆向破解
	ReqHdrAuthorization *serializer.Crypto `gorm:"column:req_hdr_authorization;type:String CODEC(ZSTD(3));serializer:crypto" json:"reqHdrAuthorization" crypto:"mode=\"aes-gcm\",offset=5123,length=32"`
	// ReqHdrProxyAuthorization 代理认证信息，包含用于向代理服务器验证用户代理的凭据
	// 使用 Crypto 加密存储，防止涉敏信息泄露后被逆向破解
	ReqHdrProxyAuthorization *serializer.Crypto `gorm:"column:req_hdr_proxy_authorization;type:String CODEC(ZSTD(3));serializer:crypto" json:"reqHdrProxyAuthorization" crypto:"mode=\"aes-gcm\",offset=18456,length=32"`

	// ======================== 缓存 (Caching) ========================

	// ReqHdrCacheControl 缓存控制指令，指定请求/响应链中所有缓存机制必须遵守的指令，如 no-cache、max-age 等
	ReqHdrCacheControl string `gorm:"column:req_hdr_cache_control;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrCacheControl"`

	// ======================== 条件请求 (Conditionals) ========================

	// ReqHdrIfMatch 条件匹配，仅当存储的资源与给定的 ETag 之一匹配时才执行请求
	ReqHdrIfMatch string `gorm:"column:req_hdr_if_match;type:String CODEC(ZSTD(3))" json:"reqHdrIfMatch"`
	// ReqHdrIfNoneMatch 条件不匹配，仅当存储的资源与给定的所有 ETag 都不匹配时才执行请求，常用于缓存更新
	ReqHdrIfNoneMatch string `gorm:"column:req_hdr_if_none_match;type:String CODEC(ZSTD(3))" json:"reqHdrIfNoneMatch"`
	// ReqHdrIfModifiedSince 条件修改时间，仅当资源在给定日期后被修改时才传输资源，用于缓存验证
	ReqHdrIfModifiedSince string `gorm:"column:req_hdr_if_modified_since;type:String CODEC(ZSTD(3))" json:"reqHdrIfModifiedSince"`
	// ReqHdrIfUnmodifiedSince 条件未修改时间，仅当资源在给定日期后未被修改时才传输资源，用于乐观并发控制
	ReqHdrIfUnmodifiedSince string `gorm:"column:req_hdr_if_unmodified_since;type:String CODEC(ZSTD(3))" json:"reqHdrIfUnmodifiedSince"`
	// ReqHdrIfRange 条件范围请求，仅在给定的 ETag 或日期与远程资源匹配时请求指定范围，防止下载不兼容版本
	ReqHdrIfRange string `gorm:"column:req_hdr_if_range;type:String CODEC(ZSTD(3))" json:"reqHdrIfRange"`

	// ======================== 连接管理 (Connection Management) ========================

	// ReqHdrConnection 连接控制，控制当前事务完成后网络连接是否保持打开状态，如 keep-alive、close
	ReqHdrConnection string `gorm:"column:req_hdr_connection;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrConnection"`
	// ReqHdrKeepAlive 持久连接控制，控制持久连接应保持打开状态的时间及最大请求数
	ReqHdrKeepAlive string `gorm:"column:req_hdr_keep_alive;type:String CODEC(ZSTD(3))" json:"reqHdrKeepAlive"`

	// ======================== 内容协商 (Content Negotiation) ========================

	// ReqHdrAccept 可接受的响应内容类型（MIME 类型），如 application/json、text/html 等
	ReqHdrAccept string `gorm:"column:req_hdr_accept;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrAccept"`
	// ReqHdrAcceptEncoding 可接受的内容编码算法，通常是压缩算法，如 gzip、deflate、br 等
	ReqHdrAcceptEncoding string `gorm:"column:req_hdr_accept_encoding;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrAcceptEncoding"`
	// ReqHdrAcceptLanguage 可接受的自然语言，如 zh-CN、en-US 等，仅作为提示
	ReqHdrAcceptLanguage string `gorm:"column:req_hdr_accept_language;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrAcceptLanguage"`

	// ======================== 控制 (Control) ========================

	// ReqHdrExpect 期望条件，表示服务器正确处理请求需要满足的期望，如 100-continue
	ReqHdrExpect string `gorm:"column:req_hdr_expect;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrExpect"`
	// ReqHdrMaxForwards 最大转发跳数，使用 TRACE 方法时指示请求在被返回前可以经过的最大代理数
	ReqHdrMaxForwards int32 `gorm:"column:req_hdr_max_forwards;type:Int32 CODEC(ZSTD(3))" json:"reqHdrMaxForwards"`

	// ======================== Cookie ========================

	// ReqHdrCookie 客户端发送的 HTTP Cookie，包含先前由服务器通过 Set-Cookie 标头设置并存储的 cookie
	// 使用 Crypto 加密存储，Cookie 常包含会话令牌等涉敏信息
	ReqHdrCookie *serializer.Crypto `gorm:"column:req_hdr_cookie;type:String CODEC(ZSTD(3));serializer:crypto" json:"reqHdrCookie" crypto:"mode=\"aes-gcm\",offset=27901,length=32"`

	// ======================== CORS ========================

	// ReqHdrOrigin 请求源，指示获取请求是从什么源（协议+主机+端口）发起的
	ReqHdrOrigin string `gorm:"column:req_hdr_origin;type:String CODEC(ZSTD(3))" json:"reqHdrOrigin"`
	// ReqHdrAccessControlRequestHeaders CORS 预检请求头，告知服务器正式请求会使用哪些 HTTP 标头
	ReqHdrAccessControlRequestHeaders string `gorm:"column:req_hdr_access_control_request_headers;type:String CODEC(ZSTD(3))" json:"reqHdrAccessControlRequestHeaders"`
	// ReqHdrAccessControlRequestMethod CORS 预检方法，告知服务器正式请求会使用哪种 HTTP 方法
	ReqHdrAccessControlRequestMethod string `gorm:"column:req_hdr_access_control_request_method;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrAccessControlRequestMethod"`

	// ======================== 消息主体 (Message Body Information) ========================

	// ReqHdrContentType 请求内容类型（MIME 类型），标识请求主体的媒体格式
	ReqHdrContentType string `gorm:"column:req_hdr_content_type;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrContentType"`
	// ReqHdrContentLength 请求内容长度，请求主体的大小（以十进制字节数表示）
	ReqHdrContentLength int64 `gorm:"column:req_hdr_content_length;type:Int64 CODEC(ZSTD(3))" json:"reqHdrContentLength"`
	// ReqHdrContentEncoding 请求内容编码，用于指定请求主体的压缩算法
	ReqHdrContentEncoding string `gorm:"column:req_hdr_content_encoding;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrContentEncoding"`
	// ReqHdrContentLanguage 请求内容语言，描述面向受众的人类语言
	ReqHdrContentLanguage string `gorm:"column:req_hdr_content_language;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrContentLanguage"`

	// ======================== 代理 (Proxies) ========================

	// ReqHdrForwarded 转发信息，包含来自代理服务器面向客户端一侧的信息，当请求经过代理时原始信息可能被更改或丢失
	ReqHdrForwarded string `gorm:"column:req_hdr_forwarded;type:String CODEC(ZSTD(3))" json:"reqHdrForwarded"`
	// ReqHdrVia 代理链信息，由代理（正向和反向代理）添加，记录请求经过的中间节点
	ReqHdrVia string `gorm:"column:req_hdr_via;type:String CODEC(ZSTD(3))" json:"reqHdrVia"`

	// ======================== 代理链与追踪 (Proxy Chain & Tracing) ========================

	// ReqHdrXForwardedFor 代理链客户端 IP 列表，经代理/网关转发后真实客户端 IP 只保留在该头
	ReqHdrXForwardedFor string `gorm:"column:req_hdr_x_forwarded_for;type:String CODEC(ZSTD(3))" json:"reqHdrXForwardedFor"`
	// ReqHdrXRealIP 真实客户端 IP，Nginx 等网关常用，用于还原代理后的来源地址
	ReqHdrXRealIP string `gorm:"column:req_hdr_x_real_ip;type:String CODEC(ZSTD(3))" json:"reqHdrXRealIp"`
	// ReqHdrXForwardedProto 代理链记录的原始协议方案（http/https）
	ReqHdrXForwardedProto string `gorm:"column:req_hdr_x_forwarded_proto;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrXForwardedProto"`
	// ReqHdrXForwardedHost 代理链记录的原始 Host
	ReqHdrXForwardedHost string `gorm:"column:req_hdr_x_forwarded_host;type:String CODEC(ZSTD(3))" json:"reqHdrXForwardedHost"`
	// ReqHdrXForwardedPort 代理链记录的原始端口
	ReqHdrXForwardedPort string `gorm:"column:req_hdr_x_forwarded_port;type:String CODEC(ZSTD(3))" json:"reqHdrXForwardedPort"`
	// ReqHdrXRequestID 请求唯一标识，用于与业务日志、网关日志关联
	ReqHdrXRequestID string `gorm:"column:req_hdr_x_request_id;type:String CODEC(ZSTD(3))" json:"reqHdrXRequestID"`
	// ReqHdrXCorrelationID 关联标识，用于跨服务串联同一业务请求
	ReqHdrXCorrelationID string `gorm:"column:req_hdr_x_correlation_id;type:String CODEC(ZSTD(3))" json:"reqHdrXCorrelationID"`
	// ReqHdrTraceparent W3C Trace Context 父级追踪上下文
	ReqHdrTraceparent string `gorm:"column:req_hdr_traceparent;type:String CODEC(ZSTD(3))" json:"reqHdrTraceparent"`
	// ReqHdrTracestate W3C Trace Context 供应商追踪状态
	ReqHdrTracestate string `gorm:"column:req_hdr_tracestate;type:String CODEC(ZSTD(3))" json:"reqHdrTracestate"`
	// ReqHdrBaggage W3C Baggage 跨服务透传的业务上下文
	ReqHdrBaggage string `gorm:"column:req_hdr_baggage;type:String CODEC(ZSTD(3))" json:"reqHdrBaggage"`

	// ======================== 范围请求 (Range Requests) ========================

	// ReqHdrRange 范围请求，指示服务器应返回文档的哪一部分，用于断点续传和大文件分片下载
	ReqHdrRange string `gorm:"column:req_hdr_range;type:String CODEC(ZSTD(3))" json:"reqHdrRange"`

	// ======================== 请求上下文 (Request Context) ========================

	// ReqHdrFrom 发送者邮箱，包含发送请求的用户代理的实际掌控者的电子邮箱地址
	ReqHdrFrom string `gorm:"column:req_hdr_from;type:String CODEC(ZSTD(3))" json:"reqHdrFrom"`
	// ReqHdrHost 目标主机，指定服务器的域名（用于虚拟主机）和服务器侦听的 TCP 端口号（可选）
	ReqHdrHost string `gorm:"column:req_hdr_host;type:String CODEC(ZSTD(3))" json:"reqHdrHost"`
	// ReqHdrReferer 引用来源，前一个网页的地址，表示从该网页链接到当前请求的页面
	ReqHdrReferer string `gorm:"column:req_hdr_referer;type:String CODEC(ZSTD(3))" json:"reqHdrReferer"`
	// ReqHdrReferrerPolicy 引用策略，规定了在发出的请求中应包含哪些引用信息
	ReqHdrReferrerPolicy string `gorm:"column:req_hdr_referrer_policy;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrReferrerPolicy"`
	// ReqHdrUserAgent 用户代理字符串，标识发起请求的应用程序类型、操作系统、软件供应商或软件版本
	ReqHdrUserAgent string `gorm:"column:req_hdr_user_agent;type:String CODEC(ZSTD(3))" json:"reqHdrUserAgent"`

	// ======================== 传输编码 (Transfer Coding) ========================

	// ReqHdrTE 传输编码接受，指定用户代理愿意接受的传输编码（trailers 及传输编码类型）
	ReqHdrTE string `gorm:"column:req_hdr_te;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrTe"`
	// ReqHdrTransferEncoding 传输编码，指定用于将资源安全传输给用户的编码形式，如 chunked
	ReqHdrTransferEncoding string `gorm:"column:req_hdr_transfer_encoding;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrTransferEncoding"`
	// ReqHdrTrailer 尾部字段声明，允许发送方在分块消息的末尾包含额外的元数据字段
	ReqHdrTrailer string `gorm:"column:req_hdr_trailer;type:String CODEC(ZSTD(3))" json:"reqHdrTrailer"`

	// ======================== WebSocket ========================

	// ReqHdrSecWebSocketKey WebSocket 握手密钥，包含一个密钥用于验证客户端确实意图打开 WebSocket 连接
	// 使用 Crypto 加密存储，WebSocket 握手密钥涉及连接安全
	ReqHdrSecWebSocketKey *serializer.Crypto `gorm:"column:req_hdr_sec_websocket_key;type:String CODEC(ZSTD(3));serializer:crypto" json:"reqHdrSecWebsocketKey" crypto:"mode=\"aes-gcm\",offset=36234,length=32"`
	// ReqHdrSecWebSocketVersion WebSocket 协议版本，指示客户端使用的 WebSocket 协议版本号
	ReqHdrSecWebSocketVersion string `gorm:"column:req_hdr_sec_websocket_version;type:String CODEC(ZSTD(3))" json:"reqHdrSecWebsocketVersion"`
	// ReqHdrSecWebSocketProtocol WebSocket 子协议，指示客户端支持的子协议列表，按优先顺序排列
	ReqHdrSecWebSocketProtocol string `gorm:"column:req_hdr_sec_websocket_protocol;type:String CODEC(ZSTD(3))" json:"reqHdrSecWebsocketProtocol"`
	// ReqHdrSecWebSocketExtensions WebSocket 扩展，指示客户端支持的 WebSocket 扩展列表，按优先顺序排列
	ReqHdrSecWebSocketExtensions string `gorm:"column:req_hdr_sec_websocket_extensions;type:String CODEC(ZSTD(3))" json:"reqHdrSecWebsocketExtensions"`

	// ======================== Fetch 元数据 (Fetch Metadata) ========================

	// ReqHdrSecFetchSite Fetch 元数据——源关系，指示请求发起者的源与目标源之间的关系 (cross-site/same-origin/same-site/none)
	ReqHdrSecFetchSite string `gorm:"column:req_hdr_sec_fetch_site;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecFetchSite"`
	// ReqHdrSecFetchMode Fetch 元数据——请求模式，向服务器指示请求的模式 (cors/navigate/no-cors/same-origin/websocket)
	ReqHdrSecFetchMode string `gorm:"column:req_hdr_sec_fetch_mode;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecFetchMode"`
	// ReqHdrSecFetchUser Fetch 元数据——用户激活，指示导航请求是否由用户激活触发
	ReqHdrSecFetchUser string `gorm:"column:req_hdr_sec_fetch_user;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecFetchUser"`
	// ReqHdrSecFetchDest Fetch 元数据——请求目标，指示请求到服务器的目的地类型 (document/image/script/style 等)
	ReqHdrSecFetchDest string `gorm:"column:req_hdr_sec_fetch_dest;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecFetchDest"`
	// ReqHdrSecPurpose 请求目的，指示请求的服务端目的，如 prefetch 表示资源被提前获取用于未来导航
	ReqHdrSecPurpose string `gorm:"column:req_hdr_sec_purpose;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecPurpose"`
	// ReqHdrServiceWorkerNavigationPreload Service Worker 导航预加载，在 SW 启动期间提前请求中发送的标头
	ReqHdrServiceWorkerNavigationPreload string `gorm:"column:req_hdr_service_worker_navigation_preload;type:String CODEC(ZSTD(3))" json:"reqHdrServiceWorkerNavigationPreload"`

	// ======================== 客户端提示 (Client Hints) ========================

	// ReqHdrSecCHUA 用户代理的品牌（brand）和版本信息
	ReqHdrSecCHUA string `gorm:"column:req_hdr_sec_ch_ua;type:String CODEC(ZSTD(3))" json:"reqHdrSecChUa"`
	// ReqHdrSecCHUAArch 用户代理底层平台的 CPU 架构，如 x86、arm
	ReqHdrSecCHUAArch string `gorm:"column:req_hdr_sec_ch_ua_arch;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecChUaArch"`
	// ReqHdrSecCHUABitness 用户代理底层 CPU 架构位数，如 64、32
	ReqHdrSecCHUABitness string `gorm:"column:req_hdr_sec_ch_ua_bitness;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecChUaBitness"`
	// ReqHdrSecCHUAFullVersion 用户代理的完整语义版本字符串
	ReqHdrSecCHUAFullVersion string `gorm:"column:req_hdr_sec_ch_ua_full_version;type:String CODEC(ZSTD(3))" json:"reqHdrSecChUaFullVersion"`
	// ReqHdrSecCHUAFullVersionList 用户代理品牌列表中每个品牌的完整版本
	ReqHdrSecCHUAFullVersionList string `gorm:"column:req_hdr_sec_ch_ua_full_version_list;type:String CODEC(ZSTD(3))" json:"reqHdrSecChUaFullVersionList"`
	// ReqHdrSecCHUAMobile 用户代理是否在移动设备上运行
	ReqHdrSecCHUAMobile string `gorm:"column:req_hdr_sec_ch_ua_mobile;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecChUaMobile"`
	// ReqHdrSecCHUAModel 用户代理的设备型号
	ReqHdrSecCHUAModel string `gorm:"column:req_hdr_sec_ch_ua_model;type:String CODEC(ZSTD(3))" json:"reqHdrSecChUaModel"`
	// ReqHdrSecCHUAPlatform 用户代理的底层操作系统/平台，如 Windows、macOS、Android
	ReqHdrSecCHUAPlatform string `gorm:"column:req_hdr_sec_ch_ua_platform;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecChUaPlatform"`
	// ReqHdrSecCHUAPlatformVersion 用户代理底层操作系统的版本号
	ReqHdrSecCHUAPlatformVersion string `gorm:"column:req_hdr_sec_ch_ua_platform_version;type:String CODEC(ZSTD(3))" json:"reqHdrSecChUaPlatformVersion"`
	// ReqHdrSecCHUAWoW64 用户代理二进制文件是否在 64 位 Windows 上以 32 位模式运行
	ReqHdrSecCHUAWoW64 string `gorm:"column:req_hdr_sec_ch_ua_wow64;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecChUaWow64"`
	// ReqHdrSecCHPrefersColorScheme 用户的深色/浅色模式偏好 (dark/light)
	ReqHdrSecCHPrefersColorScheme string `gorm:"column:req_hdr_sec_ch_prefers_color_scheme;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecChPrefersColorScheme"`
	// ReqHdrSecCHPrefersReducedMotion 用户减少动画和布局变化的偏好
	ReqHdrSecCHPrefersReducedMotion string `gorm:"column:req_hdr_sec_ch_prefers_reduced_motion;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecChPrefersReducedMotion"`
	// ReqHdrSecCHPrefersReducedTransparency 用户降低透明度的偏好
	ReqHdrSecCHPrefersReducedTransparency string `gorm:"column:req_hdr_sec_ch_prefers_reduced_transparency;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrSecChPrefersReducedTransparency"`

	// ======================== 摘要 (Digest) ========================

	// ReqHdrWantContentDigest 期望内容摘要，表达希望使用 Content-Digest 标头接收内容摘要
	ReqHdrWantContentDigest string `gorm:"column:req_hdr_want_content_digest;type:String CODEC(ZSTD(3))" json:"reqHdrWantContentDigest"`
	// ReqHdrWantReprDigest 期望表示摘要，表达希望使用 Repr-Digest 标头接收表示形式的校验摘要
	ReqHdrWantReprDigest string `gorm:"column:req_hdr_want_repr_digest;type:String CODEC(ZSTD(3))" json:"reqHdrWantReprDigest"`
	// ReqHdrContentDigest 请求内容摘要，提供请求消息字节流的校验摘要（RFC 9530）
	ReqHdrContentDigest string `gorm:"column:req_hdr_content_digest;type:String CODEC(ZSTD(3))" json:"reqHdrContentDigest"`
	// ReqHdrReprDigest 请求表示摘要，提供请求表示形式的校验摘要（RFC 9530）
	ReqHdrReprDigest string `gorm:"column:req_hdr_repr_digest;type:String CODEC(ZSTD(3))" json:"reqHdrReprDigest"`
	// ReqHdrDigest 旧版摘要头（RFC 3230），部分客户端与网关仍在使用
	ReqHdrDigest string `gorm:"column:req_hdr_digest;type:String CODEC(ZSTD(3))" json:"reqHdrDigest"`

	// ======================== 安全 (Security) ========================

	// ReqHdrUpgradeInsecureRequests 升级不安全请求，向服务器发送信号表达客户端偏好加密和身份验证的响应
	ReqHdrUpgradeInsecureRequests string `gorm:"column:req_hdr_upgrade_insecure_requests;type:LowCardinality(String) CODEC(ZSTD(3))" json:"reqHdrUpgradeInsecureRequests"`

	// ======================== 其他 (Other) ========================

	// ReqHdrDate 消息创建日期和时间
	ReqHdrDate string `gorm:"column:req_hdr_date;type:String CODEC(ZSTD(3))" json:"reqHdrDate"`
	// ReqHdrLink 链接关系，提供在 HTTP 标头中序列化一个或多个链接的方法，语义上等同于 HTML <link> 元素
	ReqHdrLink string `gorm:"column:req_hdr_link;type:String CODEC(ZSTD(3))" json:"reqHdrLink"`
	// ReqHdrUpgrade 协议升级，可用于将已建立的连接升级为不同的协议（如 HTTP/1.1 → HTTP/2 或 WebSocket）
	ReqHdrUpgrade string `gorm:"column:req_hdr_upgrade;type:String CODEC(ZSTD(3))" json:"reqHdrUpgrade"`
	// ReqHdrPriority 资源优先级，提示特定资源请求在连接上的优先级
	ReqHdrPriority string `gorm:"column:req_hdr_priority;type:String CODEC(ZSTD(3))" json:"reqHdrPriority"`
	// ReqHdrAltUsed 使用的替代服务，用于标识当前正在使用的替代服务
	ReqHdrAltUsed string `gorm:"column:req_hdr_alt_used;type:String CODEC(ZSTD(3))" json:"reqHdrAltUsed"`
}

// newCrypto 将字符串包装为 Crypto 用于加密存储，空值交由 Serializer 层自动判断处理
func newCrypto(s string) *serializer.Crypto {
	return serializer.NewCrypto([]byte(s))
}

// headerValue 读取同名头的全部取值，多条取值统一以换行符 "\n" 拼接，
// 避免 Header.Get 只取首值而截断多值头（Set-Cookie、Warning、Link、WWW-Authenticate 等）。
// 选换行作为存储分隔符的依据是 HTTP 字段值禁止裸 CR/LF（RFC 9110 §5.5），
// 即字段值本身不可能包含换行，合并结果可无损切分回逐条取值；
// 代价是该列不是 RFC 9110 §5.3 的「逗号合并值」，回填 http.Header 前须先按换行切分
// （net/http 写出头时会把换行替换为空格）。
func headerValue(h http.Header, key string) string {
	values := h.Values(key)
	switch len(values) {
	case 0:
		return ""
	case 1:
		return values[0]
	}
	return strings.Join(values, "\n")
}

// NewHttpRequestHeaders 从 HTTP 请求构建请求头宽表模型，涉敏头（凭据、Cookie、WebSocket 握手密钥）以 Crypto 加密存储。
func NewHttpRequestHeaders(req *http.Request) *HttpRequestHeaders {
	return &HttpRequestHeaders{
		// 认证（加密存储）
		ReqHdrAuthorization:      newCrypto(headerValue(req.Header, base.HdrAuthorization)),
		ReqHdrProxyAuthorization: newCrypto(headerValue(req.Header, base.HdrProxyAuthorization)),
		// 缓存
		ReqHdrCacheControl: headerValue(req.Header, base.HdrCacheControl),
		// 条件请求
		ReqHdrIfMatch:           headerValue(req.Header, base.HdrIfMatch),
		ReqHdrIfNoneMatch:       headerValue(req.Header, base.HdrIfNoneMatch),
		ReqHdrIfModifiedSince:   headerValue(req.Header, base.HdrIfModifiedSince),
		ReqHdrIfUnmodifiedSince: headerValue(req.Header, base.HdrIfUnmodifiedSince),
		ReqHdrIfRange:           headerValue(req.Header, base.HdrIfRange),
		// 连接管理
		ReqHdrConnection: headerValue(req.Header, base.HdrConnection),
		ReqHdrKeepAlive:  headerValue(req.Header, base.HdrKeepAlive),
		// 内容协商
		ReqHdrAccept:         headerValue(req.Header, base.HdrAccept),
		ReqHdrAcceptEncoding: headerValue(req.Header, base.HdrAcceptEncoding),
		ReqHdrAcceptLanguage: headerValue(req.Header, base.HdrAcceptLanguage),
		// 控制
		ReqHdrExpect:      headerValue(req.Header, base.HdrExpect),
		ReqHdrMaxForwards: parseInt32(headerValue(req.Header, base.HdrMaxForwards)),
		// Cookie（加密存储）
		ReqHdrCookie: newCrypto(headerValue(req.Header, base.HdrCookie)),
		// CORS
		ReqHdrOrigin:                      headerValue(req.Header, base.HdrOrigin),
		ReqHdrAccessControlRequestHeaders: headerValue(req.Header, base.HdrAccessControlRequestHeaders),
		ReqHdrAccessControlRequestMethod:  headerValue(req.Header, base.HdrAccessControlRequestMethod),
		// 消息主体
		ReqHdrContentType:     headerValue(req.Header, base.HdrContentType),
		ReqHdrContentLength:   req.ContentLength,
		ReqHdrContentEncoding: headerValue(req.Header, base.HdrContentEncoding),
		ReqHdrContentLanguage: headerValue(req.Header, base.HdrContentLanguage),
		// 代理
		ReqHdrForwarded: headerValue(req.Header, base.HdrForwarded),
		ReqHdrVia:       headerValue(req.Header, base.HdrVia),
		// 代理链与追踪
		ReqHdrXForwardedFor:   headerValue(req.Header, base.HdrXForwardedFor),
		ReqHdrXRealIP:         headerValue(req.Header, base.HdrXRealIP),
		ReqHdrXForwardedProto: headerValue(req.Header, base.HdrXForwardedProto),
		ReqHdrXForwardedHost:  headerValue(req.Header, base.HdrXForwardedHost),
		ReqHdrXForwardedPort:  headerValue(req.Header, base.HdrXForwardedPort),
		ReqHdrXRequestID:      headerValue(req.Header, base.HdrXRequestID),
		ReqHdrXCorrelationID:  headerValue(req.Header, base.HdrXCorrelationID),
		ReqHdrTraceparent:     headerValue(req.Header, base.HdrTraceparent),
		ReqHdrTracestate:      headerValue(req.Header, base.HdrTracestate),
		ReqHdrBaggage:         headerValue(req.Header, base.HdrBaggage),
		// 范围请求
		ReqHdrRange: headerValue(req.Header, base.HdrRange),
		// 请求上下文
		ReqHdrFrom:           headerValue(req.Header, base.HdrFrom),
		ReqHdrHost:           req.Host,
		ReqHdrReferer:        req.Referer(),
		ReqHdrReferrerPolicy: headerValue(req.Header, base.HdrReferrerPolicy),
		ReqHdrUserAgent:      req.UserAgent(),
		// 传输编码
		ReqHdrTE:               headerValue(req.Header, base.HdrTE),
		ReqHdrTransferEncoding: headerValue(req.Header, base.HdrTransferEncoding),
		ReqHdrTrailer:          headerValue(req.Header, base.HdrTrailer),
		// WebSocket（加密存储）
		ReqHdrSecWebSocketKey:        newCrypto(headerValue(req.Header, base.HdrSecWebSocketKey)),
		ReqHdrSecWebSocketVersion:    headerValue(req.Header, base.HdrSecWebSocketVersion),
		ReqHdrSecWebSocketProtocol:   headerValue(req.Header, base.HdrSecWebSocketProtocol),
		ReqHdrSecWebSocketExtensions: headerValue(req.Header, base.HdrSecWebSocketExtensions),
		// Fetch 元数据
		ReqHdrSecFetchSite:                   headerValue(req.Header, base.HdrSecFetchSite),
		ReqHdrSecFetchMode:                   headerValue(req.Header, base.HdrSecFetchMode),
		ReqHdrSecFetchUser:                   headerValue(req.Header, base.HdrSecFetchUser),
		ReqHdrSecFetchDest:                   headerValue(req.Header, base.HdrSecFetchDest),
		ReqHdrSecPurpose:                     headerValue(req.Header, base.HdrSecPurpose),
		ReqHdrServiceWorkerNavigationPreload: headerValue(req.Header, base.HdrServiceWorkerNavigationPreload),
		// 客户端提示
		ReqHdrSecCHUA:                         headerValue(req.Header, base.HdrSecCHUA),
		ReqHdrSecCHUAArch:                     headerValue(req.Header, base.HdrSecCHUAArch),
		ReqHdrSecCHUABitness:                  headerValue(req.Header, base.HdrSecCHUABitness),
		ReqHdrSecCHUAFullVersion:              headerValue(req.Header, base.HdrSecCHUAFullVersion),
		ReqHdrSecCHUAFullVersionList:          headerValue(req.Header, base.HdrSecCHUAFullVersionList),
		ReqHdrSecCHUAMobile:                   headerValue(req.Header, base.HdrSecCHUAMobile),
		ReqHdrSecCHUAModel:                    headerValue(req.Header, base.HdrSecCHUAModel),
		ReqHdrSecCHUAPlatform:                 headerValue(req.Header, base.HdrSecCHUAPlatform),
		ReqHdrSecCHUAPlatformVersion:          headerValue(req.Header, base.HdrSecCHUAPlatformVersion),
		ReqHdrSecCHUAWoW64:                    headerValue(req.Header, base.HdrSecCHUAWoW64),
		ReqHdrSecCHPrefersColorScheme:         headerValue(req.Header, base.HdrSecCHPrefersColorScheme),
		ReqHdrSecCHPrefersReducedMotion:       headerValue(req.Header, base.HdrSecCHPrefersReducedMotion),
		ReqHdrSecCHPrefersReducedTransparency: headerValue(req.Header, base.HdrSecCHPrefersReducedTransparency),
		// 摘要
		ReqHdrWantContentDigest: headerValue(req.Header, base.HdrWantContentDigest),
		ReqHdrWantReprDigest:    headerValue(req.Header, base.HdrWantReprDigest),
		ReqHdrContentDigest:     headerValue(req.Header, base.HdrContentDigest),
		ReqHdrReprDigest:        headerValue(req.Header, base.HdrReprDigest),
		ReqHdrDigest:            headerValue(req.Header, base.HdrDigest),
		// 安全
		ReqHdrUpgradeInsecureRequests: headerValue(req.Header, base.HdrUpgradeInsecureRequests),
		// 其他
		ReqHdrDate:     headerValue(req.Header, base.HdrDate),
		ReqHdrLink:     headerValue(req.Header, base.HdrLink),
		ReqHdrUpgrade:  headerValue(req.Header, base.HdrUpgrade),
		ReqHdrPriority: headerValue(req.Header, base.HdrPriority),
		ReqHdrAltUsed:  headerValue(req.Header, base.HdrAltUsed),
	}
}

// HttpResponseHeaders 表示HTTP响应头信息
// 包含所有标准HTTP响应头字段，参考 MDN HTTP Headers 文档标准
// (https://developer.mozilla.org/zh-CN/docs/Web/HTTP/Reference/Headers)
// 该结构体以大宽表形式定义，每个字段对应一个标准HTTP响应头
//
// 头部分类:
//   - 认证 (Authentication): WWW-Authenticate, Proxy-Authenticate
//   - 缓存 (Caching): Age, Cache-Control, Clear-Site-Data, Expires, No-Vary-Search
//   - 条件请求 (Conditionals): Last-Modified, ETag, Vary
//   - 连接管理 (Connection Management): Connection, Keep-Alive
//   - 内容协商 (Content Negotiation): Accept-Patch, Accept-Post
//   - Cookie: Set-Cookie
//   - CORS: Access-Control-Allow-Origin 等
//   - 下载 (Downloads): Content-Disposition
//   - 摘要 (Digest): Content-Digest, Repr-Digest
//   - 消息主体 (Message Body): Content-Type, Content-Length, Content-Encoding, Content-Language, Content-Location
//   - 代理 (Proxies): Forwarded, Via
//   - 范围请求 (Range Requests): Accept-Ranges, Content-Range
//   - 重定向 (Redirects): Location, Refresh
//   - 响应上下文 (Response Context): Allow, Server
//   - 安全 (Security): Content-Security-Policy, Strict-Transport-Security 等
//   - 服务器发送事件 (Server-Sent Events): Reporting-Endpoints, Report-To
//   - 传输编码 (Transfer Coding): Transfer-Encoding, Trailer
//   - WebSocket: Sec-WebSocket-Accept, Sec-WebSocket-Protocol, Sec-WebSocket-Extensions
//   - 客户端提示 (Client Hints): Accept-CH, Critical-CH
//   - 其他 (Other): Date, Link, Retry-After, Server-Timing, Alt-Svc 等
//
// 使用场景:
//   - HTTP 响应流量分析和监控
//   - 安全策略审计（CSP、HSTS、CORS 等）
//   - Web 应用性能分析与缓存策略优化
//
// 多值头处理:
//   - 同名头的多条取值以换行符 "\n" 合并存储（字段值不可能包含换行），可按换行无损切分回逐条取值
type HttpResponseHeaders struct {
	// ======================== 认证 (Authentication) ========================

	// RspHdrWWWAuthenticate 认证质询，定义应该用于访问资源的身份验证方法和参数
	// 使用 Crypto 加密存储，防止涉敏信息泄露后被逆向破解
	RspHdrWWWAuthenticate *serializer.Crypto `gorm:"column:rsp_hdr_www_authenticate;type:String CODEC(ZSTD(3));serializer:crypto" json:"rspHdrWwwAuthenticate" crypto:"mode=\"aes-gcm\",offset=44789,length=32"`
	// RspHdrProxyAuthenticate 代理认证质询，定义应用于访问代理服务器后面资源的身份验证方法
	// 使用 Crypto 加密存储，防止涉敏信息泄露后被逆向破解
	RspHdrProxyAuthenticate *serializer.Crypto `gorm:"column:rsp_hdr_proxy_authenticate;type:String CODEC(ZSTD(3));serializer:crypto" json:"rspHdrProxyAuthenticate" crypto:"mode=\"aes-gcm\",offset=53123,length=32"`

	// ======================== 缓存 (Caching) ========================

	// RspHdrAge 缓存年龄，对象在代理缓存中存储的时间（以秒为单位）
	RspHdrAge int64 `gorm:"column:rsp_hdr_age;type:Int64 CODEC(ZSTD(3))" json:"rspHdrAge"`
	// RspHdrCacheControl 缓存控制指令，指定请求/响应链中所有缓存机制必须遵守的指令
	RspHdrCacheControl string `gorm:"column:rsp_hdr_cache_control;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrCacheControl"`
	// RspHdrClearSiteData 清除站点数据，清除与请求网站相关联的浏览器数据（Cookie、Storage、Cache 等）
	RspHdrClearSiteData string `gorm:"column:rsp_hdr_clear_site_data;type:String CODEC(ZSTD(3))" json:"rspHdrClearSiteData"`
	// RspHdrExpires 过期时间，响应被视为过时的日期/时间，在此之后缓存副本将被视为过期
	RspHdrExpires string `gorm:"column:rsp_hdr_expires;type:String CODEC(ZSTD(3))" json:"rspHdrExpires"`
	// RspHdrNoVarySearch 无变化搜索，定义 URL 查询参数如何影响缓存匹配的规则集
	RspHdrNoVarySearch string `gorm:"column:rsp_hdr_no_vary_search;type:String CODEC(ZSTD(3))" json:"rspHdrNoVarySearch"`

	// ======================== 条件请求 (Conditionals) ========================

	// RspHdrLastModified 最后修改时间，资源的最后修改日期，用于比较同一资源的多个版本
	RspHdrLastModified string `gorm:"column:rsp_hdr_last_modified;type:String CODEC(ZSTD(3))" json:"rspHdrLastModified"`
	// RspHdrETag 实体标签，标识资源版本的唯一字符串，比 Last-Modified 更精确
	RspHdrETag string `gorm:"column:rsp_hdr_etag;type:String CODEC(ZSTD(3))" json:"rspHdrEtag"`
	// RspHdrVary 响应变化依据，确定如何匹配请求头来决定是否可使用缓存响应，还是从源服务器请求新响应
	RspHdrVary string `gorm:"column:rsp_hdr_vary;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrVary"`

	// ======================== 连接管理 (Connection Management) ========================

	// RspHdrConnection 连接控制，控制当前事务完成后网络连接是否保持打开状态
	RspHdrConnection string `gorm:"column:rsp_hdr_connection;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrConnection"`
	// RspHdrKeepAlive 持久连接控制，设置持久连接的超时时间和最大请求数
	RspHdrKeepAlive string `gorm:"column:rsp_hdr_keep_alive;type:String CODEC(ZSTD(3))" json:"rspHdrKeepAlive"`

	// ======================== 内容协商 (Content Negotiation) ========================

	// RspHdrAcceptPatch 可接受的 PATCH 媒体类型，在 PATCH 响应中通告服务器能够理解的媒体类型
	RspHdrAcceptPatch string `gorm:"column:rsp_hdr_accept_patch;type:String CODEC(ZSTD(3))" json:"rspHdrAcceptPatch"`
	// RspHdrAcceptPost 可接受的 POST 媒体类型，在 POST 响应中通告服务器能够理解的媒体类型
	RspHdrAcceptPost string `gorm:"column:rsp_hdr_accept_post;type:String CODEC(ZSTD(3))" json:"rspHdrAcceptPost"`

	// ======================== Cookie ========================

	// RspHdrSetCookie 设置 Cookie，将 cookie 从服务器发送到用户代理，以便后续请求中回传
	// 使用 Crypto 加密存储，Set-Cookie 常包含会话令牌等涉敏信息
	RspHdrSetCookie *serializer.Crypto `gorm:"column:rsp_hdr_set_cookie;type:String CODEC(ZSTD(3));serializer:crypto" json:"rspHdrSetCookie" crypto:"mode=\"aes-gcm\",offset=61234,length=32"`

	// ======================== CORS ========================

	// RspHdrAccessControlAllowCredentials CORS 允许凭据，指示当凭据标志为 true 时是否可以暴露请求的响应
	RspHdrAccessControlAllowCredentials string `gorm:"column:rsp_hdr_access_control_allow_credentials;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrAccessControlAllowCredentials"`
	// RspHdrAccessControlAllowHeaders CORS 允许标头，指示实际请求中可以使用哪些 HTTP 标头
	RspHdrAccessControlAllowHeaders string `gorm:"column:rsp_hdr_access_control_allow_headers;type:String CODEC(ZSTD(3))" json:"rspHdrAccessControlAllowHeaders"`
	// RspHdrAccessControlAllowMethods CORS 允许方法，指定访问资源允许的 HTTP 方法
	RspHdrAccessControlAllowMethods string `gorm:"column:rsp_hdr_access_control_allow_methods;type:String CODEC(ZSTD(3))" json:"rspHdrAccessControlAllowMethods"`
	// RspHdrAccessControlAllowOrigin CORS 允许源，指示响应是否可以被共享，值为 * 或具体的源
	RspHdrAccessControlAllowOrigin string `gorm:"column:rsp_hdr_access_control_allow_origin;type:String CODEC(ZSTD(3))" json:"rspHdrAccessControlAllowOrigin"`
	// RspHdrAccessControlExposeHeaders CORS 暴露标头，通过列出标头名称指示哪些标头可以作为响应的一部分暴露给脚本
	RspHdrAccessControlExposeHeaders string `gorm:"column:rsp_hdr_access_control_expose_headers;type:String CODEC(ZSTD(3))" json:"rspHdrAccessControlExposeHeaders"`
	// RspHdrAccessControlMaxAge CORS 最大缓存时间，指示预检请求的结果能被缓存多久（秒）
	RspHdrAccessControlMaxAge int64 `gorm:"column:rsp_hdr_access_control_max_age;type:Int64 CODEC(ZSTD(3))" json:"rspHdrAccessControlMaxAge"`
	// RspHdrTimingAllowOrigin 时间允许源，指定允许访问 Resource Timing API 属性值的源
	RspHdrTimingAllowOrigin string `gorm:"column:rsp_hdr_timing_allow_origin;type:String CODEC(ZSTD(3))" json:"rspHdrTimingAllowOrigin"`

	// ======================== 下载 (Downloads) ========================

	// RspHdrContentDisposition 内容处置，指示传输的资源应内联显示还是作为下载处理，可指定文件名
	RspHdrContentDisposition string `gorm:"column:rsp_hdr_content_disposition;type:String CODEC(ZSTD(3))" json:"rspHdrContentDisposition"`

	// ======================== 摘要 (Digest) ========================

	// RspHdrContentDigest 内容摘要，提供 HTTP 消息中构建的字节流的校验摘要（考虑 Content-Encoding 和 Content-Range）
	RspHdrContentDigest string `gorm:"column:rsp_hdr_content_digest;type:String CODEC(ZSTD(3))" json:"rspHdrContentDigest"`
	// RspHdrReprDigest 表示摘要，在传输前提供指定形式目标资源的校验摘要（不考虑 Content-Encoding 和 Content-Range）
	RspHdrReprDigest string `gorm:"column:rsp_hdr_repr_digest;type:String CODEC(ZSTD(3))" json:"rspHdrReprDigest"`

	// ======================== 消息主体 (Message Body Information) ========================

	// RspHdrContentType 响应内容类型（MIME 类型），指示响应主体的媒体格式
	RspHdrContentType string `gorm:"column:rsp_hdr_content_type;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrContentType"`
	// RspHdrContentLength 响应内容长度，响应主体的大小（以十进制字节数表示）
	RspHdrContentLength int64 `gorm:"column:rsp_hdr_content_length;type:Int64 CODEC(ZSTD(3))" json:"rspHdrContentLength"`
	// RspHdrContentEncoding 响应内容编码，用于指定响应主体的压缩算法，如 gzip、br
	RspHdrContentEncoding string `gorm:"column:rsp_hdr_content_encoding;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrContentEncoding"`
	// RspHdrContentLanguage 响应内容语言，描述面向受众的人类语言
	RspHdrContentLanguage string `gorm:"column:rsp_hdr_content_language;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrContentLanguage"`
	// RspHdrContentLocation 内容位置，指示返回数据的备用位置（直接访问 URL）
	RspHdrContentLocation string `gorm:"column:rsp_hdr_content_location;type:String CODEC(ZSTD(3))" json:"rspHdrContentLocation"`

	// ======================== 代理 (Proxies) ========================

	// RspHdrForwarded 转发信息，包含来自代理服务器面向客户端一侧的信息（原始 IP、协议等）
	RspHdrForwarded string `gorm:"column:rsp_hdr_forwarded;type:String CODEC(ZSTD(3))" json:"rspHdrForwarded"`
	// RspHdrVia 代理链信息，由代理（正向和反向代理）添加，记录响应经过的中间节点
	RspHdrVia string `gorm:"column:rsp_hdr_via;type:String CODEC(ZSTD(3))" json:"rspHdrVia"`

	// ======================== 范围请求 (Range Requests) ========================

	// RspHdrAcceptRanges 接受范围请求，指示服务器是否支持范围请求及使用的单位（如 bytes、none）
	RspHdrAcceptRanges string `gorm:"column:rsp_hdr_accept_ranges;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrAcceptRanges"`
	// RspHdrContentRange 内容范围，指示部分消息在完整主体中的位置（起始-结束/总大小）
	RspHdrContentRange string `gorm:"column:rsp_hdr_content_range;type:String CODEC(ZSTD(3))" json:"rspHdrContentRange"`

	// ======================== 重定向 (Redirects) ========================

	// RspHdrLocation 重定向位置，指示要将页面重定向到的目标 URL（配合 3xx 状态码使用）
	RspHdrLocation string `gorm:"column:rsp_hdr_location;type:String CODEC(ZSTD(3))" json:"rspHdrLocation"`
	// RspHdrRefresh 刷新/重定向，指示浏览器重新加载页面或重定向到另一页面，可指定延迟秒数
	RspHdrRefresh string `gorm:"column:rsp_hdr_refresh;type:String CODEC(ZSTD(3))" json:"rspHdrRefresh"`

	// ======================== 响应上下文 (Response Context) ========================

	// RspHdrAllow 允许的方法，列出目标资源所支持的 HTTP 方法集合
	RspHdrAllow string `gorm:"column:rsp_hdr_allow;type:String CODEC(ZSTD(3))" json:"rspHdrAllow"`
	// RspHdrServer 服务器标识，包含处理请求的源服务器所用到的软件相关信息
	RspHdrServer string `gorm:"column:rsp_hdr_server;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrServer"`

	// ======================== 安全 (Security) ========================

	// RspHdrCrossOriginEmbedderPolicy 跨源嵌入器策略（COEP），为给定文档声明嵌入器策略
	RspHdrCrossOriginEmbedderPolicy string `gorm:"column:rsp_hdr_cross_origin_embedder_policy;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrCrossOriginEmbedderPolicy"`
	// RspHdrCrossOriginOpenerPolicy 跨源打开器策略（COOP），防止其他域打开/控制窗口
	RspHdrCrossOriginOpenerPolicy string `gorm:"column:rsp_hdr_cross_origin_opener_policy;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrCrossOriginOpenerPolicy"`
	// RspHdrCrossOriginResourcePolicy 跨源资源策略（CORP），防止从其他域读取应用此标头的资源的响应
	RspHdrCrossOriginResourcePolicy string `gorm:"column:rsp_hdr_cross_origin_resource_policy;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrCrossOriginResourcePolicy"`
	// RspHdrContentSecurityPolicy 内容安全策略（CSP），控制用户代理可以为给定页面加载哪些资源
	RspHdrContentSecurityPolicy string `gorm:"column:rsp_hdr_content_security_policy;type:String CODEC(ZSTD(3))" json:"rspHdrContentSecurityPolicy"`
	// RspHdrContentSecurityPolicyReportOnly CSP 仅报告模式，允许通过监控（不强制执行）策略效果进行实验
	RspHdrContentSecurityPolicyReportOnly string `gorm:"column:rsp_hdr_content_security_policy_report_only;type:String CODEC(ZSTD(3))" json:"rspHdrContentSecurityPolicyReportOnly"`
	// RspHdrExpectCT 证书透明度期望，允许网站报告和执行证书透明度要求
	RspHdrExpectCT string `gorm:"column:rsp_hdr_expect_ct;type:String CODEC(ZSTD(3))" json:"rspHdrExpectCt"`
	// RspHdrPermissionsPolicy 权限策略，允许和拒绝在网站自身框架和嵌入 iframe 中使用浏览器特性
	RspHdrPermissionsPolicy string `gorm:"column:rsp_hdr_permissions_policy;type:String CODEC(ZSTD(3))" json:"rspHdrPermissionsPolicy"`
	// RspHdrStrictTransportSecurity 严格传输安全（HSTS），强制使用 HTTPS 而不是 HTTP 进行通信
	RspHdrStrictTransportSecurity string `gorm:"column:rsp_hdr_strict_transport_security;type:String CODEC(ZSTD(3))" json:"rspHdrStrictTransportSecurity"`
	// RspHdrXContentTypeOptions 内容类型选项，禁用 MIME 嗅探并强制浏览器使用 Content-Type 中声明的类型
	RspHdrXContentTypeOptions string `gorm:"column:rsp_hdr_x_content_type_options;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrXContentTypeOptions"`
	// RspHdrXFrameOptions 框架选项（XFO），指示是否允许浏览器在 frame/iframe/embed/object 中渲染页面
	RspHdrXFrameOptions string `gorm:"column:rsp_hdr_x_frame_options;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrXFrameOptions"`
	// RspHdrXPermittedCrossDomainPolicies 允许的跨域策略，覆盖跨域策略文件以防止不希望的请求
	RspHdrXPermittedCrossDomainPolicies string `gorm:"column:rsp_hdr_x_permitted_cross_domain_policies;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrXPermittedCrossDomainPolicies"`
	// RspHdrXPoweredBy 技术引擎标识，可能由托管环境或框架设置，包含有关技术栈的信息
	RspHdrXPoweredBy string `gorm:"column:rsp_hdr_x_powered_by;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrXPoweredBy"`
	// RspHdrXXSSProtection XSS 保护，启用浏览器的跨站脚本攻击（XSS）过滤机制
	RspHdrXXSSProtection string `gorm:"column:rsp_hdr_x_xss_protection;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrXXssProtection"`

	// ======================== 服务器发送事件 (Server-Sent Events) ========================

	// RspHdrReportingEndpoints 报告端点，指定浏览器应使用 Reporting API 发送警告和错误报告的服务器端点
	RspHdrReportingEndpoints string `gorm:"column:rsp_hdr_reporting_endpoints;type:String CODEC(ZSTD(3))" json:"rspHdrReportingEndpoints"`
	// RspHdrReportTo 报告目标，指定浏览器应使用 Reporting API 发送报告的服务器端点（旧版）
	RspHdrReportTo string `gorm:"column:rsp_hdr_report_to;type:String CODEC(ZSTD(3))" json:"rspHdrReportTo"`

	// ======================== 传输编码 (Transfer Coding) ========================

	// RspHdrTransferEncoding 传输编码，指定用于将资源安全传输给用户的编码形式，如 chunked
	RspHdrTransferEncoding string `gorm:"column:rsp_hdr_transfer_encoding;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrTransferEncoding"`
	// RspHdrTrailer 尾部字段声明，允许发送方在分块消息的末尾包含额外的元数据字段
	RspHdrTrailer string `gorm:"column:rsp_hdr_trailer;type:String CODEC(ZSTD(3))" json:"rspHdrTrailer"`

	// ======================== WebSocket ========================

	// RspHdrSecWebSocketAccept WebSocket 握手接受，指示服务器愿意升级到 WebSocket 连接
	// 使用 Crypto 加密存储，WebSocket 握手响应涉及连接安全
	RspHdrSecWebSocketAccept *serializer.Crypto `gorm:"column:rsp_hdr_sec_websocket_accept;type:String CODEC(ZSTD(3));serializer:crypto" json:"rspHdrSecWebsocketAccept" crypto:"mode=\"aes-gcm\",offset=12807,length=32"`
	// RspHdrSecWebSocketProtocol WebSocket 子协议，指示服务器从客户端的偏好中选择的子协议
	RspHdrSecWebSocketProtocol string `gorm:"column:rsp_hdr_sec_websocket_protocol;type:String CODEC(ZSTD(3))" json:"rspHdrSecWebsocketProtocol"`
	// RspHdrSecWebSocketExtensions WebSocket 扩展，指示服务器从客户端的偏好中选择的扩展
	RspHdrSecWebSocketExtensions string `gorm:"column:rsp_hdr_sec_websocket_extensions;type:String CODEC(ZSTD(3))" json:"rspHdrSecWebsocketExtensions"`

	// ======================== 客户端提示 (Client Hints) ========================

	// RspHdrAcceptCH 接受客户端提示，服务器宣告支持哪些客户端提示标头
	RspHdrAcceptCH string `gorm:"column:rsp_hdr_accept_ch;type:String CODEC(ZSTD(3))" json:"rspHdrAcceptCh"`
	// RspHdrCriticalCH 关键客户端提示，服务器指定哪些接受的客户端提示为关键提示
	RspHdrCriticalCH string `gorm:"column:rsp_hdr_critical_ch;type:String CODEC(ZSTD(3))" json:"rspHdrCriticalCh"`

	// ======================== 归因报告 (Attribution Reporting) ========================

	// RspHdrAttributionReportingEligible 归因报告资格，指示当前响应有资格注册归因来源或触发器
	RspHdrAttributionReportingEligible string `gorm:"column:rsp_hdr_attribution_reporting_eligible;type:String CODEC(ZSTD(3))" json:"rspHdrAttributionReportingEligible"`
	// RspHdrAttributionReportingRegisterSource 归因报告注册来源，用于注册归因来源
	RspHdrAttributionReportingRegisterSource string `gorm:"column:rsp_hdr_attribution_reporting_register_source;type:String CODEC(ZSTD(3))" json:"rspHdrAttributionReportingRegisterSource"`
	// RspHdrAttributionReportingRegisterTrigger 归因报告注册触发器，用于注册归因触发器
	RspHdrAttributionReportingRegisterTrigger string `gorm:"column:rsp_hdr_attribution_reporting_register_trigger;type:String CODEC(ZSTD(3))" json:"rspHdrAttributionReportingRegisterTrigger"`

	// ======================== 追踪与运维 (Tracing & Operations) ========================

	// RspHdrXRequestID 响应侧请求唯一标识，通常回显请求头中的同名值
	RspHdrXRequestID string `gorm:"column:rsp_hdr_x_request_id;type:String CODEC(ZSTD(3))" json:"rspHdrXRequestID"`
	// RspHdrXCorrelationID 响应侧关联标识，用于跨服务串联同一业务请求
	RspHdrXCorrelationID string `gorm:"column:rsp_hdr_x_correlation_id;type:String CODEC(ZSTD(3))" json:"rspHdrXCorrelationID"`
	// RspHdrTraceparent W3C Trace Context 追踪上下文，由服务端生成或继承
	RspHdrTraceparent string `gorm:"column:rsp_hdr_traceparent;type:String CODEC(ZSTD(3))" json:"rspHdrTraceparent"`
	// RspHdrTracestate W3C Trace Context 供应商追踪状态
	RspHdrTracestate string `gorm:"column:rsp_hdr_tracestate;type:String CODEC(ZSTD(3))" json:"rspHdrTracestate"`
	// RspHdrXCache 缓存命中状态，如 HIT、MISS、BYPASS，由 CDN/反向代理注入
	RspHdrXCache string `gorm:"column:rsp_hdr_x_cache;type:LowCardinality(String) CODEC(ZSTD(3))" json:"rspHdrXCache"`
	// RspHdrCfRay Cloudflare 请求标识，可用于向 CDN 侧追溯
	RspHdrCfRay string `gorm:"column:rsp_hdr_cf_ray;type:String CODEC(ZSTD(3))" json:"rspHdrCfRay"`
	// RspHdrXRunTime 框架注入的请求处理耗时，如 0.045
	RspHdrXRunTime string `gorm:"column:rsp_hdr_x_run_time;type:String CODEC(ZSTD(3))" json:"rspHdrXRunTime"`
	// RspHdrContentMD5 响应体的 MD5 摘要（Base64），用于完整性校验
	RspHdrContentMD5 string `gorm:"column:rsp_hdr_content_md5;type:String CODEC(ZSTD(3))" json:"rspHdrContentMd5"`

	// ======================== 其他 (Other) ========================

	// RspHdrDate 消息创建日期和时间
	RspHdrDate string `gorm:"column:rsp_hdr_date;type:String CODEC(ZSTD(3))" json:"rspHdrDate"`
	// RspHdrLink 链接关系，提供在 HTTP 标头中序列化链接的方法，语义上等同于 HTML <link> 元素
	RspHdrLink string `gorm:"column:rsp_hdr_link;type:String CODEC(ZSTD(3))" json:"rspHdrLink"`
	// RspHdrRetryAfter 重试时间，指示用户代理在进行后续请求前应等待的时间（秒或日期）
	RspHdrRetryAfter string `gorm:"column:rsp_hdr_retry_after;type:String CODEC(ZSTD(3))" json:"rspHdrRetryAfter"`
	// RspHdrServerTiming 服务器时间，传达请求-响应周期中的一个或多个性能参数或描述
	RspHdrServerTiming string `gorm:"column:rsp_hdr_server_timing;type:String CODEC(ZSTD(3))" json:"rspHdrServerTiming"`
	// RspHdrServiceWorker Service Worker 标识，包含在 SW 脚本资源的获取请求中
	RspHdrServiceWorker string `gorm:"column:rsp_hdr_service_worker;type:String CODEC(ZSTD(3))" json:"rspHdrServiceWorker"`
	// RspHdrServiceWorkerAllowed Service Worker 允许路径，移除 SW 注册的路径限制
	RspHdrServiceWorkerAllowed string `gorm:"column:rsp_hdr_service_worker_allowed;type:String CODEC(ZSTD(3))" json:"rspHdrServiceWorkerAllowed"`
	// RspHdrSourceMap 源代码映射，链接到源代码映射文件以便调试器可逐步执行原始源代码
	RspHdrSourceMap string `gorm:"column:rsp_hdr_source_map;type:String CODEC(ZSTD(3))" json:"rspHdrSourceMap"`
	// RspHdrUpgrade 协议升级，用于将已建立的连接升级为不同协议
	RspHdrUpgrade string `gorm:"column:rsp_hdr_upgrade;type:String CODEC(ZSTD(3))" json:"rspHdrUpgrade"`
	// RspHdrAltSvc 替代服务，用于列出访问该服务的替代方式（不同协议/端口）
	RspHdrAltSvc string `gorm:"column:rsp_hdr_alt_svc;type:String CODEC(ZSTD(3))" json:"rspHdrAltSvc"`
	// RspHdrPriority 资源优先级，服务器在响应中可用于重新调整请求的优先级
	RspHdrPriority string `gorm:"column:rsp_hdr_priority;type:String CODEC(ZSTD(3))" json:"rspHdrPriority"`
}

// NewHttpResponseHeaders 从 HTTP 响应构建响应头宽表模型，涉敏头（认证质询、Set-Cookie、WebSocket 握手接受）以 Crypto 加密存储。
func NewHttpResponseHeaders(resp *http.Response) *HttpResponseHeaders {
	return &HttpResponseHeaders{
		// 认证（加密存储）
		RspHdrWWWAuthenticate:   newCrypto(headerValue(resp.Header, base.HdrWWWAuthenticate)),
		RspHdrProxyAuthenticate: newCrypto(headerValue(resp.Header, base.HdrProxyAuthenticate)),
		// 缓存
		RspHdrAge:           parseInt64(headerValue(resp.Header, base.HdrAge)),
		RspHdrCacheControl:  headerValue(resp.Header, base.HdrCacheControl),
		RspHdrClearSiteData: headerValue(resp.Header, base.HdrClearSiteData),
		RspHdrExpires:       headerValue(resp.Header, base.HdrExpires),
		RspHdrNoVarySearch:  headerValue(resp.Header, base.HdrNoVarySearch),
		// 条件请求
		RspHdrLastModified: headerValue(resp.Header, base.HdrLastModified),
		RspHdrETag:         headerValue(resp.Header, base.HdrETag),
		RspHdrVary:         headerValue(resp.Header, base.HdrVary),
		// 连接管理
		RspHdrConnection: headerValue(resp.Header, base.HdrConnection),
		RspHdrKeepAlive:  headerValue(resp.Header, base.HdrKeepAlive),
		// 内容协商
		RspHdrAcceptPatch: headerValue(resp.Header, base.HdrAcceptPatch),
		RspHdrAcceptPost:  headerValue(resp.Header, base.HdrAcceptPost),
		// Cookie（加密存储）
		RspHdrSetCookie: newCrypto(headerValue(resp.Header, base.HdrSetCookie)),
		// CORS
		RspHdrAccessControlAllowCredentials: headerValue(resp.Header, base.HdrAccessControlAllowCredentials),
		RspHdrAccessControlAllowHeaders:     headerValue(resp.Header, base.HdrAccessControlAllowHeaders),
		RspHdrAccessControlAllowMethods:     headerValue(resp.Header, base.HdrAccessControlAllowMethods),
		RspHdrAccessControlAllowOrigin:      headerValue(resp.Header, base.HdrAccessControlAllowOrigin),
		RspHdrAccessControlExposeHeaders:    headerValue(resp.Header, base.HdrAccessControlExposeHeaders),
		RspHdrAccessControlMaxAge:           parseInt64(headerValue(resp.Header, base.HdrAccessControlMaxAge)),
		RspHdrTimingAllowOrigin:             headerValue(resp.Header, base.HdrTimingAllowOrigin),
		// 下载
		RspHdrContentDisposition: headerValue(resp.Header, base.HdrContentDisposition),
		// 摘要
		RspHdrContentDigest: headerValue(resp.Header, base.HdrContentDigest),
		RspHdrReprDigest:    headerValue(resp.Header, base.HdrReprDigest),
		// 消息主体
		RspHdrContentType:     headerValue(resp.Header, base.HdrContentType),
		RspHdrContentLength:   resp.ContentLength,
		RspHdrContentEncoding: headerValue(resp.Header, base.HdrContentEncoding),
		RspHdrContentLanguage: headerValue(resp.Header, base.HdrContentLanguage),
		RspHdrContentLocation: headerValue(resp.Header, base.HdrContentLocation),
		// 代理
		RspHdrForwarded: headerValue(resp.Header, base.HdrForwarded),
		RspHdrVia:       headerValue(resp.Header, base.HdrVia),
		// 范围请求
		RspHdrAcceptRanges: headerValue(resp.Header, base.HdrAcceptRanges),
		RspHdrContentRange: headerValue(resp.Header, base.HdrContentRange),
		// 重定向
		RspHdrLocation: headerValue(resp.Header, base.HdrLocation),
		RspHdrRefresh:  headerValue(resp.Header, base.HdrRefresh),
		// 响应上下文
		RspHdrAllow:  headerValue(resp.Header, base.HdrAllow),
		RspHdrServer: headerValue(resp.Header, base.HdrServer),
		// 安全
		RspHdrCrossOriginEmbedderPolicy:       headerValue(resp.Header, base.HdrCrossOriginEmbedderPolicy),
		RspHdrCrossOriginOpenerPolicy:         headerValue(resp.Header, base.HdrCrossOriginOpenerPolicy),
		RspHdrCrossOriginResourcePolicy:       headerValue(resp.Header, base.HdrCrossOriginResourcePolicy),
		RspHdrContentSecurityPolicy:           headerValue(resp.Header, base.HdrContentSecurityPolicy),
		RspHdrContentSecurityPolicyReportOnly: headerValue(resp.Header, base.HdrContentSecurityPolicyReportOnly),
		RspHdrExpectCT:                        headerValue(resp.Header, base.HdrExpectCT),
		RspHdrPermissionsPolicy:               headerValue(resp.Header, base.HdrPermissionsPolicy),
		RspHdrStrictTransportSecurity:         headerValue(resp.Header, base.HdrStrictTransportSecurity),
		RspHdrXContentTypeOptions:             headerValue(resp.Header, base.HdrXContentTypeOptions),
		RspHdrXFrameOptions:                   headerValue(resp.Header, base.HdrXFrameOptions),
		RspHdrXPermittedCrossDomainPolicies:   headerValue(resp.Header, base.HdrXPermittedCrossDomainPolicies),
		RspHdrXPoweredBy:                      headerValue(resp.Header, base.HdrXPoweredBy),
		RspHdrXXSSProtection:                  headerValue(resp.Header, base.HdrXXssProtection),
		// 服务器发送事件
		RspHdrReportingEndpoints: headerValue(resp.Header, base.HdrReportingEndpoints),
		RspHdrReportTo:           headerValue(resp.Header, base.HdrReportTo),
		// 传输编码
		RspHdrTransferEncoding: headerValue(resp.Header, base.HdrTransferEncoding),
		RspHdrTrailer:          headerValue(resp.Header, base.HdrTrailer),
		// WebSocket（加密存储）
		RspHdrSecWebSocketAccept:     newCrypto(headerValue(resp.Header, base.HdrSecWebSocketAccept)),
		RspHdrSecWebSocketProtocol:   headerValue(resp.Header, base.HdrSecWebSocketProtocol),
		RspHdrSecWebSocketExtensions: headerValue(resp.Header, base.HdrSecWebSocketExtensions),
		// 客户端提示
		RspHdrAcceptCH:   headerValue(resp.Header, base.HdrAcceptCH),
		RspHdrCriticalCH: headerValue(resp.Header, base.HdrCriticalCH),
		// 归因报告
		RspHdrAttributionReportingEligible:        headerValue(resp.Header, base.HdrAttributionReportingEligible),
		RspHdrAttributionReportingRegisterSource:  headerValue(resp.Header, base.HdrAttributionReportingRegisterSource),
		RspHdrAttributionReportingRegisterTrigger: headerValue(resp.Header, base.HdrAttributionReportingRegisterTrigger),
		// 追踪与运维
		RspHdrXRequestID:     headerValue(resp.Header, base.HdrXRequestID),
		RspHdrXCorrelationID: headerValue(resp.Header, base.HdrXCorrelationID),
		RspHdrTraceparent:    headerValue(resp.Header, base.HdrTraceparent),
		RspHdrTracestate:     headerValue(resp.Header, base.HdrTracestate),
		RspHdrXCache:         headerValue(resp.Header, base.HdrXCache),
		RspHdrCfRay:          headerValue(resp.Header, base.HdrCFRay),
		RspHdrXRunTime:       headerValue(resp.Header, base.HdrXRunTime),
		RspHdrContentMD5:     headerValue(resp.Header, base.HdrContentMD5),
		// 其他
		RspHdrDate:                 headerValue(resp.Header, base.HdrDate),
		RspHdrLink:                 headerValue(resp.Header, base.HdrLink),
		RspHdrRetryAfter:           headerValue(resp.Header, base.HdrRetryAfter),
		RspHdrServerTiming:         headerValue(resp.Header, base.HdrServerTiming),
		RspHdrServiceWorker:        headerValue(resp.Header, base.HdrServiceWorker),
		RspHdrServiceWorkerAllowed: headerValue(resp.Header, base.HdrServiceWorkerAllowed),
		RspHdrSourceMap:            headerValue(resp.Header, base.HdrSourceMap),
		RspHdrUpgrade:              headerValue(resp.Header, base.HdrUpgrade),
		RspHdrAltSvc:               headerValue(resp.Header, base.HdrAltSvc),
		RspHdrPriority:             headerValue(resp.Header, base.HdrPriority),
	}
}

// HttpExtraHeaders 表示宽表列未覆盖的剩余 HTTP 头部信息
// 宽表按 MDN 标准头逐列提取，标准之外的自定义头（X-*、厂商头、私有头等）由本结构以加密 JSON 对象
// 全量留存，明文为「头名 -> 全部取值」的映射（保留多值与顺序），形如 {"X-Trace-Id":["a","b"]}。
// 自定义头同样可能携带凭据（X-Api-Key、X-Auth-Token 等），故与宽表涉敏头一致按字段级密钥加密存储，
// 明文只能经明文查看链路解密；该列只服务详情展示与取证回溯，不建索引、不参与过滤与聚合。
type HttpExtraHeaders struct {
	// ReqExtraHeaders 请求头中宽表未覆盖的剩余头，明文为 JSON 对象文本，加密存储；无剩余头时为空值
	ReqExtraHeaders *serializer.Crypto `gorm:"column:req_extra_headers;type:String CODEC(ZSTD(3));serializer:crypto" json:"reqExtraHeaders" crypto:"mode=\"aes-gcm\",offset=65472,length=32"`
	// RspExtraHeaders 响应头中宽表未覆盖的剩余头，明文为 JSON 对象文本，加密存储；无剩余头时为空值
	RspExtraHeaders *serializer.Crypto `gorm:"column:rsp_extra_headers;type:String CODEC(ZSTD(3));serializer:crypto" json:"rspExtraHeaders" crypto:"mode=\"aes-gcm\",offset=65504,length=32"`
}

// requestHeaderColumns 宽表 HttpRequestHeaders 已提取的请求头名集合。
// 与 NewHttpRequestHeaders 中的字段一一对应：新增宽表列时必须同步补充，
// 否则该头会同时落进宽表列与 req_extra_headers，形成重复存储。
var requestHeaderColumns = headerColumnSet(
	base.HdrAuthorization,
	base.HdrProxyAuthorization,
	base.HdrCacheControl,
	base.HdrIfMatch,
	base.HdrIfNoneMatch,
	base.HdrIfModifiedSince,
	base.HdrIfUnmodifiedSince,
	base.HdrIfRange,
	base.HdrConnection,
	base.HdrKeepAlive,
	base.HdrAccept,
	base.HdrAcceptEncoding,
	base.HdrAcceptLanguage,
	base.HdrExpect,
	base.HdrMaxForwards,
	base.HdrCookie,
	base.HdrOrigin,
	base.HdrAccessControlRequestHeaders,
	base.HdrAccessControlRequestMethod,
	base.HdrContentType,
	base.HdrContentLength,
	base.HdrContentEncoding,
	base.HdrContentLanguage,
	base.HdrForwarded,
	base.HdrVia,
	base.HdrXForwardedFor,
	base.HdrXRealIP,
	base.HdrXForwardedProto,
	base.HdrXForwardedHost,
	base.HdrXForwardedPort,
	base.HdrXRequestID,
	base.HdrXCorrelationID,
	base.HdrTraceparent,
	base.HdrTracestate,
	base.HdrBaggage,
	base.HdrRange,
	base.HdrFrom,
	base.HdrHost,
	base.HdrReferer,
	base.HdrReferrerPolicy,
	base.HdrUserAgent,
	base.HdrTE,
	base.HdrTransferEncoding,
	base.HdrTrailer,
	base.HdrSecWebSocketKey,
	base.HdrSecWebSocketVersion,
	base.HdrSecWebSocketProtocol,
	base.HdrSecWebSocketExtensions,
	base.HdrSecFetchSite,
	base.HdrSecFetchMode,
	base.HdrSecFetchUser,
	base.HdrSecFetchDest,
	base.HdrSecPurpose,
	base.HdrServiceWorkerNavigationPreload,
	base.HdrSecCHUA,
	base.HdrSecCHUAArch,
	base.HdrSecCHUABitness,
	base.HdrSecCHUAFullVersion,
	base.HdrSecCHUAFullVersionList,
	base.HdrSecCHUAMobile,
	base.HdrSecCHUAModel,
	base.HdrSecCHUAPlatform,
	base.HdrSecCHUAPlatformVersion,
	base.HdrSecCHUAWoW64,
	base.HdrSecCHPrefersColorScheme,
	base.HdrSecCHPrefersReducedMotion,
	base.HdrSecCHPrefersReducedTransparency,
	base.HdrWantContentDigest,
	base.HdrWantReprDigest,
	base.HdrContentDigest,
	base.HdrReprDigest,
	base.HdrDigest,
	base.HdrUpgradeInsecureRequests,
	base.HdrDate,
	base.HdrLink,
	base.HdrUpgrade,
	base.HdrPriority,
	base.HdrAltUsed,
)

// responseHeaderColumns 宽表 HttpResponseHeaders 已提取的响应头名集合。
// 同步要求同 requestHeaderColumns：新增宽表列时必须在此补充对应头名。
var responseHeaderColumns = headerColumnSet(
	base.HdrWWWAuthenticate,
	base.HdrProxyAuthenticate,
	base.HdrAge,
	base.HdrCacheControl,
	base.HdrClearSiteData,
	base.HdrExpires,
	base.HdrNoVarySearch,
	base.HdrLastModified,
	base.HdrETag,
	base.HdrVary,
	base.HdrConnection,
	base.HdrKeepAlive,
	base.HdrAcceptPatch,
	base.HdrAcceptPost,
	base.HdrSetCookie,
	base.HdrAccessControlAllowCredentials,
	base.HdrAccessControlAllowHeaders,
	base.HdrAccessControlAllowMethods,
	base.HdrAccessControlAllowOrigin,
	base.HdrAccessControlExposeHeaders,
	base.HdrAccessControlMaxAge,
	base.HdrTimingAllowOrigin,
	base.HdrContentDisposition,
	base.HdrContentDigest,
	base.HdrReprDigest,
	base.HdrContentType,
	base.HdrContentLength,
	base.HdrContentEncoding,
	base.HdrContentLanguage,
	base.HdrContentLocation,
	base.HdrForwarded,
	base.HdrVia,
	base.HdrAcceptRanges,
	base.HdrContentRange,
	base.HdrLocation,
	base.HdrRefresh,
	base.HdrAllow,
	base.HdrServer,
	base.HdrCrossOriginEmbedderPolicy,
	base.HdrCrossOriginOpenerPolicy,
	base.HdrCrossOriginResourcePolicy,
	base.HdrContentSecurityPolicy,
	base.HdrContentSecurityPolicyReportOnly,
	base.HdrExpectCT,
	base.HdrPermissionsPolicy,
	base.HdrStrictTransportSecurity,
	base.HdrXContentTypeOptions,
	base.HdrXFrameOptions,
	base.HdrXPermittedCrossDomainPolicies,
	base.HdrXPoweredBy,
	base.HdrXXssProtection,
	base.HdrReportingEndpoints,
	base.HdrReportTo,
	base.HdrTransferEncoding,
	base.HdrTrailer,
	base.HdrSecWebSocketAccept,
	base.HdrSecWebSocketProtocol,
	base.HdrSecWebSocketExtensions,
	base.HdrAcceptCH,
	base.HdrCriticalCH,
	base.HdrAttributionReportingEligible,
	base.HdrAttributionReportingRegisterSource,
	base.HdrAttributionReportingRegisterTrigger,
	base.HdrXRequestID,
	base.HdrXCorrelationID,
	base.HdrTraceparent,
	base.HdrTracestate,
	base.HdrXCache,
	base.HdrCFRay,
	base.HdrXRunTime,
	base.HdrContentMD5,
	base.HdrDate,
	base.HdrLink,
	base.HdrRetryAfter,
	base.HdrServerTiming,
	base.HdrServiceWorker,
	base.HdrServiceWorkerAllowed,
	base.HdrSourceMap,
	base.HdrUpgrade,
	base.HdrAltSvc,
	base.HdrPriority,
)

// headerColumnSet 把头名常量列表转为规范化头名集合，供剩余头提取做差集。
// 请求与响应的头名常量遵循 RFC 9110 拼写，规范化后可覆盖 net/http 解析出的同名键。
func headerColumnSet(names ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(names))
	for _, name := range names {
		set[http.CanonicalHeaderKey(name)] = struct{}{}
	}
	return set
}

// NewHttpRequestExtraHeaders 提取请求头中未被宽表覆盖的剩余头，以字段级密钥加密后存储。
func NewHttpRequestExtraHeaders(h http.Header) *serializer.Crypto {
	return newCrypto(extraHeadersJSON(h, requestHeaderColumns))
}

// NewHttpResponseExtraHeaders 提取响应头中未被宽表覆盖的剩余头，以字段级密钥加密后存储。
func NewHttpResponseExtraHeaders(h http.Header) *serializer.Crypto {
	return newCrypto(extraHeadersJSON(h, responseHeaderColumns))
}

// extraHeadersJSON 返回 h 中未被 covered 覆盖的头，序列化为 JSON 对象文本（加密前的明文）。
// 键统一为规范化头名，同名的多条取值按原顺序保留；h 为 nil 或无剩余头时返回空串，
// 由加密序列化器按空值处理，避免为「无剩余头」的绝大多数请求写入无意义的加密块。
func extraHeadersJSON(h http.Header, covered map[string]struct{}) string {
	extra := make(map[string][]string)
	for name, values := range h {
		canonical := http.CanonicalHeaderKey(name)
		if _, ok := covered[canonical]; ok {
			continue
		}
		extra[canonical] = append(extra[canonical], values...)
	}
	if len(extra) == 0 {
		return ""
	}
	// map[string][]string 仅含字符串与切片，序列化不会失败
	data, _ := json.Marshal(extra)
	return string(data)
}

// HttpRequestBody 表示HTTP请求正文信息
// 包含HTTP请求的方法与主体内容，头部字段见 HttpRequestHeaders
type HttpRequestBody struct {
	// Method HTTP请求方法，如GET、POST、PUT、DELETE等
	Method models.HTTPMethod `gorm:"type:LowCardinality(String) CODEC(ZSTD(3))" json:"method"`
	// ReqBody 请求主体在 S3 中的对象键（经 s3crypto 序列化器封装），空值表示内容为空
	ReqBody serializer.S3Crypto `gorm:"type:String CODEC(ZSTD(3));serializer:s3crypto" json:"reqBody" s3crypto:"offset=45928,length=32"`
	// ReqBodyHash 请求主体内容的 HMAC-SHA256 摘要（hex 编码，带密钥防离线爆破），
	// 经 hash 序列化器封装，空内容时为空内容的摘要
	ReqBodyHash serializer.Hash `gorm:"type:String CODEC(ZSTD(3));serializer:hash" json:"reqBodyHash" hash:"offset=12808,length=32"`
	// ReqBodyLength 请求主体内容的字节长度，空内容时为 0
	ReqBodyLength int64 `gorm:"type:Int64 CODEC(ZSTD(3))" json:"reqBodyLength"`
}

// bodyStoreResult 正文存储结果，包含 S3 对象键、内容摘要与内容长度
type bodyStoreResult struct {
	// Key S3 对象键，内容为空时为空字符串，不执行上传
	Key string
	// Hash 内容 HMAC-SHA256 摘要（hex 编码，带密钥防离线爆破），空内容时为空内容的摘要
	Hash string
	// Length 内容字节长度，空内容时为 0
	Length int64
}

// storeBody 将请求/响应体内容上传至 S3，并返回对象键、内容摘要与内容长度。
// tenant 是对象键的租户前缀，同时把去重范围收敛到本租户内。
// 为避免全量缓冲正文导致内存占用不稳定，先将内容流式写入本地临时文件，
// 写入过程中同步计算带密钥的 HMAC-SHA256 摘要（内存占用恒定，与正文大小无关）。
// 摘要与对象键同源：对象键即「前缀 + 租户 + 摘要 + 扩展名」，故摘要不可离线伪造，
// 避免明文摘要经 req_body / rsp_body 列泄漏内容指纹。
// 依据摘要确定最终对象键后，通过 Exists 判断是否已存在：
//   - 已存在：跳过上传，直接复用（内容寻址去重，避免重复数据冗余存储与重复上传）
//   - 不存在：从临时文件上传
//
// 内容为空时返回空对象键，不执行上传，但摘要与长度仍如实记录。
func storeBody(ctx context.Context, client *s3.S3Client, reader io.Reader, req bool, cryptoKey, hashKey []byte, tenant string) (*bodyStoreResult, error) {
	// 流式写入临时文件并同步计算摘要，磁盘暂存替代内存全量缓冲
	h := hmac.New(sha256.New, hashKey)
	tmpFile, err := s3.NewStagingTempFile()
	if err != nil {
		return nil, errors.WithStack(err)
	}
	defer tmpFile.Close()
	defer os.Remove(tmpFile.Name())
	size, err := io.Copy(io.MultiWriter(tmpFile, h), reader)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	hash := hex.EncodeToString(h.Sum(nil))
	// 内容为空时返回空对象键，避免在 oss 内存储无效空文件
	if size == 0 {
		return &bodyStoreResult{Hash: hash}, nil
	}
	key := objectKey(tenant, hash, req)
	// 最终键已存在时直接复用，跳过上传
	finalZkcn := s3.NewZkcn(client, key, cryptoKey, 0)
	if exists, err := finalZkcn.Exists(ctx); err != nil {
		return nil, errors.WithStack(err)
	} else if !exists {
		// 从临时文件读取并上传，避免重复内容重复上传
		if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
			return nil, errors.WithStack(err)
		}
		if _, err := finalZkcn.Store(ctx, tmpFile); err != nil {
			return nil, errors.WithStack(err)
		}
	}
	return &bodyStoreResult{Key: key, Hash: hash, Length: size}, nil
}

// NewHttpRequestBody 构建HTTP请求正文信息
// 将解压后的请求体上传至 S3，并以内容摘要作为对象键实现去重存储。
// 摘要密钥与 S3 加密密钥均由请求正文字段的标签就地派生，与落库序列化器同源。
func NewHttpRequestBody(ctx context.Context, client *s3.S3Client, req *http.Request, tenant string) (*HttpRequestBody, error) {
	defer req.Body.Close()
	body, err := decompressRequestBody(req)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	defer body.Close()
	hashKey, err := crypto.HashKeyForField(&HttpRequestBody{}, "reqBodyHash", "json")
	if err != nil {
		return nil, errors.WithStack(err)
	}
	cryptoKey, err := crypto.S3CryptoKeyForField(&HttpRequestBody{}, "reqBody", "json")
	if err != nil {
		return nil, errors.WithStack(err)
	}
	result, err := storeBody(ctx, client, body, true, cryptoKey, hashKey, tenant)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &HttpRequestBody{
		Method:        models.HTTPMethod(req.Method),
		ReqBody:       serializer.NewS3Crypto(result.Key),
		ReqBodyHash:   serializer.NewHashDigest(result.Hash),
		ReqBodyLength: result.Length,
	}, nil
}

// HttpResponseBody 表示HTTP响应正文信息
// 包含HTTP响应的主体内容，头部字段见 HttpResponseHeaders
type HttpResponseBody struct {
	// RspBody 响应主体在 S3 中的对象键（经 s3crypto 序列化器封装），空值表示内容为空
	RspBody serializer.S3Crypto `gorm:"type:String CODEC(ZSTD(3));serializer:s3crypto" json:"rspBody" s3crypto:"offset=61087,length=32"`
	// RspBodyHash 响应主体内容的 HMAC-SHA256 摘要（hex 编码，带密钥防离线爆破），
	// 经 hash 序列化器封装，空内容时为空内容的摘要
	RspBodyHash serializer.Hash `gorm:"type:String CODEC(ZSTD(3));serializer:hash" json:"rspBodyHash" hash:"offset=12809,length=32"`
	// RspBodyLength 响应主体内容的字节长度，空内容时为 0
	RspBodyLength int64 `gorm:"type:Int64 CODEC(ZSTD(3))" json:"rspBodyLength"`
}

// NewHttpResponseBody 构建HTTP响应正文信息
// 将解压后的响应体上传至 S3，并以内容摘要作为对象键实现去重存储。
// 摘要密钥与 S3 加密密钥均由响应正文字段的标签就地派生，与落库序列化器同源。
func NewHttpResponseBody(ctx context.Context, client *s3.S3Client, resp *http.Response, tenant string) (*HttpResponseBody, error) {
	defer resp.Body.Close()
	body, err := decompressResponseBody(resp)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	defer body.Close()
	hashKey, err := crypto.HashKeyForField(&HttpResponseBody{}, "rspBodyHash", "json")
	if err != nil {
		return nil, errors.WithStack(err)
	}
	cryptoKey, err := crypto.S3CryptoKeyForField(&HttpResponseBody{}, "rspBody", "json")
	if err != nil {
		return nil, errors.WithStack(err)
	}
	result, err := storeBody(ctx, client, body, false, cryptoKey, hashKey, tenant)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &HttpResponseBody{
		RspBody:       serializer.NewS3Crypto(result.Key),
		RspBodyHash:   serializer.NewHashDigest(result.Hash),
		RspBodyLength: result.Length,
	}, nil
}

// TcpFingerprint 表示 HttpTransport 上的 TCP 指纹（客户端/服务端），
// 来源于 pcap 导入阶段写入 tcp 包表的指纹，经组包器 StreamMeta 透传填充。
type TcpFingerprint struct {
	// ClientOS 客户端操作系统
	ClientOS string `gorm:"column:fp_tcp_client_os;type:String CODEC(ZSTD(3))" json:"fpTcpClientOs"`
	// ClientOSQuality 客户端操作系统识别置信度
	ClientOSQuality float64 `gorm:"column:fp_tcp_client_os_quality;type:Float64 CODEC(ZSTD(3))" json:"fpTcpClientOsQuality"`
	// ClientSig 客户端 TCP 签名
	ClientSig string `gorm:"column:fp_tcp_client_sig;type:String CODEC(ZSTD(3))" json:"fpTcpClientSig"`
	// ServerOS 服务端操作系统
	ServerOS string `gorm:"column:fp_tcp_server_os;type:String CODEC(ZSTD(3))" json:"fpTcpServerOs"`
	// ServerOSQuality 服务端操作系统识别置信度
	ServerOSQuality float64 `gorm:"column:fp_tcp_server_os_quality;type:Float64 CODEC(ZSTD(3))" json:"fpTcpServerOsQuality"`
	// ServerSig 服务端 TCP 签名
	ServerSig string `gorm:"column:fp_tcp_server_sig;type:String CODEC(ZSTD(3))" json:"fpTcpServerSig"`
	// MTU MTU 值
	MTU uint16 `gorm:"column:fp_tcp_mtu;type:UInt16 CODEC(ZSTD(3))" json:"fpTcpMtu"`
	// HandshakeCaptured 是否捕获到握手包样本（至少一端有 SYN / SYN-ACK）；
	// false 表示整条流没有握手样本，指纹字段为空不能归因于指纹库未命中
	HandshakeCaptured bool `gorm:"column:fp_tcp_handshake_captured;type:Bool CODEC(ZSTD(3))" json:"fpTcpHandshakeCaptured"`
}

// HttpFingerprint 表示 HttpTransport 上的 Http 指纹与设备类别猜测。
type HttpFingerprint struct {
	// Browser 浏览器
	Browser string `gorm:"column:fp_http_browser;type:String CODEC(ZSTD(3))" json:"fpHttpBrowser"`
	// BrowserQuality 浏览器识别置信度
	BrowserQuality float64 `gorm:"column:fp_http_browser_quality;type:Float64 CODEC(ZSTD(3))" json:"fpHttpBrowserQuality"`
	// Server 服务端软件
	Server string `gorm:"column:fp_http_server;type:String CODEC(ZSTD(3))" json:"fpHttpServer"`
	// ServerQuality 服务端软件识别置信度
	ServerQuality float64 `gorm:"column:fp_http_server_quality;type:Float64 CODEC(ZSTD(3))" json:"fpHttpServerQuality"`
	// Language HTTP 语言
	Language string `gorm:"column:fp_http_language;type:String CODEC(ZSTD(3))" json:"fpHttpLanguage"`
	// DeviceGuess 设备类别猜测，取值来自枚举类 deviceCategory
	DeviceGuess models.DeviceCategory `gorm:"column:fp_device_guess;type:String CODEC(ZSTD(3))" json:"fpDeviceGuess"`
}

// ApiMeta 表示 HTTP 流量的 API 归属信息，由 API 识别引擎在入库前回填。
// 未识别到 API 时 Api、ApiID 为空、ApiConfidence 为 0，
// 但 ApiBatch 仍记录本次识别所依据的 API 树批次，便于排查“为何未识别”。
// API 的 HTTP 方法与流量自身的 Method 恒等（方法层为精确匹配），故不重复存储。
type ApiMeta struct {
	// ApiID 识别到的 API 方法节点唯一标识，未识别时为空
	ApiID serializer.HexUUID `gorm:"column:api_id;type:FixedString(16) CODEC(ZSTD(3))" json:"apiID"`
	// Api 识别到的 API 路径模板（含端点），如 /api.example.com:443/users/<int>
	Api string `gorm:"column:api;type:String CODEC(ZSTD(3))" json:"api"`
	// ApiConfidence 识别置信度（0~1 之间），未识别时为 0
	ApiConfidence float64 `gorm:"column:api_confidence;type:Float64 CODEC(ZSTD(3))" json:"apiConfidence"`
	// ApiBatch 本次识别所依据的 API 树批次号，用于把流量行关联到 http_api_nodes / http_api_meta
	ApiBatch uint32 `gorm:"column:api_batch;type:UInt32 CODEC(ZSTD(3))" json:"apiBatch"`
}

// HttpTransport 表示HTTP传输层信息
// 完整的HTTP传输数据模型，组合了所有HTTP相关的元数据和内容信息
// 该结构体对应数据库中的http_transport表，用于存储完整的HTTP会话数据
//
// 结构组成:
//   - BaseMeta:             基础元数据，包含租户、捕获器、版本和会话ID
//   - TimestampMeta:        时间元数据，包含采集时间与入库时间
//   - TraceMeta:            跟踪元数据，包含链路追踪 ID
//   - HttpBase:             HTTP基础信息，包含客户端/服务器IP端口、协议版本与 TCP 流标识
//   - TcpFingerprint:       TCP指纹信息，包含客户端/服务端OS、签名与MTU特征
//   - HttpURI:              HTTP URI信息，包含URL的各个组成部分
//   - HttpResponseLine:     HTTP响应行信息，包含响应状态码、原因短语与响应协议版本
//   - HttpTiming:           HTTP时序信息，包含请求/响应耗时、TTFB 与事务总耗时
//   - HttpRequestBody:      HTTP请求正文信息，包含请求方法、主体和长度信息
//   - HttpRequestHeaders:   HTTP请求头信息，以宽表形式存储所有标准请求头字段
//   - HttpResponseBody:     HTTP响应正文信息，包含响应主体和长度信息
//   - HttpResponseHeaders:  HTTP响应头信息，以宽表形式存储所有标准响应头字段
//   - HttpExtraHeaders:     宽表未覆盖的剩余请求/响应头，以 JSON 对象全量留存
//   - HttpFingerprint:      Http指纹信息，包含浏览器、服务端与设备类别猜测
//   - ApiMeta:              API 识别结果，包含 API 归属与识别所依据的树批次
//   - IdentityMeta:         客户端 / 用户标识，包含身份规则提取的 client_id 与 user_id
//   - AppTailer:            应用层尾部信息，包含双向消费字节数与载荷偏移
//   - TagsMeta:             风险标签元数据
//
// 使用场景:
//   - HTTP流量分析和监控
//   - Web应用性能分析
//   - API调用追踪和调试
//   - 安全审计和入侵检测
type HttpTransport struct {
	// RowMeta 行唯一标识元数据，提供全局唯一 ID
	RowMeta
	// BaseMeta 基础元数据，提供数据隔离和会话标识
	BaseMeta
	// TimestampMeta 时间元数据，包含创建时间和业务时间戳
	TimestampMeta
	// TraceMeta 跟踪元数据，用以串联起相关的数据
	TraceMeta
	// HttpBase HTTP基础连接信息
	HttpBase
	// TcpFingerprint TCP被动指纹信息
	TcpFingerprint
	// HttpURI HTTP请求URI信息
	HttpURI
	// HttpResponseLine HTTP响应行信息
	HttpResponseLine
	// HttpTiming HTTP时序与延迟信息
	HttpTiming
	// HttpRequestBody HTTP请求正文信息
	HttpRequestBody
	// HttpRequestHeaders HTTP请求头信息
	HttpRequestHeaders
	// HttpResponseBody HTTP响应正文信息
	HttpResponseBody
	// HttpResponseHeaders HTTP响应头信息
	HttpResponseHeaders
	// HttpExtraHeaders 宽表未覆盖的剩余 HTTP 头部信息
	HttpExtraHeaders
	// HttpFingerprint Http指纹信息
	HttpFingerprint
	// ApiMeta API 识别结果
	ApiMeta
	// IdentityMeta 客户端 / 用户标识
	IdentityMeta
	// AppTailer 应用层尾部信息
	AppTailer
	// TagsMeta 风险标签元数据
	TagsMeta
}

// TableName 返回 HttpTransport 对应的数据库表名。
func (m *HttpTransport) TableName() string {
	return "http_transports"
}
