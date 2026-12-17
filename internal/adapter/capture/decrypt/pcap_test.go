package decrypt

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	// 第三方
	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"github.com/gopacket/gopacket/pcapgo"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
)

const (
	// pcapFixtureDir 是权威 pcap 与 keylog 夹具目录，相对于本包目录。
	pcapFixtureDir = "testdata/tls"
	// pcapngMagic 是 pcapng Section Header Block 的块类型。
	pcapngMagic uint32 = 0x0a0d0d0a
	// pcapngDecryptionSecretsBlock 是 pcapng Decryption Secrets Block 的块类型。
	pcapngDecryptionSecretsBlock uint32 = 0x0000000a
	// pcapngSecretsTypeTLSKeylog 是 DSB 中 NSS keylog 文本的 secrets type（"TLSK"）。
	pcapngSecretsTypeTLSKeylog uint32 = 0x544c534b
)

// pcapFixtureDummyMAC 是包装 raw IP pcap 时补出的固定虚拟 MAC 前缀，
// 仅用于让以太网解析器与重写器工作，不参与任何断言。
var (
	pcapFixtureDummyDstMAC = [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}
	pcapFixtureDummySrcMAC = [6]byte{0x02, 0x00, 0x00, 0x00, 0x00, 0x02}
)

// tlsPcapFixtureFile 描述一个需校验的夹具文件及其上游来源。
type tlsPcapFixtureFile struct {
	// name 是 testdata/tls 下的文件名。
	name string
	// source 是上游固定 tag 的原始地址，或本地生成方式的说明。
	source string
	// sum 是文件内容的 SHA-256 十六进制摘要。
	sum string
}

// tlsPcapFixtureFiles 是全部夹具的来源与摘要清单。
// 上游包括 Wireshark 官方仓库 v3.4.0/v4.4.0 的 test/captures 与 test/keys、
// Wireshark 缺陷附件，以及 Lekensteyn/wireshark-notes 的公开抓包。
// TLS1.0~1.2 encrypt-then-MAC、TLS1.3 HelloRetryRequest/KeyUpdate 与 IPv6 场景没有
// 可直接使用的公开 keylog 夹具（Wireshark 缺陷附件中的 KeyUpdate 抓包仍是 draft-28
// 线协议 0x7f1c），这些夹具由本机 GnuTLS 3.8.13 / OpenSSL 3.6.4 在 lo0 环回抓取并
// 导出 NSS keylog 后固化，来源字段记录具体生成方式。
var tlsPcapFixtureFiles = []tlsPcapFixtureFile{
	{
		name:   "tls12-dsb.pcapng",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v3.4.0/test/captures/tls12-dsb.pcapng",
		sum:    "d6034147bd02a206cca5d335d11c1292e7ed44a42d58f342c05bbd31318f81d8",
	},
	{
		name:   "tls12-dsb-1.keys",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v3.4.0/test/keys/tls12-dsb-1.keys",
		sum:    "28e19306aff77190273e642cd3bd2b5cc7bc5bcdc28cf56e1390f0cbb6d1732d",
	},
	{
		name:   "tls12-dsb-2.keys",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v3.4.0/test/keys/tls12-dsb-2.keys",
		sum:    "8aa903d87cedbd58aeb6a7b0818bcbbe3ddaa1d16929241c0feb9364f6670b25",
	},
	{
		name:   "tls13-rfc8446.pcap",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v3.4.0/test/captures/tls13-rfc8446.pcap",
		sum:    "e24aaedb2912f9ea371f8a1fbd360ccccc0154737aa5e422e206cd8bc0b783aa",
	},
	{
		name:   "tls13-rfc8446.keys",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v3.4.0/test/keys/tls13-rfc8446.keys",
		sum:    "cefaad7c60d41c4aaa9c02aa6ce5d08a9566216b29f9bc3d74495a799e4ec946",
	},
	{
		name:   "tls13-rfc8446-noearly.keys",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v3.4.0/test/keys/tls13-rfc8446-noearly.keys",
		sum:    "51ffda7d5bdae17ae07cd1f6587e411a914515e0092fd28b9ccc815492807992",
	},
	{
		name:   "tls12-cbc-suites.pcapng",
		source: "https://raw.githubusercontent.com/Lekensteyn/wireshark-notes/master/tls/all/dump.pcapng",
		sum:    "a7e8eb68048476927d976e92b58ab188ef2612d256c03cb84eb7b7a873bde7e3",
	},
	{
		name:   "tls12-cbc-suites.keys",
		source: "https://raw.githubusercontent.com/Lekensteyn/wireshark-notes/master/tls/all/premaster.txt",
		sum:    "94857eda1d15da59bb0c97029498928e1514139d3f2f40d084571bb172b2934b",
	},
	{
		name:   "tls12-all-suites.pcapng",
		source: "https://bugs.wireshark.org/bugzilla/attachment.cgi?id=11612",
		sum:    "cfda7dab293023a3136b2eb3fd8ef375c8e2e060c2eb55c6501e4607cceb494c",
	},
	{
		name:   "tls12-all-suites.keys",
		source: "https://bugs.wireshark.org/bugzilla/attachment.cgi?id=11616",
		sum:    "28e61cfd2c288556d1d13d6a91bc5b01246b77ede6ea734076f94dec7a87a03b",
	},
	{
		name:   "tls12-h2-ecdhe-ecdsa.pcap",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v3.4.0/test/captures/http2-data-reassembly.pcap",
		sum:    "beaad9c9505c4381bcf2e03d614c2e761a8a499c952be47be6e24346e479afe2",
	},
	{
		name:   "tls12-h2-ecdhe-ecdsa.keys",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v3.4.0/test/keys/http2-data-reassembly.keys",
		sum:    "081ab73fcd524edb3bd6eb45b724609e2a8aeeec8efa184c883bf54d0df4f200",
	},
	{
		name:   "tls12-chacha20-poly1305.pcap",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v3.4.0/test/captures/tls12-chacha20poly1305.pcap",
		sum:    "fc69b8b1bf48472957477c86d585bed1bf9fcd168484aa9c20ba9435d62d1f7b",
	},
	{
		name:   "tls12-chacha20-poly1305.keys",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v3.4.0/test/keys/tls12-chacha20poly1305.keys",
		sum:    "bc3708c778ead641e15e23e26c080421c60742294662fcad0735a650deb5cf67",
	},
	{
		name:   "tls12-fragmented-handshake.pcapng.gz",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v4.4.0/test/captures/tls-fragmented-over-tcp-segmented.pcapng.gz",
		sum:    "147a59ecaa5ae1b220c2ccde6be5591218924301f053a9632b30ffc6f615b380",
	},
	{
		name:   "tls10-dhe1.pcapng.gz",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v4.4.0/test/captures/dhe1.pcapng.gz",
		sum:    "e53fb95fd89229d132d0628e10c9fd40d86155c14c00b9a9e0f9fe556504174b",
	},
	{
		name:   "tls10-dhe1.keys",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v4.4.0/test/keys/dhe1_keylog.dat",
		sum:    "8af40422260df8b337f7f6cf483b5a0f691bf5d0b41370e76db0eae7e37db4bc",
	},
	{
		name:   "tls12-psk-ccm.pcap",
		source: "https://gitlab.com/wireshark/wireshark/-/raw/v4.4.0/test/captures/tls12-aes128ccm.pcap",
		sum:    "175e4e1186aa06029e5c5a8abedb98c2d36a2fd0033f1e39f3272299ee246a57",
	},
	{
		name:   "tls12-psk-ccm.keys",
		source: "由 tls12-psk-ccm.pcap 的公开 PSK ca19e028a8a372ad2d325f950fcaceed 按 RFC 4279 推导 master secret 后生成",
		sum:    "a4b2aebbccf8d492c0826c4ba06b2a243e3adfa37cd29cd10afa749f7010bb3c",
	},
	{
		name:   "tls12-etm-cbc.pcapng",
		source: "本地 GnuTLS 3.8.13 gnutls-serv/gnutls-cli 抓包：TLS1.2 + 0xC013 + encrypt_then_mac，SSLKEYLOGFILE 导出 keylog",
		sum:    "bb108796eb266b773b376823b3c153561e55e9fea3fe1e994d17ca9db481c6fe",
	},
	{
		name:   "tls12-etm-cbc.keys",
		source: "本地 GnuTLS 3.8.13 会话的 SSLKEYLOGFILE 输出",
		sum:    "3b7bb33b0fe99c21617668ddeb447d73b7dda421ee6e382aa1f073676aa45b55",
	},
	{
		name:   "tls11-cbc-etm.pcapng",
		source: "本地 GnuTLS 3.8.13 gnutls-serv/gnutls-cli 抓包：TLS1.1 + 0xC013 + encrypt_then_mac，SSLKEYLOGFILE 导出 keylog",
		sum:    "49b4eb0c1d29c1d1f35d4b5a4a789a8902d0b07b6afcc802092f56109278c7ac",
	},
	{
		name:   "tls11-cbc-etm.keys",
		source: "本地 GnuTLS 3.8.13 会话的 SSLKEYLOGFILE 输出",
		sum:    "a3d8a83fd6cfff13441c1debc650bdbb843d095648829dcc3314bacccfa36d51",
	},
	{
		name:   "tls13-ipv6-keyupdate.pcapng",
		source: "本地 OpenSSL 3.6.4 s_server + 调用 SSL_key_update 的客户端，::1 环回抓包；TLS1.3 + 0x1302",
		sum:    "346d8fb67d39e3d182dbbf3fd5e88077b40ca604187c68eb826b931f0c3016b6",
	},
	{
		name:   "tls13-ipv6-keyupdate.keys",
		source: "本地 OpenSSL 3.6.4 客户端的 keylog 回调输出",
		sum:    "fbc7e285d3ea40d27c09a0821dfb065a0c574abac7200786e552ab082fbb6c29",
	},
	{
		name:   "tls13-hrr.pcapng",
		source: "本地 OpenSSL 3.6.4 s_server -groups P-384 触发 HelloRetryRequest，127.0.0.1 环回抓包",
		sum:    "02d6b1bafa98c656fc6f67e63c40a51d82bd90ce80760077b7ef25b3885650c2",
	},
	{
		name:   "tls13-hrr.keys",
		source: "本地 OpenSSL 3.6.4 客户端的 -keylogfile 输出",
		sum:    "efbf6fe45d25740509e7af104ffdf7b8398e94e770b283db6f44dde8ced31611",
	},
	{
		name:   "tls10-cbc-etm.pcapng",
		source: "本地 GnuTLS 3.8.13 gnutls-serv/gnutls-cli 抓包：TLS1.0 + 0xC013 + encrypt_then_mac，SSLKEYLOGFILE 导出 keylog",
		sum:    "bf6f391b548e72d0717231178528996ba97ea86ecf2a1d44a7518fce313b77ed",
	},
	{
		name:   "tls10-cbc-etm.keys",
		source: "本地 GnuTLS 3.8.13 会话的 SSLKEYLOGFILE 输出",
		sum:    "11ee547fe86d2d4abb372be7e47f65aeb3e2b583021c02742cd9eaf42af00b75",
	},
}

