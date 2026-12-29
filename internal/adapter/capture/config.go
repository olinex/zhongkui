package capture

import (
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/klauspost/compress/zstd"
	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/pkg/config"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

const (
	// PREFIX 配置前缀，用于在配置文件中标识抓包相关的配置项
	// 例如：capture.watch.intervalTimeout
	Prefix = "capture"
)

// WatchConfig 监控配置，用于配置与远程服务器的监控连接参数
// 该配置定义了心跳检测、重试机制和容差计算等监控相关参数
type WatchConfig struct {
	// IntervalTimeout 心跳间隔超时时间，定义了向服务器发送心跳的频率
	// 默认值：60s，建议根据网络状况和服务器负载进行调整
	IntervalTimeout time.Duration `mapstructure:"intervalTimeout" default:"60s"`

	// TolerateRatio 容差比率，用于计算允许的超时范围
	// 公式：允许超时 = IntervalTimeout * (1 + TolerateRatio)
	// 默认值：3.0，表示允许3倍的超时时间
	TolerateRatio float32 `mapstructure:"tolerateRatio" default:"3"`

	// MaxRetries 最大重试次数，当心跳失败时的重试次数
	// 达到最大重试次数后，监控连接将被标记为失败
	MaxRetries uint `mapstructure:"maxRetries" default:"5"`
}

// TolerateIntervalTimeout 计算允许的超时间隔，基于基础间隔和容差比率
// 返回值：允许的最大超时时间，计算公式：IntervalTimeout * (1 + TolerateRatio)
// 示例：如果IntervalTimeout=60s，TolerateRatio=3，则返回240s
func (c *WatchConfig) TolerateIntervalTimeout() time.Duration {
	return time.Duration(float64(c.IntervalTimeout.Nanoseconds()) * float64(1+c.TolerateRatio))
}

// FeedbackConfig 反馈配置，用于配置向服务器发送状态反馈的参数
// 该配置定义了状态反馈的发送频率、容差和重试机制
type FeedbackConfig struct {
	// IntervalTimeout 反馈发送间隔时间，定义了向服务器发送状态反馈的频率
	// 默认值：5s，建议根据服务器处理能力和网络状况进行调整
	IntervalTimeout time.Duration `mapstructure:"intervalTimeout" default:"5s"`

	// TolerateRatio 容差比率，用于计算允许的超时范围
	// 公式：允许超时 = IntervalTimeout * (1 + TolerateRatio)
	// 默认值：3.0，表示允许3倍的超时时间
	TolerateRatio float32 `mapstructure:"tolerateRatio" default:"3"`

	// MaxRetries 最大重试次数，当反馈发送失败时的重试次数
	// 达到最大重试次数后，反馈将被丢弃或延迟处理
	MaxRetries uint `mapstructure:"maxRetries" default:"5"`
}

// TolerateIntervalTimeout 计算允许的超时间隔，基于基础间隔和容差比率
// 返回值：允许的最大超时时间，计算公式：IntervalTimeout * (1 + TolerateRatio)
// 示例：如果IntervalTimeout=5s，TolerateRatio=3，则返回20s
func (c *FeedbackConfig) TolerateIntervalTimeout() time.Duration {
	return time.Duration(float64(c.IntervalTimeout.Nanoseconds()) * float64(1+c.TolerateRatio))
}

// UploadConfig 上传配置，用于配置数据包捕获和上传的相关参数
// 该配置定义了数据包捕获、压缩、存储和上传的完整流程参数
type UploadConfig struct {
	// DumpDir 临时文件目录，用于存储pcap原始文件和压缩后的文件
	// 默认值："./tmp"，建议使用绝对路径以确保权限正确
	DumpDir string `mapstructure:"dumpDir" default:"./tmp"`

	// EncoderLevel 压缩级别，使用zstd库的EncoderLevel类型
	// 有效值范围：1-4，对应不同的压缩策略
	// 1: SpeedFastest (最快压缩)
	// 2: SpeedDefault (默认压缩)
	// 3: SpeedBetterCompression (更好压缩)
	// 4: SpeedBestCompression (最佳压缩)
	// 注意：EncoderLevelFromZstd函数可以将0-22的整数映射到上述级别
	// 默认值：2，对应SpeedDefault级别
	EncoderLevel zstd.EncoderLevel `mapstructure:"encoderLevel" binding:"gte=1,lte=4" default:"2"`

	// IntervalTimeout 上传间隔超时时间，定义了数据包上传的频率
	// 默认值：1m，建议根据数据量和网络带宽进行调整
	IntervalTimeout time.Duration `mapstructure:"intervalTimeout" default:"1m"`

	// SegmentMaxBytes 单个分片的字节上限，达到后结束当前分片
	// 默认值：100MB，根据可用内存和网络流量进行调整
	SegmentMaxBytes serializer.BibyteSize `mapstructure:"segmentMaxBytes" default:"100MB" comment:"单个分片的字节上限"`

	// WriteBufferSize 分片写盘的 bufio 缓冲大小，与分片上限解耦
	// 默认值：64KiB，过小会增加系统调用，过大会放大单分片协程的内存占用
	WriteBufferSize serializer.BibyteSize `mapstructure:"writeBufferSize" default:"64KiB" binding:"gte=4096,lte=16777216" comment:"分片写盘的 bufio 缓冲大小"`

	// PacketCount 数据包缓冲区大小，定义了内存中缓存的数据包数量
	// 默认值：1000000，根据可用内存和网络流量进行调整
	PacketCount uint `mapstructure:"packetCount" default:"1000000"`

	// MaxRetries 最大重试次数，当上传失败时的重试次数
	// 达到最大重试次数后，数据包可能被丢弃或延迟上传
	MaxRetries uint `mapstructure:"maxRetries" default:"5"`

	// RetryMaxAttempts 单个分片上传的内部重试次数上限（含首次尝试），重试耗尽后分片移交 outbox
	RetryMaxAttempts uint `mapstructure:"retryMaxAttempts" default:"5" binding:"gte=1,lte=20" comment:"单个分片上传的内部重试次数上限（含首次尝试）"`

	// RetryInitialInterval 分片上传重试的初始退避间隔
	RetryInitialInterval time.Duration `mapstructure:"retryInitialInterval" default:"1s" comment:"分片上传重试的初始退避间隔"`

	// RetryMaxInterval 分片上传重试与 outbox 重投的退避间隔上限
	RetryMaxInterval time.Duration `mapstructure:"retryMaxInterval" default:"30s" comment:"分片上传重试与 outbox 重投的退避间隔上限"`

	// OutboxMaxSegments 进程内 outbox 允许积压的分片数上限，超限时淘汰最旧分片
	OutboxMaxSegments uint `mapstructure:"outboxMaxSegments" default:"512" binding:"gte=1" comment:"进程内 outbox 允许积压的分片数上限，超限时淘汰最旧分片"`

	// OutboxMaxBytes 进程内 outbox 允许积压的字节数上限，超限时淘汰最旧分片
	OutboxMaxBytes serializer.BibyteSize `mapstructure:"outboxMaxBytes" default:"2GB" comment:"进程内 outbox 允许积压的字节数上限，超限时淘汰最旧分片"`

	// ShutdownGrace 退出时等待 outbox 清空的最长时间，超时后保留未上传分片
	ShutdownGrace time.Duration `mapstructure:"shutdownGrace" default:"30s" comment:"退出时等待 outbox 清空的最长时间，超时后保留未上传分片"`
}

// WireConfig 抓包后端与读路径配置，控制抓包后端选择、AF_XDP 绑定的队列数与空闲等待策略
type WireConfig struct {
	// Backend 抓包后端选择：auto 按平台默认顺序降级（XDP → afpacket → libpcap），
	// platform 只用平台原生实现，xdp / afpacket / libpcap 强制指定；显式指定失败即报错，不回退
	Backend wire.Backend `mapstructure:"backend" default:"auto" binding:"enum=captureWireBackend" comment:"抓包后端选择（auto / platform / xdp / afpacket / libpcap）"`

	// QueueCount AF_XDP 绑定的 RX 队列数，0 表示按网卡 RX 队列数自动选择（上限 64）
	QueueCount uint `mapstructure:"queueCount" default:"0" binding:"lte=64" comment:"AF_XDP 绑定的 RX 队列数，0 表示自动（上限 64）"`

	// IdlePollTimeout RX 环为空时的阻塞等待上限，0 表示保持忙轮询（仅压测对照使用）
	IdlePollTimeout time.Duration `mapstructure:"idlePollTimeout" default:"20ms" binding:"gte=0,lte=1s" comment:"XDP 读路径在 RX 环为空时的阻塞等待上限，0 表示忙轮询"`

	// StatsInterval 读取 XDP socket 统计（丢包、ring 满）的间隔
	StatsInterval time.Duration `mapstructure:"statsInterval" default:"10s" binding:"gte=1s" comment:"读取 XDP socket 统计的间隔"`

	// FrameSize AF_XDP 单帧字节数，0 表示按网卡 MTU 自动选择（2048 / 4096 / 8192）
	FrameSize uint `mapstructure:"frameSize" default:"0" binding:"omitempty,oneof=1024 2048 4096 8192" comment:"AF_XDP 单帧字节数，0 表示按 MTU 自动选择"`

	// UMEMFrameCount 每队列 UMEM 帧数，决定在途帧上限
	UMEMFrameCount uint `mapstructure:"umemFrameCount" default:"4096" binding:"omitempty,gte=256,lte=65536" comment:"每队列 UMEM 帧数"`

	// RXRingSize RX 环容量，必须是 2 的幂
	RXRingSize uint `mapstructure:"rxRingSize" default:"2048" binding:"omitempty,gte=64,lte=8192" comment:"RX 环容量（2 的幂）"`

	// FillRingSize Fill 环容量，必须是 2 的幂
	FillRingSize uint `mapstructure:"fillRingSize" default:"2048" binding:"omitempty,gte=64,lte=8192" comment:"Fill 环容量（2 的幂）"`

	// CompRingSize Completion 环容量，必须是 2 的幂
	CompRingSize uint `mapstructure:"compRingSize" default:"2048" binding:"omitempty,gte=64,lte=8192" comment:"Completion 环容量（2 的幂）"`
}

// DecryptConfig 采集侧 TLS 解密配置，定义本地 keylog、流缓冲与资源上限
type DecryptConfig struct {
	// Enabled 是否启用采集侧 TLS 解密
	Enabled bool `mapstructure:"enabled" default:"false" comment:"是否启用采集侧 TLS 解密"`

	// KeylogFile NSS keylog 文件路径，启用解密时必填
	KeylogFile string `mapstructure:"keylogFile" default:"" binding:"required_if=Enabled true" comment:"NSS keylog 文件路径"`

	// KeylogArchiveGlob 轮转归档 keylog 文件通配符，例如 /var/log/sslkeylog.log.*；为空时不跟随归档
	KeylogArchiveGlob string `mapstructure:"keylogArchiveGlob" default:"" comment:"轮转归档 keylog 文件通配符（如 /var/log/sslkeylog.log.*），为空时不跟随归档"`

	// KeylogArchiveMaxFiles 单次轮转最多回读的归档文件数
	KeylogArchiveMaxFiles uint `mapstructure:"keylogArchiveMaxFiles" default:"4" binding:"omitempty,gte=1,lte=16" comment:"单次轮转最多回读的归档 keylog 文件数"`

	// KeylogArchiveMaxBytes 单个归档 keylog 的最大读取字节数，超过时只读取尾部
	KeylogArchiveMaxBytes serializer.BibyteSize `mapstructure:"keylogArchiveMaxBytes" default:"64MB" comment:"单个归档 keylog 的最大读取字节数，超过时只读取尾部"`

	// MaxFlows 同时跟踪的最大解密流数
	MaxFlows uint `mapstructure:"maxFlows" default:"4096" binding:"omitempty,gte=1,lte=100000" comment:"同时跟踪的最大解密流数"`

	// MaxPendingBytes 单流等待密钥、乱序重组或记录组帧的最大缓冲字节数
	MaxPendingBytes serializer.BibyteSize `mapstructure:"maxPendingBytes" default:"1MB" comment:"单流等待密钥/乱序重组的最大缓冲字节数"`

	// MaxBufferedBytes 解密器全局缓冲上限，应不小于 maxPendingBytes；超限时淘汰最久未活动的流
	MaxBufferedBytes serializer.BibyteSize `mapstructure:"maxBufferedBytes" default:"256MB" comment:"解密器全局缓冲上限（应不小于 maxPendingBytes），超限时淘汰最久未活动的流"`

	// KeyWaitTimeout 等待 keylog 命中的最长时间
	KeyWaitTimeout time.Duration `mapstructure:"keyWaitTimeout" default:"10s" comment:"等待 keylog 命中的最长时间"`

	// IdleTimeout 解密流空闲淘汰时间
	IdleTimeout time.Duration `mapstructure:"idleTimeout" default:"30s" comment:"解密流空闲淘汰时间"`

	// StatsInterval 解密统计指标的采样间隔，用于把累计流计数换算成增量导出
	StatsInterval time.Duration `mapstructure:"statsInterval" default:"10s" binding:"gte=1s" comment:"解密统计指标的采样间隔"`
}

// Config 抓包功能的完整配置，包含资源定义和各个模块的配置
// 该结构体是整个抓包功能的配置入口，通过Viper配置框架进行解析和加载
type Config struct {
	// Resource 资源标识，包含tenant、name、version等信息
	// 用于标识当前抓包实例的归属和版本信息
	Resource reporter_v1.ResourceRaw `mapstructure:"resource"`

	// Watch 监控配置，定义了与远程服务器的监控连接参数
	Watch WatchConfig `mapstructure:"watch"`

	// Feedback 反馈配置，定义了向服务器发送状态反馈的参数
	Feedback FeedbackConfig `mapstructure:"feedback"`

	// Upload 上传配置，定义了数据包捕获和上传的相关参数
	Upload UploadConfig `mapstructure:"upload"`

	// Wire 抓包后端与读路径配置，定义 XDP 队列数与空闲等待策略
	Wire WireConfig `mapstructure:"wire"`

	// Decrypt TLS 解密配置，定义本地 keylog 与解密流资源控制参数
	Decrypt DecryptConfig `mapstructure:"decrypt"`
}

// DescribeConfig 返回配置描述信息，用于配置文档生成
// 该方法生成配置的结构化描述，包括字段名、类型、默认值和说明
// 返回值：config.ConfigDescriptions 配置描述集合
func DescribeConfig() config.ConfigDescriptions {
	return config.DescribeConfig[Config](Prefix)
}

// ExtractConfig 从Viper实例中提取抓包配置
// 参数：
//
//	v: *viper.Viper - Viper配置实例，包含已加载的配置数据
//
// 返回值：
//
//	*Config: 解析后的配置对象
//	error: 解析过程中出现的错误，如果解析成功则为nil
//
// 使用示例：
//
//	v := viper.New()
//	v.SetConfigFile("config.yaml")
//	v.ReadInConfig()
//	cfg, err := ExtractConfig(v)
func ExtractConfig(v *viper.Viper, validate *validator.Validate) (*Config, error) {
	return config.ExtractConfig[Config](v, validate, Prefix)
}
