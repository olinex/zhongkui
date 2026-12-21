package llm

import (
	// 标准库
	"strings"
	"testing"
	"unicode/utf8"
)

// TestEstimateTokens_CJK 测试纯中文按逐字 1 token 估算，估算值等于字符数。
func TestEstimateTokens_CJK(t *testing.T) {
	text := "数据库负责持久化存储与查询加速"
	chars := utf8.RuneCountInString(text)
	if chars != 15 {
		t.Fatalf("样本字符数 = %d, 期望 15", chars)
	}
	if got := EstimateTokens(text); got != chars {
		t.Errorf("EstimateTokens(纯中文) = %d, 期望 %d", got, chars)
	}
}

// TestEstimateTokens_ASCII 测试纯英文（含 ASCII 标点与空白）按 4 字符 1 token 估算，段内向上取整。
func TestEstimateTokens_ASCII(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		{name: "8 个字符", text: "abcdefgh", want: 2},
		{name: "13 个字符向上取整", text: "Hello, world!", want: 4},
		{name: "单个字符", text: "a", want: 1},
		{name: "4 个字符整除", text: "abcd", want: 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := EstimateTokens(c.text); got != c.want {
				t.Errorf("EstimateTokens(%q) = %d, 期望 %d", c.text, got, c.want)
			}
		})
	}
}

// TestEstimateTokens_Mixed 测试中英混排、全角标点与 emoji 的分段估算：每段单独向上取整后累加。
func TestEstimateTokens_Mixed(t *testing.T) {
	cases := []struct {
		name string
		text string
		want int
	}{
		// 中文 2 字 + 英文 3 字（ceil(3/4)=1）
		{name: "中英混排", text: "中文abc", want: 3},
		// 中文 1 字 + 英文 1 字（ceil(1/4)=1）
		{name: "单字混排", text: "中a", want: 2},
		// 全角标点属于 CJK 区段，逐字 1 token
		{name: "全角标点", text: "，。！？", want: 4},
		// 3 个 emoji 属于其余字符，ceil(3/2)=2
		{name: "emoji", text: "🙂🙂🙂", want: 2},
		// 中文 2 + emoji 1（ceil(1/2)=1）+ 全角标点 1 + 英文 3（ceil(3/4)=1）
		{name: "混排含 emoji", text: "中文😀，abc", want: 5},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := EstimateTokens(c.text); got != c.want {
				t.Errorf("EstimateTokens(%q) = %d, 期望 %d", c.text, got, c.want)
			}
		})
	}
}

// TestEstimateTokens_Empty 测试空串估算为 0。
func TestEstimateTokens_Empty(t *testing.T) {
	if got := EstimateTokens(""); got != 0 {
		t.Errorf("EstimateTokens(\"\") = %d, 期望 0", got)
	}
}

// TestEstimateTokens_Deterministic 测试同一输入多次调用返回同值，且估算不低于按段逐字累加的下界。
func TestEstimateTokens_Deterministic(t *testing.T) {
	const text = "知识库入库链路：清洗 → 切片 → 向量化（RAG pipeline v2, 512 tokens）🙂"
	first := EstimateTokens(text)
	for i := 0; i < 5; i++ {
		if got := EstimateTokens(text); got != first {
			t.Fatalf("第 %d 次估算 = %d, 首次 = %d（估算必须确定）", i+2, got, first)
		}
	}
	// 每个 CJK 字符至少贡献 1 token，故估算值不低于文本中的 CJK 字符数
	cjk := 0
	for _, r := range text {
		if isCJKRune(r) {
			cjk++
		}
	}
	if first < cjk {
		t.Errorf("EstimateTokens = %d, 低于 CJK 字符数 %d", first, cjk)
	}
}

