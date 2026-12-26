// 本文件覆盖检索器按排序模式收敛的逻辑：路内 CAR 条数、并集精排宽度、空结果与降级行为，
// 全部用假对话模型，不依赖数据库与外部端点。
package knowledge

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// fakeRerankChat 记录最近一次重排提示词并返回预设序号数组。
type fakeRerankChat struct {
	// reply 预设的模型回复
	reply string
	// prompt 累计收到的全部消息正文
	prompt string
}

// Generate 实现 llmaccess.ChatGenerator 的非流式生成。
func (f *fakeRerankChat) Generate(_ context.Context, messages []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	var sb strings.Builder
	for _, message := range messages {
		if message != nil && message.Content != "" {
			sb.WriteString(message.Content)
			sb.WriteString("\n")
		}
	}
	f.prompt = sb.String()
	return schema.AssistantMessage(f.reply, nil), nil
}

// Stream 实现 llmaccess.ChatGenerator 的流式生成（重排用例不使用）。
func (f *fakeRerankChat) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, errors.New("stream is not used in rerank tests")
}

// rankingCands 构造四个按融合分降序排列的候选，块序号全为 0（与分块引用键一一对应）。
func rankingCands() []*retrieval.RetrievalResult {
	return []*retrieval.RetrievalResult{
		{DocumentID: "1", Title: "文档1", Content: "内容一", Score: 0.9},
		{DocumentID: "2", Title: "文档2", Content: "内容二", Score: 0.8},
		{DocumentID: "3", Title: "文档3", Content: "内容三", Score: 0.7},
		{DocumentID: "4", Title: "文档4", Content: "内容四", Score: 0.6},
	}
}

// gapCands 构造带明显断层的候选：前两条 0.9/0.88 与后两条 0.3/0.2 形成可分辨的两簇。
func gapCands() []*retrieval.RetrievalResult {
	return []*retrieval.RetrievalResult{
		{DocumentID: "1", Title: "文档1", Content: "内容一", Score: 0.9},
		{DocumentID: "2", Title: "文档2", Content: "内容二", Score: 0.88},
		{DocumentID: "3", Title: "文档3", Content: "内容三", Score: 0.3},
		{DocumentID: "4", Title: "文档4", Content: "内容四", Score: 0.2},
	}
}

// denseCands 构造分数密集、无断层的候选：簇间相对中心差 0.022 低于出厂下限 0.2。
func denseCands() []*retrieval.RetrievalResult {
	return []*retrieval.RetrievalResult{
		{DocumentID: "1", Title: "文档1", Content: "内容一", Score: 0.90},
		{DocumentID: "2", Title: "文档2", Content: "内容二", Score: 0.89},
		{DocumentID: "3", Title: "文档3", Content: "内容三", Score: 0.88},
		{DocumentID: "4", Title: "文档4", Content: "内容四", Score: 0.87},
	}
}

// plateauCands 构造 RRF 名次分平台：顶部四条几乎同分（0.0328~0.0326），用于回归「条数恒等于
// 上限」的问题场景。
func plateauCands() []*retrieval.RetrievalResult {
	return []*retrieval.RetrievalResult{
		{DocumentID: "1", Title: "文档1", Content: "内容一", Score: 0.0328},
		{DocumentID: "2", Title: "文档2", Content: "内容二", Score: 0.0327},
		{DocumentID: "3", Title: "文档3", Content: "内容三", Score: 0.0327},
		{DocumentID: "4", Title: "文档4", Content: "内容四", Score: 0.0326},
	}
}

// finalizeForTest 按生产口径（路内条数 → 条数与并集宽度）构造入参并调用 finalizeResults。
func finalizeForTest(ctx context.Context, r *Retriever, o *RetrieveOptions, cands []*retrieval.RetrievalResult, pathCounts ...int) ([]*retrieval.RetrievalResult, bool) {
	topK := r.resolveTopK(o, cands, pathCounts...)
	input := r.rerankInput(o, cands, topK)
	return r.finalizeResults(ctx, o, "q", cands, input, topK)
}

