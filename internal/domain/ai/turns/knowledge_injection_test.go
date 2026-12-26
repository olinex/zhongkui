// 本文件覆盖知识注入预算与检索条数上限的规划：预算按生效工具预留的一半推导，条数上限随预算与
// 切片下限收缩并受 retrieval.maxTopK 约束，容量未知时保持可用的确定行为。

package turns

import (
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/budget"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
)

// TestKnowledgeInjectionOf 校验注入预算与条数上限的推导：大窗口由预留封顶、小窗口按可用空间收敛、
// 预算不足以容纳一条时仍保留一条整块、容量未知时取预留的 1/InjectionSharesPerTurn。
func TestKnowledgeInjectionOf(t *testing.T) {
	settings := config.Settings{
		Context: config.ContextSettings{ToolResultReserveTokens: 20480},
		Chunking: config.ChunkingSettings{
			MinSizeTokens: 256,
		},
		Retrieval: config.RetrievalSettings{MaxTopK: 10},
	}
	cases := []struct {
		name          string
		limits        budget.Limits
		wantInject    int
		wantRetrieval int
	}{
		{
			name:          "容量未知按预留均分",
			limits:        budget.Limits{ToolReserve: 20480},
			wantInject:    10240,
			wantRetrieval: 10,
		},
		{
			name:          "大窗口由预留封顶",
			limits:        budget.Limits{Capacity: 131072, Ratio: 0.8, OutputReserve: 2048, ToolReserve: 20480, Overhead: 4000},
			wantInject:    10240,
			wantRetrieval: 10,
		},
		{
			name:          "小窗口按可用空间收敛",
			limits:        budget.Limits{Capacity: 8192, Ratio: 0.8, OutputReserve: 2048, ToolReserve: 20480, Overhead: 4000},
			wantInject:    126,
			wantRetrieval: 1,
		},
		{
			name:          "可用空间为零仍保留一条",
			limits:        budget.Limits{Capacity: 4096, Ratio: 0.8, OutputReserve: 2048, ToolReserve: 20480, Overhead: 4000},
			wantInject:    1,
			wantRetrieval: 1,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			inject, retrieval := knowledgeInjectionOf(settings, c.limits)
			if inject != c.wantInject || retrieval != c.wantRetrieval {
				t.Fatalf("knowledgeInjectionOf() = (%d, %d), want (%d, %d)",
					inject, retrieval, c.wantInject, c.wantRetrieval)
			}
		})
	}
}

// TestKnowledgeInjectionOfRespectsMaxTopK 校验条数上限不超过 retrieval.maxTopK。
func TestKnowledgeInjectionOfRespectsMaxTopK(t *testing.T) {
	settings := config.Settings{
		Context:   config.ContextSettings{ToolResultReserveTokens: 20480},
		Chunking:  config.ChunkingSettings{MinSizeTokens: 256},
		Retrieval: config.RetrievalSettings{MaxTopK: 3},
	}
	_, retrieval := knowledgeInjectionOf(settings, budget.Limits{ToolReserve: 20480})
	if retrieval != 3 {
		t.Fatalf("retrieval cap = %d, want 3 (retrieval.maxTopK)", retrieval)
	}
}
