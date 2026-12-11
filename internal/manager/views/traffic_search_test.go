package views

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"
	"github.com/smartystreets/goconvey/convey"
)

// TestIpv4TcpListGetSearchInBinding 验证流量列表请求体与后端契约的一致性：
// createdAtFrom/createdAtTo（分区裁剪）必填；timestampFrom/timestampTo 选填，
// 只关心采集时间时才提供；当前租户由 X-Tenant 请求头注入，不作为搜索过滤字段。
func TestIpv4TcpListGetSearchInBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)

	convey.Convey("完整时间范围请求体应绑定成功", t, func() {
		body := `{
			"greedy": false,
			"page": 1,
			"pageSize": 10,
			"orderBy": [{"name": "timestamp", "order": -1}],
			"filterBy": {
				"timestampFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
				"timestampTo": {"action": "lte", "value": "2026-08-20T23:59:59Z"},
				"createdAtFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
				"createdAtTo": {"action": "lte", "value": "2026-08-20T23:59:59Z"}
			}
		}`

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")

		var in Ipv4TcpListGetSearchIn
		convey.So(defaults.Set(&in), convey.ShouldBeNil)
		convey.So(c.ShouldBindBodyWithJSON(&in), convey.ShouldBeNil)
		convey.So(in.FilterBy.TimestampFrom.Value, convey.ShouldEqual, time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC))
		convey.So(in.FilterBy.TimestampTo.Value, convey.ShouldEqual, time.Date(2026, 8, 20, 23, 59, 59, 0, time.UTC))
	})

	convey.Convey("仅提供 createdAt（timestamp 选填）应绑定成功", t, func() {
		body := `{
			"page": 1,
			"pageSize": 10,
			"filterBy": {
				"createdAtFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
				"createdAtTo": {"action": "lte", "value": "2026-08-20T23:59:59Z"}
			}
		}`

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")

		var in Ipv4TcpListGetSearchIn
		convey.So(defaults.Set(&in), convey.ShouldBeNil)
		convey.So(c.ShouldBindBodyWithJSON(&in), convey.ShouldBeNil)
		convey.So(in.FilterBy.TimestampFrom, convey.ShouldBeNil)
		convey.So(in.FilterBy.TimestampTo, convey.ShouldBeNil)
		convey.So(in.FilterBy.CreatedAtFrom.Value, convey.ShouldEqual, time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC))
	})

	convey.Convey("缺失 createdAt 等必填项应返回验证错误", t, func() {
		body := `{
			"page": 1,
			"pageSize": 10,
			"filterBy": {
				"timestamp": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
				"created_at": {"action": "gte", "value": "2026-08-20T00:00:00Z"}
			}
		}`

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")

		var in Ipv4TcpListGetSearchIn
		convey.So(defaults.Set(&in), convey.ShouldBeNil)
		convey.So(c.ShouldBindBodyWithJSON(&in), convey.ShouldNotBeNil)
	})

	convey.Convey("请求体中的 tenant 不作为过滤字段", t, func() {
		body := `{
			"page": 1,
			"pageSize": 10,
			"filterBy": {
				"createdAtFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
				"createdAtTo": {"action": "lte", "value": "2026-08-20T23:59:59Z"},
				"tenant": {"action": "eq", "value": "tenant-b"}
			}
		}`

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")

		var in Ipv4TcpListGetSearchIn
		convey.So(defaults.Set(&in), convey.ShouldBeNil)
		convey.So(c.ShouldBindBodyWithJSON(&in), convey.ShouldBeNil)
		_, ok := in.GetFilterBy()["tenant"]
		convey.So(ok, convey.ShouldBeFalse)
	})
}

