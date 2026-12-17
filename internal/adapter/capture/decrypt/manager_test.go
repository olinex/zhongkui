package decrypt

import (
	"bytes"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	// 第三方
	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// managerTestNow 是可推进的测试时钟。
type managerTestNow struct {
	mu  sync.Mutex
	now time.Time
}

// Now 返回当前测试时间。
func (c *managerTestNow) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance 推进测试时间。
func (c *managerTestNow) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// managerTestFrameSpec 描述一个测试 TCP 帧，五元组默认与 rewriter 测试一致。
type managerTestFrameSpec struct {
	client  bool
	seq     uint32
	ack     uint32
	flags   uint8
	payload []byte
	ts      time.Time
}

// managerTestFlow 保存一条测试双向流的 ISN、默认时间与可选客户端端口。
type managerTestFlow struct {
	cisn       uint32
	sisn       uint32
	base       time.Time
	clientPort layers.TCPPort
}

// newManagerTestPacket 生成 Ethernet/IPv4/TCP 原始帧；client=false 时交换 endpoints。
func newManagerTestPacket(t *testing.T, flow managerTestFlow, spec managerTestFrameSpec) *wire.RawPacket {
	t.Helper()
	return newManagerTestPacketWithOptions(t, flow, spec, nil)
}

// newManagerTestPacketWithOptions 在默认帧上应用额外选项（IPv6/VLAN 等）后序列化。
// mutate 在方向交换前执行，因此设置的源/目的地址按客户端→服务端语义解释。
func newManagerTestPacketWithOptions(
	t *testing.T,
	flow managerTestFlow,
	spec managerTestFrameSpec,
	mutate func(*rewriterTestFrameOptions),
) *wire.RawPacket {
	t.Helper()
	opts := defaultRewriterTestFrameOptions()
	if flow.clientPort != 0 {
		opts.srcPort = flow.clientPort
	}
	opts.seq = spec.seq
	opts.ack = spec.ack
	opts.flags = spec.flags
	opts.payload = spec.payload
	if mutate != nil {
		mutate(&opts)
	}
	if !spec.client {
		opts.srcMAC, opts.dstMAC = opts.dstMAC, opts.srcMAC
		opts.srcIP, opts.dstIP = opts.dstIP, opts.srcIP
		opts.srcPort, opts.dstPort = opts.dstPort, opts.srcPort
	}
	data := serializeRewriterTestFrame(t, opts)
	ts := spec.ts
	if ts.IsZero() {
		ts = flow.base
	}
	return &wire.RawPacket{
		Data: data,
		CaptureInfo: gopacket.CaptureInfo{
			Timestamp:     ts,
			CaptureLength: len(data),
			Length:        len(data),
		},
	}
}

// writeManagerTestKeylog 写入至少一条有效无关密钥，满足 NewManager 的首次加载要求。
func writeManagerTestKeylog(t *testing.T, extra []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keylog.txt")
	unrelated := bytes.Repeat([]byte("11"), 32)
	secret := bytes.Repeat([]byte("22"), 48)
	initial := append([]byte("CLIENT_RANDOM "+string(unrelated)+" "+fmt.Sprintf("%x", secret)+"\n"), extra...)
	if err := os.WriteFile(path, initial, 0o600); err != nil {
		t.Fatalf("write initial keylog: %v", err)
	}
	return path
}

// newManagerForTest 创建使用虚拟时钟和指定 keylog 的 Manager。
func newManagerForTest(t *testing.T, path string, clock *managerTestNow, mutate func(*ManagerConfig)) *Manager {
	t.Helper()
	cfg := ManagerConfig{
		KeyLogPath:      path,
		LinkType:        layers.LinkTypeEthernet,
		MaxFlows:        16,
		MaxPendingBytes: 4 << 20,
		KeyWaitTimeout:  10 * time.Second,
		IdleTimeout:     30 * time.Second,
		Now:             clock.Now,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	manager, err := NewManager(cfg)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(manager.Close)
	return manager
}

// managerTestTLSRecord 构造一个明文 TLS 记录，仅用于非真实解密的等待/淘汰测试。
func managerTestTLSRecord(payload []byte) []byte {
	out := []byte{0x16, 0x03, 0x03, byte(len(payload) >> 8), byte(len(payload))}
	return append(out, payload...)
}

// managerTestProcessAll 处理一组帧并按顺序合并输出。
func managerTestProcessAll(t *testing.T, manager *Manager, packets ...*wire.RawPacket) []*wire.RawPacket {
	t.Helper()
	var out []*wire.RawPacket
	for _, pkt := range packets {
		out = append(out, manager.Process(pkt)...)
	}
	return out
}

// assertOnlyOriginalPackets 断言输出数量、顺序和字节与输入完全一致。
func assertOnlyOriginalPackets(t *testing.T, out, inputs []*wire.RawPacket) {
	t.Helper()
	if len(out) != len(inputs) {
		t.Fatalf("output packet count = %d, want %d", len(out), len(inputs))
	}
	for i := range inputs {
		if !bytes.Equal(out[i].Data, inputs[i].Data) {
			t.Fatalf("output packet %d differs from original", i)
		}
	}
}

func TestManagerNonTLSPayloadPassthrough(t *testing.T) {
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)}
	path := writeManagerTestKeylog(t, nil)
	manager := newManagerForTest(t, path, clock, nil)
	flow := managerTestFlow{cisn: 1000, sisn: 5000, base: clock.Now()}

	syn := newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: 1000, flags: rewriterTCPFlagSYN})
	synAck := newManagerTestPacket(t, flow, managerTestFrameSpec{client: false, seq: 5000, ack: 1001, flags: rewriterTCPFlagSYN | rewriterTCPFlagACK})
	ack := newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: 1001, ack: 5001, flags: rewriterTCPFlagACK})
	plain := newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: 1001, ack: 5001, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH, payload: []byte("GET / HTTP/1.1\r\n\r\n")})

	out := managerTestProcessAll(t, manager, syn, synAck, ack, plain)
	assertOnlyOriginalPackets(t, out, []*wire.RawPacket{syn, synAck, ack, plain})
	if got := manager.Stats().FlowsPassthrough; got != 1 {
		t.Fatalf("passthrough count = %d, want 1", got)
	}
}

