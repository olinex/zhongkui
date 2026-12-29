// 本文件提供明文 HTTP/2（h2c）的端到端夹具与用例：用 mock TCP 包喂入
// 前言、SETTINGS、HEADERS、DATA 与 END_STREAM，经完整的三次握手、乱序重组与
// 连接级探测器会话，断言最终产出 network.Http2Transport；同时覆盖
// 「TLS 记录头流量被丢弃且不产出任何 http/h2 行」的端到端行为。
package tcp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/gopacket/gopacket/layers"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/zap"
	"golang.org/x/net/http2/hpack"
	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

const (
	// h2E2EPreface 是 h2c 连接前言（RFC 9113 §3.4）。
	h2E2EPreface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
	// h2E2EFrameData 是 DATA 帧类型。
	h2E2EFrameData uint8 = 0x0
	// h2E2EFrameHeaders 是 HEADERS 帧类型。
	h2E2EFrameHeaders uint8 = 0x1
	// h2E2EFrameSettings 是 SETTINGS 帧类型。
	h2E2EFrameSettings uint8 = 0x4
	// h2E2EFlagEndStream 是 DATA/HEADERS 的 END_STREAM 标志。
	h2E2EFlagEndStream uint8 = 0x1
	// h2E2EFlagEndHeaders 是 HEADERS 的 END_HEADERS 标志。
	h2E2EFlagEndHeaders uint8 = 0x4
)

// h2E2EFixture 是一条已完成三次握手的测试连接，按需把应用层载荷切成多个 TCP 段送入重组器。
type h2E2EFixture struct {
	// rsm 被测试的 TCP 重组器
	rsm *Reassembler[*mockTCPPacket]
	// meta 组包阶段的基础元数据
	meta *n.BaseMeta
	// dstChan 与重组器共用的目标管道：帧记录与业务对象都由它输出
	dstChan chan any
	// clientSeq 客户端方向下一个数据包的序列号
	clientSeq uint32
	// serverSeq 服务端方向下一个数据包的序列号
	serverSeq uint32
	// ctx 流生命周期上下文
	ctx context.Context
	// cancel 取消流上下文
	cancel context.CancelFunc
}

// newH2E2EFixture 构造一条完成三次握手的测试连接，双方 ISN 分别为 1000 与 5000。
// 客户端地址取 10.1.1.1:40000，服务端地址取 10.2.2.2:8080，便于断言 TCP 流标识。
func newH2E2EFixture(t *testing.T) *h2E2EFixture {
	t.Helper()
	return newH2E2EFixtureWithTimeout(t, time.Second*5)
}

// newH2E2EFixtureWithTimeout 同 newH2E2EFixture，但显式指定单流无活动超时：
// 该超时既是两侧环形缓冲区的读写超时，也作为 StreamMeta.IdleTimeout 控制 h2 空闲冲刷。
func newH2E2EFixtureWithTimeout(t *testing.T, timeout time.Duration) *h2E2EFixture {
	t.Helper()

	clientAddr := net.ParseIP("10.1.1.1")
	serverAddr := net.ParseIP("10.2.2.2")
	meta := &n.BaseMeta{
		Tenant:  "h2-e2e",
		Capture: "capture-h2",
		Version: "1.0",
	}
	meta.SessionID[0] = 0x41

	ctx, cancel := context.WithCancel(context.Background())
	logger := &logging.Logger{SugaredLogger: zap.NewNop().Sugar()}
	dstChan := make(chan any, 128)

	syn := newMockTCPPacketWithOptions(
		withSynFlag(true),
		withSrcAddr(clientAddr), withDstAddr(serverAddr),
		withSrcPort(layers.TCPPort(40000)), withDstPort(layers.TCPPort(8080)),
		withSeqNum(1000),
		withPayload(nil),
	)
	syn.meta = meta
	syn.streamID = "h2-e2e-stream"

	rsm, err := newReassembler(ctx, logger, syn, 16, timeout, dstChan)
	So(err, ShouldBeNil)

	fixture := &h2E2EFixture{
		rsm:       rsm,
		meta:      meta,
		dstChan:   dstChan,
		clientSeq: 1001,
		serverSeq: 5001,
		ctx:       ctx,
		cancel:    cancel,
	}

	synAck := newMockTCPPacketWithOptions(
		withSynAckFlag(true), withAckFlag(true),
		withSrcAddr(serverAddr), withDstAddr(clientAddr),
		withSrcPort(layers.TCPPort(8080)), withDstPort(layers.TCPPort(40000)),
		withSeqNum(5000),
		withPayload(nil),
	)
	synAck.ackNum = 1001
	synAck.meta = meta
	synAck.streamID = "h2-e2e-stream"
	So(fixture.rsm.addPacket(ctx, synAck), ShouldBeNil)

	ack := newMockTCPPacketWithOptions(
		withAckFlag(true),
		withSrcAddr(clientAddr), withDstAddr(serverAddr),
		withSrcPort(layers.TCPPort(40000)), withDstPort(layers.TCPPort(8080)),
		withSeqNum(1001),
		withPayload(nil),
	)
	ack.ackNum = 5001
	ack.meta = meta
	ack.streamID = "h2-e2e-stream"
	So(fixture.rsm.addPacket(ctx, ack), ShouldBeNil)

	return fixture
}

