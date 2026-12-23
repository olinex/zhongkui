package traffic

import (
	// 标准库
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	// 第三方
	"github.com/gin-gonic/gin"
	"github.com/kelindar/bitmap"
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/api"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// apiAggregationTestNodes 汇总测试用例构造的 API 树节点 ID，便于按语义引用。
type apiAggregationTestNodes struct {
	// Root 根节点
	Root serializer.HexUUID
	// TenantA 租户 A 的租户节点
	TenantA serializer.HexUUID
	// TenantB 租户 B 的租户节点
	TenantB serializer.HexUUID
	// EndpointA 租户 A 下的端点节点（有子节点）
	EndpointA serializer.HexUUID
	// MethodA 端点 A 下的方法节点（叶子）
	MethodA serializer.HexUUID
	// EndpointA2 租户 A 下的第二个端点节点（叶子）
	EndpointA2 serializer.HexUUID
	// EndpointB 租户 B 下的端点节点
	EndpointB serializer.HexUUID
}

// insertApiNodeHead 向 http_api_nodes_head 落一条节点行。
// 该表所有列均为 NOT NULL 且无默认值，因此除业务字段外还需填充 variants 与全部
// childs_* 统计列的空值；tenant 与生产快照一致：根节点为空串，其余节点为租户名；
// childsCount 与生产快照一致：由内存树中直接子节点的数量决定。
func insertApiNodeHead(db *database.DB, id serializer.HexUUID, tenant string, parent serializer.HexUUID, sequence uint32, nType models.NodeType, depth int64, key string, childsCount int64) {
	now := time.Now().UTC()
	node := &api.HttpApiNodeHead{
		Batch:                        1,
		Tenant:                       tenant,
		ID:                           id,
		Parent:                       parent,
		Sequence:                     sequence,
		NType:                        nType,
		VType:                        models.ValueTypeFix,
		Key:                          key,
		Depth:                        depth,
		ChildsCount:                  childsCount,
		Hits:                         0,
		Variants:                     []byte{},
		CreateTime:                   now,
		LastHitTime:                  now,
		ChildsPopularityN:            "0",
		ChildsPopularityLineSum:      "0",
		ChildsPopularitySquareSum:    "0",
		ChildsDispersionN:            "0",
		ChildsDispersionLineSum:      "0",
		ChildsDispersionSquareSum:    "0",
		ChildsConcentrationN:         "0",
		ChildsConcentrationLineSum:   "0",
		ChildsConcentrationSquareSum: "0",
	}
	if err := db.Create(node).Error; err != nil {
		panic("failed to insert api node head: " + err.Error())
	}
}

// insertApiMetaHead 向 http_api_meta_head 落一条 API 元信息行，最近命中时间取当前时间。
func insertApiMetaHead(db *database.DB, id serializer.HexUUID, tenant, method, apiPath string, hits int64) {
	insertApiMetaHeadAt(db, id, tenant, method, apiPath, hits, time.Now().UTC())
}

// insertApiMetaHeadAt 向 http_api_meta_head 落一条指定最近命中时间的元信息行，
// 用于构造活跃窗口内外的数据。
func insertApiMetaHeadAt(db *database.DB, id serializer.HexUUID, tenant, method, apiPath string, hits int64, lastHitTime time.Time) {
	now := time.Now().UTC()
	row := &api.HttpApiMetaHead{
		Batch:       1,
		Tenant:      tenant,
		Protocol:    models.ProtocolHTTP1,
		ID:          id,
		Method:      models.HTTPMethod(method),
		Api:         apiPath,
		Hits:        hits,
		StatusCodes: []int64{200},
		CreateTime:  now,
		LastHitTime: lastHitTime,
	}
	if err := db.Create(row).Error; err != nil {
		panic("failed to insert api meta head: " + err.Error())
	}
}

// insertApiMetaHeadWithProtocol 向 http_api_meta_head 落一条指定协议与命中次数的元信息行，
// 用于构造同一 API 在两种协议下各有一条元信息的场景。
func insertApiMetaHeadWithProtocol(
	db *database.DB, id serializer.HexUUID, tenant string, protocol models.Protocol, method, apiPath string, hits int64,
) {
	now := time.Now().UTC()
	row := &api.HttpApiMetaHead{
		Batch:       1,
		Tenant:      tenant,
		Protocol:    protocol,
		ID:          id,
		Method:      models.HTTPMethod(method),
		Api:         apiPath,
		Hits:        hits,
		StatusCodes: []int64{200},
		CreateTime:  now,
		LastHitTime: now,
	}
	if err := db.Create(row).Error; err != nil {
		panic("failed to insert api meta head: " + err.Error())
	}
}

// seedApiTreeHead 构造一棵包含两个租户子树的 head 快照。
func seedApiTreeHead(db *database.DB) apiAggregationTestNodes {
	nodes := apiAggregationTestNodes{
		Root:       serializer.NewHexUUIDv4(),
		TenantA:    serializer.NewHexUUIDv4(),
		TenantB:    serializer.NewHexUUIDv4(),
		EndpointA:  serializer.NewHexUUIDv4(),
		MethodA:    serializer.NewHexUUIDv4(),
		EndpointA2: serializer.NewHexUUIDv4(),
		EndpointB:  serializer.NewHexUUIDv4(),
	}
	nilUUID := serializer.NewNilHexUUIDv4()
	insertApiNodeHead(db, nodes.Root, "", nilUUID, 0, models.NodeTypeRoot, 0, "", 2)
	insertApiNodeHead(db, nodes.TenantA, "tenant-a", nodes.Root, 1, models.NodeTypeTenant, 1, "tenant-a", 2)
	insertApiNodeHead(db, nodes.TenantB, "tenant-b", nodes.Root, 2, models.NodeTypeTenant, 1, "tenant-b", 1)
	insertApiNodeHead(db, nodes.EndpointA, "tenant-a", nodes.TenantA, 2, models.NodeTypeEndpoint, 2, "api.example.com:443", 1)
	insertApiNodeHead(db, nodes.MethodA, "tenant-a", nodes.EndpointA, 3, models.NodeTypeMethod, 3, "GET", 0)
	insertApiNodeHead(db, nodes.EndpointA2, "tenant-a", nodes.TenantA, 4, models.NodeTypeEndpoint, 2, "web.example.com:443", 0)
	insertApiNodeHead(db, nodes.EndpointB, "tenant-b", nodes.TenantB, 3, models.NodeTypeEndpoint, 2, "b.example.com:443", 0)
	return nodes
}

// setupApiAggregationTestRouter 创建 API 聚合接口测试引擎。
// 租户直接写入上下文，聚焦处理器自身的租户隔离逻辑（租户解析由其它中间件用例覆盖）。
func setupApiAggregationTestRouter(db *database.DB, tenant string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(response.LocalizerCtxName, newTrafficTestLocalizer())
		c.Set(response.TranslatorCtxName, newTrafficTestTranslator())
		c.Set(middlewares.TenantCtxName, tenant)
		c.Next()
	})
	deps := views.Deps{Core: views.NewDBDeps(db)}
	r.POST("/traffic/api-meta/list", views.Bind(deps, ApiMetaListGet))
	r.POST("/traffic/api-meta/summary", views.Bind(deps, ApiMetaSummaryGet))
	r.POST("/traffic/api-tree/children", views.Bind(deps, ApiTreeChildrenGet))
	return r
}

