package knowledge

import (
	"context"
	"testing"

	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// TestKnowledgeReindexTenant_EmptyTenant 测试租户为空（含纯空白）时返回英文错误。
func TestKnowledgeReindexTenant_EmptyTenant(t *testing.T) {
	index, err := NewKnowledge(aitest.NewKnowledgeDB(t), aitest.StubEmbedder{}, nil, aitest.Params(t, nil), nil)
	if err != nil {
		t.Fatalf("NewKnowledge error = %v", err)
	}
	for _, ns := range []string{"", "   ", "\t\n"} {
		got, err := index.ReindexTenant(context.Background(), ns, nil)
		if err == nil {
			t.Fatalf("ReindexTenant(%q) = (%d, nil), want an error", ns, got)
		}
		if got != 0 {
			t.Errorf("ReindexTenant(%q) = (%d, err), want count 0", ns, got)
		}
	}
}

// TestKnowledgeReindexTenant_UnknownTenant 测试不存在的租户返回 (0, nil)。
func TestKnowledgeReindexTenant_UnknownTenant(t *testing.T) {
	index, err := NewKnowledge(aitest.NewKnowledgeDB(t), aitest.StubEmbedder{}, nil, aitest.Params(t, nil), nil)
	if err != nil {
		t.Fatalf("NewKnowledge error = %v", err)
	}
	got, err := index.ReindexTenant(context.Background(), "absent", nil)
	if err != nil {
		t.Fatalf("ReindexTenant(absent) error = %v", err)
	}
	if got != 0 {
		t.Errorf("ReindexTenant(absent) = %d, want 0", got)
	}
}
