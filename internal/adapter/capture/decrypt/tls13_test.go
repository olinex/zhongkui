package decrypt

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestTLS13RealSessionDecryptHTTP 使用默认 TLS1.3 套件完成真实 HTTP 会话解密。
func TestTLS13RealSessionDecryptHTTP(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{version: tls.VersionTLS13})
	if result.negotiated.Version != tls.VersionTLS13 {
		t.Fatalf("negotiated version = 0x%04x, want TLS1.3", result.negotiated.Version)
	}
	switch result.negotiated.CipherSuite {
	case tls.TLS_AES_128_GCM_SHA256, tls.TLS_AES_256_GCM_SHA384:
	default:
		t.Fatalf("default test selected non-AES suite 0x%04x", result.negotiated.CipherSuite)
	}
	assertTLS13SessionPlaintext(t, result)
}

// TestTLS13ChaCha20RealSession 在关闭 AES-GCM 硬件偏好的子进程中覆盖 ChaCha20。
// crypto/tls 的 TLS1.3 套件不受 CipherSuites 控制，关闭该偏好后客户端和服务端都会
// 优先选择 ChaCha20-Poly1305；子进程只运行当前用例，不访问外部网络。
func TestTLS13ChaCha20RealSession(t *testing.T) {
	const childEnv = "ZK_DECRYPT_TEST_TLS13_CHACHA_CHILD"
	if os.Getenv(childEnv) == "1" {
		result := runRealTLSSession(t, tlsSessionOptions{version: tls.VersionTLS13})
		if result.negotiated.CipherSuite != tls.TLS_CHACHA20_POLY1305_SHA256 {
			t.Fatalf("negotiated suite = 0x%04x, want ChaCha20-Poly1305", result.negotiated.CipherSuite)
		}
		assertTLS13SessionPlaintext(t, result)
		return
	}

	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test executable: %v", err)
	}
	command := exec.Command(executable, "-test.run=^TestTLS13ChaCha20RealSession$", "-test.count=1")
	env := make([]string, 0, len(os.Environ())+2)
	for _, entry := range os.Environ() {
		if strings.HasPrefix(entry, "GODEBUG=") {
			continue
		}
		env = append(env, entry)
	}
	env = append(env, childEnv+"=1", "GODEBUG=cpu.aes=off")
	command.Env = env
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("ChaCha20 child test failed: %v\n%s", err, output)
	}
}

// assertTLS13SessionPlaintext 解析真实 keylog、探测 Hello 并校验双向完整 HTTP 明文。
func assertTLS13SessionPlaintext(t *testing.T, result *tlsSessionResult) {
	t.Helper()
	keys, err := ParseKeyLog(bytes.NewReader(result.keyLog))
	if err != nil {
		t.Fatalf("parse real keylog: %v", err)
	}
	info, err := probeTLSHandshake(result.clientStream, result.serverStream)
	if err != nil {
		t.Fatalf("probe handshake: %v", err)
	}
	if info.version != tls.VersionTLS13 || info.suiteID != result.negotiated.CipherSuite {
		t.Fatalf("probe version/suite = 0x%04x/0x%04x, want TLS1.3/0x%04x",
			info.version, info.suiteID, result.negotiated.CipherSuite)
	}
	decoder, err := newTLSDecoder(info, keys)
	if err != nil {
		t.Fatalf("new decoder: %v", err)
	}
	clientPlain, err := decodeDirectionRecords(decoder, true, result.clientStream)
	if err != nil {
		t.Fatalf("decode client stream: %v", err)
	}
	serverPlain, err := decodeDirectionRecords(decoder, false, result.serverStream)
	if err != nil {
		t.Fatalf("decode server stream: %v", err)
	}
	if want := joinStrings(result.requests); !bytes.Equal(clientPlain, []byte(want)) {
		t.Fatalf("client plaintext mismatch: got %d bytes want %d\n got prefix %q\nwant prefix %q",
			len(clientPlain), len(want), prefixBytes(clientPlain), prefixBytes([]byte(want)))
	}
	if want := joinStrings(result.responses); !bytes.Equal(serverPlain, []byte(want)) {
		t.Fatalf("server plaintext mismatch: got %d bytes want %d\n got prefix %q\nwant prefix %q",
			len(serverPlain), len(want), prefixBytes(serverPlain), prefixBytes([]byte(want)))
	}
}

