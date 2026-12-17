package decrypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/tls"
	"encoding/binary"

	// 第三方
	"golang.org/x/crypto/chacha20poly1305"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// tls12SequenceLength 是记录序号在 AAD/MAC 输入中的固定长度。
	tls12SequenceLength = 8
	// tls12CompatibleRecordVersion 是部分实现用于 TLS1.2 记录的兼容版本 0x0301。
	tls12CompatibleRecordVersion = tls.VersionTLS10
)

// tls12Direction 保存 TLS1.0~1.2 单方向的 CCS 状态、序号和密钥。
type tls12Direction struct {
	// keys 是该方向的记录保护密钥；尚未收到 CCS 时也只用于加密 epoch。
	keys DirectionKeyBlock
	// suite 是该方向所属连接的套件参数。
	suite *CipherSuite
	// version 是该连接的协商版本，决定 CBC 的 IV 形式与 PRF。
	version uint16
	// encryptThenMAC 表示双方协商了 CBC encrypt-then-MAC（RFC 7366）。
	encryptThenMAC bool
	// implicitIV 是 TLS1.0 CBC 跨记录链式使用的 IV，初值为 key block 的 write_IV。
	implicitIV []byte
	// encrypted 表示本方向已经收到 CCS，后续记录均受保护。
	encrypted bool
	// sequence 是当前加密记录序号，CCS 本身不占序号。
	sequence uint64
}

// tls12State 保存一个 TLS1.0~1.2 连接的两个发送方向。
type tls12State struct {
	// client 是客户端发送方向状态。
	client tls12Direction
	// server 是服务端发送方向状态。
	server tls12Direction
}

// newTLS12State 根据 master secret 和双方 random 派生两个方向的记录密钥。
func newTLS12State(info *tlsHandshakeInfo, keys *KeyLog, suite *CipherSuite) (*tls12State, error) {
	masterSecret, ok := keys.masterSecret(info.clientRandom[:])
	if !ok {
		return nil, errors.Wrapf(errNeedMore, "missing TLS1.2 CLIENT_RANDOM master secret")
	}
	block, err := deriveTLS12KeyBlock(suite, info.version, masterSecret, info.clientRandom[:], info.serverRandom[:])
	if err != nil {
		return nil, err
	}
	return &tls12State{
		client: tls12Direction{
			keys:           block.Client,
			suite:          suite,
			version:        info.version,
			encryptThenMAC: info.encryptThenMAC,
			implicitIV:     append([]byte(nil), block.Client.IV...),
		},
		server: tls12Direction{
			keys:           block.Server,
			suite:          suite,
			version:        info.version,
			encryptThenMAC: info.encryptThenMAC,
			implicitIV:     append([]byte(nil), block.Server.IV...),
		},
	}, nil
}

// direction 返回指定发送方向的状态。
func (s *tls12State) direction(c2s bool) *tls12Direction {
	if c2s {
		return &s.client
	}
	return &s.server
}

// decryptRecord 处理一条 TLS1.2 原始记录，仅返回应用数据明文。
func (s *tls12State) decryptRecord(c2s bool, rec tlsRecord) ([]byte, error) {
	if s == nil {
		return nil, errors.New("tlsdecrypt: nil TLS1.2 state")
	}
	return s.direction(c2s).decryptRecord(rec)
}

// decryptRecord 处理本方向记录并维护 CCS 与加密序号状态。
func (d *tls12Direction) decryptRecord(rec tlsRecord) ([]byte, error) {
	if !d.encrypted {
		switch rec.contentType {
		case tlsRecordContentChangeCipherSpec:
			if len(rec.payload) != 1 || rec.payload[0] != 1 {
				return nil, errors.Wrapf(errBroken, "invalid TLS1.2 ChangeCipherSpec payload")
			}
			// CCS 是明文握手控制记录，本身不进入加密记录序号空间。
			d.encrypted = true
			d.sequence = 0
			return nil, nil
		case tlsRecordContentHandshake, tlsRecordContentAlert:
			// ServerHello、Certificate、Finished 等 CCS 前明文记录无需保留；
			// 明文 Finished 只可能出现在异常对端，忽略但不影响后续状态。
			return nil, nil
		case tlsRecordContentApplicationData:
			return nil, errors.Wrapf(errBroken, "TLS1.2 application data before ChangeCipherSpec")
		default:
			return nil, errors.Wrapf(errBroken, "invalid TLS1.2 plaintext record type 0x%02x", rec.contentType)
		}
	}

	if rec.contentType == tlsRecordContentChangeCipherSpec {
		// 初始 CCS 已在进入 encrypted 前消费；加密期再次出现明文 CCS 表示重协商。
		return nil, errors.Wrapf(errUnsupported, "TLS1.2 renegotiation is not supported")
	}

	plaintext, innerType, err := d.decryptEncrypted(rec)
	if err != nil {
		return nil, err
	}
	d.sequence++
	if innerType != tlsRecordContentApplicationData || len(plaintext) == 0 {
		return nil, nil
	}
	return plaintext, nil
}

