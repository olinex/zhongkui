package decrypt

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	// 第三方
	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"go.uber.org/zap"
	"golang.org/x/net/http2/hpack"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/domain/network/detectors"
	tcppkg "zhongkuisec.com/zhongkui/internal/domain/network/tcp"
	"zhongkuisec.com/zhongkui/internal/models"
	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errgroupx"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	reporter_v1 "zhongkuisec.com/zhongkui/internal/pkg/protobuf/reporter/v1"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

const (
	// managerE2ERouterTimeout 限制单次 Router 端到端运行的总耗时。
	managerE2ERouterTimeout = 8 * time.Second
	// managerE2ENoticeTimeout 缩短无 FIN 会话在 src 关闭后的回收等待。
	managerE2ENoticeTimeout = 100 * time.Millisecond
)

var managerE2ESource = reporter_v1.ResourceRaw{
	Tenant:  "default",
	Name:    "decrypt-e2e",
	Version: "v1",
}

// managerE2EHTTPBuild 复用生产 HTTP 检测与 Extract，仅替换依赖 S3 的 Build 阶段。
type managerE2EHTTPBuild struct {
	*detectors.HttpDetector
}

// Build 读取已提取的请求/响应正文并构造仅含断言所需字段的 HttpTransport。
func (d *managerE2EHTTPBuild) Build(
	_ context.Context,
	baseMeta *n.BaseMeta,
	streamMeta *detectors.StreamMeta,
	streamIndex uint32,
	clientPayload, serverPayload any,
	_ detectors.BuildTailer,
) (any, error) {
	request, ok := clientPayload.(*http.Request)
	if !ok || request == nil {
		return nil, fmt.Errorf("e2e client payload is not *http.Request")
	}
	response, ok := serverPayload.(*http.Response)
	if !ok || response == nil {
		return nil, fmt.Errorf("e2e server payload is not *http.Response")
	}
	reqBody, err := managerE2EReadAndCloseBody(request.Body)
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	rspBody, err := managerE2EReadAndCloseBody(response.Body)
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}
	uri, err := n.NewHttpURI(request)
	if err != nil {
		return nil, fmt.Errorf("build request URI: %w", err)
	}

	return &n.HttpTransport{
		BaseMeta: *baseMeta,
		HttpBase: n.HttpBase{
			ClientIP:    serializer.IPAddr(streamMeta.ClientAddr),
			ClientPort:  streamMeta.ClientPort,
			ClientISN:   streamMeta.ClientISN,
			ServerIP:    serializer.IPAddr(streamMeta.ServerAddr),
			ServerPort:  streamMeta.ServerPort,
			ServerISN:   streamMeta.ServerISN,
			StreamIndex: streamIndex,
			TCPStreamID: n.TCPStreamID(streamMeta.ClientAddr, streamMeta.ServerAddr, streamMeta.ClientPort, streamMeta.ServerPort),
			IPVersion:   4,
			HttpVersion: models.HTTPVersion(request.Proto),
		},
		HttpURI: *uri,
		HttpResponseLine: n.HttpResponseLine{
			RspStatusCode:  uint16(response.StatusCode),
			RspHttpVersion: models.HTTPVersion(response.Proto),
		},
		HttpRequestBody: n.HttpRequestBody{
			Method: models.HTTPMethod(request.Method),
			// 与 tcp 测试 harness 一致，Key 中直接放正文供断言，不执行 S3 I/O。
			ReqBody:       serializer.NewS3Crypto(string(reqBody)),
			ReqBodyLength: int64(len(reqBody)),
		},
		HttpResponseBody: n.HttpResponseBody{
			RspBody:       serializer.NewS3Crypto(string(rspBody)),
			RspBodyLength: int64(len(rspBody)),
		},
	}, nil
}

// managerE2EReadAndCloseBody 读取并关闭 HTTP 消息正文。
func managerE2EReadAndCloseBody(body io.ReadCloser) ([]byte, error) {
	if body == nil {
		return nil, nil
	}
	defer body.Close()
	return io.ReadAll(body)
}

