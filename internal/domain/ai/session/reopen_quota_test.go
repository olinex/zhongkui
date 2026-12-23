package session

import (
	"context"
	"fmt"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/models/core"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// newQuotaTestStore 构造配额与重开用例使用的 sqlite 内存库：除会话相关表外一并迁移 users 表，
// 使配额判定所需的「锁定属主用户行」可执行（sqlite 忽略 FOR UPDATE，串行语义由事务与单连接保证），
// 并播种两个属主用户行（满足 user_union_id 外键）。
func newQuotaTestStore(t *testing.T) *Store {
	t.Helper()
	gdb, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatalf("gorm.Open(sqlite) error = %v", err)
	}
	if err := gdb.AutoMigrate(
		&core.User{}, &ai.AgentSession{}, &ai.AgentMessage{}, &ai.AgentSessionCompaction{}, &ai.AgentMemory{},
		&ai.AgentRun{}, &ai.AgentCheckpoint{}, &ai.AgentInteraction{},
	); err != nil {
		t.Fatalf("AutoMigrate error = %v", err)
	}
	if sqlDB, dbErr := gdb.DB(); dbErr == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	for i, unionID := range []serializer.HexUUID{testUserUnionID, testOtherUserUnionID} {
		user := &core.User{
			UnionID:    unionID,
			NickleName: "quota-test",
			Username:   fmt.Sprintf("quota-test-%d", i),
			Email:      fmt.Sprintf("quota-test-%d@example.com", i),
			Password:   serializer.NewCrypto([]byte("x")),
		}
		if err := gdb.Create(user).Error; err != nil {
			t.Fatalf("seed user %d error = %v", i, err)
		}
	}
	store, err := NewStore(gdb)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	return store
}

// reloadRun 按 ID 重新读取运行现场行，用于断言落库事实。
func reloadRun(t *testing.T, store *Store, id uint) *ai.AgentRun {
	t.Helper()
	var run ai.AgentRun
	if err := store.DB().First(&run, id).Error; err != nil {
		t.Fatalf("reload agent run %d error = %v", id, err)
	}
	return &run
}

// TestReopenRunAuditsSourceAndCopiesFields 验证补偿重开：新行为 pending、审计列指向来源行、档位 / 锚点 /
// 块水位线 / 引用完整复制、待执行调用按入参重写、checkpoint 指向新键，且来源行保持 consumed 不被改写。
func TestReopenRunAuditsSourceAndCopiesFields(t *testing.T) {
	store := newQuotaTestStore(t)
	ctx := context.Background()
	sess, err := store.CreateSession(ctx, "default", "t", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID)
	if err != nil {
		t.Fatalf("CreateSession error = %v", err)
	}
	source := &ai.AgentRun{
		TenantName:       "default",
		UserUnionID:      testUserUnionID,
		SessionID:        sess.ID,
		Status:           models.AgentRunStatusConsumed,
		Slot:             models.SlotAdvanced,
		AnchorMessageID:  42,
		BlockWatermark:   3,
		CheckpointID:     "session:1",
		PendingCallsJSON: serializer.NewCrypto([]byte(`[{"callID":"c1"}]`)),
		CitationsJSON:    serializer.NewCrypto([]byte(`[{"title":"ref"}]`)),
	}
	if err := store.SaveAgentRun(ctx, source); err != nil {
		t.Fatalf("SaveAgentRun error = %v", err)
	}

	latest, err := store.LatestConsumedRun(ctx, sess.ID, "default", testUserUnionID)
	if err != nil {
		t.Fatalf("LatestConsumedRun error = %v", err)
	}
	if latest.ID != source.ID {
		t.Fatalf("LatestConsumedRun ID = %d, want %d", latest.ID, source.ID)
	}

	reopened, err := store.ReopenRun(ctx, source, "reopen:new", []byte(`[{"callID":"c2"}]`), "int-1")
	if err != nil {
		t.Fatalf("ReopenRun error = %v", err)
	}
	if reopened.ID == source.ID || reopened.Status != models.AgentRunStatusPending {
		t.Fatalf("reopened = (id=%d, status=%q), want a new pending row", reopened.ID, reopened.Status)
	}
	if reopened.ReopenedFromID != source.ID {
		t.Errorf("reopened.ReopenedFromID = %d, want %d", reopened.ReopenedFromID, source.ID)
	}
	if reopened.Slot != source.Slot || reopened.AnchorMessageID != source.AnchorMessageID || reopened.BlockWatermark != source.BlockWatermark {
		t.Errorf("reopened = (slot=%q, anchor=%d, watermark=%d), want the source values (%q, %d, %d)",
			reopened.Slot, reopened.AnchorMessageID, reopened.BlockWatermark, source.Slot, source.AnchorMessageID, source.BlockWatermark)
	}
	if reopened.CheckpointID != "reopen:new" {
		t.Errorf("reopened.CheckpointID = %q, want %q", reopened.CheckpointID, "reopen:new")
	}
	if reopened.TenantName != source.TenantName || reopened.SessionID != source.SessionID {
		t.Errorf("reopened scope = (%q, %d), want (%q, %d)",
			reopened.TenantName, reopened.SessionID, source.TenantName, source.SessionID)
	}
	stored := reloadRun(t, store, reopened.ID)
	if got := string(stored.PendingCallsJSON.Value()); got != `[{"callID":"c2"}]` {
		t.Errorf("reopened pending calls = %s, want the passed calls", got)
	}
	if got := string(stored.CitationsJSON.Value()); got != `[{"title":"ref"}]` {
		t.Errorf("reopened citations = %s, want the source citations", got)
	}
	// 来源行保持已消费，检查点键不被重开改写。
	unchanged := reloadRun(t, store, source.ID)
	if unchanged.Status != models.AgentRunStatusConsumed || unchanged.CheckpointID != "session:1" {
		t.Errorf("source run = (status=%q, checkpoint=%q), want consumed with its own checkpoint",
			unchanged.Status, unchanged.CheckpointID)
	}
	interrupt, err := store.GetPendingInterrupt(ctx, sess.ID, testUserUnionID)
	if err != nil {
		t.Fatalf("GetPendingInterrupt error = %v", err)
	}
	if interrupt != "int-1" {
		t.Errorf("pending interrupt = %q, want %q", interrupt, "int-1")
	}

	// 已存在 pending 现场时不重复建行，直接返回该行。
	again, err := store.ReopenRun(ctx, source, "reopen:another", []byte(`[{"callID":"c3"}]`), "int-2")
	if err != nil {
		t.Fatalf("ReopenRun (existing pending) error = %v", err)
	}
	if again.ID != reopened.ID {
		t.Errorf("second ReopenRun ID = %d, want the existing pending row %d", again.ID, reopened.ID)
	}
	var rows int64
	if err := store.DB().Model(&ai.AgentRun{}).Where("session_id = ?", sess.ID).Count(&rows).Error; err != nil {
		t.Fatalf("count agent runs error = %v", err)
	}
	if rows != 2 {
		t.Errorf("agent runs = %d, want 2 (source + one reopened)", rows)
	}
}

