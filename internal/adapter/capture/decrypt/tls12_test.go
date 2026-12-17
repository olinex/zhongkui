package decrypt

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha512"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"testing"
)

// TestTLS12RealSessionsDecryptHTTP 用真实 ECDHE-ECDSA 会话覆盖 AES-GCM 与 AES-CBC。
func TestTLS12RealSessionsDecryptHTTP(t *testing.T) {
	tests := []struct {
		// name 是子测试名称。
		name string
		// suiteID 是强制的 TLS1.2 套件。
		suiteID uint16
	}{
		{name: "AES128-GCM", suiteID: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
		{name: "AES256-GCM-SHA384", suiteID: tls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384},
		{name: "AES128-CBC-SHA256", suiteID: tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256},
		{name: "AES256-CBC-SHA1", suiteID: tls.TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA},
		{name: "AES128-CBC-SHA1", suiteID: tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA},
		{name: "CHACHA20-POLY1305", suiteID: tls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := runRealTLSSession(t, tlsSessionOptions{
				version:    tls.VersionTLS12,
				tls12Suite: tt.suiteID,
			})
			if result.negotiated.Version != tls.VersionTLS12 || result.negotiated.CipherSuite != tt.suiteID {
				t.Fatalf("negotiated version/suite = 0x%04x/0x%04x, want TLS1.2/0x%04x",
					result.negotiated.Version, result.negotiated.CipherSuite, tt.suiteID)
			}
			keys, err := ParseKeyLog(bytes.NewReader(result.keyLog))
			if err != nil {
				t.Fatalf("parse real keylog: %v", err)
			}

			clientStream := result.clientStream
			if tt.name == "AES128-GCM" {
				clientStream = fragmentFirstHandshakeRecord(t, clientStream, 17)
			}
			info, err := probeTLSHandshake(clientStream, result.serverStream)
			if err != nil {
				t.Fatalf("probe handshake: %v", err)
			}
			if info.version != tls.VersionTLS12 || info.suiteID != tt.suiteID {
				t.Fatalf("probe version/suite = 0x%04x/0x%04x, want 0x0303/0x%04x", info.version, info.suiteID, tt.suiteID)
			}
			if info.clientRandom == [32]byte{} || info.serverRandom == [32]byte{} {
				// ConnectionState 不直接暴露 random；random 匹配由 keylog 命中和
				// 后续记录认证成功共同证明，这里仅排除未解析的全零值。
				t.Fatal("probed client/server random is all zero")
			}

			decoder, err := newTLSDecoder(info, keys)
			if err != nil {
				t.Fatalf("new decoder: %v", err)
			}
			clientPlain, err := decodeDirectionRecords(decoder, true, clientStream)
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
		})
	}
}