func TestManagerKeyWaitTimeoutDropsCachedFrames(t *testing.T) {
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 1, 0, 0, time.UTC)}
	path := writeManagerTestKeylog(t, nil)
	manager := newManagerForTest(t, path, clock, nil)
	flow := managerTestFlow{cisn: 2000, sisn: 6000, base: clock.Now()}

	syn := newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: 2000, flags: rewriterTCPFlagSYN})
	synAck := newManagerTestPacket(t, flow, managerTestFrameSpec{client: false, seq: 6000, ack: 2001, flags: rewriterTCPFlagSYN | rewriterTCPFlagACK})
	clientHello := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: true, seq: 2001, ack: 6001, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH,
		payload: managerTestTLSRecord([]byte{1, 0, 0, 40, 0x03, 0x03}), ts: clock.Now(),
	})
	ack := newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: 2001, ack: 6001, flags: rewriterTCPFlagACK})
	windowAck := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: false, seq: 6001, ack: 2001 + 30, flags: rewriterTCPFlagACK,
	})
	serverHello := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: false, seq: 6001, ack: 2001 + 30, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH,
		payload: managerTestTLSRecord([]byte{2, 0, 0, 40, 0x03, 0x03}),
	})

	if out := manager.Process(syn); len(out) != 1 || out[0] != syn {
		t.Fatalf("SYN output = %d frames, want original", len(out))
	}
	if out := manager.Process(synAck); len(out) != 1 || out[0] != synAck {
		t.Fatalf("SYN-ACK output = %d frames, want original", len(out))
	}
	for pktIndex, pkt := range []*wire.RawPacket{clientHello, ack, windowAck, serverHello} {
		if out := manager.Process(pkt); len(out) != 0 {
			t.Fatalf("awaiting frame %d returned %d packets before timeout", pktIndex, len(out))
		}
	}

	clock.Advance(11 * time.Second)
	after := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: true, seq: 2001 + 30, ack: 6001, flags: rewriterTCPFlagACK,
	})
	if out := manager.Process(after); len(out) != 0 {
		t.Fatalf("timed-out TLS flow uploaded %d ciphertext frames, want none", len(out))
	}
	stats := manager.Stats()
	if stats.FlowsDropped != 1 {
		t.Fatalf("dropped flows = %d, want 1", stats.FlowsDropped)
	}
	if stats.DroppedBytes <= 0 {
		t.Fatalf("dropped bytes = %d, want positive", stats.DroppedBytes)
	}
	if stats.FlowsPassthrough != 0 {
		t.Fatalf("passthrough flows = %d, want 0", stats.FlowsPassthrough)
	}
	// 丢弃后该流后续帧也不能再被上传。
	later := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: true, seq: 2001 + 60, ack: 6001, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH, payload: []byte("cipher"),
	})
	if out := manager.Process(later); len(out) != 0 {
		t.Fatalf("dropped flow returned %d later frames", len(out))
	}
}

// TestManagerBufferUsageIncludesProbe 验证 Hello 探测前缀计入单流用量与全局预算。
func TestManagerBufferUsageIncludesProbe(t *testing.T) {
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 3, 0, 0, time.UTC)}
	manager := newManagerForTest(t, writeManagerTestKeylog(t, nil), clock, nil)
	if got := manager.cfg.MaxBufferedBytes; got != defaultManagerMaxBufferedBytes {
		t.Fatalf("default global buffer = %d, want %d", got, defaultManagerMaxBufferedBytes)
	}

	flow := &managerFlow{}
	flow.dirs[0].probe = make([]byte, 2048)
	if got := manager.bufferedUsage(flow); got < 2048 {
		t.Fatalf("buffered usage = %d, want at least probe length 2048", got)
	}
}

// TestManagerGlobalBufferBudgetEvictsOldest 验证全局预算超限时淘汰最久未活动的等待流。
func TestManagerGlobalBufferBudgetEvictsOldest(t *testing.T) {
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 4, 0, 0, time.UTC)}
	manager := newManagerForTest(t, writeManagerTestKeylog(t, nil), clock, func(cfg *ManagerConfig) {
		cfg.MaxFlows = 8
		cfg.MaxBufferedBytes = 1500
	})

	first := managerTestFlow{cisn: 2000, sisn: 6000, base: clock.Now(), clientPort: 49152}
	feedManagerTLSFlow(t, manager, first, 300)
	if manager.Stats().FlowsDropped != 0 {
		t.Fatalf("first flow dropped = %d, want 0", manager.Stats().FlowsDropped)
	}
	if got := manager.totalBuffered; got > 1500 {
		t.Fatalf("first flow buffered = %d, want <= 1500", got)
	}

	clock.Advance(time.Second)
	second := managerTestFlow{cisn: 3000, sisn: 7000, base: clock.Now(), clientPort: 49153}
	feedManagerTLSFlow(t, manager, second, 300)

	if got := manager.Stats().FlowsEvicted; got < 1 {
		t.Fatalf("evicted flows = %d, want at least 1", got)
	}
	if got := manager.Stats().FlowsDropped; got < 1 {
		t.Fatalf("dropped flows = %d, want at least 1 for evicted awaiting flow", got)
	}
	if got := manager.totalBuffered; got > 1500 {
		t.Fatalf("global buffered = %d, want <= 1500 after enforcement", got)
	}
	var sum int64
	for _, flow := range manager.flows {
		sum += flow.buffered
	}
	if manager.totalBuffered != sum {
		t.Fatalf("global buffered = %d, want sum of flow usage %d", manager.totalBuffered, sum)
	}
	if manager.flows[makeManagerFlowKey(mustManagerTemplateForFlow(t, first))] != nil {
		t.Fatal("oldest flow was not evicted")
	}
	secondKey := makeManagerFlowKey(mustManagerTemplateForFlow(t, second))
	if flow := manager.flows[secondKey]; flow == nil || flow.state != managerFlowAwaitingKey {
		t.Fatalf("second flow state = %v, want awaiting", flow)
	}
}

