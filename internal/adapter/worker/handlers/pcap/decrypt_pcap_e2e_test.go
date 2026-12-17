package pcap

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	"github.com/gopacket/gopacket/pcap"
	"github.com/gopacket/gopacket/pcapgo"
	"go.uber.org/zap"

	"zhongkuisec.com/zhongkui/internal/adapter/capture/decrypt"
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
	// decryptPcapE2ETimeout 限制 transformer 与 Router 的端到端运行时间。
	decryptPcapE2ETimeout = 8 * time.Second
	// decryptPcapTLSTimeout 限制内存 net.Pipe 上的 TLS 握手与 HTTP 交换。
	decryptPcapTLSTimeout = 5 * time.Second
	// decryptPcapNoticeTimeout 缩短无 FIN 会话在 Router 收尾时的等待。
	decryptPcapNoticeTimeout = 60 * time.Millisecond
	// decryptPcapSnapLen 是测试 pcap 的快照长度，与采集侧解密前置条件一致。
	decryptPcapSnapLen = 65535
	// decryptPcapServerName 是测试证书绑定的域名。
	decryptPcapServerName = "pcap-decrypt.example.test"
)

var decryptPcapE2ESource = reporter_v1.ResourceRaw{
	Tenant:  "default",
	Name:    "decrypt-pcap-e2e",
	Version: "v1",
}

// decryptPcapLockedBuffer 支持 TLS keylog 回调并发写入。
type decryptPcapLockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write 追加 keylog 内容。
func (b *decryptPcapLockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// Bytes 返回 keylog 的副本。
func (b *decryptPcapLockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes())
}

// decryptPcapTeeServerConn 捕获服务端从底层连接读写的原始 TLS 字节。
type decryptPcapTeeServerConn struct {
	net.Conn
	mu             sync.Mutex
	clientToServer bytes.Buffer
	serverToClient bytes.Buffer
}

// Read 复制客户端到服务端的原始字节。
func (c *decryptPcapTeeServerConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.mu.Lock()
		_, _ = c.clientToServer.Write(p[:n])
		c.mu.Unlock()
	}
	return n, err
}

// Write 复制服务端到客户端的原始字节。
func (c *decryptPcapTeeServerConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.mu.Lock()
		_, _ = c.serverToClient.Write(p[:n])
		c.mu.Unlock()
	}
	return n, err
}

// rawStreams 返回双向原始 TLS 字节副本。
func (c *decryptPcapTeeServerConn) rawStreams() ([]byte, []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.clientToServer.Bytes()), bytes.Clone(c.serverToClient.Bytes())
}

// decryptPcapTLSResult 保存真实 TLS 会话的密文流、keylog 与预期 HTTP 正文。
type decryptPcapTLSResult struct {
	clientStream []byte
	serverStream []byte
	keyLog       []byte
	requestBody  string
	responseBody string
}

