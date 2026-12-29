package detectors

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"golang.org/x/net/http2/hpack"
	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// h2SettingPair 是测试用 SETTINGS 参数对。
type h2SettingPair struct {
	// id SETTINGS 参数标识
	id uint16
	// value 参数取值
	value uint32
}

// h2TestConn 是一条测试用 h2 连接：持有会话、双向可追加缓冲区与偏移/时序查询闭包。
type h2TestConn struct {
	// t 测试上下文
	t *testing.T
	// clientBuf 客户端→服务端方向的字节缓冲
	clientBuf *bytes.Buffer
	// serverBuf 服务端→客户端方向的字节缓冲
	serverBuf *bytes.Buffer
	// clientReader 客户端方向的 bufio 读取器
	clientReader *bufio.Reader
	// serverReader 服务端方向的 bufio 读取器
	serverReader *bufio.Reader
	// session h2 连接级解析会话
	session ConnectionDetector
	// clientTotal 客户端方向已写入的总字节数
	clientTotal int
	// serverTotal 服务端方向已写入的总字节数
	serverTotal int
}

// newH2TestConn 创建一条测试用 h2 连接；withTiming 为 true 时注入可对齐的捕获时间闭包。
func newH2TestConn(t *testing.T, limits H2Limits, withTiming bool) *h2TestConn {
	t.Helper()
	conn := &h2TestConn{
		t:            t,
		clientBuf:    &bytes.Buffer{},
		serverBuf:    &bytes.Buffer{},
		clientReader: nil,
		serverReader: nil,
	}
	conn.clientReader = bufio.NewReaderSize(conn.clientBuf, 64*1024)
	conn.serverReader = bufio.NewReaderSize(conn.serverBuf, 64*1024)
	meta := &StreamMeta{
		// 已消费偏移 = 已写入字节 - 底层剩余 - bufio 滞留，口径与 Side.ConsumedOffset 一致
		Offset: func(c2s bool) uint64 {
			if c2s {
				return uint64(conn.clientTotal - conn.clientBuf.Len() - conn.clientReader.Buffered())
			}
			return uint64(conn.serverTotal - conn.serverBuf.Len() - conn.serverReader.Buffered())
		},
		TimestampAt: func(c2s bool, offset uint64) (time.Time, bool) {
			if !withTiming {
				return time.Time{}, false
			}
			// 以偏移纳秒作为捕获时间，便于断言帧起始偏移与时序的对应关系
			return time.Unix(0, int64(offset)), true
		},
	}
	conn.session = NewH2DetectorWithLimits(limits).NewSession(conn.clientReader, conn.serverReader, meta)
	return conn
}

// writeClient 向客户端方向写入字节。
func (c *h2TestConn) writeClient(data []byte) {
	c.clientTotal += len(data)
	_, _ = c.clientBuf.Write(data)
}

// writeServer 向服务端方向写入字节。
func (c *h2TestConn) writeServer(data []byte) {
	c.serverTotal += len(data)
	_, _ = c.serverBuf.Write(data)
}

// primeReader 触发一次底层填充，模拟重组器在进入提取前用 peekAll 把数据拉入 bufio 缓冲。
// 同时把 bufio 中已有的字节与底层缓冲剩余字节一起 Peek 出来，使多次 extract 之间
// 新写入的数据也能在下一轮进入 bufio（解析器只消费已到达 bufio 的字节，不会阻塞读取）。
func (c *h2TestConn) primeReader(reader *bufio.Reader, underlying *bytes.Buffer) {
	want := reader.Buffered() + underlying.Len()
	if want == 0 {
		return
	}
	_, _ = reader.Peek(want)
}

// extract 触发一次批量提取并把产出转换为中间载荷。
func (c *h2TestConn) extract() ([]*H2StreamPayload, error) {
	c.t.Helper()
	c.primeReader(c.clientReader, c.clientBuf)
	c.primeReader(c.serverReader, c.serverBuf)
	items, err := c.session.ExtractBatch(context.Background(), c.clientReader, c.serverReader)
	payloads := make([]*H2StreamPayload, 0, len(items))
	for _, item := range items {
		payload, ok := item.ClientPayload.(*H2StreamPayload)
		if !ok {
			c.t.Fatalf("batch item payload is not *H2StreamPayload: %T", item.ClientPayload)
		}
		payloads = append(payloads, payload)
	}
	return payloads, err
}

