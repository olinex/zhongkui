// 本文件覆盖抓包黄金基线的纯逻辑：基线只收录成功用例、读写往返，以及按容差比较时的
// 平台不可比、缺用例、发送量、丢包率与吞吐退化判定。全部用例不接触网卡与原始套接字。

package bench

import (
	"path/filepath"
	"testing"

	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
)

// sampleOutcome 构造一条成功用例的结果。
func sampleOutcome(name string, sent, captured int, lossRate, pps, bps float64) Outcome {
	return Outcome{
		CaptureMetrics: CaptureMetrics{
			Name:          name,
			SentCount:     sent,
			CapturedCount: captured,
			LostCount:     sent - captured,
			LossRate:      lossRate,
			PPS:           pps,
			BPS:           bps,
		},
		Wire:   "libpcap",
		Level:  "smoke",
		Mode:   "copy",
		Replay: "top-speed",
		Status: StatusOK,
	}
}

// TestNewBaselineOnlySuccessfulCases 校验基线只收录成功用例并按用例名排序。
func TestNewBaselineOnlySuccessfulCases(t *testing.T) {
	report := Report{Platform: "darwin", Outcomes: []Outcome{
		sampleOutcome("platform-smoke", 10000, 10000, 0, 400000, 200000000),
		{Wire: "xdp", Level: "smoke", Status: StatusSkipped, SkipReason: "not supported"},
		sampleOutcome("libpcap-smoke", 10000, 10000, 0, 410000, 205000000),
	}}
	baseline := NewBaseline(report)
	if baseline.Platform != BaselinePlatform() {
		t.Fatalf("baseline platform = %q, want %q", baseline.Platform, BaselinePlatform())
	}
	if len(baseline.Cases) != 2 {
		t.Fatalf("baseline cases = %d, want 2 (skipped cases must not be recorded)", len(baseline.Cases))
	}
	if baseline.Cases[0].Name != "libpcap-smoke" || baseline.Cases[1].Name != "platform-smoke" {
		t.Fatalf("baseline cases are not sorted by name: %+v", baseline.Cases)
	}
}

// TestCompareBaseline 校验基线比较：一致时无差异，平台不一致不可比，缺用例、发送量变化、
// 丢包率超容差与吞吐下降都被识别。
func TestCompareBaseline(t *testing.T) {
	report := Report{Platform: "darwin", Outcomes: []Outcome{
		sampleOutcome("libpcap-smoke", 10000, 10000, 0, 400000, 200000000),
	}}
	baseline := NewBaseline(report)

	if cmp := CompareBaseline(baseline, report); !cmp.Comparable || len(cmp.Diffs) != 0 || len(cmp.NotRun) != 0 {
		t.Fatalf("identical run = %+v, want no differences", cmp)
	}

	otherPlatform := baseline
	otherPlatform.Platform = "linux-other"
	cmp := CompareBaseline(otherPlatform, report)
	if cmp.Comparable {
		t.Fatal("platform mismatch must be incomparable")
	}
	if len(cmp.Diffs) != 1 || cmp.Diffs[0].Kind != BaselineDiffPlatform {
		t.Fatalf("platform mismatch diffs = %+v, want one platform diff", cmp.Diffs)
	}
	if cmp.Diffs[0].CurrentText != BaselinePlatform() || cmp.Diffs[0].BaselineText != "linux-other" {
		t.Fatalf("platform diff texts = %+v", cmp.Diffs[0])
	}

	cases := []struct {
		name    string
		outcome Outcome
		want    BaselineDiffKind
	}{
		{name: "新增用例", outcome: sampleOutcome("new-wire-smoke", 10000, 10000, 0, 400000, 200000000), want: BaselineDiffMissingCase},
		{name: "发送量变化", outcome: sampleOutcome("libpcap-smoke", 9000, 9000, 0, 400000, 200000000), want: BaselineDiffSent},
		{name: "丢包率上升", outcome: sampleOutcome("libpcap-smoke", 10000, 9700, 3, 400000, 200000000), want: BaselineDiffLoss},
		{name: "PPS 下降", outcome: sampleOutcome("libpcap-smoke", 10000, 10000, 0, 300000, 200000000), want: BaselineDiffPPS},
		{name: "BPS 下降", outcome: sampleOutcome("libpcap-smoke", 10000, 10000, 0, 400000, 150000000), want: BaselineDiffBPS},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			current := Report{Platform: "darwin", Outcomes: []Outcome{tc.outcome}}
			cmp := CompareBaseline(baseline, current)
			if !cmp.Comparable {
				t.Fatal("comparison must stay comparable")
			}
			if len(cmp.Diffs) != 1 || cmp.Diffs[0].Kind != tc.want {
				t.Fatalf("diffs = %+v, want a single %s diff", cmp.Diffs, tc.want)
			}
		})
	}

	// 容差内的小幅波动不判失败：吞吐下降 10%、丢包率上升 1 个百分点都在允许范围内。
	tolerated := Report{Platform: "darwin", Outcomes: []Outcome{
		sampleOutcome("libpcap-smoke", 10000, 9900, 1, 370000, 185000000),
	}}
	if cmp := CompareBaseline(baseline, tolerated); len(cmp.Diffs) != 0 {
		t.Fatalf("within-tolerance run = %+v, want no differences", cmp)
	}

	// 基线中存在但本次未成功执行的用例只记入 NotRun，不当作指标退化。
	skipped := Report{Platform: "darwin", Outcomes: []Outcome{
		{Wire: "libpcap", Level: "smoke", Status: StatusSkipped, SkipReason: "no permission"},
	}}
	cmp = CompareBaseline(baseline, skipped)
	if len(cmp.Diffs) != 0 {
		t.Fatalf("skipped run diffs = %+v, want none", cmp.Diffs)
	}
	if len(cmp.NotRun) != 1 || cmp.NotRun[0] != "libpcap-smoke" {
		t.Fatalf("skipped run notRun = %+v, want libpcap-smoke", cmp.NotRun)
	}
}

