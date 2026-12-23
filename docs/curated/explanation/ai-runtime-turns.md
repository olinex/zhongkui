# AI 运行时：回合、事件与交互

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/ai/turns`、`internal/domain/ai/agent`、`internal/domain/ai/session`、`internal/domain/ai/turns`、`internal/adapter/http/views/ai`、`agent-docs/go-ai-runtime.md`

面向：需要修改回合编排、事件协议、挂起续跑或上下文压缩行为的中后端研发。

> 目标：读完之后能回答五个问题——一次提问在进程内如何被驱动并收敛、事件如何从 ADK 事件投影成领域事件、挂起与续跑究竟保存和消费了什么、交互状态与守卫为什么不需要状态列、以及超时/重试/压缩/记忆在链路中的确切位置与降级方式。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/go-ai-runtime.md` 为准；入门级导览见 `docs/curated/explanation/agent-architecture.md`，SSE 线协议细节见 `docs/curated/explanation/ai-assistant-sse-schema.md`，本文不重复这两篇的内容。

---

## 1. 结论摘要

1. **每个会话一个 TurnLoop，且与 HTTP 连接解耦**。`turns.Manager` 为每个会话持有 `adk.TurnLoop[*ChatItem, M]`，以 `context.WithoutCancel(ctx)` 派生进程级上下文执行；浏览器断开只解除 SSE 订阅，回合继续运行并写入内存缓冲。
2. **单会话单活跃回合，抢占发生在工具调用之后**。新提问经 `loop.Push(item, adk.WithPreempt(adk.AfterToolCalls))` 抢占旧回合，旧流以 `turn.preempted` 收敛，新回合重新 `turn.started`；不按 HTTP 生命周期取消回合。
3. **全部服务端输出是领域事件，SSE 只是订阅者**。事件信封、内容块、载荷类型只在 `internal/domain/ai/turns` 声明；每会话一条有界环形缓冲（容量 512），前端可用 `?after=<seq>` 重连续播，游标越界即要求重新 `/render`。
4. **投影器是块序号的唯一分配点**。`streamAssistantEvents` 把 ADK 事件投影为 `reasoning` / `content` / `tool_calls` / `approval` / `questionnaire` / `next_steps` 块，实时流与 `/render` 历史重建共用同一套构建逻辑，因此刷新前后块类型、顺序与工具状态一致。
5. **交互状态是派生量，不是状态列**。主状态 `running / waiting / locked / paused` 由 `session.StateOf(facts)` 全函数按严格优先级短路得出，五个守卫只消费该推导结果，拒绝时统一映射业务码 1305 / 1306。
6. **挂起现场的唯一权威是引擎 checkpoint**。`agent_checkpoints` 以 `session:<id>` 保存 TurnLoop 现场；`agent_runs` 只承载待处理调用、引用、锚点消息与 checkpoint 键，续跑不回放消息表。
7. **续跑承接同一助手消息**。续跑流通过 `ResumeFrom` 承接块序号、工具调用定位与待更新块，审批 / 问卷块原位更新，因此「一轮提问恒只有一条助手消息」。
8. **工具轮数按 run 段重新计数**。ADK 的生成循环上限被抬到 `1<<20`，真正的约束由 `Runtime.RunOptions()` 的 `AfterToolCalls` 钩子施加，人工审批不消耗工具轮额度。
9. **超时策略按流式 / 非流式分流**。对话客户端不设置 `http.Client.Timeout`，模型超时只用于连接建立与响应头；非流式 `Generate` 才施加整请求截止时间并按热参数放宽重试，流式只保留 429 类瞬时错误重试。
10. **自动压缩由预算驱动**。预算只有一处实现：`容量 × context.budgetRatio − 固定开销 − 输出预留 − 工具结果预留`。`turns.genInput` 在持久化用户消息前用该预算从最新消息反向累加选出窗口，窗口之前的未摘要消息即折叠集合，直接推进滚动摘要（`summary_upto_seq` 与窗口起点同源）；折叠后只重规划一次，仍超预算交由运行期降级。回合内工具结果无法在规划时预见，改由 `agent` 的降级中间件在每次模型调用前按同一预算处置：先结构化裁剪最旧工具结果（保留最近 `context.retainToolRounds` 轮），再折叠最旧完整轮次，始终不丢整轮、不拆散工具调用与结果；失败仅告警，不阻断生成。

一句话概括：**请求到达后先被复制成 ChatItem 推入会话专属 TurnLoop，循环在脱管上下文里驱动 ADK Agent，事件经投影器逐块投影进环形缓冲，SSE 只做订阅转发；需要人参与时把引擎现场写进 checkpoint 并落交互，用户操作经原子认领后回填 `ResumeParams.Targets` 续跑同一条助手消息。**

---

## 2. 范围与边界

| 关注点 | 负责 | 不负责 |
| --- | --- | --- |
| 回合驱动 | 启动、抢占、中止、收敛、状态快照 | 模型能力、提示词内容（`agent`） |
| 事件 | 领域事件构造、内存缓冲、重连续播 | SSE 行格式与心跳（`views/ai`） |
| 挂起 | checkpoint 写入、`agent_runs`、交互落库 | ADK 内部图现场结构（eino） |
| 交互 | 状态推导、操作守卫、交互回退 | 前端面板渲染与本地收敛态 |
| 压缩 | 触发入口、SSE 投影、度量落库 | 摘要文本质量（提示词可编辑） |
| 记忆 | 注入位置、召回调用点、开关判定 | 记忆写库与去重算法（`memory` 包） |

明确不做的事：

- 不引入第二次「消息历史」口径：模型历史只来自 `agent_messages.payload`，块与交互是展示事实，不回灌上下文。
- 不在 AI 包内查询业务库：业务数据由前端透传，后端只做边界与清洗（`agent-docs/go-ai-runtime.md` 的「Agent 业务数据边界」）。
- 不按 HTTP 连接生命周期取消回合，也不在客户端断开时丢弃已生成的增量。

---

## 3. 运行时分层与对象

```mermaid
flowchart TD
  H["views/ai: SSE 处理器"] --> M["turns.Manager 每会话状态"]
  M --> L["genericSessionLoop: adk.TurnLoop"]
  L --> A["agent.Executor: 档位 Agent + Runner"]
  A --> T["工具: builtin / MCP / client"]
  L --> P["assistantProjector 事件投影"]
  P --> B["turnStream 环形缓冲 512"]
  B --> H
  L --> C["agent_checkpoints 引擎现场"]
  L --> S["session.Store 消息 / 交互 / 运行现场"]
  P --> E["turns.Emitter 事件信封"]
```

