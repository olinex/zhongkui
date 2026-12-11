package decrypt

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"

	// 第三方
	"golang.org/x/crypto/chacha20poly1305"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// tls13NonceLength 是 TLS1.3 静态 IV 与记录 nonce 的固定长度。
	tls13NonceLength = 12
	// tls13SequenceOffset 是 8 字节序号在 12 字节 nonce 中起始位置。
	tls13SequenceOffset = tls13NonceLength - 8
	// tls13RecordHeaderLength 是用于 AAD 的外部记录头长度。
	tls13RecordHeaderLength = 5
	// tls13TrafficUpdateLabel 是 KeyUpdate 滚动 traffic secret 的 HKDF 标签。
	tls13TrafficUpdateLabel = "traffic upd"
	// tls13MaxEarlySkipRecords 限制在缺少早期密钥时连续跳过不可解早期记录的条数。
	tls13MaxEarlySkipRecords = 2048
)

// tls13Epoch 表示单方向当前使用的流量密钥阶段。
type tls13Epoch uint8

const (
	// tls13EpochHandshake 表示使用 handshake traffic secret。
	tls13EpochHandshake tls13Epoch = iota + 1
	// tls13EpochApplication 表示 Finished 后使用 application traffic secret_0。
	tls13EpochApplication
)

// tls13Direction 保存 TLS1.3 单方向握手/app 以及可选早期数据 epoch 的 AEAD、序号与重组状态。
type tls13Direction struct {
	// suite 是该连接选中的 TLS1.3 套件。
	suite *CipherSuite
	// handshakeKeys 是 handshake traffic secret 派生的 key/iv。
	handshakeKeys *TrafficKeys
	// appKeys 是当前 application traffic secret 派生的 key/iv，KeyUpdate 后滚动更新。
	appKeys *TrafficKeys
	// handshakeAEAD 是 handshake epoch 的 AEAD。
	handshakeAEAD cipher.AEAD
	// appAEAD 是 app epoch 的 AEAD，KeyUpdate 后替换。
	appAEAD cipher.AEAD
	// appSecret 是当前 application traffic secret，KeyUpdate 时滚动更新。
	appSecret []byte

	// isClient 表示该方向是否客户端发送方向，0-RTT 跳过策略只对客户端生效。
	isClient bool
	// earlyKeys 是 0-RTT 早期数据 secret 派生的 key/iv。
	earlyKeys *TrafficKeys
	// earlyAEAD 是 0-RTT 早期数据 epoch 的 AEAD。
	earlyAEAD cipher.AEAD
	// earlySequence 是早期数据记录序号，与 handshake/app 序号相互独立。
	earlySequence uint64
	// earlyEnabled 表示早期密钥可用且服务端接受 0-RTT，可解密并输出早期数据。
	earlyEnabled bool
	// earlySkipAllowed 表示客户端尝试过 0-RTT，缺早期密钥时应跳过而不是中断。
	earlySkipAllowed bool
	// earlySkippedRecords 是已跳过的不可解早期记录数。
	earlySkippedRecords int

	// epoch 是下一条加密记录使用的密钥阶段。
	epoch tls13Epoch
	// sequence 是当前 epoch 的记录序号，CCS 和明文 Hello 不占序号。
	sequence uint64
	// encryptedStarted 表示本方向已经出现并成功解密首条加密记录。
	encryptedStarted bool
	// messages 跨记录重组 handshake 明文消息；app epoch 用于识别 KeyUpdate。
	messages handshakeMessageAssembler
}

// tls13State 保存一个 TLS1.3 连接的两个发送方向。
type tls13State struct {
	// client 是客户端发送方向状态。
	client tls13Direction
	// server 是服务端发送方向状态。
	server tls13Direction
}