// feedManagerTLSFlow 喂入一条完成握手但无密钥的 TLS 流，使其进入 awaiting-key。
func feedManagerTLSFlow(t *testing.T, manager *Manager, flow managerTestFlow, payloadLen int) {
	t.Helper()
	syn := newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: flow.cisn, flags: rewriterTCPFlagSYN})
	synAck := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: false, seq: flow.sisn, ack: flow.cisn + 1, flags: rewriterTCPFlagSYN | rewriterTCPFlagACK,
	})
	// 构造一个尚未收齐的 ClientHello（声明长度大于实际数据），使探测停留在 errNeedMore。
	handshake := append([]byte{0x01, 0x00, 0x10, 0x00}, make([]byte, payloadLen)...)
	hello := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: true, seq: flow.cisn + 1, ack: flow.sisn + 1, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH,
		payload: managerTestTLSRecord(handshake),
	})
	for index, pkt := range []*wire.RawPacket{syn, synAck} {
		if out := manager.Process(pkt); len(out) != 1 {
			t.Fatalf("handshake packet %d output = %d frames, want original", index, len(out))
		}
	}
	if out := manager.Process(hello); len(out) != 0 {
		t.Fatalf("ClientHello output = %d frames, want awaiting", len(out))
	}
}

// TestManagerNewSYNResetsTerminalFlow 验证同一五元组被新连接复用时，
// 新 SYN 能重置已丢弃的旧流并重新按明文透传，而不是被静默吞掉。
func TestManagerNewSYNResetsTerminalFlow(t *testing.T) {
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 2, 0, 0, time.UTC)}
	path := writeManagerTestKeylog(t, nil)
	manager := newManagerForTest(t, path, clock, nil)

	oldFlow := managerTestFlow{cisn: 4000, sisn: 8000, base: clock.Now()}
	oldSYN := newManagerTestPacket(t, oldFlow, managerTestFrameSpec{client: true, seq: 4000, flags: rewriterTCPFlagSYN})
	oldSYNACK := newManagerTestPacket(t, oldFlow, managerTestFrameSpec{client: false, seq: 8000, ack: 4001, flags: rewriterTCPFlagSYN | rewriterTCPFlagACK})
	oldHello := newManagerTestPacket(t, oldFlow, managerTestFrameSpec{
		client: true, seq: 4001, ack: 8001, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH,
		payload: managerTestTLSRecord([]byte{1, 0, 0, 40, 3, 3}),
	})
	oldAck := newManagerTestPacket(t, oldFlow, managerTestFrameSpec{client: true, seq: 4031, ack: 8001, flags: rewriterTCPFlagACK})

	if out := manager.Process(oldSYN); len(out) != 1 {
		t.Fatalf("old flow SYN output = %d frames, want original", len(out))
	}
	if out := manager.Process(oldSYNACK); len(out) != 1 {
		t.Fatalf("old flow SYN-ACK output = %d frames, want original", len(out))
	}
	if out := manager.Process(oldHello); len(out) != 0 {
		t.Fatalf("old flow ClientHello output = %d frames, want awaiting", len(out))
	}
	// 同一连接的 SYN 重传不能清空已缓存的握手数据。
	if out := manager.Process(oldSYN); len(out) != 0 {
		t.Fatalf("duplicate SYN output = %d frames, want none", len(out))
	}
	oldKey := makeManagerFlowKey(mustManagerTemplateForFlow(t, oldFlow))
	if state := manager.flows[oldKey].state; state != managerFlowAwaitingKey {
		t.Fatalf("duplicate SYN reset flow state = %v, want awaiting", state)
	}
	clock.Advance(11 * time.Second)
	if out := manager.Process(oldAck); len(out) != 0 {
		t.Fatalf("timed-out old flow uploaded %d frames, want none", len(out))
	}
	if manager.Stats().FlowsDropped != 1 {
		t.Fatalf("flows dropped = %d, want 1", manager.Stats().FlowsDropped)
	}

	// 同一五元组的新连接：新 SYN 必须被放行并重新建立流状态。
	newFlow := managerTestFlow{cisn: 9000, sisn: 12000, base: clock.Now()}
	newSYN := newManagerTestPacket(t, newFlow, managerTestFrameSpec{client: true, seq: 9000, flags: rewriterTCPFlagSYN})
	if out := manager.Process(newSYN); len(out) != 1 || !bytes.Equal(out[0].Data, newSYN.Data) {
		t.Fatalf("reused flow SYN output = %d frames, want original SYN", len(out))
	}
	newSYNACK := newManagerTestPacket(t, newFlow, managerTestFrameSpec{client: false, seq: 12000, ack: 9001, flags: rewriterTCPFlagSYN | rewriterTCPFlagACK})
	if out := manager.Process(newSYNACK); len(out) != 1 || !bytes.Equal(out[0].Data, newSYNACK.Data) {
		t.Fatalf("reused flow SYN-ACK output = %d frames, want original SYN-ACK", len(out))
	}
	newACK := newManagerTestPacket(t, newFlow, managerTestFrameSpec{client: true, seq: 9001, ack: 12001, flags: rewriterTCPFlagACK})
	if out := manager.Process(newACK); len(out) != 1 || !bytes.Equal(out[0].Data, newACK.Data) {
		t.Fatalf("reused flow third ACK output = %d frames, want original ACK", len(out))
	}
	newPlain := newManagerTestPacket(t, newFlow, managerTestFrameSpec{
		client: true, seq: 9001, ack: 12001, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH,
		payload: []byte("GET /new HTTP/1.1\r\n\r\n"),
	})
	if out := manager.Process(newPlain); len(out) != 1 || !bytes.Equal(out[0].Data, newPlain.Data) {
		t.Fatalf("reused flow plaintext output = %d frames, want original plaintext packet", len(out))
	}
	if got := manager.Stats().FlowsPassthrough; got != 1 {
		t.Fatalf("reused flow passthrough count = %d, want 1", got)
	}
}

// managerRecordPayloads 返回原始 TLS 流中每条记录体的前缀，用于检查密文是否泄漏。
func managerRecordPayloads(t *testing.T, stream []byte) [][]byte {
	t.Helper()
	var payloads [][]byte
	for offset := 0; offset+5 <= len(stream); {
		length := int(binary.BigEndian.Uint16(stream[offset+3 : offset+5]))
		end := offset + 5 + length
		if end > len(stream) {
			t.Fatalf("invalid test stream record at %d", offset)
		}
		payloads = append(payloads, stream[offset+5:end])
		offset = end
	}
	return payloads
}