// managerE2EUseHTTPBuild 临时替换全局 HTTP Build 实现，并在用例结束后恢复原检测器。
func managerE2EUseHTTPBuild(t *testing.T) {
	t.Helper()
	var old detectors.DetectorEntry
	found := false
	for _, entry := range detectors.OrderedDetectors() {
		if entry.Protocol == detectors.AppHttp {
			old = entry
			found = true
			break
		}
	}
	priority := detectors.DetectorPriorityDefault
	if found {
		priority = old.Priority
	}
	detectors.UnregisterAppProtocolDetector(detectors.AppHttp)
	replacement := &managerE2EHTTPBuild{HttpDetector: &detectors.HttpDetector{}}
	detectors.RegisterAppProtocolDetectorWithPriority(detectors.AppHttp, replacement, priority)
	t.Cleanup(func() {
		detectors.UnregisterAppProtocolDetector(detectors.AppHttp)
		if found {
			detectors.RegisterAppProtocolDetectorWithPriority(old.Protocol, old.Detector, old.Priority)
		}
	})
}

// managerE2ERunRouter 把 Manager 输出帧转成 PacketIPv4TCP 并运行完整 Router 流水线。
func managerE2ERunRouter(t *testing.T, frames []*wire.RawPacket) ([]any, serializer.HexUUID) {
	t.Helper()
	sessionID := serializer.NewHexUUIDv4()
	packets := make([]*n.PacketIPv4TCP, 0, len(frames))
	for i, raw := range frames {
		if raw == nil {
			t.Fatalf("output frame %d is nil", i)
		}
		packet := gopacket.NewPacket(raw.Data, layers.LinkTypeEthernet, gopacket.Default)
		if errLayer := packet.ErrorLayer(); errLayer != nil {
			t.Fatalf("decode output frame %d: %v", i, errLayer.Error())
		}
		*packet.Metadata() = gopacket.PacketMetadata{CaptureInfo: raw.CaptureInfo}
		model := n.NewPacketModelBuilderWithLinkType(
			packet, sessionID, managerE2ESource, layers.LinkTypeEthernet,
		).BuildAsPacketModel()
		tcpPacket, ok := model.(*n.PacketIPv4TCP)
		if !ok {
			t.Fatalf("output frame %d model = %T, want *PacketIPv4TCP", i, model)
		}
		packets = append(packets, tcpPacket)
	}

	parentCtx, cancel := context.WithTimeout(context.Background(), managerE2ERouterTimeout)
	defer cancel()
	wg, ctx := errgroupx.WithContext(parentCtx)
	logger := &logging.Logger{SugaredLogger: zap.NewNop().Sugar()}
	srcChan := make(chan *n.PacketIPv4TCP, 128)
	dstChan := make(chan any, 1024)

	var (
		mu   sync.Mutex
		apps []any
	)
	wg.Go(func() error {
		defer close(dstChan)
		router := tcppkg.NewRouter[*n.PacketIPv4TCP](100, 100, managerE2ENoticeTimeout)
		return router.Run(ctx, logger, srcChan, dstChan)
	})
	wg.Go(func() error {
		for item := range dstChan {
			mu.Lock()
			apps = append(apps, item)
			mu.Unlock()
		}
		return nil
	})

	for i, packet := range packets {
		select {
		case srcChan <- packet:
		case <-ctx.Done():
			close(srcChan)
			_ = wg.Wait()
			t.Fatalf("router canceled before feeding frame %d: %v", i, ctx.Err())
		}
	}
	close(srcChan)
	if err := wg.Wait(); err != nil {
		t.Fatalf("router pipeline: %v", err)
	}
	if parentCtx.Err() == context.DeadlineExceeded {
		t.Fatal("router pipeline exceeded timeout")
	}
	mu.Lock()
	result := append([]any(nil), apps...)
	mu.Unlock()
	return result, sessionID
}

