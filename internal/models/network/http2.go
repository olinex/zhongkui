// 本文件定义明文 HTTP/2（h2c）的落库模型 http2_transports：一条 h2 流一行，
// 连接级字段冗余到行上，API 归属、TCP 指纹与标签复用 h1 的同名字段结构。
//
// 与 h1 的 http_transports 相比的两处结构性差异：
//
//   - 头/尾字段：h2 的头是任意键且可重复（RFC 9113 §8.2），h1 的宽表范式不成立。
//     req_headers / rsp_headers / req_trailers / rsp_trailers 统一以
//     「名称 → 取值数组」的 JSON 对象全量留存（同名头折叠为数组），并整体加密存储：
//     h2 无法像 h1 那样把 Authorization / Cookie 等涉敏头拆成独立加密列，
//     若按明文 JSON 落库会造成安全回退。
//   - 时序：以帧级捕获时间戳为准（req_start/req_end/rsp_start/rsp_end），
//     由解析阶段按帧首/末字节所在 TCP 包的时刻记录。
package network

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/gopacket/gopacket/layers"
	"gorm.io/datatypes"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/crypto"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/s3"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// Http2Connection 表示 h2 流所在的 TCP 连接信息。
// 连接级字段冗余到每条流上，使单条流的详情接口无需回查其他行即可展示五元组。
type Http2Connection struct {
	// ClientIP 客户端 IP 地址
	ClientIP serializer.IPAddr `gorm:"column:client_ip;type:IPv6" json:"clientIp"`
	// ClientPort 客户端端口号
	ClientPort layers.TCPPort `gorm:"column:client_port;type:UInt16 CODEC(ZSTD(3))" json:"clientPort"`
	// ClientISN 客户端 ISN
	ClientISN uint32 `gorm:"column:client_isn;type:UInt32 CODEC(ZSTD(3))" json:"clientIsn"`
	// ServerIP 服务端 IP 地址
	ServerIP serializer.IPAddr `gorm:"column:server_ip;type:IPv6" json:"serverIp"`
	// ServerPort 服务端端口号
	ServerPort layers.TCPPort `gorm:"column:server_port;type:UInt16 CODEC(ZSTD(3))" json:"serverPort"`
	// ServerISN 服务端 ISN
	ServerISN uint32 `gorm:"column:server_isn;type:UInt32 CODEC(ZSTD(3))" json:"serverIsn"`
	// IPVersion IP 协议版本（IPv4 或 IPv6）
	IPVersion layers.IPProtocol `gorm:"column:ip_version;type:UInt8 CODEC(ZSTD(3))" json:"ipVersion"`
	// TCPStreamID TCP 流标识，与逐包表 tcp_stream_id 同算法双向一致，用于按流关联逐包表
	TCPStreamID string `gorm:"column:tcp_stream_id;type:FixedString(16) CODEC(ZSTD(3))" json:"tcpStreamID"`
}

// Http2Stream 表示 h2 流级元信息：流标识、推送关系、优先级参数与异常终止原因。
type Http2Stream struct {
	// StreamID h2 流标识
	StreamID uint32 `gorm:"column:stream_id;type:UInt32 CODEC(ZSTD(3))" json:"streamID"`
	// ParentStreamID 服务端推送流的父流标识，非推送流为 0
	ParentStreamID uint32 `gorm:"column:parent_stream_id;type:UInt32 CODEC(ZSTD(3))" json:"parentStreamID"`
	// IsPush 是否为 PUSH_PROMISE 创建的推送流
	IsPush bool `gorm:"column:is_push;type:Bool" json:"isPush"`
	// Weight PRIORITY 帧记录的权重
	Weight uint8 `gorm:"column:weight;type:UInt8 CODEC(ZSTD(3))" json:"weight"`
	// Exclusive PRIORITY 帧记录的是否独占
	Exclusive bool `gorm:"column:exclusive;type:Bool" json:"exclusive"`
	// ReqEndStream 请求侧是否以 END_STREAM 结束
	ReqEndStream bool `gorm:"column:req_end_stream;type:Bool" json:"reqEndStream"`
	// RspEndStream 响应侧是否以 END_STREAM 结束
	RspEndStream bool `gorm:"column:rsp_end_stream;type:Bool" json:"rspEndStream"`
	// RstErrorCode RST_STREAM 携带的错误码，未收到 RST_STREAM 时为 0
	RstErrorCode uint32 `gorm:"column:rst_error_code;type:UInt32 CODEC(ZSTD(3))" json:"rstErrorCode"`
	// GoAwayLastStreamID 连接上 GOAWAY 携带的最后处理流标识，未收到 GOAWAY 时为 0
	GoAwayLastStreamID uint32 `gorm:"column:goaway_last_stream_id;type:UInt32 CODEC(ZSTD(3))" json:"goawayLastStreamID"`
	// GoAwayErrorCode 连接上 GOAWAY 携带的错误码，未收到 GOAWAY 时为 0
	GoAwayErrorCode uint32 `gorm:"column:goaway_error_code;type:UInt32 CODEC(ZSTD(3))" json:"goawayErrorCode"`
}