// assertManagerNoCiphertextPayload 检查输出 TCP payload 不包含任何长度足够的
// 原始记录体连续片段；合成帧头中出现相同随机字节不算密文泄漏。
func assertManagerNoCiphertextPayload(t *testing.T, frames []*wire.RawPacket, result *tlsSessionResult) {
	t.Helper()
	rawByDir := [2][]byte{result.clientStream, result.serverStream}
	for _, raw := range frames {
		packet := gopacket.NewPacket(raw.Data, layers.LinkTypeEthernet, gopacket.Default)
		tcpLayer, ok := packet.Layer(layers.LayerTypeTCP).(*layers.TCP)
		if !ok || len(tcpLayer.Payload) == 0 {
			continue
		}
		for dir, stream := range rawByDir {
			for _, recordPayload := range managerRecordPayloads(t, stream) {
				needle := recordPayload
				if len(needle) > 32 {
					needle = needle[:32]
				}
				if len(needle) >= 16 && bytes.Contains(tcpLayer.Payload, needle) {
					t.Fatalf("output TCP payload leaks dir=%d ciphertext prefix %x", dir, needle)
				}
			}
		}
	}
}

// managerDirectionPayload 是解析输出后某一方向的连续明文及 seq 观测。
type managerDirectionPayload struct {
	payload bytes.Buffer
	seqs    []uint32
	lengths []int
}

// collectManagerTCPPayloads 解析合成帧，按客户端/服务端方向拼接 TCP payload。
func collectManagerTCPPayloads(t *testing.T, frames []*wire.RawPacket, clientPort uint16) [2]managerDirectionPayload {
	t.Helper()
	var result [2]managerDirectionPayload
	for _, raw := range frames {
		if raw == nil {
			t.Fatal("nil output frame")
		}
		packet := gopacket.NewPacket(raw.Data, layers.LinkTypeEthernet, gopacket.Default)
		if layer := packet.ErrorLayer(); layer != nil {
			t.Fatalf("parse output frame: %v", layer.Error())
		}
		tcpLayer, ok := packet.Layer(layers.LayerTypeTCP).(*layers.TCP)
		if !ok {
			t.Fatal("output frame has no TCP layer")
		}
		dir := 1
		if uint16(tcpLayer.SrcPort) == clientPort {
			dir = 0
		}
		result[dir].seqs = append(result[dir].seqs, tcpLayer.Seq)
		result[dir].lengths = append(result[dir].lengths, len(tcpLayer.Payload))
		if len(tcpLayer.Payload) > 0 {
			result[dir].payload.Write(tcpLayer.Payload)
		}
	}
	return result
}

// managerRecordSegments 将原始 TCP 字节按 TLS 记录边界切成带序号的 payload 段。
// 为简化测试，每条记录作为一个段；调用方可在记录之间插入纯 ACK。
func managerRecordSegments(t *testing.T, stream []byte) [][]byte {
	t.Helper()
	var segments [][]byte
	for offset := 0; offset < len(stream); {
		if offset+5 > len(stream) {
			t.Fatalf("trailing partial record header at %d/%d", offset, len(stream))
		}
		length := int(binary.BigEndian.Uint16(stream[offset+3 : offset+5]))
		end := offset + 5 + length
		if end > len(stream) {
			t.Fatalf("record at %d length %d exceeds stream %d", offset, length, len(stream))
		}
		segments = append(segments, stream[offset:end])
		offset = end
	}
	return segments
}

// managerFeedRealSession 将双向真实记录交错送入 Manager，并在每条记录前插入纯 ACK。
func managerFeedRealSession(
	t *testing.T,
	manager *Manager,
	result *tlsSessionResult,
	flow managerTestFlow,
	interleave bool,
) []*wire.RawPacket {
	t.Helper()
	return managerFeedRealSessionWithOptions(t, manager, result, flow, interleave, nil)
}

// managerFeedRealSessionWithOptions 与 managerFeedRealSession 相同，可为每帧应用额外封装选项。
func managerFeedRealSessionWithOptions(
	t *testing.T,
	manager *Manager,
	result *tlsSessionResult,
	flow managerTestFlow,
	interleave bool,
	mutate func(*rewriterTestFrameOptions),
) []*wire.RawPacket {
	t.Helper()
	c2s := managerRecordSegments(t, result.clientStream)
	s2c := managerRecordSegments(t, result.serverStream)
	seqC, seqS := flow.cisn+1, flow.sisn+1
	var out []*wire.RawPacket
	feed := func(client bool, payload []byte, seq *uint32) {
		ackSeq := seqS
		if !client {
			ackSeq = seqC
		}
		ackPkt := newManagerTestPacketWithOptions(t, flow, managerTestFrameSpec{
			client: client, seq: *seq, ack: ackSeq, flags: rewriterTCPFlagACK, ts: flow.base,
		}, mutate)
		out = append(out, manager.Process(ackPkt)...)
		dataPkt := newManagerTestPacketWithOptions(t, flow, managerTestFrameSpec{
			client: client, seq: *seq, ack: ackSeq, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH,
			payload: payload, ts: flow.base.Add(time.Duration(*seq) * time.Nanosecond),
		}, mutate)
		out = append(out, manager.Process(dataPkt)...)
		*seq += uint32(len(payload))
	}

	if !interleave {
		for _, payload := range c2s {
			feed(true, payload, &seqC)
		}
		for _, payload := range s2c {
			feed(false, payload, &seqS)
		}
		return out
	}

	maxSegments := max(len(c2s), len(s2c))
	for i := 0; i < maxSegments; i++ {
		if i < len(c2s) {
			feed(true, c2s[i], &seqC)
		}
		if i < len(s2c) {
			feed(false, s2c[i], &seqS)
		}
	}
	return out
}

// writeManagerSessionKeylog 将真实会话 keylog 写到独立文件，并先放无关有效条目。
func writeManagerSessionKeylog(t *testing.T, result *tlsSessionResult) string {
	t.Helper()
	return writeManagerTestKeylog(t, result.keyLog)
}