// decryptPcapCertificate 生成仅用于本测试的 ECDSA 自签名证书。
func decryptPcapCertificate(t *testing.T) (certPEM, keyPEM []byte) {
	t.Helper()
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate ECDSA key: %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatalf("generate certificate serial: %v", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: decryptPcapServerName},
		DNSNames:              []string{decryptPcapServerName},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &privateKey.PublicKey, privateKey)
	if err != nil {
		t.Fatalf("create test certificate: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(privateKey)
	if err != nil {
		t.Fatalf("marshal test private key: %v", err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM
}

// runDecryptPcapTLS12Session 在 net.Pipe 上完成一次真实 TLS1.2 GCM HTTP 交换。
func runDecryptPcapTLS12Session(t *testing.T) *decryptPcapTLSResult {
	t.Helper()
	certPEM, keyPEM := decryptPcapCertificate(t)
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
	tee := &decryptPcapTeeServerConn{Conn: serverRaw}
	keyLog := &decryptPcapLockedBuffer{}
	clientConfig := &tls.Config{
		RootCAs:      rootPool,
		ServerName:   decryptPcapServerName,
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

	requestBody := "task-12-2-request-body"
	responseBody := "task-12-2-response-body"
	request := fmt.Sprintf(
		"POST /decrypt-pcap-e2e HTTP/1.1\r\nHost: %s\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: keep-alive\r\n\r\n%s",
		decryptPcapServerName, len(requestBody), requestBody,
	)
	response := fmt.Sprintf(
		"HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: keep-alive\r\n\r\n%s",
		len(responseBody), responseBody,
	)

	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer serverRaw.Close()
		_ = serverRaw.SetDeadline(time.Now().Add(decryptPcapTLSTimeout))
		conn := tls.Server(tee, serverConfig)
		if err := conn.Handshake(); err != nil {
			errCh <- fmt.Errorf("server handshake: %w", err)
			return
		}
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err != nil {
			errCh <- fmt.Errorf("server read request: %w", err)
			return
		}
		body, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			errCh <- fmt.Errorf("server read request body: %w", err)
			return
		}
		if req.Method != http.MethodPost || req.URL.Path != "/decrypt-pcap-e2e" || string(body) != requestBody {
			errCh <- fmt.Errorf("server unexpected request: %s %s body=%q", req.Method, req.URL.Path, body)
			return
		}
		if _, err := io.WriteString(conn, response); err != nil {
			errCh <- fmt.Errorf("server write response: %w", err)
			return
		}
		errCh <- nil
	}()
	go func() {
		defer wg.Done()
		defer clientRaw.Close()
		_ = clientRaw.SetDeadline(time.Now().Add(decryptPcapTLSTimeout))
		conn := tls.Client(clientRaw, clientConfig)
		if err := conn.Handshake(); err != nil {
			errCh <- fmt.Errorf("client handshake: %w", err)
			return
		}
		if _, err := io.WriteString(conn, request); err != nil {
			errCh <- fmt.Errorf("client write request: %w", err)
			return
		}
		rsp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodPost})
		if err != nil {
			errCh <- fmt.Errorf("client read response: %w", err)
			return
		}
		body, err := io.ReadAll(rsp.Body)
		_ = rsp.Body.Close()
		if err != nil {
			errCh <- fmt.Errorf("client read response body: %w", err)
			return
		}
		if rsp.StatusCode != http.StatusOK || string(body) != responseBody {
			errCh <- fmt.Errorf("client unexpected response: status=%d body=%q", rsp.StatusCode, body)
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
	case <-time.After(decryptPcapTLSTimeout):
		_ = clientRaw.Close()
		_ = serverRaw.Close()
		t.Fatal("TLS test session timed out")
	}
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("TLS test session: %v", err)
		}
	}

	clientStream, serverStream := tee.rawStreams()
	if len(clientStream) == 0 || len(serverStream) == 0 {
		t.Fatalf("empty TLS streams: c2s=%d s2c=%d", len(clientStream), len(serverStream))
	}
	return &decryptPcapTLSResult{
		clientStream: clientStream,
		serverStream: serverStream,
		keyLog:       keyLog.Bytes(),
		requestBody:  requestBody,
		responseBody: responseBody,
	}
}

// decryptPcapFlow 保存测试双向流的 ISN 与基准时间。
type decryptPcapFlow struct {
	cisn uint32
	sisn uint32
	base time.Time
}

// decryptPcapFrame 构造 Ethernet/IPv4/TCP 原始帧及其捕获信息。
func decryptPcapFrame(
	t *testing.T,
	flow decryptPcapFlow,
	client bool,
	seq, ack uint32,
	flags uint8,
	payload []byte,
	timestamp time.Time,
) *wire.RawPacket {
	t.Helper()
	srcMAC := net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}
	dstMAC := net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x02}
	srcIP := net.IPv4(192, 0, 2, 10)
	dstIP := net.IPv4(198, 51, 100, 20)
	srcPort := layers.TCPPort(49152)
	dstPort := layers.TCPPort(443)
	if !client {
		srcMAC, dstMAC = dstMAC, srcMAC
		srcIP, dstIP = dstIP, srcIP
		srcPort, dstPort = dstPort, srcPort
	}

	tcpLayer := &layers.TCP{
		SrcPort: srcPort,
		DstPort: dstPort,
		Seq:     seq,
		Ack:     ack,
		Window:  64240,
		SYN:     flags&0x02 != 0,
		PSH:     flags&0x08 != 0,
		ACK:     flags&0x10 != 0,
	}
	ip4 := &layers.IPv4{
		Version:  4,
		IHL:      5,
		TTL:      64,
		Id:       0x1234,
		Protocol: layers.IPProtocolTCP,
		SrcIP:    srcIP,
		DstIP:    dstIP,
	}
	if err := tcpLayer.SetNetworkLayerForChecksum(ip4); err != nil {
		t.Fatalf("set TCP checksum network layer: %v", err)
	}
	eth := &layers.Ethernet{SrcMAC: srcMAC, DstMAC: dstMAC, EthernetType: layers.EthernetTypeIPv4}
	buffer := gopacket.NewSerializeBuffer()
	serializeOpts := gopacket.SerializeOptions{FixLengths: true, ComputeChecksums: true}
	if err := gopacket.SerializeLayers(buffer, serializeOpts, eth, ip4, tcpLayer, gopacket.Payload(payload)); err != nil {
		t.Fatalf("serialize TCP frame: %v", err)
	}
	data := buffer.Bytes()
	return &wire.RawPacket{
		Data: data,
		CaptureInfo: gopacket.CaptureInfo{
			Timestamp:     timestamp,
			CaptureLength: len(data),
			Length:        len(data),
		},
	}
}

