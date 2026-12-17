package admin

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
	en2 "github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/nicksnyder/go-i18n/v2/i18n"
	"github.com/pelletier/go-toml/v2"
	"golang.org/x/text/language"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// newMetricTestLocalizer 创建指标序列用例所需的最小 i18n 本地化器。
func newMetricTestLocalizer() *i18n.Localizer {
	bundle := i18n.NewBundle(language.English)
	bundle.RegisterUnmarshalFunc("toml", toml.Unmarshal)
	bundle.MustParseMessageFileBytes([]byte(`
code.200 = "ok"
code.400 = "bad request"
code.500 = "internal server error"
code.1000 = "unknown error"
code.1002 = "bad body"
`), "en.toml")
	return i18n.NewLocalizer(bundle, "en")
}

// newMetricTestTranslator 创建指标序列用例所需的参数校验翻译器。
func newMetricTestTranslator() ut.Translator {
	uni := ut.New(en2.New())
	trans, _ := uni.GetTranslator("en")
	return trans
}

// doMetricRequest 以固定租户直接调用处理器（不经中间件链）：
// 请求级事实从上下文取，租户由 middleware 键注入，与生产中间件的写入点一致。
func doMetricRequest(t *testing.T, deps views.Deps, handler views.HandlerFunc, tenant string, body any) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("序列化请求体失败：%v", err)
	}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/metrics", bytes.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(middlewares.TenantCtxName, tenant)
	c.Set(response.LocalizerCtxName, newMetricTestLocalizer())
	c.Set(response.TranslatorCtxName, newMetricTestTranslator())
	handler(c, deps)
	return w
}

// decodeMetricSummaryItems 解析指标概览响应，返回条目按指标名索引的合计值与点数。
func decodeMetricSummaryItems(t *testing.T, w *httptest.ResponseRecorder) (float64, uint64) {
	t.Helper()
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Items []MetricSummaryItemOut `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析指标概览响应失败：%v；响应体 %s", err, w.Body.String())
	}
	var total float64
	var points uint64
	for _, item := range resp.Data.Items {
		total += item.ValueTotal
		points += item.Points
	}
	return total, points
}

// TestMetricSummaryTenantIsolation 验证指标概览的租户隔离：普通租户只看到自身与平台级指标，
// 系统租户可跨租户总览并按 tenant 下钻。
func TestMetricSummaryTenantIsolation(t *testing.T) {
	rawDB := testdb.Raw(t)
	deps := views.Deps{Raw: views.NewDBDeps(rawDB)}

	now := time.Now().UTC()
	insertMetricPoint(rawDB, "tenant-a", "zk.identification.attempts", 1, now)
	insertMetricPoint(rawDB, "tenant-b", "zk.identification.attempts", 2, now)
	insertMetricPoint(rawDB, "", "zk.identification.attempts", 3, now)

	window := map[string]any{
		"from": now.Add(-time.Hour).Format(time.RFC3339),
		"to":   now.Add(time.Hour).Format(time.RFC3339),
	}

	w := doMetricRequest(t, deps, MetricSummaryGet, "tenant-a", window)
	if w.Code != http.StatusOK {
		t.Fatalf("tenant-a 查询期望 200，实际 %d：%s", w.Code, w.Body.String())
	}
	if total, points := decodeMetricSummaryItems(t, w); total != 4 || points != 2 {
		t.Fatalf("tenant-a 期望自身 1 加平台级 3 共 4（2 个点），实际 total=%v points=%d", total, points)
	}

	// 请求体伪造 tenant 不改变普通租户的范围。
	forged := map[string]any{"from": window["from"], "to": window["to"], "tenant": "tenant-b"}
	w = doMetricRequest(t, deps, MetricSummaryGet, "tenant-a", forged)
	if total, _ := decodeMetricSummaryItems(t, w); total != 4 {
		t.Fatalf("普通租户伪造 tenant 不应改变范围，实际 total=%v", total)
	}

	// 系统租户不传 tenant 时跨租户总览（含平台级指标）。
	w = doMetricRequest(t, deps, MetricSummaryGet, base.SystemTenant, window)
	if total, _ := decodeMetricSummaryItems(t, w); total != 6 {
		t.Fatalf("系统租户总览期望 6，实际 total=%v", total)
	}

	// 系统租户按 tenant 下钻。
	drill := map[string]any{"from": window["from"], "to": window["to"], "tenant": "tenant-b"}
	w = doMetricRequest(t, deps, MetricSummaryGet, base.SystemTenant, drill)
	if total, _ := decodeMetricSummaryItems(t, w); total != 2 {
		t.Fatalf("系统租户下钻 tenant-b 期望 2，实际 total=%v", total)
	}
}

// insertMetricPoint 在 raw 库落一条指标明细行（只填充查询断言依赖的列）。
func insertMetricPoint(rawDB *database.DB, tenant, metricName string, value float64, at time.Time) {
	ts := database.ToUTCDatetime64(at, 6)
	if err := rawDB.Exec(
		`INSERT INTO otel_metric_points
		 (tenant, service_name, scope, metric_name, metric_type, unit, attributes, timestamp, value, value_count, value_sum, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tenant, "web", "zk.test", metricName, base.MetricPointTypeCounter, "1", "{}", ts, value, 0, 0, ts,
	).Error; err != nil {
		panic("failed to insert metric point row: " + err.Error())
	}
}