// decryptEncrypted 解密并认证一条 TLS1.0~1.2 加密记录。
// 返回的 innerType 取自解密后内容；标准 TLS1.2 通常与外部记录类型一致。
func (d *tls12Direction) decryptEncrypted(rec tlsRecord) ([]byte, uint8, error) {
	if !d.acceptsRecordVersion(rec.version) {
		return nil, 0, errors.Wrapf(errBroken, "invalid TLS1.2 encrypted record version 0x%04x", rec.version)
	}
	if len(rec.payload) > maxTLSRecordPayload {
		return nil, 0, errors.Wrapf(errBroken, "encrypted TLS1.2 record too long")
	}

	switch d.suite.Mode {
	case RecordModeGCM:
		plaintext, err := d.decryptGCM(rec)
		return plaintext, rec.contentType, err
	case RecordModeCCM:
		plaintext, innerType, err := d.decryptCCM(rec)
		return plaintext, innerType, err
	case RecordModeCBC:
		return d.decryptCBC(rec)
	case RecordModeChaCha20Poly1305:
		return d.decryptChaCha20Poly1305(rec)
	default:
		return nil, 0, errUnsupported
	}
}

// acceptsRecordVersion 判断加密记录头版本是否可信。
// 正常记录使用协商版本；部分实现对 TLS1.2 首条加密记录沿用 0x0301 兼容版本。
func (d *tls12Direction) acceptsRecordVersion(version uint16) bool {
	if version == d.version {
		return true
	}
	return d.version == tlsVersion12 && version == tls12CompatibleRecordVersion
}

// decryptGCM 解密 TLS1.2 AES-GCM 记录。
// 记录体为 explicit_nonce(8) || ciphertext || tag(16)，AAD 使用外部记录头信息。
func (d *tls12Direction) decryptGCM(rec tlsRecord) ([]byte, error) {
	explicitLen := d.suite.ExplicitNonceLen
	tagLen := d.suite.TagLen
	if explicitLen != 8 || tagLen != 16 || len(d.keys.IV) != 4 {
		return nil, errUnsupported
	}
	if len(rec.payload) < explicitLen+tagLen {
		return nil, errors.Wrapf(errBroken, "short TLS1.2 GCM record")
	}

	block, err := aes.NewCipher(d.keys.Key)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if aead.NonceSize() != len(d.keys.IV)+explicitLen {
		return nil, errUnsupported
	}

	nonce := make([]byte, 0, aead.NonceSize())
	nonce = append(nonce, d.keys.IV...)
	nonce = append(nonce, rec.payload[:explicitLen]...)
	ciphertext := rec.payload[explicitLen:]
	plaintextLen := len(ciphertext) - tagLen
	aad := tls12RecordAAD(d.sequence, rec.contentType, rec.version, plaintextLen)

	plaintext, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, errors.Wrapf(errAuthFailed, "TLS1.2 GCM authentication failed")
	}
	return plaintext, nil
}

// decryptCCM 解密 TLS1.2 AES-CCM 记录（RFC 6655、RFC 7251）。
// 记录体为 explicit_nonce(8) || ciphertext || tag(16 或 8)，nonce = salt(4) || explicit(8)，
// AAD 使用外部记录头信息，与 AES-GCM 相同。
func (d *tls12Direction) decryptCCM(rec tlsRecord) ([]byte, uint8, error) {
	explicitLen := d.suite.ExplicitNonceLen
	tagLen := d.suite.TagLen
	if explicitLen != 8 || (tagLen != 16 && tagLen != 8) || len(d.keys.IV) != 4 {
		return nil, 0, errUnsupported
	}
	if len(rec.payload) < explicitLen+tagLen {
		return nil, 0, errors.Wrapf(errBroken, "short TLS1.2 CCM record")
	}

	aead, err := newCCM(d.keys.Key, tls13NonceLength, tagLen)
	if err != nil {
		return nil, 0, err
	}
	nonce := make([]byte, 0, aead.NonceSize())
	nonce = append(nonce, d.keys.IV...)
	nonce = append(nonce, rec.payload[:explicitLen]...)
	ciphertext := rec.payload[explicitLen:]
	plaintextLen := len(ciphertext) - tagLen
	aad := tls12RecordAAD(d.sequence, rec.contentType, rec.version, plaintextLen)

	plaintext, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, 0, errors.Wrapf(errAuthFailed, "TLS1.2 CCM authentication failed")
	}
	return plaintext, rec.contentType, nil
}