// TestTLS12CBCSHA384RecordVector 覆盖 Go crypto/tls 无法强制协商的
// 0xC028/0xC024（AES256-CBC-SHA384）。报文由 RFC 5246 的确定性测试密钥构造：
// 固定 master secret/random、显式 IV、HMAC-SHA384、padding 与 AES-256-CBC 加密，
// 密文常量由独立的 Node.js crypto/OpenSSL 实现生成后固化，测试运行时不依赖它。
// 测试仍经过真实 Hello 探测、
// keylog、key block 派生、CCS、record framer 与 tls12State.decryptRecord。
func TestTLS12CBCSHA384RecordVector(t *testing.T) {
	masterSecret := bytes.Repeat([]byte{0x38}, 48)
	clientRandom := bytes.Repeat([]byte{0x11}, 32)
	serverRandom := bytes.Repeat([]byte{0x22}, 32)
	wantKeyMaterial := kdfTestDecodeHex(t, "c88b7aed10a36e35e1f38c6ebd1fa3b1287d3194c19f0eb4d612e288311b488d829dae511ade4fc808d25be5a380ce76fc711a58d9857cbe98936c7e382eb345733da37463c573f5e31ed2f76a50b6f34e2f2b5f24297094df922d889e7b8a2e494992282c1fdb36909468727c93fb04ff83c0a860032d23b9304da4f75ea2542d7ff2e65098310858e5cda6f578cf84f0ed057fbb4551603a2a48b6bfbb7930b2335c04859ac2a202d4e4862237e9317658187e267d82946c8ad3ec240111bf")
	wantRecord := kdfTestDecodeHex(t, "1703030060a0a1a2a3a4a5a6a7a8a9aaabacadaeaf6cb5aef84ed1cf8c596c4061b62a01714ff94b81f40e5326979b630bb68e3f7eae7914e09ee07786128274f4e288ff1da5082a9117e4fb2463afba76925bb32128f5a5b595697417bacdb6b7c4f204e7")
	plaintext := []byte("sha384-cbc-application-data")

	for _, tt := range []struct {
		name    string
		suiteID uint16
	}{
		{name: "0xC028-RSA", suiteID: 0xC028},
		{name: "0xC024-ECDSA", suiteID: 0xC024},
	} {
		t.Run(tt.name, func(t *testing.T) {
			suite, ok := LookupCipherSuite(tt.suiteID)
			if !ok {
				t.Fatalf("suite 0x%04x is not registered", tt.suiteID)
			}
			block, err := deriveTLS12KeyBlock(suite, tls.VersionTLS12, masterSecret, clientRandom, serverRandom)
			if err != nil {
				t.Fatalf("derive SHA384 key block: %v", err)
			}
			var keyMaterial []byte
			keyMaterial = append(keyMaterial, block.Client.MACKey...)
			keyMaterial = append(keyMaterial, block.Server.MACKey...)
			keyMaterial = append(keyMaterial, block.Client.Key...)
			keyMaterial = append(keyMaterial, block.Server.Key...)
			keyMaterial = append(keyMaterial, block.Client.IV...)
			keyMaterial = append(keyMaterial, block.Server.IV...)
			if !bytes.Equal(keyMaterial, wantKeyMaterial) {
				t.Fatalf("SHA384 key block mismatch\n got: %x\nwant: %x", keyMaterial, wantKeyMaterial)
			}

			clientHello := buildTLS12VectorHello(t, tlsHandshakeClientHello, clientRandom, tt.suiteID)
			serverHello := buildTLS12VectorHello(t, tlsHandshakeServerHello, serverRandom, tt.suiteID)
			info, err := probeTLSHandshake(clientHello, serverHello)
			if err != nil {
				t.Fatalf("probe fixed Hello records: %v", err)
			}
			if info.clientRandom != [32]byte(clientRandom) || info.serverRandom != [32]byte(serverRandom) {
				t.Fatal("probe did not retain fixed client/server random")
			}
			keys := newKeyLog()
			keys.masterSecrets[clientRandomKey(info.clientRandom)] = bytes.Clone(masterSecret)

			validRecord := buildTLS12CBCSHA384Record(t, block.Client, 0, plaintext, false)
			if !bytes.Equal(validRecord, wantRecord) {
				t.Fatalf("fixed CBC-SHA384 record vector mismatch\n got: %x\nwant: %x", validRecord, wantRecord)
			}
			tampered := bytes.Clone(validRecord)
			// 翻转首个密文块只破坏前两个明文块，保留末尾 padding，从而走到 HMAC 校验失败。
			tampered[tlsRecordHeaderBytes+suite.ExplicitNonceLen] ^= 0x01
			invalidPadding := buildTLS12CBCSHA384Record(t, block.Client, 0, plaintext, true)
			ccs := buildFramingTestRecord(tlsRecordContentChangeCipherSpec, tls.VersionTLS12, []byte{1})

			for _, recordTest := range []struct {
				name       string
				record     []byte
				wantPlain  []byte
				wantBroken bool
			}{
				{name: "decrypt", record: validRecord, wantPlain: plaintext},
				{name: "tampered-ciphertext-hmac", record: tampered, wantBroken: true},
				{name: "invalid-padding", record: invalidPadding, wantBroken: true},
			} {
				t.Run(recordTest.name, func(t *testing.T) {
					decoder, err := newTLSDecoder(info, keys)
					if err != nil {
						t.Fatalf("new decoder: %v", err)
					}
					stream := append(bytes.Clone(ccs), recordTest.record...)
					got, err := decodeDirectionRecords(decoder, true, stream)
					if recordTest.wantBroken {
						if !errors.Is(err, errBroken) {
							t.Fatalf("invalid record error = %v, want errBroken", err)
						}
						if !errors.Is(err, errAuthFailed) {
							t.Fatalf("invalid record error = %v, want errAuthFailed", err)
						}
						return
					}
					if err != nil {
						t.Fatalf("decrypt fixed CBC record: %v", err)
					}
					if !bytes.Equal(got, recordTest.wantPlain) {
						t.Fatalf("plaintext = %q, want %q", got, recordTest.wantPlain)
					}
				})
			}
		})
	}
}

