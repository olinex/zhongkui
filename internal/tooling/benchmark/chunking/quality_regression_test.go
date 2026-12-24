package chunking

import (
	// 标准库
	"os"
	"strings"
	"testing"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/docclean"
)

// TestGoldenRegression 对 structural 与 recursive 两种确定性切片模式执行「清洗 → 切片 → 指标」
// 回归：结构保真率与噪声清除率是硬门槛（必须为 1），Recall@K、MRR@K、NDCG@K、Precision@K 与长度
// 指标与基线比较（检索指标不得低于基线减容差，长度指标不得高于基线加容差，评估深度必须与基线
// 一致）。基线文件不存在或设置 RAG_GOLDEN_UPDATE=1 时以本轮指标重写基线；硬门槛未通过时不写基线，
// 避免把损坏状态固化为基线。
func TestGoldenRegression(t *testing.T) {
	ds, err := LoadGoldenDataset()
	if err != nil {
		t.Fatalf("load golden dataset: %v", err)
	}
	if len(ds.Documents) == 0 {
		t.Fatal("golden dataset contains no document")
	}
	if len(ds.Queries) == 0 {
		t.Fatal("golden dataset contains no query")
	}
	update := os.Getenv(updateBaselineEnv) == "1"
	stored, existed, err := loadGoldenBaseline(goldenBaselinePath)
	if err != nil {
		t.Fatalf("load golden baseline: %v", err)
	}
	establish := update || !existed
	if !existed {
		t.Logf("基线文件 %s 不存在，本轮指标将作为初始基线写入", goldenBaselinePath)
	}

	fresh := &goldenBaseline{}
	hardGateOK := true
	for _, mode := range Modes() {
		t.Run(string(mode), func(t *testing.T) {
			report, err := Evaluate(ds, mode, 5)
			if err != nil {
				t.Fatalf("evaluate mode %s: %v", mode, err)
			}
			t.Logf("%s 模式：文档 %d 分块 %d 查询 %d Recall@%d %.4f MRR@%d %.4f NDCG@%d %.4f Precision@%d %.4f 结构保真率 %.2f 噪声清除率 %.2f 过短率 %.4f 超长率 %.4f",
				mode, report.Metrics.Documents, report.Metrics.ChunkCount, report.Metrics.QueryCount,
				report.Metrics.TopK, report.Metrics.RecallAtK, report.Metrics.TopK, report.Metrics.MRRAtK,
				report.Metrics.TopK, report.Metrics.NDCGAtK, report.Metrics.TopK, report.Metrics.PrecisionAtK,
				report.Metrics.StructureFidelity, report.Metrics.NoiseClearance, report.Metrics.TooShortRate,
				report.Metrics.TooLongRate)
			if want := EvaluableQueryCount(ds); report.Metrics.QueryCount != want {
				t.Errorf("%s 参与评估的查询数 %d 与声明相关性的查询数 %d 不一致（有可评估查询被静默剔除）",
					mode, report.Metrics.QueryCount, want)
			}
			if report.Metrics.StructureFidelity < 1 {
				hardGateOK = false
				t.Errorf("%s 结构保真率 %.2f 未达到硬门槛 1.00", mode, report.Metrics.StructureFidelity)
				for _, detail := range report.StructureFailures {
					t.Errorf("%s 结构保真失败：%s", mode, detail)
				}
			}
			if report.Metrics.NoiseClearance < 1 {
				hardGateOK = false
				t.Errorf("%s 噪声清除率 %.2f 未达到硬门槛 1.00", mode, report.Metrics.NoiseClearance)
				for _, detail := range report.NoiseFailures {
					t.Errorf("%s 噪声未清除：%s", mode, detail)
				}
			}
			fresh.setRecord(mode, newGoldenModeBaseline(report))
			if establish {
				return
			}
			base := stored.recordOf(mode)
			if base == nil {
				t.Errorf("%s 模式缺少基线记录，请设置 %s=1 刷新基线", mode, updateBaselineEnv)
				return
			}
			diffs := compareGoldenMetrics(report.Metrics, base)
			if len(diffs) == 0 {
				return
			}
			for _, diff := range diffs {
				t.Errorf("%s 模式指标劣化：%s", mode, diff)
			}
			for _, line := range formatGoldenQueryDiff(report, base) {
				t.Logf("%s 模式%s", mode, line)
			}
		})
	}

	if !establish {
		return
	}
	if !hardGateOK {
		t.Logf("硬门槛未通过，跳过基线写入：修复结构与噪声问题后再刷新基线")
		return
	}
	if err := saveGoldenBaseline(goldenBaselinePath, fresh); err != nil {
		t.Fatalf("save golden baseline: %v", err)
	}
	t.Logf("已写入基线文件 %s", goldenBaselinePath)
}

// TestGoldenCorpusAnnotations 校验内置标注集的自洽性：anchors 必须能在清洗后的正文中找到（否则该
// 查询永远无法命中），noise 片段必须已被清洗规则清除，查询标注的文档必须存在。该测试把语料错误与
// 规则劣化区分开，避免标错锚点后基线被静默下调。
func TestGoldenCorpusAnnotations(t *testing.T) {
	ds, err := loadBuiltin(goldenDir)
	if err != nil {
		t.Fatalf("load builtin golden dataset: %v", err)
	}
	if len(ds.Documents) < 4 {
		t.Fatalf("builtin golden corpus must cover at least 4 documents, got %d", len(ds.Documents))
	}
	cleaned := make(map[string]string, len(ds.Documents))
	for _, doc := range ds.Documents {
		profile, _ := docclean.ProfileFor(docclean.Source(doc.Source))
		text, _ := docclean.Clean(doc.Text, profile)
		cleaned[doc.ID] = text
	}
	if len(ds.Queries) < 8 {
		t.Fatalf("builtin golden query set must contain at least 8 queries, got %d", len(ds.Queries))
	}
	for _, query := range ds.Queries {
		if len(query.Anchors) == 0 {
			t.Errorf("查询 %s 缺少 anchors，无法判定相关性", query.ID)
		}
		for _, docID := range query.DocIDs {
			text, ok := cleaned[docID]
			if !ok {
				t.Errorf("查询 %s 标注的文档 %s 不在语料中", query.ID, docID)
				continue
			}
			for _, anchor := range query.Anchors {
				if !strings.Contains(text, anchor) {
					t.Errorf("查询 %s 的 anchor %q 未出现在清洗后的文档 %s 中", query.ID, anchor, docID)
				}
			}
			for _, noise := range query.Noise {
				if strings.Contains(text, noise) {
					t.Errorf("查询 %s 的 noise 片段 %q 未被清洗规则清除（文档 %s）", query.ID, noise, docID)
				}
			}
		}
	}
}
