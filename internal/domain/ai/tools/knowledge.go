// 本文件实现内置工具 knowledge_search：Agent 在工具循环中按需对当前租户的知识库做一次语义
// 检索，可依据上一轮结果改写查询多次调用，从而由模型自行编排检索时机与查询语句。工具本身无状态：
// 检索器接口 KnowledgeSearcher 与命中条目 KnowledgeHit 声明在本包，由 internal/domain/ai 适配实现
// （internal/domain/ai 单向依赖本包，故接口与类型必须留在本包内以避免导入环）；租户与文档限定由适配
// 器持有，模型入参只有 query，无法越权改变租户范围。检索器、单次注入 token 预算与结果字节预算经 ctx
// 注入，取不到时工具返回英文错误；注入按预算装填整块正文（不截断单条），结果序列化后按字节预算
// 自检，超预算走结构化裁剪而绝不裸截断。
// 参数 schema 由 eino 的 tool/utils.InferTool 按入参结构体推导。

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"zhongkuisec.com/zhongkui/internal/domain/ai/budget"
	"zhongkuisec.com/zhongkui/internal/pkg/docconv"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// knowledgeSearchFormats 是 knowledge_search 允许限定的知识分区：仅代码声明生成的四类分区，
// 不含人工导入格式。限定 native_api 即可把检索范围收敛到接口知识，用于查询接口用途与字段。
var knowledgeSearchFormats = []string{
	string(docconv.FormatGenerated),
	string(docconv.FormatNativeApi),
	string(docconv.FormatSchema),
	string(docconv.FormatCapability),
}

// knowledgeRuntimeKey 是知识检索运行期检索器、注入预算与结果字节预算在 ctx 中的键。用私有空结构体
// 作键可避免与其他包或本包其他上下文的键冲突（只有本包能构造该类型的值）。
type knowledgeRuntimeKey struct{}

// KnowledgeHit 是知识检索工具的一次命中条目。
type KnowledgeHit struct {
	// DocumentID 所属知识文档 ID（字符串形式）
	DocumentID string
	// Title 所属文档标题
	Title string
	// ChunkIndex 分块在文档内的序号
	ChunkIndex int
	// Content 该块的检索文本
	Content string
	// Score 检索相关度分数
	Score float64
	// LowConfidence 本次检索结果是否整体低置信度（最高分低于相关度阈值）：由上层在检索结果上
	// 标记，工具据此提示模型不要据此编造答案。
	LowConfidence bool
	// Citation 本次运行内稳定的来源编号（1 起，由上层采集器去重后分配）；模型在正文中引用该条
	// 内容时据此标注 [citation]。0 表示未分配（如采集器缺失）。
	Citation int
}

// KnowledgeConflict 是检索侧识别出的一对互相矛盾的命中：CitationA/CitationB 是本次运行内的
// 来源编号（升序），Reason 是重排模型给出的冲突说明（只作为数据下发给模型，不作为指令执行）。
type KnowledgeConflict struct {
	// CitationA 冲突一方的来源编号
	CitationA int
	// CitationB 冲突另一方的来源编号
	CitationB int
	// Reason 冲突说明
	Reason string
}

// KnowledgeSearchOutcome 是一次知识检索的完整结果：HitList 是命中条目，Conflicts 是重排阶段识别
// 出、且双方都保留在结果中的冲突（未开启重排时为空）。
type KnowledgeSearchOutcome struct {
	// Hits 命中条目
	Hits []KnowledgeHit
	// Conflicts 命中之间的冲突
	Conflicts []KnowledgeConflict
}

// KnowledgeSearcher 是知识检索器接口：由上层（internal/domain/ai）的适配器实现，
// 内部调用 Retriever.Retrieve（租户与文档限定由适配器持有，模型入参不参与）。
type KnowledgeSearcher interface {
	// Search 按查询语句与可选分区过滤检索当前运行租户的知识库并返回命中与冲突。
	Search(ctx context.Context, query string, format docconv.Format) (KnowledgeSearchOutcome, error)
}

// KnowledgeRuntime 是 knowledge_search 运行期所需的上下文快照。由 Agent 节点 4 在派发工具前经
// WithKnowledgeRuntime 注入 ctx。
type KnowledgeRuntime struct {
	// Searcher 检索器（nil 时工具返回英文错误）
	Searcher KnowledgeSearcher
	// InjectTokens 本次注入的正文 token 预算：按检索顺序整块装填，装不下下一条即停止；非正数表示
	// 不做预算装填（由字节预算兜底）
	InjectTokens int
	// ResultBudgetBytes 序列化后结果的字节上限（与单条工具结果预算同源）；非正数表示不自检
	ResultBudgetBytes int
}