// newTLS13State 从 keylog 中读取四个必需的 traffic secret 并创建两个方向的 AEAD。
// 任一 secret 尚未出现时返回 errNeedMore，调用方可在 keylog 热加载后整体重试。
// 客户端存在 CLIENT_EARLY_TRAFFIC_SECRET 且 ClientHello 声明 early_data 时，
// 额外启用 0-RTT 早期数据解密。
func newTLS13State(info *tlsHandshakeInfo, keys *KeyLog, suite *CipherSuite) (*tls13State, error) {
	random := info.clientRandom[:]
	clientHandshake, ok := keys.trafficSecret(random, labelClientHandshakeTrafficSecret)
	if !ok {
		return nil, errors.Wrapf(errNeedMore, "missing TLS1.3 client handshake traffic secret")
	}
	serverHandshake, ok := keys.trafficSecret(random, labelServerHandshakeTrafficSecret)
	if !ok {
		return nil, errors.Wrapf(errNeedMore, "missing TLS1.3 server handshake traffic secret")
	}
	clientApp, ok := keys.trafficSecret(random, labelClientTrafficSecret0)
	if !ok {
		return nil, errors.Wrapf(errNeedMore, "missing TLS1.3 client application traffic secret")
	}
	serverApp, ok := keys.trafficSecret(random, labelServerTrafficSecret0)
	if !ok {
		return nil, errors.Wrapf(errNeedMore, "missing TLS1.3 server application traffic secret")
	}

	client, err := newTLS13Direction(suite, clientHandshake, clientApp)
	if err != nil {
		return nil, err
	}
	server, err := newTLS13Direction(suite, serverHandshake, serverApp)
	if err != nil {
		return nil, err
	}
	client.isClient = true
	if info.earlyData {
		client.earlySkipAllowed = true
		// 部分服务端接受 0-RTT 但不在 ServerHello 回发 early_data 扩展，
		// 因此以 keylog 是否提供早期密钥作为是否解密的唯一依据。
		if earlySecret, ok := keys.trafficSecret(random, labelClientEarlyTrafficSecret); ok {
			earlyKeys, err := deriveTrafficKeys(suite, earlySecret)
			if err != nil {
				return nil, err
			}
			earlyAEAD, err := newTLS13AEAD(suite, earlyKeys)
			if err != nil {
				return nil, err
			}
			client.earlyKeys = earlyKeys
			client.earlyAEAD = earlyAEAD
			client.earlyEnabled = true
		}
	}
	return &tls13State{client: *client, server: *server}, nil
}

// newTLS13Direction 派生并构造单方向的 handshake/app AEAD。
func newTLS13Direction(suite *CipherSuite, handshakeSecret, appSecret []byte) (*tls13Direction, error) {
	handshakeKeys, err := deriveTrafficKeys(suite, handshakeSecret)
	if err != nil {
		return nil, err
	}
	appKeys, err := deriveTrafficKeys(suite, appSecret)
	if err != nil {
		return nil, err
	}
	handshakeAEAD, err := newTLS13AEAD(suite, handshakeKeys)
	if err != nil {
		return nil, err
	}
	appAEAD, err := newTLS13AEAD(suite, appKeys)
	if err != nil {
		return nil, err
	}
	return &tls13Direction{
		suite:            suite,
		handshakeKeys:    handshakeKeys,
		appKeys:          appKeys,
		handshakeAEAD:    handshakeAEAD,
		appAEAD:          appAEAD,
		appSecret:        append([]byte(nil), appSecret...),
		epoch:            tls13EpochHandshake,
		sequence:         0,
		encryptedStarted: false,
	}, nil
}

// newTLS13AEAD 按套件创建 AES-GCM、ChaCha20-Poly1305 或 AES-CCM AEAD。
func newTLS13AEAD(suite *CipherSuite, keys *TrafficKeys) (cipher.AEAD, error) {
	if len(keys.IV) != tls13NonceLength {
		return nil, errUnsupported
	}
	switch suite.Mode {
	case RecordModeGCM:
		block, err := aes.NewCipher(keys.Key)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		aead, err := cipher.NewGCM(block)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		if aead.NonceSize() != tls13NonceLength || aead.Overhead() != suite.TagLen {
			return nil, errUnsupported
		}
		return aead, nil
	case RecordModeCCM:
		// TLS1.3 CCM 使用 12 字节 nonce，标签长度由套件决定（16 或 8）。
		aead, err := newCCM(keys.Key, tls13NonceLength, suite.TagLen)
		if err != nil {
			return nil, err
		}
		if aead.NonceSize() != tls13NonceLength || aead.Overhead() != suite.TagLen {
			return nil, errUnsupported
		}
		return aead, nil
	case RecordModeChaCha20Poly1305:
		aead, err := chacha20poly1305.New(keys.Key)
		if err != nil {
			return nil, errors.WithStack(err)
		}
		if aead.NonceSize() != tls13NonceLength || aead.Overhead() != suite.TagLen {
			return nil, errUnsupported
		}
		return aead, nil
	default:
		return nil, errUnsupported
	}
}

// direction 返回指定发送方向的状态。
func (s *tls13State) direction(c2s bool) *tls13Direction {
	if c2s {
		return &s.client
	}
	return &s.server
}

