package docclean

import (
	// 标准库
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

// markdownSample 覆盖 front matter、围栏代码块（含 # 注释行、| 字符、行内零宽）、HTML 注释、
// GFM 表格（表尾带空白）、缩进代码与行内代码（内含零宽字符），以及需要裁剪行尾空白的正文。
var markdownSample = strings.Join([]string{
	"---",
	"title: 平台说明",
	"tags:",
	"  - rag",
	"---",
	"",
	"# 平台说明",
	"",
	"正文段落，行尾带空白。   ",
	"",
	"<!-- 内部注释，保持原样 -->",
	"",
	"| 字段 | 说明 |",
	"| --- | --- |",
	"| a | b |   ",
	"",
	"正文中的行内代码 `x\u200by` 保持零宽字符。",
	"",
	"```go",
	"// # 注释行不是标题",
	"func main() {",
	"\tprintln(\"| a | b |\")",
	"}",
	"```",
	"",
	"    缩进代码块   ",
	"",
	"结尾段落。",
}, "\n")

// markdownExpected 是 markdownSample 的期望输出：仅正文段落的行尾空白被裁剪，其余结构块逐字节不变。
var markdownExpected = strings.Join([]string{
	"---",
	"title: 平台说明",
	"tags:",
	"  - rag",
	"---",
	"",
	"# 平台说明",
	"",
	"正文段落，行尾带空白。",
	"",
	"<!-- 内部注释，保持原样 -->",
	"",
	"| 字段 | 说明 |",
	"| --- | --- |",
	"| a | b |   ",
	"",
	"正文中的行内代码 `x\u200by` 保持零宽字符。",
	"",
	"```go",
	"// # 注释行不是标题",
	"func main() {",
	"\tprintln(\"| a | b |\")",
	"}",
	"```",
	"",
	"    缩进代码块   ",
	"",
	"结尾段落。",
}, "\n")

// pdfSample 覆盖 docconv 由 PDF 转换出的典型形态：`## Page N` 分页、跨页重复页眉、短横线页码、
// 页内软换行与段落空行。
var pdfSample = strings.Join([]string{
	"## Page 1",
	"",
	"ACME 内部资料",
	"",
	"- 1 -",
	"",
	"网络流量分析与协议识别平台",
	"",
	"本平台用于采集网络流量，",
	"并对协议进行深度解析。",
	"它支持多种部署形态。",
	"",
	"## Page 2",
	"",
	"ACME 内部资料",
	"",
	"- 2 -",
	"",
	"采集端基于 XDP 实现，",
	"管理端提供可视化分析能力。",
	"",
	"This platform captures traffic,",
	"and supports deep protocol analysis.",
	"",
	"## Page 3",
	"",
	"ACME 内部资料",
	"",
	"- 3 -",
	"",
	"部署形态包括单机与集群，",
	"两种形态共用同一套接口。",
	"",
	"## Page 4",
	"",
	"ACME 内部资料",
	"",
	"- 4 -",
	"",
	"小结",
	"",
	"本平台已完成首版开发。",
}, "\n")

// pdfExpected 是 pdfSample 的期望输出：页眉与页码消失、中文软换行无分隔符相接、英文软换行补空格，
// 多级空行折叠为单空行，句子顺序与标点完整。
var pdfExpected = strings.Join([]string{
	"## Page 1",
	"",
	"网络流量分析与协议识别平台",
	"",
	"本平台用于采集网络流量，并对协议进行深度解析。",
	"它支持多种部署形态。",
	"",
	"## Page 2",
	"",
	"采集端基于 XDP 实现，管理端提供可视化分析能力。",
	"",
	"This platform captures traffic, and supports deep protocol analysis.",
	"",
	"## Page 3",
	"",
	"部署形态包括单机与集群，两种形态共用同一套接口。",
	"",
	"## Page 4",
	"",
	"小结",
	"",
	"本平台已完成首版开发。",
}, "\n")

// txtSample 覆盖控制字符、零宽字符、NBSP 与全角空格，以及以 markdown 标记字符开头但属于普通文本的行
// （带行尾空白，用于证明它们未被当作结构保护）。
var txtSample = strings.Join([]string{
	"# 不是标题   ",
	"| 不是表格 |   ",
	"> 不是引用",
	"控制\x07字符\u200b与零宽\u2060字符",
	"NBSP\u00a0与全角\u3000空格",
	"尾随空格   ",
	"结尾。",
}, "\n")

// txtExpected 是 txtSample 的期望输出：不可见字符被清除、宽空格归一、行尾空白裁剪，标记行按普通文本保留。
var txtExpected = strings.Join([]string{
	"# 不是标题",
	"| 不是表格 |",
	"> 不是引用",
	"控制字符与零宽字符",
	"NBSP 与全角 空格",
	"尾随空格",
	"结尾。",
}, "\n")

// TestProfileFor 校验按来源选择的清洗画像与已知来源标记。
func TestProfileFor(t *testing.T) {
	cases := []struct {
		name   string
		source Source
		want   Profile
		known  bool
	}{
		{name: "markdown", source: SourceMarkdown, want: Profile{Source: SourceMarkdown, ExplainMarkdown: true}, known: true},
		{name: "docx", source: SourceDocx, want: Profile{Source: SourceDocx, ExplainMarkdown: true}, known: true},
		{name: "pdf", source: SourcePDF, want: Profile{Source: SourcePDF, PageFurniture: true, MergeSoftLines: true}, known: true},
		{name: "txt", source: SourceTxt, want: Profile{Source: SourceTxt}, known: true},
		{name: "generated", source: "generated", want: PassThrough(), known: false},
		{name: "native_api", source: "native_api", want: PassThrough(), known: false},
		{name: "schema", source: "schema", want: PassThrough(), known: false},
		{name: "capability", source: "capability", want: PassThrough(), known: false},
		{name: "empty", source: "", want: PassThrough(), known: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, known := ProfileFor(tc.source)
			if got != tc.want {
				t.Fatalf("ProfileFor(%q) 画像 = %+v, 期望 %+v", tc.source, got, tc.want)
			}
			if known != tc.known {
				t.Fatalf("ProfileFor(%q) 已知来源 = %v, 期望 %v", tc.source, known, tc.known)
			}
		})
	}
}