这张图说明三件事：请求侧只有 `views/ai` 一层适配；运行侧由 `Manager` 与 `genericSessionLoop` 双层持有（前者管生命周期与抢占，后者管单次 `TurnLoop`）；输出侧的事件先进入 `turnStream`，SSE 处理器只是读取缓冲并把事件写成 `id:` + `data:` 行。

关键对象与职责：

| 对象 | 位置 | 职责 |
| --- | --- | --- |
| `Manager` | `internal/domain/ai/turns/manager.go` | 每会话 `sessionState`（`turnMu` / `loop` / `current` / `suspended` / `running`）、启动与抢占、中止、状态快照、交互回退 |
| `genericSessionLoop` | `internal/domain/ai/turns/loop.go` | 构造 `adk.TurnLoop` 的四个回调（`GenInput` / `GenResume` / `PrepareAgent` / `OnAgentEvents`），并把结果持久化 |
| `turnStream` | `internal/domain/ai/turns/buffer.go` | 有界环形缓冲、订阅扇出、事件构造、续跑承接（`ProjectionSeed` / `ResumeFrom`） |
| `assistantProjector` | `internal/domain/ai/turns/projection.go` | 消费 ADK 事件，分配块序号，产出领域事件与 `StreamResult`；该方法集的投影辅助函数散落在 `projection_*.go` |
| `turns.Emitter` | `internal/domain/ai/turns/stream.go` | 信封与游标（`v/seq/type/sessionID/runID/messageID/ts/payload`）；协议类型与载荷定义在 `internal/domain/ai/contract/protocol.go` |
| `Runtime` | `internal/domain/ai/agent/agent.go` | 每档位 Agent + Runner、中间件链、`RunOptions` 工具轮闸门、checkpoint 存储 |
| `InteractionFacts` / `StateOf` | `internal/domain/ai/session/interaction.go` | 状态推导与守卫，纯函数、不查库 |

---

## 4. 回合生命周期

### 4.1 状态机

```mermaid
stateDiagram-v2
  [*] --> Idle: 会话创建
  Idle --> Running: Chat 推入查询项
  Running --> Running: 同会话再次 Chat 触发 AfterToolCalls 抢占
  Running --> Suspended: 工具中断 ask_user / api_invoke / must 级后端工具
  Running --> Done: 投影正常结束
  Running --> Failed: 生成或工具链错误
  Running --> Cancelled: Abort 或抢占后的旧回合
  Suspended --> Running: Action 认领挂起现场并续跑
  Suspended --> Cancelled: Abort 或新提问作废现场
  Done --> [*]
  Failed --> [*]
  Cancelled --> [*]
```

图里区分了两类「结束」：抢占与主动中止都以 `turn.completed(cancelled)` 收敛（旧回合另有一张 `turn.preempted` 卡），而挂起不是结束——`Suspended` 只表示本轮在工具处停下并把现场交给 checkpoint，等待 `Action` 或 `Abort`。取消返回后不再产生任何领域事件。

### 4.2 启动路径

`Manager.Chat` 的顺序本身就是约束：

| 步骤 | 行为 | 失败结果 |
| --- | --- | --- |
| 1 | 校验管理器未关闭、`SessionID` 非 0、查询去空白后非空 | `ErrManagerClosed` / `ErrNoQuery` |
| 2 | 按 `session_id + tenant + user_union_id` 取会话 | 透传不存在语义 |
| 3 | 解析有效档位（请求 `slot` → 会话 `target_model` → 参数 `agent.defaultSlot`）并校验运行时有该档位 Agent | 档位无 Agent 时返回英文错误 |
| 4 | 组装 `ChatItem`（含 `DocIDs`、业务数据 JSON、思考模式、技能快照、`SystemHint`） | 业务数据序列化失败 |
| 5 | 持 `turnMu`：丢弃上一轮挂起的投影状态（`takeSuspended`） | 无 |
| 6 | 读 `pending_interrupt_id`：有挂起则为待处理审批留底 `redo:` 快照、作废挂起现场、清空中断、作废 pending 交互、删除会话检查点 | 各步失败仅告警（除清空中断外） |
| 7 | 创建 `turnStream`（`RunID` 为新 UUID），`beginTurn` 并把旧流以 `turn.preempted` 收敛 | 无 |
| 8 | 可复用则复用现存循环（档位与消息表示一致且无挂起），否则构建新循环并 `installLoop` | 构建或推入失败则关闭流并复位 `running` |

「复用循环」不是优化细节而是语义：同一会话连续追问时，`adk.TurnLoop` 的会话内状态（工具轮计数以外的上下文）被保留，只有档位切换或存在挂起现场才重建。

### 4.3 收敛与侦测

`onAgentEvents` 是唯一的收敛点，顺序固定：

1. 投影事件流（`streamAssistantEvents`），得到 `StreamResult`；
2. 用知识收集器快照覆盖引用，并在有引用时补发 `message.citations`（保证实时终态与落库同源）；
3. 计算终态阶段（`suspended` / `done` / `cancelled` / `failed`）与耗时；
4. 落库中间消息与交互（`persistIntermediates` / `persistInteractions`）；
5. 挂起：必要时创建锚点助手消息，写 `agent_runs` 与 `pending_interrupt_id`；
6. 非挂起：清空 `pending_interrupt_id`、回写 `LastErr`、下发 `message.persisted` 与 `turn.completed`，删除会话检查点。

落库一律使用 `context.WithoutCancel(ctx)`，因此中止、抢占甚至请求取消都不会把「已生成的内容」丢掉。

`watchLoop` 负责内存收尾：循环退出后清空 `state.current`（否则 `/render` 会重复回放已完成的流），有挂起块时把流移到 `state.suspended`；若循环在关闭流之前就退出（`GenInput` / `GenResume` / `PrepareAgent` 失败），则以 `loop.ExitError()` 的真实原因下发 `turn.error` + `turn.completed(failed)`，而不是让订阅者永久阻塞。

### 4.4 退订宽限与自动中止

`turnStream` 记录订阅者数量，并在 0 ↔ 非 0 的边界触发回调。`Manager.bindIdleAbort` 在创建流时安装回调：

