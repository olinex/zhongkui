package ai

import (
	// 标准库
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	// 第三方
	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	ai "zhongkuisec.com/zhongkui/internal/domain/ai"
	sessionstore "zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// sessionBatchDeleteOtherUserID 是批量删除用例中「他人会话」的属主 UnionID。
var sessionBatchDeleteOtherUserID = serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000002")

// newSessionBatchDeleteTestRouter 创建批量删除用例的路由：注入 i18n、日志、核心库、租户、
// 当前用户（sessionTestUserID）与 AI 运行时，仅注册 /ai/session/delete。
func newSessionBatchDeleteTestRouter(db *database.DB, tenant string, rt *ai.Runtime) *gin.Engine {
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
	group := r.Group("/ai/session")
	group.POST("/delete", views.Bind(newAiTestDeps(db, rt), AgentSessionBatchDelete))
	return r
}

// seedOtherUserSession 播种一条属于其他用户的会话（先确保该用户存在以满足外键），返回会话 ID。
func seedOtherUserSession(t *testing.T, db *database.DB) uint {
	t.Helper()
	if err := db.Exec(
		`INSERT INTO users (union_id, nickle_name, username, password, email)
		 VALUES (?, 'ai-batch-other', 'ai-batch-other-user', '\x00'::bytea, 'ai-batch-other@example.com')
		 ON CONFLICT DO NOTHING`,
		sessionBatchDeleteOtherUserID,
	).Error; err != nil {
		t.Fatalf("seed ai batch delete other user: %v", err)
	}
	store, err := sessionstore.NewStore(db)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	session, err := store.CreateSession(context.Background(), knowledgeTestTenant, "他人会话",
		models.SlotStandard, models.AgentKindKnowledge, sessionBatchDeleteOtherUserID)
	if err != nil {
		t.Fatalf("CreateSession(other user) error = %v", err)
	}
	return session.ID
}

// countSessionRows 返回给定会话 ID 集合在 agent_sessions 中的行数。
func countSessionRows(t *testing.T, db *database.DB, ids []uint) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&modelsai.AgentSession{}).Where("id IN ?", ids).Count(&count).Error; err != nil {
		t.Fatalf("count agent_sessions error = %v", err)
	}
	return count
}

// countSessionMessages 返回给定会话 ID 集合在 agent_messages 中的行数。
func countSessionMessages(t *testing.T, db *database.DB, ids []uint) int64 {
	t.Helper()
	var count int64
	if err := db.Model(&modelsai.AgentMessage{}).Where("session_id IN ?", ids).Count(&count).Error; err != nil {
		t.Fatalf("count agent_messages error = %v", err)
	}
	return count
}

// decodeBatchResult 解析批量删除响应（code + data），返回响应记录器的 HTTP 状态码与结果汇总。
func decodeBatchResult(t *testing.T, body []byte) (int, views.BatchResultOut) {
	t.Helper()
	var resp struct {
		Code int                  `json:"code"`
		Data views.BatchResultOut `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("unmarshal batch delete response error = %v, body = %s", err, string(body))
	}
	return resp.Code, resp.Data
}

// TestAgentSessionBatchDeleteAllSucceeded 批量删除全部成功：返回 succeeded=2、failed 为空数组，
// 两条会话及其消息都被硬删。
func TestAgentSessionBatchDeleteAllSucceeded(t *testing.T) {
	Convey("批量删除会话全部成功", t, func() {
		db := createKnowledgeTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rt := newEnabledAiRuntime(t, db)
		r := newSessionBatchDeleteTestRouter(db, knowledgeTestTenant, rt)
		first := seedBranchSourceSession(t, db, "会话一")
		second := seedBranchSourceSession(t, db, "会话二")
		ids := []uint{first.ID, second.ID}

		w := doKnowledgeJSONRequest(r, http.MethodPost, "/ai/session/delete", map[string]any{"ids": ids})
		So(w.Code, ShouldEqual, http.StatusOK)
		code, out := decodeBatchResult(t, w.Body.Bytes())
		So(code, ShouldEqual, http.StatusOK)
		So(out.Succeeded, ShouldEqual, 2)
		So(out.Failed, ShouldNotBeNil)
		So(len(out.Failed), ShouldEqual, 0)

		So(countSessionRows(t, db, ids), ShouldEqual, 0)
		So(countSessionMessages(t, db, ids), ShouldEqual, 0)
	})
}

// TestAgentSessionBatchDeleteMixed 混入他人会话与不存在的会话：失败明细给出对应 ID，
// reason.code 取 response.ErrDefaultPageNotFound 的业务码（该预定义错误以 HTTP 404 同时作为业务码，
// 而非 CodeBadUrlParam/1004），其余条目仍成功删除；他人会话行保持不动。
func TestAgentSessionBatchDeleteMixed(t *testing.T) {
	Convey("批量删除会话混入无权限与不存在的 ID", t, func() {
		db := createKnowledgeTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rt := newEnabledAiRuntime(t, db)
		r := newSessionBatchDeleteTestRouter(db, knowledgeTestTenant, rt)
		first := seedBranchSourceSession(t, db, "会话一")
		second := seedBranchSourceSession(t, db, "会话二")
		otherID := seedOtherUserSession(t, db)
		missingID := second.ID + 9999
		ids := []uint{first.ID, otherID, second.ID, missingID}

		w := doKnowledgeJSONRequest(r, http.MethodPost, "/ai/session/delete", map[string]any{"ids": ids})
		So(w.Code, ShouldEqual, http.StatusOK)
		code, out := decodeBatchResult(t, w.Body.Bytes())
		So(code, ShouldEqual, http.StatusOK)
		So(out.Succeeded, ShouldEqual, 2)
		So(len(out.Failed), ShouldEqual, 2)
		So(out.Failed[0].ID, ShouldEqual, strconv.FormatUint(uint64(otherID), 10))
		So(out.Failed[0].Reason.Code, ShouldEqual, http.StatusNotFound)
		So(out.Failed[1].ID, ShouldEqual, strconv.FormatUint(uint64(missingID), 10))
		So(out.Failed[1].Reason.Code, ShouldEqual, http.StatusNotFound)

		So(countSessionRows(t, db, []uint{first.ID, second.ID}), ShouldEqual, 0)
		So(countSessionMessages(t, db, []uint{first.ID, second.ID}), ShouldEqual, 0)
		// 他人会话未被删除。
		So(countSessionRows(t, db, []uint{otherID}), ShouldEqual, 1)
	})
}

// TestAgentSessionBatchDeleteInvalidLength 非法长度：空数组与超过 100 条都以 400 拒绝，且不删除任何会话。
func TestAgentSessionBatchDeleteInvalidLength(t *testing.T) {
	Convey("批量删除会话的标识符列表长度非法", t, func() {
		db := createKnowledgeTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		rt := newEnabledAiRuntime(t, db)
		r := newSessionBatchDeleteTestRouter(db, knowledgeTestTenant, rt)
		session := seedBranchSourceSession(t, db, "会话一")

		w := doKnowledgeJSONRequest(r, http.MethodPost, "/ai/session/delete", map[string]any{"ids": []uint{}})
		So(w.Code, ShouldEqual, http.StatusBadRequest)

		overflow := make([]uint, 101)
		for i := range overflow {
			overflow[i] = session.ID
		}
		w = doKnowledgeJSONRequest(r, http.MethodPost, "/ai/session/delete", map[string]any{"ids": overflow})
		So(w.Code, ShouldEqual, http.StatusBadRequest)

		So(countSessionRows(t, db, []uint{session.ID}), ShouldEqual, 1)
	})
}
