// Package textsearch 提供关键词检索的词元化能力：把文本切成确定性的检索词元，并据此
// 构造 PostgreSQL 的 tsvector 索引文本与双层 to_tsquery 查询串。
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
//
// 查询串分两层（见 BuildQuery）：宽松层负责召回——CJK 段内二元组全 OR，短专名少命中一个字
// 也能被召回；拉丁词元按覆盖率门槛（两两 AND 的 OR 池，等价于「至少命中任意两个实词」），使
// 十几个实词的英文断言也能进入候选。严格层负责排序——段内按窗口切分、每个窗口允许漏一个
// 二元组，命中越紧致的分块越靠前。两层由同一份词元构造，只是容错度不同，因此不存在「索引用
// 一套、查询用另一套」的分叉。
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

// DefaultQueryWindow 是严格层窗口的默认二元组数：窗口内允许漏一个二元组，即「4 个里中 3 个」
// 视为该窗口匹配，用于在表达「命中得够紧致」时不因为边界差一个字就整体判负。
const DefaultQueryWindow = 4

// latinCoveragePairLimit 是拉丁宽松层做「两两 AND」枚举的词元数上限：超过该值时退回全 OR 池，
// 避免 C(n,2) 组把查询串撑到数十 KB、拖慢 to_tsquery 解析。达到该规模的提问在真实场景里几乎
// 不存在（英文断言通常十几个实词），故该上限只作为安全阀。
const latinCoveragePairLimit = 20

// segment 是一段连续同类文字产生的词元：标点与中英交界都是段边界。段边界用于查询分层——
// 段内可以相互「兜底」，段间必须同时命中。
type segment struct {
	// cjk 该段是否来自 CJK 文字（决定停用词表与二元组切分方式）
	cjk bool
	// terms 段内词元（CJK 为相邻二元组，拉丁为整段小写化），未过滤停用词
	terms []string
}

// Tokenize 把文本切成确定性的检索词元：先做归一化与繁简折叠，再把拉丁字母与数字的连续
// 片段小写化为一个词元（超长时按上限截断、命中停用词时丢弃），CJK 字符按相邻二元组
// （bigram）切分（单个 CJK 字符保留自身），其余字符作为边界丢弃。
func Tokenize(text string) []string {
	segments := tokenizeSegments(normalize(text))
	if len(segments) == 0 {
		return nil
	}
	out := make([]string, 0, len(segments))
	for _, seg := range segments {
		out = append(out, seg.filterTerms()...)
	}
	return out
}