// managerE2EFeedDataRecords 按真实记录顺序双向交错喂入载荷，不额外插入纯 ACK。
func managerE2EFeedDataRecords(
	t *testing.T,
	manager *Manager,
	result *tlsSessionResult,
	flow managerTestFlow,
) []*wire.RawPacket {
	t.Helper()
	c2s := managerRecordSegments(t, result.clientStream)
	s2c := managerRecordSegments(t, result.serverStream)
	seqC, seqS := flow.cisn+1, flow.sisn+1
	var out []*wire.RawPacket
	feed := func(client bool, payload []byte, seq *uint32, index int) {
		ackSeq := seqS
		if !client {
			ackSeq = seqC
		}
		pkt := newManagerTestPacket(t, flow, managerTestFrameSpec{
			client:  client,
			seq:     *seq,
			ack:     ackSeq,
			flags:   rewriterTCPFlagACK | rewriterTCPFlagPSH,
			payload: payload,
			ts:      flow.base.Add(time.Duration(index) * time.Millisecond),
		})
		out = append(out, manager.Process(pkt)...)
		*seq += uint32(len(payload))
	}
	maxSegments := max(len(c2s), len(s2c))
	for i := 0; i < maxSegments; i++ {
		if i < len(c2s) {
			feed(true, c2s[i], &seqC, 2*i)
		}
		if i < len(s2c) {
			feed(false, s2c[i], &seqS, 2*i+1)
		}
	}
	return out
}

// managerE2EAppendKeyLog 将真实会话 keylog 追加到现有密钥文件。
func managerE2EAppendKeyLog(t *testing.T, path string, keyLog []byte) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open keylog append: %v", err)
	}
	if _, err := file.Write(keyLog); err != nil {
		_ = file.Close()
		t.Fatalf("append keylog: %v", err)
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close keylog: %v", err)
	}
}

// managerE2EAssertHTTP 断言两条真实 HTTP 事务的方法、路径、状态码与完整正文。
func managerE2EAssertHTTP(
	t *testing.T,
	apps []any,
	sessionID serializer.HexUUID,
	result *tlsSessionResult,
) {
	t.Helper()
	transports := make(map[uint32]*n.HttpTransport)
	for _, app := range apps {
		transport, ok := app.(*n.HttpTransport)
		if !ok {
			continue
		}
		if transport.SessionID != sessionID {
			t.Fatalf("HttpTransport session = %v, want %v", transport.SessionID, sessionID)
		}
		if transport.Tenant != managerE2ESource.Tenant || transport.Capture != managerE2ESource.Name || transport.Version != managerE2ESource.Version {
			t.Fatalf("HttpTransport source metadata = %q/%q/%q", transport.Tenant, transport.Capture, transport.Version)
		}
		transports[transport.StreamIndex] = transport
	}
	if len(transports) != len(result.requests) {
		t.Fatalf("HttpTransport count = %d, want %d (apps=%d)", len(transports), len(result.requests), len(apps))
	}
	for i := range result.requests {
		index := uint32(i)
		transport := transports[index]
		if transport == nil {
			t.Fatalf("missing HttpTransport streamIndex=%d", i)
		}
		if transport.Method != http.MethodPost || transport.Path != "/capture-test" {
			t.Fatalf("transaction %d request = %s %s, want POST /capture-test", i, transport.Method, transport.Path)
		}
		if transport.RspStatusCode != http.StatusOK {
			t.Fatalf("transaction %d status = %d, want 200", i, transport.RspStatusCode)
		}
		if transport.ReqBodyLength != int64(len(result.requestBodies[i])) || transport.RspBodyLength != int64(len(result.responseBodies[i])) {
			t.Fatalf("transaction %d body lengths = %d/%d, want %d/%d",
				i, transport.ReqBodyLength, transport.RspBodyLength,
				len(result.requestBodies[i]), len(result.responseBodies[i]))
		}
		if got := transport.ReqBody.Key(); got != result.requestBodies[i] {
			t.Fatalf("transaction %d request body mismatch: got %d bytes want %d", i, len(got), len(result.requestBodies[i]))
		}
		if got := transport.RspBody.Key(); got != result.responseBodies[i] {
			t.Fatalf("transaction %d response body mismatch: got %d bytes want %d", i, len(got), len(result.responseBodies[i]))
		}
	}
}