// buildTLS12VectorHello 构造仅含固定 random 和单个目标套件的 TLS1.2 Hello。
func buildTLS12VectorHello(t *testing.T, msgType uint8, random []byte, suiteID uint16) []byte {
	t.Helper()
	return buildTLSHelloWithExtensions(t, msgType, tls.VersionTLS12, random, suiteID, nil)
}

// buildTLSHelloWithExtensions 构造带固定版本、random、单个目标套件和附加扩展块的 Hello。
func buildTLSHelloWithExtensions(t *testing.T, msgType uint8, version uint16, random []byte, suiteID uint16, extensions []byte) []byte {
	t.Helper()
	if len(random) != 32 {
		t.Fatalf("random length = %d, want 32", len(random))
	}
	body := []byte{byte(version >> 8), byte(version)}
	body = append(body, random...)
	body = append(body, 0) // session_id 长度为 0
	if msgType == tlsHandshakeClientHello {
		body = append(body, 0, 2) // cipher_suites 长度
	}
	body = append(body, byte(suiteID>>8), byte(suiteID))
	if msgType == tlsHandshakeClientHello {
		body = append(body, 1, 0) // ClientHello compression_methods 列表：仅 null
	} else {
		body = append(body, 0) // ServerHello 只含选中的 compression_method
	}
	if msgType != tlsHandshakeClientHello && msgType != tlsHandshakeServerHello {
		t.Fatalf("unsupported Hello type %d", msgType)
	}
	if len(extensions) > 0 {
		body = append(body, extensions...)
	}
	handshake := []byte{msgType, 0, 0, byte(len(body))}
	handshake = append(handshake, body...)
	return buildFramingTestRecord(tlsRecordContentHandshake, version, handshake)
}

// buildTLS12CBCSHA384Record 按 RFC 5246 构造一条确定性的 AES256-CBC-SHA384 记录。
// invalidPadding 仅在加密前破坏 padding_length，用于稳定覆盖 padding 失败分支。
func buildTLS12CBCSHA384Record(t *testing.T, keys DirectionKeyBlock, sequence uint64, plaintext []byte, invalidPadding bool) []byte {
	t.Helper()
	// 测试侧独立编码 RFC 5246 的 seq_num || type || version || length，
	// 不复用生产 AAD helper；固定 record 常量还会锁定整段密文。
	macHeader := make([]byte, 13)
	binary.BigEndian.PutUint64(macHeader[0:8], sequence)
	macHeader[8] = tlsRecordContentApplicationData
	binary.BigEndian.PutUint16(macHeader[9:11], tls.VersionTLS12)
	binary.BigEndian.PutUint16(macHeader[11:13], uint16(len(plaintext)))
	mac := hmac.New(sha512.New384, keys.MACKey)
	_, _ = mac.Write(macHeader)
	_, _ = mac.Write(plaintext)
	body := append([]byte(nil), plaintext...)
	body = append(body, mac.Sum(nil)...)
	paddingLen := aes.BlockSize - 1 - len(body)%aes.BlockSize
	body = append(body, bytes.Repeat([]byte{byte(paddingLen)}, paddingLen+1)...)
	if invalidPadding {
		body[len(body)-1] ^= 0x01
	}

	block, err := aes.NewCipher(keys.Key)
	if err != nil {
		t.Fatalf("AES-256 cipher: %v", err)
	}
	// 固定显式 IV 使整个测试向量可复现；TLS1.2 每条 CBC 记录携带自己的 IV。
	iv := []byte{0xa0, 0xa1, 0xa2, 0xa3, 0xa4, 0xa5, 0xa6, 0xa7, 0xa8, 0xa9, 0xaa, 0xab, 0xac, 0xad, 0xae, 0xaf}
	ciphertext := make([]byte, len(body))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, body)
	payload := append(append([]byte(nil), iv...), ciphertext...)
	return buildFramingTestRecord(tlsRecordContentApplicationData, tls.VersionTLS12, payload)
}