// TestCleanPassThrough 校验直通画像零改写：原文逐字节返回，报告除前后 rune 数外全为 0。
func TestCleanPassThrough(t *testing.T) {
	input := "a\r\nb\x00c\u200b\u00a0  \n\n\n\nd"
	out, report := Clean(input, PassThrough())
	if out != input {
		t.Fatalf("直通画像改写了内容:\n%q\n期望:\n%q", out, input)
	}
	n := utf8.RuneCountInString(input)
	if want := (Report{RunesBefore: n, RunesAfter: n}); report != want {
		t.Fatalf("直通画像报告 = %+v, 期望 %+v", report, want)
	}
}

// TestCleanMarkdownKeepsStructure 校验 markdown 结构块逐字节不变、表格行列数不变、front matter 保留。
func TestCleanMarkdownKeepsStructure(t *testing.T) {
	profile, _ := ProfileFor(SourceMarkdown)
	out, report := Clean(markdownSample, profile)
	if out != markdownExpected {
		t.Fatalf("markdown 清洗结果不符:\n%q\n期望:\n%q", out, markdownExpected)
	}
	if got := strings.Count(out, "```"); got != 2 {
		t.Fatalf("围栏数量 = %d, 期望 2", got)
	}
	if got := strings.Count(out, "| a | b |"); got != 2 {
		t.Fatalf("表格/代码块内的管道符内容丢失, 出现次数 = %d", got)
	}
	if !strings.Contains(out, "| a | b |   ") {
		t.Fatalf("表格行行尾空白被改写: %q", out)
	}
	if !strings.Contains(out, "`x\u200by`") {
		t.Fatalf("行内代码中的零宽字符被改写: %q", out)
	}
	tableRows := 0
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "|") {
			tableRows++
		}
	}
	if tableRows != 3 {
		t.Fatalf("表格行数 = %d, 期望 3", tableRows)
	}
	if want := (Report{
		RunesBefore:     utf8.RuneCountInString(markdownSample),
		RunesAfter:      utf8.RuneCountInString(out),
		TrimmedLineEnds: 1,
	}); report != want {
		t.Fatalf("markdown 报告 = %+v, 期望 %+v", report, want)
	}
}

