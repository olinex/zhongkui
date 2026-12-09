// h2_upgrade_test.go 覆盖 h2c 的 HTTP/1.1 Upgrade 入口：升级请求映射为 stream 1、
// 101 与后续 SETTINGS 同段、升级被拒时回退、101 未到时等待、chunked 请求体拒绝。
package detectors

import (
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// h2UpgradeRequestBytes 构造一次典型的 curl --http2 Upgrade: h2c 请求。
func h2UpgradeRequestBytes() []byte {
	return []byte("GET /robots.txt HTTP/1.1\r\n" +
		"Host: nghttp2.org\r\n" +
		"User-Agent: curl/7.61.0\r\n" +
		"Accept: */*\r\n" +
		"Connection: Upgrade, HTTP2-Settings\r\n" +
		"Upgrade: h2c\r\n" +
		"HTTP2-Settings: AAMAAABkAAQAAP__\r\n" +
		"\r\n")
}

// h2SwitchingProtocolsBytes 构造服务端的 101 Switching Protocols 响应。
func h2SwitchingProtocolsBytes() []byte {
	return []byte("HTTP/1.1 101 Switching Protocols\r\n" +
		"Connection: Upgrade\r\n" +
		"Upgrade: h2c\r\n" +
		"\r\n")
}

// TestH2UpgradeSingleExchange 校验 Upgrade 连接：升级请求成为 stream 1，
// 后续 HEADERS/DATA 正常成形，且连接级字段不进入有序头。
func TestH2UpgradeSingleExchange(t *testing.T) {
	Convey("Test h2c upgrade single exchange", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		clientEncoder := newH2HeaderEncoder()
		serverEncoder := newH2HeaderEncoder()

		conn.writeClient(h2UpgradeRequestBytes())
		conn.writeClient([]byte(h2Preface))
		conn.writeClient(h2EncodeFrame(h2FrameSettings, 0, 0, nil))
		conn.writeClient(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 3,
			clientEncoder.encode(
				[2]string{":method", "GET"},
				[2]string{":scheme", "http"},
				[2]string{":authority", "nghttp2.org"},
				[2]string{":path", "/humans.txt"},
			)))

		// 101 与 SETTINGS 同段到达，验证只消费 101 头、不吞掉紧随的帧
		conn.writeServer(h2SwitchingProtocolsBytes())
		conn.writeServer(h2EncodeFrame(h2FrameSettings, 0, 0, nil))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders, 1,
			serverEncoder.encode([2]string{":status", "200"})))
		conn.writeServer(h2EncodeFrame(h2FrameData, h2FlagEndStream, 1, []byte("robots")))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 3,
			serverEncoder.encode([2]string{":status", "404"})))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		byID := h2PayloadByID(t, payloads)
		So(byID, ShouldHaveLength, 2)

		upgraded := byID[1]
		So(upgraded, ShouldNotBeNil)
		So(upgraded.Method, ShouldEqual, "GET")
		So(upgraded.Scheme, ShouldEqual, "http")
		So(upgraded.Authority, ShouldEqual, "nghttp2.org")
		So(upgraded.Path, ShouldEqual, "/robots.txt")
		So(upgraded.RspStatusCode, ShouldEqual, 200)
		So(upgraded.ReqEndStream, ShouldBeTrue)
		So(upgraded.RspEndStream, ShouldBeTrue)
		So(upgraded.RspBody, ShouldResemble, []byte("robots"))

		// 连接级字段不进入有序请求头，普通头按原顺序保留
		var reqHeaderNames []string
		for _, header := range upgraded.ReqHeaders {
			reqHeaderNames = append(reqHeaderNames, header.Name)
		}
		So(reqHeaderNames, ShouldResemble, []string{"user-agent", "accept"})

		So(byID[3].Method, ShouldEqual, "GET")
		So(byID[3].Path, ShouldEqual, "/humans.txt")
		So(byID[3].RspStatusCode, ShouldEqual, 404)
	})
}

// TestH2UpgradeRejectedFallsBack 校验服务端拒绝升级时不消费数据，交由 HTTP/1 处理。
func TestH2UpgradeRejectedFallsBack(t *testing.T) {
	Convey("Test h2c upgrade rejected", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		request := h2UpgradeRequestBytes()
		conn.writeClient(request)
		conn.writeServer([]byte("HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"))

		_, err := conn.extract()
		So(errors.Is(err, ErrProtocolMismatch), ShouldBeTrue)

		// 回退发生时不能吞掉任何客户端字节
		So(conn.clientReader.Buffered(), ShouldEqual, len(request))
	})
}

// TestH2UpgradeWaitsForResponse 校验 101 尚未到达时先返回数据不足，补齐后正常产出。
func TestH2UpgradeWaitsForResponse(t *testing.T) {
	Convey("Test h2c upgrade waits for 101", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		conn.writeClient(h2UpgradeRequestBytes())

		_, err := conn.extract()
		So(errors.Is(err, ErrDataIncomplete), ShouldBeTrue)

		serverEncoder := newH2HeaderEncoder()
		conn.writeServer(h2SwitchingProtocolsBytes())
		conn.writeClient([]byte(h2Preface))
		conn.writeClient(h2EncodeFrame(h2FrameSettings, 0, 0, nil))
		conn.writeServer(h2EncodeFrame(h2FrameSettings, 0, 0, nil))
		conn.writeServer(h2EncodeFrame(h2FrameHeaders, h2FlagEndHeaders|h2FlagEndStream, 1,
			serverEncoder.encode([2]string{":status", "204"})))

		payloads, err := conn.extract()
		So(err, ShouldBeNil)
		So(payloads, ShouldHaveLength, 1)
		So(payloads[0].StreamID, ShouldEqual, 1)
		So(payloads[0].Path, ShouldEqual, "/robots.txt")
		So(payloads[0].RspStatusCode, ShouldEqual, 204)
	})
}

// TestH2UpgradeChunkedRequestRejected 校验 chunked 请求体的升级请求不做半消费，直接回退。
func TestH2UpgradeChunkedRequestRejected(t *testing.T) {
	Convey("Test h2c upgrade with chunked body", t, func() {
		conn := newH2TestConn(t, H2Limits{}, false)
		request := []byte("POST /upload HTTP/1.1\r\n" +
			"Host: nghttp2.org\r\n" +
			"Connection: Upgrade\r\n" +
			"Upgrade: h2c\r\n" +
			"Transfer-Encoding: chunked\r\n" +
			"\r\n")
		conn.writeClient(request)
		conn.writeServer(h2SwitchingProtocolsBytes())

		_, err := conn.extract()
		So(errors.Is(err, ErrProtocolMismatch), ShouldBeTrue)
		So(conn.clientReader.Buffered(), ShouldEqual, len(request))
	})
}
