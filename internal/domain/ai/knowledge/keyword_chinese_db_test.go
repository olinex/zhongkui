// 本文件用 PostgreSQL 测试库验证中文关键词路的过滤口径：查询串经 textsearch 词元化后要求至少
// 命中两个 CJK bigram，且中文虚词 bigram 不参与匹配，使只共享单个常见词的分块不再进入候选。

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

// TestRetriever_KeywordChineseNoiseFilter 校验中文关键词路的最小命中与虚词过滤：相关分块被召回，
// 而只共享「采集」一个 bigram 的分块因不满足「至少两个 bigram」被挡掉。
func TestRetriever_KeywordChineseNoiseFilter(t *testing.T) {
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
	options := &RetrieveOptions{TenantName: "default", TopK: 10, Candidates: 10}

	hits, err := retriever.keywordRetrieve(ctx, options, "采集网卡如何绑定到交换机镜像口")
	if err != nil {
		t.Fatalf("keywordRetrieve 中文查询 error = %v", err)
	}
	if !containsContent(hits, "采集网卡需要绑定") {
		t.Errorf("中文查询未召回相关分块，命中 %d 条", len(hits))
	}
	if containsContent(hits, "如何开启采集开关") {
		t.Errorf("只共享单个 bigram（采集）的分块不应进入候选")
	}
	if containsContent(hits, "告警通知") {
		t.Errorf("无共同 bigram 的分块不应进入候选")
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