func TestManagerRealTLSSessionSuppressesCiphertextAndReordersPlaintext(t *testing.T) {
	for _, version := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		name := "TLS1.3"
		opts := tlsSessionOptions{version: tls.VersionTLS13}
		if version == tls.VersionTLS12 {
			name = "TLS1.2"
			opts = tlsSessionOptions{version: tls.VersionTLS12, tls12Suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256}
		}
		t.Run(name, func(t *testing.T) {
			result := runRealTLSSession(t, opts)
			path := writeManagerSessionKeylog(t, result)
			clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 2, 0, 0, time.UTC)}
			manager := newManagerForTest(t, path, clock, nil)
			flow := managerTestFlow{cisn: 3000, sisn: 7000, base: clock.Now()}

			syn := newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: flow.cisn, flags: rewriterTCPFlagSYN, ts: flow.base})
			synAck := newManagerTestPacket(t, flow, managerTestFrameSpec{client: false, seq: flow.sisn, ack: flow.cisn + 1, flags: rewriterTCPFlagSYN | rewriterTCPFlagACK, ts: flow.base})
			thirdAck := newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: flow.cisn + 1, ack: flow.sisn + 1, flags: rewriterTCPFlagACK, ts: flow.base})
			if out := managerTestProcessAll(t, manager, syn, synAck, thirdAck); len(out) != 3 {
				t.Fatalf("handshake output = %d, want 3 original frames", len(out))
			}

			out := managerFeedRealSession(t, manager, result, flow, true)
			if len(out) == 0 {
				t.Fatal("decryption produced no frames")
			}
			for _, raw := range out {
				if raw.CaptureInfo.CaptureLength != len(raw.Data) || raw.CaptureInfo.Length != len(raw.Data) {
					t.Fatal("synthesized output has inconsistent capture lengths")
				}
			}
			assertManagerNoCiphertextPayload(t, out, result)

			payloads := collectManagerTCPPayloads(t, out, 49152)
			if got, want := payloads[0].payload.String(), joinStrings(result.requests); got != want {
				t.Fatalf("c2s plaintext mismatch: got %d bytes want %d", len(got), len(want))
			}
			if got, want := payloads[1].payload.String(), joinStrings(result.responses); got != want {
				t.Fatalf("s2c plaintext mismatch: got %d bytes want %d", len(got), len(want))
			}
			assertManagerDataSequence(t, payloads[0], flow.cisn)
			assertManagerDataSequence(t, payloads[1], flow.sisn)

			stats := manager.Stats()
			if stats.RecordsDecrypted == 0 || stats.PlaintextBytes == 0 || stats.FlowsBroken != 0 {
				t.Fatalf("unexpected stats: %+v", stats)
			}
			if text := stats.String(); text == "" || !bytes.Contains([]byte(text), []byte("flows=1")) {
				t.Fatalf("stats string malformed: %q", text)
			}
		})
	}
}

// TestManagerIPv6AndVLANDecryption 验证 IPv6 与 VLAN 封装下的流键归一化、
// payload 边界判定、解密与合成帧输出，避免封装差异导致整条流被误丢弃。
func TestManagerIPv6AndVLANDecryption(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*rewriterTestFrameOptions)
		check  func(*testing.T, []byte)
	}{
		{
			name: "IPv6",
			mutate: func(opts *rewriterTestFrameOptions) {
				opts.ipv6 = true
				opts.srcIP = net.ParseIP("2001:db8::1")
				opts.dstIP = net.ParseIP("2001:db8::2")
			},
			check: func(t *testing.T, data []byte) {
				packet := gopacket.NewPacket(data, layers.LinkTypeEthernet, gopacket.Default)
				if _, ok := packet.NetworkLayer().(*layers.IPv6); !ok {
					t.Fatalf("synthesized frame is not IPv6: %v", packet.NetworkLayer())
				}
			},
		},
		{
			name:   "VLAN",
			mutate: func(opts *rewriterTestFrameOptions) { opts.vlan = 100 },
			check: func(t *testing.T, data []byte) {
				packet := gopacket.NewPacket(data, layers.LinkTypeEthernet, gopacket.Default)
				if packet.Layer(layers.LayerTypeDot1Q) == nil {
					t.Fatal("synthesized frame lost VLAN tag")
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			result := runRealTLSSession(t, tlsSessionOptions{
				version: tls.VersionTLS12, tls12Suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			})
			clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 7, 0, 0, time.UTC)}
			manager := newManagerForTest(t, writeManagerSessionKeylog(t, result), clock, nil)
			flow := managerTestFlow{cisn: 4000, sisn: 8000, base: clock.Now()}

			syn := newManagerTestPacketWithOptions(t, flow, managerTestFrameSpec{
				client: true, seq: flow.cisn, flags: rewriterTCPFlagSYN,
			}, tc.mutate)
			synAck := newManagerTestPacketWithOptions(t, flow, managerTestFrameSpec{
				client: false, seq: flow.sisn, ack: flow.cisn + 1, flags: rewriterTCPFlagSYN | rewriterTCPFlagACK,
			}, tc.mutate)
			thirdAck := newManagerTestPacketWithOptions(t, flow, managerTestFrameSpec{
				client: true, seq: flow.cisn + 1, ack: flow.sisn + 1, flags: rewriterTCPFlagACK,
			}, tc.mutate)
			if out := managerTestProcessAll(t, manager, syn, synAck, thirdAck); len(out) != 3 {
				t.Fatalf("handshake output = %d frames, want 3", len(out))
			}

			out := managerFeedRealSessionWithOptions(t, manager, result, flow, true, tc.mutate)
			if len(out) == 0 {
				t.Fatal("decryption produced no plaintext frames")
			}
			payloads := collectManagerTCPPayloads(t, out, 49152)
			if got, want := payloads[0].payload.String(), joinStrings(result.requests); got != want {
				t.Fatalf("c2s plaintext mismatch: got %d bytes want %d", len(got), len(want))
			}
			if got, want := payloads[1].payload.String(), joinStrings(result.responses); got != want {
				t.Fatalf("s2c plaintext mismatch: got %d bytes want %d", len(got), len(want))
			}
			for _, frame := range out {
				tc.check(t, frame.Data)
			}

			tmpl, err := parseFrameTemplate(syn.Data, layers.LinkTypeEthernet)
			if err != nil {
				t.Fatalf("parse %s template: %v", tc.name, err)
			}
			key := makeManagerFlowKey(tmpl)
			if state := manager.flows[key].state; state != managerFlowDecrypting {
				t.Fatalf("flow state = %v, want decrypting", state)
			}
			if got := manager.Stats().FlowsDropped; got != 0 {
				t.Fatalf("dropped flows = %d, want 0", got)
			}
		})
	}
}

