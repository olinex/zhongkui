package textsearch

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// TestTokenize 覆盖词元化规则：CJK 相邻二元组、单字保留、拉丁小写化、标点作边界。
func TestTokenize(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{name: "连续中文按二元组切分", text: "知识库检索", want: []string{"知识", "识库", "库检", "检索"}},
		{name: "单个中文字符保留自身", text: "库", want: []string{"库"}},
		{name: "标点打断中文二元组", text: "知识，库", want: []string{"知识", "库"}},
		{name: "拉丁词整体小写化", text: "CVE-2024 Fail2Ban", want: []string{"cve", "2024", "fail2ban"}},
		{name: "中英混排以非字母数字为边界", text: "读取 PCAP 文件", want: []string{"读取", "pcap", "文件"}},
		{name: "全角字母数字折叠为半角", text: "ＡＢＣ１２３", want: []string{"abc123"}},
		{name: "兼容字符折叠为基本形式", text: "第①章", want: []string{"第", "1", "章"}},
		{name: "零宽空格不打断 CJK 二元组", text: "知\u200b识库", want: []string{"知识", "识库"}},
		{name: "繁体折叠为简体标准形", text: "網絡流量", want: []string{"网络", "络流", "流量"}},
		{name: "拉丁停用词丢弃", text: "the quick brown fox", want: []string{"quick", "brown", "fox"}},
		{name: "中文虚词二元组丢弃", text: "如何配置交换机", want: []string{"何配", "配置", "置交", "交换", "换机"}},
		{name: "纯标点无词元", text: " ，。！？\n\t", want: nil},
		{name: "空文本无词元", text: "", want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Tokenize(tt.text); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Tokenize(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}

// TestIndexText 校验索引文本以单空格连接词元，且可被空格切回同一词元集合。
func TestIndexText(t *testing.T) {
	text := "知识库检索\n\n支持 PCAP 文件"
	got := IndexText(text)
	if want := strings.Join(Tokenize(text), " "); got != want {
		t.Fatalf("IndexText(%q) = %q, want %q", text, got, want)
	}
	if fields := strings.Fields(got); !reflect.DeepEqual(fields, Tokenize(text)) {
		t.Fatalf("Fields(IndexText(%q)) = %v, want %v", text, fields, Tokenize(text))
	}
	if got := IndexText(" ，。\n"); got != "" {
		t.Fatalf("IndexText(纯标点) = %q, want empty", got)
	}
}

// TestBuildQuery 校验双层查询串的形状：宽松层 CJK 段内二元组全 OR、拉丁词元按覆盖率门槛（两个
// 全部命中、三个及以上至少命中任意两个）、CJK 池与拉丁组之间 AND（短专名命中一个二元组即可
// 召回）；严格层按窗口生成「漏一个」组合（表达紧致命中）；两类查询串都不含非法字符。
func TestBuildQuery(t *testing.T) {
	tests := []struct {
		name        string
		text        string
		window      int
		wantRelaxed string
		wantStrict  string
		wantOk      bool
	}{
		{
			name:        "四个二元组",
			text:        "知识库检索",
			wantRelaxed: "(知识 | 识库 | 库检 | 检索)",
			wantStrict:  "(知识 & 识库 & 库检 | 知识 & 识库 & 检索 | 知识 & 库检 & 检索 | 识库 & 库检 & 检索)",
			wantOk:      true,
		},
		{
			name:        "三字查询只有一个窗口",
			text:        "镜像口",
			wantRelaxed: "(镜像 | 像口)",
			wantStrict:  "(镜像 | 像口)",
			wantOk:      true,
		},
		{
			name:        "单个中文",
			text:        "库",
			wantRelaxed: "库",
			wantStrict:  "库",
			wantOk:      true,
		},
		{
			name:        "纯英文多词按 AND",
			text:        "fail2ban config",
			wantRelaxed: "fail2ban & config",
			wantStrict:  "fail2ban & config",
			wantOk:      true,
		},
		{
			name:        "三个英文词元要求至少命中两个",
			text:        "fail2ban nginx config",
			wantRelaxed: "(fail2ban & nginx | fail2ban & config | nginx & config)",
			wantStrict:  "fail2ban & nginx & config",
			wantOk:      true,
		},
		{
			name:        "中英混排",
			text:        "PCAP 知识库",
			wantRelaxed: "pcap & (知识 | 识库)",
			wantStrict:  "pcap & (知识 | 识库)",
			wantOk:      true,
		},
		{
			name:        "全角查询与半角同形",
			text:        "ＰＣＡＰ",
			wantRelaxed: "pcap",
			wantStrict:  "pcap",
			wantOk:      true,
		},
		{
			name:        "标点分段后 CJK 合并为一个 OR 池",
			text:        "知识，库",
			wantRelaxed: "(知识 | 库)",
			wantStrict:  "知识 & 库",
			wantOk:      true,
		},
		{
			name:        "重复词元去重后成一段",
			text:        "知识库知识库",
			wantRelaxed: "(知识 | 识库 | 库知)",
			wantStrict:  "(知识 & 识库 | 知识 & 库知 | 识库 & 库知)",
			wantOk:      true,
		},
		{
			name:        "两个二元组按窗口 2 逐对覆盖",
			text:        "知识库",
			window:      2,
			wantRelaxed: "(知识 | 识库)",
			wantStrict:  "(知识 | 识库)",
			wantOk:      true,
		},
		{name: "纯停用词查询无词元", text: "the and of", wantOk: false},
		{name: "纯中文虚词查询无词元", text: "如何", wantOk: false},
		{name: "纯标点", text: " ，。", wantOk: false},
		{name: "空查询", text: "", wantOk: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := BuildQuery(tt.text, tt.window)
			if ok != tt.wantOk {
				t.Fatalf("BuildQuery(%q) ok = %v, want %v", tt.text, ok, tt.wantOk)
			}
			if got.Relaxed != tt.wantRelaxed {
				t.Errorf("BuildQuery(%q).Relaxed = %q, want %q", tt.text, got.Relaxed, tt.wantRelaxed)
			}
			if got.Strict != tt.wantStrict {
				t.Errorf("BuildQuery(%q).Strict = %q, want %q", tt.text, got.Strict, tt.wantStrict)
			}
		})
	}
}

// TestBuildQueryShortQueryRecall 校验短专名的召回口径：三字查询在宽松层只需命中任意一个二元组，
// 因此正文换了词边界（镜像口 / 镜像端口）也能得到候选；严格层对两个二元组不做额外收紧。
func TestBuildQueryShortQueryRecall(t *testing.T) {
	query, ok := BuildQuery("镜像口", 0)
	if !ok {
		t.Fatal("BuildQuery(镜像口) ok = false, want true")
	}
	for _, layer := range []string{query.Relaxed, query.Strict} {
		if !strings.Contains(layer, "镜像") || !strings.Contains(layer, "像口") {
			t.Errorf("层 %q 应同时包含两个二元组", layer)
		}
		if strings.Contains(layer, "&") {
			t.Errorf("层 %q 不应要求两个二元组同时命中（正文可能是镜像端口）", layer)
		}
	}
}

// TestBuildQueryLatinCoverage 校验英文断言的召回口径：十几个实词的 claim 在宽松层只要求按覆盖率
// 门槛（至少命中任意两个实词），不再要求全部实词同时出现在同一个分块里；标点把英文断成多段时
// 也不算段间 AND（同一个断言被逗号、括号切开是常态，逐段 AND 会退回近零召回）；严格层仍是全部命中。
func TestBuildQueryLatinCoverage(t *testing.T) {
	query, ok := BuildQuery("32% of liver transplantation programs required patients to discontinue methadone treatment in 2001.", 0)
	if !ok {
		t.Fatal("BuildQuery(英文断言) ok = false, want true")
	}
	terms := []string{"32", "liver", "transplantation", "programs", "required", "patients", "discontinue", "methadone", "treatment", "2001"}
	if got, want := strings.Count(query.Relaxed, " & "), len(terms)*(len(terms)-1)/2; got != want {
		t.Fatalf("宽松层 AND 组数 = %d, want %d（两两组合，查询串 %q）", got, want, query.Relaxed)
	}
	for _, pair := range []string{"32 & liver", "methadone & 2001"} {
		if !strings.Contains(query.Relaxed, pair) {
			t.Errorf("宽松层缺少两两组合 %q（查询串 %q）", pair, query.Relaxed)
		}
	}
	// 严格层仍是全部词元 AND：排序加权用它表达「紧致命中」，不能跟着放宽
	if got, want := query.Strict, strings.Join(terms, " & "); got != want {
		t.Errorf("严格层 = %q, want %q", got, want)
	}
}

// TestLatinRelaxedGroup 校验拉丁宽松层的两两组合口径：单词元原样、双词元全部命中、三个及以上枚举
// 两两组合（组数 C(n,2)），词元数超过 latinCoveragePairLimit 时退回全 OR 池。
func TestLatinRelaxedGroup(t *testing.T) {
	exact := []struct {
		name string
		text string
		want string
	}{
		{name: "单词元原样", text: "pcap", want: "pcap"},
		{name: "双词元要求全部命中", text: "fail2ban config", want: "fail2ban & config"},
		{
			name: "三词元枚举两两组合",
			text: "alpha beta gamma",
			want: "(alpha & beta | alpha & gamma | beta & gamma)",
		},
	}
	for _, tt := range exact {
		t.Run(tt.name, func(t *testing.T) {
			query, ok := BuildQuery(tt.text, 0)
			if !ok {
				t.Fatalf("BuildQuery(%q) ok = false, want true", tt.text)
			}
			if query.Relaxed != tt.want {
				t.Errorf("BuildQuery(%q).Relaxed = %q, want %q", tt.text, query.Relaxed, tt.want)
			}
		})
	}

	termsOf := func(n int) []string {
		terms := make([]string, 0, n)
		for i := range n {
			terms = append(terms, "term"+strconv.Itoa(i))
		}
		return terms
	}
	// 两两组合的组数随词元数平方增长，故按上限收敛：超过上限退回全 OR 池（组数为 1）
	for _, tt := range []struct{ n, wantPairs int }{
		{3, 3}, {4, 6}, {8, 28}, {12, 66},
		{latinCoveragePairLimit, latinCoveragePairLimit * (latinCoveragePairLimit - 1) / 2},
		{latinCoveragePairLimit + 1, 0},
	} {
		terms := termsOf(tt.n)
		group := latinRelaxedGroup(terms)
		if got := strings.Count(group, " & "); got != tt.wantPairs {
			t.Errorf("%d 个词元的两两组合数 = %d, want %d（%q）", tt.n, got, tt.wantPairs, group)
		}
		fields := strings.Fields(strings.NewReplacer("(", " ", ")", " ", "&", " ", "|", " ").Replace(group))
		seen := make(map[string]int, len(fields))
		for _, field := range fields {
			seen[field]++
		}
		for _, term := range terms {
			if tt.wantPairs == 0 {
				// 全 OR 池：每个词元恰好出现一次
				if seen[term] != 1 {
					t.Errorf("%d 个词元退回 OR 池后 %q 出现 %d 次，want 1（%q）", tt.n, term, seen[term], group)
				}
				continue
			}
			// 两两组合：每个词元参与 n-1 个组合
			if seen[term] != len(terms)-1 {
				t.Errorf("%d 个词元中 %q 参与 %d 个组合，want %d（%q）", tt.n, term, seen[term], len(terms)-1, group)
			}
		}
	}
}

// TestBuildQueryRankAndCoverage 校验排序串与结构化过滤条件的口径：Rank 把两侧词元各并成一个 OR
// 池（每个词元只出现一次，供 ts_rank_cd 计算覆盖密度），Coverage 给出与 Relaxed 等价的逐词计数
// 形态（CJK OR 池 + 拉丁命中门槛），两者与 Relaxed/Strict 由同一份词元构造。
func TestBuildQueryRankAndCoverage(t *testing.T) {
	tests := []struct {
		name     string
		text     string
		wantRank string
		wantCJK  string
		wantMin  int
	}{
		{
			name:     "纯英文断言：拉丁词元并成一个 OR 池、门槛为二",
			text:     "fail2ban nginx config",
			wantRank: "(fail2ban | nginx | config)",
			wantMin:  2,
		},
		{
			name:     "纯中文：Rank 与 CJK 池一致、无拉丁词元",
			text:     "知识库检索",
			wantRank: "(知识 | 识库 | 库检 | 检索)",
			wantCJK:  "(知识 | 识库 | 库检 | 检索)",
			wantMin:  0,
		},
		{
			name:     "中英混排：两侧各自成池后 AND",
			text:     "PCAP 知识库",
			wantRank: "pcap & (知识 | 识库)",
			wantCJK:  "(知识 | 识库)",
			wantMin:  1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query, ok := BuildQuery(tt.text, 0)
			if !ok {
				t.Fatalf("BuildQuery(%q) ok = false, want true", tt.text)
			}
			if query.Rank != tt.wantRank {
				t.Errorf("Rank = %q, want %q", query.Rank, tt.wantRank)
			}
			if query.Coverage.CJK != tt.wantCJK {
				t.Errorf("Coverage.CJK = %q, want %q", query.Coverage.CJK, tt.wantCJK)
			}
			if query.Coverage.LatinMinHits != tt.wantMin {
				t.Errorf("Coverage.LatinMinHits = %d, want %d", query.Coverage.LatinMinHits, tt.wantMin)
			}
		})
	}
}

