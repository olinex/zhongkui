package recognizer

import (
	"context"
	"testing"
	"time"

	. "github.com/smartystreets/goconvey/convey"
	"gorm.io/datatypes"

	apithttp "zhongkuisec.com/zhongkui/internal/domain/apitree/http"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// newStoredTransport 构造一条可落库的 HTTP 流量（含合法 IP、必要时间字段）。
// 响应 HTTP 版本与标识列带非空约束，未识别的流量统一写入匿名标识。
func newStoredTransport(at time.Time, path string) *network.HttpTransport {
	clientIP, _ := serializer.NewIPAddr("192.168.1.100")
	serverIP, _ := serializer.NewIPAddr("10.0.0.8")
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
		HttpResponseLine:   network.HttpResponseLine{RspStatusCode: 200, RspHttpVersion: models.HTTPVersion11},
		HttpURI:            network.HttpURI{Scheme: "https", Host: "api.example.com", Path: path, Queries: datatypes.JSON("{}")},
		HttpRequestBody:    network.HttpRequestBody{Method: "GET"},
		HttpRequestHeaders: network.HttpRequestHeaders{ReqHdrUserAgent: "curl/8.0"},
		AppTailer: network.AppTailer{
			ClientStartTimestamp: at,
			ClientEndTimestamp:   at,
			ServerStartTimestamp: at,
			ServerEndTimestamp:   at,
		},
	}
}

// TestApiIdentificationEndToEnd 端到端验证 API 识别接入后的完整链路：
// 流量入库（无 API 归属）→ 批次学习生成 http_api_nodes/http_api_meta →
// 快照识别后续流量并回填 api/api_batch → 标签组合 + 窗口统计按 API 维度命中风险事件。
func TestApiIdentificationEndToEnd(t *testing.T) {
	Convey("API 识别全链路", t, func() {
		client := newEtcdTestClient(t)
		isolateSnapshotPrefix(t, client)
		raw := testdb.Raw(t)
		core := testdb.Core(t)
		cfg := runtimeTestConfig(t)
		logger, err := logging.NewDebugLogger()
		So(err, ShouldBeNil)
		ctx := context.Background()

		// 1. 模拟入库阶段：一条尚未识别 API 的流量落在目标批次窗口内
		now := time.Now().UTC()
		target := apithttp.BatchOf(now)
		targetTime := apithttp.BatchTime(target)
		ingested := newStoredTransport(targetTime.Add(-10*time.Minute), "/users/123")
		ingested.Tags = []string{"A", "B"}
		So(raw.Create(ingested).Error, ShouldBeNil)

		// 2. 触发一次批次学习：加载上一批次树 → 追加窗口流量 → 写回目标批次
		engine := New(cfg)
		learner := NewLearner(core, raw, logger, cfg, engine, nil)
		So(learner.Learn(ctx, now), ShouldBeNil)

		var nodeCount int64
		So(raw.Model(&api.HttpApiNode{}).Where("batch = ?", target).Count(&nodeCount).Error, ShouldBeNil)
		So(nodeCount, ShouldBeGreaterThan, int64(0))
		var metas []api.HttpApiMeta
		So(raw.Where("batch = ?", target).Find(&metas).Error, ShouldBeNil)
		So(metas, ShouldHaveLength, 1)
		So(string(metas[0].Method), ShouldEqual, "GET")
		So(metas[0].Api, ShouldContainSubstring, "/users/123")

		// 3. 模拟 apiStage：用学习后的快照识别新流量并回填 API 归属后入库
		recognized := newMatchedTransport("/users/123")
		// 学习侧流量由 newStoredTransport 构造，租户为 default，识别侧必须同租户才能命中
		recognized.Tenant = "default"
		result, err := engine.Match(HTTP1Input(recognized))
		So(err, ShouldBeNil)
		So(result.Api, ShouldEqual, metas[0].Api)
		So(result.Batch, ShouldEqual, target)

		recognized = newStoredTransport(now, "/users/123")
		recognized.Tags = []string{"A", "B"}
		recognized.ApiID = result.ApiID
		recognized.Api = result.Api
		recognized.ApiConfidence = result.Confidence
		recognized.ApiBatch = result.Batch
		So(raw.Create(recognized).Error, ShouldBeNil)

		// 再落一条同 API、同标签的流量：阈值必须为正且严格大于才计命中，
		// 窗口内需要至少两条命中记录才能在阈值 1 下触发事件
		repeated := newStoredTransport(now, "/users/123")
		repeated.Tags = []string{"A", "B"}
		repeated.ApiID = recognized.ApiID
		repeated.Api = recognized.Api
		repeated.ApiConfidence = recognized.ApiConfidence
		repeated.ApiBatch = recognized.ApiBatch
		So(raw.Create(repeated).Error, ShouldBeNil)

		// 4. 标签组合 + 窗口统计以 API 为聚合维度识别风险
		rules := []tagengine.DetectionRule{{
			Tenant:   "default",
			RuleID:   1,
			RuleName: "api-risk",
			Subject: tagengine.DetectionSubject{
				Model:     models.TaggableModelKeyHttpTransport,
				Dimension: models.DimensionAPI,
			},
			Conditions: []tagengine.DetectionCondition{{
				ConditionID:   10,
				ConditionName: "api risky path",
				Window:        serializer.DurationNS(30 * time.Minute),
				Threshold:     1,
				Expression:    "A AND B",
			}},
		}}
		events, err := tagengine.Detect(ctx, raw, rules, time.Now().UTC())
		So(err, ShouldBeNil)
		So(events, ShouldHaveLength, 1)
		So(events[0].Hits, ShouldHaveLength, 1)
		So(events[0].Hits[0].Item, ShouldEqual, "GET "+result.Api)
		So(events[0].Hits[0].Count, ShouldBeGreaterThan, uint64(1))
		So(events[0].Hits[0].IDs, ShouldContain, recognized.ID)
	})
}