// TestManagerFINAndRSTTranslation 验证解密流的 FIN/RST 被翻译到明文序号空间：
// FIN 只生成一次、RST 生成结束帧并关闭流、关闭后报文全部丢弃。
func TestManagerFINAndRSTTranslation(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{
		version: tls.VersionTLS12, tls12Suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	})
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 8, 0, 0, time.UTC)}
	manager := newManagerForTest(t, writeManagerSessionKeylog(t, result), clock, nil)
	flow := managerTestFlow{cisn: 5000, sisn: 9000, base: clock.Now()}

	handshake := managerTestProcessAll(t, manager,
		newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: 5000, flags: rewriterTCPFlagSYN}),
		newManagerTestPacket(t, flow, managerTestFrameSpec{client: false, seq: 9000, ack: 5001, flags: rewriterTCPFlagSYN | rewriterTCPFlagACK}),
		newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: 5001, ack: 9001, flags: rewriterTCPFlagACK}),
	)
	if len(handshake) != 3 {
		t.Fatalf("handshake output = %d frames, want 3", len(handshake))
	}
	if out := managerFeedRealSession(t, manager, result, flow, true); len(out) == 0 {
		t.Fatal("decryption produced no plaintext frames")
	}

	baseC, baseS := flow.cisn+1, flow.sisn+1
	emittedC := uint32(len(joinStrings(result.requests)))
	emittedS := uint32(len(joinStrings(result.responses)))

	clientFIN := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: true, seq: baseC + emittedC, ack: baseS + emittedS,
		flags: rewriterTCPFlagFIN | rewriterTCPFlagACK, ts: flow.base.Add(time.Second),
	})
	out := manager.Process(clientFIN)
	if len(out) != 1 {
		t.Fatalf("client FIN output = %d frames, want 1", len(out))
	}
	_, clientFINOut := parseRewriterTestPacket(t, out[0], layers.LinkTypeEthernet)
	if !clientFINOut.FIN || !clientFINOut.ACK || len(clientFINOut.Payload) != 0 {
		t.Fatalf("client FIN flags/payload incorrect: %+v", clientFINOut)
	}
	if clientFINOut.Seq != baseC+emittedC {
		t.Fatalf("client FIN seq = %d, want %d", clientFINOut.Seq, baseC+emittedC)
	}

	// 同一方向重复 FIN 不得再次输出。
	if out := manager.Process(clientFIN); len(out) != 0 {
		t.Fatalf("duplicate client FIN output = %d frames, want 0", len(out))
	}

	serverFIN := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: false, seq: baseS + emittedS, ack: baseC + emittedC + 1,
		flags: rewriterTCPFlagFIN | rewriterTCPFlagACK, ts: flow.base.Add(2 * time.Second),
	})
	out = manager.Process(serverFIN)
	if len(out) != 1 {
		t.Fatalf("server FIN output = %d frames, want 1", len(out))
	}
	_, serverFINOut := parseRewriterTestPacket(t, out[0], layers.LinkTypeEthernet)
	if !serverFINOut.FIN || !serverFINOut.ACK {
		t.Fatalf("server FIN flags incorrect: %+v", serverFINOut)
	}
	if serverFINOut.Seq != baseS+emittedS {
		t.Fatalf("server FIN seq = %d, want %d", serverFINOut.Seq, baseS+emittedS)
	}
	if serverFINOut.Ack != baseC+emittedC+1 {
		t.Fatalf("server FIN ack = %d, want %d", serverFINOut.Ack, baseC+emittedC+1)
	}

	serverRST := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: false, seq: baseS + emittedS + 1, ack: baseC + emittedC + 1,
		flags: rewriterTCPFlagRST | rewriterTCPFlagACK, ts: flow.base.Add(3 * time.Second),
	})
	out = manager.Process(serverRST)
	if len(out) != 1 {
		t.Fatalf("server RST output = %d frames, want 1", len(out))
	}
	_, serverRSTOut := parseRewriterTestPacket(t, out[0], layers.LinkTypeEthernet)
	if !serverRSTOut.RST || serverRSTOut.FIN || !serverRSTOut.ACK {
		t.Fatalf("server RST flags incorrect: %+v", serverRSTOut)
	}
	if serverRSTOut.Seq != baseS+emittedS+1 {
		t.Fatalf("server RST seq = %d, want %d", serverRSTOut.Seq, baseS+emittedS+1)
	}
	key := makeManagerFlowKey(mustManagerTemplateForFlow(t, flow))
	if state := manager.flows[key].state; state != managerFlowClosed {
		t.Fatalf("flow state after RST = %v, want closed", state)
	}

	// 关闭后的数据帧必须全部丢弃。
	after := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: true, seq: baseC + emittedC + 1, ack: baseS + emittedS + 2,
		flags: rewriterTCPFlagACK | rewriterTCPFlagPSH, payload: []byte("after-close"),
	})
	if out := manager.Process(after); len(out) != 0 {
		t.Fatalf("closed flow returned %d frames, want 0", len(out))
	}
}

// TestManagerNoteRecordFailureClassifiesAuthFailures 验证认证失败按错误类型计数，
// 不依赖错误文案，且长度/分帧错误不会被误计为认证失败。
func TestManagerNoteRecordFailureClassifiesAuthFailures(t *testing.T) {
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 9, 0, 0, time.UTC)}
	manager := newManagerForTest(t, writeManagerTestKeylog(t, nil), clock, nil)

	authErr := errors.Wrapf(errAuthFailed, "自定义认证失败文案")
	if !errors.Is(authErr, errBroken) {
		t.Fatal("auth failure must remain errBroken")
	}
	manager.noteRecordFailure(authErr)
	manager.noteRecordFailure(errors.Wrapf(errBroken, "short TLS1.2 CBC MAC payload"))
	manager.noteRecordFailure(errors.Wrapf(errBroken, "TLS1.2 GCM authentication failed"))

	stats := manager.Stats()
	if stats.RecordsFailed != 3 {
		t.Fatalf("records failed = %d, want 3", stats.RecordsFailed)
	}
	if stats.AuthFailures != 1 {
		t.Fatalf("auth failures = %d, want 1", stats.AuthFailures)
	}
}