- 最后一名订阅者退订 → 按 `agent.runDetachGraceSeconds`（默认 90 秒，`<=0` 关闭）启动一次性计时器；
- 宽限期内有新订阅者接入 → 停止并删除计时器，运行继续；
- 计时器到期 → `abortIdleStream` 调用 `abortSession(..., only=stream)`。

`abortSession` 在会话 `turnMu` 内做三重确认：该流仍是 `state.current`、会话仍 `running`、`stream.TryBeginAbort()` 成功。`TryBeginAbort` 在同一临界区内检查「无订阅者且未关闭」并置位 `aborting`，之后的新订阅会直接拿到已关闭通道。这样避免了两个竞态：宽限到期瞬间用户重连被误杀，以及旧流的计时器误中止已经替换上来的新轮次。

该机制只作用于 running 轮次：挂起轮次的流已收敛、被抢占的流已关闭、管理器关闭时 `cancelAllIdleAborts` 会清理全部计时器。

---

## 5. 事件投影链路

### 5.1 链路

```mermaid
flowchart LR
  ADK["ADK TypedAgentEvent"] --> PR["assistantProjector"]
  PR -->|block.created / delta / updated| TS["turnStream 缓冲"]
  PR -->|tool.call.updated| TS
  PR -->|interaction.waiting| TS
  PR --> RES["StreamResult 持久化结果"]
  TS --> SSE["views/ai SSE 写出 id + data"]
  RES --> DB["agent_messages / agent_interactions / agent_runs"]
  DB --> R["RenderAssistant 历史快照"]
  R --> SSE
```

投影与持久化是同一次遍历的两个产物：投影器一边发事件，一边把 `Intermediates`（原生消息）、`PendingCalls`、`Interactions`、引用与用量累积进 `StreamResult`，因此不需要在收敛后再反解析事件流。

### 5.2 事件目录

事件类型常量集中在 `internal/domain/ai/contract/protocol.go`（前端类型由 `cmd/tsgen` 生成）：

| 分组 | 事件 | 说明 |
| --- | --- | --- |
| 快照 | `snapshot.begin` / `snapshot.message` / `snapshot.end` | `/render` 的历史重建，`seq` 仅用于回放排序；`begin` 携带 `blockWatermark` 与页窗口（首末提问轮次 / 总数 / `hasEarlier` / `hasLater`） |
| 续播 | `resume.begin` / `resume.reset` | 游标有效则开始重放；失效（gap）则要求改调 `/render` |
| 流健康 | `stream.gap` | 实时通道满时被丢弃的游标区间，通道腾空后补发 |
| 空闲 | `run.idle` | 无在途运行时的控制事件，`phase` 为会话最近一次回合的阶段 |
| 回合 | `turn.started` / `turn.preempted` / `turn.completed` / `turn.error` | `turn.error` 的 `code=retrying` 表示非终态重试提示 |
| 消息 | `message.started` / `message.persisted` / `message.citations` / `message.compress` | 气泡创建、主键回填、引用就绪、压缩进度 |
| 块 | `block.created` / `block.delta` / `block.updated` / `tool.call.updated` | 块序号唯一分配；`delta` 仅用于 `reasoning` / `content` |
| 交互 | `interaction.waiting` / `interaction.resumed` | 进入待审批 / 待作答，以及提交后的续跑 |

### 5.3 投影规则

| ADK 事件 | 投影结果 | 细节 |
| --- | --- | --- |
| 思考增量 | 新建 `reasoning` 块或追加 `block.delta` | 段落切换即封块，下一段思考另起一块 |
| 正文增量 | 新建 `content` 块或追加 `block.delta` | 段落切换即封块，末轮正文与工具前说明各在其真实位置 |
| 消息含 tool_calls | 新建 `tool_calls` 块，按 callID 原位更新 | `status=start` → `done`/`failed`，带回 `elapsedMs` 与结果 |
| 工具结果 | `completeToolCall` + 追加 `Intermediates` | 结果文本即回灌模型的内容 |
| `Action.Interrupted` | 审批块 / 问卷块 + `interaction.waiting` | 只取 `IsRootCause` 的中断上下文 |
| 中断信息不可识别 | 退化为 `interaction.waiting(approval, ids, 0)` | 保守当作需授权，避免误当成问卷 |
| 可重试错误 | `turn.error` + `code=retrying`，继续消费 | 不写 `StreamResult.Err`，不终止回合 |
| 取消错误 | 只收敛 `turn.completed(cancelled)` | 不再额外下发错误事件 |
| 内联下一步 | 从正文尾部剥离并追加 `next_steps` 块 | 过滤器流式识别，标记不进入正文 |

### 5.4 缓冲与续播

- 缓冲容量 `defaultBufferCapacity = 512`，索引从 1 单调递增，与事件 `seq` 一致。
- 每个订阅者一个容量 64 的通道；订阅者过慢时丢弃该条并记下丢弃区间，通道腾空后先补发 `stream.gap{fromSeq, toSeq, dropped}` 再继续转发，绝不阻塞生成；`agent.stream.dropped_total` / `replay_hits_total` / `replay_misses_total` 记录丢弃与续播命中。
- `Manager.Events` 的游标裁决：`after < first-1` 或 `after > next-1` 返回 `resume.reset(reason=gap)`；否则回放缓冲并附 `resume.begin`。
- 无在途运行（`state.current == nil` 或 `stream.Closed()`）时返回一条 `run.idle{phase}` 后关闭，取代裸 `204`：前端据此区分「空闲」与「刚结束」，不再补发 `/render`。
- `/render` 按用户提问轮次分页，请求体复用统一列表搜索的分页参数：`page` 从 1 起、1 表示最近一页（页码越大越早），`pageSize` 取 10 / 20 / 50 / 100，越界页收敛到最早一页。先取用户消息锚点计算页窗口，再按 `seq` 区间从 `agent_messages.payload`、按锚点从 `agent_interactions`、按区间从压缩检查点重建历史，最后叠加当前在途缓冲快照，输出与实时流同构；`snapshot.begin.blockWatermark` 给出快照块水位线，页窗口元信息供前端合并分页。只有包含末轮的页才追加在途缓冲并参与中断判定，连续分页拼接后应与全量快照一致。全量提问索引由 `POST /ai/session/:id/questions` 单独提供，供提问轨与跨页定位（由提问序号换算页码）。
- 中间消息不只在回合收口落库：投影每完成一条 assistant/tool 消息就立即追加消息行（assistant 行 `phase=running`、tool 行 `none`，新助手行落库时把上一行回落为 `none`），收口时只把最后一条助手行原地改成终态并补用量 / 引用。进程重启因此最多丢失「正在生成的那一段」，已完成的消息段与工具调用 / 结果仍由 `/render` 回放；启动收敛把残留 `running` 改为 `failed`，`State.Unconverged` 也把 `running` / `suspended` 视为未收敛。

