package grpc

import (
	"context"
	"testing"
	"time"

	g "google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/health/grpc_health_v1"
)

// TestNewServerWithoutAuth 校验无认证服务器不要求项目访问密钥元数据即可调用健康检查。
func TestNewServerWithoutAuth(t *testing.T) {
	cfg := &ServerConfig{
		BaseConfig: BaseConfig{Host: "127.0.0.1", Port: 0},
		Health:     HealthServerConfig{Enabled: true, ServiceName: "otel"},
	}
	server, err := NewServerWithoutAuth(cfg)
	if err != nil {
		t.Fatalf("创建无认证服务器失败：%v", err)
	}
	go func() {
		_ = server.Serve()
	}()
	defer server.Stop()

	conn, err := g.NewClient(
		server.Addr().String(),
		g.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("连接测试服务器失败：%v", err)
	}
	defer func() {
		_ = conn.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := grpc_health_v1.NewHealthClient(conn).Check(ctx, &grpc_health_v1.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("不带 authorize 元数据调用健康检查失败：%v", err)
	}
	if resp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
		t.Fatalf("健康状态应为 SERVING，实际为 %v", resp.GetStatus())
	}
}
