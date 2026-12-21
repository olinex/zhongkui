package llm

import (
	// 标准库
	"strings"
	"unicode"
	"unicode/utf8"
)

// Source 是切片来源枚举，取值即落库的文档格式（`knowledge_documents.format`）：来源决定切片
// 器是否解释 markdown 结构，以及 recursive 模式使用的多级分隔符层级清单（本文件单点声明）。
type Source string

// 切片来源枚举取值。
const (
	// SourceMarkdown markdown 原文
	SourceMarkdown Source = "markdown"
	// SourceTxt 纯文本（控制字符与零宽字符已由清洗阶段处理）
	SourceTxt Source = "txt"
	// SourcePDF PDF 经 docconv 转换后的文本（markdown 形态）
	SourcePDF Source = "pdf"
	// SourceDOCX DOCX 经 docconv 转换后的文本（markdown 形态）
	SourceDOCX Source = "docx"
)

// 分隔符层级的字面量声明：recursive 模式的拆分只从这些声明取字面量，不在切片逻辑内就地硬编码。
const (
	// newlineMark 是换行分隔符
	newlineMark = "\n"
	// clauseMarks 是子句级分隔符：全角逗号、顿号、分号、冒号与半角逗号、分号、冒号。
	// 分号虽已在句末标点集合中先行切开，仍在此声明，使本层级单独使用时也能覆盖中英文子句边界。
	clauseMarks = "，、；：,;:"
	// spaceMarks 是空白分隔符（空格与制表符）
	spaceMarks = " \t"
	// pageBoundaryPrefix 是 PDF 页边界行前缀（docconv 把每页起始写作 `## Page N`）
	pageBoundaryPrefix = "## Page "
)

// separatorKind 标识多级分隔符层级中的一级拆分语义：层级按「粗 → 细」排列，末级为 rune 兜底。
type separatorKind int

const (
	// sepPageBreak PDF 页边界行（`## Page N`），按行首边界拆分
	sepPageBreak separatorKind = iota
	// sepBlankLine 段落空行（连续空行），分隔符留在前一片尾部
	sepBlankLine
	// sepHeadingLine ATX 标题行，按行首边界拆分（标题行归入后一片）
	sepHeadingLine
	// sepNewline 单个换行，留在前一片尾部
	sepNewline
	// sepSentence 句末标点，复用 splitSentences 的切句规则
	sepSentence
	// sepClause 逗号与顿号，留在前一片尾部
	sepClause
	// sepSpace 空格与制表符，留在前一片尾部
	sepSpace
	// sepRune rune 兜底：所有层级都没有可用分隔符时按 token 预算在 rune 边界硬切
	sepRune
)

// markdownSeparators 是 markdown 原文的分隔符层级：段落空行 → ATX 标题行 → 换行 → 句末标点 →
// 子句标点（逗号、顿号、分号、冒号）→ 空格 → rune 兜底。
var markdownSeparators = []separatorKind{
	sepBlankLine, sepHeadingLine, sepNewline, sepSentence, sepClause, sepSpace, sepRune,
}

// docxSeparators 是 docx（docconv 转换为 markdown 形态）的分隔符层级：与 markdown 同构，但独立
// 声明，使每个来源的层级清单可各自演进而不互相影响。
var docxSeparators = []separatorKind{
	sepBlankLine, sepHeadingLine, sepNewline, sepSentence, sepClause, sepSpace, sepRune,
}

// pdfSeparators 是 PDF 的分隔符层级：`## Page N` 页边界 → 段落空行 → 换行 → 句末标点 → 逗号
// 顿号 → 空格 → rune 兜底；PDF 由 docconv 按页输出，页边界比段落空行更粗。
var pdfSeparators = []separatorKind{
	sepPageBreak, sepBlankLine, sepNewline, sepSentence, sepClause, sepSpace, sepRune,
}

// txtSeparators 是纯文本的分隔符层级：段落空行 → 换行 → 句末标点 → 子句标点（逗号、顿号、
// 分号、冒号）→ 空格 → rune 兜底；txt 不解释 markdown 结构，故不把 `#`、`|`、`>` 与列表符号
// 当作可降级的结构分隔符。
var txtSeparators = []separatorKind{
	sepBlankLine, sepNewline, sepSentence, sepClause, sepSpace, sepRune,
}

// sourceProfile 是切片来源画像：声明该来源下哪些结构可被识别，以及 recursive 模式使用的分隔符
// 层级清单，避免异构来源共用同一套规则。
type sourceProfile struct {
	// explainMarkdown 是否解释 markdown 结构（标题、围栏代码块、表格、列表、引用）
	explainMarkdown bool
	// separators recursive 模式的分隔符层级（粗 → 细，末级为 rune 兜底）
	separators []separatorKind
}

// markdownProfile 是解释 markdown 结构的画像，markdown 原文与未知来源共用。
var markdownProfile = sourceProfile{explainMarkdown: true, separators: markdownSeparators}

// docxProfile 是 docx 来源画像，层级清单独立声明。
var docxProfile = sourceProfile{explainMarkdown: true, separators: docxSeparators}

