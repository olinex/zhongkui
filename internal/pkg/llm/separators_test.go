package llm

import (
	// 标准库
	"strings"
	"testing"
)

// separatorRank 是分隔符层级「粗 → 细」的排序基准：页边界与段落空行最粗，rune 兜底最细。
var separatorRank = map[separatorKind]int{
	sepPageBreak:   0,
	sepBlankLine:   1,
	sepHeadingLine: 2,
	sepNewline:     3,
	sepSentence:    4,
	sepClause:      5,
	sepSpace:       6,
	sepRune:        7,
}

// TestSourceProfileSeparators 校验四种来源各自声明了分隔符层级清单：内容与声明一致、层级严格
// 由粗到细、末级为 rune 兜底，未知来源回退 markdown 清单。
func TestSourceProfileSeparators(t *testing.T) {
	cases := []struct {
		source Source
		want   []separatorKind
	}{
		{
			source: SourceMarkdown,
			want: []separatorKind{
				sepBlankLine, sepHeadingLine, sepNewline, sepSentence, sepClause, sepSpace, sepRune,
			},
		},
		{
			source: SourceDOCX,
			want: []separatorKind{
				sepBlankLine, sepHeadingLine, sepNewline, sepSentence, sepClause, sepSpace, sepRune,
			},
		},
		{
			source: SourcePDF,
			want: []separatorKind{
				sepPageBreak, sepBlankLine, sepNewline, sepSentence, sepClause, sepSpace, sepRune,
			},
		},
		{
			source: SourceTxt,
			want: []separatorKind{
				sepBlankLine, sepNewline, sepSentence, sepClause, sepSpace, sepRune,
			},
		},
		{
			source: "",
			want: []separatorKind{
				sepBlankLine, sepHeadingLine, sepNewline, sepSentence, sepClause, sepSpace, sepRune,
			},
		},
		{
			source: "generated",
			want: []separatorKind{
				sepBlankLine, sepHeadingLine, sepNewline, sepSentence, sepClause, sepSpace, sepRune,
			},
		},
	}
	for _, tc := range cases {
		got := sourceProfileFor(tc.source).separators
		if len(got) != len(tc.want) {
			t.Fatalf("sourceProfileFor(%q).separators = %v, want %v", tc.source, got, tc.want)
		}
		for i := range tc.want {
			if got[i] != tc.want[i] {
				t.Fatalf("sourceProfileFor(%q).separators[%d] = %d, want %d", tc.source, i, got[i], tc.want[i])
			}
		}
		if got[len(got)-1] != sepRune {
			t.Errorf("sourceProfileFor(%q) last level = %d, want rune fallback", tc.source, got[len(got)-1])
		}
		for i := 1; i < len(got); i++ {
			if separatorRank[got[i]] <= separatorRank[got[i-1]] {
				t.Errorf("sourceProfileFor(%q) levels are not strictly coarse to fine at %d: %v", tc.source, i, got)
			}
		}
	}
}

// TestTxtSeparatorsExcludeMarkdownStructure 校验 txt 层级清单不含 markdown 结构分隔符（标题行、
// 页边界），即 #、|、> 与列表符号不被当作可降级结构。
func TestTxtSeparatorsExcludeMarkdownStructure(t *testing.T) {
	for _, kind := range plainProfile.separators {
		if kind == sepHeadingLine || kind == sepPageBreak {
			t.Fatalf("txt separators contain markdown structure level %d: %v", kind, plainProfile.separators)
		}
	}
	// markdown 与 pdf 清单必须包含各自的粗粒度结构分隔符，避免四个来源共用同一套层级
	if !levelIn(markdownProfile.separators, sepHeadingLine) {
		t.Error("markdown separators must contain the ATX heading level")
	}
	if !levelIn(pdfProfile.separators, sepPageBreak) {
		t.Error("pdf separators must contain the page boundary level")
	}
	if levelIn(pdfProfile.separators, sepHeadingLine) {
		t.Error("pdf separators must not contain the ATX heading level")
	}
}

// levelIn 报告层级是否出现在清单中。
func levelIn(levels []separatorKind, kind separatorKind) bool {
	for _, level := range levels {
		if level == kind {
			return true
		}
	}
	return false
}

// separatorSampleTexts 是校验拆分无损用的样本：覆盖空串、无分隔符串、空行、标题、表格、页边界、
// 标点与空白、首尾分隔符。
func separatorSampleTexts() []string {
	return []string{
		"",
		"abcdef",
		"第一段。第二段！\n\n第三段\n第四行\n\n\n第五段",
		"# 标题\n正文一\n## 子标题\n正文二",
		"| a | b |\n|---|---|\n| 1 | 2 |",
		"## Page 1\n正文\n## Page 2\n更多正文",
		"a   b\tc，d、e. f",
		"没有分隔符的中文长串用于验证兜底切分",
		"末尾带分隔符\n\n",
		"\n\n开头是空行",
	}
}

// TestSplitByLevelLossless 校验单个层级的拆分无损：任意文本经该层级拆分后按序拼接，逐字节还原
// 原文（含 rune 兜底级的预算硬切）。
func TestSplitByLevelLossless(t *testing.T) {
	for _, text := range separatorSampleTexts() {
		for kind := sepPageBreak; kind <= sepRune; kind++ {
			parts := splitByLevel(text, kind, 4)
			if got := strings.Join(parts, ""); got != text {
				t.Errorf("splitByLevel(%q, %d) joined = %q, want the source text", text, kind, got)
			}
		}
	}
}

// TestSplitByLevelClauseMarks 校验子句级分隔符覆盖中英文的逗号、顿号、分号与冒号：每一类标点都
// 产生独立片段，且按序拼接逐字节还原原文。
func TestSplitByLevelClauseMarks(t *testing.T) {
	text := "甲，乙、丙；丁：戊,己;庚:辛"
	parts := splitByLevel(text, sepClause, 0)
	want := []string{"甲，", "乙、", "丙；", "丁：", "戊,", "己;", "庚:", "辛"}
	if len(parts) != len(want) {
		t.Fatalf("clause split parts = %q, want %q", parts, want)
	}
	for i := range want {
		if parts[i] != want[i] {
			t.Fatalf("clause split parts[%d] = %q, want %q", i, parts[i], want[i])
		}
	}
	if got := strings.Join(parts, ""); got != text {
		t.Fatalf("clause split joined = %q, want %q", got, text)
	}
}

// TestSplitByAllLevelsLossless 校验任意文本经四种来源的全部层级逐级拆分后按序拼接，逐字节还原
// 原文。
func TestSplitByAllLevelsLossless(t *testing.T) {
	sources := []Source{SourceMarkdown, SourceDOCX, SourcePDF, SourceTxt, ""}
	for _, text := range separatorSampleTexts() {
		for _, source := range sources {
			leaves := []string{text}
			for _, kind := range sourceProfileFor(source).separators {
				var next []string
				for _, leaf := range leaves {
					next = append(next, splitByLevel(leaf, kind, 4)...)
				}
				leaves = next
			}
			if got := strings.Join(leaves, ""); got != text {
				t.Errorf("source %q split of %q joined = %q, want the source text", source, text, got)
			}
		}
	}
}