// decryptPcapRecordSegments 按 TLS 记录边界切分原始有序字节流。
func decryptPcapRecordSegments(t *testing.T, stream []byte) [][]byte {
	t.Helper()
	var segments [][]byte
	for offset := 0; offset < len(stream); {
		if offset+5 > len(stream) {
			t.Fatalf("trailing partial TLS record header at %d/%d", offset, len(stream))
		}
		length := int(binary.BigEndian.Uint16(stream[offset+3 : offset+5]))
		end := offset + 5 + length
		if end > len(stream) {
			t.Fatalf("TLS record at %d length %d exceeds stream %d", offset, length, len(stream))
		}
		segments = append(segments, stream[offset:end])
		offset = end
	}
	return segments
}

// writeDecryptPcap 将 Manager 输出帧写入标准 libpcap 文件。
func writeDecryptPcap(t *testing.T, path string, frames []*wire.RawPacket) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create pcap: %v", err)
	}
	defer file.Close()
	writer := pcapgo.NewWriter(file)
	if err := writer.WriteFileHeader(decryptPcapSnapLen, layers.LinkTypeEthernet); err != nil {
		t.Fatalf("write pcap header: %v", err)
	}
	for i, frame := range frames {
		if frame == nil {
			t.Fatalf("output frame %d is nil", i)
		}
		if frame.CaptureInfo.CaptureLength != len(frame.Data) || frame.CaptureInfo.Length != len(frame.Data) {
			t.Fatalf("output frame %d has inconsistent capture lengths: capture=%d wire=%d data=%d",
				i, frame.CaptureInfo.CaptureLength, frame.CaptureInfo.Length, len(frame.Data))
		}
		if frame.CaptureInfo.Timestamp.IsZero() {
			t.Fatalf("output frame %d has zero timestamp", i)
		}
		if err := writer.WritePacket(frame.CaptureInfo, frame.Data); err != nil {
			t.Fatalf("write pcap packet %d: %v", i, err)
		}
	}
	if err := file.Close(); err != nil {
		t.Fatalf("close pcap: %v", err)
	}
}

// decryptPcapHTTPBuild 复用生产 HTTP Extract，仅将 Build 的正文改为测试内明文键。
type decryptPcapHTTPBuild struct {
	*detectors.HttpDetector
}

// Build 读取请求和响应正文并构造不依赖 S3 的 HttpTransport。
func (d *decryptPcapHTTPBuild) Build(
	_ context.Context,
	baseMeta *n.BaseMeta,
	streamMeta *detectors.StreamMeta,
	streamIndex uint32,
	clientPayload, serverPayload any,
	_ detectors.BuildTailer,
) (any, error) {
	request, ok := clientPayload.(*http.Request)
	if !ok || request == nil {
		return nil, fmt.Errorf("client payload = %T, want *http.Request", clientPayload)
	}
	response, ok := serverPayload.(*http.Response)
	if !ok || response == nil {
		return nil, fmt.Errorf("server payload = %T, want *http.Response", serverPayload)
	}
	requestBody, err := io.ReadAll(request.Body)
	if err != nil {
		return nil, fmt.Errorf("read request body: %w", err)
	}
	_ = request.Body.Close()
	responseBody, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, fmt.Errorf("read response body: %w", err)
	}
	_ = response.Body.Close()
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
			Method:        models.HTTPMethod(request.Method),
			ReqBody:       serializer.NewS3Crypto(string(requestBody)),
			ReqBodyLength: int64(len(requestBody)),
		},
		HttpResponseBody: n.HttpResponseBody{
			RspBody:       serializer.NewS3Crypto(string(responseBody)),
			RspBodyLength: int64(len(responseBody)),
		},
	}, nil
}