// TestTLS13MissingApplicationSecretsWait 确认四个 TLS1.3 secret 必须齐备才能创建解码器。
func TestTLS13MissingApplicationSecretsWait(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{version: tls.VersionTLS13})
	keys, err := ParseKeyLog(bytes.NewReader(result.keyLog))
	if err != nil {
		t.Fatal(err)
	}
	info, err := probeTLSHandshake(result.clientStream, result.serverStream)
	if err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{labelClientTrafficSecret0, labelServerTrafficSecret0} {
		t.Run(label, func(t *testing.T) {
			without := cloneKeyLogWithoutLabel(keys, label)
			if _, err := newTLSDecoder(info, without); !errors.Is(err, errNeedMore) {
				t.Fatalf("new decoder without %s error = %v, want errNeedMore", label, err)
			}
		})
	}
}

// TestTLS13AES256GCMSHA384RecordVector 单独覆盖 0x1302。固定 48 字节 traffic
// secret 经 HKDF 派生 AES-256 key/IV，app 记录向量由 RFC 8446 nonce/AAD 规则构造，
// 密文常量由独立的 Node.js crypto/OpenSSL 实现生成后固化。测试不访问网络，也不在
// 运行时依赖 OpenSSL；Finished 使用相同 SHA384 哈希长度并真实触发 handshake→app 切换。
func TestTLS13AES256GCMSHA384RecordVector(t *testing.T) {
	suite, ok := LookupCipherSuite(0x1302)
	if !ok {
		t.Fatal("TLS_AES_256_GCM_SHA384 is not registered")
	}
	secret := bytes.Repeat([]byte{0x53}, 48)
	keys, err := deriveTrafficKeys(suite, secret)
	if err != nil {
		t.Fatalf("derive SHA384 traffic keys: %v", err)
	}
	wantKey := kdfTestDecodeHex(t, "6e17727d5305834655d4159784aab0c7f628a137dd5a850a3804891dfcdd5590")
	wantIV := kdfTestDecodeHex(t, "3f336e6a551361f5f814c74c")
	if !bytes.Equal(keys.Key, wantKey) || !bytes.Equal(keys.IV, wantIV) {
		t.Fatalf("SHA384 traffic key mismatch\nkey: %x\niv:  %x", keys.Key, keys.IV)
	}
	aead, err := newTLS13AEAD(suite, keys)
	if err != nil {
		t.Fatalf("new AES-256-GCM AEAD: %v", err)
	}
	direction := &tls13Direction{
		suite:         suite,
		handshakeKeys: keys,
		appKeys:       keys,
		handshakeAEAD: aead,
		appAEAD:       aead,
		epoch:         tls13EpochHandshake,
	}

	// Finished verify_data 在 SHA384 套件中为 48 字节；消息本身不校验 verify_data，
	// 但必须经过真实 AEAD 解密、handshake 重组和长度检查后才能切换到 app epoch。
	finished := []byte{tlsHandshakeFinished, 0, 0, 48}
	finished = append(finished, bytes.Repeat([]byte{0x5a}, 48)...)
	finishedRecord := buildTLS13TestRecordWithAEAD(t, direction, finished, tlsRecordContentHandshake, 0)
	if plain, err := direction.decryptRecord(finishedRecord); err != nil || plain != nil {
		t.Fatalf("Finished record = %q, %v; want nil, nil", plain, err)
	}
	if direction.epoch != tls13EpochApplication || direction.sequence != 0 {
		t.Fatalf("after Finished epoch/sequence = %d/%d, want application/0", direction.epoch, direction.sequence)
	}

	wantRecord := kdfTestDecodeHex(t, "1703030028718a18e785a645315471ad0715c293839fc648b18189c64ce38047f6babfd22795ccd1879c8df338")
	appRecord := buildTLS13TestRecordWithAEAD(t, direction, []byte("tls13-aes256-gcm-sha384"), tlsRecordContentApplicationData, 0)
	encoded := buildFramingTestRecord(tlsRecordContentApplicationData, tls.VersionTLS12, appRecord.payload)
	if !bytes.Equal(encoded, wantRecord) {
		t.Fatalf("fixed TLS1.3 SHA384 record mismatch\n got: %x\nwant: %x", encoded, wantRecord)
	}
	plain, err := direction.decryptRecord(appRecord)
	if err != nil {
		t.Fatalf("decrypt AES256-GCM-SHA384 app record: %v", err)
	}
	if want := []byte("tls13-aes256-gcm-sha384"); !bytes.Equal(plain, want) {
		t.Fatalf("application plaintext = %q, want %q", plain, want)
	}

	tampered := buildTLS13TestRecordWithAEAD(t, direction, []byte("tls13-aes256-gcm-sha384"), tlsRecordContentApplicationData, 1)
	tampered.payload[len(tampered.payload)-1] ^= 0x80
	if _, err := direction.decryptRecord(tampered); !errors.Is(err, errBroken) {
		t.Fatalf("tampered GCM tag error = %v, want errBroken", err)
	} else if !errors.Is(err, errAuthFailed) {
		t.Fatalf("tampered GCM tag error = %v, want errAuthFailed", err)
	}
}