---

## 6. 交互状态机

### 6.1 推导优先级

```mermaid
flowchart TD
  F["InteractionFacts"] --> Q1{"LiveRunning"}
  Q1 -->|是| R["running + 归一子状态"]
  Q1 -->|否| Q2{"PendingKind 非空"}
  Q2 -->|是| W["waiting + answer / approval"]
  Q2 -->|否| Q3{"UserTurns 大于等于上限 且上限大于 0"}
  Q3 -->|是| L["locked"]
  Q3 -->|否| P["paused + 最近助手终局映射"]
```

`StateOf` 对合法事实（枚举字段均取已登记成员）是全函数：任一组合必落且仅落一个主状态，因此不存在「未定义」或并列状态；枚举字段为空串属调用方编程错误，直接 panic（`agent_messages.phase` 由 `NOT NULL DEFAULT 'none'` 加 `CHECK (phase <> '')` 保证非空，缺省事实统一由 `NewInteractionFacts` 取 `none` 起底）。子状态归一是必要的防御——运行子状态不在 `{generating, thinking, tool_calling, compacting}` 时兜底 `generating`，未知挂起种类兜底 `approval`（保守当作需授权），`none` 助手终局落为 `idle`（未开始，区别于「上次成功」），其余非终局阶段（在途 / 挂起 / 未知）沿用 `success` 兜底。

### 6.2 事实装配

`internal/adapter/http/views/ai/interaction.go` 的 `agentInteractionFacts` 是唯一装配入口：

| 事实 | 来源 | 缺省处理 |
| --- | --- | --- |
| `LiveRunning` | `turns.Manager.State.Running` | 读失败按 false |
| `PendingKind` | `State.Interrupted` 且存在 pending 问卷交互 → `answer`，否则 `approval` | 恒保守为 `approval` |
| `UserTurns` | `State.UserTurns`（`CountUserTurns`） | 0 |
| `MaxUserTurns` | 参数 `session.maxUserTurns`（默认 20，`<=0` 不锁） | — |
| `LastAssistantPhase` | `State.LastErr` 非空或 `State.Unconverged` → `failed`（`Unconverged` 覆盖末条为提问、助手终局为 `none` / `running` / `suspended`），否则取持久化的最近助手阶段 | `none` 按未开始（`idle`） |

### 6.3 守卫矩阵

| 守卫 | 允许 | 拒绝语义 | 端点 |
| --- | --- | --- | --- |
| `CanSend` | `paused` | `locked` → 1305；`running`/`waiting` → 不在此拒绝 | `/chat` 仅按 `Locked` 判 1305 |
| `CanCancel` | `running` / `waiting` | 其余 `ErrInteractionBusy` | `/abort` 端点自行保持幂等 |
| `CanRollback` | `paused` / `locked` / `waiting` | 仅 `running` 拒绝 | `/messages/truncate`、`/branch` |
| `CanCompact` | `paused` / `locked` | `running` / `waiting` → 1306 | `/session/:id/compact` |
| `CanRerunUserInput` | `paused` / `locked` / `waiting` | 仅 `running` 拒绝 | `/interaction/reopen` |

拒绝哨兵在视图层 `rejectGuardError` 单点映射：`ErrInteractionLocked` → 400 + 1305「已达轮次上限，请回滚后再试」，`ErrInteractionBusy` → 409 + 1306「当前会话状态不允许该操作」。领域层只暴露语义哨兵，不关心 HTTP 状态与文案。

---

## 7. 挂起、审批与续跑

### 7.1 时序

```mermaid
sequenceDiagram
  participant M as 模型
  participant TL as TurnLoop
  participant PJ as 投影器
  participant DB as core PostgreSQL
  participant U as 用户
  participant V as /agent/:id/action

  M->>TL: 发起 ask_user / api_invoke / must 级后端工具
  TL->>PJ: Action.Interrupted
  PJ->>PJ: 投影 approval / questionnaire 块与 interaction.waiting
  PJ-->>DB: agent_messages 锚点 / agent_interactions / agent_runs / pending_interrupt_id
  TL->>DB: agent_checkpoints 键 session:<id>
  U->>V: approval.decide 或 questionnaire.submit
  V->>DB: ClaimAgentRun 原子认领 pending 现场
  V->>DB: 清空 pending_interrupt_id，标记交互 answered
  V->>TL: Action 推入 ChatItem(Action)
  TL->>TL: GenResume 映射 ResumeParams.Targets
  TL->>DB: 读回 checkpoint 现场并续跑
  TL->>PJ: ResumeFrom 承接块序号并原位更新挂起块
  PJ-->>U: interaction.resumed + 后续 block.delta
```

图的重点是「一次挂起只被正常消费一次」：`ClaimAgentRun` 是原子认领点，归属不符会得到专用哨兵（`ErrAgentRunNotFound` / `ErrAgentRunConsumed`），因此在并发双击提交时只有一个请求能续跑。认领到「已消费」现场时，`Action` 会尝试补偿重开（见 7.5）：仍待处理的交互因此可以重新提交，但重开行同样受「同会话至多一条 pending 现场」约束，续跑仍然只有一个入口。

### 7.2 挂起时到底存了什么

| 存储 | 内容 | 作用 |
| --- | --- | --- |
| `agent_checkpoints`（键 `session:<id>`） | 序列化后加密的 TurnLoop / Agent 现场 | 续跑的唯一权威，续跑不回放消息表 |
| `agent_runs` | `status=pending`、`slot`、`checkpoint_id`、`pending_calls`、`citations`、`anchor_message_id`、`reopened_from_id` | 认领对象与续跑所需的档位、调用清单、既有引用；`reopened_from_id` 非 0 表示该行由已消费现场补偿重开而来（仅审计） |
| `agent_interactions` | `kind` / `status` / `seq` / 加密 `payload` | 审批决策、问卷题目与作答、下一步，历史回放据此重建 |
| `agent_sessions.pending_interrupt_id` | 逗号分隔的根中断 ID | 让 `/status` 在无内存回合时也能推导「等待中」 |
| `agent_messages` 锚点行 | `phase=suspended`、载荷为空 | 绑定交互与运行现场；续跑终态写回同一行 |

