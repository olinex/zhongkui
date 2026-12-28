package knowledge

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// TestPromptBuildersCarryNoTemplateResidue 校验各用户消息构造器在完整数据下不留未渲染变量：
// 出现 <no value> 或模板语法残留即说明模板变量漏传。
func TestPromptBuildersCarryNoTemplateResidue(t *testing.T) {
	ctx := context.Background()
	results := []retrieval.RetrievalResult{{Title: "A", Content: "alpha"}}
	ev := &DryRunEvaluation{
		Answer:         "answer",
		Metrics:        DryRunMetrics{ContextPrecision: 0.5, Faithfulness: 1, AnswerRelevance: 0.8, ContextUtilization: 0.25},
		RelevantCount:  1,
		TotalChunks:    1,
		ChunkJudgments: []ChunkJudgment{{Index: 0, Relevant: true, Score: 0.9}},
		Warnings:       []string{"degraded"},
	}
	opts := RetrieveOptions{
		MaxTopK: 5, Candidates: 10, Fusion: "rrf",
		Weights: retrieval.FusionWeights{Vector: 0.6, Keyword: 0.4},
	}
	params := aitest.Params(t, nil)
	candidates := []*retrieval.RetrievalResult{{Title: "A", Content: "alpha"}}
	builders := []struct {
		// name 构造器名
		name string
		// build 构造一条模板消息
		build func() (*schema.Message, error)
	}{
		{"eval chunk", func() (*schema.Message, error) { return buildEvalChunkPrompt(ctx, "q", results, 100) }},
		{"claims", func() (*schema.Message, error) { return buildClaimsPrompt(ctx, "answer", results, 100) }},
		{"reverse questions", func() (*schema.Message, error) { return buildReverseQuestionsPrompt(ctx, "answer") }},
		{"rerank", func() (*schema.Message, error) { return buildRerankPrompt(ctx, "q", candidates, 100, 3) }},
		{"suggestions", func() (*schema.Message, error) { return buildSuggestionsPrompt(ctx, "q", ev, results, opts, 100) }},
		{"suggestions system", func() (*schema.Message, error) { return suggestionsSystemPrompt(ctx, params, "zh-CN") }},
		{"rerank system", func() (*schema.Message, error) { return rerankSystemPrompt(ctx, params) }},
		{"rewrite system", func() (*schema.Message, error) { return queryRewriteSystemPrompt(ctx, params) }},
		{"eval answer system", func() (*schema.Message, error) {
			return evalSystemPrompt(ctx, string(params.Get().Eval.AnswerSystemPrompt), evalAnswerFewShot, "")
		}},
		{"eval claims system", func() (*schema.Message, error) {
			return evalSystemPrompt(ctx, string(params.Get().Eval.ClaimsSystemPrompt), evalClaimsFewShot, evalClaimsConflictHint)
		}},
	}
	for _, builder := range builders {
		message, err := builder.build()
		if err != nil {
			t.Fatalf("%s render error = %v", builder.name, err)
		}
		for _, token := range []string{"<no value>", "{{", "}}"} {
			if strings.Contains(message.Content, token) {
				t.Errorf("%s carries the template residue %q: %q", builder.name, token, message.Content)
			}
		}
	}
}

// TestPromptTemplates_ChunkAndClaims 校验分块/声明/反推提示词模板的变量注入。
func TestPromptTemplates_ChunkAndClaims(t *testing.T) {
	ctx := context.Background()
	results := []retrieval.RetrievalResult{
		{Title: "A", Content: "alpha"},
		{Title: "B", Content: "beta"},
	}
	chunkMessage, err := buildEvalChunkPrompt(ctx, "q", results, 100)
	if err != nil {
		t.Fatalf("buildEvalChunkPrompt() error = %v", err)
	}
	for _, want := range []string{"查询：q", "上下文分块：", "[0] A", "alpha", "[1] B", "beta"} {
		if !strings.Contains(chunkMessage.Content, want) {
			t.Errorf("chunk prompt missing %q: %q", want, chunkMessage.Content)
		}
	}
	claimsMessage, err := buildClaimsPrompt(ctx, "answer", results, 100)
	if err != nil {
		t.Fatalf("buildClaimsPrompt() error = %v", err)
	}
	for _, want := range []string{"回答：\nanswer", "[0] A", "[1] B"} {
		if !strings.Contains(claimsMessage.Content, want) {
			t.Errorf("claims prompt missing %q: %q", want, claimsMessage.Content)
		}
	}
	reverseMessage, err := buildReverseQuestionsPrompt(ctx, "answer")
	if err != nil {
		t.Fatalf("buildReverseQuestionsPrompt() error = %v", err)
	}
	if reverseMessage.Content != "回答：\nanswer" {
		t.Errorf("reverse prompt = %q, want %q", reverseMessage.Content, "回答：\nanswer")
	}
}