// TestLatestConsumedRunMissing 验证无已消费现场时返回 contract.ErrAgentRunNotFound。
func TestLatestConsumedRunMissing(t *testing.T) {
	store := newQuotaTestStore(t)
	ctx := context.Background()
	sess, err := store.CreateSession(ctx, "default", "t", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID)
	if err != nil {
		t.Fatalf("CreateSession error = %v", err)
	}
	if _, err := store.LatestConsumedRun(ctx, sess.ID, "default", testUserUnionID); !errors.Is(err, contract.ErrAgentRunNotFound) {
		t.Fatalf("LatestConsumedRun error = %v, want contract.ErrAgentRunNotFound", err)
	}
}

// TestCreateChatSessionWithLimitRejectsBeyondLimit 验证第 51 个普通会话被拒、删除会话释放名额。
func TestCreateChatSessionWithLimitRejectsBeyondLimit(t *testing.T) {
	store := newQuotaTestStore(t)
	ctx := context.Background()
	for i := 0; i < 50; i++ {
		if _, err := store.CreateChatSessionWithLimit(ctx, "default", "s", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID, 50); err != nil {
			t.Fatalf("create session %d error = %v", i+1, err)
		}
	}
	if _, err := store.CreateChatSessionWithLimit(ctx, "default", "s", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID, 50); !errors.Is(err, contract.ErrSessionQuotaExceeded) {
		t.Fatalf("the 51st session error = %v, want contract.ErrSessionQuotaExceeded", err)
	}
	count, err := store.CountActiveChatSessions(ctx, "default", testUserUnionID)
	if err != nil {
		t.Fatalf("CountActiveChatSessions error = %v", err)
	}
	if count != 50 {
		t.Fatalf("active chat sessions = %d, want 50", count)
	}

	sessions, err := store.ListSessions(ctx, "default", testUserUnionID, 1, 0)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("ListSessions error = %v, len = %d", err, len(sessions))
	}
	if err := store.DeleteSession(ctx, sessions[0].ID, "default", testUserUnionID); err != nil {
		t.Fatalf("DeleteSession error = %v", err)
	}
	if _, err := store.CreateChatSessionWithLimit(ctx, "default", "s", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID, 50); err != nil {
		t.Fatalf("create session after deletion error = %v", err)
	}
}

