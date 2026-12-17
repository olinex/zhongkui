# AI 运行时规范（回合 / 事件 / 交互 / 提示词）

文内「见「X」」指本册同名小节或根 `AGENTS.md`；跨册引用会写明文件名。

## 摘要（先读这一节；足够即止）

- 分层：子包禁止 import 根包；`session` / `knowledge` / `memory` 禁止 import `agentkit` / `turns` / `assistant`；共享值类型归 `contract`。
- TurnLoop：每会话一个 `adk.TurnLoop`，脱管上下文（`context.WithoutCancel`），禁止持有 `*gin.Context`；浏览器断开只 detach SSE。
- 单会话单活跃回合：新提问在工具调用后安全点抢占旧回合；禁止按 HTTP 连接生命周期取消回合。
- 事件：全部服务端输出为领域事件（唯一协议在 `assistant/types.go`），SSE 仅 `id:` + `data:` 行；投影器是块序号唯一分配点。
- 历史与实时同构：`/render` 与实时流共用块构建逻辑；审批 / 问卷 / 下一步统一落 `agent_interactions`。
- 状态机：四主状态由 `StateOf(facts)` 全函数派生，不写状态列；优先级 `running > waiting > locked > paused`。
- 守卫：`CanSend` 仅 paused；`CanCancel` 仅 running / waiting；拒绝映射业务码 1305 / 1306。
- 挂起现场无过期；checkpoint 是唯一引擎现场；截断 / 删除会话须作废现场并级联清理。
- 审批：四档 `auditLevel` × 三档 `reviewValve` 在 `NeedsHumanReview` 单点合成；client 工具一律由前端执行。
- 提示词：送入模型的中文；必须经 eino message template 渲染；JSON 键 / 枚举值 / 工具名保持英文。
- 超时：流式禁止整请求超时（自定义 HTTPClient）；非流式按热参数重试；禁止注入 `response_format`。
- 记忆：隔离维度 = 租户 + 属主 + Agent 类型 + 来源会话；无会话运行不写不读；管理端不提供新增 / 编辑。
- 压缩：容量取 `llm_models.context_tokens`；即时估算与真实测量分口径；只折叠前缀、不删消息。
- 细则见下文各节。

## 细则

### `internal/domain/ai` 分层与依赖规则

`internal/domain/ai` 按职责拆分为单向依赖的子包，根包只承担运行时装配（`Runtime` / `Components` / 探活入口），不得再承载领域逻辑：

| 包                        | 职责                                                                                           | 允许依赖                                                                                                                                      |
| ------------------------- | ---------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| `internal/domain/ai`             | 运行时装配（`Runtime` / `Components`）与探活入口                                               | 以下全部                                                                                                                                      |
| `internal/domain/ai/contract`    | 跨能力共享的线协议与值对象（无行为）及其枚举注册                                               | `internal/models`、`internal/pkg`                                                                                                             |
| `internal/domain/ai/port`        | 跨包小接口（`Embedder` / `ChatResolver` / `ChatGenerator` / `ChatModelNamer`）与向量化用量助手 | eino、`contract`、`internal/models`、`internal/pkg`                                                                                           |
| `internal/domain/ai/config`      | 行为参数与工具元信息注册表                                                                     | `contract`、`internal/pkg`                                                                                                                    |
| `internal/domain/ai/llmconfig`   | LLM 运行配置读取与快照（模型/绑定/参数）及工具装配（含 MCP 拨号与降级）                        | `contract`、`config`、`llminfra`、`internal/domain/ai/tools`（含 `mcp`）、`internal/models`、`internal/pkg`                                          |
| `internal/domain/ai/llminfra`    | LLM 基础设施（探活、embedding 维度校准与兼容、MCP 探活）                                       | `contract`、`port`、`internal/pkg/llm`、`internal/pkg/database`、`internal/domain/ai/tools/mcp`                                                      |
| `internal/domain/ai/retrieval`   | 检索结果类型与融合/去重/排序算法                                                               | eino/schema、`internal/models`、`internal/pkg`                                                                                                |
| `internal/domain/ai/audit`       | 审核分级策略与批量评估器                                                                       | `contract`、`config`、`port`、`internal/models`                                                                                               |
| `internal/domain/ai/interaction` | 交互状态派生与操作守卫                                                                         | `internal/models`、`internal/pkg`                                                                                                             |
| `internal/domain/ai/session`     | 会话聚合持久化（会话/原生消息/交互/挂起元数据/压缩检查点/回滚分叉）                            | `contract`、`internal/models`、`internal/pkg`                                                                                                 |
| `internal/domain/ai/knowledge`   | 知识索引、混合检索、整篇展开、dry-run 评估、分块概览、检索适配器                               | `retrieval`、`contract`、`config`、`port`、`internal/domain/ai/tools`（仅契约）                                                                      |
| `internal/domain/ai/memory`      | 长期记忆存储/检索、摘要与压缩、主题与抽取                                                      | `retrieval`、`contract`、`config`、`port`、`internal/domain/ai/tools`（仅契约）、`internal/models`                                                   |
| `internal/domain/ai/msgops`      | 泛型消息构造/提取/规范化（`*schema.Message` ⇄ `*schema.AgenticMessage`）                       | eino/schema、`internal/pkg`                                                                                                                   |
| `agentkit`                | ADK Agent / Runner、middleware、client 工具、checkpoint、压缩/指标/下一步/提示词优化           | eino、eino-ext、`contract`、`config`、`audit`、`retrieval`、`knowledge`、`capability`、`internal/domain/ai/tools`、`internal/models`、`internal/pkg` |
| `internal/domain/ai/assistant`   | AI 助手 SSE 事件协议（信封 / 内容块 / 回合载荷与事件构造器）                                   | `contract`、`retrieval`、`internal/models`                                                                                                    |
| `internal/domain/ai/turns`       | TurnLoop 会话驱动、抢占/中止、事件缓冲、checkpoint 续跑                                        | `agentkit`、`assistant`、`msgops`、`knowledge`、`contract`、`config`、`session`、`internal/models`、`internal/pkg`                            |

硬性约束：

