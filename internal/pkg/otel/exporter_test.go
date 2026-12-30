package otel

import (
	"context"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// TestDeltaTemporalitySelector 校验全部仪器类型都选择 delta 时序。
func TestDeltaTemporalitySelector(t *testing.T) {
	kinds := []sdkmetric.InstrumentKind{
		sdkmetric.InstrumentKindCounter,
		sdkmetric.InstrumentKindUpDownCounter,
		sdkmetric.InstrumentKindHistogram,
		sdkmetric.InstrumentKindObservableCounter,
		sdkmetric.InstrumentKindObservableUpDownCounter,
		sdkmetric.InstrumentKindObservableGauge,
	}
	for _, kind := range kinds {
		if got := deltaTemporalitySelector(kind); got != metricdata.DeltaTemporality {
			t.Errorf("仪器类型 %v 的时序应为 delta，实际为 %v", kind, got)
		}
	}
}

// TestBuildMetricExporters 校验仅启用的目标被构建，未启用或空集合不产生导出器。
func TestBuildMetricExporters(t *testing.T) {
	ctx := context.Background()
	exporters, err := buildMetricExporters(ctx, map[string]ExporterConfig{
		"builtin": {Enabled: false, Protocol: Grpc, Endpoint: "127.0.0.1:4317"},
	})
	if err != nil {
		t.Fatalf("未启用目标不应报错：%v", err)
	}
	if len(exporters) != 0 {
		t.Fatalf("未启用目标不应构建导出器，实际为 %d 个", len(exporters))
	}

	exporters, err = buildMetricExporters(ctx, map[string]ExporterConfig{
		"debug": {Enabled: true, Protocol: ProviderStdout},
	})
	if err != nil {
		t.Fatalf("stdout 目标构建失败：%v", err)
	}
	if len(exporters) != 1 {
		t.Fatalf("应构建 1 个导出器，实际为 %d 个", len(exporters))
	}
	_ = exporters[0].Shutdown(ctx)

	_, err = buildMetricExporters(ctx, map[string]ExporterConfig{
		"bad": {Enabled: true, Protocol: "kafka", Endpoint: "127.0.0.1:4317"},
	})
	if err == nil {
		t.Fatal("非法协议应返回错误")
	}
}

// TestNewMetricExporterProtocols 校验 grpc / http 导出器可按配置创建并关闭。
func TestNewMetricExporterProtocols(t *testing.T) {
	ctx := context.Background()
	cases := []ExporterConfig{
		{
			Enabled:     true,
			Protocol:    Grpc,
			Endpoint:    "127.0.0.1:4317",
			Insecure:    true,
			Compression: CompressionGzip,
			Timeout:     time.Second,
			Headers:     map[string]string{"X-Test": "1"},
		},
		{
			Enabled:     true,
			Protocol:    Http,
			Endpoint:    "http://127.0.0.1:4318",
			Insecure:    true,
			Compression: CompressionGzip,
			Timeout:     time.Second,
		},
	}
	for _, cfg := range cases {
		exp, err := newMetricExporter(ctx, cfg)
		if err != nil {
			t.Fatalf("协议 %s 创建导出器失败：%v", cfg.Protocol, err)
		}
		if err := exp.Shutdown(ctx); err != nil {
			t.Errorf("协议 %s 关闭导出器失败：%v", cfg.Protocol, err)
		}
	}
}