// TestBuildQueryRankTokensOnce 校验排序串里每个词元只出现一次：Rank 会参与每行分块的 ts_rank_cd
// 求值，词元重复出现会让排序成本随词元数平方增长；同时校验拉丁词元超过枚举上限时命中门槛回落到
// 「命中任一」（与 Relaxed 退回全 OR 池一致）。
func TestBuildQueryRankTokensOnce(t *testing.T) {
	words := make([]string, 0, latinCoveragePairLimit+1)
	for i := range latinCoveragePairLimit + 1 {
		words = append(words, "term"+strconv.Itoa(i))
	}
	query, ok := BuildQuery(strings.Join(words, " "), 0)
	if !ok {
		t.Fatal("BuildQuery(超上限拉丁词元) ok = false, want true")
	}
	if got, want := strings.Count(query.Rank, " | ")+1, len(words); got != want {
		t.Errorf("Rank 词元数 = %d, want %d（%q）", got, want, query.Rank)
	}
	if query.Coverage.LatinMinHits != 1 {
		t.Errorf("超上限时 Coverage.LatinMinHits = %d, want 1", query.Coverage.LatinMinHits)
	}
	if got := len(query.Coverage.Latin); got != len(words) {
		t.Errorf("Coverage.Latin 词元数 = %d, want %d", got, len(words))
	}
}

