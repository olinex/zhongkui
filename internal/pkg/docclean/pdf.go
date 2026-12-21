// 本文件实现 PDF 画像的页面级规则：以 `## Page N` 切页，删除纯页码行与跨页重复的页眉页脚，
// 并把同一页内被硬换行截断的段落合并回整句。
package docclean

import (
	// 标准库
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// 跨页重复短行的判定阈值：短行上限（rune）与最少页数。
const (
	// repeatedLineMaxRunes 参与跨页重复判定的行长度上限（rune）
	repeatedLineMaxRunes = 64
	// repeatedLineMinPages 判定为页眉页脚所需的最少页数
	repeatedLineMinPages = 3
)

// 页面级规则使用的预编译正则，均以 ^...$ 全匹配，不含可回溯的嵌套量词。
var (
	// pageHeadingRe 匹配页标题行 `## Page N`
	pageHeadingRe = regexp.MustCompile(`^## Page \d+$`)
	// pageNumberRe 匹配纯页码行：数字、短横线包裹数字、`第 N 页`、`Page N of M`、`N / M`
	pageNumberRe = regexp.MustCompile(`^(\d{1,4}|[-–—]\s*\d{1,4}\s*[-–—]|第\s*\d+\s*页(\s*[/共].*)?|[Pp]age\s+\d+(\s+of\s+\d+)?|\d+\s*/\s*\d+)$`)
	// listItemRe 匹配列表项起始（-、*、+ 或有序编号）
	listItemRe = regexp.MustCompile(`^(?:[-*+]|\d{1,3}[.)])\s+\S`)
)

// assignPages 按页标题行给每行标注页序号；无页标题时全篇视为第 0 页。
func assignPages(lines []line) {
	page := 0
	for i := range lines {
		if isPageHeading(lines[i].text) {
			page++
		}
		lines[i].page = page
	}
}

// isPageHeading 报告一行是否为 docconv 输出的页标题 `## Page N`。
func isPageHeading(s string) bool {
	return pageHeadingRe.MatchString(s)
}

// isPageNumberLine 报告一行是否为纯页码行。
func isPageNumberLine(s string) bool {
	return pageNumberRe.MatchString(s)
}

// dropPageNumbers 删除纯页码行；保护行不参与删除，避免误伤代码块内的数字行。
func dropPageNumbers(lines []line, report *Report) {
	for i := range lines {
		l := &lines[i]
		if l.drop || l.protected || l.text == "" {
			continue
		}
		if isPageNumberLine(l.text) {
			l.drop = true
			report.RemovedPageNumbers++
		}
	}
}

// dropRepeatedLines 删除跨页重复的短行：以去首尾空白后的整行为键，出现在至少 3 个不同页、
// rune 长度不超过 64 且不以结构标记起始的行视为页眉页脚或水印，删除其全部出现。
func dropRepeatedLines(lines []line, report *Report) {
	pages := make(map[string]map[int]struct{}, len(lines))
	for i := range lines {
		l := &lines[i]
		if l.drop || l.protected || l.text == "" {
			continue
		}
		if utf8.RuneCountInString(l.text) > repeatedLineMaxRunes || isStructuralLine(l.text) {
			continue
		}
		set, ok := pages[l.text]
		if !ok {
			set = make(map[int]struct{}, repeatedLineMinPages)
			pages[l.text] = set
		}
		set[l.page] = struct{}{}
	}
	for i := range lines {
		l := &lines[i]
		if l.drop || l.protected {
			continue
		}
		set, ok := pages[l.text]
		if !ok || len(set) < repeatedLineMinPages {
			continue
		}
		l.drop = true
		report.RemovedRepeatedLines++
	}
}

// mergeSoftLines 合并同一页内被硬换行截断的段落：上一行不以句末标点结尾、且上一行与当前行
// 都不是结构起始行时，把当前行并入上一行。首尾字符同为 CJK 时不加分隔符，否则补一个空格；
// 合并只替换换行，绝不删除正文字符。空行与保护行构成硬边界。
func mergeSoftLines(lines []line, report *Report) {
	prev := -1
	for i := range lines {
		cur := &lines[i]
		if cur.drop {
			continue
		}
		if cur.text == "" || cur.protected {
			prev = -1
			continue
		}
		if prev < 0 {
			prev = i
			continue
		}
		p := &lines[prev]
		if p.page != cur.page || isStructuralLine(p.text) || isStructuralLine(cur.text) || endsWithSentence(p.text) {
			prev = i
			continue
		}
		sep := " "
		if isCJKOrFullWidth(lastRune(p.text)) && isCJKOrFullWidth(firstRune(cur.text)) {
			sep = ""
		}
		p.text += sep + cur.text
		cur.drop = true
		report.MergedSoftLines++
	}
}

// isStructuralLine 报告一行是否以结构标记起始：页标题、列表项、表格行、引用行、围栏行与
// 缩进续行均属结构行，既不做软换行合并，也不参与跨页重复行删除。
func isStructuralLine(s string) bool {
	t := strings.TrimLeft(s, " \t")
	if t == "" {
		return true
	}
	if isPageHeading(t) || isTableRow(t) || strings.HasPrefix(t, ">") {
		return true
	}
	if _, _, _, ok := fenceInfo(t); ok {
		return true
	}
	if strings.HasPrefix(s, "\t") || strings.HasPrefix(s, "    ") {
		return true
	}
	return listItemRe.MatchString(t)
}

// endsWithSentence 报告一行是否以句末标点结尾；由于行已裁掉行尾空白，行末的英文句点视为其后
// 接空白（换行），同样计入句末。
func endsWithSentence(s string) bool {
	switch lastRune(s) {
	case '。', '！', '？', '；', '：', '!', '?', ';', ':', '…', '.':
		return true
	}
	return false
}

// isCJKOrFullWidth 报告 rune 是否属于 CJK 文字或全角标点：汉字、假名、谚文及其标点。
func isCJKOrFullWidth(r rune) bool {
	switch {
	case unicode.Is(unicode.Han, r):
		return true
	case r >= 0x3000 && r <= 0x303f: // CJK 符号与标点
		return true
	case r >= 0x3040 && r <= 0x30ff: // 平假名与片假名
		return true
	case r >= 0x31f0 && r <= 0x31ff: // 片假名语音扩展
		return true
	case r >= 0x1100 && r <= 0x11ff: // 谚文字母
		return true
	case r >= 0x3130 && r <= 0x318f: // 谚文兼容字母
		return true
	case r >= 0xac00 && r <= 0xd7af: // 谚文音节
		return true
	case r >= 0xff00 && r <= 0xffef: // 全角字符与标点
		return true
	}
	return false
}

// firstRune 返回字符串首个 rune；空串返回 0。
func firstRune(s string) rune {
	if s == "" {
		return 0
	}
	r, _ := utf8.DecodeRuneInString(s)
	return r
}

// lastRune 返回字符串末个 rune；空串返回 0。
func lastRune(s string) rune {
	if s == "" {
		return 0
	}
	r, _ := utf8.DecodeLastRuneInString(s)
	return r
}