// TestTLS13KeyUpdateRotatesApplicationKeys 构造跨两条 app 记录的 KeyUpdate，
// 验证解密后滚动 traffic secret、序号归零，并可用新密钥继续解密。
func TestTLS13KeyUpdateRotatesApplicationKeys(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{version: tls.VersionTLS13})
	keys, err := ParseKeyLog(bytes.NewReader(result.keyLog))
	if err != nil {
		t.Fatal(err)
	}
	info, err := probeTLSHandshake(result.clientStream, result.serverStream)
	if err != nil {
		t.Fatal(err)
	}
	decoder, err := newTLSDecoder(info, keys)
	if err != nil {
		t.Fatal(err)
	}
	direction := decoder.tls13.direction(false)
	direction.epoch = tls13EpochApplication
	direction.sequence = 0
	secretBefore := append([]byte(nil), direction.appSecret...)

	// KeyUpdate 之前的记录用于确认旧密钥在更新后失效。
	oldKeyRecord := buildTLS13TestRecord(t, direction, []byte("old-key-data"), tlsRecordContentApplicationData, 1)

	// KeyUpdate 的 handshake 头为类型 24、长度 1，消息体为 update_requested=1。
	keyUpdate := []byte{tlsHandshakeKeyUpdate, 0, 0, 1, 1}
	split := 3
	first := buildTLS13TestRecord(t, direction, keyUpdate[:split], tlsRecordContentHandshake, 0)
	second := buildTLS13TestRecord(t, direction, keyUpdate[split:], tlsRecordContentHandshake, 1)
	if plain, err := direction.decryptRecord(first); err != nil || plain != nil {
		t.Fatalf("first KeyUpdate fragment = %q, %v; want nil, nil", plain, err)
	}
	if plain, err := direction.decryptRecord(second); err != nil || plain != nil {
		t.Fatalf("complete KeyUpdate = %q, %v; want nil, nil", plain, err)
	}
	if direction.sequence != 0 {
		t.Fatalf("sequence after KeyUpdate = %d, want 0", direction.sequence)
	}
	if bytes.Equal(secretBefore, direction.appSecret) {
		t.Fatal("application traffic secret was not rotated")
	}

	// 旧密钥记录在更新后必须认证失败。
	if _, err := direction.decryptRecord(oldKeyRecord); !errors.Is(err, errAuthFailed) {
		t.Fatalf("old-key record error = %v, want errAuthFailed", err)
	}
	// 新密钥从序号 0 开始可正常解密。
	newKeyRecord := buildTLS13TestRecord(t, direction, []byte("new-key-data"), tlsRecordContentApplicationData, 0)
	plain, err := direction.decryptRecord(newKeyRecord)
	if err != nil {
		t.Fatalf("decrypt record after KeyUpdate: %v", err)
	}
	if string(plain) != "new-key-data" {
		t.Fatalf("plaintext after KeyUpdate = %q, want new-key-data", plain)
	}
}