### 7.3 续跑路径

`Manager.Action` 的固定顺序：

1. 校验动作（`contract.ValidateActionRequest`），`chat.send` 一律拒绝（下一步发送走 `/chat`）；
2. `ClaimAgentRun` 认领现场；命中「已消费」现场且锚点交互仍 pending 时先补偿重开并重新认领（见 7.5），重开不可用则仍以 `ErrNoPendingRun` 失败；
3. 立刻清空 `pending_interrupt_id`——续跑若在事件投影前就失败，残留 ID 会让状态永远停在「等待授权」；
4. 要求 `CheckpointID` 非空（否则 `ErrCheckpointMissing`），并在 2 秒内轮询确认现场存在（`waitCheckpoint`，20ms 间隔）；
5. 为待处理审批 / 问卷留底 `redo:<会话ID>:<交互ID>` 快照（已存在不覆盖）；
6. 由 `mapActionTargets` 把动作映射为 `ResumeParams.Targets`：审批按 callID / interruptID 归一，问卷按各 `ask_user` 调用声明的题目 ID 拆分答案；
7. 把匹配的持久交互置为 `answered`（或 `cancelled`）并回填决策 / 作答；
8. 退役旧循环（`Abort` + `Wait`），再确认一次 checkpoint（防止退役过程清理现场）；
9. 新 `turnStream` 经 `ResumeFrom` 承接块序号与待更新块，`SetMessageID(run.AnchorMessageID)`；
10. `buildLoop` 以 `run.CheckpointID` 与 `run.Citations` 重建循环，`loop.Action` 推入操作项。

一次性整体提交是硬约束：`mapActionTargets` 对审批逐决策映射、对问卷逐调用映射，任一路径产生空 targets 即 `ErrNoResumeTargets` 失败，不会「提交一半」。

### 7.4 交互回退（重新审批 / 重新回答）

`ReopenInteraction` 不重跑整轮回答，只把会话搬回该次交互的挂起状态：

| 步骤 | 行为 | 失败处理 |
| --- | --- | --- |
| 定位目标 | 审批按卡片 `callIDs`、问卷按 `interruptIDs` 匹配 pending/answered 交互 | 找不到即 `ErrRedoUnavailable` |
| 取现场快照 | 读 `redo:<会话ID>:<交互ID>` | 缺失（旧数据 / 进程重启前未留底 / 随更晚交互清理）即不可回退 |
| 定档位 | 取该锚点最近一次运行的 `slot`，避免静默换模型 | 解析失败透传 |
| 退役内存循环 | `takeLoop` → `Abort` → `Wait`，防止继续写回即将被删除的回合 | 无 |
| 写回现场 | 把快照写回 `session:<id>` | 写失败即中止，避免「等待输入但无现场」 |
| 落库回退 | `RewindToInteraction` 删除更晚消息与交互并把目标重置为 pending | 失败则恢复原现场或删除刚写的键 |

快照在挂起现场即将被续跑 / 放弃前留底，落点有三处：`Action`、`Chat`（新提问作废现场前）、`Abort`（等待中止前）。

### 7.5 已消费现场的补偿重开

挂起现场被消费（并发续跑已认领，或调用方手动认领）后，若挂起卡片仍停在等待处理，`/action` 先补偿重开一条 `pending` 现场再续跑，而不是直接失败。`turns.Manager.reopenConsumedRun` 的步骤与边界：

| 步骤 | 行为 | 缺失 / 失败 |
| --- | --- | --- |
| 取模板 | `session.Store.LatestConsumedRun` 取该会话最新一条 `status=consumed` 运行现场 | 无已消费现场即不可重开 |
| 选锚点交互 | 按模板行 `anchor_message_id` 读该锚点上的交互，取第一条仍为 `pending` 的审批 / 问卷 | 无锚点或无待处理交互即不可重开 |
| 取图现场 | 优先该交互的 `redo:<会话ID>:<交互ID>` 回退快照，缺失时回退模板行的 `checkpoint_id` | 两者都缺即不可重开 |
| 复制现场 | 字节复制到新键 `reopen:<UUID>`，使续跑覆盖的是副本 | 写键失败即失败 |
| 落重开行 | `ReopenRun` 在会话行 `FOR UPDATE` 事务内插入 pending 行（锚点消息、档位、块水位线与引用复制自模板，`reopened_from_id` 指向模板行，`pending_interrupt_id` 同批写回） | 该会话已有 pending 现场则直接沿用该行、不重复建行；落库失败删除新键补偿 |

两条硬边界：模板行一律保持 `consumed`、原检查点键一律不改写（审计与回退快照都依赖它们逐字节不变），重开行只作续跑入口；重开不可用时仍按「无挂起现场」返回，`/action` 映射 404 + 业务码 1300。

---

## 8. 工具循环与轮数闸门

```mermaid
flowchart LR
  S["run 段开始"] --> MO["模型调用"]
  MO -->|有 tool_calls| AU["审核中间件批量分级"]
  AU --> EX["工具执行"]
  EX --> HK["AfterToolCalls 钩子：rounds+1"]
  HK -->|rounds <= 上限| MO
  HK -->|rounds > 上限| X["ErrExceedMaxIterations"]
  AU -->|需人工| IR["中断挂起，本段结束"]
  IR --> NR["用户操作后新 run 段，rounds 归零"]
```

这张图解释了两个容易踩空的点：第一，人工审批并不增加工具轮次，因为挂起时 `AfterToolCalls` 尚未触发、续跑会开新段；第二，ADK 自身的生成循环上限被抬到 `adkIterationCeiling = 1 << 20`，只是硬防护，真正的额度由 `Runtime.RunOptions()` 每次运行重新计数。

| 参数 | 默认值 | 语义 |
| --- | --- | --- |
| `agent.maxToolRounds` | 10 | 单次 run 段内允许完成的工具轮数，`<=0` 时按 1 处理 |
| `context.toolResultTrimBytes` | 32768 | 单条工具结果注入模型前的字节上限，超出按结构化裁剪保留 JSON 骨架与 `truncated` 标记 |
| `context.retainToolRounds` | 2 | 运行期降级时原样保留的最近工具轮数 |
| `agent.retrievedDocSnippetLimit` | 500 | `knowledge_search` 单条命中截断（`Complete=true` 时豁免） |

