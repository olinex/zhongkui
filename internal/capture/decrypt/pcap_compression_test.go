package decrypt

import (
	"testing"
)

// TestManagerPcapTLSServerCompressionDropped 用 Wireshark 官方 73 套件抓包固化
// TLS 记录压缩（ServerHello compression_method=1）不受支持时的策略：
// 协商压缩的流按无法解密丢弃原始密文、不产出明文；首包不完整的三条流按明文透传。
func TestManagerPcapTLSServerCompressionDropped(t *testing.T) {
	// 该夹具只用于验证拒绝路径，不加入 tlsPcapFixtures，避免通用解密断言误用。
	fixture := tlsPcapFixture{
		name:        "TLS1.2-ServerCompression",
		pcapFile:    "tls12-all-suites.pcapng",
		keylogFiles: []string{"tls12-all-suites.keys"},
	}
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	stats := result.stats
	// 73 条连接中 70 条协商了 TLS 记录压缩，按无法解密丢弃；其余 3 条首包不是
	// 完整 TLS 记录头，按既有策略判为明文透传。
	if stats.FlowsSeen != 73 || stats.FlowsDropped != 70 || stats.FlowsPassthrough != 3 {
		t.Fatalf("压缩流状态 = seen:%d dropped:%d pass:%d，want 73/70/3（stats=%+v）",
			stats.FlowsSeen, stats.FlowsDropped, stats.FlowsPassthrough, stats)
	}
	if stats.FlowsDecrypting != 0 || stats.FlowsBroken != 0 {
		t.Fatalf("压缩流不应进入解密/失败状态：%+v", stats)
	}
	if stats.RecordsDecrypted != 0 || stats.PlaintextBytes != 0 {
		t.Fatalf("压缩流不应产生解密记录或明文：%+v", stats)
	}
}