// tlsPcapFixture 描述一次基于权威 pcap 的解密断言。
type tlsPcapFixture struct {
	// name 是用例名称。
	name string
	// pcapFile 是 testdata/tls 下的抓包文件名。
	pcapFile string
	// keylogFiles 是需要在测试运行时合并的 keylog 文件名。
	keylogFiles []string
	// embeddedKeylog 表示密钥内嵌在 pcapng Decryption Secrets Block 中。
	embeddedKeylog bool
	// wantDecrypting 是预期成功进入解密状态的流数量。
	wantDecrypting int64
	// wantDropped 是预期因无法解密而丢弃的流数量。
	wantDropped int64
	// wantPlaintextFlows 是预期能产出明文的流数量。
	wantPlaintextFlows int
	// wantSuites 是期望被成功解密的 TLS 套件集合；nil 表示不校验。
	wantSuites []uint16
	// wantEachClientText 是每条可解密流客户端方向明文都必须包含的子串（大小写不敏感）。
	wantEachClientText []string
	// wantEachServerText 是每条可解密流服务端方向明文都必须包含的子串（大小写不敏感）。
	wantEachServerText []string
	// wantUnionClientText 是全部客户端明文合起来必须包含的子串（大小写不敏感）。
	wantUnionClientText []string
	// wantUnionServerText 是全部服务端明文合起来必须包含的子串（大小写不敏感）。
	wantUnionServerText []string
}