- 任何子包禁止 import 根包 `internal/domain/ai`；`session` / `knowledge` / `memory` 禁止 import `agentkit` / `turns` / `assistant`。
- `agentkit` 只通过自身 `Deps` 声明的组合接口使用模型、记忆与工具能力，生产装配在根包完成；`turns` 只通过 `Deps` 取用运行时与会话存储。
- 同一份数据全模块只允许一个类型定义：`PendingCall`、`ToolResumeResult`、`BusinessData`、`MemoryHit`、`Interaction` 等共享值类型一律归 `contract`；领域事件与内容块载荷（`assistant.*`）只在 `assistant` 声明，不得在视图层另建平行协议结构。
- 新增能力时先判定归属包再落笔：协议/值类型进 `contract`，纯算法进 `retrieval` 或能力包，跨包接口进 `port`，禁止在根包、`agentkit` 或 `turns` 内就地新增领域实现。

### AI 回合生命周期与连接解耦（TurnLoop）

- **脱管上下文 + 禁止 gin 逃逸**：每个会话由 `turns.Manager`（`internal/domain/ai/turns/manager.go`）持有一个 `adk.TurnLoop[*ChatItem, M]`；`New` 以 `context.WithoutCancel(ctx)` 派生进程级上下文，`genericSessionLoop.start` 在独立 goroutine 中 `loop.Run(detached)`。运行上下文只承载普通 `context.Context`，**禁止持有 `*gin.Context`**（handler 返回后不可再用）。浏览器断开（关抽屉 / 刷新 / 断网）只 detach SSE 订阅，回合继续执行；最后一名订阅者退订后按 `agent.runDetachGraceSeconds` 宽限，到期仍无订阅者则自动中止（`<=0` 关闭自动中止）。`turns.Manager` 经 `Deps.Agents()` 在使用时解析当前 `agentkit.Runtime`，跨配置热重载存活。
- **单会话单活跃回合 + 抢占**：`turns.Manager.Chat` 以会话 `turnMu` 串行化启动；新提问经 `loop.Push(item, adk.WithPreempt(adk.AfterToolCalls))` 在工具调用后的安全点抢占旧回合，旧流以 `turn.preempted` 结束、新回合重新 `turn.started`；禁止按 HTTP 连接生命周期取消回合。
- **领域事件内存缓冲 + 可重连 SSE**：`OnAgentEvents` 把 `TypedAgentEvent[M]` 投影为领域事件写入每会话有界内存缓冲（`internal/domain/ai/turns/buffer.go`），SSE 只是订阅者，绝不与生成绑定。契约：`POST /agent/:sessionID/chat`（启动 / 抢占）、`GET /agent/:sessionID/render`（历史快照 + 当前缓冲后结束）、`POST /agent/:sessionID/action`（审批 / 问卷续跑）、`POST /agent/:sessionID/abort`、`GET /agent/:sessionID/events?after=`（运行中重连）。所有流均为领域事件的 SSE 行（`id:` 游标 + `data: <json>`），事件类型在 JSON 信封内，不使用 SSE `event:` 行。
- **刷新后恢复**：`turns.Manager.State` 返回 `Running` / `RunID` / `Interrupted` / `PendingInterruptIDs` / `UserTurns` / `LastErr`；`RunID` 经 `/status` 的 `liveRun.runID` 下发，前端刷新 / 重开抽屉 / 另一标签页打开运行中会话时据此订阅 `/events?after=` 续播（缺失会使页面永久停留在「生成中」）。`/render` 从 `agent_messages.payload`、`agent_interactions`、`agent_sessions.pending_interrupt_id` 重建历史消息与内容块，再叠加当前回合缓冲快照。缓冲只在内存中，进程重启后仅能恢复历史与 checkpoint 现场。
- **回合落库**：`OnAgentEvents` 在回合收敛时把结果持久化为 `agent_messages.payload`（eino 原生消息 JSON，`message_kind` 为 `chat` / `responses`）与 `agent_interactions`（审批 / 问卷 / 下一步），并推进消息序号；挂起时另写 `agent_sessions.pending_interrupt_id` 与 `agent_runs`（`checkpoint_id` / `slot` / `pending_calls`（含 `interrupt_id`）/ `citations` / `anchor_message_id` / `status`）。落库一律走 `context.WithoutCancel(ctx)`，禁止只在 done 时一次性追加、禁止把中断提示文案拼进正文。
- **checkpoint 是唯一引擎现场**：`agent_checkpoints` 以会话键 `session:<id>` 保存 TurnLoop/Agent 现场；挂起保留，正常完成 / 取消 / 失败删除。续跑用 `TurnLoop` 的 `Store` + `CheckpointID` 或 `Runner.ResumeWithParams`，**不回放** `agent_runs.messages`。
- **中止**：`turns.Manager.Abort` 调 `loop.Stop(adk.WithImmediate())`，等待循环收敛、以 `turn.completed(cancelled)` 结束缓冲，并作废挂起现场与 checkpoint；无在途回合时幂等。
- **运行阶段枚举**：`AgentRunPhase`（running/done/failed/cancelled/suspended）用于助手消息 `phase`，在 `internal/models/ai/enum.go` 唯一注册。
- **AI 表真外键 + 级联删除**：`agent_messages` / `agent_memories` / `agent_runs` / `agent_interactions` / `agent_session_compactions` 的 `session_id` / `tenant_name` 一律为真外键并显式 `ON DELETE CASCADE`，主键统一 `BIGSERIAL`；禁止以哨兵值做软引用。`agent_checkpoints` 按 `checkpoint_id` 独立寻址，由会话生命周期显式清理。
- **消息有序性以 `seq` 为准**：`agent_messages.seq` 为会话内单调序号（由 `agent_sessions.message_seq` 在单事务内原子分配），唯一索引 `uq_agent_messages_session_seq (session_id, user_union_id, seq)`；消息列表 / 历史窗口 / 滚动摘要游标一律按 `seq` 读写；`agent_interactions.seq` 同样会话内单调，定义交互的真实产生顺序。
- **消息读写三重限定**：消息的查询、更新与追加一律以 `session_id + tenant_name + user_union_id` 定位（写入时租户取自经校验的会话）；租户不符按会话 / 消息不存在处理，禁止只按 `session_id + user_union_id` 读写消息。
- **表结构唯一准据**：AI 表结构以 `internal/migrations/core/001_init.sql` 为唯一准据。
- **只列活跃会话**：`ListSessions` 仅返回 `status='active'` 的会话。