// sendClient 把一段客户端方向的载荷作为单个 TCP 段送入重组器。
func (f *h2E2EFixture) sendClient(t *testing.T, payload []byte) {
	t.Helper()
	f.sendClientAt(t, payload, time.Now())
}

// sendClientAt 同 sendClient，但显式指定该 TCP 段的捕获时间，
// 供空闲超时用例在不真实等待的情况下推进连接时钟。
func (f *h2E2EFixture) sendClientAt(t *testing.T, payload []byte, at time.Time) {
	t.Helper()
	packet := newMockTCPPacketWithOptions(
		withAckFlag(true),
		withSrcAddr(f.rsm.ClientAddr), withDstAddr(f.rsm.ServerAddr),
		withSrcPort(f.rsm.ClientPort), withDstPort(f.rsm.ServerPort),
		withSeqNum(f.clientSeq),
		withPayload(payload),
	)
	packet.ackNum = f.serverSeq
	packet.meta = f.meta
	packet.streamID = "h2-e2e-stream"
	packet.frameInfo.Timestamp = at
	So(f.rsm.addPacket(f.ctx, packet), ShouldBeNil)
	f.clientSeq += uint32(len(payload))
}

// sendServer 把一段服务端方向的载荷作为单个 TCP 段送入重组器。
func (f *h2E2EFixture) sendServer(t *testing.T, payload []byte) {
	t.Helper()
	f.sendServerAt(t, payload, time.Now())
}

// sendServerAt 同 sendServer，但显式指定该 TCP 段的捕获时间。
func (f *h2E2EFixture) sendServerAt(t *testing.T, payload []byte, at time.Time) {
	t.Helper()
	packet := newMockTCPPacketWithOptions(
		withAckFlag(true),
		withSrcAddr(f.rsm.ServerAddr), withDstAddr(f.rsm.ClientAddr),
		withSrcPort(f.rsm.ServerPort), withDstPort(f.rsm.ClientPort),
		withSeqNum(f.serverSeq),
		withPayload(payload),
	)
	packet.ackNum = f.clientSeq
	packet.meta = f.meta
	packet.streamID = "h2-e2e-stream"
	packet.frameInfo.Timestamp = at
	So(f.rsm.addPacket(f.ctx, packet), ShouldBeNil)
	f.serverSeq += uint32(len(payload))
}

