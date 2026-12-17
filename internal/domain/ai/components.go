// Package ai 是 AI 助手（RAG + Agent）的完整实现层：知识库索引与混合检索、会话持久化、
// 对话执行器（Agent）与质量评估，以及运行时装配（以数据库模型注册表 `llm_models` 与档位绑定
// `llm_bindings` 作为 LLM 接入配置的唯一事实来源，收敛「档位 → 模型端点配置」的映射、行为参数
// （`agent_params`，出厂值由 migrate fixture 注入）、可用组件的组装、变更热重载与端点探活），
// 供 HTTP 视图层与依赖状态探测共用。本包不读取任何 LLM 配置文件。
//
// ## 运行时与分层
//
// 本包围绕进程级运行时 Runtime 组织：Runtime 以原子快照保存「已装配的组件与 LLM 接入配置」，
// 启动期与配置变更时整体重建，使调用方（视图层、worker 的解析处理器、功能开关）每次取用的是
// 当前快照而非启动瞬间固化的指针——旧指针在重建后即过期。快照中的 Components 聚合对话执行器
// Agent、知识库索引 Knowledge、混合检索器 Retriever、会话存储 Sessions、记忆服务 Memory、
// 行为参数 Params 与已启用工具 Tools；Components.Enabled 是「AI 是否完整可用」的统一判据，
// 未启用时执行组件为 nil，而 Params 始终非 nil。Runtime.Enabled / Runtime.DisabledReason 向
// internal/domain/features 报告可用性与原因，本包只陈述事实、不解读文案。
//
// ## 配置来源与枚举
//
// 档位（Slot）、工具来源（ToolSource）、记忆种类与状态（MemoryKind / MemoryStatus）、会话状态
// （SessionStatus）与消息角色（MessageRole）等枚举的类型和取值统一声明于 internal/models/enum.go，
// 模型类型（llm.ModelKind）声明于 internal/pkg/llm，本包只引用、不重定义；
// 「档位 → 模型」的绑定取自 `llm_bindings`，行为参数（agent.maxToolRounds、
// agent.maxToolResultBytes、`memory.*`、`knowledge.chunking.*` 等）取自 `agent_params` 并经
// Params 解析，出厂值随 `002_fixtures.sql` 注入。因此本包行为完全由数据库驱动，不存在
// 「配置文件 + 数据库」两份事实。
//
// ## Agent 编排与记忆注入
//
// 对话执行由 agentkit 承载：每个对话档位构建一个 eino ADK TypedChatModelAgent 与 TypedRunner，
// 消息表示（chat / responses）由该档位模型的 api_mode 决定；工具循环、工具级中断 / 续跑与
// checkpoint 均由 ADK 原生提供，轮数受 agent.maxToolRounds 约束、单次工具结果受
// agent.maxToolResultBytes 截断。会话生命周期由 turns.Manager 的 TurnLoop 驱动：加载历史、
// 处理抢占 / 中止、把运行事件投影为领域事件并持久化消息与交互。
//
// 送入模型的消息按固定顺序装配：系统提示 → 会话摘要 → 长期记忆分节 → 窗口历史 → 用户消息；
// 用户消息自身由「业务数据段 + 提问段」拼成。短期记忆以「条数 + 字节」双预算维护窗口，
// 超窗内容滚动压缩为摘要写回会话；检索失败一律降级告警而绝不中断生成。
//
// ## RAG 检索
//
// 会话内的检索由内置工具 knowledge_search 按需发起（模型自行
// 决定时机与查询、可多次调用；租户与文档限定由运行上下文注入，模型入参只有 query）；
// 图内不设固定的检索节点；Retriever.DryRun 与检索试运行链路不经工具编排。
//
// Retriever.Retrieve 走「向量路 + 关键词路」双通道：向量路按 embedding 的余弦距离（<=>）召回，
// 关键词路按 tsvector 全文检索（@@ plainto_tsquery）；两路结果经 RRF（fuseRRF，rrfK = 60）或
// 加权（fuseWeighted）融合，随后按内容做 4-gram Jaccard 相似度去重（dedupeSimilarResults，
// 阈值 0.8，保留排序更靠前者），再经重排与 topK 截断返回。去重只拦截内容实质相同的分块，不影响
// 分块接缝处的正常重叠。DryRun 提供不落库的检索预览；命中后异步回写 `use_count` / `last_used_at`
// （TouchUsage），失败仅告警不影响检索结果。Knowledge.IndexDocument 按 knowledge.chunking.size /
// overlap 切块并向量化，Reindex 重建、DeleteDocument 清理，BuildChunkOverview 为分块明细页
// 汇总概览。
//
// ## 长期记忆
//
// MemoryStore.Write 先按规范化正文的 sha256 精确去重，再对近邻做余弦语义合并
// （memory.dedupeThreshold），仅当两者都不命中时新增一行，并同步向量列与全文检索列；
// MemoryStore.Retrieve 复用与 RAG 相同的「向量 + 关键词 → RRF → 内容去重 → topK」管线，受
// memory.maxItems / memory.maxItemBytes 约束。记忆按「租户 + Agent 类型 + 会话」归属与
// 隔离，SessionID 为空的写入被拒绝，避免产生无会话归属的记忆。Memory 另提供 Summarize /
// Compact / GenerateTopic / Recall，均取 flash 档位，保证记忆维护的低成本。
//
// ## 会话与工具
//
// session.Store 持久化会话与消息（创建 / 重命名 / 启停 / 删除、追加与分页读取、会话摘要回写），
// 以 contract.ErrSessionNotFound / contract.ErrMessageNotFound（session 保留同值别名）区分未找到场景；StreamRun 在流式生成前后完成历史
// 加载、用户消息落库与助手消息落库。llmconfig.Store.LoadTools 依据数据库中的启用工具装配
// llmconfig.ToolSet（含 mcp 分组拨号与内置工具），工具契约与内置实现见 internal/domain/ai/tools。
//
// ## 设计要点
//
// 分块概览（`BuildChunkOverview`）为读时派生：只读 `knowledge_chunks` 的 `chunk_index`/`heading_path`/`content`
// 聚合摘要与逐块明细，不改表、不改索引写入路径；`Stale` 表示索引落后于正文（`sha256(content) != doc.Hash`），
// 结构单元识别复用切片器解析（`DescribeChunk`），标题为硬边界只存在于 `heading_path`、不进分块正文。
//
// 检索试运行（`Retriever.DryRun`）以 SSE 流式上报：`contract.EvalReporter` 为函数类型别名（非单方法接口），逐阶段
// 上报 `start`/`done`/`failed` 与增量 `delta`，并汇总各次调用耗时与 token（`DryRunMeta`）；除一次确定性检索外
// 有 `answer` / `chunkRelevance` / `claims` / `reverseQuestions` / `suggestions` 五个 LLM 阶段，任一阶段失败一律
// 降级为 warning、对应指标置 0，绝不中断整条链路（`suggestions` 阶段即使回答生成失败也执行）；指标为自研轻量
// 实现。DryRun 不落库、不经工具编排（评估对象是确定性检索管线本身）。
//
// MCP 工具装配：仅支持远程传输 `streamable_http` 与 `sse`，不支持 stdio 本地进程（schema 层无
// command/args/env）；单个 MCP 服务器的连接/握手/工具清单失败只跳过该服务器的工具并告警，不使快照重建
// 失败（区别于「配置非法」的整包回退）；快照持有 MCP 会话关闭句柄，`Invalidate` 替换后须关闭旧快照连接。
//
// 会话短主题由 `Memory.GenerateTopic` 依据首条用户消息生成并写入 `agent_sessions.title`（只生成一次），
// 生成失败回退为按 64 字节截断（`SessionTopicFallback`）且绝不阻断会话创建。
//
// 档位选型（Agent 侧）：本次运行的档位按「显式 `Slot` → 调用点声明的 `DeclaredSlot` → 参数
// `agent.defaultSlot`」三级回退解析（`resolveInputSlot`）；指定了未绑定的档位一律返回英文错误，
// 绝不静默切换到其他档位；`embedding` 槽位只承担向量化、不参与对话档位选择。
package ai

