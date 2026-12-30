package provider

import (
	"context"
	"testing"

	"github.com/spf13/viper"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
)

// TestNewOtelGrpcServer_RejectsAccessKeyAuth 校验 OTLP 接收端显式启用访问密钥认证时拒绝启动。
func TestNewOtelGrpcServer_RejectsAccessKeyAuth(t *testing.T) {
	v := viper.New()
	v.Set("grpc.server."+base.OtelGrpcName+".host", "127.0.0.1")
	v.Set("grpc.server."+base.OtelGrpcName+".port", 0)
	v.Set("grpc.server."+base.OtelGrpcName+".auth.accessKeyEnabled", true)

	server, err := NewOtelGrpcServer()(newGrpcTestInjector(v))
	if server != nil || err == nil {
		t.Fatalf("启用访问密钥认证时应装配失败，实际 server=%v err=%v", server, err)
	}
}

// TestNewOtelGrpcServer_NoAuth 校验默认关闭访问密钥认证时 OTLP 接收端可正常创建。
func TestNewOtelGrpcServer_NoAuth(t *testing.T) {
	v := viper.New()
	v.Set("grpc.server."+base.OtelGrpcName+".host", "127.0.0.1")
	v.Set("grpc.server."+base.OtelGrpcName+".port", 0)

	server, err := NewOtelGrpcServer()(newGrpcTestInjector(v))
	if err != nil {
		t.Fatalf("默认配置应可创建接收端服务器：%v", err)
	}
	if server == nil {
		t.Fatal("应返回非空 gRPC 服务器")
	}
	server.Stop()
}

// TestOtelShutdownerWithoutRawDatabase 校验 OTel 初始化不再解析 raw 库，仅凭 [otel] 配置即可完成。
func TestOtelShutdownerWithoutRawDatabase(t *testing.T) {
	v := viper.New()
	shutdowner, err := NewOtelShutdowner(context.Background(), "web")(newGrpcTestInjector(v))
	if err != nil {
		t.Fatalf("未配置 raw 库时 OTel 初始化不应失败：%v", err)
	}
	if shutdowner == nil {
		t.Fatal("应返回非空关闭器")
	}
	if err := shutdowner.Shutdown(context.Background()); err != nil {
		t.Errorf("关闭 OTel 失败：%v", err)
	}
}