// TestFinalizeResultsRankingRRF 测试纯融合模式：按最终条数截断、不调用模型。
func TestFinalizeResultsRankingRRF(t *testing.T) {
	trace := &RetrieveTrace{}
	r := &Retriever{params: aitest.Params(t, nil)}
	got, _ := finalizeForTest(context.Background(), r, &RetrieveOptions{
		MaxTopK: 2, AdaptiveTopK: false, FineRerank: false, Trace: trace,
	}, rankingCands())
	if want := []string{"1", "2"}; !equalIDs(got, want) {
		t.Errorf("final results = %v, want %v", docIDsOf(got), want)
	}
	if trace.FineRerank || trace.TopK != 2 {
		t.Errorf("trace = %+v, want fineRerank=false and TopK=2", trace)
	}
	if !trace.RerankSkipped || trace.RerankCalls != 0 {
		t.Errorf("trace = %+v, want skipped without any model call", trace)
	}
}

// TestPathTopK 测试路内 CAR：在单路原始分上聚类，断层取高簇、连续分布按相对阈值回落。
func TestPathTopK(t *testing.T) {
	r := &Retriever{params: aitest.Params(t, nil)}
	o := &RetrieveOptions{MaxTopK: 10, AdaptiveTopK: true, AdaptiveScoreRatio: 0.5, AdaptiveMinClusterGap: 0.2}

	if got := r.pathTopK(o, gapCands()); got != 2 {
		t.Errorf("pathTopK(gap) = %d, want the high cluster 2", got)
	}
	if got := r.pathTopK(o, denseCands()); got != 4 {
		t.Errorf("pathTopK(dense) = %d, want the relative-threshold fallback 4", got)
	}
	if got := r.pathTopK(&RetrieveOptions{MaxTopK: 2, AdaptiveTopK: true, AdaptiveScoreRatio: 0.5, AdaptiveMinClusterGap: 0.2}, gapCands()); got != 2 {
		t.Errorf("pathTopK(capped) = %d, want clipped to MaxTopK 2", got)
	}
	if got := r.pathTopK(&RetrieveOptions{MaxTopK: 10, AdaptiveTopK: false}, gapCands()); got != 4 {
		t.Errorf("pathTopK(adaptive off) = %d, want min(MaxTopK, hits)=4", got)
	}
	if got := r.pathTopK(o, nil); got != 0 {
		t.Errorf("pathTopK(empty) = %d, want 0", got)
	}
	zeroScores := []*retrieval.RetrievalResult{{DocumentID: "1", Score: 0}}
	if got := r.pathTopK(o, zeroScores); got != 0 {
		t.Errorf("pathTopK(zero score) = %d, want 0", got)
	}

	// 断层下限参数改变分支选择：先校验参数解码后的下限进入检索选项，再校验分支选择
	// 出厂参数：ratio 0.8 / gap 0.5 经参数解码进入检索选项；下限调低到 0.01 后同一密集分改走
	// 高簇分支（2 条），锁定参数接线与分支选择
	decoded := r.retrieveOptions()
	if decoded.AdaptiveScoreRatio != 0.8 || decoded.AdaptiveMinClusterGap != 0.5 {
		t.Fatalf("retrieveOptions ratio/gap = %v/%v, want 0.8/0.5", decoded.AdaptiveScoreRatio, decoded.AdaptiveMinClusterGap)
	}
	o.AdaptiveMinClusterGap = 0.01
	if got := r.pathTopK(o, denseCands()); got != 2 {
		t.Errorf("pathTopK(gap=0.01) = %d, want 2 (高簇条数)", got)
	}
}

