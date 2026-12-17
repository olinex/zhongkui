package tcp

import (
	"bufio"
	"context"
	stderrors "errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopacket/gopacket/layers"
	. "github.com/smartystreets/goconvey/convey"
	"go.uber.org/zap"
	"zhongkuisec.com/zhongkui/internal/domain/network/detectors"
	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

// mockDetector 是用于测试的 AppProtocolDetector 实现。
// 可以控制 Detect 的匹配结果以及 Extract 的返回错误，
// 用于模拟流中断、数据不足等场景。
type mockDetector struct {
	detectErr  error // Detect 阶段的错误
	extractErr error // Extract 阶段的错误
	matchReq   bool  // 请求侧检测是否匹配
	matchRsp   bool  // 响应侧检测是否匹配
}

// Detect 返回预设的检测错误或按请求/响应侧返回是否匹配。
func (m *mockDetector) Detect(ctx context.Context, peek []byte, c2s bool) (bool, error) {
	if m.detectErr != nil {
		return false, m.detectErr
	}
	if c2s {
		return m.matchReq, nil
	}
	return m.matchRsp, nil
}

// Extract 返回预设错误，否则读取双方缓冲区全部可用数据作为提取结果。
func (m *mockDetector) Extract(ctx context.Context, clientReader, serverReader *bufio.Reader) (any, any, error) {
	if m.extractErr != nil {
		return nil, nil, m.extractErr
	}
	// 正常提取：读取所有可用数据
	clientData := make([]byte, clientReader.Size())
	serverData := make([]byte, serverReader.Size())
	n1, err := clientReader.Read(clientData)
	if err != nil {
		return nil, nil, err
	}
	n2, err := serverReader.Read(serverData)
	if err != nil {
		return nil, nil, err
	}
	return clientData[:n1], serverData[:n2], nil
}

// Build 将客户端与服务器端负载组装为应用层对象。
func (m *mockDetector) Build(ctx context.Context, baseMeta *n.BaseMeta,
	streamMeta *detectors.StreamMeta,
	streamIndex uint32,
	clientPayload, serverPayload any,
	buildTailer detectors.BuildTailer,
) (any, error) {
	return map[string]any{
		"client": clientPayload,
		"server": serverPayload,
	}, nil
}

// testReassemblerFixture 包含一个完整握手且缓冲区有数据的 Reassembler 和相关测试上下文。
type testReassemblerFixture struct {
	rsm       *Reassembler[*mockTCPPacket]
	meta      *n.BaseMeta
	rsmCtx    context.Context
	rsmCancel context.CancelFunc
	// dstChan 与rsm共用的目标管道，帧记录（NetworkStack）在appendPacket时即时写入，
	// 应用层对象在parse中写入，测试通过该管道断言输出。
	dstChan chan any
}

// newTestReassemblerWithHandshake 创建一个完成三次握手的 Reassembler，
// 双方缓冲区中已写入测试数据，供 extractApplication 的 Detect 阶段使用。
// 返回 fixture 和 cancel，调用方应 defer cancel 并 defer rsm.release。
func newTestReassemblerWithHandshake(_ *testing.T, sessionID byte) *testReassemblerFixture {
	fixture := newTestReassemblerWithHandshakeWithoutBuffer(nil, sessionID)

	// 向双方缓冲区写入测试数据，使 Detect 阶段能匹配
	_, err := fixture.rsm.client.brw.Write([]byte("mock request data for detect"))
	So(err, ShouldBeNil)
	So(fixture.rsm.client.brw.Flush(), ShouldBeNil)
	_, err = fixture.rsm.server.brw.Write([]byte("mock response data for detect"))
	So(err, ShouldBeNil)
	So(fixture.rsm.server.brw.Flush(), ShouldBeNil)

	return fixture
}

// newTestReassemblerWithHandshakeWithoutBuffer 创建一个完成三次握手的 Reassembler，
// 但不向缓冲区中写入测试数据，用于测试 buildTailer 等不依赖缓冲数据的场景
func newTestReassemblerWithHandshakeWithoutBuffer(_ *testing.T, sessionID byte) *testReassemblerFixture {
	clientAddr := net.ParseIP("192.168.1.100")
	serverAddr := net.ParseIP("10.0.0.1")

	meta := &n.BaseMeta{
		Tenant:  "test-ns",
		Capture: "test-cap",
		Version: "1.0",
		SessionID: [16]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xAB, 0xCD, 0xEF,
			0x01, 0x23, 0x45, 0x67, 0x89, 0xAB, 0xCD, 0xEF},
	}
	meta.SessionID[0] = sessionID

	syn := newMockTCPPacketWithOptions(
		withSynFlag(true),
		withSrcAddr(clientAddr), withDstAddr(serverAddr),
		withSrcPort(layers.TCPPort(50000)), withDstPort(layers.TCPPort(80)),
		withSeqNum(1000),
		withPayload(nil),
	)
	syn.meta = meta
	syn.streamID = "test-stream-id"

	ctx, cancel := context.WithCancel(context.Background())

	logger := &logging.Logger{SugaredLogger: zap.NewNop().Sugar()}
	dstChan := make(chan any, 32)
	rsm, err := newReassembler(ctx, logger, syn, 10, time.Second*5, dstChan)
	So(err, ShouldBeNil)

	synAck := newMockTCPPacketWithOptions(
		withSynAckFlag(true), withAckFlag(true),
		withSrcAddr(serverAddr), withDstAddr(clientAddr),
		withSrcPort(layers.TCPPort(80)), withDstPort(layers.TCPPort(50000)),
		withSeqNum(5000),
		withPayload(nil),
	)
	synAck.ackNum = 1001

	err = rsm.server.handshakeWithSecondSynAck(ctx, synAck)
	So(err, ShouldBeNil)

	ack := newMockTCPPacketWithOptions(
		withAckFlag(true),
		withSrcAddr(clientAddr), withDstAddr(serverAddr),
		withSrcPort(layers.TCPPort(50000)), withDstPort(layers.TCPPort(80)),
		withSeqNum(1001),
		withPayload(nil),
	)
	ack.ackNum = 5001

	err = rsm.client.handshakeWithThirdAck(ctx, ack, rsm.server)
	So(err, ShouldBeNil)

	return &testReassemblerFixture{
		rsm:       rsm,
		meta:      meta,
		rsmCtx:    ctx,
		rsmCancel: cancel,
		dstChan:   dstChan,
	}
}