### 长期记忆（Long-Term Memory）

- **隔离维度固定为「租户 + 属主用户 + Agent 类型 + 来源会话」**：`agent_memories` 的记忆只在同属主、同来源会话内可见，跨越用户或会话互不检索。唯一索引 `uq_agent_memories_scope_hash` 与检索索引 `idx_agent_memories_tenant_kind` 均须包含 `user_union_id` 与 `session_id`；存储层的精确去重、语义合并与向量/关键词两路检索的 Where 及 `ON CONFLICT` 目标列一律含 `user_union_id`，禁止只按 tenant + agent_kind 过滤。
- **无会话运行不生成记忆**：无会话运行（`session_id` 为空）时 `MemoryStore.Write` 拒绝写入、`Retrieve` 直接返回空、Agent 不注入记忆运行时（`memoryToolContext` 原样返回 ctx）也不检索；`session_id` 是真外键（`ON DELETE CASCADE`），数据库拒绝悬空引用，避免落进任何会话都检索不到的孤儿桶。
- **管理端不提供新增/编辑**：记忆由 Agent 运行期经 `memory_write` 工具生成，管理接口仅保留列表 / 详情 / 删除 / 启停，`AgentMemoryCreateIn` / `AgentMemoryUpdateIn` 及其路由、RBAC 权限点与前端入口一律不得存在。
- **检索去重复用知识库文本 n-gram（4-gram Jaccard、阈值 `memory.dedupeThreshold`）**；写入去重是 sha256 精确去重 + pgvector 余弦语义合并，两者语义不同，禁止混用。

### 上下文压缩（Context Compaction）

- **容量口径按档位区分**：token 容量随绑定模型走，取自模型注册表 `llm_models.context_tokens`（创建 / 编辑 **chat** 模型时由用户提供，必填正整数；embedding 模型不涉及、留 0），不放在 agent 参数中；agent 经运行时快照按当前有效档位读取该容量（`Snapshot.SlotContextLimit`，绑定不可用 / 非对话档位为 0，即关闭占用展示与自动压缩）。触发比例仍为参数 `session.compactThresholdRatio`；会话占用取该会话**最近一条有用量记录的助手消息的真实 `PromptTokens`**（无助手消息为 0）——这是**自动压缩与压缩前度量的基线口径**（`ContextTokens`），展示口径另见下「压缩后占用」条；占用比例 = 占用 / **当前有效档位**容量，有效档位按既有解析规则（显式 `slot` → 会话 `target_model` → `agent.defaultSlot`）。
- **占用比例随档位变化**：切换档位即按新档位容量重算比例；前端容量取自 `AgentStatusOut.slots[].contextTokenLimit`，切换不额外请求。
- **自动触发条件**：`turns.Manager` 在 `GenInput` 持久化本轮用户消息**之前**按有效档位感知占用；容量 >0 且 `占用/容量 >= compactThresholdRatio` 时**强制推进滚动摘要**（折叠窗口外、尚未被摘要覆盖的全部消息，忽略 `memory.summaryMinEvictedMessages` 下限），并把 `summary_upto_seq` 推进到折叠上界；失败仅告警、绝不中断生成。
- **压缩呈现**：自动 / 手动压缩都以 `message.compress` 事件流式更新同一条助手消息的压缩块（进行中增量 → `压缩前 … · 已折叠 N 条`），压缩后占用由 `tokens_after` 估算即刻带回（见下「压缩后占用」条）；手动压缩端点 `/ai/session/:id/compact` 直接输出 SSE。静默滚动无实时块，仅在刷新 / 重进会话时随历史回显。
- **历史压缩记录随检查点持久化并回显**：压缩检查点（`agent_session_compactions`）除游标与摘要外，另落库展示度量 `tokens_before` / `folded_count` / `tokens_after`（由 `CompactionMetrics` 经 `CompressSession → CompactStream → UpdateSummaryAndCheckpoint` 传入；`tokens_after` 由 `CompactStream` 内部算得）；**三种推进原因（rolling / auto / manual）都必须落真实度量——取值与是否展示解耦**，其中 `tokens_after` 只对用户可见的压缩推进（auto / manual）落值。消息列表接口据 `upto_seq` 把记录锚定到「被折叠的最后一条消息」（`AgentMessageListGet` 按 `seq` 归并，**含静默滚动 rolling**），前端 `loadMessages` 映射为完成态压缩卡片（透传真实 `reason` 与 `tokens_after`）复用同一压缩卡片（`.zk-panel--subtle` + `.zk-chat-compress--failed` 失败态）渲染——刷新 / 重进会话后即见。静默滚动**无实时卡片**（`refreshSummary` 只落库不报事件），故仅在刷新 / 重进会话时随历史回显；自动 / 手动则实时与历史皆可见，三类共用同一卡片与文案。
- **压缩后占用（即时估算与展示口径）**：压缩本身不产生新的真实测量，故压缩完成即刻的占用由后端给出**即时估算** `tokens_after` 并随检查点落库：`estimatedCompactedTokens` 先按摘要模型用量算（压缩前占用 − 摘要 prompt tokens + 摘要 completion tokens），**用量缺失或其估值不构成缩减**时回落为**按字节折算**（新摘要与被折叠内容按 `buildMessageTranscript` 口径的字节差 ÷ 经验比 3 字节 / token），两种口径都不可用才留 0（前端回落为仅展示压缩前占用与折叠条数）。**展示占用**（`ContextUsage` / `ContextUsageBySession`，会话列表 / 详情出参的 `contextTokens`）取「末次真实测量」与「最近一条 `tokens_after > 0` 的压缩」中**更晚落库**者——压缩晚于末次测量（压缩后尚无生成落定）时即取该估算（压缩完成即刻下降、刷新后不回退），此后任一生成的真实 `PromptTokens` 随其助手消息行落定即自动接管；**压缩基线（`ContextTokens`）恒取真实测量**，绝不用上一次的估算度量下一次压缩（否则估算偏差逐次累积）。前端占用环直接消费会话列表项的 `contextTokens`（不自持压缩后估算的内存覆盖态），压缩块在该检查点有估算时展示「压缩前 X → 压缩后 Y（占用 Z%）」。
- **边界语义**：仅**助手回复**可作为压缩边界（用户消息不可作为压缩起点）；边界口径为「第 N 条用户消息（从 1 起，仅计 role=user、按 seq 升序）之后的**首条助手消息** seq」，折叠该轮及其更早的未摘要消息，更晚消息不受影响。
- **手动压缩端点**：`POST /ai/session/:id/compact` 为 **SSE 流式**（请求体可选 `assistantMessageID` 指定折叠边界，不传保持全量语义），正常以流 EOF 收敛；越界 / 助手消息不存在沿用既有本地化 404（`ErrMessageNotFound` 语义）；摘要以脱管上下文（`context.WithoutCancel`）完成并落库，**客户端断连不影响持久化**。
- **复用既有滚动摘要**：压缩即前缀折叠（`agent_sessions.summary` + `summary_upto_seq`）；摘要流式生成由 flash 档位模型 `Stream` 逐块产出。压缩**不删除**消息，只前移上下文起点；每次推进摘要（静默滚动或压缩）在同一事务内追加一条**压缩检查点**（表 `agent_session_compactions`，`summary` 经 crypto 加密、随会话与租户级联删除）。
- **回滚感知的 start bound**：`TruncateMessagesFromUserMessage` 在删除消息的同一事务内，若截断点落在已压缩区间（`summary_upto_seq ≥` 截断起始 seq），恢复「`upto_seq` < 截断起始 seq」的最近检查点的摘要与游标，并作废 `upto_seq ≥` 截断点的检查点；无可用检查点时清空摘要、`summary_upto_seq` 置 0；压缩期间抽取的长期记忆**不受**回滚影响。
- **会话删除为真实（硬）删除**：`DeleteSession` 经 `Unscoped` 硬删会话行，连同消息 / 交互 / 压缩检查点 / 长期记忆 / 挂起元数据 / checkpoint 一并整行删除。