// tokenizeSegments 把已归一化的文本切成词元段：CJK 连续片段按相邻二元组切分，拉丁字母数字
// 连续片段小写化为单个词元；其余字符既是段边界也是段的终点。
func tokenizeSegments(text string) []segment {
	var (
		out  []segment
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
		out = append(out, segment{terms: []string{term}})
	}
	flushCJK := func() {
		if len(cjk) == 0 {
			return
		}
		terms := make([]string, 0, len(cjk))
		if len(cjk) == 1 {
			terms = append(terms, string(cjk))
		} else {
			for i := 0; i+1 < len(cjk); i++ {
				terms = append(terms, string(cjk[i:i+2]))
			}
		}
		cjk = cjk[:0]
		out = append(out, segment{cjk: true, terms: terms})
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

// filterTerms 返回段内去掉停用词后的词元（CJK 段用 CJK 停用词表，拉丁段用拉丁停用词表）。
func (s segment) filterTerms() []string {
	out := make([]string, 0, len(s.terms))
	for _, term := range s.terms {
		if s.cjk {
			if _, stop := cjkStopwords[term]; stop {
				continue
			}
		} else if _, stop := latinStopwords[term]; stop {
			continue
		}
		out = append(out, term)
	}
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

// Query 是一次关键词检索的查询串集合：全部字段都由同一份词元与同一套段边界一次构造，调用方按
// 用途分别取用——Coverage 负责过滤召回，Rank 负责排序加权，Strict 负责「紧致命中」排序键，
// Relaxed 是过滤条件的纯 tsquery 形态（与 Coverage 结果集一致，供只有单个过滤条件的调用方）。
type Query struct {
	// Relaxed 宽松层过滤条件的纯 tsquery 形态：CJK 二元组全部 OR（短专名少命中一个字也能召回）、
	// 拉丁词元按覆盖率门槛（见 latinRelaxedGroup）、CJK 池与拉丁组之间 AND。它与 Coverage 的
	// 结果集完全相同，区别只在表达方式：每个拉丁词元在查询树里重复出现 n-1 次，过滤成本随词元
	// 数平方增长。
	Relaxed string
	// Strict 严格层：CJK 段按窗口切分，窗口内允许漏一个二元组、窗口间 AND；拉丁词元全部命中
	Strict string
	// Rank 排序用查询串：CJK 二元组全部 OR、拉丁词元全部 OR，两者之间 AND。命中范围与 Coverage
	// 同源，但每个词元在查询树里只出现一次，供 ts_rank_cd 计算覆盖密度——用 Relaxed 排序会让
	// 排序成本也随词元数平方增长（20 词断言量级：以 Relaxed 排序约 147ms，以本字段约 34ms）。
	Rank string
	// Coverage 宽松层过滤条件的结构化形态：调用方据此用「逐词 @@ 计数」表达与 Relaxed 相同的
	// 语义，把过滤成本从 O(n²) 组求值降到 O(n) 次单词元查找。
	Coverage CoverageFilter
}

// CoverageFilter 描述宽松层过滤条件的结构化形态：CJK 部分是一个 OR 池（命中任一二元组即可），
// 拉丁部分要求命中的词元数不少于 LatinMinHits，两部分之间 AND；某一侧为空表示该侧不设条件。
// 它与 Query.Relaxed 一一对应：CJK 池命中任一 ↔ Relaxed 的 CJK OR 组，拉丁命中数达标 ↔
// Relaxed 的拉丁覆盖率组。
type CoverageFilter struct {
	// CJK CJK 二元组的 OR 池（可直接作为 to_tsquery('simple', ?) 的参数），为空表示无 CJK 词元
	CJK string
	// Latin 拉丁词元（按出现顺序去重、已截断），为空表示无拉丁词元
	Latin []string
	// LatinMinHits 拉丁词元要求命中的个数：1 表示命中任一（单词元，或词元数超过枚举上限时退回
	// 全 OR 池的口径），2 表示至少命中两个
	LatinMinHits int
}

// BuildQuery 把查询文本构造成一组 to_tsquery('simple', ?) 查询串：
//   - 先按词元化口径分段（标点与中英交界即段边界），段内去停用词并去重，跨段按出现顺序去重
//     并截断到词元上限；
//   - 宽松层只负责过滤召回：CJK 段把全部二元组并成一个 OR 池，只要命中池中任一二元组就进入
//     候选——这解决「3 字查询要求两个二元组同时命中、正文换个词边界就整段漏召回」的问题，也
//     避免疑问尾段（如「会怎样」）把整条查询判死；拉丁词元跨段合并为一个覆盖率组（单个词元
//     原样、两个词元要求全部命中、三个及以上要求「至少命中任意两个」，见 latinRelaxedGroup），
//     使十几个实词的英文断言不至于因「单个分块要同时出现全部实词」而恒不召回。拉丁组与 CJK
//     池之间仍 AND，保证跨文字类型的词都出现在候选里。同一份过滤语义给出两种形态：Relaxed
//     是纯 tsquery 形态，Coverage 是逐词计数形态（结果集相同、成本 O(n) 而非 O(n²)）；
//   - 排序层 Rank 把两侧词元各并成一个 OR 池（每个词元只出现一次），供 ts_rank_cd 计算覆盖
//     密度：命中词元越多、越紧致，分越高；
//   - 严格层按段分别构造：CJK 段按 window 个二元组切窗（相邻窗口重叠一个词元），每个窗口生成
//     「漏一个」的全部组合（如 4 个词元生成 4 个三词元 AND 组），拉丁段要求段内词元全部命中
//     （标识符是强约束），窗口与段之间 AND。它表达的是「紧致命中」，用于排序加权，而不是过滤。
//
// window 小于 2 时取 DefaultQueryWindow。没有任何词元时返回零值与 false，调用方应跳过关键词
// 检索（to_tsquery 不接受空串）。
func BuildQuery(text string, window int) (Query, bool) {
	if window < 2 {
		window = DefaultQueryWindow
	}
	segments := tokenizeSegments(normalize(text))
	var (
		// strictGroups 严格层的 AND 组（CJK 窗口组与拉丁词元）
		strictGroups []string
		// latinTerms 拉丁词元：宽松层按覆盖率组约束（跨标点段合并，见 latinRelaxedGroup）
		latinTerms []string
		// cjkPool 全部 CJK 二元组：宽松层合并为一个 OR 池
		cjkPool []string
	)
	seen := make(map[string]struct{})
	for _, seg := range segments {
		terms := make([]string, 0, len(seg.terms))
		for _, term := range seg.filterTerms() {
			// 跨段去重与上限：超长查询按出现顺序保留前 maxQueryTerms 个词元
			if _, dup := seen[term]; dup {
				continue
			}
			if len(seen) >= maxQueryTerms {
				break
			}
			seen[term] = struct{}{}
			terms = append(terms, term)
		}
		if len(terms) == 0 {
			continue
		}
		if !seg.cjk {
			latinTerms = append(latinTerms, terms[0])
			strictGroups = append(strictGroups, terms[0])
			continue
		}
		cjkPool = append(cjkPool, terms...)
		strictGroups = append(strictGroups, strictGroupsOf(terms, window)...)
	}
	if len(latinTerms) == 0 && len(cjkPool) == 0 {
		return Query{}, false
	}
	relaxedGroups := make([]string, 0, 2)
	rankGroups := make([]string, 0, 2)
	var cjkFilter string
	if len(latinTerms) > 0 {
		relaxedGroups = append(relaxedGroups, latinRelaxedGroup(latinTerms))
		rankGroups = append(rankGroups, joinOrGroup(latinTerms))
	}
	if len(cjkPool) > 0 {
		cjkFilter = joinOrGroup(cjkPool)
		relaxedGroups = append(relaxedGroups, cjkFilter)
		rankGroups = append(rankGroups, cjkFilter)
	}
	return Query{
		Relaxed: strings.Join(relaxedGroups, " & "),
		Strict:  strings.Join(strictGroups, " & "),
		Rank:    strings.Join(rankGroups, " & "),
		Coverage: CoverageFilter{
			CJK:          cjkFilter,
			Latin:        latinTerms,
			LatinMinHits: latinMinHits(latinTerms),
		},
	}, true
}

// latinMinHits 返回拉丁词元要求的命中个数，与 latinRelaxedGroup 的过滤语义一一对应：无拉丁词元
// 时为 0（该侧不设条件）；单词元命中即召回；词元数在枚举上限内时两两组合等价于「至少命中两个」，
// 故门槛为 2；超过枚举上限时过滤退回全 OR 池（命中任一即可），门槛相应回落到 1。
func latinMinHits(terms []string) int {
	switch {
	case len(terms) == 0:
		return 0
	case len(terms) == 1:
		return 1
	case len(terms) <= latinCoveragePairLimit:
		return 2
	default:
		return 1
	}
}

// latinRelaxedGroup 返回拉丁词元在宽松层的过滤组：单个词元原样（命中即召回）、两个词元要求全部
// 命中（两词查询表达的是紧邻短语或「词 + 修饰」，放宽到 OR 只会引入大量只沾一个词的候选）、三个
// 及以上要求「至少命中任意两个」——以两两 AND 的 OR 池表达。理由：英文断言动辄十几个实词，要求
// 全部同时出现在同一个分块里几乎不可能；只要两两组合命中即召回，该路在英文语料上才有实际召回。
// 同时它比全 OR 严——只共享一个高频词的块（patients / study 之类）不会仅凭一个词进入候选。
// 词元数超过 latinCoveragePairLimit 时退回全 OR 池，避免 C(n,2) 组把查询串撑到数十 KB、拖慢
// to_tsquery 解析，剩下的区分交给 ts_rank_cd 的覆盖密度排序。
func latinRelaxedGroup(terms []string) string {
	switch {
	case len(terms) == 1:
		return terms[0]
	case len(terms) == 2:
		return terms[0] + " & " + terms[1]
	case len(terms) > latinCoveragePairLimit:
		return joinOrGroup(terms)
	}
	pairs := make([]string, 0, len(terms)*(len(terms)-1)/2)
	for i, left := range terms {
		for _, right := range terms[i+1:] {
			pairs = append(pairs, left+" & "+right)
		}
	}
	return "(" + strings.Join(pairs, " | ") + ")"
}

// strictGroupsOf 返回一段 CJK 词元在严格层的 AND 组：按 window 切窗，每窗生成「漏一个词元」的
// 全部组合，窗口间 AND；单词元段无法再分层，原样返回。窗口按 window-1 步进，保证相邻窗口重叠
// 一个词元，使命中断裂处仍能从相邻窗口得到一次机会。
func strictGroupsOf(terms []string, window int) []string {
	if len(terms) < 2 {
		return []string{terms[0]}
	}
	groups := make([]string, 0, len(terms)/(window-1)+1)
	for start := 0; start < len(terms); start += window - 1 {
		end := min(start+window, len(terms))
		groups = append(groups, skipOneGroup(terms[start:end]))
		if end == len(terms) {
			break
		}
	}
	return groups
}

// skipOneGroup 生成「窗口内漏一个词元」的 OR 组合：m 个词元生成 m 个 (m-1) 词元的 AND 组，
// 组间 OR。按「优先保留靠前词元」的顺序枚举（先漏最后一个），使查询串读起来与原文顺序一致。
// 单词元窗口没有可漏的余地，直接返回该词元。
func skipOneGroup(window []string) string {
	if len(window) == 1 {
		return window[0]
	}
	combos := make([]string, 0, len(window))
	for skip := len(window) - 1; skip >= 0; skip-- {
		kept := make([]string, 0, len(window)-1)
		for i, term := range window {
			if i == skip {
				continue
			}
			kept = append(kept, term)
		}
		combos = append(combos, strings.Join(kept, " & "))
	}
	return "(" + strings.Join(combos, " | ") + ")"
}

// joinOrGroup 把组内词元以 OR 连接；多于一个词元时加括号，因为 to_tsquery 中 & 的优先级高于
// |，不加括号会把两侧的 AND 并进 OR 组。
func joinOrGroup(terms []string) string {
	if len(terms) == 1 {
		return terms[0]
	}
	return "(" + strings.Join(terms, " | ") + ")"
}

// isCJKRune 报告 rune 是否属于 CJK 文字（汉字、假名、谚文、注音），这些字符按二元组切词。
func isCJKRune(r rune) bool {
	if r < utf8.RuneSelf {
		return false
	}
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Bopomofo)
}
