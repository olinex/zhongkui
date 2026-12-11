package tls

import "testing"

// TestLooksLikeRecord 验证完整记录头、截断前缀与非法内容类型/版本的判定。
func TestLooksLikeRecord(t *testing.T) {
	valid := []byte{RecordContentHandshake, RecordVersionMajor, 0x03, 0x00, 0x10}
	tests := []struct {
		name   string
		prefix []byte
		minLen int
		want   bool
	}{
		{name: "full header", prefix: valid, minLen: RecordHeaderLen, want: true},
		{name: "one-byte prefix", prefix: valid[:1], minLen: 1, want: true},
		{name: "two-byte prefix", prefix: valid[:2], minLen: 1, want: true},
		{name: "short for full header", prefix: valid[:3], minLen: RecordHeaderLen, want: false},
		{name: "empty", prefix: nil, minLen: 1, want: false},
		{name: "invalid content type", prefix: []byte{0x18, RecordVersionMajor, 0x03}, minLen: 1, want: false},
		{name: "invalid major version", prefix: []byte{RecordContentHandshake, 0x02, 0x03}, minLen: 1, want: false},
		{name: "invalid minor version", prefix: []byte{RecordContentHandshake, RecordVersionMajor, 0x05}, minLen: 1, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := LooksLikeRecord(tt.prefix, tt.minLen); got != tt.want {
				t.Fatalf("LooksLikeRecord(%x, %d) = %v, want %v", tt.prefix, tt.minLen, got, tt.want)
			}
		})
	}
}