// TestTLS13NewSessionTicketIgnored 验证 app handshake 记录不输出伪明文且序号连续。
func TestTLS13NewSessionTicketIgnored(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{version: tls.VersionTLS13})
	keys, err := ParseKeyLog(bytes.NewReader(result.keyLog))
	if err != nil {
		t.Fatal(err)
	}
	info, err := probeTLSHandshake(result.clientStream, result.serverStream)
	if err != nil {
		t.Fatal(err)
	}
	decoder, err := newTLSDecoder(info, keys)
	if err != nil {
		t.Fatal(err)
	}
	direction := decoder.tls13.direction(false)
	direction.epoch = tls13EpochApplication
	direction.sequence = 0

	// NewSessionTicket 类型 4；测试只要求完整 handshake 边界，不解析票据内容。
	ticket := []byte{4, 0, 0, 1, 0}
	ticketRecord := buildTLS13TestRecord(t, direction, ticket, tlsRecordContentHandshake, 0)
	if plain, err := direction.decryptRecord(ticketRecord); err != nil || plain != nil {
		t.Fatalf("NewSessionTicket = %q, %v; want nil, nil", plain, err)
	}

	appRecord := buildTLS13TestRecord(t, direction, []byte("business"), tlsRecordContentApplicationData, 1)
	plain, err := direction.decryptRecord(appRecord)
	if err != nil {
		t.Fatalf("application record after ticket: %v", err)
	}
	if string(plain) != "business" {
		t.Fatalf("application plaintext = %q, want business", plain)
	}
}

// buildTLS13TestRecord 使用真实 app 密钥加密一条测试用 TLS1.3 记录。
func buildTLS13TestRecord(t *testing.T, direction *tls13Direction, payload []byte, innerType uint8, sequence uint64) tlsRecord {
	t.Helper()
	return buildTLS13TestRecordWithAEAD(t, direction, payload, innerType, sequence)
}

// buildTLS13TestRecordWithAEAD 使用 direction 当前 epoch 的 AEAD 加密测试记录。
// 调用方负责让 sequence 与实际序号一致；helper 不修改 direction 状态。
func buildTLS13TestRecordWithAEAD(t *testing.T, direction *tls13Direction, payload []byte, innerType uint8, sequence uint64) tlsRecord {
	t.Helper()
	aead := direction.appAEAD
	keys := direction.appKeys
	if direction.epoch == tls13EpochHandshake {
		aead = direction.handshakeAEAD
		keys = direction.handshakeKeys
	}
	if aead == nil || keys == nil {
		t.Fatal("missing TLS1.3 test AEAD or keys")
	}
	plaintext := append([]byte(nil), payload...)
	plaintext = append(plaintext, innerType)
	// 独立按 RFC 8446 将序号大端补齐到 8 字节并与 IV 后 8 字节异或。
	nonce := append([]byte(nil), keys.IV...)
	var sequenceBytes [8]byte
	binary.BigEndian.PutUint64(sequenceBytes[:], sequence)
	for i, value := range sequenceBytes {
		nonce[tls13NonceLength-8+i] ^= value
	}
	header := make([]byte, tlsRecordHeaderBytes)
	header[0] = tlsRecordContentApplicationData
	header[1] = 0x03
	header[2] = 0x03
	binary.BigEndian.PutUint16(header[3:5], uint16(len(plaintext)+aead.Overhead()))
	ciphertext := aead.Seal(nil, nonce, plaintext, header)
	return tlsRecord{
		contentType: tlsRecordContentApplicationData,
		version:     tls.VersionTLS12,
		payload:     ciphertext,
	}
}

