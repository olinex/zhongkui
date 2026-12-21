// Package textsearch 提供关键词检索的词元化能力：把文本切成确定性的检索词元，并据此
// 构造 PostgreSQL 的 tsvector 索引文本与 to_tsquery 查询串。
//
// PostgreSQL 内置的 simple 文本检索配置只按空白与标点切分，不识别 CJK 词边界，连续的
// 中文会被当成单个超长 lexeme，导致中文关键词检索恒不命中。本包用相邻二元组（bigram）
// 切分 CJK 文本：无需词典、与 embedding 模型无关、索引侧与查询侧同源，代价是词元数约为
// 字符数的一倍。
//
// 切分前先做归一化：NFKC 把全角字母数字、圆圈数字等兼容字符折叠为基本形式；剥离零宽空格、
// 方向控制符等格式字符（Cf）；把繁体字折叠为简体标准形（OpenCC 单字表），使「網絡」与
// 「网络」、「知\u200b识库」与「知识库」产出相同词元。拉丁高频虚词按停用词丢弃，CJK 词元
// 不受影响。
package textsearch

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// maxQueryTerms 是单次查询参与构造 tsquery 的词元数上限：避免超长查询把 tsquery 撑大，
// 同时保证查询耗时可控。
const maxQueryTerms = 64

// maxLatinTermRunes 是单个拉丁词元的 rune 数上限：无空白的长串（base64、连续标识符）
// 截断后仍保持索引与查询两侧同形可比，同时避免逼近 PostgreSQL 的 lexeme 长度上限。
const maxLatinTermRunes = 96

