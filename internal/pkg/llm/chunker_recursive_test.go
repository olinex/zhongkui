package llm

import (
	// 标准库
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	// 第三方
	"github.com/cloudwego/eino/schema"
)

// recursiveChunks 用一个递归切片器切单篇文档，返回分块结果。
func recursiveChunks(t *testing.T, c *RecursiveChunker, content string) []*schema.Document {
	t.Helper()
	got, err := c.Transform(context.Background(), []*schema.Document{{Content: content}})
	if err != nil {
		t.Fatalf("Transform() error = %v", err)
	}
	return got
}

// joinedChunks 按序拼接分块正文，用于断言正文零丢失。
func joinedChunks(chunks []*schema.Document) string {
	var sb strings.Builder
	for _, d := range chunks {
		sb.WriteString(d.Content)
	}
	return sb.String()
}

// TestRecursiveChunker_SourceDecidesStructure 测试同一段含 # 标题行、| 表格行与 > 引用行的文本
// 在 markdown 与 txt 来源下产出不同边界：markdown 冻结表格、识别标题路径且标题行留在正文，
// txt 不识别任何结构、headingPath 为空、整篇按普通文本成块。
func TestRecursiveChunker_SourceDecidesStructure(t *testing.T) {
	content := "# 标题\nalpha 段\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n> 引用行\ntail"
	md := recursiveChunks(t, NewRecursiveChunker(SourceMarkdown, 512, 0, 0), content)
	if len(md) != 3 {
		t.Fatalf("markdown chunk count = %d, want 3 (tokens = %v)", len(md), blockTokenRanges(md))
	}
	for i, d := range md {
		if path := headingPathOf(t, d); path != "标题" {
			t.Errorf("markdown chunk[%d] headingPath = %q, want %q", i, path, "标题")
		}
	}
	if !strings.HasPrefix(md[0].Content, "# 标题\nalpha 段") {
		t.Errorf("markdown chunk[0] content = %q, want the heading line kept in body", md[0].Content)
	}
	if want := "| a | b |\n|---|---|\n| 1 | 2 |\n"; md[1].Content != want {
		t.Errorf("markdown chunk[1] content = %q, want the frozen table %q", md[1].Content, want)
	}
	if !strings.Contains(md[2].Content, "> 引用行") {
		t.Errorf("markdown chunk[2] content = %q, want the quote line as plain text", md[2].Content)
	}

	txt := recursiveChunks(t, NewRecursiveChunker(SourceTxt, 512, 0, 0), content)
	if len(txt) == len(md) {
		t.Fatalf("txt chunk count = %d, want a different boundary count than markdown (%d)", len(txt), len(md))
	}
	for i, d := range txt {
		if path := headingPathOf(t, d); path != "" {
			t.Errorf("txt chunk[%d] headingPath = %q, want empty", i, path)
		}
	}
	if got := joinedChunks(txt); got != content {
		t.Errorf("txt chunks do not reproduce the source text")
	}
}

// TestRecursiveChunker_PDFWithinBudget 测试无标题 PDF 风格正文（多段落、长句）逐级降级后每块估算
// 不超预算：段落空行降级到换行、句子层级，全部块落在上限内且正文零丢失。
func TestRecursiveChunker_PDFWithinBudget(t *testing.T) {
	sentence := "本句用于验证递归降级切片在无标题结构正文上的预算治理。"
	paras := make([]string, 0, 8)
	for i := 0; i < 8; i++ {
		paras = append(paras, strings.Repeat(sentence, 6))
	}
	content := strings.Join(paras, "\n\n")
	c := NewRecursiveChunker(SourcePDF, 128, 0, 0)
	got := recursiveChunks(t, c, content)
	if len(got) < 2 {
		t.Fatalf("chunk count = %d, want multiple chunks", len(got))
	}
	for i, tokens := range blockTokenRanges(got) {
		if tokens > 128 {
			t.Errorf("chunk[%d] tokens = %d, want <= 128", i, tokens)
		}
	}
	if joined := joinedChunks(got); joined != content {
		t.Errorf("chunks do not reproduce the source text")
	}
}

