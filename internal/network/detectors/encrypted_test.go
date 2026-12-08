package detectors

import (
	"bufio"
	"bytes"
	"context"
	"testing"

	. "github.com/smartystreets/goconvey/convey"
	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// tlsClientHello 是 TLS 1.0 ClientHello 的记录头与后续少量字节
var tlsClientHello = []byte{0x16, 0x03, 0x01, 0x00, 0x2f, 0x01, 0x00, 0x00, 0x2b}

// tlsServerHello 是 TLS 1.2 ServerHello 的记录头与后续少量字节
var tlsServerHello = []byte{0x16, 0x03, 0x03, 0x00, 0x35, 0x02, 0x00, 0x00, 0x31}

// TestIsTLSRecord 验证 TLS 记录头识别：ContentType 0x14..0x17 且版本 0x03 0x00..0x04。
func TestIsTLSRecord(t *testing.T) {
	Convey("Test isTLSRecord", t, func() {
		Convey("Should detect all TLS record content types", func() {
			for _, contentType := range []byte{0x14, 0x15, 0x16, 0x17} {
				So(isTLSRecord([]byte{contentType, 0x03, 0x03, 0x00, 0x01}), ShouldBeTrue)
			}
		})

		Convey("Should detect all supported record version minors", func() {
			for _, minor := range []byte{0x00, 0x01, 0x02, 0x03, 0x04} {
				So(isTLSRecord([]byte{0x16, 0x03, minor, 0x00, 0x01}), ShouldBeTrue)
			}
		})

		Convey("Should reject too-short peek without error", func() {
			So(isTLSRecord(nil), ShouldBeFalse)
			So(isTLSRecord([]byte{0x16}), ShouldBeFalse)
			So(isTLSRecord([]byte{0x16, 0x03, 0x01, 0x00}), ShouldBeFalse)
		})

		Convey("Should reject non-TLS record headers", func() {
			// ContentType 超出 0x14..0x17
			So(isTLSRecord([]byte{0x13, 0x03, 0x03, 0x00, 0x01}), ShouldBeFalse)
			So(isTLSRecord([]byte{0x18, 0x03, 0x03, 0x00, 0x01}), ShouldBeFalse)
			// 主版本不是 0x03
			So(isTLSRecord([]byte{0x16, 0x02, 0x01, 0x00, 0x2f}), ShouldBeFalse)
			// 次版本超出 0x04
			So(isTLSRecord([]byte{0x16, 0x03, 0x05, 0x00, 0x01}), ShouldBeFalse)
		})
	})
}

// TestEncryptedDetectorDetect 验证加密流量检测器双向命中且不误判明文协议。
func TestEncryptedDetectorDetect(t *testing.T) {
	Convey("Test EncryptedDetector.Detect", t, func() {
		detector := &EncryptedDetector{}

		Convey("Should match TLS records in both directions", func() {
			// 客户端方向（ClientHello）
			ok, err := detector.Detect(context.Background(), tlsClientHello, true)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)

			// 服务端方向（ServerHello）
			ok, err = detector.Detect(context.Background(), tlsServerHello, false)
			So(err, ShouldBeNil)
			So(ok, ShouldBeTrue)
		})

		Convey("Should not match plaintext HTTP/1.1 traffic", func() {
			ok, err := detector.Detect(context.Background(), []byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n"), true)
			So(err, ShouldBeNil)
			So(ok, ShouldBeFalse)

			ok, err = detector.Detect(context.Background(), []byte("HTTP/1.1 200 OK\r\n\r\n"), false)
			So(err, ShouldBeNil)
			So(ok, ShouldBeFalse)
		})

		Convey("Should not match h2c preface", func() {
			ok, err := detector.Detect(context.Background(), []byte("PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"), true)
			So(err, ShouldBeNil)
			So(ok, ShouldBeFalse)
		})
	})
}

// TestEncryptedDetectorExtractDiscard 验证加密流提取阶段直接返回丢弃哨兵，不消费任何数据。
func TestEncryptedDetectorExtractDiscard(t *testing.T) {
	Convey("Test EncryptedDetector.Extract", t, func() {
		detector := &EncryptedDetector{}
		clientReader := bufio.NewReader(bytes.NewReader(tlsClientHello))
		serverReader := bufio.NewReader(bytes.NewReader(tlsServerHello))

		clientPayload, serverPayload, err := detector.Extract(context.Background(), clientReader, serverReader)
		So(errors.Is(err, ErrStreamDiscarded), ShouldBeTrue)
		So(clientPayload, ShouldBeNil)
		So(serverPayload, ShouldBeNil)
		// 丢弃路径不解析内容，缓冲区数据保持原样
		peeked, perr := clientReader.Peek(len(tlsClientHello))
		So(perr, ShouldBeNil)
		So(peeked, ShouldResemble, tlsClientHello)
		peeked, perr = serverReader.Peek(len(tlsServerHello))
		So(perr, ShouldBeNil)
		So(peeked, ShouldResemble, tlsServerHello)
	})
}

// TestEncryptedDetectorBuildUnreachable 验证丢弃路径上 Build 不可达，被误调用时返回明确错误。
func TestEncryptedDetectorBuildUnreachable(t *testing.T) {
	Convey("Test EncryptedDetector.Build", t, func() {
		detector := &EncryptedDetector{}
		app, err := detector.Build(
			context.Background(),
			&n.BaseMeta{},
			&StreamMeta{},
			0,
			nil,
			nil,
			func(ctx context.Context) (*AppTailer, error) { return &AppTailer{}, nil },
		)
		So(err, ShouldNotBeNil)
		So(app, ShouldBeNil)
	})
}
