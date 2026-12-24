// 本文件用 PostgreSQL 测试库验证中文关键词路的双层口径：宽松层保证短专名少命中一个字也能进入
// 候选，严格层把精确命中排到前面；同时验证关闭宽松层后只用严格层过滤（召回变窄的回滚口径）。

package knowledge

import (
	"context"
	"strings"
	"testing"

	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// containsContent 报告命中结果中是否存在包含指定片段的条目。
func containsContent(hits []*retrieval.RetrievalResult, fragment string) bool {
	for _, hit := range hits {
		if strings.Contains(hit.Content, fragment) {
			return true
		}
	}
	return false
}

// TestRetriever_KeywordChineseStrictFirst 校验中文关键词路的排序口径：精确匹配的分块排在首位；
// 只共享单个二元组的分块仍可经宽松层进入候选（保证短专名与换词边界的召回），但不得排在前面；
// 与查询没有任何共同二元组的分块不进入候选。
func TestRetriever_KeywordChineseStrictFirst(t *testing.T) {
	ctx := context.Background()
	db := testdb.Core(t)
	docID := createFormatTestDoc(t, ctx, db, "采集与镜像配置", docconv.FormatGenerated)
	createFormatTestChunk(t, ctx, db, docID,
		"采集网卡需要绑定到交换机的镜像口，绑定完成后镜像流量会复制到采集网口")
	createFormatTestChunk(t, ctx, db, docID,
		"如何开启采集开关")
	createFormatTestChunk(t, ctx, db, docID,
		"告警通知支持邮件与 Webhook 两种通道")

	retriever := &Retriever{db: db}
	options := &RetrieveOptions{TenantName: "default", MaxTopK: 10, Candidates: 10}

	hits, err := retriever.keywordRetrieve(ctx, options, "采集网卡如何绑定到交换机镜像口")
	if err != nil {
		t.Fatalf("keywordRetrieve 中文查询 error = %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("中文查询没有召回任何分块")
	}
	if !strings.Contains(hits[0].Content, "采集网卡需要绑定") {
		t.Errorf("首位命中应为精确分块，实际为 %q", hits[0].Content)
	}
	for i, hit := range hits {
		if !strings.Contains(hit.Content, "如何开启采集开关") {
			continue
		}
		if i == 0 {
			t.Error("只共享单个二元组的分块不应排在首位")
		}
	}
	if containsContent(hits, "告警通知") {
		t.Error("与查询没有共同二元组的分块不应进入候选")
	}
}

// TestRetriever_KeywordChineseStrictOnly 校验关闭宽松层后的口径：只用严格层过滤，只共享单个
// 二元组的分块不再进入候选，精确分块仍然命中。
func TestRetriever_KeywordChineseStrictOnly(t *testing.T) {
	ctx := context.Background()
	db := testdb.Core(t)
	docID := createFormatTestDoc(t, ctx, db, "采集与镜像配置", docconv.FormatGenerated)
	createFormatTestChunk(t, ctx, db, docID,
		"采集网卡需要绑定到交换机的镜像口，绑定完成后镜像流量会复制到采集网口")
	createFormatTestChunk(t, ctx, db, docID,
		"如何开启采集开关")

	retriever := &Retriever{db: db}
	strictOnly := &RetrieveOptions{TenantName: "default", MaxTopK: 10, Candidates: 10, KeywordStrictOnly: true}

	hits, err := retriever.keywordRetrieve(ctx, strictOnly, "采集网卡如何绑定到交换机镜像口")
	if err != nil {
		t.Fatalf("keywordRetrieve(严格层) error = %v", err)
	}
	if containsContent(hits, "如何开启采集开关") {
		t.Error("关闭宽松层后，只共享单个二元组的分块不应进入候选")
	}
}

// TestRetriever_KeywordChineseStopwordOnly 校验查询只含中文虚词时跳过关键词路：返回空结果且不报错，
// 避免 to_tsquery 收到空串。
func TestRetriever_KeywordChineseStopwordOnly(t *testing.T) {
	ctx := context.Background()
	db := testdb.Core(t)
	docID := createFormatTestDoc(t, ctx, db, "虚词查询", docconv.FormatGenerated)
	createFormatTestChunk(t, ctx, db, docID, "如何配置镜像口")

	retriever := &Retriever{db: db}
	hits, err := retriever.keywordRetrieve(ctx, &RetrieveOptions{TenantName: "default", Candidates: 10}, "如何")
	if err != nil {
		t.Fatalf("keywordRetrieve(纯虚词) error = %v", err)
	}
	if len(hits) != 0 {
		t.Errorf("纯虚词查询命中 %d 条，want 0", len(hits))
	}
}

// TestRetriever_KeywordTraditionalQuery 校验繁体查询能命中简体正文：两侧同源繁简折叠。
func TestRetriever_KeywordTraditionalQuery(t *testing.T) {
	ctx := context.Background()
	db := testdb.Core(t)
	docID := createFormatTestDoc(t, ctx, db, "繁简折叠", docconv.FormatGenerated)
	createFormatTestChunk(t, ctx, db, docID, "采集网卡需要绑定到交换机的镜像口")

	retriever := &Retriever{db: db}
	hits, err := retriever.keywordRetrieve(ctx, &RetrieveOptions{TenantName: "default", Candidates: 10}, "採集網卡綁定鏡像口")
	if err != nil {
		t.Fatalf("keywordRetrieve(繁体查询) error = %v", err)
	}
	if !containsContent(hits, "采集网卡需要绑定") {
		t.Errorf("繁体查询未召回简体分块，命中 %d 条", len(hits))
	}
}
