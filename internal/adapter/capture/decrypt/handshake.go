package decrypt

import (
	"crypto/tls"
	"encoding/binary"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// tlsHandshakeClientHello 是 ClientHello 消息类型。
	tlsHandshakeClientHello = 1
	// tlsHandshakeServerHello 是 ServerHello 消息类型。
	tlsHandshakeServerHello = 2
	// tlsHandshakeFinished 是 Finished 消息类型。
	tlsHandshakeFinished = 20
	// tlsHandshakeKeyUpdate 是 TLS1.3 KeyUpdate 消息类型。
	tlsHandshakeKeyUpdate = 24

	// tlsExtensionSupportedVersions 是 supported_versions 扩展类型。
	tlsExtensionSupportedVersions = 43
	// tlsExtensionEarlyData 是 early_data 扩展类型。
	tlsExtensionEarlyData = 42
	// tlsExtensionEncryptThenMAC 是 encrypt_then_mac 扩展类型（RFC 7366）。
	tlsExtensionEncryptThenMAC = 22

	// tlsVersion10 是 TLS1.0 的线协议版本。
	tlsVersion10 = tls.VersionTLS10
	// tlsVersion11 是 TLS1.1 的线协议版本。
	tlsVersion11 = tls.VersionTLS11
	// tlsVersion12 是 TLS1.2 的线协议版本。
	tlsVersion12 = tls.VersionTLS12
	// tlsVersion13 是 TLS1.3 的线协议版本。
	tlsVersion13 = tls.VersionTLS13

	// tlsHandshakeHeaderBytes 是 handshake 消息头的固定长度。
	tlsHandshakeHeaderBytes = 4
	// tlsRandomLength 是 ClientHello/ServerHello random 的固定长度。
	tlsRandomLength = 32
	// tlsSessionIDMaxLength 是兼容模式 session_id 的协议最大长度。
	tlsSessionIDMaxLength = 32
)

// tlsHandshakeInfo 是 ClientHello/ServerHello 中用于派生密钥的协商信息。
type tlsHandshakeInfo struct {
	// clientRandom 是 ClientHello 中的 32 字节随机数。
	clientRandom [32]byte
	// serverRandom 是 ServerHello 中的 32 字节随机数。
	serverRandom [32]byte
	// suiteID 是 ServerHello 选中的密码套件编号。
	suiteID uint16
	// version 是协商版本，TLS1.2 为 0x0303，TLS1.3 为 0x0304。
	version uint16
	// earlyData 表示 ClientHello 携带 early_data 扩展，即客户端尝试 0-RTT。
	earlyData bool
	// encryptThenMAC 表示双方协商了 TLS1.2 CBC 的 encrypt-then-MAC（RFC 7366）。
	encryptThenMAC bool
}

// handshakeMessageAssembler 跨 TLS 记录解析 handshake 消息边界。
// Hello 仅在探测阶段保留正文，Finished 只保留校验长度所需的少量字节；
// Certificate、NewSessionTicket 等无关消息正文直接跳过，避免缓存整条证书链。
type handshakeMessageAssembler struct {
	// captureHello 表示是否保留 ClientHello/ServerHello 正文供探测解析。
	captureHello bool

	// header 保存当前消息尚未收齐的四字节头。
	header [tlsHandshakeHeaderBytes]byte
	// headerLen 是 header 中已写入的字节数。
	headerLen int
	// inMessage 表示消息头已解析，正在接收消息体。
	inMessage bool
	// msgType 是当前 handshake 消息类型。
	msgType uint8
	// bodyLen 是当前消息体的声明长度。
	bodyLen int
	// bodyRemaining 是尚未消费的消息体字节数。
	bodyRemaining int
	// body 保存需要回调的消息正文；跳过的消息为 nil。
	body []byte
	// captureBody 表示当前消息正文是否追加到 body。
	captureBody bool
}