// fatalError 是用于测试非可重试错误的哨兵错误。
var fatalError = stderrors.New("fatal extraction error")

// TestReassemblerParse_RetryableError 验证 parse 循环对可重试与非可重试错误的处理策略。
func TestReassemblerParse_RetryableError(t *testing.T) {
	// 初始化 OTEL metrics：生产环境由 NewRouter 调用，测试需手动调用
	InitMetrics()

	Convey("Test parse handles retryable errors", t, func() {

		Convey("parse should continue when Extract returns ErrDataIncomplete", func() {
			protocolKey := detectors.AppProtocol("test-retryable-incomplete")
			detector := &mockDetector{
				matchReq:   true,
				matchRsp:   true,
				extractErr: detectors.ErrDataIncomplete,
			}
			detectors.RegisterAppProtocolDetector(protocolKey, detector)
			defer detectors.UnregisterAppProtocolDetector(protocolKey)

			fixture := newTestReassemblerWithHandshake(t, 0x01)
			defer fixture.rsmCancel()
			defer fixture.rsm.Close()

			signalChan := make(chan any, 1)
			dstChan := fixture.dstChan

			parseCtx, parseCancel := context.WithCancel(context.Background())
			defer parseCancel()

			done := make(chan error, 1)
			go func() {
				done <- fixture.rsm.parse(parseCtx, fixture.meta, signalChan, dstChan)
			}()

			// 等待 parse 协程进入 select 循环
			time.Sleep(20 * time.Millisecond)

			// 发送信号触发提取，Extract 返回 ErrDataIncomplete
			signalChan <- nil
			time.Sleep(50 * time.Millisecond)

			// parse 不应退出（可重试错误）
			select {
			case parseErr := <-done:
				t.Fatalf("parse exited unexpectedly: %v", parseErr)
			default:
				// parse 仍在运行，符合预期
			}

			parseCancel()
			<-done
		})

		Convey("parse should return error on non-retryable error", func() {
			protocolKey := detectors.AppProtocol("test-fatal-error")
			detector := &mockDetector{
				matchReq:   true,
				matchRsp:   true,
				extractErr: fatalError,
			}
			detectors.RegisterAppProtocolDetector(protocolKey, detector)
			defer detectors.UnregisterAppProtocolDetector(protocolKey)

			fixture := newTestReassemblerWithHandshake(t, 0x03)
			defer fixture.rsmCancel()
			defer fixture.rsm.Close()

			signalChan := make(chan any, 1)
			dstChan := fixture.dstChan

			parseCtx, parseCancel := context.WithCancel(context.Background())
			defer parseCancel()

			done := make(chan error, 1)
			go func() {
				done <- fixture.rsm.parse(parseCtx, fixture.meta, signalChan, dstChan)
			}()

			time.Sleep(20 * time.Millisecond)

			signalChan <- nil

			select {
			case parseErr := <-done:
				So(parseErr, ShouldNotBeNil) // 非可重试错误应向上传播
			case <-time.After(time.Second):
				t.Fatal("parse did not exit on fatal error")
			}

			parseCancel()
		})

		Convey("parse should not exit when no protocol matches (app is nil)", func() {
			// 注册一个不匹配任何数据的 detector
			protocolKey := detectors.AppProtocol("test-no-match")
			detector := &mockDetector{
				matchReq: false, // 永远不匹配
				matchRsp: false,
			}
			detectors.RegisterAppProtocolDetector(protocolKey, detector)
			defer detectors.UnregisterAppProtocolDetector(protocolKey)

			fixture := newTestReassemblerWithHandshake(t, 0x04)
			defer fixture.rsmCancel()
			defer fixture.rsm.Close()

			signalChan := make(chan any, 1)
			dstChan := fixture.dstChan

			parseCtx, parseCancel := context.WithCancel(context.Background())
			defer parseCancel()

			done := make(chan error, 1)
			go func() {
				done <- fixture.rsm.parse(parseCtx, fixture.meta, signalChan, dstChan)
			}()

			time.Sleep(20 * time.Millisecond)

			// 发送信号，无协议匹配 → extractApplication 返回 nil, nil
			signalChan <- nil
			time.Sleep(50 * time.Millisecond)

			// parse 不应退出
			select {
			case parseErr := <-done:
				t.Fatalf("parse exited unexpectedly on no-match: %v", parseErr)
			default:
				// parse 仍在运行，符合预期
			}

			parseCancel()
			<-done
		})

	})
}

