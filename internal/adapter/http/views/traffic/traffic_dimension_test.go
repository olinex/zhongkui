package traffic

import (
	// 标准库
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	// 第三方
	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/tagengine"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// 通用维度聚合接口的测试路由。
const (
	dimensionListPath    = "/traffic/dimension/list"
	dimensionSummaryPath = "/traffic/dimension/summary"
)

// setupDimensionTestRouter 创建通用维度接口测试引擎：绑定列表与汇总路由。
func setupDimensionTestRouter(rawDB *database.DB, tenant string) *gin.Engine {
	r := newTrafficRawRouter(tenant)
	deps := views.Deps{Raw: views.NewDBDeps(rawDB)}
	r.POST(dimensionListPath, views.Bind(deps, DimensionListGet))
	r.POST(dimensionSummaryPath, views.Bind(deps, DimensionSummaryGet))
	return r
}

// dimensionListData 通用维度列表响应的数据体：total + 投影后的字段映射。
type dimensionListData struct {
	Total uint             `json:"total"`
	Items []map[string]any `json:"items"`
}

// decodeDimensionList 解析通用维度列表响应。
func decodeDimensionList(w *httptest.ResponseRecorder) dimensionListData {
	var resp struct {
		Data dimensionListData `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		panic("failed to decode dimension list response: " + err.Error())
	}
	return resp.Data
}

// dimensionItemHits 取出投影项中的命中次数（JSON 数值统一解码为 float64）。
func dimensionItemHits(t *testing.T, item map[string]any) int64 {
	t.Helper()
	value, ok := item["hits"].(float64)
	if !ok {
		t.Fatalf("dimension list item has no numeric hits: %#v", item)
	}
	return int64(value)
}

// dimensionItemTime 取出投影项中的时间字段（RFC3339 字符串）。
func dimensionItemTime(t *testing.T, item map[string]any, key string) time.Time {
	t.Helper()
	value, ok := item[key].(string)
	if !ok {
		t.Fatalf("dimension list item has no string %s: %#v", key, item)
	}
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatalf("dimension list item %s is not a timestamp: %v", key, err)
	}
	return parsed.UTC()
}

// decodeDimensionSummary 解析通用维度汇总响应。
func decodeDimensionSummary(w *httptest.ResponseRecorder) DimensionSummaryOut {
	var resp struct {
		Data DimensionSummaryOut `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		panic("failed to decode dimension summary response: " + err.Error())
	}
	return resp.Data
}

// TestDimensionList 覆盖通用维度聚合列表接口：
// 维度隔离（客户端 / 服务端 / API）、聚合口径（hits / firstSeen / lastSeen）、租户隔离、
// 非法 / 缺失维度、筛选与排序、字段投影、空数据与 180 天保留窗口。
func TestDimensionList(t *testing.T) {
	Convey("测试通用维度聚合列表接口", t, func() {
		rawDB := testdb.Raw(t)
		base := time.Now().UTC().Truncate(time.Minute)
		first := base.Add(-9 * time.Minute)
		last := base.Add(-1 * time.Minute)

		// tenant-a 客户端维度：同一维度值命中两次，分布在不同分钟，用于验证聚合口径
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpClientSig, "sig-shared", first, []string{"A"}, 2)
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpClientSig, "sig-shared", last, []string{"A"}, 3)
		// tenant-a 客户端维度的另一个维度值
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpClientSig, "sig-other", base.Add(-5*time.Minute), []string{"B"}, 1)
		// tenant-a 服务端维度：与客户端同维度值，维度隔离后应单独统计
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpServerSig, "sig-shared", base.Add(-3*time.Minute), []string{"A"}, 7)
		// tenant-a API 维度：同一通用接口的另一种维度取值
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionAPI, "GET /api.example.com:443/users/<int>", base.Add(-4*time.Minute), []string{"C"}, 9)
		// tenant-a 客户端标识维度：标识值作为维度 item，验证 dimension='clientId' 直接复用同一接口
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionClientID, "client-a", base.Add(-4*time.Minute), []string{"A"}, 6)
		// tenant-b 同名同维度值，用于验证租户隔离
		seedDimensionSumming(rawDB, "tenant-b", models.DimensionFPTcpClientSig, "sig-shared", base.Add(-2*time.Minute), []string{"A"}, 100)
		// tenant-a h2 模型：与 h1 同维度同维度值，用于验证 model 缺省等价 h1、显式 h2 时不混入 h1
		seedDimensionSummingWithModel(rawDB, "tenant-a", http2TagModel, models.DimensionFPTcpClientSig, "sig-shared", base.Add(-6*time.Minute), []string{"H"}, 11)

		r := setupDimensionTestRouter(rawDB, "tenant-a")
		// dimensionFilter 必选维度过滤条件：维度以 FilterBy.dimension 传递，动作为等值
		dimensionFilter := func(dimension models.Dimension) map[string]any {
			return map[string]any{"action": "eq", "value": string(dimension)}
		}
		// listBody 以必选维度为默认条件的列表请求体：不指定协议时同时统计 h1 + h2
		listBody := func(dimension models.Dimension, extra map[string]any) map[string]any {
			body := map[string]any{
				"page":     1,
				"pageSize": 20,
				"filterBy": map[string]any{
					"dimension": dimensionFilter(dimension),
				},
			}
			for key, value := range extra {
				body[key] = value
			}
			return body
		}
		// listBodyWithFilters 在必选维度过滤之外追加其它筛选条件的列表请求体
		listBodyWithFilters := func(dimension models.Dimension, filters map[string]any, extra map[string]any) map[string]any {
			merged := map[string]any{
				"dimension": dimensionFilter(dimension),
			}
			for key, value := range filters {
				merged[key] = value
			}
			body := map[string]any{
				"page":     1,
				"pageSize": 20,
				"filterBy": merged,
			}
			for key, value := range extra {
				body[key] = value
			}
			return body
		}

		Convey("客户端维度按协议与维度值独立聚合命中次数与首末命中时间", func() {
			w := doTrafficPost(r, dimensionListPath, listBody(models.DimensionFPTcpClientSig, nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			// h1 两个签名 + h2 一个签名：同名签名跨协议不合并
			So(resp.Total, ShouldEqual, 3)
			So(resp.Items, ShouldHaveLength, 3)

			// 默认按 hits 倒序：h2 sig-shared（11）在前，其后是 h1 sig-shared（2+3）与 sig-other（1）
			sharedH2 := resp.Items[0]
			So(sharedH2["item"], ShouldEqual, "sig-shared")
			So(sharedH2["protocol"], ShouldEqual, "http2")
			So(dimensionItemHits(t, sharedH2), ShouldEqual, 11)
			sharedH1 := resp.Items[1]
			So(sharedH1["item"], ShouldEqual, "sig-shared")
			So(sharedH1["protocol"], ShouldEqual, "http1")
			So(dimensionItemHits(t, sharedH1), ShouldEqual, 5)
			So(dimensionItemTime(t, sharedH1, "firstSeen"), ShouldEqual, first)
			So(dimensionItemTime(t, sharedH1, "lastSeen"), ShouldEqual, last)
			So(resp.Items[2]["protocol"], ShouldEqual, "http1")
			So(dimensionItemHits(t, resp.Items[2]), ShouldEqual, 1)
		})

		Convey("服务端维度与客户端维度互不混淆", func() {
			w := doTrafficPost(r, dimensionListPath, listBody(models.DimensionFPTcpServerSig, nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			So(resp.Total, ShouldEqual, 1)
			So(resp.Items[0]["item"], ShouldEqual, "sig-shared")
			So(resp.Items[0]["protocol"], ShouldEqual, "http1")
			So(dimensionItemHits(t, resp.Items[0]), ShouldEqual, 7)
		})

		Convey("API 维度走同一接口", func() {
			w := doTrafficPost(r, dimensionListPath, listBody(models.DimensionAPI, nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			So(resp.Total, ShouldEqual, 1)
			So(resp.Items[0]["item"], ShouldEqual, "GET /api.example.com:443/users/<int>")
			So(dimensionItemHits(t, resp.Items[0]), ShouldEqual, 9)
		})

		Convey("客户端标识维度复用同一接口直接查询", func() {
			w := doTrafficPost(r, dimensionListPath, listBody(models.DimensionClientID, nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			So(resp.Total, ShouldEqual, 1)
			So(resp.Items[0]["item"], ShouldEqual, "client-a")
			So(resp.Items[0]["protocol"], ShouldEqual, "http1")
			So(dimensionItemHits(t, resp.Items[0]), ShouldEqual, 6)
		})

		Convey("租户隔离：看不到其它租户的同名维度值统计", func() {
			other := setupDimensionTestRouter(rawDB, "tenant-b")
			w := doTrafficPost(other, dimensionListPath, listBody(models.DimensionFPTcpClientSig, nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			So(resp.Total, ShouldEqual, 1)
			So(resp.Items, ShouldHaveLength, 1)
			So(dimensionItemHits(t, resp.Items[0]), ShouldEqual, 100)
		})

		Convey("筛选条件无法覆盖租户约束", func() {
			w := doTrafficPost(r, dimensionListPath, listBodyWithFilters(models.DimensionFPTcpClientSig, map[string]any{
				"item": map[string]any{"action": "ctn", "value": "sig"},
				"hits": map[string]any{"action": "gte", "value": 100},
			}, nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			// 租户 A 的最大命中为 9，hits >= 100 只可能命中租户 B 的行，应为空
			So(decodeDimensionList(w).Total, ShouldEqual, 0)
		})

		Convey("维度值筛选与排序条件生效", func() {
			w := doTrafficPost(r, dimensionListPath, listBodyWithFilters(models.DimensionFPTcpClientSig, map[string]any{
				"item": map[string]any{"action": "ctn", "value": "other"},
			}, map[string]any{
				"orderBy": []map[string]any{{"name": "hits", "order": 1}},
			}))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			So(resp.Total, ShouldEqual, 1)
			So(resp.Items[0]["item"], ShouldEqual, "sig-other")
		})

		Convey("按最近命中时间排序", func() {
			w := doTrafficPost(r, dimensionListPath, listBody(models.DimensionFPTcpClientSig, map[string]any{
				"orderBy": []map[string]any{{"name": "lastSeen", "order": 1}},
			}))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			So(resp.Items, ShouldHaveLength, 3)
			// 升序：h2 sig-shared 最近命中 base-6m，sig-other base-5m，h1 sig-shared base-1m
			So(resp.Items[0]["item"], ShouldEqual, "sig-shared")
			So(resp.Items[0]["protocol"], ShouldEqual, "http2")
			So(resp.Items[1]["item"], ShouldEqual, "sig-other")
			So(resp.Items[2]["protocol"], ShouldEqual, "http1")
		})

		Convey("关键词检索只作用于维度值列，同签名跨协议各返回一行", func() {
			w := doTrafficPost(r, dimensionListPath, listBody(models.DimensionFPTcpClientSig, map[string]any{
				"keyword": map[string]any{"value": "shared"},
			}))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			So(resp.Total, ShouldEqual, 2)
			protocols := make([]string, 0, len(resp.Items))
			for _, item := range resp.Items {
				So(item["item"], ShouldEqual, "sig-shared")
				protocols = append(protocols, item["protocol"].(string))
			}
			So(protocols, ShouldContain, "http1")
			So(protocols, ShouldContain, "http2")
		})

		Convey("字段投影只返回请求字段", func() {
			w := doTrafficPost(r, dimensionListPath, listBody(models.DimensionFPTcpClientSig, map[string]any{
				"fields": []string{"item", "protocol"},
			}))
			So(w.Code, ShouldEqual, http.StatusOK)
			item := decodeDimensionList(w).Items[0]
			So(item, ShouldHaveLength, 2)
			So(item["item"], ShouldEqual, "sig-shared")
			So(item["protocol"], ShouldEqual, "http2")
		})

		Convey("缺少维度过滤返回 400", func() {
			w := doTrafficPost(r, dimensionListPath, map[string]any{
				"page":     1,
				"pageSize": 20,
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("缺少维度动作返回 400", func() {
			w := doTrafficPost(r, dimensionListPath, map[string]any{
				"page":     1,
				"pageSize": 20,
				"filterBy": map[string]any{"dimension": map[string]any{"value": string(models.DimensionFPTcpClientSig)}},
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("未注册维度返回 400", func() {
			w := doTrafficPost(r, dimensionListPath, map[string]any{
				"page":     1,
				"pageSize": 20,
				"filterBy": map[string]any{"dimension": map[string]any{"action": "eq", "value": "unknownDimension"}},
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("无聚合数据时返回空列表与总数 0", func() {
			empty := setupDimensionTestRouter(rawDB, "tenant-empty")
			w := doTrafficPost(empty, dimensionListPath, listBody(models.DimensionFPTcpClientSig, nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			So(resp.Total, ShouldEqual, 0)
			So(resp.Items, ShouldHaveLength, 0)
		})

		Convey("超过 180 天保留窗口的维度值不计入列表", func() {
			// 179 天前在窗口内，181 天前已超出维度汇总表保留窗口
			seedDimensionSumming(rawDB, "tenant-window", models.DimensionFPTcpClientSig, "sig-active", base.AddDate(0, 0, -179), []string{"A"}, 2)
			seedDimensionSumming(rawDB, "tenant-window", models.DimensionFPTcpClientSig, "sig-expired", base.AddDate(0, 0, -181), []string{"A"}, 3)
			windowRouter := setupDimensionTestRouter(rawDB, "tenant-window")
			w := doTrafficPost(windowRouter, dimensionListPath, listBody(models.DimensionFPTcpClientSig, nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			So(resp.Total, ShouldEqual, 1)
			So(resp.Items, ShouldHaveLength, 1)
			So(resp.Items[0]["item"], ShouldEqual, "sig-active")
			So(dimensionItemHits(t, resp.Items[0]), ShouldEqual, 2)
		})

		Convey("filterBy.protocol 等值过滤只统计 h2 维度值，不混入 h1", func() {
			w := doTrafficPost(r, dimensionListPath, listBodyWithFilters(models.DimensionFPTcpClientSig, map[string]any{
				"protocol": map[string]any{"action": "eq", "value": "http2"},
			}, nil))
			So(w.Code, ShouldEqual, http.StatusOK)
			resp := decodeDimensionList(w)
			So(resp.Total, ShouldEqual, 1)
			So(resp.Items, ShouldHaveLength, 1)
			So(resp.Items[0]["item"], ShouldEqual, "sig-shared")
			So(resp.Items[0]["protocol"], ShouldEqual, "http2")
			So(dimensionItemHits(t, resp.Items[0]), ShouldEqual, 11)
		})

		Convey("非法 protocol 按绑定校验拒绝（400）", func() {
			w := doTrafficPost(r, dimensionListPath, listBodyWithFilters(models.DimensionFPTcpClientSig, map[string]any{
				"protocol": map[string]any{"action": "eq", "value": "http3"},
			}, nil))
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(decodeResponseCode(w), ShouldEqual, response.CodeBadBody)
		})
	})
}

// TestDimensionSummary 覆盖通用维度汇总接口：
// 指定维度分项、全部维度、去重口径、租户隔离、未注册维度、空数据与 180 天保留窗口。
func TestDimensionSummary(t *testing.T) {
	Convey("测试通用维度汇总接口", t, func() {
		rawDB := testdb.Raw(t)
		base := time.Now().UTC().Truncate(time.Minute)

		// tenant-a 客户端维度：两个维度值，各命中多次（hits 按行累加，维度值数去重）
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpClientSig, "sig-a", base.Add(-3*time.Minute), []string{"A"}, 2)
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpClientSig, "sig-a", base.Add(-2*time.Minute), []string{"A"}, 3)
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpClientSig, "sig-b", base.Add(-2*time.Minute), []string{"B"}, 4)
		// tenant-a 服务端维度：一个维度值
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionFPTcpServerSig, "sig-c", base.Add(-1*time.Minute), []string{"C"}, 5)
		// tenant-a API 维度：两个维度值
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionAPI, "GET /api.example.com:443/users/<int>", base.Add(-4*time.Minute), []string{"D"}, 9)
		seedDimensionSumming(rawDB, "tenant-a", models.DimensionAPI, "POST /api.example.com:443/orders/<int>", base.Add(-4*time.Minute), []string{"D"}, 1)
		// tenant-b 的数据不应计入 tenant-a 的汇总
		seedDimensionSumming(rawDB, "tenant-b", models.DimensionFPTcpClientSig, "sig-a", base.Add(-1*time.Minute), []string{"A"}, 100)
		// tenant-a h2 模型：与 h1 使用同一签名串，用于验证同一签名跨协议被独立计数
		seedDimensionSummingWithModel(rawDB, "tenant-a", http2TagModel, models.DimensionFPTcpClientSig, "sig-a", base.Add(-2*time.Minute), []string{"H"}, 6)

		r := setupDimensionTestRouter(rawDB, "tenant-a")

		Convey("按指定维度分项统计并给出各自计数", func() {
			w := doTrafficPost(r, dimensionSummaryPath, map[string]any{
				"dimensions": []string{string(models.DimensionFPTcpClientSig), string(models.DimensionFPTcpServerSig)},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			out := decodeDimensionSummary(w)
			So(out.Items, ShouldHaveLength, 2)
			// 按维度取值升序：fpTcpClientSig 在 fpTcpServerSig 之前
			// 客户端维度缺省统计两种协议：h1 的 sig-a/sig-b 与 h2 的 sig-a 各计一个（协议 × 签名）
			So(out.Items[0].Dimension, ShouldEqual, models.DimensionFPTcpClientSig)
			So(out.Items[0].Items, ShouldEqual, 3)
			So(out.Items[0].Hits, ShouldEqual, 15)
			So(out.Items[1].Dimension, ShouldEqual, models.DimensionFPTcpServerSig)
			So(out.Items[1].Items, ShouldEqual, 1)
			So(out.Items[1].Hits, ShouldEqual, 5)
		})

		Convey("未指定维度时汇总全部已注册维度", func() {
			w := doTrafficPost(r, dimensionSummaryPath, map[string]any{})
			So(w.Code, ShouldEqual, http.StatusOK)
			out := decodeDimensionSummary(w)
			So(out.Items, ShouldHaveLength, 3)
			So(out.Items[0].Dimension, ShouldEqual, models.DimensionAPI)
			So(out.Items[0].Items, ShouldEqual, 2)
			So(out.Items[0].Hits, ShouldEqual, 10)
			So(out.Items[1].Dimension, ShouldEqual, models.DimensionFPTcpClientSig)
			So(out.Items[2].Dimension, ShouldEqual, models.DimensionFPTcpServerSig)
		})

		Convey("租户隔离：看不到其它租户的计数", func() {
			other := setupDimensionTestRouter(rawDB, "tenant-b")
			w := doTrafficPost(other, dimensionSummaryPath, map[string]any{
				"dimensions": []string{string(models.DimensionFPTcpClientSig)},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			out := decodeDimensionSummary(w)
			So(out.Items, ShouldHaveLength, 1)
			So(out.Items[0].Items, ShouldEqual, 1)
			So(out.Items[0].Hits, ShouldEqual, 100)
		})

		Convey("重复维度返回 400", func() {
			w := doTrafficPost(r, dimensionSummaryPath, map[string]any{
				"dimensions": []string{string(models.DimensionFPTcpClientSig), string(models.DimensionFPTcpClientSig)},
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("已注册维度全部通过 enum 校验", func() {
			// tagEventDimension 由 models/tag 的维度常量注册，tagengine 也从同一组常量派生维度
			values := make([]string, 0)
			for _, dimension := range tagengine.AllDimensions() {
				values = append(values, string(dimension))
			}
			So(values, ShouldNotBeEmpty)
			w := doTrafficPost(r, dimensionSummaryPath, map[string]any{
				"dimensions": values,
			})
			So(w.Code, ShouldEqual, http.StatusOK)
		})

		Convey("未注册维度返回 400", func() {
			w := doTrafficPost(r, dimensionSummaryPath, map[string]any{
				"dimensions": []string{"unknownDimension"},
			})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
		})

		Convey("无聚合数据时返回空分项", func() {
			empty := setupDimensionTestRouter(rawDB, "tenant-empty")
			w := doTrafficPost(empty, dimensionSummaryPath, map[string]any{})
			So(w.Code, ShouldEqual, http.StatusOK)
			So(decodeDimensionSummary(w).Items, ShouldHaveLength, 0)
		})

		Convey("超过 180 天保留窗口的命中不计入汇总", func() {
			seedDimensionSumming(rawDB, "tenant-window", models.DimensionFPTcpClientSig, "sig-active", base.AddDate(0, 0, -179), []string{"A"}, 6)
			seedDimensionSumming(rawDB, "tenant-window", models.DimensionFPTcpClientSig, "sig-expired", base.AddDate(0, 0, -181), []string{"A"}, 4)
			windowRouter := setupDimensionTestRouter(rawDB, "tenant-window")
			w := doTrafficPost(windowRouter, dimensionSummaryPath, map[string]any{
				"dimensions": []string{string(models.DimensionFPTcpClientSig), string(models.DimensionFPTcpServerSig)},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			out := decodeDimensionSummary(w)
			So(out.Items, ShouldHaveLength, 1)
			So(out.Items[0].Items, ShouldEqual, 1)
			So(out.Items[0].Hits, ShouldEqual, 6)
		})

		Convey("显式 protocol=http1 只统计 h1 命中，不混入 h2", func() {
			w := doTrafficPost(r, dimensionSummaryPath, map[string]any{
				"protocol":   "http1",
				"dimensions": []string{string(models.DimensionFPTcpClientSig)},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			out := decodeDimensionSummary(w)
			So(out.Items, ShouldHaveLength, 1)
			So(out.Items[0].Dimension, ShouldEqual, models.DimensionFPTcpClientSig)
			So(out.Items[0].Items, ShouldEqual, 2)
			So(out.Items[0].Hits, ShouldEqual, 9)
		})

		Convey("显式 protocol=http2 只统计 h2 命中，不混入 h1", func() {
			w := doTrafficPost(r, dimensionSummaryPath, map[string]any{
				"protocol":   "http2",
				"dimensions": []string{string(models.DimensionFPTcpClientSig)},
			})
			So(w.Code, ShouldEqual, http.StatusOK)
			out := decodeDimensionSummary(w)
			So(out.Items, ShouldHaveLength, 1)
			So(out.Items[0].Dimension, ShouldEqual, models.DimensionFPTcpClientSig)
			So(out.Items[0].Items, ShouldEqual, 1)
			So(out.Items[0].Hits, ShouldEqual, 6)
		})

		Convey("非法 protocol 按绑定校验拒绝（400）", func() {
			w := doTrafficPost(r, dimensionSummaryPath, map[string]any{"protocol": "http3"})
			So(w.Code, ShouldEqual, http.StatusBadRequest)
			So(decodeResponseCode(w), ShouldEqual, response.CodeBadBody)
		})
	})
}
