// 本文件覆盖内置工具 knowledge_search 的纯逻辑：未注入运行上下文、空 query、命中映射、空结果、
// 注入预算装填与 Info 的入参 schema。全部用例不依赖 PostgreSQL（用假 KnowledgeSearcher 断言收到的
// query），也不依赖 internal/domain/ai（本包不能反向导入）。

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
)

// fakeKnowledgeSearcher 是 KnowledgeSearcher 的测试替身：记录收到的 query、分区与调用次数，按预设
// 返回 hits 或错误。
type fakeKnowledgeSearcher struct {
	hits      []KnowledgeHit
	conflicts []KnowledgeConflict
	err       error
	calls     int
	got       []string
	formats   []docconv.Format
}

// Search 记录入参并返回预设结果。
func (s *fakeKnowledgeSearcher) Search(_ context.Context, query string, format docconv.Format) (KnowledgeSearchOutcome, error) {
	s.calls++
	s.got = append(s.got, query)
	s.formats = append(s.formats, format)
	return KnowledgeSearchOutcome{Hits: s.hits, Conflicts: s.conflicts}, s.err
}

// knowledgeRuntimeCtx 构造一个已注入假检索器与注入预算的 ctx，便于各用例复用。
func knowledgeRuntimeCtx(searcher KnowledgeSearcher, injectTokens int) context.Context {
	return WithKnowledgeRuntime(context.Background(), KnowledgeRuntime{
		Searcher:     searcher,
		InjectTokens: injectTokens,
	})
}

