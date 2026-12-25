// 本文件用 PostgreSQL 测试库校验检索两路并发的观测口径：hybrid 检索时向量路与关键词路都被执行，
// 检索路阶段墙钟不会退化成两路分段耗时之和。

package knowledge

import (
	"context"
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// TestRetriever_RetrieveHybridRunsBothPaths 校验 hybrid 检索的并发观测口径：两路都执行（各自耗时
// 非零），PathStageMs 为正且不超过两路分段之和——并发时该阶段取较慢一路的墙钟，而不是相加。
func TestRetriever_RetrieveHybridRunsBothPaths(t *testing.T) {
	ctx := context.Background()
	db := testdb.Core(t)
	docID := createFormatTestDoc(t, ctx, db, "并发检索", docconv.FormatGenerated)
	createFormatTestChunk(t, ctx, db, docID, "0-dimensional biomaterials lack inductive properties")
	retriever, err := NewRetriever(db, fixedEmbedder{dim: 1536}, nil, aitest.Params(t, nil), nil)
	if err != nil {
		t.Fatalf("NewRetriever error = %v", err)
	}
	trace := &RetrieveTrace{}
	docs, err := retriever.Retrieve(ctx, "biomaterials inductive properties",
		WithTenant("default"),
		WithSearchPaths(config.RetrievalPathHybrid),
		WithRetrieveMaxTopK(5),
		WithRetrieveTrace(trace),
	)
	if err != nil {
		t.Fatalf("Retrieve error = %v", err)
	}
	if len(docs) == 0 {
		t.Fatal("hybrid 检索没有返回结果")
	}
	if trace.EmbedMs <= 0 || trace.KeywordMs <= 0 {
		t.Errorf("两路应都被执行：EmbedMs=%v KeywordMs=%v", trace.EmbedMs, trace.KeywordMs)
	}
	if trace.PathStageMs <= 0 {
		t.Errorf("PathStageMs = %v, want > 0", trace.PathStageMs)
	}
	if sum := trace.EmbedMs + trace.VectorMs + trace.KeywordMs; trace.PathStageMs > sum+1 {
		t.Errorf("PathStageMs = %v 超过两路分段之和 %v：并发阶段的墙钟不应当是分段相加", trace.PathStageMs, sum)
	}
}