// TestBuildQueryDefaultWindow 校验窗口参数的下界：小于 2 的取值按 DefaultQueryWindow 处理，
// 避免退化成逐对比较。
func TestBuildQueryDefaultWindow(t *testing.T) {
	withDefault, ok := BuildQuery("知识库检索", 0)
	if !ok {
		t.Fatal("BuildQuery(默认窗口) ok = false, want true")
	}
	withExplicit, ok := BuildQuery("知识库检索", DefaultQueryWindow)
	if !ok {
		t.Fatal("BuildQuery(DefaultQueryWindow) ok = false, want true")
	}
	if !reflect.DeepEqual(withDefault, withExplicit) {
		t.Errorf("窗口 0 = %+v，应与默认窗口 %+v 一致", withDefault, withExplicit)
	}
}

// TestBuildQueryTruncate 校验超长查询按出现顺序截断到词元上限：宽松层不重复列举词元。
func TestBuildQueryTruncate(t *testing.T) {
	runes := make([]rune, 0, maxQueryTerms+8)
	for i := range maxQueryTerms + 8 {
		runes = append(runes, rune('一'+i))
	}
	got, ok := BuildQuery(string(runes), 0)
	if !ok {
		t.Fatal("BuildQuery(超长中文) ok = false, want true")
	}
	body := strings.NewReplacer("(", " ", ")", " ", "&", " ", "|", " ").Replace(got.Relaxed)
	if n := len(strings.Fields(body)); n != maxQueryTerms {
		t.Fatalf("宽松层词元数 = %d, want %d（查询串 %q）", n, maxQueryTerms, got.Relaxed)
	}
}

