package otel

import (
	"testing"
	"time"

	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// TestExtractConfigDefaults 校验 [otel] 缺失时使用默认值且不启用任何导出目标。
func TestExtractConfigDefaults(t *testing.T) {
	v := viper.New()
	cfg, err := ExtractConfig(v, validator.Validate)
	if err != nil {
		t.Fatalf("缺失 [otel] 段应使用默认值，实际返回错误：%v", err)
	}
	if cfg.Metrics.Interval != 60*time.Second {
		t.Errorf("默认 interval 应为 60s，实际为 %v", cfg.Metrics.Interval)
	}
	if cfg.Metrics.BatchSize != 500 {
		t.Errorf("默认 batchSize 应为 500，实际为 %d", cfg.Metrics.BatchSize)
	}
	if len(cfg.Metrics.Exporters) != 0 {
		t.Errorf("默认不应有导出目标，实际为 %v", cfg.Metrics.Exporters)
	}
}

// TestExtractConfigValid 校验合法导出目标配置的提取与默认值填充。
func TestExtractConfigValid(t *testing.T) {
	v := viper.New()
	v.Set("otel.metrics.interval", "30s")
	v.Set("otel.metrics.exporters.builtin.enabled", true)
	v.Set("otel.metrics.exporters.builtin.protocol", "grpc")
	v.Set("otel.metrics.exporters.builtin.endpoint", "127.0.0.1:4317")
	v.Set("otel.metrics.exporters.external.enabled", true)
	v.Set("otel.metrics.exporters.external.protocol", "http")
	v.Set("otel.metrics.exporters.external.endpoint", "https://otlp.example.com:4318")
	v.Set("otel.metrics.exporters.external.insecure", false)
	v.Set("otel.metrics.exporters.external.compression", "gzip")
	v.Set("otel.metrics.exporters.external.timeout", "5s")
	v.Set("otel.metrics.exporters.external.headers", map[string]string{"Authorization": "Bearer token"})
	v.Set("otel.metrics.exporters.debug.enabled", true)
	v.Set("otel.metrics.exporters.debug.protocol", "stdout")

	cfg, err := ExtractConfig(v, validator.Validate)
	if err != nil {
		t.Fatalf("合法配置不应报错：%v", err)
	}
	if cfg.Metrics.Interval != 30*time.Second {
		t.Errorf("interval 应为 30s，实际为 %v", cfg.Metrics.Interval)
	}
	builtin := cfg.Metrics.Exporters["builtin"]
	if !builtin.Enabled || builtin.Protocol != Grpc || builtin.Endpoint != "127.0.0.1:4317" {
		t.Errorf("builtin 配置提取不正确：%+v", builtin)
	}
	if !builtin.Insecure {
		t.Error("insecure 默认应为 true")
	}
	if builtin.Compression != CompressionNone {
		t.Errorf("compression 默认应为 none，实际为 %q", builtin.Compression)
	}
	if builtin.Timeout != 10*time.Second {
		t.Errorf("timeout 默认应为 10s，实际为 %v", builtin.Timeout)
	}
	external := cfg.Metrics.Exporters["external"]
	if external.Insecure || external.Compression != CompressionGzip || external.Timeout != 5*time.Second {
		t.Errorf("external 配置提取不正确：%+v", external)
	}
	if external.Headers["Authorization"] != "Bearer token" {
		t.Errorf("headers 提取不正确：%v", external.Headers)
	}
}

// TestExtractConfigInvalid 校验启用目标缺少 endpoint、协议非法与压缩方式非法时失败。
func TestExtractConfigInvalid(t *testing.T) {
	cases := []struct {
		name  string
		setup func(v *viper.Viper)
	}{
		{
			name: "启用 grpc 目标缺少 endpoint",
			setup: func(v *viper.Viper) {
				v.Set("otel.metrics.exporters.builtin.enabled", true)
				v.Set("otel.metrics.exporters.builtin.protocol", "grpc")
			},
		},
		{
			name: "启用 http 目标 endpoint 为空白",
			setup: func(v *viper.Viper) {
				v.Set("otel.metrics.exporters.external.enabled", true)
				v.Set("otel.metrics.exporters.external.protocol", "http")
				v.Set("otel.metrics.exporters.external.endpoint", "   ")
			},
		},
		{
			name: "协议非法",
			setup: func(v *viper.Viper) {
				v.Set("otel.metrics.exporters.bad.enabled", true)
				v.Set("otel.metrics.exporters.bad.protocol", "kafka")
				v.Set("otel.metrics.exporters.bad.endpoint", "127.0.0.1:4317")
			},
		},
		{
			name: "压缩方式非法",
			setup: func(v *viper.Viper) {
				v.Set("otel.metrics.exporters.bad.enabled", true)
				v.Set("otel.metrics.exporters.bad.protocol", "grpc")
				v.Set("otel.metrics.exporters.bad.endpoint", "127.0.0.1:4317")
				v.Set("otel.metrics.exporters.bad.compression", "zstd")
			},
		},
		{
			name: "导出间隔过小",
			setup: func(v *viper.Viper) {
				v.Set("otel.metrics.interval", "0s")
			},
		},
		{
			name: "导出超时过小",
			setup: func(v *viper.Viper) {
				v.Set("otel.metrics.exporters.bad.enabled", true)
				v.Set("otel.metrics.exporters.bad.protocol", "grpc")
				v.Set("otel.metrics.exporters.bad.endpoint", "127.0.0.1:4317")
				v.Set("otel.metrics.exporters.bad.timeout", "0s")
			},
		},
		{
			name: "批量写入行数过小",
			setup: func(v *viper.Viper) {
				v.Set("otel.metrics.batchSize", 0)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			v := viper.New()
			tc.setup(v)
			if _, err := ExtractConfig(v, validator.Validate); err == nil {
				t.Fatal("非法配置应返回错误")
			}
		})
	}
}
