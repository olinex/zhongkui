package ai

import (
	// 标准库
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	// 第三方
	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	ai "zhongkuisec.com/zhongkui/internal/domain/ai"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
)

// setSessionMaxSessions 把参数 session.maxSessions 的生效值改写为给定字面量；运行时在装配时读取该值，
// 故须在 newEnabledAiRuntime 之前调用（用例事务回滚时一并撤销）。
func setSessionMaxSessions(t *testing.T, db *database.DB, value string) {
	t.Helper()
	res := db.Model(&modelsai.AgentParam{}).Where("key = ?", "session.maxSessions").Update("value", value)
	if res.Error != nil {
		t.Fatalf("override session.maxSessions error = %v", res.Error)
	}
	if res.RowsAffected != 1 {
		t.Fatalf("override session.maxSessions affected %d rows, want 1", res.RowsAffected)
	}
}

// newSessionQuotaTestRouter 创建配额用例的路由：除会话创建 / 分支外一并注册状态接口，用于断言
// maxSessions 随状态下发。
func newSessionQuotaTestRouter(db *database.DB, tenant string, rt *ai.Runtime) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(setupI18nMiddleware())
	r.Use(middlewares.ZapLoggerMiddleware(newKnowledgeTestLogger()))
	r.Use(func(c *gin.Context) {
		c.Set(middlewares.TenantCtxName, tenant)
		user := &core.User{}
		user.UnionID = sessionTestUserID
		c.Set(middlewares.UserCtxName, user)
		c.Next()
	})
	group := r.Group("/ai")
	group.POST("/status", views.Bind(newAiTestDeps(db, rt), AgentStatusGet))
	group.POST("/session/create", views.Bind(newAiTestDeps(db, rt), AgentSessionCreate))
	group.POST("/session/:id/branch", views.Bind(newAiTestDeps(db, rt), AgentSessionBranch))
	return r
}

// TestAgentSessionCreateQuota 验证创建会话的配额：达到 session.maxSessions 生效值后返回业务码 1307
// 且不再落库；未达上限时照常创建。
func TestAgentSessionCreateQuota(t *testing.T) {
	Convey("会话数量达到上限时拒绝创建", t, func() {
		db := createKnowledgeTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		setSessionMaxSessions(t, db, "1")
		rt := newEnabledAiRuntime(t, db)
		r := newSessionQuotaTestRouter(db, knowledgeTestTenant, rt)

		w := doKnowledgeJSONRequest(r, http.MethodPost, "/ai/session/create", map[string]any{"query": "第一个会话"})
		So(w.Code, ShouldEqual, http.StatusOK)

		w = doKnowledgeJSONRequest(r, http.MethodPost, "/ai/session/create", map[string]any{"query": "第二个会话"})
		So(w.Code, ShouldEqual, http.StatusBadRequest)
		var resp struct {
			Code int `json:"code"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Code, ShouldEqual, response.CodeAgentSessionQuotaExceeded)

		var count int64
		So(db.Model(&modelsai.AgentSession{}).
			Where("tenant_name = ? AND user_union_id = ?", knowledgeTestTenant, sessionTestUserID).
			Count(&count).Error, ShouldBeNil)
		So(count, ShouldEqual, 1)
	})
}

// TestAgentSessionBranchQuota 验证分支同样占用名额：达到上限时返回业务码 1307，且不产生新会话。
func TestAgentSessionBranchQuota(t *testing.T) {
	Convey("会话数量达到上限时拒绝分支", t, func() {
		db := createKnowledgeTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		setSessionMaxSessions(t, db, "1")
		rt := newEnabledAiRuntime(t, db)
		r := newSessionQuotaTestRouter(db, knowledgeTestTenant, rt)
		// 源会话本身即已占满唯一名额。
		src := seedBranchSourceSession(t, db, "源会话")

		w := doKnowledgeJSONRequest(r, http.MethodPost, "/ai/session/"+strconv.FormatUint(uint64(src.ID), 10)+"/branch", map[string]any{
			"userMessageIndex": 1,
		})
		So(w.Code, ShouldEqual, http.StatusBadRequest)
		var resp struct {
			Code int `json:"code"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Code, ShouldEqual, response.CodeAgentSessionQuotaExceeded)

		var count int64
		So(db.Model(&modelsai.AgentSession{}).
			Where("tenant_name = ? AND user_union_id = ?", knowledgeTestTenant, sessionTestUserID).
			Count(&count).Error, ShouldBeNil)
		So(count, ShouldEqual, 1)
	})
}

// TestAgentStatusMaxSessions 验证状态接口下发 session.maxSessions 的生效值，供前端在创建会话前提示配额。
func TestAgentStatusMaxSessions(t *testing.T) {
	Convey("状态接口下发会话数量上限", t, func() {
		db := createKnowledgeTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		setSessionMaxSessions(t, db, "7")
		rt := newEnabledAiRuntime(t, db)
		r := newSessionQuotaTestRouter(db, knowledgeTestTenant, rt)

		w := doKnowledgeJSONRequest(r, http.MethodPost, "/ai/status", nil)
		So(w.Code, ShouldEqual, http.StatusOK)
		var resp struct {
			Data *AgentStatusOut `json:"data"`
		}
		So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
		So(resp.Data, ShouldNotBeNil)
		So(resp.Data.MaxSessions, ShouldEqual, 7)
	})
}