// tlsPcapFixtures 是可被本包完整解密的权威抓包；协商了记录压缩的抓包
// 单独由 pcap_compression_test.go 验证拒绝策略。
var tlsPcapFixtures = []tlsPcapFixture{
	{
		name:               "TLS1.2-ECDHE-RSA-AES128-GCM",
		pcapFile:           "tls12-dsb.pcapng",
		keylogFiles:        []string{"tls12-dsb-1.keys", "tls12-dsb-2.keys"},
		wantDecrypting:     2,
		wantDropped:        0,
		wantPlaintextFlows: 2,
		wantEachClientText: []string{"host: example."},
		wantEachServerText: []string{"HTTP/1.1 200"},
		wantUnionClientText: []string{
			"host: example.com",
			"host: example.net",
		},
	},
	{
		name:               "TLS1.3-RFC8446-EarlyData",
		pcapFile:           "tls13-rfc8446.pcap",
		keylogFiles:        []string{"tls13-rfc8446.keys"},
		wantDecrypting:     2,
		wantDropped:        0,
		wantPlaintextFlows: 2,
		wantUnionClientText: []string{
			"GET /first HTTP/1.1",
			"GET /early HTTP/1.1",
			"GET /second HTTP/1.1",
		},
		wantUnionServerText: []string{
			"Early data: no",
			"Early data: yes",
		},
	},
	{
		name:               "TLS1.2-CBC-MixedKeyExchange",
		pcapFile:           "tls12-cbc-suites.pcapng",
		keylogFiles:        []string{"tls12-cbc-suites.keys"},
		wantDecrypting:     8,
		wantDropped:        31,
		wantPlaintextFlows: 8,
		wantSuites: []uint16{
			0xC009, 0xC00A, 0xC013, 0xC014,
			0x002F, 0x0033, 0x0035, 0x0039,
		},
		wantEachClientText: []string{"GET /"},
		wantEachServerText: []string{"HTTP/1.1 200 ok"},
	},
	{
		name:               "TLS1.2-ChaCha20-Poly1305",
		pcapFile:           "tls12-chacha20-poly1305.pcap",
		keylogFiles:        []string{"tls12-chacha20-poly1305.keys"},
		wantDecrypting:     7,
		wantDropped:        0,
		wantPlaintextFlows: 7,
		wantSuites: []uint16{
			0xCCA8, 0xCCA9, 0xCCAA, 0xCCAB, 0xCCAC, 0xCCAD, 0xCCAE,
		},
		wantEachClientText: []string{"GET /"},
		wantEachServerText: []string{"Cipher is"},
	},
	{
		name:               "TLS1.2-H2-ECDHE-ECDSA-AES128-GCM",
		pcapFile:           "tls12-h2-ecdhe-ecdsa.pcap",
		keylogFiles:        []string{"tls12-h2-ecdhe-ecdsa.keys"},
		wantDecrypting:     1,
		wantDropped:        0,
		wantPlaintextFlows: 1,
		wantSuites:         []uint16{0xC02B},
		wantEachClientText: []string{"PRI * HTTP/2.0"},
	},
	{
		name:               "TLS1.2-FragmentedHandshake-TCP",
		pcapFile:           "tls12-fragmented-handshake.pcapng.gz",
		embeddedKeylog:     true,
		wantDecrypting:     1,
		wantDropped:        0,
		wantPlaintextFlows: 1,
		wantSuites:         []uint16{0xC02F},
	},
	{
		// Wireshark 官方 dhe1：TLS1.0 + DHE_RSA_AES256_CBC_SHA，服务端只回加密告警，
		// 客户端发送 GET /test；覆盖旧版 PRF、CBC 隐式 IV 与 MAC-then-Encrypt。
		name:               "TLS1.0-DHE-RSA-AES256-CBC-SHA",
		pcapFile:           "tls10-dhe1.pcapng.gz",
		keylogFiles:        []string{"tls10-dhe1.keys"},
		wantDecrypting:     1,
		wantDropped:        0,
		wantPlaintextFlows: 1,
		wantSuites:         []uint16{0x0039},
		wantEachClientText: []string{"GET /test"},
	},
	{
		// Wireshark 官方 tls12-aes128ccm：TLS1.2 + TLS_PSK_WITH_AES_128_CCM（0xC0A4），
		// keylog 由抓包中的公开 PSK 推导；覆盖 GnuTLS 产生的真实 CCM 记录。
		name:               "TLS1.2-PSK-AES128-CCM",
		pcapFile:           "tls12-psk-ccm.pcap",
		keylogFiles:        []string{"tls12-psk-ccm.keys"},
		wantDecrypting:     1,
		wantDropped:        0,
		wantPlaintextFlows: 1,
		wantSuites:         []uint16{0xC0A4},
		wantEachClientText: []string{"get / http/1.1", "host: localhost"},
		wantEachServerText: []string{"http/1.0 200 ok", "this is <a href=\"http://www.gnu.org/software/gnutls\">gnutls</a>"},
	},
	{
		// GnuTLS 真实会话：TLS1.2 + 0xC013 + encrypt_then_mac，覆盖 RFC 7366 记录格式。
		name:               "TLS1.2-CBC-EncryptThenMAC",
		pcapFile:           "tls12-etm-cbc.pcapng",
		keylogFiles:        []string{"tls12-etm-cbc.keys"},
		wantDecrypting:     1,
		wantDropped:        0,
		wantPlaintextFlows: 1,
		wantSuites:         []uint16{0xC013},
		wantEachClientText: []string{"GET /etm"},
		wantEachServerText: []string{"etm-tls12-cbc-application-data"},
	},
	{
		// GnuTLS 真实会话：TLS1.1 + 0xC013 + encrypt_then_mac，覆盖显式 IV 与 EtM 组合。
		name:               "TLS1.1-CBC-EncryptThenMAC",
		pcapFile:           "tls11-cbc-etm.pcapng",
		keylogFiles:        []string{"tls11-cbc-etm.keys"},
		wantDecrypting:     1,
		wantDropped:        0,
		wantPlaintextFlows: 1,
		wantSuites:         []uint16{0xC013},
		wantEachClientText: []string{"GET /tls11"},
		wantEachServerText: []string{"tls11-cbc-application-data"},
	},
	{
		// 本地 OpenSSL 3.6.4：IPv6 ::1 环回、TLS1.3 + 0x1302。客户端发送
		// KeyUpdate(requested) 后在同一连接继续发送 HTTP 请求，覆盖 IPv6 重写
		// 与真实 KeyUpdate 的密钥滚动（双向）。
		name:               "TLS1.3-IPv6-KeyUpdate",
		pcapFile:           "tls13-ipv6-keyupdate.pcapng",
		keylogFiles:        []string{"tls13-ipv6-keyupdate.keys"},
		wantDecrypting:     1,
		wantDropped:        0,
		wantPlaintextFlows: 1,
		wantSuites:         []uint16{0x1302},
		wantEachClientText: []string{"GET /after-keyupdate"},
		wantEachServerText: []string{"HTTP/1.0 200 ok"},
	},
	{
		// 本地 OpenSSL 3.6.4：服务端只支持 P-384，客户端首个 ClientHello 未带该
		// 曲线 key_share，触发真实 HelloRetryRequest 与第二次 ClientHello/ServerHello。
		name:               "TLS1.3-HelloRetryRequest",
		pcapFile:           "tls13-hrr.pcapng",
		keylogFiles:        []string{"tls13-hrr.keys"},
		wantDecrypting:     1,
		wantDropped:        0,
		wantPlaintextFlows: 1,
		wantSuites:         []uint16{0x1302},
		wantEachClientText: []string{"GET /hrr"},
		wantEachServerText: []string{"HTTP/1.0 200 ok"},
	},
	{
		// GnuTLS 真实会话：TLS1.0 + 0xC013 + encrypt_then_mac。覆盖 TLS1.0 无显式
		// IV 时 EtM 的 fragment 定义（仅密文），以及 TLS1.0 双向应用数据。
		name:               "TLS1.0-CBC-EncryptThenMAC",
		pcapFile:           "tls10-cbc-etm.pcapng",
		keylogFiles:        []string{"tls10-cbc-etm.keys"},
		wantDecrypting:     1,
		wantDropped:        0,
		wantPlaintextFlows: 1,
		wantSuites:         []uint16{0xC013},
		wantEachClientText: []string{"GET /tls10-etm"},
		wantEachServerText: []string{"tls10-etm-application-data"},
	},
}

// pcapEndpoint 是归一化端点，IP 统一为 16 字节表示。
type pcapEndpoint struct {
	ip   [16]byte
	port uint16
}

// pcapFlowID 是与管理流键一致的归一化双向五元组，a 小于 b。
type pcapFlowID struct {
	a pcapEndpoint
	b pcapEndpoint
}

