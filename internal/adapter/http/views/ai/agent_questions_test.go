package ai

// 本文件覆盖历史分页的查询参数解析与用户提问索引接口。

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"

	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	ai "zhongkuisec.com/zhongkui/internal/domain/ai"
	sessionstore "zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// newQuestionTestRouter 创建提问索引测试路由：注入 i18n、日志、租户与当前用户。
func newQuestionTestRouter(db *database.DB, rt *ai.Runtime) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	r.Use(middlewares.ZapLoggerMiddleware(newKnowledgeTestLogger()))
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.TenantCtxName, knowledgeTestTenant)
		user := &core.User{}
		user.UnionID = sessionTestUserID
		c.Set(middlewares.UserCtxName, user)
		c.Next()
	})
	group := r.Group("/ai/session")
	group.POST("/:id/questions", views.Bind(newAiTestDeps(db, rt), AgentQuestionListGet))
	return r
}

// seedQuestionSession 播种一个含两轮提问的会话（u1/a1/u2），返回会话与用户消息 ID。
func seedQuestionSession(t *testing.T, db *database.DB) (*modelsai.AgentSession, []uint) {
	t.Helper()
	store, err := sessionstore.NewStore(db)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	sess, err := store.CreateSession(context.Background(), knowledgeTestTenant, "title", models.SlotStandard, models.AgentKindKnowledge, sessionTestUserID)
	if err != nil {
		t.Fatalf("CreateSession error = %v", err)
	}
	skillID := uint(9)
	rows := []*modelsai.AgentMessage{
		{SessionID: sess.ID, TenantName: sess.TenantName, UserUnionID: sess.UserUnionID, Role: models.MessageRoleUser, Content: serializer.NewCrypto([]byte("u1")), SkillID: &skillID, SkillName: "技能"},
		{SessionID: sess.ID, TenantName: sess.TenantName, UserUnionID: sess.UserUnionID, Role: models.MessageRoleAssistant, Content: serializer.NewCrypto([]byte("a1"))},
		{SessionID: sess.ID, TenantName: sess.TenantName, UserUnionID: sess.UserUnionID, Role: models.MessageRoleUser, Content: serializer.NewCrypto([]byte("u2"))},
	}
	ids := make([]uint, 0, 2)
	for _, row := range rows {
		saved, err := store.AppendMessage(context.Background(), row)
		if err != nil {
			t.Fatalf("AppendMessage error = %v", err)
		}
		if saved.Role == models.MessageRoleUser {
			ids = append(ids, saved.ID)
		}
	}
	return sess, ids
}

