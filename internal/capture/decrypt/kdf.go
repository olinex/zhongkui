package decrypt

import (
	"crypto"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/tls"
	"encoding/binary"
	"hash"
	"io"

	// 第三方
	"golang.org/x/crypto/hkdf"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// tls12MasterSecretLength 是 TLS1.2 master secret 的固定长度。
	tls12MasterSecretLength = 48
	// tls12KeyExpansionLabel 是 RFC 5246 key block 的 PRF 标签。
	tls12KeyExpansionLabel = "key expansion"
	// tls13KeyLabel 是 RFC 8446 traffic key 的 Expand-Label 标签。
	tls13KeyLabel = "key"
	// tls13IVLabel 是 RFC 8446 traffic IV 的 Expand-Label 标签。
	tls13IVLabel = "iv"
	// tls13DerivedLabel 是 RFC 8446 Derive-Secret 使用的标签。
	tls13DerivedLabel = "derived"
)

// DirectionKeyBlock 保存一个方向的 TLS1.2 记录保护密钥材料。
// GCM 的 MACKey 为空、IV 为 4 字节 salt；ChaCha20-Poly1305 的 MACKey 为空、IV 为 12 字节；
// CBC 的 IV 为 16 字节，MACKey 用于记录 HMAC。
type DirectionKeyBlock struct {
	// MACKey 是该方向的 CBC 记录 HMAC 密钥，AEAD 时为空。
	MACKey []byte
	// Key 是该方向的对称加密密钥。
	Key []byte
	// IV 是 key block 切出的 write_IV；GCM 为 implicit salt，CBC 为初始/保留 IV 材料。
	IV []byte
}

// TLS12KeyBlock 保存按客户端、服务端方向切分后的 TLS1.2 key block。
type TLS12KeyBlock struct {
	// Client 是客户端发送方向的密钥材料。
	Client DirectionKeyBlock
	// Server 是服务端发送方向的密钥材料。
	Server DirectionKeyBlock
}

// TrafficKeys 是一条 TLS1.3 traffic secret 派生的记录密钥与静态 nonce。
type TrafficKeys struct {
	// Key 是 AEAD 密钥。
	Key []byte
	// IV 是 12 字节静态 IV，记录 nonce 由它与记录序号异或得到。
	IV []byte
}

// tls12PRF 实现 RFC 5246 P_hash；hashFunc 可为 SHA-256、SHA-384，也可用于 TLS1.0/1.1 的 MD5/SHA-1。
func tls12PRF(hashFunc func() hash.Hash, secret []byte, label string, seed []byte, length int) ([]byte, error) {
	if hashFunc == nil || length < 0 {
		return nil, errUnsupported
	}
	if length == 0 {
		return []byte{}, nil
	}

	labelAndSeed := make([]byte, 0, len(label)+len(seed))
	labelAndSeed = append(labelAndSeed, label...)
	labelAndSeed = append(labelAndSeed, seed...)

	// A(1) = HMAC(secret, label || seed)。
	a := hmac.New(hashFunc, secret)
	_, _ = a.Write(labelAndSeed)
	aValue := a.Sum(nil)

	out := make([]byte, 0, length+hashFunc().Size())
	for len(out) < length {
		h := hmac.New(hashFunc, secret)
		_, _ = h.Write(aValue)
		_, _ = h.Write(labelAndSeed)
		out = h.Sum(out)

		// A(i+1) = HMAC(secret, A(i))。
		h.Reset()
		_, _ = h.Write(aValue)
		aValue = h.Sum(aValue[:0])
	}
	return out[:length], nil
}

// prfSHA256 使用 SHA-256 执行 TLS1.2 P_SHA256。
func prfSHA256(secret []byte, label string, seed []byte, length int) ([]byte, error) {
	return tls12PRF(sha256.New, secret, label, seed, length)
}

// prfSHA384 使用 SHA-384 执行 TLS1.2 P_SHA384。
func prfSHA384(secret []byte, label string, seed []byte, length int) ([]byte, error) {
	return tls12PRF(sha512.New384, secret, label, seed, length)
}