// TestResolveTopKFromPathCounts 测试最终条数取各路较大值，并按上限与候选数裁剪。
func TestResolveTopKFromPathCounts(t *testing.T) {
	r := &Retriever{params: aitest.Params(t, nil)}
	cands := rankingCands()

	cases := []struct {
		name       string
		maxTopK    int
		adaptive   bool
		counts     []int
		candidates int
		want       int
	}{
		{name: "取各路较大值", maxTopK: 10, adaptive: true, counts: []int{2, 3}, candidates: 4, want: 3},
		{name: "更深的一路命中更多", maxTopK: 10, adaptive: true, counts: []int{1, 5}, candidates: 4, want: 4},
		{name: "上限裁剪", maxTopK: 3, adaptive: true, counts: []int{1, 5}, candidates: 4, want: 3},
		{name: "单路启用", maxTopK: 10, adaptive: true, counts: []int{0, 2}, candidates: 4, want: 2},
		{name: "两路都无命中返回零", maxTopK: 10, adaptive: true, counts: []int{0, 0}, candidates: 4, want: 0},
		{name: "关闭自适应取上限", maxTopK: 3, adaptive: false, counts: []int{1, 1}, candidates: 4, want: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			o := &RetrieveOptions{MaxTopK: tc.maxTopK, AdaptiveTopK: tc.adaptive}
			if got := r.resolveTopK(o, cands[:tc.candidates], tc.counts...); got != tc.want {
				t.Errorf("resolveTopK(%v) = %d, want %d", tc.counts, got, tc.want)
			}
		})
	}
}

// TestRerankInputUnion 测试精排输入宽度：自适应开启取各路入选项的并集，关闭时保持 2×TopK。
func TestRerankInputUnion(t *testing.T) {
	r := &Retriever{params: aitest.Params(t, nil)}
	cands := rankingCands()
	vectorHits := []*retrieval.RetrievalResult{cands[0], cands[1], cands[2]}
	keywordHits := []*retrieval.RetrievalResult{cands[1], cands[2]}

	t.Run("并集替代固定 2×TopK", func(t *testing.T) {
		o := &RetrieveOptions{MaxTopK: 2, AdaptiveTopK: true}
		// 向量路取 2 条、关键词路取 2 条，并集为 {1,2,3}：宽度 3 而非 2×TopK=4
		input := r.rerankInput(o, cands, 2, selectionOf(vectorHits, 2), selectionOf(keywordHits, 2))
		if want := []string{"1", "2", "3"}; !equalIDs(input, want) {
			t.Errorf("rerankInput = %v, want the union %v", docIDsOf(input), want)
		}
	})

	t.Run("并集不足时按融合序补齐", func(t *testing.T) {
		o := &RetrieveOptions{MaxTopK: 2, AdaptiveTopK: true}
		// 只入选第 3 条：并集 1 条 < topK，按融合序补第 1 条
		input := r.rerankInput(o, cands, 2, selectionOf([]*retrieval.RetrievalResult{cands[2]}, 1))
		if len(input) != 2 || !equalIDs(input, []string{"3", "1"}) {
			t.Errorf("rerankInput = %v, want the union padded to topK in fusion order", docIDsOf(input))
		}
	})

	t.Run("关闭自适应保持 2×TopK 宽度", func(t *testing.T) {
		o := &RetrieveOptions{MaxTopK: 1, AdaptiveTopK: false}
		input := r.rerankInput(o, cands, 1, selectionOf(vectorHits, 1))
		if want := []string{"1", "2"}; !equalIDs(input, want) {
			t.Errorf("rerankInput = %v, want the 2xTopK window %v", docIDsOf(input), want)
		}
	})

	t.Run("条数为零时不构造输入", func(t *testing.T) {
		o := &RetrieveOptions{MaxTopK: 5, AdaptiveTopK: true}
		if input := r.rerankInput(o, cands, 0, selectionOf(vectorHits, 0)); input != nil {
			t.Errorf("rerankInput = %v, want nil when topK is zero", docIDsOf(input))
		}
	})
}

