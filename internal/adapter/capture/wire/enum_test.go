package wire

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/pkg/enum"
)

// TestBackendEnumRegistered 验证抓包后端枚举类已登记，且取值与 Backend 常量一一对应；
// capture.wire.backend 的 binding:"enum=captureWireBackend" 依赖这份注册。
func TestBackendEnumRegistered(t *testing.T) {
	class, ok := enum.Get("captureWireBackend")
	if !ok {
		t.Fatal("enum class captureWireBackend is not registered")
	}
	want := []Backend{BackendAuto, BackendPlatform, BackendXDP, BackendAfpacket, BackendLibpcap}
	if len(class.Entries) != len(want) {
		t.Fatalf("entries = %d, want %d", len(class.Entries), len(want))
	}
	for _, value := range want {
		entry, found := class.EntryByValue(string(value))
		if !found {
			t.Fatalf("backend %q is missing from the enum class", value)
		}
		if entry.Key != string(value) {
			t.Fatalf("backend %q key = %q, want the value itself", value, entry.Key)
		}
	}
}
