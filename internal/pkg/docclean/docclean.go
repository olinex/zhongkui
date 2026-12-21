// Package docclean 提供知识库（RAG）入库前的纯算法文本清洗：按文档来源选择清洗画像，只执行
// 该来源安全的规则。通用规则只做不改变语义的整理（换行归一、控制字符与零宽字符清除、宽空格
// 归一、行尾裁剪、空行折叠）；解释 markdown 的画像额外保护 YAML front matter、围栏代码块、
// HTML 注释、缩进代码、GFM 表格行与行内代码，保护块内零改写；PDF 画像额外删除页码与跨页重复的
// 页眉页脚，并合并页内被硬换行截断的段落。本包无状态，不依赖数据库、网络与业务模型，输出附带
// 清洗报告供调用方记录日志与回归统计。
package docclean

import (
	// 标准库
	"strings"
	"unicode/utf8"
)

// Source 是文档来源格式的取值类型，其字符串取值与 docconv.Format 落库值一致。
type Source string

// 文档来源常量。
const (
	// SourceMarkdown Markdown 文档来源（落库值 markdown）
	SourceMarkdown Source = "markdown"
	// SourceTxt 纯文本文档来源（落库值 txt）
	SourceTxt Source = "txt"
	// SourcePDF PDF 文档来源（落库值 pdf，docconv 输出为 `## Page N` 分页的 Markdown 形态）
	SourcePDF Source = "pdf"
	// SourceDocx DOCX 文档来源（落库值 docx，docconv 输出为 ATX 标题与 GFM 表格）
	SourceDocx Source = "docx"
)

// Profile 是按来源选择的清洗画像：三个开关组合出该来源安全的规则集合。
type Profile struct {
	// Source 画像对应的文档来源；直通画像为空串
	Source Source
	// ExplainMarkdown 是否解释 markdown 结构（围栏代码块、表格、front matter、HTML 注释、
	// 行内代码、缩进代码），这些块内零改写
	ExplainMarkdown bool
	// PageFurniture 是否清理 PDF 页眉页脚与页码（以 `## Page N` 为页边界）
	PageFurniture bool
	// MergeSoftLines 是否合并页内被硬换行截断的段落
	MergeSoftLines bool
}

// PassThrough 返回零改写画像：清洗原样返回输入，报告除前后 rune 数外全部为 0。
// 供调用方明确要求不做任何改写时使用（如无来源语义的未知格式）；正文为 markdown 形态的
// 调用方应改用 ProfileFor(SourceMarkdown)，其结构块受保护、结构外仍做通用整理。
func PassThrough() Profile {
	return Profile{}
}

// ProfileFor 按文档来源返回清洗画像，第二个返回值报告来源是否为已知来源：
// markdown 与 docx 解释 markdown 结构；pdf 清理页面噪声并合并软换行；txt 只做通用整理；
// 未知来源返回 PassThrough() 画像与 false。正文同样为 markdown 形态、但没有独立来源取值的
// 分区（如由代码渲染的生成文档）由调用方按 markdown 画像清洗。
func ProfileFor(source Source) (Profile, bool) {
	switch source {
	case SourceMarkdown, SourceDocx:
		return Profile{Source: source, ExplainMarkdown: true}, true
	case SourcePDF:
		return Profile{Source: source, PageFurniture: true, MergeSoftLines: true}, true
	case SourceTxt:
		return Profile{Source: source}, true
	default:
		return PassThrough(), false
	}
}

// Report 是一次清洗的结构化统计，用于索引日志与回归统计。
type Report struct {
	// RunesBefore 清洗前文本的 rune 数
	RunesBefore int
	// RunesAfter 清洗后文本的 rune 数
	RunesAfter int
	// TrimmedLineEnds 行尾空白被裁剪的行数
	TrimmedLineEnds int
	// CollapsedBlankRuns 因连续 3 行及以上空行折叠而被移除的空行数
	CollapsedBlankRuns int
	// RemovedControlChars 被删除的 C0/C1 控制字符数
	RemovedControlChars int
	// RemovedZeroWidth 被删除的零宽字符数
	RemovedZeroWidth int
	// NormalizedSpaces 被归一为普通空格的 NBSP、窄空格与全角空格数
	NormalizedSpaces int
	// RemovedRepeatedLines 被删除的跨页重复短行数
	RemovedRepeatedLines int
	// RemovedPageNumbers 被删除的纯页码行数
	RemovedPageNumbers int
	// MergedSoftLines 被合并的软换行数（即移除的换行符个数）
	MergedSoftLines int
}

// isPassThrough 报告画像是否为零改写直通画像：三个开关全关且来源不是已知文档来源。
// txt 画像同样是三开关全关，但它声明了已知来源，仍需执行通用整理，故不视为直通。
func (p Profile) isPassThrough() bool {
	if p.ExplainMarkdown || p.PageFurniture || p.MergeSoftLines {
		return false
	}
	switch p.Source {
	case SourceMarkdown, SourceTxt, SourcePDF, SourceDocx:
		return false
	}
	return true
}