// TestBaselineRoundTrip 校验基线读写往返与缺失文件提示。
func TestBaselineRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "golden", "capture-test.json")
	report := Report{Platform: "darwin", Outcomes: []Outcome{
		sampleOutcome("libpcap-smoke", 10000, 10000, 0, 400000.123, 200000000.456),
	}}
	want := NewBaseline(report)
	if err := SaveBaseline(path, want); err != nil {
		t.Fatalf("SaveBaseline() error = %v", err)
	}
	got, exists, err := LoadBaseline(path)
	if err != nil {
		t.Fatalf("LoadBaseline() error = %v", err)
	}
	if !exists {
		t.Fatal("LoadBaseline() exists = false, want true")
	}
	if got.Platform != want.Platform || len(got.Cases) != 1 {
		t.Fatalf("LoadBaseline() = %+v, want %+v", got, want)
	}
	if got.Cases[0].PPS != 400000.12 || got.Cases[0].BPS != 200000000.46 {
		t.Fatalf("loaded rates are not rounded to two decimals: %+v", got.Cases[0])
	}
	if _, exists, err := LoadBaseline(filepath.Join(t.TempDir(), "missing.json")); err != nil || exists {
		t.Fatalf("LoadBaseline(missing) = (exists=%v, err=%v), want (false, nil)", exists, err)
	}
}

// TestGateOfMapsComparison 校验抓包比较结果投影为门禁结论：通过、不可比、部分未执行与退化各自
// 映射到明确状态，退化项带容差与方向。
func TestGateOfMapsComparison(t *testing.T) {
	report := Report{Platform: "darwin", Outcomes: []Outcome{
		sampleOutcome("libpcap-smoke", 10000, 10000, 0, 400000, 200000000),
	}}
	baseline := NewBaseline(report)

	passed := GateOf(CompareBaseline(baseline, report), "golden.json")
	if passed.Status != corpus.GatePassed || passed.BaselinePath != "golden.json" {
		t.Fatalf("passed gate = %+v, want passed with the baseline path", passed)
	}

	otherPlatform := baseline
	otherPlatform.Platform = "linux-other"
	incomparable := GateOf(CompareBaseline(otherPlatform, report), "")
	if incomparable.Status != corpus.GateIncomparable || len(incomparable.Diffs) != 1 {
		t.Fatalf("incomparable gate = %+v, want one platform diff", incomparable)
	}
	if incomparable.Diffs[0].Direction != corpus.DiffExact {
		t.Errorf("platform diff direction = %q, want exact", incomparable.Diffs[0].Direction)
	}

	skipped := Report{Platform: "darwin", Outcomes: []Outcome{
		{Wire: "libpcap", Level: "smoke", Status: StatusSkipped},
	}}
	partial := GateOf(CompareBaseline(baseline, skipped), "")
	if partial.Status != corpus.GatePartial || len(partial.NotRun) != 1 {
		t.Fatalf("partial gate = %+v, want partial with one not-run case", partial)
	}

	slow := Report{Platform: "darwin", Outcomes: []Outcome{
		sampleOutcome("libpcap-smoke", 10000, 10000, 0, 100000, 200000000),
	}}
	regressed := GateOf(CompareBaseline(baseline, slow), "")
	if regressed.Status != corpus.GateRegressed || len(regressed.Diffs) != 1 {
		t.Fatalf("regressed gate = %+v, want one regression", regressed)
	}
	if regressed.Diffs[0].Direction != corpus.DiffHigherIsBetter || regressed.Diffs[0].Tolerance <= 0 {
		t.Errorf("pps diff = %+v, want higher-is-better with a positive tolerance", regressed.Diffs[0])
	}
}
