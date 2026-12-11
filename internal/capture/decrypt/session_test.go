package decrypt

import (
	"bufio"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

const (
	// testTLSServerName 是测试证书绑定的虚拟域名。
	testTLSServerName = "example.test"
	// testTLSTimeout 限制 net.Pipe 握手和读写，避免测试异常时永久阻塞。
	testTLSTimeout = 10 * time.Second
)

// lockedBuffer 是可被 TLS keylog 回调并发写入的缓冲区。
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write 追加一段 keylog 文本。
func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// Bytes 返回当前缓冲区的副本。
func (b *lockedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.Clone(b.buf.Bytes())
}

// teeServerConn 记录服务端从底层连接读取和写入的全部原始 TLS 字节。
type teeServerConn struct {
	net.Conn
	// mu 保护两个捕获缓冲区。
	mu sync.Mutex
	// clientToServer 保存 Read 得到的客户端发送字节。
	clientToServer bytes.Buffer
	// serverToClient 保存 Write 发出的服务端字节。
	serverToClient bytes.Buffer
}

// Read 读取底层连接并复制客户端方向原始字节。
func (c *teeServerConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.mu.Lock()
		_, _ = c.clientToServer.Write(p[:n])
		c.mu.Unlock()
	}
	return n, err
}

// Write 写入底层连接并复制服务端方向原始字节。
func (c *teeServerConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.mu.Lock()
		_, _ = c.serverToClient.Write(p[:n])
		c.mu.Unlock()
	}
	return n, err
}

// rawStreams 返回两个方向捕获字节的独立副本。
func (c *teeServerConn) rawStreams() (clientToServer, serverToClient []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.clientToServer.Bytes()), bytes.Clone(c.serverToClient.Bytes())
}

// tlsSessionOptions 指定一次真实 TLS 测试会话的版本与套件。
type tlsSessionOptions struct {
	// version 是强制的 TLS 版本。
	version uint16
	// tls12Suite 是 TLS1.0~1.2 强制套件；TLS1.3 不使用该字段。
	tls12Suite uint16
	// serverCurves 是服务端支持的曲线偏好；设置后可用于触发 HelloRetryRequest。
	serverCurves []tls.CurveID
	// useTCP 表示使用本地 TCP 连接而不是无缓冲 net.Pipe。
	// TLS1.3 HelloRetryRequest 会让双方同时写入，在 net.Pipe 上会互相阻塞。
	useTCP bool
}

// tlsSessionResult 保存真实会话的原始字节、keylog 和协商状态。
type tlsSessionResult struct {
	// clientStream 是客户端到服务端的原始有序字节。
	clientStream []byte
	// serverStream 是服务端到客户端的原始有序字节。
	serverStream []byte
	// keyLog 是客户端 KeyLogWriter 写出的 NSS keylog。
	keyLog []byte
	// negotiated 是客户端连接的协商状态。
	negotiated tls.ConnectionState
	// requests 是依次发送的完整 HTTP 请求原始字节。
	requests []string
	// responses 是依次返回的完整 HTTP 响应原始字节。
	responses []string
	// requestBodies 是每个请求预期携带的正文。
	requestBodies []string
	// responseBodies 是每个响应预期携带的正文。
	responseBodies []string
}