---

## 9. 超时与重试矩阵

| 场景 | 机制 | 参数 / 常量 | 失败表现 |
| --- | --- | --- | --- |
| 流式生成（主对话） | 不设整请求超时；模型超时仅用于 `DialContext` / `TLSHandshakeTimeout` / `ResponseHeaderTimeout` | 模型端点 `timeout` | 长回答不会被截断；只有首字节超时才快速失败 |
| 非流式生成（重排 / 摘要 / 审核 / 评估） | `context.WithTimeout` 施加整请求截止，命中超时按倍数放宽重试 | `agent.llmTimeoutRetryEnabled` / `MaxRetries` / `Multiplier`（默认 true / 3 / 2） | 第 n 次重试截止时间为 `超时 × 倍数^n`，上限 24 小时 |
| 瞬时限流（429） | chat 走 eino 原生 `ModelRetryConfig`；agentic 走韧性中间件 | `modelRetryAttempts = 3`、基础退避 200ms 指数增长 | 非限流错误不重试；已取消或中断错误不重试 |
| 流读取取消 | `ctxAwareStream` 每次读取前后检查 ctx | — | 取消后向消费者返回 ctx 错误并关闭底层流，而不是静默挂起 |
| 工具执行错误 | `toolExecMiddleware` 把非中断错误转成文本回灌 | — | 模型可自行纠错，不中断整条流；中断错误原样透传 |
| 工具结果过大 | 按 `context.toolResultTrimBytes` 做结构化裁剪（数组按元素丢弃、保留 JSON 骨架与 `truncated` 标记） | 32768 | 输出恒为合法 JSON |
| 挂起现场缺失 | `waitCheckpoint` 轮询 2 秒后报错 | — | `ErrCheckpointMissing` |

---

## 10. 上下文压缩与滚动摘要

### 10.1 注入与折叠顺序

```mermaid
flowchart TD
  SY["系统提示：基础提示词 + 技能 + 能力指引 + 引用约定 + 可选下一步 + SystemHint"] --> SM["会话摘要段（剥离旧 n 标注）"]
  SM --> MM["长期记忆段（kind 前缀 + 标题 + 正文）"]
  MM --> HI["窗口历史（按 seq，剥离旧 n 标注）"]
  HI --> UM["用户消息：业务现场 + 本轮提问"]
```

顺序即语义：摘要与记忆都是「系统侧事实」，必须位于历史之前；用户消息永远最后，业务现场在前、提问在后。

### 10.2 手动压缩

`POST /ai/session/:id/compact` 是 SSE 流式端点，当前实现如下：

| 阶段 | 行为 |
| --- | --- |
| 守卫 | `CanCompact`：仅 `paused` / `locked`，其余 409 + 1306 |
| 定边界 | 入参 `assistantMessageID > 0` 时按助手消息定位 `seq`；为 0 保持全量语义 |
| 选集合 | 下界 `summary_upto_seq`，上界为该助手回答 `seq`（`compactFoldSet`） |
| 执行 | `agent.CompressSession(reason=manual)` → `memory.CompactStream` → `UpdateSummaryAndCheckpoint` |
| 上报 | `message.compress`：`running`（含 `tokensBefore`）→ `draft` 增量 → `done`（含 `foldedCount` / `tokensAfter` / `summary`）；有待折叠却未产出摘要时置 `failed` |
| 收尾 | 未上报终态（如记忆服务未装配）时显式补一条 `failed`，避免前端停在 `running` |
| 记忆 | `memory.enabled=true` 时从被折叠消息抽取长期记忆（`memory.extractMaxItems`，默认 5） |

压缩不删除任何消息，只前移上下文起点；每次推进都在同一事务内追加一条 `agent_session_compactions` 检查点（摘要加密、随会话级联删除），消息列表按 `upto_seq` 把记录锚定到被折叠的最后一条消息，刷新后仍能回显历史压缩卡片。

### 10.3 压缩后占用口径

| 口径 | 取值 | 用途 |
| --- | --- | --- |
| `ContextTokens` | 最近一条有用量记录的助手消息的真实 `PromptTokens` | 压缩基线首选；为 0 表示「尚无测量」，此时回落为窗口估算 |
| 估算基线 | `llm.EstimateTokens` 累计窗口内消息（正文、思考、工具名与参数）与滚动摘要 | 无真实测量时的压缩基线，检查点以 `tokens_before_estimated` 标注 |
| `TokensAfter` | 优先按摘要模型用量估算，其次按字节折算（默认约 3 字节 / token，按摘要真实用量在线校准），都不可用则留 0 | 压缩完成即刻展示 |
| 展示占用 | 末次真实测量与最近一条 `tokensAfter > 0` 的压缩中更晚落库者 | 会话列表 / 详情 `contextTokens`，并带 `contextTokensEstimated` 标识估算口径 |

### 10.4 预算驱动的窗口与自动压缩

预算只有一处实现（`internal/domain/ai/budget` 的 `Limits.Budget()`）：

```
budget = 容量 × context.budgetRatio − 固定开销(slot) − context.outputReserveTokens − context.toolResultReserveTokens
```

- 容量取档位绑定模型的上下文窗口（`Executor.ContextLimit`）；
- 固定开销由 `agent` 的校准器按档位维护：每次真实用量回传时用 `PromptTokens − 估算消息 token` 反推并做指数平滑，首轮无样本时用「系统提示 + 工具 schema + 模板」的静态上界；
- 输出与工具结果预留分别由 `context.outputReserveTokens`（默认 2048）与 `context.toolResultReserveTokens`（默认最大工具轮数 × 2048）给出。

`turns.genInput` 在持久化本轮用户消息**之前**按预算规划窗口：

1. 取「seq 大于 `summary_upto_seq`」的全部未摘要消息（不再按条数裁剪）；
2. `budget.Plan` 从最新一条反向累加 token，越过预算处即窗口起点，窗口之前的未摘要消息就是折叠集合；
3. 折叠集合非空时调用 `CompressSessionWithMetrics(..., "auto", ...)` 推进滚动摘要，`summary_upto_seq` 推进到窗口起点前一条，压缩检查点同时记录「压缩前占用」「是否为估算」与本次预算（`budget_tokens`）；
4. 折叠成功后重新加载会话、重新取未摘要消息并**只重规划一次**；摘要反而变长时仍超预算只告警，交由运行期降级处理，绝不静默丢弃历史。