// TestCleanTableRowTrailingSpaceBySource 校验表格行保护只在解释 markdown 的画像下生效。
func TestCleanTableRowTrailingSpaceBySource(t *testing.T) {
	input := "| a | b |   \n正文   "
	markdownProfile, _ := ProfileFor(SourceMarkdown)
	if out, _ := Clean(input, markdownProfile); out != "| a | b |   \n正文" {
		t.Fatalf("markdown 表格行保护结果 = %q", out)
	}
	txtProfile, _ := ProfileFor(SourceTxt)
	if out, _ := Clean(input, txtProfile); out != "| a | b |\n正文" {
		t.Fatalf("txt 结果 = %q", out)
	}
}

// TestCleanPDFRemovesPageFurniture 校验 PDF 页眉页脚与页码删除、软换行合并与报告计数。
func TestCleanPDFRemovesPageFurniture(t *testing.T) {
	profile, _ := ProfileFor(SourcePDF)
	out, report := Clean(pdfSample, profile)
	if out != pdfExpected {
		t.Fatalf("pdf 清洗结果不符:\n%s\n期望:\n%s", out, pdfExpected)
	}
	for _, noise := range []string{"ACME 内部资料", "- 1 -", "- 4 -"} {
		if strings.Contains(out, noise) {
			t.Fatalf("页面噪声 %q 未被清除:\n%s", noise, out)
		}
	}
	if want := (Report{
		RunesBefore:          utf8.RuneCountInString(pdfSample),
		RunesAfter:           utf8.RuneCountInString(out),
		CollapsedBlankRuns:   8,
		RemovedRepeatedLines: 4,
		RemovedPageNumbers:   4,
		MergedSoftLines:      4,
	}); report != want {
		t.Fatalf("pdf 报告 = %+v, 期望 %+v", report, want)
	}
	for _, sentence := range []string{
		"本平台用于采集网络流量，并对协议进行深度解析。",
		"采集端基于 XDP 实现，管理端提供可视化分析能力。",
		"部署形态包括单机与集群，两种形态共用同一套接口。",
		"This platform captures traffic, and supports deep protocol analysis.",
	} {
		if !strings.Contains(out, sentence) {
			t.Fatalf("句子 %q 未按规则合并:\n%s", sentence, out)
		}
	}
}

// TestCleanPDFMergesMixedBoundary 校验中英相接的软换行补一个空格。
func TestCleanPDFMergesMixedBoundary(t *testing.T) {
	profile, _ := ProfileFor(SourcePDF)
	input := "## Page 1\n\n平台支持\nTLS 1.3。\n"
	want := "## Page 1\n\n平台支持 TLS 1.3。\n"
	if out, _ := Clean(input, profile); out != want {
		t.Fatalf("中英相接合并结果 = %q, 期望 %q", out, want)
	}
}

// TestCleanTxtStripsInvisibleChars 校验 txt 画像清除控制字符与零宽字符、归一宽空格，且不解释
// markdown 标记。
func TestCleanTxtStripsInvisibleChars(t *testing.T) {
	profile, _ := ProfileFor(SourceTxt)
	out, report := Clean(txtSample, profile)
	if out != txtExpected {
		t.Fatalf("txt 清洗结果不符:\n%q\n期望:\n%q", out, txtExpected)
	}
	if want := (Report{
		RunesBefore:         utf8.RuneCountInString(txtSample),
		RunesAfter:          utf8.RuneCountInString(out),
		TrimmedLineEnds:     3,
		RemovedControlChars: 1,
		RemovedZeroWidth:    2,
		NormalizedSpaces:    2,
	}); report != want {
		t.Fatalf("txt 报告 = %+v, 期望 %+v", report, want)
	}
}

