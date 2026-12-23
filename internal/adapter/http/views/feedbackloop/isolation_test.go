package feedbackloop

import (
	// 标准库
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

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
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// newFeedbackLoopTestLocalizer 创建租户隔离用例所需的最小 i18n 本地化器。
func newFeedbackLoopTestLocalizer() *i18n.Localizer {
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

// newFeedbackLoopTestTranslator 创建租户隔离用例所需的参数校验翻译器。
func newFeedbackLoopTestTranslator() ut.Translator {
	uni := ut.New(en2.New())
	trans, _ := uni.GetTranslator("en")
	return trans
}

// doFeedbackLoopRequest 以固定租户直接调用处理器（不经中间件链）：
// 请求级事实从上下文取，租户由 middleware 键注入，与生产中间件的写入点一致。
func doFeedbackLoopRequest(t *testing.T, deps views.Deps, handler views.HandlerFunc, tenant string, body any) *httptest.ResponseRecorder {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("序列化请求体失败：%v", err)
	}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/feedback-loop", bytes.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Set(middlewares.TenantCtxName, tenant)
	c.Set(response.LocalizerCtxName, newFeedbackLoopTestLocalizer())
	c.Set(response.TranslatorCtxName, newFeedbackLoopTestTranslator())
	handler(c, deps)
	return w
}

// TestFeedbackTenantIsolation 验证识别反馈的租户隔离：
// 普通租户只返回自身数据，系统租户可总览并按 tenant 下钻。
func TestFeedbackTenantIsolation(t *testing.T) {
	coreDB := testdb.Core(t)
	deps := views.Deps{Core: views.NewDBDeps(coreDB)}

	insertFeedback(coreDB, "tenant-a")
	insertFeedback(coreDB, "tenant-b")
	insertFeedback(coreDB, "")

	listBody := map[string]any{"page": 1, "pageSize": 10}

	w := doFeedbackLoopRequest(t, deps, FeedbackListGet, "tenant-a", listBody)
	assertListTenants(t, w, 1, "tenant-a")

	w = doFeedbackLoopRequest(t, deps, FeedbackListGet, base.SystemTenant, listBody)
	assertListTenants(t, w, 3, "tenant-a", "tenant-b", "")

	drill := map[string]any{
		"page": 1, "pageSize": 10,
		"filterBy": map[string]any{"tenant": map[string]any{"action": "eq", "value": "tenant-b"}},
	}
	w = doFeedbackLoopRequest(t, deps, FeedbackListGet, base.SystemTenant, drill)
	assertListTenants(t, w, 1, "tenant-b")
}

// TestFeedbackListResolveOperator 验证列表把 operator_union_id 外键经 Preload 关联为操作人昵称：
// 反馈可按操作人账号 UUID 过滤命中；账号名不对外下发。
func TestFeedbackListResolveOperator(t *testing.T) {
	coreDB := testdb.Core(t)
	deps := views.Deps{Core: views.NewDBDeps(coreDB)}

	insertFeedback(coreDB, "tenant-a")

	hit := map[string]any{
		"page": 1, "pageSize": 10,
		"filterBy": map[string]any{"operator": map[string]any{"action": "eq", "value": feedbackTestOperatorUnionID}},
	}
	w := doFeedbackLoopRequest(t, deps, FeedbackListGet, "tenant-a", hit)
	assertOperator(t, w, "feedback-view-test", feedbackTestOperatorUnionID)

	miss := map[string]any{
		"page": 1, "pageSize": 10,
		"filterBy": map[string]any{"operator": map[string]any{"action": "eq", "value": "00000000-0000-0000-0000-0000000000ff"}},
	}
	w = doFeedbackLoopRequest(t, deps, FeedbackListGet, "tenant-a", miss)
	assertListTotal(t, w, 0)
}

// assertOperator 断言列表首条记录的操作人昵称与账号 UUID，且总数恰为 1。
func assertOperator(t *testing.T, w *httptest.ResponseRecorder, wantName, wantUnionID string) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("列表查询期望 200，实际 %d：%s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Total int64 `json:"total"`
			Items []struct {
				OperatorUnionID string `json:"operatorUnionID"`
				Operator        string `json:"operator"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析列表响应失败：%v；响应体 %s", err, w.Body.String())
	}
	if resp.Data.Total != 1 || len(resp.Data.Items) != 1 {
		t.Fatalf("期望 1 条数据，实际 total=%d items=%d", resp.Data.Total, len(resp.Data.Items))
	}
	item := resp.Data.Items[0]
	if item.Operator != wantName || item.OperatorUnionID != wantUnionID {
		t.Errorf("操作人为 %q（unionID %s），期望 %q（unionID %s）", item.Operator, item.OperatorUnionID, wantName, wantUnionID)
	}
}

// assertListTotal 断言列表响应的总数与条目数一致且等于期望值。
func assertListTotal(t *testing.T, w *httptest.ResponseRecorder, wantTotal int) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("列表查询期望 200，实际 %d：%s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Total int64 `json:"total"`
			Items []any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析列表响应失败：%v；响应体 %s", err, w.Body.String())
	}
	if int(resp.Data.Total) != wantTotal || len(resp.Data.Items) != wantTotal {
		t.Fatalf("期望 %d 条数据，实际 total=%d items=%d", wantTotal, resp.Data.Total, len(resp.Data.Items))
	}
}

// assertListTenants 断言列表响应的总数与全部条目的 tenantName 取值集合。
func assertListTenants(t *testing.T, w *httptest.ResponseRecorder, wantTotal int, wantTenants ...string) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("列表查询期望 200，实际 %d：%s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Total int64 `json:"total"`
			Items []struct {
				TenantName string `json:"tenantName"`
			} `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析列表响应失败：%v；响应体 %s", err, w.Body.String())
	}
	if int(resp.Data.Total) != wantTotal || len(resp.Data.Items) != wantTotal {
		t.Fatalf("期望 %d 条数据，实际 total=%d items=%d", wantTotal, resp.Data.Total, len(resp.Data.Items))
	}
	seen := make(map[string]struct{}, len(resp.Data.Items))
	for _, item := range resp.Data.Items {
		seen[item.TenantName] = struct{}{}
	}
	for _, tenant := range wantTenants {
		if _, ok := seen[tenant]; !ok {
			t.Fatalf("期望结果包含租户 %q，实际 %v", tenant, seen)
		}
	}
}

// feedbackTestOperatorUnionID 是反馈外键引用的测试操作用户账号 UUID。
const feedbackTestOperatorUnionID = "00000000-0000-0000-0000-000000000105"

// seedFeedbackOperator 确保 operator_union_id 外键引用的操作用户存在（全新测试库没有任何账号）。
func seedFeedbackOperator(db *database.DB) {
	if err := db.Exec(
		`INSERT INTO users (union_id, nickle_name, username, password, email)
		 VALUES (?, 'feedback-view-test', 'feedback-view-test-user', '\x00'::bytea, 'feedback-view-test@example.com')
		 ON CONFLICT DO NOTHING`,
		feedbackTestOperatorUnionID,
	).Error; err != nil {
		panic("failed to seed feedback operator user: " + err.Error())
	}
}

// insertFeedback 在 core 库落一条识别反馈。
func insertFeedback(db *database.DB, tenant string) {
	seedFeedbackOperator(db)
	record := &core.IdentificationFeedback{
		TenantName:      tenant,
		Domain:          "tag",
		Verdict:         "wrong",
		Source:          "manual",
		RelatedModel:    models.IdentificationRelatedModelKeyHttpTransport,
		RelatedID:       "transport-" + tenant,
		TargetModel:     models.IdentificationTargetModelKeyTagRule,
		TargetID:        "rule-" + tenant,
		OperatorUnionID: serializer.MustHexUUIDv4FromString(feedbackTestOperatorUnionID),
	}
	if err := db.Create(record).Error; err != nil {
		panic("failed to insert identification feedback: " + err.Error())
	}
}