### 领域事件投影（Agent-to-UI）

- **唯一 UI 协议**：AI 助手的全部服务端输出统一为领域事件（信封 `{v, seq, type, sessionID, runID?, ts, payload}`），SSE 以 `id:` 游标 + `data: <json>` 行下发，事件类型在信封内。事件目录以 `internal/domain/ai/assistant/types.go` 为唯一权威：`snapshot.begin|message|end`、`resume.begin|reset`、`turn.started|preempted|completed|error`、`message.started|persisted|citations|compress`、`block.created|delta|updated`、`tool.call.updated`、`interaction.waiting|resumed`。
- **投影规则唯一实现**：`turns.streamAssistantEvents` 与 `assistantProjector` 把 ADK 事件投影为内容块（`reasoning` / `content` / `tool_calls` / `approval` / `questionnaire` / `next_steps` / `compress` / 中断提示）；块序号的唯一分配点在该投影器。正文与思考按段落各成一块并流式追加增量，工具调用为 `tool_calls` 块内按 callID 原位更新（`status=start` → `done` / `failed`，带回 `elapsedMs` 与结果）。
- **历史与挂起重建**：`RenderAssistant` 读 `agent_messages.payload` 与 `agent_interactions` 经 `buildAssistantSnapshots` 重建历史消息与块，下发 `snapshot.begin` / `snapshot.message` / `snapshot.end`；在途回合的缓冲事件追加在快照之后。`/render` 的输出与实时流同构，前端刷新 / 重进会话渲染一致。
- **交互持久化**：审批 / 问卷 / 下一步落 `agent_interactions`（`kind` / `status` / `seq` / `payload` 加密），不落块表；交互 `seq` 与锚点消息共同决定其与正文块交错的真实顺序。
- **上下文隔离**：内容块是**展示事实**——不进模型提示词、不参与压缩摘要折叠、不改变 `agent_messages.payload` 的模型历史口径；`next_steps` 兜底辅助调用读取会话摘要、最近对话与本轮回答，块本身不回灌上下文。
- **前端渲染**：前端只消费 `snapshot.message` / `block.*` 的 `blocks` 列表并按块类型渲染既有组件（思考折叠块、Markdown、工具调用组、审批面板、问卷、下一步、引用、压缩卡片），不维护 surface store、不做时间线反解析。
- **已决策 / 已作答的本地收敛态须留底**：挂起块在续跑实时事件中可能先于服务端终态被重建，前端按 `callID` 保存审批决策 / 结果（`approvalOverrides`）、按问卷块序号保存作答态（`questionnaireOverrides`），重建时回填；「等待审批」提示由「是否仍有未决策调用」推导，不得直接沿用块自身的 `awaiting`，否则已拒绝 / 已作答的块会回退成未处理态。两个本地快照在开始新一轮 / 会话重载时清空。
- **回滚级联**：`TruncateMessagesFromUserMessage` / `DeleteSession` 在同一事务内删除消息与交互（外键级联 / 显式删除），无孤儿块；压缩不删消息、不改变已有交互顺序。

### Agent 交互状态机（Agent Interaction State Machine）