// h2EncodeFrame 构造一个完整帧（9 字节帧头 + 载荷）。
func h2EncodeFrame(typ, flags uint8, streamID uint32, payload []byte) []byte {
	frame := make([]byte, h2FrameHeaderLen+len(payload))
	length := len(payload)
	frame[0] = byte(length >> 16)
	frame[1] = byte(length >> 8)
	frame[2] = byte(length)
	frame[3] = typ
	frame[4] = flags
	binary.BigEndian.PutUint32(frame[5:], streamID&0x7fffffff)
	copy(frame[h2FrameHeaderLen:], payload)
	return frame
}

// h2SettingsPayload 把参数对编码为 SETTINGS 帧载荷。
func h2SettingsPayload(pairs ...h2SettingPair) []byte {
	payload := make([]byte, 0, len(pairs)*6)
	for _, pair := range pairs {
		payload = append(payload, byte(pair.id>>8), byte(pair.id))
		var value [4]byte
		binary.BigEndian.PutUint32(value[:], pair.value)
		payload = append(payload, value[:]...)
	}
	return payload
}

// h2HeaderEncoder 包装 HPACK 编码器，多次编码共用同一动态表（用于验证动态表复用）。
type h2HeaderEncoder struct {
	// buf 编码输出缓冲
	buf bytes.Buffer
	// encoder HPACK 编码器
	encoder *hpack.Encoder
}

// newH2HeaderEncoder 创建头块编码器。
func newH2HeaderEncoder() *h2HeaderEncoder {
	encoder := &h2HeaderEncoder{}
	encoder.encoder = hpack.NewEncoder(&encoder.buf)
	return encoder
}

// encode 把键值对编码为一个头块，返回该头块字节。
func (e *h2HeaderEncoder) encode(pairs ...[2]string) []byte {
	e.buf.Reset()
	for _, pair := range pairs {
		if err := e.encoder.WriteField(hpack.HeaderField{Name: pair[0], Value: pair[1]}); err != nil {
			panic("hpack encode failed")
		}
	}
	return append([]byte(nil), e.buf.Bytes()...)
}

// h2PayloadByID 把产出按流标识归集，便于断言交错流。
func h2PayloadByID(t *testing.T, payloads []*H2StreamPayload) map[uint32]*H2StreamPayload {
	t.Helper()
	byID := make(map[uint32]*H2StreamPayload, len(payloads))
	for _, payload := range payloads {
		byID[payload.StreamID] = payload
	}
	return byID
}

// TestH2DetectorDetect 验证连接前言的识别口径：完整前言与严格前缀都命中，其他内容不命中。
func TestH2DetectorDetect(t *testing.T) {
	Convey("Test H2Detector.Detect", t, func() {
		detector := NewH2Detector()

		Convey("Should match complete preface", func() {
			ok, err := detector.Detect(context.Background(), []byte(h2Preface), true)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
		})

		Convey("Should match preface prefix", func() {
			ok, err := detector.Detect(context.Background(), []byte(h2Preface[:12]), true)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
		})

		Convey("Should ignore bytes after preface", func() {
			trailing := append([]byte(h2Preface), h2EncodeFrame(h2FrameSettings, 0, 0, nil)...)
			ok, err := detector.Detect(context.Background(), trailing, true)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
		})

		Convey("Should match h2c upgrade request", func() {
			ok, err := detector.Detect(context.Background(), h2UpgradeRequestBytes(), true)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
		})

		Convey("Should match fragmented h2c upgrade request", func() {
			// 仅收到请求行与连接级升级头，头部尚未收全
			partial := []byte("GET /robots.txt HTTP/1.1\r\nHost: nghttp2.org\r\nConnection: Upgrade\r\nUpgrade: h2c\r\n")
			ok, err := detector.Detect(context.Background(), partial, true)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
		})

		Convey("Should not match non-h2c upgrades", func() {
			for _, peek := range [][]byte{
				[]byte("GET / HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n"),
				[]byte("GET / HTTP/1.1\r\nHost: x\r\nUpgrade: h2c\r\n\r\n"),
				[]byte("GET / HTTP/1.1\r\nHost: x\r\nConnection: keep-alive\r\nUpgrade: h2c\r\n\r\n"),
				[]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"),
			} {
				ok, err := detector.Detect(context.Background(), peek, true)
				So(err, ShouldBeNil)
				So(ok, ShouldBeFalse)
			}
		})

		Convey("Should not match other protocols", func() {
			for _, peek := range [][]byte{
				nil,
				[]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"),
				[]byte("HTTP/1.1 200 OK\r\n\r\n"),
				{0x16, 0x03, 0x01, 0x00, 0x2f},
				[]byte("PRI * HTTP/1.1\r\n\r\nSM\r\n\r\n"),
			} {
				ok, err := detector.Detect(context.Background(), peek, false)
				So(err, ShouldBeNil)
				So(ok, ShouldBeFalse)
			}
		})
	})
}

