package traffic

import (
	"time"

	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"github.com/gopacket/gopacket/layers"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// Http2TransportListGetListItemOut 明文 HTTP/2（h2c）流列表输出项
// 独立扁平结构体，逐一镜像 network.Http2Transport 的全部顶层 json 字段
// （body 为 S3 对象键、头/尾为密文，单条返回字节量可控），BaseTotalOut 承接总数。
//
// 与 h1 的差异仅在字段组：h2 用有序头/尾（整块加密）替代宽表头字段，
// 以 streamID / parentStreamID / isPush 等流级字段替代 http_version / stream_index。
type Http2TransportListGetListItemOut struct {
	utils.BaseTotalOut
	// ID 行全局唯一标识，供行详情接口按 tenant + id 定位
	ID serializer.HexUUID `json:"id"`
	// ---- BaseMeta ----
	// Tenant 租户
	Tenant string `json:"tenant"`
	// Capture 抓包器
	Capture string `json:"capture"`
	// Version 抓包器版本
	Version string `json:"version"`
	// SessionID 会话标识
	SessionID serializer.HexUUID `json:"sessionID"`
	// ---- TimestampMeta ----
	// Timestamp 采集时间
	Timestamp time.Time `json:"timestamp"`
	// CreatedAt 入库时间
	CreatedAt time.Time `json:"createdAt"`
	// ---- TraceMeta ----
	// TraceID 跟踪标识，用于串联相关数据
	TraceID serializer.HexUUID `json:"traceID"`
	// ---- Http2Connection ----
	// ClientIP 客户端 IP 地址
	ClientIP serializer.IPAddr `json:"clientIp"`
	// ClientPort 客户端端口号
	ClientPort layers.TCPPort `json:"clientPort"`
	// ClientISN 客户端 ISN
	ClientISN uint32 `json:"clientIsn"`
	// ServerIP 服务器 IP 地址
	ServerIP serializer.IPAddr `json:"serverIp"`
	// ServerPort 服务器端口号
	ServerPort layers.TCPPort `json:"serverPort"`
	// ServerISN 服务器 ISN
	ServerISN uint32 `json:"serverIsn"`
	// IPVersion IP 协议版本
	IPVersion layers.IPProtocol `json:"ipVersion"`
	// TCPStreamID TCP 流标识，与逐包表 tcp_stream_id 一致
	TCPStreamID string `json:"tcpStreamID"`
	// ---- Http2Stream ----
	// StreamID h2 流标识
	StreamID uint32 `json:"streamID"`
	// ParentStreamID 服务端推送流的父流标识，非推送流为 0
	ParentStreamID uint32 `json:"parentStreamID"`
	// IsPush 是否为 PUSH_PROMISE 创建的推送流
	IsPush bool `json:"isPush"`
	// Weight PRIORITY 帧记录的权重
	Weight uint8 `json:"weight"`
	// Exclusive PRIORITY 帧记录的是否独占
	Exclusive bool `json:"exclusive"`
	// ReqEndStream 请求侧是否以 END_STREAM 结束
	ReqEndStream bool `json:"reqEndStream"`
	// RspEndStream 响应侧是否以 END_STREAM 结束
	RspEndStream bool `json:"rspEndStream"`
	// RstErrorCode RST_STREAM 携带的错误码，未收到时为 0
	RstErrorCode uint32 `json:"rstErrorCode"`
	// GoAwayLastStreamID GOAWAY 携带的最后处理流标识，未收到时为 0
	GoAwayLastStreamID uint32 `json:"goawayLastStreamID"`
	// GoAwayErrorCode GOAWAY 携带的错误码，未收到时为 0
	GoAwayErrorCode uint32 `json:"goawayErrorCode"`
	// ---- Http2Request ----
	// Method 请求方法（:method 伪头），取值来自枚举类 httpMethod
	Method models.HTTPMethod `json:"method"`
	// Scheme 请求协议方案（:scheme 伪头）
	Scheme string `json:"scheme"`
	// Authority 请求权威（:authority 伪头，等价于 h1 的 Host）
	Authority string `json:"authority"`
	// Path 请求路径（:path 去掉查询串的部分）
	Path string `json:"path"`
	// URL 重建后的完整 URL
	URL string `json:"url"`
	// Queries 查询参数（JSON 格式）
	Queries datatypes.JSON `json:"queries"`
	// FileExt 文件扩展名
	FileExt string `json:"fileExt"`
	// ReqHeaders 请求头（加密存储，明文为「名称 → 取值数组」JSON 对象）
	ReqHeaders *serializer.Crypto `json:"reqHeaders" form:"kind=crypto"`
	// ReqTrailers 请求尾（加密存储，明文为「名称 → 取值数组」JSON 对象）
	ReqTrailers *serializer.Crypto `json:"reqTrailers" form:"kind=crypto"`
	// ReqBody 请求正文（S3 对象键，空字符串表示内容为空或未上传）
	ReqBody string `json:"reqBody" form:"kind=s3"`
	// ReqBodyHash 请求正文 HMAC-SHA256 摘要（hex，带密钥防离线爆破）
	ReqBodyHash string `json:"reqBodyHash"`
	// ReqBodyLength 请求正文真实字节长度
	ReqBodyLength int64 `json:"reqBodyLength" form:"kind=decByte"`
	// ReqBodyTruncated 请求正文是否因超过单流上限被截断（S3 中只保存前 N 字节前缀）
	ReqBodyTruncated bool `json:"reqBodyTruncated"`
	// ReqBodySkipped 请求正文是否未写入 S3（S3 客户端缺失）
	ReqBodySkipped bool `json:"reqBodySkipped"`
	// ---- Http2Response ----
	// RspStatusCode 响应状态码（:status 伪头），无响应为 0
	RspStatusCode uint16 `json:"rspStatusCode"`
	// RspHeaders 响应头（加密存储，明文为「名称 → 取值数组」JSON 对象）
	RspHeaders *serializer.Crypto `json:"rspHeaders" form:"kind=crypto"`
	// RspTrailers 响应尾（加密存储，明文为「名称 → 取值数组」JSON 对象）
	RspTrailers *serializer.Crypto `json:"rspTrailers" form:"kind=crypto"`
	// RspBody 响应正文（S3 对象键，空字符串表示内容为空或未上传）
	RspBody string `json:"rspBody" form:"kind=s3"`
	// RspBodyHash 响应正文 HMAC-SHA256 摘要（hex，带密钥防离线爆破）
	RspBodyHash string `json:"rspBodyHash"`
	// RspBodyLength 响应正文真实字节长度
	RspBodyLength int64 `json:"rspBodyLength" form:"kind=decByte"`
	// RspBodyTruncated 响应正文是否因超过单流上限被截断（S3 中只保存前 N 字节前缀）
	RspBodyTruncated bool `json:"rspBodyTruncated"`
	// RspBodySkipped 响应正文是否未写入 S3（S3 客户端缺失）
	RspBodySkipped bool `json:"rspBodySkipped"`
	// ---- Http2Timing ----
	// ReqStart 请求侧首帧的捕获时间
	ReqStart time.Time `json:"reqStart"`
	// ReqEnd 请求侧末帧的捕获时间
	ReqEnd time.Time `json:"reqEnd"`
	// RspStart 响应侧首帧的捕获时间
	RspStart time.Time `json:"rspStart"`
	// RspEnd 响应侧末帧的捕获时间
	RspEnd time.Time `json:"rspEnd"`
	// ReqDurationMs 请求发送耗时（毫秒）
	ReqDurationMs float64 `json:"reqDurationMs"`
	// RspDurationMs 响应发送耗时（毫秒）
	RspDurationMs float64 `json:"rspDurationMs"`
	// TTFBMs 首字节延迟（毫秒）
	TTFBMs float64 `json:"ttfbMs"`
	// DurationMs 事务总耗时（毫秒）
	DurationMs float64 `json:"durationMs"`
	// TimingValid 耗时字段是否有效
	TimingValid bool `json:"timingValid"`
	// ---- Http2FrameStats ----
	// FrameCount 该流相关的帧总数（两个方向合计）
	FrameCount uint32 `json:"frameCount"`
	// DataFrameCount 该流相关的 DATA 帧数（两个方向合计）
	DataFrameCount uint32 `json:"dataFrameCount"`
	// HeaderBlockCount 该流收到的头块数量
	HeaderBlockCount uint32 `json:"headerBlockCount"`
	// ClientSettings 客户端 SETTINGS 摘要 JSON（明文 JSON，不含凭据）
	ClientSettings string `json:"clientSettings" form:"kind=json"`
	// ServerSettings 服务端 SETTINGS 摘要 JSON（明文 JSON，不含凭据）
	ServerSettings string `json:"serverSettings" form:"kind=json"`
	// ---- ApiMeta ----
	// ApiID 识别到的 API 方法节点唯一标识，未识别时为空
	ApiID serializer.HexUUID `json:"apiID"`
	// Api 识别到的 API 路径模板（含端点），未识别时为空
	Api string `json:"api"`
	// ApiConfidence 识别置信度（0~1），未识别时为 0
	ApiConfidence float64 `json:"apiConfidence"`
	// ApiBatch 识别所依据的 API 树批次
	ApiBatch uint32 `json:"apiBatch"`
	// ---- IdentityMeta ----
	// ClientID 客户端标识（身份规则提取值，未命中为 anonymous）
	ClientID string `json:"clientId"`
	// UserID 用户标识（身份规则提取值，未命中为 anonymous）
	UserID string `json:"userId"`
	// ---- TcpFingerprint ----
	// ClientOS 客户端操作系统
	ClientOS string `json:"fpTcpClientOs"`
	// ClientOSQuality 客户端操作系统识别置信度
	ClientOSQuality float64 `json:"fpTcpClientOsQuality"`
	// ClientSig 客户端 TCP 签名
	ClientSig string `json:"fpTcpClientSig"`
	// ServerOS 服务器操作系统
	ServerOS string `json:"fpTcpServerOs"`
	// ServerOSQuality 服务器操作系统识别置信度
	ServerOSQuality float64 `json:"fpTcpServerOsQuality"`
	// ServerSig 服务器 TCP 签名
	ServerSig string `json:"fpTcpServerSig"`
	// MTU 最大传输单元
	MTU uint16 `json:"fpTcpMtu"`
	// HandshakeCaptured 是否捕获到握手包样本（至少一端有 SYN / SYN-ACK）
	HandshakeCaptured bool `json:"fpTcpHandshakeCaptured"`
	// ---- HttpFingerprint ----
	// Browser 浏览器指纹
	Browser string `json:"fpHttpBrowser"`
	// BrowserQuality 浏览器指纹识别置信度
	BrowserQuality float64 `json:"fpHttpBrowserQuality"`
	// Server 服务端指纹
	Server string `json:"fpHttpServer"`
	// ServerQuality 服务端指纹识别置信度
	ServerQuality float64 `json:"fpHttpServerQuality"`
	// Language 语言指纹
	Language string `json:"fpHttpLanguage"`
	// DeviceGuess 设备类别猜测，取值来自枚举类 deviceCategory
	DeviceGuess models.DeviceCategory `json:"fpDeviceGuess"`
	// ---- TagsMeta ----
	// Tags 风险标签组合
	Tags []string `json:"tags"`
}

// Http2TransportDetailOut 明文 HTTP/2 流详情输出项：列表 Out 的全量字段 + 标签归属。
// 归属只在详情（单行）返回，列表不承担逐行规则名查询。
type Http2TransportDetailOut struct {
	*Http2TransportListGetListItemOut
	// TagRules 标签归属：标签 → 产生该标签的规则（规则删除时名称留空）
	TagRules []TagRuleRefOut `json:"tagRules"`
}

// Http2TransportListGet 处理明文 HTTP/2 流列表查询请求
// 通过 Http2TransportListGetSearchIn 应用过滤、排序与分页，查询 raw 库（ClickHouse）
// 中的 h2 流数据，以模型行承载查询结果，再映射为独立 Out 结构（含全部字段）。
func Http2TransportListGet(c *gin.Context, deps views.Deps) {
	// 初始化搜索输入参数，设置默认值
	var in views.Http2TransportListGetSearchIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 绑定并验证 JSON 请求体
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}

	// 租户是唯一数据隔离依据：只取自 X-Tenant 中间件，请求体中的同名字段被忽略
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}

	// 获取 raw 库（ClickHouse）连接并指定查询模型，基础查询固定附加租户过滤
	db := deps.Raw.Database(c).Model(&network.Http2Transport{}).Where("tenant = ?", tenant)

	// 先以轻量 count 统计总数：ClickHouse 只扫过滤列与 granule 标记，
	// 避免 COUNT(*) OVER() 窗口函数在 LIMIT 前物化全部命中行的宽列。
	var total int64
	if countQuery, err := utils.BuildSearchCondQuery(db, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := countQuery.Count(&total).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 再查询当前页数据：ORDER BY timestamp 命中 MergeTree 排序键，可倒序读 + LIMIT 早停，
	// 仅物化当前页行；扫描容器与模型同型，避免 GORM 按目的地枚举额外列（如 total）。
	var rows []network.Http2Transport
	if dataQuery, err := utils.BuildSearchDataQuery(db, &in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	} else if err := dataQuery.Find(&rows).Error; err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}

	// 字段投影：按请求 fields 投影，未指定时回退全部白名单字段（封装于 utils.ProjectSearchItems）
	projected := utils.ProjectSearchItems(rows, &in, func(o *network.Http2Transport) any {
		return NewHttp2TransportListGetListItemOut(o)
	})
	response.SimpleOK.AbortWithGinW(c, utils.NewSearchProjectedOut(uint(total), projected))
}

