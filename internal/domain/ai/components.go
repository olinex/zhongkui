// Package ai 是 AI 助手（RAG + Agent）的运行时装配层：以数据库模型注册表 `llm_models` 与档位
// 绑定 `llm_bindings` 作为 LLM 接入配置的唯一事实来源，收敛「档位 → 模型端点配置」的映射、行为
// 参数（`agent_params`）、可用组件的组装、变更热重载与端点探活，供视图层与依赖状态探测共用。
//
// 本包只负责装配：知识索引与检索在 knowledge / retrieval，记忆在 memory，会话持久化在 session，
// 工具实现在 tools，Agent 执行在 agent，回合驱动在 turns。Runtime 以原子快照持有已装配的组件，
// 启动期与配置变更时整体重建；Components.Enabled 是「AI 是否完整可用」的统一判据。
package ai

import (
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/components/tool"

	"zhongkuisec.com/zhongkui/internal/domain/ai/agent"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/domain/ai/memory"
	"zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/domain/ai/skill"
	"zhongkuisec.com/zhongkui/internal/domain/ai/turns"
	"zhongkuisec.com/zhongkui/internal/pkg/llm"
)

// Components 聚合 AI 助手（RAG + Agent）运行所需的全部组件：ADK Agent 运行时（Agent）、
// TurnLoop 会话驱动（Turns）、知识库索引（Knowledge）、知识库检索器（Retriever）、会话持久化
// （session.Store）、技能资源存储（skill.Store）、行为参数解析器（Params）与已启用的工具清单
// （Tools）。由本包的运行时（Runtime）依据数据库模型注册表装配，并经请求中间件注入视图层；
// AI 未启用时各执行组件为 nil，视图层以 Enabled 统一判断。
type Components struct {
	// Agent ADK Agent 运行时（AI 未启用时为 nil）
	Agent *agent.Executor
	// Turns TurnLoop 会话驱动（AI 未启用时为 nil）
	Turns *turns.Manager
	// Knowledge 知识库索引（AI 未启用时为 nil）
	Knowledge *knowledge.Knowledge
	// Retriever 知识库混合检索器（AI 未启用时为 nil）
	Retriever *knowledge.Retriever
	// Sessions 会话持久化（AI 未启用时为 nil）
	Sessions *session.Store
	// Skills 技能资源存储（AI 未启用时为 nil）
	Skills *skill.Store
	// Memory 会话记忆服务（滚动摘要 / 会话压缩 / 长期记忆检索；AI 未启用时为 nil）
	Memory *memory.Service
	// Params 行为参数解析器（始终非 nil）
	Params *config.Params
	// Tools 已启用的工具（AI 未启用时为空），视图层 / Agent 由它取得工具清单与 schema；
	// AI 启用但无启用工具时为空切片（非 nil）
	Tools []tool.BaseTool
}

// Enabled 报告 AI 能力是否已完整装配（未启用或装配不完整时返回 false）。
func (c *Components) Enabled() bool {
	return c != nil && c.Agent != nil && c.Turns != nil && c.Knowledge != nil && c.Sessions != nil && c.Memory != nil && c.Params != nil && c.Tools != nil
}

// requestOptionsFn 把模型客户端的 RequestOptions 收敛为 agent 需要的函数形态；客户端
// 不支持该可选能力时返回空选项（不注入任何高级请求字段）。
func requestOptionsFn(client any) func(thinking llm.ThinkingMode) []model.Option {
	if provider, ok := client.(interface {
		RequestOptions(llm.ThinkingMode) []model.Option
	}); ok {
		return provider.RequestOptions
	}
	return func(llm.ThinkingMode) []model.Option { return nil }
}