// TestAgentQuestionListGet 验证提问索引只返回用户消息、序号从 1 起全局连续、技能快照随行下发；
// 空会话返回空数组，归属不符返回 404。
func TestAgentQuestionListGet(t *testing.T) {
	db := createKnowledgeTestDB(t)
	defer func() { _ = db.Rollback().Error }()
	rt := newEnabledAiRuntime(t, db)
	r := newQuestionTestRouter(db, rt)

	sess, ids := seedQuestionSession(t, db)
	w := doKnowledgeJSONRequest(r, http.MethodPost, "/ai/session/"+strconv.Itoa(int(sess.ID))+"/questions", map[string]any{})
	if w.Code != http.StatusOK {
		t.Fatalf("questions status = %d, body = %s", w.Code, w.Body.String())
	}
	var resp struct {
		Code int                  `json:"code"`
		Data AgentQuestionListOut `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode questions: %v", err)
	}
	if len(resp.Data) != 2 {
		t.Fatalf("questions = %d, want 2", len(resp.Data))
	}
	if resp.Data[0].MessageID != ids[0] || resp.Data[0].UserMessageIndex != 1 || resp.Data[0].Content != "u1" {
		t.Errorf("questions[0] = %+v, want (id=%d, index=1, u1)", resp.Data[0], ids[0])
	}
	if resp.Data[0].SkillID != 9 || resp.Data[0].SkillName != "技能" {
		t.Errorf("questions[0] skill = (%d, %q), want (9, 技能)", resp.Data[0].SkillID, resp.Data[0].SkillName)
	}
	if resp.Data[1].MessageID != ids[1] || resp.Data[1].UserMessageIndex != 2 || resp.Data[1].Content != "u2" {
		t.Errorf("questions[1] = %+v, want (id=%d, index=2, u2)", resp.Data[1], ids[1])
	}

	empty, err := sessionstore.NewStore(db)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	emptySession, err := empty.CreateSession(context.Background(), knowledgeTestTenant, "empty", models.SlotStandard, models.AgentKindKnowledge, sessionTestUserID)
	if err != nil {
		t.Fatalf("CreateSession(empty) error = %v", err)
	}
	w = doKnowledgeJSONRequest(r, http.MethodPost, "/ai/session/"+strconv.Itoa(int(emptySession.ID))+"/questions", map[string]any{})
	if w.Code != http.StatusOK || len(string(w.Body.Bytes())) == 0 {
		t.Fatalf("empty questions status = %d, body = %s", w.Code, w.Body.String())
	}
	var emptyResp struct {
		Data AgentQuestionListOut `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &emptyResp); err != nil {
		t.Fatalf("decode empty questions: %v", err)
	}
	if len(emptyResp.Data) != 0 {
		t.Errorf("empty questions = %d, want 0", len(emptyResp.Data))
	}

	w = doKnowledgeJSONRequest(r, http.MethodPost, "/ai/session/999999/questions", map[string]any{})
	if w.Code != http.StatusNotFound {
		t.Errorf("missing session status = %d, want 404", w.Code)
	}
}

// TestAgentRenderInBinding 验证 render 复用统一分页基座后的默认值与校验：page 缺省 1、pageSize
// 缺省 20，page 越界 / pageSize 不在固定档位均以本地化 400 拒绝。
func TestAgentRenderInBinding(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	r.POST("/render", func(c *gin.Context) {
		var in AgentRenderIn
		// 缺省值与校验由统一分页基座给出（page=1、pageSize=10）。
		if err := defaults.Set(&in); err != nil {
			response.CreateAccidentError(err).AbortWithGinH(c)
			return
		}
		if err := c.ShouldBindBodyWithJSON(&in); err != nil {
			response.CreateBadBodyError(err).AbortWithGinH(c)
			return
		}
		c.JSON(http.StatusOK, gin.H{"page": in.Page, "pageSize": in.PageSize})
	})

	cases := []struct {
		name       string
		body       map[string]any
		wantStatus int
		wantPage   uint
		wantSize   uint
	}{
		{name: "缺省最近页", body: map[string]any{}, wantStatus: http.StatusOK, wantPage: 1, wantSize: 10},
		{name: "显式翻页", body: map[string]any{"page": 2}, wantStatus: http.StatusOK, wantPage: 2, wantSize: 10},
		{name: "显式页大小", body: map[string]any{"page": 3, "pageSize": 50}, wantStatus: http.StatusOK, wantPage: 3, wantSize: 50},
		{name: "page 为 0", body: map[string]any{"page": 0}, wantStatus: http.StatusBadRequest},
		{name: "page 超上限", body: map[string]any{"page": 101}, wantStatus: http.StatusBadRequest},
		{name: "pageSize 不在档位", body: map[string]any{"pageSize": 15}, wantStatus: http.StatusBadRequest},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := doKnowledgeJSONRequest(r, http.MethodPost, "/render", tc.body)
			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d, body = %s", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantStatus != http.StatusOK {
				return
			}
			var got struct {
				Page     uint `json:"page"`
				PageSize uint `json:"pageSize"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if got.Page != tc.wantPage || got.PageSize != tc.wantSize {
				t.Fatalf("分页 = (%d, %d), want (%d, %d)", got.Page, got.PageSize, tc.wantPage, tc.wantSize)
			}
		})
	}
}