// decryptRecord 处理一条 TLS1.3 原始记录，仅返回 app epoch 的应用数据明文。
func (s *tls13State) decryptRecord(c2s bool, rec tlsRecord) ([]byte, error) {
	if s == nil {
		return nil, errors.New("tlsdecrypt: nil TLS1.3 state")
	}
	return s.direction(c2s).decryptRecord(rec)
}

// decryptRecord 处理本方向的明文兼容记录、加密 handshake 记录和 app 记录。
func (d *tls13Direction) decryptRecord(rec tlsRecord) ([]byte, error) {
	// middlebox compatibility CCS 始终是明文且不占记录序号。
	// 个别实现可能在首条加密记录后仍发送明文 CCS，同样直接跳过。
	if rec.contentType == tlsRecordContentChangeCipherSpec {
		if len(rec.payload) != 1 || rec.payload[0] != 1 {
			return nil, errors.Wrapf(errBroken, "invalid TLS1.3 ChangeCipherSpec payload")
		}
		return nil, nil
	}

	if d.epoch == tls13EpochHandshake && !d.encryptedStarted {
		switch rec.contentType {
		case tlsRecordContentHandshake, tlsRecordContentAlert:
			// ClientHello、ServerHello 及首条加密记录前的明文告警无需解密。
			return nil, nil
		case tlsRecordContentApplicationData:
			// 首条加密记录之前的 application_data 可能是 0-RTT 早期数据，
			// 也可能已是 handshake 密钥保护的 Finished/EndOfEarlyData。
			return d.decryptPreHandshakeApplication(rec)
		default:
			return nil, errors.Wrapf(errBroken, "invalid TLS1.3 plaintext record type 0x%02x", rec.contentType)
		}
	}

	if rec.contentType != tlsRecordContentApplicationData {
		return nil, errors.Wrapf(errBroken, "unencrypted TLS1.3 record type 0x%02x after handshake", rec.contentType)
	}
	if rec.version != tlsVersion12 {
		return nil, errors.Wrapf(errBroken, "invalid TLS1.3 legacy record version 0x%04x", rec.version)
	}

	plaintext, innerType, err := d.decryptAEAD(rec)
	if err != nil {
		return nil, err
	}
	d.sequence++
	if d.epoch == tls13EpochHandshake {
		return d.handleHandshakePlaintext(innerType, plaintext)
	}
	return d.handleApplicationPlaintext(innerType, plaintext)
}

// decryptPreHandshakeApplication 处理首条 handshake 加密记录之前的 application_data。
// 优先尝试 0-RTT 早期密钥；失败后回退到 handshake 密钥，以覆盖 EndOfEarlyData/Finished。
// 若客户端尝试过 0-RTT 但 keylog 缺少早期密钥，则跳过不可解早期记录并继续后续握手。
func (d *tls13Direction) decryptPreHandshakeApplication(rec tlsRecord) ([]byte, error) {
	if rec.version != tlsVersion12 {
		return nil, errors.Wrapf(errBroken, "invalid TLS1.3 early record version 0x%04x", rec.version)
	}

	if d.earlyEnabled {
		plaintext, innerType, err := d.openEarlyRecord(rec)
		if err == nil {
			d.earlySequence++
			switch innerType {
			case tlsRecordContentApplicationData:
				if len(plaintext) == 0 {
					return nil, nil
				}
				return plaintext, nil
			case tlsRecordContentAlert:
				return nil, nil
			case tlsRecordContentHandshake:
				// 个别实现把 EndOfEarlyData 放在早期密钥下；忽略握手消息内容，
				// 不推进 handshake epoch 序号，后续 Finished 仍从序号 0 开始。
				return nil, nil
			default:
				return nil, errors.Wrapf(errBroken, "invalid TLS1.3 early data inner type 0x%02x", innerType)
			}
		}
		// 早期密钥已启用时失败通常意味着该记录已切换到 handshake 密钥，
		// 继续用 handshake AEAD 解密；两者都失败则按真实认证失败处理。
		return d.decryptHandshakeRecord(rec)
	}

	plaintext, err := d.decryptHandshakeRecord(rec)
	if err == nil {
		return plaintext, nil
	}
	if errors.Is(err, errAuthFailed) && d.earlySkipAllowed && d.isClient {
		d.earlySkippedRecords++
		if d.earlySkippedRecords > tls13MaxEarlySkipRecords {
			return nil, errors.Wrapf(errBroken, "too many undecryptable TLS1.3 early data records")
		}
		return nil, nil
	}
	return nil, err
}