// push 追加一段 handshake 明文，并对每条完整消息调用 handle。
// 被跳过的无关消息以 nil body 回调；handle 返回错误时立即停止并原样返回。
func (a *handshakeMessageAssembler) push(data []byte, handle func(msgType uint8, body []byte) error) error {
	if a == nil || handle == nil {
		return errors.New("tlsdecrypt: nil handshake assembler or callback")
	}

	for {
		if !a.inMessage {
			if len(data) == 0 {
				return nil
			}
			copied := copy(a.header[a.headerLen:], data)
			a.headerLen += copied
			data = data[copied:]
			if a.headerLen < tlsHandshakeHeaderBytes {
				return nil
			}

			a.msgType = a.header[0]
			a.bodyLen = int(a.header[1])<<16 | int(a.header[2])<<8 | int(a.header[3])
			a.bodyRemaining = a.bodyLen
			a.inMessage = true
			a.captureBody = a.shouldCaptureBody()
			if a.captureBody {
				// Hello 声明长度来自网络，预分配容量设上限，避免畸形头直接申请大内存。
				a.body = make([]byte, 0, min(a.bodyLen, 16*1024))
			}
		}

		if a.bodyRemaining > 0 {
			if len(data) == 0 {
				return nil
			}
			take := min(a.bodyRemaining, len(data))
			if a.captureBody {
				a.body = append(a.body, data[:take]...)
			}
			a.bodyRemaining -= take
			data = data[take:]
			if a.bodyRemaining > 0 {
				return nil
			}
		}

		msgType := a.msgType
		body := a.body
		if err := handle(msgType, body); err != nil {
			return err
		}
		a.resetMessage()
	}
}

// shouldCaptureBody 根据消息类型和用途决定是否保留正文。
func (a *handshakeMessageAssembler) shouldCaptureBody() bool {
	switch a.msgType {
	case tlsHandshakeClientHello, tlsHandshakeServerHello:
		return a.captureHello
	case tlsHandshakeFinished:
		// Finished verify_data 在受支持套件下不超过 48 字节；异常大消息不保留。
		return a.bodyLen <= 64
	case tlsHandshakeKeyUpdate:
		// KeyUpdate 体只有一字节 update_requested，保留以便校验长度。
		return a.bodyLen <= 1
	default:
		return false
	}
}

// resetMessage 在一条消息完整交付后清理消息级状态。
func (a *handshakeMessageAssembler) resetMessage() {
	a.header = [tlsHandshakeHeaderBytes]byte{}
	a.headerLen = 0
	a.inMessage = false
	a.msgType = 0
	a.bodyLen = 0
	a.bodyRemaining = 0
	a.body = nil
	a.captureBody = false
}

// empty 报告当前是否还有未组成完整消息的 handshake 字节。
func (a *handshakeMessageAssembler) empty() bool {
	return a == nil || (!a.inMessage && a.headerLen == 0 && a.bodyRemaining == 0)
}

// probeClientHello 保存已解析的 ClientHello 探测结果。
type probeClientHello struct {
	// random 是客户端随机数。
	random [32]byte
	// offeredSuites 是 ClientHello 提供的套件集合，用于校验 ServerHello 选择。
	offeredSuites map[uint16]struct{}
	// offersSupportedVersion 表示 supported_versions 中包含本包可处理的版本。
	offersSupportedVersion bool
	// earlyData 表示 ClientHello 携带 early_data 扩展，即客户端尝试 0-RTT。
	earlyData bool
	// offersEncryptThenMAC 表示 ClientHello 提供 encrypt_then_mac 扩展。
	offersEncryptThenMAC bool
}

// probeServerHello 保存已解析的 ServerHello 探测结果。
type probeServerHello struct {
	// random 是服务端随机数。
	random [32]byte
	// suiteID 是选中的密码套件。
	suiteID uint16
	// version 是根据 supported_versions 或 legacy_version 确定的协商版本。
	version uint16
	// encryptThenMAC 表示 ServerHello 回发 encrypt_then_mac 扩展，即协商启用 EtM。
	encryptThenMAC bool
}

