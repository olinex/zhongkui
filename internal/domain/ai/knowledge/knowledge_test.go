package knowledge

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/retriever"

	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// almostEqual 报告两个浮点数是否在容差内近似相等。
func almostEqual(a, b float64) bool {
	return math.Abs(a-b) < 1e-9
}

// TestParseRerankResponse 测试解析：对象契约（order + conflicts）与旧的纯序号数组（含浮点数组、
// ```json 围栏）都兼容。
func TestParseRerankResponse(t *testing.T) {
	cases := []struct {
		name      string
		in        string
		order     []int
		conflicts int
	}{
		{
			name:      "对象契约",
			in:        `{"order":[2,0,1],"conflicts":[{"indices":[0,2],"reason":"阈值不同"}]}`,
			order:     []int{2, 0, 1},
			conflicts: 1,
		},
		{name: "无冲突对象", in: `{"order":[1]}`, order: []int{1}},
		{name: "旧数组", in: "[2, 0, 1]", order: []int{2, 0, 1}},
		{name: "旧浮点数组", in: "[2.0, 0.5]", order: []int{2, 0}},
		{name: "围栏对象", in: "```json\n{\"order\":[1,0]}\n```", order: []int{1, 0}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			order, conflicts, err := parseRerankResponse(tt.in)
			if err != nil {
				t.Fatalf("parseRerankResponse(%q) error = %v", tt.in, err)
			}
			if len(order) != len(tt.order) {
				t.Fatalf("order = %v, want %v", order, tt.order)
			}
			for i := range tt.order {
				if order[i] != tt.order[i] {
					t.Errorf("order[%d] = %d, want %d", i, order[i], tt.order[i])
				}
			}
			if len(conflicts) != tt.conflicts {
				t.Errorf("conflicts = %+v, want %d entries", conflicts, tt.conflicts)
			}
		})
	}
}

// TestParseRerankResponse_Invalid 测试非法响应返回错误（上层降级为融合排序）。
func TestParseRerankResponse_Invalid(t *testing.T) {
	for _, in := range []string{"", "not json", `{"a":1}`, `{"order":[]}`, `{"conflicts":[]}`} {
		if _, _, err := parseRerankResponse(in); err == nil {
			t.Errorf("parseRerankResponse(%q) error = nil, want error", in)
		}
	}
}

// TestConflictsOf 测试冲突换算：只保留双方都在最终保留集合中的冲突，丢弃越界 / 自对 / 重复 /
// 空理由 / 形状不合法的条目，理由压平限长，最多 3 条。
func TestConflictsOf(t *testing.T) {
	cands := []*retrieval.RetrievalResult{
		{DocumentID: "d0", ChunkIndex: 0},
		{DocumentID: "d1", ChunkIndex: 0},
		{DocumentID: "d2", ChunkIndex: 0},
		{DocumentID: "d3", ChunkIndex: 0},
	}
	rankedIdx := []int{2, 0, 1, 3}
	longReason := strings.Repeat("长", rerankConflictReasonRunes+10)
	raw := []rerankConflict{
		{Indices: []int{0, 2}, Reason: " 阈值\n不同 "},
		{Indices: []int{2, 0}, Reason: "重复对"},
		{Indices: []int{0, 0}, Reason: "自对"},
		{Indices: []int{0}, Reason: "形状不合法"},
		{Indices: []int{0, 1}, Reason: "  "},
		{Indices: []int{0, 1}, Reason: longReason},
		{Indices: []int{1, 3}, Reason: "另一处冲突"},
		{Indices: []int{1, 2}, Reason: "超出上限"},
	}
	got := conflictsOf(raw, cands, rankedIdx, 4)
	if len(got) != 3 {
		t.Fatalf("conflictsOf() = %d conflicts, want 3", len(got))
	}
	if got[0].A.DocumentID != "d0" || got[0].B.DocumentID != "d2" || got[0].Reason != "阈值 不同" {
		t.Errorf("first conflict = %+v, want d0/d2 with the flattened reason", got[0])
	}
	if !strings.HasSuffix(got[1].Reason, "…") || len([]rune(got[1].Reason)) > rerankConflictReasonRunes+1 {
		t.Errorf("long reason = %q, want a truncated reason", got[1].Reason)
	}
}

// TestFilterConflictsToResults 测试阈值过滤后只保留双方仍在最终结果中的冲突。
func TestFilterConflictsToResults(t *testing.T) {
	conflicts := []RetrievalConflict{
		{A: RetrievalRef{DocumentID: "a"}, B: RetrievalRef{DocumentID: "b"}, Reason: "保留"},
		{A: RetrievalRef{DocumentID: "a"}, B: RetrievalRef{DocumentID: "c"}, Reason: "丢弃"},
	}
	final := []*retrieval.RetrievalResult{{DocumentID: "a"}, {DocumentID: "b"}}
	got := filterConflictsToResults(conflicts, final)
	if len(got) != 1 || got[0].Reason != "保留" {
		t.Fatalf("filterConflictsToResults() = %+v, want only the surviving pair", got)
	}
	if got := filterConflictsToResults(conflicts, nil); got != nil {
		t.Errorf("filterConflictsToResults(nil final) = %+v, want nil", got)
	}
}