// TestCreateChatSessionWithLimitIgnoresArchivedAndInternal 验证归档会话与内部运行会话（周期报告）不占名额。
func TestCreateChatSessionWithLimitIgnoresArchivedAndInternal(t *testing.T) {
	store := newQuotaTestStore(t)
	ctx := context.Background()
	first, err := store.CreateChatSessionWithLimit(ctx, "default", "s", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID, 1)
	if err != nil {
		t.Fatalf("create first session error = %v", err)
	}
	if _, err := store.CreateChatSessionWithLimit(ctx, "default", "s", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID, 1); !errors.Is(err, contract.ErrSessionQuotaExceeded) {
		t.Fatalf("second session error = %v, want contract.ErrSessionQuotaExceeded", err)
	}
	// 内部运行会话不受限额影响，也不计入活跃普通会话数。
	if _, err := store.CreateSessionWithOrigin(ctx, "default", "报告计划：s", models.SlotStandard, models.AgentKindKnowledge, models.SessionOriginPeriodicReport, testUserUnionID); err != nil {
		t.Fatalf("CreateSessionWithOrigin error = %v", err)
	}
	count, err := store.CountActiveChatSessions(ctx, "default", testUserUnionID)
	if err != nil {
		t.Fatalf("CountActiveChatSessions error = %v", err)
	}
	if count != 1 {
		t.Fatalf("active chat sessions = %d, want 1 (internal runs excluded)", count)
	}
	// 归档释放名额。
	if _, err := store.SetSessionStatus(ctx, first.ID, "default", testUserUnionID, models.SessionStatusArchived); err != nil {
		t.Fatalf("SetSessionStatus error = %v", err)
	}
	if _, err := store.CreateChatSessionWithLimit(ctx, "default", "s", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID, 1); err != nil {
		t.Fatalf("create session after archiving error = %v", err)
	}
}

// TestCreateChatSessionWithLimitIsolatesTenantAndUser 验证配额按「租户 + 用户」独立计算。
func TestCreateChatSessionWithLimitIsolatesTenantAndUser(t *testing.T) {
	store := newQuotaTestStore(t)
	ctx := context.Background()
	if _, err := store.CreateChatSessionWithLimit(ctx, "default", "s", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID, 1); err != nil {
		t.Fatalf("create first session error = %v", err)
	}
	if _, err := store.CreateChatSessionWithLimit(ctx, "default", "s", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID, 1); !errors.Is(err, contract.ErrSessionQuotaExceeded) {
		t.Fatalf("same user and tenant error = %v, want contract.ErrSessionQuotaExceeded", err)
	}
	if _, err := store.CreateChatSessionWithLimit(ctx, "other", "s", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID, 1); err != nil {
		t.Fatalf("other tenant error = %v, want success", err)
	}
	if _, err := store.CreateChatSessionWithLimit(ctx, "default", "s", models.SlotStandard, models.AgentKindKnowledge, testOtherUserUnionID, 1); err != nil {
		t.Fatalf("other user error = %v, want success", err)
	}
}

// TestBranchSessionFromUserMessageRejectsBeyondLimit 验证分支同样占用名额：达到上限时在复制前即返回
// contract.ErrSessionQuotaExceeded，不落库。
func TestBranchSessionFromUserMessageRejectsBeyondLimit(t *testing.T) {
	store := newQuotaTestStore(t)
	ctx := context.Background()
	source, err := store.CreateSession(ctx, "default", "t", models.SlotStandard, models.AgentKindKnowledge, testUserUnionID)
	if err != nil {
		t.Fatalf("CreateSession error = %v", err)
	}
	if _, err := store.AppendMessage(ctx, &ai.AgentMessage{
		SessionID:   source.ID,
		TenantName:  source.TenantName,
		UserUnionID: source.UserUnionID,
		Role:        models.MessageRoleUser,
		Content:     serializer.NewCrypto([]byte("u1")),
	}); err != nil {
		t.Fatalf("AppendMessage error = %v", err)
	}
	// 源会话本身已占满唯一名额（maxSessions = 1），分支必须被拒。
	if _, err := store.BranchSessionFromUserMessage(ctx, source.ID, testUserUnionID, 1, "", 1); !errors.Is(err, contract.ErrSessionQuotaExceeded) {
		t.Fatalf("branch error = %v, want contract.ErrSessionQuotaExceeded", err)
	}
	var sessions int64
	if err := store.DB().Model(&ai.AgentSession{}).Where("tenant_name = ?", "default").Count(&sessions).Error; err != nil {
		t.Fatalf("count sessions error = %v", err)
	}
	if sessions != 1 {
		t.Fatalf("sessions = %d, want 1 (the rejected branch must not be persisted)", sessions)
	}
}