// TestH2PrefaceFragmented 验证前言分片到达时先返回数据不足、补齐后正常解析。
func TestH2PrefaceFragmented(t *testing.T) {
	Convey("Test h2 preface arrives in fragments", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		conn.writeClient([]byte(h2Preface[:12]))

		_, err := conn.extract()
		So(errors.Is(err, ErrDataIncomplete), ShouldBeTrue)

		// 补齐前言，并给出一个完整的单流交换
		conn.writeClient([]byte(h2Preface[12:]))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
			newH2HeaderEncoder().encode(
				[2]string{":method", "GET"},
				[2]string{":path", "/"},
			)))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
			newH2HeaderEncoder().encode([2]string{":status", "204"})))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 1)
		So(payloads[0].Method, ShouldEqual, "GET")
		So(payloads[0].RspStatusCode, ShouldEqual, 204)
	})
}

// TestH2SingleExchange 验证单个请求/响应的完整成形：伪头映射、URL 重建、有序头、正文与时序。
func TestH2SingleExchange(t *testing.T) {
	Convey("Test h2 single request/response", t, func() {
		conn := newH2TestConn(t, H2Limits{}, true)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		reqHeaders := clientEncoder.encode(
			[2]string{":method", "GET"},
			[2]string{":scheme", "https"},
			[2]string{":authority", "example.com"},
			[2]string{":path", "/static/app.js?v=1&v=2"},
			[2]string{"user-agent", "h2-test"},
			[2]string{"x-dup", "1"},
			[2]string{"x-dup", "2"},
		)
		rspHeaders := serverEncoder.encode(
			[2]string{":status", "200"},
			[2]string{"content-type", "text/plain"},
		)

		clientSettings := h2EncodeFrame(h2FrameSettings, 0, 0, h2SettingsPayload(
			h2SettingPair{h2SettingHeaderTableSize, 4096},
			h2SettingPair{h2SettingMaxFrameSize, 16384},
			h2SettingPair{h2SettingEnablePush, 1},
		))
		reqFrame := h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1, reqHeaders)
		serverSettings := h2EncodeFrame(h2FrameSettings, h2FlagAck, 0, nil)
		rspFrame := h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, rspHeaders)
		rspData := h2EncodeFrame(h2FrameData, h2FlagEndStream, 1, []byte("hello"))

		conn.writeClient([]byte(h2Preface))
		conn.writeClient(clientSettings)
		conn.writeClient(reqFrame)
		conn.writeServer(serverSettings)
		conn.writeServer(rspFrame)
		conn.writeServer(rspData)

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 1)
		payload := payloads[0]

		So(payload.StreamID, ShouldEqual, 1)
		So(payload.IsPush, ShouldBeFalse)
		So(payload.ParentStreamID, ShouldEqual, 0)
		So(payload.Method, ShouldEqual, "GET")
		So(payload.Scheme, ShouldEqual, "https")
		So(payload.Authority, ShouldEqual, "example.com")
		So(payload.Path, ShouldEqual, "/static/app.js")
		So(payload.URL, ShouldEqual, "https://example.com/static/app.js?v=1&v=2")
		So(payload.Queries, ShouldEqual, `{"v":["1","2"]}`)
		So(payload.FileExt, ShouldEqual, "js")
		So(payload.RspStatusCode, ShouldEqual, 200)
		So(payload.ReqEndStream, ShouldBeTrue)
		So(payload.RspEndStream, ShouldBeTrue)
		So(payload.ReqHeaders, ShouldResemble, []H2Header{
			{Name: "user-agent", Value: "h2-test"},
			{Name: "x-dup", Value: "1"},
			{Name: "x-dup", Value: "2"},
		})
		So(payload.RspHeaders, ShouldResemble, []H2Header{{Name: "content-type", Value: "text/plain"}})
		So(string(payload.RspBody), ShouldEqual, "hello")
		So(payload.RspBodyLength, ShouldEqual, uint64(5))
		So(payload.RspBodyTruncated, ShouldBeFalse)
		So(payload.ReqBodyLength, ShouldEqual, uint64(0))
		So(payload.ClientSettings["HEADER_TABLE_SIZE"], ShouldResemble, []uint32{4096})
		So(payload.ClientSettings["MAX_FRAME_SIZE"], ShouldResemble, []uint32{16384})
		So(payload.ClientSettings["ENABLE_PUSH"], ShouldResemble, []uint32{1})

		// 帧时序：帧起始偏移来自 StreamMeta.Offset，捕获时间按偏移返回，可精确对齐
		So(payload.TimingValid, ShouldBeTrue)
		// 客户端首帧是 SETTINGS，请求头帧紧随其后
		So(payload.ReqStart.UnixNano(), ShouldEqual, int64(h2PrefaceLength+len(clientSettings)))
		So(payload.ReqEnd.UnixNano(), ShouldEqual, int64(h2PrefaceLength+len(clientSettings)+len(reqFrame)-1))
		So(payload.RspStart.UnixNano(), ShouldEqual, int64(len(serverSettings)))
		So(payload.RspEnd.UnixNano(), ShouldEqual, int64(len(serverSettings)+len(rspFrame)+len(rspData)-1))
		So(payload.DataFrameCount, ShouldEqual, 1)
		So(payload.FrameCount, ShouldEqual, 3)
	})
}