// TestConflictsToTools 测试冲突身份到 citation 的映射：双方都在本次命中里才保留，编号升序，
// 缺失身份与重复对丢弃。
func TestConflictsToTools(t *testing.T) {
	results := []retrieval.RetrievalResult{
		{TenantName: "t", DocumentID: "a", ChunkIndex: 0},
		{TenantName: "t", DocumentID: "b", ChunkIndex: 1},
	}
	numbers := []int{3, 1}
	conflicts := []RetrievalConflict{
		{A: RetrievalRef{TenantName: "t", DocumentID: "a"}, B: RetrievalRef{TenantName: "t", DocumentID: "b", ChunkIndex: 1}, Reason: "数值矛盾"},
		{A: RetrievalRef{TenantName: "t", DocumentID: "a"}, B: RetrievalRef{TenantName: "t", DocumentID: "missing"}, Reason: "缺身份"},
		{A: RetrievalRef{TenantName: "t", DocumentID: "b", ChunkIndex: 1}, B: RetrievalRef{TenantName: "t", DocumentID: "a"}, Reason: "重复对"},
	}
	got := conflictsToTools(conflicts, results, numbers)
	if len(got) != 1 {
		t.Fatalf("conflictsToTools() = %+v, want one mapped conflict", got)
	}
	if got[0].CitationA != 1 || got[0].CitationB != 3 || got[0].Reason != "数值矛盾" {
		t.Errorf("mapped conflict = %+v, want citations [1 3] ascending", got[0])
	}
}

// TestToSchemaDocuments_RoundTrip 测试 RetrievalResult → schema.Document →
// ToRetrievalResults 往返不丢字段。
func TestToSchemaDocuments_RoundTrip(t *testing.T) {
	results := []*retrieval.RetrievalResult{
		{DocumentID: "7", Title: "T1", ChunkIndex: 2, Content: "text", Score: 0.5},
		{DocumentID: "8", Title: "T2", ChunkIndex: 0, Content: "other", Score: 0.1},
	}
	docs := toSchemaDocuments(results)
	if len(docs) != 2 {
		t.Fatalf("toSchemaDocuments() returned %d docs, want 2", len(docs))
	}
	back := retrieval.ToRetrievalResults(docs)
	for i, r := range back {
		w := *results[i]
		if r.DocumentID != w.DocumentID || r.Title != w.Title || r.ChunkIndex != w.ChunkIndex ||
			r.Content != w.Content || !almostEqual(r.Score, w.Score) {
			t.Errorf("round trip[%d] = %+v, want %+v", i, r, w)
		}
	}
}

// TestRetrieveOptions 测试实现专属选项经 retriever.Option 注入并合并到默认值。
func TestRetrieveOptions(t *testing.T) {
	o := retriever.GetImplSpecificOptions(&RetrieveOptions{MaxTopK: 5}, WithTenant("ns"),
		WithDocIDs([]uint{1, 2}), WithFormat(docconv.FormatNativeApi), WithRetrieveMaxTopK(3), WithCandidates(9),
		WithFusion("weighted"), WithWeights(retrieval.FusionWeights{Vector: 1, Keyword: 0}))
	if o.TenantName != "ns" {
		t.Errorf("TenantName = %q, want %q", o.TenantName, "ns")
	}
	if o.Format != docconv.FormatNativeApi {
		t.Errorf("Format = %q, want %q", o.Format, docconv.FormatNativeApi)
	}
	if len(o.DocIDs) != 2 || o.DocIDs[0] != 1 || o.DocIDs[1] != 2 {
		t.Errorf("DocIDs = %v, want [1 2]", o.DocIDs)
	}
	if o.MaxTopK != 3 {
		t.Errorf("MaxTopK = %d, want 3", o.MaxTopK)
	}
	if o.Candidates != 9 {
		t.Errorf("Candidates = %d, want 9", o.Candidates)
	}
	if o.Fusion != "weighted" {
		t.Errorf("Fusion = %q, want %q", o.Fusion, "weighted")
	}
	if o.Weights.Vector != 1 || o.Weights.Keyword != 0 {
		t.Errorf("Weights = %+v, want vector=1 keyword=0", o.Weights)
	}
}

// TestNewKnowledge_Validation 测试构造参数校验：nil db/embed/params 返回英文错误，
// chats 与 logger 允许为空（语义切片按回落策略处理）。
func TestNewKnowledge_Validation(t *testing.T) {
	params := aitest.Params(t, nil)
	if _, err := NewKnowledge(nil, nil, nil, params, nil); err == nil || !strings.Contains(err.Error(), "nil database") {
		t.Errorf("NewKnowledge(nil db) error = %v, want nil-database error", err)
	}
	embed := &llm.EmbedClient{}
	if _, err := NewKnowledge(nil, embed, nil, params, nil); err == nil || !strings.Contains(err.Error(), "nil database") {
		t.Errorf("NewKnowledge(nil db) error = %v, want nil-database error", err)
	}
	if _, err := NewKnowledge(nil, nil, nil, params, nil); err == nil {
		t.Errorf("NewKnowledge() error = nil, want error")
	}
	if _, err := NewKnowledge(nil, embed, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "nil database") {
		t.Errorf("NewKnowledge(nil params) error = %v, want nil-database error", err)
	}
	if _, err := NewRetriever(nil, embed, nil, params, nil); err == nil || !strings.Contains(err.Error(), "nil database") {
		t.Errorf("NewRetriever(nil db) error = %v, want nil-database error", err)
	}
}

// TestRetriever_EmptyQuery 测试空查询直接报错（不调用 embed）。
func TestRetriever_EmptyQuery(t *testing.T) {
	r := &Retriever{params: aitest.Params(t, nil)}
	if _, err := r.Retrieve(context.Background(), "   "); err == nil {
		t.Errorf("Retrieve(blank query) error = nil, want error")
	}
}