// TestTLS12MissingMasterSecretWaits 确认缺少 CLIENT_RANDOM 时可等待 keylog 热加载。
func TestTLS12MissingMasterSecretWaits(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{
		version:    tls.VersionTLS12,
		tls12Suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	})
	info, err := probeTLSHandshake(result.clientStream, result.serverStream)
	if err != nil {
		t.Fatal(err)
	}
	empty := newKeyLog()
	if _, err := newTLSDecoder(info, empty); !errors.Is(err, errNeedMore) {
		t.Fatalf("new decoder without master secret error = %v, want errNeedMore", err)
	}
}

// TestTLSCBCPaddingValidation 覆盖零填充、合法填充和任一填充字节损坏。
func TestTLSCBCPaddingValidation(t *testing.T) {
	valid := []byte{'a', 'b', 'c', 2, 2, 2}
	if payloadLen, ok := validateTLSCBCPadding(valid); !ok || payloadLen != 3 {
		t.Fatalf("valid padding = len %d, ok %v; want 3, true", payloadLen, ok)
	}
	zero := []byte{'a', 0}
	if payloadLen, ok := validateTLSCBCPadding(zero); !ok || payloadLen != 1 {
		t.Fatalf("zero padding = len %d, ok %v; want 1, true", payloadLen, ok)
	}
	for name, plain := range map[string][]byte{
		"first-padding-byte": {'a', 'b', 'c', 2, 9, 2},
		"last-padding-byte":  {'a', 'b', 'c', 2, 2, 9},
		"pad-too-long":       {1, 2, 3},
		"empty":              {},
	} {
		t.Run(name, func(t *testing.T) {
			if _, ok := validateTLSCBCPadding(plain); ok {
				t.Fatal("invalid CBC padding accepted")
			}
		})
	}
}

// fragmentFirstHandshakeRecord 将第一条明文 handshake 记录拆成两条记录，验证跨记录重组。
func fragmentFirstHandshakeRecord(t *testing.T, raw []byte, split int) []byte {
	t.Helper()
	if len(raw) < tlsRecordHeaderBytes {
		t.Fatal("raw stream too short")
	}
	recordLen := int(raw[3])<<8 | int(raw[4])
	end := tlsRecordHeaderBytes + recordLen
	if end > len(raw) || split <= 0 || split >= recordLen {
		t.Fatalf("invalid first record fragmentation: len=%d split=%d raw=%d", recordLen, split, len(raw))
	}
	payload := raw[tlsRecordHeaderBytes:end]
	first := buildFramingTestRecord(raw[0], tls.VersionTLS12, payload[:split])
	second := buildFramingTestRecord(raw[0], tls.VersionTLS12, payload[split:])
	out := make([]byte, 0, len(raw)+tlsRecordHeaderBytes)
	out = append(out, first...)
	out = append(out, second...)
	out = append(out, raw[end:]...)
	return out
}

// joinStrings 拼接完整 HTTP 报文切片。
func joinStrings(values []string) string {
	var out string
	for _, value := range values {
		out += value
	}
	return out
}

// prefixBytes 返回失败诊断使用的有限长度前缀，避免打印大段正文。
func prefixBytes(data []byte) []byte {
	const limit = 160
	if len(data) > limit {
		return data[:limit]
	}
	return data
}