// tls10PRF 实现 TLS1.0/1.1 PRF（RFC 2246 第 5 节）：把密钥材料等分为两半，
// 分别运行 P_MD5 与 P_SHA1 后逐字节异或。
func tls10PRF(secret []byte, label string, seed []byte, length int) ([]byte, error) {
	if len(secret) < 2 || length < 0 {
		return nil, errUnsupported
	}
	half := (len(secret) + 1) / 2
	md5Part, err := tls12PRF(md5.New, secret[:half], label, seed, length)
	if err != nil {
		return nil, err
	}
	sha1Part, err := tls12PRF(sha1.New, secret[len(secret)-half:], label, seed, length)
	if err != nil {
		return nil, err
	}
	for i := range md5Part {
		md5Part[i] ^= sha1Part[i]
	}
	return md5Part, nil
}

// prfForSuite 返回套件在指定协商版本下使用的 PRF。
// TLS1.0/1.1 固定使用 MD5+SHA1 组合 PRF；TLS1.2 依据套件登记的 PRFHash 选择。
func prfForSuite(suite *CipherSuite, version uint16) (func([]byte, string, []byte, int) ([]byte, error), error) {
	if suite == nil || suite.Version != tls.VersionTLS12 {
		return nil, errUnsupported
	}
	if version < tlsVersion12 {
		return tls10PRF, nil
	}
	switch suite.PRFHash {
	case crypto.SHA256:
		return prfSHA256, nil
	case crypto.SHA384:
		return prfSHA384, nil
	default:
		return nil, errUnsupported
	}
}

// deriveTLS12KeyBlock 根据协商版本、master secret、client random 和 server random 生成并切分 key block。
// key expansion 的 seed 顺序为 server_random || client_random；切分顺序为 clientMAC、
// serverMAC、clientKey、serverKey、clientIV、serverIV。调用方必须先通过 suite 确认长度参数；
// GCM/CBC/CCM/ChaCha20-Poly1305 的记录保护参数差异由 suite 登记表描述。
// version 为 TLS1.0/1.1 时只允许 CBC 套件，并使用 MD5+SHA1 组合 PRF。
func deriveTLS12KeyBlock(suite *CipherSuite, version uint16, masterSecret, clientRandom, serverRandom []byte) (*TLS12KeyBlock, error) {
	if suite == nil || suite.Version != tls.VersionTLS12 {
		return nil, errUnsupported
	}
	if version < tlsVersion10 || version > tlsVersion12 {
		return nil, errUnsupported
	}
	if len(masterSecret) != tls12MasterSecretLength {
		return nil, errors.New("tlsdecrypt: invalid TLS1.2 master secret length")
	}
	if len(clientRandom) != clientRandomLength || len(serverRandom) != clientRandomLength {
		return nil, errors.New("tlsdecrypt: invalid TLS1.2 random length")
	}
	if suite.KeyLen <= 0 || suite.MACLen < 0 || suite.IVLen < 0 {
		return nil, errUnsupported
	}
	switch suite.Mode {
	case RecordModeGCM, RecordModeCCM:
		if suite.MACLen != 0 || suite.IVLen != suite.FixedIVLen {
			return nil, errUnsupported
		}
	case RecordModeCBC:
		if suite.MACLen == 0 || suite.IVLen != 16 || suite.ExplicitNonceLen != 16 {
			return nil, errUnsupported
		}
	case RecordModeChaCha20Poly1305:
		// TLS1.2 ChaCha20-Poly1305 使用 12 字节 write_IV，记录不带显式 nonce。
		if suite.MACLen != 0 || suite.IVLen != suite.FixedIVLen || suite.IVLen != 12 || suite.ExplicitNonceLen != 0 {
			return nil, errUnsupported
		}
	default:
		return nil, errUnsupported
	}
	if version < tlsVersion12 {
		// TLS1.0/1.1 只有 CBC 套件可用，AEAD 套件从 TLS1.2 起才有定义。
		if suite.Mode != RecordModeCBC {
			return nil, errUnsupported
		}
	}

	prf, err := prfForSuite(suite, version)
	if err != nil {
		return nil, err
	}
	seed := make([]byte, 0, len(serverRandom)+len(clientRandom))
	seed = append(seed, serverRandom...)
	seed = append(seed, clientRandom...)

	materialLength := 2 * (suite.MACLen + suite.KeyLen + suite.IVLen)
	material, err := prf(masterSecret, tls12KeyExpansionLabel, seed, materialLength)
	if err != nil {
		return nil, err
	}

	block := &TLS12KeyBlock{}
	offset := 0
	take := func(length int) []byte {
		value := append([]byte(nil), material[offset:offset+length]...)
		offset += length
		return value
	}
	block.Client.MACKey = take(suite.MACLen)
	block.Server.MACKey = take(suite.MACLen)
	block.Client.Key = take(suite.KeyLen)
	block.Server.Key = take(suite.KeyLen)
	block.Client.IV = take(suite.IVLen)
	block.Server.IV = take(suite.IVLen)
	return block, nil
}

