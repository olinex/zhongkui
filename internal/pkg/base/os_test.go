package base

import (
	"os"
	"strconv"
	"testing"
)

// TestInstanceID 验证实例标识统一为「主机名-进程号」，与 Hostname 的回退语义一致。
func TestInstanceID(t *testing.T) {
	want := Hostname() + "-" + strconv.Itoa(os.Getpid())
	if got := InstanceID(); got != want {
		t.Fatalf("InstanceID() = %q, want %q", got, want)
	}
}
