package session

// 本文件覆盖历史快照分页所需的轻量读取：用户消息锚点、全量提问索引、按锚点过滤交互与压缩
// 检查点的 seq 区间读取。

import (
	"context"
	"testing"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/models/ai"
)

// TestStore_ListUserMessageAnchorsAndQuestions 验证锚点与提问索引只返回用户消息、按 seq 升序，
// 且携带提问导航所需的字段；跨用户不可见。
func TestStore_ListUserMessageAnchorsAndQuestions(t *testing.T) {
	db := newTestSessionDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	ctx := context.Background()
	session, err := store.CreateSession(ctx, "default", "t", "m", "knowledge", testUserUnionID)
	if err != nil {
		t.Fatalf("CreateSession error = %v", err)
	}
	skillID := uint(7)
	// 交替落用户 / 助手 / 工具消息，锚点与提问索引只能取用户行。
	appends := []*ai.AgentMessage{
		{SessionID: session.ID, TenantName: "default", UserUnionID: session.UserUnionID, Role: models.MessageRoleUser, Content: encTestValue("问题一"), SkillID: &skillID, SkillName: "技能"},
		{SessionID: session.ID, TenantName: "default", UserUnionID: session.UserUnionID, Role: models.MessageRoleAssistant, Content: encTestValue("回答一")},
		{SessionID: session.ID, TenantName: "default", UserUnionID: session.UserUnionID, Role: models.MessageRoleSystem, Content: encTestValue("系统")},
		{SessionID: session.ID, TenantName: "default", UserUnionID: session.UserUnionID, Role: models.MessageRoleUser, Content: encTestValue("问题二")},
		{SessionID: session.ID, TenantName: "default", UserUnionID: session.UserUnionID, Role: models.MessageRoleAssistant, Content: encTestValue("回答二")},
	}
	for i, msg := range appends {
		if _, err := store.AppendMessage(ctx, msg); err != nil {
			t.Fatalf("AppendMessage(%d) error = %v", i, err)
		}
	}

	anchors, err := store.ListUserMessageAnchors(ctx, session.ID, session.TenantName, session.UserUnionID)
	if err != nil {
		t.Fatalf("ListUserMessageAnchors error = %v", err)
	}
	if len(anchors) != 2 {
		t.Fatalf("anchors = %+v, want 2 user messages", anchors)
	}
	if anchors[0].Seq != 1 || anchors[1].Seq != 4 {
		t.Errorf("anchor seq = %d / %d, want 1 / 4", anchors[0].Seq, anchors[1].Seq)
	}
	if anchors[0].ID == 0 || anchors[1].ID == 0 {
		t.Errorf("anchor ids = %d / %d, want non-zero", anchors[0].ID, anchors[1].ID)
	}

	questions, err := store.ListUserQuestions(ctx, session.ID, session.TenantName, session.UserUnionID)
	if err != nil {
		t.Fatalf("ListUserQuestions error = %v", err)
	}
	if len(questions) != 2 {
		t.Fatalf("questions = %d, want 2", len(questions))
	}
	if string(questions[0].Content.Value()) != "问题一" || questions[0].SkillName != "技能" || questions[0].SkillID == nil || *questions[0].SkillID != skillID {
		t.Errorf("questions[0] = %+v, want 问题一 with skill snapshot", questions[0])
	}
	if string(questions[1].Content.Value()) != "问题二" || questions[1].SkillID != nil {
		t.Errorf("questions[1] = %+v, want 问题二 without skill", questions[1])
	}
	if questions[0].CreatedAt.IsZero() {
		t.Error("questions[0].CreatedAt is zero, want the persisted created_at")
	}

	other, err := store.ListUserQuestions(ctx, session.ID, session.TenantName, testOtherUserUnionID)
	if err != nil {
		t.Fatalf("ListUserQuestions(other) error = %v", err)
	}
	if len(other) != 0 {
		t.Errorf("ListUserQuestions(other) = %d, want 0", len(other))
	}
}

