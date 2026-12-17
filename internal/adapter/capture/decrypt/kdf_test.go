package decrypt

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"testing"

	// 第三方
	"golang.org/x/crypto/hkdf"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

func TestLookupCipherSuites(t *testing.T) {
	tests := []struct {
		id               uint16
		version          uint16
		keyLen           int
		fixedIVLen       int
		ivLen            int
		explicitNonceLen int
		macLen           int
		mode             RecordMode
	}{
		{0xC02F, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeGCM},
		{0xC02B, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeGCM},
		{0xC030, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeGCM},
		{0xC02C, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeGCM},
		{0xC013, tls.VersionTLS12, 16, 0, 16, 16, 20, RecordModeCBC},
		{0xC009, tls.VersionTLS12, 16, 0, 16, 16, 20, RecordModeCBC},
		{0xC014, tls.VersionTLS12, 32, 0, 16, 16, 20, RecordModeCBC},
		{0xC00A, tls.VersionTLS12, 32, 0, 16, 16, 20, RecordModeCBC},
		{0xC027, tls.VersionTLS12, 16, 0, 16, 16, 32, RecordModeCBC},
		{0xC023, tls.VersionTLS12, 16, 0, 16, 16, 32, RecordModeCBC},
		{0xC028, tls.VersionTLS12, 32, 0, 16, 16, 48, RecordModeCBC},
		{0xC024, tls.VersionTLS12, 32, 0, 16, 16, 48, RecordModeCBC},
		{0x009C, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeGCM},
		{0x009D, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeGCM},
		{0x009E, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeGCM},
		{0x009F, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeGCM},
		{0xC02D, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeGCM},
		{0xC02E, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeGCM},
		{0xC031, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeGCM},
		{0xC032, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeGCM},
		{0x002F, tls.VersionTLS12, 16, 0, 16, 16, 20, RecordModeCBC},
		{0x0035, tls.VersionTLS12, 32, 0, 16, 16, 20, RecordModeCBC},
		{0x0033, tls.VersionTLS12, 16, 0, 16, 16, 20, RecordModeCBC},
		{0x0039, tls.VersionTLS12, 32, 0, 16, 16, 20, RecordModeCBC},
		{0xC00C, tls.VersionTLS12, 16, 0, 16, 16, 20, RecordModeCBC},
		{0xC00D, tls.VersionTLS12, 32, 0, 16, 16, 20, RecordModeCBC},
		{0xC00E, tls.VersionTLS12, 16, 0, 16, 16, 20, RecordModeCBC},
		{0xC00F, tls.VersionTLS12, 32, 0, 16, 16, 20, RecordModeCBC},
		{0x003C, tls.VersionTLS12, 16, 0, 16, 16, 32, RecordModeCBC},
		{0x003D, tls.VersionTLS12, 32, 0, 16, 16, 32, RecordModeCBC},
		{0x0067, tls.VersionTLS12, 16, 0, 16, 16, 32, RecordModeCBC},
		{0x006B, tls.VersionTLS12, 32, 0, 16, 16, 32, RecordModeCBC},
		{0xC025, tls.VersionTLS12, 16, 0, 16, 16, 32, RecordModeCBC},
		{0xC026, tls.VersionTLS12, 32, 0, 16, 16, 48, RecordModeCBC},
		{0xC029, tls.VersionTLS12, 16, 0, 16, 16, 32, RecordModeCBC},
		{0xC02A, tls.VersionTLS12, 32, 0, 16, 16, 48, RecordModeCBC},
		{0xCCA8, tls.VersionTLS12, 32, 12, 12, 0, 0, RecordModeChaCha20Poly1305},
		{0xCCA9, tls.VersionTLS12, 32, 12, 12, 0, 0, RecordModeChaCha20Poly1305},
		{0xCCAA, tls.VersionTLS12, 32, 12, 12, 0, 0, RecordModeChaCha20Poly1305},
		{0xCCAB, tls.VersionTLS12, 32, 12, 12, 0, 0, RecordModeChaCha20Poly1305},
		{0xCCAC, tls.VersionTLS12, 32, 12, 12, 0, 0, RecordModeChaCha20Poly1305},
		{0xCCAD, tls.VersionTLS12, 32, 12, 12, 0, 0, RecordModeChaCha20Poly1305},
		{0xCCAE, tls.VersionTLS12, 32, 12, 12, 0, 0, RecordModeChaCha20Poly1305},
		{0xC09C, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeCCM},
		{0xC09D, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeCCM},
		{0xC09E, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeCCM},
		{0xC09F, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeCCM},
		{0xC0A0, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeCCM},
		{0xC0A1, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeCCM},
		{0xC0A2, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeCCM},
		{0xC0A3, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeCCM},
		{0xC0AC, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeCCM},
		{0xC0AD, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeCCM},
		{0xC0AE, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeCCM},
		{0xC0AF, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeCCM},
		{0xC0A4, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeCCM},
		{0xC0A5, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeCCM},
		{0xC0A6, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeCCM},
		{0xC0A7, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeCCM},
		{0xC0A8, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeCCM},
		{0xC0A9, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeCCM},
		{0xC0AA, tls.VersionTLS12, 16, 4, 4, 8, 0, RecordModeCCM},
		{0xC0AB, tls.VersionTLS12, 32, 4, 4, 8, 0, RecordModeCCM},
		{0x1301, tls.VersionTLS13, 16, 12, 12, 0, 0, RecordModeGCM},
		{0x1302, tls.VersionTLS13, 32, 12, 12, 0, 0, RecordModeGCM},
		{0x1303, tls.VersionTLS13, 32, 12, 12, 0, 0, RecordModeChaCha20Poly1305},
		{0x1304, tls.VersionTLS13, 16, 12, 12, 0, 0, RecordModeCCM},
		{0x1305, tls.VersionTLS13, 16, 12, 12, 0, 0, RecordModeCCM},
	}
	if len(cipherSuites) != len(tests) {
		t.Fatalf("registered suite count = %d, want %d", len(cipherSuites), len(tests))
	}
	for _, want := range tests {
		suite, ok := LookupCipherSuite(want.id)
		if !ok {
			t.Errorf("suite %04x missing", want.id)
			continue
		}
		if suite.ID != want.id || suite.Version != want.version || suite.KeyLen != want.keyLen ||
			suite.FixedIVLen != want.fixedIVLen || suite.IVLen != want.ivLen ||
			suite.ExplicitNonceLen != want.explicitNonceLen || suite.MACLen != want.macLen || suite.Mode != want.mode {
			t.Errorf("suite %04x parameters mismatch: %+v", want.id, suite)
		}
		wantTagLen := 16
		if want.mode == RecordModeCBC {
			wantTagLen = 0
		}
		// CCM_8 使用 8 字节认证标签。
		switch want.id {
		case 0xC0A0, 0xC0A1, 0xC0A2, 0xC0A3, 0xC0AE, 0xC0AF,
			0xC0A8, 0xC0A9, 0xC0AA, 0xC0AB, 0x1305:
			wantTagLen = 8
		}
		if suite.Name == "" || suite.PRFHash == 0 || suite.TagLen != wantTagLen {
			t.Errorf("suite %04x missing name/PRF/tag metadata or tag length", want.id)
		}
	}
	if _, ok := LookupCipherSuite(0xCCCC); ok {
		t.Fatal("unknown suite unexpectedly registered")
	}
}