// managerE2EAssertSyntheticHandshake 核对激活时补发的 SYN、SYN-ACK 与第三次 ACK。
func managerE2EAssertSyntheticHandshake(t *testing.T, frames []*wire.RawPacket, cisn, sisn uint32) {
	t.Helper()
	if len(frames) < 3 {
		t.Fatalf("output has %d frames, want synthetic three-way handshake", len(frames))
	}
	want := []struct {
		syn, ack    bool
		seq, ackNum uint32
	}{
		{syn: true, seq: cisn},
		{syn: true, ack: true, seq: sisn, ackNum: cisn + 1},
		{ack: true, seq: cisn + 1, ackNum: sisn + 1},
	}
	for i, expected := range want {
		packet := gopacket.NewPacket(frames[i].Data, layers.LinkTypeEthernet, gopacket.Default)
		tcpLayer, ok := packet.Layer(layers.LayerTypeTCP).(*layers.TCP)
		if !ok {
			t.Fatalf("handshake frame %d has no TCP layer", i)
		}
		if tcpLayer.SYN != expected.syn || tcpLayer.ACK != expected.ack || tcpLayer.Seq != expected.seq || tcpLayer.Ack != expected.ackNum {
			t.Fatalf("handshake frame %d = SYN:%v ACK:%v seq:%d ack:%d, want SYN:%v ACK:%v seq:%d ack:%d",
				i, tcpLayer.SYN, tcpLayer.ACK, tcpLayer.Seq, tcpLayer.Ack,
				expected.syn, expected.ack, expected.seq, expected.ackNum)
		}
	}
}

func TestManagerE2EHTTP11OverTLS(t *testing.T) {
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
			clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 10, 0, 0, time.UTC)}
			manager := newManagerForTest(t, path, clock, nil)
			flow := managerTestFlow{cisn: 3000, sisn: 7000, base: clock.Now()}

			frames := managerTestProcessAll(t,
				manager,
				newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: flow.cisn, flags: rewriterTCPFlagSYN, ts: flow.base}),
				newManagerTestPacket(t, flow, managerTestFrameSpec{client: false, seq: flow.sisn, ack: flow.cisn + 1, flags: rewriterTCPFlagSYN | rewriterTCPFlagACK, ts: flow.base}),
				newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: flow.cisn + 1, ack: flow.sisn + 1, flags: rewriterTCPFlagACK, ts: flow.base}),
			)
			frames = append(frames, managerFeedRealSession(t, manager, result, flow, true)...)

			managerE2EUseHTTPBuild(t)
			apps, sessionID := managerE2ERunRouter(t, frames)
			managerE2EAssertHTTP(t, apps, sessionID, result)
		})
	}
}

func TestManagerE2EMissingSYN(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{
		version: tls.VersionTLS12, tls12Suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	})
	path := writeManagerSessionKeylog(t, result)
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 11, 0, 0, time.UTC)}
	manager := newManagerForTest(t, path, clock, nil)
	flow := managerTestFlow{cisn: 4100, sisn: 8100, base: clock.Now()}

	// 不输入 SYN、SYN-ACK、第三次 ACK，也不输入首个纯 ACK；首帧即 ClientHello 记录。
	frames := managerE2EFeedDataRecords(t, manager, result, flow)
	if len(frames) < 3 {
		t.Fatalf("missing SYN activation returned %d frames, want synthetic handshake and plaintext", len(frames))
	}
	managerE2EAssertSyntheticHandshake(t, frames, flow.cisn, flow.sisn)
	managerE2EUseHTTPBuild(t)
	apps, sessionID := managerE2ERunRouter(t, frames)
	managerE2EAssertHTTP(t, apps, sessionID, result)
}