// TestFinalizeResultsPathCountsRegression 回归「RRF 名次分平台把条数钉在上限」的问题：顶部四条
// 几乎同分的融合序下，最终条数应仍由各路 CAR 决定，而不是退化到 MaxTopK。
func TestFinalizeResultsPathCountsRegression(t *testing.T) {
	trace := &RetrieveTrace{}
	r := &Retriever{params: aitest.Params(t, nil)}
	got, _ := finalizeForTest(context.Background(), r, &RetrieveOptions{
		MaxTopK: 5, AdaptiveTopK: true, AdaptiveScoreRatio: 0.5, AdaptiveMinClusterGap: 0.2,
		FineRerank: false, Trace: trace,
	}, plateauCands(), 2, 2)
	if want := []string{"1", "2"}; !equalIDs(got, want) {
		t.Errorf("final results = %v, want the path-level topK %v", docIDsOf(got), want)
	}
	if trace.TopK != 2 {
		t.Errorf("TopK = %d, want 2 from the path-level CAR", trace.TopK)
	}
}

// TestFinalizeResultsNoRelevantChunk 测试两路都没有可分辨切片时返回空且不调用模型。
func TestFinalizeResultsNoRelevantChunk(t *testing.T) {
	chat := &fakeRerankChat{reply: "[0]"}
	trace := &RetrieveTrace{}
	r := &Retriever{
		params:   aitest.Params(t, nil),
		resolver: func(models.Slot) (model.BaseChatModel, error) { return chat, nil },
	}
	noScores := []*retrieval.RetrievalResult{{DocumentID: "1", Content: "内容", Score: 0}}
	got, _ := finalizeForTest(context.Background(), r, &RetrieveOptions{
		MaxTopK: 10, AdaptiveTopK: true, AdaptiveScoreRatio: 0.5, AdaptiveMinClusterGap: 0.2,
		FineRerank: true, Trace: trace,
	}, noScores, 0, 0)
	if len(got) != 0 {
		t.Errorf("final results = %v, want empty", docIDsOf(got))
	}
	if trace.TopK != 0 || !trace.RerankSkipped || trace.RerankCalls != 0 {
		t.Errorf("trace = %+v, want TopK=0, skipped and no model call", trace)
	}
	if chat.prompt != "" {
		t.Errorf("prompt = %q, want the model not to be called", chat.prompt)
	}
}

// TestFinalizeResultsRankingLLM 测试精排宽度：关闭自适应时提示词覆盖前 2×TopK 条候选，输出 TopK 条。
func TestFinalizeResultsRankingLLM(t *testing.T) {
	chat := &fakeRerankChat{reply: "[3,2,1,0]"}
	trace := &RetrieveTrace{}
	r := &Retriever{
		params:   aitest.Params(t, nil),
		resolver: func(models.Slot) (model.BaseChatModel, error) { return chat, nil },
	}
	got, _ := finalizeForTest(context.Background(), r, &RetrieveOptions{
		MaxTopK: 2, AdaptiveTopK: false, FineRerank: true, Trace: trace,
	}, rankingCands())
	if want := []string{"4", "3"}; !equalIDs(got, want) {
		t.Fatalf("final results = %v, want %v", docIDsOf(got), want)
	}
	if got[0].Score != 0.6 {
		t.Errorf("score = %v, want the fusion score kept for LLM rerank", got[0].Score)
	}
	// 2×TopK=4：四个候选都进入提示词
	for _, title := range []string{"文档1", "文档2", "文档3", "文档4"} {
		if !strings.Contains(chat.prompt, title) {
			t.Errorf("prompt = %q, want all 2xTopK candidates listed", chat.prompt)
		}
	}
	if trace.RerankCalls != 1 || trace.TopK != 2 {
		t.Errorf("trace = %+v, want one LLM call and TopK=2", trace)
	}
}