// Http2RequestBody 表示 h2 请求正文的持久化信息。
// 正文经 storeBody 写入 S3 内容寻址存储；超过单流上限时保留前 N 字节并标记 truncated，
// S3 客户端缺失时不写入 S3、只保留真实长度并标记 skipped。
type Http2RequestBody struct {
	// ReqBody 请求正文在 S3 中的对象键（经 s3crypto 序列化器封装），空值表示内容为空或未上传
	ReqBody serializer.S3Crypto `gorm:"column:req_body;type:String CODEC(ZSTD(3));serializer:s3crypto" json:"reqBody" s3crypto:"offset=13305,length=32"`
	// ReqBodyHash 请求正文内容的 HMAC-SHA256 摘要（hex 编码，带密钥防离线爆破）；未上传时为空
	ReqBodyHash serializer.Hash `gorm:"column:req_body_hash;type:String CODEC(ZSTD(3));serializer:hash" json:"reqBodyHash" hash:"offset=13306,length=32"`
	// ReqBodyLength 请求正文真实字节长度（正文被截断或未上传时仍为真实长度）
	ReqBodyLength int64 `gorm:"column:req_body_length;type:Int64 CODEC(ZSTD(3))" json:"reqBodyLength"`
	// ReqBodyTruncated 请求正文是否因超过单流上限被截断（S3 中只保存前 N 字节前缀）
	ReqBodyTruncated bool `gorm:"column:req_body_truncated;type:Bool" json:"reqBodyTruncated"`
	// ReqBodySkipped 请求正文是否未写入 S3（S3 客户端缺失）
	ReqBodySkipped bool `gorm:"column:req_body_skipped;type:Bool" json:"reqBodySkipped"`
}

// Http2ResponseBody 表示 h2 响应正文的持久化信息，语义与请求正文一致。
type Http2ResponseBody struct {
	// RspBody 响应正文在 S3 中的对象键（经 s3crypto 序列化器封装），空值表示内容为空或未上传
	RspBody serializer.S3Crypto `gorm:"column:rsp_body;type:String CODEC(ZSTD(3));serializer:s3crypto" json:"rspBody" s3crypto:"offset=13307,length=32"`
	// RspBodyHash 响应正文内容的 HMAC-SHA256 摘要（hex 编码，带密钥防离线爆破）；未上传时为空
	RspBodyHash serializer.Hash `gorm:"column:rsp_body_hash;type:String CODEC(ZSTD(3));serializer:hash" json:"rspBodyHash" hash:"offset=13308,length=32"`
	// RspBodyLength 响应正文真实字节长度（正文被截断或未上传时仍为真实长度）
	RspBodyLength int64 `gorm:"column:rsp_body_length;type:Int64 CODEC(ZSTD(3))" json:"rspBodyLength"`
	// RspBodyTruncated 响应正文是否因超过单流上限被截断（S3 中只保存前 N 字节前缀）
	RspBodyTruncated bool `gorm:"column:rsp_body_truncated;type:Bool" json:"rspBodyTruncated"`
	// RspBodySkipped 响应正文是否未写入 S3（S3 客户端缺失）
	RspBodySkipped bool `gorm:"column:rsp_body_skipped;type:Bool" json:"rspBodySkipped"`
}