回合内新产生的工具结果无法在规划时预见，故 `agent` 侧由 `contextGuardMiddleware` 在每次模型调用前按同一预算检查完整入参：先按 `context.retainToolRounds` 保留最近 N 轮工具结果，把更早的单结果工具消息替换为 `{"truncated":true,...}` 结构化占位；仍超预算时把最旧完整轮次折叠为一条确定性说明消息（不调用模型、不写会话摘要、不推进游标）；再超预算只告警并记指标，本轮继续。降级次数与释放 token 进入 `context.guard.*` 指标。

手动压缩端点 `/ai/session/:id/compact` 复用同一套 `CompactStream` 与检查点写入，因此摘要推进、`summary_upto_seq` 与压缩检查点口径一致。

---

## 11. 长期记忆的召回与写入

| 环节 | 实现 | 关键约束 |
| --- | --- | --- |
| 召回时机 | `newGenModelInput` 在 `RunContext.Memories` 为空时调用 `Runtime.RecallMemories` | 恢复运行不重新召回：`RunContext` 只在新运行时注入 |
| 召回条件 | `memory.enabled` 为真、`SessionID != 0`、`memory` 服务已装配 | 任一不满足返回 nil，不注入记忆段 |
| 召回失败 | 只告警，跳过记忆段 | 绝不中断生成 |
| 隔离维度 | 租户 + 属主用户 + Agent 类型 + 来源会话 | 跨用户、跨会话不可见 |
| 写入 | 模型调用 `memory_write`，运行期经 `WithMemoryRuntime` 注入写入器与归属 | 无会话运行拒绝写入；出厂默认 `enabled=false` |
| 抽取 | 压缩 / 滚动摘要时由 `memory.extractSystemPrompt` 抽取 | 抽取失败只进 `Warnings`，不影响摘要 |

记忆段的渲染只保留正文非空的命中，标题去空白后作为可选前缀；正文与标题都不参与模板二次解析（模板变量注入）。

---

## 12. 轮次锁定与回滚

### 12.1 锁定

- 上限来自 `session.maxUserTurns`（默认 20），`<=0` 表示不设上限。
- 有效轮次 = 会话内当前存在的 `role=user` 消息条数（`CountUserTurns`），被回滚删除的不计入。
- 锁定是派生态：`UserTurns >= MaxUserTurns` 即 `locked`，回滚使轮次降到上限以下即自动回 `paused`，没有解锁写路径。
- `/chat` 只对 `locked` 硬拒绝（400 + 1305）；`running` / `waiting` 允许发起，由抢占或作废挂起现场承担。

### 12.2 回滚与截断

| 操作 | 端点 | 语义 |
| --- | --- | --- |
| 截断到某轮提问前 | `/session/:id/messages/truncate` | 删除该轮及之后全部消息；同事务把会话 pending 现场置为已消费 |
| 分支 | `/session/:id/branch` | 把该轮及之前消息复制到新会话，不改源会话 |
| 交互回退 | `/agent/:id/interaction/reopen` | 回到某次审批 / 问卷的挂起状态（见 7.4） |
| 中止 | `/agent/:id/abort` | `loop.Stop(WithImmediate)`，等待收敛后作废挂起现场与 checkpoint |
| 删除会话 | `/session/delete`（请求体 `{ids}`，1..100；单条传单元素数组） | 删除会话的唯一入口：逐条先停掉并遗忘该会话的 TurnLoop，再硬删会话及其消息、交互、压缩检查点、长期记忆、运行现场与 checkpoint（含 `redo:` / `reopen:` 快照）；单条失败只进失败明细不阻断后续条目，HTTP 200 返回汇总结果 |

回滚与摘要的关系：`TruncateMessagesFromUserMessage` 在同一事务内若截断点落在已压缩区间，会回退到 `upto_seq < 截断起始 seq` 的最近检查点摘要与游标，并作废 `upto_seq >=` 截断点的检查点；无可用检查点时清空摘要并把游标置 0。压缩期间抽取的长期记忆不受回滚影响。

`Abort` 的两条路径：

- 有内存状态：取 `turnMu` → 丢弃挂起流 → 退役循环（`Abort` + `Wait`，让循环先把部分轮次落库）→ 以 `turn.completed(cancelled)` 收敛流 → 留底 `redo:` 快照 → 作废 pending 现场、清中断、取消 pending 交互、删会话检查点；
- 无内存状态（仅等待中）：直接走作废与清理，幂等。

### 12.3 会话数量配额

| 维度 | 口径 |
| --- | --- |
| 参数 | `session.maxSessions`（`session` 分组，出厂值 50；`<=0` 表示不设上限） |
| 计数范围 | 「租户 + 属主用户 + `origin=chat` + `status=active`」的会话数；归档会话与周期报告等内部运行会话不占名额 |
| 判限位置 | `session.Store.CreateChatSessionWithLimit`（创建）与 `BranchSessionFromUserMessage`（按用户消息建分支）在同一事务内先以 `FOR UPDATE` 锁定属主用户行，再计数并校验，使同一用户的「计数 + 插入」串行化 |
| 拒绝结果 | `contract.ErrSessionQuotaExceeded` → 400 + 业务码 1307，不落库；创建路径另在生成会话主题前做一次预检早拒（最终判限仍以事务内一次为准） |
| 前端 | `/ai/status` 出参 `maxSessions` 下发生效值，助手抽屉会话列表展示「会话 {used} / {limit}」，不设上限时只展示已用数 |

删除会话即释放名额，无需额外解锁写路径。

---

## 13. 失败模式与降级