// Tokenize 把文本切成确定性的检索词元：先做归一化与繁简折叠，再把拉丁字母与数字的连续
// 片段小写化为一个词元（超长时按上限截断、命中停用词时丢弃），CJK 字符按相邻二元组
// （bigram）切分（单个 CJK 字符保留自身），其余字符作为边界丢弃。
func Tokenize(text string) []string {
	text = normalize(text)
	var (
		out  []string
		word []rune
		cjk  []rune
	)
	flushWord := func() {
		if len(word) == 0 {
			return
		}
		if len(word) > maxLatinTermRunes {
			word = word[:maxLatinTermRunes]
		}
		term := strings.ToLower(string(word))
		word = word[:0]
		if _, stop := latinStopwords[term]; stop {
			return
		}
		out = append(out, term)
	}
	flushCJK := func() {
		appendTerm := func(term []rune) {
			if _, stop := cjkStopwords[string(term)]; stop {
				return
			}
			out = append(out, string(term))
		}
		switch len(cjk) {
		case 0:
		case 1:
			appendTerm(cjk)
		default:
			for i := 0; i+1 < len(cjk); i++ {
				appendTerm(cjk[i : i+2])
			}
		}
		cjk = cjk[:0]
	}
	for _, r := range text {
		switch {
		case isCJKRune(r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return out
}

// normalize 返回词元化的规范文本：NFKC 归一化把全角字母数字、圆圈数字等兼容字符折叠为
// 基本形式；剥离零宽空格、方向控制符等格式字符（Cf）——它们不是词边界，保留会打断 CJK
// 相邻二元组（「知\u200b识库」只能切出「知识」「库」，丢掉「识库」）；最后把繁体字折叠为
// 简体标准形，使繁体与简体写法共用同一批 bigram。文本不含任何变更时原样返回，避免多余分配。
func normalize(text string) string {
	normalized := norm.NFKC.String(text)
	table := t2sTable()
	changed := false
	for _, r := range normalized {
		if unicode.Is(unicode.Cf, r) {
			changed = true
			break
		}
		if _, ok := table[r]; ok {
			changed = true
			break
		}
	}
	if !changed {
		return normalized
	}
	var b strings.Builder
	b.Grow(len(normalized))
	for _, r := range normalized {
		if unicode.Is(unicode.Cf, r) {
			continue
		}
		if simplified, ok := table[r]; ok {
			b.WriteRune(simplified)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// IndexText 返回写入 tsvector 列的词元文本：词元以单空格连接，供
// to_tsvector('simple', ?) 使用。空文本或纯标点文本返回空串。
func IndexText(text string) string {
	return strings.Join(Tokenize(text), " ")
}

// QueryText 返回 to_tsquery('simple', ?) 使用的查询串：拉丁词元之间以 AND 连接（保持多词
// 同时出现的语义）；CJK 相邻二元组按奇偶下标交叉分成两组，组内 OR、组间 AND，要求至少命中
// 两个 bigram（见 cjkGroups）；两类之间以 AND 连接。词元去重后按出现顺序截断到上限；没有
// 任何词元时返回空串与 false，调用方应跳过关键词检索（to_tsquery 不接受空串）。
func QueryText(text string) (string, bool) {
	terms := uniqueTerms(Tokenize(text))
	if len(terms) == 0 {
		return "", false
	}
	if len(terms) > maxQueryTerms {
		terms = terms[:maxQueryTerms]
	}
	latin := make([]string, 0, len(terms))
	cjk := make([]string, 0, len(terms))
	for _, term := range terms {
		if isCJKTerm(term) {
			cjk = append(cjk, term)
			continue
		}
		latin = append(latin, term)
	}
	groups := make([]string, 0, 3)
	if len(latin) > 0 {
		groups = append(groups, strings.Join(latin, " & "))
	}
	groups = append(groups, cjkGroups(cjk)...)
	return strings.Join(groups, " & "), true
}

// cjkGroups 把 CJK 词元切成「至少命中两个词元」的 tsquery 组合：按奇偶下标交叉分成两组，
// 组内 OR、组间 AND。相邻二元组必然落在不同组，因此命中一段连续中文（两个及以上 bigram）的
// 分块一定同时满足两组，而只共享单个常见 bigram 的分块会被挡掉——这是在不引入语料统计的
// 前提下近似 BM25 的 minimum-should-match，用于压低 OR 语义带来的候选噪声。
// 只有一个词元时不做约束。
func cjkGroups(cjk []string) []string {
	switch len(cjk) {
	case 0:
		return nil
	case 1:
		return []string{cjk[0]}
	}
	even := make([]string, 0, len(cjk)/2+1)
	odd := make([]string, 0, len(cjk)/2)
	for i, term := range cjk {
		if i%2 == 0 {
			even = append(even, term)
			continue
		}
		odd = append(odd, term)
	}
	return []string{joinOrGroup(even), joinOrGroup(odd)}
}

// joinOrGroup 把组内词元以 OR 连接；多于一个词元时加括号，因为 to_tsquery 中 & 的优先级高于
// |，不加括号会把两侧的 AND 并进 OR 组。
func joinOrGroup(terms []string) string {
	if len(terms) == 1 {
		return terms[0]
	}
	return "(" + strings.Join(terms, " | ") + ")"
}

// uniqueTerms 按出现顺序去重词元。
func uniqueTerms(terms []string) []string {
	seen := make(map[string]struct{}, len(terms))
	out := make([]string, 0, len(terms))
	for _, term := range terms {
		if _, ok := seen[term]; ok {
			continue
		}
		seen[term] = struct{}{}
		out = append(out, term)
	}
	return out
}

// isCJKTerm 报告词元是否完全由 CJK 字符组成（即该词元来自 Tokenize 的 bigram 切分）。
func isCJKTerm(term string) bool {
	if term == "" {
		return false
	}
	for _, r := range term {
		if !isCJKRune(r) {
			return false
		}
	}
	return true
}

// isCJKRune 报告 rune 是否属于 CJK 文字（汉字、假名、谚文、注音），这些字符按二元组切词。
func isCJKRune(r rune) bool {
	if r < utf8.RuneSelf {
		return false
	}
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo)
}