// TestH2InterleavedStreams 验证同一连接上多条流的帧交错到达时互不串扰。
func TestH2InterleavedStreams(t *testing.T) {
	Convey("Test h2 interleaved streams", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		conn.writeClient([]byte(h2Preface))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, clientEncoder.encode(
			[2]string{":method", "POST"},
			[2]string{":path", "/a"},
		)))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 3, clientEncoder.encode(
			[2]string{":method", "POST"},
			[2]string{":path", "/b"},
		)))
		conn.writeClient(h2EncodeFrame(h2FrameData, 0, 1, []byte("a1")))
		conn.writeClient(h2EncodeFrame(h2FrameData, h2FlagEndStream, 3, []byte("b1")))
		conn.writeClient(h2EncodeFrame(h2FrameData, h2FlagEndStream, 1, []byte("a2")))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, serverEncoder.encode(
			[2]string{":status", "200"},
		)))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 3, serverEncoder.encode(
			[2]string{":status", "500"},
		)))
		conn.writeServer(h2EncodeFrame(h2FrameData, h2FlagEndStream, 3, []byte("x3")))
		conn.writeServer(h2EncodeFrame(h2FrameData, h2FlagEndStream, 1, []byte("y1")))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 2)

		byID := h2PayloadByID(t, payloads)
		So(byID[1], ShouldNotBeNil)
		So(byID[3], ShouldNotBeNil)
		So(string(byID[1].ReqBody), ShouldEqual, "a1a2")
		So(string(byID[1].RspBody), ShouldEqual, "y1")
		So(byID[1].Path, ShouldEqual, "/a")
		So(byID[3].Path, ShouldEqual, "/b")
		So(string(byID[3].ReqBody), ShouldEqual, "b1")
		So(string(byID[3].RspBody), ShouldEqual, "x3")
		So(byID[3].RspStatusCode, ShouldEqual, 500)
	})
}

// TestH2Continuation 验证 HEADERS 与 CONTINUATION 拼接后才解码头块。
func TestH2Continuation(t *testing.T) {
	Convey("Test h2 header block continuation", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		reqBlock := clientEncoder.encode(
			[2]string{":method", "GET"},
			[2]string{":path", "/continued"},
			[2]string{"x-large", "0123456789"},
		)
		rspBlock := serverEncoder.encode(
			[2]string{":status", "200"},
			[2]string{"content-type", "text/plain"},
		)

		conn.writeClient([]byte(h2Preface))
		// 请求头块拆成 HEADERS + 两段 CONTINUATION
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndStream, 1, reqBlock[:4]))
		conn.writeClient(h2EncodeFrame(h2FrameContinuation, 0, 1, reqBlock[4:8]))
		conn.writeClient(h2EncodeFrame(h2FrameContinuation, h2FlagEndHeaders, 1, reqBlock[8:]))
		// 响应头块拆成 HEADERS + CONTINUATION（END_STREAM 只能出现在 HEADERS 上）
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndStream, 1, rspBlock[:2]))
		conn.writeServer(h2EncodeFrame(h2FrameContinuation, h2FlagEndHeaders, 1, rspBlock[2:]))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 1)
		So(payloads[0].Method, ShouldEqual, "GET")
		So(payloads[0].Path, ShouldEqual, "/continued")
		So(payloads[0].ReqHeaders, ShouldResemble, []H2Header{{Name: "x-large", Value: "0123456789"}})
		So(payloads[0].RspStatusCode, ShouldEqual, 200)
		So(payloads[0].RspHeaders, ShouldResemble, []H2Header{{Name: "content-type", Value: "text/plain"}})
		So(payloads[0].HeaderBlockCount, ShouldEqual, 2)
	})
}