// TestReassemblerMeta 测试 Reassembler.Meta 方法
// 验证创建的 StreamMeta 包含正确的连接信息
func TestReassemblerMeta(t *testing.T) {
	InitMetrics()

	Convey("Test Reassembler.Meta", t, func() {
		Convey("Meta should return correct StreamMeta with connection info", func() {
			fixture := newTestReassemblerWithHandshake(t, 0x10)
			defer fixture.rsmCancel()
			defer fixture.rsm.Close()

			meta := fixture.rsm.Meta()
			So(meta, ShouldNotBeNil)
			So(meta.TraceID, ShouldNotBeNil)
			So(meta.ClientAddr.String(), ShouldEqual, "192.168.1.100")
			So(meta.ClientPort, ShouldEqual, layers.TCPPort(50000))
			So(meta.ClientISN, ShouldEqual, uint32(1000))
			So(meta.ServerAddr.String(), ShouldEqual, "10.0.0.1")
			So(meta.ServerPort, ShouldEqual, layers.TCPPort(80))
			So(meta.ServerISN, ShouldEqual, uint32(5000))
			So(meta.Timestamp.IsZero(), ShouldBeFalse)
		})
	})
}

// TestReassemblerBuildTailer 测试 Reassembler.buildTailer 方法
// 验证 buildTailer 在无缓冲数据时返回零值 AppTailer，且可重入安全
func TestReassemblerBuildTailer(t *testing.T) {
	InitMetrics()

	Convey("Test Reassembler.buildTailer", t, func() {
		Convey("buildTailer should return AppTailer with zero consumed when no data in buffers", func() {
			fixture := newTestReassemblerWithHandshakeWithoutBuffer(t, 0x11)
			defer fixture.rsmCancel()
			defer fixture.rsm.Close()

			tailer, err := fixture.rsm.buildTailer(fixture.rsmCtx)
			So(err, ShouldBeNil)
			So(tailer, ShouldNotBeNil)
			// 握手包均无 payload，consumed 应为 0
			So(tailer.ClientConsumed, ShouldEqual, uint64(0))
			So(tailer.ServerConsumed, ShouldEqual, uint64(0))
		})

		Convey("buildTailer should be reentrant safe", func() {
			fixture := newTestReassemblerWithHandshakeWithoutBuffer(t, 0x12)
			defer fixture.rsmCancel()
			defer fixture.rsm.Close()

			tailer1, err := fixture.rsm.buildTailer(fixture.rsmCtx)
			So(err, ShouldBeNil)
			So(tailer1, ShouldNotBeNil)

			tailer2, err := fixture.rsm.buildTailer(fixture.rsmCtx)
			So(err, ShouldBeNil)
			So(tailer2, ShouldNotBeNil)
			// 第二次调用 consumed 不会增加（无新数据写入）
			So(tailer2.ClientConsumed, ShouldEqual, uint64(0))
			So(tailer2.ServerConsumed, ShouldEqual, uint64(0))
		})
	})
}

