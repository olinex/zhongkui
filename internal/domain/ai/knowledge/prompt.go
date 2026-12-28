package knowledge

import (
	"context"
	"strings"

	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// 本文件集中声明检索与检索试运行链路中送入模型的提示词与用户消息模板：管理员可编辑的
// 提示词正文一律作为模板变量注入，代码侧的固定段落（语言约束、段标题、分块清单）只在
// 模板内按条件或循环出现。模板由 eino 的 prompt 组件按 schema.GoTemplate（底层 text/template）
// 渲染，调用处只传模板与变量；注入的变量值不会被二次解析，故管理员编辑的提示词即使包含
// JSON 花括号也不会被误当作模板语法。

// suggestionsSystemPromptTemplate 是改进建议阶段系统提示词的组装模板：管理员可编辑的提示词
// 正文作为数据注入，代码侧的示例段与输出前自检段追加在后；语言约束只在请求带有语言标签时追加，
// 避免管理员编辑提示词时丢失该约束。
const suggestionsSystemPromptTemplate = `{{.Base}}

## 示例
{{.FewShot}}

{{.SelfCheck}}{{if .LanguageTag}}

请用 BCP-47 语言标签 "{{.LanguageTag}}" 指定的语言书写每一条 "detail"；JSON 键与类别标识保持英文。{{end}}`

// suggestionsFewShot 是改进建议的示例段：同时示意「有建议」与「本次运行健康」两种输出形态。
const suggestionsFewShot = `示例一（有建议）：
{"suggestions":[{"category":"coverage","detail":"知识库缺少该接口的字段说明文档，需补充后重新索引"},{"category":"ranking","detail":"相关分块排在末尾，需下调候选数或调整融合权重"}]}
示例二（本次运行健康）：
{"suggestions":[]}`

// suggestionsSelfCheckHint 是改进建议的输出前自检段。
const suggestionsSelfCheckHint = `输出前自检（任一项不满足则先修正再输出）：
- 是否为唯一一个 JSON 对象，且只含 suggestions 字段；
- 每条 category 是否只取 coverage、ranking、generation、context、other 之一；
- 是否按重要性降序排列，条数不超过本次请求给出的建议条数上限；
- 是否没有解释文字、代码围栏或思考过程。`

// rerankSystemPromptTemplate 是重排系统提示的组装模板：可编辑正文在前，代码侧的示例段、
// 冲突处理段与输出前自检段追加在后。
const rerankSystemPromptTemplate = `{{.Base}}

## 示例
{{.FewShot}}

{{.ConflictHint}}

{{.SelfCheck}}`

// rerankFewShot 是重排的示例段：分别示意无冲突与存在冲突两种输出形态。
const rerankFewShot = `示例一（无冲突）：
{"order":[1,2,0],"conflicts":[]}
示例二（前 K 条内存在冲突）：
{"order":[0,2,1],"conflicts":[{"indices":[0,2],"reason":"两块对同一参数的默认值给出不同数值"}]}`

// rerankConflictHint 是重排的冲突处理段：定义冲突、限定登记范围并要求如实报告。
const rerankConflictHint = `冲突处理：
- 冲突指同一问题在数值、结论、版本适用区间、策略配置或有效时间上互相矛盾；互补信息、详略差异与同义表述不算冲突。
- 仅当双方都进入最终选取条数内时登记冲突，每条冲突给出双方候选序号与一句话分歧点。
- 没有冲突时输出空数组；既不要为凑数报告冲突，也不要隐瞒真实冲突。`

// rerankSelfCheckHint 是重排的输出前自检段。
const rerankSelfCheckHint = `输出前自检（任一项不满足则先修正再输出）：
- 是否为唯一一个 JSON 对象，首个字符是 {、末个字符是 }；
- order 是否覆盖全部候选序号，无遗漏、无重复；
- conflicts 的 indices 是否都落在 order 的前 K 条内，reason 是否不超过本次请求给出的长度上限；
- 是否没有解释文字、代码围栏或思考过程。`

// queryRewriteSystemPromptTemplate 是查询改写系统提示的组装模板：可编辑正文在前，代码侧的
// 示例段与输出前自检段追加在后。
const queryRewriteSystemPromptTemplate = `{{.Base}}

## 示例
{{.FewShot}}

{{.SelfCheck}}`

// queryRewriteFewShot 是查询改写的示例段：示意「多变体」与「无可用变体」两种输出形态。
const queryRewriteFewShot = `示例（maxVariants 为 2）：
["标签规则 匹配字段", "tag rule matching fields"]
无可用变体时：
[]`

// queryRewriteSelfCheckHint 是查询改写的输出前自检段。
const queryRewriteSelfCheckHint = `输出前自检（任一项不满足则先修正再输出）：
- 是否为唯一一个 JSON 字符串数组，首个字符是 [、末个字符是 ]；
- 条数是否不超过 maxVariants，且没有与原查询完全相同的变体；
- 每个变体是否都能独立检索，并保留原查询的核心意图与专有名词；
- 是否没有解释文字、代码围栏或思考过程。`

// evalSystemPromptTemplate 是评估链路的系统提示组装模板：可编辑正文在前，示例段、冲突处理段与
// 输出前自检段按环节是否有内容决定是否追加。
const evalSystemPromptTemplate = `{{.Base}}{{if .FewShot}}

## 示例
{{.FewShot}}{{end}}{{if .ConflictHint}}

{{.ConflictHint}}{{end}}{{if .SelfCheck}}

{{.SelfCheck}}{{end}}`

// evalAnswerFewShot 是回答生成的示例段：示意上下文不含答案时的输出形态。
const evalAnswerFewShot = `示例（上下文不含答案）：
{"answer":"上下文分块中未找到相关内容，无法回答该问题。"}`

// evalChunkRelevanceFewShot 是分块相关性判定的示例段。
const evalChunkRelevanceFewShot = `示例：
{"judgments":[{"index":0,"relevant":true,"score":0.9,"reason":"直接回答了查询的核心问题"},{"index":1,"relevant":false,"score":0.1,"reason":"只出现查询中的关键词但未回答问题"}]}`

// evalChunkRelevanceConflictHint 是分块相关性判定的冲突处理段：冲突不影响相关性判定本身。
const evalChunkRelevanceConflictHint = `冲突处理：
- 多个分块互相矛盾时，各自按「是否与查询相关」独立判定，不因存在冲突而降低相关度；
- 冲突本身写进该分块的 reason，说明与哪个序号的分块在哪一点上矛盾；
- 都相关但结论相反时，不得只把其中一方判为相关。`

// evalClaimsFewShot 是声明核验的示例段。
const evalClaimsFewShot = `示例：
{"claims":[{"statement":"该接口支持批量删除","supported":true,"chunkIndexes":[0,2]},{"statement":"默认超时为一分钟","supported":false,"chunkIndexes":[]}]}`

// evalClaimsConflictHint 是声明核验的冲突处理段：存在否定来源时不得判为被支持。
const evalClaimsConflictHint = `冲突处理：
- 分块之间存在相反表述时，声明只有在不存在否定来源时才判为被支持；
- 存在否定来源时 supported 取 false，chunkIndexes 只列支持方分块，并在核验说明中指出存在相反来源。`

// evalReverseQuestionsFewShot 是反推问题的示例段。
const evalReverseQuestionsFewShot = `示例：
{"questions":["如何查看某个数据源的采集状态？","采集数据缺失时应先排查哪些环节？"]}`

// evalSelfCheckHint 是评估链路的输出前自检段。
const evalSelfCheckHint = `输出前自检（任一项不满足则先修正再输出）：
- 是否为唯一一个 JSON 对象，首个字符是 {、末个字符是 }；
- 引用的分块序号是否都在输入清单范围内，且已覆盖全部待评判分块；
- 枚举字段是否落在约定取值空间内，布尔与数值字段是否用原生类型而非字符串；
- 是否没有解释文字、代码围栏或思考过程。`

// suggestionsPromptTemplate 是改进建议请求的用户消息模板：查询、生效参数、回答、指标、
// 分块清单与降级警告均由变量注入，回答缺失时在模板内切换到「生成失败」文案。
const suggestionsPromptTemplate = `查询：{{.Query}}

建议条数上限：{{.MaxSuggestions}}

实际生效的检索参数：maxTopK={{.MaxTopK}}, adaptiveTopK={{.AdaptiveTopK}}, adaptiveScoreRatio={{printf "%g" .AdaptiveScoreRatio}}, adaptiveMinClusterGap={{printf "%g" .AdaptiveMinClusterGap}}, candidates={{.Candidates}}, fusion={{.Fusion}}, fineRerank={{.FineRerank}}, weightVector={{printf "%g" .WeightVector}}, weightKeyword={{printf "%g" .WeightKeyword}}

{{if .HasAnswer}}回答：
{{.Answer}}{{else}}回答：（生成失败，未产出回答）{{end}}

指标：contextPrecision={{printf "%g" .ContextPrecision}}, faithfulness={{printf "%g" .Faithfulness}}, answerRelevance={{printf "%g" .AnswerRelevance}}, contextUtilization={{printf "%g" .ContextUtilization}}, relevantChunks={{.RelevantCount}}/{{.TotalChunks}}

上下文分块：
{{range .Chunks}}{{if .Judged}}[{{.Index}}] {{.Title}}（relevant={{.Relevant}}, score={{printf "%g" .Score}}）
{{.Snippet}}{{else}}[{{.Index}}] {{.Title}}（未评判）
{{.Snippet}}{{end}}

{{end}}{{if .Warnings}}告警：
{{range .Warnings}}- {{.}}
{{end}}{{end}}`

// evalChunkPromptTemplate 是回答生成与分块相关性判定共用的用户消息模板。
const evalChunkPromptTemplate = `查询：{{.Query}}

上下文分块：
{{range .Chunks}}[{{.Index}}] {{.Title}}
{{.Snippet}}

{{end}}`

// claimsPromptTemplate 是声明判定请求的用户消息模板。
const claimsPromptTemplate = `回答：
{{.Answer}}

上下文分块：
{{range .Chunks}}[{{.Index}}] {{.Title}}
{{.Snippet}}

{{end}}`

// reverseQuestionsPromptTemplate 是反推问题请求的用户消息模板。
const reverseQuestionsPromptTemplate = `回答：
{{.Answer}}`

// rerankPromptTemplate 是重排请求的用户消息模板：除候选清单外还给出最终选取条数与冲突输出上限，
// 供模型判断只需在最终 topK 内报告冲突。冲突条数与理由长度上限由代码常量注入，不写进系统提示词，
// 避免管理员编辑提示词或调整常量后两处失配。
const rerankPromptTemplate = `查询：{{.Query}}

最终选取条数：{{.TopK}}
冲突条数上限：{{.MaxConflicts}}
理由长度上限：{{.ReasonRunes}} 字

候选分块：
{{range .Candidates}}[{{.Index}}] {{.Title}}
{{.Snippet}}

{{end}}`

// promptChunk 是提示词模板中的单条检索分块数据。
type promptChunk struct {
	// Index 分块在检索结果中的下标
	Index int
	// Title 分块标题
	Title string
	// Snippet 按 snippetLimit 截断后的正文
	Snippet string
	// Judged 是否已带相关性判定（仅改进建议模板使用）
	Judged bool
	// Relevant 相关性判定结果（Judged 为 true 时有效）
	Relevant bool
	// Score 相关性分数（Judged 为 true 时有效）
	Score float64
}

// suggestionsSystemPrompt 渲染改进建议阶段的系统提示词：以管理员可编辑的
// eval.suggestionsSystemPrompt 出厂值为主体，按模板追加代码侧的示例段、输出前自检段，以及以请求
// 语言输出建议正文的指令。语言指令由代码侧注入而不是写进提示词，避免管理员编辑提示词时丢失语言约束。
func suggestionsSystemPrompt(ctx context.Context, params *config.Params, languageTag string) (*schema.Message, error) {
	return renderSystemPrompt(ctx, suggestionsSystemPromptTemplate, map[string]any{
		"Base":        string(params.Get().Eval.SuggestionsSystemPrompt),
		"FewShot":     suggestionsFewShot,
		"SelfCheck":   suggestionsSelfCheckHint,
		"LanguageTag": strings.TrimSpace(languageTag),
	})
}

// rerankSystemPrompt 渲染重排的系统提示词：可编辑正文 + 示例段 + 冲突处理段 + 输出前自检段。
func rerankSystemPrompt(ctx context.Context, params *config.Params) (*schema.Message, error) {
	return renderSystemPrompt(ctx, rerankSystemPromptTemplate, map[string]any{
		"Base":         string(params.Get().Retrieval.RerankSystemPrompt),
		"FewShot":      rerankFewShot,
		"ConflictHint": rerankConflictHint,
		"SelfCheck":    rerankSelfCheckHint,
	})
}

// queryRewriteSystemPrompt 渲染查询改写的系统提示词：可编辑正文 + 示例段 + 输出前自检段。
func queryRewriteSystemPrompt(ctx context.Context, params *config.Params) (*schema.Message, error) {
	return renderSystemPrompt(ctx, queryRewriteSystemPromptTemplate, map[string]any{
		"Base":      string(params.Get().Retrieval.QueryRewriteSystemPrompt),
		"FewShot":   queryRewriteFewShot,
		"SelfCheck": queryRewriteSelfCheckHint,
	})
}

// evalSystemPrompt 渲染评估链路的系统提示词：可编辑正文在前，示例段、冲突处理段与输出前自检段
// 按环节传入（空串表示该环节不需要该段）。
func evalSystemPrompt(ctx context.Context, base, fewShot, conflictHint string) (*schema.Message, error) {
	return renderSystemPrompt(ctx, evalSystemPromptTemplate, map[string]any{
		"Base":         base,
		"FewShot":      fewShot,
		"ConflictHint": conflictHint,
		"SelfCheck":    evalSelfCheckHint,
	})
}

// renderSystemPrompt 按 GoTemplate 渲染单条 system 消息；模板只引用受控变量，渲染失败时返回错误。
func renderSystemPrompt(ctx context.Context, tpl string, vars map[string]any) (*schema.Message, error) {
	messages, err := schema.SystemMessage(tpl).Format(ctx, vars, schema.GoTemplate)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return messages[0], nil
}

// buildSuggestionsPrompt 构造改进建议请求的用户消息：查询、生效参数、回答、量化指标、
// 带判定与未判定标记的分块清单与降级警告均经模板渲染。
func buildSuggestionsPrompt(ctx context.Context, query string, ev *DryRunEvaluation, results []retrieval.RetrievalResult, opts RetrieveOptions, snippetLimit int) (*schema.Message, error) {
	judged := make(map[int]ChunkJudgment, len(ev.ChunkJudgments))
	for _, judgment := range ev.ChunkJudgments {
		judged[judgment.Index] = judgment
	}
	chunks := make([]promptChunk, 0, len(results))
	for i, result := range results {
		chunk := promptChunk{Index: i, Title: result.Title, Snippet: contract.TruncateText(result.Content, snippetLimit)}
		if judgment, ok := judged[i]; ok {
			chunk.Judged = true
			chunk.Relevant = judgment.Relevant
			chunk.Score = judgment.Score
		}
		chunks = append(chunks, chunk)
	}
	return renderUserPrompt(ctx, suggestionsPromptTemplate, map[string]any{
		"Query":                 query,
		"MaxSuggestions":        suggestionsMaxItems,
		"MaxTopK":               opts.MaxTopK,
		"AdaptiveTopK":          opts.AdaptiveTopK,
		"AdaptiveScoreRatio":    opts.AdaptiveScoreRatio,
		"AdaptiveMinClusterGap": opts.AdaptiveMinClusterGap,
		"Candidates":            opts.Candidates,
		"Fusion":                opts.Fusion,
		"FineRerank":            opts.FineRerank,
		"WeightVector":          opts.Weights.Vector,
		"WeightKeyword":         opts.Weights.Keyword,
		"Answer":                ev.Answer,
		"HasAnswer":             ev.Answer != "",
		"ContextPrecision":      ev.Metrics.ContextPrecision,
		"Faithfulness":          ev.Metrics.Faithfulness,
		"AnswerRelevance":       ev.Metrics.AnswerRelevance,
		"ContextUtilization":    ev.Metrics.ContextUtilization,
		"RelevantCount":         ev.RelevantCount,
		"TotalChunks":           ev.TotalChunks,
		"Chunks":                chunks,
		"Warnings":              ev.Warnings,
	})
}

// buildEvalChunkPrompt 构造回答生成/相关性判定共用的用户消息：列出 query 与带序号的检索分块。
func buildEvalChunkPrompt(ctx context.Context, query string, results []retrieval.RetrievalResult, snippetLimit int) (*schema.Message, error) {
	return renderUserPrompt(ctx, evalChunkPromptTemplate, map[string]any{
		"Query":  query,
		"Chunks": promptChunks(results, snippetLimit),
	})
}

// buildClaimsPrompt 构造声明判定请求的用户消息：列出 answer 与带序号的检索分块。
func buildClaimsPrompt(ctx context.Context, answer string, results []retrieval.RetrievalResult, snippetLimit int) (*schema.Message, error) {
	return renderUserPrompt(ctx, claimsPromptTemplate, map[string]any{
		"Answer": answer,
		"Chunks": promptChunks(results, snippetLimit),
	})
}

// buildReverseQuestionsPrompt 构造反推问题请求的用户消息：只给出待反推的回答正文，问题条数
// 由 eval.reverseQuestionCount 在解析侧限制。
func buildReverseQuestionsPrompt(ctx context.Context, answer string) (*schema.Message, error) {
	return renderUserPrompt(ctx, reverseQuestionsPromptTemplate, map[string]any{"Answer": answer})
}

// buildRerankPrompt 构造重排请求的用户消息：列出 query、最终选取条数与带序号的候选块。
func buildRerankPrompt(ctx context.Context, query string, cands []*retrieval.RetrievalResult, snippetLimit, topK int) (*schema.Message, error) {
	chunks := make([]promptChunk, 0, len(cands))
	for i, candidate := range cands {
		if candidate == nil {
			continue
		}
		chunks = append(chunks, promptChunk{
			Index:   i,
			Title:   candidate.Title,
			Snippet: contract.TruncateText(candidate.Content, snippetLimit),
		})
	}
	return renderUserPrompt(ctx, rerankPromptTemplate, map[string]any{
		"Query":        query,
		"TopK":         topK,
		"MaxConflicts": rerankMaxConflicts,
		"ReasonRunes":  rerankConflictReasonRunes,
		"Candidates":   chunks,
	})
}

// renderUserPrompt 按 GoTemplate 渲染单条 user 消息；模板只引用受控变量，渲染失败时返回错误。
func renderUserPrompt(ctx context.Context, tpl string, vars map[string]any) (*schema.Message, error) {
	messages, err := schema.UserMessage(tpl).Format(ctx, vars, schema.GoTemplate)
	if err != nil {
		return nil, errors.WithStack(err)
	}
	return messages[0], nil
}

// promptChunks 把检索结果转换为提示词模板数据（保持原顺序与下标）：正文按 snippetLimit 截断，
// 与实际注入模型的口径一致。
func promptChunks(results []retrieval.RetrievalResult, snippetLimit int) []promptChunk {
	chunks := make([]promptChunk, 0, len(results))
	for i, result := range results {
		chunks = append(chunks, promptChunk{
			Index:   i,
			Title:   result.Title,
			Snippet: contract.TruncateText(result.Content, snippetLimit),
		})
	}
	return chunks
}
