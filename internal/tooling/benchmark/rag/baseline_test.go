// 本文件覆盖离线黄金基线的纯逻辑：基线指纹、比率四舍五入与读写往返，以及容差比较（指标退化、
// 硬门槛、指纹不一致时不可比）。全部用例不依赖外部数据集与网络。
package rag

import (
	"path/filepath"
	"testing"
)

// baselineTestInfo 构造一组固定的数据集信息，供基线与比较用例复用。
func baselineTestInfo() DatasetInfo {
	return DatasetInfo{
		Name:         "scifact",
		Scale:        string(ScaleLarge),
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
	base := NewBaseline(baselineTestInfo(), 5, baselineTestModes())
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
	base := NewBaseline(info, 5, modes)

	if diffs, comparable := CompareBaseline(base, info, 5, modes); !comparable || len(diffs) != 0 {
		t.Errorf("CompareBaseline(identical) = %v (comparable=%v), want no differences", diffs, comparable)
	}

	regressed := baselineTestModes()
	regressed[0].PrecisionAtK = 0.1
	regressed[0].ZeroRelevanceRate = 0.5
	regressed[0].TooLongRate = 0.2
	diffs, comparable := CompareBaseline(base, info, 5, regressed)
	if !comparable {
		t.Fatal("CompareBaseline(regressed) is not comparable, want comparable")
	}
	wantKinds := []BaselineDiffKind{BaselineDiffPrecision, BaselineDiffZeroRelevance, BaselineDiffTooLong}
	if len(diffs) != len(wantKinds) {
		t.Fatalf("CompareBaseline(regressed) = %v, want %d differences", diffs, len(wantKinds))
	}
	for i, want := range wantKinds {
		if diffs[i].Kind != want {
			t.Errorf("diff[%d].Kind = %q, want %q", i, diffs[i].Kind, want)
		}
	}
	if diffs[0].Mode != "structural" || diffs[0].TopK != 5 {
		t.Errorf("precision diff = %+v, want the structural mode at k=5", diffs[0])
	}

	broken := baselineTestModes()
	broken[0].StructureFidelity = 0.9
	brokenDiffs, _ := CompareBaseline(base, info, 5, broken)
	if len(brokenDiffs) != 1 || brokenDiffs[0].Kind != BaselineDiffStructure {
		t.Errorf("CompareBaseline(structure fidelity < 1) = %v, want a single structure hard-gate difference", brokenDiffs)
	}

	otherScale := info
	otherScale.Scale = string(ScaleSmall)
	if _, comparable := CompareBaseline(base, otherScale, 5, modes); comparable {
		t.Error("CompareBaseline(other scale) is comparable, want false")
	}
	if _, comparable := CompareBaseline(base, info, 10, modes); comparable {
		t.Error("CompareBaseline(other topK) is comparable, want false")
	}
}

// TestBaselineRoundTrip 覆盖基线文件读写往返与缺失文件提示。
func TestBaselineRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "golden", "scifact-large.json")
	want := NewBaseline(baselineTestInfo(), 5, baselineTestModes())
	if err := SaveBaseline(path, want); err != nil {
		t.Fatalf("SaveBaseline() error = %v", err)
	}
	got, err := LoadBaseline(path)
	if err != nil {
		t.Fatalf("LoadBaseline() error = %v", err)
	}
	if got.Key != want.Key || len(got.Modes) != len(want.Modes) {
		t.Errorf("LoadBaseline() = %+v, want %+v", got, want)
	}
	if got.Modes[0].ZeroRelevanceRate != want.Modes[0].ZeroRelevanceRate {
		t.Errorf("loaded zero-relevance rate = %v, want %v", got.Modes[0].ZeroRelevanceRate, want.Modes[0].ZeroRelevanceRate)
	}
	if _, err := LoadBaseline(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Error("LoadBaseline(missing) error = nil, want a hint to refresh the baseline")
	}
}