// TestH2HpackDynamicTableReuse 验证同一方向连续头块复用 HPACK 动态表。
func TestH2HpackDynamicTableReuse(t *testing.T) {
	Convey("Test h2 hpack dynamic table reuse", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		request := [][2]string{
			{":method", "GET"},
			{":scheme", "http"},
			{":authority", "reuse.example.com"},
			{":path", "/reuse"},
			{"x-shared", "abcdefghijklmnop"},
		}
		firstBlock := clientEncoder.encode(request...)
		secondBlock := clientEncoder.encode(request...)
		// 第二个头块应当引用动态表，编码长度显著小于第一个
		So(len(secondBlock), ShouldBeLessThan, len(firstBlock))

		conn.writeClient([]byte(h2Preface))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1, firstBlock))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
			serverEncoder.encode([2]string{":status", "200"})))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 3, secondBlock))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 3,
			serverEncoder.encode([2]string{":status", "201"})))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 2)
		byID := h2PayloadByID(t, payloads)
		for _, streamID := range []uint32{1, 3} {
			So(byID[streamID].Authority, ShouldEqual, "reuse.example.com")
			So(byID[streamID].Path, ShouldEqual, "/reuse")
			So(byID[streamID].ReqHeaders, ShouldResemble,
				[]H2Header{{Name: "x-shared", Value: "abcdefghijklmnop"}})
		}
		So(byID[1].RspStatusCode, ShouldEqual, 200)
		So(byID[3].RspStatusCode, ShouldEqual, 201)
	})
}

// TestH2Trailers 验证 END_STREAM 的 HEADERS 被归集为尾字段。
func TestH2Trailers(t *testing.T) {
	Convey("Test h2 trailers", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		conn.writeClient([]byte(h2Preface))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, clientEncoder.encode(
			[2]string{":method", "POST"},
			[2]string{":path", "/upload"},
			[2]string{"content-type", "application/octet-stream"},
		)))
		conn.writeClient(h2EncodeFrame(h2FrameData, 0, 1, []byte("payload")))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
			clientEncoder.encode([2]string{"x-checksum", "deadbeef"})))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, serverEncoder.encode(
			[2]string{":status", "200"},
		)))
		conn.writeServer(h2EncodeFrame(h2FrameData, 0, 1, []byte("ok")))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
			serverEncoder.encode([2]string{"x-trace", "t-1"})))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 1)
		payload := payloads[0]
		So(payload.ReqHeaders, ShouldResemble,
			[]H2Header{{Name: "content-type", Value: "application/octet-stream"}})
		So(payload.ReqTrailers, ShouldResemble, []H2Header{{Name: "x-checksum", Value: "deadbeef"}})
		So(payload.RspHeaders, ShouldResemble, []H2Header{})
		So(payload.RspTrailers, ShouldResemble, []H2Header{{Name: "x-trace", Value: "t-1"}})
		So(payload.ReqEndStream, ShouldBeTrue)
		So(payload.RspEndStream, ShouldBeTrue)
		So(payload.HeaderBlockCount, ShouldEqual, 4)
	})
}