// pcapParsedFrame 是一个已解析的以太网 TCP 帧。
type pcapParsedFrame struct {
	id  pcapFlowID
	src pcapEndpoint
	tcp *layers.TCP
}

// pcapFlowReport 保存一条输出流的握手、序号与双向明文。
type pcapFlowReport struct {
	// client 是客户端端点，由合成 SYN 确定。
	client pcapEndpoint
	// clientISN 是合成 SYN 的客户端初始序号。
	clientISN uint32
	// serverISN 是合成 SYN-ACK 的服务端初始序号。
	serverISN uint32
	// first 是该流按输出顺序的前三帧，用于校验合成握手。
	first []pcapParsedFrame
	// dirs 是客户端/服务端方向的明文与序号观测。
	dirs [2]managerDirectionPayload
}

// pcapAnalysis 是输出帧的分组结果。
type pcapAnalysis struct {
	// order 保存流首次出现的顺序。
	order []pcapFlowID
	// reports 保存每条流的明细。
	reports map[pcapFlowID]*pcapFlowReport
}

// pcapRunResult 是一次夹具解密运行的完整结果。
type pcapRunResult struct {
	// out 是 Manager 输出的全部合成帧。
	out []*wire.RawPacket
	// stats 是运行结束时的统计快照。
	stats StatsSnapshot
	// analysis 是输出帧按流分组后的明细。
	analysis pcapAnalysis
	// suites 是成功解密流协商到的 TLS 套件。
	suites map[pcapFlowID]uint16
}

// TestTLSFixtureIntegrity 校验夹具内容与来源清单中的 SHA-256 一致。
func TestTLSFixtureIntegrity(t *testing.T) {
	for _, file := range tlsPcapFixtureFiles {
		path := filepath.Join(pcapFixtureDir, file.name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("夹具 %s 缺失，来源 %s：%v", file.name, file.source, err)
		}
		sum := sha256.Sum256(data)
		if got := fmt.Sprintf("%x", sum); got != file.sum {
			t.Fatalf("夹具 %s 摘要不匹配：got %s want %s（来源 %s）", file.name, got, file.sum, file.source)
		}
	}
}