// Http2Request 表示 h2 流的请求侧信息：伪头映射、URL 重建结果、有序头/尾与正文。
type Http2Request struct {
	// Method 请求方法（:method 伪头）
	Method models.HTTPMethod `gorm:"column:method;type:LowCardinality(String) CODEC(ZSTD(3))" json:"method"`
	// Scheme 请求协议方案（:scheme 伪头）
	Scheme string `gorm:"column:scheme;type:LowCardinality(String) CODEC(ZSTD(3))" json:"scheme"`
	// Authority 请求权威（:authority 伪头，等价于 h1 的 Host）
	Authority string `gorm:"column:authority;type:String CODEC(ZSTD(3))" json:"authority"`
	// Path 请求路径（:path 去掉查询串的部分）
	Path string `gorm:"column:path;type:String CODEC(ZSTD(3))" json:"path"`
	// URL 重建后的完整 URL
	URL string `gorm:"column:url;type:String CODEC(ZSTD(3))" json:"url"`
	// Queries 查询参数 JSON（同名参数以数组表达，与 h1 口径一致）
	Queries datatypes.JSON `gorm:"column:queries;type:String CODEC(ZSTD(3))" json:"queries"`
	// FileExt 路径末段文件扩展名（小写、不含点号），非文件资源为空
	FileExt string `gorm:"column:file_ext;type:LowCardinality(String) CODEC(ZSTD(3))" json:"fileExt"`
	// ReqHeaders 请求头，明文为「名称 → 取值数组」的 JSON 对象，加密存储
	ReqHeaders *serializer.Crypto `gorm:"column:req_headers;type:String CODEC(ZSTD(3));serializer:crypto" json:"reqHeaders" crypto:"mode=\"aes-gcm\",offset=13301,length=32"`
	// ReqTrailers 请求尾，明文为「名称 → 取值数组」的 JSON 对象，加密存储
	ReqTrailers *serializer.Crypto `gorm:"column:req_trailers;type:String CODEC(ZSTD(3));serializer:crypto" json:"reqTrailers" crypto:"mode=\"aes-gcm\",offset=13302,length=32"`
	// Http2RequestBody 请求正文信息
	Http2RequestBody
}

// Http2Response 表示 h2 流的响应侧信息：状态码、有序头/尾与正文。
type Http2Response struct {
	// RspStatusCode 响应状态码（:status 伪头），无响应为 0
	RspStatusCode uint16 `gorm:"column:rsp_status_code;type:UInt16 CODEC(ZSTD(3))" json:"rspStatusCode"`
	// RspHeaders 响应头，明文为「名称 → 取值数组」的 JSON 对象，加密存储
	RspHeaders *serializer.Crypto `gorm:"column:rsp_headers;type:String CODEC(ZSTD(3));serializer:crypto" json:"rspHeaders" crypto:"mode=\"aes-gcm\",offset=13303,length=32"`
	// RspTrailers 响应尾，明文为「名称 → 取值数组」的 JSON 对象，加密存储
	RspTrailers *serializer.Crypto `gorm:"column:rsp_trailers;type:String CODEC(ZSTD(3));serializer:crypto" json:"rspTrailers" crypto:"mode=\"aes-gcm\",offset=13304,length=32"`
	// Http2ResponseBody 响应正文信息
	Http2ResponseBody
}

// Http2Timing 表示 h2 流的时序与延迟信息。
// 四个时间戳取该方向首帧首字节与末帧末字节所在 TCP 包的捕获时间，
// 耗时字段由它们推导，口径与 h1 的 HttpTiming 完全一致。
type Http2Timing struct {
	// ReqStart 请求侧首帧的捕获时间
	ReqStart time.Time `gorm:"column:req_start;type:DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(3))" json:"reqStart"`
	// ReqEnd 请求侧末帧的捕获时间
	ReqEnd time.Time `gorm:"column:req_end;type:DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(3))" json:"reqEnd"`
	// RspStart 响应侧首帧的捕获时间
	RspStart time.Time `gorm:"column:rsp_start;type:DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(3))" json:"rspStart"`
	// RspEnd 响应侧末帧的捕获时间
	RspEnd time.Time `gorm:"column:rsp_end;type:DateTime64(6, 'UTC') CODEC(DoubleDelta, ZSTD(3))" json:"rspEnd"`
	// ReqDurationMs 请求发送耗时（请求侧首末帧的捕获时间差，毫秒）
	ReqDurationMs float64 `gorm:"column:req_duration_ms;type:Float64 CODEC(ZSTD(3))" json:"reqDurationMs"`
	// RspDurationMs 响应发送耗时（响应侧首末帧的捕获时间差，毫秒）
	RspDurationMs float64 `gorm:"column:rsp_duration_ms;type:Float64 CODEC(ZSTD(3))" json:"rspDurationMs"`
	// TTFBMs 首字节延迟，响应首帧时刻减去请求末帧时刻（毫秒）
	TTFBMs float64 `gorm:"column:ttfb_ms;type:Float64 CODEC(ZSTD(3))" json:"ttfbMs"`
	// DurationMs 事务总耗时，响应末帧时刻减去请求首帧时刻（毫秒）
	DurationMs float64 `gorm:"column:duration_ms;type:Float64 CODEC(ZSTD(3))" json:"durationMs"`
	// TimingValid 耗时字段是否有效；false 时四个耗时字段仅为 0 占位，不参与统计
	TimingValid bool `gorm:"column:timing_valid;type:Bool" json:"timingValid"`
}