// TestStore_ListInteractionsByAnchors 验证交互按锚点过滤：不含空锚点时只返回落在集合内的交互，
// includeUnanchored 时补齐空锚点交互；锚点集合为空且不含空锚点时返回空切片。
func TestStore_ListInteractionsByAnchors(t *testing.T) {
	store, err := NewStore(newTestSessionDB(t))
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	ctx := context.Background()
	session, err := store.CreateSession(ctx, "default", "t", "m", "knowledge", testUserUnionID)
	if err != nil {
		t.Fatalf("CreateSession error = %v", err)
	}
	for _, anchor := range []uint{10, 20, 0} {
		if _, err := store.AppendInteraction(ctx, &ai.AgentInteraction{
			TenantName: "default", UserUnionID: session.UserUnionID, SessionID: session.ID,
			MessageID: anchor, Kind: models.InteractionKindNextSteps, Status: models.InteractionStatusAnswered,
			Payload: encTestValue(`{"steps":[]}`),
		}); err != nil {
			t.Fatalf("AppendInteraction(anchor=%d) error = %v", anchor, err)
		}
	}

	anchored, err := store.ListInteractionsByAnchors(ctx, session.ID, session.UserUnionID, []uint{10}, false)
	if err != nil {
		t.Fatalf("ListInteractionsByAnchors error = %v", err)
	}
	if len(anchored) != 1 || anchored[0].MessageID != 10 {
		t.Fatalf("anchored = %+v, want only the interaction anchored at 10", anchored)
	}

	withEmpty, err := store.ListInteractionsByAnchors(ctx, session.ID, session.UserUnionID, []uint{10}, true)
	if err != nil {
		t.Fatalf("ListInteractionsByAnchors(includeUnanchored) error = %v", err)
	}
	if len(withEmpty) != 2 {
		t.Fatalf("withEmpty = %d, want 2 (anchored + unanchored)", len(withEmpty))
	}

	empty, err := store.ListInteractionsByAnchors(ctx, session.ID, session.UserUnionID, nil, false)
	if err != nil {
		t.Fatalf("ListInteractionsByAnchors(empty) error = %v", err)
	}
	if len(empty) != 0 {
		t.Errorf("empty = %d, want 0", len(empty))
	}
}

// TestStore_ListCompactionsInRange 验证压缩检查点按 upto_seq 区间读取，摘要全文只解密区间内的
// 检查点。
func TestStore_ListCompactionsInRange(t *testing.T) {
	db := newTestSessionDB(t)
	store, err := NewStore(db)
	if err != nil {
		t.Fatalf("NewStore error = %v", err)
	}
	ctx := context.Background()
	session, err := store.CreateSession(ctx, "default", "t", "m", "knowledge", testUserUnionID)
	if err != nil {
		t.Fatalf("CreateSession error = %v", err)
	}
	for _, upto := range []uint64{1, 5, 10} {
		if err := db.Create(&ai.AgentSessionCompaction{
			TenantName: "default", UserUnionID: session.UserUnionID, SessionID: session.ID,
			UptoSeq: upto, Reason: "auto", Summary: encTestValue("摘要"), FoldedCount: 1,
		}).Error; err != nil {
			t.Fatalf("create compaction(upto=%d) error = %v", upto, err)
		}
	}

	checkpoints, err := store.ListCompactionsInRange(ctx, session.ID, session.UserUnionID, 2, 10)
	if err != nil {
		t.Fatalf("ListCompactionsInRange error = %v", err)
	}
	if len(checkpoints) != 2 || checkpoints[0].UptoSeq != 5 || checkpoints[1].UptoSeq != 10 {
		t.Fatalf("checkpoints = %+v, want upto_seq 5 and 10", checkpoints)
	}

	summaries, err := store.ListCompactionSummariesInRange(ctx, session.ID, session.UserUnionID, 6, 10)
	if err != nil {
		t.Fatalf("ListCompactionSummariesInRange error = %v", err)
	}
	if len(summaries) != 1 || summaries[10] != "摘要" {
		t.Errorf("summaries = %+v, want only upto_seq 10", summaries)
	}
}