// TestTLS10TLS11RealSessionsDecryptHTTP 用真实 CBC-SHA1 会话覆盖 TLS1.0 隐式 IV
// 与 TLS1.1 显式 IV，验证 MD5+SHA1 组合 PRF 和跨记录 IV 链式更新。
func TestTLS10TLS11RealSessionsDecryptHTTP(t *testing.T) {
	const suiteID = uint16(tls.TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA)
	for _, tt := range []struct {
		// name 是子测试名称。
		name string
		// version 是强制的 TLS 版本。
		version uint16
	}{
		{name: "TLS1.0", version: tls.VersionTLS10},
		{name: "TLS1.1", version: tls.VersionTLS11},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := runRealTLSSession(t, tlsSessionOptions{version: tt.version, tls12Suite: suiteID})
			if result.negotiated.Version != tt.version || result.negotiated.CipherSuite != suiteID {
				t.Fatalf("negotiated version/suite = 0x%04x/0x%04x, want 0x%04x/0x%04x",
					result.negotiated.Version, result.negotiated.CipherSuite, tt.version, suiteID)
			}
			keys, err := ParseKeyLog(bytes.NewReader(result.keyLog))
			if err != nil {
				t.Fatalf("parse real keylog: %v", err)
			}
			info, err := probeTLSHandshake(result.clientStream, result.serverStream)
			if err != nil {
				t.Fatalf("probe handshake: %v", err)
			}
			if info.version != tt.version || info.suiteID != suiteID {
				t.Fatalf("probe version/suite = 0x%04x/0x%04x, want 0x%04x/0x%04x",
					info.version, info.suiteID, tt.version, suiteID)
			}
			if info.encryptThenMAC {
				t.Fatal("Go crypto/tls must not negotiate encrypt-then-MAC")
			}

			clientPlain, serverPlain, err := decodeSessionRecords(t, result, keys)
			if err != nil {
				t.Fatalf("decode session: %v", err)
			}
			if want := joinStrings(result.requests); !bytes.Equal(clientPlain, []byte(want)) {
				t.Fatalf("client plaintext mismatch: got %d bytes want %d", len(clientPlain), len(want))
			}
			if want := joinStrings(result.responses); !bytes.Equal(serverPlain, []byte(want)) {
				t.Fatalf("server plaintext mismatch: got %d bytes want %d", len(serverPlain), len(want))
			}
		})
	}
}

// TestTLS12CCMRecordVectors 覆盖 AES-128-CCM 与 AES-128-CCM_8 两条 TLS1.2 记录。
// master secret、random 与明文固定，密文常量由独立的 Node.js/OpenSSL 实现生成后固化；
// 测试经过真实 Hello 探测、key block 派生、CCS 与记录解密流程。
func TestTLS12CCMRecordVectors(t *testing.T) {
	masterSecret := kdfTestSequentialBytes(48)
	clientRandom := bytes.Repeat([]byte{0x11}, 32)
	serverRandom := bytes.Repeat([]byte{0x22}, 32)
	plaintext := []byte("tls12-ccm-application-data")

	for _, tt := range []struct {
		// name 是子测试名称。
		name string
		// suiteID 是 TLS1.2 CCM 套件编号。
		suiteID uint16
		// wantRecord 是固定 nonce/AAD/密钥下的记录体十六进制。
		wantRecord string
	}{
		{
			name:       "0xC09E-AES128-CCM",
			suiteID:    0xC09E,
			wantRecord: "00010203040506076487dd5150812ceeeab3e7278461a8627d88b5a3c750fbfbc8c6f47f0fe42cbc9d07bb5d7925b4238d14",
		},
		{
			name:       "0xC0A2-AES128-CCM-8",
			suiteID:    0xC0A2,
			wantRecord: "00010203040506076487dd5150812ceeeab3e7278461a8627d88b5a3c750fbfbc8c6a83d32c62408344e",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			suite, ok := LookupCipherSuite(tt.suiteID)
			if !ok {
				t.Fatalf("suite 0x%04x is not registered", tt.suiteID)
			}
			block, err := deriveTLS12KeyBlock(suite, tls.VersionTLS12, masterSecret, clientRandom, serverRandom)
			if err != nil {
				t.Fatalf("derive CCM key block: %v", err)
			}
			// CCM key block 与 GCM 结构一致：客户端密钥 16 字节、salt 4 字节。
			wantKey := kdfTestDecodeHex(t, "777fce36a1935fafd1d581bf7cae5b31")
			wantIV := kdfTestDecodeHex(t, "3a5b370c")
			if !bytes.Equal(block.Client.Key, wantKey) || !bytes.Equal(block.Client.IV, wantIV) {
				t.Fatalf("CCM key block mismatch\nkey: %x\niv:  %x", block.Client.Key, block.Client.IV)
			}

			clientHello := buildTLS12VectorHello(t, tlsHandshakeClientHello, clientRandom, tt.suiteID)
			serverHello := buildTLS12VectorHello(t, tlsHandshakeServerHello, serverRandom, tt.suiteID)
			info, err := probeTLSHandshake(clientHello, serverHello)
			if err != nil {
				t.Fatalf("probe fixed CCM Hello records: %v", err)
			}
			if info.version != tls.VersionTLS12 || info.suiteID != tt.suiteID {
				t.Fatalf("probe version/suite = 0x%04x/0x%04x", info.version, info.suiteID)
			}
			keys := newKeyLog()
			keys.masterSecrets[clientRandomKey(info.clientRandom)] = bytes.Clone(masterSecret)

			record := buildFramingTestRecord(tlsRecordContentApplicationData, tls.VersionTLS12, kdfTestDecodeHex(t, tt.wantRecord))
			ccs := buildFramingTestRecord(tlsRecordContentChangeCipherSpec, tls.VersionTLS12, []byte{1})

			decoder, err := newTLSDecoder(info, keys)
			if err != nil {
				t.Fatalf("new decoder: %v", err)
			}
			got, err := decodeDirectionRecords(decoder, true, append(bytes.Clone(ccs), record...))
			if err != nil {
				t.Fatalf("decrypt fixed CCM record: %v", err)
			}
			if !bytes.Equal(got, plaintext) {
				t.Fatalf("plaintext = %q, want %q", got, plaintext)
			}

			tampered := bytes.Clone(record)
			tampered[len(tampered)-1] ^= 0x01
			decoder, err = newTLSDecoder(info, keys)
			if err != nil {
				t.Fatalf("new decoder: %v", err)
			}
			if _, err := decodeDirectionRecords(decoder, true, append(bytes.Clone(ccs), tampered...)); !errors.Is(err, errAuthFailed) {
				t.Fatalf("tampered CCM record error = %v, want errAuthFailed", err)
			}
		})
	}
}