func TestManagerE2EDelayedKeys(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{
		version: tls.VersionTLS13,
	})
	path := writeManagerTestKeylog(t, nil)
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 12, 0, 0, time.UTC)}
	manager := newManagerForTest(t, path, clock, nil)
	flow := managerTestFlow{cisn: 4200, sisn: 8200, base: clock.Now()}

	beforeReload := managerE2EFeedDataRecords(t, manager, result, flow)
	if len(beforeReload) != 0 {
		t.Fatalf("frames leaked before delayed key reload: %d", len(beforeReload))
	}
	managerE2EAppendKeyLog(t, path, result.keyLog)
	frames := manager.ReloadKeys()
	if len(frames) < 3 {
		t.Fatalf("ReloadKeys returned %d frames, want synthetic handshake and replayed plaintext", len(frames))
	}
	managerE2EAssertSyntheticHandshake(t, frames, flow.cisn, flow.sisn)

	managerE2EUseHTTPBuild(t)
	apps, sessionID := managerE2ERunRouter(t, frames)
	managerE2EAssertHTTP(t, apps, sessionID, result)
}

func TestManagerE2EKeyWaitTimeoutEncrypted(t *testing.T) {
	result := runRealTLSSession(t, tlsSessionOptions{
		version: tls.VersionTLS12, tls12Suite: tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
	})
	path := writeManagerTestKeylog(t, nil)
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 14, 0, 0, time.UTC)}
	manager := newManagerForTest(t, path, clock, nil)
	flow := managerTestFlow{cisn: 4400, sisn: 8400, base: clock.Now()}

	frames := managerTestProcessAll(t,
		manager,
		newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: flow.cisn, flags: rewriterTCPFlagSYN, ts: flow.base}),
		newManagerTestPacket(t, flow, managerTestFrameSpec{client: false, seq: flow.sisn, ack: flow.cisn + 1, flags: rewriterTCPFlagSYN | rewriterTCPFlagACK, ts: flow.base}),
		newManagerTestPacket(t, flow, managerTestFrameSpec{client: true, seq: flow.cisn + 1, ack: flow.sisn + 1, flags: rewriterTCPFlagACK, ts: flow.base}),
	)
	frames = append(frames, managerE2EFeedDataRecords(t, manager, result, flow)...)
	if len(frames) != 3 {
		t.Fatalf("awaiting-key output = %d frames, want only original handshake", len(frames))
	}

	clock.Advance(11 * time.Second)
	after := newManagerTestPacket(t, flow, managerTestFrameSpec{
		client: true, seq: flow.cisn + 1 + uint32(len(result.clientStream)), ack: flow.sisn + 1 + uint32(len(result.serverStream)),
		flags: rewriterTCPFlagACK, ts: clock.Now(),
	})
	if out := manager.Process(after); len(out) != 0 {
		t.Fatalf("timed-out TLS flow uploaded %d ciphertext frames, want none", len(out))
	}
	stats := manager.Stats()
	if stats.FlowsDropped != 1 {
		t.Fatalf("dropped count = %d, want 1", stats.FlowsDropped)
	}
	if stats.FlowsPassthrough != 0 {
		t.Fatalf("passthrough count = %d, want 0", stats.FlowsPassthrough)
	}

	managerE2EUseHTTPBuild(t)
	apps, _ := managerE2ERunRouter(t, frames)
	for _, app := range apps {
		switch app.(type) {
		case *n.HttpTransport, *n.Http2Transport:
			t.Fatalf("undecryptable TLS flow unexpectedly produced %T", app)
		}
	}
}