| 失败点 | 行为 | 是否影响主流程 |
| --- | --- | --- |
| 无查询文本 | `loop.Stop(WithStopCause("no query"))` + `ErrNoQuery` | 是（请求失败） |
| 档位无 Agent | `Chat` 阶段返回英文错误，流不创建 | 是 |
| 循环已关闭 / 管理器已关闭 | `ErrLoopClosed` / `ErrManagerClosed` | 是 |
| `GenInput` 取历史失败 | 返回错误，`watchLoop` 以真实原因下发 `turn.error` + `completed(failed)` | 是 |
| 持久化中间消息失败 | 逐条告警并跳过，回合继续 | 否（可能丢部分消息行） |
| 引用快照为空 | 不发 `message.citations` | 否 |
| `SetPendingInterrupt` 失败 | 告警，挂起仍成立（`agent_runs` 已写） | 否（状态可能回退为「暂停」） |
| 客户端断开 | 只 detach 订阅，回合继续并写缓冲 | 否 |
| 慢订阅者 | 丢弃该条事件，客户端可带 `after` 重放 | 否 |
| 续播游标越界 | `resume.reset(gap)`，要求 `/render` | 否（前端多一次请求） |
| 挂起现场 / 快照缺失 | `ErrCheckpointMissing` / `ErrRedoUnavailable` | 是（该次操作失败） |
| `ClaimAgentRun` 无现场 | 映射 `ErrNoPendingRun`，前端提示无挂起运行 | 是 |
| 已消费现场重开前置缺失 | `ErrRedoUnavailable` 被吞掉并回落到原「已消费」语义，`/action` 映射 404 + 1300 | 是（该次操作失败） |
| 活跃会话数达上限 | `ErrSessionQuotaExceeded` → 400 + 业务码 1307，创建 / 分支被拒且不落库 | 是 |
| 压缩摘要失败 | 告警，`message.compress(done, foldedCount=0)` 或 `failed` | 否（摘要不推进） |
| 记忆召回失败 | 告警，跳过记忆段 | 否 |
| 停止会话超时 | `StopSession` 最多等 5 秒后继续删除流程 | 否 |

---

## 14. 关键不变量

1. **每会话单活跃回合**：`turnMu` 串行化启动与停止；抢占只在工具调用后的安全点发生，禁止按 HTTP 连接生命周期取消回合。
2. **运行上下文脱管且不含 `*gin.Context`**：`context.WithoutCancel` 派生，handler 返回后仍可继续执行与落库。
3. **块序号唯一分配点在投影器**：`assistantProjector.nextBlock` 是唯一自增处；实时与历史必须同构。
4. **续跑恒落在同一助手消息**：挂起保锚点行，续跑 `SetMessageID` 与 `ResumeFrom` 承接，杜绝「一次提问两条气泡」。
5. **checkpoint 是唯一引擎现场**：续跑读 checkpoint，不回放 `agent_messages`；正常收敛必须删除 `session:<id>` 键。
6. **交互状态不落状态列**：`StateOf` 派生；任一操作完成后必须经 `interactionSnapshot` 重算。
7. **业务码单点映射**：1305 / 1306 只由 `rejectGuardError` 产出，1307 只由会话配额拒绝产出，各端点不得自写。
8. **`pending_interrupt_id` 与现场同生共死**：`Action` 认领后立刻清空；挂起时与 `agent_runs` 一并写入。
9. **工具轮额度按 run 段计**：人工交互不消耗额度，纯自主循环仍受 `agent.maxToolRounds` 约束。
10. **引用以收集器快照为准**：实时 `message.citations` 与落库、历史快照三者同源。
11. **落库不得依赖请求上下文**：持久化统一 `context.WithoutCancel`。
12. **降级只告警不中断**：使用统计、记忆召回、滚动摘要、交互状态标记等增强路径失败一律告警。
13. **补偿重开不改写原现场**：只新增 pending 行与 `reopen:<UUID>` 副本，模板行保持 `consumed`、原检查点键字节不变，`reopened_from_id` 承担审计追溯。

---

## 15. 源码索引

| 主题 | 文件 |
| --- | --- |
| 回合管理器与抢占 / 中止 / 状态 / 已消费现场重开 | `internal/domain/ai/turns/manager.go` |
| TurnLoop 封装与四个回调 | `internal/domain/ai/turns/loop.go` |
| 类型、依赖与错误哨兵 | `internal/domain/ai/turns/types.go` |
| 环形缓冲与订阅 | `internal/domain/ai/turns/buffer.go` |
| 事件投影与续跑承接 | `internal/domain/ai/turns/projection.go`（`assistantProjector` 的全部方法）、`projection_support.go`（流式分片归并、工具调用记账、续跑更新与投影辅助函数） |
| 历史快照重建 | `internal/domain/ai/turns/history_snapshot.go`、`history.go` |
| 消息 / 交互 / 运行现场落库 | `internal/domain/ai/turns/persistence.go` |
| 事件协议与构造器 | `internal/domain/ai/contract/protocol.go`（协议类型与注册表）、`internal/domain/ai/turns/types.go`、`internal/domain/ai/turns/stream.go`（`Emitter`）、`cmd/tsgen`（前端类型生成） |
| 交互状态与守卫 | `internal/domain/ai/session/interaction.go` |
| Agent 装配、中间件链与轮数闸门 | `internal/domain/ai/agent/agent.go` |
| 提示词模板与注入顺序 | `internal/domain/ai/agent/prompt.go`、`internal/domain/ai/agent/gen_input.go` |
| 压缩与滚动摘要 | `internal/domain/ai/agent/agent.go`（`CompressSession` 等方法与按字节裁剪历史的 `TrimMessagesByBytes`） |
| 记忆与摘要实现 | `internal/domain/ai/memory/service.go`、`internal/domain/ai/memory/summary.go` |
| checkpoint 存储 | `internal/domain/ai/agent/checkpoint.go` |
| 工具结果截断与错误回灌 | `internal/domain/ai/agent/middleware_tool.go` |
| 瞬时错误重试与取消感知 | `internal/domain/ai/agent/middleware_resilient.go` |
| 审核分级中间件 | `internal/domain/ai/agent/middleware_audit.go` |
| 对话客户端超时与重试 | `internal/pkg/llm/client.go`、`internal/pkg/llm/retry.go` |
| SSE 端点 | `internal/adapter/http/views/ai/agent_stream.go`、`internal/adapter/http/views/ai/agent_events.go` |
| 交互事实装配与守卫映射 | `internal/adapter/http/views/ai/interaction.go` |
| 压缩端点 | `internal/adapter/http/views/ai/agent.go` |
| 会话存储（截断 / 分支 / 回退 / 配额 / 重开现场） | `internal/domain/ai/session/store.go`（截断 / 分支 / 配额 / `ReopenRun`）、`internal/domain/ai/session/interaction_rewind.go`（回退） |
| 行为参数注册表 | `internal/domain/ai/config/params.go` |
| 出厂参数 | `internal/migrations/core/002_fixtures.sql` |
| 入门导览 | `docs/curated/explanation/agent-architecture.md` |
| SSE 线协议 | `docs/curated/explanation/ai-assistant-sse-schema.md` |
