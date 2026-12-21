package ragbench

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/tooling/ragquality"
)

// TestParseScale 校验档位解析：空值按 medium，大小写不敏感，非法值报错。
func TestParseScale(t *testing.T) {
	cases := []struct {
		raw  string
		want Scale
		ok   bool
	}{
		{raw: "", want: ScaleMedium, ok: true},
		{raw: "small", want: ScaleSmall, ok: true},
		{raw: " LARGE ", want: ScaleLarge, ok: true},
		{raw: "huge", ok: false},
	}
	for _, c := range cases {
		got, err := ParseScale(c.raw)
		if c.ok {
			if err != nil {
				t.Fatalf("ParseScale(%q) error = %v", c.raw, err)
			}
			if got != c.want {
				t.Fatalf("ParseScale(%q) = %q, want %q", c.raw, got, c.want)
			}
			continue
		}
		if err == nil {
			t.Fatalf("ParseScale(%q) error = nil, want an error", c.raw)
		}
	}
}

// TestCapsOf 校验三档上限：small 100/50，medium 1000/200，large 不限。
func TestCapsOf(t *testing.T) {
	if got := CapsOf(ScaleSmall); got.Docs != 100 || got.Queries != 50 {
		t.Fatalf("CapsOf(small) = %+v, want {100 50}", got)
	}
	if got := CapsOf(ScaleMedium); got.Docs != 1000 || got.Queries != 200 {
		t.Fatalf("CapsOf(medium) = %+v, want {1000 200}", got)
	}
	if got := CapsOf(ScaleLarge); got.Docs != 0 || got.Queries != 0 {
		t.Fatalf("CapsOf(large) = %+v, want {0 0}", got)
	}
}

// TestSubsetSortsAndFilters 校验裁剪的确定性与 qrels 过滤：文档按 ID 升序，查询只保留
// 与已选文档有交集的条目，DocIDs 收敛为交集。
func TestSubsetSortsAndFilters(t *testing.T) {
	ds := ragquality.Dataset{
		Documents: []ragquality.Document{{ID: "doc-c"}, {ID: "doc-a"}, {ID: "doc-b"}},
		Queries: []ragquality.Query{
			{ID: "q-2", Text: "second", DocIDs: []string{"doc-b"}},
			{ID: "q-1", Text: "missing", DocIDs: []string{"missing"}},
			{ID: "q-3", Text: "third", DocIDs: []string{"doc-a", "doc-b"}},
		},
		Qrels:    map[string]map[string]int{"q-2": {"doc-b": 1}, "q-3": {"doc-a": 1, "doc-b": 2}},
		External: true,
	}
	got, stats, err := Subset(ds, ScaleSmall)
	if err != nil {
		t.Fatalf("Subset() error = %v", err)
	}
	if stats.TotalDocs != 3 || stats.UsedDocs != 3 || stats.TotalQueries != 3 || stats.UsedQueries != 2 {
		t.Fatalf("Subset() stats = %+v", stats)
	}
	docIDs := make([]string, 0, len(got.Documents))
	for _, doc := range got.Documents {
		docIDs = append(docIDs, doc.ID)
	}
	wantDocs := []string{"doc-a", "doc-b", "doc-c"}
	for i, want := range wantDocs {
		if docIDs[i] != want {
			t.Fatalf("subset docs = %v, want %v", docIDs, wantDocs)
		}
	}
	if len(got.Queries) != 2 || got.Queries[0].ID != "q-2" || got.Queries[1].ID != "q-3" {
		t.Fatalf("subset queries = %+v, want q-2 and q-3", got.Queries)
	}
	if len(got.Qrels["q-3"]) != 2 {
		t.Fatalf("subset qrels = %+v, want both relevant docs kept", got.Qrels)
	}
}

// TestSubsetEmptyQueries 校验无有效查询时返回错误，避免产生无意义的指标。
func TestSubsetEmptyQueries(t *testing.T) {
	ds := ragquality.Dataset{
		Documents: []ragquality.Document{{ID: "doc-a"}},
		Queries:   []ragquality.Query{{ID: "q-1", Text: "x", DocIDs: []string{"doc-missing"}}},
		External:  true,
	}
	if _, _, err := Subset(ds, ScaleSmall); err == nil {
		t.Fatal("Subset() error = nil, want an error")
	}
}
