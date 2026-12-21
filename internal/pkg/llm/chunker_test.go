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

// transformContent 用一个切片器切单篇文档，返回分块结果。
func transformContent(t *testing.T, c *MarkdownChunker, content string) []*schema.Document {
	t.Helper()
	got, err := c.Transform(context.Background(), []*schema.Document{{Content: content}})
	if err != nil {
		t.Fatalf("Transform() error = %v", err)
	}
	return got
}

// headingPathOf 返回分块的标题路径元数据。
func headingPathOf(t *testing.T, doc *schema.Document) string {
	t.Helper()
	path, _ := doc.MetaData["headingPath"].(string)
	return path
}

// blockTokenRanges 返回各分块的估算 token 数，便于断言长度分布。
func blockTokenRanges(got []*schema.Document) []int {
	out := make([]int, len(got))
	for i, d := range got {
		out[i] = EstimateTokens(d.Content)
	}
	return out
}

// endsAtSentence 报告文本是否以句末标点结束（允许其后跟右引号、右括号与空白）。
func endsAtSentence(text string) bool {
	runes := []rune(strings.TrimRight(text, " \t"))
	for i := len(runes) - 1; i >= 0; i-- {
		if strings.ContainsRune(closingPunctuationRunes, runes[i]) {
			continue
		}
		return isSentenceEndMark(runes[i])
	}
	return false
}

// TestMarkdownChunker_HeadingsAreBoundaries 测试标题为硬边界：正文不含标题行，
// 每个标题下的内容独立成块，headingPath 与标题层级一致。
// minSizeTokens 取 0，使本用例只验证结构语义（过短小节合并由专门用例覆盖）。
func TestMarkdownChunker_HeadingsAreBoundaries(t *testing.T) {
	content := "# Root\npara a\n## Sub\npara b\n### Leaf\npara c"
	c := NewMarkdownChunker(SourceMarkdown, 512, 0, 0)
	got := transformContent(t, c, content)
	if len(got) != 3 {
		t.Fatalf("chunk count = %d, want 3", len(got))
	}
	wantPaths := []string{"Root", "Root / Sub", "Root / Sub / Leaf"}
	wantContents := []string{"para a", "para b", "para c"}
	for i, d := range got {
		if path := headingPathOf(t, d); path != wantPaths[i] {
			t.Errorf("chunk[%d] headingPath = %q, want %q", i, path, wantPaths[i])
		}
		if d.Content != wantContents[i] {
			t.Errorf("chunk[%d] content = %q, want %q", i, d.Content, wantContents[i])
		}
		if strings.Contains(d.Content, "#") {
			t.Errorf("chunk[%d] content repeats heading text: %q", i, d.Content)
		}
	}
}

// TestMarkdownChunker_CodeBlockAtomic 测试围栏代码块为原子单元，整体超长也不硬切，
// 且原子单元前后都不承载接缝复用。
func TestMarkdownChunker_CodeBlockAtomic(t *testing.T) {
	// 上限 10 token 远小于代码块估算，但代码块必须整体成一块
	content := "## Code\n```go\nline one\nline two\nline three\n```\nAfter"
	c := NewMarkdownChunker(SourceMarkdown, 10, 4, 0)
	got := transformContent(t, c, content)
	if len(got) != 2 {
		t.Fatalf("chunk count = %d, want 2", len(got))
	}
	if got[0].Content != "```go\nline one\nline two\nline three\n```" {
		t.Errorf("chunk[0] content = %q, want the whole code block", got[0].Content)
	}
	if path := headingPathOf(t, got[0]); path != "Code" {
		t.Errorf("chunk[0] headingPath = %q, want %q", path, "Code")
	}
	if got[1].Content != "After" {
		t.Errorf("chunk[1] content = %q, want %q (no overlap across atomic unit)", got[1].Content, "After")
	}
}