// TestKnowledgeSearch_Conflicts 校验工具输出携带冲突字段与提示文案（冲突只作为数据下发）。
func TestKnowledgeSearch_Conflicts(t *testing.T) {
	s := &fakeKnowledgeSearcher{
		hits: []KnowledgeHit{
			{DocumentID: "d1", Content: "阈值 30s", Citation: 1},
			{DocumentID: "d2", Content: "阈值 60s", Citation: 2},
		},
		conflicts: []KnowledgeConflict{{CitationA: 1, CitationB: 2, Reason: "阈值 30s 与 60s 不一致"}},
	}
	out, err := knowledgeSearchTool.InvokableRun(knowledgeRuntimeCtx(s, 0), `{"query":"q"}`)
	if err != nil {
		t.Fatalf("InvokableRun error = %v", err)
	}
	var decoded struct {
		Conflicts []struct {
			Citations []int  `json:"citations"`
			Reason    string `json:"reason"`
		} `json:"conflicts"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("result is not valid JSON: %v", err)
	}
	if len(decoded.Conflicts) != 1 || len(decoded.Conflicts[0].Citations) != 2 ||
		decoded.Conflicts[0].Citations[0] != 1 || decoded.Conflicts[0].Citations[1] != 2 {
		t.Fatalf("conflicts = %+v, want the [1 2] pair", decoded.Conflicts)
	}
	if !strings.Contains(decoded.Message, "来源之间存在冲突") {
		t.Errorf("message = %q, want a conflict hint", decoded.Message)
	}
}

// TestRenderKnowledgeSearchResult_MatchesTool 校验工具输出与导出渲染函数逐字节一致，且度量元信息
// （注入条数、预算未注入条数、正文 token）与实际文本一致；注入按预算装填整块正文、不做单条截断；
// 结构化裁剪时标记 Trimmed。
func TestRenderKnowledgeSearchResult_MatchesTool(t *testing.T) {
	hits := []KnowledgeHit{
		{DocumentID: "d1", Title: "规则", ChunkIndex: 0, Content: strings.Repeat("长", 20), Score: 0.9, Citation: 1},
		{DocumentID: "d2", Title: "部署", ChunkIndex: 1, Content: "简短正文", Score: 0.5, Citation: 2},
	}
	s := &fakeKnowledgeSearcher{hits: hits}
	out, err := knowledgeSearchTool.InvokableRun(knowledgeRuntimeCtx(s, 20), `{"query":"q"}`)
	if err != nil {
		t.Fatalf("InvokableRun error = %v", err)
	}
	payload, err := RenderKnowledgeSearchResult(hits, nil, 20, 0)
	if err != nil {
		t.Fatalf("RenderKnowledgeSearchResult error = %v", err)
	}
	if out != payload.Text {
		t.Errorf("tool output and rendered text differ:\n tool=%q\n render=%q", out, payload.Text)
	}
	// 首条 20 token 正好装满预算，第二条装不下：注入 1 条、未注入 1 条
	if payload.Items != 1 || payload.OmittedItems != 1 || len(payload.Entries) != 1 {
		t.Errorf("items = %d / omitted = %d / entries = %d, want 1/1/1",
			payload.Items, payload.OmittedItems, len(payload.Entries))
	}
	if payload.Trimmed {
		t.Error("trimmed = true, want false without a byte budget")
	}
	if payload.Entries[0].ContentTokens == 0 {
		t.Errorf("content tokens = %+v, want positive per-entry tokens", payload.Entries)
	}
	if payload.Bytes != len(payload.Text) {
		t.Errorf("bytes = %d, want %d", payload.Bytes, len(payload.Text))
	}

	// 预算非正数表示不做预算装填：全部注入，且正文保持整块、没有任何截断
	all, err := RenderKnowledgeSearchResult(hits, nil, 0, 0)
	if err != nil {
		t.Fatalf("RenderKnowledgeSearchResult (no budget) error = %v", err)
	}
	if all.Items != len(hits) || all.OmittedItems != 0 {
		t.Fatalf("items = %d / omitted = %d, want %d/0", all.Items, all.OmittedItems, len(hits))
	}
	var decoded struct {
		Results []knowledgeSearchItem `json:"results"`
	}
	if err := json.Unmarshal([]byte(all.Text), &decoded); err != nil {
		t.Fatalf("payload is not decodable: %v", err)
	}
	for i, item := range decoded.Results {
		if item.Content != hits[i].Content {
			t.Errorf("item %d content = %q, want the whole chunk %q", i, item.Content, hits[i].Content)
		}
	}

	trimmed, err := RenderKnowledgeSearchResult(hits, nil, 0, 120)
	if err != nil {
		t.Fatalf("RenderKnowledgeSearchResult (budget) error = %v", err)
	}
	if !trimmed.Trimmed {
		t.Fatalf("trimmed = false, want structured trimming at a 120 byte budget (payload=%d bytes)", trimmed.Bytes)
	}
	if trimmed.Bytes > 120 {
		t.Errorf("bytes = %d, want <= 120 after structured trimming", trimmed.Bytes)
	}
	if trimmed.ContentTokens > trimmed.PayloadTokens {
		t.Errorf("content tokens = %d > payload tokens = %d, want the trimmed content bounded by the payload",
			trimmed.ContentTokens, trimmed.PayloadTokens)
	}
}

// TestRenderKnowledgeSearchResult_Conflicts 校验冲突只保留双方都被注入的条目、规范为升序 citation，
// 并在 message 中提示模型显式说明冲突；预算丢弃条目后对应冲突一并丢弃。
func TestRenderKnowledgeSearchResult_Conflicts(t *testing.T) {
	hits := []KnowledgeHit{
		{DocumentID: "d1", Content: "甲", Citation: 1},
		{DocumentID: "d2", Content: "乙", Citation: 2},
	}
	conflicts := []KnowledgeConflict{
		{CitationA: 2, CitationB: 1, Reason: "阈值 30s 与 60s 不一致"},
		{CitationA: 1, CitationB: 3, Reason: "未注入的条目"},
		{CitationA: 1, CitationB: 2, Reason: "重复对"},
	}
	payload, err := RenderKnowledgeSearchResult(hits, conflicts, 0, 0)
	if err != nil {
		t.Fatalf("RenderKnowledgeSearchResult error = %v", err)
	}
	if payload.Conflicts != 1 {
		t.Fatalf("payload conflicts = %d, want 1", payload.Conflicts)
	}
	var decoded struct {
		Conflicts []struct {
			Citations []int  `json:"citations"`
			Reason    string `json:"reason"`
		} `json:"conflicts"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(payload.Text), &decoded); err != nil {
		t.Fatalf("payload is not decodable: %v", err)
	}
	if len(decoded.Conflicts) != 1 || len(decoded.Conflicts[0].Citations) != 2 ||
		decoded.Conflicts[0].Citations[0] != 1 || decoded.Conflicts[0].Citations[1] != 2 {
		t.Fatalf("conflicts = %+v, want the [1 2] pair once", decoded.Conflicts)
	}
	if !strings.Contains(decoded.Message, "来源之间存在冲突") {
		t.Errorf("message = %q, want a conflict hint", decoded.Message)
	}

	// 预算只够注入首条时，第二条与它的冲突一并丢弃
	tight, err := RenderKnowledgeSearchResult(hits, conflicts, 1, 0)
	if err != nil {
		t.Fatalf("RenderKnowledgeSearchResult (tight budget) error = %v", err)
	}
	if tight.Conflicts != 0 {
		t.Errorf("tight budget conflicts = %d, want 0 after the peer was omitted", tight.Conflicts)
	}
	if strings.Contains(tight.Text, "来源之间存在冲突") {
		t.Errorf("tight payload = %q, want no conflict hint", tight.Text)
	}
}

