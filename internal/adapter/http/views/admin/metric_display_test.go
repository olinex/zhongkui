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

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/metrics"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// doMetricLanguageRequest 以指定请求语言直接调用处理器：
// 其余装配与 doMetricRequest 一致，仅额外写入 Accept-Language 头。
func doMetricLanguageRequest(t *testing.T, deps views.Deps, handler views.HandlerFunc, tenant, lang string, body any) *httptest.ResponseRecorder {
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
	c.Request.Header.Set(base.HdrAcceptLanguage, lang)
	c.Set(middlewares.TenantCtxName, tenant)
	c.Set(response.LocalizerCtxName, newMetricTestLocalizer())
	c.Set(response.TranslatorCtxName, newMetricTestTranslator())
	handler(c, deps)
	return w
}

// TestMetricNamesDisplayName 校验指标清单返回本地化展示名：已登记指标取文案，未登记指标回退原始名。
func TestMetricNamesDisplayName(t *testing.T) {
	rawDB := testdb.Raw(t)
	deps := views.Deps{Raw: views.NewDBDeps(rawDB)}

	now := time.Now().UTC()
	insertMetricPoint(rawDB, "tenant-a", metrics.MetricEvaluations, 1, now)
	insertMetricPoint(rawDB, "tenant-a", "unknown.metric", 1, now)

	w := doMetricLanguageRequest(t, deps, MetricNamesGet, "tenant-a", "zh-Hans", map[string]any{
		"from": now.Add(-time.Hour).Format(time.RFC3339),
		"to":   now.Add(time.Hour).Format(time.RFC3339),
	})
	if w.Code != http.StatusOK {
		t.Fatalf("指标清单期望 200，实际 %d：%s", w.Code, w.Body.String())
	}

	var resp struct {
		Data MetricNamesOut `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析指标清单响应失败：%v；响应体 %s", err, w.Body.String())
	}

	names := make(map[string]*MetricNameOut, len(resp.Data.Items))
	for _, item := range resp.Data.Items {
		names[item.MetricName] = item
	}
	if got := names[metrics.MetricEvaluations]; got == nil || got.DisplayName != "受检单元数" {
		t.Fatalf("已登记指标期望展示名「受检单元数」，实际 %+v", got)
	}
	if got := names[metrics.MetricEvaluations]; got == nil || got.DisplayType != "计数器" {
		t.Fatalf("已登记指标期望类型展示名「计数器」，实际 %+v", got)
	}
	if got := names["unknown.metric"]; got == nil || got.DisplayName != "unknown.metric" {
		t.Fatalf("未登记指标期望回退原始名，实际 %+v", got)
	}
}