// TestManagerPcapTLS12Decrypt 用 Wireshark 官方 TLS1.2 抓包验证真实密文的组包与解密。
func TestManagerPcapTLS12Decrypt(t *testing.T) {
	fixture := tlsPcapFixtures[0]
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS13RFC8446 用 Wireshark 官方 TLS1.3 抓包验证普通会话与 0-RTT
// 早期数据都能解密；早期数据请求与握手后的普通请求都会进入合成明文流。
func TestManagerPcapTLS13RFC8446(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.3-RFC8446-EarlyData")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS13EarlyDataSkippedWithoutSecret 验证 keylog 缺少
// CLIENT_EARLY_TRAFFIC_SECRET 时跳过早期记录，但仍能解密握手后的普通应用数据。
func TestManagerPcapTLS13EarlyDataSkippedWithoutSecret(t *testing.T) {
	fixture := tlsPcapFixture{
		name:               "TLS1.3-EarlyData-NoEarlySecret",
		pcapFile:           "tls13-rfc8446.pcap",
		keylogFiles:        []string{"tls13-rfc8446-noearly.keys"},
		wantDecrypting:     2,
		wantDropped:        0,
		wantPlaintextFlows: 2,
	}
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	var clientText, serverText strings.Builder
	for _, id := range pcapPlaintextFlowIDs(result.analysis) {
		report := result.analysis.reports[id]
		clientText.WriteString(strings.ToLower(report.dirs[0].payload.String()))
		clientText.WriteByte('\n')
		serverText.WriteString(strings.ToLower(report.dirs[1].payload.String()))
		serverText.WriteByte('\n')
	}
	if strings.Contains(clientText.String(), "get /early") {
		t.Fatalf("缺少早期密钥时不应输出 0-RTT 请求，实际 %q", clientText.String())
	}
	if !strings.Contains(clientText.String(), "get /second") {
		t.Fatalf("缺少早期密钥时仍应解密握手后请求，实际 %q", clientText.String())
	}
	if !strings.Contains(serverText.String(), "early data: yes") {
		t.Fatalf("缺少早期密钥时仍应解密握手后响应，实际 %q", serverText.String())
	}
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS12CBCSuites 用 Lekensteyn 公开的 openssl-connect 抓包验证
// TLS1.2 CBC 记录解密：ECDHE、RSA 与 DHE 的 CBC-SHA 套件共 8 条连接解密成功，
// 其余 31 种未登记套件丢弃。
func TestManagerPcapTLS12CBCSuites(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.2-CBC-MixedKeyExchange")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS12ChaCha20Poly1305 用 Wireshark 官方抓包验证 TLS1.2
// ChaCha20-Poly1305：ECDHE/DHE/RSA-PSK/ECDHE-PSK/DHE-PSK/PSK 七条连接
// 在 keylog 提供 master secret 的条件下全部解密成功。
func TestManagerPcapTLS12ChaCha20Poly1305(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.2-ChaCha20-Poly1305")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS12H2 用 Wireshark 官方 HTTP/2 over TLS 抓包验证 ECDSA 套件解密，
// 该抓包的响应跨多段 TCP 且单条记录可达 13 KiB。
func TestManagerPcapTLS12H2(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.2-H2-ECDHE-ECDSA-AES128-GCM")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS12FragmentedHandshake 用 Wireshark 官方抓包验证握手消息与记录
// 跨多个 TCP 段重组后仍能完成探测与解密；密钥内嵌在 pcapng DSB 中。
func TestManagerPcapTLS12FragmentedHandshake(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.2-FragmentedHandshake-TCP")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS10CBC 用 Wireshark 官方 TLS1.0 抓包验证 MD5+SHA1 组合 PRF、
// CBC 隐式 IV 与 MAC-then-Encrypt 记录；该抓包服务端只回加密告警。
func TestManagerPcapTLS10CBC(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.0-DHE-RSA-AES256-CBC-SHA")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS12PSKCCM 用 Wireshark 官方 GnuTLS PSK 抓包验证 AES-128-CCM 记录解密。
func TestManagerPcapTLS12PSKCCM(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.2-PSK-AES128-CCM")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS12CBCEncryptThenMAC 用 GnuTLS 真实会话验证 TLS1.2 CBC
// encrypt-then-MAC（RFC 7366）记录：MAC 覆盖密文，解密后仍能还原 HTTP 明文。
func TestManagerPcapTLS12CBCEncryptThenMAC(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.2-CBC-EncryptThenMAC")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS11CBCEncryptThenMAC 用 GnuTLS 真实会话验证 TLS1.1 的显式 IV
// 与 encrypt-then-MAC 组合，同时覆盖 TLS1.1 记录版本 0x0302。
func TestManagerPcapTLS11CBCEncryptThenMAC(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.1-CBC-EncryptThenMAC")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS13IPv6KeyUpdate 用 IPv6 环回上的真实 TLS1.3 KeyUpdate 会话验证：
// 密钥滚动后双向应用数据仍能解密，且 IPv6 帧模板与重写路径可用。
func TestManagerPcapTLS13IPv6KeyUpdate(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.3-IPv6-KeyUpdate")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS13HelloRetryRequest 用真实 HRR 抓包验证探测阶段把首个
// ServerHello（HelloRetryRequest）当作协商结果，且第二次 ClientHello/ServerHello
// 之后的应用数据仍能解密。
func TestManagerPcapTLS13HelloRetryRequest(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.3-HelloRetryRequest")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)

	clientStream, serverStream := readTLSFixtureStreams(t, frames)
	info, err := probeTLSHandshake(clientStream, serverStream)
	if err != nil {
		t.Fatalf("探测 HRR 抓包失败：%v", err)
	}
	if info.version != tlsVersion13 || info.serverRandom != tls13HelloRetryRequestRandom {
		t.Fatalf("夹具首个 ServerHello 不是 HelloRetryRequest：version=0x%04x", info.version)
	}

	result := decryptPcapFixture(t, fixture, frames)
	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapTLS10CBCEncryptThenMAC 用 GnuTLS 真实会话验证 TLS1.0 的
// encrypt-then-MAC：无显式 IV 时 MAC 只覆盖密文，且双向应用数据均可解密。
func TestManagerPcapTLS10CBCEncryptThenMAC(t *testing.T) {
	fixture := mustPcapFixture(t, "TLS1.0-CBC-EncryptThenMAC")
	frames := readTLSFixtureFrames(t, fixture.pcapFile)
	result := decryptPcapFixture(t, fixture, frames)

	assertPcapStats(t, fixture, result.stats)
	assertPcapSuites(t, fixture, result.analysis, result.suites)
	assertPcapSyntheticHandshake(t, result.analysis)
	assertPcapPlaintext(t, fixture, result.analysis)
	assertPcapNoCiphertext(t, result.out, frames)
}

// TestManagerPcapOutOfOrderReassembly 把每条流首个双向载荷之后的分组逆序重放，
// 验证 TCP 乱序重组后得到的明文与按序重放完全一致。
func TestManagerPcapOutOfOrderReassembly(t *testing.T) {
	for _, fixture := range tlsPcapFixtures {
		t.Run(fixture.name, func(t *testing.T) {
			frames := readTLSFixtureFrames(t, fixture.pcapFile)
			baseline := decryptPcapFixture(t, fixture, frames)
			reorderedFrames := reorderPcapFrames(t, frames)
			reordered := decryptPcapFixture(t, fixture, reorderedFrames)

			assertPcapStats(t, fixture, reordered.stats)
			assertPcapSyntheticHandshake(t, reordered.analysis)
			baselineIDs := pcapPlaintextFlowIDs(baseline.analysis)
			reorderedIDs := pcapPlaintextFlowIDs(reordered.analysis)
			if len(reorderedIDs) != len(baselineIDs) {
				t.Fatalf("乱序重放明文流 %d 条，按序为 %d 条", len(reorderedIDs), len(baselineIDs))
			}
			for _, id := range baselineIDs {
				want := baseline.analysis.reports[id]
				got := reordered.analysis.reports[id]
				if got == nil {
					t.Fatalf("乱序重放丢失流 %v", id)
				}
				for dir := 0; dir < 2; dir++ {
					if !bytes.Equal(want.dirs[dir].payload.Bytes(), got.dirs[dir].payload.Bytes()) {
						t.Fatalf("流 %v 方向 %d 明文不一致：got %d 字节 want %d 字节",
							id, dir, got.dirs[dir].payload.Len(), want.dirs[dir].payload.Len())
					}
					if !slices.Equal(want.dirs[dir].seqs, got.dirs[dir].seqs) {
						t.Fatalf("流 %v 方向 %d 序号序列不一致", id, dir)
					}
					if !slices.Equal(want.dirs[dir].lengths, got.dirs[dir].lengths) {
						t.Fatalf("流 %v 方向 %d 载荷长度序列不一致", id, dir)
					}
				}
			}
			assertPcapNoCiphertext(t, reordered.out, reorderedFrames)
		})
	}
}

// readPcapFixtureData 读取夹具原始字节；gzip 压缩的夹具在测试侧解压。
func readPcapFixtureData(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join(pcapFixtureDir, name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("打开 pcap 夹具 %q 失败：%v（来源见 TestTLSFixtureIntegrity）", path, err)
	}
	if len(data) >= 2 && data[0] == 0x1f && data[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("解压 pcap 夹具 %q 失败：%v", path, err)
		}
		decompressed, readErr := io.ReadAll(gz)
		_ = gz.Close()
		if readErr != nil {
			t.Fatalf("读取解压后的 pcap 夹具 %q 失败：%v", path, readErr)
		}
		data = decompressed
	}
	if len(data) < 4 {
		t.Fatalf("pcap 夹具 %q 头部过短", path)
	}
	return data
}

// readTLSFixtureFrames 读取权威 pcap（classic、pcapng 或 gzip 压缩的 pcapng），
// 并把 raw IP 链路包装为以太网。
func readTLSFixtureFrames(t *testing.T, name string) []*wire.RawPacket {
	t.Helper()
	data := readPcapFixtureData(t, name)

	var frames []*wire.RawPacket
	appendFrame := func(raw []byte, ci gopacket.CaptureInfo, linkType layers.LinkType) {
		wrapped := normalizePcapLinkType(t, raw, linkType)
		ci.CaptureLength = len(wrapped)
		ci.Length = len(wrapped)
		frames = append(frames, &wire.RawPacket{Data: wrapped, CaptureInfo: ci})
	}

	if binary.LittleEndian.Uint32(data[:4]) == pcapngMagic {
		ng, err := pcapgo.NewNgReader(bytes.NewReader(data), pcapgo.NgReaderOptions{
			WantMixedLinkType:  true,
			SkipUnknownVersion: true,
		})
		if err != nil {
			t.Fatalf("解析 pcapng 夹具 %q 失败：%v", name, err)
		}
		for {
			raw, ci, err := ng.ReadPacketData()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("读取 pcapng 夹具 %q 失败：%v", name, err)
			}
			linkType := ng.LinkType()
			if len(ci.AncillaryData) > 0 {
				if perPacket, ok := ci.AncillaryData[0].(layers.LinkType); ok {
					linkType = perPacket
				}
			}
			appendFrame(raw, ci, linkType)
		}
	} else {
		classic, err := pcapgo.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("解析 pcap 夹具 %q 失败：%v", name, err)
		}
		for {
			raw, ci, err := classic.ReadPacketData()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("读取 pcap 夹具 %q 失败：%v", name, err)
			}
			appendFrame(raw, ci, classic.LinkType())
		}
	}
	if len(frames) == 0 {
		t.Fatalf("pcap 夹具 %q 不含报文", name)
	}
	return frames
}

// readTLSFixtureStreams 按方向拼接夹具的 TCP 载荷，用于在 pcap 层面校验探测结果。
// 客户端方向取首个无 ACK 的 SYN 源端点；夹具至少要包含一次完整 TCP 握手。
func readTLSFixtureStreams(t *testing.T, frames []*wire.RawPacket) (client, server []byte) {
	t.Helper()
	clients := make(map[pcapFlowID]pcapEndpoint)
	for _, raw := range frames {
		frame := parsePcapTCPFrame(t, raw)
		if frame.tcp.SYN && !frame.tcp.ACK {
			clients[frame.id] = frame.src
		}
	}
	for _, raw := range frames {
		frame := parsePcapTCPFrame(t, raw)
		if len(frame.tcp.Payload) == 0 {
			continue
		}
		if frame.src == clients[frame.id] {
			client = append(client, frame.tcp.Payload...)
		} else {
			server = append(server, frame.tcp.Payload...)
		}
	}
	return client, server
}

// pcapngEmbeddedKeylog 提取 pcapng Decryption Secrets Block 中的 NSS keylog 文本。
// 非 pcapng 或没有 DSB 时返回 nil。
func pcapngEmbeddedKeylog(t *testing.T, data []byte) []byte {
	t.Helper()
	if len(data) < 4 || binary.LittleEndian.Uint32(data[:4]) != pcapngMagic {
		return nil
	}
	var keylog bytes.Buffer
	for offset := 0; offset+12 <= len(data); {
		blockType := binary.LittleEndian.Uint32(data[offset : offset+4])
		blockLen := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		if blockLen < 12 || offset+blockLen > len(data) {
			break
		}
		if blockType == pcapngDecryptionSecretsBlock {
			body := data[offset+8 : offset+blockLen-4]
			if len(body) >= 8 {
				secretsType := binary.LittleEndian.Uint32(body[:4])
				secretsLen := int(binary.LittleEndian.Uint32(body[4:8]))
				if secretsType == pcapngSecretsTypeTLSKeylog && secretsLen > 0 && 8+secretsLen <= len(body) {
					payload := body[8 : 8+secretsLen]
					keylog.Write(payload)
					if payload[len(payload)-1] != '\n' {
						keylog.WriteByte('\n')
					}
				}
			}
		}
		offset += blockLen
	}
	return keylog.Bytes()
}

// normalizePcapLinkType 把 raw IP 帧补上合成以太网头；IP/TCP 字节保持不变。
// Null/Loop 是 BSD/macOS 环回链路，IP 包前带 4 字节地址族头，先剥离再按 raw IP 处理。
func normalizePcapLinkType(t *testing.T, data []byte, linkType layers.LinkType) []byte {
	t.Helper()
	switch linkType {
	case layers.LinkTypeEthernet:
		return data
	case layers.LinkTypeNull, layers.LinkTypeLoop:
		if len(data) < 4 {
			t.Fatalf("环回帧长度 %d 不足 4 字节地址族头", len(data))
		}
		data = data[4:]
	case layers.LinkTypeIPv4, layers.LinkTypeIPv6, layers.LinkTypeRaw:
	default:
		t.Fatalf("夹具使用了未预期的链路类型 %s(%d)", linkType, linkType)
	}
	if len(data) == 0 {
		t.Fatal("raw IP 帧为空")
	}
	etherType := layers.EthernetTypeIPv4
	switch data[0] >> 4 {
	case 4:
	case 6:
		etherType = layers.EthernetTypeIPv6
	default:
		t.Fatalf("raw IP 帧版本非法：0x%02x", data[0])
	}
	header := make([]byte, rewriterEthernetHeaderLen)
	copy(header[0:6], pcapFixtureDummyDstMAC[:])
	copy(header[6:12], pcapFixtureDummySrcMAC[:])
	binary.BigEndian.PutUint16(header[12:14], uint16(etherType))
	return append(header, data...)
}

// buildTLSFixtureKeylog 合并夹具的外部 keylog 与 pcapng DSB 内嵌 keylog，写入临时文件。
func buildTLSFixtureKeylog(t *testing.T, fixture tlsPcapFixture) string {
	t.Helper()
	var merged bytes.Buffer
	appendKeylog := func(data []byte) {
		if len(data) == 0 {
			return
		}
		merged.Write(data)
		if data[len(data)-1] != '\n' {
			merged.WriteByte('\n')
		}
	}
	for _, name := range fixture.keylogFiles {
		data, err := os.ReadFile(filepath.Join(pcapFixtureDir, name))
		if err != nil {
			t.Fatalf("读取 keylog 夹具 %q 失败：%v", name, err)
		}
		appendKeylog(data)
	}
	if fixture.embeddedKeylog {
		embedded := pcapngEmbeddedKeylog(t, readPcapFixtureData(t, fixture.pcapFile))
		if len(embedded) == 0 {
			t.Fatalf("夹具 %q 未包含可用的 DSB keylog", fixture.pcapFile)
		}
		appendKeylog(embedded)
	}
	path := filepath.Join(t.TempDir(), "keylog.txt")
	if err := os.WriteFile(path, merged.Bytes(), 0o600); err != nil {
		t.Fatalf("写入合并 keylog 失败：%v", err)
	}
	return path
}

// decryptPcapFixture 用夹具 keylog 创建 Manager，按给定顺序喂入帧并分析输出。
func decryptPcapFixture(t *testing.T, fixture tlsPcapFixture, frames []*wire.RawPacket) pcapRunResult {
	t.Helper()
	keylogPath := buildTLSFixtureKeylog(t, fixture)
	clock := &managerTestNow{now: frames[0].CaptureInfo.Timestamp}
	if clock.now.IsZero() {
		clock.now = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	}
	manager := newManagerForTest(t, keylogPath, clock, func(cfg *ManagerConfig) {
		// 权威抓包可能包含数十条并行连接，放宽流表上限以免 LRU 淘汰干扰断言。
		cfg.MaxFlows = 256
	})

	var out []*wire.RawPacket
	for _, frame := range frames {
		out = append(out, manager.Process(frame)...)
	}
	suites := make(map[pcapFlowID]uint16)
	for key, flow := range manager.flows {
		if flow.decoder == nil || flow.probeInfo == nil {
			continue
		}
		suites[pcapFlowID{
			a: pcapEndpoint{ip: key.ipA, port: key.portA},
			b: pcapEndpoint{ip: key.ipB, port: key.portB},
		}] = flow.probeInfo.suiteID
	}
	return pcapRunResult{
		out:      out,
		stats:    manager.Stats(),
		analysis: analyzePcapOutput(t, out),
		suites:   suites,
	}
}

// assertPcapStats 校验流状态迁移与解密工作量符合夹具预期。
func assertPcapStats(t *testing.T, fixture tlsPcapFixture, stats StatsSnapshot) {
	t.Helper()
	if stats.FlowsDecrypting != fixture.wantDecrypting {
		t.Fatalf("解密流 = %d，want %d（stats=%+v）", stats.FlowsDecrypting, fixture.wantDecrypting, stats)
	}
	if stats.FlowsDropped != fixture.wantDropped {
		t.Fatalf("丢弃流 = %d，want %d（stats=%+v）", stats.FlowsDropped, fixture.wantDropped, stats)
	}
	if stats.FlowsBroken != 0 {
		t.Fatalf("broken 流 = %d，want 0（stats=%+v）", stats.FlowsBroken, stats)
	}
	if stats.FlowsPassthrough != 0 {
		t.Fatalf("passthrough 流 = %d，want 0（stats=%+v）", stats.FlowsPassthrough, stats)
	}
	if stats.RecordsDecrypted == 0 || stats.PlaintextBytes == 0 {
		t.Fatalf("未产生解密记录或明文：%+v", stats)
	}
}

// mustPcapFixture 按名称查找夹具，缺失时直接失败。
func mustPcapFixture(t *testing.T, name string) tlsPcapFixture {
	t.Helper()
	for _, fixture := range tlsPcapFixtures {
		if fixture.name == name {
			return fixture
		}
	}
	t.Fatalf("未找到 pcap 夹具 %q", name)
	return tlsPcapFixture{}
}

// pcapPlaintextFlowIDs 返回真正产出明文的流，按首次出现顺序排列。
// 只输出握手控制帧的被丢弃流不会出现在结果中。
func pcapPlaintextFlowIDs(analysis pcapAnalysis) []pcapFlowID {
	ids := make([]pcapFlowID, 0, len(analysis.order))
	for _, id := range analysis.order {
		report := analysis.reports[id]
		if report.dirs[0].payload.Len() > 0 || report.dirs[1].payload.Len() > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}

// assertPcapSuites 校验解密成功的流覆盖了夹具声明的全部套件，且没有解密未登记套件。
func assertPcapSuites(t *testing.T, fixture tlsPcapFixture, analysis pcapAnalysis, suites map[pcapFlowID]uint16) {
	t.Helper()
	if len(fixture.wantSuites) == 0 {
		return
	}
	want := make(map[uint16]struct{}, len(fixture.wantSuites))
	for _, suite := range fixture.wantSuites {
		want[suite] = struct{}{}
	}
	got := make(map[uint16]struct{}, len(fixture.wantSuites))
	for _, id := range pcapPlaintextFlowIDs(analysis) {
		suite, ok := suites[id]
		if !ok {
			t.Fatalf("解密流 %v 未找到协商套件", id)
		}
		if _, expected := want[suite]; !expected {
			t.Fatalf("解密流 %v 的套件 0x%04x 不在预期集合中", id, suite)
		}
		got[suite] = struct{}{}
	}
	if len(got) != len(want) {
		t.Fatalf("解密覆盖套件 %d 种，want %d 种", len(got), len(want))
	}
	for suite := range want {
		if _, ok := got[suite]; !ok {
			t.Fatalf("预期套件 0x%04x 未被解密", suite)
		}
	}
}

// analyzePcapOutput 解析输出帧，按归一化五元组分组并收集双向明文与序号。
func analyzePcapOutput(t *testing.T, frames []*wire.RawPacket) pcapAnalysis {
	t.Helper()
	parsed := make([]pcapParsedFrame, 0, len(frames))
	for _, frame := range frames {
		parsed = append(parsed, parsePcapTCPFrame(t, frame))
	}

	clients := make(map[pcapFlowID]pcapEndpoint)
	for _, frame := range parsed {
		if frame.tcp.SYN && !frame.tcp.ACK {
			if _, exists := clients[frame.id]; !exists {
				clients[frame.id] = frame.src
			}
		}
	}

	analysis := pcapAnalysis{reports: make(map[pcapFlowID]*pcapFlowReport)}
	for _, frame := range parsed {
		report := analysis.reports[frame.id]
		if report == nil {
			client, ok := clients[frame.id]
			if !ok {
				t.Fatalf("流 %v 没有合成 SYN，无法确定客户端方向", frame.id)
			}
			report = &pcapFlowReport{client: client}
			analysis.reports[frame.id] = report
			analysis.order = append(analysis.order, frame.id)
		}
		if frame.tcp.SYN {
			if frame.tcp.ACK {
				report.serverISN = frame.tcp.Seq
			} else {
				report.clientISN = frame.tcp.Seq
			}
		}
		if len(report.first) < 3 {
			report.first = append(report.first, frame)
		}
		dir := 0
		if frame.src != report.client {
			dir = 1
		}
		if len(frame.tcp.Payload) == 0 {
			continue
		}
		report.dirs[dir].seqs = append(report.dirs[dir].seqs, frame.tcp.Seq)
		report.dirs[dir].lengths = append(report.dirs[dir].lengths, len(frame.tcp.Payload))
		_, _ = report.dirs[dir].payload.Write(frame.tcp.Payload)
	}
	return analysis
}

// parsePcapTCPFrame 把以太网帧解析为 IP/TCP 端点。
func parsePcapTCPFrame(t *testing.T, raw *wire.RawPacket) pcapParsedFrame {
	t.Helper()
	if raw == nil {
		t.Fatal("输出帧为 nil")
	}
	packet := gopacket.NewPacket(raw.Data, layers.LinkTypeEthernet, gopacket.Default)
	if errLayer := packet.ErrorLayer(); errLayer != nil {
		t.Fatalf("解析以太网帧失败：%v", errLayer.Error())
	}
	tcpLayer, ok := packet.Layer(layers.LayerTypeTCP).(*layers.TCP)
	if !ok {
		t.Fatalf("帧缺少 TCP 层：%v", packet.Layers())
	}
	var srcIP, dstIP net.IP
	switch network := packet.NetworkLayer().(type) {
	case *layers.IPv4:
		srcIP, dstIP = network.SrcIP, network.DstIP
	case *layers.IPv6:
		srcIP, dstIP = network.SrcIP, network.DstIP
	default:
		t.Fatalf("帧缺少 IP 层：%v", packet.Layers())
	}
	src := pcapEndpoint{ip: managerIP16(srcIP), port: uint16(tcpLayer.SrcPort)}
	dst := pcapEndpoint{ip: managerIP16(dstIP), port: uint16(tcpLayer.DstPort)}
	return pcapParsedFrame{
		id:  makePcapFlowID(src, dst),
		src: src,
		tcp: tcpLayer,
	}
}

// makePcapFlowID 归一化端点顺序，与 Manager 的流键保持一致。
func makePcapFlowID(src, dst pcapEndpoint) pcapFlowID {
	if managerEndpointLess(dst.ip, dst.port, src.ip, src.port) {
		return pcapFlowID{a: dst, b: src}
	}
	return pcapFlowID{a: src, b: dst}
}

// assertPcapSyntheticHandshake 校验每条解密流先补发 SYN、SYN-ACK 与第三次 ACK。
func assertPcapSyntheticHandshake(t *testing.T, analysis pcapAnalysis) {
	t.Helper()
	for _, id := range pcapPlaintextFlowIDs(analysis) {
		report := analysis.reports[id]
		if len(report.first) < 2 {
			t.Fatalf("流 %v 输出仅 %d 帧，缺少握手", id, len(report.first))
		}
		syn, synAck := report.first[0], report.first[1]
		if !syn.tcp.SYN || syn.tcp.ACK || syn.src != report.client || syn.tcp.Seq != report.clientISN {
			t.Fatalf("流 %v 首帧不是客户端 SYN：%+v", id, syn.tcp)
		}
		if !synAck.tcp.SYN || !synAck.tcp.ACK || synAck.tcp.Seq != report.serverISN || synAck.tcp.Ack != report.clientISN+1 {
			t.Fatalf("流 %v 第二帧不是 SYN-ACK：%+v", id, synAck.tcp)
		}
		// 真实抓包可能自带第三次 ACK，也可能第一个数据帧同时承担 ACK；
		// 只有第三帧确为纯 ACK 时才进一步校验其序号。
		if len(report.first) >= 3 && len(report.first[2].tcp.Payload) == 0 {
			ack := report.first[2]
			if ack.tcp.SYN || !ack.tcp.ACK || ack.tcp.Seq != report.clientISN+1 || ack.tcp.Ack != report.serverISN+1 {
				t.Fatalf("流 %v 第三帧不是第三次 ACK：%+v", id, ack.tcp)
			}
		}
	}
}

// assertPcapPlaintext 校验明文流数量、HTTP 内容与序号连续性。
func assertPcapPlaintext(t *testing.T, fixture tlsPcapFixture, analysis pcapAnalysis) {
	t.Helper()
	ids := pcapPlaintextFlowIDs(analysis)
	if len(ids) != fixture.wantPlaintextFlows {
		t.Fatalf("明文流 = %d 条，want %d 条", len(ids), fixture.wantPlaintextFlows)
	}
	var clientUnion strings.Builder
	var serverUnion strings.Builder
	for _, id := range ids {
		report := analysis.reports[id]
		clientText := strings.ToLower(report.dirs[0].payload.String())
		serverText := strings.ToLower(report.dirs[1].payload.String())
		clientUnion.WriteString(clientText)
		clientUnion.WriteByte('\n')
		serverUnion.WriteString(serverText)
		serverUnion.WriteByte('\n')

		for _, want := range fixture.wantEachClientText {
			if !strings.Contains(clientText, strings.ToLower(want)) {
				t.Fatalf("流 %v 客户端明文缺少 %q，实际 %q", id, want, clientText)
			}
		}
		for _, want := range fixture.wantEachServerText {
			if !strings.Contains(serverText, strings.ToLower(want)) {
				t.Fatalf("流 %v 服务端明文缺少 %q，实际 %q", id, want, serverText)
			}
		}
		// 部分权威抓包（如 TLS1.0 dhe1）只有单向应用数据，空方向不做序号断言。
		if report.dirs[0].payload.Len() > 0 {
			assertManagerDataSequence(t, report.dirs[0], report.clientISN)
		}
		if report.dirs[1].payload.Len() > 0 {
			assertManagerDataSequence(t, report.dirs[1], report.serverISN)
		}
	}
	for _, want := range fixture.wantUnionClientText {
		if !strings.Contains(clientUnion.String(), strings.ToLower(want)) {
			t.Fatalf("全部客户端明文缺少 %q，实际 %q", want, clientUnion.String())
		}
	}
	for _, want := range fixture.wantUnionServerText {
		if !strings.Contains(serverUnion.String(), strings.ToLower(want)) {
			t.Fatalf("全部服务端明文缺少 %q，实际 %q", want, serverUnion.String())
		}
	}
}

// assertPcapNoCiphertext 断言输出 TCP 载荷不包含输入抓包中任何 TLS 记录体前缀。
func assertPcapNoCiphertext(t *testing.T, out, input []*wire.RawPacket) {
	t.Helper()
	var payloads [][]byte
	for _, raw := range out {
		frame := parsePcapTCPFrame(t, raw)
		if len(frame.tcp.Payload) > 0 {
			payloads = append(payloads, frame.tcp.Payload)
		}
	}
	for _, needle := range pcapRecordPrefixes(t, input) {
		for _, payload := range payloads {
			if bytes.Contains(payload, needle) {
				t.Fatalf("输出明文泄露了密文前缀 %x", needle)
			}
		}
	}
}

// pcapRecordPrefixes 从输入抓包中提取各方向 TLS 记录体的前缀。
func pcapRecordPrefixes(t *testing.T, input []*wire.RawPacket) [][]byte {
	t.Helper()
	type streamKey struct {
		id  pcapFlowID
		src pcapEndpoint
	}
	segments := make(map[streamKey][]pcapParsedFrame)
	for _, raw := range input {
		frame := parsePcapTCPFrame(t, raw)
		if len(frame.tcp.Payload) == 0 {
			continue
		}
		key := streamKey{id: frame.id, src: frame.src}
		segments[key] = append(segments[key], frame)
	}

	var prefixes [][]byte
	for _, frames := range segments {
		sort.SliceStable(frames, func(i, j int) bool { return frames[i].tcp.Seq < frames[j].tcp.Seq })
		var stream bytes.Buffer
		for _, frame := range frames {
			stream.Write(frame.tcp.Payload)
		}
		data := stream.Bytes()
		for offset := 0; offset+5 <= len(data); {
			length := int(binary.BigEndian.Uint16(data[offset+3 : offset+5]))
			end := offset + 5 + length
			if end > len(data) {
				break
			}
			body := data[offset+5 : end]
			if len(body) >= 16 {
				prefix := body
				if len(prefix) > 32 {
					prefix = prefix[:32]
				}
				prefixes = append(prefixes, bytes.Clone(prefix))
			}
			offset = end
		}
	}
	return prefixes
}

// reorderPcapFrames 保留每条流的控制帧与首个双向载荷帧，把其余数据帧逆序重放以
// 制造 TCP 乱序；FIN/RST 固定放到流尾，避免乱序把连接提前关闭而掩盖解密结果。
func reorderPcapFrames(t *testing.T, frames []*wire.RawPacket) []*wire.RawPacket {
	t.Helper()
	type flowGroup struct {
		// anchored 记录两个方向是否已经选过锚点帧。
		anchored [2]bool
		// head 是按原始顺序保留的 SYN/SYN-ACK 控制帧。
		head []int
		// anchors 是按原始顺序保留的首个双向载荷帧。
		anchors []int
		// body 是其余数据帧的原始下标，重放时逆序。
		body []int
		// tail 是按原始顺序保留的 FIN/RST 帧。
		tail []int
	}
	groups := make(map[pcapFlowID]*flowGroup)
	var order []pcapFlowID
	for index, raw := range frames {
		frame := parsePcapTCPFrame(t, raw)
		group := groups[frame.id]
		if group == nil {
			group = &flowGroup{}
			groups[frame.id] = group
			order = append(order, frame.id)
		}
		switch {
		case frame.tcp.FIN || frame.tcp.RST:
			group.tail = append(group.tail, index)
			continue
		case len(frame.tcp.Payload) == 0:
			// SYN/SYN-ACK/纯 ACK 保持原序放在流首，避免乱序把第三次 ACK 或
			// 中继 ACK 推迟到数据之后影响握手判定。
			group.head = append(group.head, index)
			continue
		}
		dir := 0
		if frame.src != frame.id.a {
			dir = 1
		}
		if len(frame.tcp.Payload) > 0 && !group.anchored[dir] {
			group.anchored[dir] = true
			group.anchors = append(group.anchors, index)
			continue
		}
		group.body = append(group.body, index)
	}

	reordered := make([]*wire.RawPacket, 0, len(frames))
	for _, id := range order {
		group := groups[id]
		for _, index := range group.head {
			reordered = append(reordered, frames[index])
		}
		for _, index := range group.anchors {
			reordered = append(reordered, frames[index])
		}
		for i := len(group.body) - 1; i >= 0; i-- {
			reordered = append(reordered, frames[group.body[i]])
		}
		for _, index := range group.tail {
			reordered = append(reordered, frames[index])
		}
	}
	return reordered
}