// TestRecursiveChunker_RuneFallback 测试全无分隔符的长串走 rune 兜底：切点落在 rune 边界，不产生
// 非法 UTF-8，也不产生超预算的块。
func TestRecursiveChunker_RuneFallback(t *testing.T) {
	content := strings.Repeat("长", 1000)
	c := NewRecursiveChunker(SourceMarkdown, 64, 0, 0)
	got := recursiveChunks(t, c, content)
	if len(got) != 16 {
		t.Fatalf("chunk count = %d, want 16 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	for i, d := range got {
		if !utf8.ValidString(d.Content) {
			t.Fatalf("chunk[%d] is not valid UTF-8", i)
		}
		if tokens := EstimateTokens(d.Content); tokens > 64 {
			t.Errorf("chunk[%d] tokens = %d, want <= 64", i, tokens)
		}
	}
	if last := EstimateTokens(got[len(got)-1].Content); last != 40 {
		t.Errorf("last chunk tokens = %d, want 40", last)
	}
	if joined := joinedChunks(got); joined != content {
		t.Errorf("chunks do not reproduce the source text")
	}
}

// TestRecursiveChunker_PageHeadingNotBoundary 测试 PDF 页边界行不作为硬边界：`## Page N`
// 与其后的页正文累积成同一块，不再产出仅含页标题的极小碎片块，块标题路径取块内首个片段所属
// 路径。
// 语义说明：此前标题行（含页边界行）是硬边界，页标题单独成块（约 3 token），现在标题行与正文
// 同块。
func TestRecursiveChunker_PageHeadingNotBoundary(t *testing.T) {
	pageBody := strings.Repeat("本页正文用于验证页标题不与正文分离。", 7)
	content := "## Page 1\n\n" + pageBody + "\n\n## Page 2\n\n" + pageBody
	c := NewRecursiveChunker(SourcePDF, 512, 0, 256)
	got := recursiveChunks(t, c, content)
	if len(got) != 1 {
		t.Fatalf("chunk count = %d, want 1 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	if !strings.HasPrefix(got[0].Content, "## Page 1") || !strings.Contains(got[0].Content, "## Page 2") {
		t.Errorf("chunk content = %q, want both page headings kept in body", got[0].Content)
	}
	if count := strings.Count(got[0].Content, pageBody); count != 2 {
		t.Errorf("page body occurrences = %d, want 2 (each page heading stays with its page body)", count)
	}
	if path := headingPathOf(t, got[0]); path != "Page 1" {
		t.Errorf("headingPath = %q, want %q (path of the first piece)", path, "Page 1")
	}
	if tokens := EstimateTokens(got[0].Content); tokens < 256 || tokens > 512 {
		t.Errorf("chunk tokens = %d, want within 256-512", tokens)
	}

	// 多页长正文按预算累积：不出现仅含页标题的块，普通正文块落在检索区间
	longPage := strings.Repeat("本页正文用于验证页标题与正文同块且长度落在检索区间。", 12)
	multi := "## Page 1\n\n" + longPage + "\n\n## Page 2\n\n" + longPage + "\n\n## Page 3\n\n" + longPage
	got = recursiveChunks(t, c, multi)
	if len(got) < 2 {
		t.Fatalf("chunk count = %d, want multiple chunks", len(got))
	}
	for i, d := range got {
		if body := strings.TrimSpace(d.Content); body == "## Page 1" || body == "## Page 2" || body == "## Page 3" {
			t.Errorf("chunk[%d] is a page heading fragment: %q", i, d.Content)
		}
		if tokens := EstimateTokens(d.Content); tokens < 256 || tokens > 512 {
			t.Errorf("chunk[%d] tokens = %d, want within 256-512", i, tokens)
		}
	}
	if joined := joinedChunks(got); joined != multi {
		t.Errorf("chunks do not reproduce the source text")
	}
}

// TestRecursiveChunker_Lossless 测试分隔符与正文顺序零丢失：关闭 overlap 与下限后，分块正文按序
// 拼接逐字节还原原文（含标题行、表格、引用、代码块与空行）。
func TestRecursiveChunker_Lossless(t *testing.T) {
	content := strings.Join([]string{
		"# 标题",
		"第一段正文。第二句正文！",
		"",
		"| a | b |",
		"|---|---|",
		"| 1 | 2 |",
		"",
		"> 引用行",
		"普通行",
		"",
		"```go",
		"code line one",
		"code line two",
		"```",
		"",
		"收尾段落。",
	}, "\n")
	for _, source := range []Source{SourceMarkdown, SourceDOCX, SourcePDF, SourceTxt} {
		got := recursiveChunks(t, NewRecursiveChunker(source, 24, 0, 0), content)
		if len(got) < 2 {
			t.Fatalf("source %q chunk count = %d, want multiple chunks", source, len(got))
		}
		if joined := joinedChunks(got); joined != content {
			t.Errorf("source %q chunks do not reproduce the source text: %q", source, joined)
		}
	}
}

// TestRecursiveChunker_AtomicUnits 测试围栏代码块与表格为原子段落：估算远超预算也整体成一块，
// 前后不承载接缝复用。
func TestRecursiveChunker_AtomicUnits(t *testing.T) {
	content := "```go\nline1\nline2\nline3\nline4\nline5\nline6\n```\n| a | b |\n|---|---|\n| 1 | 2 |\n尾段"
	got := recursiveChunks(t, NewRecursiveChunker(SourceMarkdown, 10, 4, 0), content)
	if len(got) != 3 {
		t.Fatalf("chunk count = %d, want 3 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	if want := "```go\nline1\nline2\nline3\nline4\nline5\nline6\n```\n"; got[0].Content != want {
		t.Errorf("chunk[0] content = %q, want the whole code block %q", got[0].Content, want)
	}
	if tokens := EstimateTokens(got[0].Content); tokens <= 10 {
		t.Errorf("chunk[0] tokens = %d, want a block over the 10 token budget", tokens)
	}
	if want := "| a | b |\n|---|---|\n| 1 | 2 |\n"; got[1].Content != want {
		t.Errorf("chunk[1] content = %q, want the whole table %q", got[1].Content, want)
	}
	if got[2].Content != "尾段" {
		t.Errorf("chunk[2] content = %q, want %q (no overlap across atomic unit)", got[2].Content, "尾段")
	}
}

// TestRecursiveChunker_ChineseLongDocument 测试纯中文长文（3000 字连续句子）的分块估算全部落在
// 256–512：按句界降级拆分后按预算填满，尾块余量由尾部均衡补齐。
func TestRecursiveChunker_ChineseLongDocument(t *testing.T) {
	sentence := "这是一个用于验证切片预算治理的中文句子。"
	content := strings.Repeat(sentence, 150)
	if runes := utf8.RuneCountInString(content); runes != 3000 {
		t.Fatalf("content runes = %d, want 3000", runes)
	}
	c := NewRecursiveChunker(SourceMarkdown, 512, 64, 256)
	got := recursiveChunks(t, c, content)
	if len(got) < 2 {
		t.Fatalf("chunk count = %d, want multiple chunks", len(got))
	}
	for i, tokens := range blockTokenRanges(got) {
		if tokens < 256 || tokens > 512 {
			t.Errorf("chunk[%d] tokens = %d, want within 256-512", i, tokens)
		}
	}
}

// TestRecursiveChunker_MetaDataPreserved 测试分块 MetaData 与 structural 模式一致：保留输入
// MetaData，补充 chunkIndex 与 headingPath，ID 规则相同。
func TestRecursiveChunker_MetaDataPreserved(t *testing.T) {
	doc := &schema.Document{
		ID:       "doc-1",
		Content:  "# H\nbody",
		MetaData: map[string]any{"source": "test"},
	}
	got, err := NewRecursiveChunker(SourceMarkdown, 512, 0, 0).Transform(context.Background(), []*schema.Document{doc})
	if err != nil {
		t.Fatalf("Transform() error = %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("chunk count = %d, want 1", len(got))
	}
	if got[0].MetaData["source"] != "test" {
		t.Errorf("MetaData lost input key %q", "source")
	}
	if idx, ok := got[0].MetaData["chunkIndex"].(int); !ok || idx != 0 {
		t.Errorf("chunkIndex = %v, want 0", got[0].MetaData["chunkIndex"])
	}
	if path := headingPathOf(t, got[0]); path != "H" {
		t.Errorf("headingPath = %q, want %q", path, "H")
	}
	if got[0].ID != "doc-1#0" {
		t.Errorf("chunk ID = %q, want %q", got[0].ID, "doc-1#0")
	}
	if got[0].Content != "# H\nbody" {
		t.Errorf("chunk content = %q, want the heading line kept in body", got[0].Content)
	}
}

// TestRecursiveChunker_EmptyDocument 测试空文档与纯空白文档不产出任何块。
func TestRecursiveChunker_EmptyDocument(t *testing.T) {
	c := NewRecursiveChunker(SourceMarkdown, 512, 64, 256)
	for _, content := range []string{"", "   \n  \n"} {
		if got := recursiveChunks(t, c, content); len(got) != 0 {
			t.Errorf("Transform(%q) produced %d chunks, want 0", content, len(got))
		}
	}
}

// TestNewRecursiveChunker_Defaults 测试非法参数回退：sizeTokens<=0 回退 512，overlapTokens<0 与
// minSizeTokens<0 按 0 处理，minSizeTokens>sizeTokens 收敛为 sizeTokens，画像按来源解析。
func TestNewRecursiveChunker_Defaults(t *testing.T) {
	c := NewRecursiveChunker(SourceMarkdown, 0, -3, -1)
	if c.sizeTokens != 512 {
		t.Errorf("sizeTokens = %d, want 512 (default)", c.sizeTokens)
	}
	if c.overlapTokens != 0 {
		t.Errorf("overlapTokens = %d, want 0 (clamped)", c.overlapTokens)
	}
	if c.minSizeTokens != 0 {
		t.Errorf("minSizeTokens = %d, want 0 (clamped)", c.minSizeTokens)
	}
	if !c.profile.explainMarkdown {
		t.Error("markdown profile must explain markdown structure")
	}

	clamped := NewRecursiveChunker(SourceTxt, 100, 10, 500)
	if clamped.minSizeTokens != 100 {
		t.Errorf("minSizeTokens = %d, want 100 (converged to sizeTokens)", clamped.minSizeTokens)
	}
	if clamped.profile.explainMarkdown {
		t.Error("txt profile must not explain markdown structure")
	}
	if !NewRecursiveChunker(SourcePDF, 100, 0, 0).profile.explainMarkdown {
		t.Error("pdf profile must explain markdown structure")
	}
}