// TestTLS12CBCEncryptThenMACRecords 覆盖 RFC 7366 encrypt-then-MAC：
// TLS1.2 显式 IV 与 TLS1.0 隐式 IV 两种记录布局，以及 MAC 覆盖密文的校验顺序。
func TestTLS12CBCEncryptThenMACRecords(t *testing.T) {
	const suiteID = uint16(0xC027) // TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256
	masterSecret := bytes.Repeat([]byte{0x5c}, 48)
	clientRandom := bytes.Repeat([]byte{0x11}, 32)
	serverRandom := bytes.Repeat([]byte{0x22}, 32)
	// encrypt_then_mac 扩展没有内容，两端都发送才表示协商成功。
	extensions := []byte{0x00, 0x04, 0x00, tlsExtensionEncryptThenMAC, 0x00, 0x00}

	for _, tt := range []struct {
		// name 是子测试名称。
		name string
		// version 是协商版本。
		version uint16
		// explicitIV 表示记录携带显式 IV（TLS1.1/1.2）。
		explicitIV bool
	}{
		{name: "TLS1.2-explicit-iv", version: tls.VersionTLS12, explicitIV: true},
		{name: "TLS1.0-implicit-iv", version: tls.VersionTLS10, explicitIV: false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clientHello := buildTLSHelloWithExtensions(t, tlsHandshakeClientHello, tt.version, clientRandom, suiteID, extensions)
			serverHello := buildTLSHelloWithExtensions(t, tlsHandshakeServerHello, tt.version, serverRandom, suiteID, extensions)
			info, err := probeTLSHandshake(clientHello, serverHello)
			if err != nil {
				t.Fatalf("probe EtM Hello records: %v", err)
			}
			if info.version != tt.version || !info.encryptThenMAC {
				t.Fatalf("probe version/EtM = 0x%04x/%v, want 0x%04x/true", info.version, info.encryptThenMAC, tt.version)
			}
			suite, _ := LookupCipherSuite(suiteID)
			block, err := deriveTLS12KeyBlock(suite, tt.version, masterSecret, clientRandom, serverRandom)
			if err != nil {
				t.Fatalf("derive EtM key block: %v", err)
			}
			keys := newKeyLog()
			keys.masterSecrets[clientRandomKey(info.clientRandom)] = bytes.Clone(masterSecret)

			// TLS1.1/1.2 使用固定显式 IV；TLS1.0 首条记录使用 key block 派生的 write_IV，
			// 第二条记录使用第一条密文末块作为隐式 IV。
			iv := bytes.Repeat([]byte{0xa0}, aes.BlockSize)
			if !tt.explicitIV {
				iv = block.Client.IV
			}
			first := buildTLS12CBCEtMRecord(t, suite, block.Client, tt.version, 0, []byte("etm-first"), iv, tt.explicitIV)
			secondIV := lastCBCRecordCiphertextBlock(t, first, suite, tt.explicitIV)
			second := buildTLS12CBCEtMRecord(t, suite, block.Client, tt.version, 1, []byte("etm-second"), secondIV, tt.explicitIV)
			ccs := buildFramingTestRecord(tlsRecordContentChangeCipherSpec, tt.version, []byte{1})

			stream := append(bytes.Clone(ccs), first...)
			stream = append(stream, second...)
			decoder, err := newTLSDecoder(info, keys)
			if err != nil {
				t.Fatalf("new decoder: %v", err)
			}
			got, err := decodeDirectionRecords(decoder, true, stream)
			if err != nil {
				t.Fatalf("decrypt EtM records: %v", err)
			}
			if want := "etm-firstetm-second"; string(got) != want {
				t.Fatalf("plaintext = %q, want %q", got, want)
			}

			// 翻转 MAC 末字节必须在校验阶段被拒绝。
			tampered := bytes.Clone(first)
			tampered[len(tampered)-1] ^= 0x01
			decoder, err = newTLSDecoder(info, keys)
			if err != nil {
				t.Fatalf("new decoder: %v", err)
			}
			if _, err := decodeDirectionRecords(decoder, true, append(bytes.Clone(ccs), tampered...)); !errors.Is(err, errAuthFailed) {
				t.Fatalf("tampered EtM record error = %v, want errAuthFailed", err)
			}
		})
	}
}