// TestMarkdownChunker_UnclosedFenceExtends 测试未闭合的围栏延伸到文档末尾，
// 其内部的标题行不会成为边界。
func TestMarkdownChunker_UnclosedFenceExtends(t *testing.T) {
	content := "# Doc\n```\nline1\n# NotAHeading\nline2\n"
	c := NewMarkdownChunker(SourceMarkdown, 10, 0, 0)
	got := transformContent(t, c, content)
	if len(got) != 1 {
		t.Fatalf("chunk count = %d, want 1 (unclosed fence must not split)", len(got))
	}
	if path := headingPathOf(t, got[0]); path != "Doc" {
		t.Errorf("headingPath = %q, want %q", path, "Doc")
	}
	if !strings.Contains(got[0].Content, "# NotAHeading") {
		t.Errorf("chunk content lost the in-fence heading line: %q", got[0].Content)
	}
}

// TestMarkdownChunker_TableAtomic 测试表格块为原子单元。
func TestMarkdownChunker_TableAtomic(t *testing.T) {
	content := "## Table\n| a | b |\n|---|---|\n| 1 | 2 |\nTail"
	c := NewMarkdownChunker(SourceMarkdown, 10, 0, 0)
	got := transformContent(t, c, content)
	if len(got) != 2 {
		t.Fatalf("chunk count = %d, want 2", len(got))
	}
	if got[0].Content != "| a | b |\n|---|---|\n| 1 | 2 |" {
		t.Errorf("chunk[0] content = %q, want the whole table", got[0].Content)
	}
	if got[1].Content != "Tail" {
		t.Errorf("chunk[1] content = %q, want %q", got[1].Content, "Tail")
	}
}

// budgetParagraphs 返回若干等长（10 token）的中文段落，用于预算结算用例。
func budgetParagraphs() []string {
	return []string{
		"一二三四五六七八九十",
		"甲乙丙丁戊己庚辛壬癸",
		"子丑寅卯辰巳午未申酉",
		"东南西北中发白上下右",
		"金木水火土风雨雷电光",
		"春夏秋冬年月日时分秒刻",
	}
}

