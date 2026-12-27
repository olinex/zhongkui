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
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// 设备指纹标签统计接口的测试路由。
const fingerprintStatsPath = "/traffic/fingerprint/tag-stats"

// http2TagModel 是明文 HTTP/2 传输模型的目标模型类型键（枚举类 tagRuleModel 的 Value），
// 即统计接口 model 入参的 h2 取值。
var http2TagModel = models.TaggableModelKeyHttp2Transport

// newTrafficRawRouter 创建仅注入本地化与租户的空白测试引擎，供各只读接口测试按需绑定路由。
func newTrafficRawRouter(tenant string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(response.LocalizerCtxName, newTrafficTestLocalizer())
		c.Set(response.TranslatorCtxName, newTrafficTestTranslator())
		c.Set(middlewares.TenantCtxName, tenant)
		c.Next()
	})
	return r
}

// setupFingerprintTestRouter 创建设备指纹接口测试引擎：仅绑定标签统计路由。
func setupFingerprintTestRouter(rawDB *database.DB, tenant string) *gin.Engine {
	r := newTrafficRawRouter(tenant)
	deps := views.Deps{Raw: views.NewDBDeps(rawDB)}
	r.POST(fingerprintStatsPath, views.Bind(deps, FingerprintTagStatsGet))
	return r
}

