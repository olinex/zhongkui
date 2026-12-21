// 本文件实现 markdown 结构保护：把承载语义的块标记为「只不改写」，使通用清洗规则（行尾裁剪、
// 控制字符与零宽字符清除、宽空格归一、空行折叠）绝不触碰代码、表格与注释正文。
package docclean

import (
	// 标准库
	"strings"
)

// markProtectedBlocks 标记 markdown 保护行（与 raw 等长）：YAML front matter、围栏代码块
// （未闭合延伸到文末）、HTML 注释（未闭合延伸到文末）、缩进续行与 GFM 表格行。保护只表示
// 「不改写」，不删除也不调整块内任何内容。
func markProtectedBlocks(raw []string, protected []bool) {
	protectFrontMatter(raw, protected)
	var (
		inFence   bool
		fenceMark byte
		fenceLen  int
		inComment bool
	)
	for i, s := range raw {
		switch {
		case inFence:
			protected[i] = true
			if mark, n, rest, ok := fenceInfo(s); ok && mark == fenceMark && n >= fenceLen && rest == "" {
				inFence = false
			}
			continue
		case inComment:
			protected[i] = true
			if strings.Contains(s, "-->") {
				inComment = false
			}
			continue
		}
		if protected[i] {
			continue
		}
		if mark, n, _, ok := fenceInfo(s); ok {
			protected[i] = true
			inFence, fenceMark, fenceLen = true, mark, n
			continue
		}
		if idx := strings.Index(s, "<!--"); idx >= 0 {
			protected[i] = true
			if !strings.Contains(s[idx+len("<!--"):], "-->") {
				inComment = true
			}
			continue
		}
		if isTableRow(s) || isIndentedCode(s) {
			protected[i] = true
		}
	}
}

// protectFrontMatter 标记文首 YAML front matter：首行为 `---` 时保护到下一个 `---`（含两端
// 分隔行）；找不到闭合分隔行时视为普通文本，不做保护。
func protectFrontMatter(raw []string, protected []bool) {
	if len(raw) == 0 || strings.TrimRight(raw[0], " \t") != "---" {
		return
	}
	for i := 1; i < len(raw); i++ {
		if strings.TrimRight(raw[i], " \t") != "---" {
			continue
		}
		for j := 0; j <= i; j++ {
			protected[j] = true
		}
		return
	}
}

// fenceInfo 解析围栏行：跳过行首空白后以至少 3 个 ` 或 ~ 开头即为围栏行，返回围栏字符、连续
// 长度与去掉行尾空白后的剩余部分（代码块语言串或空串）。
func fenceInfo(s string) (mark byte, length int, rest string, ok bool) {
	t := strings.TrimLeft(s, " \t")
	if len(t) < 3 {
		return 0, 0, "", false
	}
	c := t[0]
	if c != '`' && c != '~' {
		return 0, 0, "", false
	}
	n := 0
	for n < len(t) && t[n] == c {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	return c, n, strings.TrimRight(t[n:], " \t"), true
}

// isTableRow 报告一行是否为 GFM 表格行（跳过行首空白后以 | 开头）。
func isTableRow(s string) bool {
	return strings.HasPrefix(strings.TrimLeft(s, " \t"), "|")
}

// isIndentedCode 报告一行是否为 4 空格或 Tab 缩进的续行（视为缩进代码）；纯空白行不算，
// 由通用空行规则归一。
func isIndentedCode(s string) bool {
	if strings.TrimSpace(s) == "" {
		return false
	}
	return strings.HasPrefix(s, "\t") || strings.HasPrefix(s, "    ")
}

// backtickRun 返回 s 从下标 i 起连续反引号的个数（i 处必须是反引号）。
func backtickRun(s string, i int) int {
	n := 0
	for i+n < len(s) && s[i+n] == '`' {
		n++
	}
	return n
}

// findBacktickRun 从下标 from 开始查找长度不小于 want 的连续反引号串，返回其结束下标（即闭合
// 围栏之后的第一个字节下标）；找不到时返回 false，调用方按普通字符处理。
func findBacktickRun(s string, from, want int) (int, bool) {
	for i := from; i < len(s); i++ {
		if s[i] != '`' {
			continue
		}
		n := backtickRun(s, i)
		if n >= want {
			return i + n, true
		}
		i += n - 1
	}
	return 0, false
}