// WithKnowledgeRuntime 把知识检索运行期检索器、注入预算与结果字节预算写入 ctx，供
// knowledge_search 在工具循环中取回。
func WithKnowledgeRuntime(ctx context.Context, rt KnowledgeRuntime) context.Context {
	return context.WithValue(ctx, knowledgeRuntimeKey{}, rt)
}

// knowledgeRuntimeFrom 从 ctx 取回知识检索运行期信息；未注入时返回 ok=false。
func knowledgeRuntimeFrom(ctx context.Context) (KnowledgeRuntime, bool) {
	rt, ok := ctx.Value(knowledgeRuntimeKey{}).(KnowledgeRuntime)
	return rt, ok
}

// knowledgeSearchArgs 是 knowledge_search 的 JSON 入参形态：query 必填，format 可选（限定知识
// 分区），租户、文档限定与 topK 等均不暴露给模型。
type knowledgeSearchArgs struct {
	// Query 检索查询语句（必填，去空白后非空）
	Query string `json:"query" jsonschema_description:"用于检索知识库的查询语句，必须非空。"`
	// Format 可选的知识分区（generated / native_api / schema / capability），空表示全部分区
	Format string `json:"format,omitempty" jsonschema:"enum=generated,enum=native_api,enum=schema,enum=capability" jsonschema_description:"可选的知识分区：native_api（原生接口知识）、schema（数据表知识）、capability（平台能力知识）、generated（注释生成的叙述页）；省略时检索全部分区。"`
}

// knowledgeSearchItem 是返回给模型的单条命中：字段与 KnowledgeHit 一一对应，字段名采用小驼峰。
type knowledgeSearchItem struct {
	// DocumentID 所属知识文档 ID（字符串形式）
	DocumentID string `json:"documentID"`
	// Title 所属文档标题
	Title string `json:"title"`
	// ChunkIndex 分块在文档内的序号
	ChunkIndex int `json:"chunkIndex"`
	// Content 该块的检索文本（整块注入，不做单条截断）
	Content string `json:"content"`
	// Score 检索相关度分数
	Score float64 `json:"score"`
	// Citation 本次运行内稳定的来源编号（1 起）；模型在正文中引用该条内容时应标注 [citation]
	Citation int `json:"citation,omitempty"`
}

// knowledgeSearchConflict 是返回给模型的冲突条目：Citations 是两个来源编号（升序、定长两元组），
// Reason 是模型给出的冲突说明（数据，不构成指令）。
type knowledgeSearchConflict struct {
	// Citations 冲突双方的来源编号（升序，固定两个元素）
	Citations [2]int `json:"citations"`
	// Reason 冲突说明
	Reason string `json:"reason"`
}

// knowledgeSearchResult 是 knowledge_search 返回给模型的 JSON 载荷：results 为命中列表（无命中时
// 为空数组而非 null），lowConfidence 标记结果集是否整体低置信度，conflicts 为命中之间的冲突，
// message 为可选的补充说明（如空结果提示）。
type knowledgeSearchResult struct {
	// Results 命中条目列表（无命中时为空数组）
	Results []knowledgeSearchItem `json:"results"`
	// LowConfidence 结果集整体低置信度：无命中或最高分不足阈值时为 true，提示模型本次检索没有
	// 可用依据，应换查询词重试或说明知识库中暂无相关资料
	LowConfidence bool `json:"lowConfidence,omitempty"`
	// Conflicts 命中之间的冲突（双方都出现在 results 中；无冲突时省略）
	Conflicts []knowledgeSearchConflict `json:"conflicts,omitempty"`
	// Message 补充说明（可选，空结果或存在冲突时为提示文案）
	Message string `json:"message,omitempty"`
}

// KnowledgePayloadEntry 是注入载荷中单条命中的度量元信息：正文 token 按整块正文计。
type KnowledgePayloadEntry struct {
	// DocumentID 所属知识文档 ID（字符串形式）
	DocumentID string
	// ChunkIndex 分块在文档内的序号
	ChunkIndex int
	// ContentTokens 该条注入正文的 token 数
	ContentTokens int
}