// TestProbeTLS13EarlyDataAccepted 确认 ClientHello early_data 不再被探测阶段拒绝，
// 并保留早期数据标记供解码器决定是否用 0-RTT 密钥解密。
func TestProbeTLS13EarlyDataAccepted(t *testing.T) {
	clientExts := []byte{
		0x00, 0x0b, // 扩展块总长度：early_data(4) + supported_versions(7)
		0x00, tlsExtensionEarlyData, 0x00, 0x00,
		0x00, tlsExtensionSupportedVersions, 0x00, 0x03, 0x02, 0x03, 0x04,
	}
	serverExts := []byte{
		0x00, 0x06, // 扩展块总长度：supported_versions(6)
		0x00, tlsExtensionSupportedVersions, 0x00, 0x02, 0x03, 0x04,
	}
	clientHello := buildMinimalClientHello(t, tls.VersionTLS12, clientExts)
	serverHello := buildMinimalServerHello(t, 0x1301, serverExts)
	info, err := probeTLSHandshake(clientHello, serverHello)
	if err != nil {
		t.Fatalf("probe early data handshake: %v", err)
	}
	if !info.earlyData {
		t.Fatal("probe did not retain ClientHello early_data flag")
	}
	if info.version != tls.VersionTLS13 {
		t.Fatalf("probe version = 0x%04x, want TLS1.3", info.version)
	}
}

// TestProbeNeedMoreAndNonTLS 验证前缀不足与非 TLS 首字节的错误分类。
func TestProbeNeedMoreAndNonTLS(t *testing.T) {
	if _, err := probeTLSHandshake(nil, nil); !errors.Is(err, errNeedMore) {
		t.Fatalf("empty probe error = %v, want errNeedMore", err)
	}
	hello := buildMinimalClientHello(t, tls.VersionTLS12, nil)
	if _, err := probeTLSHandshake(hello[:len(hello)-2], nil); !errors.Is(err, errNeedMore) {
		t.Fatalf("truncated ClientHello error = %v, want errNeedMore", err)
	}
	nonTLS := []byte{'G', 'E', 'T', ' ', '/'}
	if _, err := probeTLSHandshake(nonTLS, nil); !errors.Is(err, errUnsupported) {
		t.Fatalf("non-TLS probe error = %v, want errUnsupported", err)
	}
}

// TestTLSDecoderTamperedCiphertextBroken 篡改末条记录认证标签，必须返回 errBroken。
func TestTLSDecoderTamperedCiphertextBroken(t *testing.T) {
	tests := []struct {
		// name 是子测试名称。
		name string
		// version 是 TLS 版本。
		version uint16
		// suite 是 TLS1.2 强制套件。
		suite uint16
	}{
		{name: "TLS12-GCM", version: tls.VersionTLS12, suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
		{name: "TLS12-CBC", version: tls.VersionTLS12, suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256},
		{name: "TLS13-AEAD", version: tls.VersionTLS13},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := runRealTLSSession(t, tlsSessionOptions{version: tt.version, tls12Suite: tt.suite})
			keys, err := ParseKeyLog(bytes.NewReader(result.keyLog))
			if err != nil {
				t.Fatal(err)
			}
			info, err := probeTLSHandshake(result.clientStream, result.serverStream)
			if err != nil {
				t.Fatal(err)
			}
			decoder, err := newTLSDecoder(info, keys)
			if err != nil {
				t.Fatal(err)
			}
			mutated := bytes.Clone(result.serverStream)
			if len(mutated) <= tlsRecordHeaderBytes {
				t.Fatal("server stream too short to tamper")
			}
			mutated[len(mutated)-1] ^= 0x80
			_, err = decodeDirectionRecords(decoder, false, mutated)
			if !errors.Is(err, errBroken) {
				t.Fatalf("tampered record error = %v, want errBroken", err)
			}
			if !errors.Is(err, errAuthFailed) {
				t.Fatalf("tampered record error = %v, want errAuthFailed", err)
			}
		})
	}
}

// TestProbeUnsupportedVersionAndSuite 验证更低版本与未知套件在探测/创建阶段被拒绝。
func TestProbeUnsupportedVersionAndSuite(t *testing.T) {
	// TLS1.0 已支持；SSL3.0（0x0300）仍不受支持。
	lowVersionHello := buildMinimalClientHello(t, 0x0300, nil)
	if _, err := probeTLSHandshake(lowVersionHello, nil); !errors.Is(err, errUnsupported) {
		t.Fatalf("SSL3.0 probe error = %v, want errUnsupported", err)
	}

	info := &tlsHandshakeInfo{version: tls.VersionTLS12, suiteID: 0xFFFF}
	if _, err := newTLSDecoder(info, newKeyLog()); !errors.Is(err, errUnsupported) {
		t.Fatalf("unknown suite decoder error = %v, want errUnsupported", err)
	}
}