// TestRenderKnowledgeSearchResult_KeepsFirstOversizedChunk 校验首条正文超过注入预算时仍整块注入
// （溢出以一个分块为界），其余条目计入未注入，而不是把首条截断。
func TestRenderKnowledgeSearchResult_KeepsFirstOversizedChunk(t *testing.T) {
	hits := []KnowledgeHit{
		{DocumentID: "d1", Content: strings.Repeat("长", 400)},
		{DocumentID: "d2", Content: "第二条"},
	}
	payload, err := RenderKnowledgeSearchResult(hits, nil, 100, 0)
	if err != nil {
		t.Fatalf("RenderKnowledgeSearchResult error = %v", err)
	}
	if payload.Items != 1 || payload.OmittedItems != 1 {
		t.Fatalf("items = %d / omitted = %d, want 1/1", payload.Items, payload.OmittedItems)
	}
	var decoded struct {
		Results []knowledgeSearchItem `json:"results"`
		Message string                `json:"message"`
	}
	if err := json.Unmarshal([]byte(payload.Text), &decoded); err != nil {
		t.Fatalf("payload is not decodable: %v", err)
	}
	if len(decoded.Results) != 1 || decoded.Results[0].Content != hits[0].Content {
		t.Errorf("results = %+v, want the first chunk injected whole", decoded.Results)
	}
	if !strings.Contains(decoded.Message, "因上下文预算未注入") {
		t.Errorf("message = %q, want a budget note", decoded.Message)
	}
}

func TestKnowledgeSearch_MissingRuntime(t *testing.T) {
	run := knowledgeSearchTool
	args := `{"query":"how to write a rule"}`

	if _, err := run.InvokableRun(context.Background(), args); err == nil {
		t.Fatal("no-runtime error = nil, want an English error")
	} else if !strings.Contains(err.Error(), "no knowledge runtime in context") {
		t.Errorf("no-runtime error = %q, want it to mention the missing runtime", err)
	}

	nilSearcher := knowledgeRuntimeCtx(nil, 0)
	if _, err := run.InvokableRun(nilSearcher, args); err == nil {
		t.Fatal("nil-searcher error = nil, want an English error")
	}
}

// TestKnowledgeSearch_EmptyQuery 覆盖 query 为空、全空白或缺失时被拒且不调用检索器。
func TestKnowledgeSearch_EmptyQuery(t *testing.T) {
	cases := map[string]string{
		"empty":      `{"query":""}`,
		"whitespace": `{"query":"   \t\n"}`,
		"missing":    `{}`,
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			s := &fakeKnowledgeSearcher{}
			if _, err := knowledgeSearchTool.InvokableRun(knowledgeRuntimeCtx(s, 0), args); err == nil {
				t.Fatal("error = nil, want a rejection")
			}
			if s.calls != 0 {
				t.Errorf("searcher calls = %d, want 0 (nothing searched)", s.calls)
			}
		})
	}
}