// TestNetworkStackListGetSearchInBinding 验证 HTTP 传输关联网络堆栈列表请求体与后端契约的一致性：
// createdAt 与 traceId（流关联键）必填；timestamp 选填；sessionId/cli2Srv 为可选过滤项；
// 当前租户由 X-Tenant 请求头注入，不作为搜索过滤字段。
func TestNetworkStackListGetSearchInBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)

	convey.Convey("完整请求体（含 traceId 与时间范围）应绑定成功", t, func() {
		body := `{
			"greedy": false,
			"page": 1,
			"pageSize": 10,
			"orderBy": [{"name": "timestamp", "order": -1}],
			"filterBy": {
				"timestampFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
				"timestampTo": {"action": "lte", "value": "2026-08-20T23:59:59Z"},
				"createdAtFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
				"createdAtTo": {"action": "lte", "value": "2026-08-20T23:59:59Z"},
				"traceID": {"action": "eq", "value": "0c0a2b3c4d5e6f708192a3b4c5d6e7f8"},
				"cli2Srv": {"action": "eq", "value": true}
			}
		}`

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")

		var in NetworkStackListGetSearchIn
		convey.So(defaults.Set(&in), convey.ShouldBeNil)
		convey.So(c.ShouldBindBodyWithJSON(&in), convey.ShouldBeNil)
		convey.So(in.FilterBy.TimestampFrom.Value, convey.ShouldEqual, time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC))
		convey.So(in.FilterBy.TraceID.Value, convey.ShouldNotBeNil)
		convey.So(in.FilterBy.Cli2Srv.Value, convey.ShouldBeTrue)
	})

	convey.Convey("缺失 traceId（流关联键）应返回验证错误", t, func() {
		body := `{
			"page": 1,
			"pageSize": 10,
			"filterBy": {
				"timestampFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
				"timestampTo": {"action": "lte", "value": "2026-08-20T23:59:59Z"},
				"createdAtFrom": {"action": "gte", "value": "2026-08-20T00:00:00Z"},
				"createdAtTo": {"action": "lte", "value": "2026-08-20T23:59:59Z"}
			}
		}`

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")

		var in NetworkStackListGetSearchIn
		convey.So(defaults.Set(&in), convey.ShouldBeNil)
		convey.So(c.ShouldBindBodyWithJSON(&in), convey.ShouldNotBeNil)
	})

	convey.Convey("缺失 createdAt / traceId 等必填项应返回验证错误", t, func() {
		body := `{
			"page": 1,
			"pageSize": 10,
			"filterBy": {
				"traceID": {"action": "eq", "value": "0c0a2b3c4d5e6f708192a3b4c5d6e7f8"}
			}
		}`

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString(body))
		c.Request.Header.Set("Content-Type", "application/json")

		var in NetworkStackListGetSearchIn
		convey.So(defaults.Set(&in), convey.ShouldBeNil)
		convey.So(c.ShouldBindBodyWithJSON(&in), convey.ShouldNotBeNil)
	})
}

// TestDimensionListGetSearchInDefaultOrderBy 校验由 search.toml 的 orderByFields.default 生成的缺省排序：
// 未传 orderBy（nil 或空切片）时 GetOrderBy 返回缺省的 hits 降序，显式传 orderBy 时完全以请求为准。
func TestDimensionListGetSearchInDefaultOrderBy(t *testing.T) {
	cases := []struct {
		name     string
		orderBy  []DimensionListGetOrderBy
		wantCols []string
		wantOrds []string
	}{
		{"未传 orderBy 时使用缺省的 hits 降序", nil, []string{"hits"}, []string{"DESC"}},
		{"orderBy 为空切片时同样使用缺省排序", []DimensionListGetOrderBy{}, []string{"hits"}, []string{"DESC"}},
		{
			"显式 orderBy 时以请求为准（不追加缺省排序）",
			[]DimensionListGetOrderBy{{Name: "lastSeen", Order: 1}, {Name: "hits", Order: -1}},
			[]string{"last_seen", "hits"},
			[]string{"ASC", "DESC"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := &DimensionListGetSearchIn{OrderBy: tc.orderBy}
			items := in.GetOrderBy()
			if len(items) != len(tc.wantCols) {
				t.Fatalf("GetOrderBy() 返回 %d 项，期望 %d 项", len(items), len(tc.wantCols))
			}
			for i, item := range items {
				if got := item.GetColumn(); got != tc.wantCols[i] {
					t.Errorf("第 %d 项排序列为 %q，期望 %q", i+1, got, tc.wantCols[i])
				}
				if got := item.GetOrder(); got != tc.wantOrds[i] {
					t.Errorf("第 %d 项排序方向为 %q，期望 %q", i+1, got, tc.wantOrds[i])
				}
			}
		})
	}

	// 各类流量列表同样声明了缺省排序：未传 orderBy 时按 timestamp 倒序还原时间轴
	items := (&Ipv4TcpListGetSearchIn{}).GetOrderBy()
	if len(items) != 1 {
		t.Fatalf("未传 orderBy 时应产生 1 项缺省排序，实际 %d 项", len(items))
	}
	if got := items[0].GetColumn(); got != "timestamp" {
		t.Errorf("缺省排序列为 %q，期望 %q", got, "timestamp")
	}
	if got := items[0].GetOrder(); got != "DESC" {
		t.Errorf("缺省排序方向为 %q，期望 %q", got, "DESC")
	}
}