// TestReassemblerParse_StreamIndexIncrement 测试 streamIndex 递增
// 验证每次成功 push app 后 streamIndex 递增
func TestReassemblerParse_StreamIndexIncrement(t *testing.T) {
	InitMetrics()

	Convey("Test parse streamIndex increment", t, func() {
		Convey("streamIndex should increment after each successful push", func() {
			protocolKey := detectors.AppProtocol("test-stream-index")
			detector := &mockDetector{
				matchReq:   true,
				matchRsp:   true,
				extractErr: nil, // 正常提取
			}
			detectors.RegisterAppProtocolDetector(protocolKey, detector)
			defer detectors.UnregisterAppProtocolDetector(protocolKey)

			fixture := newTestReassemblerWithHandshake(t, 0x13)
			defer fixture.rsmCancel()
			defer fixture.rsm.Close()

			signalChan := make(chan any, 5)
			dstChan := fixture.dstChan

			parseCtx, parseCancel := context.WithCancel(context.Background())
			defer parseCancel()

			done := make(chan error, 1)
			go func() {
				done <- fixture.rsm.parse(parseCtx, fixture.meta, signalChan, dstChan)
			}()

			time.Sleep(20 * time.Millisecond)

			// 发送两次信号，期望两次 build 的 streamIndex 不同
			// 第一次
			signalChan <- nil
			time.Sleep(50 * time.Millisecond)

			// 向双方缓冲区再写入数据，使第二次提取也能命中
			_, err := fixture.rsm.client.brw.Write([]byte("mock request data 2"))
			So(err, ShouldBeNil)
			So(fixture.rsm.client.brw.Flush(), ShouldBeNil)
			_, err = fixture.rsm.server.brw.Write([]byte("mock response data 2"))
			So(err, ShouldBeNil)
			So(fixture.rsm.server.brw.Flush(), ShouldBeNil)

			// 第二次
			signalChan <- nil
			time.Sleep(50 * time.Millisecond)

			parseCancel()
			<-done

			// 验证 dstChan 中收到了两个 app（帧记录为NetworkStack，需过滤）
			var apps []any
			close(dstChan)
			for item := range dstChan {
				if _, isStack := item.(*n.NetworkStack); isStack {
					continue
				}
				apps = append(apps, item)
			}
			So(len(apps), ShouldBeGreaterThanOrEqualTo, 2)
		})
	})
}

// batchMockDetector 是连接级探测器测试替身：ExtractBatch 按预设批次逐次返回，
// Build 以 streamIndex 作为产出对象，便于断言批量产出计数与序号递增。
type batchMockDetector struct {
	mu sync.Mutex
	// batches 依次返回的批次，用尽后返回空批次
	batches [][]detectors.BatchItem
	// batchIdx 下一次返回的批次下标
	batchIdx int
	// singleExtractCalled 记录单条 Extract 是否被误调用
	singleExtractCalled bool
}

// Detect 恒匹配，使测试流稳定进入提取阶段。
func (b *batchMockDetector) Detect(ctx context.Context, peek []byte, c2s bool) (bool, error) {
	return true, nil
}

// Extract 记录误用并返回错误：实现 ConnectionDetector 后应只走批量路径。
func (b *batchMockDetector) Extract(ctx context.Context, clientReader, serverReader *bufio.Reader) (any, any, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.singleExtractCalled = true
	return nil, nil, stderrors.New("single extract should not be used for connection detector")
}

// ExtractBatch 返回下一预设批次，用尽后返回空批次且不报错。
func (b *batchMockDetector) ExtractBatch(ctx context.Context, clientReader, serverReader *bufio.Reader) ([]detectors.BatchItem, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.batchIdx >= len(b.batches) {
		return nil, nil
	}
	items := b.batches[b.batchIdx]
	b.batchIdx++
	return items, nil
}

