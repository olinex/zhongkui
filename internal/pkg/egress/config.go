// 本文件定义出网守卫的可配置参数：数值来自配置文件 [egress] 段，缺省值与代码内默认一致。
//
// 为什么需要可配置：出网超时是与部署环境强相关的策略——内部 webhook 接收端可能很慢，
// 而对公网投递又希望尽快失败；把它写死成常量会让同一份代码在不同环境里只有一种取舍。
// 但超时同时也是 SSRF 守卫的「挂起保护」，因此缺省值保持保守，且非正取值一律按默认值处理
// （见 Config.withDefaults），避免配置缺项或误写 0 把超时退化为无限。

package egress

import (
	"fmt"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/spf13/viper"

	"zhongkuisec.com/zhongkui/internal/pkg/config"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// Prefix 是出网守卫配置在配置文件中的顶层前缀。
const Prefix = "egress"

// Config 定义出网守卫（Webhook 等租户可配置目标）的 HTTP 客户端参数。
//
// 所有时长都必须为正：配置提取阶段经 creasty/defaults 补齐缺省值、经 validator 拒绝非正值，
// 使「配置写错」在启动期暴露，而不是在运行期表现为超时行为异常。
type Config struct {
	// RequestTimeout 是单次出网请求的整体超时（含拨号、TLS 握手、等待响应与读响应体）。
	RequestTimeout time.Duration `mapstructure:"requestTimeout" default:"10s" binding:"gt=0" comment:"出网请求整体超时（含拨号、TLS 握手与读取响应）"`

	// DialTimeout 是建立 TCP 连接的超时。
	DialTimeout time.Duration `mapstructure:"dialTimeout" default:"10s" binding:"gt=0" comment:"出网 TCP 连接建立超时"`

	// TLSHandshakeTimeout 是 TLS 握手上限，避免对端只接受连接却不完成握手时长期占用连接。
	TLSHandshakeTimeout time.Duration `mapstructure:"tlsHandshakeTimeout" default:"10s" binding:"gt=0" comment:"出网 TLS 握手上限"`

	// ResponseHeaderTimeout 是发出请求后等待响应头的上限，避免对端挂起请求拖垮调用方（如投递任务）。
	ResponseHeaderTimeout time.Duration `mapstructure:"responseHeaderTimeout" default:"10s" binding:"gt=0" comment:"出网等待响应头的上限"`

	// IdleConnTimeout 是连接池空闲连接回收时间，使池不会长期持有对端已废弃的连接。
	IdleConnTimeout time.Duration `mapstructure:"idleConnTimeout" default:"30s" binding:"gt=0" comment:"出网连接池空闲连接回收时间"`

	// KeepAlive 是 TCP keepalive 间隔，用于及时发现对端失联。
	KeepAlive time.Duration `mapstructure:"keepAlive" default:"30s" binding:"gt=0" comment:"出网 TCP keepalive 间隔"`
}

// DefaultConfig 返回内置默认出网参数（与配置文件缺省时一致）。
//
// 调用方在没有配置来源时（如测试、单进程工具）应使用本函数而不是零值 Config，
// 以便超时语义与线上保持一致。
func DefaultConfig() Config {
	return Config{
		RequestTimeout:        10 * time.Second,
		DialTimeout:           10 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		IdleConnTimeout:       30 * time.Second,
		KeepAlive:             30 * time.Second,
	}
}

// withDefaults 用内置默认值补齐非正的时间参数。
//
// 与配置提取路径互补：那条路径靠 default 标签补齐，本方法兜住「直接构造 Config」的调用方
// （如测试传入部分字段）。非正值一律视为未设置——超时为零在 net/http 中意味着无限等待，
// 对出网守卫是反向语义，必须避免。
func (c Config) withDefaults() Config {
	defaults := DefaultConfig()
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = defaults.RequestTimeout
	}
	if c.DialTimeout <= 0 {
		c.DialTimeout = defaults.DialTimeout
	}
	if c.TLSHandshakeTimeout <= 0 {
		c.TLSHandshakeTimeout = defaults.TLSHandshakeTimeout
	}
	if c.ResponseHeaderTimeout <= 0 {
		c.ResponseHeaderTimeout = defaults.ResponseHeaderTimeout
	}
	if c.IdleConnTimeout <= 0 {
		c.IdleConnTimeout = defaults.IdleConnTimeout
	}
	if c.KeepAlive <= 0 {
		c.KeepAlive = defaults.KeepAlive
	}
	return c
}

// DescribeConfig 返回出网守卫配置项的元描述列表，供配置文件说明生成使用。
//
// 参数:
//   - names: 可选的子配置名（本包为单段配置，通常留空）
//
// 返回:
//   - config.ConfigDescriptions: 配置项描述集合
func DescribeConfig(names ...string) config.ConfigDescriptions {
	if len(names) == 0 {
		return config.DescribeConfig[Config](Prefix)
	}
	return config.DescribeConfig[Config](fmt.Sprintf(`%s.{%s}`, Prefix, strings.Join(names, ",")))
}

// ExtractConfig 从 Viper 中提取并校验出网守卫配置。
//
// 与多数子包不同，本段配置可以整体缺席：老部署的配置文件里没有 [egress] 段时应按内置默认值
// 运行，而不是启动失败。因此段不存在时直接返回 DefaultConfig（仍然过一遍校验，避免默认值
// 与约束漂移）；段存在时才走通用提取，逐字段覆盖默认值并校验非正取值。
//
// 参数:
//   - v: 已加载的 Viper 实例
//   - validate: 校验器
//
// 返回:
//   - *Config: 已补齐默认值并通过校验的配置
//   - error: 提取或校验失败时返回错误
func ExtractConfig(v *viper.Viper, validate *validator.Validate) (*Config, error) {
	if v == nil || v.Sub(Prefix) == nil {
		cfg := DefaultConfig()
		if err := validate.Struct(&cfg); err != nil {
			return nil, errors.WithStack(err)
		}
		return &cfg, nil
	}
	return config.ExtractConfig[Config](v, validate, Prefix)
}
