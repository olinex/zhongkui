// 本文件覆盖报告聚合：环节覆盖判定（未评测环节必须显式标注并给出补齐命令）、异常查询的
// 严重度排序与门禁计数。全部用例只构造内存中的报告结构。
package report

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/corpus"
	"zhongkuisec.com/zhongkui/internal/tooling/benchmark/rag"
)

// stageOf 返回指定键的环节视图。
func stageOf(stages []Stage, key string) Stage {
	for _, stage := range stages {
		if stage.Key == key {
			return stage
		}
	}
	return Stage{}
}

// TestBuildStagesMarksUncovered 校验只有端到端报告时，分路、融合、重排、改写、自适应与答案环节
// 都被标注为未评测并给出补齐提示，而不是默认为通过。
func TestBuildStagesMarksUncovered(t *testing.T) {
	doc := Document{RAG: []rag.Report{sampleE2E()}, ragPaths: []string{"e2e.json"}}
	doc.Stages = buildStages(doc)

	if index := stageOf(doc.Stages, StageIndex); !index.Covered {
		t.Error("index stage covered = false, want true with an e2e report")
	}
	for _, key := range []string{StageRetrieval, StageFusion, StageRerank, StageRewrite, StageAdaptive, StageAnswer} {
		stage := stageOf(doc.Stages, key)
		if stage.Covered {
			t.Errorf("%s stage covered = true, want false without the dedicated arm", key)
		}
		if stage.HintKey == "" {
			t.Errorf("%s stage hint = empty, want a command hint", key)
		}
		if stage.Gate != corpus.GateUnknown {
			t.Errorf("%s stage gate = %q, want unknown without a compared gate", key, stage.Gate)
		}
	}
	if injection := stageOf(doc.Stages, StageInjection); !injection.Covered {
		t.Error("injection stage covered = false, want true with an e2e report")
	}
}

// TestCollectAnomaliesSortsBySeverity 校验异常查询按「失败 > 空结果 > 零相关 > 预算丢弃 >
// 低置信度」排序，正常查询不进清单。
func TestCollectAnomaliesSortsBySeverity(t *testing.T) {
	report := sampleE2E()
	report.Queries = []rag.QueryRecord{
		{QueryID: "q-low", LowConfidence: true, Items: 3, RelevantDocs: 1},
		{QueryID: "q-budget", OmittedItems: 1, Items: 3, RelevantDocs: 2},
		{QueryID: "q-zero", ZeroRelevance: true, Items: 3, RelevantDocs: 1},
		{QueryID: "q-empty", Empty: true, ZeroRelevance: true},
		{QueryID: "q-failed", Error: "boom"},
		{QueryID: "q-ok", HitRank: 1, Items: 2, RelevantDocs: 1},
	}
	doc := Document{RAG: []rag.Report{report}, ragPaths: []string{"e2e.json"}}
	anomalies := collectAnomalies(doc)
	want := []string{"q-failed", "q-empty", "q-zero", "q-budget", "q-low"}
	if len(anomalies) != len(want) {
		t.Fatalf("collectAnomalies() = %d items, want %d: %+v", len(anomalies), len(want), anomalies)
	}
	for index, wantID := range want {
		if anomalies[index].QueryID != wantID {
			t.Errorf("anomalies[%d].QueryID = %q, want %q", index, anomalies[index].QueryID, wantID)
		}
	}
	if anomalies[0].Reasons[0] != "failed" || anomalies[3].Reasons[0] != "budget" {
		t.Errorf("reasons = %q/%q, want failed/budget", anomalies[0].Reasons, anomalies[3].Reasons)
	}
}

// TestDatasets 校验数据集标识去重并升序。
func TestDatasets(t *testing.T) {
	first := sampleE2E()
	second := sampleE2E()
	second.Dataset.Name = "beir"
	second.Dataset.Scale = "small"
	doc := Document{RAG: []rag.Report{first, second}, Arms: []rag.ArmReport{sampleArms()}}
	got := doc.Datasets()
	want := []string{"beir/small", "scifact/medium"}
	if len(got) != len(want) {
		t.Fatalf("Datasets() = %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Errorf("Datasets()[%d] = %q, want %q", index, got[index], want[index])
		}
	}
}

// TestSummarizeGates 校验门禁计数按状态聚合，没有门禁段的报告不计入。
func TestSummarizeGates(t *testing.T) {
	regressed := sampleE2E()
	regressed.Gate = &corpus.Gate{Status: corpus.GateRegressed}
	passed := sampleE2E()
	passed.Gate = &corpus.Gate{Status: corpus.GatePassed}
	doc := Document{RAG: []rag.Report{regressed, passed, sampleE2E()}}
	summary := summarizeGates(doc)
	if len(summary.Counts) != 2 {
		t.Fatalf("counts = %+v, want two statuses", summary.Counts)
	}
	if summary.Counts[0].Status != corpus.GateRegressed || summary.Counts[0].Count != 1 {
		t.Errorf("first count = %+v, want one regressed entry", summary.Counts[0])
	}
	if summary.Counts[1].Status != corpus.GatePassed || summary.Counts[1].Count != 1 {
		t.Errorf("second count = %+v, want one passed entry", summary.Counts[1])
	}
}