// managerE2EReadFullTLS 从 TLS 连接读取恰好 len(want) 个字节。
func managerE2EReadFullTLS(conn *tls.Conn, want []byte) error {
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return fmt.Errorf("TLS application payload mismatch")
	}
	return nil
}

// runManagerE2ETLSExchange 在 net.Pipe 上承载任意应用明文并捕获双向 TLS 密文与 keylog。
func runManagerE2ETLSExchange(
	t *testing.T,
	clientPayload, serverPayload []byte,
) *tlsSessionResult {
	t.Helper()
	certPEM, keyPEM := makeTestCertificate(t)
	certificate, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("load test certificate: %v", err)
	}
	rootPool := x509.NewCertPool()
	if !rootPool.AppendCertsFromPEM(certPEM) {
		t.Fatal("append test certificate to root pool")
	}
	clientRaw, serverRaw := net.Pipe()
	defer clientRaw.Close()
	defer serverRaw.Close()
	tee := &teeServerConn{Conn: serverRaw}
	keyLog := &lockedBuffer{}
	clientConfig := &tls.Config{
		RootCAs:      rootPool,
		ServerName:   testTLSServerName,
		MinVersion:   tls.VersionTLS12,
		MaxVersion:   tls.VersionTLS12,
		CipherSuites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
		KeyLogWriter: keyLog,
	}
	serverConfig := &tls.Config{
		Certificates: []tls.Certificate{certificate},
		MinVersion:   tls.VersionTLS12,
		MaxVersion:   tls.VersionTLS12,
		CipherSuites: []uint16{tls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256},
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		_ = serverRaw.SetDeadline(time.Now().Add(testTLSTimeout))
		conn := tls.Server(tee, serverConfig)
		defer serverRaw.Close()
		if err := conn.Handshake(); err != nil {
			errCh <- fmt.Errorf("server handshake: %w", err)
			return
		}
		if err := managerE2EReadFullTLS(conn, clientPayload); err != nil {
			errCh <- fmt.Errorf("server read h2 payload: %w", err)
			return
		}
		if _, err := conn.Write(serverPayload); err != nil {
			errCh <- fmt.Errorf("server write h2 payload: %w", err)
			return
		}
		errCh <- nil
	}()
	go func() {
		defer wg.Done()
		_ = clientRaw.SetDeadline(time.Now().Add(testTLSTimeout))
		conn := tls.Client(clientRaw, clientConfig)
		defer clientRaw.Close()
		if err := conn.Handshake(); err != nil {
			errCh <- fmt.Errorf("client handshake: %w", err)
			return
		}
		if _, err := conn.Write(clientPayload); err != nil {
			errCh <- fmt.Errorf("client write h2 payload: %w", err)
			return
		}
		got := make([]byte, len(serverPayload))
		if _, err := io.ReadFull(conn, got); err != nil {
			errCh <- fmt.Errorf("client read h2 payload: %w", err)
			return
		}
		if !bytes.Equal(got, serverPayload) {
			errCh <- fmt.Errorf("client h2 response mismatch")
			return
		}
		errCh <- nil
	}()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(testTLSTimeout):
		_ = clientRaw.Close()
		_ = serverRaw.Close()
		t.Fatal("h2 TLS exchange timed out")
	}
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("h2 TLS exchange: %v", err)
		}
	}
	clientStream, serverStream := tee.rawStreams()
	return &tlsSessionResult{
		clientStream: clientStream,
		serverStream: serverStream,
		keyLog:       keyLog.Bytes(),
	}
}

// managerE2EH2Frame 构造 h2 帧头与载荷。
func managerE2EH2Frame(typ, flags uint8, streamID uint32, payload []byte) []byte {
	frame := make([]byte, 9+len(payload))
	frame[0] = byte(len(payload) >> 16)
	frame[1] = byte(len(payload) >> 8)
	frame[2] = byte(len(payload))
	frame[3] = typ
	frame[4] = flags
	binary.BigEndian.PutUint32(frame[5:9], streamID&0x7fffffff)
	copy(frame[9:], payload)
	return frame
}