// sendFin 以客户端的 FIN 与服务端的 FIN+ACK 结束连接（四次挥手的首个方向），
// 语义等价于链路中观测到连接关闭。
func (f *h2E2EFixture) sendFin(t *testing.T) {
	t.Helper()
	clientFin := newMockTCPPacketWithOptions(
		withAckFlag(true), withFinFlag(true),
		withSrcAddr(f.rsm.ClientAddr), withDstAddr(f.rsm.ServerAddr),
		withSrcPort(f.rsm.ClientPort), withDstPort(f.rsm.ServerPort),
		withSeqNum(f.clientSeq),
		withPayload(nil),
	)
	clientFin.ackNum = f.serverSeq
	clientFin.meta = f.meta
	clientFin.streamID = "h2-e2e-stream"
	So(f.rsm.addPacket(f.ctx, clientFin), ShouldBeNil)
	f.clientSeq++

	serverFin := newMockTCPPacketWithOptions(
		withAckFlag(true), withFinFlag(true),
		withSrcAddr(f.rsm.ServerAddr), withDstAddr(f.rsm.ClientAddr),
		withSrcPort(f.rsm.ServerPort), withDstPort(f.rsm.ClientPort),
		withSeqNum(f.serverSeq),
		withPayload(nil),
	)
	serverFin.ackNum = f.clientSeq
	serverFin.meta = f.meta
	serverFin.streamID = "h2-e2e-stream"
	So(f.rsm.addPacket(f.ctx, serverFin), ShouldBeNil)
	f.serverSeq++
}

// h2E2EEncodeFrame 构造一个完整帧（9 字节帧头 + 载荷）。
func h2E2EEncodeFrame(typ, flags uint8, streamID uint32, payload []byte) []byte {
	frame := make([]byte, 9+len(payload))
	frame[0] = byte(len(payload) >> 16)
	frame[1] = byte(len(payload) >> 8)
	frame[2] = byte(len(payload))
	frame[3] = typ
	frame[4] = flags
	binary.BigEndian.PutUint32(frame[5:], streamID&0x7fffffff)
	copy(frame[9:], payload)
	return frame
}

// h2E2EEncodeSettings 把「参数标识 + 取值」对编码为 SETTINGS 帧载荷。
func h2E2EEncodeSettings(pairs ...[2]uint32) []byte {
	payload := make([]byte, 0, len(pairs)*6)
	for _, pair := range pairs {
		payload = append(payload, byte(pair[0]>>8), byte(pair[0]))
		var value [4]byte
		binary.BigEndian.PutUint32(value[:], pair[1])
		payload = append(payload, value[:]...)
	}
	return payload
}

// h2E2EEncoder 包装 HPACK 编码器，单方向多次编码共用同一动态表。
type h2E2EEncoder struct {
	// buf 编码输出缓冲
	buf bytes.Buffer
	// encoder HPACK 编码器
	encoder *hpack.Encoder
}

// newH2E2EEncoder 创建头块编码器。
func newH2E2EEncoder() *h2E2EEncoder {
	encoder := &h2E2EEncoder{}
	encoder.encoder = hpack.NewEncoder(&encoder.buf)
	return encoder
}

// encode 把键值对编码为一个头块。
func (e *h2E2EEncoder) encode(t *testing.T, pairs ...[2]string) []byte {
	t.Helper()
	e.buf.Reset()
	for _, pair := range pairs {
		if err := e.encoder.WriteField(hpack.HeaderField{Name: pair[0], Value: pair[1]}); err != nil {
			t.Fatalf("hpack 编码失败: %v", err)
		}
	}
	return append([]byte(nil), e.buf.Bytes()...)
}

// h2E2EDecodeHeaders 把加密头字段的明文 JSON 解析为「名称 → 取值数组」映射。
func h2E2EDecodeHeaders(t *testing.T, encrypted interface{ Value() []byte }) map[string][]string {
	t.Helper()
	plain := encrypted.Value()
	if len(plain) == 0 {
		return nil
	}
	var headers map[string][]string
	if err := json.Unmarshal(plain, &headers); err != nil {
		t.Fatalf("头 JSON 解析失败: %v, 明文=%q", err, plain)
	}
	return headers
}