// NewHttp2TransportListGetListItemOut 将 network.Http2Transport 映射为独立 Out 结构。
// 头/尾密文与正文对象键按视野约定转换：Crypto 指针原样透出（MarshalJSON 输出 base64 密文），
// S3Crypto 与 Hash 取键与摘要文本，模型层专属取值不在此做数值转换。
func NewHttp2TransportListGetListItemOut(p *network.Http2Transport) *Http2TransportListGetListItemOut {
	return &Http2TransportListGetListItemOut{
		// RowMeta
		ID: p.ID,
		// BaseMeta
		Tenant:    p.Tenant,
		Capture:   p.Capture,
		Version:   p.Version,
		SessionID: p.SessionID,
		// TimestampMeta
		Timestamp: p.Timestamp,
		CreatedAt: p.CreatedAt,
		// TraceMeta
		TraceID: p.TraceID,
		// Http2Connection
		ClientIP:    p.ClientIP,
		ClientPort:  p.ClientPort,
		ClientISN:   p.ClientISN,
		ServerIP:    p.ServerIP,
		ServerPort:  p.ServerPort,
		ServerISN:   p.ServerISN,
		IPVersion:   p.IPVersion,
		TCPStreamID: p.TCPStreamID,
		// Http2Stream
		StreamID:           p.StreamID,
		ParentStreamID:     p.ParentStreamID,
		IsPush:             p.IsPush,
		Weight:             p.Weight,
		Exclusive:          p.Exclusive,
		ReqEndStream:       p.ReqEndStream,
		RspEndStream:       p.RspEndStream,
		RstErrorCode:       p.RstErrorCode,
		GoAwayLastStreamID: p.GoAwayLastStreamID,
		GoAwayErrorCode:    p.GoAwayErrorCode,
		// Http2Request
		Method:    p.Method,
		Scheme:    p.Scheme,
		Authority: p.Authority,
		Path:      p.Path,
		URL:       p.URL,
		Queries:   p.Queries,
		FileExt:   p.FileExt,
		// ReqHeaders / ReqTrailers 为整块加密字段，仅透出密文
		ReqHeaders:       p.ReqHeaders,
		ReqTrailers:      p.ReqTrailers,
		ReqBody:          p.ReqBody.Key(),
		ReqBodyHash:      p.ReqBodyHash.Digest(),
		ReqBodyLength:    p.ReqBodyLength,
		ReqBodyTruncated: p.ReqBodyTruncated,
		ReqBodySkipped:   p.ReqBodySkipped,
		// Http2Response
		RspStatusCode:    p.RspStatusCode,
		RspHeaders:       p.RspHeaders,
		RspTrailers:      p.RspTrailers,
		RspBody:          p.RspBody.Key(),
		RspBodyHash:      p.RspBodyHash.Digest(),
		RspBodyLength:    p.RspBodyLength,
		RspBodyTruncated: p.RspBodyTruncated,
		RspBodySkipped:   p.RspBodySkipped,
		// Http2Timing
		ReqStart:      p.ReqStart,
		ReqEnd:        p.ReqEnd,
		RspStart:      p.RspStart,
		RspEnd:        p.RspEnd,
		ReqDurationMs: p.ReqDurationMs,
		RspDurationMs: p.RspDurationMs,
		TTFBMs:        p.TTFBMs,
		DurationMs:    p.DurationMs,
		TimingValid:   p.TimingValid,
		// Http2FrameStats
		FrameCount:       p.FrameCount,
		DataFrameCount:   p.DataFrameCount,
		HeaderBlockCount: p.HeaderBlockCount,
		ClientSettings:   p.ClientSettings,
		ServerSettings:   p.ServerSettings,
		// ApiMeta
		ApiID:         p.ApiID,
		Api:           p.Api,
		ApiConfidence: p.ApiConfidence,
		ApiBatch:      p.ApiBatch,
		// IdentityMeta
		ClientID: p.ClientID,
		UserID:   p.UserID,
		// TcpFingerprint
		ClientOS:          p.ClientOS,
		ClientOSQuality:   p.ClientOSQuality,
		ClientSig:         p.ClientSig,
		ServerOS:          p.ServerOS,
		ServerOSQuality:   p.ServerOSQuality,
		ServerSig:         p.ServerSig,
		MTU:               p.MTU,
		HandshakeCaptured: p.HandshakeCaptured,
		// HttpFingerprint
		Browser:        p.Browser,
		BrowserQuality: p.BrowserQuality,
		Server:         p.Server,
		ServerQuality:  p.ServerQuality,
		Language:       p.Language,
		DeviceGuess:    p.DeviceGuess,
		// TagsMeta
		Tags: p.Tags,
	}
}

