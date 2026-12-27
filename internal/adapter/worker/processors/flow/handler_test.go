// Package flow 实现基于 TCP 流的分布式抓包处理。
// 包含从 ClickHouse 轮询数据、TCP 流重组、批量输出到 ClickHouse 的完整流水线。
package flow

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/gopacket/gopacket"
	"github.com/gopacket/gopacket/layers"
	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/datatypes"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// buildLoadBatchHttpRow 构造一条 http_transports 明细行。
// 标识列带非空 CHECK，未识别的流量统一写入匿名标识。
func buildLoadBatchHttpRow(t *testing.T, at time.Time) *network.HttpTransport {
	t.Helper()
	clientIP, err := serializer.NewIPAddr("192.168.1.100")
	if err != nil {
		t.Fatal(err)
	}
	serverIP, err := serializer.NewIPAddr("10.0.0.8")
	if err != nil {
		t.Fatal(err)
	}
	return &network.HttpTransport{
		RowMeta:       network.RowMeta{ID: serializer.NewHexUUIDv4()},
		BaseMeta:      network.BaseMeta{Tenant: "default", Capture: "capture-a", Version: "1.0", SessionID: serializer.NewHexUUIDv4()},
		TimestampMeta: network.TimestampMeta{Timestamp: at, CreatedAt: at},
		TraceMeta:     network.TraceMeta{TraceID: serializer.NewHexUUIDv4()},
		IdentityMeta:  network.IdentityMeta{ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous},
		HttpBase: network.HttpBase{
			ClientIP:    *clientIP,
			ServerIP:    *serverIP,
			HttpVersion: "HTTP/1.1",
		},
		HttpURI:          network.HttpURI{Scheme: "http", Host: "h1.example.com", Path: "/h1", Queries: datatypes.JSON("{}")},
		HttpResponseLine: network.HttpResponseLine{RspStatusCode: 200, RspHttpVersion: models.HTTPVersion11},
		HttpRequestBody:  network.HttpRequestBody{Method: "GET"},
	}
}

// buildLoadBatchHttp2Row 构造一条 http2_transports 明细行。
// 标识列带非空 CHECK，未识别的流量统一写入匿名标识。
func buildLoadBatchHttp2Row(t *testing.T, at time.Time) *network.Http2Transport {
	t.Helper()
	clientIP := net.ParseIP("192.168.1.101")
	serverIP := net.ParseIP("10.0.0.9")
	return &network.Http2Transport{
		RowMeta:       network.RowMeta{ID: serializer.NewHexUUIDv4()},
		BaseMeta:      network.BaseMeta{Tenant: "default", Capture: "capture-a", Version: "1.0", SessionID: serializer.NewHexUUIDv4()},
		TimestampMeta: network.TimestampMeta{Timestamp: at, CreatedAt: at},
		TraceMeta:     network.TraceMeta{TraceID: serializer.NewHexUUIDv4()},
		IdentityMeta:  network.IdentityMeta{ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous},
		Http2Connection: network.Http2Connection{
			ClientIP:    serializer.IPAddr(clientIP),
			ClientPort:  54321,
			ServerIP:    serializer.IPAddr(serverIP),
			ServerPort:  8080,
			IPVersion:   layers.IPProtocolIPv4,
			TCPStreamID: network.TCPStreamID(clientIP, serverIP, 54321, 8080),
		},
		Http2Stream: network.Http2Stream{StreamID: 3, ReqEndStream: true, RspEndStream: true},
		Http2Request: network.Http2Request{
			Method:     "GET",
			Scheme:     "http",
			Authority:  "h2.example.com:8080",
			Path:       "/h2",
			URL:        "http://h2.example.com:8080/h2",
			Queries:    datatypes.JSON("{}"),
			ReqHeaders: serializer.NewCrypto(nil),
		},
		Http2Response: network.Http2Response{
			RspStatusCode: 200,
			RspHeaders:    serializer.NewCrypto(nil),
		},
		Http2Timing: network.NewHttp2Timing(at, at, at, at, true),
	}
}

// buildLoadBatchStackRow 构造一条 network_stacks 明细行。
func buildLoadBatchStackRow(at time.Time) *network.NetworkStack {
	return &network.NetworkStack{
		RowMeta:       network.RowMeta{ID: serializer.NewHexUUIDv4()},
		BaseMeta:      network.BaseMeta{Tenant: "default", Capture: "capture-a", Version: "1.0", SessionID: serializer.NewHexUUIDv4()},
		TraceMeta:     network.TraceMeta{TraceID: serializer.NewHexUUIDv4()},
		TimestampMeta: network.TimestampMeta{Timestamp: at, CreatedAt: at},
		DirectionMeta: network.DirectionMeta{Cli2Srv: true},
		TopProto:      gopacket.LayerType(layers.LayerTypeTCP),
		Proto:         gopacket.LayerType(layers.LayerTypeTCP),
		Seq:           0,
		Level:         models.LayerLevelTransport,
		Headers:       "{}",
	}
}

// TestLoadBatchDispatchByType 校验 loadBatch 按类型分发：h1 / h2 / stack 混合批次各自落库、
// 互不影响，未知类型被忽略。
func TestLoadBatchDispatchByType(t *testing.T) {
	Convey("Test loadBatch dispatch by type", t, func() {
		rawDB := testdb.Raw(t)
		logger, err := logging.NewDefaultLogger()
		So(err, ShouldBeNil)
		handler := &flowClusterHandler[*network.PacketIPv4TCP]{db: rawDB, logger: logger}

		at := time.Now().UTC()
		httpRow := buildLoadBatchHttpRow(t, at)
		h2Row := buildLoadBatchHttp2Row(t, at)
		stackRow := buildLoadBatchStackRow(at)

		So(handler.loadBatch(context.Background(), []any{httpRow, h2Row, stackRow, "ignored"}), ShouldBeNil)

		Convey("三类产物分别写入各自的表", func() {
			var httpCount, h2Count, stackCount int64
			So(rawDB.Model(&network.HttpTransport{}).Count(&httpCount).Error, ShouldBeNil)
			So(rawDB.Model(&network.Http2Transport{}).Count(&h2Count).Error, ShouldBeNil)
			So(rawDB.Model(&network.NetworkStack{}).Count(&stackCount).Error, ShouldBeNil)
			So(httpCount, ShouldEqual, 1)
			So(h2Count, ShouldEqual, 1)
			So(stackCount, ShouldEqual, 1)
		})

		Convey("h2 行内容按列落库且不串入 h1 表", func() {
			var h2Rows []network.Http2Transport
			So(rawDB.Where("stream_id = ?", uint32(3)).Find(&h2Rows).Error, ShouldBeNil)
			So(h2Rows, ShouldHaveLength, 1)
			So(string(h2Rows[0].Method), ShouldEqual, "GET")
			So(h2Rows[0].Authority, ShouldEqual, "h2.example.com:8080")
			So(h2Rows[0].Path, ShouldEqual, "/h2")
			So(h2Rows[0].RspStatusCode, ShouldEqual, 200)
			So(h2Rows[0].TCPStreamID, ShouldEqual, h2Row.TCPStreamID)

			// h1 表只有一条 h1 行，且不是 h2 行的 ID：两条链路互不影响
			var httpRows []network.HttpTransport
			So(rawDB.Find(&httpRows).Error, ShouldBeNil)
			So(httpRows, ShouldHaveLength, 1)
			So(httpRows[0].ID, ShouldResemble, httpRow.ID)
			So(httpRows[0].Path, ShouldEqual, "/h1")
		})
	})
}