// doTrafficPost 发送一次 JSON POST 请求并返回记录器。
func doTrafficPost(r *gin.Engine, path string, body any) *httptest.ResponseRecorder {
	data, err := json.Marshal(body)
	if err != nil {
		panic("failed to marshal traffic test body: " + err.Error())
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// decodeResponseCode 解析响应的业务码，用于断言 400 业务错误的具体错误码。
func decodeResponseCode(w *httptest.ResponseRecorder) int {
	var resp struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		panic("failed to decode response code: " + err.Error())
	}
	return resp.Code
}

// seedDimensionSumming 向 raw 库 tag_summings 落一条聚合行，由物化视图同步写入 dimension_summings。
func seedDimensionSumming(rawDB *database.DB, tenant string, dimension models.Dimension, item string, minute time.Time, tags []string, cnt uint) {
	seedDimensionSummingWithModel(rawDB, tenant, models.TaggableModelKeyHttpTransport, dimension, item, minute, tags, cnt)
}

// seedDimensionSummingWithModel 向 raw 库 tag_summings 落一条指定模型键的聚合行，
// 用于构造 h1 / h2 两个模型的维度与标签统计样本。
func seedDimensionSummingWithModel(rawDB *database.DB, tenant string, model models.TaggableModelKey, dimension models.Dimension, item string, minute time.Time, tags []string, cnt uint) {
	row := &tag.TagSumming{
		Tenant:    tenant,
		Minute:    minute,
		Model:     model,
		Dimension: models.Dimension(dimension),
		Item:      item,
		// 标识列带非空 CHECK：未细分的种子数据统一写入匿名标识
		ClientID: network.IdentityAnonymous,
		UserID:   network.IdentityAnonymous,
		Cnt:      cnt,
	}
	row.Tags = tags
	if err := rawDB.Create(row).Error; err != nil {
		panic("failed to insert traffic summing: " + err.Error())
	}
}

// decodeFingerprintStats 解析指纹签名标签统计响应：词云与热力图一次返回。
func decodeFingerprintStats(w *httptest.ResponseRecorder) FingerprintTagStatsOut {
	var resp struct {
		Data FingerprintTagStatsOut `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		panic("failed to decode fingerprint stats response: " + err.Error())
	}
	return resp.Data
}

// TestFingerprintTagStats 覆盖指纹签名标签统计接口：
// 词云聚合与截断、热力图按桶汇总、指定标签过滤、维度与时间跨度校验、跨租户空结果。
func TestFingerprintTagStats(t *testing.T) {
	Convey("测试设备指纹签名标签统计接口", t, func() {
		rawDB := testdb.Raw(t)
		// 时间对齐到 5 分钟桶，保证桶起点可预期；窗口 50 分钟落在 5 分钟桶区间
		now := time.Now().UTC().Truncate(5 * time.Minute)
		from := now.Add(-40 * time.Minute)
		to := now.Add(10 * time.Minute)

		// tenant-a 客户端维度：标签 A 命中 5 次、B 命中 4 次，分布在两个 5 分钟桶
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpClientSig, "sig-shared", from.Add(5*time.Minute), []string{"A"}, 2)
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpClientSig, "sig-shared", from.Add(5*time.Minute), []string{"A", "B"}, 3)
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpClientSig, "sig-shared", from.Add(10*time.Minute), []string{"B"}, 1)
		// tenant-a 服务端维度：同签名串，统计时不应混入客户端结果
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpServerSig, "sig-shared", from.Add(5*time.Minute), []string{"A"}, 50)
		// tenant-b 同签名同维度，用于验证租户隔离
		seedDimensionSumming(rawDB, "tenant-b", models.DimensionFPTcpClientSig, "sig-shared", from.Add(5*time.Minute), []string{"A"}, 100)
		// tenant-a h2 模型：与 h1 同维度同签名串，用于验证缺省按 h1 统计、显式 http2 时不混入 h1
		seedDimensionSummingWithModel(rawDB, "tenant-a", http2TagModel, models.DimensionFPTcpClientSig, "sig-shared", from.Add(5*time.Minute), []string{"A"}, 7)

		r := setupFingerprintTestRouter(rawDB, "tenant-a")
		statsBody := func(extra map[string]any) map[string]any {
			body := map[string]any{
				"dimension":     string(models.DimensionFPTcpClientSig),
				"item":          "sig-shared",
				"timestampFrom": from.Format(time.RFC3339),
				"timestampTo":   to.Format(time.RFC3339),
				"limit":         50,
			}
			for key, value := range extra {
				body[key] = value
			}
			return body
		}

		Convey("词云按标签聚合命中次数并降序", func() {
			w := doTrafficPost(r, fingerprintStatsPath, statsBody(nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			tags := decodeFingerprintStats(w).Cloud.Tags
			So(tags, ShouldHaveLength, 2)
			So(tags[0].Tag, ShouldEqual, "A")
			So(tags[0].Count, ShouldEqual, 5)
			So(tags[1].Tag, ShouldEqual, "B")
			So(tags[1].Count, ShouldEqual, 4)
		})

		Convey("词云返回数量可由 limit 指定", func() {
			w := doTrafficPost(r, fingerprintStatsPath, statsBody(map[string]any{"limit": 1}))
			So(w.Code, ShouldEqual, http.StatusOK)
			tags := decodeFingerprintStats(w).Cloud.Tags
			So(tags, ShouldHaveLength, 1)
			So(tags[0].Tag, ShouldEqual, "A")
		})

		Convey("热力图未指定标签时汇总全部标签命中", func() {
			w := doTrafficPost(r, fingerprintStatsPath, statsBody(nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			heatmap := decodeFingerprintStats(w).Heatmap
			So(heatmap.Tag, ShouldEqual, "")
			So(heatmap.BucketMinutes, ShouldEqual, 5)
			// 与词云口径一致：A(5) + B(4) = 9
			So(heatmap.Total, ShouldEqual, 9)
			So(heatmap.Buckets, ShouldHaveLength, 2)
			So(heatmap.Buckets[0].Start.UTC(), ShouldEqual, from.Add(5*time.Minute).UTC())
			So(heatmap.Buckets[0].Count, ShouldEqual, 8)
			So(heatmap.Buckets[1].Count, ShouldEqual, 1)
		})

		Convey("热力图指定标签时只统计该标签，词云不受影响", func() {
			w := doTrafficPost(r, fingerprintStatsPath, statsBody(map[string]any{"tag": "B"}))
			So(w.Code, ShouldEqual, http.StatusOK)
			stats := decodeFingerprintStats(w)
			So(stats.Heatmap.Tag, ShouldEqual, "B")
			So(stats.Heatmap.Total, ShouldEqual, 4)
			So(stats.Heatmap.Buckets, ShouldHaveLength, 2)
			So(stats.Heatmap.Buckets[0].Count, ShouldEqual, 3)
			So(stats.Heatmap.Buckets[1].Count, ShouldEqual, 1)
			So(stats.Cloud.Tags, ShouldHaveLength, 2)
		})

		Convey("服务端维度与客户端维度统计互不影响", func() {
			w := doTrafficPost(r, fingerprintStatsPath, statsBody(map[string]any{
				"dimension": string(models.DimensionFPTcpServerSig),
			}))
			So(w.Code, ShouldEqual, http.StatusOK)
			stats := decodeFingerprintStats(w)
			So(stats.Cloud.Tags, ShouldHaveLength, 1)
			So(stats.Cloud.Tags[0].Count, ShouldEqual, 50)
			So(stats.Heatmap.Total, ShouldEqual, 50)
		})

		Convey("跨租户查询返回空词云与空桶序列", func() {
			other := setupFingerprintTestRouter(rawDB, "tenant-empty")
			w := doTrafficPost(other, fingerprintStatsPath, statsBody(nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			stats := decodeFingerprintStats(w)
			So(stats.Cloud.Tags, ShouldHaveLength, 0)
			So(stats.Heatmap.Buckets, ShouldHaveLength, 0)
			So(stats.Heatmap.Total, ShouldEqual, 0)
		})

		Convey("非法维度返回 400", func() {
			w := doTrafficPost(r, fingerprintStatsPath, statsBody(map[string]any{"dimension": "api"}))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("缺少签名返回 400", func() {
			body := statsBody(nil)
			delete(body, "item")
			w := doTrafficPost(r, fingerprintStatsPath, body)
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("起止时间颠倒返回 400", func() {
			w := doTrafficPost(r, fingerprintStatsPath, statsBody(map[string]any{
				"timestampFrom": to.Format(time.RFC3339),
				"timestampTo":   from.Format(time.RFC3339),
			}))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("超过保留窗口的时间跨度返回 400", func() {
			w := doTrafficPost(r, fingerprintStatsPath, statsBody(map[string]any{
				"timestampFrom": to.Add(-31 * 24 * time.Hour).Format(time.RFC3339),
			}))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("缺省 protocol 等价显式 http1", func() {
			byDefault := doTrafficPost(r, fingerprintStatsPath, statsBody(nil))
			explicit := doTrafficPost(r, fingerprintStatsPath, statsBody(map[string]any{"protocol": "http1"}))
			So(byDefault.Code, ShouldEqual, http.StatusOK)
			So(explicit.Code, ShouldEqual, http.StatusOK)
			So(decodeFingerprintStats(explicit).Cloud, ShouldResemble, decodeFingerprintStats(byDefault).Cloud)
			So(decodeFingerprintStats(explicit).Heatmap.Total, ShouldEqual, decodeFingerprintStats(byDefault).Heatmap.Total)
		})

		Convey("显式 protocol=http2 只统计 h2 标签，不混入 h1", func() {
			w := doTrafficPost(r, fingerprintStatsPath, statsBody(map[string]any{"protocol": "http2"}))
			So(w.Code, ShouldEqual, http.StatusOK)
			stats := decodeFingerprintStats(w)
			So(stats.Cloud.Tags, ShouldHaveLength, 1)
			So(stats.Cloud.Tags[0].Tag, ShouldEqual, "A")
			So(stats.Cloud.Tags[0].Count, ShouldEqual, 7)
			So(stats.Heatmap.Total, ShouldEqual, 7)
		})

		Convey("非法 protocol 按绑定校验拒绝（400）", func() {
			w := doTrafficPost(r, fingerprintStatsPath, statsBody(map[string]any{"protocol": "http3"}))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(decodeResponseCode(w), ShouldEqual, response.CodeBadBody)
		})
	})
}
