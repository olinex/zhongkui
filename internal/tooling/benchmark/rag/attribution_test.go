// 本文件覆盖检索路归因的纯逻辑：用构造的逐查询样本验证命中分布、混合相对单路的 Recall 增量与
// 混合条目归属，不依赖数据库与模型。
package rag

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
)

// TestComputePathAttribution 校验归因口径：q1 两路都命中，q2 只有向量路命中；混合条目分别落在
// 「两路都有」「仅向量」「两路都没有」三类。
func TestComputePathAttribution(t *testing.T) {
	keyword := []sample{
		{queryID: "q1", ranked: []string{"d1"}, hit: true, recall: 1},
		{queryID: "q2", ranked: []string{"d2"}, hit: false, recall: 0},
	}
	vector := []sample{
		{queryID: "q1", ranked: []string{"d1"}, hit: true, recall: 1},
		{queryID: "q2", ranked: []string{"d3"}, hit: true, recall: 1},
	}
	hybrid := []sample{
		{queryID: "q1", ranked: []string{"d1"}, hit: true, recall: 1},
		{queryID: "q2", ranked: []string{"d3", "d4"}, hit: true, recall: 1},
	}
	attribution := computePathAttribution(map[config.RetrievalPaths][]sample{
		config.RetrievalPathKeyword: keyword,
		config.RetrievalPathVector:  vector,
		config.RetrievalPathHybrid:  hybrid,
	})
	if attribution == nil {
		t.Fatal("三臂齐全时归因不应为空")
	}
	if attribution.Queries != 2 {
		t.Errorf("Queries = %d, want 2", attribution.Queries)
	}
	if attribution.KeywordHits != 1 || attribution.VectorHits != 2 || attribution.HybridHits != 2 {
		t.Errorf("命中数 = (%d, %d, %d), want (1, 2, 2)",
			attribution.KeywordHits, attribution.VectorHits, attribution.HybridHits)
	}
	if attribution.BothHits != 1 || attribution.KeywordOnlyHits != 0 || attribution.VectorOnlyHits != 1 || attribution.NeitherHits != 0 {
		t.Errorf("分布 = both %d / keywordOnly %d / vectorOnly %d / neither %d, want 1/0/1/0",
			attribution.BothHits, attribution.KeywordOnlyHits, attribution.VectorOnlyHits, attribution.NeitherHits)
	}
	if got := attribution.HybridRecallGainOverKeyword; got != 0.5 {
		t.Errorf("混合相对关键词的 Recall 增量 = %v, want 0.5", got)
	}
	if got := attribution.HybridRecallGainOverVector; got != 0 {
		t.Errorf("混合相对向量的 Recall 增量 = %v, want 0", got)
	}
	if attribution.HybridItemsBoth != 1 || attribution.HybridItemsVectorOnly != 1 ||
		attribution.HybridItemsKeywordOnly != 0 || attribution.HybridItemsOther != 1 {
		t.Errorf("条目归属 = both %d / vectorOnly %d / keywordOnly %d / other %d, want 1/1/0/1",
			attribution.HybridItemsBoth, attribution.HybridItemsVectorOnly,
			attribution.HybridItemsKeywordOnly, attribution.HybridItemsOther)
	}
}

// TestComputePathAttributionMissingArm 校验缺臂时不产出部分归因：缺任何一臂都返回 nil，避免把
// 无法对齐的统计当成贡献结论。
func TestComputePathAttributionMissingArm(t *testing.T) {
	only := []sample{{queryID: "q1", ranked: []string{"d1"}, hit: true, recall: 1}}
	for _, arms := range []map[config.RetrievalPaths][]sample{
		{config.RetrievalPathKeyword: only, config.RetrievalPathVector: only},
		{config.RetrievalPathKeyword: only, config.RetrievalPathHybrid: only},
		{config.RetrievalPathVector: only, config.RetrievalPathHybrid: only},
		{},
	} {
		if got := computePathAttribution(arms); got != nil {
			t.Errorf("缺臂时归因 = %+v, want nil", got)
		}
	}
}
