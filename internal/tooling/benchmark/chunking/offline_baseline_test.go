// 本文件覆盖离线黄金基线的纯逻辑：基线指纹、比率四舍五入与读写往返，以及容差比较（指标退化、
// 硬门槛、指纹不一致时不可比）。全部用例不依赖外部数据集与网络。
package chunking

import (
	"path/filepath"
	"testing"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// baselineTestInfo 构造一组固定的数据集信息，供基线与比较用例复用。
func baselineTestInfo() corpus.DatasetInfo {
	return corpus.DatasetInfo{
		Name:         "scifact",
		Scale:        string(corpus.ScaleLarge),
		TotalDocs:    100,
		UsedDocs:     100,
		TotalQueries: 20,
		UsedQueries:  20,
	}
}

// baselineTestModes 构造一组固定的模式指标，供基线与比较用例复用。
func baselineTestModes() []ModeSummary {
	return []ModeSummary{
		{
			Mode:              "structural",
			Documents:         100,
			Chunks:            120,
			Queries:           20,
			TopK:              5,
			RecallAtK:         0.6966388,
			MRRAtK:            0.6249,
			NDCGAtK:           0.6236,
			PrecisionAtK:      0.178,
			StructureFidelity: 1,
			NoiseClearance:    1,
			TooShortRate:      0.149,
			TooLongRate:       0.0218,
			ZeroRelevanceRate: 0.25,
		},
	}
}

// TestNewBaseline 覆盖基线构造：指纹取数据集口径与深度，比率按四位小数收口。
func TestNewBaseline(t *testing.T) {
	base := NewOfflineBaseline(baselineTestInfo(), 5, baselineTestModes())
	want := BaselineKey{
		Dataset:      "scifact",
		Scale:        "large",
		TotalDocs:    100,
		UsedDocs:     100,
		TotalQueries: 20,
		UsedQueries:  20,
		TopK:         5,
	}
	if base.Key != want {
		t.Errorf("baseline key = %+v, want %+v", base.Key, want)
	}
	if got := base.Modes[0].RecallAtK; got != 0.6966 {
		t.Errorf("rounded recall = %v, want 0.6966", got)
	}
}

// TestCompareBaseline 覆盖基线比较：一致时通过；指标退化与硬门槛未达标被识别；指纹不一致不可比。
func TestCompareBaseline(t *testing.T) {
	info := baselineTestInfo()
	modes := baselineTestModes()
	base := NewOfflineBaseline(info, 5, modes)

	if diffs, comparable := CompareOfflineBaseline(base, info, 5, modes); !comparable || len(diffs) != 0 {
		t.Errorf("CompareOfflineBaseline(identical) = %v (comparable=%v), want no differences", diffs, comparable)
	}

	regressed := baselineTestModes()
	regressed[0].PrecisionAtK = 0.1
	regressed[0].ZeroRelevanceRate = 0.5
	regressed[0].TooLongRate = 0.2
	diffs, comparable := CompareOfflineBaseline(base, info, 5, regressed)
	if !comparable {
		t.Fatal("CompareOfflineBaseline(regressed) is not comparable, want comparable")
	}
	wantKinds := []corpus.DiffKind{DiffPrecision, DiffZeroRelevance, DiffTooLong}
	if len(diffs) != len(wantKinds) {
		t.Fatalf("CompareOfflineBaseline(regressed) = %v, want %d differences", diffs, len(wantKinds))
	}
	for i, want := range wantKinds {
		if diffs[i].Kind != want {
			t.Errorf("diff[%d].Kind = %q, want %q", i, diffs[i].Kind, want)
		}
	}
	if diffs[0].Target != "structural" || diffs[0].TopK != 5 {
		t.Errorf("precision diff = %+v, want the structural mode at k=5", diffs[0])
	}

	broken := baselineTestModes()
	broken[0].StructureFidelity = 0.9
	brokenDiffs, _ := CompareOfflineBaseline(base, info, 5, broken)
	if len(brokenDiffs) != 1 || brokenDiffs[0].Kind != DiffStructure {
		t.Errorf("CompareOfflineBaseline(structure fidelity < 1) = %v, want a single structure hard-gate difference", brokenDiffs)
	}

	otherScale := info
	otherScale.Scale = string(corpus.ScaleSmall)
	if _, comparable := CompareOfflineBaseline(base, otherScale, 5, modes); comparable {
		t.Error("CompareOfflineBaseline(other scale) is comparable, want false")
	}
	if _, comparable := CompareOfflineBaseline(base, info, 10, modes); comparable {
		t.Error("CompareOfflineBaseline(other topK) is comparable, want false")
	}
}

// TestBaselineRoundTrip 覆盖基线文件读写往返与缺失文件提示。
func TestBaselineRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "golden", "scifact-medium.json")
	want := NewOfflineBaseline(baselineTestInfo(), 5, baselineTestModes())
	if err := SaveOfflineBaseline(path, want); err != nil {
		t.Fatalf("SaveOfflineBaseline() error = %v", err)
	}
	got, err := LoadOfflineBaseline(path)
	if err != nil {
		t.Fatalf("LoadOfflineBaseline() error = %v", err)
	}
	if got.Key != want.Key || len(got.Modes) != len(want.Modes) {
		t.Errorf("LoadOfflineBaseline() = %+v, want %+v", got, want)
	}
	if got.Modes[0].ZeroRelevanceRate != want.Modes[0].ZeroRelevanceRate {
		t.Errorf("loaded zero-relevance rate = %v, want %v", got.Modes[0].ZeroRelevanceRate, want.Modes[0].ZeroRelevanceRate)
	}
	if _, err := LoadOfflineBaseline(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("LoadOfflineBaseline(missing) error = nil, want a hint to refresh the baseline")
	}
}

