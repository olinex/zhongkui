package decrypt

import (
	"bytes"
	"testing"
)

// TestCCMRFC3610Vector 校验 RFC 3610 Packet Vector #1：
// 13 字节 nonce、8 字节附加数据与 8 字节认证标签的 AES-128-CCM。
func TestCCMRFC3610Vector(t *testing.T) {
	key := kdfTestDecodeHex(t, "c0c1c2c3c4c5c6c7c8c9cacbcccdcecf")
	nonce := kdfTestDecodeHex(t, "00000003020100a0a1a2a3a4a5")
	additionalData := kdfTestDecodeHex(t, "0001020304050607")
	plaintext := kdfTestDecodeHex(t, "08090a0b0c0d0e0f101112131415161718191a1b1c1d1e")
	want := kdfTestDecodeHex(t, "588c979a61c663d2f066d0c2c0f989806d5f6b61dac38417e8d12cfdf926e0")

	aead, err := newCCM(key, len(nonce), 8)
	if err != nil {
		t.Fatalf("newCCM() error = %v", err)
	}
	if aead.NonceSize() != 13 || aead.Overhead() != 8 {
		t.Fatalf("nonce/tag size = %d/%d, want 13/8", aead.NonceSize(), aead.Overhead())
	}
	got := aead.Seal(nil, nonce, plaintext, additionalData)
	if !bytes.Equal(got, want) {
		t.Fatalf("CCM seal mismatch\n got: %x\nwant: %x", got, want)
	}
	opened, err := aead.Open(nil, nonce, got, additionalData)
	if err != nil {
		t.Fatalf("CCM open error = %v", err)
	}
	if !bytes.Equal(opened, plaintext) {
		t.Fatalf("CCM open plaintext = %x, want %x", opened, plaintext)
	}
}

// TestCCMFixedVectors 覆盖 TLS 使用的 12 字节 nonce、5 字节记录头 AAD，
// 以及 16/8 两种标签长度。期望常量由独立的 Node.js/OpenSSL 实现生成后固化。
func TestCCMFixedVectors(t *testing.T) {
	key := kdfTestDecodeHex(t, "c0c1c2c3c4c5c6c7c8c9cacbcccdcecf")
	nonce := kdfTestDecodeHex(t, "000102030405060708090a0b")
	additionalData := kdfTestDecodeHex(t, "1703030020")
	plaintext := kdfTestSequentialBytes(32)

	tests := []struct {
		// name 是子测试名称。
		name string
		// tagSize 是认证标签长度。
		tagSize int
		// want 是固定密文与标签拼接后的十六进制。
		want string
	}{
		{
			name:    "tag16",
			tagSize: 16,
			want:    "995aabd7f46eb103c41dc53e7ca9d4e30f4f8478f098fa98859d8de01d0637b601eb8231c4130af2bf598599805c74c7",
		},
		{
			name:    "tag8",
			tagSize: 8,
			want:    "995aabd7f46eb103c41dc53e7ca9d4e30f4f8478f098fa98859d8de01d0637b6c82e78870eff682f",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			aead, err := newCCM(key, 12, tt.tagSize)
			if err != nil {
				t.Fatalf("newCCM() error = %v", err)
			}
			want := kdfTestDecodeHex(t, tt.want)
			got := aead.Seal(nil, nonce, plaintext, additionalData)
			if !bytes.Equal(got, want) {
				t.Fatalf("CCM seal mismatch\n got: %x\nwant: %x", got, want)
			}
			opened, err := aead.Open(nil, nonce, got, additionalData)
			if err != nil {
				t.Fatalf("CCM open error = %v", err)
			}
			if !bytes.Equal(opened, plaintext) {
				t.Fatalf("CCM open plaintext = %x, want %x", opened, plaintext)
			}
		})
	}
}

// TestCCMTamperAndBadParameters 覆盖标签/密文/AAD/nonce 篡改以及非法构造参数。
func TestCCMTamperAndBadParameters(t *testing.T) {
	key := kdfTestDecodeHex(t, "c0c1c2c3c4c5c6c7c8c9cacbcccdcecf")
	nonce := kdfTestDecodeHex(t, "000102030405060708090a0b")
	additionalData := []byte{0x17, 0x03, 0x03, 0x00, 0x10}
	plaintext := []byte("ccm-authentication")
	aead, err := newCCM(key, 12, 16)
	if err != nil {
		t.Fatalf("newCCM() error = %v", err)
	}
	sealed := aead.Seal(nil, nonce, plaintext, additionalData)

	t.Run("tag", func(t *testing.T) {
		mutated := bytes.Clone(sealed)
		mutated[len(mutated)-1] ^= 0x01
		if _, err := aead.Open(nil, nonce, mutated, additionalData); err == nil {
			t.Fatal("tampered tag accepted")
		}
	})
	t.Run("ciphertext", func(t *testing.T) {
		mutated := bytes.Clone(sealed)
		mutated[0] ^= 0x80
		if _, err := aead.Open(nil, nonce, mutated, additionalData); err == nil {
			t.Fatal("tampered ciphertext accepted")
		}
	})
	t.Run("additional-data", func(t *testing.T) {
		other := bytes.Clone(additionalData)
		other[4] ^= 0x01
		if _, err := aead.Open(nil, nonce, sealed, other); err == nil {
			t.Fatal("tampered additional data accepted")
		}
	})
	t.Run("nonce", func(t *testing.T) {
		other := bytes.Clone(nonce)
		other[0] ^= 0x01
		if _, err := aead.Open(nil, other, sealed, additionalData); err == nil {
			t.Fatal("tampered nonce accepted")
		}
	})
	t.Run("short-ciphertext", func(t *testing.T) {
		if _, err := aead.Open(nil, nonce, sealed[:8], additionalData); err == nil {
			t.Fatal("short ciphertext accepted")
		}
	})

	for _, tt := range []struct {
		name      string
		nonceSize int
		tagSize   int
	}{
		{name: "nonce-too-short", nonceSize: 6, tagSize: 16},
		{name: "nonce-too-long", nonceSize: 14, tagSize: 16},
		{name: "tag-too-short", nonceSize: 12, tagSize: 2},
		{name: "tag-odd", nonceSize: 12, tagSize: 15},
		{name: "tag-too-long", nonceSize: 12, tagSize: 18},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := newCCM(key, tt.nonceSize, tt.tagSize); err == nil {
				t.Fatal("invalid CCM parameters accepted")
			}
		})
	}
}

// TestCCMLongAdditionalData 覆盖超过 0xFF00 字节的附加数据长度编码（3 字节前缀）。
func TestCCMLongAdditionalData(t *testing.T) {
	key := bytes.Repeat([]byte{0x2b}, 16)
	nonce := bytes.Repeat([]byte{0x01}, 12)
	additionalData := bytes.Repeat([]byte{0x33}, 0xFF10)
	plaintext := []byte("long-aad")

	aead, err := newCCM(key, 12, 16)
	if err != nil {
		t.Fatalf("newCCM() error = %v", err)
	}
	sealed := aead.Seal(nil, nonce, plaintext, additionalData)
	opened, err := aead.Open(nil, nonce, sealed, additionalData)
	if err != nil {
		t.Fatalf("CCM open with long AAD error = %v", err)
	}
	if !bytes.Equal(opened, plaintext) {
		t.Fatalf("plaintext = %q, want %q", opened, plaintext)
	}
}