// Build 以 streamIndex 作为产出对象，供测试断言序号递增。
func (b *batchMockDetector) Build(
	ctx context.Context,
	baseMeta *n.BaseMeta,
	streamMeta *detectors.StreamMeta,
	streamIndex uint32,
	clientPayload, serverPayload any,
	buildTailer detectors.BuildTailer,
) (any, error) {
	return streamIndex, nil
}

// collectStreamIndexes 从目标管道读取 count 条批量产出，返回其 streamIndex 序列。
// 握手与数据包产生的 NetworkStack 帧记录会被忽略。
func collectStreamIndexes(t *testing.T, dstChan <-chan any, count int) []uint32 {
	t.Helper()
	indexes := make([]uint32, 0, count)
	for len(indexes) < count {
		select {
		case item, ok := <-dstChan:
			if !ok {
				t.Fatalf("dstChan closed before collecting %d apps, got %v", count, indexes)
			}
			if index, isIndex := item.(uint32); isIndex {
				indexes = append(indexes, index)
			}
		case <-time.After(time.Second):
			t.Fatalf("timeout waiting for %d apps, got %v", count, indexes)
		}
	}
	return indexes
}

// expectNoStreamIndex 断言在给定窗口内不再收到批量产出对象（NetworkStack 帧记录被忽略）。
func expectNoStreamIndex(t *testing.T, dstChan <-chan any, window time.Duration) {
	t.Helper()
	deadline := time.After(window)
	for {
		select {
		case item := <-dstChan:
			if index, isIndex := item.(uint32); isIndex {
				t.Fatalf("unexpected app produced, streamIndex=%d", index)
			}
		case <-deadline:
			return
		}
	}
}

// collectHttpTransport 从目标管道读取首个 HttpTransport 产出，超时则失败。
func collectHttpTransport(t *testing.T, dstChan <-chan any) *n.HttpTransport {
	t.Helper()
	for {
		select {
		case item, ok := <-dstChan:
			if !ok {
				t.Fatal("dstChan closed before any HttpTransport was produced")
			}
			if transport, isTransport := item.(*n.HttpTransport); isTransport {
				return transport
			}
		case <-time.After(time.Second):
			t.Fatal("timeout waiting for HttpTransport")
		}
	}
}

// TestReassemblerParse_BatchProduce 验证连接级探测器一次信号可产出 0..N 条对象，
// streamIndex 逐条递增，且空批次不阻塞下一次信号。
func TestReassemblerParse_BatchProduce(t *testing.T) {
	InitMetrics()

	Convey("Test parse batch produce", t, func() {
		protocolKey := detectors.AppProtocol("test-batch-produce")
		detector := &batchMockDetector{batches: [][]detectors.BatchItem{
			{{ClientPayload: "a"}, {ClientPayload: "b"}, {ClientPayload: "c"}},
			{},
			{{ClientPayload: "d"}, {ClientPayload: "e"}},
		}}
		// 以 h2 优先级注册，保证先于其他检测器被命中
		detectors.RegisterAppProtocolDetectorWithPriority(protocolKey, detector, detectors.DetectorPriorityH2)
		defer detectors.UnregisterAppProtocolDetector(protocolKey)

		fixture := newTestReassemblerWithHandshakeWithoutBuffer(t, 0x21)
		defer fixture.rsmCancel()
		defer fixture.rsm.Close()

		signalChan := make(chan any, 4)
		dstChan := fixture.dstChan

		parseCtx, parseCancel := context.WithCancel(context.Background())
		defer parseCancel()

		done := make(chan error, 1)
		go func() {
			done <- fixture.rsm.parse(parseCtx, fixture.meta, signalChan, dstChan)
		}()
		time.Sleep(20 * time.Millisecond)

		// 第一批 3 条：streamIndex 从 0 开始逐条递增
		signalChan <- nil
		So(collectStreamIndexes(t, dstChan, 3), ShouldResemble, []uint32{0, 1, 2})

		// 空批次：不产出任何对象，也不阻塞下一次信号
		signalChan <- nil
		expectNoStreamIndex(t, dstChan, 50*time.Millisecond)

		// 第二批 2 条：streamIndex 继续递增
		signalChan <- nil
		So(collectStreamIndexes(t, dstChan, 2), ShouldResemble, []uint32{3, 4})

		parseCancel()
		<-done

		// 连接级探测器不应回落到单条提取路径
		So(detector.singleExtractCalled, ShouldBeFalse)
	})
}

