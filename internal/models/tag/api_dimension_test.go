package tag_test

import (
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/datatypes"

	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// insertTransport 在 raw 库落一条带 API 归属的 http_transports 明细行。
// api 为空时模拟“未识别到 API”的流量，用于验证该流量不参与 api 维度聚合。
func insertTransport(rawDB *database.DB, tenant, api string, tags []string, at time.Time) serializer.HexUUID {
	clientIP, err := serializer.NewIPAddr("192.168.1.100")
	So(err, ShouldBeNil)
	serverIP, err := serializer.NewIPAddr("10.0.0.8")
	So(err, ShouldBeNil)
	id := serializer.NewHexUUIDv4()
	row := &network.HttpTransport{
		RowMeta:       network.RowMeta{ID: id},
		BaseMeta:      network.BaseMeta{Tenant: tenant, Capture: "capture-a", Version: "1.0", SessionID: serializer.NewHexUUIDv4()},
		TimestampMeta: network.TimestampMeta{Timestamp: at, CreatedAt: at},
		TraceMeta:     network.TraceMeta{TraceID: serializer.NewHexUUIDv4()},
		// 标识列带非空 CHECK：未识别标识的流量按匿名落库
		IdentityMeta: network.IdentityMeta{ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous},
		HttpBase: network.HttpBase{
			ClientIP:    *clientIP,
			ServerIP:    *serverIP,
			HttpVersion: "HTTP/1.1",
		},
		// rsp_http_version 带非空 CHECK，必须显式填充
		HttpResponseLine: network.HttpResponseLine{RspStatusCode: 200, RspHttpVersion: "HTTP/1.1"},
		HttpURI: network.HttpURI{
			Scheme:  "https",
			Host:    "api.example.com",
			Path:    "/users/1",
			Queries: datatypes.JSON("{}"),
		},
		HttpRequestBody: network.HttpRequestBody{Method: "GET"},
		ApiMeta: network.ApiMeta{
			ApiID:         serializer.NewHexUUIDv4(),
			Api:           api,
			ApiConfidence: 0.9,
			ApiBatch:      100,
		},
		AppTailer: network.AppTailer{
			ClientStartTimestamp: at,
			ClientEndTimestamp:   at,
			ServerStartTimestamp: at,
			ServerEndTimestamp:   at,
		},
	}
	row.Tags = tags
	So(rawDB.Create(row).Error, ShouldBeNil)
	return id
}

// TestApiDimensionAggregation 验证物化视图把 API 归属展开为 tag_summings 的 api 维度，
// 且未识别到 API 的流量不参与该维度聚合、ids 可回溯原始流量。
func TestApiDimensionAggregation(t *testing.T) {
	Convey("测试以 API 为维度的标签聚合", t, func() {
		rawDB := testdb.Raw(t)
		now := time.Now().UTC()
		// 已识别 API：应产生 dimension='api' 的聚合行
		identified := insertTransport(rawDB, "default", "/api.example.com:443/users/<int>", []string{"A", "B"}, now)
		// 未识别 API：不参与 api 维度聚合
		insertTransport(rawDB, "default", "", []string{"A", "B"}, now)

		var rows []tag.TagSumming
		So(rawDB.Table("tag_summings").Where("dimension = ?", "api").Find(&rows).Error, ShouldBeNil)
		So(rows, ShouldHaveLength, 1)
		So(rows[0].Item, ShouldEqual, "GET /api.example.com:443/users/<int>")
		So(rows[0].Tenant, ShouldEqual, "default")
		So(rows[0].Cnt, ShouldEqual, uint(1))
		So(rows[0].IDs, ShouldHaveLength, 1)
		So(rows[0].IDs[0], ShouldEqual, identified)

		// 既有指纹维度不受影响：无指纹时不会产生 fpTcpClientSig / fpTcpServerSig 行
		var fingerprintRows []tag.TagSumming
		So(rawDB.Table("tag_summings").Where("dimension IN ?", []string{"fpTcpClientSig", "fpTcpServerSig"}).Find(&fingerprintRows).Error, ShouldBeNil)
		So(fingerprintRows, ShouldBeEmpty)
	})
}