- **状态是派生量而非状态列**：会话交互状态（四主状态）由既有事实经**全函数**推导，唯一实现在 `internal/domain/ai/interaction` 的 `StateOf(facts)`，不新增可变状态列、不由前端推导、也没有「迁移 / 解锁」状态写路径（派生即得、重算即改）。事实装配在视图层只有唯一入口 `internal/adapter/http/views/ai/interaction.go` 的 `agentInteractionFacts`（读内存在途活动、`agent_runs` 挂起现场、`CountUserTurns`、`session.maxUserTurns`、最近助手终局），出参 `InteractionSnapshot`（`state` / `substate` / `locked` / `userTurns` / `maxUserTurns`）供会话详情、会话列表与 `POST /status` 快照共用；禁止任一端点另写一套状态判断，禁止前端自行拼状态。
- **四主状态 × 子状态取值**：主状态 `waiting`（等待中）/ `running`（运行中）/ `paused`（暂停）/ `locked`（已锁定）；子状态 `approval` / `answer`（等待中）、`generating` / `thinking` / `tool_calling` / `compacting`（运行中，**四项**为准）、`success` / `failed` / `aborted`（暂停）；`locked` 无子状态（其子状态为空串）。两取值空间在 `internal/models/ai/enum.go` 注册为枚举类 `agentInteractionState` / `agentInteractionSubstate`，取值一律由后端返回，前端不得自声明字面量。
- **推导优先级（严格短路）**：`running > waiting > locked > paused`。在途活动（生成或手动压缩）存活 → `running`（子状态取活动上报的阶段）；否则存在挂起现场或 `pending` 运行现场 → `waiting`（挂起调用为问卷类 `ask_user` → `answer`，否则 → `approval`）；否则有效轮次 ≥ 上限 → `locked`；否则 → `paused`（子状态由最近一条助手消息终局映射：`done→success`、`failed→failed`、`cancelled→aborted`、无助手消息或尚未终结 → `success`，故空会话即 `暂停/成功`）。全函数保证任意时刻必落且仅落一个状态（无空档、无并列、无「未定义」态）。
- **子状态归一兜底**：残缺 / 未知的运行子状态经 `normalizeRunningSubstate` 兜底为 `generating`，未知挂起种类经 `normalizePendingSubstate` 兜底为 `approval`，未知 / 空的助手终局经 `pausedSubstateOf` 归为 `success`，使事实残缺时仍是合法状态。
- **会话内至多一个在途回合（生成与压缩共用互斥）**：互斥机制见「TurnLoop」。`running` 期间拒绝发送新提问以外会破坏现场的操作；`waiting` 期间没有大模型调用在跑，仅拒绝压缩，允许截断 / 作废挂起现场后重开（由 `CanRollback` / `CanRerunUserInput` 放行）。
- **静默中止（context cancel + TurnLoop.Stop）**：`running` 任一子状态均可中止；`turns.Manager.Abort` 调 `loop.Stop(adk.WithImmediate())` 并等待 `loop.Wait()`，取消信号沿运行上下文即时中断上游模型流式请求与工具执行；随后以 `stream.CloseNotice("cancelled", …)` 下发 `turn.completed(cancelled)` 收敛缓冲、落锚点消息 `cancelled`，并作废 pending 现场与 checkpoint。**取消返回后不再产生任何领域事件**。
- **等待中中止（无超时）**：`waiting` 时调 `SessionStore.AbortPendingRun`（现场置 `consumed`、锚点助手消息置 `cancelled`）并清空 `pending_interrupt_id`，幂等；挂起现场的生命周期见「挂起现场无过期」条。
- **进程重启后的存活性收敛**：TurnLoop 只存在于进程内，进程重启后内存回合并发丢失；会话状态由 `POST /status`（`turns.Manager.State`）按 `pending_interrupt_id` + `agent_runs` + 最近助手消息 `phase` 推导。若登记仍显示运行中但内存无活动，按孤儿处理：仅当最近一条助手消息仍在途（phase 为空）或挂起（suspended）时写回 `failed`，已 `done` / `failed` / `cancelled` 的历史不得覆盖。收敛不删除消息、记忆与压缩检查点。
- **轮次上限与派生解锁**：上限取自全局参数 `session.maxUserTurns`（int、group=`session`、出厂值 20；`<=0` 表示不设上限、永不锁定）。有效轮次 = 会话内当前存在的 `role=user` 消息条数（`SessionStore.CountUserTurns`，被回滚删除的不计入）；「发送前」与「每轮终局时」都按同一口径判定锁定，避免「已满仍可发」/「发完不锁」。锁定是派生态、不写状态列：`已锁定` 非死路，回滚使有效轮次降到上限以下即**自动回 `暂停`**，无额外解锁写路径。
- **回滚类操作的边界与守卫**：新提问、回滚到某条用户提问**发送前**（`TruncateMessagesFromUserMessage` / `AgentMessageTruncate`）、压缩到某条**助手回答**（`AgentSessionCompact`）、回退到助手待输入回合（问卷 / 授权），一律先经交互守卫判定，守卫只依据 `StateOf`、与前端闸门同源：`CanSend` 仅 `paused` 允许；`CanCancel` 仅 `running` / `waiting` 允许（等价「停止按钮可用」）；`CanRollback` / `CanRerunUserInput` 允许 `paused` / `locked` / `waiting`（仅 `running` 拒绝；等待中截断 / 重开会作废当前挂起现场）；`CanCompact` 仍仅 `paused` / `locked` 允许（压缩是另一次在途活动，等待中应先作答 / 授权或回滚）。压缩的折叠下界 = 当前 `session.summary_upto_seq`、上界 = 选中助手回答 seq（`compactFoldSet`），边界按助手消息定位（`AssistantSeqAtMessage`）而非按轮次；回滚跨压缩点时经 `latestCompactionBefore` 回退到 `upto_seq < 回滚点` 的最近检查点、并作废 `upto_seq ≥ 回滚点` 的检查点。
- **被拒时的业务码口径（唯一映射点）**：守卫拒绝哨兵在视图层 `rejectGuardError` 一处映射——`ErrInteractionLocked` → **400 + 业务码 1305**「已达轮次上限，请回滚后再试」；`ErrInteractionBusy` → **409 + 业务码 1306**「当前会话状态不允许该操作」。领域层 `internal/domain/ai/interaction` 只暴露语义哨兵，不关心 HTTP 状态码与文案，各端点不得各写一套。
- **事实变更后重算并暴露**：所有改动上述事实的操作（发送 / 挂起 / 批准 / 回答 / 完成 / 失败 / 中止 / 回滚 / 压缩 / 轮次变化）完成后，视图层经 `interactionSnapshot` 重算；有内存回合时由其领域事件缓冲继续输出终局事件，无内存回合时状态随 HTTP 快照出参下发，使状态与事实不发生漂移。

### LLM 提示词与工具文案（中文约束）

