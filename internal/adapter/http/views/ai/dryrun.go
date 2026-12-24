package ai

import (
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/retrieval"
	// 第三方
	"github.com/cloudwego/eino/components/retriever"
	"github.com/creasty/defaults"
	"github.com/gin-gonic/gin"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/pkg/sse"
)

// DryRunIn 定义知识库检索试运行请求输入。
type DryRunIn struct {
	// Query 检索查询文本，必填
	Query string `json:"query" binding:"required"`
	// DocIDs 限定检索的文档 ID 列表，为空表示不限定
	DocIDs []uint `json:"docIDs"`
	// TopK 重排后保留的最终条数，0 表示沿用默认
	TopK int `json:"topK"`
	// Candidates 融合后送入重排的候选条数，0 表示沿用默认
	Candidates int `json:"candidates"`
	// Fusion 融合策略（retrieval.FusionRRF / FusionWeighted）：缺省取出厂默认 rrf，由 defaults 填充；
	// 取值来自枚举类 fusionStrategy，与参数 retrieval.fusion 同一取值空间，非法值在绑定阶段即被拒绝
	Fusion retrieval.FusionStrategy `json:"fusion" default:"rrf" binding:"enum=fusionStrategy"`
	// Weights weighted 融合权重，全零表示沿用默认
	Weights RetrievalWeightsIn `json:"weights"`
}

// RetrievalWeightsIn weighted 融合权重输入（视图层独立定义，不直接引用检索层权重类型）。
type RetrievalWeightsIn struct {
	// Vector 向量检索路权重
	Vector float64 `json:"vector"`
	// Keyword 关键词检索路权重
	Keyword float64 `json:"keyword"`
}

// DryRunOut 定义知识库检索试运行响应输出（与 knowledge.DryRunResult 同构）。
type DryRunOut = knowledge.DryRunResult

// RetrievalWeightsOut weighted 融合权重（视图层独立定义，避免直接序列化检索层权重类型）。
type RetrievalWeightsOut struct {
	// Vector 向量检索路权重
	Vector float64 `json:"vector"`
	// Keyword 关键词检索路权重
	Keyword float64 `json:"keyword"`
}

// RetrievalOptionsOut 定义检索试运行参数默认值响应。
type RetrievalOptionsOut struct {
	// TopK 重排后保留的最终条数
	TopK int `json:"topK"`
	// Candidates 融合后送入重排的候选条数
	Candidates int `json:"candidates"`
	// Fusion 融合策略（rrf/weighted）
	Fusion string `json:"fusion"`
	// Weights weighted 融合权重
	Weights RetrievalWeightsOut `json:"weights"`
}

// RetrievalOptions 处理检索试运行参数默认值请求：从 AI 运行时参数读取器（agent_params 的当前
// 生效值）读取 retrieval.* 字段，返回 topK/candidates/fusion/weights 默认值供前端对话框预填展示。
func RetrievalOptions(c *gin.Context, deps views.Deps) {
	comps := requireAiEnabled(c, deps)
	if comps == nil {
		return
	}
	settings := comps.Params.Get()
	out := RetrievalOptionsOut{
		TopK:       settings.Retrieval.MaxTopK,
		Candidates: settings.Retrieval.Candidates,
		Fusion:     string(settings.Retrieval.Fusion),
		Weights: RetrievalWeightsOut{
			Vector:  settings.Retrieval.WeightVector,
			Keyword: settings.Retrieval.WeightKeyword,
		},
	}
	response.SimpleOK.AbortWithGinW(c, out)
}

// RetrievalDryRunStream 处理知识库检索试运行请求（SSE，路由 /retrieval/dry-run）：
// 混合检索 → 基于上下文生成回答 → RAGAS 风格量化评估。所有校验在建 SSE writer 之前
// 完成，失败仍以普通 JSON 错误响应；writer 就绪后阶段事件以 stage 事件、模型增量以
// 带 stage 的 delta 事件实时推送，成功以 done 事件（完整结果含 meta）收尾，致命
// 错误以 error 事件结束。
func RetrievalDryRunStream(c *gin.Context, deps views.Deps) {
	tenant, ok := middlewares.RequireTenant(c)
	if !ok {
		return
	}
	comps := requireAiEnabled(c, deps)
	if comps == nil {
		return
	}
	var in DryRunIn
	if err := defaults.Set(&in); err != nil {
		response.CreateAccidentError(err).AbortWithGinH(c)
		return
	}
	if err := c.ShouldBindBodyWithJSON(&in); err != nil {
		response.CreateBadBodyError(err).AbortWithGinH(c)
		return
	}
	opts := []retriever.Option{knowledge.WithTenant(tenant)}
	if len(in.DocIDs) > 0 {
		opts = append(opts, knowledge.WithDocIDs(in.DocIDs))
	}
	if in.TopK > 0 {
		// 试运行显式指定条数时按固定值检索：自适应条数会让「同参数复跑」的对比失去可比性
		opts = append(opts, knowledge.WithRetrieveMaxTopK(in.TopK), knowledge.WithAdaptiveTopK(false))
	}
	if in.Candidates > 0 {
		opts = append(opts, knowledge.WithCandidates(in.Candidates))
	}
	opts = append(opts, knowledge.WithFusion(in.Fusion))
	if in.Weights.Vector != 0 || in.Weights.Keyword != 0 {
		opts = append(opts, knowledge.WithWeights(retrieval.FusionWeights{Vector: in.Weights.Vector, Keyword: in.Weights.Keyword}))
	}
	sseWriter := sse.NewSSEWriter(c.Writer)
	// 阶段事件映射：增量输出事件（状态为 none）走 delta 事件（携带阶段标识），状态事件走 stage 事件
	report := func(ev contract.StageEvent) error {
		if ev.Status == contract.EvalStatusNone {
			return sseWriter.SendStageDelta(string(ev.Stage), ev.Delta)
		}
		return sseWriter.SendStage(ev)
	}
	out, err := comps.Retriever.DryRun(c, in.Query, report, middlewares.GetLanguage(c).String(), opts...)
	if err != nil {
		if sendErr := sseWriter.SendError(err); sendErr != nil {
			middlewares.GetLogger(c).Warnf(c, nil, "ai dryrun: send error event failed: %v", sendErr)
		}
		return
	}
	if err := sseWriter.SendDone(out); err != nil {
		middlewares.GetLogger(c).Warnf(c, nil, "ai dryrun: send done event failed: %v", err)
	}
}