// h2E2EHeaderValue 返回映射中首个同名头的取值，不存在时返回空串。
func h2E2EHeaderValue(headers map[string][]string, name string) string {
	values := headers[name]
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

// startParse 启动解析协程并返回其结束信号通道。
func (f *h2E2EFixture) startParse() (signalChan chan any, done chan error) {
	signalChan = make(chan any, 4)
	done = make(chan error, 1)
	go func() {
		done <- f.rsm.parse(f.ctx, f.meta, signalChan, f.dstChan)
	}()
	// 等待解析协程进入 select 循环
	time.Sleep(20 * time.Millisecond)
	return signalChan, done
}

// collectH2Transport 从目标管道读取首个 Http2Transport，超时或读到其他类型时继续等待。
func collectH2Transport(t *testing.T, dstChan <-chan any) *n.Http2Transport {
	t.Helper()
	for {
		select {
		case item, ok := <-dstChan:
			if !ok {
				t.Fatal("目标管道已关闭，未产出 Http2Transport")
			}
			if transport, isH2 := item.(*n.Http2Transport); isH2 {
				return transport
			}
		case <-time.After(2 * time.Second):
			t.Fatal("等待 Http2Transport 超时")
		}
	}
}

// collectH2Transports 从目标管道读取指定数量的 Http2Transport，并校验解析协程正常结束。
// 返回顺序即投递顺序，调用方按 StreamID 归集后断言，避免依赖收口顺序。
func collectH2Transports(t *testing.T, dstChan <-chan any, count int) []*n.Http2Transport {
	t.Helper()
	transports := make([]*n.Http2Transport, 0, count)
	for len(transports) < count {
		select {
		case item, ok := <-dstChan:
			if !ok {
				t.Fatalf("目标管道已关闭，仅产出 %d/%d 条 Http2Transport", len(transports), count)
			}
			if transport, isH2 := item.(*n.Http2Transport); isH2 {
				transports = append(transports, transport)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("等待 Http2Transport 超时，仅产出 %d/%d 条", len(transports), count)
		}
	}
	return transports
}

// TestReassemblerParse_H2PlaintextEndToEnd 验证一条明文 h2 连接经完整重组后产出一行
// Http2Transport：method/path/authority/状态码/TCP 流标识与有序头均正确。
// 客户端与服务端载荷各切成两段送入，覆盖「帧跨 TCP 段续接」。
func TestReassemblerParse_H2PlaintextEndToEnd(t *testing.T) {
	InitMetrics()

	Convey("明文 h2 连接端到端产出 Http2Transport", t, func() {
		fixture := newH2E2EFixture(t)
		defer fixture.cancel()
		defer fixture.rsm.Close()

		clientEncoder := newH2E2EEncoder()
		serverEncoder := newH2E2EEncoder()

		// 客户端：前言 + SETTINGS + HEADERS + DATA(END_STREAM)
		clientPayload := bytes.Join([][]byte{
			[]byte(h2E2EPreface),
			h2E2EEncodeFrame(h2E2EFrameSettings, 0, 0, h2E2EEncodeSettings(
				[2]uint32{0x2, 0},     // ENABLE_PUSH=0
				[2]uint32{0x5, 16384}, // MAX_FRAME_SIZE=16384
			)),
			h2E2EEncodeFrame(h2E2EFrameHeaders, h2E2EFlagEndHeaders, 1, clientEncoder.encode(t,
				[2]string{":method", "POST"},
				[2]string{":scheme", "http"},
				[2]string{":authority", "h2.example.com"},
				[2]string{":path", "/api/v1/items?page=2"},
				[2]string{"content-type", "application/json"},
				[2]string{"x-request-id", "req-0001"},
			)),
			h2E2EEncodeFrame(h2E2EFrameData, h2E2EFlagEndStream, 1, []byte(`{"name":"alpha"}`)),
		}, nil)
		// 服务端：SETTINGS + HEADERS + DATA(END_STREAM)
		serverPayload := bytes.Join([][]byte{
			h2E2EEncodeFrame(h2E2EFrameSettings, 0, 0, h2E2EEncodeSettings(
				[2]uint32{0x3, 128}, // MAX_CONCURRENT_STREAMS=128
			)),
			h2E2EEncodeFrame(h2E2EFrameHeaders, h2E2EFlagEndHeaders, 1, serverEncoder.encode(t,
				[2]string{":status", "201"},
				[2]string{"content-type", "application/json"},
			)),
			h2E2EEncodeFrame(h2E2EFrameData, h2E2EFlagEndStream, 1, []byte(`{"id":1}`)),
		}, nil)

		// 各自切成两段，切点落在帧中间，验证帧头/载荷跨段续接
		clientSplit := len(clientPayload) / 2
		fixture.sendClient(t, clientPayload[:clientSplit])
		fixture.sendClient(t, clientPayload[clientSplit:])
		serverSplit := len(serverPayload) / 2
		fixture.sendServer(t, serverPayload[:serverSplit])
		fixture.sendServer(t, serverPayload[serverSplit:])

		signalChan, done := fixture.startParse()
		signalChan <- nil

		transport := collectH2Transport(t, fixture.dstChan)
		Convey("请求与响应核心字段", func() {
			So(string(transport.Method), ShouldEqual, "POST")
			So(transport.Scheme, ShouldEqual, "http")
			So(transport.Authority, ShouldEqual, "h2.example.com")
			So(transport.Path, ShouldEqual, "/api/v1/items")
			So(transport.RspStatusCode, ShouldEqual, 201)
			So(transport.StreamID, ShouldEqual, 1)
		})

		Convey("TCP 流标识与五元组一致", func() {
			So(transport.TCPStreamID, ShouldNotBeEmpty)
			So(transport.TCPStreamID, ShouldEqual, n.TCPStreamID(
				fixture.rsm.ClientAddr, fixture.rsm.ServerAddr,
				fixture.rsm.ClientPort, fixture.rsm.ServerPort,
			))
			So(transport.Tenant, ShouldEqual, "h2-e2e")
		})

		Convey("有序头非空且保留取值", func() {
			reqHeaders := h2E2EDecodeHeaders(t, transport.ReqHeaders)
			So(reqHeaders, ShouldNotBeEmpty)
			So(h2E2EHeaderValue(reqHeaders, "x-request-id"), ShouldEqual, "req-0001")
			So(h2E2EHeaderValue(reqHeaders, "content-type"), ShouldEqual, "application/json")
			rspHeaders := h2E2EDecodeHeaders(t, transport.RspHeaders)
			So(rspHeaders, ShouldNotBeEmpty)
			So(h2E2EHeaderValue(rspHeaders, "content-type"), ShouldEqual, "application/json")
		})

		Convey("正文长度真实，未截断，无 S3 客户端时标记跳过", func() {
			So(transport.ReqBodyLength, ShouldEqual, int64(len(`{"name":"alpha"}`)))
			So(transport.RspBodyLength, ShouldEqual, int64(len(`{"id":1}`)))
			So(transport.ReqBodyTruncated, ShouldBeFalse)
			So(transport.RspBodyTruncated, ShouldBeFalse)
			So(transport.ReqBodySkipped, ShouldBeTrue)
			So(transport.RspBodySkipped, ShouldBeTrue)
		})

		fixture.cancel()
		<-done
	})
}

// TestReassemblerParse_TLSStreamEndToEnd 验证 TLS 记录头流量在端到端链路上被丢弃：
// 不产出任何 http/h2 行，parse 以正常结束返回。
func TestReassemblerParse_TLSStreamEndToEnd(t *testing.T) {
	InitMetrics()

	Convey("TLS 记录头流量端到端被丢弃", t, func() {
		fixture := newH2E2EFixture(t)
		defer fixture.cancel()
		defer fixture.rsm.Close()

		// 客户端 ClientHello 记录头与服务端 ServerHello 记录头，双向命中加密检测器
		fixture.sendClient(t, []byte{0x16, 0x03, 0x01, 0x00, 0x2f, 0x01, 0x00, 0x00, 0x2b, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
		fixture.sendServer(t, []byte{0x16, 0x03, 0x03, 0x00, 0x35, 0x02, 0x00, 0x00, 0x31, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})

		signalChan, done := fixture.startParse()
		signalChan <- nil

		// 丢弃是终态：提前结束该流且不返回错误
		select {
		case parseErr := <-done:
			So(parseErr, ShouldBeNil)
		case <-time.After(time.Second):
			t.Fatal("TLS 流未按丢弃策略提前结束")
		}

		// 除握手与数据包产生的 NetworkStack 帧记录外，不得有任何 http/h2 业务行
		close(fixture.dstChan)
		for item := range fixture.dstChan {
			switch item.(type) {
			case *n.NetworkStack:
			case *n.HttpTransport, *n.Http2Transport:
				t.Fatalf("TLS 流不应产出业务行，实际产出 %T", item)
			}
		}
	})
}

// TestReassemblerParse_H2RequestOnlyFlushOnEOF 验证「只收到请求侧、响应永不结束」的 h2 流
// 在连接结束（FIN + 信号通道关闭）时按无响应产出一行：请求字段照常落库，
// 响应状态码为 0、响应侧未 END_STREAM、时序无效，而不是被永久丢弃。
func TestReassemblerParse_H2RequestOnlyFlushOnEOF(t *testing.T) {
	InitMetrics()

	Convey("只收到请求侧的 h2 流在连接结束时按无响应产出", t, func() {
		fixture := newH2E2EFixture(t)
		defer fixture.cancel()
		defer fixture.rsm.Close()

		clientEncoder := newH2E2EEncoder()
		clientPayload := bytes.Join([][]byte{
			[]byte(h2E2EPreface),
			h2E2EEncodeFrame(h2E2EFrameHeaders, h2E2EFlagEndHeaders|h2E2EFlagEndStream, 1, clientEncoder.encode(t,
				[2]string{":method", "GET"},
				[2]string{":scheme", "http"},
				[2]string{":authority", "h2.example.com"},
				[2]string{":path", "/never/answered"},
				[2]string{"x-request-id", "req-eof"},
			)),
		}, nil)

		signalChan, done := fixture.startParse()
		fixture.sendClient(t, clientPayload)
		signalChan <- nil
		// 第一次提取完成时该流仍无响应，不应产出任何业务行
		time.Sleep(50 * time.Millisecond)

		// 连接结束：FIN 到达，随后信号通道被关闭（等价于重组器节点的正常收尾）
		fixture.sendFin(t)
		close(signalChan)

		transport := collectH2Transport(t, fixture.dstChan)
		Convey("请求侧字段照常落库", func() {
			So(transport.StreamID, ShouldEqual, 1)
			So(string(transport.Method), ShouldEqual, "GET")
			So(transport.Scheme, ShouldEqual, "http")
			So(transport.Authority, ShouldEqual, "h2.example.com")
			So(transport.Path, ShouldEqual, "/never/answered")
			So(transport.ReqEndStream, ShouldBeTrue)
			reqHeaders := h2E2EDecodeHeaders(t, transport.ReqHeaders)
			So(h2E2EHeaderValue(reqHeaders, "x-request-id"), ShouldEqual, "req-eof")
		})

		Convey("响应侧按无响应表达", func() {
			So(transport.RspStatusCode, ShouldEqual, 0)
			So(transport.RspEndStream, ShouldBeFalse)
			So(transport.TimingValid, ShouldBeFalse)
			So(transport.RspBodyLength, ShouldEqual, 0)
		})

		select {
		case parseErr := <-done:
			So(parseErr, ShouldBeNil)
		case <-time.After(2 * time.Second):
			t.Fatal("连接结束后解析协程未退出")
		}
	})
}

// TestReassemblerParse_H2IdleFlushWithoutResponse 验证连接保持活动时，
// 单流空闲超过 IdleTimeout 且始终无响应即按无响应产出；同期活跃的流不受影响。
func TestReassemblerParse_H2IdleFlushWithoutResponse(t *testing.T) {
	InitMetrics()

	Convey("空闲超时的无响应流按无响应产出", t, func() {
		idleTimeout := 500 * time.Millisecond
		fixture := newH2E2EFixtureWithTimeout(t, idleTimeout)
		defer fixture.cancel()
		defer fixture.rsm.Close()

		base := time.Now()
		clientEncoder := newH2E2EEncoder()
		serverEncoder := newH2E2EEncoder()

		// 流 1：只发请求头（END_STREAM），服务端始终不回应
		fixture.sendClientAt(t, bytes.Join([][]byte{
			[]byte(h2E2EPreface),
			h2E2EEncodeFrame(h2E2EFrameHeaders, h2E2EFlagEndHeaders|h2E2EFlagEndStream, 1, clientEncoder.encode(t,
				[2]string{":method", "POST"},
				[2]string{":authority", "h2.example.com"},
				[2]string{":path", "/idle/timeout"},
			)),
		}, nil), base)

		signalChan, done := fixture.startParse()
		signalChan <- nil
		time.Sleep(50 * time.Millisecond)

		// 流 3：捕获时间推进超过空闲超时，且被正常响应
		later := base.Add(4 * idleTimeout)
		fixture.sendClientAt(t, h2E2EEncodeFrame(h2E2EFrameHeaders, h2E2EFlagEndHeaders|h2E2EFlagEndStream, 3,
			clientEncoder.encode(t,
				[2]string{":method", "GET"},
				[2]string{":path", "/fresh"},
			)), later)
		fixture.sendServerAt(t, h2E2EEncodeFrame(h2E2EFrameHeaders, h2E2EFlagEndHeaders|h2E2EFlagEndStream, 3,
			serverEncoder.encode(t, [2]string{":status", "204"})), later)

		signalChan <- nil
		byID := make(map[uint32]*n.Http2Transport, 2)
		for _, transport := range collectH2Transports(t, fixture.dstChan, 2) {
			byID[transport.StreamID] = transport
		}

		Convey("空闲超时的流按无响应产出", func() {
			idle := byID[1]
			So(idle, ShouldNotBeNil)
			So(string(idle.Method), ShouldEqual, "POST")
			So(idle.Path, ShouldEqual, "/idle/timeout")
			So(idle.RspStatusCode, ShouldEqual, 0)
			So(idle.RspEndStream, ShouldBeFalse)
			So(idle.TimingValid, ShouldBeFalse)
		})

		Convey("未超时的流不受影响", func() {
			fresh := byID[3]
			So(fresh, ShouldNotBeNil)
			So(fresh.RspStatusCode, ShouldEqual, 204)
			So(fresh.RspEndStream, ShouldBeTrue)
			So(fresh.TimingValid, ShouldBeTrue)
		})

		fixture.cancel()
		<-done
	})
}

// TestReassemblerParse_H2DegradeFlushesRequestOnlyStream 验证 HPACK 解码失败导致连接降级时，
// 降级前已解析出请求头的未收口流仍按无响应产出，随后该连接按丢弃语义正常结束。
func TestReassemblerParse_H2DegradeFlushesRequestOnlyStream(t *testing.T) {
	InitMetrics()

	Convey("降级前已解析出头的流按无响应产出", t, func() {
		fixture := newH2E2EFixture(t)
		defer fixture.cancel()
		defer fixture.rsm.Close()

		clientEncoder := newH2E2EEncoder()
		clientPayload := bytes.Join([][]byte{
			[]byte(h2E2EPreface),
			// 流 1：请求头完整，服务端不会回应
			h2E2EEncodeFrame(h2E2EFrameHeaders, h2E2EFlagEndHeaders|h2E2EFlagEndStream, 1, clientEncoder.encode(t,
				[2]string{":method", "PUT"},
				[2]string{":authority", "degrade.example.com"},
				[2]string{":path", "/degraded"},
			)),
			// 流 3：非法 HPACK 头块（索引 0 越界），触发整条连接降级
			h2E2EEncodeFrame(h2E2EFrameHeaders, h2E2EFlagEndHeaders, 3, []byte{0x80}),
		}, nil)

		signalChan, done := fixture.startParse()
		fixture.sendClient(t, clientPayload)
		signalChan <- nil

		transport := collectH2Transport(t, fixture.dstChan)
		So(transport.StreamID, ShouldEqual, 1)
		So(string(transport.Method), ShouldEqual, "PUT")
		So(transport.Authority, ShouldEqual, "degrade.example.com")
		So(transport.Path, ShouldEqual, "/degraded")
		So(transport.RspStatusCode, ShouldEqual, 0)
		So(transport.RspEndStream, ShouldBeFalse)
		So(transport.TimingValid, ShouldBeFalse)

		// 降级仍按丢弃语义提前结束该流，不视为故障
		select {
		case parseErr := <-done:
			So(parseErr, ShouldBeNil)
		case <-time.After(2 * time.Second):
			t.Fatal("降级后解析协程未退出")
		}
	})
}