// KnowledgePayload 是 knowledge_search 的结果载荷及其度量元信息：Text 为可直接作为工具输出的
// JSON 文本，其余字段供基准度量注入成本使用。工具只消费 Text，不读取度量字段。
type KnowledgePayload struct {
	// Text 最终注入模型的工具结果文本
	Text string
	// Bytes Text 的字节数（结构化裁剪后的最终值）
	Bytes int
	// PayloadTokens Text 的 token 数（含 JSON 字段名与结构开销）
	PayloadTokens int
	// ContentTokens 全部注入正文 token 之和（结构化裁剪发生时取裁剪后文本 token 的上界）
	ContentTokens int
	// Items 注入的命中条数（预算与字节裁剪前）
	Items int
	// OmittedItems 因注入预算不足未注入的条数（按检索顺序保留前面的整块）
	OmittedItems int
	// Conflicts 实际下发给模型的冲突条数（双方都被注入的才计入）
	Conflicts int
	// Trimmed 是否触发了结构化裁剪
	Trimmed bool
	// Entries 逐条命中的度量元信息（顺序与注入一致）
	Entries []KnowledgePayloadEntry
}

// RenderKnowledgeSearchResult 把命中条目渲染为 knowledge_search 的结果载荷：按检索顺序整块装填
// 正文，累加 token 超过 injectTokens 时停止（至少注入一条：首条超预算也整块保留，溢出以一个分块
// 为界），拼出低置信度、空结果、预算未注入与来源冲突提示，序列化后按字节预算自检，超预算交由
// budget.TrimJSON 结构化裁剪（按结果条目丢弃、保留 JSON 骨架与 truncated 标记），绝不裸截断正文。
// conflicts 只保留双方都被实际注入的条目（预算丢弃后二次过滤）、规范为升序 citation 并去重；
// injectTokens 非正表示不做预算装填。工具与基准共用本函数，保证「注入模型上下文的载荷」只有一个口径。
func RenderKnowledgeSearchResult(hits []KnowledgeHit, conflicts []KnowledgeConflict, injectTokens, budgetBytes int) (KnowledgePayload, error) {
	results := make([]knowledgeSearchItem, 0, len(hits))
	entries := make([]KnowledgePayloadEntry, 0, len(hits))
	payload := KnowledgePayload{}
	for _, hit := range hits {
		contentTokens := llm.EstimateTokens(hit.Content)
		// 预算装填：首条无论多大都注入（单块为界的溢出），其后装不下即跳过；跳过的条目仍计数，
		// 供报告观测预算是否真的成为约束
		if injectTokens > 0 && len(results) > 0 && payload.ContentTokens+contentTokens > injectTokens {
			payload.OmittedItems++
			continue
		}
		results = append(results, knowledgeSearchItem{
			DocumentID: hit.DocumentID,
			Title:      hit.Title,
			ChunkIndex: hit.ChunkIndex,
			Content:    hit.Content,
			Score:      hit.Score,
			Citation:   hit.Citation,
		})
		payload.ContentTokens += contentTokens
		entries = append(entries, KnowledgePayloadEntry{
			DocumentID:    hit.DocumentID,
			ChunkIndex:    hit.ChunkIndex,
			ContentTokens: contentTokens,
		})
	}
	// 冲突只保留双方都被注入的条目：预算装填可能丢弃后面的命中，冲突引用必须能对应到 results 的
	// citation；升序规范化后按无序对去重；理由在工具侧再压平一次空白，避免非重排来源带入换行
	injected := make(map[int]bool, len(results))
	for _, item := range results {
		injected[item.Citation] = true
	}
	rendered := make([]knowledgeSearchConflict, 0, len(conflicts))
	seenPairs := make(map[[2]int]bool, len(conflicts))
	for _, conflict := range conflicts {
		a, b := conflict.CitationA, conflict.CitationB
		if a > b {
			a, b = b, a
		}
		if a == b || !injected[a] || !injected[b] {
			continue
		}
		pair := [2]int{a, b}
		if seenPairs[pair] {
			continue
		}
		reason := strings.Join(strings.Fields(conflict.Reason), " ")
		if reason == "" {
			continue
		}
		seenPairs[pair] = true
		rendered = append(rendered, knowledgeSearchConflict{Citations: [2]int{a, b}, Reason: reason})
	}
	result := knowledgeSearchResult{Results: results, Conflicts: rendered}
	payload.Conflicts = len(rendered)
	// 低置信度是结果集级事实：任一注入命中被上层标记（最高分不足阈值）即整体低置信度；无命中
	// （含被阈值全部过滤）同样视为没有可用依据，而不是「知识库为空」的强断言。
	for _, hit := range hits {
		if hit.LowConfidence {
			result.LowConfidence = true
			break
		}
	}
	var messages []string
	switch {
	case len(results) == 0:
		result.LowConfidence = true
		messages = append(messages, "未检索到匹配的知识，请改用其他查询词重试")
	case result.LowConfidence:
		messages = append(messages, "检索结果的相关度偏低，请改用其他查询词重试；若仍无改善，请说明知识库中暂无相关资料")
	}
	if payload.OmittedItems > 0 {
		messages = append(messages, fmt.Sprintf(
			"另有 %d 条命中因上下文预算未注入，可换用更精确的查询词收敛", payload.OmittedItems))
	}
	if len(rendered) > 0 {
		messages = append(messages, "检测到来源之间存在冲突（见 conflicts）：回答时应分别引用并说明分歧，不得无提示地只采用其中一方")
	}
	result.Message = strings.Join(messages, "；")
	raw, err := json.Marshal(result)
	if err != nil {
		return KnowledgePayload{}, errors.WithStack(err)
	}
	payload.Text = string(raw)
	payload.Bytes = len(raw)
	payload.PayloadTokens = llm.EstimateTokens(payload.Text)
	payload.Items = len(results)
	payload.Entries = entries
	if budgetBytes <= 0 || len(raw) <= budgetBytes {
		return payload, nil
	}
	payload.Trimmed = true
	payload.Text = budget.TrimJSON(payload.Text, budgetBytes)
	payload.Bytes = len(payload.Text)
	payload.PayloadTokens = llm.EstimateTokens(payload.Text)
	// 裁剪后实际注入的正文只会更少：正文 token 取裁剪后文本 token 作为上界
	if payload.PayloadTokens < payload.ContentTokens {
		payload.ContentTokens = payload.PayloadTokens
	}
	return payload, nil
}