// TestReassemblerParse_DiscardEncryptedStream 验证 TLS 加密流按策略丢弃：
// 不产出任何业务对象，parse 以正常结束返回（不上报故障）。
func TestReassemblerParse_DiscardEncryptedStream(t *testing.T) {
	InitMetrics()

	Convey("Test parse discards encrypted stream", t, func() {
		fixture := newTestReassemblerWithHandshakeWithoutBuffer(t, 0x22)
		defer fixture.rsmCancel()
		defer fixture.rsm.Close()

		// 双向写入 TLS 记录头（客户端 ClientHello、服务端 ServerHello），使双向命中
		clientHello := []byte{0x16, 0x03, 0x01, 0x00, 0x2f, 0x01, 0x00, 0x00, 0x2b, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
		serverHello := []byte{0x16, 0x03, 0x03, 0x00, 0x35, 0x02, 0x00, 0x00, 0x31, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00}
		_, err := fixture.rsm.client.brw.Write(clientHello)
		So(err, ShouldBeNil)
		So(fixture.rsm.client.brw.Flush(), ShouldBeNil)
		_, err = fixture.rsm.server.brw.Write(serverHello)
		So(err, ShouldBeNil)
		So(fixture.rsm.server.brw.Flush(), ShouldBeNil)

		signalChan := make(chan any, 1)
		dstChan := fixture.dstChan

		parseCtx, parseCancel := context.WithCancel(context.Background())
		defer parseCancel()

		done := make(chan error, 1)
		go func() {
			done <- fixture.rsm.parse(parseCtx, fixture.meta, signalChan, dstChan)
		}()
		time.Sleep(20 * time.Millisecond)

		signalChan <- nil

		// 丢弃是终态：提前结束该流且不返回错误
		select {
		case parseErr := <-done:
			So(parseErr, ShouldBeNil)
		case <-time.After(time.Second):
			t.Fatal("parse did not exit on discarded stream")
		}

		// 除握手阶段的 NetworkStack 帧记录外，不得有任何业务对象
		close(dstChan)
		for item := range dstChan {
			_, isStack := item.(*n.NetworkStack)
			So(isStack, ShouldBeTrue)
		}
	})
}

// TestReassemblerParse_PlaintextHTTPUnchanged 验证明文 HTTP/1.1 流行为不变：
// 加密流量检测器不命中，仍由 HTTP 检测器解析并产出 HttpTransport。
func TestReassemblerParse_PlaintextHTTPUnchanged(t *testing.T) {
	InitMetrics()

	Convey("Test parse keeps plaintext HTTP flow", t, func() {
		fixture := newTestReassemblerWithHandshakeWithoutBuffer(t, 0x23)
		defer fixture.rsmCancel()
		defer fixture.rsm.Close()

		request := "GET /plain HTTP/1.1\r\nHost: example.com\r\n\r\n"
		response := "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"
		_, err := fixture.rsm.client.brw.WriteString(request)
		So(err, ShouldBeNil)
		So(fixture.rsm.client.brw.Flush(), ShouldBeNil)
		_, err = fixture.rsm.server.brw.WriteString(response)
		So(err, ShouldBeNil)
		So(fixture.rsm.server.brw.Flush(), ShouldBeNil)

		signalChan := make(chan any, 1)
		dstChan := fixture.dstChan

		parseCtx, parseCancel := context.WithCancel(context.Background())
		defer parseCancel()

		done := make(chan error, 1)
		go func() {
			done <- fixture.rsm.parse(parseCtx, fixture.meta, signalChan, dstChan)
		}()
		time.Sleep(20 * time.Millisecond)

		signalChan <- nil
		transport := collectHttpTransport(t, dstChan)
		So(string(transport.Method), ShouldEqual, "GET")
		So(transport.Path, ShouldEqual, "/plain")
		So(string(transport.HttpVersion), ShouldEqual, "HTTP/1.1")

		// 明文流不会被丢弃，parse 继续监听后续信号
		select {
		case parseErr := <-done:
			t.Fatalf("parse exited unexpectedly on plaintext flow: %v", parseErr)
		default:
		}

		parseCancel()
		<-done
	})
}

// stickyMockDetector 是带会话工厂的连接级探测器测试替身：
// 记录 Detect 次数与会话创建次数，用于断言「任一方向命中」与「粘性选择」。
type stickyMockDetector struct {
	// matchC2S 客户端方向是否命中
	matchC2S bool
	// matchS2C 服务端方向是否命中
	matchS2C bool
	// detectCalls Detect 的调用次数
	detectCalls atomic.Int32
	// sessions 创建的会话数量
	sessions atomic.Int32
}

// Detect 按方向返回预设命中结果并记录调用次数。
func (d *stickyMockDetector) Detect(ctx context.Context, peek []byte, c2s bool) (bool, error) {
	d.detectCalls.Add(1)
	if c2s {
		return d.matchC2S, nil
	}
	return d.matchS2C, nil
}

// Extract 记录误用：连接级探测器应只走批量提取路径。
func (d *stickyMockDetector) Extract(
	ctx context.Context,
	clientReader, serverReader *bufio.Reader,
) (any, any, error) {
	return nil, nil, stderrors.New("single extract should not be used for connection detector")
}

// Build 以 streamIndex 作为产出对象，便于断言批量产出序号。
func (d *stickyMockDetector) Build(
	ctx context.Context,
	baseMeta *n.BaseMeta,
	streamMeta *detectors.StreamMeta,
	streamIndex uint32,
	clientPayload, serverPayload any,
	buildTailer detectors.BuildTailer,
) (any, error) {
	return streamIndex, nil
}

// NewSession 创建一次解析会话并记录创建次数。
func (d *stickyMockDetector) NewSession(
	clientReader, serverReader *bufio.Reader,
	meta *detectors.StreamMeta,
) detectors.ConnectionDetector {
	d.sessions.Add(1)
	return &stickyMockSession{}
}

// stickyMockSession 每次调用都消费双向缓冲并产出一条消息。
type stickyMockSession struct{}

// ExtractBatch 丢弃双向已到达的字节并返回一条消息。
func (s *stickyMockSession) ExtractBatch(
	ctx context.Context,
	clientReader, serverReader *bufio.Reader,
) ([]detectors.BatchItem, error) {
	if buffered := clientReader.Buffered(); buffered > 0 {
		if _, err := clientReader.Discard(buffered); err != nil {
			return nil, errors.WithStack(err)
		}
	}
	if buffered := serverReader.Buffered(); buffered > 0 {
		if _, err := serverReader.Discard(buffered); err != nil {
			return nil, errors.WithStack(err)
		}
	}
	return []detectors.BatchItem{{ClientPayload: "batch"}}, nil
}

// TestReassemblerParse_ConnectionDetectorSticky 验证连接级探测器的两处接线：
// 1）任一方向 Detect 命中即可进入批量提取（h2 的服务端方向没有连接前言）；
// 2）命中后进入粘性选择，后续信号不再重复 Detect，且会话只创建一次。
func TestReassemblerParse_ConnectionDetectorSticky(t *testing.T) {
	InitMetrics()

	Convey("Test connection detector sticky selection", t, func() {
		protocolKey := detectors.AppProtocol("test-connection-sticky")
		// 只在服务端方向命中，模拟「客户端方向无可识别内容」的连接级探测器
		detector := &stickyMockDetector{matchC2S: false, matchS2C: true}
		detectors.RegisterAppProtocolDetectorWithPriority(protocolKey, detector, detectors.DetectorPriorityH2)
		defer detectors.UnregisterAppProtocolDetector(protocolKey)

		fixture := newTestReassemblerWithHandshake(t, 0x31)
		defer fixture.rsmCancel()
		defer fixture.rsm.Close()

		signalChan := make(chan any, 2)
		dstChan := fixture.dstChan

		parseCtx, parseCancel := context.WithCancel(context.Background())
		defer parseCancel()

		done := make(chan error, 1)
		go func() {
			done <- fixture.rsm.parse(parseCtx, fixture.meta, signalChan, dstChan)
		}()
		time.Sleep(20 * time.Millisecond)

		signalChan <- nil
		So(collectStreamIndexes(t, dstChan, 1), ShouldResemble, []uint32{0})

		signalChan <- nil
		So(collectStreamIndexes(t, dstChan, 1), ShouldResemble, []uint32{1})

		parseCancel()
		<-done

		// 首次判定：客户端方向未命中后又判定服务端方向，共 2 次；第二次信号由粘性会话直接处理
		So(detector.detectCalls.Load(), ShouldEqual, int32(2))
		So(detector.sessions.Load(), ShouldEqual, int32(1))
	})
}