// pdfProfile 是 PDF 来源画像：解释 markdown 结构（docconv 输出为 markdown 形态），层级以页边界
// 起头。
var pdfProfile = sourceProfile{explainMarkdown: true, separators: pdfSeparators}

// plainProfile 是不解释 markdown 结构的画像：txt 正文里的 #、|、>、- 与数字列表都是普通文本。
var plainProfile = sourceProfile{explainMarkdown: false, separators: txtSeparators}

// sourceProfileFor 返回来源对应的画像：markdown / docx / pdf 解释 markdown 结构（pdf 与 docx
// 经 docconv 转换后同为 markdown 形态），txt 不解释；未知来源（空串、generated / native_api /
// schema / capability 等代码生成分区）回退 markdown 画像。
func sourceProfileFor(source Source) sourceProfile {
	switch source {
	case SourceTxt:
		return plainProfile
	case SourcePDF:
		return pdfProfile
	case SourceDOCX:
		return docxProfile
	case SourceMarkdown:
		return markdownProfile
	default:
		return markdownProfile
	}
}

// splitByLevel 按指定层级把文本拆为无损片段序列：分隔符保留在前一片尾部（标题行与页边界两级按
// 行首拆分，标记行归入后一片），片段按序直接拼接即逐字节还原原文。该层级在文本中没有可用分隔符
// 时返回只含原文的单片段。budget 只对 rune 兜底级生效：该级已无分隔符可用，按 token 预算在 rune
// 边界硬切。
func splitByLevel(text string, kind separatorKind, budget int) []string {
	switch kind {
	case sepPageBreak:
		return splitBeforeLines(text, isPageBoundaryLine)
	case sepBlankLine:
		return splitAfterBlankRuns(text)
	case sepHeadingLine:
		return splitBeforeLines(text, isHeadingLine)
	case sepNewline:
		return splitAfterRunes(text, newlineMark)
	case sepSentence:
		return splitSentences(text)
	case sepClause:
		return splitAfterRunes(text, clauseMarks)
	case sepSpace:
		return splitAfterRunes(text, spaceMarks)
	case sepRune:
		return splitByTokenBudget(text, budget)
	default:
		return []string{text}
	}
}

// splitAfterRunes 在命中 marks 中任一 rune 之后切开：分隔符连同紧随其后的同类分隔符保留在前一片
// 尾部，片段按序拼接即逐字节还原原文。
func splitAfterRunes(text, marks string) []string {
	var (
		out   []string
		start int
	)
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if !strings.ContainsRune(marks, r) {
			i += size
			continue
		}
		j := i + size
		for j < len(text) {
			next, nextSize := utf8.DecodeRuneInString(text[j:])
			if !strings.ContainsRune(marks, next) {
				break
			}
			j += nextSize
		}
		out = append(out, text[start:j])
		start, i = j, j
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// splitAfterBlankRuns 在连续空行（只含空白字符的行）之后切开：空行连同其换行保留在前一片尾部，
// 片段按序拼接即逐字节还原原文。
func splitAfterBlankRuns(text string) []string {
	var (
		out   []string
		start int
	)
	for i := 0; i < len(text); {
		end, next := textLineAt(text, i)
		if !isBlankLine(text[i:end]) {
			i = next
			continue
		}
		// 连续空行合并为一个分隔符，边界落在空行运行结束处
		j := next
		for j < len(text) {
			lineEnd, lineNext := textLineAt(text, j)
			if !isBlankLine(text[j:lineEnd]) {
				break
			}
			j = lineNext
		}
		out = append(out, text[start:j])
		start, i = j, j
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// splitBeforeLines 在满足 pred 的行之前切开（标记行归入后一片），片段按序拼接即逐字节还原原文；
// 首行即命中时不产生空的前片段。
func splitBeforeLines(text string, pred func(string) bool) []string {
	var (
		out   []string
		start int
	)
	for i := 0; i < len(text); {
		end, next := textLineAt(text, i)
		if i > start && pred(text[i:end]) {
			out = append(out, text[start:i])
			start = i
		}
		i = next
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// textLineAt 返回从 start 开始的一行内容的结束偏移与下一行的起始偏移（不含换行符）。
func textLineAt(text string, start int) (end, next int) {
	if idx := strings.Index(text[start:], newlineMark); idx >= 0 {
		return start + idx, start + idx + len(newlineMark)
	}
	return len(text), len(text)
}

// isBlankLine 报告一行是否为空白行（只含空白字符）。
func isBlankLine(line string) bool {
	return strings.TrimSpace(line) == ""
}

// isHeadingLine 报告行是否为 ATX 标题行（# 至 ###### 后跟空格）。
func isHeadingLine(line string) bool {
	_, _, ok := parseATXHeading(line)
	return ok
}

// isPageBoundaryLine 报告行是否为 PDF 页边界行（docconv 写作 `## Page N`）：行首为页边界前缀，
// 其后为页码且整行没有其余字符。
func isPageBoundaryLine(line string) bool {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, pageBoundaryPrefix) {
		return false
	}
	page := t[len(pageBoundaryPrefix):]
	return page != "" && strings.IndexFunc(page, func(r rune) bool { return !unicode.IsDigit(r) }) < 0
}