// buildMinimalServerHello 构造仅含必要字段的 ServerHello 记录，用于探测分支测试。
func buildMinimalServerHello(t *testing.T, suiteID uint16, extensions []byte) []byte {
	t.Helper()
	body := make([]byte, 0, 40+len(extensions))
	body = append(body, 0x03, 0x03)
	body = append(body, bytes.Repeat([]byte{0x43}, 32)...)
	body = append(body, 0) // session_id 长度
	body = append(body, byte(suiteID>>8), byte(suiteID))
	body = append(body, 0) // compression_method
	if len(extensions) > 0 {
		body = append(body, extensions...)
	}
	handshake := make([]byte, tlsHandshakeHeaderBytes, tlsHandshakeHeaderBytes+len(body))
	handshake[0] = tlsHandshakeServerHello
	handshake[1] = byte(len(body) >> 16)
	handshake[2] = byte(len(body) >> 8)
	handshake[3] = byte(len(body))
	handshake = append(handshake, body...)
	return buildFramingTestRecord(tlsRecordContentHandshake, tls.VersionTLS12, handshake)
}

// buildMinimalClientHello 构造仅含必要字段的 ClientHello 记录，用于畸形/版本分支测试。
func buildMinimalClientHello(t *testing.T, legacyVersion uint16, extensions []byte) []byte {
	t.Helper()
	body := make([]byte, 0, 64+len(extensions))
	var version [2]byte
	version[0] = byte(legacyVersion >> 8)
	version[1] = byte(legacyVersion)
	body = append(body, version[:]...)
	body = append(body, bytes.Repeat([]byte{0x42}, 32)...)
	body = append(body, 0) // session_id 长度
	body = append(body, 0, 2, 0x13, 0x01)
	body = append(body, 1, 0) // compression_methods：null
	if len(extensions) > 0 {
		body = append(body, extensions...)
	}
	handshake := make([]byte, tlsHandshakeHeaderBytes, tlsHandshakeHeaderBytes+len(body))
	handshake[0] = tlsHandshakeClientHello
	handshake[1] = byte(len(body) >> 16)
	handshake[2] = byte(len(body) >> 8)
	handshake[3] = byte(len(body))
	handshake = append(handshake, body...)
	return buildFramingTestRecord(tlsRecordContentHandshake, tls.VersionTLS12, handshake)
}

