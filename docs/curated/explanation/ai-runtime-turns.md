# AI 运行时：回合、事件与交互

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/ai/turns`、`internal/domain/ai/agentkit`、`internal/domain/ai/interaction`、`internal/domain/ai/assistant`、`internal/adapter/http/views/ai`、`agent-docs/go-ai-runtime.md`

面向：需要修改回合编排、事件协议、挂起续跑或上下文压缩行为的中后端研发。

> 目标：读完之后能回答五个问题——一次提问在进程内如何被驱动并收敛、事件如何从 ADK 事件投影成领域事件、挂起与续跑究竟保存和消费了什么、交互状态与守卫为什么不需要状态列、以及超时/重试/压缩/记忆在链路中的确切位置与降级方式。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/go-ai-runtime.md` 为准；入门级导览见 `docs/curated/explanation/agent-architecture.md`，SSE 线协议细节见 `docs/curated/explanation/ai-assistant-sse-schema.md`，本文不重复这两篇的内容。

---

## 1. 结论摘要

1. **每个会话一个 TurnLoop，且与 HTTP 连接解耦**。`turns.Manager` 为每个会话持有 `adk.TurnLoop[*ChatItem, M]`，以 `context.WithoutCancel(ctx)` 派生进程级上下文执行；浏览器断开只解除 SSE 订阅，回合继续运行并写入内存缓冲。
2. **单会话单活跃回合，抢占发生在工具调用之后**。新提问经 `loop.Push(item, adk.WithPreempt(adk.AfterToolCalls))` 抢占旧回合，旧流以 `turn.preempted` 收敛，新回合重新 `turn.started`；不按 HTTP 生命周期取消回合。
3. **全部服务端输出是领域事件，SSE 只是订阅者**。事件信封、内容块、载荷类型只在 `internal/domain/ai/assistant` 声明；每会话一条有界环形缓冲（容量 512），前端可用 `?after=<seq>` 重连续播，游标越界即要求重新 `/render`。
4. **投影器是块序号的唯一分配点**。`streamAssistantEvents` 把 ADK 事件投影为 `reasoning` / `content` / `tool_calls` / `approval` / `questionnaire` / `next_steps` 块，实时流与 `/render` 历史重建共用同一套构建逻辑，因此刷新前后块类型、顺序与工具状态一致。
5. **交互状态是派生量，不是状态列**。主状态 `running / waiting / locked / paused` 由 `interaction.StateOf(facts)` 全函数按严格优先级短路得出，五个守卫只消费该推导结果，拒绝时统一映射业务码 1305 / 1306。
6. **挂起现场的唯一权威是引擎 checkpoint**。`agent_checkpoints` 以 `session:<id>` 保存 TurnLoop 现场；`agent_runs` 只承载待处理调用、引用、锚点消息与 checkpoint 键，续跑不回放消息表。
7. **续跑承接同一助手消息**。续跑流通过 `ResumeFrom` 承接块序号、工具调用定位与待更新块，审批 / 问卷块原位更新，因此「一轮提问恒只有一条助手消息」。
8. **工具轮数按 run 段重新计数**。ADK 的生成循环上限被抬到 `1<<20`，真正的约束由 `Runtime.RunOptions()` 的 `AfterToolCalls` 钩子施加，人工审批不消耗工具轮额度。
9. **超时策略按流式 / 非流式分流**。对话客户端不设置 `http.Client.Timeout`，模型超时只用于连接建立与响应头；非流式 `Generate` 才施加整请求截止时间并按热参数放宽重试，流式只保留 429 类瞬时错误重试。
10. **自动压缩在回合主路径触发**。`turns.genInput` 在持久化用户消息前按「末次真实用量 / 当前档位容量」判断是否达到 `session.compactThresholdRatio`，达到则强制推进滚动摘要；失败仅告警，不阻断生成。

一句话概括：**请求到达后先被复制成 ChatItem 推入会话专属 TurnLoop，循环在脱管上下文里驱动 ADK Agent，事件经投影器逐块投影进环形缓冲，SSE 只做订阅转发；需要人参与时把引擎现场写进 checkpoint 并落交互，用户操作经原子认领后回填 `ResumeParams.Targets` 续跑同一条助手消息。**

