package llm

import (
	"zhongkuisec.com/zhongkui/internal/domain/ai/llmaccess"
	// 标准库
	"time"

	// 第三方
	"github.com/gin-gonic/gin"

	// 项目内部

	"zhongkuisec.com/zhongkui/internal/adapter/http/middlewares"
	"zhongkuisec.com/zhongkui/internal/adapter/http/response"
	"zhongkuisec.com/zhongkui/internal/adapter/http/views"
	aimodel "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/hotsync"
	pkgllm "zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// 配置面写路径的变更种类标识：作为发布原因的后缀（reason = "ai-<kind>"）。
// 订阅端收敛语义为整体重建运行时，不解读种类，仅用于审计与排障。
const (
	// configKindModel 模型注册表（llm_models）发生增删改
	configKindModel = "model"
	// configKindBinding 档位绑定（llm_bindings）发生增删改
	configKindBinding = "binding"
	// configKindParam Agent 行为参数覆盖（agent_params）发生增删改
	configKindParam = "param"
	// configKindMcp MCP 服务器注册表（mcp_servers）发生增删改
	configKindMcp = "mcp"
	// configKindTool 工具注册表（llm_tools）发生增删改
	configKindTool = "tool"
)

// verifyEmbeddingCompat 取 core 库 knowledge_chunks.embedding 列的维度，交由
// llmaccess.VerifyEmbeddingCompat 完成「端点实际维度 vs 列维度」的兼容性判定（两步探测的顺序
// 与判定规则见该函数），本函数只负责取列维度：列不可用时返回按请求语言本地化的 400 拒绝，
// 其余探测与判定失败转成错误。二者同为「绑定 embedding 档位」的前置校验：不兼容时由调用方
// 以 400 拒绝请求。
func verifyEmbeddingCompat(c *gin.Context, deps views.Deps, cfg pkgllm.ModelConfig) (int, error) {
	db := deps.Core.Database(c)
	colDim, found, err := llmaccess.ChunkEmbeddingDimension(c, db)
	if err != nil {
		return 0, errors.WithStack(err)
	}
	if !found {
		return 0, response.CreateBadBodyMessageError("llmKnowledgeIndexUnavailable")
	}
	return llmaccess.VerifyEmbeddingCompat(c, cfg, colDim)
}

// modelConfigOf 把模型注册表记录映射为模型端点配置（含解密后的明文凭据）。
// 供连通性测试复用：ai 只导出「档位绑定 → 端点配置」的映射，未导出的模型可直接测试。
// 高级请求配置（extra_body）与思考开关的开/关取值须为合法 JSON，解析失败即返回英文错误
// （不静默降级），由调用方拒绝请求或记为事故。
func modelConfigOf(m *aimodel.LlmModel) (pkgllm.ModelConfig, error) {
	extraBody, err := pkgllm.ParseExtraBody(m.ExtraBody)
	if err != nil {
		return pkgllm.ModelConfig{}, errors.WithStack(err)
	}
	thinkingOnValue, err := pkgllm.ParseJSONValue(m.ThinkingOnValue)
	if err != nil {
		return pkgllm.ModelConfig{}, errors.WithStack(err)
	}
	thinkingOffValue, err := pkgllm.ParseJSONValue(m.ThinkingOffValue)
	if err != nil {
		return pkgllm.ModelConfig{}, errors.WithStack(err)
	}
	return pkgllm.ModelConfig{
		Name:             m.Name,
		Kind:             m.Kind,
		BaseURL:          m.BaseURL,
		APIKey:           string(m.APIKeyData()),
		Model:            m.ModelName,
		Timeout:          time.Duration(m.TimeoutSeconds) * time.Second,
		Temperature:      m.Temperature,
		MaxTokens:        m.MaxTokens,
		ContextTokens:    m.ContextTokens,
		Dimensions:       m.Dimensions,
		ExtraBody:        extraBody,
		ThinkingField:    m.ThinkingField,
		ThinkingOnValue:  thinkingOnValue,
		ThinkingOffValue: thinkingOffValue,
	}, nil
}

// afterConfigWrite 五组写路径（模型 / 档位绑定 / Agent 参数 / MCP 服务器 / 工具）统一的
// 提交后置动作：经统一配置变更总线发布一次 AI 域变更信号，由总线先收敛本进程运行时
// （整体重建，配置立即生效），再广播通知其它进程同样收敛。
// 总线未装配时仅记录告警；发布失败（本地重建失败）同样只记录告警，不阻断已提交的业务
// 变更（DB 已提交；重建失败时运行时按 AI 运行时约定保留上一可用快照）。
func afterConfigWrite(c *gin.Context, deps views.Deps, kind string, name string) {
	if deps.HotSync == nil {
		middlewares.GetLogger(c).Warnf(c, nil, "ai config change bus is not assembled, skip publishing, kind=%s, name=%s", kind, name)
		return
	}
	// AI 运行时配置是平台级配置：租户留空，不随请求租户填充
	if err := deps.HotSync.Publish(c, hotsync.ScopeAI, "", name, "ai-"+kind); err != nil {
		middlewares.GetLogger(c).Warnf(c, nil, "publish ai change failed after %s write, name=%s, err=%v", kind, name, err)
	}
}