func TestTLS12PRFSHA256FixedVector(t *testing.T) {
	secret := kdfTestSequentialBytes(48)
	clientRandom := bytes.Repeat([]byte{0x11}, 32)
	serverRandom := bytes.Repeat([]byte{0x22}, 32)
	seed := append(append([]byte(nil), serverRandom...), clientRandom...)

	got, err := prfSHA256(secret, "key expansion", seed, 104)
	if err != nil {
		t.Fatalf("prfSHA256() error = %v", err)
	}
	want := kdfTestDecodeHex(t, "777fce36a1935fafd1d581bf7cae5b316d887a941701fd4f91ee363690169efa3a5b370ca7e99fa97446b4f0d110f56dfeb7d04fc36e13f88366c815207b32d8c3b5644bcfa9fd2e7ca3c31b6c45373a6459c0e1a13bae4091b27333d6475f0d0de6cb71de17a3f3")
	if !bytes.Equal(got, want) {
		t.Fatalf("P_SHA256 output mismatch\n got: %x\nwant: %x", got, want)
	}
}

func TestTLS12PRFSHA384FixedVector(t *testing.T) {
	secret := kdfTestSequentialBytes(48)
	seed := bytes.Repeat([]byte{0x33}, 64)
	got, err := prfSHA384(secret, "key expansion", seed, 104)
	if err != nil {
		t.Fatalf("prfSHA384() error = %v", err)
	}
	// 独立按 RFC 5246 P_SHA384 递推计算的固定结果，覆盖超过一个 SHA-384 分组的输出。
	want := kdfTestDecodeHex(t, "0435ac8a41962a71b3836211655cd972733779691536244db15944c30c15bdf0c6d1e98f06b4e2b0d5659914c3521c09b9b2d615465658d157686730a867d0b1274d0fe6adae659fd5ebcf2573fa0b81bf7aedc110c1c913c9211589d11d59beb7ddbe46b1cf2847")
	if !bytes.Equal(got, want) {
		t.Fatalf("P_SHA384 output mismatch\n got: %x\nwant: %x", got, want)
	}
}