// TestKnowledgeSearch_Hits 覆盖命中映射：返回 JSON 可解出 results 的五个字段，且检索器收到的是
// trim 后的查询串。
func TestKnowledgeSearch_Hits(t *testing.T) {
	s := &fakeKnowledgeSearcher{hits: []KnowledgeHit{
		{DocumentID: "doc-1", Title: "规则编写", ChunkIndex: 2, Content: "先定义主体", Score: 0.875},
		{DocumentID: "doc-2", Title: "部署", ChunkIndex: 0, Content: "启动服务", Score: 0.5},
	}}
	out, err := knowledgeSearchTool.InvokableRun(knowledgeRuntimeCtx(s, 0), `{"query":"  how to write a rule  "}`)
	if err != nil {
		t.Fatalf("InvokableRun error = %v", err)
	}
	if s.calls != 1 {
		t.Fatalf("searcher calls = %d, want 1", s.calls)
	}
	if s.got[0] != "how to write a rule" {
		t.Errorf("searcher query = %q, want the trimmed query", s.got[0])
	}

	var decoded knowledgeSearchResult
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("result %q is not valid JSON: %v", out, err)
	}
	if len(decoded.Results) != 2 {
		t.Fatalf("results length = %d, want 2", len(decoded.Results))
	}
	want := knowledgeSearchItem{DocumentID: "doc-1", Title: "规则编写", ChunkIndex: 2, Content: "先定义主体", Score: 0.875}
	if decoded.Results[0] != want {
		t.Errorf("results[0] = %+v, want %+v", decoded.Results[0], want)
	}
	if decoded.Results[1].DocumentID != "doc-2" || decoded.Results[1].ChunkIndex != 0 {
		t.Errorf("results[1] = %+v, want doc-2 chunk 0", decoded.Results[1])
	}
}

// TestKnowledgeSearch_EmptyResult 覆盖无命中：返回合法 JSON、results 为非 nil 的空数组、message
// 非空且无错误。
func TestKnowledgeSearch_EmptyResult(t *testing.T) {
	s := &fakeKnowledgeSearcher{hits: nil}
	out, err := knowledgeSearchTool.InvokableRun(knowledgeRuntimeCtx(s, 0), `{"query":"nothing matches"}`)
	if err != nil {
		t.Fatalf("InvokableRun error = %v", err)
	}
	if !strings.Contains(out, `"results":[]`) {
		t.Errorf("result %q, want an empty JSON array (not null)", out)
	}
	var decoded knowledgeSearchResult
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("result %q is not valid JSON: %v", out, err)
	}
	if len(decoded.Results) != 0 {
		t.Errorf("results length = %d, want 0", len(decoded.Results))
	}
	if decoded.Message == "" {
		t.Errorf("message is empty, want an empty-result explanation")
	}
}

// TestKnowledgeSearch_NoSnippetTruncation 覆盖注入不再截断单条：预算小于正文时首条仍整块注入，
// content 不带 "..." 结尾（溢出以一个分块为界）。
func TestKnowledgeSearch_NoSnippetTruncation(t *testing.T) {
	long := "一二三四五六七八九十"
	search := func(limit int) knowledgeSearchResult {
		t.Helper()
		s := &fakeKnowledgeSearcher{hits: []KnowledgeHit{{DocumentID: "d", Content: long}}}
		out, err := knowledgeSearchTool.InvokableRun(knowledgeRuntimeCtx(s, limit), `{"query":"q"}`)
		if err != nil {
			t.Fatalf("InvokableRun(limit=%d) error = %v", limit, err)
		}
		var decoded knowledgeSearchResult
		if err := json.Unmarshal([]byte(out), &decoded); err != nil {
			t.Fatalf("result %q is not valid JSON: %v", out, err)
		}
		return decoded
	}

	for _, limit := range []int{3, 0} {
		got := search(limit)
		if len(got.Results) != 1 || got.Results[0].Content != long {
			t.Errorf("limit=%d results = %+v, want the whole chunk %q", limit, got.Results, long)
		}
	}
}