// probeTLSHandshake 从双向原始有序 TLS 字节流前缀探测 ClientHello 和 ServerHello。
//
// 数据不足以取得完整 Hello 时返回包装后的 errNeedMore；首条消息不是 Hello、版本或
// 套件不受支持时返回 errUnsupported；记录或 Hello 明显畸形时返回 errBroken。
// 调用方可以在 keylog 热加载后用同一份前缀重试。
func probeTLSHandshake(clientStream, serverStream []byte) (*tlsHandshakeInfo, error) {
	clientHello, err := probeClientHelloRecord(clientStream)
	if err != nil {
		return nil, err
	}
	serverHello, err := probeServerHelloRecord(serverStream)
	if err != nil {
		return nil, err
	}
	if _, ok := clientHello.offeredSuites[serverHello.suiteID]; !ok {
		return nil, errors.Wrapf(errBroken, "selected cipher suite 0x%04x was not offered", serverHello.suiteID)
	}

	suite, ok := LookupCipherSuite(serverHello.suiteID)
	if !ok || !suiteMatchesVersion(suite, serverHello.version) {
		return nil, errors.Wrapf(errUnsupported, "cipher suite 0x%04x for TLS version 0x%04x", serverHello.suiteID, serverHello.version)
	}
	if serverHello.version < tlsVersion10 || serverHello.version > tlsVersion13 {
		return nil, errors.Wrapf(errUnsupported, "negotiated TLS version 0x%04x", serverHello.version)
	}

	return &tlsHandshakeInfo{
		clientRandom:   clientHello.random,
		serverRandom:   serverHello.random,
		suiteID:        serverHello.suiteID,
		version:        serverHello.version,
		earlyData:      clientHello.earlyData,
		encryptThenMAC: clientHello.offersEncryptThenMAC && serverHello.encryptThenMAC,
	}, nil
}

// suiteMatchesVersion 判断套件是否可用于协商版本。
// TLS1.2/TLS1.3 要求套件登记版本完全一致；TLS1.0/1.1 复用 TLS1.2 登记表中的 CBC 套件。
func suiteMatchesVersion(suite *CipherSuite, version uint16) bool {
	if suite == nil {
		return false
	}
	if version >= tlsVersion12 {
		return suite.Version == version
	}
	return suite.Version == tlsVersion12 && suite.Mode == RecordModeCBC
}

// probeClientHelloRecord 从客户端原始字节中读取并解析第一条 ClientHello。
func probeClientHelloRecord(stream []byte) (*probeClientHello, error) {
	if err := precheckProbeRecord(stream); err != nil {
		return nil, err
	}

	var (
		framer    = newRecordFramer(0)
		assembler = handshakeMessageAssembler{captureHello: true}
		result    *probeClientHello
	)
	err := framer.push(stream, time.Time{}, func(rec tlsRecord) error {
		if rec.contentType != tlsRecordContentHandshake {
			return errors.Wrapf(errUnsupported, "first client TLS record type 0x%02x is not handshake", rec.contentType)
		}
		return assembler.push(rec.payload, func(msgType uint8, body []byte) error {
			if msgType != tlsHandshakeClientHello {
				return errors.Wrapf(errUnsupported, "first client handshake type %d is not ClientHello", msgType)
			}
			hello, err := parseClientHello(body)
			if err != nil {
				return err
			}
			result = hello
			return errProbeStop
		})
	})
	if errors.Is(err, errProbeStop) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, errNeedMore
}