func TestDeriveTLS12KeyBlockCBC(t *testing.T) {
	suite, _ := LookupCipherSuite(0xC013)
	masterSecret := kdfTestSequentialBytes(48)
	clientRandom := bytes.Repeat([]byte{0x11}, 32)
	serverRandom := bytes.Repeat([]byte{0x22}, 32)

	block, err := deriveTLS12KeyBlock(suite, tls.VersionTLS12, masterSecret, clientRandom, serverRandom)
	if err != nil {
		t.Fatalf("deriveTLS12KeyBlock() error = %v", err)
	}
	// 完整 104 字节 key block 来自 TestTLS12PRFSHA256FixedVector 的同一 PRF 输入。
	material := kdfTestDecodeHex(t, "777fce36a1935fafd1d581bf7cae5b316d887a941701fd4f91ee363690169efa3a5b370ca7e99fa97446b4f0d110f56dfeb7d04fc36e13f88366c815207b32d8c3b5644bcfa9fd2e7ca3c31b6c45373a6459c0e1a13bae4091b27333d6475f0d0de6cb71de17a3f3")
	kdfTestAssertDirectionKey(t, "client", block.Client, material[0:20], material[40:56], material[72:88])
	kdfTestAssertDirectionKey(t, "server", block.Server, material[20:40], material[56:72], material[88:104])
}

func TestDeriveTLS12KeyBlockGCM(t *testing.T) {
	suite, _ := LookupCipherSuite(0xC02F)
	masterSecret := bytes.Repeat([]byte{0x42}, 48)
	clientRandom := bytes.Repeat([]byte{0x11}, 32)
	serverRandom := bytes.Repeat([]byte{0x22}, 32)
	block, err := deriveTLS12KeyBlock(suite, tls.VersionTLS12, masterSecret, clientRandom, serverRandom)
	if err != nil {
		t.Fatalf("deriveTLS12KeyBlock(GCM) error = %v", err)
	}
	if len(block.Client.MACKey) != 0 || len(block.Server.MACKey) != 0 {
		t.Fatal("GCM key block must not contain MAC keys")
	}
	if len(block.Client.Key) != 16 || len(block.Server.Key) != 16 ||
		len(block.Client.IV) != 4 || len(block.Server.IV) != 4 {
		t.Fatalf("unexpected GCM key/IV lengths: client=%d/%d server=%d/%d",
			len(block.Client.Key), len(block.Client.IV), len(block.Server.Key), len(block.Server.IV))
	}
	if bytes.Equal(block.Client.Key, block.Server.Key) || bytes.Equal(block.Client.IV, block.Server.IV) {
		t.Fatal("client and server key material must differ for fixed randoms")
	}
}

