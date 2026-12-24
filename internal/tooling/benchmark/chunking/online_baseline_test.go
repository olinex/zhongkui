// 本文件覆盖在线基线（分路评测）的纯逻辑：默认路径按数据集与检索路隔离、指纹构造、读写往返、
// 容差比较，以及混合检索的关键词路归因计数。全部用例不依赖数据库与模型。
package chunking

import (
	"path/filepath"
	"testing"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// onlineTestInfo 构造一组固定的数据集信息，供在线基线与归因用例复用。
func onlineTestInfo() corpus.DatasetInfo {
	return corpus.DatasetInfo{
		Name:         "zh-keyword",
		Scale:        string(corpus.ScaleLarge),
		TotalDocs:    8,
		UsedDocs:     8,
		TotalQueries: 29,
		UsedQueries:  29,
	}
}

// onlineTestReport 构造一份固定的在线报告，供基线与比较用例复用。
func onlineTestReport() OnlineReport {
	return OnlineReport{
		Tenant:          "bench-zh-keyword",
		ChunkMode:       "structural",
		Rerank:          false,
		SearchPath:      "hybrid",
		Documents:       8,
		Chunks:          16,
		Queries:         29,
		TopK:            5,
		RecallAtK:       0.8064516,
		MRRAtK:          0.7034,
		NDCGAtK:         0.7123,
		PrecisionAtK:    0.1931,
		KeywordCoverage: 0.4138,
		KeywordOnly:     12,
		VectorOnly:      17,
		Both:            8,
	}
}

// TestOnlineBaselinePath 覆盖默认基线路径：按数据集与检索路隔离，并把非法字符收敛为路径段。
func TestOnlineBaselinePath(t *testing.T) {
	got := OnlineBaselinePath("zh-keyword", "keyword")
	want := filepath.Join(OnlineBaselineDir, "zh-keyword", "keyword.json")
	if got != want {
		t.Errorf("OnlineBaselinePath() = %q, want %q", got, want)
	}
	if escaped := OnlineBaselinePath("../etc", "hybrid"); filepath.Dir(filepath.Dir(escaped)) != OnlineBaselineDir {
		t.Errorf("OnlineBaselinePath(../etc) = %q, want it to stay inside %q", escaped, OnlineBaselineDir)
	}
	if empty := OnlineBaselinePath("", ""); empty != filepath.Join(OnlineBaselineDir, "unknown", "unknown.json") {
		t.Errorf("OnlineBaselinePath(empty) = %q, want unknown segments", empty)
	}
}

// TestNewOnlineBaseline 覆盖在线基线构造：指纹带检索路与重排开关，比率按四位小数收口。
func TestNewOnlineBaseline(t *testing.T) {
	base := NewOnlineBaseline(onlineTestInfo(), 5, onlineTestReport())
	want := OnlineBaselineKey{
		Dataset:     "zh-keyword",
		Scale:       "large",
		UsedDocs:    8,
		UsedQueries: 29,
		TopK:        5,
		Paths:       "hybrid",
		Rerank:      false,
	}
	if base.Key != want {
		t.Errorf("online baseline key = %+v, want %+v", base.Key, want)
	}
	if got := base.Report.RecallAtK; got != 0.8065 {
		t.Errorf("rounded recall = %v, want 0.8065", got)
	}
	if got := base.Report.KeywordCoverage; got != 0.4138 {
		t.Errorf("rounded keyword coverage = %v, want 0.4138", got)
	}
}

// TestCompareOnlineBaseline 覆盖在线基线比较：一致时通过；指标退化被识别；口径变化不可比。
func TestCompareOnlineBaseline(t *testing.T) {
	info := onlineTestInfo()
	report := onlineTestReport()
	base := NewOnlineBaseline(info, 5, report)

	if diffs, comparable := CompareOnlineBaseline(base, info, 5, report); !comparable || len(diffs) != 0 {
		t.Errorf("CompareOnlineBaseline(identical) = %v (comparable=%v), want no differences", diffs, comparable)
	}

	regressed := report
	regressed.RecallAtK -= 0.1
	diffs, comparable := CompareOnlineBaseline(base, info, 5, regressed)
	if !comparable {
		t.Fatal("CompareOnlineBaseline(regressed) is not comparable, want comparable")
	}
	if len(diffs) != 1 || diffs[0].Kind != DiffRecall {
		t.Fatalf("CompareOnlineBaseline(regressed) = %v, want a single recall difference", diffs)
	}
	if diffs[0].Target != "hybrid" || diffs[0].TopK != 5 {
		t.Errorf("recall diff = %+v, want the hybrid path at k=5", diffs[0])
	}

	// 检索路与重排开关都是口径的一部分：换了就跑不出可比指标
	otherPath := report
	otherPath.SearchPath = "keyword"
	if _, comparable := CompareOnlineBaseline(base, info, 5, otherPath); comparable {
		t.Error("CompareOnlineBaseline(other search path) is comparable, want false")
	}
	reranked := report
	reranked.Rerank = true
	if _, comparable := CompareOnlineBaseline(base, info, 5, reranked); comparable {
		t.Error("CompareOnlineBaseline(rerank on) is comparable, want false")
	}
	if _, comparable := CompareOnlineBaseline(base, info, 10, report); comparable {
		t.Error("CompareOnlineBaseline(other topK) is comparable, want false")
	}
}

// TestOnlineBaselineRoundTrip 覆盖在线基线文件读写往返与缺失文件提示。
func TestOnlineBaselineRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "zh-keyword", "hybrid.json")
	want := NewOnlineBaseline(onlineTestInfo(), 5, onlineTestReport())
	if err := SaveOnlineBaseline(path, want); err != nil {
		t.Fatalf("SaveOnlineBaseline() error = %v", err)
	}
	got, err := LoadOnlineBaseline(path)
	if err != nil {
		t.Fatalf("LoadOnlineBaseline() error = %v", err)
	}
	if got.Key != want.Key || got.Report.SearchPath != want.Report.SearchPath {
		t.Errorf("LoadOnlineBaseline() = %+v, want %+v", got, want)
	}
	if got.Report.KeywordOnly != want.Report.KeywordOnly || got.Report.KeywordCoverage != want.Report.KeywordCoverage {
		t.Errorf("loaded attribution = %+v, want %+v", got.Report, want.Report)
	}
	if _, err := LoadOnlineBaseline(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("LoadOnlineBaseline(missing) error = nil, want a hint to refresh the baseline")
	}
}

// TestOnlineAttribution 覆盖混合检索的归因计数：仅关键词路、仅向量路与两路共同命中的文档
// 分别计数，未出现在任何一路的结果不计入；覆盖率为「关键词路命中（含共同命中）」的占比。
func TestOnlineAttribution(t *testing.T) {
	var attr onlineAttribution
	attr.add([]string{"a", "b", "c", "d"}, []string{"a", "c"}, []string{"b", "c"})
	if attr.keyword != 1 || attr.vector != 1 || attr.both != 1 {
		t.Errorf("attribution = %+v, want keyword=1 vector=1 both=1", attr)
	}
	if got := attr.coverage(); got != 2.0/3.0 {
		t.Errorf("coverage = %v, want 2/3", got)
	}

	var empty onlineAttribution
	if got := empty.coverage(); got != 0 {
		t.Errorf("empty coverage = %v, want 0", got)
	}
	// 归因只统计最终结果：单路召回但未进入最终 topK 的文档不计入
	var finalOnly onlineAttribution
	finalOnly.add(nil, []string{"a"}, []string{"b"})
	if finalOnly.keyword != 0 || finalOnly.vector != 0 {
		t.Errorf("attribution of empty final list = %+v, want all zero", finalOnly)
	}
}
