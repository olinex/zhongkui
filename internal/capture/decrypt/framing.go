package decrypt

import (
	"encoding/binary"
	"time"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	pkgtls "zhongkuisec.com/zhongkui/internal/pkg/tls"
)

const (
	// tlsRecordHeaderBytes 是 TLS 记录头的固定长度。
	tlsRecordHeaderBytes = pkgtls.RecordHeaderLen
	// maxTLSRecordPayload 是 TLS 记录体的协议上限，不含 5 字节记录头。
	maxTLSRecordPayload = pkgtls.MaxRecordPayloadLen

	// tlsRecordContentChangeCipherSpec 是 ChangeCipherSpec 记录类型。
	tlsRecordContentChangeCipherSpec = pkgtls.RecordContentChangeCipherSpec
	// tlsRecordContentAlert 是 Alert 记录类型。
	tlsRecordContentAlert = pkgtls.RecordContentAlert
	// tlsRecordContentHandshake 是 Handshake 记录类型。
	tlsRecordContentHandshake = pkgtls.RecordContentHandshake
	// tlsRecordContentApplicationData 是 ApplicationData 记录类型。
	tlsRecordContentApplicationData = pkgtls.RecordContentApplicationData
)

// tlsRecord 是一个已完整接收的 TLS 记录。
type tlsRecord struct {
	// contentType 是记录头中的内容类型，取值为 0x14..0x17。
	contentType uint8
	// version 是记录头中的两字节版本号，按网络字节序解释。
	version uint16
	// payload 是记录体，包含密文、IV、认证标签等，不包含 5 字节记录头。
	payload []byte
	// timestamp 是提供该记录最后一个字节的 TCP 包捕获时间；零长度记录取记录头末字节时间。
	timestamp time.Time
}

// recordFramer 把有序 TCP 字节流切分为完整 TLS 记录。
//
// 实例只由抓包协程访问，不加锁。零值可直接使用，此时采用协议允许的最大记录体长度。
type recordFramer struct {
	// maxRecordBytes 是调用方要求的记录体上限；0 表示使用 18432，大于协议上限时按协议上限处理。
	maxRecordBytes int

	// header 保存尚未收齐或刚收齐的 5 字节记录头。
	header [tlsRecordHeaderBytes]byte
	// headerLen 是 header 中已写入的字节数。
	headerLen int
	// headerTimestamp 是提供记录头第 5 个字节的 chunk 时间，供零长度记录使用。
	headerTimestamp time.Time

	// recordLen 是当前记录头声明的记录体长度。
	recordLen int
	// payload 保存跨 chunk 的记录体；记录完整并回调后立即清空。
	payload []byte
}

// newRecordFramer 创建 TLS 记录分帧器。
//
// maxRecordBytes 为记录体上限；小于等于 0 时使用 18432，大于 18432 时截断为 18432。
// 超过实际上限的记录返回 errBroken，调用方应将该方向标记为失败。
func newRecordFramer(maxRecordBytes int) *recordFramer {
	if maxRecordBytes <= 0 || maxRecordBytes > maxTLSRecordPayload {
		maxRecordBytes = maxTLSRecordPayload
	}
	return &recordFramer{maxRecordBytes: maxRecordBytes}
}

// pendingBytes 返回尚未组成完整记录的记录头与记录体字节数。
// 已完整交付给回调的记录不计入其中。
func (f *recordFramer) pendingBytes() int64 {
	if f == nil {
		return 0
	}
	return int64(f.headerLen + len(f.payload))
}