// TestMarkdownChunker_PacksToBudget 测试普通段落按 token 预算填满成块：每块尽量接近上限
// 且不超过上限。
func TestMarkdownChunker_PacksToBudget(t *testing.T) {
	paras := budgetParagraphs()
	content := strings.Join(paras, "\n\n")
	// 上限 64 token：前五段累计 54，再加第六段会达 65 而超限，故在此结算
	c := NewMarkdownChunker(SourceMarkdown, 64, 0, 0)
	got := transformContent(t, c, content)
	if len(got) != 2 {
		t.Fatalf("chunk count = %d, want 2 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	if want := strings.Join(paras[:5], "\n\n"); got[0].Content != want {
		t.Errorf("chunk[0] content = %q, want the first five paragraphs", got[0].Content)
	}
	if got[1].Content != paras[5] {
		t.Errorf("chunk[1] content = %q, want %q", got[1].Content, paras[5])
	}
	for i, tokens := range blockTokenRanges(got) {
		if tokens > 64 {
			t.Errorf("chunk[%d] tokens = %d, want <= 64", i, tokens)
		}
	}
}

// TestMarkdownChunker_OverlapAtSeam 测试接缝复用：被上限切开的接缝处，下一块按 overlapTokens
// 复用上一块尾部整句；复用片段以空行与原正文衔接。
func TestMarkdownChunker_OverlapAtSeam(t *testing.T) {
	paras := budgetParagraphs()
	content := strings.Join(paras, "\n\n")
	c := NewMarkdownChunker(SourceMarkdown, 64, 16, 0)
	got := transformContent(t, c, content)
	if len(got) != 2 {
		t.Fatalf("chunk count = %d, want 2 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	if want := strings.Join(paras[:5], "\n\n"); got[0].Content != want {
		t.Errorf("chunk[0] content = %q, want the first five paragraphs", got[0].Content)
	}
	if want := strings.Join(paras[4:], "\n\n"); got[1].Content != want {
		t.Errorf("chunk[1] content = %q, want the last paragraph reused at the seam then %q",
			got[1].Content, paras[5])
	}
}

// TestMarkdownChunker_NoOverlapAcrossHeading 测试标题硬边界处不施加重叠：上一节正文
// 短于 overlap 时，不得整块复读到下一节开头。回归用例：不得把「说明」整段贴进「内容」块。
func TestMarkdownChunker_NoOverlapAcrossHeading(t *testing.T) {
	content := strings.Join([]string{
		"# 标题",
		"## 说明",
		"这是一个无聊的故事，通过无限递归地方式，讲一个故事重复下去，用来逗弄小孩子的。",
		"## 内容",
		"从前有座山，山里有座庙。",
	}, "\n\n")
	doc := &schema.Document{Content: content}
	// overlap(100) 远大于「说明」正文长度，若不做边界限制会把整段复读到「内容」块开头
	c := NewMarkdownChunker(SourceMarkdown, 512, 100, 0)
	got, err := c.Transform(context.Background(), []*schema.Document{doc})
	if err != nil {
		t.Fatalf("Transform() error = %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("chunk count = %d, want 2", len(got))
	}
	if got[1].Content != "从前有座山，山里有座庙。" {
		t.Errorf("chunk[1] content = %q, want the 内容 body without any overlap prefix", got[1].Content)
	}
}

// TestMarkdownChunker_OverlapCappedAtHalfPrevious 测试接缝复用按「上一块估算的一半」封顶：
// overlap 配置得不小于上一块估算时，只复读末尾整句中的一部分而非整块。
func TestMarkdownChunker_OverlapCappedAtHalfPrevious(t *testing.T) {
	// 单段落由五个 2 token 的句子组成，上限 6 token：前两句与第三句刚好填满
	content := "甲。乙。丙。丁。戊。"
	c := NewMarkdownChunker(SourceMarkdown, 6, 4, 0)
	got := transformContent(t, c, content)
	if len(got) != 2 {
		t.Fatalf("chunk count = %d, want 2 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	if got[0].Content != "甲。乙。丙。" {
		t.Fatalf("chunk[0] content = %q, want the first three sentences", got[0].Content)
	}
	// 上一块 6 token，一半为 3：末尾整句只能复读一句（「丙。」），复读两句会达 4 token
	if got[1].Content != "丙。丁。戊。" {
		t.Errorf("chunk[1] content = %q, want %q", got[1].Content, "丙。丁。戊。")
	}
	if strings.HasPrefix(got[1].Content, got[0].Content) {
		t.Errorf("chunk[1] content = %q, must not repeat the whole previous chunk", got[1].Content)
	}
}

// TestMarkdownChunker_ChineseLongDocument 测试纯中文长文（3000 字连续段落）的分块估算全部落在
// 256–512：尾块余量由「从上块末尾移入整句」补齐，不会因字节口径切出约 1/4 长度的块。
func TestMarkdownChunker_ChineseLongDocument(t *testing.T) {
	sentence := "这是一个用于验证切片预算治理的中文句子。"
	content := strings.Repeat(sentence, 150)
	if runes := utf8.RuneCountInString(content); runes != 3000 {
		t.Fatalf("content runes = %d, want 3000", runes)
	}
	c := NewMarkdownChunker(SourceMarkdown, 512, 0, 256)
	got := transformContent(t, c, content)
	if len(got) < 2 {
		t.Fatalf("chunk count = %d, want multiple chunks", len(got))
	}
	for i, tokens := range blockTokenRanges(got) {
		if tokens < 256 || tokens > 512 {
			t.Errorf("chunk[%d] tokens = %d, want within 256-512", i, tokens)
		}
	}
	// 无标点分隔外的额外分隔符，且无重叠与丢失：直接拼接即还原原文
	var joined strings.Builder
	for _, d := range got {
		joined.WriteString(d.Content)
	}
	if joined.String() != content {
		t.Errorf("chunks do not reproduce the source text")
	}
}

// TestMarkdownChunker_SentenceBoundarySplit 测试含标点长段落按句界拆分：块边界落在句末标点
// 之后，句子顺序与标点完整。
func TestMarkdownChunker_SentenceBoundarySplit(t *testing.T) {
	sentences := []string{
		"第一句以句号结束。",
		"第二句用感叹号！",
		"第三句用问号？",
		"第四句用分号；",
		"第五句用省略号……",
		"Sixth sentence ends with an exclamation!",
		"Seventh sentence ends with a question?",
		"Eighth sentence ends with a semicolon;",
	}
	content := strings.Repeat(strings.Join(sentences, ""), 4)
	c := NewMarkdownChunker(SourceMarkdown, 128, 0, 64)
	got := transformContent(t, c, content)
	if len(got) < 2 {
		t.Fatalf("chunk count = %d, want multiple chunks", len(got))
	}
	for i, d := range got {
		tokens := EstimateTokens(d.Content)
		if tokens < 64 {
			t.Errorf("chunk[%d] tokens = %d, want >= 64", i, tokens)
		}
		// 末块可能因整节过短并入上一块而略超上限，其余块必须不超上限
		if i < len(got)-1 && tokens > 128 {
			t.Errorf("chunk[%d] tokens = %d, want <= 128", i, tokens)
		}
		if i < len(got)-1 && !endsAtSentence(d.Content) {
			t.Errorf("chunk[%d] does not end at a sentence boundary: %q", i, d.Content)
		}
	}
	var joined strings.Builder
	for _, d := range got {
		joined.WriteString(d.Content)
	}
	if joined.String() != content {
		t.Errorf("chunks do not preserve sentence order and punctuation")
	}
}

// TestMarkdownChunker_NoBoundaryFallback 测试无句界超长串按 token 预算兜底切分：切点落在 rune
// 边界，不产生非法 UTF-8，也不产生超预算的块；尾块不足下限时并入上一块（允许略超上限）。
func TestMarkdownChunker_NoBoundaryFallback(t *testing.T) {
	content := strings.Repeat("长", 1000)
	// 每块 64 token（即 64 个汉字），1000 = 64*15 + 40
	c := NewMarkdownChunker(SourceMarkdown, 64, 0, 32)
	got := transformContent(t, c, content)
	if len(got) != 16 {
		t.Fatalf("chunk count = %d, want 16 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	for i, d := range got {
		if !utf8.ValidString(d.Content) {
			t.Fatalf("chunk[%d] is not valid UTF-8", i)
		}
		tokens := EstimateTokens(d.Content)
		if tokens > 64 {
			t.Errorf("chunk[%d] tokens = %d, want <= 64", i, tokens)
		}
	}
	if last := EstimateTokens(got[len(got)-1].Content); last != 40 {
		t.Errorf("last chunk tokens = %d, want 40", last)
	}
	var joined strings.Builder
	for _, d := range got {
		joined.WriteString(d.Content)
	}
	if joined.String() != content {
		t.Errorf("chunks do not reproduce the source text")
	}

	// 同一文本把下限提到 64：尾块 40 token 无法通过移入整句补齐（上一块只有一个片段），
	// 并入上一块后该块允许略超上限，文档不产生碎片块也不丢正文
	strict := NewMarkdownChunker(SourceMarkdown, 64, 0, 64)
	got = transformContent(t, strict, content)
	if len(got) != 15 {
		t.Fatalf("chunk count = %d, want 15 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	// 64 汉字的上一块 + 空行（1 token）+ 40 汉字的尾块
	if last := EstimateTokens(got[len(got)-1].Content); last != 105 {
		t.Errorf("last chunk tokens = %d, want 105 (merged, slightly over budget)", last)
	}
}

// TestMarkdownChunker_ShortPrefaceMergedIntoNext 测试过短前言并入后一块：文档首个标题之前的
// YAML front matter 估算低于下限时并入紧随其后的第一块，块沿用后一块的标题路径，不单独产出
// headingPath 为空的碎片块，前言与正文顺序不变、零丢失。
// 语义说明：此前该前言独立成块（低于下限的碎片块），现由 settleBlocks 的过短前言合并规则并入
// 后一块。
func TestMarkdownChunker_ShortPrefaceMergedIntoNext(t *testing.T) {
	preface := "---\ntitle: 部署指南\nversion: 2.4.1\n---"
	sentence := "正文句子用于验证前言并入后一块且内容零丢失。"
	body := strings.Repeat(sentence, 15)
	content := preface + "\n\n# 标题\n" + body
	c := NewMarkdownChunker(SourceMarkdown, 512, 0, 256)
	got := transformContent(t, c, content)
	if len(got) != 1 {
		t.Fatalf("chunk count = %d, want 1 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	if path := headingPathOf(t, got[0]); path != "标题" {
		t.Errorf("headingPath = %q, want %q (preface must take the next chunk path)", path, "标题")
	}
	if want := preface + "\n\n" + body; got[0].Content != want {
		t.Errorf("chunk content = %q, want preface followed by the body %q", got[0].Content, want)
	}
	if tokens := EstimateTokens(got[0].Content); tokens < 256 || tokens > 512 {
		t.Errorf("chunk tokens = %d, want within 256-512", tokens)
	}

	// 前言之后的正文超过预算时按预算均分重排，两块仍落在检索区间且都沿用后一块的标题路径
	long := strings.Repeat(sentence, 30)
	got = transformContent(t, c, preface+"\n\n# 标题\n"+long)
	if len(got) != 2 {
		t.Fatalf("chunk count = %d, want 2 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	for i, d := range got {
		if path := headingPathOf(t, d); path != "标题" {
			t.Errorf("chunk[%d] headingPath = %q, want %q", i, path, "标题")
		}
		if tokens := EstimateTokens(d.Content); tokens < 256 || tokens > 512 {
			t.Errorf("chunk[%d] tokens = %d, want within 256-512", i, tokens)
		}
	}
	if !strings.HasPrefix(got[0].Content, preface) {
		t.Errorf("chunk[0] content = %q, want the preface at the head", got[0].Content)
	}
	if count := strings.Count(got[0].Content+got[1].Content, sentence); count != 30 {
		t.Errorf("body sentence occurrences = %d, want 30 (no content loss)", count)
	}
}

// TestMarkdownChunker_ShortPrefaceKeptWhenAlone 测试文档只有前言且不足下限时原样保留：没有可
// 并入的后续块，前言不被丢弃也不与其他内容混合。
func TestMarkdownChunker_ShortPrefaceKeptWhenAlone(t *testing.T) {
	content := "---\ntitle: 只有前言\n---\n\n仅一段很短的正文。"
	c := NewMarkdownChunker(SourceMarkdown, 512, 0, 256)
	got := transformContent(t, c, content)
	if len(got) != 1 {
		t.Fatalf("chunk count = %d, want 1", len(got))
	}
	if path := headingPathOf(t, got[0]); path != "" {
		t.Errorf("headingPath = %q, want empty (no heading in document)", path)
	}
	if !strings.Contains(got[0].Content, "只有前言") || !strings.Contains(got[0].Content, "仅一段很短的正文。") {
		t.Errorf("chunk content = %q, want the whole document", got[0].Content)
	}
}

// TestMarkdownChunker_ShortSectionMergedIntoPrevious 测试整节过短并入上一块：沿用上一块的
// 标题路径，正文零丢失。
func TestMarkdownChunker_ShortSectionMergedIntoPrevious(t *testing.T) {
	body := "正文内容用于验证过短小节并入上一块。"
	longBody := strings.Repeat(body, 40)
	content := "# 长节\n" + longBody + "\n\n# 短节\n仅一句。"
	c := NewMarkdownChunker(SourceMarkdown, 512, 0, 256)
	got := transformContent(t, c, content)
	if len(got) != 2 {
		t.Fatalf("chunk count = %d, want 2 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	for i, d := range got {
		if path := headingPathOf(t, d); path != "长节" {
			t.Errorf("chunk[%d] headingPath = %q, want %q (short section merged into previous)", i, path, "长节")
		}
		if tokens := EstimateTokens(d.Content); tokens < 256 {
			t.Errorf("chunk[%d] tokens = %d, want >= 256", i, tokens)
		}
	}
	if !strings.HasSuffix(got[1].Content, "仅一句。") {
		t.Errorf("chunk[1] content = %q, want suffix %q", got[1].Content, "仅一句。")
	}
	if count := strings.Count(got[0].Content+got[1].Content, body); count != 40 {
		t.Errorf("body occurrences = %d, want 40 (no content loss)", count)
	}
}

// TestMarkdownChunker_ListSplitByLine 测试列表按行边界拆分：块边界落在整行之间，正文行序与
// 内容完整，不出现半个列表项。
func TestMarkdownChunker_ListSplitByLine(t *testing.T) {
	lines := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		lines = append(lines, "- 列表行内容用于验证按行边界拆分")
	}
	content := strings.Join(lines, "\n")
	// 每行约 18 token，上限 64 token：每块容纳 3 行，切点落在行边界
	c := NewMarkdownChunker(SourceMarkdown, 64, 0, 0)
	got := transformContent(t, c, content)
	if len(got) < 2 {
		t.Fatalf("chunk count = %d, want multiple chunks", len(got))
	}
	total := make([]string, 0, len(lines))
	for i, d := range got {
		if tokens := EstimateTokens(d.Content); tokens > 64 {
			t.Errorf("chunk[%d] tokens = %d, want <= 64", i, tokens)
		}
		chunkLines := strings.Split(d.Content, "\n")
		for _, line := range chunkLines {
			if !strings.HasPrefix(line, "- ") {
				t.Errorf("chunk[%d] contains a partial list item: %q", i, line)
			}
			total = append(total, line)
		}
	}
	if got, want := strings.Join(total, "\n"), content; got != want {
		t.Errorf("chunks do not preserve list lines in order")
	}
}

// TestMarkdownChunker_TxtSourceIgnoresMarkdown 测试 txt 来源不解释 markdown 结构：#、|、> 与
// 列表标记一律按普通文本处理，headingPath 恒为空。
func TestMarkdownChunker_TxtSourceIgnoresMarkdown(t *testing.T) {
	content := "# not a heading\n| not a table |\n> not a quote\n- not a list"
	txt := NewMarkdownChunker(SourceTxt, 512, 0, 0)
	got := transformContent(t, txt, content)
	if len(got) != 1 {
		t.Fatalf("chunk count = %d, want 1 (plain text has no structural boundary)", len(got))
	}
	if path := headingPathOf(t, got[0]); path != "" {
		t.Errorf("headingPath = %q, want empty for txt source", path)
	}
	if got[0].Content != content {
		t.Errorf("chunk content = %q, want the source text unchanged", got[0].Content)
	}

	// 同一文本按 markdown 解释：标题行成为边界并只存在于 headingPath，表格与列表各自可识别
	md := NewMarkdownChunker(SourceMarkdown, 512, 0, 0)
	got = transformContent(t, md, content)
	if len(got) != 2 {
		t.Fatalf("chunk count = %d, want 2 (tokens = %v)", len(got), blockTokenRanges(got))
	}
	for i, d := range got {
		if path := headingPathOf(t, d); path != "not a heading" {
			t.Errorf("chunk[%d] headingPath = %q, want %q", i, path, "not a heading")
		}
		if strings.Contains(d.Content, "# not a heading") {
			t.Errorf("chunk[%d] content repeats heading text: %q", i, d.Content)
		}
	}
}

// TestMarkdownChunker_MetaDataPreserved 测试输入 MetaData 被保留并补充 chunkIndex。
func TestMarkdownChunker_MetaDataPreserved(t *testing.T) {
	doc := &schema.Document{
		ID:       "doc-1",
		Content:  "# H\nbody",
		MetaData: map[string]any{"source": "test"},
	}
	c := NewMarkdownChunker(SourceMarkdown, 512, 0, 0)
	got, err := c.Transform(context.Background(), []*schema.Document{doc})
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
	if got[0].ID != "doc-1#0" {
		t.Errorf("chunk ID = %q, want %q", got[0].ID, "doc-1#0")
	}
}

// TestMarkdownChunker_EmptyDocument 测试空文档/纯空白文档不产出任何块。
func TestMarkdownChunker_EmptyDocument(t *testing.T) {
	c := NewMarkdownChunker(SourceMarkdown, 512, 64, 256)
	for _, content := range []string{"", "   \n  \n"} {
		got := transformContent(t, c, content)
		if len(got) != 0 {
			t.Errorf("Transform(%q) produced %d chunks, want 0", content, len(got))
		}
	}
}

// TestNewMarkdownChunker_Defaults 测试非法参数回退：sizeTokens<=0 回退 512，overlapTokens<0 与
// minSizeTokens<0 按 0 处理，minSizeTokens>sizeTokens 收敛为 sizeTokens。
func TestNewMarkdownChunker_Defaults(t *testing.T) {
	c := NewMarkdownChunker(SourceMarkdown, 0, -3, -1)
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

	clamped := NewMarkdownChunker(SourceTxt, 100, 10, 500)
	if clamped.minSizeTokens != 100 {
		t.Errorf("minSizeTokens = %d, want 100 (converged to sizeTokens)", clamped.minSizeTokens)
	}
	if clamped.profile.explainMarkdown {
		t.Error("txt profile must not explain markdown structure")
	}
}

// TestSourceProfileFor 测试来源画像的结构解释开关：markdown / docx / pdf 解释，txt 不解释，
// 未知来源与代码生成分区回退 markdown 画像。
func TestSourceProfileFor(t *testing.T) {
	cases := []struct {
		source      Source
		wantExplain bool
	}{
		{SourceMarkdown, true},
		{SourceDOCX, true},
		{SourcePDF, true},
		{SourceTxt, false},
		{"", true},
		{"generated", true},
		{"native_api", true},
		{"schema", true},
		{"capability", true},
	}
	for _, tc := range cases {
		if got := sourceProfileFor(tc.source).explainMarkdown; got != tc.wantExplain {
			t.Errorf("sourceProfileFor(%q).explainMarkdown = %v, want %v", tc.source, got, tc.wantExplain)
		}
	}
}

// TestDescribeChunk 测试分块正文的结构单元识别：去重、按声明顺序返回，标题不参与，
// 空正文返回空切片。
func TestDescribeChunk(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    []ChunkUnitKind
	}{
		{
			name:    "空正文",
			content: "",
			want:    []ChunkUnitKind{},
		},
		{
			name:    "纯段落",
			content: "para one\n\npara two",
			want:    []ChunkUnitKind{ChunkUnitParagraph},
		},
		{
			name:    "标题不参与识别",
			content: "## Heading\n\npara",
			want:    []ChunkUnitKind{ChunkUnitParagraph},
		},
		{
			name:    "段落与代码块并按声明顺序排列",
			content: "```go\ncode\n```\n\npara",
			want:    []ChunkUnitKind{ChunkUnitParagraph, ChunkUnitCode},
		},
		{
			name:    "重复单元去重且表格为原子单元",
			content: "| a | b |\n|---|---|\n\npara one\n\npara two",
			want:    []ChunkUnitKind{ChunkUnitParagraph, ChunkUnitTable},
		},
		{
			name:    "列表与引用",
			content: "- item one\n- item two\n\n> quoted",
			want:    []ChunkUnitKind{ChunkUnitList, ChunkUnitQuote},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := DescribeChunk(tc.content)
			if len(got) != len(tc.want) {
				t.Fatalf("DescribeChunk() = %v, want %v", got, tc.want)
			}
			for i, kind := range got {
				if kind != tc.want[i] {
					t.Fatalf("DescribeChunk()[%d] = %q, want %q", i, kind, tc.want[i])
				}
			}
		})
	}
}