// Http2FrameStats 表示 h2 流的帧统计与连接级 SETTINGS 摘要。
type Http2FrameStats struct {
	// FrameCount 该流相关的帧总数（两个方向合计）
	FrameCount uint32 `gorm:"column:frame_count;type:UInt32 CODEC(ZSTD(3))" json:"frameCount"`
	// DataFrameCount 该流相关的 DATA 帧数（两个方向合计）
	DataFrameCount uint32 `gorm:"column:data_frame_count;type:UInt32 CODEC(ZSTD(3))" json:"dataFrameCount"`
	// HeaderBlockCount 该流收到的头块数量（含 CONTINUATION 补齐的块）
	HeaderBlockCount uint32 `gorm:"column:header_block_count;type:UInt32 CODEC(ZSTD(3))" json:"headerBlockCount"`
	// ClientSettings 客户端 SETTINGS 摘要 JSON（键为参数名，值为原始取值序列）
	ClientSettings string `gorm:"column:client_settings;type:String CODEC(ZSTD(3))" json:"clientSettings"`
	// ServerSettings 服务端 SETTINGS 摘要 JSON（键为参数名，值为原始取值序列）
	ServerSettings string `gorm:"column:server_settings;type:String CODEC(ZSTD(3))" json:"serverSettings"`
}

// Http2Transport 表示明文 HTTP/2（h2c）一条流的完整落库模型，对应 http2_transports 表。
//
// 结构组成:
//   - RowMeta:           行唯一标识
//   - BaseMeta:          租户、捕获器、版本与会话 ID
//   - TimestampMeta:     采集时间与入库时间
//   - TraceMeta:         链路追踪 ID
//   - Http2Connection:   连接五元组、ISN、IP 版本与 TCP 流标识
//   - Http2Stream:       流标识、推送关系、优先级与异常终止原因
//   - Http2Request:      请求伪头映射、有序头/尾与正文
//   - Http2Response:     响应状态码、有序头/尾与正文
//   - Http2Timing:       帧级时序与派生耗时
//   - Http2FrameStats:   帧统计与 SETTINGS 摘要
//   - ApiMeta:           API 归属（由 API 识别阶段回填）
//   - IdentityMeta:      客户端 / 用户标识（由身份识别阶段回填）
//   - TcpFingerprint:    TCP 被动指纹
//   - HttpFingerprint:   Http 指纹与设备类别猜测
//   - TagsMeta:          风险标签（由标签识别阶段回填）
type Http2Transport struct {
	// RowMeta 行唯一标识元数据，提供全局唯一 ID
	RowMeta
	// BaseMeta 基础元数据，提供数据隔离和会话标识
	BaseMeta
	// TimestampMeta 时间元数据，包含创建时间和业务时间戳
	TimestampMeta
	// TraceMeta 跟踪元数据，用以串联起相关的数据
	TraceMeta
	// Http2Connection 连接级信息
	Http2Connection
	// Http2Stream 流级元信息
	Http2Stream
	// Http2Request 请求侧信息
	Http2Request
	// Http2Response 响应侧信息
	Http2Response
	// Http2Timing 时序与延迟信息
	Http2Timing
	// Http2FrameStats 帧统计与 SETTINGS 摘要
	Http2FrameStats
	// ApiMeta API 识别结果
	ApiMeta
	// IdentityMeta 客户端 / 用户标识
	IdentityMeta
	// TcpFingerprint TCP 被动指纹信息
	TcpFingerprint
	// HttpFingerprint Http 指纹与设备类别猜测
	HttpFingerprint
	// TagsMeta 风险标签元数据
	TagsMeta
}

// TableName 返回 Http2Transport 对应的数据库表名。
func (m *Http2Transport) TableName() string {
	return "http2_transports"
}