// push 追加一段有序 TCP 字节，并对每个刚完整的记录调用 onRecord。
//
// chunk 可以包含任意数量的记录，也可以只包含记录头或记录体的一部分；不足一条时
// 保留到后续 push，不返回 errNeedMore。记录头非法、版本不受支持或记录体超过上限时
// 返回 errBroken，错误发生后不应继续使用该实例。
//
// rec.payload 只在 onRecord 回调期间有效：它可能直接引用本次 chunk，也可能引用
// framer 的内部暂存区。回调若需异步保存，必须自行深拷贝。rec.timestamp 取实际提供
// 记录最后一个字节的 chunk 时间；同一 chunk 内完成的多条记录共享该时间。
func (f *recordFramer) push(chunk []byte, ts time.Time, onRecord func(rec tlsRecord) error) error {
	if f == nil {
		return errors.New("decrypt: nil TLS record framer")
	}
	if len(chunk) > 0 && onRecord == nil {
		return errors.New("decrypt: nil TLS record callback")
	}

	for pos := 0; pos < len(chunk); {
		if f.headerLen < tlsRecordHeaderBytes {
			copied := copy(f.header[f.headerLen:], chunk[pos:])
			f.headerLen += copied
			pos += copied
			if copied > 0 {
				// 只要本次复制包含头末字节，当前 chunk 就是头末字节的实际来源。
				f.headerTimestamp = ts
			}
			if f.headerLen < tlsRecordHeaderBytes {
				return nil
			}
			if err := f.validateHeader(); err != nil {
				return err
			}
			f.recordLen = int(binary.BigEndian.Uint16(f.header[3:5]))
			if f.recordLen == 0 {
				rec := tlsRecord{
					contentType: f.header[0],
					version:     binary.BigEndian.Uint16(f.header[1:3]),
					timestamp:   f.headerTimestamp,
				}
				if err := onRecord(rec); err != nil {
					return err
				}
				f.finishRecord()
				continue
			}
		}

		remaining := f.recordLen - len(f.payload)
		if remaining <= 0 {
			return errors.New("decrypt: inconsistent TLS record buffering state")
		}
		available := len(chunk) - pos
		take := min(remaining, available)
		if take > 0 {
			if len(f.payload) == 0 && take == remaining {
				// 记录体完整位于当前 chunk，直接回调，避免复制整块密文。
				f.payload = chunk[pos : pos+take]
			} else {
				f.payload = append(f.payload, chunk[pos:pos+take]...)
			}
			pos += take
		}
		if take < remaining {
			// 当前 chunk 已耗尽而记录体仍不完整；已复制的字节等待下一次 push。
			return nil
		}

		rec := tlsRecord{
			contentType: f.header[0],
			version:     binary.BigEndian.Uint16(f.header[1:3]),
			payload:     f.payload,
			timestamp:   ts,
		}
		if err := onRecord(rec); err != nil {
			return err
		}
		f.finishRecord()
	}

	return nil
}

// validateHeader 校验已收齐的 5 字节记录头。
func (f *recordFramer) validateHeader() error {
	contentType := f.header[0]
	if contentType < tlsRecordContentChangeCipherSpec || contentType > tlsRecordContentApplicationData {
		return errors.Wrapf(errBroken, "invalid TLS content type 0x%02x", contentType)
	}
	if f.header[1] != pkgtls.RecordVersionMajor || f.header[2] > pkgtls.RecordVersionMaxMinor {
		return errors.Wrapf(errBroken, "unsupported TLS record version 0x%02x%02x", f.header[1], f.header[2])
	}

	length := int(binary.BigEndian.Uint16(f.header[3:5]))
	limit := f.maxRecordBytes
	if limit <= 0 || limit > maxTLSRecordPayload {
		limit = maxTLSRecordPayload
	}
	if length > limit {
		return errors.Wrapf(errBroken, "TLS record payload length %d exceeds limit %d", length, limit)
	}
	return nil
}

// finishRecord 在回调成功后清空当前记录状态，保留 maxRecordBytes。
func (f *recordFramer) finishRecord() {
	f.header = [tlsRecordHeaderBytes]byte{}
	f.headerLen = 0
	f.headerTimestamp = time.Time{}
	f.recordLen = 0
	f.payload = nil
}
