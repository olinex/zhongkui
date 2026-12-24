// 本文件覆盖知识检索最终收敛的降级与阈值逻辑：重排档位不可用时回落融合排序、未注入 resolver
// 时跳过重排、未开启精细重排时不解析档位，以及相关度阈值把整批命中过滤为低置信度。
// 全部用例不依赖 PostgreSQL（finalizeResults 只做纯排序与过滤）。
package knowledge

import (
	"context"
	"testing"

	"github.com/cloudwego/eino/components/model"

	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// fusionCands 构造一组已按融合分降序排列的候选，用于断言降级后取的是融合排序前 TopK。
func fusionCands() []*retrieval.RetrievalResult {
	return []*retrieval.RetrievalResult{
		{DocumentID: "1", Score: 0.9},
		{DocumentID: "2", Score: 0.1},
	}
}

// TestFinalizeResults 覆盖最终收敛的降级阶梯与阈值过滤。
func TestFinalizeResults(t *testing.T) {
	t.Run("重排档位不可用时回落融合排序且不报错", func(t *testing.T) {
		resolverCalls := 0
		// 模拟 flash 档位未绑定：解析直接返回错误，检索必须降级而不是失败
		r := &Retriever{
			params: aitest.Params(t, nil),
			resolver: func(models.Slot) (model.BaseChatModel, error) {
				resolverCalls++
				return nil, errors.New("ai: no chat model resolved for slot \"flash\"")
			},
		}
		got, lowConfidence := finalizeForTest(context.Background(), r, &RetrieveOptions{MaxTopK: 1, AdaptiveTopK: false, FineRerank: true}, fusionCands())
		if len(got) != 1 || got[0].DocumentID != "1" {
			t.Fatalf("final results = %v, want the top1 of the fusion order", docIDsOf(got))
		}
		if lowConfidence {
			t.Error("lowConfidence = true, want false without a threshold")
		}
		if resolverCalls != 1 {
			t.Errorf("resolver calls = %d, want 1 (the flash slot resolution is attempted once)", resolverCalls)
		}
	})

	t.Run("未注入 resolver 时跳过重排", func(t *testing.T) {
		r := &Retriever{params: aitest.Params(t, nil)}
		got, lowConfidence := finalizeForTest(context.Background(), r, &RetrieveOptions{MaxTopK: 2, AdaptiveTopK: false, FineRerank: true}, fusionCands())
		if len(got) != 2 || got[0].DocumentID != "1" || got[1].DocumentID != "2" {
			t.Errorf("final results = %v, want the whole fusion order", docIDsOf(got))
		}
		if lowConfidence {
			t.Error("lowConfidence = true, want false without a threshold")
		}
	})

	t.Run("未开启精细重排时不解析档位", func(t *testing.T) {
		resolverCalls := 0
		r := &Retriever{
			params: aitest.Params(t, nil),
			resolver: func(models.Slot) (model.BaseChatModel, error) {
				resolverCalls++
				return nil, errors.New("should not be resolved")
			},
		}
		got, _ := finalizeForTest(context.Background(), r, &RetrieveOptions{MaxTopK: 1, AdaptiveTopK: false}, fusionCands())
		if len(got) != 1 || got[0].DocumentID != "1" {
			t.Errorf("final results = %v, want the top1 of the fusion order", docIDsOf(got))
		}
		if resolverCalls != 0 {
			t.Errorf("resolver calls = %d, want 0 when fine rerank is disabled", resolverCalls)
		}
	})

	t.Run("阈值把整批命中过滤为低置信度", func(t *testing.T) {
		r := &Retriever{params: aitest.Params(t, map[string]string{"retrieval.minRelevanceScore": "0.8"})}
		noisy := []*retrieval.RetrievalResult{
			{DocumentID: "1", Score: 0.3},
			{DocumentID: "2", Score: 0.1},
		}
		got, lowConfidence := finalizeForTest(context.Background(), r, &RetrieveOptions{MaxTopK: 5, AdaptiveTopK: false}, noisy)
		if len(got) != 0 {
			t.Errorf("final results = %v, want none above the threshold", docIDsOf(got))
		}
		if !lowConfidence {
			t.Error("lowConfidence = false, want true when every hit is below the threshold")
		}
	})

	t.Run("阈值之上仍有命中时不标记低置信度", func(t *testing.T) {
		r := &Retriever{params: aitest.Params(t, map[string]string{"retrieval.minRelevanceScore": "0.8"})}
		got, lowConfidence := finalizeForTest(context.Background(), r, &RetrieveOptions{MaxTopK: 5, AdaptiveTopK: false}, fusionCands())
		if len(got) != 1 || got[0].DocumentID != "1" {
			t.Errorf("final results = %v, want only the hit above the threshold", docIDsOf(got))
		}
		if lowConfidence {
			t.Error("lowConfidence = true, want false when a hit survives the threshold")
		}
	})
}

// docIDsOf 提取检索结果的文档 ID 序列，便于断言顺序。
func docIDsOf(results []*retrieval.RetrievalResult) []string {
	out := make([]string, 0, len(results))
	for _, res := range results {
		out = append(out, res.DocumentID)
	}
	return out
}