// TestH2PushPromise 验证 PUSH_PROMISE 记录的父流与推送标记。
func TestH2PushPromise(t *testing.T) {
	Convey("Test h2 push promise", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		promisedBlock := serverEncoder.encode(
			[2]string{":method", "GET"},
			[2]string{":scheme", "https"},
			[2]string{":authority", "push.example.com"},
			[2]string{":path", "/pushed.css"},
		)
		var promisedID [4]byte
		binary.BigEndian.PutUint32(promisedID[:], 2)

		conn.writeClient([]byte(h2Preface))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1, clientEncoder.encode(
			[2]string{":method", "GET"},
			[2]string{":path", "/index.html"},
		)))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, serverEncoder.encode(
			[2]string{":status", "200"},
		)))
		conn.writeServer(h2EncodeFrame(h2FramePushPromise, h2FlagEndHeaders, 1,
			append(promisedID[:], promisedBlock...)))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 2, serverEncoder.encode(
			[2]string{":status", "200"},
		)))
		conn.writeServer(h2EncodeFrame(h2FrameData, h2FlagEndStream, 2, []byte("body{}")))
		conn.writeServer(h2EncodeFrame(h2FrameData, h2FlagEndStream, 1, []byte("html")))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 2)
		byID := h2PayloadByID(t, payloads)
		So(byID[2].IsPush, ShouldBeTrue)
		So(byID[2].ParentStreamID, ShouldEqual, 1)
		So(byID[2].Path, ShouldEqual, "/pushed.css")
		So(byID[2].FileExt, ShouldEqual, "css")
		So(string(byID[2].RspBody), ShouldEqual, "body{}")
		So(byID[1].IsPush, ShouldBeFalse)
		So(byID[1].ParentStreamID, ShouldEqual, 0)
	})
}

// TestH2RstAndGoAway 验证 RST_STREAM 标记异常收口与 GOAWAY 字段记录。
func TestH2RstAndGoAway(t *testing.T) {
	Convey("Test h2 rst stream and goaway", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		var rstPayload [4]byte
		binary.BigEndian.PutUint32(rstPayload[:], h2ErrCodeCancel)
		goawayPayload := make([]byte, 8)
		binary.BigEndian.PutUint32(goawayPayload[:4], 1)
		binary.BigEndian.PutUint32(goawayPayload[4:], h2ErrCodeNoError)

		conn.writeClient([]byte(h2Preface))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, clientEncoder.encode(
			[2]string{":method", "POST"},
			[2]string{":path", "/reset"},
		)))
		conn.writeServer(h2EncodeFrame(h2FrameRstStream, 0, 1, rstPayload[:]))
		conn.writeServer(h2EncodeFrame(h2FrameGoAway, 0, 0, goawayPayload))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 3, clientEncoder.encode(
			[2]string{":method", "GET"},
			[2]string{":path", "/after-goaway"},
		)))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 3,
			serverEncoder.encode([2]string{":status", "200"})))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 2)
		byID := h2PayloadByID(t, payloads)

		So(byID[1].RstStreamReceived, ShouldBeTrue)
		So(byID[1].RstErrorCode, ShouldEqual, h2ErrCodeCancel)
		So(byID[1].RspEndStream, ShouldBeFalse)
		So(byID[1].Path, ShouldEqual, "/reset")

		// GOAWAY 与两条流在同一批次内收口，载荷快照取批次结束时的连接状态
		So(byID[1].GoAwayReceived, ShouldBeTrue)
		So(byID[3].GoAwayReceived, ShouldBeTrue)
		So(byID[3].GoAwayReceived, ShouldBeTrue)
		So(byID[3].GoAwayLastStreamID, ShouldEqual, 1)
		So(byID[3].GoAwayErrorCode, ShouldEqual, h2ErrCodeNoError)
	})
}

// TestH2BodyLimitTruncated 验证单流正文超限后保留前 N 字节前缀并标记截断、长度仍真实计数。
func TestH2BodyLimitTruncated(t *testing.T) {
	Convey("Test h2 body limit truncated", t, func() {
		conn := newH2TestConn(t, H2Limits{MaxStreamBody: 4}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		conn.writeClient([]byte(h2Preface))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, clientEncoder.encode(
			[2]string{":method", "POST"},
			[2]string{":path", "/big"},
		)))
		conn.writeClient(h2EncodeFrame(h2FrameData, h2FlagEndStream, 1, []byte("request")))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, serverEncoder.encode(
			[2]string{":status", "200"},
		)))
		conn.writeServer(h2EncodeFrame(h2FrameData, 0, 1, []byte("abc")))
		conn.writeServer(h2EncodeFrame(h2FrameData, h2FlagEndStream, 1, []byte("def")))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 1)
		payload := payloads[0]
		So(payload.ReqBodyTruncated, ShouldBeTrue)
		So(string(payload.ReqBody), ShouldEqual, "requ")
		So(payload.ReqBodyLength, ShouldEqual, uint64(7))
		So(payload.RspBodyTruncated, ShouldBeTrue)
		So(string(payload.RspBody), ShouldEqual, "abcd")
		So(payload.RspBodyLength, ShouldEqual, uint64(6))
		// 其余字段照常成形
		So(payload.RspStatusCode, ShouldEqual, 200)
		So(payload.Path, ShouldEqual, "/big")
	})
}

