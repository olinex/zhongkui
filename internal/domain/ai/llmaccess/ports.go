// 本文件声明能力包共用的最小接口：向量化、对话生成与模型名查询。接口只描述能力消费者真正
// 需要的方法集，使各能力包单向依赖而不引入装配细节。

package llmaccess

import (
	"context"

	"github.com/cloudwego/eino/components/embedding"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/models"
)

// Embedder 是向量化客户端的最小接口；*llm.EmbedClient 与 eino 实现均满足。
type Embedder interface {
	// EmbedStrings 把一批文本向量化
	EmbedStrings(ctx context.Context, texts []string, opts ...embedding.Option) ([][]float64, error)
}

// UsageEmbedder 是能报告 token 用量的向量化客户端（*llm.EmbedClient 天然满足），
// 调用方经类型断言取可选能力，不支持时回退无用量路径。
type UsageEmbedder interface {
	// EmbedStringsWithUsage 把一批文本向量化并返回 token 用量
	EmbedStringsWithUsage(ctx context.Context, texts []string, opts ...embedding.Option) ([][]float64, embedding.TokenUsage, error)
}

// ChatResolver 按档位解析对话模型（使用者侧行为契约）：由上层装配方实现，能力包按需调用它
// 取回对话客户端，从而在同一流程内支持按请求切换模型而不重建装配。
type ChatResolver = func(slot models.Slot) (model.BaseChatModel, error)

// ChatModelNamer 是能报告自身模型名的对话客户端的最小接口（*llm.ChatClient 天然满足）。
type ChatModelNamer interface {
	// ModelName 返回供应商侧的模型名
	ModelName() string
}

// ChatGenerator 是能力包所需的最小对话接口；*ChatClient 与 eino 实现均满足。
// 重排与评估使用非流式 Generate；dry-run 的流式链路使用 Stream 以实时透传模型输出。
type ChatGenerator interface {
	// Generate 非流式生成一次对话
	Generate(ctx context.Context, messages []*schema.Message, opts ...model.Option) (*schema.Message, error)
	// Stream 流式生成一次对话
	Stream(ctx context.Context, messages []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error)
}
