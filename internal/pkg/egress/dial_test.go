package egress

import (
	// 标准库
	"context"
	"net"
	"testing"
	"time"
)

// TestDialResolvedIPs_FallbackToSecondFamily 验证首选地址族不可达时不会逐个地址串行干等超时：
// 解析顺序把不可达的 IPv6 排在前面、健康的 IPv4 排在后面，双栈并行拨号必须在远小于拨号超时的
// 时间内拿到连接（旧实现会先耗尽 IPv6 的超时再拨 IPv4）。
func TestDialResolvedIPs_FallbackToSecondFamily(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	_, port, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatalf("split listener address: %v", err)
	}

	ips := []net.IP{net.ParseIP("2001:db8::1"), net.ParseIP("127.0.0.1")}
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	start := time.Now()
	conn, err := dialResolvedIPs(context.Background(), dialer, "tcp", port, ips)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("dial resolved ips: %v", err)
	}
	defer conn.Close()
	if elapsed >= time.Second {
		t.Fatalf("elapsed = %v, want < 1s (secondary family should be dialed in parallel)", elapsed)
	}
}
