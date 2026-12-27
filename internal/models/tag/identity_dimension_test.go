package tag_test

import (
	"context"
	"sort"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/datatypes"

	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// identitySummingRow tag_summings 按维度与标识聚合后的投影行，供断言使用。
type identitySummingRow struct {
	// Dimension 标签维度类型（clientId / userId）
	Dimension models.Dimension
	// Item 维度具体值（标识值或 anonymous）
	Item string
	// ClientID 聚合分组的客户端标识
	ClientID string
	// UserID 聚合分组的用户标识
	UserID string
	// Cnt 聚合后的命中次数
	Cnt uint64
}

// insertIdentityTransport 在 raw 库落一条带标识与 API 归属的 http_transports 明细行。
// 除反查断言涉及的字段外，另填齐 http_version / rsp_http_version / method / client_id / user_id
// 等非空 CHECK 列，避免插入被 ClickHouse 约束拒绝。
func insertIdentityTransport(
	rawDB *database.DB, tenant, api string, identity network.IdentityMeta, tags []string, at time.Time,
) serializer.HexUUID {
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
		IdentityMeta:  identity,
		HttpBase: network.HttpBase{
			ClientIP:    *clientIP,
			ServerIP:    *serverIP,
			HttpVersion: models.HTTPVersion11,
		},
		HttpResponseLine: network.HttpResponseLine{
			RspStatusCode:  200,
			RspHttpVersion: models.HTTPVersion11,
		},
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

// queryIdentitySummings 读取 tag_summings 中标识维度行并按 (维度, item, 标识) 聚合。
// SummingMergeTree 不保证写入后立即合并，故测试侧显式 SUM(cnt) 聚合以获得确定结果。
func queryIdentitySummings(rawDB *database.DB) []identitySummingRow {
	var rows []identitySummingRow
	So(rawDB.Table("tag_summings").
		Select("dimension, item, client_id, user_id, SUM(cnt) AS cnt").
		Where("dimension IN ?", []string{string(models.DimensionClientID), string(models.DimensionUserID)}).
		Group("dimension, item, client_id, user_id").
		Order("dimension ASC, item ASC, client_id ASC, user_id ASC").
		Find(&rows).Error, ShouldBeNil)
	return rows
}

// TestIdentityDimensionAggregationAndSubdivision 验证标识列随流量落库后：
// 物化视图展开出 dimension='clientId' / 'userId' 的聚合行且按标识值分组，
// 开启细分的检测条件可按（维度, item, 标识）检出事件并回溯原始记录 ID。
func TestIdentityDimensionAggregationAndSubdivision(t *testing.T) {
	Convey("测试以客户端 / 用户标识为维度并支持细分的事件检测", t, func() {
		rawDB := testdb.Raw(t)
		now := time.Now().UTC().Truncate(time.Minute)
		// 已识别标识：同一 (client c1, user u1) 在同一分钟两次命中，聚合计数为 2
		idA := insertIdentityTransport(rawDB, "default", "/api.example.com:443/users/<int>",
			network.IdentityMeta{ClientID: "c1", UserID: "u1"}, []string{"A"}, now.Add(-2*time.Minute))
		idB := insertIdentityTransport(rawDB, "default", "/api.example.com:443/users/<int>",
			network.IdentityMeta{ClientID: "c1", UserID: "u1"}, []string{"A"}, now.Add(-2*time.Minute))
		// 另一组标识：不同客户端与用户，计数为 1（不达阈值 1 的严格大于口径）
		insertIdentityTransport(rawDB, "default", "/api.example.com:443/users/<int>",
			network.IdentityMeta{ClientID: "c2", UserID: "u2"}, []string{"A"}, now.Add(-1*time.Minute))
		// 匿名标识：未命中身份规则的流量聚为同一标识分组，两次命中计数为 2
		anonymous := network.IdentityMeta{ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous}
		insertIdentityTransport(rawDB, "default", "", anonymous, []string{"A"}, now.Add(-1*time.Minute))
		insertIdentityTransport(rawDB, "default", "", anonymous, []string{"A"}, now.Add(-1*time.Minute))

		Convey("tag_summings 展开出标识维度行，并按标识值分组", func() {
			rows := queryIdentitySummings(rawDB)
			// (clientId, c1), (userId, u1), (clientId, c2), (userId, u2),
			// (clientId, anonymous), (userId, anonymous) 六行
			So(rows, ShouldHaveLength, 6)

			byKey := make(map[string]identitySummingRow, len(rows))
			for _, row := range rows {
				byKey[string(row.Dimension)+"/"+row.Item] = row
			}
			// 标识维度行的 item 即标识值，标识列同时透传
			identifiedClient := byKey["clientId/c1"]
			So(identifiedClient.Cnt, ShouldEqual, uint64(2))
			So(identifiedClient.ClientID, ShouldEqual, "c1")
			So(identifiedClient.UserID, ShouldEqual, "u1")

			identifiedUser := byKey["userId/u1"]
			So(identifiedUser.Cnt, ShouldEqual, uint64(2))
			So(identifiedUser.ClientID, ShouldEqual, "c1")

			otherUser := byKey["userId/u2"]
			So(otherUser.Cnt, ShouldEqual, uint64(1))
			So(otherUser.ClientID, ShouldEqual, "c2")

			// 匿名流量聚为同一标识分组，item 为 anonymous 而非空串
			anonymousUser := byKey["userId/anonymous"]
			So(anonymousUser.Cnt, ShouldEqual, uint64(2))
			So(anonymousUser.ClientID, ShouldEqual, network.IdentityAnonymous)
		})

		Convey("按客户端标识维度 + 用户标识细分检出事件并回溯 ids", func() {
			rules := []tagengine.DetectionRule{{
				Tenant:   "default",
				RuleID:   1,
				RuleName: "identity-rule",
				Subject: tagengine.DetectionSubject{
					Model:           models.TaggableModelKeyHttpTransport,
					Dimension:       models.DimensionClientID,
					SubdivideUserID: true,
				},
				Conditions: []tagengine.DetectionCondition{{
					ConditionID:   1,
					ConditionName: "client-with-user",
					Window:        serializer.DurationNS(10 * time.Minute),
					Threshold:     1,
					Expression:    "A",
				}},
			}}
			events, stats, err := tagengine.DetectWithStats(context.Background(), rawDB, rules, now)
			So(err, ShouldBeNil)
			So(stats, ShouldHaveLength, 1)
			So(stats[0].Hit, ShouldBeTrue)

			// 达阈值的分组：c1（计数 2）与 anonymous（计数 2）；c2 计数 1 不达严格大于阈值的口径
			So(events, ShouldHaveLength, 2)
			byItem := make(map[string]*tagengine.TagEventRecord, len(events))
			for _, ev := range events {
				So(ev.Hits, ShouldHaveLength, 1)
				byItem[ev.Hits[0].Item] = ev
			}

			c1Hit := byItem["c1"].Hits[0]
			So(c1Hit.Dimension, ShouldEqual, models.DimensionClientID)
			So(c1Hit.UserID, ShouldEqual, "u1")
			// 未开启客户端标识细分：该轴不参与分组，标识值归一为匿名标识
			So(c1Hit.ClientID, ShouldEqual, network.IdentityAnonymous)
			So(c1Hit.Count, ShouldEqual, uint64(2))
			// ids 回溯到该标识组合下的原始流量记录
			So(sortedIdentityIDs(c1Hit.IDs), ShouldResemble, sortedStringIDs(idA, idB))

			anonymousHit := byItem[network.IdentityAnonymous].Hits[0]
			So(anonymousHit.UserID, ShouldEqual, network.IdentityAnonymous)
		})

		Convey("按用户标识维度 + 指定匿名 item 检出事件", func() {
			rules := []tagengine.DetectionRule{{
				Tenant:   "default",
				RuleID:   2,
				RuleName: "anonymous-rule",
				Subject: tagengine.DetectionSubject{
					Model:             models.TaggableModelKeyHttpTransport,
					Dimension:         models.DimensionUserID,
					Item:              network.IdentityAnonymous,
					SubdivideClientID: true,
				},
				Conditions: []tagengine.DetectionCondition{{
					ConditionID:   1,
					ConditionName: "anonymous-user",
					Window:        serializer.DurationNS(10 * time.Minute),
					Threshold:     1,
					Expression:    "A",
				}},
			}}
			events, _, err := tagengine.DetectWithStats(context.Background(), rawDB, rules, now)
			So(err, ShouldBeNil)
			So(events, ShouldHaveLength, 1)
			hit := events[0].Hits[0]
			So(hit.Dimension, ShouldEqual, models.DimensionUserID)
			So(hit.Item, ShouldEqual, network.IdentityAnonymous)
			So(hit.ClientID, ShouldEqual, network.IdentityAnonymous)
			// 未开启用户标识细分：该轴不参与分组，标识值归一为匿名标识
			So(hit.UserID, ShouldEqual, network.IdentityAnonymous)
			So(hit.Count, ShouldEqual, uint64(2))
		})
	})
}

// sortedIdentityIDs 将命中 IDs 转为排序后的字符串切片（ClickHouse 不保证数组顺序）。
func sortedIdentityIDs(ids serializer.HexUUIDs) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String())
	}
	sort.Strings(out)
	return out
}

// sortedStringIDs 返回给定 ID 排序后的字符串切片，供集合相等断言使用。
func sortedStringIDs(ids ...serializer.HexUUID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String())
	}
	sort.Strings(out)
	return out
}
