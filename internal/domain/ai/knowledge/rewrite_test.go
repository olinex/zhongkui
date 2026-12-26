// 本文件覆盖查询改写：变体解析与过滤、开关关闭不调模型、失败/超时回落原查询、超长查询跳过。

package knowledge

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/models"
	"zhongkuisec.com/zhongkui/internal/tooling/aitest"
)

// TestParseRewriteVariants 校验变体解析：接受 JSON 数组与代码围栏，过滤空串 / 超长 / 重复项，
// 按上限截断，并始终把原查询放在第一位。
func TestParseRewriteVariants(t *testing.T) {
	long := strings.Repeat("长", rewriteMaxVariantRunes+1)
	cases := []struct {
		name    string
		content string
		limit   int
		want    []string
		wantErr bool
	}{
		{
			name:    "正常数组",
			content: `["违约金 计算 方式","违约金如何计算"]`,
			limit:   3,
			want:    []string{"违约金怎么算", "违约金 计算 方式", "违约金如何计算"},
		},
		{
			name:    "代码围栏",
			content: "```json\n[\"变体一\"]\n```",
			limit:   2,
			want:    []string{"违约金怎么算", "变体一"},
		},
		{
			name:    "过滤空串超长重复与原查询",
			content: `["  ","违约金怎么算","` + long + `"," 变体二 ","变体二"]`,
			limit:   4,
			want:    []string{"违约金怎么算", "变体二"},
		},
		{
			name:    "按上限截断",
			content: `["一","二","三"]`,
			limit:   2,
			want:    []string{"违约金怎么算", "一"},
		},
		{
			name:    "非数组",
			content: `{"query":"x"}`,
			limit:   2,
			wantErr: true,
		},
		{
			name:    "空回复",
			content: "  ",
			limit:   2,
			wantErr: true,
		},
		{
			name:    "没有有效变体",
			content: `["","违约金怎么算"]`,
			limit:   2,
			wantErr: true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseRewriteVariants(c.content, "违约金怎么算", c.limit)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parseRewriteVariants() error = nil, want an error (got %v)", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseRewriteVariants() error = %v", err)
			}
			if len(got) != len(c.want) {
				t.Fatalf("variants = %v, want %v", got, c.want)
			}
			for i := range c.want {
				if got[i] != c.want[i] {
					t.Errorf("variants[%d] = %q, want %q", i, got[i], c.want[i])
				}
			}
		})
	}
}

// blockingChat 是永远等待 ctx 结束的对话客户端，用于验证改写的超时回落。
type blockingChat struct{}