// TestCompareBaselineDiffAnnotations 校验差异项带本次生效的容差与比较方向：检索指标允许下降
// 检索容差，长度指标允许上升长度容差，结构保真与噪声清除是必须为 1 的硬门槛。
func TestCompareBaselineDiffAnnotations(t *testing.T) {
	info := baselineTestInfo()
	base := NewOfflineBaseline(info, 5, baselineTestModes())
	regressed := baselineTestModes()
	regressed[0].RecallAtK = 0.5
	regressed[0].ZeroRelevanceRate = 0.9
	regressed[0].TooLongRate = 0.5
	diffs, comparable := CompareOfflineBaseline(base, info, 5, regressed)
	if !comparable {
		t.Fatal("CompareOfflineBaseline(regressed) is not comparable, want comparable")
	}
	byKind := make(map[corpus.DiffKind]corpus.Diff, len(diffs))
	for _, diff := range diffs {
		byKind[diff.Kind] = diff
	}
	recall, ok := byKind[DiffRecall]
	if !ok {
		t.Fatalf("diffs = %+v, want a recall diff", diffs)
	}
	if recall.Tolerance != corpus.RetrievalTolerance || recall.Direction != corpus.DiffHigherIsBetter {
		t.Errorf("recall diff = %+v, want retrieval tolerance and higher-is-better", recall)
	}
	zeroRelevance, ok := byKind[DiffZeroRelevance]
	if !ok {
		t.Fatalf("diffs = %+v, want a zero-relevance diff", diffs)
	}
	if zeroRelevance.Direction != corpus.DiffLowerIsBetter {
		t.Errorf("zero-relevance direction = %q, want lower-is-better", zeroRelevance.Direction)
	}
	tooLong, ok := byKind[DiffTooLong]
	if !ok {
		t.Fatalf("diffs = %+v, want a too-long diff", diffs)
	}
	if tooLong.Tolerance != corpus.LengthTolerance || tooLong.Direction != corpus.DiffLowerIsBetter {
		t.Errorf("too-long diff = %+v, want length tolerance and lower-is-better", tooLong)
	}
}
