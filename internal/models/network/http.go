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

	"github.com/gopacket/gopacket/layers"
	"gorm.io/datatypes"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto/combine"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// objectKey 构造流量正文对象键：{prefix}{namespace}.{内容标识}.{ext}。
// 命名空间写进文件名前缀，使读取授权只需解析键内命名空间（见 internal/pkg/s3/key.go），
// 同时保留按类型前缀（body/request/、body/response/）配置桶生命周期规则的能力。
func objectKey(namespace, name string, req bool) string {
	if req {
		return fmt.Sprintf(`%s%s.%s.%s`, s3.BodyRequestPrefix, namespace, name, combine.FileExt)
	}
	return fmt.Sprintf(`%s%s.%s.%s`, s3.BodyResponsePrefix, namespace, name, combine.FileExt)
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
	switch req.Header.Get("Content-Encoding") {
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
	switch resp.Header.Get("Content-Encoding") {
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
	HttpVersion string `gorm:"type:LowCardinality(String) CODEC(ZSTD(3))" json:"httpVersion"`
	// StreamIndex 流索引，用于标识当前HTTP请求或响应的流
	StreamIndex uint32 `gorm:"type:UInt32 CODEC(ZSTD(3))" json:"streamIndex"`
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
	return &HttpURI{
		URL:      fmt.Sprintf(`%s://%s%s`, scheme, host, uri.Path),
		Scheme:   scheme,
		Host:     host,
		Path:     uri.Path,
		FileExt:  utils.FileExtension(uri.Path),
		Queries:  datatypes.JSON(query),
		Fragment: uri.Fragment,
	}, nil
}

// HttpTLS 表示TLS安全认证信息
// 包含HTTPS连接的安全传输层协议（TLS）相关信息
type HttpTLS struct {
	// TLSVersion TLS协议版本，如TLS 1.0、TLS 1.1、TLS 1.2、TLS 1.3等
	TLSVersion string
	// TLSCipher 加密套件，协商使用的加密算法组合
	TLSCipher string
	// TLSEncrypted 是否启用TLS加密，标识连接是否使用HTTPS
	TLSEncrypted bool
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

// NewHttpRequestHeaders 从 HTTP 请求构建请求头宽表模型，涉敏头（凭据、Cookie、WebSocket 握手密钥）以 Crypto 加密存储。
func NewHttpRequestHeaders(req *http.Request) *HttpRequestHeaders {
	return &HttpRequestHeaders{
		// 认证（加密存储）
		ReqHdrAuthorization:      newCrypto(req.Header.Get("Authorization")),
		ReqHdrProxyAuthorization: newCrypto(req.Header.Get("Proxy-Authorization")),
		// 缓存
		ReqHdrCacheControl: req.Header.Get("Cache-Control"),
		// 条件请求
		ReqHdrIfMatch:           req.Header.Get("If-Match"),
		ReqHdrIfNoneMatch:       req.Header.Get("If-None-Match"),
		ReqHdrIfModifiedSince:   req.Header.Get("If-Modified-Since"),
		ReqHdrIfUnmodifiedSince: req.Header.Get("If-Unmodified-Since"),
		ReqHdrIfRange:           req.Header.Get("If-Range"),
		// 连接管理
		ReqHdrConnection: req.Header.Get("Connection"),
		ReqHdrKeepAlive:  req.Header.Get("Keep-Alive"),
		// 内容协商
		ReqHdrAccept:         req.Header.Get("Accept"),
		ReqHdrAcceptEncoding: req.Header.Get("Accept-Encoding"),
		ReqHdrAcceptLanguage: req.Header.Get("Accept-Language"),
		// 控制
		ReqHdrExpect:      req.Header.Get("Expect"),
		ReqHdrMaxForwards: parseInt32(req.Header.Get("Max-Forwards")),
		// Cookie（加密存储）
		ReqHdrCookie: newCrypto(req.Header.Get("Cookie")),
		// CORS
		ReqHdrOrigin:                      req.Header.Get("Origin"),
		ReqHdrAccessControlRequestHeaders: req.Header.Get("Access-Control-Request-Headers"),
		ReqHdrAccessControlRequestMethod:  req.Header.Get("Access-Control-Request-Method"),
		// 消息主体
		ReqHdrContentType:     req.Header.Get("Content-Type"),
		ReqHdrContentLength:   req.ContentLength,
		ReqHdrContentEncoding: req.Header.Get("Content-Encoding"),
		ReqHdrContentLanguage: req.Header.Get("Content-Language"),
		// 代理
		ReqHdrForwarded: req.Header.Get("Forwarded"),
		ReqHdrVia:       req.Header.Get("Via"),
		// 范围请求
		ReqHdrRange: req.Header.Get("Range"),
		// 请求上下文
		ReqHdrFrom:           req.Header.Get("From"),
		ReqHdrHost:           req.Host,
		ReqHdrReferer:        req.Referer(),
		ReqHdrReferrerPolicy: req.Header.Get("Referrer-Policy"),
		ReqHdrUserAgent:      req.UserAgent(),
		// 传输编码
		ReqHdrTE:               req.Header.Get("TE"),
		ReqHdrTransferEncoding: req.Header.Get("Transfer-Encoding"),
		ReqHdrTrailer:          req.Header.Get("Trailer"),
		// WebSocket（加密存储）
		ReqHdrSecWebSocketKey:        newCrypto(req.Header.Get("Sec-WebSocket-Key")),
		ReqHdrSecWebSocketVersion:    req.Header.Get("Sec-WebSocket-Version"),
		ReqHdrSecWebSocketProtocol:   req.Header.Get("Sec-WebSocket-Protocol"),
		ReqHdrSecWebSocketExtensions: req.Header.Get("Sec-WebSocket-Extensions"),
		// Fetch 元数据
		ReqHdrSecFetchSite:                   req.Header.Get("Sec-Fetch-Site"),
		ReqHdrSecFetchMode:                   req.Header.Get("Sec-Fetch-Mode"),
		ReqHdrSecFetchUser:                   req.Header.Get("Sec-Fetch-User"),
		ReqHdrSecFetchDest:                   req.Header.Get("Sec-Fetch-Dest"),
		ReqHdrSecPurpose:                     req.Header.Get("Sec-Purpose"),
		ReqHdrServiceWorkerNavigationPreload: req.Header.Get("Service-Worker-Navigation-Preload"),
		// 客户端提示
		ReqHdrSecCHUA:                         req.Header.Get("Sec-CH-UA"),
		ReqHdrSecCHUAArch:                     req.Header.Get("Sec-CH-UA-Arch"),
		ReqHdrSecCHUABitness:                  req.Header.Get("Sec-CH-UA-Bitness"),
		ReqHdrSecCHUAFullVersion:              req.Header.Get("Sec-CH-UA-Full-Version"),
		ReqHdrSecCHUAFullVersionList:          req.Header.Get("Sec-CH-UA-Full-Version-List"),
		ReqHdrSecCHUAMobile:                   req.Header.Get("Sec-CH-UA-Mobile"),
		ReqHdrSecCHUAModel:                    req.Header.Get("Sec-CH-UA-Model"),
		ReqHdrSecCHUAPlatform:                 req.Header.Get("Sec-CH-UA-Platform"),
		ReqHdrSecCHUAPlatformVersion:          req.Header.Get("Sec-CH-UA-Platform-Version"),
		ReqHdrSecCHUAWoW64:                    req.Header.Get("Sec-CH-UA-WoW64"),
		ReqHdrSecCHPrefersColorScheme:         req.Header.Get("Sec-CH-Prefers-Color-Scheme"),
		ReqHdrSecCHPrefersReducedMotion:       req.Header.Get("Sec-CH-Prefers-Reduced-Motion"),
		ReqHdrSecCHPrefersReducedTransparency: req.Header.Get("Sec-CH-Prefers-Reduced-Transparency"),
		// 摘要
		ReqHdrWantContentDigest: req.Header.Get("Want-Content-Digest"),
		ReqHdrWantReprDigest:    req.Header.Get("Want-Repr-Digest"),
		// 安全
		ReqHdrUpgradeInsecureRequests: req.Header.Get("Upgrade-Insecure-Requests"),
		// 其他
		ReqHdrDate:     req.Header.Get("Date"),
		ReqHdrLink:     req.Header.Get("Link"),
		ReqHdrUpgrade:  req.Header.Get("Upgrade"),
		ReqHdrPriority: req.Header.Get("Priority"),
		ReqHdrAltUsed:  req.Header.Get("Alt-Used"),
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
		RspHdrWWWAuthenticate:   newCrypto(resp.Header.Get("WWW-Authenticate")),
		RspHdrProxyAuthenticate: newCrypto(resp.Header.Get("Proxy-Authenticate")),
		// 缓存
		RspHdrAge:           parseInt64(resp.Header.Get("Age")),
		RspHdrCacheControl:  resp.Header.Get("Cache-Control"),
		RspHdrClearSiteData: resp.Header.Get("Clear-Site-Data"),
		RspHdrExpires:       resp.Header.Get("Expires"),
		RspHdrNoVarySearch:  resp.Header.Get("No-Vary-Search"),
		// 条件请求
		RspHdrLastModified: resp.Header.Get("Last-Modified"),
		RspHdrETag:         resp.Header.Get("ETag"),
		RspHdrVary:         resp.Header.Get("Vary"),
		// 连接管理
		RspHdrConnection: resp.Header.Get("Connection"),
		RspHdrKeepAlive:  resp.Header.Get("Keep-Alive"),
		// 内容协商
		RspHdrAcceptPatch: resp.Header.Get("Accept-Patch"),
		RspHdrAcceptPost:  resp.Header.Get("Accept-Post"),
		// Cookie（加密存储）
		RspHdrSetCookie: newCrypto(resp.Header.Get("Set-Cookie")),
		// CORS
		RspHdrAccessControlAllowCredentials: resp.Header.Get("Access-Control-Allow-Credentials"),
		RspHdrAccessControlAllowHeaders:     resp.Header.Get("Access-Control-Allow-Headers"),
		RspHdrAccessControlAllowMethods:     resp.Header.Get("Access-Control-Allow-Methods"),
		RspHdrAccessControlAllowOrigin:      resp.Header.Get("Access-Control-Allow-Origin"),
		RspHdrAccessControlExposeHeaders:    resp.Header.Get("Access-Control-Expose-Headers"),
		RspHdrAccessControlMaxAge:           parseInt64(resp.Header.Get("Access-Control-Max-Age")),
		RspHdrTimingAllowOrigin:             resp.Header.Get("Timing-Allow-Origin"),
		// 下载
		RspHdrContentDisposition: resp.Header.Get("Content-Disposition"),
		// 摘要
		RspHdrContentDigest: resp.Header.Get("Content-Digest"),
		RspHdrReprDigest:    resp.Header.Get("Repr-Digest"),
		// 消息主体
		RspHdrContentType:     resp.Header.Get("Content-Type"),
		RspHdrContentLength:   resp.ContentLength,
		RspHdrContentEncoding: resp.Header.Get("Content-Encoding"),
		RspHdrContentLanguage: resp.Header.Get("Content-Language"),
		RspHdrContentLocation: resp.Header.Get("Content-Location"),
		// 代理
		RspHdrForwarded: resp.Header.Get("Forwarded"),
		RspHdrVia:       resp.Header.Get("Via"),
		// 范围请求
		RspHdrAcceptRanges: resp.Header.Get("Accept-Ranges"),
		RspHdrContentRange: resp.Header.Get("Content-Range"),
		// 重定向
		RspHdrLocation: resp.Header.Get("Location"),
		RspHdrRefresh:  resp.Header.Get("Refresh"),
		// 响应上下文
		RspHdrAllow:  resp.Header.Get("Allow"),
		RspHdrServer: resp.Header.Get("Server"),
		// 安全
		RspHdrCrossOriginEmbedderPolicy:       resp.Header.Get("Cross-Origin-Embedder-Policy"),
		RspHdrCrossOriginOpenerPolicy:         resp.Header.Get("Cross-Origin-Opener-Policy"),
		RspHdrCrossOriginResourcePolicy:       resp.Header.Get("Cross-Origin-Resource-Policy"),
		RspHdrContentSecurityPolicy:           resp.Header.Get("Content-Security-Policy"),
		RspHdrContentSecurityPolicyReportOnly: resp.Header.Get("Content-Security-Policy-Report-Only"),
		RspHdrExpectCT:                        resp.Header.Get("Expect-CT"),
		RspHdrPermissionsPolicy:               resp.Header.Get("Permissions-Policy"),
		RspHdrStrictTransportSecurity:         resp.Header.Get("Strict-Transport-Security"),
		RspHdrXContentTypeOptions:             resp.Header.Get("X-Content-Type-Options"),
		RspHdrXFrameOptions:                   resp.Header.Get("X-Frame-Options"),
		RspHdrXPermittedCrossDomainPolicies:   resp.Header.Get("X-Permitted-Cross-Domain-Policies"),
		RspHdrXPoweredBy:                      resp.Header.Get("X-Powered-By"),
		RspHdrXXSSProtection:                  resp.Header.Get("X-XSS-Protection"),
		// 服务器发送事件
		RspHdrReportingEndpoints: resp.Header.Get("Reporting-Endpoints"),
		RspHdrReportTo:           resp.Header.Get("Report-To"),
		// 传输编码
		RspHdrTransferEncoding: resp.Header.Get("Transfer-Encoding"),
		RspHdrTrailer:          resp.Header.Get("Trailer"),
		// WebSocket（加密存储）
		RspHdrSecWebSocketAccept:     newCrypto(resp.Header.Get("Sec-WebSocket-Accept")),
		RspHdrSecWebSocketProtocol:   resp.Header.Get("Sec-WebSocket-Protocol"),
		RspHdrSecWebSocketExtensions: resp.Header.Get("Sec-WebSocket-Extensions"),
		// 客户端提示
		RspHdrAcceptCH:   resp.Header.Get("Accept-CH"),
		RspHdrCriticalCH: resp.Header.Get("Critical-CH"),
		// 归因报告
		RspHdrAttributionReportingEligible:        resp.Header.Get("Attribution-Reporting-Eligible"),
		RspHdrAttributionReportingRegisterSource:  resp.Header.Get("Attribution-Reporting-Register-Source"),
		RspHdrAttributionReportingRegisterTrigger: resp.Header.Get("Attribution-Reporting-Register-Trigger"),
		// 其他
		RspHdrDate:                 resp.Header.Get("Date"),
		RspHdrLink:                 resp.Header.Get("Link"),
		RspHdrRetryAfter:           resp.Header.Get("Retry-After"),
		RspHdrServerTiming:         resp.Header.Get("Server-Timing"),
		RspHdrServiceWorker:        resp.Header.Get("Service-Worker"),
		RspHdrServiceWorkerAllowed: resp.Header.Get("Service-Worker-Allowed"),
		RspHdrSourceMap:            resp.Header.Get("SourceMap"),
		RspHdrUpgrade:              resp.Header.Get("Upgrade"),
		RspHdrAltSvc:               resp.Header.Get("Alt-Svc"),
		RspHdrPriority:             resp.Header.Get("Priority"),
	}
}

// HttpRequestBody 表示HTTP请求正文信息
// 包含HTTP请求的方法、主体内容和时间信息，头部字段已迁移至 HttpRequestHeaders
type HttpRequestBody struct {
	// Method HTTP请求方法，如GET、POST、PUT、DELETE等
	Method string `gorm:"type:LowCardinality(String) CODEC(ZSTD(3))" json:"method"`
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
// namespace 是对象键的命名空间前缀，同时把去重范围收敛到本命名空间内。
// 为避免全量缓冲正文导致内存占用不稳定，先将内容流式写入本地临时文件，
// 写入过程中同步计算带密钥的 HMAC-SHA256 摘要（内存占用恒定，与正文大小无关）。
// 摘要与对象键同源：对象键即「前缀 + 命名空间 + 摘要 + 扩展名」，故摘要不可离线伪造，
// 避免明文摘要经 req_body / rsp_body 列泄漏内容指纹。
// 依据摘要确定最终对象键后，通过 Exists 判断是否已存在：
//   - 已存在：跳过上传，直接复用（内容寻址去重，避免重复数据冗余存储与重复上传）
//   - 不存在：从临时文件上传
//
// 内容为空时返回空对象键，不执行上传，但摘要与长度仍如实记录。
func storeBody(ctx context.Context, client *s3.S3Client, reader io.Reader, req bool, cryptoKey, hashKey []byte, namespace string) (*bodyStoreResult, error) {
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
	key := objectKey(namespace, hash, req)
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
func NewHttpRequestBody(ctx context.Context, client *s3.S3Client, req *http.Request, namespace string) (*HttpRequestBody, error) {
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
	result, err := storeBody(ctx, client, body, true, cryptoKey, hashKey, namespace)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &HttpRequestBody{
		Method:        req.Method,
		ReqBody:       serializer.NewS3Crypto(result.Key),
		ReqBodyHash:   serializer.NewHashDigest(result.Hash),
		ReqBodyLength: result.Length,
	}, nil
}

// HttpResponseBody 表示HTTP响应正文信息
// 包含HTTP响应的主体内容和时间信息，头部字段已迁移至 HttpResponseHeaders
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
func NewHttpResponseBody(ctx context.Context, client *s3.S3Client, resp *http.Response, namespace string) (*HttpResponseBody, error) {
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
	result, err := storeBody(ctx, client, body, false, cryptoKey, hashKey, namespace)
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
	// DeviceGuess 设备类别猜测
	DeviceGuess string `gorm:"column:fp_device_guess;type:String CODEC(ZSTD(3))" json:"fpDeviceGuess"`
}

// HttpTransport 表示HTTP传输层信息
// 完整的HTTP传输数据模型，组合了所有HTTP相关的元数据和内容信息
// 该结构体对应数据库中的http_transport表，用于存储完整的HTTP会话数据
//
// 结构组成:
//   - BaseMeta:             基础元数据，包含命名空间、捕获器、版本和会话ID
//   - FusedMeta:            融合元数据，包含帧堆栈信息
//   - HttpBase:             HTTP基础信息，包含客户端/服务器IP端口和协议版本
//   - TcpFingerprint:       TCP指纹信息，包含客户端/服务端OS、签名与MTU特征
//   - HttpURI:              HTTP URI信息，包含URL的各个组成部分
//   - HttpRequestBody:      HTTP请求正文信息，包含请求方法、主体和时间信息
//   - HttpRequestHeaders:   HTTP请求头信息，以宽表形式存储所有标准请求头字段
//   - HttpResponse:         HTTP响应正文信息，包含响应主体和时间信息
//   - HttpResponseHeaders:  HTTP响应头信息，以宽表形式存储所有标准响应头字段
//   - HttpFingerprint:      Http指纹信息，包含浏览器、服务端与设备类别猜测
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
	// HttpRequestBody HTTP请求正文信息
	HttpRequestBody
	// HttpRequestHeaders HTTP请求头信息
	HttpRequestHeaders
	// HttpResponseBody HTTP响应正文信息
	HttpResponseBody
	// HttpResponseHeaders HTTP响应头信息
	HttpResponseHeaders
	// HttpFingerprint Http指纹信息
	HttpFingerprint
	// AppTailer 应用层尾部信息
	AppTailer
	// TagsMeta 风险标签元数据
	TagsMeta
}