// expandLabel 实现 RFC 8446 第 7.1 节的 HKDF-Expand-Label。
// info 编码为 length || "tls13 " || label 长度与内容 || context 长度与内容。
func expandLabel(hashFunc func() hash.Hash, secret []byte, label string, context []byte, length int) ([]byte, error) {
	if hashFunc == nil || length <= 0 || length > 255*hashFunc().Size() {
		return nil, errUnsupported
	}
	if len(label) > 255-len("tls13 ") || len(context) > 255 {
		return nil, errUnsupported
	}

	fullLabel := "tls13 " + label
	info := make([]byte, 2+1+len(fullLabel)+1+len(context))
	binary.BigEndian.PutUint16(info[0:2], uint16(length))
	info[2] = byte(len(fullLabel))
	copy(info[3:], fullLabel)
	offset := 3 + len(fullLabel)
	info[offset] = byte(len(context))
	copy(info[offset+1:], context)

	reader := hkdf.Expand(hashFunc, secret, info)
	out := make([]byte, length)
	if _, err := io.ReadFull(reader, out); err != nil {
		return nil, errors.WithStack(err)
	}
	return out, nil
}

// deriveSecret 实现 RFC 8446 的 Derive-Secret(Secret, Label, Messages)。
// transcriptHash 是握手消息转录哈希；传 nil 时使用空转录的哈希。
func deriveSecret(hashFunc func() hash.Hash, secret []byte, label string, transcriptHash []byte) ([]byte, error) {
	if hashFunc == nil {
		return nil, errUnsupported
	}
	if transcriptHash == nil {
		h := hashFunc()
		transcriptHash = h.Sum(nil)
	}
	return expandLabel(hashFunc, secret, label, transcriptHash, hashFunc().Size())
}

// deriveTrafficKeys 根据 TLS1.3 套件从 traffic secret 派生 key 与 12 字节 IV。
func deriveTrafficKeys(suite *CipherSuite, trafficSecret []byte) (*TrafficKeys, error) {
	if suite == nil || suite.Version != tls.VersionTLS13 {
		return nil, errUnsupported
	}
	if len(trafficSecret) == 0 {
		return nil, errors.New("tlsdecrypt: empty TLS1.3 traffic secret")
	}
	hashFunc := suite.hashFunc()
	if hashFunc == nil {
		return nil, errUnsupported
	}
	key, err := expandLabel(hashFunc, trafficSecret, tls13KeyLabel, nil, suite.KeyLen)
	if err != nil {
		return nil, err
	}
	iv, err := expandLabel(hashFunc, trafficSecret, tls13IVLabel, nil, 12)
	if err != nil {
		return nil, err
	}
	return &TrafficKeys{Key: key, IV: iv}, nil
}

// cryptoHashFunc 将登记的 crypto.Hash 映射为哈希构造函数。
// 仅允许本包使用的 SHA-1、SHA-256 和 SHA-384，避免调用未链接的哈希实现。
func cryptoHashFunc(id crypto.Hash) func() hash.Hash {
	switch id {
	case crypto.SHA1:
		return sha1.New
	case crypto.SHA256:
		return sha256.New
	case crypto.SHA384:
		return sha512.New384
	default:
		return nil
	}
}