// assertManagerDataSequence 验证所有明文数据包的 seq 从 ISN+1 起按 payload 长度连续。
func assertManagerDataSequence(t *testing.T, direction managerDirectionPayload, isn uint32) {
	t.Helper()
	expected := isn + 1
	dataFrames := 0
	for i, length := range direction.lengths {
		if length == 0 {
			continue
		}
		if direction.seqs[i] != expected {
			t.Fatalf("data frame %d seq = %d, want %d (previous plaintext %d bytes)",
				i, direction.seqs[i], expected, expected-(isn+1))
		}
		expected += uint32(length)
		dataFrames++
	}
	if dataFrames == 0 {
		t.Fatal("direction has no plaintext data frames")
	}
}

func TestManagerDelayedKeyReloadReplaysCachedRecords(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{
		version: tls.VersionTLS12, tls12Suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	})
	path := writeManagerTestKeylog(t, nil)
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 3, 0, 0, time.UTC)}
	manager := newManagerForTest(t, path, clock, nil)
	flow := managerTestFlow{cisn: 4000, sisn: 8000, base: clock.Now()}

	// 不提供 SYN/SYN-ACK，验证激活时一次补齐三步握手。
	var out []*wire.RawPacket
	out = managerFeedRealSession(t, manager, result, flow, true)
	// 首条无载荷 ACK 在 unknown 阶段按规则立即放行；进入 TLS 候选后的帧必须全部缓存。
	if len(out) != 1 || len(gopacket.NewPacket(out[0].Data, layers.LinkTypeEthernet, gopacket.Default).
		Layer(layers.LayerTypeTCP).(*layers.TCP).Payload) != 0 {
		t.Fatalf("before key reload only the initial unknown pure ACK may pass through, got %d frames", len(out))
	}

	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open keylog append: %v", err)
	}
	if _, err := file.Write(result.keyLog); err != nil {
		_ = file.Close()
		t.Fatalf("append real keylog: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close keylog: %v", err)
	}

	out = manager.ReloadKeys()
	if len(out) < 3 {
		t.Fatalf("ReloadKeys returned %d frames, want handshake and plaintext", len(out))
	}
	payloads := collectManagerTCPPayloads(t, out, 49152)
	if got, want := payloads[0].payload.String(), joinStrings(result.requests); got != want {
		t.Fatalf("delayed c2s plaintext mismatch: got %d want %d", len(got), len(want))
	}
	if got, want := payloads[1].payload.String(), joinStrings(result.responses); got != want {
		t.Fatalf("delayed s2c plaintext mismatch: got %d want %d", len(got), len(want))
	}
}

func TestManagerFlowEvictionDropsAwaitingAndIdle(t *testing.T) {
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 4, 0, 0, time.UTC)}
	path := writeManagerTestKeylog(t, nil)
	manager := newManagerForTest(t, path, clock, func(cfg *ManagerConfig) {
		cfg.MaxFlows = 1
		cfg.IdleTimeout = 5 * time.Second
	})

	first := managerTestFlow{cisn: 100, sisn: 500, base: clock.Now(), clientPort: 49152}
	clientHello := newManagerTestPacket(t, first, managerTestFrameSpec{
		client: true, seq: 101, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH,
		payload: managerTestTLSRecord([]byte{1, 0, 0, 40, 3, 3}),
	})
	if out := manager.Process(clientHello); len(out) != 0 {
		t.Fatalf("first flow did not await key: %d", len(out))
	}

	second := managerTestFlow{cisn: 900, sisn: 1300, base: clock.Now(), clientPort: 49153}
	secondPacket := newManagerTestPacket(t, second, managerTestFrameSpec{
		client: true, seq: 901, flags: rewriterTCPFlagACK,
	})
	out := manager.Process(secondPacket)
	if len(out) != 1 || out[0] != secondPacket {
		t.Fatalf("LRU eviction output = %d frames, want only current ACK", len(out))
	}
	if manager.Stats().FlowsEvicted != 1 {
		t.Fatalf("evicted = %d, want 1", manager.Stats().FlowsEvicted)
	}
	if manager.Stats().FlowsDropped != 1 {
		t.Fatalf("dropped = %d, want 1 for evicted awaiting flow", manager.Stats().FlowsDropped)
	}

	clock.Advance(6 * time.Second)
	third := managerTestFlow{cisn: 1700, sisn: 2100, base: clock.Now(), clientPort: 49154}
	thirdPacket := newManagerTestPacket(t, third, managerTestFrameSpec{
		client: true, seq: 1701, flags: rewriterTCPFlagACK,
	})
	out = manager.Process(thirdPacket)
	if len(out) != 1 || out[0] != thirdPacket {
		// 第二条流在空闲扫描中已被移除，其等待缓存按策略丢弃，不产生上传帧。
		t.Fatalf("idle eviction output = %d frames, want current third-flow ACK", len(out))
	}
	if manager.Stats().FlowsEvicted < 2 {
		t.Fatalf("evicted = %d, want at least 2", manager.Stats().FlowsEvicted)
	}
}