// TestPromptTemplates_Suggestions 校验改进建议提示词模板：生效参数、回答、指标、带判定/未判定
// 的分块与告警均由变量注入。
func TestPromptTemplates_Suggestions(t *testing.T) {
	ctx := context.Background()
	results := []retrieval.RetrievalResult{
		{Title: "A", Content: "alpha"},
		{Title: "B", Content: "beta"},
	}
	ev := &DryRunEvaluation{
		Answer:         "final answer",
		Metrics:        DryRunMetrics{ContextPrecision: 0.5, Faithfulness: 1, AnswerRelevance: 0.8, ContextUtilization: 0.25},
		RelevantCount:  1,
		TotalChunks:    2,
		ChunkJudgments: []ChunkJudgment{{Index: 0, Relevant: true, Score: 0.9}},
		Warnings:       []string{"first warning", "second warning"},
	}
	opts := RetrieveOptions{
		MaxTopK: 5, Candidates: 30, Fusion: "rrf",
		Weights: retrieval.FusionWeights{Vector: 0.6, Keyword: 0.4},
	}
	message, err := buildSuggestionsPrompt(ctx, "query", ev, results, opts, 100)
	if err != nil {
		t.Fatalf("buildSuggestionsPrompt() error = %v", err)
	}
	for _, want := range []string{
		"查询：query",
		"建议条数上限：5",
		"maxTopK=5, adaptiveTopK=false, adaptiveScoreRatio=0, adaptiveMinClusterGap=0, candidates=30, fusion=rrf, fineRerank=false, weightVector=0.6, weightKeyword=0.4",
		"回答：\nfinal answer",
		"contextPrecision=0.5, faithfulness=1, answerRelevance=0.8, contextUtilization=0.25, relevantChunks=1/2",
		"[0] A（relevant=true, score=0.9）",
		"[1] B（未评判）",
		"告警：\n- first warning\n- second warning",
	} {
		if !strings.Contains(message.Content, want) {
			t.Errorf("suggestions prompt missing %q: %q", want, message.Content)
		}
	}

	// 回答缺失时模板切换到「生成失败」文案。
	failed := &DryRunEvaluation{TotalChunks: 2}
	message, err = buildSuggestionsPrompt(ctx, "query", failed, results, opts, 100)
	if err != nil {
		t.Fatalf("buildSuggestionsPrompt(no answer) error = %v", err)
	}
	if !strings.Contains(message.Content, "回答：（生成失败，未产出回答）") {
		t.Errorf("suggestions prompt missing the failure text: %q", message.Content)
	}
}

// TestSystemPromptsCarryOptimizationSections 校验各环节系统提示都带上了示例段与输出前自检段，
// 且重排与判定环节另有冲突处理段：这些段落由代码侧固定维护，缺失即说明模板被改坏。
func TestSystemPromptsCarryOptimizationSections(t *testing.T) {
	ctx := context.Background()
	params := aitest.Params(t, nil)
	cases := []struct {
		// name 环节名
		name string
		// build 构造系统提示
		build func() (string, error)
		// wants 必须出现的固定段落
		wants []string
	}{
		{
			name:  "rerank",
			build: func() (string, error) { return systemText(rerankSystemPrompt(ctx, params)) },
			wants: []string{rerankFewShot, rerankConflictHint, rerankSelfCheckHint},
		},
		{
			name:  "query rewrite",
			build: func() (string, error) { return systemText(queryRewriteSystemPrompt(ctx, params)) },
			wants: []string{queryRewriteFewShot, queryRewriteSelfCheckHint},
		},
		{
			name: "chunk relevance",
			build: func() (string, error) {
				return systemText(evalSystemPrompt(ctx, string(params.Get().Eval.ChunkRelevanceSystemPrompt), evalChunkRelevanceFewShot, evalChunkRelevanceConflictHint))
			},
			wants: []string{evalChunkRelevanceFewShot, evalChunkRelevanceConflictHint, evalSelfCheckHint},
		},
		{
			name: "claims",
			build: func() (string, error) {
				return systemText(evalSystemPrompt(ctx, string(params.Get().Eval.ClaimsSystemPrompt), evalClaimsFewShot, evalClaimsConflictHint))
			},
			wants: []string{evalClaimsFewShot, evalClaimsConflictHint, evalSelfCheckHint},
		},
		{
			name: "reverse questions",
			build: func() (string, error) {
				return systemText(evalSystemPrompt(ctx, string(params.Get().Eval.ReverseQuestionsSystemPrompt), evalReverseQuestionsFewShot, ""))
			},
			wants: []string{evalReverseQuestionsFewShot, evalSelfCheckHint},
		},
		{
			name:  "suggestions",
			build: func() (string, error) { return systemText(suggestionsSystemPrompt(ctx, params, "zh-CN")) },
			wants: []string{suggestionsFewShot, suggestionsSelfCheckHint, "zh-CN"},
		},
	}
	for _, c := range cases {
		content, err := c.build()
		if err != nil {
			t.Fatalf("%s system prompt error = %v", c.name, err)
		}
		for _, want := range c.wants {
			if !strings.Contains(content, want) {
				t.Errorf("%s system prompt misses the fixed section %q", c.name, want)
			}
		}
	}
}

// systemText 取出系统消息正文，便于断言固定段落。
func systemText(message *schema.Message, err error) (string, error) {
	if err != nil {
		return "", err
	}
	return message.Content, nil
}

// TestPromptTemplates_Rerank 校验重排提示词模板：查询与候选块均按序号注入。
func TestPromptTemplates_Rerank(t *testing.T) {
	candidates := []*retrieval.RetrievalResult{
		{Title: "A", Content: "alpha"},
		{Title: "B", Content: "beta"},
	}
	message, err := buildRerankPrompt(context.Background(), "query", candidates, 100, 5)
	if err != nil {
		t.Fatalf("buildRerankPrompt() error = %v", err)
	}
	for _, want := range []string{"查询：query", "最终选取条数：5", "冲突条数上限：3", "理由长度上限：120 字", "候选分块：", "[0] A", "[1] B", "alpha", "beta"} {
		if !strings.Contains(message.Content, want) {
			t.Errorf("rerank prompt missing %q: %q", want, message.Content)
		}
	}
}