// Http2TransportDetailGetIn 明文 HTTP/2 流详情查询入参
// 按中间件租户 + 行唯一 ID 精确查询单条 h2 流记录
type Http2TransportDetailGetIn struct {
	// ID 行全局唯一标识
	ID serializer.HexUUID `json:"id" binding:"required"`
}

// Http2TransportDetailGet 处理明文 HTTP/2 流详情查询请求
// 以中间件租户 + id 精确定位单条记录；列表投影后行详情等消费方经此接口补齐全量字段
func Http2TransportDetailGet(c *gin.Context, deps views.Deps) {
	var in Http2TransportDetailGetIn
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	db := deps.Raw.Database(c).Model(&network.Http2Transport{})
	var row network.Http2Transport
	if err := db.Where("tenant = ? AND id = ?", tenant, in.ID).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			response.ErrDefaultPageNotFound.AbortWithGinH(c)
			return
		}
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	// 标签归属解码失败属持久化数据异常：中断请求并上抛，避免把「无归属」误当成历史数据
	refs, err := tagRuleRefs(deps.Core.Database(c), row.Tags, row.TagRules)
	if err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	out := NewHttp2TransportListGetListItemOut(&row)
	response.SimpleOK.AbortWithGinW(c, &Http2TransportDetailOut{
		Http2TransportListGetListItemOut: out,
		TagRules:                         refs,
	})
}
