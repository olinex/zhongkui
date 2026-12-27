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
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/models/tag"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// tagStatsTestAPIPath 标签统计接口的测试路由：词云与热力图由同一接口返回。
const tagStatsTestAPIPath = "/traffic/api-meta/tag-stats"

// tagStatsTestAPI 标签统计用例统一的 API 路径模板，item 由方法 + 空格 + 该路径组成。
const tagStatsTestAPI = "/api.example.com:443/users/<int>"

// setupTagStatsTestRouter 创建标签统计接口测试引擎：注入本地化、租户与 core/raw 双库依赖。
func setupTagStatsTestRouter(db, rawDB *database.DB, tenant string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(response.LocalizerCtxName, newTrafficTestLocalizer())
		c.Set(response.TranslatorCtxName, newTrafficTestTranslator())
		c.Set(middlewares.TenantCtxName, tenant)
		c.Next()
	})
	deps := views.Deps{Core: views.NewDBDeps(db), Raw: views.NewDBDeps(rawDB)}
	r.POST(tagStatsTestAPIPath, views.Bind(deps, ApiMetaTagStatsGet))
	return r
}

// doTagStatsRequest 发送一次标签统计请求。
func doTagStatsRequest(r *gin.Engine, body any) *httptest.ResponseRecorder {
	data, err := json.Marshal(body)
	if err != nil {
		panic("failed to marshal tag stats test body: " + err.Error())
	}
	req := httptest.NewRequest(http.MethodPost, tagStatsTestAPIPath, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// decodeTagStats 解析标签统计响应：词云与热力图一次返回。
func decodeTagStats(w *httptest.ResponseRecorder) ApiMetaTagStatsOut {
	var resp struct {
		Data ApiMetaTagStatsOut `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		panic("failed to decode tag stats response: " + err.Error())
	}
	return resp.Data
}

// seedTagSumming 向 raw 库 tag_summings 落一条聚合行。
func seedTagSumming(rawDB *database.DB, tenant string, minute time.Time, tags []string, cnt uint) {
	seedTagSummingWithModel(rawDB, tenant, models.TaggableModelKeyHttpTransport, minute, tags, cnt)
}

// seedTagSummingWithModel 向 raw 库 tag_summings 落一条指定模型键的聚合行，
// 用于构造 h1 / h2 两个模型的 API 维度标签统计样本。
func seedTagSummingWithModel(rawDB *database.DB, tenant string, model models.TaggableModelKey, minute time.Time, tags []string, cnt uint) {
	row := &tag.TagSumming{
		Tenant:    tenant,
		Minute:    minute,
		Model:     model,
		Dimension: models.Dimension(tagAPIDimension),
		Item:      "GET " + tagStatsTestAPI,
		// 标识列带非空 CHECK：未细分的种子数据统一写入匿名标识
		ClientID: network.IdentityAnonymous,
		UserID:   network.IdentityAnonymous,
		Cnt:      cnt,
	}
	row.Tags = tags
	if err := rawDB.Create(row).Error; err != nil {
		panic("failed to insert tag summing: " + err.Error())
	}
}

// TestApiMetaTagStats 覆盖 API 元信息标签统计接口：
// 词云按标签聚合降序、热力图按桶汇总、limit 约束、租户隔离、指定标签过滤与时间范围校验。
func TestApiMetaTagStats(t *testing.T) {
	Convey("测试 API 元信息标签统计接口", t, func() {
		db := testdb.Core(t)
		rawDB := testdb.Raw(t)
		// 时间对齐到 5 分钟桶，保证桶起点可预期；窗口 50 分钟落在 5 分钟桶区间
		now := time.Now().UTC().Truncate(5 * time.Minute)
		from := now.Add(-40 * time.Minute)
		to := now.Add(10 * time.Minute)

		metaA := serializer.NewHexUUIDv4()
		metaB := serializer.NewHexUUIDv4()
		insertApiMetaHead(db, metaA, "tenant-a", "GET", tagStatsTestAPI, 6)
		insertApiMetaHead(db, metaB, "tenant-b", "GET", tagStatsTestAPI, 100)

		// tenant-a：标签 A 命中 5 次、B 命中 4 次，分布在两个 5 分钟桶
		seedTagSumming(rawDB, "tenant-a", from.Add(5*time.Minute), []string{"A"}, 2)
		seedTagSumming(rawDB, "tenant-a", from.Add(5*time.Minute), []string{"A", "B"}, 3)
		seedTagSumming(rawDB, "tenant-a", from.Add(10*time.Minute), []string{"B"}, 1)
		// tenant-b：同 API、同标签，用于验证租户隔离
		seedTagSumming(rawDB, "tenant-b", from.Add(5*time.Minute), []string{"A"}, 100)
		// tenant-a h2 模型：同 API、同标签，用于验证缺省协议按 h1 统计、不混入 h2 模型
		seedTagSummingWithModel(rawDB, "tenant-a", http2TagModel, from.Add(5*time.Minute), []string{"A"}, 21)

		r := setupTagStatsTestRouter(db, rawDB, "tenant-a")
		rangeBody := func(extra map[string]any) map[string]any {
			body := map[string]any{
				"id":            metaA.String(),
				"timestampFrom": from.Format(time.RFC3339),
				"timestampTo":   to.Format(time.RFC3339),
				"limit":         50,
			}
			for k, v := range extra {
				body[k] = v
			}
			return body
		}

		Convey("词云按标签聚合命中次数并降序", func() {
			w := doTagStatsRequest(r, rangeBody(nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			tags := decodeTagStats(w).Cloud.Tags
			So(tags, ShouldHaveLength, 2)
			So(tags[0].Tag, ShouldEqual, "A")
			So(tags[0].Count, ShouldEqual, 5)
			So(tags[1].Tag, ShouldEqual, "B")
			So(tags[1].Count, ShouldEqual, 4)
		})

		Convey("词云返回数量可由 limit 指定", func() {
			w := doTagStatsRequest(r, rangeBody(map[string]any{"limit": 1}))
			So(w.Code, ShouldEqual, http.StatusOK)
			tags := decodeTagStats(w).Cloud.Tags
			So(tags, ShouldHaveLength, 1)
			So(tags[0].Tag, ShouldEqual, "A")
		})

		Convey("词云缺少 limit 返回 400", func() {
			body := rangeBody(nil)
			delete(body, "limit")
			w := doTagStatsRequest(r, body)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("词云 limit 超出上限返回 400", func() {
			w := doTagStatsRequest(r, rangeBody(map[string]any{"limit": 201}))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("热力图未指定标签时按全部标签的命中次数汇总", func() {
			w := doTagStatsRequest(r, rangeBody(nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			heatmap := decodeTagStats(w).Heatmap
			So(heatmap.Tag, ShouldEqual, "")
			So(heatmap.BucketMinutes, ShouldEqual, 5)
			// 与词云口径一致：A(5) + B(4) = 9
			So(heatmap.Total, ShouldEqual, 9)
			// 只返回命中的桶：from+5m 为 A2+A3+B3，from+10m 为 B1
			So(heatmap.Buckets, ShouldHaveLength, 2)
			So(heatmap.Buckets[0].Start.UTC(), ShouldEqual, from.Add(5*time.Minute).UTC())
			So(heatmap.Buckets[0].Count, ShouldEqual, 8)
			So(heatmap.Buckets[1].Count, ShouldEqual, 1)
		})

		Convey("热力图指定标签时只统计该标签，词云不受影响", func() {
			w := doTagStatsRequest(r, rangeBody(map[string]any{"tag": "B"}))
			So(w.Code, ShouldEqual, http.StatusOK)
			stats := decodeTagStats(w)
			So(stats.Heatmap.Tag, ShouldEqual, "B")
			So(stats.Heatmap.Total, ShouldEqual, 4)
			So(stats.Heatmap.Buckets, ShouldHaveLength, 2)
			So(stats.Heatmap.Buckets[0].Count, ShouldEqual, 3)
			So(stats.Heatmap.Buckets[1].Count, ShouldEqual, 1)
			So(stats.Cloud.Tags, ShouldHaveLength, 2)
		})

		Convey("跨租户查询使用各自元信息与统计结果", func() {
			other := setupTagStatsTestRouter(db, rawDB, "tenant-b")
			w := doTagStatsRequest(other, map[string]any{
				"id":            metaB.String(),
				"timestampFrom": from.Format(time.RFC3339),
				"timestampTo":   to.Format(time.RFC3339),
				"limit":         50,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			tags := decodeTagStats(w).Cloud.Tags
			So(tags, ShouldHaveLength, 1)
			So(tags[0].Tag, ShouldEqual, "A")
			So(tags[0].Count, ShouldEqual, 100)
		})

		Convey("未知元信息返回 404", func() {
			w := doTagStatsRequest(r, map[string]any{
				"id":            serializer.NewHexUUIDv4().String(),
				"timestampFrom": from.Format(time.RFC3339),
				"timestampTo":   to.Format(time.RFC3339),
				"limit":         50,
			})
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})

		Convey("起止时间颠倒返回 400", func() {
			w := doTagStatsRequest(r, map[string]any{
				"id":            metaA.String(),
				"timestampFrom": to.Format(time.RFC3339),
				"timestampTo":   from.Format(time.RFC3339),
				"limit":         50,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("超过保留窗口的时间跨度返回 400", func() {
			w := doTagStatsRequest(r, map[string]any{
				"id":            metaA.String(),
				"timestampFrom": to.Add(-31 * 24 * time.Hour).Format(time.RFC3339),
				"timestampTo":   to.Format(time.RFC3339),
				"limit":         50,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}

// TestApiMetaTagStatsProtocolLocate 验证按 (protocol, id) 精确定位元信息：
// 同一路径模板在 h1 / h2 下各有一条元信息，协议与元信息不符视为不存在（404），
// 非法协议取值按绑定校验拒绝（400）；统计范围由协议推导（http2 即 h2 模型），不再接受 model 入参。
func TestApiMetaTagStatsProtocolLocate(t *testing.T) {
	Convey("测试 API 元信息标签统计的协议定位", t, func() {
		db := testdb.Core(t)
		rawDB := testdb.Raw(t)
		now := time.Now().UTC().Truncate(5 * time.Minute)
		from := now.Add(-20 * time.Minute)
		to := now.Add(10 * time.Minute)

		h1ID := serializer.NewHexUUIDv4()
		h2ID := serializer.NewHexUUIDv4()
		insertApiMetaHeadWithProtocol(db, h1ID, "tenant-a", models.ProtocolHTTP1, "GET", tagStatsTestAPI, 2)
		insertApiMetaHeadWithProtocol(db, h2ID, "tenant-a", models.ProtocolHTTP2, "GET", tagStatsTestAPI, 5)

		// 同一维度值下，两个模型的命中互不混合
		seedTagSummingWithModel(rawDB, "tenant-a", models.TaggableModelKeyHttpTransport, from.Add(5*time.Minute), []string{"A"}, 2)
		seedTagSummingWithModel(rawDB, "tenant-a", http2TagModel, from.Add(5*time.Minute), []string{"A"}, 5)

		r := setupTagStatsTestRouter(db, rawDB, "tenant-a")
		body := func(protocol models.Protocol) map[string]any {
			return map[string]any{
				"id":            h2ID.String(),
				"protocol":      protocol,
				"timestampFrom": from.Format(time.RFC3339),
				"timestampTo":   to.Format(time.RFC3339),
				"limit":         50,
			}
		}

		Convey("协议为 http2 时统计 h2 模型，不混入 h1", func() {
			w := doTagStatsRequest(r, body(models.ProtocolHTTP2))
			So(w.Code, ShouldEqual, http.StatusOK)
			stats := decodeTagStats(w)
			So(stats.Cloud.Tags, ShouldHaveLength, 1)
			So(stats.Cloud.Tags[0].Tag, ShouldEqual, "A")
			So(stats.Cloud.Tags[0].Count, ShouldEqual, 5)
			So(stats.Heatmap.Total, ShouldEqual, 5)
		})

		Convey("协议与元信息不符时视为元信息不存在", func() {
			w := doTagStatsRequest(r, body(models.ProtocolHTTP1))
			So(w.Code, ShouldEqual, http.StatusNotFound)
		})

		Convey("非法协议取值按绑定校验拒绝", func() {
			w := doTagStatsRequest(r, body("http3"))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})
	})
}