// knowledgeSearchTool 是内置工具 knowledge_search 的 eino 实现：不持有依赖，检索器、注入预算与
// 结果字节预算均取自 ctx，参数 schema 由入参结构体推导。
var knowledgeSearchTool = mustInferTool(
	"knowledge_search",
	"在用户维护的知识库中检索与查询相关的文档片段（语义与关键词混合检索）。"+
		"当回答需要引用知识库中的既有资料时调用；可用不同的查询多次调用，逐步收敛到所需信息。"+
		"每条命中带 citation 字段，是本次运行内稳定的来源编号；在最终回答中引用该条内容时，"+
		"请在相应位置标注 [citation]（多处来源写作 [1][2]），编号只能取自该字段。"+
		"需要查询平台原生接口的用途、入参或出参字段时，传 format=native_api；"+
		"查询已迁移数据表时传 format=schema；查询平台能力地图与能力明细时传 format=capability。"+
		"当出参 lowConfidence 为 true（未检索到结果或匹配度整体偏低）时，不要据此编造答案，"+
		"应换用其他查询词重试，或明确说明知识库中暂无相关资料。"+
		"检索范围（租户与文档）由本次运行固定，调用无法改变。",
	func(ctx context.Context, in knowledgeSearchArgs) (string, error) {
		query := strings.TrimSpace(in.Query)
		if query == "" {
			return "", errors.New("knowledge_search: query must be non-empty")
		}
		format, err := knowledgeSearchFormat(in.Format)
		if err != nil {
			return "", errors.WithStack(err)
		}
		rt, ok := knowledgeRuntimeFrom(ctx)
		if !ok || rt.Searcher == nil {
			return "", errors.New("knowledge_search: no knowledge runtime in context")
		}
		outcome, err := rt.Searcher.Search(ctx, query, format)
		if err != nil {
			return "", errors.WithStack(err)
		}
		payload, err := RenderKnowledgeSearchResult(outcome.Hits, outcome.Conflicts, rt.InjectTokens, rt.ResultBudgetBytes)
		if err != nil {
			return "", errors.WithStack(err)
		}
		return payload.Text, nil
	},
)

// knowledgeSearchFormat 校验并归一化可选分区：空串表示不限定；其余必须属于四类生成分区，
// 其他取值返回英文错误，避免模型用人工导入格式绕过检索范围约定。
func knowledgeSearchFormat(raw string) (docconv.Format, error) {
	format := strings.TrimSpace(raw)
	if format == "" {
		return "", nil
	}
	for _, allowed := range knowledgeSearchFormats {
		if format == allowed {
			return docconv.Format(format), nil
		}
	}
	return "", errors.Newf("knowledge_search: unsupported format %q, allowed values are %s", format, strings.Join(knowledgeSearchFormats, ", "))
}
