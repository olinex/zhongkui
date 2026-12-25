// 本文件用 PostgreSQL 测试库验证英文关键词路的覆盖率门槛：十几个实词的断言经宽松层仍能召回只覆盖
// 部分实词的分块，逐词全中的分块排首位；关闭宽松层后同一断言退回逐词 AND（这也是英文长断言必须
// 放宽宽松层的原因）；逐词计数过滤与纯 tsquery 形态的宽松层结果集一致。

package knowledge

import (
	"context"
	"maps"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"zhongkuisec.com/zhongkui/internal/pkg/base"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/textsearch"
	"zhongkuisec.com/zhongkui/internal/tooling/testdb"
)

// latinKeywordFixture 构造英文关键词路的测试语料并返回关键词检索器：首块逐词覆盖断言的全部实词，
// 次块只覆盖其中三个，末块与断言没有任何共同实词。
func latinKeywordFixture(t *testing.T) (*Retriever, string) {
	t.Helper()
	ctx := context.Background()
	db := testdb.Core(t)
	docID := createFormatTestDoc(t, ctx, db, "Inductive biomaterials", docconv.FormatGenerated)
	createFormatTestChunk(t, ctx, db, docID,
		"0-dimensional biomaterials lack inductive properties in vitro")
	createFormatTestChunk(t, ctx, db, docID,
		"biomaterials with inductive properties were tested on primary cells")
	createFormatTestChunk(t, ctx, db, docID,
		"packet capture offload tuning for high throughput")
	return &Retriever{db: db}, "0-dimensional biomaterials lack inductive properties."
}

// TestRetriever_KeywordLatinCoverage 校验英文断言的召回口径：宽松层只要求命中任意两个实词，因此
// 只覆盖断言一部分实词的分块也能进入候选，而逐词全中的分块仍排在首位；与断言没有共同实词的分块
// 不进入候选。
func TestRetriever_KeywordLatinCoverage(t *testing.T) {
	ctx := context.Background()
	retriever, query := latinKeywordFixture(t)
	hits, err := retriever.keywordRetrieve(ctx, &RetrieveOptions{TenantName: "default", MaxTopK: 10, Candidates: 10}, query)
	if err != nil {
		t.Fatalf("keywordRetrieve 英文断言 error = %v", err)
	}
	if len(hits) == 0 {
		t.Fatal("英文断言没有召回任何分块")
	}
	if !containsContent(hits[:1], "0-dimensional biomaterials lack") {
		t.Errorf("首位命中应为逐词全中的分块，实际为 %q", hits[0].Content)
	}
	if !containsContent(hits, "biomaterials with inductive properties") {
		t.Error("只覆盖部分实词的分块应经宽松层进入候选")
	}
	if containsContent(hits, "packet capture offload") {
		t.Error("与断言没有共同实词的分块不应进入候选")
	}
}

// TestRetriever_KeywordLatinStrictOnly 校验回滚口径：只用严格层过滤时逐词全中才召回，只覆盖部分
// 实词的分块不再进入候选——英文长断言在该口径下近零召回，与「宽松层负责召回、严格层负责排序」
// 的分工一致。
func TestRetriever_KeywordLatinStrictOnly(t *testing.T) {
	ctx := context.Background()
	retriever, query := latinKeywordFixture(t)
	strictOnly := &RetrieveOptions{TenantName: "default", MaxTopK: 10, Candidates: 10, KeywordStrictOnly: true}
	hits, err := retriever.keywordRetrieve(ctx, strictOnly, query)
	if err != nil {
		t.Fatalf("keywordRetrieve(严格层) error = %v", err)
	}
	if !containsContent(hits, "0-dimensional biomaterials lack") {
		t.Errorf("逐词全中的分块应仍在候选内，命中 %d 条", len(hits))
	}
	if containsContent(hits, "biomaterials with inductive properties") {
		t.Error("只用严格层过滤时，只覆盖部分实词的分块不应进入候选")
	}
}

// coverageChunkKey 是「文档 ID + 块序号」的命中标识，用于比较两种过滤口径的结果集。
type coverageChunkKey struct {
	docID string
	index int
}

