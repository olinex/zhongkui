package decrypt

import (
	"crypto"
	"crypto/tls"
	"hash"
)

// RecordMode 表示 TLS 记录采用的对称保护形态。
type RecordMode uint8

const (
	// RecordModeUnknown 是未登记的记录形态。
	RecordModeUnknown RecordMode = iota
	// RecordModeGCM 表示 TLS1.2 AES-GCM，每条记录带 8 字节显式 nonce。
	RecordModeGCM
	// RecordModeCBC 表示 AES-CBC，每条记录带 16 字节显式 IV、MAC 与填充。
	RecordModeCBC
	// RecordModeChaCha20Poly1305 表示 TLS1.2/TLS1.3 ChaCha20-Poly1305。
	RecordModeChaCha20Poly1305
	// RecordModeCCM 表示 TLS1.2/TLS1.3 AES-CCM（RFC 3610），TLS1.2 每条记录带 8 字节显式 nonce。
	RecordModeCCM
)

// CipherSuite 描述采集侧记录解密所需的套件参数。
// TLS1.2 的 PRFHash 用于 PRF，MACHash 用于 CBC 记录 HMAC；TLS1.3 的 PRFHash 用于 HKDF。
type CipherSuite struct {
	// ID 是线协议中的两字节密码套件编号。
	ID uint16
	// Name 是便于日志和测试定位的标准套件名称，不包含密钥材料。
	Name string
	// Version 是套件适用的 TLS 版本，取 tls.VersionTLS12 或 tls.VersionTLS13。
	Version uint16
	// KeyLen 是每个方向的加密密钥长度，单位为字节。
	KeyLen int
	// FixedIVLen 是 AEAD 的隐式 nonce/salt 长度；TLS1.2 CBC 为 0。
	FixedIVLen int
	// IVLen 是 key block 中每个方向 write_IV 的长度；TLS1.3 为记录 nonce 的静态 IV 长度。
	IVLen int
	// ExplicitNonceLen 是每条 TLS1.2 记录显式携带的 nonce 或 IV 长度；TLS1.3 为 0。
	ExplicitNonceLen int
	// MACLen 是 CBC 记录 HMAC 的输出长度；AEAD 套件为 0。
	MACLen int
	// MACHash 是 CBC 记录 HMAC 使用的哈希；AEAD 套件为 crypto.Hash(0)。
	MACHash crypto.Hash
	// PRFHash 是 TLS1.2 PRF 或 TLS1.3 HKDF 使用的哈希。
	PRFHash crypto.Hash
	// TagLen 是 AEAD 认证标签长度；CBC 套件为 0。
	TagLen int
	// Mode 是记录解密形态。
	Mode RecordMode
}