// TestKnowledgeSearch_LowConfidence 覆盖结果集低置信度标记：无命中或任一命中被上层标记时
// lowConfidence 为 true，正常命中时为 false（省略该字段）。
func TestKnowledgeSearch_LowConfidence(t *testing.T) {
	cases := []struct {
		name string
		hits []KnowledgeHit
		want bool
	}{
		{name: "no hits", hits: nil, want: true},
		{name: "hits below the threshold", hits: []KnowledgeHit{{DocumentID: "d", Content: "噪声", LowConfidence: true}}, want: true},
		{name: "normal hits", hits: []KnowledgeHit{{DocumentID: "d", Content: "可用依据"}}, want: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := &fakeKnowledgeSearcher{hits: c.hits}
			out, err := knowledgeSearchTool.InvokableRun(knowledgeRuntimeCtx(s, 0), `{"query":"q"}`)
			if err != nil {
				t.Fatalf("InvokableRun error = %v", err)
			}
			var decoded knowledgeSearchResult
			if err := json.Unmarshal([]byte(out), &decoded); err != nil {
				t.Fatalf("result %q is not valid JSON: %v", out, err)
			}
			if decoded.LowConfidence != c.want {
				t.Errorf("lowConfidence = %v, want %v (payload %s)", decoded.LowConfidence, c.want, out)
			}
			if !c.want && strings.Contains(out, "lowConfidence") {
				t.Errorf("result %q contains lowConfidence, want the field omitted for normal hits", out)
			}
			if c.want && decoded.Message == "" {
				t.Errorf("result %q has no message, want a retry hint for a low-confidence result", out)
			}
		})
	}
}

// TestKnowledgeSearch_BudgetOmission 覆盖预算装填：预算只够首条时，其余命中不注入并在 message
// 中告知模型，而不是把首条截短。
func TestKnowledgeSearch_BudgetOmission(t *testing.T) {
	hits := []KnowledgeHit{
		{DocumentID: "d1", Content: "一二三四五"},
		{DocumentID: "d2", Content: "六七八九十"},
	}
	s := &fakeKnowledgeSearcher{hits: hits}
	out, err := knowledgeSearchTool.InvokableRun(knowledgeRuntimeCtx(s, 5), `{"query":"q"}`)
	if err != nil {
		t.Fatalf("InvokableRun error = %v", err)
	}
	var decoded knowledgeSearchResult
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("result %q is not valid JSON: %v", out, err)
	}
	if len(decoded.Results) != 1 || decoded.Results[0].Content != hits[0].Content {
		t.Fatalf("results = %+v, want only the first whole chunk", decoded.Results)
	}
	if !strings.Contains(decoded.Message, "因上下文预算未注入") {
		t.Errorf("message = %q, want a budget note", decoded.Message)
	}
}

// TestKnowledgeSearch_Format 覆盖可选分区：合法分区透传给检索器，非法分区被拒且不触发检索。
func TestKnowledgeSearch_Format(t *testing.T) {
	s := &fakeKnowledgeSearcher{}
	tool := knowledgeSearchTool
	if _, err := tool.InvokableRun(knowledgeRuntimeCtx(s, 0), `{"query":"q","format":"native_api"}`); err != nil {
		t.Fatalf("InvokableRun(native_api) error = %v", err)
	}
	if len(s.formats) != 1 || s.formats[0] != docconv.FormatNativeApi {
		t.Errorf("searcher formats = %v, want [native_api]", s.formats)
	}
	if _, err := tool.InvokableRun(knowledgeRuntimeCtx(s, 0), `{"query":"q","format":"markdown"}`); err == nil ||
		!strings.Contains(err.Error(), "unsupported format") {
		t.Errorf("invalid format error = %v, want unsupported format", err)
	}
	if s.calls != 1 {
		t.Errorf("searcher calls = %d, want 1 (invalid format must not search)", s.calls)
	}
}

// TestKnowledgeSearch_Info 覆盖 Info：工具名为 knowledge_search；参数 schema 中 query 存在、类型
// 为 string 且必填；format 可选且枚举限定四类生成分区；不存在 tenant / docIDs / topK 之类越权入参。
func TestKnowledgeSearch_Info(t *testing.T) {
	info, err := knowledgeSearchTool.Info(context.Background())
	if err != nil {
		t.Fatalf("Info error = %v", err)
	}
	if info.Name != "knowledge_search" {
		t.Errorf("Info name = %q, want knowledge_search", info.Name)
	}
	js, err := info.ParamsOneOf.ToJSONSchema()
	if err != nil {
		t.Fatalf("ToJSONSchema error = %v", err)
	}
	query, ok := js.Properties.Get("query")
	if !ok || query.Type != string(schema.String) {
		t.Errorf("query property = %+v (present=%v), want a string", query, ok)
	}
	format, ok := js.Properties.Get("format")
	if !ok || format.Type != string(schema.String) {
		t.Errorf("format property = %+v (present=%v), want an optional string", format, ok)
	} else {
		got := make([]string, 0, len(format.Enum))
		for _, value := range format.Enum {
			if text, ok := value.(string); ok {
				got = append(got, text)
			}
		}
		if strings.Join(got, ",") != strings.Join(knowledgeSearchFormats, ",") {
			t.Errorf("format enum = %v, want %v", got, knowledgeSearchFormats)
		}
	}
	required := false
	for _, name := range js.Required {
		if name == "query" {
			required = true
		}
		if name == "format" {
			t.Errorf("format 不应为必填")
		}
	}
	if !required {
		t.Errorf("schema required = %v, want query required", js.Required)
	}
	for _, forbidden := range []string{"tenant", "docIDs", "topK", "top_k", "docs"} {
		if _, ok := js.Properties.Get(forbidden); ok {
			t.Errorf("property %q is present, want only query/format exposed", forbidden)
		}
	}
}

