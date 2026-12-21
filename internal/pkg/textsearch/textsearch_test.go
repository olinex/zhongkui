package textsearch

import (
	"reflect"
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

// TestQueryText 校验查询串形状：CJK 组 OR 加括号、拉丁词元 AND、组间 AND、去重与无词元标记。
func TestQueryText(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		want   string
		wantOk bool
	}{
		{name: "纯中文", text: "知识库检索", want: "(知识 | 库检) & (识库 | 检索)", wantOk: true},
		{name: "单个中文", text: "库", want: "库", wantOk: true},
		{name: "纯英文多词按 AND", text: "fail2ban config", want: "fail2ban & config", wantOk: true},
		{name: "中英混排", text: "PCAP 知识库", want: "pcap & 知识 & 识库", wantOk: true},
		{name: "全角查询与半角同形", text: "ＰＣＡＰ", want: "pcap", wantOk: true},
		{name: "纯停用词查询无词元", text: "the and of", want: "", wantOk: false},
		{name: "纯中文虚词查询无词元", text: "如何", want: "", wantOk: false},
		{name: "重复词元去重", text: "知识库知识库", want: "(知识 | 库知) & 识库", wantOk: true},
		{name: "纯标点", text: " ，。", want: "", wantOk: false},
		{name: "空查询", text: "", want: "", wantOk: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := QueryText(tt.text)
			if ok != tt.wantOk {
				t.Fatalf("QueryText(%q) ok = %v, want %v", tt.text, ok, tt.wantOk)
			}
			if got != tt.want {
				t.Fatalf("QueryText(%q) = %q, want %q", tt.text, got, tt.want)
			}
		})
	}
}

// TestQueryTextTruncate 校验超长查询按出现顺序截断到词元上限。
func TestQueryTextTruncate(t *testing.T) {
	runes := make([]rune, 0, maxQueryTerms+8)
	for i := 0; i < maxQueryTerms+8; i++ {
		runes = append(runes, rune('一'+i))
	}
	got, ok := QueryText(string(runes))
	if !ok {
		t.Fatal("QueryText(超长中文) ok = false, want true")
	}
	body := strings.NewReplacer("(", " ", ")", " ", "&", " ", "|", " ").Replace(got)
	if n := len(strings.Fields(body)); n != maxQueryTerms {
		t.Fatalf("QueryText 词元数 = %d, want %d（查询串 %q）", n, maxQueryTerms, got)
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
	if got, ok := QueryText(text); !ok || got != want {
		t.Fatalf("QueryText(超长拉丁串) = (%q, %v), want (%q, true)", got, ok, want)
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
		gotQuery, gotOk := QueryText(pair.traditional)
		wantQuery, wantOk := QueryText(pair.simplified)
		if gotOk != wantOk || gotQuery != wantQuery {
			t.Errorf("QueryText(%q) = (%q, %v), want (%q, %v)", pair.traditional, gotQuery, gotOk, wantQuery, wantOk)
		}
	}
}