// openEarlyRecord 使用 0-RTT 早期密钥解密一条记录。
func (d *tls13Direction) openEarlyRecord(rec tlsRecord) ([]byte, uint8, error) {
	if d.earlyAEAD == nil || d.earlyKeys == nil {
		return nil, 0, errUnsupported
	}
	if len(rec.payload) < d.earlyAEAD.Overhead()+1 {
		return nil, 0, errors.Wrapf(errBroken, "short TLS1.3 early data record")
	}
	nonce := tlsAEADNonce(d.earlyKeys.IV, d.earlySequence)
	opened, err := d.earlyAEAD.Open(nil, nonce, rec.payload, tls13RecordAAD(rec))
	if err != nil {
		return nil, 0, errors.Wrapf(errAuthFailed, "TLS1.3 early data authentication failed")
	}
	content, innerType, err := removeTLS13InnerPadding(opened)
	if err != nil {
		return nil, 0, err
	}
	return content, innerType, nil
}

// decryptHandshakeRecord 使用 handshake 密钥解密并推进 handshake epoch 状态。
func (d *tls13Direction) decryptHandshakeRecord(rec tlsRecord) ([]byte, error) {
	plaintext, innerType, err := d.decryptAEAD(rec)
	if err != nil {
		return nil, err
	}
	d.sequence++
	return d.handleHandshakePlaintext(innerType, plaintext)
}

// updateApplicationTraffic 按 RFC 8446 第 7.2 节滚动 application traffic secret，
// 并重建 AEAD、把记录序号归零，供后续 KeyUpdate 后的记录使用。
func (d *tls13Direction) updateApplicationTraffic() error {
	hashFunc := d.suite.hashFunc()
	if hashFunc == nil || len(d.appSecret) != hashFunc().Size() {
		return errUnsupported
	}
	nextSecret, err := expandLabel(hashFunc, d.appSecret, tls13TrafficUpdateLabel, nil, hashFunc().Size())
	if err != nil {
		return errors.WithStack(err)
	}
	keys, err := deriveTrafficKeys(d.suite, nextSecret)
	if err != nil {
		return err
	}
	aead, err := newTLS13AEAD(d.suite, keys)
	if err != nil {
		return err
	}
	d.appSecret = nextSecret
	d.appKeys = keys
	d.appAEAD = aead
	d.sequence = 0
	return nil
}

// decryptAEAD 使用当前 epoch 的 key/iv 解密记录，并验证外部记录头 AAD。
func (d *tls13Direction) decryptAEAD(rec tlsRecord) (plaintext []byte, innerType uint8, err error) {
	var (
		aead cipher.AEAD
		keys *TrafficKeys
	)
	if d.epoch == tls13EpochHandshake {
		aead = d.handshakeAEAD
		keys = d.handshakeKeys
	} else {
		aead = d.appAEAD
		keys = d.appKeys
	}
	if aead == nil || keys == nil || len(rec.payload) < aead.Overhead()+1 {
		return nil, 0, errors.Wrapf(errBroken, "short TLS1.3 AEAD record")
	}
	if d.sequence == ^uint64(0) {
		return nil, 0, errors.Wrapf(errBroken, "TLS1.3 record sequence exhausted")
	}

	nonce := tlsAEADNonce(keys.IV, d.sequence)
	aad := tls13RecordAAD(rec)
	opened, openErr := aead.Open(nil, nonce, rec.payload, aad)
	if openErr != nil {
		return nil, 0, errors.Wrapf(errAuthFailed, "TLS1.3 record authentication failed")
	}
	content, innerType, parseErr := removeTLS13InnerPadding(opened)
	if parseErr != nil {
		return nil, 0, parseErr
	}
	d.encryptedStarted = true
	return content, innerType, nil
}