// runRealTLSSession 在 net.Pipe 上完成两次 HTTP POST 请求/响应并捕获双向 TLS 记录。
func runRealTLSSession(t *testing.T, opts tlsSessionOptions) *tlsSessionResult {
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

	clientRaw, serverRaw, err := openTestConnPair(opts.useTCP)
	if err != nil {
		t.Fatalf("open test connection pair: %v", err)
	}
	defer func() { _ = clientRaw.Close() }()
	defer func() { _ = serverRaw.Close() }()
	tee := &teeServerConn{Conn: serverRaw}
	keyLog := &lockedBuffer{}

	clientConfig := &tls.Config{
		RootCAs:      rootPool,
		ServerName:   testTLSServerName,
		MinVersion:   opts.version,
		MaxVersion:   opts.version,
		KeyLogWriter: keyLog,
	}
	serverConfig := &tls.Config{
		Certificates: []tls.Certificate{certificate},
		MinVersion:   opts.version,
		MaxVersion:   opts.version,
	}
	if opts.version != tls.VersionTLS13 {
		if opts.tls12Suite == 0 {
			t.Fatal("TLS1.0~1.2 test requires a forced cipher suite")
		}
		clientConfig.CipherSuites = []uint16{opts.tls12Suite}
		serverConfig.CipherSuites = []uint16{opts.tls12Suite}
	}
	if len(opts.serverCurves) > 0 {
		serverConfig.CurvePreferences = opts.serverCurves
	}

	requestBodies := []string{
		"first request body",
		"second:" + string(bytes.Repeat([]byte("0123456789"), 2048)),
	}
	responseBodies := []string{
		"first response body",
		"response:" + string(bytes.Repeat([]byte("abcdefghij"), 2048)),
	}
	requests := make([]string, 0, len(requestBodies))
	responses := make([]string, 0, len(responseBodies))
	for _, body := range requestBodies {
		requests = append(requests, fmt.Sprintf(
			"POST /capture-test HTTP/1.1\r\nHost: %s\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: keep-alive\r\n\r\n%s",
			testTLSServerName, len(body), body,
		))
	}
	for _, body := range responseBodies {
		responses = append(responses, fmt.Sprintf(
			"HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: keep-alive\r\n\r\n%s",
			len(body), body,
		))
	}

	var (
		wg          sync.WaitGroup
		clientState tls.ConnectionState
	)
	errCh := make(chan error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errCh <- serveTestTLS(tee, serverConfig, requests, responses, requestBodies)
	}()
	go func() {
		defer wg.Done()
		state, err := clientTestTLS(clientRaw, clientConfig, requests, responseBodies)
		clientState = state
		errCh <- err
	}()

	waitDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(testTLSTimeout):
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
		t.Fatalf("empty captured streams: c2s=%d s2c=%d", len(clientStream), len(serverStream))
	}
	return &tlsSessionResult{
		clientStream:   clientStream,
		serverStream:   serverStream,
		keyLog:         keyLog.Bytes(),
		negotiated:     clientState,
		requests:       requests,
		responses:      responses,
		requestBodies:  requestBodies,
		responseBodies: responseBodies,
	}
}

// serveTestTLS 执行服务端握手、读取并校验两次请求，再返回对应原始响应。
func serveTestTLS(raw net.Conn, config *tls.Config, requests, responses, requestBodies []string) error {
	_ = raw.SetDeadline(time.Now().Add(testTLSTimeout))
	conn := tls.Server(raw, config)
	// 测试不需要发送 close_notify；直接关闭底层同步连接，避免对端停止读取时等待。
	defer func() { _ = raw.Close() }()
	if err := conn.Handshake(); err != nil {
		return fmt.Errorf("server handshake: %w", err)
	}

	reader := bufio.NewReader(conn)
	for i := range requests {
		req, err := http.ReadRequest(reader)
		if err != nil {
			return fmt.Errorf("server read request %d: %w", i, err)
		}
		body, err := io.ReadAll(req.Body)
		_ = req.Body.Close()
		if err != nil {
			return fmt.Errorf("server read request body %d: %w", i, err)
		}
		if req.Method != http.MethodPost || req.URL.Path != "/capture-test" {
			return fmt.Errorf("server request %d unexpected method/path %s %s", i, req.Method, req.URL.Path)
		}
		if string(body) != requestBodies[i] {
			return fmt.Errorf("server request %d body length/content mismatch: got %d want %d", i, len(body), len(requestBodies[i]))
		}
		if _, err := conn.Write([]byte(responses[i])); err != nil {
			return fmt.Errorf("server write response %d: %w", i, err)
		}
	}
	return nil
}

