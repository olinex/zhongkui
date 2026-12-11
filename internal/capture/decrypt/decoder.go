package decrypt

import (
	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// tlsDecoder 按协商版本分派到 TLS1.0~1.2 或 TLS1.3 的单向记录状态机。
// 一个实例对应一条双向 TLS 连接，只由抓包协程串行调用，不加锁。
type tlsDecoder struct {
	// info 是探测阶段得到的随机数、套件与协商版本副本。
	info tlsHandshakeInfo
	// suite 是选中套件的只读登记参数副本。
	suite *CipherSuite
	// tls12 在 version 为 TLS1.0~1.2 时非空。
	tls12 *tls12State
	// tls13 在 version 为 TLS1.3 时非空。
	tls13 *tls13State
}

// newTLSDecoder 根据握手信息和 keylog 创建记录解码器。
//
// TLS1.0~1.2 需要 CLIENT_RANDOM 主密钥；TLS1.3 需要客户端/服务端 handshake traffic
// secret 以及客户端/服务端 traffic secret_0。所需条目尚未出现时返回包装 errNeedMore，
// 调用方可在 keylog 热加载后使用同一 info 重试。版本或套件不受支持时返回 errUnsupported。
func newTLSDecoder(info *tlsHandshakeInfo, keys *KeyLog) (*tlsDecoder, error) {
	if info == nil {
		return nil, errors.Wrapf(errBroken, "nil TLS handshake info")
	}
	suite, ok := LookupCipherSuite(info.suiteID)
	if !ok {
		return nil, errors.Wrapf(errUnsupported, "cipher suite 0x%04x is not supported", info.suiteID)
	}
	if !suiteMatchesVersion(suite, info.version) {
		return nil, errors.Wrapf(errUnsupported, "cipher suite 0x%04x does not match TLS version 0x%04x", info.suiteID, info.version)
	}

	decoder := &tlsDecoder{info: *info, suite: suite}
	switch info.version {
	case tlsVersion10, tlsVersion11, tlsVersion12:
		state, err := newTLS12State(info, keys, suite)
		if err != nil {
			return nil, err
		}
		decoder.tls12 = state
	case tlsVersion13:
		state, err := newTLS13State(info, keys, suite)
		if err != nil {
			return nil, err
		}
		decoder.tls13 = state
	default:
		return nil, errors.Wrapf(errUnsupported, "TLS version 0x%04x is not supported", info.version)
	}
	return decoder, nil
}

// decryptRecord 喂入一条已完整分帧的原始 TLS 记录。
//
// c2s 为 true 表示客户端发送方向。返回值只包含应用数据明文；握手、告警、CCS 和
// 空应用数据记录返回 nil。rec.payload 仅在调用期间有效，返回的明文使用独立分配的
// 缓冲区，不引用 rec.payload。认证失败、填充/MAC 错误或协议状态非法返回 errBroken；
// 套件、版本等能力缺口返回 errUnsupported。
func (d *tlsDecoder) decryptRecord(c2s bool, rec tlsRecord) ([]byte, error) {
	if d == nil {
		return nil, errors.New("tlsdecrypt: nil TLS decoder")
	}
	switch d.info.version {
	case tlsVersion10, tlsVersion11, tlsVersion12:
		return d.tls12.decryptRecord(c2s, rec)
	case tlsVersion13:
		return d.tls13.decryptRecord(c2s, rec)
	default:
		return nil, errUnsupported
	}
}