func TestDeriveTLS12KeyBlockRejectsBadInputs(t *testing.T) {
	suite, _ := LookupCipherSuite(0xC02F)
	if _, err := deriveTLS12KeyBlock(suite, tls.VersionTLS12, make([]byte, 47), make([]byte, 32), make([]byte, 32)); err == nil {
		t.Fatal("short master secret accepted")
	}
	if _, err := deriveTLS12KeyBlock(suite, tls.VersionTLS12, make([]byte, 48), make([]byte, 31), make([]byte, 32)); err == nil {
		t.Fatal("short client random accepted")
	}
	tls13Suite, _ := LookupCipherSuite(0x1301)
	if _, err := deriveTLS12KeyBlock(tls13Suite, tls.VersionTLS12, make([]byte, 48), make([]byte, 32), make([]byte, 32)); !errors.Is(err, errUnsupported) {
		t.Fatalf("TLS1.3 suite TLS1.2 derivation error = %v, want errUnsupported", err)
	}
}

func TestExpandLabelRFC8448TrafficKeys(t *testing.T) {
	// RFC 8448 / draft TLS 1.3 vectors: handshake traffic secret 派生的 key 与 IV。
	secret := kdfTestDecodeHex(t, "b67b7d690cc16c4e75e54213cb2d37b4e9c912bcded9105d42befd59d391ad38")
	suite, _ := LookupCipherSuite(0x1301)
	keys, err := deriveTrafficKeys(suite, secret)
	if err != nil {
		t.Fatalf("deriveTrafficKeys() error = %v", err)
	}
	wantKey := kdfTestDecodeHex(t, "3fce516009c21727d0f2e4e86ee403bc")
	wantIV := kdfTestDecodeHex(t, "5d313eb2671276ee13000b30")
	if !bytes.Equal(keys.Key, wantKey) {
		t.Fatalf("key = %x, want %x", keys.Key, wantKey)
	}
	if !bytes.Equal(keys.IV, wantIV) {
		t.Fatalf("iv = %x, want %x", keys.IV, wantIV)
	}
}

func TestDeriveTrafficKeysTLS13Lengths(t *testing.T) {
	secret := bytes.Repeat([]byte{0x66}, 32)
	for _, id := range []uint16{0x1301, 0x1302, 0x1303} {
		suite, _ := LookupCipherSuite(id)
		keys, err := deriveTrafficKeys(suite, secret)
		if err != nil {
			t.Fatalf("deriveTrafficKeys(%04x) error = %v", id, err)
		}
		if len(keys.Key) != suite.KeyLen || len(keys.IV) != 12 {
			t.Fatalf("suite %04x key/IV lengths = %d/%d, want %d/12", id, len(keys.Key), len(keys.IV), suite.KeyLen)
		}
	}

	tls12Suite, _ := LookupCipherSuite(0xC02F)
	if _, err := deriveTrafficKeys(tls12Suite, secret); !errors.Is(err, errUnsupported) {
		t.Fatalf("TLS1.2 suite TLS1.3 derivation error = %v, want errUnsupported", err)
	}
	tls13Suite, _ := LookupCipherSuite(0x1301)
	if _, err := deriveTrafficKeys(tls13Suite, nil); err == nil {
		t.Fatal("empty traffic secret accepted")
	}
}

func TestDeriveSecretLength(t *testing.T) {
	suite, _ := LookupCipherSuite(0x1301)
	secret := bytes.Repeat([]byte{0x77}, 32)
	transcript := bytes.Repeat([]byte{0x88}, 32)
	derived, err := deriveSecret(suite.hashFunc(), secret, tls13DerivedLabel, transcript)
	if err != nil {
		t.Fatalf("deriveSecret() error = %v", err)
	}
	if len(derived) != 32 {
		t.Fatalf("deriveSecret() length = %d, want 32", len(derived))
	}
}