// Generate 阻塞到 ctx 超时并返回该错误。
func (blockingChat) Generate(ctx context.Context, _ []*schema.Message, _ ...model.Option) (*schema.Message, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// Stream 在改写用例中不使用。
func (blockingChat) Stream(context.Context, []*schema.Message, ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return nil, context.Canceled
}

// rewriteRetriever 构造只带参数与 resolver 的检索器，供改写用例复用。
func rewriteRetriever(t *testing.T, chat model.BaseChatModel, overrides map[string]string) *Retriever {
	t.Helper()
	r := &Retriever{
		params: aitest.Params(t, overrides),
	}
	if chat != nil {
		r.resolver = func(models.Slot) (model.BaseChatModel, error) { return chat, nil }
	}
	return r
}

// TestRewriteQueries_Success 校验改写成功时原查询在首位、变体数受上限约束，并记录观测与用量。
func TestRewriteQueries_Success(t *testing.T) {
	chat := &fakeRerankChat{reply: `["违约金 计算方法","违约金怎么计算"]`}
	r := rewriteRetriever(t, chat, nil)
	trace := &RetrieveTrace{}
	out := r.rewriteQueries(context.Background(), &RetrieveOptions{QueryRewrite: true, QueryRewriteVariants: 2},
		"违约金怎么算", trace)
	if out.skipped || out.fallback {
		t.Fatalf("outcome = %+v, want a successful rewrite", out)
	}
	if len(out.variants) != 2 || out.variants[0] != "违约金怎么算" || out.variants[1] != "违约金 计算方法" {
		t.Fatalf("variants = %v, want the original query plus the first rewrite", out.variants)
	}
	if trace.RewriteVariants != 2 || trace.RewriteSkipped || trace.RewriteFallback {
		t.Errorf("trace = %+v, want 2 variants without skip/fallback", trace)
	}
	if trace.RewritePromptTokens == 0 || trace.RewriteCompletionTokens == 0 || !trace.RewriteTokensEstimated {
		t.Errorf("trace = %+v, want estimated token usage recorded", trace)
	}
	if !strings.Contains(chat.prompt, `"query"`) || !strings.Contains(chat.prompt, "违约金怎么算") {
		t.Errorf("prompt = %q, want the query passed as a JSON data segment", chat.prompt)
	}
	if !strings.Contains(chat.prompt, `"maxVariants":1`) {
		t.Errorf("prompt = %q, want the variant limit derived from the config (2 total → 1 extra)", chat.prompt)
	}
}

// TestRewriteQueries_MaxVariantsFollowsConfig 校验变体上限随配置变化：允许 4 条时模型最多输出 3 条。
func TestRewriteQueries_MaxVariantsFollowsConfig(t *testing.T) {
	chat := &fakeRerankChat{reply: `["一","二","三","四"]`}
	r := rewriteRetriever(t, chat, map[string]string{"retrieval.queryRewriteVariants": "4"})
	out := r.rewriteQueries(context.Background(), &RetrieveOptions{QueryRewrite: true, QueryRewriteVariants: 4}, "查询", nil)
	if len(out.variants) != 4 {
		t.Fatalf("variants = %v, want the original plus 3 rewrites", out.variants)
	}
	if !strings.Contains(chat.prompt, `"maxVariants":3`) {
		t.Errorf("prompt = %q, want maxVariants=3 for a 4-variant config", chat.prompt)
	}
}

// TestRewriteQueries_Disabled 校验关闭改写时不发起模型调用，并按跳过记录。
func TestRewriteQueries_Disabled(t *testing.T) {
	chat := &fakeRerankChat{reply: `["变体"]`}
	r := rewriteRetriever(t, chat, nil)
	trace := &RetrieveTrace{}
	out := r.rewriteQueries(context.Background(), &RetrieveOptions{QueryRewrite: false, QueryRewriteVariants: 2},
		"查询", trace)
	if !out.skipped || len(out.variants) != 1 || out.variants[0] != "查询" {
		t.Fatalf("outcome = %+v, want the original query only and skipped", out)
	}
	if chat.prompt != "" {
		t.Errorf("prompt = %q, want no model call when rewrite is disabled", chat.prompt)
	}
	if !trace.RewriteSkipped {
		t.Errorf("trace = %+v, want RewriteSkipped", trace)
	}
}

// TestRewriteQueries_OversizedQuerySkipped 校验超长查询直接跳过改写，不送模型。
func TestRewriteQueries_OversizedQuerySkipped(t *testing.T) {
	chat := &fakeRerankChat{reply: `["变体"]`}
	r := rewriteRetriever(t, chat, nil)
	query := strings.Repeat("长", rewriteMaxQueryRunes+1)
	out := r.rewriteQueries(context.Background(), &RetrieveOptions{QueryRewrite: true, QueryRewriteVariants: 2}, query, nil)
	if !out.skipped || len(out.variants) != 1 || out.variants[0] != query {
		t.Fatalf("outcome = %+v, want the original query only and skipped", out)
	}
	if chat.prompt != "" {
		t.Errorf("prompt = %q, want no model call for an oversized query", chat.prompt)
	}
}

// TestRewriteQueries_InvalidReplyFallsBack 校验回复不可解析时回落原查询并标记。
func TestRewriteQueries_InvalidReplyFallsBack(t *testing.T) {
	chat := &fakeRerankChat{reply: "not a json array"}
	r := rewriteRetriever(t, chat, nil)
	trace := &RetrieveTrace{}
	out := r.rewriteQueries(context.Background(), &RetrieveOptions{QueryRewrite: true, QueryRewriteVariants: 2},
		"查询", trace)
	if !out.fallback || len(out.variants) != 1 || out.variants[0] != "查询" {
		t.Fatalf("outcome = %+v, want a fallback to the original query", out)
	}
	if !trace.RewriteFallback {
		t.Errorf("trace = %+v, want RewriteFallback", trace)
	}
}

// TestRewriteQueries_TimeoutFallsBack 校验改写超时回落原查询。
func TestRewriteQueries_TimeoutFallsBack(t *testing.T) {
	r := rewriteRetriever(t, blockingChat{}, map[string]string{"retrieval.queryRewriteTimeoutMs": "5"})
	trace := &RetrieveTrace{}
	out := r.rewriteQueries(context.Background(), &RetrieveOptions{QueryRewrite: true, QueryRewriteVariants: 2},
		"查询", trace)
	if !out.fallback || len(out.variants) != 1 {
		t.Fatalf("outcome = %+v, want a timeout fallback", out)
	}
	if !trace.RewriteFallback {
		t.Errorf("trace = %+v, want RewriteFallback", trace)
	}
	if out.elapsedMs <= 0 || out.elapsedMs > float64(5*time.Second.Milliseconds()) {
		t.Errorf("elapsedMs = %v, want a bounded call duration", out.elapsedMs)
	}
}

// TestRewriteQueries_NoResolverFallsBack 校验未注入 resolver（档位不可用）时回落原查询。
func TestRewriteQueries_NoResolverFallsBack(t *testing.T) {
	r := rewriteRetriever(t, nil, nil)
	trace := &RetrieveTrace{}
	out := r.rewriteQueries(context.Background(), &RetrieveOptions{QueryRewrite: true, QueryRewriteVariants: 2},
		"查询", trace)
	if !out.fallback || len(out.variants) != 1 || out.variants[0] != "查询" {
		t.Fatalf("outcome = %+v, want a fallback when the slot is unavailable", out)
	}
	if !trace.RewriteFallback {
		t.Errorf("trace = %+v, want RewriteFallback", trace)
	}
}
