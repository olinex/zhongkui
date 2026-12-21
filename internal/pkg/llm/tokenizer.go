package llm

import (
	// 标准库
	"unicode"
	"unicode/utf8"
)

// token 估算口径常量：CJK 字符逐字 1 token，ASCII 字符每 asciiRunesPerToken 个算 1 token，
// 其余字符每 otherRunesPerToken 个算 1 token，每个同类分段单独向上取整。
const (
	// asciiRunesPerToken 是一个 token 对应的 ASCII 字符数
	asciiRunesPerToken = 4
	// otherRunesPerToken 是一个 token 对应的其余字符（emoji、非 CJK 的非 ASCII 符号）数
	otherRunesPerToken = 2
)

// tokenClass 标识 rune 的估算类别；同一类别连续的 rune 构成一个分段，段内单独向上取整。
type tokenClass int

const (
	// classCJK CJK 字符（汉字、假名、谚文、全角标点等），逐字 1 token
	classCJK tokenClass = iota
	// classASCII ASCII 字符，每 4 字符 1 token
	classASCII
	// classOther 其余字符（emoji、其他非 ASCII 符号），每 2 字符 1 token
	classOther
)

// cjkRanges 是 CJK 文字之外需要按「一字符一 token」估算的区段（部首、CJK 标点、笔画、
// 带圈与兼容字符、竖排标点、全角形式）；字母类 CJK 文字由 unicode 脚本表判定。
var cjkRanges = [...]struct {
	lo rune // 区间下界（含）
	hi rune // 区间上界（含）
}{
	{0x2E80, 0x2EFF}, // CJK 部首补充
	{0x2F00, 0x2FDF}, // 康熙部首
	{0x3000, 0x303F}, // CJK 符号和标点
	{0x31C0, 0x31EF}, // CJK 笔画
	{0x3200, 0x33FF}, // 带圈 CJK 字母与兼容字符
	{0xFE30, 0xFE4F}, // CJK 兼容形式（竖排标点）
	{0xFF00, 0xFFEF}, // 全角形式（全角标点与全角字母数字）
}

// EstimateTokens 估算文本占用的 token 数，用于切片预算、质量指标与回归基线的长度口径。
// 估算不需要外部分词器与运行期资源文件，对同一输入恒定，且取偏高水平：
//   - CJK 字符（汉字、平假名、片假名、谚文、CJK 标点与全角形式）逐字 1 token；
//   - ASCII 字符每 4 字符 1 token（ceil(len/4)）；
//   - 其余字符（emoji、其他非 ASCII 符号）每 2 字符 1 token（ceil(len/2)）。
//
// 同一类别的连续 rune 构成一个分段，每段单独向上取整后累加，保证估算不会低于真实分词
// 粒度；空串返回 0。纯函数，不依赖全局状态。
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	var (
		total int        // 已完成分段的 token 累计
		cur   tokenClass // 当前分段的类别
		run   int        // 当前分段已累计的 rune 数
	)
	for _, r := range text {
		c := classifyRune(r)
		if run > 0 && c != cur {
			total += segmentTokens(cur, run)
			run = 0
		}
		cur = c
		run++
	}
	if run > 0 {
		total += segmentTokens(cur, run)
	}
	return total
}

// CutByTokenBudget 按 rune 累积估算，把文本切成不超预算的前缀与剩余部分：
// 从头逐个 rune 累计，直到再加入下一个 rune 就会超过 budget 为止。head 满足
// EstimateTokens(head) <= budget，tail 为剩余文本，调用方据此继续兜底切分。
//
// budget <= 0 时返回空 head 与全部文本；text 为空时两者均为空。切点落在 rune 边界，
// 绝不产生半个 UTF-8 字符；文本非空且 budget > 0 时 head 至少包含一个 rune，
// 避免调用方按预算循环切分时无法前进。
func CutByTokenBudget(text string, budget int) (head, tail string) {
	if budget <= 0 {
		return "", text
	}
	var (
		total int         // 已完成分段的 token 累计
		cur   tokenClass  // 当前分段的类别
		run   int         // 当前分段已累计的 rune 数
		cut   = len(text) // 默认不切分（全文落在预算内）
	)
	for i, r := range text {
		c := classifyRune(r)
		if run > 0 && c != cur {
			total += segmentTokens(cur, run)
			run = 0
		}
		cur = c
		// 单个 rune 的估算恒为 1 token，故 budget > 0 时至少能前进一个 rune
		if total+segmentTokens(cur, run+1) > budget {
			cut = i
			break
		}
		run++
	}
	return text[:cut], text[cut:]
}

// classifyRune 返回 rune 的估算类别：ASCII、CJK 与其余字符。
func classifyRune(r rune) tokenClass {
	switch {
	case r < utf8.RuneSelf:
		return classASCII
	case isCJKRune(r):
		return classCJK
	default:
		return classOther
	}
}

// isCJKRune 报告 rune 是否属于按「一字符一 token」估算的 CJK 区段：汉字、平假名、片假名、
// 谚文、注音等文字由 unicode 脚本表判定，CJK 标点、部首与全角形式按 cjkRanges 判定。
func isCJKRune(r rune) bool {
	if r < utf8.RuneSelf {
		return false
	}
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo) {
		return true
	}
	for _, rg := range cjkRanges {
		if r >= rg.lo && r <= rg.hi {
			return true
		}
	}
	return false
}

// segmentTokens 返回一个同类分段（run 个 rune）向上取整后的 token 数。
func segmentTokens(class tokenClass, run int) int {
	switch class {
	case classCJK:
		return run
	case classASCII:
		return (run + asciiRunesPerToken - 1) / asciiRunesPerToken
	default:
		return (run + otherRunesPerToken - 1) / otherRunesPerToken
	}
}
