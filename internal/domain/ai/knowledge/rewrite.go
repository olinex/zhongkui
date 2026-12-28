// 本文件承载检索前的查询改写：用 flash 档位把一次查询扩成少量变体，供多查询召回融合；所有失败
// 路径都回落为「仅原查询」，检索本身不失败。改写只使用查询文本，不读取任何租户数据或文档内容。
package knowledge

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/validator"
)

// 查询改写的长度与用量约束。
const (
	// rewriteMaxQueryRunes 允许送进改写模型的查询长度上限（rune）：超长查询直接跳过改写，
	// 避免把整段文本当作查询发给模型
	rewriteMaxQueryRunes = 1000
	// rewriteMaxVariantRunes 单条变体的长度上限（rune）：超出视为无效变体
	rewriteMaxVariantRunes = 200
	// rewriteMinOutputTokens 改写回复的最小 token 预算
	rewriteMinOutputTokens = 64
	// rewriteTokensPerVariant 每个变体在回复里占用的 token 预算：查询文本加 JSON 引号与分隔符
	rewriteTokensPerVariant = 96
)

// rewriteOutcome 是一次查询改写的执行结果：variants 始终以原查询开头，失败时只含原查询。
type rewriteOutcome struct {
	// variants 生效的查询变体（原查询在第一位）
	variants []string
	// skipped 本次未尝试改写（开关关闭、变体上限为 1 或查询过长）
	skipped bool
	// fallback 尝试改写但失败或没有产出有效变体，已回落到原查询
	fallback bool
	// promptTokens 改写提示词 token 用量
	promptTokens int
	// completionTokens 改写回复 token 用量
	completionTokens int
	// estimated 用量是否为本地估算（模型未回传 usage）
	estimated bool
	// calls 实际发起的模型调用次数
	calls int
	// elapsedMs 改写调用耗时（毫秒；未发起调用时为 0）
	elapsedMs float64
}

// rewriteQueries 按行为参数把 query 改写为至多 QueryRewriteVariants 条变体：原查询始终保留在
// 第一位；档位缺失、调用失败、超时、回复不可解析或没有有效变体时回落为仅原查询并记录降级，
// 绝不向上返回错误。trace 非空时填充改写观测字段。
func (r *Retriever) rewriteQueries(ctx context.Context, o *RetrieveOptions, query string, trace *RetrieveTrace) rewriteOutcome {
	out := rewriteOutcome{variants: []string{query}}
	limit := o.QueryRewriteVariants
	if !o.QueryRewrite || limit <= 1 {
		out.skipped = true
		fillRewriteTrace(trace, out)
		return out
	}
	if len([]rune(query)) > rewriteMaxQueryRunes {
		// 超长查询不送模型：直接按原查询单变体检索，并按跳过处理（不是失败）
		out.skipped = true
		fillRewriteTrace(trace, out)
		return out
	}
	settings := r.params.Get()
	chat, err := r.resolveRerankChat()
	if err != nil || chat == nil {
		out.fallback = true
		recordRewriteFallback(ctx)
		if err != nil {
			r.warnf(ctx, "retriever: query rewrite model is unavailable, falling back to the original query: %v", err)
		}
		fillRewriteTrace(trace, out)
		return out
	}
	// maxVariants 是允许模型输出的变体条数（不含原查询）：由 retrieval.queryRewriteVariants 推导，
	// 避免把条数写死在提示词里而与配置失配
	payload, err := json.Marshal(map[string]any{
		"query":       query,
		"maxVariants": limit - 1,
	})
	if err != nil {
		// 查询是纯文本，序列化失败只可能来自不可编码字符；按回落处理，不让检索失败
		out.fallback = true
		recordRewriteFallback(ctx)
		fillRewriteTrace(trace, out)
		return out
	}
	systemMessage, err := queryRewriteSystemPrompt(ctx, r.params)
	if err != nil {
		// 系统提示渲染失败属装配问题，按回落处理，不让检索失败
		out.fallback = true
		recordRewriteFallback(ctx)
		r.warnf(ctx, "retriever: query rewrite system prompt build failed, falling back to the original query: %v", err)
		fillRewriteTrace(trace, out)
		return out
	}
	messages := []*schema.Message{
		systemMessage,
		schema.UserMessage(string(payload)),
	}
	options := []model.Option{
		model.WithTemperature(float32(settings.Retrieval.QueryRewriteTemperature)),
		model.WithMaxTokens(rewriteMaxTokens(limit)),
	}
	// 改写只需 JSON 数组：关闭思考，避免推理文本抬高成本与延迟
	options = append(options, llm.NoThinkingOptions(chat)...)
	callCtx := ctx
	if timeout := settings.Retrieval.QueryRewriteTimeoutMs; timeout > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, time.Duration(timeout)*time.Millisecond)
		defer cancel()
	}
	start := time.Now()
	out.calls = 1
	resp, err := chat.Generate(callCtx, messages, options...)
	out.elapsedMs = float64(time.Since(start).Microseconds()) / 1000
	if err != nil {
		out.fallback = true
		recordRewriteFallback(ctx)
		r.warnf(ctx, "retriever: query rewrite failed, falling back to the original query: %v", err)
		fillRewriteTrace(trace, out)
		return out
	}
	recordRewriteUsage(&out, messages, resp)
	variants, err := parseRewriteVariants(resp.Content, query, limit)
	if err != nil {
		out.fallback = true
		recordRewriteFallback(ctx)
		r.warnf(ctx, "retriever: query rewrite response is not a valid variant list, falling back: %v", err)
		fillRewriteTrace(trace, out)
		return out
	}
	out.variants = variants
	recordRewriteVariants(ctx, len(variants))
	fillRewriteTrace(trace, out)
	return out
}