// TestCleanNormalizesNewlines 校验 CRLF 与裸 CR 归一为 LF、制表符保留、空行折叠。
func TestCleanNormalizesNewlines(t *testing.T) {
	profile, _ := ProfileFor(SourceTxt)
	input := "a\r\n\tb\r\n\r\n\r\n\r\nc\rd"
	out, report := Clean(input, profile)
	want := "a\n\tb\n\nc\nd"
	if out != want {
		t.Fatalf("换行归一结果 = %q, 期望 %q", out, want)
	}
	if report.CollapsedBlankRuns != 2 {
		t.Fatalf("折叠空行数 = %d, 期望 2", report.CollapsedBlankRuns)
	}
}

// idempotentFragments 是随机幂等性测试的行片段池，覆盖页结构、噪声行、代码/表格/注释块、
// 软换行与不可见字符。
var idempotentFragments = []string{
	"## Page 1", "## Page 2", "## Page 3", "## Page 4",
	"ACME 内部资料", "12", "- 3 -", "第 4 页", "Page 5 of 9", "1 / 2",
	"正文段落，行尾带空白。   ", "本平台用于", "采集网络流量。", "小结",
	"TLS 支持", "deep protocol analysis.", "This platform captures traffic,",
	"| a | b |", "| --- | --- |", "> 引用行", "- 列表项", "1. 有序列表",
	"```go", "```", "~~~", "<!-- 注释 -->", "---", "# 标题",
	"控制\x01字符\u200b", "NBSP\u00a0空格", "", "\t缩进行", "    ",
}

// TestCleanIdempotentRandomized 以固定种子把行片段拼成随机样文，校验四种画像下的清洗均幂等：
// 二次输出逐字节不变且改写计数为 0。
func TestCleanIdempotentRandomized(t *testing.T) {
	profiles := make([]struct {
		name    string
		profile Profile
	}, 0, 4)
	for _, source := range []Source{SourceMarkdown, SourceTxt, SourcePDF, SourceDocx} {
		profile, _ := ProfileFor(source)
		profiles = append(profiles, struct {
			name    string
			profile Profile
		}{name: string(source), profile: profile})
	}
	rng := rand.New(rand.NewSource(20240101))
	for i := 0; i < 300; i++ {
		lines := make([]string, 0, 40)
		for n := 1 + rng.Intn(40); n > 0; n-- {
			lines = append(lines, idempotentFragments[rng.Intn(len(idempotentFragments))])
		}
		input := strings.Join(lines, "\n")
		for _, tc := range profiles {
			first, _ := Clean(input, tc.profile)
			second, report := Clean(first, tc.profile)
			if second != first {
				t.Fatalf("%s 画像第 %d 例二次清洗改变内容:\n输入 %q\n首次 %q\n二次 %q", tc.name, i, input, first, second)
			}
			if want := (Report{RunesBefore: report.RunesBefore, RunesAfter: report.RunesAfter}); report != want {
				t.Fatalf("%s 画像第 %d 例二次清洗仍有改写 %+v:\n输入 %q", tc.name, i, report, input)
			}
		}
	}
}

// TestCleanIdempotent 校验三种画像对各自样文清洗幂等：输出逐字节不变且改写计数为 0。
func TestCleanIdempotent(t *testing.T) {
	markdownProfile, _ := ProfileFor(SourceMarkdown)
	pdfProfile, _ := ProfileFor(SourcePDF)
	txtProfile, _ := ProfileFor(SourceTxt)
	cases := []struct {
		name    string
		input   string
		profile Profile
	}{
		{name: "markdown", input: markdownSample, profile: markdownProfile},
		{name: "pdf", input: pdfSample, profile: pdfProfile},
		{name: "txt", input: txtSample, profile: txtProfile},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			first, firstReport := Clean(tc.input, tc.profile)
			second, secondReport := Clean(first, tc.profile)
			if second != first {
				t.Fatalf("二次清洗改变了内容:\n%q\n首次:\n%q", second, first)
			}
			if secondReport.RunesBefore != firstReport.RunesAfter {
				t.Fatalf("二次清洗前 rune 数 = %d, 期望 %d", secondReport.RunesBefore, firstReport.RunesAfter)
			}
			if want := (Report{RunesBefore: secondReport.RunesBefore, RunesAfter: secondReport.RunesAfter}); secondReport != want {
				t.Fatalf("二次清洗报告应无改写, 实际 %+v", secondReport)
			}
		})
	}
}