// TestTLS13CCMRecordVectors 覆盖 TLS1.3 AES-128-CCM 与 AES-128-CCM_8：
// 固定 traffic secret 派生 key/IV，期望密文由独立的 Node.js/OpenSSL 实现生成后固化。
func TestTLS13CCMRecordVectors(t *testing.T) {
	secret := bytes.Repeat([]byte{0x53}, 32)
	wantKey := kdfTestDecodeHex(t, "135c4ac3e168b2991e055031a9ab8e2c")
	wantIV := kdfTestDecodeHex(t, "128324442bc4853583234c68")

	for _, tt := range []struct {
		// name 是子测试名称。
		name string
		// suiteID 是 TLS1.3 CCM 套件编号。
		suiteID uint16
		// wantRecord 是固定 nonce/AAD/密钥下的记录体十六进制。
		wantRecord string
	}{
		{
			name:       "0x1304-AES128-CCM",
			suiteID:    0x1304,
			wantRecord: "8f4bfa3948aeb091d10c92f1f6c3333eaf33cc80f8c831e54c5c7ca594bb85a450",
		},
		{
			name:       "0x1305-AES128-CCM-8",
			suiteID:    0x1305,
			wantRecord: "8f4bfa3948aeb091d10c92f1f6c3333eaf2424180f487733cf",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			suite, ok := LookupCipherSuite(tt.suiteID)
			if !ok {
				t.Fatalf("suite 0x%04x is not registered", tt.suiteID)
			}
			keys, err := deriveTrafficKeys(suite, secret)
			if err != nil {
				t.Fatalf("derive CCM traffic keys: %v", err)
			}
			if !bytes.Equal(keys.Key, wantKey) || !bytes.Equal(keys.IV, wantIV) {
				t.Fatalf("CCM traffic key mismatch\nkey: %x\niv:  %x", keys.Key, keys.IV)
			}
			aead, err := newTLS13AEAD(suite, keys)
			if err != nil {
				t.Fatalf("new CCM AEAD: %v", err)
			}
			if aead.NonceSize() != tls13NonceLength || aead.Overhead() != suite.TagLen {
				t.Fatalf("CCM AEAD nonce/tag = %d/%d, want 12/%d", aead.NonceSize(), aead.Overhead(), suite.TagLen)
			}
			newDirection := func() *tls13Direction {
				return &tls13Direction{
					suite:         suite,
					handshakeKeys: keys,
					appKeys:       keys,
					handshakeAEAD: aead,
					appAEAD:       aead,
					epoch:         tls13EpochApplication,
				}
			}
			record := tlsRecord{
				contentType: tlsRecordContentApplicationData,
				version:     tls.VersionTLS12,
				payload:     kdfTestDecodeHex(t, tt.wantRecord),
			}
			plain, err := newDirection().decryptRecord(record)
			if err != nil {
				t.Fatalf("decrypt fixed TLS1.3 CCM record: %v", err)
			}
			if want := "tls13-ccm-aes128"; string(plain) != want {
				t.Fatalf("application plaintext = %q, want %q", plain, want)
			}

			tampered := tlsRecord{
				contentType: record.contentType,
				version:     record.version,
				payload:     bytes.Clone(record.payload),
			}
			tampered.payload[len(tampered.payload)-1] ^= 0x01
			if _, err := newDirection().decryptRecord(tampered); !errors.Is(err, errAuthFailed) {
				t.Fatalf("tampered CCM record error = %v, want errAuthFailed", err)
			}
		})
	}
}

// tls13HelloRetryRequestRandom 是 RFC 8446 第 4.1.3 节规定的 HelloRetryRequest 专用 random。
var tls13HelloRetryRequestRandom = [32]byte{
	0xcf, 0x21, 0xad, 0x74, 0xe5, 0x9a, 0x61, 0x11,
	0xbe, 0x1d, 0x8c, 0x02, 0x1e, 0x65, 0xb8, 0x91,
	0xc2, 0xa2, 0x11, 0x16, 0x7a, 0xbb, 0x8c, 0x5e,
	0x07, 0x9e, 0x09, 0xe2, 0xc8, 0xa8, 0x33, 0x9c,
}

// TestTLS13HelloRetryRequestRealSession 通过限定服务端曲线触发真实 HelloRetryRequest：
// 探测阶段会把 HRR 当作首个 ServerHello，但 TLS1.3 密钥派生不使用 server random，
// 因此双方向记录仍应全部解密成功。
func TestTLS13HelloRetryRequestRealSession(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{
		version:      tls.VersionTLS13,
		serverCurves: []tls.CurveID{tls.CurveP384},
		useTCP:       true,
	})
	keys, err := ParseKeyLog(bytes.NewReader(result.keyLog))
	if err != nil {
		t.Fatalf("parse real keylog: %v", err)
	}
	info, err := probeTLSHandshake(result.clientStream, result.serverStream)
	if err != nil {
		t.Fatalf("probe HRR handshake: %v", err)
	}
	if info.version != tls.VersionTLS13 {
		t.Fatalf("probe version = 0x%04x, want TLS1.3", info.version)
	}
	if info.serverRandom != tls13HelloRetryRequestRandom {
		t.Fatal("server stream does not start with a HelloRetryRequest; test premise not met")
	}

	clientPlain, serverPlain, err := decodeSessionRecords(t, result, keys)
	if err != nil {
		t.Fatalf("decode HRR session: %v", err)
	}
	if want := joinStrings(result.requests); !bytes.Equal(clientPlain, []byte(want)) {
		t.Fatalf("client plaintext mismatch: got %d bytes want %d", len(clientPlain), len(want))
	}
	if want := joinStrings(result.responses); !bytes.Equal(serverPlain, []byte(want)) {
		t.Fatalf("server plaintext mismatch: got %d bytes want %d", len(serverPlain), len(want))
	}
}