// useDecryptPcapHTTPBuild 临时替换全局 HTTP Build，并在用例结束后恢复原检测器。
func useDecryptPcapHTTPBuild(t *testing.T) {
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
	detectors.RegisterAppProtocolDetectorWithPriority(
		detectors.AppHttp,
		&decryptPcapHTTPBuild{HttpDetector: &detectors.HttpDetector{}},
		priority,
	)
	t.Cleanup(func() {
		detectors.UnregisterAppProtocolDetector(detectors.AppHttp)
		if found {
			detectors.RegisterAppProtocolDetectorWithPriority(old.Protocol, old.Detector, old.Priority)
		}
	})
}

// runDecryptPcapRouter 将 transformer 产物送入现有 Router 并收集全部应用输出。
func runDecryptPcapRouter(
	t *testing.T,
	ctx context.Context,
	packets []*n.PacketIPv4TCP,
) []any {
	t.Helper()
	wg, routerCtx := errgroupx.WithContext(ctx)
	logger := &logging.Logger{SugaredLogger: zap.NewNop().Sugar()}
	srcChan := make(chan *n.PacketIPv4TCP, 128)
	dstChan := make(chan any, 1024)
	var apps []any

	wg.Go(func() error {
		defer close(dstChan)
		router := tcppkg.NewRouter[*n.PacketIPv4TCP](100, 100, decryptPcapNoticeTimeout)
		return router.Run(routerCtx, logger, srcChan, dstChan)
	})
	wg.Go(func() error {
		for app := range dstChan {
			apps = append(apps, app)
		}
		return nil
	})
	for i, packet := range packets {
		select {
		case srcChan <- packet:
		case <-routerCtx.Done():
			close(srcChan)
			_ = wg.Wait()
			t.Fatalf("router canceled before feeding packet %d: %v", i, routerCtx.Err())
		}
	}
	close(srcChan)
	if err := wg.Wait(); err != nil {
		t.Fatalf("router pipeline: %v", err)
	}
	if ctx.Err() == context.DeadlineExceeded {
		t.Fatal("router pipeline exceeded timeout")
	}
	return apps
}

