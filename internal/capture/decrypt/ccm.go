package decrypt

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

const (
	// ccmMinNonceSize 是 RFC 3610 允许的最小 nonce 长度（L 最大为 8）。
	ccmMinNonceSize = 7
	// ccmMaxNonceSize 是 RFC 3610 允许的最大 nonce 长度（L 最小为 2）。
	ccmMaxNonceSize = 13
	// ccmMinTagSize 是 RFC 3610 允许的最小认证标签长度。
	ccmMinTagSize = 4
	// ccmMaxTagSize 是 RFC 3610 允许的最大认证标签长度。
	ccmMaxTagSize = 16
)

// ccm 是 RFC 3610 AES-CCM 的 cipher.AEAD 实现。
// 标准库未提供 CCM，TLS 的 AES-CCM 套件（RFC 6655、RFC 7251、RFC 8446）需要它。
type ccm struct {
	// block 是底层 AES 分组密码。
	block cipher.Block
	// nonceSize 是该实例固定接受的非ce长度；TLS 使用 12。
	nonceSize int
	// tagSize 是认证标签长度，TLS 为 16 或 8。
	tagSize int
}

// newCCM 创建固定 nonce 长度与标签长度的 AES-CCM AEAD。
// nonceSize 需在 7~13 之间，tagSize 需为 4~16 之间的偶数。
func newCCM(key []byte, nonceSize, tagSize int) (cipher.AEAD, error) {
	if nonceSize < ccmMinNonceSize || nonceSize > ccmMaxNonceSize {
		return nil, errUnsupported
	}
	if tagSize < ccmMinTagSize || tagSize > ccmMaxTagSize || tagSize%2 != 0 {
		return nil, errUnsupported
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return &ccm{block: block, nonceSize: nonceSize, tagSize: tagSize}, nil
}

// NonceSize 返回构造时固定的 nonce 字节数。
func (c *ccm) NonceSize() int { return c.nonceSize }

// Overhead 返回认证标签占用的字节数。
func (c *ccm) Overhead() int { return c.tagSize }

// Seal 加密并认证明文，输出 ciphertext || tag。
func (c *ccm) Seal(dst, nonce, plaintext, additionalData []byte) []byte {
	if len(nonce) != c.nonceSize {
		panic("tlsdecrypt: incorrect CCM nonce length")
	}
	c.checkLength(len(plaintext), len(additionalData))

	ret, out := ccmSliceForAppend(dst, len(plaintext)+c.tagSize)
	c.ctrXOR(out[:len(plaintext)], plaintext, nonce)
	tag := c.mac(nonce, additionalData, plaintext)
	s0 := c.counterKeystream(nonce, 0)
	for i := 0; i < c.tagSize; i++ {
		out[len(plaintext)+i] = tag[i] ^ s0[i]
	}
	return ret
}

// Open 认证并解密 ciphertext || tag；认证失败返回错误且不写 dst。
func (c *ccm) Open(dst, nonce, ciphertext, additionalData []byte) ([]byte, error) {
	if len(nonce) != c.nonceSize {
		panic("tlsdecrypt: incorrect CCM nonce length")
	}
	if len(ciphertext) < c.tagSize {
		return nil, errors.New("tlsdecrypt: CCM ciphertext shorter than tag")
	}
	body := ciphertext[:len(ciphertext)-c.tagSize]
	tag := ciphertext[len(ciphertext)-c.tagSize:]
	c.checkLength(len(body), len(additionalData))

	ret, out := ccmSliceForAppend(dst, len(body))
	c.ctrXOR(out, body, nonce)

	want := c.mac(nonce, additionalData, out)
	s0 := c.counterKeystream(nonce, 0)
	var mismatch byte
	for i := 0; i < c.tagSize; i++ {
		mismatch |= want[i] ^ s0[i] ^ tag[i]
	}
	if mismatch != 0 {
		for i := range out {
			out[i] = 0
		}
		return nil, errors.New("tlsdecrypt: CCM authentication failed")
	}
	return ret, nil
}

// checkLength 校验 CCM 长度域可表示的最大明文与附加数据长度。
func (c *ccm) checkLength(plaintextLen, additionalDataLen int) {
	// L = 15 - nonceSize，明文字节数必须小于 2^(8L)；L 为 8 时 int 无法溢出，无需检查。
	if l := 15 - c.nonceSize; l < 8 {
		if limit := 1 << (8 * l); plaintextLen >= limit {
			panic("tlsdecrypt: CCM plaintext too large")
		}
	}
	if uint64(additionalDataLen) >= 1<<32 {
		panic("tlsdecrypt: CCM additional data too large")
	}
}

// counterBlock 构造第 counter 个 CTR 分组：flags || nonce || counter。
// flags 只包含 L-1；认证标签长度只出现在 B0 中。
func (c *ccm) counterBlock(nonce []byte, counter uint64) []byte {
	l := 15 - c.nonceSize
	block := make([]byte, aes.BlockSize)
	block[0] = byte(l - 1)
	copy(block[1:], nonce)
	for i := 0; i < l; i++ {
		block[aes.BlockSize-1-i] = byte(counter >> (8 * i))
	}
	return block
}

// counterKeystream 返回 E(A_counter)，即 CTR 密钥流分组。
func (c *ccm) counterKeystream(nonce []byte, counter uint64) []byte {
	out := make([]byte, aes.BlockSize)
	c.block.Encrypt(out, c.counterBlock(nonce, counter))
	return out
}

// ctrXOR 以 A_1 起始的计数器流异或明文。
func (c *ccm) ctrXOR(dst, plaintext, nonce []byte) {
	stream := cipher.NewCTR(c.block, c.counterBlock(nonce, 1))
	stream.XORKeyStream(dst, plaintext)
}

// mac 计算 CBC-MAC 标签（未与 S0 异或），覆盖 B0、附加数据与明文。
func (c *ccm) mac(nonce, additionalData, plaintext []byte) []byte {
	state := make([]byte, aes.BlockSize)
	// B0 = flags || nonce || l(m)。
	l := 15 - c.nonceSize
	state[0] = byte(l - 1)
	if len(additionalData) > 0 {
		state[0] |= 0x40
	}
	state[0] |= byte((c.tagSize-2)/2) << 3
	copy(state[1:], nonce)
	for i := 0; i < l; i++ {
		state[aes.BlockSize-1-i] = byte(len(plaintext) >> (8 * i))
	}
	c.block.Encrypt(state, state)

	// 附加数据先编码长度前缀，再与内容一起按 16 字节分组零填充链入。
	if len(additionalData) > 0 {
		var prefix []byte
		switch {
		case len(additionalData) < 0xFF00:
			prefix = make([]byte, 2)
			binary.BigEndian.PutUint16(prefix, uint16(len(additionalData)))
		case uint64(len(additionalData)) <= 0xFFFFFFFF:
			prefix = make([]byte, 6)
			prefix[0], prefix[1] = 0xFF, 0xFE
			binary.BigEndian.PutUint32(prefix[2:], uint32(len(additionalData)))
		default:
			panic("tlsdecrypt: CCM additional data too large")
		}
		aadBlock := make([]byte, 0, len(prefix)+len(additionalData))
		aadBlock = append(aadBlock, prefix...)
		aadBlock = append(aadBlock, additionalData...)
		c.chain(state, aadBlock)
	}
	c.chain(state, plaintext)
	return state[:c.tagSize]
}

// chain 把一个字节片段按 16 字节分组零填充链入 CBC-MAC 状态。
func (c *ccm) chain(state, data []byte) {
	for len(data) > 0 {
		take := min(aes.BlockSize, len(data))
		for i := 0; i < take; i++ {
			state[i] ^= data[i]
		}
		c.block.Encrypt(state, state)
		data = data[take:]
	}
}

// ccmSliceForAppend 在 dst 末尾分配 n 字节并返回整体切片与新增区域。
func ccmSliceForAppend(dst []byte, n int) (ret, out []byte) {
	if total := len(dst) + n; cap(dst) >= total {
		ret = dst[:total]
		out = ret[len(dst):]
		return ret, out
	}
	ret = make([]byte, len(dst)+n)
	copy(ret, dst)
	return ret, ret[len(dst):]
}