import (
	"github.com/cloudwego/eino/components/tool"
	"zhongkuisec.com/zhongkui/internal/domain/ai/agentkit"
	"zhongkuisec.com/zhongkui/internal/domain/ai/config"
	"zhongkuisec.com/zhongkui/internal/domain/ai/knowledge"
	"zhongkuisec.com/zhongkui/internal/domain/ai/memory"
	"zhongkuisec.com/zhongkui/internal/domain/ai/session"
	"zhongkuisec.com/zhongkui/internal/domain/ai/skill"
	"zhongkuisec.com/zhongkui/internal/domain/ai/turns"
)

// Components 聚合 AI 助手（RAG + Agent）运行所需的全部组件：ADK Agent 运行时（Agent）、
// TurnLoop 会话驱动（Turns）、知识库索引（Knowledge）、知识库检索器（Retriever）、会话持久化
// （session.Store）、技能资源存储（skill.Store）、行为参数解析器（Params）与已启用的工具清单
// （Tools）。由本包的运行时（Runtime）依据数据库模型注册表装配，并经请求中间件注入视图层；
// AI 未启用时各执行组件为 nil，视图层以 Enabled 统一判断。
type Components struct {
	// Agent ADK Agent 运行时（AI 未启用时为 nil）
	Agent *agentkit.Runtime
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