func TestHKDFExpandMatchesXCrypto(t *testing.T) {
	// 固定输入下验证 expandLabel 的 info 编码可被标准 HKDF-Expand 复现。
	hashFunc := sha256.New
	secret := bytes.Repeat([]byte{0x91}, 32)
	context := bytes.Repeat([]byte{0x92}, 32)
	got, err := expandLabel(hashFunc, secret, "c hs traffic", context, 32)
	if err != nil {
		t.Fatalf("expandLabel() error = %v", err)
	}
	fullLabel := []byte("tls13 c hs traffic")
	info := []byte{0x00, 0x20, byte(len(fullLabel))}
	info = append(info, fullLabel...)
	info = append(info, byte(len(context)))
	info = append(info, context...)
	reader := hkdf.Expand(hashFunc, secret, info)
	want := make([]byte, 32)
	if _, err := reader.Read(want); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("expandLabel() mismatch\n got: %x\nwant: %x", got, want)
	}
}

// kdfTestAssertDirectionKey 校验一个方向的三段 key block 材料。
func kdfTestAssertDirectionKey(t *testing.T, name string, got DirectionKeyBlock, mac, key, iv []byte) {
	t.Helper()
	if !bytes.Equal(got.MACKey, mac) || !bytes.Equal(got.Key, key) || !bytes.Equal(got.IV, iv) {
		t.Fatalf("%s key block mismatch\nMAC: %x\nKey: %x\nIV: %x", name, got.MACKey, got.Key, got.IV)
	}
}

// kdfTestSequentialBytes 生成从 0 开始的固定字节序列。
func kdfTestSequentialBytes(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(i)
	}
	return out
}

// kdfTestDecodeHex 解码测试向量，非法输入直接终止测试。
func kdfTestDecodeHex(t *testing.T, text string) []byte {
	t.Helper()
	out, err := hex.DecodeString(text)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestDeriveTLS10KeyBlock 用固定输入覆盖 TLS1.0/1.1 的 MD5+SHA1 组合 PRF。
// 期望 key block 由独立的 Node.js/OpenSSL 实现按 RFC 2246 第 5 节计算后固化。
func TestDeriveTLS10KeyBlock(t *testing.T) {
	suite, ok := LookupCipherSuite(0x0039) // TLS_DHE_RSA_WITH_AES_256_CBC_SHA
	if !ok {
		t.Fatal("suite 0x0039 is not registered")
	}
	masterSecret := kdfTestSequentialBytes(48)
	clientRandom := bytes.Repeat([]byte{0x11}, 32)
	serverRandom := bytes.Repeat([]byte{0x22}, 32)
	want := kdfTestDecodeHex(t, "8c2ae6228a150a0708c21e9e46c025d27f9eb725af1182ec41e40a6bc246dd308cd8411562d1fd0cb0e27778a933625f2a1eca984461cf94687adb610e52991d6d628018e01f3c26b53ec86acad3da53741d98f51ff157de4d3b95bd1c0a8827b1f5e0089de6f694d9fca28b10ed1cc9eecbc34a22467a9c67937f40c7a3df2ee59116d494653168")

	for _, version := range []uint16{tls.VersionTLS10, tls.VersionTLS11} {
		block, err := deriveTLS12KeyBlock(suite, version, masterSecret, clientRandom, serverRandom)
		if err != nil {
			t.Fatalf("derive TLS1.0/1.1 key block error = %v", err)
		}
		var material []byte
		material = append(material, block.Client.MACKey...)
		material = append(material, block.Server.MACKey...)
		material = append(material, block.Client.Key...)
		material = append(material, block.Server.Key...)
		material = append(material, block.Client.IV...)
		material = append(material, block.Server.IV...)
		if !bytes.Equal(material, want) {
			t.Fatalf("version 0x%04x key block mismatch\n got: %x\nwant: %x", version, material, want)
		}
	}

	// TLS1.0/1.1 只允许 CBC 套件，AEAD 套件必须被拒绝。
	gcmSuite, _ := LookupCipherSuite(0xC02F)
	if _, err := deriveTLS12KeyBlock(gcmSuite, tls.VersionTLS10, masterSecret, clientRandom, serverRandom); !errors.Is(err, errUnsupported) {
		t.Fatalf("GCM suite TLS1.0 derivation error = %v, want errUnsupported", err)
	}
	if _, err := deriveTLS12KeyBlock(suite, 0x0300, masterSecret, clientRandom, serverRandom); !errors.Is(err, errUnsupported) {
		t.Fatalf("SSL3.0 derivation error = %v, want errUnsupported", err)
	}
}