// TestFinalizeResultsLLMWidthLimits 测试关闭自适应时精排宽度不超过候选数，且只覆盖前 2×TopK 条。
func TestFinalizeResultsLLMWidthLimits(t *testing.T) {
	chat := &fakeRerankChat{reply: "[0,1]"}
	trace := &RetrieveTrace{}
	r := &Retriever{
		params:   aitest.Params(t, nil),
		resolver: func(models.Slot) (model.BaseChatModel, error) { return chat, nil },
	}
	// TopK=1 → 宽度 2，只有前两条进入提示词
	got, _ := finalizeForTest(context.Background(), r, &RetrieveOptions{
		MaxTopK: 1, AdaptiveTopK: false, FineRerank: true, Trace: trace,
	}, rankingCands())
	if want := []string{"1"}; !equalIDs(got, want) {
		t.Fatalf("final results = %v, want %v", docIDsOf(got), want)
	}
	if !strings.Contains(chat.prompt, "文档1") || !strings.Contains(chat.prompt, "文档2") {
		t.Errorf("prompt = %q, want the 2xTopK window listed", chat.prompt)
	}
	if strings.Contains(chat.prompt, "文档3") || strings.Contains(chat.prompt, "文档4") {
		t.Errorf("prompt = %q, want candidates outside the 2xTopK window excluded", chat.prompt)
	}
}

// TestFinalizeResultsRankingDegradations 测试档位缺失、调用失败的降级，以及未指定模式时的默认行为。
func TestFinalizeResultsRankingDegradations(t *testing.T) {
	t.Run("未注入 resolver 时跳过重排并保留融合序", func(t *testing.T) {
		trace := &RetrieveTrace{}
		r := &Retriever{params: aitest.Params(t, nil)}
		got, _ := finalizeForTest(context.Background(), r, &RetrieveOptions{
			MaxTopK: 2, AdaptiveTopK: false, FineRerank: true, Trace: trace,
		}, rankingCands())
		if want := []string{"1", "2"}; !equalIDs(got, want) {
			t.Errorf("final results = %v, want %v", docIDsOf(got), want)
		}
		if !trace.RerankSkipped || trace.RerankFallback {
			t.Errorf("trace = %+v, want skipped but not a fallback", trace)
		}
	})

	t.Run("重排档位解析失败时回落融合序", func(t *testing.T) {
		trace := &RetrieveTrace{}
		r := &Retriever{
			params: aitest.Params(t, nil),
			resolver: func(models.Slot) (model.BaseChatModel, error) {
				return nil, errors.New("ai: no chat model resolved for slot \"flash\"")
			},
		}
		got, _ := finalizeForTest(context.Background(), r, &RetrieveOptions{
			MaxTopK: 2, AdaptiveTopK: false, FineRerank: true, Trace: trace,
		}, rankingCands())
		if want := []string{"1", "2"}; !equalIDs(got, want) {
			t.Errorf("final results = %v, want %v", docIDsOf(got), want)
		}
		if !trace.RerankFallback {
			t.Errorf("trace = %+v, want a recorded fallback", trace)
		}
	})

	t.Run("开启精细重排时按模型顺序返回", func(t *testing.T) {
		chat := &fakeRerankChat{reply: "[3,2,1,0]"}
		trace := &RetrieveTrace{}
		r := &Retriever{
			params:   aitest.Params(t, nil),
			resolver: func(models.Slot) (model.BaseChatModel, error) { return chat, nil },
		}
		got, _ := finalizeForTest(context.Background(), r, &RetrieveOptions{
			MaxTopK: 2, AdaptiveTopK: false, FineRerank: true, Trace: trace,
		}, rankingCands())
		if want := []string{"4", "3"}; !equalIDs(got, want) {
			t.Errorf("final results = %v, want %v", docIDsOf(got), want)
		}
		if !trace.FineRerank {
			t.Errorf("trace = %+v, want fineRerank=true", trace)
		}
	})
}