// probeServerHelloRecord 从服务端原始字节中读取并解析第一条 ServerHello。
func probeServerHelloRecord(stream []byte) (*probeServerHello, error) {
	if err := precheckProbeRecord(stream); err != nil {
		return nil, err
	}

	var (
		framer    = newRecordFramer(0)
		assembler = handshakeMessageAssembler{captureHello: true}
		result    *probeServerHello
	)
	err := framer.push(stream, time.Time{}, func(rec tlsRecord) error {
		if rec.contentType != tlsRecordContentHandshake {
			return errors.Wrapf(errUnsupported, "first server TLS record type 0x%02x is not handshake", rec.contentType)
		}
		return assembler.push(rec.payload, func(msgType uint8, body []byte) error {
			if msgType != tlsHandshakeServerHello {
				return errors.Wrapf(errUnsupported, "first server handshake type %d is not ServerHello", msgType)
			}
			hello, err := parseServerHello(body)
			if err != nil {
				return err
			}
			result = hello
			return errProbeStop
		})
	})
	if errors.Is(err, errProbeStop) {
		return result, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, errNeedMore
}

// precheckProbeRecord 在分帧前区分明显的非 TLS 输入与 TLS 记录。
// 只有已经到达的头部字节参与判断，头部尚未收齐且没有非法特征时返回 nil。
func precheckProbeRecord(stream []byte) error {
	if len(stream) == 0 {
		return nil
	}
	if stream[0] < tlsRecordContentChangeCipherSpec || stream[0] > tlsRecordContentApplicationData {
		return errors.Wrapf(errUnsupported, "not a TLS record content type 0x%02x", stream[0])
	}
	if len(stream) >= 2 && stream[1] != 0x03 {
		return errors.Wrapf(errUnsupported, "not a TLS record version major 0x%02x", stream[1])
	}
	if len(stream) >= 3 && stream[2] > 0x04 {
		return errors.Wrapf(errUnsupported, "unsupported TLS record version 0x%02x%02x", stream[1], stream[2])
	}
	return nil
}

// parseClientHello 解析 ClientHello 体中的 random、套件与必要扩展。
func parseClientHello(body []byte) (*probeClientHello, error) {
	r := newHandshakeBodyReader(body)
	legacyVersion, ok := r.uint16()
	if !ok {
		return nil, brokenHello("truncated ClientHello version")
	}
	random, ok := r.bytes(tlsRandomLength)
	if !ok {
		return nil, brokenHello("truncated ClientHello random")
	}
	sessionIDLen, ok := r.uint8()
	if !ok || sessionIDLen > tlsSessionIDMaxLength || !r.skip(int(sessionIDLen)) {
		return nil, brokenHello("invalid ClientHello session ID")
	}

	suitesLen, ok := r.uint16()
	if !ok || suitesLen == 0 || suitesLen%2 != 0 {
		return nil, brokenHello("invalid ClientHello cipher suites length")
	}
	suitesBytes, ok := r.bytes(int(suitesLen))
	if !ok {
		return nil, brokenHello("truncated ClientHello cipher suites")
	}
	offered := make(map[uint16]struct{}, suitesLen/2)
	for i := 0; i < len(suitesBytes); i += 2 {
		offered[binary.BigEndian.Uint16(suitesBytes[i:i+2])] = struct{}{}
	}

	compressionLen, ok := r.uint8()
	if !ok || compressionLen == 0 || !r.skip(int(compressionLen)) {
		return nil, brokenHello("invalid ClientHello compression methods")
	}

	hello := &probeClientHello{offeredSuites: offered}
	copy(hello.random[:], random)
	if err := parseHelloExtensions(r.remaining(), func(extType uint16, data []byte) error {
		switch extType {
		case tlsExtensionEarlyData:
			// ClientHello 的 early_data 扩展必须为空；出现即表示客户端可能发送 0-RTT。
			if len(data) != 0 {
				return brokenHello("invalid early_data extension")
			}
			hello.earlyData = true
		case tlsExtensionEncryptThenMAC:
			// encrypt_then_mac 扩展没有内容，出现即表示客户端支持 EtM。
			if len(data) != 0 {
				return brokenHello("invalid encrypt_then_mac extension")
			}
			hello.offersEncryptThenMAC = true
		case tlsExtensionSupportedVersions:
			if len(data) < 1 || int(data[0]) != len(data)-1 || data[0]%2 != 0 {
				return brokenHello("invalid ClientHello supported_versions extension")
			}
			for i := 1; i+1 < len(data); i += 2 {
				version := binary.BigEndian.Uint16(data[i : i+2])
				if version == tlsVersion12 || version == tlsVersion13 {
					hello.offersSupportedVersion = true
				}
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// 0-RTT 是否真正可用由后续 ServerHello 与 keylog 决定，这里只记录客户端意图。
	if hello.offersSupportedVersion {
		return hello, nil
	}

	// 没有 supported_versions 时只能依据 legacy_version 判断。TLS1.3 ClientHello
	// 通常携带该扩展；若只提供高于本包的新版本，也交给后续 ServerHello 判定。
	if legacyVersion < tlsVersion10 {
		return nil, errors.Wrapf(errUnsupported, "TLS version 0x%04x is not supported", legacyVersion)
	}
	return hello, nil
}

// parseServerHello 解析 ServerHello，并依据 supported_versions 确定协商版本。
func parseServerHello(body []byte) (*probeServerHello, error) {
	r := newHandshakeBodyReader(body)
	legacyVersion, ok := r.uint16()
	if !ok {
		return nil, brokenHello("truncated ServerHello version")
	}
	random, ok := r.bytes(tlsRandomLength)
	if !ok {
		return nil, brokenHello("truncated ServerHello random")
	}
	sessionIDLen, ok := r.uint8()
	if !ok || sessionIDLen > tlsSessionIDMaxLength || !r.skip(int(sessionIDLen)) {
		return nil, brokenHello("invalid ServerHello session ID")
	}
	suiteID, ok := r.uint16()
	if !ok {
		return nil, brokenHello("truncated ServerHello cipher suite")
	}
	compressionMethod, ok := r.uint8()
	if !ok || compressionMethod != 0 {
		return nil, brokenHello("invalid ServerHello compression method")
	}

	selectedVersion := legacyVersion
	supportedVersionsSeen := false
	encryptThenMAC := false
	if err := parseHelloExtensions(r.remaining(), func(extType uint16, data []byte) error {
		switch extType {
		case tlsExtensionSupportedVersions:
			if supportedVersionsSeen || len(data) != 2 {
				return brokenHello("invalid ServerHello supported_versions extension")
			}
			supportedVersionsSeen = true
			selectedVersion = binary.BigEndian.Uint16(data)
		case tlsExtensionEncryptThenMAC:
			if len(data) != 0 {
				return brokenHello("invalid encrypt_then_mac extension")
			}
			encryptThenMAC = true
		}
		return nil
	}); err != nil {
		return nil, err
	}

	hello := &probeServerHello{suiteID: suiteID, version: selectedVersion, encryptThenMAC: encryptThenMAC}
	copy(hello.random[:], random)
	if selectedVersion < tlsVersion10 || selectedVersion > tlsVersion13 {
		return nil, errors.Wrapf(errUnsupported, "TLS version 0x%04x is not supported", selectedVersion)
	}
	if suite, ok := LookupCipherSuite(suiteID); !ok || !suiteMatchesVersion(suite, selectedVersion) {
		return nil, errors.Wrapf(errUnsupported, "cipher suite 0x%04x for TLS version 0x%04x", suiteID, selectedVersion)
	}
	return hello, nil
}

// parseHelloExtensions 解析 Hello 体末尾的扩展块，忽略与解密无关的扩展。
func parseHelloExtensions(data []byte, handle func(extType uint16, data []byte) error) error {
	if len(data) == 0 {
		return nil
	}
	r := newHandshakeBodyReader(data)
	totalLen, ok := r.uint16()
	if !ok || int(totalLen) != r.remainingLen() {
		return brokenHello("invalid Hello extensions length")
	}
	for r.remainingLen() > 0 {
		extType, ok := r.uint16()
		if !ok {
			return brokenHello("truncated extension type")
		}
		extLen, ok := r.uint16()
		if !ok {
			return brokenHello("truncated extension length")
		}
		extData, ok := r.bytes(int(extLen))
		if !ok {
			return brokenHello("truncated extension data")
		}
		if err := handle(extType, extData); err != nil {
			return err
		}
	}
	return nil
}

// handshakeBodyReader 是带边界检查的 handshake 消息体读取器。
type handshakeBodyReader struct {
	// data 是尚未读取的消息体字节。
	data []byte
}

// newHandshakeBodyReader 创建消息体读取器。
func newHandshakeBodyReader(data []byte) *handshakeBodyReader {
	return &handshakeBodyReader{data: data}
}

// uint8 读取一个无符号字节。
func (r *handshakeBodyReader) uint8() (uint8, bool) {
	if len(r.data) < 1 {
		return 0, false
	}
	value := r.data[0]
	r.data = r.data[1:]
	return value, true
}

// uint16 读取网络字节序的两字节整数。
func (r *handshakeBodyReader) uint16() (uint16, bool) {
	if len(r.data) < 2 {
		return 0, false
	}
	value := binary.BigEndian.Uint16(r.data[:2])
	r.data = r.data[2:]
	return value, true
}

// bytes 读取 length 个字节。
func (r *handshakeBodyReader) bytes(length int) ([]byte, bool) {
	if length < 0 || len(r.data) < length {
		return nil, false
	}
	value := r.data[:length]
	r.data = r.data[length:]
	return value, true
}

// skip 跳过 length 个字节。
func (r *handshakeBodyReader) skip(length int) bool {
	_, ok := r.bytes(length)
	return ok
}

// remaining 返回剩余字节切片。
func (r *handshakeBodyReader) remaining() []byte {
	return r.data
}

// remainingLen 返回剩余字节数。
func (r *handshakeBodyReader) remainingLen() int {
	return len(r.data)
}

// brokenHello 构造不包含握手指纹或密钥内容的协议畸形错误。
func brokenHello(reason string) error {
	return errors.Wrapf(errBroken, "%s", reason)
}