// NewHttp2Timing 依据 h2 流的四个帧级时间戳推导请求/响应耗时、TTFB 与事务总耗时。
// 口径与 NewHttpTiming 一致：valid 为 false 时四个耗时字段留 0 并由 TimingValid 标记为不可用；
// 时间戳为零值或差值为负时对应耗时记 0，负值不落库。
func NewHttp2Timing(reqStart, reqEnd, rspStart, rspEnd time.Time, valid bool) Http2Timing {
	timing := Http2Timing{
		ReqStart:    reqStart,
		ReqEnd:      reqEnd,
		RspStart:    rspStart,
		RspEnd:      rspEnd,
		TimingValid: valid,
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
	timing.ReqDurationMs = millis(reqStart, reqEnd)
	timing.RspDurationMs = millis(rspStart, rspEnd)
	timing.TTFBMs = millis(reqEnd, rspStart)
	timing.DurationMs = millis(reqStart, rspEnd)
	return timing
}

// NewHttp2Headers 把头/尾字段序列化为 JSON 文本并加密存储。
//
// 序列化形态为 map[string][]string：同名头折叠为取值数组，调用方与前端都无需
// 再把数组对转换成字典；空值写库时明文为空串，由序列化器按空值处理，
// 避免为「无头/无尾」的绝大多数行写入无意义的加密块。
func NewHttp2Headers(headers map[string][]string) *serializer.Crypto {
	if len(headers) == 0 {
		return serializer.NewCrypto(nil)
	}
	// map 仅含字符串，序列化不会失败
	encoded, err := json.Marshal(headers)
	if err != nil {
		return serializer.NewCrypto(nil)
	}
	return serializer.NewCrypto(encoded)
}

// NewHttp2Settings 把 SETTINGS 摘要序列化为 JSON 文本（对象形态）。
// 键为参数名、值为该参数的原始取值序列，同名参数按到达顺序保留；
// 键顺序由 encoding/json 按字典序输出，无参数时为空对象。
func NewHttp2Settings(settings map[string][]uint32) string {
	if len(settings) == 0 {
		return "{}"
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}

// NewHttp2RequestBody 构建 h2 请求正文信息：正文经 storeBody 写入 S3 内容寻址存储，
// 摘要与对象键均由 req_body_hash / req_body 两个字段的标签就地派生的密钥计算。
//
// length 是解析阶段统计的真实正文长度；truncated 表示正文因超过单流上限只保留了前 N 字节前缀。
// 此时仍上传前缀内容并保留真实长度，由 req_body_truncated 标记内容不完整。
// client 为空（单元测试等无 S3 环境）时不执行上传，只如实保留长度并把 req_body_skipped 置真。
func NewHttp2RequestBody(
	ctx context.Context,
	client *s3.S3Client,
	body []byte,
	length int64,
	truncated bool,
	tenant string,
) (*Http2RequestBody, error) {
	info := &Http2RequestBody{ReqBodyLength: length, ReqBodyTruncated: truncated}
	if client == nil {
		info.ReqBodySkipped = true
		return info, nil
	}
	hashKey, err := crypto.HashKeyForField(&Http2RequestBody{}, "reqBodyHash", "json")
	if err != nil {
		return nil, errors.WithStack(err)
	}
	cryptoKey, err := crypto.S3CryptoKeyForField(&Http2RequestBody{}, "reqBody", "json")
	if err != nil {
		return nil, errors.WithStack(err)
	}
	stored, err := storeBody(ctx, client, bytes.NewReader(body), true, cryptoKey, hashKey, tenant)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	info.ReqBody = serializer.NewS3Crypto(stored.Key)
	info.ReqBodyHash = serializer.NewHashDigest(stored.Hash)
	// 未截断时以实际上传字节数为准；截断时保留解析阶段的真实总长度
	if !truncated {
		info.ReqBodyLength = stored.Length
	}
	return info, nil
}

// NewHttp2ResponseBody 构建 h2 响应正文信息，语义与 NewHttp2RequestBody 完全对称。
// 摘要与对象键由响应侧字段（rsp_body_hash / rsp_body）的标签就地派生，
// 与请求侧密钥不同源自不同的 offset，两侧正文不会共享同一把子密钥。
func NewHttp2ResponseBody(
	ctx context.Context,
	client *s3.S3Client,
	body []byte,
	length int64,
	truncated bool,
	tenant string,
) (*Http2ResponseBody, error) {
	info := &Http2ResponseBody{RspBodyLength: length, RspBodyTruncated: truncated}
	if client == nil {
		info.RspBodySkipped = true
		return info, nil
	}
	hashKey, err := crypto.HashKeyForField(&Http2ResponseBody{}, "rspBodyHash", "json")
	if err != nil {
		return nil, errors.WithStack(err)
	}
	cryptoKey, err := crypto.S3CryptoKeyForField(&Http2ResponseBody{}, "rspBody", "json")
	if err != nil {
		return nil, errors.WithStack(err)
	}
	stored, err := storeBody(ctx, client, bytes.NewReader(body), false, cryptoKey, hashKey, tenant)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	info.RspBody = serializer.NewS3Crypto(stored.Key)
	info.RspBodyHash = serializer.NewHashDigest(stored.Hash)
	if !truncated {
		info.RspBodyLength = stored.Length
	}
	return info, nil
}