// handleHandshakePlaintext 处理 handshake epoch 解密后的内部类型与 Finished。
func (d *tls13Direction) handleHandshakePlaintext(innerType uint8, plaintext []byte) ([]byte, error) {
	switch innerType {
	case tlsRecordContentAlert:
		return nil, nil
	case tlsRecordContentHandshake:
		finishedSeen := false
		err := d.messages.push(plaintext, func(msgType uint8, body []byte) error {
			if finishedSeen {
				return errors.Wrapf(errBroken, "handshake message follows TLS1.3 Finished in the same record epoch")
			}
			if msgType != tlsHandshakeFinished {
				return nil
			}
			if body == nil {
				return errors.Wrapf(errBroken, "invalid TLS1.3 Finished message length")
			}
			hashFunc := d.suite.hashFunc()
			if hashFunc == nil || len(body) != hashFunc().Size() {
				return errors.Wrapf(errBroken, "invalid TLS1.3 Finished verify_data length")
			}
			finishedSeen = true
			return nil
		})
		if err != nil {
			return nil, err
		}
		if finishedSeen {
			if !d.messages.empty() {
				return nil, errors.Wrapf(errBroken, "partial handshake message follows TLS1.3 Finished")
			}
			// 密钥切换发生在 Finished 所在记录之后；该方向下一条记录从序号 0
			// 开始使用 app traffic secret_0。
			d.epoch = tls13EpochApplication
			d.sequence = 0
			d.messages.resetMessage()
		}
		return nil, nil
	case tlsRecordContentApplicationData:
		return nil, errors.Wrapf(errBroken, "TLS1.3 application data before Finished")
	default:
		return nil, errors.Wrapf(errUnsupported, "unsupported TLS1.3 inner content type 0x%02x", innerType)
	}
}

// handleApplicationPlaintext 处理 app epoch 的内部类型，并处理 KeyUpdate。
func (d *tls13Direction) handleApplicationPlaintext(innerType uint8, plaintext []byte) ([]byte, error) {
	switch innerType {
	case tlsRecordContentApplicationData:
		if len(plaintext) == 0 {
			return nil, nil
		}
		return plaintext, nil
	case tlsRecordContentAlert:
		return nil, nil
	case tlsRecordContentHandshake:
		// NewSessionTicket 可跨多条记录，必须完整重组后才能识别 KeyUpdate。
		keyUpdate := false
		err := d.messages.push(plaintext, func(msgType uint8, body []byte) error {
			if msgType != tlsHandshakeKeyUpdate {
				return nil
			}
			if body == nil || len(body) != 1 {
				return errors.Wrapf(errBroken, "invalid TLS1.3 KeyUpdate length")
			}
			keyUpdate = true
			return nil
		})
		if err != nil {
			return nil, err
		}
		if keyUpdate {
			// KeyUpdate 记录本身由旧密钥保护；处理完成后本方向后续记录切换到新密钥。
			if err := d.updateApplicationTraffic(); err != nil {
				return nil, err
			}
		}
		return nil, nil
	default:
		return nil, errors.Wrapf(errUnsupported, "unsupported TLS1.3 app inner content type 0x%02x", innerType)
	}
}

// tlsAEADNonce 将 8 字节大端序号左补零后与 12 字节静态 IV 异或。
// TLS1.2 ChaCha20-Poly1305（RFC 7905）与 TLS1.3 使用相同的 nonce 构造。
func tlsAEADNonce(iv []byte, sequence uint64) []byte {
	nonce := append([]byte(nil), iv...)
	var seqBytes [8]byte
	binary.BigEndian.PutUint64(seqBytes[:], sequence)
	for i := 0; i < 8; i++ {
		nonce[tls13SequenceOffset+i] ^= seqBytes[i]
	}
	return nonce
}

// tls13RecordAAD 重建外部记录头作为 AEAD additional_data。
func tls13RecordAAD(rec tlsRecord) []byte {
	aad := make([]byte, tls13RecordHeaderLength)
	aad[0] = rec.contentType
	binary.BigEndian.PutUint16(aad[1:3], rec.version)
	binary.BigEndian.PutUint16(aad[3:5], uint16(len(rec.payload)))
	return aad
}

// removeTLS13InnerPadding 去除 TLS1.3 明文末尾的全零 padding。
// 最后一个非零字节是内部 content type，其前方为实际内容。
func removeTLS13InnerPadding(plaintext []byte) (content []byte, innerType uint8, err error) {
	index := len(plaintext) - 1
	for index >= 0 && plaintext[index] == 0 {
		index--
	}
	if index < 0 {
		return nil, 0, errors.Wrapf(errBroken, "TLS1.3 inner record has no content type")
	}
	innerType = plaintext[index]
	if innerType != tlsRecordContentChangeCipherSpec &&
		innerType != tlsRecordContentAlert &&
		innerType != tlsRecordContentHandshake &&
		innerType != tlsRecordContentApplicationData {
		return nil, 0, errors.Wrapf(errBroken, "invalid TLS1.3 inner content type 0x%02x", innerType)
	}
	return plaintext[:index], innerType, nil
}
