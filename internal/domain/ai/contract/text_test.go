package contract

import (
	"strings"
	"testing"
)

// TestTruncateText 测试文本截断：短文本原样返回，长文本保留前 max 字符并追加省略号。
func TestTruncateText(t *testing.T) {
	if got := TruncateText("short", 100); got != "short" {
		t.Errorf("TruncateText(\"short\", 100) = %q, want %q", got, "short")
	}
	if got := TruncateText("hello world", 5); got != "hello..." {
		t.Errorf("TruncateText(\"hello world\", 5) = %q, want %q", got, "hello...")
	}
	// 多字节安全：按字符截断而非字节
	if got := TruncateText("你好世界", 2); got != "你好..." {
		t.Errorf("TruncateText(\"你好世界\", 2) = %q, want %q", got, "你好...")
	}
}

// TestTruncateBytes_Multibyte 测试按字节截断的 UTF-8 边界安全：不切断中文/emoji，maxBytes<=0
// 或未超限时原样返回。
func TestTruncateBytes_Multibyte(t *testing.T) {
	if got := TruncateBytes("short", 100); got != "short" {
		t.Errorf("TruncateBytes(\"short\", 100) = %q, want %q", got, "short")
	}
	if got := TruncateBytes("你好世界", 0); got != "你好世界" {
		t.Errorf("TruncateBytes(\"你好世界\", 0) = %q, want the input unchanged", got)
	}
	if got := TruncateBytes("你好世界", -1); got != "你好世界" {
		t.Errorf("TruncateBytes(\"你好世界\", -1) = %q, want the input unchanged", got)
	}
	// 4 字节处落在「好」的中间，必须回退到 3 字节边界，只保留完整的「你」
	if got := TruncateBytes("你好世界", 4); got != "你..." {
		t.Errorf("TruncateBytes(\"你好世界\", 4) = %q, want %q", got, "你...")
	}
	// emoji 占 4 字节，3 字节处落在其内部，必须回退到 1 字节边界
	if got := TruncateBytes("a😀b", 3); got != "a..." {
		t.Errorf("TruncateBytes(\"a😀b\", 3) = %q, want %q", got, "a...")
	}
	// 截断结果的前缀不得出现残缺的多字节字符
	if prefix := strings.TrimSuffix(TruncateBytes("甲乙丙丁戊己庚辛", 10), "..."); !strings.Contains("甲乙丙丁戊己庚辛", prefix) {
		t.Errorf("truncateBytes prefix %q is not a valid prefix of the input", prefix)
	}
}