- **一律中文**：凡送入模型或供模型决策的自然语言文本统一使用中文——出厂提示词（`002_fixtures.sql` 的 `agent.systemPrompt`、`retrieval.rerankSystemPrompt`、`session.topicSystemPrompt`、`memory.summarySystemPrompt`、`memory.extractSystemPrompt`、`eval.*SystemPrompt`、`agent.nextStepsSystemPrompt`）、用户消息模板中的段标题与标签（`agentSummarySectionTitle`、`agentMemorySectionTitle`、`agentBusinessSectionTitle`、`agentQuestionSectionTitle`、`buildRerankPrompt`、`buildEvalChunkPrompt`、`buildClaimsPrompt`、`buildSummaryPrompt`、`buildSuggestionsPrompt`、`buildNextStepsPrompt` 及其语言指令），以及内置工具的 `Info.Desc` 与参数说明（`internal/domain/ai/tools`）。禁止新增英文提示词或英文工具描述。
- **Prompt 构造必须使用 eino message template**：所有送入模型的 system / user 消息一律经 eino 的 message template 渲染——`schema.Message(tpl).Format(ctx, vars, schema.GoTemplate)` 或 `prompt.FromMessages(schema.GoTemplate, ...)`；禁止用 `fmt.Fprintf`、`strings.Builder`、`+` 拼接提示词正文。可编辑提示词正文、检索分块、历史消息、业务数据、错误文本等只能作为模板变量注入，不得参与二次解析；固定段落与分块清单用模板的 `{{if}}` / `{{range}}` 表达。模板声明集中在各包的 `prompt.go`（先例：`agentkit/prompt.go`、`internal/domain/ai/knowledge/prompt.go`），调用处只组装变量并检查渲染错误。工具 `Info.Desc` / 参数说明等静态元数据不属于消息模板，可继续使用常量。
- **结构性标识保持英文**：JSON 键（`content` / `draft` / `results` / `memories` / `judgments` / `claims` / `suggestions` 等）、枚举取值（`memory.extractSystemPrompt` 的 `kind` 取值与 `memoryKindNames()` 返回的记忆类别）、工具名（`knowledge_search` / `memory_write`）、诊断类别标识（`coverage` / `ranking` / `generation` / `context` / `other`）与消息角色（`user` / `assistant` / `system`）是解析契约，必须保持英文原样，不得翻译。
- **输出语言由提示词声明或代码追加**：回答语言以「跟随用户提问语言」为原则（在 `agent.systemPrompt` 内声明）；`eval.suggestionsSystemPrompt` 的建议正文语言由 `suggestionsSystemPrompt` 在代码侧追加 BCP-47 语言标签指令，禁止把语言约束写进可编辑的提示词正文（否则管理员编辑提示词时会丢失）。
- **错误信息仍用英文**：工具与内部流程返回的 `error` 面向排障而非终端用户（同 `internal/domain/ai/tools` 包注释），保持英文，不属于本约束所指的「提示词」范畴。
- **出厂值只对新装库生效**：提示词经 `002_fixtures.sql` 以 `ON CONFLICT (key) DO NOTHING` 种子化，调整文案仅影响新装库；已部署库的存量 `value` / `default_value` 不回填，由管理员在参数页改写。
- **`agent_params` 是参数值唯一来源**：只读列 `default_value`（仅 `002_fixtures.sql` 注入、接口不可写）与生效列 `value`；代码内零提示词 / 出厂值字面量（`internal/domain/ai` 注册表只留 key / group / kind / comment）。`harness.Load` 启动强校验「注册表键集合 == 库内行集合」且值可按 kind 解析，缺键即 panic 并提示 `migrate up`；跨键关系（融合权重非负且不同时为零、`agent.maxToolResultBytes` 不小于 `retrieval.expandDocLimit`）由 `config.ValidateRelations` 在启动期与参数写入接口落库前各校验一次；「恢复默认」= 将 `value` 回写 `default_value`（不删行）。

### LLM 客户端超时（流式 vs 非流式）