func TestDecryptPcapHTTP11OverTLS12GCM(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), decryptPcapE2ETimeout)
	defer cancel()
	useDecryptPcapHTTPBuild(t)
	result := runDecryptPcapTLS12Session(t)

	keylogPath := filepath.Join(t.TempDir(), "tls-keylog.txt")
	if err := os.WriteFile(keylogPath, result.keyLog, 0o600); err != nil {
		t.Fatalf("write keylog: %v", err)
	}
	base := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	manager, err := decrypt.NewManager(decrypt.ManagerConfig{
		KeyLogPath:      keylogPath,
		LinkType:        layers.LinkTypeEthernet,
		MaxFlows:        16,
		MaxPendingBytes: 4 << 20,
		KeyWaitTimeout:  10 * time.Second,
		IdleTimeout:     30 * time.Second,
		Now:             func() time.Time { return base },
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(manager.Close)

	flow := decryptPcapFlow{cisn: 3100, sisn: 7100, base: base}
	var frames []*wire.RawPacket
	process := func(packet *wire.RawPacket) {
		frames = append(frames, manager.Process(packet)...)
	}
	process(decryptPcapFrame(t, flow, true, flow.cisn, 0, 0x02, nil, base))
	process(decryptPcapFrame(t, flow, false, flow.sisn, flow.cisn+1, 0x02|0x10, nil, base))
	process(decryptPcapFrame(t, flow, true, flow.cisn+1, flow.sisn+1, 0x10, nil, base))

	c2s := decryptPcapRecordSegments(t, result.clientStream)
	s2c := decryptPcapRecordSegments(t, result.serverStream)
	seqC, seqS := flow.cisn+1, flow.sisn+1
	feedIndex := 0
	feed := func(client bool, payload []byte, seq, ack *uint32) {
		timestamp := base.Add(time.Duration(feedIndex) * time.Millisecond)
		feedIndex++
		packet := decryptPcapFrame(t, flow, client, *seq, *ack, 0x08|0x10, payload, timestamp)
		process(packet)
		*seq += uint32(len(payload))
	}
	for i := 0; i < max(len(c2s), len(s2c)); i++ {
		if i < len(c2s) {
			feed(true, c2s[i], &seqC, &seqS)
		}
		if i < len(s2c) {
			feed(false, s2c[i], &seqS, &seqC)
		}
	}
	stats := manager.Stats()
	if stats.FlowsDecrypting != 1 || stats.RecordsDecrypted == 0 || stats.PlaintextBytes == 0 {
		t.Fatalf("unexpected decrypt stats: %+v", stats)
	}
	if len(frames) <= 3 {
		t.Fatalf("Manager output only %d frames, want handshake and plaintext data", len(frames))
	}

	pcapPath := filepath.Join(t.TempDir(), "decrypted-http.pcap")
	writeDecryptPcap(t, pcapPath, frames)

	file, err := os.Open(pcapPath)
	if err != nil {
		t.Fatalf("open pcap: %v", err)
	}
	defer file.Close()
	handle, err := pcap.OpenOfflineFile(file)
	if err != nil {
		t.Fatalf("OpenOfflineFile: %v", err)
	}
	defer handle.Close()
	linkType := handle.LinkType()
	if linkType != layers.LinkTypeEthernet {
		t.Fatalf("pcap link type = %v, want Ethernet", linkType)
	}
	if snapLen := handle.SnapLen(); snapLen != decryptPcapSnapLen {
		t.Fatalf("pcap snaplen = %d, want %d", snapLen, decryptPcapSnapLen)
	}

	sessionID := serializer.NewHexUUIDv4()
	packetSource := gopacket.NewPacketSource(handle, linkType)
	models := make([]*n.PacketIPv4TCP, 0, len(frames))
	packetCount := 0
	for packet := range packetSource.Packets() {
		if packet == nil || len(packet.Data()) == 0 {
			continue
		}
		packetCount++
		item := &PcapItem{
			SessionID: sessionID,
			Source:    decryptPcapE2ESource,
			LinkType:  linkType,
			Packet:    packet,
		}
		transformed, err := TransFromPacketToModel(ctx, item)
		if err != nil {
			t.Fatalf("TransFromPacketToModel packet %d: %v", packetCount, err)
		}
		model, ok := transformed.(*n.PacketIPv4TCP)
		if !ok {
			t.Fatalf("transformed packet %d = %T, want *PacketIPv4TCP", packetCount, transformed)
		}
		if model.SessionID != sessionID || model.Tenant != decryptPcapE2ESource.Tenant ||
			model.Capture != decryptPcapE2ESource.Name || model.Version != decryptPcapE2ESource.Version {
			t.Fatalf("packet %d metadata = %v/%v/%v session=%v",
				packetCount, model.Tenant, model.Capture, model.Version, model.SessionID)
		}
		models = append(models, model)
	}
	if packetCount != len(frames) || len(models) != len(frames) {
		t.Fatalf("pcap round-trip packets=%d models=%d, want %d", packetCount, len(models), len(frames))
	}

	apps := runDecryptPcapRouter(t, ctx, models)
	var transports []*n.HttpTransport
	for _, app := range apps {
		if transport, ok := app.(*n.HttpTransport); ok {
			transports = append(transports, transport)
		}
	}
	if len(transports) != 1 {
		t.Fatalf("HttpTransport count = %d, want 1 (apps=%d)", len(transports), len(apps))
	}
	transport := transports[0]
	if transport.SessionID != sessionID {
		t.Fatalf("HttpTransport session = %v, want %v", transport.SessionID, sessionID)
	}
	if transport.Method != http.MethodPost || transport.Path != "/decrypt-pcap-e2e" {
		t.Fatalf("request = %s %s, want POST /decrypt-pcap-e2e", transport.Method, transport.Path)
	}
	if transport.RspStatusCode != http.StatusOK {
		t.Fatalf("response status = %d, want 200", transport.RspStatusCode)
	}
	if got := transport.ReqBody.Key(); got != result.requestBody {
		t.Fatalf("request body = %q, want %q", got, result.requestBody)
	}
	if got := transport.RspBody.Key(); got != result.responseBody {
		t.Fatalf("response body = %q, want %q", got, result.responseBody)
	}
	if transport.ReqBodyLength != int64(len(result.requestBody)) ||
		transport.RspBodyLength != int64(len(result.responseBody)) {
		t.Fatalf("body lengths = %d/%d, want %d/%d",
			transport.ReqBodyLength, transport.RspBodyLength, len(result.requestBody), len(result.responseBody))
	}
}