// cipherSuites 是本包支持的全部 TLS1.2/TLS1.3 套件，查找时只读。
var cipherSuites = map[uint16]CipherSuite{
	0xC02F: {
		ID: 0xC02F, Name: "TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeGCM,
	},
	0xC02B: {
		ID: 0xC02B, Name: "TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeGCM,
	},
	0xC030: {
		ID: 0xC030, Name: "TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA384, TagLen: 16, Mode: RecordModeGCM,
	},
	0xC02C: {
		ID: 0xC02C, Name: "TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA384, TagLen: 16, Mode: RecordModeGCM,
	},
	0xC013: {
		ID: 0xC013, Name: "TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC009: {
		ID: 0xC009, Name: "TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC014: {
		ID: 0xC014, Name: "TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC00A: {
		ID: 0xC00A, Name: "TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC027: {
		ID: 0xC027, Name: "TLS_ECDHE_RSA_WITH_AES_128_CBC_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 32, MACHash: crypto.SHA256, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC023: {
		ID: 0xC023, Name: "TLS_ECDHE_ECDSA_WITH_AES_128_CBC_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 32, MACHash: crypto.SHA256, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC028: {
		ID: 0xC028, Name: "TLS_ECDHE_RSA_WITH_AES_256_CBC_SHA384", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 48, MACHash: crypto.SHA384, PRFHash: crypto.SHA384, Mode: RecordModeCBC,
	},
	0xC024: {
		ID: 0xC024, Name: "TLS_ECDHE_ECDSA_WITH_AES_256_CBC_SHA384", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 48, MACHash: crypto.SHA384, PRFHash: crypto.SHA384, Mode: RecordModeCBC,
	},

	// 以下 TLS1.2 套件覆盖 RSA、DHE 与静态 ECDH 密钥交换。keylog 直接提供
	// master secret，解密不需要实现密钥交换本身，因此只需登记记录保护参数。
	0x009C: {
		ID: 0x009C, Name: "TLS_RSA_WITH_AES_128_GCM_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeGCM,
	},
	0x009D: {
		ID: 0x009D, Name: "TLS_RSA_WITH_AES_256_GCM_SHA384", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA384, TagLen: 16, Mode: RecordModeGCM,
	},
	0x009E: {
		ID: 0x009E, Name: "TLS_DHE_RSA_WITH_AES_128_GCM_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeGCM,
	},
	0x009F: {
		ID: 0x009F, Name: "TLS_DHE_RSA_WITH_AES_256_GCM_SHA384", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA384, TagLen: 16, Mode: RecordModeGCM,
	},
	0xC02D: {
		ID: 0xC02D, Name: "TLS_ECDH_ECDSA_WITH_AES_128_GCM_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeGCM,
	},
	0xC02E: {
		ID: 0xC02E, Name: "TLS_ECDH_ECDSA_WITH_AES_256_GCM_SHA384", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA384, TagLen: 16, Mode: RecordModeGCM,
	},
	0xC031: {
		ID: 0xC031, Name: "TLS_ECDH_RSA_WITH_AES_128_GCM_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeGCM,
	},
	0xC032: {
		ID: 0xC032, Name: "TLS_ECDH_RSA_WITH_AES_256_GCM_SHA384", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA384, TagLen: 16, Mode: RecordModeGCM,
	},
	0x002F: {
		ID: 0x002F, Name: "TLS_RSA_WITH_AES_128_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0x0035: {
		ID: 0x0035, Name: "TLS_RSA_WITH_AES_256_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0x0033: {
		ID: 0x0033, Name: "TLS_DHE_RSA_WITH_AES_128_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0x0039: {
		ID: 0x0039, Name: "TLS_DHE_RSA_WITH_AES_256_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC00C: {
		ID: 0xC00C, Name: "TLS_ECDH_ECDSA_WITH_AES_128_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC00D: {
		ID: 0xC00D, Name: "TLS_ECDH_ECDSA_WITH_AES_256_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC00E: {
		ID: 0xC00E, Name: "TLS_ECDH_RSA_WITH_AES_128_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC00F: {
		ID: 0xC00F, Name: "TLS_ECDH_RSA_WITH_AES_256_CBC_SHA", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 20, MACHash: crypto.SHA1, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0x003C: {
		ID: 0x003C, Name: "TLS_RSA_WITH_AES_128_CBC_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 32, MACHash: crypto.SHA256, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0x003D: {
		ID: 0x003D, Name: "TLS_RSA_WITH_AES_256_CBC_SHA256", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 32, MACHash: crypto.SHA256, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0x0067: {
		ID: 0x0067, Name: "TLS_DHE_RSA_WITH_AES_128_CBC_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 32, MACHash: crypto.SHA256, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0x006B: {
		ID: 0x006B, Name: "TLS_DHE_RSA_WITH_AES_256_CBC_SHA256", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 32, MACHash: crypto.SHA256, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC025: {
		ID: 0xC025, Name: "TLS_ECDH_ECDSA_WITH_AES_128_CBC_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 32, MACHash: crypto.SHA256, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC026: {
		ID: 0xC026, Name: "TLS_ECDH_ECDSA_WITH_AES_256_CBC_SHA384", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 48, MACHash: crypto.SHA384, PRFHash: crypto.SHA384, Mode: RecordModeCBC,
	},
	0xC029: {
		ID: 0xC029, Name: "TLS_ECDH_RSA_WITH_AES_128_CBC_SHA256", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 32, MACHash: crypto.SHA256, PRFHash: crypto.SHA256, Mode: RecordModeCBC,
	},
	0xC02A: {
		ID: 0xC02A, Name: "TLS_ECDH_RSA_WITH_AES_256_CBC_SHA384", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 0, IVLen: 16, ExplicitNonceLen: 16,
		MACLen: 48, MACHash: crypto.SHA384, PRFHash: crypto.SHA384, Mode: RecordModeCBC,
	},

	// TLS1.2 ChaCha20-Poly1305（RFC 7905）：12 字节 write_IV 与 8 字节序号异或生成 nonce，
	// 记录体不含显式 nonce。
	0xCCA8: {
		ID: 0xCCA8, Name: "TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 12, IVLen: 12, ExplicitNonceLen: 0,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeChaCha20Poly1305,
	},
	0xCCA9: {
		ID: 0xCCA9, Name: "TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 12, IVLen: 12, ExplicitNonceLen: 0,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeChaCha20Poly1305,
	},
	0xCCAA: {
		ID: 0xCCAA, Name: "TLS_DHE_RSA_WITH_CHACHA20_POLY1305_SHA256", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 12, IVLen: 12, ExplicitNonceLen: 0,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeChaCha20Poly1305,
	},
	// PSK 系列同样只需记录保护参数；keylog 中提供 master secret 时即可解密。
	0xCCAB: {
		ID: 0xCCAB, Name: "TLS_RSA_PSK_WITH_CHACHA20_POLY1305_SHA256", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 12, IVLen: 12, ExplicitNonceLen: 0,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeChaCha20Poly1305,
	},
	0xCCAC: {
		ID: 0xCCAC, Name: "TLS_ECDHE_PSK_WITH_CHACHA20_POLY1305_SHA256", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 12, IVLen: 12, ExplicitNonceLen: 0,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeChaCha20Poly1305,
	},
	0xCCAD: {
		ID: 0xCCAD, Name: "TLS_DHE_PSK_WITH_CHACHA20_POLY1305_SHA256", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 12, IVLen: 12, ExplicitNonceLen: 0,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeChaCha20Poly1305,
	},
	0xCCAE: {
		ID: 0xCCAE, Name: "TLS_PSK_WITH_CHACHA20_POLY1305_SHA256", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 12, IVLen: 12, ExplicitNonceLen: 0,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeChaCha20Poly1305,
	},

	// TLS1.2 AES-CCM（RFC 6655、RFC 7251）：4 字节固定 salt 与 8 字节显式 nonce 拼接为
	// 12 字节 CCM nonce；标签长度 16 或 8，PRF 固定为 SHA-256。
	0xC09C: {
		ID: 0xC09C, Name: "TLS_RSA_WITH_AES_128_CCM", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeCCM,
	},
	0xC09D: {
		ID: 0xC09D, Name: "TLS_RSA_WITH_AES_256_CCM", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeCCM,
	},
	0xC09E: {
		ID: 0xC09E, Name: "TLS_DHE_RSA_WITH_AES_128_CCM", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeCCM,
	},
	0xC09F: {
		ID: 0xC09F, Name: "TLS_DHE_RSA_WITH_AES_256_CCM", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeCCM,
	},
	0xC0A0: {
		ID: 0xC0A0, Name: "TLS_RSA_WITH_AES_128_CCM_8", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 8, Mode: RecordModeCCM,
	},
	0xC0A1: {
		ID: 0xC0A1, Name: "TLS_RSA_WITH_AES_256_CCM_8", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 8, Mode: RecordModeCCM,
	},
	0xC0A2: {
		ID: 0xC0A2, Name: "TLS_DHE_RSA_WITH_AES_128_CCM_8", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 8, Mode: RecordModeCCM,
	},
	0xC0A3: {
		ID: 0xC0A3, Name: "TLS_DHE_RSA_WITH_AES_256_CCM_8", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 8, Mode: RecordModeCCM,
	},
	0xC0AC: {
		ID: 0xC0AC, Name: "TLS_ECDHE_ECDSA_WITH_AES_128_CCM", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeCCM,
	},
	0xC0AD: {
		ID: 0xC0AD, Name: "TLS_ECDHE_ECDSA_WITH_AES_256_CCM", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeCCM,
	},
	0xC0AE: {
		ID: 0xC0AE, Name: "TLS_ECDHE_ECDSA_WITH_AES_128_CCM_8", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 8, Mode: RecordModeCCM,
	},
	0xC0AF: {
		ID: 0xC0AF, Name: "TLS_ECDHE_ECDSA_WITH_AES_256_CCM_8", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 8, Mode: RecordModeCCM,
	},
	// PSK 家族的 CCM 套件使用相同的记录保护参数；keylog 提供 master secret 即可解密。
	0xC0A4: {
		ID: 0xC0A4, Name: "TLS_PSK_WITH_AES_128_CCM", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeCCM,
	},
	0xC0A5: {
		ID: 0xC0A5, Name: "TLS_PSK_WITH_AES_256_CCM", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeCCM,
	},
	0xC0A6: {
		ID: 0xC0A6, Name: "TLS_DHE_PSK_WITH_AES_128_CCM", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeCCM,
	},
	0xC0A7: {
		ID: 0xC0A7, Name: "TLS_DHE_PSK_WITH_AES_256_CCM", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 16, Mode: RecordModeCCM,
	},
	0xC0A8: {
		ID: 0xC0A8, Name: "TLS_PSK_WITH_AES_128_CCM_8", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 8, Mode: RecordModeCCM,
	},
	0xC0A9: {
		ID: 0xC0A9, Name: "TLS_PSK_WITH_AES_256_CCM_8", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 8, Mode: RecordModeCCM,
	},
	0xC0AA: {
		ID: 0xC0AA, Name: "TLS_DHE_PSK_WITH_AES_128_CCM_8", Version: tls.VersionTLS12,
		KeyLen: 16, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 8, Mode: RecordModeCCM,
	},
	0xC0AB: {
		ID: 0xC0AB, Name: "TLS_DHE_PSK_WITH_AES_256_CCM_8", Version: tls.VersionTLS12,
		KeyLen: 32, FixedIVLen: 4, IVLen: 4, ExplicitNonceLen: 8,
		PRFHash: crypto.SHA256, TagLen: 8, Mode: RecordModeCCM,
	},
	0x1301: {
		ID: 0x1301, Name: "TLS_AES_128_GCM_SHA256", Version: tls.VersionTLS13,
		KeyLen: 16, FixedIVLen: 12, IVLen: 12, PRFHash: crypto.SHA256,
		TagLen: 16, Mode: RecordModeGCM,
	},
	0x1302: {
		ID: 0x1302, Name: "TLS_AES_256_GCM_SHA384", Version: tls.VersionTLS13,
		KeyLen: 32, FixedIVLen: 12, IVLen: 12, PRFHash: crypto.SHA384,
		TagLen: 16, Mode: RecordModeGCM,
	},
	0x1303: {
		ID: 0x1303, Name: "TLS_CHACHA20_POLY1305_SHA256", Version: tls.VersionTLS13,
		KeyLen: 32, FixedIVLen: 12, IVLen: 12, PRFHash: crypto.SHA256,
		TagLen: 16, Mode: RecordModeChaCha20Poly1305,
	},
	0x1304: {
		ID: 0x1304, Name: "TLS_AES_128_CCM_SHA256", Version: tls.VersionTLS13,
		KeyLen: 16, FixedIVLen: 12, IVLen: 12, PRFHash: crypto.SHA256,
		TagLen: 16, Mode: RecordModeCCM,
	},
	0x1305: {
		ID: 0x1305, Name: "TLS_AES_128_CCM_8_SHA256", Version: tls.VersionTLS13,
		KeyLen: 16, FixedIVLen: 12, IVLen: 12, PRFHash: crypto.SHA256,
		TagLen: 8, Mode: RecordModeCCM,
	},
}

// LookupCipherSuite 按线协议套件编号返回登记参数。
// 返回值是登记表的副本，调用方可安全读取或修改副本；未登记套件返回 false。
func LookupCipherSuite(id uint16) (*CipherSuite, bool) {
	suite, ok := cipherSuites[id]
	if !ok {
		return nil, false
	}
	return &suite, true
}

// hashFunc 返回套件 PRF/HKDF 使用的哈希构造函数。
func (s *CipherSuite) hashFunc() func() hash.Hash {
	if s == nil {
		return nil
	}
	return cryptoHashFunc(s.PRFHash)
}

// macHashFunc 返回 TLS1.2 CBC 记录 HMAC 使用的哈希构造函数；AEAD 套件返回 nil。
func (s *CipherSuite) macHashFunc() func() hash.Hash {
	if s == nil || s.MACHash == crypto.Hash(0) {
		return nil
	}
	return cryptoHashFunc(s.MACHash)
}