// TestH2DegradeOnInvalidFrame 验证帧结构非法时连接降级：先产出已完成流，再返回丢弃语义的错误。
func TestH2DegradeOnInvalidFrame(t *testing.T) {
	Convey("Test h2 degrade on invalid frame", t, func() {
		Convey("Should degrade on CONTINUATION without header block", func() {
			conn := newH2TestConn(t, H2Limits{}, false)
			conn.writeClient([]byte(h2Preface))
			conn.writeClient(h2EncodeFrame(h2FrameContinuation, h2FlagEndHeaders, 1, nil))

			_, err := conn.extract()
			So(err, ShouldNotBeNil)
			So(errors.Is(err, ErrH2ParseError), ShouldBeTrue)
			So(errors.Is(err, ErrStreamDiscarded), ShouldBeTrue)

			// 降级是粘性的：后续调用继续返回丢弃语义错误
			_, err = conn.extract()
			So(errors.Is(err, ErrStreamDiscarded), ShouldBeTrue)
		})

		Convey("Should degrade on HPACK failure and keep finished streams", func() {
			conn := newH2TestConn(t, H2Limits{}, false)
			clientEncoder := newH2HeaderEncoder()
			serverEncoder := newH2HeaderEncoder()

			conn.writeClient([]byte(h2Preface))
			conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
				clientEncoder.encode([2]string{":method", "GET"}, [2]string{":path", "/ok"})))
			conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
				serverEncoder.encode([2]string{":status", "200"})))
			// 索引 0 是非法索引，触发 HPACK 解码失败
			conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 3, []byte{0x80}))

			payloads, err := conn.extract()
			So(err, ShouldBeNil)
			So(payloads, ShouldHaveLength, 1)
			So(payloads[0].Path, ShouldEqual, "/ok")

			_, err = conn.extract()
			So(errors.Is(err, ErrH2ParseError), ShouldBeTrue)
			So(errors.Is(err, ErrStreamDiscarded), ShouldBeTrue)
		})

		Convey("Should degrade on frame length over limit", func() {
			conn := newH2TestConn(t, H2Limits{}, false)
			conn.writeClient([]byte(h2Preface))
			conn.writeClient(h2EncodeFrame(h2FrameData, 0, 1, make([]byte, h2DefaultMaxFrameSize+1)))

			_, err := conn.extract()
			So(errors.Is(err, ErrH2ParseError), ShouldBeTrue)
		})

		Convey("Should apply peer SETTINGS_MAX_FRAME_SIZE", func() {
			conn := newH2TestConn(t, H2Limits{}, false)
			clientEncoder := newH2HeaderEncoder()
			serverEncoder := newH2HeaderEncoder()

			conn.writeClient([]byte(h2Preface))
			conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, clientEncoder.encode(
				[2]string{":method", "POST"},
				[2]string{":path", "/large-frame"},
			)))
			conn.writeServer(h2EncodeFrame(h2FrameSettings, 0, 0, h2SettingsPayload(
				h2SettingPair{h2SettingMaxFrameSize, 20000},
			)))
			conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1, serverEncoder.encode(
				[2]string{":status", "200"},
			)))
			// 先让服务端 SETTINGS 生效
			payloads, err := conn.extract()
			So(err, ShouldBeNil)
			So(payloads, ShouldHaveLength, 0)

			// 客户端方向的帧上限放宽到 20000，超过缺省 16384 的 DATA 帧可正常解析
			conn.writeClient(h2EncodeFrame(h2FrameData, h2FlagEndStream, 1, make([]byte, 20000)))
			conn.writeServer(h2EncodeFrame(h2FrameData, h2FlagEndStream, 1, []byte("done")))
			payloads, err = conn.extract()
			So(err, ShouldBeNil)
			So(payloads, ShouldHaveLength, 1)
			So(payloads[0].ReqBodyLength, ShouldEqual, uint64(20000))
			So(payloads[0].RspBodyTruncated, ShouldBeFalse)
		})
	})
}