// decryptCBC 解密 TLS1.0~1.2 CBC 记录，校验 padding 与记录 HMAC。
// TLS1.1+ 每条记录携带 16 字节显式 IV，TLS1.0 使用上一记录末块作为 IV。
// 协商 encrypt-then-MAC 时 MAC 覆盖 TLSCiphertext.fragment；否则沿用 MAC-then-Encrypt。
// 返回去掉 MAC 后的明文以及记录外部的 content type。
func (d *tls12Direction) decryptCBC(rec tlsRecord) ([]byte, uint8, error) {
	explicitLen := d.suite.ExplicitNonceLen
	if d.version < tlsVersion11 {
		// TLS1.0 没有显式 IV，IV 由状态链式维护。
		explicitLen = 0
	}
	macLen := d.suite.MACLen
	if (explicitLen != 0 && explicitLen != aes.BlockSize) || macLen <= 0 || macLen > len(rec.payload) {
		return nil, 0, errUnsupported
	}
	if d.encryptThenMAC {
		return d.decryptCBCEncryptThenMAC(rec, explicitLen, macLen)
	}
	if len(rec.payload) < explicitLen+macLen+1 || (len(rec.payload)-explicitLen)%aes.BlockSize != 0 {
		return nil, 0, errors.Wrapf(errBroken, "invalid TLS1.2 CBC record length")
	}

	iv, ciphertext, err := d.splitCBCIV(rec.payload, explicitLen)
	if err != nil {
		return nil, 0, err
	}
	plain, err := d.cbcDecrypt(ciphertext, iv)
	if err != nil {
		return nil, 0, err
	}

	payloadLen, padOK := validateTLSCBCPadding(plain)
	if !padOK {
		return nil, 0, errors.Wrapf(errAuthFailed, "invalid TLS1.2 CBC padding")
	}
	if payloadLen < macLen {
		return nil, 0, errors.Wrapf(errBroken, "short TLS1.2 CBC MAC payload")
	}
	content := plain[:payloadLen-macLen]
	wantMAC := plain[payloadLen-macLen : payloadLen]
	aad := tls12RecordAAD(d.sequence, rec.contentType, rec.version, len(content))

	mac := hmac.New(d.suite.macHashFunc(), d.keys.MACKey)
	_, _ = mac.Write(aad)
	_, _ = mac.Write(content)
	gotMAC := mac.Sum(nil)
	if !hmac.Equal(gotMAC, wantMAC) {
		return nil, 0, errors.Wrapf(errAuthFailed, "TLS1.2 CBC authentication failed")
	}
	return content, rec.contentType, nil
}

// decryptCBCEncryptThenMAC 解密 RFC 7366 encrypt-then-MAC 记录。
// 记录体为 fragment || MAC，其中 fragment 按 RFC 5246 定义包含显式 IV 与密文。
// MAC 覆盖 fragment 而非明文，因此先验 MAC 再解密。
func (d *tls12Direction) decryptCBCEncryptThenMAC(rec tlsRecord, explicitLen, macLen int) ([]byte, uint8, error) {
	fragment := rec.payload[:len(rec.payload)-macLen]
	ciphertextLen := len(fragment) - explicitLen
	if ciphertextLen <= 0 || ciphertextLen%aes.BlockSize != 0 {
		return nil, 0, errors.Wrapf(errBroken, "invalid TLS1.2 CBC encrypt-then-MAC record length")
	}
	iv, ciphertext, err := d.splitCBCIV(fragment, explicitLen)
	if err != nil {
		return nil, 0, err
	}
	wantMAC := rec.payload[len(rec.payload)-macLen:]

	mac := hmac.New(d.suite.macHashFunc(), d.keys.MACKey)
	_, _ = mac.Write(tls12RecordAAD(d.sequence, rec.contentType, rec.version, len(fragment)))
	_, _ = mac.Write(fragment)
	if !hmac.Equal(mac.Sum(nil), wantMAC) {
		return nil, 0, errors.Wrapf(errAuthFailed, "TLS1.2 CBC encrypt-then-MAC authentication failed")
	}

	plain, err := d.cbcDecrypt(ciphertext, iv)
	if err != nil {
		return nil, 0, err
	}
	payloadLen, padOK := validateTLSCBCPadding(plain)
	if !padOK {
		// MAC 已通过而 padding 非法说明对端实现异常，不再作为认证失败处理。
		return nil, 0, errors.Wrapf(errBroken, "invalid TLS1.2 CBC encrypt-then-MAC padding")
	}
	return plain[:payloadLen], rec.contentType, nil
}