// rewriteMaxTokens 依据变体上限给出改写回复的 token 预算：只允许输出 JSON 字符串数组，预算按
// 每个变体的保守占用估算，避免模型输出解释或思考文本把成本放大。
func rewriteMaxTokens(limit int) int {
	if limit <= 0 {
		return rewriteMinOutputTokens
	}
	return max(rewriteMinOutputTokens, limit*rewriteTokensPerVariant)
}

// parseRewriteVariants 解析模型返回的变体数组并过滤无效项：只接受 JSON 字符串数组（容忍代码
// 围栏包裹），逐条去首尾空白、丢弃空串、超长项与原查询/已有变体重复项，最后截断到 limit；
// 没有任何有效变体时返回错误，由调用方回落为原查询。返回值始终以原查询开头。
func parseRewriteVariants(content, query string, limit int) ([]string, error) {
	trimmed := validator.StripJSONFence(strings.TrimSpace(content))
	if trimmed == "" {
		return nil, errors.New("retriever: query rewrite response is empty")
	}
	var raw []string
	if err := json.Unmarshal([]byte(trimmed), &raw); err != nil {
		return nil, errors.Wrapf(err, "retriever: cannot parse query rewrite response as a string array")
	}
	original := strings.TrimSpace(query)
	seen := map[string]bool{original: true}
	variants := []string{query}
	for _, candidate := range raw {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || len([]rune(candidate)) > rewriteMaxVariantRunes {
			continue
		}
		if seen[candidate] {
			continue
		}
		seen[candidate] = true
		variants = append(variants, candidate)
		if len(variants) >= limit {
			break
		}
	}
	if len(variants) == 1 {
		return nil, errors.New("retriever: query rewrite returned no usable variant")
	}
	return variants, nil
}

// recordRewriteUsage 把一次改写调用的 token 用量写入出处：优先取模型回传 usage，缺失时按提示词与
// 实际回复估算并标记 estimated。
func recordRewriteUsage(out *rewriteOutcome, messages []*schema.Message, resp *schema.Message) {
	if resp != nil && resp.ResponseMeta != nil && resp.ResponseMeta.Usage != nil {
		usage := resp.ResponseMeta.Usage
		out.promptTokens = usage.PromptTokens
		out.completionTokens = usage.CompletionTokens
		return
	}
	out.estimated = true
	for _, message := range messages {
		if message != nil {
			out.promptTokens += llm.EstimateTokens(message.Content)
		}
	}
	if resp != nil {
		out.completionTokens = llm.EstimateTokens(resp.Content)
	}
}

// fillRewriteTrace 把改写结果写入观测快照（trace 为空时不做任何事）。
func fillRewriteTrace(trace *RetrieveTrace, out rewriteOutcome) {
	if trace == nil {
		return
	}
	trace.RewriteSkipped = out.skipped
	trace.RewriteFallback = out.fallback
	trace.RewriteVariants = len(out.variants)
	trace.RewriteCalls = out.calls
	trace.RewriteMs = out.elapsedMs
	trace.RewritePromptTokens = out.promptTokens
	trace.RewriteCompletionTokens = out.completionTokens
	trace.RewriteTokensEstimated = out.estimated
}