// TestH2ConcurrentStreamLimit 验证并发未完成流超限时新流被拒绝且不产出。
func TestH2ConcurrentStreamLimit(t *testing.T) {
	Convey("Test h2 concurrent stream limit", t, func() {
		conn := newH2TestConn(t, H2Limits{MaxConcurrentStreams: 2}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		conn.writeClient([]byte(h2Preface))
		for _, streamID := range []uint32{1, 3, 5} {
			conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, streamID, clientEncoder.encode(
				[2]string{":method", "GET"},
				[2]string{":path", "/stream"},
			)))
		}
		// 被拒绝的流后续帧按未知流忽略
		conn.writeClient(h2EncodeFrame(h2FrameData, h2FlagEndStream, 5, []byte("ignored")))
		for _, streamID := range []uint32{1, 3} {
			conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, streamID,
				serverEncoder.encode([2]string{":status", "200"})))
			conn.writeServer(h2EncodeFrame(h2FrameData, h2FlagEndStream, streamID, []byte("ok")))
		}

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 2)
		byID := h2PayloadByID(t, payloads)
		So(byID[1], ShouldNotBeNil)
		So(byID[3], ShouldNotBeNil)
		So(byID[5], ShouldBeNil)

		// 被拒绝的流必须可从会话读出，供组装层导出 tcp.h2.refused_streams
		reporter, ok := conn.session.(ConnectionRefusedStreamReporter)
		So(ok, ShouldBeTrue)
		So(reporter.RefusedStreams(), ShouldEqual, 1)
	})
}

// TestH2UnknownFrameSkipped 验证未知帧类型只计数、不打断解析。
func TestH2UnknownFrameSkipped(t *testing.T) {
	Convey("Test h2 unknown frame type", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		conn.writeClient([]byte(h2Preface))
		conn.writeClient(h2EncodeFrame(0xfa, 0, 0, []byte("unknown")))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
			clientEncoder.encode([2]string{":method", "GET"}, [2]string{":path", "/unknown"})))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
			serverEncoder.encode([2]string{":status", "200"})))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 1)
		So(payloads[0].Path, ShouldEqual, "/unknown")
	})
}

// TestH2TimingUnavailable 验证时序回调缺失时 TimingValid 为 false 且时间戳保持零值。
func TestH2TimingUnavailable(t *testing.T) {
	Convey("Test h2 timing unavailable", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		conn.writeClient([]byte(h2Preface))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
			clientEncoder.encode([2]string{":method", "GET"}, [2]string{":path", "/no-timing"})))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
			serverEncoder.encode([2]string{":status", "200"})))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 1)
		So(payloads[0].TimingValid, ShouldBeFalse)
		So(payloads[0].ReqStart.IsZero(), ShouldBeTrue)
		So(payloads[0].RspEnd.IsZero(), ShouldBeTrue)
	})
}

// TestH2DetectorExtractAndBuild 验证单条提取路径不可达，Build 把中间载荷组装为落库模型。
func TestH2DetectorExtractAndBuild(t *testing.T) {
	Convey("Test H2Detector.Extract and Build", t, func() {
		detector := NewH2Detector()

		Convey("Extract should be rejected", func() {
			_, _, err := detector.Extract(context.Background(), bufio.NewReader(bytes.NewReader(nil)), bufio.NewReader(bytes.NewReader(nil)))
			So(err, ShouldNotBeNil)
		})

		Convey("Build should return Http2Transport", func() {
			payload := &H2StreamPayload{StreamID: 7}
			app, err := detector.Build(
				context.Background(),
				&n.BaseMeta{Tenant: "default"},
				&StreamMeta{ClientAddr: net.ParseIP("10.0.0.1"), ServerAddr: net.ParseIP("10.0.0.2")},
				0,
				payload,
				nil,
				func(ctx context.Context) (*AppTailer, error) { return &AppTailer{}, nil },
			)
			So(err, ShouldBeNil)
			transport, ok := app.(*n.Http2Transport)
			So(ok, ShouldBeTrue)
			So(transport.StreamID, ShouldEqual, 7)
			So(transport.Tenant, ShouldEqual, "default")
		})

		Convey("Build should reject nil base meta", func() {
			_, err := detector.Build(
				context.Background(),
				nil,
				&StreamMeta{},
				0,
				&H2StreamPayload{StreamID: 7},
				nil,
				func(ctx context.Context) (*AppTailer, error) { return &AppTailer{}, nil },
			)
			So(err, ShouldNotBeNil)
		})

		Convey("Build should reject wrong payload type", func() {
			_, err := detector.Build(
				context.Background(),
				nil,
				&StreamMeta{},
				0,
				"not-a-payload",
				nil,
				func(ctx context.Context) (*AppTailer, error) { return &AppTailer{}, nil },
			)
			So(err, ShouldNotBeNil)
		})
	})
}