// TestRetriever_KeywordCoverageFilterEquivalence 校验逐词计数过滤与纯 tsquery 形态的宽松层结果集
// 完全一致：前者只是后者在 SQL 里的低成本表达（每个词元只求值一次），改写过滤方式不得改变召回
// 集合，否则候选、融合名次与基线都会漂移。
func TestRetriever_KeywordCoverageFilterEquivalence(t *testing.T) {
	ctx := context.Background()
	retriever, claim := latinKeywordFixture(t)
	for _, query := range []string{claim, "biomaterials inductive properties in vitro"} {
		hits, err := retriever.keywordRetrieve(ctx, &RetrieveOptions{TenantName: "default", MaxTopK: 100, Candidates: 100}, query)
		if err != nil {
			t.Fatalf("keywordRetrieve(%q) error = %v", query, err)
		}
		tsQuery, ok := textsearch.BuildQuery(query, textsearch.DefaultQueryWindow)
		if !ok {
			t.Fatalf("BuildQuery(%q) ok = false, want true", query)
		}
		var rows []struct {
			DocumentID string
			ChunkIndex int
		}
		if err := retriever.db.WithContext(ctx).Table("knowledge_chunks AS c").
			Select("c.document_id::text AS document_id, c.chunk_index").
			Where("c.tenant_name IN ?", base.TenantScope("default")).
			Where("c.search @@ to_tsquery('simple', ?)", tsQuery.Relaxed).
			Scan(&rows).Error; err != nil {
			t.Fatalf("宽松层直查(%q) error = %v", query, err)
		}
		got := make(map[coverageChunkKey]struct{}, len(hits))
		for _, hit := range hits {
			got[coverageChunkKey{docID: hit.DocumentID, index: hit.ChunkIndex}] = struct{}{}
		}
		want := make(map[coverageChunkKey]struct{}, len(rows))
		for _, row := range rows {
			want[coverageChunkKey{docID: row.DocumentID, index: row.ChunkIndex}] = struct{}{}
		}
		if !maps.Equal(got, want) {
			t.Errorf("查询 %q 的命中集合不一致：计数过滤 %d 条、纯 tsquery 宽松层 %d 条", query, len(got), len(want))
		}
	}
}

// TestRetriever_KeywordScanLimitBounded 校验候选行数上限的「精确或放弃」语义：命中行数超过上限时
// 放弃本路（返回空、不报错），而不是按物理顺序取前若干行参与排序——取样会把无关分块带进融合名次。
func TestRetriever_KeywordScanLimitBounded(t *testing.T) {
	ctx := context.Background()
	retriever, claim := latinKeywordFixture(t)
	hits, err := retriever.keywordRetrieve(ctx, &RetrieveOptions{
		TenantName:       "default",
		MaxTopK:          10,
		Candidates:       10,
		KeywordScanLimit: 1,
	}, claim)
	if err != nil {
		t.Fatalf("keywordRetrieve(候选上限 1) error = %v", err)
	}
	if len(hits) != 0 {
		t.Fatalf("命中行数超过候选上限 1 时应放弃本路，实际返回 %d 条", len(hits))
	}
	// 上限足够大时对全部命中行精确排序，召回恢复
	hits, err = retriever.keywordRetrieve(ctx, &RetrieveOptions{
		TenantName:       "default",
		MaxTopK:          10,
		Candidates:       10,
		KeywordScanLimit: 100,
	}, claim)
	if err != nil {
		t.Fatalf("keywordRetrieve(候选上限 100) error = %v", err)
	}
	if !containsContent(hits, "0-dimensional biomaterials lack") {
		t.Errorf("上限足够时精确排序应召回逐词全中的分块，命中 %d 条", len(hits))
	}
}

// TestIsStatementTimeout 校验超时判定只认 PostgreSQL 的 query_canceled（SQLSTATE 57014），其余
// 错误必须照常上抛，避免把真实故障当成规模降级吞掉。
func TestIsStatementTimeout(t *testing.T) {
	if !isStatementTimeout(&pgconn.PgError{Code: "57014"}) {
		t.Error("57014（query_canceled）应判为语句超时")
	}
	if isStatementTimeout(&pgconn.PgError{Code: "42P01"}) {
		t.Error("语法/对象类错误不应判为语句超时")
	}
	if isStatementTimeout(errors.New("boom")) {
		t.Error("普通错误不应判为语句超时")
	}
}
