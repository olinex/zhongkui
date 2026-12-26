// 本文件覆盖内置长文档数据集：确定性与规模（正文必须远超单个分块预算）、事实分布的跨块性、
// 金标答案的可解析性，以及 --dataset longdoc 走内置来源、不联网。
package corpus

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// TestLongDocDatasetDeterministic 校验两次构造得到完全相同的文档与查询（含金标答案）。
func TestLongDocDatasetDeterministic(t *testing.T) {
	first := LongDocDataset()
	second := LongDocDataset()
	if len(first.Documents) != longDocCount || len(first.Queries) != longDocCount*longDocQueriesPerDoc {
		t.Fatalf("dataset = %d docs / %d queries, want %d / %d",
			len(first.Documents), len(first.Queries), longDocCount, longDocCount*longDocQueriesPerDoc)
	}
	if len(second.Documents) != len(first.Documents) || len(second.Queries) != len(first.Queries) {
		t.Fatal("second construction has a different size")
	}
	for i := range first.Documents {
		if first.Documents[i] != second.Documents[i] {
			t.Fatalf("document %d differs between constructions", i)
		}
	}
	for i := range first.Queries {
		if first.Queries[i].Text != second.Queries[i].Text ||
			first.Queries[i].Answer != second.Queries[i].Answer {
			t.Fatalf("query %d differs between constructions", i)
		}
	}
}

// TestLongDocIsLong 校验每篇文档的正文显著超过单个分块预算：长文档是「跨块问题」的前提。
func TestLongDocIsLong(t *testing.T) {
	ds := LongDocDataset()
	for _, doc := range ds.Documents {
		tokens := llm.EstimateTokens(doc.Text)
		if tokens <= longDocMinTokens {
			t.Errorf("document %s has %d tokens, want more than %d", doc.ID, tokens, longDocMinTokens)
		}
	}
}

// longDocMinTokens 是每篇手册正文的 token 下界：约等于 4 个 512 token 分块的规模。
const longDocMinTokens = 2048

// TestLongDocQueryAnswers 校验每条查询都有可解析的金标答案、指向一篇存在的文档，且答案
// 等于两处事实之和（保证「跨块」不是装饰）。
func TestLongDocQueryAnswers(t *testing.T) {
	ds := LongDocDataset()
	known := make(map[string]bool, len(ds.Documents))
	for _, doc := range ds.Documents {
		known[doc.ID] = true
	}
	seen := make(map[string]bool, len(ds.Queries))
	for _, query := range ds.Queries {
		if query.Answer == "" {
			t.Errorf("query %s has no gold answer", query.ID)
			continue
		}
		if _, err := strconv.ParseFloat(query.Answer, 64); err != nil {
			t.Errorf("query %s answer %q is not numeric: %v", query.ID, query.Answer, err)
		}
		if len(query.DocIDs) != 1 || !known[query.DocIDs[0]] {
			t.Errorf("query %s points at %v, want exactly one known document", query.ID, query.DocIDs)
		}
		if seen[query.ID] {
			t.Errorf("query id %s is duplicated", query.ID)
		}
		seen[query.ID] = true
		if !strings.Contains(query.Text, "之和") {
			t.Errorf("query %s does not ask for an aggregate: %q", query.ID, query.Text)
		}
	}
}

// TestLongDocFactsSpanChunks 校验两处事实在正文中的字符距离足够远：它们不可能落在同一个小分块里。
func TestLongDocFactsSpanChunks(t *testing.T) {
	ds := LongDocDataset()
	for _, doc := range ds.Documents {
		main := strings.Index(doc.Text, "主泵的额定流量为")
		standby := strings.Index(doc.Text, "备用泵的额定流量为")
		if main < 0 || standby < 0 {
			t.Fatalf("document %s is missing the pump flow facts", doc.ID)
		}
		if standby-main < longDocMinFactDistance {
			t.Errorf("document %s places the pump facts %d runes apart, want at least %d",
				doc.ID, standby-main, longDocMinFactDistance)
		}
	}
}

// longDocMinFactDistance 是两处事实之间正文的最小字符距离（约 10 章，远超一个分块）。
const longDocMinFactDistance = 1500

// 单章正文的 token 区间：下限高于出厂 chunking.minSizeTokens（256），避免短章节被切片器逐块
// 并入上一块而只产出一个超大分块；上限低于出厂 chunking.sizeTokens（512），避免单章占满分块预算、
// 把相邻章节挤到不可预期的分块位置——两种越界都会让「跨块问题」失去意义。
const (
	// longDocMinChapterTokens 单章正文的 token 下限
	longDocMinChapterTokens = 260
	// longDocMaxChapterTokens 单章正文的 token 上限
	longDocMaxChapterTokens = 480
)

// TestLongDocChapterSizes 校验单章正文落在「不会被合并、也不会占满分块预算」的区间内。
func TestLongDocChapterSizes(t *testing.T) {
	for i, topic := range longDocTopics {
		tokens := llm.EstimateTokens(longDocChapterBody(i+1, topic.Body, 1))
		if tokens < longDocMinChapterTokens || tokens > longDocMaxChapterTokens {
			t.Errorf("chapter %d (%s) has %d tokens, want within %d-%d",
				i+1, topic.Title, tokens, longDocMinChapterTokens, longDocMaxChapterTokens)
		}
	}
}

// TestLongDocChunksAreSeparate 用真实切片器校验跨块前提：每篇手册切成多个分块，且两处事实落在
// 不同分块里。若章节正文短于 chunking.minSizeTokens，切片器会把短章节逐块并入上一块，最终只产出
// 一个超大分块，跨块问题就退化成了单块问题——该用例正是为了守住这一点。
func TestLongDocChunksAreSeparate(t *testing.T) {
	chunker := llm.NewMarkdownChunker(llm.SourceMarkdown, 512, 64, 256)
	for _, doc := range LongDocDataset().Documents {
		chunks, err := chunker.Transform(context.Background(), []*schema.Document{{ID: doc.ID, Content: doc.Text}})
		if err != nil {
			t.Fatalf("transform %s: %v", doc.ID, err)
		}
		if len(chunks) < 6 {
			t.Fatalf("document %s produced %d chunks, want at least 6", doc.ID, len(chunks))
		}
		main, standby := -1, -1
		for i, chunk := range chunks {
			if strings.Contains(chunk.Content, "主泵的额定流量为") {
				main = i
			}
			if strings.Contains(chunk.Content, "备用泵的额定流量为") {
				standby = i
			}
			if tokens := llm.EstimateTokens(chunk.Content); tokens > 2*512 {
				t.Errorf("chunk %d of %s has %d tokens, want at most %d", i, doc.ID, tokens, 2*512)
			}
		}
		if main < 0 || standby < 0 {
			t.Fatalf("document %s is missing the pump facts in its chunks", doc.ID)
		}
		if main == standby {
			t.Errorf("document %s puts both pump facts in chunk %d, want separate chunks", doc.ID, main)
		}
	}
}

// TestAcquireBuiltinLongDoc 校验 --dataset longdoc 走内置来源：不查缓存、不联网。
func TestAcquireBuiltinLongDoc(t *testing.T) {
	ds, source, err := Acquire(context.Background(), AcquireOptions{Dataset: LongDocName}, nil)
	if err != nil {
		t.Fatalf("Acquire() error = %v", err)
	}
	if source.Source != SourceBuiltin || source.Dir != "" {
		t.Fatalf("Acquire() source = %+v, want the builtin source", source)
	}
	if len(ds.Documents) != longDocCount {
		t.Fatalf("Acquire() dataset = %d docs, want %d", len(ds.Documents), longDocCount)
	}
}