// managerE2EH2Headers 使用独立 HPACK 编码器构造一个 HEADERS 帧载荷块。
func managerE2EH2Headers(t *testing.T, fields ...hpack.HeaderField) []byte {
	t.Helper()
	var buf bytes.Buffer
	encoder := hpack.NewEncoder(&buf)
	for _, field := range fields {
		if err := encoder.WriteField(field); err != nil {
			t.Fatalf("encode h2 header: %v", err)
		}
	}
	return bytes.Clone(buf.Bytes())
}

func TestManagerE2EH2OverTLS(t *testing.T) {
	const (
		preface        = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
		frameData      = 0x0
		frameHeaders   = 0x1
		frameSettings  = 0x4
		flagEndStream  = 0x1
		flagEndHeaders = 0x4
	)
	requestBody := []byte(`{"name":"tls-h2"}`)
	responseBody := []byte(`{"id":2}`)
	clientPayload := bytes.Join([][]byte{
		[]byte(preface),
		managerE2EH2Frame(frameSettings, 0, 0, nil),
		managerE2EH2Frame(frameHeaders, flagEndHeaders, 1, managerE2EH2Headers(t,
			hpack.HeaderField{Name: ":method", Value: "POST"},
			hpack.HeaderField{Name: ":scheme", Value: "https"},
			hpack.HeaderField{Name: ":authority", Value: "h2-tls.example.test"},
			hpack.HeaderField{Name: ":path", Value: "/tls-h2?page=1"},
			hpack.HeaderField{Name: "content-type", Value: "application/json"},
		)),
		managerE2EH2Frame(frameData, flagEndStream, 1, requestBody),
	}, nil)
	serverPayload := bytes.Join([][]byte{
		managerE2EH2Frame(frameSettings, 0, 0, nil),
		managerE2EH2Frame(frameHeaders, flagEndHeaders, 1, managerE2EH2Headers(t,
			hpack.HeaderField{Name: ":status", Value: "201"},
			hpack.HeaderField{Name: "content-type", Value: "application/json"},
		)),
		managerE2EH2Frame(frameData, flagEndStream, 1, responseBody),
	}, nil)

	result := runManagerE2ETLSExchange(t, clientPayload, serverPayload)
	path := writeManagerSessionKeylog(t, result)
	clock := &managerTestNow{now: time.Date(2026, 12, 10, 10, 13, 0, 0, time.UTC)}
	manager := newManagerForTest(t, path, clock, nil)
	flow := managerTestFlow{cisn: 4300, sisn: 8300, base: clock.Now()}
	frames := managerE2EFeedDataRecords(t, manager, result, flow)
	if len(frames) == 0 {
		t.Fatal("h2 TLS decryption produced no frames")
	}

	apps, _ := managerE2ERunRouter(t, frames)
	var transports []*n.Http2Transport
	for _, app := range apps {
		if transport, ok := app.(*n.Http2Transport); ok {
			transports = append(transports, transport)
		}
	}
	if len(transports) != 1 {
		t.Fatalf("Http2Transport count = %d, want 1 (apps=%d)", len(transports), len(apps))
	}
	transport := transports[0]
	if transport.Method != http.MethodPost || transport.Authority != "h2-tls.example.test" || transport.Path != "/tls-h2" {
		t.Fatalf("unexpected h2 request: %s %s%s", transport.Method, transport.Authority, transport.Path)
	}
	if transport.RspStatusCode != 201 || transport.StreamID != 1 {
		t.Fatalf("unexpected h2 response: status=%d stream=%d", transport.RspStatusCode, transport.StreamID)
	}
	if transport.ReqBodyLength != int64(len(requestBody)) || transport.RspBodyLength != int64(len(responseBody)) {
		t.Fatalf("h2 body lengths = %d/%d, want %d/%d",
			transport.ReqBodyLength, transport.RspBodyLength, len(requestBody), len(responseBody))
	}
}
