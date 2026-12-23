// 本文件声明 agent 包的对外契约类型：请求上下文、运行上下文、依赖集合与槽位句柄。
package agent

import (
	"context"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"zhongkuisec.com/zhongkui/internal/domain/ai/capability"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/contract"
	"zhongkuisec.com/zhongkui/internal/domain/ai/tools"
	"zhongkuisec.com/zhongkui/internal/models"
	modelsai "zhongkuisec.com/zhongkui/internal/models/ai"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	"zhongkuisec.com/zhongkui/internal/pkg/serializer"
)

// Request 是一轮对话的业务上下文。它有意与消息类型无关；turns 通过泛型
// RunContext 注入它。
type Request struct {
	// Query 是当前用户查询。
	Query string
	// TenantName 限定知识检索和记忆的租户。
	TenantName string
	// DocIDs 可选地限定知识检索的文档范围。
	DocIDs []uint
	// SessionID 是持久化的会话 ID（无状态运行时为 0）。
	SessionID uint
	// UserUnionID 是所属用户 UnionID（users.union_id）。
	UserUnionID serializer.HexUUID
	// AgentKind 选择提示词和记忆分区。
	AgentKind models.AgentKind
	// BusinessData 是用于提示词的脱敏业务快照。
	BusinessData contract.BusinessData
	// Thinking 为 "on"/"off"/""，用于按请求设置模型选项；取值来自枚举类 thinkingMode。
	Thinking llm.ThinkingMode
	// Slot 是实际生效的 LLM 槽位。
	Slot models.Slot
	// ReviewValve 是会话级审批阀门。
	ReviewValve models.ReviewValve
	// SkillName 是本轮选用技能的名称，空表示未选技能（不注入技能指引段）。
	SkillName string
	// SkillDescription 是本轮选用技能的说明，空表示未提供说明。
	SkillDescription string
	// SkillContent 是本轮选用技能的正文指引，空表示未选技能（不注入技能指引段）。
	SkillContent string
	// SystemHint 是本轮附加的系统级约束，追加在系统提示词末尾；空表示不附加。
	SystemHint string
}

// RunContext[M] 会在 Runner.Run 之前注入 ctx。GenModelInput 读取它以
// 组装模型输入（系统提示词、摘要、记忆、历史、查询）。
type RunContext[M adk.MessageType] struct {
	// History 是当前用户消息之前的持久化历史，已规范化为
	// M。
	History []M
	// Request 是业务上下文。
	Request Request
	// Summary 是会话的滚动摘要。
	Summary string
	// Memories 是召回的长时记忆命中项。
	Memories []contract.MemoryHit
}

// MemoryService 是 agent 和 turns 所需的
// 记忆/压缩能力。
type MemoryService interface {
	// Recall 按租户与查询召回相关长时记忆。
	Recall(ctx context.Context, tenantName string, agentKind models.AgentKind, sessionID uint, userUnionID serializer.HexUUID, query string) ([]contract.MemoryHit, error)
	// Summarize 为会话生成滚动摘要。
	Summarize(ctx context.Context, session *modelsai.AgentSession, evicted []*modelsai.AgentMessage) (string, uint, error)
	// CompactStream 以流式方式压缩上下文。
	CompactStream(ctx context.Context, session *modelsai.AgentSession, evicted []*modelsai.AgentMessage, reason string, metrics contract.CompactionMetrics, onDelta func(string) error) (*contract.CompactResult, error)
	// Writer 返回长期记忆写入器。
	Writer() tools.MemoryWriter
}

// ModelSet 是按槽位的模型表。Kinds 选择槽位使用的消息表示；Options 提供
// 按请求的模型选项（thinking/额外 body）。
type ModelSet struct {
	// Chat chat 消息表示下的按槽位模型。
	Chat map[models.Slot]model.BaseModel[*schema.Message]
	// Agentic responses 消息表示下的按槽位模型。
	Agentic map[models.Slot]model.BaseModel[*schema.AgenticMessage]
	// Kinds 各槽位使用的消息表示。
	Kinds map[models.Slot]llm.APIMode
	// Options 各槽位的按请求模型选项构造器。
	Options map[models.Slot]func(thinking llm.ThinkingMode) []model.Option
}

// Deps 是 agent 的装配依赖集合。
type Deps struct {
	// Models 是按槽位的模型表（必填）。
	Models ModelSet
	// Params 是行为参数读取器（必填）。
	Params *config.Params
	// Memory 是长期记忆服务（可选）。
	Memory MemoryService
	// Logger 是日志器（可选）。
	Logger *logging.Logger
	// Tools 是所有槽位都可用的内置/MCP 工具。
	Tools []tool.BaseTool
	// ToolInfos 是与 Tools 对应的 schema。
	ToolInfos []*schema.ToolInfo
	// ToolRefs 按工具名索引的来源引用（来源 / 所属 MCP 服务器 / 版本），供审核日志记录工具出处；
	// 未提供时审核日志的来源字段留空。
	ToolRefs map[string]tools.Ref
	// ToolBlacklist 工具级租户黑名单（工具名 → 被拉黑租户集合），每次模型调用前按本次运行所属
	// 租户过滤工具 schema，并在执行处拦截被拉黑工具的调用；nil 表示无黑名单（全部租户可用）。
	ToolBlacklist tools.TenantBlacklist
	// ClientTools 是已启用的 client 工具名集合（ask_user / api_invoke）；nil 表示未提供门控，
	// 按全部启用处理（供嵌入式与测试装配使用）。生产装配由已启用工具的 schema 派生。
	ClientTools map[string]bool
	// Capabilities 返回供 api_invoke 使用的平台能力快照。
	Capabilities func() []capability.Capability
	// ChatResolver 按槽位解析辅助聊天客户端（审核/下一步）。
	ChatResolver func(models.Slot) (model.BaseChatModel, error)
	// Checkpoints 是 eino 检查点存储（中断/恢复所必需）。
	Checkpoints adk.CheckPointStore
	// SlotContextLimit 解析槽位的上下文窗口大小（可选）。
	SlotContextLimit func(models.Slot) int
}

// SlotHandle[M] 是某个槽位构建好的 agent。
type SlotHandle[M adk.MessageType] struct {
	// Slot 是 LLM 槽位。
	Slot models.Slot
	// Kind 是消息表示（对话模型接口形态）。
	Kind llm.APIMode
	// Agent 是 ADK agent。
	Agent adk.TypedAgent[M]
	// Runner 驱动 Run/Resume 并处理检查点。
	Runner *adk.TypedRunner[M]
	// Options 构建按请求的模型选项（thinking/额外 body）。
	Options func(thinking llm.ThinkingMode) []model.Option
}

// NewInput 构建一次运行的 ADK 输入。模型输入消息是历史；GenModelInput
// 会追加当前用户查询和提示词各段落。
func (h *SlotHandle[M]) NewInput(rc RunContext[M]) *adk.TypedAgentInput[M] {
	return &adk.TypedAgentInput[M]{
		Messages:        rc.History,
		EnableStreaming: true,
	}
}