// TestCutByTokenBudget_PrefixWithinBudget 测试任意预算下 head 不超预算、head 与 tail 可还原原文、
// 切点落在 rune 边界，且预算为正时 head 至少前进一个 rune。
func TestCutByTokenBudget_PrefixWithinBudget(t *testing.T) {
	const text = "中文段落🙂with English text，混合内容。"
	limit := EstimateTokens(text)
	for budget := 1; budget <= limit+2; budget++ {
		head, tail := CutByTokenBudget(text, budget)
		if head+tail != text {
			t.Fatalf("budget=%d：head+tail = %q, 期望还原原文", budget, head+tail)
		}
		if got := EstimateTokens(head); got > budget {
			t.Errorf("budget=%d：EstimateTokens(head) = %d, 超出预算", budget, got)
		}
		if head == "" {
			t.Fatalf("budget=%d：head 为空，未前进任何 rune", budget)
		}
		if !utf8.ValidString(head) || !utf8.ValidString(tail) {
			t.Errorf("budget=%d：切点落在 rune 内部，head/tail 不是合法 UTF-8", budget)
		}
		if len(head)+len(tail) != len(text) {
			t.Errorf("budget=%d：head 与 tail 字节数之和 = %d, 期望 %d（不得丢字节）",
				budget, len(head)+len(tail), len(text))
		}
	}
	head, tail := CutByTokenBudget(text, limit)
	if head != text || tail != "" {
		t.Errorf("预算等于全文估算时 head = %q, tail = %q, 期望整篇落在 head", head, tail)
	}
}

// TestCutByTokenBudget_ExactCut 测试切点按 rune 累积精确落位，含中文与 emoji 时不产生半个字符。
func TestCutByTokenBudget_ExactCut(t *testing.T) {
	const text = "中文🙂ab"
	cases := []struct {
		budget   int
		wantHead string
		wantTail string
	}{
		// 中文逐字 1 token：预算 1 只容纳首字
		{budget: 1, wantHead: "中", wantTail: "文🙂ab"},
		// 预算 2 容纳两个汉字，再纳入 emoji 会到 3
		{budget: 2, wantHead: "中文", wantTail: "🙂ab"},
		// 预算 3 容纳 emoji，再纳入 ASCII 会到 4
		{budget: 3, wantHead: "中文🙂", wantTail: "ab"},
		// 预算 4 容纳全部 ASCII（ceil(2/4)=1）
		{budget: 4, wantHead: "中文🙂ab", wantTail: ""},
	}
	for _, c := range cases {
		head, tail := CutByTokenBudget(text, c.budget)
		if head != c.wantHead || tail != c.wantTail {
			t.Errorf("budget=%d：(head, tail) = (%q, %q), 期望 (%q, %q)",
				c.budget, head, tail, c.wantHead, c.wantTail)
		}
	}
}

// TestCutByTokenBudget_NonPositiveBudget 测试非正预算返回空 head 与全部文本。
func TestCutByTokenBudget_NonPositiveBudget(t *testing.T) {
	const text = "中文abc🙂"
	for _, budget := range []int{0, -1, -100} {
		head, tail := CutByTokenBudget(text, budget)
		if head != "" || tail != text {
			t.Errorf("budget=%d：(head, tail) = (%q, %q), 期望 (\"\", 全文)", budget, head, tail)
		}
	}
}

// TestCutByTokenBudget_EmptyText 测试空文本在正预算与非正预算下均返回空 head 与空 tail。
func TestCutByTokenBudget_EmptyText(t *testing.T) {
	for _, budget := range []int{0, 8} {
		head, tail := CutByTokenBudget("", budget)
		if head != "" || tail != "" {
			t.Errorf("budget=%d：空文本返回 (%q, %q), 期望均为空串", budget, head, tail)
		}
	}
}

// TestCutByTokenBudget_UTF8Boundary 测试含中文与 emoji 的文本在极小预算下循环切分时结果合法、
// 不丢字节，且每次都能前进（调用方按预算循环切分不会死循环）。
func TestCutByTokenBudget_UTF8Boundary(t *testing.T) {
	const text = "中🙂文😀混排€abc\x00结束"
	var (
		rest    = text
		rebuilt strings.Builder
		rounds  int
	)
	for rest != "" {
		rounds++
		if rounds > utf8.RuneCountInString(text)+1 {
			t.Fatalf("循环切分未收敛，剩余 %q", rest)
		}
		head, tail := CutByTokenBudget(rest, 1)
		if head == "" {
			t.Fatalf("剩余 %q 未切出任何 rune", rest)
		}
		if !utf8.ValidString(head) || !utf8.ValidString(tail) {
			t.Fatalf("head = %q 或 tail = %q 不是合法 UTF-8", head, tail)
		}
		if EstimateTokens(head) > 1 {
			t.Fatalf("head = %q 估算 %d, 超出预算 1", head, EstimateTokens(head))
		}
		rebuilt.WriteString(head)
		rest = tail
	}
	if rebuilt.String() != text {
		t.Errorf("循环切分拼接结果 = %q, 期望还原原文 %q", rebuilt.String(), text)
	}
}