// splitCBCIV 按显式 IV 长度切出 IV 与密文；TLS1.0 返回链式维护的隐式 IV。
func (d *tls12Direction) splitCBCIV(payload []byte, explicitLen int) (iv, ciphertext []byte, err error) {
	if explicitLen > 0 {
		return payload[:explicitLen], payload[explicitLen:], nil
	}
	if len(d.implicitIV) != aes.BlockSize {
		return nil, nil, errors.Wrapf(errBroken, "missing TLS1.0 CBC implicit IV")
	}
	return d.implicitIV, payload, nil
}

// cbcDecrypt 用密钥解密一段 CBC 密文；TLS1.0 在成功后记录末块作为下一记录的 IV。
func (d *tls12Direction) cbcDecrypt(ciphertext, iv []byte) ([]byte, error) {
	block, err := aes.NewCipher(d.keys.Key)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	if len(ciphertext) == 0 || len(ciphertext)%block.BlockSize() != 0 || len(iv) != block.BlockSize() {
		return nil, errors.Wrapf(errBroken, "invalid TLS1.2 CBC ciphertext length")
	}

	plain := make([]byte, len(ciphertext))
	prev := iv
	for offset := 0; offset < len(ciphertext); offset += block.BlockSize() {
		block.Decrypt(plain[offset:offset+block.BlockSize()], ciphertext[offset:offset+block.BlockSize()])
		for i := 0; i < block.BlockSize(); i++ {
			plain[offset+i] ^= prev[i]
		}
		prev = ciphertext[offset : offset+block.BlockSize()]
	}
	if d.version < tlsVersion11 {
		// TLS1.0 用本记录最后一个密文块作为下一记录的 IV。
		d.implicitIV = append(d.implicitIV[:0], ciphertext[len(ciphertext)-block.BlockSize():]...)
	}
	return plain, nil
}

// validateTLSCBCPadding 按 TLS 记录格式检查 padding。
// 返回去掉 padding 与 padding_length 后的长度；格式非法时 ok 为 false。
func validateTLSCBCPadding(plain []byte) (payloadLen int, ok bool) {
	if len(plain) == 0 {
		return 0, false
	}
	padLen := int(plain[len(plain)-1])
	if padLen >= len(plain) {
		return 0, false
	}
	// 常量时间检查所有 padding 字节；即使首字节不符也遍历完整候选区间。
	var mismatch byte
	for i := len(plain) - padLen; i < len(plain); i++ {
		mismatch |= plain[i] ^ byte(padLen)
	}
	if mismatch != 0 {
		return 0, false
	}
	return len(plain) - padLen - 1, true
}

// decryptChaCha20Poly1305 解密 TLS1.2 ChaCha20-Poly1305 记录（RFC 7905）。
// 记录体为 ciphertext || tag(16)，nonce 由 12 字节 write_IV 与记录序号异或得到。
func (d *tls12Direction) decryptChaCha20Poly1305(rec tlsRecord) ([]byte, uint8, error) {
	if d.suite.ExplicitNonceLen != 0 || d.suite.TagLen != 16 || len(d.keys.IV) != tls13NonceLength {
		return nil, 0, errUnsupported
	}
	if len(rec.payload) < d.suite.TagLen {
		return nil, 0, errors.Wrapf(errBroken, "short TLS1.2 ChaCha20-Poly1305 record")
	}

	aead, err := chacha20poly1305.New(d.keys.Key)
	if err != nil {
		return nil, 0, errors.WithStack(err)
	}
	if aead.NonceSize() != len(d.keys.IV) || aead.Overhead() != d.suite.TagLen {
		return nil, 0, errUnsupported
	}

	nonce := tlsAEADNonce(d.keys.IV, d.sequence)
	aad := tls12RecordAAD(d.sequence, rec.contentType, rec.version, len(rec.payload)-d.suite.TagLen)
	plaintext, openErr := aead.Open(nil, nonce, rec.payload, aad)
	if openErr != nil {
		return nil, 0, errors.Wrapf(errAuthFailed, "TLS1.2 ChaCha20-Poly1305 authentication failed")
	}
	return plaintext, rec.contentType, nil
}

// tls12RecordAAD 构造 TLS1.2 AEAD additional_data 或 CBC MAC 的序列号头。
func tls12RecordAAD(sequence uint64, contentType uint8, version uint16, plaintextLen int) []byte {
	aad := make([]byte, tls12SequenceLength+5)
	binary.BigEndian.PutUint64(aad[0:8], sequence)
	aad[8] = contentType
	binary.BigEndian.PutUint16(aad[9:11], version)
	binary.BigEndian.PutUint16(aad[11:13], uint16(plaintextLen))
	return aad
}