// Clean 按画像 p 清洗 text 并返回清洗结果与统计报告。同一输入重复清洗幂等：对输出再次调用
// Clean 得到逐字节相同的结果，且报告中的改写计数全部为 0；直通画像原样返回输入。
func Clean(text string, p Profile) (string, Report) {
	report := Report{RunesBefore: utf8.RuneCountInString(text)}
	if p.isPassThrough() {
		report.RunesAfter = report.RunesBefore
		return text, report
	}
	lines := splitLines(normalizeNewlines(text), p.ExplainMarkdown, &report)
	assignPages(lines)
	if p.PageFurniture {
		dropPageNumbers(lines, &report)
		dropRepeatedLines(lines, &report)
	}
	if p.MergeSoftLines {
		mergeSoftLines(lines, &report)
		if p.PageFurniture {
			// 合并只替换换行，但拼接后的行可能与多页正文逐字节相同、或恰好构成页码形态；二次清理
			// 保证再次清洗不再产生删除动作（幂等）。
			dropPageNumbers(lines, &report)
			dropRepeatedLines(lines, &report)
		}
	}
	out := assemble(lines, &report)
	report.RunesAfter = utf8.RuneCountInString(out)
	return out, report
}

// line 是清洗流水线中的一行：保留原始空白与保护标记，供后续页级规则与重组使用。
type line struct {
	// text 清洗后的行文本；受保护行原样保留（含行尾空白与控制字符）
	text string
	// protected 是否为保护块内的行（只做不改写，不参与页级规则与空行折叠）
	protected bool
	// page 所属页序号（按 `## Page N` 切分，无页标题时全为 0）
	page int
	// drop 是否已判定删除（页码行、跨页重复行或被合并的软换行）
	drop bool
}

// normalizeNewlines 把 CRLF 与裸 CR 一律归一为 LF；无 CR 时原样返回。
func normalizeNewlines(text string) string {
	if !strings.ContainsRune(text, '\r') {
		return text
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

// splitLines 把文本切成行并逐行执行通用清洗：保护块内的行原样保留，其余行删除控制字符与零宽
// 字符、归一并宽空格、裁剪行尾空白；纯空白行归一为空行。
func splitLines(text string, explainMarkdown bool, report *Report) []line {
	raw := strings.Split(text, "\n")
	protected := make([]bool, len(raw))
	if explainMarkdown {
		markProtectedBlocks(raw, protected)
	}
	lines := make([]line, 0, len(raw))
	for i, s := range raw {
		if protected[i] {
			lines = append(lines, line{text: s, protected: true})
			continue
		}
		if strings.TrimSpace(s) == "" {
			lines = append(lines, line{})
			continue
		}
		cleaned := cleanInlineRunes(s, explainMarkdown, report)
		if trimmed := strings.TrimRight(cleaned, " \t"); trimmed != cleaned {
			cleaned = trimmed
			report.TrimmedLineEnds++
		}
		lines = append(lines, line{text: cleaned})
	}
	return lines
}

// cleanInlineRunes 逐字符清洗一行：删除 C0/C1 控制字符（保留 \t）与零宽字符，把 NBSP、窄空格
// 与全角空格归一为普通空格；explainMarkdown 为真时行内代码 span 内的字符原样保留。
func cleanInlineRunes(s string, explainMarkdown bool, report *Report) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if explainMarkdown && r == '`' {
			run := backtickRun(s, i)
			if end, ok := findBacktickRun(s, i+run, run); ok {
				b.WriteString(s[i:end])
				i = end
				continue
			}
			b.WriteString(s[i : i+run])
			i += run
			continue
		}
		switch {
		case r == '\t':
			b.WriteRune(r)
		case isRemovedControl(r):
			report.RemovedControlChars++
		case isZeroWidth(r):
			report.RemovedZeroWidth++
		case isWideSpace(r):
			b.WriteByte(' ')
			report.NormalizedSpaces++
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

// isRemovedControl 报告 rune 是否为需删除的控制字符：C0（\t 除外）、C1 与 DEL。
func isRemovedControl(r rune) bool {
	if r == '\t' {
		return false
	}
	return r < 0x20 || (r >= 0x7f && r <= 0x9f)
}

// isZeroWidth 报告 rune 是否为需删除的零宽字符（U+200B..U+200D、U+2060 与文中的 U+FEFF）。
func isZeroWidth(r rune) bool {
	return (r >= 0x200b && r <= 0x200d) || r == 0x2060 || r == 0xfeff
}

// isWideSpace 报告 rune 是否为需归一为普通空格的宽空格（NBSP、窄空格、全角空格）。
func isWideSpace(r rune) bool {
	return r == 0x00a0 || r == 0x202f || r == 0x3000
}

// assemble 按删除标记重组文本，并把连续 3 行及以上的非保护空行折叠为 1 个空行；已判定删除的
// 行不参与重组，也不打断空行统计（噪声行被删后其两侧空行应视为连续）。
func assemble(lines []line, report *Report) string {
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); {
		if lines[i].drop {
			i++
			continue
		}
		if !isCollapsibleBlank(lines[i]) {
			out = append(out, lines[i].text)
			i++
			continue
		}
		blanks := 0
		j := i
		for ; j < len(lines); j++ {
			if lines[j].drop {
				continue
			}
			if !isCollapsibleBlank(lines[j]) {
				break
			}
			blanks++
		}
		if blanks >= 3 {
			out = append(out, "")
			report.CollapsedBlankRuns += blanks - 1
		} else {
			for k := 0; k < blanks; k++ {
				out = append(out, "")
			}
		}
		i = j
	}
	return strings.Join(out, "\n")
}

// isCollapsibleBlank 报告一行是否属于可折叠的空行：非保护行且清洗后为空。
func isCollapsibleBlank(l line) bool {
	return !l.protected && l.text == ""
}