// TestLongLatinTerm 校验无空白超长拉丁串按上限截断，且索引与查询两侧产出同形词元。
func TestLongLatinTerm(t *testing.T) {
	text := strings.Repeat("A", maxLatinTermRunes*2)
	want := strings.Repeat("a", maxLatinTermRunes)
	if got := Tokenize(text); !reflect.DeepEqual(got, []string{want}) {
		t.Fatalf("Tokenize(超长拉丁串) 词元数 = %d, 首词元长度 = %d, want [%d 个 a]", len(got), len(got[0]), maxLatinTermRunes)
	}
	if got := IndexText(text); got != want {
		t.Fatalf("IndexText(超长拉丁串) = %q, want %q", got, want)
	}
	if got, ok := BuildQuery(text, 0); !ok || got.Relaxed != want || got.Strict != want {
		t.Fatalf("BuildQuery(超长拉丁串) = (%+v, %v), want 两层都是 %q", got, ok, want)
	}
}

// TestTraditionalSimplifiedFold 校验繁体与简体写法折叠为同一批词元：索引文本与查询串都应与
// 简体原文一致，避免繁体文档或繁体提问在关键词路上失效。
func TestTraditionalSimplifiedFold(t *testing.T) {
	pairs := []struct{ traditional, simplified string }{
		{"網絡流量分析", "网络流量分析"},
		{"知識庫檢索", "知识库检索"},
		{"資料庫連線", "资料库连线"},
	}
	for _, pair := range pairs {
		if got, want := IndexText(pair.traditional), IndexText(pair.simplified); got != want {
			t.Errorf("IndexText(%q) = %q, want %q", pair.traditional, got, want)
		}
		gotQuery, gotOk := BuildQuery(pair.traditional, 0)
		wantQuery, wantOk := BuildQuery(pair.simplified, 0)
		if gotOk != wantOk || !reflect.DeepEqual(gotQuery, wantQuery) {
			t.Errorf("BuildQuery(%q) = (%+v, %v), want (%+v, %v)", pair.traditional, gotQuery, gotOk, wantQuery, wantOk)
		}
	}
}
