package llm

import (
	// 标准库
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	// 第三方
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// semanticFakeChat 是返回固定回复的假对话客户端，用于覆盖断点解析、校验与回落分支。
type semanticFakeChat struct {
	// replies 依次返回的回复正文，用尽后重复最后一条
	replies []string
	// err 非 nil 时每次调用都返回该错误
	err error
	// calls 已调用次数
	calls int
	// lastSystem 最近一次请求的 system 消息正文
	lastSystem string
	// lastUser 最近一次请求的 user 消息正文
	lastUser string
}

// Generate 记录请求消息并返回预设回复。
func (f *semanticFakeChat) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	f.calls++
	if len(messages) > 0 {
		f.lastSystem = messages[0].Content
	}
	if len(messages) > 1 {
		f.lastUser = messages[1].Content
	}
	if f.err != nil {
		return nil, f.err
	}
	if len(f.replies) == 0 {
		return schema.AssistantMessage("", nil), nil
	}
	return schema.AssistantMessage(f.replies[min(f.calls-1, len(f.replies)-1)], nil), nil
}

// semanticNormalize 去掉全部空白，便于断言分块正文无丢字。
func semanticNormalize(text string) string {
	return strings.Join(strings.Fields(text), "")
}

// semanticSquash 把连续空白折叠为单个空格，便于断言正文顺序与原文一致。
func semanticSquash(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

// semanticChunkTokens 返回各分块的估算 token 数。
func semanticChunkTokens(chunks []*schema.Document) []int {
	out := make([]int, len(chunks))
	for i, d := range chunks {
		out[i] = EstimateTokens(d.Content)
	}
	return out
}

// TestSemanticChunker_BreakpointsAreBoundaries 测试模型断点成为分块边界：正文顺序与原文一致、
// headingPath 按窗口内最近 ATX 标题行更新、MetaData 与 ID 规则与 structural 模式一致。
// 本用例关闭 overlap 与最短块治理，便于直接断言边界。
func TestSemanticChunker_BreakpointsAreBoundaries(t *testing.T) {
	content := "# Alpha\n第一段正文内容用于验证边界。\n\n## Beta\n第二段正文内容用于验证边界。\n\n结尾段落内容。"
	breakpoint := utf8.RuneCountInString("# Alpha\n第一段正文内容用于验证边界。\n\n")
	chat := &semanticFakeChat{replies: []string{fmt.Sprintf(`{"breakpoints":[%d]}`, breakpoint)}}
	c := NewSemanticChunker(SourceMarkdown, chat, SemanticOptions{SizeTokens: 512, MinSizeTokens: 0})
	res := c.Split(context.Background(), &schema.Document{
		ID:       "doc",
		Content:  content,
		MetaData: map[string]any{"origin": "unit"},
	})
	if res.FallbackWindows != 0 {
		t.Fatalf("FallbackWindows = %d, 期望 0", res.FallbackWindows)
	}
	if chat.calls != 1 {
		t.Fatalf("模型调用次数 = %d, 期望 1", chat.calls)
	}
	if !strings.Contains(chat.lastUser, "# Alpha") {
		t.Errorf("user 消息未携带窗口正文：%q", chat.lastUser)
	}
	if strings.TrimSpace(chat.lastSystem) == "" {
		t.Error("system 消息为空")
	}
	if len(res.Chunks) != 2 {
		t.Fatalf("分块数 = %d, 期望 2", len(res.Chunks))
	}
	wantPaths := []string{"Alpha", "Alpha / Beta"}
	wantTexts := []string{
		"# Alpha 第一段正文内容用于验证边界。",
		"## Beta 第二段正文内容用于验证边界。 结尾段落内容。",
	}
	for i, d := range res.Chunks {
		if path := headingPathOf(t, d); path != wantPaths[i] {
			t.Errorf("chunk[%d] headingPath = %q, 期望 %q", i, path, wantPaths[i])
		}
		if got := semanticSquash(d.Content); got != wantTexts[i] {
			t.Errorf("chunk[%d] 正文 = %q, 期望 %q", i, got, wantTexts[i])
		}
		if d.MetaData["origin"] != "unit" {
			t.Errorf("chunk[%d] 丢失输入 MetaData：%v", i, d.MetaData)
		}
		if index, _ := d.MetaData["chunkIndex"].(int); index != i {
			t.Errorf("chunk[%d] chunkIndex = %v, 期望 %d", i, d.MetaData["chunkIndex"], i)
		}
		if want := "doc#" + strconv.Itoa(i); d.ID != want {
			t.Errorf("chunk[%d] ID = %q, 期望 %q", i, d.ID, want)
		}
	}
}

// TestSemanticChunker_InvalidBreakpointsDropped 测试越界、非单调递增、非整数与非数字断点被丢弃，
// 剩余合法断点仍然生效。
func TestSemanticChunker_InvalidBreakpointsDropped(t *testing.T) {
	content := "第一段内容。\n\n第二段内容。\n\n第三段内容。"
	bp1 := utf8.RuneCountInString("第一段内容。\n\n")
	bp2 := utf8.RuneCountInString("第一段内容。\n\n第二段内容。\n\n")
	reply := fmt.Sprintf(`前缀说明 {"breakpoints":[%d,99999,-2,3.5,"8",%d]} 尾巴`, bp1, bp2)
	chat := &semanticFakeChat{replies: []string{reply}}
	c := NewSemanticChunker(SourceTxt, chat, SemanticOptions{SizeTokens: 512, MinSizeTokens: 0})
	res := c.Split(context.Background(), &schema.Document{Content: content})
	if res.FallbackWindows != 0 {
		t.Fatalf("FallbackWindows = %d, 期望 0（合法断点应生效）", res.FallbackWindows)
	}
	want := []string{"第一段内容。", "第二段内容。", "第三段内容。"}
	if len(res.Chunks) != len(want) {
		t.Fatalf("分块数 = %d, 期望 %d", len(res.Chunks), len(want))
	}
	for i, d := range res.Chunks {
		if d.Content != want[i] {
			t.Errorf("chunk[%d] 正文 = %q, 期望 %q", i, d.Content, want[i])
		}
		if path := headingPathOf(t, d); path != "" {
			t.Errorf("chunk[%d] headingPath = %q, 期望空（txt 不解释 markdown）", i, path)
		}
	}
}

// TestSemanticChunker_FallbackOnModelFailure 测试模型报错、回复非法或断点全部不可用时按窗口回落
// 递归切分：不中断切片、回落计数增加、分块满足上限预算且零丢字。
func TestSemanticChunker_FallbackOnModelFailure(t *testing.T) {
	content := strings.Repeat("这是用于验证回落切分的示例句子，长度保持稳定。", 50)
	cases := []struct {
		// name 用例名
		name string
		// chat 假对话客户端
		chat *semanticFakeChat
	}{
		{name: "模型返回错误", chat: &semanticFakeChat{err: errors.New("boom")}},
		{name: "回复不是 JSON", chat: &semanticFakeChat{replies: []string{"抱歉，无法完成"}}},
		{name: "回复内容为空", chat: &semanticFakeChat{replies: []string{"   "}}},
		{name: "断点数组为空", chat: &semanticFakeChat{replies: []string{`{"breakpoints":[]}`}}},
		{name: "断点全部越界", chat: &semanticFakeChat{replies: []string{`{"breakpoints":[-1,99999,0]}`}}},
	}
	for _, cc := range cases {
		t.Run(cc.name, func(t *testing.T) {
			c := NewSemanticChunker(SourceTxt, cc.chat, SemanticOptions{SizeTokens: 512, MinSizeTokens: 256})
			res := c.Split(context.Background(), &schema.Document{Content: content})
			if res.FallbackWindows != 1 {
				t.Fatalf("FallbackWindows = %d, 期望 1", res.FallbackWindows)
			}
			if len(res.Chunks) == 0 {
				t.Fatal("回落切分未产出分块")
			}
			for i, tokens := range semanticChunkTokens(res.Chunks) {
				if tokens > 512 {
					t.Errorf("chunk[%d] tokens = %d, 超出上限 512", i, tokens)
				}
			}
			var joined strings.Builder
			for _, d := range res.Chunks {
				joined.WriteString(d.Content)
			}
			if got, want := semanticNormalize(joined.String()), semanticNormalize(content); got != want {
				t.Errorf("回落切分丢字：拼接正文 = %q, 期望 %q", got, want)
			}
		})
	}
}

// TestSemanticChunker_CodeBlockStaysWhole 测试围栏代码块作为原子单元：窗口不切断代码块，
// 落在代码块内部的断点被丢弃，代码块整体出现在某一个分块中。
func TestSemanticChunker_CodeBlockStaysWhole(t *testing.T) {
	code := "```go\nfunc main() {\n\tprintln(1)\n}\n```"
	content := "## Code\n段落正文A。\n\n" + code + "\n\n段落正文B。"
	insideCode := utf8.RuneCountInString("## Code\n段落正文A。\n\n```go\nfunc main() {\n")
	afterCode := utf8.RuneCountInString("## Code\n段落正文A。\n\n" + code + "\n\n")
	chat := &semanticFakeChat{replies: []string{fmt.Sprintf(`{"breakpoints":[%d,%d]}`, insideCode, afterCode)}}
	c := NewSemanticChunker(SourceMarkdown, chat, SemanticOptions{
		SizeTokens:    512,
		MinSizeTokens: 0,
	})
	res := c.Split(context.Background(), &schema.Document{Content: content})
	if res.FallbackWindows != 0 {
		t.Fatalf("FallbackWindows = %d, 期望 0", res.FallbackWindows)
	}
	whole := false
	for i, d := range res.Chunks {
		if d.Content == code {
			whole = true
			continue
		}
		if strings.Contains(d.Content, "```") {
			t.Errorf("chunk[%d] 含不完整的围栏代码块：%q", i, d.Content)
		}
	}
	if !whole {
		contents := make([]string, 0, len(res.Chunks))
		for _, d := range res.Chunks {
			contents = append(contents, d.Content)
		}
		t.Fatalf("没有分块完整包含围栏代码块，实际分块：%q", contents)
	}
}

// TestSemanticChunker_BudgetGovernance 测试模型给出超长段与过短段时，预算治理仍把普通正文块收敛
// 到 [256, 512] 区间且零丢字。
func TestSemanticChunker_BudgetGovernance(t *testing.T) {
	sentence := "这是用于验证预算治理的示例句子，长度保持稳定。"
	first := strings.Repeat(sentence, 20) // 约 460 token，落在区间内
	rest := strings.Repeat(sentence, 31)  // 约 713 token，超长需拆分
	content := first + rest
	breakpoint := utf8.RuneCountInString(first)
	chat := &semanticFakeChat{replies: []string{fmt.Sprintf(`{"breakpoints":[%d]}`, breakpoint)}}
	c := NewSemanticChunker(SourceTxt, chat, SemanticOptions{SizeTokens: 512, MinSizeTokens: 256})
	res := c.Split(context.Background(), &schema.Document{Content: content})
	if res.FallbackWindows != 0 {
		t.Fatalf("FallbackWindows = %d, 期望 0", res.FallbackWindows)
	}
	if len(res.Chunks) < 2 {
		t.Fatalf("分块数 = %d, 期望至少 2", len(res.Chunks))
	}
	for i, tokens := range semanticChunkTokens(res.Chunks) {
		if tokens < 256 || tokens > 512 {
			t.Errorf("chunk[%d] tokens = %d, 期望落在 [256, 512]", i, tokens)
		}
	}
	var joined strings.Builder
	for _, d := range res.Chunks {
		joined.WriteString(d.Content)
	}
	if got, want := semanticNormalize(joined.String()), semanticNormalize(content); got != want {
		t.Errorf("预算治理丢字：拼接正文 = %q, 期望 %q", got, want)
	}
}

// TestSemanticChunker_NilChatFallsBack 测试没有可用对话模型时整篇回落递归切分且不 panic，
// 回落窗口数至少为 1。
func TestSemanticChunker_NilChatFallsBack(t *testing.T) {
	content := "# Root\n段落内容。\n\n第二段内容。"
	c := NewSemanticChunker(SourceMarkdown, nil, SemanticOptions{SizeTokens: 512, MinSizeTokens: 128})
	res := c.Split(context.Background(), &schema.Document{Content: content})
	if res.FallbackWindows < 1 {
		t.Fatalf("FallbackWindows = %d, 期望至少 1", res.FallbackWindows)
	}
	if len(res.Chunks) == 0 {
		t.Fatal("回落切分未产出分块")
	}
	var joined strings.Builder
	for _, d := range res.Chunks {
		joined.WriteString(d.Content)
	}
	if got, want := semanticNormalize(joined.String()), semanticNormalize(content); got != want {
		t.Errorf("回落切分丢字：拼接正文 = %q, 期望 %q", got, want)
	}
	if path := headingPathOf(t, res.Chunks[0]); path != "Root" {
		t.Errorf("chunk[0] headingPath = %q, 期望 %q", path, "Root")
	}
}