- **禁止以整请求超时约束流式生成**：构造对话客户端时必须经 `einoopenai.ChatModelConfig.HTTPClient` 注入自定义 `*http.Client`（`internal/pkg/llm.NewChatClient` → `newChatHTTPClient`），**不得**使用 `ChatModelConfig.Timeout`——后者在未提供 HTTPClient 时被 eino-ext 落为 `&http.Client{Timeout: t}`，而该超时覆盖整个请求生命周期（含响应正文读取），对 SSE 流式生成同样生效，任何耗时超过 `t` 的长回答都会在读取正文阶段被中断，报 `failed to receive stream chunk: context deadline exceeded (Client.Timeout or context cancellation while reading body)`。
- **`ModelConfig.Timeout` 的语义按调用方式分流**：流式 `Stream` 中该值仅用作连接建立与响应头（首字节）上限（`DialContext` / `TLSHandshakeTimeout` / `ResponseHeaderTimeout`），整体生成时长交由调用方 context（如 HTTP 请求生命周期）约束；非流式 `Generate` 中该值经 `context.WithTimeout` 施加整请求截止时间。`t <= 0` 表示不施加任何超时。
- **非流式超时重试为全 Agent 通用热配置**：`ChatClient.Generate` / `AgenticClient.Generate` 命中超时（`context.DeadlineExceeded` 或 HTTP 首字节/i/o 超时）时按 `agent.llmTimeoutRetryEnabled` / `agent.llmTimeoutRetryMaxRetries` / `agent.llmTimeoutRetryMultiplier` 重试，第 n 次重试的截止时间为「模型超时 × 倍数^n」；参数存于 `agent_params`，前端参数页修改并经 etcd 广播重建运行时后立即生效。流式 `Stream` 不施加整请求超时，故不参与该重试（重试流式中途会重复输出）；流式仅保留既有 429 类瞬时错误重试。
- **回归测试**：`internal/pkg/llm/client_test.go` 的 `TestChatClient_StreamExceedsModelTimeout`（服务端停顿远超模型超时后仍读完全部增量）与 `TestNewChatHTTPClient_NoTotalTimeout`（断言 `http.Client.Timeout == 0`）为守卫，禁止改回整请求超时。
- **禁止在 `NewChatClient` 注入 `response_format`**：同一份档位客户端被结构化输出（重排、记忆抽取、审核分级、dry-run 评估、Agent 主对话）与自由文本输出（会话主题 `session.topicSystemPrompt`、滚动摘要 `memory.summarySystemPrompt`）共用，而 OpenAI 兼容供应商在 `response_format=json_object` 下会校验消息中必须出现 "json" 字样，自由文本提示词不含该字样会被整请求以 400 拒绝（报 `'messages' must contain the word 'json' in some form, to use 'response_format' of type 'json_object'`，主题生成会静默降级为主题兜底、滚动摘要直接失败）。eino 的 `model.Option` 没有按次设置 `response_format` 的入口，故结构化输出**一律由各系统提示词显式声明所要求的 JSON 形状保证**，且各解析函数必须容忍 ```json 围栏包裹（`stripJSONFence` / `parseRerankIndices` / `parseExtractedMemories` / `parseAuditLevels`）。

### 客户端工具与人工审批（client 工具挂起 / 恢复）

- **禁止服务凭据直连**：需要以用户自身身份执行的调用（如平台原生接口）禁止由后端以服务凭据直连，一律走「后端下发工具调用请求 → 前端以用户自身凭据执行 → 结果回传续跑」。
- **client 来源工具**：`internal/domain/ai/contract` 的 `ClientToolInfos` 注册表只登记 schema、不构建本地执行器，`contract.IsClientTool` 判定工具是否属该来源；`ask_user` 与 `api_invoke` 由 `agentkit` 直接实现为 eino 工具。租户由运行上下文注入，模型入参不得参与租户选择。
- **命中即中断（不本地执行）**：`ask_user` / `api_invoke` 实现为 `tool.InvokableTool`（`agentkit/client_tools.go`、`api_invoke.go`），首次调用 `tool.StatefulInterrupt` 挂起；`turns` 的 `OnAgentEvents` 落 `agent_runs`（`checkpoint_id` / `pending_calls`（含 `interrupt_id`）/ `citations` / `anchor_message_id`）与 `agent_interactions`（`approval` / `questionnaire`），并在事件流中以对应内容块与 `interaction` 事件结束本轮。禁止由手工 `toolTurn` 攒 pending。
- **恢复原子认领**：`/agent/:sessionID/action` 经 `turns.Manager.Action` 原子认领挂起现场（`ClaimAgentRun`，重复提交 / 归属不符有专用哨兵并映射业务码 1300~1301），把动作映射为 `ResumeParams.Targets`，工具经 `tool.GetResumeContext` 取回决策 / 答案后继续；工具结果按 `agent.maxToolResultBytes` 截断。
- **续跑回填原交互块**：审批 / 问卷载荷存于 `agent_interactions.payload`，提交后按 `status=answered` 回填决策与答案并随历史重放（`RenderAssistant` 的 `buildAssistantSnapshots`）；领域事件是前端展示的唯一来源，不得以阶段事件代替块更新。
- **单点声明**：状态取值（`pending/consumed`，`internal/models/enum.go` 的 `models.AgentRunStatus`）与失败类别（`internal/domain/ai/contract` 的 `ErrAgentRun*` 哨兵，`internal/domain/ai/session` 保留同值别名）必须单点声明，禁止就地字面量。
- **新增 / 修改工具三处同步**：元信息、出厂行与实现注册表的同步口径见「RAG 检索 · 三层链路与出厂默认」；client 来源工具的 schema 登记在 `internal/domain/ai/contract`。
- **前端审批契约**：前端收到待决策的审批块（`kind=approval`、`awaitingApproval=true`）必须进入「等待审批」态而非已完成 / 失败；审批面板须展示工具名与调用参数；批准后以用户自身凭据执行，拒绝时不得发起任何调用；同一轮多个调用必须一次性整体提交（运行现场一次性消费）；动作请求前返回的业务错误（无挂起现场 / checkpoint 缺失 / 无权恢复）须以后端本地化错误提示用户。
- **两轴合成（审核重要级 × 审核阀门）**：`approvalRequired` 由**四档审核重要级** `auditLevel`（`must` 必须审核 / `suggest` 建议审核 / `auto` 可自动审核 / `none` 无需审核，由后端评估产出）与**三档会话级审核阀门** `reviewValve`（`each` 逐一审核 / `auto` 自动审核 / `none` 无需审核，持久化于 `agent_sessions.review_valve`）合成得出。
- **判定矩阵（后端单点）**：`approvalRequired = level==must || valve==each || (valve==auto && level∉{auto,none})`；「必须审核」为绝对下界（任何阀门下均需人工），「逐一审核」阀门下任何重要级均需人工，「自动审核」仅 `auto` / `none` 可自动，「无需审核」仅 `must` 需人工。规则唯一实现在 `internal/domain/ai/audit` 的 `NeedsHumanReview`，前端只消费下发的 `approvalRequired`，不得重复实现该规则。
- **评估独立且保守回落**：重要级由后端在挂起前以**一次**独立 LLM 调用对本次全部待执行调用批量分类产出（优先 `flash` 档位、不可用回退本次运行档位）；评估失败、输出无法解析、条数不匹配或档位非法时一律回落 `must` 并告警，绝不中断挂起。
- **默认阀门 `each`**：`models/ai.DefaultReviewValve` 取 `each` 且与 `agent_sessions.review_valve` 列默认值一致，语义为「一律人工审核」，不产生静默行为变更。
- **定位为判定单点而非安全兜底**：client 工具由前端持用户凭据执行，后端不从技术上阻止前端绕过；后端合成出的 `approvalRequired` 仅供告知与审计留痕（`agent_runs.pending_calls` 记录每条调用的 `auditLevel` 与 `approvalRequired`），真正的闸门在前端。
- **枚举归属**：`auditLevel` / `evalStage` / `evalStageStatus` 归 `internal/domain/ai/contract`，`diagnosisCategory` 归 `internal/domain/ai/knowledge`，`reviewValve` 的类型与取值声明在 `internal/models/enum.go`、注册归 `internal/models/ai`（会话模型列取值空间），各自在归属包 `init()` 注册，前端经 `enum.auditLevel.*` / `enum.reviewValve.*` 渲染。
- **免审批调用仍须前端执行并自动回传**：`approvalRequired=false` 只免除人工点击，不代表后端可执行——client 调用（如 `api_invoke`）在挂起块到达后仍须由前端执行，并把结果随 `approval.decide` **自动提交**，否则会话会停在「等待授权」。提交闸门以「该审批块是否仍有未决策调用」为准（免审批调用的 `awaitingApproval` 会被块状态推导为 false，不能作为闸门），且批次内任一调用仍在前端执行时不得提前提交。
- **`ask_user`（主动提问）豁免人工审批**：`ask_user` 是 client 来源的问卷类工具（`internal/domain/ai/contract` 的 `IsQuestionnaireTool` 单点判定），其调用**不弹审批面板**、**不参与 `auditLevel × reviewValve` 合成**——`auditLevel` 恒 `none`、`approvalRequired` 恒 `false`（即使会话阀门为 `each`）。前端据问卷块（`kind=questionnaire`、`awaiting=true`）渲染问卷面板；callID 仍登记在 `pendingCalls` 中，该轮全部调用在问卷作答后一次性提交（`questionnaire.submit`）。
- **交互块按时序内联**：审批 / 问卷 / 下一步块由 `agent_interactions.seq` 与消息内块序号决定其在内容块序列中的位置，与思考 / 正文块按真实产生顺序交错；前端按 `blocks` 顺序渲染，不得按固定阶段顺序重排或自行切分边界。
- **思考 / 正文各段按产生顺序投影**：`streamAssistantEvents` 在思考 / 正文段落切换时各自建立独立 `reasoning` / `content` 块，因此「每轮工具调用前的说明」与「末轮最终正文」各在其真实位置；块序号的唯一分配点是 `internal/domain/ai/turns` 的投影器，实时流与历史重建同构。
- **思考独立成块**：历史回放与实时流一致，思考（`ReasoningContent`）单独一个 `reasoning` 块，不得以 `*reasoning*` + 引用块合并进正文 Markdown——否则前端只能按普通正文渲染，丢失可折叠思考块，且块序号与实时流不一致。
- **实时历史与持久历史同构**：实时投影与 `/render` 快照共用同一套块构建逻辑（`StreamResult` → `buildAssistantSnapshots`），块类型、顺序、工具调用状态与用量口径一致；前端以服务端历史为准丢弃本地提问回显（`pendingUserEcho`）。
- **问卷内联 + 输入区禁用**：会话因问卷待作答而阻塞，但**输入区不再被问卷卡片遮蔽 / 替换**——输入区常驻、仅整体禁用（问卷挂起时禁用正文输入、档位 / 阀门 / 思考等全部控件），并展示一条提示行把用户视线引回消息流中内联的问卷。作答 / 取消后输入区自动恢复可用。
- **问卷卡片自身须保持完全可交互**：**不得把会话级 `busy` 传给问卷卡片**；挂起状态由 `turns.Manager.State.Interrupted` 与 `PendingInterruptIDs` 表达，用它闸住卡片会把「提交 / 取消」一并锁死。问卷提交是同步动作，面板随 `status` 变为 `answered` 卸载，无需「提交中」禁用态。
- **一轮多条 `ask_user` 合并为一块问卷**：一轮内多条 `ask_user` 调用的题目在挂起时按调用顺序**合并**为同一个问卷块（该轮落一条 `questionnaire` 交互）；提交时前端按题目归属（各调用 `arguments` 中声明的题目 id）把答案**拆回各条调用**，由 `turns.mapActionTargets` 按 callID / interruptID 逐条构造 `ResumeParams.Targets`。题目 id 重复会使答案无法归属，该条调用按工具失败回灌（`duplicate ask_user question id: ...`），让模型修正后重试。
- **同一回合内多轮提问各成独立交互**：模型可在拿到上一轮答案后再次调用 `ask_user`；每一轮各落一条 `agent_interactions`（`seq` 先后即轮次先后），前端每轮渲染成独立问答框，最新一轮位于底部。作答续跑只把本轮交互更新为 `answered`，更早各轮保留历史答案；重新作答与重新审批共用「回退到待处理交互」入口（见下条），不再截断重提问。
- **重新审批 / 重新回答（交互回退）不重跑整轮回答**：`POST /agent/:sessionID/interaction/reopen` 按定位键找到交互并回退——审批按卡片上的 `callIDs`、问卷按卡片上的 `interruptIDs`。后端删除该交互锚点之后的全部消息与更晚交互，把该交互重置为 `pending`（审批清空决策、问卷清空作答并置 `awaiting=true`），并以挂起时留底的图现场快照（`agent_checkpoints` 键 `redo:<会话ID>:<交互ID>`）重建 `agent_runs` 现场与 `pending_interrupt_id`——状态回到「等待中 / 审批或作答」，用户重新决策 / 作答后照常续跑。快照在挂起现场即将被续跑 / 放弃前留底（`turns.Manager.Action`、`Chat`、`Abort` 三处，同一挂起的审批与问卷各留一份，且已存在不覆盖），因为续跑会覆盖同一 `session:<id>` 检查点；回退点已被滚动摘要覆盖时拒绝（`ErrRedoUnavailable` → 404）。问卷的调用清单取自该挂起现场（`agent_runs.pending_calls`），因为问卷载荷本身只存题目与作答。
- **交互块携带定位元信息**：审批块载荷额外携带 `approvalCallIDs`（逗号分隔的 callID），问卷块载荷额外携带 `questionnaireInterruptIDs`（逗号分隔的根中断 ID）；已决策 / 已作答块没有按钮，前端无法再从按钮上下文取回 ID，交互回退据此仍能精确定位持久化交互。
- **挂起锚点不变式**：挂起时保留本回合助手消息行作为锚点（`phase=suspended`、`agent_runs.anchor_message_id`），问卷 / 审批交互的 `message_id` 指向该行；续跑终态化写回同一行，故同一回合恒只有一条助手消息。
- **挂起现场无过期**：等待授权 / 作答时没有大模型调用在跑，现场生命周期只随会话删除；`turns.Manager.Chat` 遇到新提问会显式作废挂起现场、取消 pending 交互并删除 checkpoint。
- **截断与回滚须作废挂起现场**：`TruncateMessagesFromUserMessage` 在同一事务内把该会话全部 pending 现场置为已消费（不限锚点是否落在截断区间），`AgentMessageTruncate` 再经 `turns.Manager.StopSession` 停掉内存回合并删除 checkpoint，避免刷新后把已删除回合重建为孤立气泡。

### Agent 业务数据边界（前端取数透传）

- **不持有登录态、不取业务数据**：AI 通道不引入取数能力，业务数据一律由前端以用户登录会话调用既有授权读接口取得，组装为上下文随生成请求透传。
- **后端只做边界与清洗**：后端仅施加尺寸 / 条数边界与 `SanitizeBusinessData` 清洗，原样注入 LLM，不自行查询业务库；`businessData` 不落库。
- **越权规避**：如此据以规避水平越权与提权；若未来新增后端侧取数，必须走用户会话 + 既有鉴权，禁止在 AI 包内直连业务库。