// buildTLS12CBCEtMRecord 按 RFC 7366 构造一条 CBC encrypt-then-MAC 记录。
// fragment 按 RFC 5246 定义包含显式 IV（TLS1.1+）与密文，MAC 覆盖整个 fragment。
func buildTLS12CBCEtMRecord(t *testing.T, suite *CipherSuite, keys DirectionKeyBlock, version uint16, sequence uint64, plaintext, iv []byte, explicitIV bool) []byte {
	t.Helper()
	body := append([]byte(nil), plaintext...)
	paddingLen := aes.BlockSize - 1 - len(body)%aes.BlockSize
	body = append(body, bytes.Repeat([]byte{byte(paddingLen)}, paddingLen+1)...)

	block, err := aes.NewCipher(keys.Key)
	if err != nil {
		t.Fatalf("AES cipher: %v", err)
	}
	ciphertext := make([]byte, len(body))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, body)

	fragment := make([]byte, 0, len(iv)+len(ciphertext))
	if explicitIV {
		fragment = append(fragment, iv...)
	}
	fragment = append(fragment, ciphertext...)

	// 测试侧独立编码 RFC 5246 的 seq_num || type || version || length，
	// 长度取 TLSCiphertext.fragment 长度（显式 IV + 密文）。
	header := make([]byte, 13)
	binary.BigEndian.PutUint64(header[0:8], sequence)
	header[8] = tlsRecordContentApplicationData
	binary.BigEndian.PutUint16(header[9:11], version)
	binary.BigEndian.PutUint16(header[11:13], uint16(len(fragment)))
	mac := hmac.New(suite.macHashFunc(), keys.MACKey)
	_, _ = mac.Write(header)
	_, _ = mac.Write(fragment)

	payload := make([]byte, 0, len(fragment)+suite.MACLen)
	payload = append(payload, fragment...)
	payload = append(payload, mac.Sum(nil)...)
	return buildFramingTestRecord(tlsRecordContentApplicationData, version, payload)
}

// lastCBCRecordCiphertextBlock 从一条完整 framing 记录中取密文末个分组，作为 TLS1.0 下一条记录的隐式 IV。
func lastCBCRecordCiphertextBlock(t *testing.T, record []byte, suite *CipherSuite, explicitIV bool) []byte {
	t.Helper()
	payload := record[tlsRecordHeaderBytes:]
	if explicitIV {
		payload = payload[aes.BlockSize:]
	}
	ciphertext := payload[:len(payload)-suite.MACLen]
	if len(ciphertext) < aes.BlockSize {
		t.Fatal("EtM record ciphertext too short")
	}
	return bytes.Clone(ciphertext[len(ciphertext)-aes.BlockSize:])
}