---

## 2. 范围与边界

| 关注点 | 负责 | 不负责 |
| --- | --- | --- |
| 回合驱动 | 启动、抢占、中止、收敛、状态快照 | 模型能力、提示词内容（`agentkit`） |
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
  L --> A["agentkit.Runtime: 档位 Agent + Runner"]
  A --> T["工具: builtin / MCP / client"]
  L --> P["assistantProjector 事件投影"]
  P --> B["turnStream 环形缓冲 512"]
  B --> H
  L --> C["agent_checkpoints 引擎现场"]
  L --> S["session.Store 消息 / 交互 / 运行现场"]
  P --> E["assistant.Emitter 事件信封"]
```

这张图说明三件事：请求侧只有 `views/ai` 一层适配；运行侧由 `Manager` 与 `genericSessionLoop` 双层持有（前者管生命周期与抢占，后者管单次 `TurnLoop`）；输出侧的事件先进入 `turnStream`，SSE 处理器只是读取缓冲并把事件写成 `id:` + `data:` 行。

关键对象与职责：

| 对象 | 位置 | 职责 |
| --- | --- | --- |
| `Manager` | `internal/domain/ai/turns/manager.go` | 每会话 `sessionState`（`turnMu` / `loop` / `current` / `suspended` / `running`）、启动与抢占、中止、状态快照、交互回退 |
| `genericSessionLoop` | `internal/domain/ai/turns/loop.go` | 构造 `adk.TurnLoop` 的四个回调（`GenInput` / `GenResume` / `PrepareAgent` / `OnAgentEvents`），并把结果持久化 |
| `turnStream` | `internal/domain/ai/turns/buffer.go` | 有界环形缓冲、订阅扇出、事件构造、续跑承接（`ProjectionSeed` / `ResumeFrom`） |
| `assistantProjector` | `internal/domain/ai/turns/assistant_stream.go` | 消费 ADK 事件，分配块序号，产出领域事件与 `StreamResult` |
| `assistant.Emitter` | `internal/domain/ai/assistant/events.go` | 信封与游标（`v/seq/type/sessionID/runID/messageID/ts/payload`） |
| `Runtime` | `internal/domain/ai/agentkit/agent.go` | 每档位 Agent + Runner、中间件链、`RunOptions` 工具轮闸门、checkpoint 存储 |
| `InteractionFacts` / `StateOf` | `internal/domain/ai/interaction/interaction.go` | 状态推导与守卫，纯函数、不查库 |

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

事件类型常量集中在 `internal/domain/ai/assistant/types.go`：

| 分组 | 事件 | 说明 |
| --- | --- | --- |
| 快照 | `snapshot.begin` / `snapshot.message` / `snapshot.end` | `/render` 的历史重建，`seq` 仅用于回放排序 |
| 续播 | `resume.begin` / `resume.reset` | 游标有效则开始重放；失效（gap）则要求改调 `/render` |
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
- 每个订阅者一个容量 64 的通道；订阅者过慢时直接丢弃该条（可带 `after` 重连后从环形缓冲重放），绝不阻塞生成。
- `Manager.Events` 的游标裁决：`after < first-1` 或 `after > next-1` 返回 `resume.reset(reason=gap)`；否则回放缓冲并附 `resume.begin`。
- 已收敛的流不再回放：`state.current == nil` 或 `stream.Closed()` 时返回 nil，由视图层让前端以 `/render` 为准。
- `/render` 从 `agent_messages.payload`、`agent_interactions`、`pending_interrupt_id` 重建历史，再加当前在途缓冲快照，输出与实时流同构。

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

`StateOf` 是全函数：任一输入组合必落且仅落一个主状态，因此不存在「未定义」或并列状态。子状态归一是必要的防御——运行子状态不在 `{generating, thinking, tool_calling, compacting}` 时兜底 `generating`，未知挂起种类兜底 `approval`（保守当作需授权），未知助手终局兜底 `success`。

### 6.2 事实装配

`internal/adapter/http/views/ai/interaction.go` 的 `agentInteractionFacts` 是唯一装配入口：

| 事实 | 来源 | 缺省处理 |
| --- | --- | --- |
| `LiveRunning` | `turns.Manager.State.Running` | 读失败按 false |
| `PendingKind` | `State.Interrupted` 且存在 pending 问卷交互 → `answer`，否则 `approval` | 恒保守为 `approval` |
| `UserTurns` | `State.UserTurns`（`CountUserTurns`） | 0 |
| `MaxUserTurns` | 参数 `session.maxUserTurns`（默认 20，`<=0` 不锁） | — |
| `LastAssistantPhase` | `State.LastErr` 非空 → `failed`，否则视为成功 | 空串按成功 |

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

图的重点是「一次挂起只被消费一次」：`ClaimAgentRun` 是原子认领点，重复提交或归属不符会得到专用哨兵（`ErrAgentRunNotFound` / `ErrAgentRunConsumed`，视图层映射为无挂起运行），因此在并发双击提交时只有一个请求能续跑。

### 7.2 挂起时到底存了什么

| 存储 | 内容 | 作用 |
| --- | --- | --- |
| `agent_checkpoints`（键 `session:<id>`） | 序列化后加密的 TurnLoop / Agent 现场 | 续跑的唯一权威，续跑不回放消息表 |
| `agent_runs` | `status=pending`、`slot`、`checkpoint_id`、`pending_calls`、`citations`、`anchor_message_id` | 认领对象与续跑所需的档位、调用清单、既有引用 |
| `agent_interactions` | `kind` / `status` / `seq` / 加密 `payload` | 审批决策、问卷题目与作答、下一步，历史回放据此重建 |
| `agent_sessions.pending_interrupt_id` | 逗号分隔的根中断 ID | 让 `/status` 在无内存回合时也能推导「等待中」 |
| `agent_messages` 锚点行 | `phase=suspended`、载荷为空 | 绑定交互与运行现场；续跑终态写回同一行 |

### 7.3 续跑路径

`Manager.Action` 的固定顺序：

1. 校验动作（`contract.ValidateActionRequest`），`chat.send` 一律拒绝（下一步发送走 `/chat`）；
2. `ClaimAgentRun` 认领现场，失败即 `ErrNoPendingRun`；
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
| `agent.maxToolResultBytes` | 32768 | 单条工具结果注入模型前的字节上限，`<=0` 不截断 |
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
| 工具结果过大 | 按 `maxToolResultBytes` 截断（UTF-8 rune 边界） | 32768 | 可能产生非法 JSON，属已知风险（见第 15 章） |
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
| 执行 | `agentkit.CompressSession(reason=manual)` → `memory.CompactStream` → `UpdateSummaryAndCheckpoint` |
| 上报 | `message.compress`：`running`（含 `tokensBefore`）→ `draft` 增量 → `done`（含 `foldedCount` / `tokensAfter` / `summary`）；有待折叠却未产出摘要时置 `failed` |
| 收尾 | 未上报终态（如记忆服务未装配）时显式补一条 `failed`，避免前端停在 `running` |
| 记忆 | `memory.enabled=true` 时从被折叠消息抽取长期记忆（`memory.extractMaxItems`，默认 5） |

压缩不删除任何消息，只前移上下文起点；每次推进都在同一事务内追加一条 `agent_session_compactions` 检查点（摘要加密、随会话级联删除），消息列表按 `upto_seq` 把记录锚定到被折叠的最后一条消息，刷新后仍能回显历史压缩卡片。

### 10.3 压缩后占用口径

| 口径 | 取值 | 用途 |
| --- | --- | --- |
| `ContextTokens` | 最近一条有用量记录的助手消息的真实 `PromptTokens` | 压缩基线，绝不用估算度量下一次压缩 |
| `TokensAfter` | 优先按摘要模型用量估算，其次按字节折算（约 3 字节 / token），都不可用则留 0 | 压缩完成即刻展示 |
| 展示占用 | 末次真实测量与最近一条 `tokensAfter > 0` 的压缩中更晚落库者 | 会话列表 / 详情 `contextTokens` |

### 10.4 自动压缩触发

`turns.genInput` 在持久化本轮用户消息**之前**调用 `maybeCompactBeforeTurn`：按有效档位读取 `ContextLimit(slot)`，用 `ContextTokens` 取最近一条有用量记录的助手消息 `PromptTokens`，计算 `占用 / 容量`；达到 `session.compactThresholdRatio` 时载入完整历史，经 `EvictedForSummary` 圈定窗口外且未被摘要覆盖的消息，调用 `CompressSession(..., "auto", slot, nil)` 强制推进滚动摘要（不受 `memory.summaryMinEvictedMessages` 下限约束），成功后重新加载会话，使本次生成直接使用新摘要。任一环节失败只告警，不阻断生成。

`agentkit` 侧仍保留 `RefreshSummary`（按条数下限的滚动摘要）与手动压缩端点 `/ai/session/:id/compact`；自动路径复用同一套 `CompactStream` 与检查点写入，因此摘要推进、`summary_upto_seq` 与压缩检查点口径一致。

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

回滚与摘要的关系：`TruncateMessagesFromUserMessage` 在同一事务内若截断点落在已压缩区间，会回退到 `upto_seq < 截断起始 seq` 的最近检查点摘要与游标，并作废 `upto_seq >=` 截断点的检查点；无可用检查点时清空摘要并把游标置 0。压缩期间抽取的长期记忆不受回滚影响。

`Abort` 的两条路径：

- 有内存状态：取 `turnMu` → 丢弃挂起流 → 退役循环（`Abort` + `Wait`，让循环先把部分轮次落库）→ 以 `turn.completed(cancelled)` 收敛流 → 留底 `redo:` 快照 → 作废 pending 现场、清中断、取消 pending 交互、删会话检查点；
- 无内存状态（仅等待中）：直接走作废与清理，幂等。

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
7. **业务码单点映射**：1305 / 1306 只由 `rejectGuardError` 产出，各端点不得自写。
8. **`pending_interrupt_id` 与现场同生共死**：`Action` 认领后立刻清空；挂起时与 `agent_runs` 一并写入。
9. **工具轮额度按 run 段计**：人工交互不消耗额度，纯自主循环仍受 `agent.maxToolRounds` 约束。
10. **引用以收集器快照为准**：实时 `message.citations` 与落库、历史快照三者同源。
11. **落库不得依赖请求上下文**：持久化统一 `context.WithoutCancel`。
12. **降级只告警不中断**：使用统计、记忆召回、滚动摘要、交互状态标记等增强路径失败一律告警。

---

## 15. 已知不足与改进建议

### 15.1 自动压缩缺少阈值触发的专项测试

现象：自动压缩已在 `genInput` 接线，但现有测试主要覆盖手动压缩与正常对话，尚未有「占用达到阈值 → 自动折叠 → 摘要与游标推进」的集成用例。原因：构造真实 `ContextTokens`、档位容量与压缩模型需要额外测试装配。影响：阈值触发、失败告警与「不受最小条数下限约束」三条语义缺少回归保护。建议：补一条集成测试，直接播种带 `PromptTokens` 的助手消息与 `SlotContextLimit`，断言 `summary_upto_seq` 推进且生成继续。

### 15.2 工具结果截断可能破坏 JSON

现象：`knowledge_search` 整篇展开后结果可能超过 `agent.maxToolResultBytes`（32768 字节），中间件按字节截断并追加 `...`，模型收到非法 JSON。原因：展开预算以 rune 计（26000），校验只要求字节上限不小于 rune 上限。影响：模型可能解析失败并重试，浪费额度。建议：工具序列化后按实际字节数自检，超限则退回分块结果而不是截断整篇；或把校验关系提升为 `≥ 4 ×`。

### 15.3 挂起现场无过期与无配额

现象：挂起现场只随会话删除，`agent_checkpoints` 与 `agent_runs` 可能长期驻留。原因：有意设计（挂起现场无超时）。影响：大量中断会话会累积存储与清理成本。建议：为 `pending` 现场加容量 / 时长监控与运维清理命令，而不是引入自动过期（会破坏「等待中无超时」语义）。

### 15.4 续播只依赖内存缓冲

现象：进程重启后，运行中的增量无法续播，只能 `/render` 看已落库历史。原因：缓冲仅在内存。影响：重启会丢失「已生成但未落库」的片段。建议：把关键中间增量（如工具调用状态）也落库，或在重启收敛时把在途消息标记为 `failed` 并说明原因（当前已有按 `phase` 收敛的孤儿处理，可复用）。

### 15.5 退订宽限未覆盖抢占与多订阅者并发

现状：已实现「最后一名订阅者退订 → 宽限计时 → 到期且仍无订阅者则中止」，并用 `TryBeginAbort` 封闭「到期瞬间重连」的竞态；已有单订阅者自动中止与宽限内重连取消的测试。剩余问题：没有覆盖「多订阅者先后退订」「宽限内新轮次抢占旧流」「管理器关闭与计时器到期并发」三类场景，且宽限期按秒取整，无法在测试中缩短到毫秒级。建议：补并发测试，并在测试装配中允许注入毫秒级宽限或直接测试 `abortIdleStream` 的状态机。

### 15.6 交互状态与运行阶段的空会话口径

现象：空会话推导为「暂停 / 成功」，`LastErr` 为空即视为成功。原因：`pausedSubstateOf` 把「无终局」与「成功」同归。影响：无法区分「从未运行」与「上次成功」。建议：新增显式子状态或前端按消息条数区分展示。

---

## 16. 源码索引

| 主题 | 文件 |
| --- | --- |
| 回合管理器与抢占 / 中止 / 状态 | `internal/domain/ai/turns/manager.go` |
| TurnLoop 封装与四个回调 | `internal/domain/ai/turns/loop.go` |
| 类型、依赖与错误哨兵 | `internal/domain/ai/turns/types.go` |
| 环形缓冲与订阅 | `internal/domain/ai/turns/buffer.go` |
| 事件投影与续跑承接 | `internal/domain/ai/turns/assistant_stream.go` |
| 历史快照重建 | `internal/domain/ai/turns/assistant_history.go` |
| 消息 / 交互 / 运行现场落库 | `internal/domain/ai/turns/persistence.go` |
| 事件协议与构造器 | `internal/domain/ai/assistant/types.go`、`internal/domain/ai/assistant/events.go` |
| 交互状态与守卫 | `internal/domain/ai/interaction/interaction.go` |
| Agent 装配、中间件链与轮数闸门 | `internal/domain/ai/agentkit/agent.go` |
| 提示词模板与注入顺序 | `internal/domain/ai/agentkit/prompt.go`、`internal/domain/ai/agentkit/gen_input.go` |
| 压缩与滚动摘要 | `internal/domain/ai/agentkit/compaction.go` |
| 记忆与摘要实现 | `internal/domain/ai/memory/service.go`、`internal/domain/ai/memory/summary.go` |
| checkpoint 存储 | `internal/domain/ai/agentkit/checkpoint.go` |
| 工具结果截断与错误回灌 | `internal/domain/ai/agentkit/middleware_tool.go` |
| 瞬时错误重试与取消感知 | `internal/domain/ai/agentkit/middleware_resilient.go` |
| 审核分级中间件 | `internal/domain/ai/agentkit/middleware_audit.go` |
| 对话客户端超时与重试 | `internal/pkg/llm/client.go`、`internal/pkg/llm/retry.go` |
| SSE 端点 | `internal/adapter/http/views/ai/agent_stream.go`、`internal/adapter/http/views/ai/agent_events.go` |
| 交互事实装配与守卫映射 | `internal/adapter/http/views/ai/interaction.go` |
| 压缩端点 | `internal/adapter/http/views/ai/agent.go` |
| 会话存储（截断 / 分支 / 回退） | `internal/domain/ai/session/branch.go`、`internal/domain/ai/session/interaction_rewind.go` |
| 行为参数注册表 | `internal/domain/ai/config/params.go` |
| 出厂参数 | `internal/migrations/core/002_fixtures.sql` |
| 入门导览 | `docs/curated/explanation/agent-architecture.md` |
| SSE 线协议 | `docs/curated/explanation/ai-assistant-sse-schema.md` |
