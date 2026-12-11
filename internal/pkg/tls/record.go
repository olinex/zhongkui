// Package tls 提供采集侧与协议识别共享的 TLS 记录层常量与头部判定。
package tls

const (
	// RecordHeaderLen 是 TLS 记录头固定长度：ContentType(1) + Version(2) + Length(2)。
	RecordHeaderLen = 5
	// RecordVersionMajor 是 TLS 记录头协议版本主版本号，TLS 恒为 0x03。
	RecordVersionMajor = 0x03
	// RecordVersionMaxMinor 是 TLS 记录头协议版本次版本号上限（0x04 对应 TLS1.3）。
	RecordVersionMaxMinor = 0x04
	// MaxRecordPayloadLen 是 TLS 记录体的协议上限，不含 5 字节记录头。
	MaxRecordPayloadLen = 18432

	// RecordContentChangeCipherSpec 是 ChangeCipherSpec 记录类型。
	RecordContentChangeCipherSpec = 0x14
	// RecordContentAlert 是 Alert 记录类型。
	RecordContentAlert = 0x15
	// RecordContentHandshake 是 Handshake 记录类型。
	RecordContentHandshake = 0x16
	// RecordContentApplicationData 是 ApplicationData 记录类型。
	RecordContentApplicationData = 0x17
)

// LooksLikeRecord 判断 prefix 是否以 TLS 记录头开头。
// minLen 指定至少需要多少字节才能判定：1 允许只校验已看到的前缀（用于截断包），
// RecordHeaderLen 要求完整 5 字节记录头。
func LooksLikeRecord(prefix []byte, minLen int) bool {
	if minLen < 1 {
		minLen = 1
	}
	if len(prefix) < minLen {
		return false
	}
	if prefix[0] < RecordContentChangeCipherSpec || prefix[0] > RecordContentApplicationData {
		return false
	}
	if len(prefix) >= 2 && prefix[1] != RecordVersionMajor {
		return false
	}
	if len(prefix) >= 3 && prefix[2] > RecordVersionMaxMinor {
		return false
	}
	return true
}