// TestRerankMaxTokens 测试重排回复的 token 预算：按候选条数线性增长、含冲突 JSON 的固定额度，
// 并有最小下限。
func TestRerankMaxTokens(t *testing.T) {
	cases := map[int]int{
		0:   32,
		1:   246,
		5:   270,
		6:   276,
		10:  300,
		100: 840,
	}
	for candidates, want := range cases {
		if got := rerankMaxTokens(candidates); got != want {
			t.Errorf("rerankMaxTokens(%d) = %d, want %d", candidates, got, want)
		}
	}
}

// TestRerankConflicts 测试冲突换算：只保留双方都在最终 topK 内的冲突，且理由被压平。
func TestRerankConflicts(t *testing.T) {
	chat := &fakeRerankChat{reply: `{"order":[1,0,2],"conflicts":[
		{"indices":[1,0],"reason":" 阈值 30s 与 60s 不一致 "},
		{"indices":[0,2],"reason":"超出最终 topK"}]}`}
	r := &Retriever{
		params:   aitest.Params(t, nil),
		resolver: func(models.Slot) (model.BaseChatModel, error) { return chat, nil },
	}
	cands := []*retrieval.RetrievalResult{
		{DocumentID: "d0", TenantName: "t", ChunkIndex: 0},
		{DocumentID: "d1", TenantName: "t", ChunkIndex: 1},
		{DocumentID: "d2", TenantName: "t", ChunkIndex: 2},
	}
	trace := &RetrieveTrace{}
	ranked, conflicts, err := r.rerank(context.Background(), chat, "q", cands, 2, trace)
	if err != nil {
		t.Fatalf("rerank() error = %v", err)
	}
	if len(ranked) != 2 || ranked[0].DocumentID != "d1" {
		t.Fatalf("ranked = %v, want the top2 order [d1 d0]", docIDsOf(ranked))
	}
	if len(conflicts) != 1 {
		t.Fatalf("conflicts = %+v, want only the pair inside topK", conflicts)
	}
	if conflicts[0].A.DocumentID != "d0" || conflicts[0].B.DocumentID != "d1" {
		t.Errorf("conflict = %+v, want the d0/d1 pair normalized", conflicts[0])
	}
	if conflicts[0].Reason != "阈值 30s 与 60s 不一致" {
		t.Errorf("reason = %q, want the flattened reason", conflicts[0].Reason)
	}
	if trace.RerankConflicts != 1 {
		t.Errorf("trace.RerankConflicts = %d, want 1", trace.RerankConflicts)
	}
}

// TestFinalizeResultsWritesConflictReport 测试重排冲突经 finalizeResults 写入调用方注入的
// RetrieveReport，并同步 trace 计数。
func TestFinalizeResultsWritesConflictReport(t *testing.T) {
	chat := &fakeRerankChat{reply: `{"order":[0,1],"conflicts":[{"indices":[0,1],"reason":"数值矛盾"}]}`}
	r := &Retriever{
		params:   aitest.Params(t, nil),
		resolver: func(models.Slot) (model.BaseChatModel, error) { return chat, nil },
	}
	report := &RetrieveReport{}
	trace := &RetrieveTrace{}
	got, _ := finalizeForTest(context.Background(), r, &RetrieveOptions{
		MaxTopK: 2, AdaptiveTopK: false, FineRerank: true, Trace: trace, report: report,
	}, fusionCands())
	if len(got) != 2 {
		t.Fatalf("final = %v, want 2 results", docIDsOf(got))
	}
	if len(report.Conflicts) != 1 || report.Conflicts[0].Reason != "数值矛盾" {
		t.Errorf("report conflicts = %+v, want the rerank conflict", report.Conflicts)
	}
	if trace.RerankConflicts != 1 {
		t.Errorf("trace.RerankConflicts = %d, want 1", trace.RerankConflicts)
	}
}

// equalIDs 比较检索结果文档 ID 序列与期望序列是否一致。
func equalIDs(results []*retrieval.RetrievalResult, want []string) bool {
	got := docIDsOf(results)
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
