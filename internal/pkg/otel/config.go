// Package otel（本文件）定义 OpenTelemetry 的配置结构、默认值、提取与校验逻辑。
// 指标导出目标由 [otel.metrics.exporters.<name>] 配置，可同时启用多个目标；
// trace / log 的外部导出仍由环境变量 OTEL_EXPORT_EXTERNAL 控制。
package otel

import (
	"strings"
	"time"

	"github.com/creasty/defaults"
	"github.com/go-playground/validator/v10"
	"github.com/mitchellh/mapstructure"
	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/pkg/config"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// ConfigPrefix 是 OpenTelemetry 配置在 Viper 中的键前缀。
	ConfigPrefix = "otel"
	// CompressionNone 表示不启用压缩。
	CompressionNone = "none"
	// CompressionGzip 表示使用 gzip 压缩。
	CompressionGzip = "gzip"
)

// Config 是 [otel] 配置段的根结构。
type Config struct {
	// Metrics 指标导出配置。
	Metrics MetricsConfig `mapstructure:"metrics" comment:"指标导出配置"`
}

// MetricsConfig 是 [otel.metrics] 配置段，描述周期导出间隔与导出目标集合。
type MetricsConfig struct {
	// Interval 是指标周期导出间隔，必须大于等于 1s。
	Interval time.Duration `mapstructure:"interval" default:"60s" binding:"min=1s" comment:"指标周期导出间隔"`
	// BatchSize 是指标接收端批量写入 raw 库的单批行数上限，必须大于等于 1。
	BatchSize int `mapstructure:"batchSize" default:"500" binding:"min=1" comment:"指标接收端批量写入 raw 库的单批行数上限"`
	// Exporters 是导出目标集合，键为自定义目标名（如 builtin / external），
	// 可同时启用多个目标；未启用任何目标时不建立指标导出 reader。
	Exporters map[string]ExporterConfig `mapstructure:"exporters" binding:"dive" comment:"指标导出目标集合，键为目标名（如 builtin / external）"`
}

// ExporterConfig 是单个指标导出目标的配置。
type ExporterConfig struct {
	// Enabled 指示是否启用该导出目标。
	Enabled bool `mapstructure:"enabled" default:"false" comment:"是否启用该指标导出目标"`
	// Protocol 是导出协议，取值为 grpc、http 或 stdout。
	Protocol string `mapstructure:"protocol" default:"grpc" binding:"oneof=grpc http stdout" comment:"导出协议，取值为 grpc、http 或 stdout"`
	// Endpoint 是导出端点；grpc 为 host:port，http 为 URL 或 host:port，stdout 忽略该字段。
	Endpoint string `mapstructure:"endpoint" comment:"导出端点地址；grpc 为 host:port，http 为 URL 或 host:port，stdout 忽略"`
	// Insecure 指示是否禁用 TLS（明文连接）。
	Insecure bool `mapstructure:"insecure" default:"true" comment:"是否使用明文连接（禁用 TLS）"`
	// Compression 是压缩方式，取值为 none 或 gzip。
	Compression string `mapstructure:"compression" default:"none" binding:"omitempty,oneof=none gzip" comment:"压缩方式，取值为 none 或 gzip"`
	// Timeout 是单次导出超时时间，必须大于等于 1s。
	Timeout time.Duration `mapstructure:"timeout" default:"10s" binding:"min=1s" comment:"单次导出超时时间"`
	// Headers 是附加到导出请求的请求头 / gRPC metadata。
	Headers map[string]string `mapstructure:"headers" comment:"附加请求头 / gRPC metadata"`
}

// DescribeConfig 生成 OpenTelemetry 配置项的配置描述。
func DescribeConfig() config.ConfigDescriptions {
	return config.DescribeConfig[Config](ConfigPrefix)
}

// ExtractConfig 从 Viper 实例提取并校验 [otel] 配置。
// [otel] 段缺失时使用默认值（不启用任何指标导出目标），保证未配置指标导出的进程仍可启动。
func ExtractConfig(v *viper.Viper, validate *validator.Validate) (*Config, error) {
	cfg := &Config{}
	if err := defaults.Set(cfg); err != nil {
		return nil, errors.WithStack(err)
	}
	if sub := v.Sub(ConfigPrefix); sub != nil {
		if err := sub.Unmarshal(cfg, decodeHook()); err != nil {
			return nil, errors.WithStack(err)
		}
		// defaults.Set 不会递归 map 值：为每个导出目标补齐默认值后再按配置覆盖，
		// 使显式写入的 false / 空串仍能覆盖默认值。
		for name := range cfg.Metrics.Exporters {
			exporter := ExporterConfig{}
			if err := defaults.Set(&exporter); err != nil {
				return nil, errors.WithStack(err)
			}
			if exporterSub := sub.Sub("metrics.exporters." + name); exporterSub != nil {
				if err := exporterSub.Unmarshal(&exporter, decodeHook()); err != nil {
					return nil, errors.WithStack(err)
				}
			}
			cfg.Metrics.Exporters[name] = exporter
		}
	}
	if err := validate.Struct(cfg); err != nil {
		return nil, errors.WithStack(err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, errors.WithStack(err)
	}
	return cfg, nil
}

// decodeHook 返回与 config.ExtractConfig 一致的 mapstructure 解码钩子，
// 支持 time.Duration 字符串、encoding.TextUnmarshaler 与逗号分隔切片。
func decodeHook() viper.DecoderConfigOption {
	return viper.DecodeHook(mapstructure.ComposeDecodeHookFunc(
		mapstructure.TextUnmarshallerHookFunc(),
		mapstructure.StringToTimeDurationHookFunc(),
		mapstructure.StringToSliceHookFunc(","),
	))
}

// Validate 校验无法用 validator tag 表达的条件约束：
// 启用目标中的 grpc / http 目标必须配置非空 endpoint（stdout 目标忽略 endpoint）。
// 其余约束（interval / timeout 下界、protocol / compression 取值）由结构体 binding tag 校验。
func (c *Config) Validate() error {
	if c == nil {
		return nil
	}
	for name, exporter := range c.Metrics.Exporters {
		if !exporter.Enabled {
			continue
		}
		if (exporter.Protocol == Grpc || exporter.Protocol == Http) && strings.TrimSpace(exporter.Endpoint) == "" {
			return errors.Newf(
				"otel.metrics.exporters.%s.endpoint is required when protocol is %s",
				name, exporter.Protocol,
			)
		}
	}
	return nil
}
