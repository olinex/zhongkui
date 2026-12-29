package detectors

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/gopacket/gopacket/layers"
	. "github.com/smartystreets/goconvey/convey"

	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// h2BuildFixture 构造 Build 用例所需的基础元数据与流元数据。
func h2BuildFixture() (*n.BaseMeta, *StreamMeta) {
	base := &n.BaseMeta{
		Tenant:    "default",
		Capture:   "capture-01",
		Version:   "1.0",
		SessionID: serializer.NewHexUUIDv4(),
	}
	stream := &StreamMeta{
		TraceID:    serializer.NewHexUUIDv4(),
		ClientAddr: net.ParseIP("10.0.0.1"),
		ClientPort: 54321,
		ClientISN:  1111,
		ServerAddr: net.ParseIP("10.0.0.2"),
		ServerPort: 8080,
		ServerISN:  2222,
		Timestamp:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	return base, stream
}

// h2BuildPayload 构造一条包含重复头、尾字段与双侧正文的 h2 流载荷。
func h2BuildPayload() *H2StreamPayload {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return &H2StreamPayload{
		StreamID:           3,
		ParentStreamID:     1,
		IsPush:             true,
		Weight:             220,
		Exclusive:          true,
		ReqEndStream:       true,
		RspEndStream:       true,
		RstErrorCode:       0,
		GoAwayLastStreamID: 3,
		GoAwayErrorCode:    0,
		Method:             "POST",
		Scheme:             "http",
		Authority:          "api.example.com:8080",
		Path:               "/v1/users",
		URL:                "http://api.example.com:8080/v1/users?page=2",
		Queries:            `{"page":["2"]}`,
		FileExt:            "",
		ReqHeaders: []H2Header{
			{Name: "accept", Value: "*/*"},
			{Name: "x-trace-id", Value: "a"},
			{Name: "x-trace-id", Value: "b"},
		},
		ReqTrailers: []H2Header{{Name: "grpc-status", Value: "0"}},
		RspHeaders: []H2Header{
			{Name: "content-type", Value: "application/json"},
			{Name: "set-cookie", Value: "sid=1"},
			{Name: "set-cookie", Value: "theme=dark"},
		},
		RspTrailers:   nil,
		RspStatusCode: 201,
		// 请求正文超限被截断为前 N 字节前缀，长度仍为真实值；响应正文正常累积
		ReqBody:          []byte("prefix"),
		ReqBodyLength:    9 << 20,
		ReqBodyTruncated: true,
		RspBody:          []byte("created"),
		RspBodyLength:    7,
		FrameCount:       9,
		DataFrameCount:   3,
		HeaderBlockCount: 4,
		ClientSettings:   map[string][]uint32{"MAX_FRAME_SIZE": {16384}},
		ServerSettings:   map[string][]uint32{"HEADER_TABLE_SIZE": {4096, 8192}},
		ReqStart:         base,
		ReqEnd:           base.Add(2 * time.Millisecond),
		RspStart:         base.Add(5 * time.Millisecond),
		RspEnd:           base.Add(12 * time.Millisecond),
		TimingValid:      true,
	}
}

// decodeH2Headers 解密头/尾字段并解析为「名称 → 取值数组」映射，用于断言同名头折叠。
func decodeH2Headers(t *testing.T, encrypted *serializer.Crypto) map[string][]string {
	t.Helper()
	if encrypted == nil {
		t.Fatal("头字段为 nil")
	}
	if len(encrypted.Value()) == 0 {
		return nil
	}
	var headers map[string][]string
	if err := json.Unmarshal(encrypted.Value(), &headers); err != nil {
		t.Fatalf("头 JSON 解析失败: %v, 明文=%q", err, encrypted.Value())
	}
	return headers
}

// TestH2BuildTransport 校验 H2StreamPayload 到 Http2Transport 的字段映射：
// 连接/流/请求/响应/帧统计字段逐项搬运，头序与重复头保留，时序按帧级时间戳推导，
// API 归属与标签保持零值（分别由 API 识别阶段与标签识别阶段回填）。
func TestH2BuildTransport(t *testing.T) {
	Convey("Test H2 Build Transport", t, func() {
		baseMeta, streamMeta := h2BuildFixture()
		payload := h2BuildPayload()
		// 无 S3 客户端的探测器：正文上传被跳过，其余字段照常组装
		detector := NewH2DetectorWithLimits(H2Limits{})

		app, err := detector.Build(context.Background(), baseMeta, streamMeta, 7, payload, nil, nil)
		So(err, ShouldBeNil)
		transport, ok := app.(*n.Http2Transport)
		So(ok, ShouldBeTrue)
		So(transport, ShouldNotBeNil)

		Convey("元信息与连接字段", func() {
			So(transport.ID, ShouldNotEqual, serializer.NewNilHexUUIDv4())
			So(transport.Tenant, ShouldEqual, "default")
			So(transport.Capture, ShouldEqual, "capture-01")
			So(transport.Version, ShouldEqual, "1.0")
			So(transport.SessionID, ShouldEqual, baseMeta.SessionID)
			So(transport.TraceID, ShouldEqual, streamMeta.TraceID)
			So(transport.Timestamp.Equal(streamMeta.Timestamp), ShouldBeTrue)
			So(transport.CreatedAt.IsZero(), ShouldBeFalse)
			So(transport.IPVersion, ShouldEqual, layers.IPProtocolIPv4)
			So(transport.ClientISN, ShouldEqual, 1111)
			So(transport.ServerISN, ShouldEqual, 2222)
			So(transport.ClientPort, ShouldEqual, layers.TCPPort(54321))
			So(transport.ServerPort, ShouldEqual, layers.TCPPort(8080))
			So(transport.TCPStreamID, ShouldNotBeEmpty)
			So(transport.TCPStreamID, ShouldEqual,
				n.TCPStreamID(streamMeta.ClientAddr, streamMeta.ServerAddr, streamMeta.ClientPort, streamMeta.ServerPort))
		})

		Convey("流级字段", func() {
			So(transport.StreamID, ShouldEqual, 3)
			So(transport.ParentStreamID, ShouldEqual, 1)
			So(transport.IsPush, ShouldBeTrue)
			So(transport.Weight, ShouldEqual, 220)
			So(transport.Exclusive, ShouldBeTrue)
			So(transport.ReqEndStream, ShouldBeTrue)
			So(transport.RspEndStream, ShouldBeTrue)
			So(transport.GoAwayLastStreamID, ShouldEqual, 3)
			So(transport.GoAwayErrorCode, ShouldEqual, 0)
		})

		Convey("请求字段与有序头/尾", func() {
			So(string(transport.Method), ShouldEqual, "POST")
			So(transport.Scheme, ShouldEqual, "http")
			So(transport.Authority, ShouldEqual, "api.example.com:8080")
			So(transport.Path, ShouldEqual, "/v1/users")
			So(transport.URL, ShouldEqual, "http://api.example.com:8080/v1/users?page=2")
			So(string(transport.Queries), ShouldEqual, `{"page":["2"]}`)
			So(transport.FileExt, ShouldEqual, "")
			So(decodeH2Headers(t, transport.ReqHeaders), ShouldResemble, map[string][]string{
				"accept":     {"*/*"},
				"x-trace-id": {"a", "b"},
			})
			So(decodeH2Headers(t, transport.ReqTrailers), ShouldResemble, map[string][]string{
				"grpc-status": {"0"},
			})
		})

		Convey("响应字段与有序头", func() {
			So(transport.RspStatusCode, ShouldEqual, 201)
			So(decodeH2Headers(t, transport.RspHeaders), ShouldResemble, map[string][]string{
				"content-type": {"application/json"},
				"set-cookie":   {"sid=1", "theme=dark"},
			})
			// 无响应尾时不产生明文，避免为空字段写入无意义的加密块
			So(decodeH2Headers(t, transport.RspTrailers), ShouldBeNil)
		})

		Convey("正文截断、跳过与长度", func() {
			// 请求正文超限截断：保留真实长度并标记截断；无 S3 客户端时同时标记跳过
			So(transport.ReqBodyTruncated, ShouldBeTrue)
			So(transport.ReqBodySkipped, ShouldBeTrue)
			So(transport.ReqBodyLength, ShouldEqual, 9<<20)
			So(transport.ReqBody.Key(), ShouldBeEmpty)
			// 响应正文本身未超限，但探测器没有 S3 客户端，仍按跳过处理并保留真实长度
			So(transport.RspBodyTruncated, ShouldBeFalse)
			So(transport.RspBodySkipped, ShouldBeTrue)
			So(transport.RspBodyLength, ShouldEqual, 7)
			So(transport.RspBody.Key(), ShouldBeEmpty)
		})

		Convey("时序按帧级时间戳推导", func() {
			So(transport.TimingValid, ShouldBeTrue)
			So(transport.ReqDurationMs, ShouldEqual, 2)
			So(transport.RspDurationMs, ShouldEqual, 7)
			So(transport.TTFBMs, ShouldEqual, 3)
			So(transport.DurationMs, ShouldEqual, 12)
			So(transport.ReqStart.Equal(payload.ReqStart), ShouldBeTrue)
			So(transport.RspEnd.Equal(payload.RspEnd), ShouldBeTrue)
		})

		Convey("帧统计与 SETTINGS 摘要", func() {
			So(transport.FrameCount, ShouldEqual, 9)
			So(transport.DataFrameCount, ShouldEqual, 3)
			So(transport.HeaderBlockCount, ShouldEqual, 4)
			So(transport.ClientSettings, ShouldEqual, `{"MAX_FRAME_SIZE":[16384]}`)
			So(transport.ServerSettings, ShouldEqual, `{"HEADER_TABLE_SIZE":[4096,8192]}`)
		})

		Convey("API 归属与标签为零值", func() {
			So(transport.Api, ShouldBeEmpty)
			So(transport.ApiID, ShouldResemble, serializer.NewNilHexUUIDv4())
			So(transport.ApiConfidence, ShouldEqual, 0)
			So(transport.ApiBatch, ShouldEqual, 0)
			So(transport.Tags, ShouldBeEmpty)
			So(transport.TableName(), ShouldEqual, "http2_transports")
		})
	})
}

// TestH2BuildTransportInvalidPayload 校验 Build 对非 h2 载荷与空元数据返回错误。
func TestH2BuildTransportInvalidPayload(t *testing.T) {
	Convey("Test H2 Build Transport Invalid Payload", t, func() {
		baseMeta, streamMeta := h2BuildFixture()
		detector := NewH2Detector()

		Convey("非 h2 载荷返回错误", func() {
			app, err := detector.Build(context.Background(), baseMeta, streamMeta, 0, struct{}{}, nil, nil)
			So(err, ShouldNotBeNil)
			So(app, ShouldBeNil)
		})

		Convey("基础元数据为空返回错误", func() {
			app, err := detector.Build(context.Background(), nil, streamMeta, 0, h2BuildPayload(), nil, nil)
			So(err, ShouldNotBeNil)
			So(app, ShouldBeNil)
		})
	})
}

// TestH2BuildTransportMissingTiming 校验帧级时间戳缺失时回退到流起始时间：
// DateTime64(6) 不接受 Go 零值时间，且耗时不可用由 timing_valid 单独表达。
func TestH2BuildTransportMissingTiming(t *testing.T) {
	Convey("Test H2 Build Transport Missing Timing", t, func() {
		baseMeta, streamMeta := h2BuildFixture()
		payload := h2BuildPayload()
		payload.ReqStart = time.Time{}
		payload.ReqEnd = time.Time{}
		payload.RspStart = time.Time{}
		payload.RspEnd = time.Time{}
		payload.TimingValid = false

		app, err := NewH2DetectorWithLimits(H2Limits{}).
			Build(context.Background(), baseMeta, streamMeta, 0, payload, nil, nil)
		So(err, ShouldBeNil)
		transport, ok := app.(*n.Http2Transport)
		So(ok, ShouldBeTrue)

		So(transport.TimingValid, ShouldBeFalse)
		for _, at := range []time.Time{transport.ReqStart, transport.ReqEnd, transport.RspStart, transport.RspEnd} {
			So(at.IsZero(), ShouldBeFalse)
			So(at.Equal(streamMeta.Timestamp), ShouldBeTrue)
		}
		So(transport.ReqDurationMs, ShouldEqual, 0)
		So(transport.DurationMs, ShouldEqual, 0)
	})
}