// doApiAggregationRequest 发送一次 API 聚合接口请求。
func doApiAggregationRequest(r *gin.Engine, path string, body any) *httptest.ResponseRecorder {
	data, err := json.Marshal(body)
	if err != nil {
		panic("failed to marshal api aggregation test body: " + err.Error())
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// decodeApiTreeChildren 解析子节点响应中的 children 列表。
func decodeApiTreeChildren(w *httptest.ResponseRecorder) []*ApiTreeNodeOut {
	var resp struct {
		Data struct {
			Children []*ApiTreeNodeOut `json:"children"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		panic("failed to decode api tree children response: " + err.Error())
	}
	return resp.Data.Children
}

// decodeApiMetaList 解析元信息列表响应中的总数与条目。
func decodeApiMetaList(w *httptest.ResponseRecorder) (uint, []map[string]any) {
	var resp struct {
		Data struct {
			Total uint             `json:"total"`
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		panic("failed to decode api meta list response: " + err.Error())
	}
	return resp.Data.Total, resp.Data.Items
}

// TestApiTreeChildrenGet 覆盖 API 树懒加载接口的租户隔离与 childsCount 判定：
// 首层只返回当前租户的端点节点（不出现 ROOT / 租户节点），跨租户父节点返回空列表。
func TestApiTreeChildrenGet(t *testing.T) {
	Convey("测试 API 树子节点接口", t, func() {
		db := testdb.Core(t)
		nodes := seedApiTreeHead(db)
		r := setupApiAggregationTestRouter(db, "tenant-a")

		Convey("首层只返回当前租户的直接子节点", func() {
			w := doApiAggregationRequest(r, "/traffic/api-tree/children", map[string]any{})
			So(w.Code, ShouldEqual, http.StatusOK)
			children := decodeApiTreeChildren(w)
			So(children, ShouldHaveLength, 2)
			So(children[0].ID, ShouldEqual, nodes.EndpointA)
			So(children[0].NType, ShouldEqual, models.NodeTypeEndpoint)
			So(children[1].ID, ShouldEqual, nodes.EndpointA2)
			for _, child := range children {
				So(child.Parent, ShouldEqual, nodes.TenantA)
				So(child.ID, ShouldNotEqual, nodes.Root)
				So(child.NType, ShouldNotEqual, models.NodeTypeTenant)
			}
		})

		Convey("childsCount 反映直接子节点数量", func() {
			w := doApiAggregationRequest(r, "/traffic/api-tree/children", map[string]any{})
			children := decodeApiTreeChildren(w)
			byID := make(map[serializer.HexUUID]*ApiTreeNodeOut, len(children))
			for _, child := range children {
				byID[child.ID] = child
			}
			So(byID[nodes.EndpointA].ChildsCount, ShouldEqual, 1)
			So(byID[nodes.EndpointA2].ChildsCount, ShouldEqual, 0)
		})

		Convey("展开节点只返回其直接子节点", func() {
			w := doApiAggregationRequest(r, "/traffic/api-tree/children", map[string]any{"parentID": nodes.EndpointA.String()})
			So(w.Code, ShouldEqual, http.StatusOK)
			children := decodeApiTreeChildren(w)
			So(children, ShouldHaveLength, 1)
			So(children[0].ID, ShouldEqual, nodes.MethodA)
			So(children[0].Depth, ShouldEqual, 3)
			So(children[0].ChildsCount, ShouldEqual, 0)
		})

		Convey("跨租户父节点返回空列表", func() {
			w := doApiAggregationRequest(r, "/traffic/api-tree/children", map[string]any{"parentID": nodes.EndpointB.String()})
			So(w.Code, ShouldEqual, http.StatusOK)
			So(decodeApiTreeChildren(w), ShouldBeEmpty)
		})

		Convey("ROOT 节点不在租户子树内", func() {
			w := doApiAggregationRequest(r, "/traffic/api-tree/children", map[string]any{"parentID": nodes.Root.String()})
			So(w.Code, ShouldEqual, http.StatusOK)
			So(decodeApiTreeChildren(w), ShouldBeEmpty)
		})

		Convey("当前租户无租户节点时返回空列表", func() {
			otherRouter := setupApiAggregationTestRouter(db, "tenant-c")
			w := doApiAggregationRequest(otherRouter, "/traffic/api-tree/children", map[string]any{})
			So(w.Code, ShouldEqual, http.StatusOK)
			So(decodeApiTreeChildren(w), ShouldBeEmpty)
		})
	})
}

// TestApiTreeNodeStats 覆盖子节点聚类特征的可读换算：
// 样本数 / 线性和 / 平方和应还原为均值与标准差；无后代或原始值损坏时返回 nil。
func TestApiTreeNodeStats(t *testing.T) {
	Convey("测试子节点统计特征换算", t, func() {
		Convey("热度与值多样性换算为均值与标准差", func() {
			// 热度取值 1、3：均值 2、标准差 1；多样性取值 2、4：均值 3、标准差 1
			stats := apiTreeNodeStats(&api.HttpApiNodeHead{
				ChildsPopularityN:            "2",
				ChildsPopularityLineSum:      "4",
				ChildsPopularitySquareSum:    "10",
				ChildsConcentrationN:         "2",
				ChildsConcentrationLineSum:   "6",
				ChildsConcentrationSquareSum: "20",
			})
			So(stats, ShouldNotBeNil)
			So(stats.Popularity.N, ShouldEqual, 2)
			So(stats.Popularity.Mean, ShouldAlmostEqual, 2, 0.0001)
			So(stats.Popularity.Std, ShouldAlmostEqual, 1, 0.0001)
			So(stats.Concentration.N, ShouldEqual, 2)
			So(stats.Concentration.Mean, ShouldAlmostEqual, 3, 0.0001)
			So(stats.Concentration.Std, ShouldAlmostEqual, 1, 0.0001)
		})

		Convey("无后代节点时返回 nil", func() {
			So(apiTreeNodeStats(&api.HttpApiNodeHead{
				ChildsPopularityN:            "0",
				ChildsPopularityLineSum:      "0",
				ChildsPopularitySquareSum:    "0",
				ChildsConcentrationN:         "0",
				ChildsConcentrationLineSum:   "0",
				ChildsConcentrationSquareSum: "0",
			}), ShouldBeNil)
		})

		Convey("原始统计值损坏时返回 nil", func() {
			So(apiTreeNodeStats(&api.HttpApiNodeHead{
				ChildsPopularityN:            "not-a-number",
				ChildsPopularityLineSum:      "0",
				ChildsPopularitySquareSum:    "0",
				ChildsConcentrationN:         "0",
				ChildsConcentrationLineSum:   "0",
				ChildsConcentrationSquareSum: "0",
			}), ShouldBeNil)
		})
	})
}

// TestApiMetaListGet 覆盖 API 元信息列表接口的租户隔离与分页总数。
func TestApiMetaListGet(t *testing.T) {
	Convey("测试 API 元信息列表接口", t, func() {
		db := testdb.Core(t)
		ids := make([]serializer.HexUUID, 0, 11)
		for i := 0; i < 11; i++ {
			id := serializer.NewHexUUIDv4()
			ids = append(ids, id)
			insertApiMetaHead(db, id, "tenant-a", "GET", "/a", int64(i))
		}
		for i := 0; i < 2; i++ {
			insertApiMetaHead(db, serializer.NewHexUUIDv4(), "tenant-b", "POST", "/b", int64(i))
		}
		r := setupApiAggregationTestRouter(db, "tenant-a")

		Convey("只返回当前租户数据且总数只统计当前租户", func() {
			w := doApiAggregationRequest(r, "/traffic/api-meta/list", map[string]any{"page": 1, "pageSize": 10})
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeApiMetaList(w)
			So(total, ShouldEqual, 11)
			So(items, ShouldHaveLength, 10)
			for _, item := range items {
				So(item["tenant"], ShouldEqual, "tenant-a")
			}
		})

		Convey("第二页返回剩余条目且总数不变", func() {
			w := doApiAggregationRequest(r, "/traffic/api-meta/list", map[string]any{"page": 2, "pageSize": 10})
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeApiMetaList(w)
			So(total, ShouldEqual, 11)
			So(items, ShouldHaveLength, 1)
			So(items[0]["tenant"], ShouldEqual, "tenant-a")
		})

		Convey("按 id 等值过滤精确返回唯一记录（树节点点击定位）", func() {
			body := map[string]any{
				"page":     1,
				"pageSize": 10,
				"filterBy": map[string]any{
					"id": map[string]any{"action": "eq", "value": ids[0].String()},
				},
			}
			w := doApiAggregationRequest(r, "/traffic/api-meta/list", body)
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeApiMetaList(w)
			So(total, ShouldEqual, 1)
			So(items, ShouldHaveLength, 1)
			So(items[0]["id"], ShouldEqual, ids[0].String())
		})

		Convey("请求体伪造 tenant 过滤不改变数据范围", func() {
			body := map[string]any{
				"page":     1,
				"pageSize": 10,
				"filterBy": map[string]any{
					"tenant": map[string]any{"action": "eq", "value": "tenant-b"},
				},
			}
			w := doApiAggregationRequest(r, "/traffic/api-meta/list", body)
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeApiMetaList(w)
			So(total, ShouldEqual, 11)
			for _, item := range items {
				So(item["tenant"], ShouldEqual, "tenant-a")
			}
		})
	})
}

// decodeApiMetaSummary 解析元信息汇总响应。
func decodeApiMetaSummary(w *httptest.ResponseRecorder) ApiMetaSummaryOut {
	var resp struct {
		Data ApiMetaSummaryOut `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		panic("failed to decode api meta summary response: " + err.Error())
	}
	return resp.Data
}

// TestApiMetaSummaryGet 覆盖 API 元信息汇总接口的租户隔离、聚合口径与活跃窗口判定：
// 各计数只统计当前租户；活跃数只计入最近 24 小时内有命中的 API；无数据时全部为 0。
func TestApiMetaSummaryGet(t *testing.T) {
	Convey("测试 API 元信息汇总接口", t, func() {
		db := testdb.Core(t)
		r := setupApiAggregationTestRouter(db, "tenant-a")
		now := time.Now().UTC()
		methods := []string{"GET", "POST", "PUT"}

		// 当前租户 11 条（hits 0..10：总次数 55、均值 5、最大值 10、方法数 3）；
		// 偶数下标的最近命中时间在活跃窗口内，奇数下标早于 24 小时，用于区分活跃口径。
		for i := 0; i < 11; i++ {
			lastHit := now
			if i%2 == 1 {
				lastHit = now.Add(-25 * time.Hour)
			}
			insertApiMetaHeadAt(db, serializer.NewHexUUIDv4(), "tenant-a", methods[i%len(methods)], "/a", int64(i), lastHit)
		}
		// 其它租户数据带更大的命中次数与额外方法，一旦泄漏会同时破坏各计数
		for i := 0; i < 3; i++ {
			insertApiMetaHead(db, serializer.NewHexUUIDv4(), "tenant-b", "DELETE", "/b", 100)
		}

		Convey("只统计当前租户且聚合口径正确", func() {
			w := doApiAggregationRequest(r, "/traffic/api-meta/summary", map[string]any{})
			So(w.Code, ShouldEqual, http.StatusOK)
			out := decodeApiMetaSummary(w)
			So(out.TotalApis, ShouldEqual, 11)
			So(out.TotalHits, ShouldEqual, 55)
			So(out.AvgHits, ShouldAlmostEqual, 5, 0.0001)
			So(out.MaxHits, ShouldEqual, 10)
			So(out.MethodCount, ShouldEqual, 3)
			So(out.ActiveWindowHours, ShouldEqual, 24)
		})

		Convey("活跃数只计入最近 24 小时内有命中的 API", func() {
			w := doApiAggregationRequest(r, "/traffic/api-meta/summary", map[string]any{})
			So(w.Code, ShouldEqual, http.StatusOK)
			out := decodeApiMetaSummary(w)
			So(out.ActiveApis, ShouldEqual, 6)
		})

		Convey("无数据时各计数为 0", func() {
			emptyRouter := setupApiAggregationTestRouter(db, "tenant-c")
			w := doApiAggregationRequest(emptyRouter, "/traffic/api-meta/summary", map[string]any{})
			So(w.Code, ShouldEqual, http.StatusOK)
			out := decodeApiMetaSummary(w)
			So(out.TotalApis, ShouldEqual, 0)
			So(out.TotalHits, ShouldEqual, 0)
			So(out.AvgHits, ShouldEqual, 0)
			So(out.MaxHits, ShouldEqual, 0)
			So(out.MethodCount, ShouldEqual, 0)
			So(out.ActiveApis, ShouldEqual, 0)
			So(out.ActiveWindowHours, ShouldEqual, 24)
		})
	})
}

// TestApiTreeChildrenProtocolLayer 验证协议层节点可经树懒加载接口逐层返回：
// 端点 → 段 → 协议 → 方法，协议节点的类型与键随行下发，前端据此渲染协议分组。
func TestApiTreeChildrenProtocolLayer(t *testing.T) {
	Convey("协议层节点可正常返回", t, func() {
		db := testdb.Core(t)
		nilUUID := serializer.NewNilHexUUIDv4()
		rootID := serializer.NewHexUUIDv4()
		tenantID := serializer.NewHexUUIDv4()
		endpointID := serializer.NewHexUUIDv4()
		segmentID := serializer.NewHexUUIDv4()
		protocolID := serializer.NewHexUUIDv4()
		methodID := serializer.NewHexUUIDv4()

		insertApiNodeHead(db, rootID, "", nilUUID, 0, models.NodeTypeRoot, 0, "", 1)
		insertApiNodeHead(db, tenantID, "tenant-a", rootID, 1, models.NodeTypeTenant, 1, "tenant-a", 1)
		insertApiNodeHead(db, endpointID, "tenant-a", tenantID, 2, models.NodeTypeEndpoint, 2, "api.example.com:443", 1)
		insertApiNodeHead(db, segmentID, "tenant-a", endpointID, 3, models.NodeTypeSegment, 3, "users", 1)
		insertApiNodeHead(db, protocolID, "tenant-a", segmentID, 4, models.NodeTypeProtocol, 4, string(models.ProtocolHTTP2), 1)
		insertApiNodeHead(db, methodID, "tenant-a", protocolID, 5, models.NodeTypeMethod, 5, "GET", 0)

		r := setupApiAggregationTestRouter(db, "tenant-a")

		Convey("段节点的直接子节点为协议节点", func() {
			w := doApiAggregationRequest(r, "/traffic/api-tree/children", map[string]any{"parentID": segmentID.String()})
			So(w.Code, ShouldEqual, http.StatusOK)
			children := decodeApiTreeChildren(w)
			So(children, ShouldHaveLength, 1)
			So(children[0].ID, ShouldEqual, protocolID)
			So(children[0].NType, ShouldEqual, models.NodeTypeProtocol)
			So(children[0].VType, ShouldEqual, models.ValueTypeFix)
			So(children[0].Key, ShouldEqual, string(models.ProtocolHTTP2))
			So(children[0].ChildsCount, ShouldEqual, 1)
		})

		Convey("协议节点的直接子节点为方法节点", func() {
			w := doApiAggregationRequest(r, "/traffic/api-tree/children", map[string]any{"parentID": protocolID.String()})
			So(w.Code, ShouldEqual, http.StatusOK)
			children := decodeApiTreeChildren(w)
			So(children, ShouldHaveLength, 1)
			So(children[0].ID, ShouldEqual, methodID)
			So(children[0].NType, ShouldEqual, models.NodeTypeMethod)
			So(children[0].Key, ShouldEqual, "GET")
		})
	})
}

// TestApiMetaListProtocolFilter 覆盖 API 元信息列表的协议字段下发与协议过滤：
// 同一 api 在 h1 / h2 下各有一条元信息，按 protocol 过滤只返回对应协议，非法取值 400。
func TestApiMetaListProtocolFilter(t *testing.T) {
	Convey("测试 API 元信息列表的协议过滤", t, func() {
		db := testdb.Core(t)
		h1ID := serializer.NewHexUUIDv4()
		h2ID := serializer.NewHexUUIDv4()
		apiPath := "/api.example.com:443/users/<int>"
		insertApiMetaHeadWithProtocol(db, h1ID, "tenant-a", models.ProtocolHTTP1, "GET", apiPath, 3)
		insertApiMetaHeadWithProtocol(db, h2ID, "tenant-a", models.ProtocolHTTP2, "GET", apiPath, 7)
		r := setupApiAggregationTestRouter(db, "tenant-a")

		Convey("Out 返回协议字段", func() {
			w := doApiAggregationRequest(r, "/traffic/api-meta/list", map[string]any{"page": 1, "pageSize": 10})
			So(w.Code, ShouldEqual, http.StatusOK)
			_, items := decodeApiMetaList(w)
			So(items, ShouldHaveLength, 2)
			protocols := map[string]bool{}
			for _, item := range items {
				value, ok := item["protocol"].(string)
				So(ok, ShouldBeTrue)
				protocols[value] = true
			}
			So(protocols[string(models.ProtocolHTTP1)], ShouldBeTrue)
			So(protocols[string(models.ProtocolHTTP2)], ShouldBeTrue)
		})

		Convey("按协议过滤只返回该协议的元信息", func() {
			body := map[string]any{
				"page":     1,
				"pageSize": 10,
				"filterBy": map[string]any{
					"protocol": map[string]any{"action": "eq", "value": models.ProtocolHTTP2},
				},
			}
			w := doApiAggregationRequest(r, "/traffic/api-meta/list", body)
			So(w.Code, ShouldEqual, http.StatusOK)
			total, items := decodeApiMetaList(w)
			So(total, ShouldEqual, 1)
			So(items, ShouldHaveLength, 1)
			So(items[0]["id"], ShouldEqual, h2ID.String())
			So(items[0]["protocol"], ShouldEqual, string(models.ProtocolHTTP2))
			So(items[0]["hits"], ShouldEqual, float64(7))
		})

		Convey("非法协议取值按绑定校验拒绝", func() {
			body := map[string]any{
				"page":     1,
				"pageSize": 10,
				"filterBy": map[string]any{
					"protocol": map[string]any{"action": "eq", "value": "http3"},
				},
			}
			w := doApiAggregationRequest(r, "/traffic/api-meta/list", body)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

// TestVariantStats 覆盖节点自身变体离散度的计算口径：
// 变体数取变体位图的置位数，离散度 = 变体数 / 命中次数；固定值节点取值恒定，不参与统计。
func TestVariantStats(t *testing.T) {
	Convey("变体离散度计算", t, func() {
		variants := make(bitmap.Bitmap, 0, 1)
		variants.Set(1)
		variants.Set(1000)

		row := &api.HttpApiNodeHead{VType: models.ValueTypeString, Hits: 4, Variants: variants.ToBytes()}
		count, dispersion := variantStats(row)
		So(count, ShouldEqual, 2)
		So(dispersion, ShouldEqual, 0.5)

		Convey("固定值节点不统计变体", func() {
			fixed := &api.HttpApiNodeHead{VType: models.ValueTypeFix, Hits: 4, Variants: variants.ToBytes()}
			count, dispersion := variantStats(fixed)
			So(count, ShouldEqual, 0)
			So(dispersion, ShouldEqual, 0)
		})

		Convey("名称集合节点一次命中可引入多个变体，离散度可大于 1", func() {
			nameSet := &api.HttpApiNodeHead{VType: models.ValueTypeString, Hits: 1, Variants: variants.ToBytes()}
			count, dispersion := variantStats(nameSet)
			So(count, ShouldEqual, 2)
			So(dispersion, ShouldEqual, 2)
		})

		Convey("无命中的节点离散度为 0", func() {
			empty := &api.HttpApiNodeHead{VType: models.ValueTypeString}
			count, dispersion := variantStats(empty)
			So(count, ShouldEqual, 0)
			So(dispersion, ShouldEqual, 0)
		})
	})
}