// clientTestTLS 执行客户端握手、发送请求并校验响应正文。
func clientTestTLS(raw net.Conn, config *tls.Config, requests, responseBodies []string) (tls.ConnectionState, error) {
	_ = raw.SetDeadline(time.Now().Add(testTLSTimeout))
	conn := tls.Client(raw, config)
	defer func() { _ = raw.Close() }()
	if err := conn.Handshake(); err != nil {
		return tls.ConnectionState{}, fmt.Errorf("client handshake: %w", err)
	}
	state := conn.ConnectionState()

	reader := bufio.NewReader(conn)
	for i, request := range requests {
		if _, err := io.WriteString(conn, request); err != nil {
			return state, fmt.Errorf("client write request %d: %w", i, err)
		}
		response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodPost})
		if err != nil {
			return state, fmt.Errorf("client read response %d: %w", i, err)
		}
		body, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			return state, fmt.Errorf("client read response body %d: %w", i, err)
		}
		if response.StatusCode != http.StatusOK || string(body) != responseBodies[i] {
			return state, fmt.Errorf("client response %d mismatch: status=%d bodyLen=%d want=%d", i, response.StatusCode, len(body), len(responseBodies[i]))
		}
	}
	return state, nil
}

// makeTestCertificate 生成只用于本机测试的 ECDSA 自签名证书与 PEM 私钥。
func makeTestCertificate(t *testing.T) (certPEM, keyPEM []byte) {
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
		Subject:               pkix.Name{CommonName: testTLSServerName},
		DNSNames:              []string{testTLSServerName},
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

// decodeSessionRecords 探测并创建解码器，然后按方向消费全部原始记录。
func decodeSessionRecords(t *testing.T, result *tlsSessionResult, keys *KeyLog) (clientPlain, serverPlain []byte, err error) {
	t.Helper()
	info, err := probeTLSHandshake(result.clientStream, result.serverStream)
	if err != nil {
		return nil, nil, fmt.Errorf("probe handshake: %w", err)
	}
	decoder, err := newTLSDecoder(info, keys)
	if err != nil {
		return nil, nil, fmt.Errorf("new decoder: %w", err)
	}
	clientPlain, err = decodeDirectionRecords(decoder, true, result.clientStream)
	if err != nil {
		return nil, nil, fmt.Errorf("decode client direction: %w", err)
	}
	serverPlain, err = decodeDirectionRecords(decoder, false, result.serverStream)
	if err != nil {
		return nil, nil, fmt.Errorf("decode server direction: %w", err)
	}
	return clientPlain, serverPlain, nil
}

// decodeDirectionRecords 用 recordFramer 分帧并逐条送入解码器，拼接全部应用明文。
func decodeDirectionRecords(decoder *tlsDecoder, c2s bool, raw []byte) ([]byte, error) {
	var plaintext bytes.Buffer
	framer := newRecordFramer(0)
	err := framer.push(raw, time.Time{}, func(rec tlsRecord) error {
		plain, err := decoder.decryptRecord(c2s, rec)
		if err != nil {
			return err
		}
		if len(plain) > 0 {
			_, _ = plaintext.Write(plain)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return plaintext.Bytes(), nil
}

// cloneKeyLogWithoutLabel 复制 keylog 索引并删除指定 TLS1.3 标签，用于构造缺密钥场景。
func cloneKeyLogWithoutLabel(keys *KeyLog, label string) *KeyLog {
	clone := newKeyLog()
	for random, secret := range keys.masterSecrets {
		clone.masterSecrets[random] = bytes.Clone(secret)
	}
	for key, secret := range keys.trafficSecrets {
		if key.label == label {
			continue
		}
		clone.trafficSecrets[key] = bytes.Clone(secret)
	}
	return clone
}

// openTestConnPair 创建一条用于 TLS 会话的双向连接。
// useTCP 为 false 时使用 net.Pipe；为 true 时使用本地 TCP，避免 HRR 场景下的
// 无缓冲同步写互相阻塞。
func openTestConnPair(useTCP bool) (client net.Conn, server net.Conn, err error) {
	if !useTCP {
		client, server = net.Pipe()
		return client, server, nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = listener.Close() }()

	accepted := make(chan net.Conn, 1)
	acceptErr := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			acceptErr <- err
			return
		}
		accepted <- conn
	}()
	client, err = net.Dial("tcp", listener.Addr().String())
	if err != nil {
		return nil, nil, err
	}
	select {
	case server = <-accepted:
		return client, server, nil
	case err := <-acceptErr:
		_ = client.Close()
		return nil, nil, err
	}
}