func TestManagerTruncatedFrameDoesNotPanic(t *testing.T) {
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 5, 0, 0, time.UTC)}
	path := writeManagerTestKeylog(t, nil)
	manager := newManagerForTest(t, path, clock, nil)
	flow := managerTestFlow{cisn: 1, sisn: 2, base: clock.Now()}
	pkt := newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: 100, flags: rewriterTCPFlagACK})
	pkt.CaptureInfo.Length = pkt.CaptureInfo.CaptureLength + 100
	out := manager.Process(pkt)
	if len(out) != 1 || out[0] != pkt {
		t.Fatalf("truncated unknown frame should pass through, got %d", len(out))
	}

	// 截断包已露出 TLS 记录头时属于无法解密的密文流，必须直接丢弃而不是上传。
	tlsFlow := managerTestFlow{cisn: 3000, sisn: 7000, base: clock.Now(), clientPort: 49200}
	tlsPkt := newManagerTestPacket(t, tlsFlow, managerTestFrameSpec{
		client: true, seq: 3001, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH,
		payload: managerTestTLSRecord([]byte{1, 0, 0, 40, 3, 3}),
	})
	tlsPkt.CaptureInfo.Length = tlsPkt.CaptureInfo.CaptureLength + 100
	if out := manager.Process(tlsPkt); len(out) != 0 {
		t.Fatalf("truncated TLS frame uploaded %d ciphertext frames, want none", len(out))
	}
	if got := manager.Stats().FlowsDropped; got != 1 {
		t.Fatalf("dropped = %d, want 1 for truncated TLS flow", got)
	}

	linkManager := newManagerForTest(t, path, clock, func(cfg *ManagerConfig) {
		cfg.LinkType = layers.LinkTypePPP
	})
	out = linkManager.Process(pkt)
	if len(out) != 1 || out[0] != pkt {
		t.Fatalf("unsupported link should pass through")
	}
	out = linkManager.Process(pkt)
	if len(out) != 1 || out[0] != pkt {
		t.Fatalf("unsupported link should keep passing through")
	}
}

func TestManagerPendingLimitDropsAndBrokenDropsLaterFrames(t *testing.T) {
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 6, 0, 0, time.UTC)}
	path := writeManagerTestKeylog(t, nil)
	manager := newManagerForTest(t, path, clock, func(cfg *ManagerConfig) {
		cfg.MaxPendingBytes = 16
	})
	flow := managerTestFlow{cisn: 100, sisn: 500, base: clock.Now()}
	hello := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: true, seq: 101, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH,
		payload: managerTestTLSRecord([]byte{1, 0, 0, 40, 3, 3}),
	})
	out := manager.Process(hello)
	if len(out) != 0 {
		t.Fatalf("pending limit should drop ciphertext, got %d frames", len(out))
	}
	if got := manager.Stats().FlowsDropped; got != 1 {
		t.Fatalf("dropped = %d, want 1", got)
	}
	if got := manager.Stats().FlowsPassthrough; got != 0 {
		t.Fatalf("passthrough = %d, want 0", got)
	}

	// 使用真实会话激活后篡改一条加密记录，验证 broken 后原始包与后续包均被丢弃。
	result := runRealTLSSession(t, tlsSessionOptions{
		version: tls.VersionTLS12, tls12Suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	})
	realPath := writeManagerSessionKeylog(t, result)
	realManager := newManagerForTest(t, realPath, clock, nil)
	realFlow := managerTestFlow{cisn: 2000, sisn: 6000, base: clock.Now()}
	managerFeedRealSession(t, realManager, result, realFlow, true)
	seq := realFlow.cisn + 1 + uint32(len(result.clientStream))
	badPayload := []byte{0x17, 0x03, 0x03, 0x00, 0x20}
	badPayload = append(badPayload, make([]byte, 32)...)
	bad := newManagerTestPacket(t, realFlow, managerTestFrameSpec{
		client: true, seq: seq, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH, payload: badPayload,
	})
	realManager.Process(bad)
	if realManager.flows[makeManagerFlowKey(mustManagerTemplateForFlow(t, realFlow))].state != managerFlowBroken {
		t.Fatal("authentication failure did not mark flow broken")
	}
	if got := realManager.Stats().AuthFailures; got != 1 {
		t.Fatalf("auth failures = %d, want 1", got)
	}
	after := newManagerTestPacket(t, realFlow, managerTestFrameSpec{
		client: true, seq: seq + uint32(len(badPayload)), flags: rewriterTCPFlagACK | rewriterTCPFlagPSH,
		payload: []byte("must-not-pass"),
	})
	if out := realManager.Process(after); len(out) != 0 {
		t.Fatalf("broken flow returned %d later frames", len(out))
	}
}

// mustManagerTemplateForFlow 构造与测试流一致的模板以查找归一化 flowKey。
func mustManagerTemplateForFlow(t *testing.T, flow managerTestFlow) *frameTemplate {
	t.Helper()
	pkt := newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: flow.cisn, flags: rewriterTCPFlagACK})
	tmpl, err := parseFrameTemplate(pkt.Data, layers.LinkTypeEthernet)
	if err != nil {
		t.Fatalf("parse flow key template: %v", err)
	}
	return tmpl
}

func TestManagerPeriodicKeyReload(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{
		version: tls.VersionTLS12, tls12Suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	})
	path := writeManagerTestKeylog(t, nil)
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 7, 0, 0, time.UTC)}
	manager := newManagerForTest(t, path, clock, nil)
	flow := managerTestFlow{cisn: 3000, sisn: 7000, base: clock.Now()}
	firstRecord := managerRecordSegments(t, result.clientStream)[0]
	hello := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: true, seq: flow.cisn + 1, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH, payload: firstRecord,
	})
	if out := manager.Process(hello); len(out) != 0 {
		t.Fatalf("initial ClientHello output = %d", len(out))
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(result.keyLog); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()
	clock.Advance(2 * time.Second)

	// 第二方向 Hello 尚未到达，周期检查本身不应产生输出；补齐 ServerHello 后激活。
	serverFirst := managerRecordSegments(t, result.serverStream)[0]
	serverHello := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: false, seq: flow.sisn + 1, flags: rewriterTCPFlagACK | rewriterTCPFlagPSH, payload: serverFirst,
	})
	out := manager.Process(serverHello)
	if len(out) < 3 {
		t.Fatalf("periodic reload did not retain keys for activation: %d frames", len(out))
	}
}

func TestManagerStatsSnapshotString(t *testing.T) {
	snapshot := StatsSnapshot{
		FlowsSeen: 1, FlowsAwaitingKey: 2, FlowsDecrypting: 3, FlowsPassthrough: 4,
		FlowsBroken: 5, FlowsDropped: 6, FlowsEvicted: 7, RecordsDecrypted: 8, RecordsFailed: 9,
		PlaintextBytes: 10, AuthFailures: 11, DroppedBytes: 12,
	}
	text := snapshot.String()
	want := "flows=1 awaiting=2 decrypting=3 pass=4 broken=5 dropped=6 evicted=7 records=8 plaintext=10B failed=9 auth=11 droppedBytes=12B"
	if text != want {
		t.Fatalf("stats string mismatch:\n got: %s\nwant: %s", text, want)
	}
}