// TestKnowledgeSearch_ResultBudget 覆盖结果序列化自检：超预算时按条目结构化裁剪（保留 JSON
// 骨架与 truncated 标记），剩余条目的正文仍是完整原文而不是被截断的半篇；预算非正数或未超限时
// 原样返回且不带截断标记。
func TestKnowledgeSearch_ResultBudget(t *testing.T) {
	content := strings.Repeat("字段定义", 40)
	hits := make([]KnowledgeHit, 0, 6)
	for i := range 6 {
		hits = append(hits, KnowledgeHit{
			DocumentID: fmt.Sprintf("doc-%d", i),
			Title:      fmt.Sprintf("文档-%d", i),
			Content:    content,
			Citation:   i + 1,
		})
	}
	budgetCtx := func(budget int) context.Context {
		return WithKnowledgeRuntime(context.Background(), KnowledgeRuntime{
			Searcher:          &fakeKnowledgeSearcher{hits: hits},
			ResultBudgetBytes: budget,
		})
	}

	out, err := knowledgeSearchTool.InvokableRun(budgetCtx(900), `{"query":"q"}`)
	if err != nil {
		t.Fatalf("InvokableRun error = %v", err)
	}
	if !json.Valid([]byte(out)) {
		t.Fatalf("result %q is not valid JSON after trimming", out)
	}
	var decoded struct {
		Truncated bool                  `json:"truncated"`
		Results   []knowledgeSearchItem `json:"results"`
	}
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("result %q is not decodable: %v", out, err)
	}
	if !decoded.Truncated {
		t.Errorf("result %q has no truncated marker, want a structural trim", out)
	}
	if len(decoded.Results) == 0 || len(decoded.Results) >= len(hits) {
		t.Fatalf("results length = %d, want some but fewer than %d entries", len(decoded.Results), len(hits))
	}
	for _, item := range decoded.Results {
		if item.Content != content {
			t.Errorf("item content = %q, want the whole document (no mid-document truncation)", item.Content)
		}
	}

	// 预算非正数表示不自检：原样返回全部条目且不带截断标记
	untrimmed, err := knowledgeSearchTool.InvokableRun(budgetCtx(0), `{"query":"q"}`)
	if err != nil {
		t.Fatalf("InvokableRun error = %v", err)
	}
	if strings.Contains(untrimmed, `"truncated"`) {
		t.Errorf("result %q contains a truncated marker, want the payload untouched", untrimmed)
	}
}

// TestKnowledgeSearch_BuildResolves 覆盖 init 期登记生效：Build 可按名解析 knowledge_search 并
// 返回可用的 eino 工具。
func TestKnowledgeSearch_BuildResolves(t *testing.T) {
	built, err := Build(context.Background(), "knowledge_search", Deps{})
	if err != nil {
		t.Fatalf("Build(knowledge_search) error = %v", err)
	}
	info, err := built.Info(context.Background())
	if err != nil {
		t.Fatalf("built tool Info error = %v", err)
	}
	if info.Name != "knowledge_search" {
		t.Errorf("built tool name = %q, want knowledge_search", info.Name)
	}
}

// 仅用于确认假替身满足接口（编译期断言）。
var _ KnowledgeSearcher = (*fakeKnowledgeSearcher)(nil)
