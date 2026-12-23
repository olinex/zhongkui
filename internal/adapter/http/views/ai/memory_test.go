package ai

import (
	// 标准库
	"encoding/json"
	"net/http"
	"testing"

	// 第三方
	"github.com/gin-gonic/gin"
	. "github.com/smartystreets/goconvey/convey"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	ai "zhongkuisec.com/zhongkui/internal/domain/ai"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/database"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
	"zhongkuisec.com/zhongkui/internal/pkg/textsearch"
)

// newMemoryTestRouter 创建长期记忆视图测试路由引擎，注入 i18n、日志、核心库、租户、当前用户
// 与 AI 运行时（需为启用态，requireAiEnabled 才放行）。
func newMemoryTestRouter(db *database.DB, tenant string, rt *ai.Runtime) *gin.Engine {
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
	r.POST("/ai/memory/list", views.Bind(newAiTestDeps(db, rt), AgentMemoryListGet))
	return r
}

// seedMemorySession 插入一条 agent_sessions 行并返回会话 ID（记忆的 session_id 外键依赖）。
func seedMemorySession(t *testing.T, db *database.DB, tenant string, userUnionID serializer.HexUUID) uint {
	t.Helper()
	var sessionID uint
	if err := db.Raw(
		`INSERT INTO agent_sessions (tenant_name, user_union_id, title, target_model, status, agent_kind, review_valve)
		 VALUES (?, ?, 'memory-list-test', 'test-model', 'active', 'knowledge', 'each') RETURNING id`,
		tenant, userUnionID,
	).Scan(&sessionID).Error; err != nil {
		t.Fatalf("seed memory session: %v", err)
	}
	return sessionID
}

// seedMemory 以原始 SQL 插入一条长期记忆并返回其 ID：正文留空（AES-GCM 最小密文长度以下按空处理），
// search 列取入参 text（调用方按「标题 + 正文」交付检索文本），先经 textsearch.IndexText 词元化
// （CJK 相邻二元组、拉丁词元小写、单空格连接）再构造 tsvector，与生产写入语义一致。
func seedMemory(t *testing.T, db *database.DB, tenant string, userUnionID serializer.HexUUID, sessionID uint, title, text string) uint {
	t.Helper()
	var id uint
	if err := db.Raw(
		`INSERT INTO agent_memories
		 (tenant_name, user_union_id, agent_kind, session_id, kind, title, content, embedding, hash, status, search)
		 VALUES (?, ?, 'knowledge', ?, 'fact', ?, '\x'::bytea,
		         ('[' || repeat('0,', 1535) || '0]')::vector, repeat(md5(random()::text), 2), 'active',
		         to_tsvector('simple', ?))
		 RETURNING id`,
		tenant, userUnionID, sessionID, title, textsearch.IndexText(text),
	).Scan(&id).Error; err != nil {
		t.Fatalf("seed memory %q: %v", title, err)
	}
	return id
}

// TestAgentMemoryListSearch 覆盖长期记忆列表复用统一搜索基座后的行为：按当前用户隔离、
// keyword 走 search tsvector 全文检索、未命中返回空列表。
func TestAgentMemoryListSearch(t *testing.T) {
	Convey("长期记忆列表走统一搜索基座", t, func() {
		db := createKnowledgeTestDB(t)
		Reset(func() {
			So(db.Rollback().Error, ShouldBeNil)
		})
		r := newMemoryTestRouter(db, knowledgeTestTenant, newEnabledAiRuntime(t, db))
		// 第二位用户的记忆用于验证列表的属主隔离
		otherUserUnionID := serializer.MustHexUUIDv4FromString("00000000-0000-0000-0000-000000000002")
		if err := db.Exec(
			`INSERT INTO users (union_id, nickle_name, username, password, email)
			 VALUES (?, 'memory-view-test', 'memory-view-test-user', '\x00'::bytea, 'memory-view-test@example.com')
			 ON CONFLICT DO NOTHING`,
			otherUserUnionID,
		).Error; err != nil {
			t.Fatalf("seed other user: %v", err)
		}
		sessionID := seedMemorySession(t, db, knowledgeTestTenant, sessionTestUserID)
		seedMemory(t, db, knowledgeTestTenant, sessionTestUserID, sessionID, "alpha plan", "alpha beta content")
		seedMemory(t, db, knowledgeTestTenant, sessionTestUserID, sessionID, "gamma note", "gamma delta content")
		seedMemory(t, db, knowledgeTestTenant, otherUserUnionID, sessionID, "alpha other", "alpha beta content")

		list := func(extra map[string]any) *projectedListResponse {
			body := map[string]any{
				"page":     1,
				"pageSize": 10,
				"orderBy":  []map[string]any{{"name": "updatedAt", "order": -1}},
			}
			for k, v := range extra {
				body[k] = v
			}
			w := doKnowledgeJSONRequest(r, http.MethodPost, "/ai/memory/list", body)
			So(w.Code, ShouldEqual, http.StatusOK)
			var resp projectedListResponse
			So(json.Unmarshal(w.Body.Bytes(), &resp), ShouldBeNil)
			return &resp
		}
		filter := func(filterBy map[string]any) *projectedListResponse {
			if filterBy == nil {
				return list(nil)
			}
			return list(map[string]any{"filterBy": filterBy})
		}

		all := filter(nil)
		So(all.Data.Total, ShouldEqual, 2)
		So(all.Data.Items, ShouldHaveLength, 2)

		hit := filter(map[string]any{
			"keyword": map[string]any{"action": "fts", "value": "alpha"},
		})
		So(hit.Data.Total, ShouldEqual, 1)
		So(hit.Data.Items, ShouldHaveLength, 1)
		So(hit.Data.Items[0]["title"], ShouldEqual, "alpha plan")

		miss := filter(map[string]any{
			"keyword": map[string]any{"action": "fts", "value": "missing"},
		})
		So(miss.Data.Total, ShouldEqual, 0)
		So(miss.Data.Items, ShouldBeEmpty)

		// 顶层关键词检索（新契约）不得突破 user_union_id 隔离：他人同名记忆不可见。
		// 该接口的可检索白名单未收录文本列，关键词不产生条件，仅验证隔离不被放宽。
		keywordScoped := list(map[string]any{
			"keyword": map[string]any{"value": "alpha", "fields": []map[string]any{
				{"name": "title", "action": "ctn"},
			}},
		})
		So(keywordScoped.Data.Total, ShouldEqual, 2)
		for _, item := range keywordScoped.Data.Items {
			So(item["title"], ShouldNotEqual, "alpha other")
		}
		// 旧客户端仍携带 greedy 时不得放宽隔离（未知字段被忽略，结果与不带一致）
		legacy := list(map[string]any{"greedy": true})
		So(legacy.Data.Total, ShouldEqual, 2)
	})
}
