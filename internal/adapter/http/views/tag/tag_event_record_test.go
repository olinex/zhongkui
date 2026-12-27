package tag

import (
	// 标准库
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	// 第三方
	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/datatypes"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/utils"
)

// TestTagEventRecordDetailHitIdentity 验证事件详情命中明细的标识输出：
// 细分分组的 clientId / userId 原样透传，未细分分组输出 null（表示该条件未按该轴细分）。
func TestTagEventRecordDetailHitIdentity(t *testing.T) {
	Convey("测试事件详情命中明细的标识输出", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)
		ruleID := createTagEventRuleWithSubject(t, db, r, "record-identity-rule", false, true,
			tagEventRuleSubjectFields(tagEventRuleCondItem, true, true), []map[string]any{
				tagEventRuleCondition(tagEventRuleValidExpr),
			})
		// 命中明细通过 condition_id 关联规则下的条件：直接落库两条明细（一条已细分、一条未细分）
		conds, err := loadTagEventRuleConditions(db, ruleID)
		So(err, ShouldBeNil)
		So(conds, ShouldHaveLength, 1)
		clientID, userID := "client-a", "user-a"
		record := &tag.TagEventRecord{
			TenantName: middlewares.DefaultTenant,
			RuleID:     ruleID,
			RuleName:   "record-identity-rule",
			DedupKey:   "dedup-identity",
			Status:     models.EventStatusAlerting,
			Hits: []tag.TagEventRecordHit{
				{
					ConditionID: conds[0].ID, ConditionName: "cond-1", Model: tagEventRuleCondModel,
					Dimension: tagEventRuleCondDimension, Item: tagEventRuleCondItem,
					ClientID: clientID, UserID: userID,
					Count: 5, Threshold: 3, Window: serializer.DurationNS(tagEventRuleWindow),
					IDs: serializer.HexUUIDs{},
				},
				{
					ConditionID: conds[0].ID, ConditionName: "cond-1", Model: tagEventRuleCondModel,
					Dimension: tagEventRuleCondDimension, Item: tagEventRuleCondItem,
					ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous,
					Count: 1, Threshold: 3, Window: serializer.DurationNS(tagEventRuleWindow),
					IDs: serializer.HexUUIDs{},
				},
			},
		}
		So(db.Create(record).Error, ShouldBeNil)

		w := doTagEventRuleRequest(r, http.MethodPost, "/tag-event/record/"+strconv.FormatUint(uint64(record.ID), 10)+"/get", nil)
		So(w.Code, ShouldEqual, http.StatusOK)
		var resp struct {
			Code int                      `json:"code"`
			Data *TagEventRecordDetailOut `json:"data"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Code, ShouldEqual, http.StatusOK)
		So(resp.Data.Hits, ShouldHaveLength, 2)
		// 第一行为细分分组：两个标识原样输出
		So(resp.Data.Hits[0].ClientID, ShouldEqual, clientID)
		So(resp.Data.Hits[0].UserID, ShouldEqual, userID)
		// 第二行为未细分分组：标识输出匿名值，列恒非空
		So(resp.Data.Hits[1].ClientID, ShouldEqual, network.IdentityAnonymous)
		So(resp.Data.Hits[1].UserID, ShouldEqual, network.IdentityAnonymous)
		// JSON 键名契约：前端按 clientId / userId 读取，取值恒为非空字符串
		So(strings.Contains(w.Body.String(), `"clientId":"`+clientID+`"`), ShouldBeTrue)
		So(strings.Contains(w.Body.String(), `"clientId":"`+network.IdentityAnonymous+`"`), ShouldBeTrue)
		So(strings.Contains(w.Body.String(), `"clientId":null`), ShouldBeFalse)
		So(strings.Contains(w.Body.String(), `"userId":null`), ShouldBeFalse)
	})
}

// insertHttpTransportRowMeta 在 raw 库落一条 http_transports 明细行，timestamp 与 created_at 独立指定。
// 仅填充反查断言涉及的字段，其余列由 ClickHouse 以默认值填充。
func insertHttpTransportRowMeta(rawDB *database.DB, id serializer.HexUUID, tenant, method, host, path string, timestamp, createdAt time.Time) {
	clientIP, err := serializer.NewIPAddr("192.168.1.100")
	So(err, ShouldBeNil)
	serverIP, err := serializer.NewIPAddr("10.0.0.8")
	So(err, ShouldBeNil)
	row := &network.HttpTransport{
		RowMeta:       network.RowMeta{ID: id},
		BaseMeta:      network.BaseMeta{Tenant: tenant, Capture: "capture-a", Version: "1.0", SessionID: serializer.NewHexUUIDv4()},
		TimestampMeta: network.TimestampMeta{Timestamp: timestamp, CreatedAt: createdAt},
		TraceMeta:     network.TraceMeta{TraceID: serializer.NewHexUUIDv4()},
		// 标识列带非空 CHECK：未识别的流量按匿名标识落库
		IdentityMeta: network.IdentityMeta{ClientID: network.IdentityAnonymous, UserID: network.IdentityAnonymous},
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
			Host: host,
			Path: path,
			// queries 列必须为合法 JSON：NULL/空值扫回后 datatypes.JSON 无法序列化，
			// 与流量列表/详情生产数据（恒为 JSON 文档）保持一致
			Queries: datatypes.JSON("{}"),
		},
		HttpRequestBody: network.HttpRequestBody{
			Method: models.HTTPMethod(method),
		},
		AppTailer: network.AppTailer{
			// 四个方向时间戳必须赋有效值：零值会以 0000-00-00 存储，
			// ClickHouse 扫回后 time.Time 年份越界导致 JSON 序列化失败
			ClientStartTimestamp: timestamp,
			ClientEndTimestamp:   timestamp,
			ServerStartTimestamp: timestamp,
			ServerEndTimestamp:   timestamp,
		},
	}
	So(rawDB.Create(row).Error, ShouldBeNil)
}

// insertHttpTransportRowAt 在 raw 库落一条 http_transports 明细行，timestamp 与 created_at 均取 createdAt。
// 用于模拟实时捕获（入库时间 ≈ 流量时间）的普通行。
func insertHttpTransportRowAt(rawDB *database.DB, id serializer.HexUUID, tenant, method, host, path string, createdAt time.Time) {
	insertHttpTransportRowMeta(rawDB, id, tenant, method, host, path, createdAt, createdAt)
}

// insertHttpTransportRow 在 raw 库落一条 http_transports 明细行（入库时间取当前时刻）。
func insertHttpTransportRow(rawDB *database.DB, id serializer.HexUUID, tenant, method, host, path string) {
	insertHttpTransportRowAt(rawDB, id, tenant, method, host, path, time.Now().UTC())
}

// tagEventRecordHitPath 拼接命中条件原始数据反查路由路径（前端透传入参，无需命中明细 ID）。
func tagEventRecordHitPath() string {
	return "/tag-event/record/hit/records"
}

// TestTagEventRecordHitRecords 标签事件记录命中条件原始数据反查全链路。
// 入参由前端从详情透传（model/ids/createdAtFrom/createdAtTo），后端按模型、ID 列表与
// created_at 范围直接查询 raw 库；时间范围贴近检测窗口 [now-5m, now]，
// 上界由后端 +1 分钟余量补偿分钟桶边界。
func TestTagEventRecordHitRecords(t *testing.T) {
	Convey("测试标签事件记录命中条件原始数据反查", t, func() {
		db := createTagEventRuleTestDB(t)
		// goconvey 会为每个叶子重新执行外层 Convey 体，导致每次 new 一个未提交事务；
		// 若不在此处及时回滚，多个叶子事务会在连接池上重叠持有行锁，引发 PostgreSQL 锁等待（单测挂死）。
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rawDB := createTagEventRuleRawDB(t)
		r := setupTagEventRuleTestRouter(db, rawDB)

		// 确定性 UUID：两条存在、一条不存在，用于验证命中与部分命中
		v1 := serializer.MustHexUUIDv4FromString("11111111-2222-3333-4444-555555555555")
		v2 := serializer.MustHexUUIDv4FromString("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
		v3 := serializer.MustHexUUIDv4FromString("bbbbbbbb-cccc-dddd-eeee-ffffffffffff")

		// 检测时间基准；入参时间范围为 [now-5m, now]（贴近检测窗口，验证预筛不丢命中）
		now := time.Now().UTC()
		reqIn := func(ids serializer.HexUUIDs) *TagEventRecordHitRecordsIn {
			return &TagEventRecordHitRecordsIn{
				Model:         models.TaggableModelKey(utils.MustTypeKey(&network.HttpTransport{})),
				IDs:           ids,
				CreatedAtFrom: now.Add(-5 * time.Minute),
				CreatedAtTo:   now,
			}
		}

		Convey("正常反查：按命中 IDs 与时间范围返回对应 http_transports 明细", func() {
			insertHttpTransportRow(rawDB, v1, middlewares.DefaultTenant, "GET", "api.example.com", "/admin/users")
			insertHttpTransportRow(rawDB, v2, middlewares.DefaultTenant, "GET", "api.example.com", "/admin/login")

			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRecordHitPath(), reqIn(serializer.HexUUIDs{v1, v2}))
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                          `json:"code"`
				Data *TagEventRecordHitRecordsOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data, ShouldNotBeNil)
			So(resp.Data.Items, ShouldHaveLength, 2)
			got := make(map[string]bool, len(resp.Data.Items))
			for _, item := range resp.Data.Items {
				So(item.Tenant, ShouldEqual, middlewares.DefaultTenant)
				got[item.ID.String()] = true
			}
			So(got, ShouldResemble, map[string]bool{v1.String(): true, v2.String(): true})
		})

		Convey("空 IDs 返回空 items", func() {
			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRecordHitPath(), reqIn(nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                          `json:"code"`
				Data *TagEventRecordHitRecordsOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data, ShouldNotBeNil)
			So(resp.Data.Items, ShouldHaveLength, 0)
		})

		Convey("未注册模型在绑定阶段被枚举校验拒绝（400）", func() {
			in := reqIn(serializer.HexUUIDs{v1})
			in.Model = "example.com/UnregisteredModel"

			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRecordHitPath(), in)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			var resp struct {
				Code int `json:"code"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, response.CodeBadBody)
		})

		Convey("timestamp 范围外的不返回：仅返回检测窗口内的命中行", func() {
			insertHttpTransportRow(rawDB, v1, middlewares.DefaultTenant, "GET", "api.example.com", "/admin/users")
			// 旧流量时间（timestamp 超出 [now-5m, now] 下界）的记录被精确过滤排除
			insertHttpTransportRowAt(rawDB, v3, middlewares.DefaultTenant, "GET", "api.example.com", "/admin/old", now.Add(-2*time.Hour))

			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRecordHitPath(), reqIn(serializer.HexUUIDs{v1, v3}))
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                          `json:"code"`
				Data *TagEventRecordHitRecordsOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data, ShouldNotBeNil)
			So(resp.Data.Items, ShouldHaveLength, 1)
			So(resp.Data.Items[0].ID.String(), ShouldEqual, v1.String())
		})

		Convey("精确过滤基于 timestamp：created_at 晚于窗口的 pcap 回放行仍返回", func() {
			// 模拟 pcap 回放/历史导入：流量时间在窗口内（timestamp=now-1min），
			// 入库时间远晚于窗口（created_at=now+2h），若按 created_at 上界过滤会误排
			insertHttpTransportRowMeta(rawDB, v1, middlewares.DefaultTenant, "GET", "api.example.com", "/admin/users", now.Add(-time.Minute), now.Add(2*time.Hour))

			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRecordHitPath(), reqIn(serializer.HexUUIDs{v1}))
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                          `json:"code"`
				Data *TagEventRecordHitRecordsOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data, ShouldNotBeNil)
			So(resp.Data.Items, ShouldHaveLength, 1)
			So(resp.Data.Items[0].ID.String(), ShouldEqual, v1.String())
		})

		Convey("IDs 含不存在的 id 时仅返回命中的行", func() {
			insertHttpTransportRow(rawDB, v1, middlewares.DefaultTenant, "GET", "api.example.com", "/admin/users")

			w := doTagEventRuleRequest(r, http.MethodPost, tagEventRecordHitPath(), reqIn(serializer.HexUUIDs{v1, v3}))
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp struct {
				Code int                          `json:"code"`
				Data *TagEventRecordHitRecordsOut `json:"data"`
			}
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			So(resp.Code, ShouldEqual, http.StatusOK)
			So(resp.Data, ShouldNotBeNil)
			So(resp.Data.Items, ShouldHaveLength, 1)
			So(resp.Data.Items[0].ID.String(), ShouldEqual, v1.String())
		})
	})
}
