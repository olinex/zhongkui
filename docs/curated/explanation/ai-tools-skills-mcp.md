# AI 工具、技能与 MCP

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/ai/tools`、`internal/domain/ai/config/tool_specs.go`、`internal/domain/ai/agent`、`internal/domain/ai/skill`、`internal/domain/ai/llmaccess/tools.go`、`agent-docs/go-ai-knowledge.md`

面向：需要新增内置工具、接入 MCP 服务器、调整审批策略或维护技能体系的后端研发。

> 目标：读完之后能回答五个问题——一个工具从声明到被模型调用要经过哪几处、client 工具为什么必须挂起而不是本地执行、`api_invoke` 的白名单校验到底拦了什么、内置技能与自定义技能的区别与装配路径、MCP 服务器的探活 / 对账 / 降级各自发生在哪一层。
> 说明：本文描述当前实现，规范以 `AGENTS.md`、`agent-docs/go-ai-knowledge.md` 与 `agent-docs/go-ai-runtime.md` 为准；回合与事件机制见 `docs/curated/explanation/ai-runtime-turns.md`，RAG 检索细节见 `docs/curated/explanation/ai-knowledge-rag.md`。

---

## 1. 结论摘要

1. **工具来源只有三类**：`builtin`（平台内置，本地执行）、`mcp`（远端 MCP 服务器，经会话取回工具）、`client`（前端在用户凭据下执行，后端只下发 schema 与挂起请求）。
2. **内置工具由三处共同定义**：`internal/domain/ai/config` 的 `ToolSpecs`（键与分组）、`002_fixtures.sql` 的 `llm_tools` 出厂行、`internal/domain/ai/tools` 的 `init()` 注册实现；三者由守卫测试双向锁定，缺一处即失败。
3. **schema 由入参结构体推导**：`mustInferTool` 用 eino 的 `utils.InferTool` 从 Go 结构体生成 JSON schema，推导失败直接 panic（编程缺陷），工具描述与参数说明均为中文。
4. **client 工具命中即中断**：`ask_user` 与 `api_invoke` 实现为 `tool.InvokableTool`，首次调用 `tool.StatefulInterrupt` 挂起，续跑时按 `ToolResumeResult` 回灌结果；后端从不代用户执行。
5. **审批是两轴合成**：审核重要级 `auditLevel`（`must` / `suggest` / `auto` / `none` / `unavailable`）× 三档会话阀门 `reviewValve` 在 `needsHumanReview` 单点合成；后端工具在需人工时同样插入审批中断，问卷类 `ask_user` 恒豁免；分级模型不可用时按参数 `agent.auditFallback` 降级（出厂 `followValve`）。
6. **`api_invoke` 的入参是规范化的**：模型只能给能力 ID、路径参数与请求体；后端在挂起前完成白名单、路径、体积与完整性校验，产出 `{capability, method, path, params}` 交给前端执行。
7. **内置技能 = 注册行 + 代码正文**；注册行给出名称 / 明文描述 / 启停，正文由 `skill.BuiltinSkills` 按名提供，二者的漂移由双向守卫测试拦截。
8. **技能按轮次锚定**：`agent_messages.skill_id/skill_name` 是写入时的快照，同一会话不同轮次可换技能；`skill_id` 为 NULL 表达「未选技能」，不以 0 充数。
9. **能力地图既是知识也是白名单**：`views.WithCapability` 单点声明，`zki sync capabilities` 写入 `capability` 分区供检索，运行期快照同时作为 `api_invoke` 的可调用白名单。
10. **MCP 按服务器粒度降级**：连接、握手或取工具失败只跳过该服务器的全部工具并记警告；服务器未启用是显式选择，整体跳过且不告警。
11. **MCP 会话按 TTL 复用**：工具清单与会话由 `mcpCatalogCache` 持有，`agent.mcpCatalogTTLSeconds` 内重建运行时不再全量拨号；健康快照（`server` / `lastOK` / `handshakeMS` / `failures`）经 `AgentStatusOut.tools` 暴露。

一句话概括：**工具是一张「名字 → schema + 执行器」的表，内置走本地实现、MCP 走远端会话、client 只留 schema 与挂起通道；技能是叠加在系统提示上的一轮次正文；能力地图把「可被知晓」与「可被调用」统一到同一份声明。**

---

## 2. 范围与边界

| 关注点 | 本文覆盖 | 不在本文 |
| --- | --- | --- |
| 工具声明 | 元信息注册表、出厂行、实现注册表、守卫测试 | 工具的具体算法实现细节 |
| 工具装配 | `llmaccess.Store.LoadTools` 的三种来源合并与降级 | 运行时热重载时序（见 `internal/domain/ai` 根包） |
| 工具执行 | 中间件链、结果截断、错误回灌、审批中断 | 前端审批面板交互细节 |
| 技能 | 内置 / 自定义、选择、按轮次锚定、提示词注入 | 技能正文的写作方法论 |
| 能力 | 声明、知识分区、`api_invoke` 白名单 | 接口本身的业务语义 |
| MCP | 注册、探活、对账、工具取回 | MCP 协议实现（`mark3labs/mcp-go`） |

---

## 3. 工具来源与调用路径

```mermaid
flowchart TD
  DB["llm_tools 行 (enabled=true)"] --> LT["llmaccess.Store.LoadTools"]
  LT -->|source=builtin| BB["tools.Build 按名解析实现"]
  LT -->|source=mcp| MC["按服务器拨号一次并取回远端工具"]
  LT -->|source=client| CT["只并入 tools 注册表登记的 schema"]
  BB --> TS["ToolSet.Tools / Infos"]
  MC --> TS
  CT --> TS
  TS --> RT["agent.Executor 每档位 Agent"]
  CLI["client 执行器 ask_user / api_invoke（tools 注册表构建）"] --> RT
  RT --> MD["模型 tool_calls"]
  MD --> AU{"审核中间件分级"}
  AU -->|client 工具| IR["StatefulInterrupt 挂起"]
  AU -->|后端工具 must| IR
  AU -->|其余| EX["本地执行并截断结果"]
```

这张图的关键在最后两跳：`ToolSet.Infos` 是模型能看到的清单，`ToolSet.Tools` 是本地能执行的清单，二者**不等长**——client 工具只出现在 `Infos` 里，其执行器由 `agent.Executor.New` 按同一注册表（`tools.SpecsBySource`）逐个 `tools.Build` 后追加，并以中断代替本地执行；`llm_tools` 停用某行时 schema 与执行器一并消失。

| 来源 | 执行位置 | 是否需要审批 | 出厂启用 |
| --- | --- | --- | --- |
| `builtin` | 后端进程内 | 仅 `auditLevel=must` 时 | 除 `memory_write` 外默认启用 |
| `mcp` | 远端 MCP 服务器 | 仅 `auditLevel=must` 时 | 由管理员在同步后启用（新增行默认停用） |
| `client` | 前端（用户凭据） | 除问卷类外走两轴合成 | `ask_user` / `api_invoke` 默认启用 |

---

## 4. 内置工具的三处同步

### 4.1 三处职责

| 位置 | 内容 | 缺失后果 |
| --- | --- | --- |
| `internal/domain/ai/tools` 的注册表（`Register` / `tools.Specs`） | 工具名、来源、版本、分组、schema 与执行器构造（builtin 与 client 同处声明） | 启动期 `Register` 直接 panic（空名 / 空来源 / 空分组 / nil 构造器 / 重复登记） |
| `internal/domain/ai/config/tool_specs.go` 的 `ToolSpecs` | 由工具注册表投影出的「名称 + 分组」只读视图 | 投影缺失即与实现漂移，装配期 `Build` 报英文错误 |
| `002_fixtures.sql` 的 `llm_tools` INSERT 段 | 出厂行（`source` / `enabled` / `remote_name`） | `internal/domain/ai/config/tools_fixture_test.go` 双向集合校验失败 |

`tools.Register` 对空名、空来源、空分组、nil 构造器与重复登记一律 panic，把配置缺陷挡在启动阶段；`ToolSpecs` 只是注册表的投影视图，不再单独维护名称清单，因而不会与实现漂移。

### 4.2 守卫测试拦的是什么

`TestBuiltinToolsFixtureMatchesRegistry` 按分组分别校验：

- `builtin` 分组：fixture 的 `source='builtin'` 行集合与注册表声明**双向**一致（多一行、少一行都失败）；
- `client` 分组：fixture 的 `source='client'` 行与注册表一致，且每个名字在工具注册表中都登记为 client 工具并自带 schema；
- 同一工具在 fixture 中不得重复声明。

这也是「新增内置工具不需要改装配代码」的前提：装配层只按名遍历 `llm_tools`，注册表与实现各自扩展。

### 4.3 当前注册的工具

| 类别 | 工具 | 说明 |
| --- | --- | --- |
| 知识与记忆 | `knowledge_search`、`memory_write` | 检索用户知识库；写入单会话可见的长期记忆 |
| 数学 | `math_eval`、`unit_convert`、`base_convert` | 表达式求值（govaluate）、单位换算、进制转换 |
| 时间 | `datetime_calc` | 内嵌 `time/tzdata` 兜底 IANA 时区 |
| 文本与编码 | `regex`、`text_stats`、`hash`、`encode_convert`、`uuid` | 正则、统计、摘要、编码转换、UUID 生成 |
| 数据 | `json`、`json_diff`、`csv_parse`、`url_parse` | 格式化 / 校验、差异、CSV 解析、URL 解析 |
| 图表 | `mermaid_check` | 官方解析器校验图表源码 |
| 高阶方程 | `poly_solve`、`linear_solve`、`root_find`、`nonlinear_solve` | 多项式、线性方程组、求根、非线性方程 |
| client | `ask_user`、`api_invoke` | 问卷与平台能力调用 |

通用计算的纯算法不在 `internal/domain/ai/tools` 内：它们在 `internal/pkg/utils`（`math.go` / `equation.go` / `datetime.go` / `text.go` / `encoding.go` / `data.go`）按类别分文件实现，`tools` 只留同名薄适配器（解析入参、补缺省、调 utils、包错误前缀、序列化结果）。依赖方向固定为 `internal/domain/ai → internal/pkg`，`utils` 不得反向依赖也不得 import Eino。

`mermaid_check` 是唯一依赖进程内 JS 运行时的工具：`internal/pkg/mermaid` 把官方 `assets/mermaid.min.js` 注册进 `internal/pkg/jsengine` 的共享 goja 引擎，调用 `mermaid.parse` 校验，单二进制内完成、不依赖 Node/Chromium。该 bundle 必须与 `web/package.json` 的 mermaid 版本同源（当前 12.1.0），升级前端时同步替换，否则校验口径与渲染分叉。

### 4.4 schema 推导

```mermaid
flowchart LR
  ST["入参结构体 T"] --> INF["utils.InferTool"]
  INF --> SC["JSON schema（含 enum 与描述）"]
  ST --> UN["WithUnmarshalArguments"]
  UN --> IN["工具 InvokableRun"]
  IN --> OUT["WithMarshalOutput"]
  OUT --> R["字符串结果"]
```

`mustInferTool` 显式替换了 eino 的默认编解码：入参用 `encoding/json` 反序列化到结构体，出参若本身是字符串则原样返回、否则 JSON 序列化。这样工具的错误文本与出参线形状与迁移前保持一致，也避免重复编码。结构的字段描述取自 `jsonschema` / `jsonschema_description` 标签，`enum` 标签会展开成取值枚举（如 `memory_write` 的 `kind`、`knowledge_search` 的 `format`）。

---

## 5. client 工具：命中即挂起

### 5.1 为什么要挂起

需要以用户自身身份执行的调用（平台原生接口、向用户提问）不允许后端拿服务凭据直连。规范把这条定成硬约束：**后端下发工具调用请求 → 前端以用户凭据执行 → 结果回传续跑**。因此 client 工具在第一次被调用时不产生任何副作用，只做「校验 + 挂起」：

| 工具 | 首次调用 | 续跑 |
| --- | --- | --- |
| `ask_user` | 校验问卷结构 → `StatefulInterrupt(QuestionnaireRequest)` | 读 `ToolResumeResult.Result`（含 `answers`）回灌 |
| `api_invoke` | 校验并规范化入参 → `StatefulInterrupt(ApprovalRequest, canonicalArgs)` | 读前端执行结果回灌 |

`ask_user` 的参数校验是结构化的：至少 1 题、每题 `id` / `question` 非空、候选答案 1~3 条且 `text` 非空。校验失败按工具失败回灌（`invalid ask_user arguments: ...`），让模型修正后重试，而不是挂起一个空问卷。

无人值守运行（`agent.AutomationFrom(ctx)`）走另一条分支：`ask_user` 直接返回固定降级提示 `AskUserUnattendedNotice`；`api_invoke` 交给服务端回调执行（`automation.InvokeAPI`），任何失败都作为工具结果文本回灌，不产生中断。

### 5.2 结果回灌文案

`clientToolResumeResult` 把前端回传的 `ToolResumeResult` 映射为固定文本，模型据此决定下一步：

| 条件 | 回灌文本 |
| --- | --- |
| `result == nil` | `no result was provided for this call` |
| `Approved == false` | `the user declined to execute this call; do not retry it without a clear reason` |
| `Error != ""` | 前端给出的错误文本 |
| `NoResult == true` | `no result was provided for this call` |
| 其余 | `Result` 原文 |

这套文案是解析契约的一部分，改动会影响模型的重试行为。

---

## 6. 审批：两轴合成与单点判定

### 6.1 判定矩阵

`audit.needsHumanReview(level, valve)` 是唯一实现：

| 重要级 \ 阀门 | `each` | `auto` | `none` |
| --- | --- | --- | --- |
| `must` | 人工 | 人工 | 人工 |
| `suggest` | 人工 | 人工 | 自动 |
| `auto` | 人工 | 自动 | 自动 |
| `none` | 人工 | 自动 | 自动 |

语义：`must` 是绝对下界（任何阀门都需人工），`each` 也是绝对下界（任何重要级都需人工），`auto` 阀门下仅 `auto` / `none` 可自动，`none` 阀门下仅 `must` 需人工。会话默认阀门为 `each`（`models/ai.DefaultReviewValve`），不产生静默行为变更。

### 6.2 中间件的分工

| 中间件 | 位置（外层到内层） | 职责 |
| --- | --- | --- |
| `resilientMiddleware` | 1 | 瞬时错误重试（仅 agentic）、ctx 取消感知流 |
| `auditMiddleware` | 2 | 每轮模型调用后批量分级，写入 run-local 状态；对 `must` 后端工具插入审批中断 |
| `toolExecMiddleware` | 3 | 结果按 `context.toolResultTrimBytes` 结构化裁剪；非中断错误转文本 |

`auditMiddleware.AfterModelRewriteState` 从最新助手消息提取 tool_calls（排除 `ask_user`），用一次独立 LLM 调用批量分级，写入 `adk.SetRunLocalValue`（随 checkpoint gob 往返，类型在 `init()` 注册），并把轮次加一。分级器 `audit.Evaluator.Levels` 的行为口径：

| 情形 | 结果 |
| --- | --- |
| 优先档位 | `flash`；解析失败回退本次运行档位 |
| 两个档位都不可用 / 模型报错 / 空响应 / 解析失败 | 全部回落 `must` 并告警 |
| 返回条数与调用数不一致 | 未匹配的调用回落 `must` |
| 返回非法 `level` 字面量 | 该调用回落 `must` |
| `ask_user` | 恒 `none` / 不需审批，且不参与合成 |
| 后端的非 client 工具 | `ApprovalRequired = (level == must)`，不受阀门影响 |
| client 工具（除问卷） | `ApprovalRequired = needsHumanReview(level, valve)` |
| 无人值守运行 | 保留 `AuditLevel` 供日志，`ApprovalRequired` 一律 false |

最后一条是定位说明：`approvalRequired` 是**判定单点**而不是安全兜底——client 工具由前端持用户凭据执行，后端不阻止前端绕过；合成结果用于告知与审计留痕（`agent_runs.pending_calls` 记录每条调用的 `auditLevel` 与 `approvalRequired`），真正的闸门在前端。

### 6.3 挂起载荷

`approvalRequest` / `apiInvokeApprovalRequest` 构造 `contract.ApprovalRequest`：`callID`、`toolName`、`arguments`、`auditLevel`（缺省 `must`）、`approvalRequired`、`execOwner`（`backend` / `client`）、`round`。这些字段随中断信息进入投影器，最终落成审批块的调用清单与 `agent_runs.pending_calls`。

---

## 7. `api_invoke` 白名单校验流程

```mermaid
flowchart TD
  A["模型入参 JSON"] --> B["DecodeObject + binding 校验"]
  B --> C{"capability 在能力快照中"}
  C -->|否| E1["错误文本回灌"]
  C -->|是| D{"Invokable"}
  D -->|否| E1
  D -->|是| F["params: 空或 null 转 {}，体积 ≤ 64 KiB，必须是 JSON 对象"]
  F -->|失败| E1
  F --> G["pathParams: 占位符必须全给、不得多给、字符集受限、拒绝点段与通配符"]
  G -->|失败| E1
  G --> H{"complete 为 true"}
  H -->|否| E1
  H -->|是| I["产出规范入参 capability/method/path/params"]
  I --> J["StatefulInterrupt 挂起待审批"]
```

这张图把「模型能提交什么」压缩到四个字段（能力 ID、请求体、路径参数、完整标志），其余全部由后端解析：方法与路径来自能力快照，路径参数被逐段替换，产物才是前端真正执行的请求。每一步的判定依据：

| 校验 | 规则 | 目的 |
| --- | --- | --- |
| 能力存在 | `capability.Lookup(snapshot, id)` | 模型不得调用未登记端点 |
| 可调用 | `Capability.Invokable` | 只读与写入都按此单点判定；`Invokable=false` 的能力可被检索知晓但不可调用 |
| 请求体 | 空 / `null` → `{}`；`len(raw) > 64 KiB` 拒绝；必须是 JSON 对象 | 防止超大载荷占满挂起现场 |
| 路径参数 | 占位符必须全部提供、不得提供未声明键；取值匹配 `^[A-Za-z0-9._~-]+$`；`.` 与 `..` 显式拒绝；模板含 `*` 或 `\` 直接拒绝 | 防止参数改变请求路径或注入查询串 |
| 完整性 | 顶层 `complete` 必须为 true | 用 JSON 解析结果 + 模型自声明共同识别「被截断的半截参数」 |
| 规范入参 | 方法来自能力声明，路径按整段替换占位符 | 前端只执行规范入参，不信任模型给的任意 URL |

点段校验必须留在「构造待执行路径」这一跳，原因是浏览器会在发请求前把 `/a/b/../c` 折叠成 `/a/c`，服务端的路径守卫永远看不到原始点段；两跳各守一端，缺一不可。

`complete` 标志的设计取舍值得单独说明：JSON 对象键序无语义，`complete` 可出现在任意位置，后端不依赖字段位置；流式生成被中途截断时参数通常不是合法 JSON，`json.Unmarshal` 会直接失败；只有「合法 JSON 内主动省略后置字段」才需要该标志兜住。缺失或为 false 时返回可回灌的英文错误，要求模型重新发起同一能力的完整调用，平台不会挂起或执行半截参数。

---

## 8. 工具结果截断与错误回灌

`toolExecMiddleware.WrapInvokableToolCall` 只做两件事：

1. 中断错误（`compose.IsInterruptRerunError`）原样透传，交给 ADK 处理挂起；
2. 其他错误与成功结果都变成文本——错误包成 `tool execution failed: <err>`，结果按 `budget.TrimJSON(result, trimBytes)` 做结构化裁剪（数组按元素丢弃、对象保留键骨架，恒输出合法 JSON 并带 `truncated` 标记）。

设计意图：让模型看到失败原因并自行纠错，而不是让一次工具报错中断整条 SSE 流。裁剪后结果始终可解析，模型仍能读到 `truncated` / `originalBytes` / `head` 占位说明；需要完整数据时应缩小查询范围而不是依赖超大返回。

阶段事件（哪一轮调用了什么工具）不由本中间件产生，而由 `turns` 的事件投影按事件流产出，避免展示逻辑渗透到工具层。

---

## 9. 内置技能：注册行 + 代码正文

内置技能与内置工具的组织方式同构：

| 组成 | 内容 | 来源 |
| --- | --- | --- |
| 注册行 | `source='builtin'`、`tenant_name='system'`、名称、明文 `description`、`enabled` | `002_fixtures.sql` |
| 正文 | Markdown 指引文本，不落库（行的 `content` 为 NULL） | `skill.BuiltinSkills` 代码注册表 |

当前登记两个技能：

| 名称 | 覆盖范围 | 不承担 |
| --- | --- | --- |
| `periodic_report_cocreate` | 日报 / 周报 / 月报类报告技能共创：周期与时间窗口、取数契约、指标口径、满分 100 的评分标准、创建指引 | 通用技能共创 |
| `risk_tag_rego_rule` | 风险标签 Rego 规则共创：场景澄清、模型字段与数据能力核对、Rego 契约、validate 与 dry-run 验证、评分标准、审批后创建 | 标签事件规则、通用 Rego 咨询 |

守卫分两层：`validateBuiltinSkills` 在 `init()` 期 fail-fast（名称非空、匹配 `[a-z][a-z0-9_]*`、唯一、正文非空）；`builtin_fixture_test.go` 双向校验「代码注册表名 ↔ 系统租户 fixture 行名」，防止只加一侧。

管理语义与内置工具对齐：内置技能可启停（`/:id/status`），编辑（`/:id/update`）与批量删除（`/delete`）对内置行一律拒绝（删除为整批拒绝），前端按 `source='builtin'` 直接表达只读，不下发独立 readonly 字段。

---

## 10. 自定义技能与选择时序

### 10.1 存储与校验

自定义技能落在 `agent_skills`（`source='custom'`），按租户隔离，`content` 加密存储、`description` 明文，名称在同租户内唯一（`ErrSkillNameExists`），删除为软删除。`SetEnabled` 对内置行按 ID 全局启停、对自定义行要求租户归属，否则 `ErrSkillNotFound`。

字段契约由视图层统一校验：

| 字段 | 要求 |
| --- | --- |
| `name` / `description` / `content` | 必填、长度上限、去空白后非空 |
| `periodicCapable` | 周期技能必须且只能有一个 `name=nowTime`、`type=date` 的输入字段 |
| `inputFields` | 类型限定 `date / number / string / enum / boolean` |
| `fixedFields` | 周期技能必须包含 `timeOffset` 与 `timeWindow`，且 `timeWindow > 0` |

平台不对技能质量做模型评审：三个用户声明字段整体覆盖，创建必须一次成功（不开放 `ai.skill.update` 给 AI 侧）。

### 10.2 选择时序

```mermaid
sequenceDiagram
  participant U as 用户
  participant S as /ai/skill/options
  participant C as /agent/:id/chat
  participant R as resolveChatSkill
  participant P as 系统提示

  U->>S: 打开技能选择器
  S-->>U: 内置（id 升序）在前，自定义（创建时间倒序）在后，不含正文
  U->>C: skillID
  C->>R: GetByID(skillID)
  R->>R: enabled 校验 → 按 source 分流
  R-->>C: 内置取代码正文 / 自定义取解密正文（须同租户）
  C->>P: 写入 ChatItem 的 SkillName / SkillDescription / SkillContent
  P-->>U: 系统提示出现「## 当前技能」段
```

任一条不满足（不存在、未启用、自定义跨租户、内置缺代码正文）都以 400 `aiSkillUnavailable` 拒绝，绝不静默降级为「未选技能」——静默降级会让用户以为技能生效却完全没注入。

### 10.2.1 正文长度双阈值与预算

- **创建 / 更新校验**：按参数 `skill.maxContentRunes`（rune 数）与 `agent.skillReserveTokens`（估算 token）双阈值校验正文（`skill.ValidateContent`），超限以 400 `aiSkillContentTooLong` 拒绝，不截断入库。
- **组装处收敛**：送入模型前按同一阈值截断（`skill.TruncateContent`），截断处追加「正文已截断」标记，并记告警与 `agent.prompt.skill_truncated_total` 指标。
- **预算计入**：窗口规划与运行期降级都把技能段估算占用计入固定开销（`agent.Executor.BudgetLimitsFor`），并以 `agent.skillReserveTokens` 封顶，因此超长技能不会挤占历史预算。

### 10.3 按轮次锚定

技能归属「一轮用户提问」而不是会话：

- `turns` 在追加用户消息时把本轮 `SkillID` / `SkillName` 快照写入该行的 `agent_messages.skill_id/skill_name`（只有用户消息有值）；
- `turn.started` 的 `userMessage`、`/render` 的 `snapshot.message` 与消息列表出参一并回传，即时气泡与刷新后的历史气泡同源；
- `skill_id` 可空且外键 `ON DELETE SET NULL`，未选技能以 NULL 表达（模型层用 `*uint`）；
- `skill_name` 是写入时快照，技能后续重命名 / 停用 / 删除不影响历史展示；
- 提示词注入位置固定：基础提示词之后、能力发现指引与来源标注约定之前，模板条件段 <code v-pre>{{if .SkillName}}</code>。

---

## 11. 能力地图与运行期白名单

```mermaid
flowchart LR
  V["views.WithCapability 声明"] --> CAT["接口目录（注册期）"]
  CAT --> CI["views.CapabilityItems 快照"]
  CI --> KD["capability.KnowledgeDocs"]
  KD --> SY["zki sync capabilities → capability 分区"]
  CI --> RT["Runtime.SetCapabilities"]
  RT --> AI["api_invoke 白名单校验"]
  SY --> KS["knowledge_search format=capability"]
```

同一条能力声明同时承担两个角色：进入 RAG 让模型「知道平台能做什么」，进入运行时快照让 `api_invoke` 判断「这条能不能调」。因此不存在第二份能力清单，也不会出现「文档说能调、运行期拒绝」的漂移。

| 字段 | 作用 | 约束 |
| --- | --- | --- |
| `ID` | 能力稳定标识 | 全局唯一，由 `catalog_capability_test.go` 校验 |
| `Intent` | 一句话用户意图 | 面向模型与读者 |
| `Method` / `Path` | 接口声明 | 直接取自接口注册，不手写 |
| `Access` | `read` / `write` | 取值合法性校验 |
| `Invokable` | 是否允许 `api_invoke` | 只读优先；写入能力须在审批链路就绪后才可置真 |
| `Entities` | 关联数据表 | 供读者判断影响范围 |

能力地图由 `MapMarkdown` 渲染为整体地图，`KnowledgeDocs` 额外为每条能力生成一篇明细；整体地图**不作为 system message 常驻**，系统提示只固定附加一句能力发现指引，要求模型在需要时调用 `knowledge_search` 并传 `format=capability` / `format=native_api`。

---

## 12. MCP：注册、探活、对账与合并

### 12.1 注册模型

| 字段 | 说明 |
| --- | --- |
| `transport` | 仅 `streamable_http` / `sse`（取值空间在 `models.Transport` 单点声明） |
| `url` | 端点地址；建连前做元数据 / 链路本地地址拦截（MCP 服务器通常就在集群内，不按 Webhook 的全私网拒绝策略） |
| `headers` | 密文列，解出后仅在内存传递，错误信息与日志都不带明文 |
| `timeoutSeconds` | 单次请求与流的最大时长 |
| `enabled` | 服务器级开关 |

客户端身份取自源码级常量（`base.GlobalPrefix` 与 `version.Short()`），避免本地字面量随改名或发版漂移。

### 12.2 探活

`POST /api/v1/admin/llm/mcp/test` 与 `/mcp/:id/sync` 都走 `llmaccess.ProbeMCPServer`：拨号（`initialize` 握手）→ `tools/list` → 立即关闭会话。区别是 `/test` 不落库、只回工具数量与名称清单；`/sync` 把结果对账进 `llm_tools`。

### 12.3 对账

`reconcileMCPTools` 在单个事务内完成，规则如下：

| 情形 | 行为 |
| --- | --- |
| 一致性约束违反（`source='mcp'` 当且仅当 `mcp_server_id` 非空） | 直接返回英文错误并回滚整批 |
| 远端工具名为空 | 错误并回滚 |
| 远端重复项 | 只取第一条 |
| 已存在（按 `remote_name`） | 保留 `enabled` 不变，刷新 `description` 与 `remote_name` |
| 新增，但名称被其他工具占用 | 错误并回滚（不允许覆盖内置工具名） |
| 新增 | 建行，`source='mcp'`、`remote_name=name`、`enabled=false`（须管理员显式启用） |
| 远端已不存在 | 删除该行 |

新行默认停用是刻意的：远端新增工具等同于扩大能力面，不应在无人察觉时进入模型可用清单。

### 12.4 装配与降级

```mermaid
flowchart TD
  L["loadEnabledTools: enabled=true 按 id 升序"] --> G["groupMCPRows: 按服务器分组"]
  G -->|服务器未启用| SK["整体跳过，不告警"]
  G -->|行非法（无服务器 / remote_name 为空）| W1["告警并跳过该行"]
  G --> D["loadMCPGroup: 经清单缓存取用，TTL 内复用会话"]
  D -->|连接或取工具失败| W2["告警并标记该组失败，整组跳过"]
  D --> OK["group.tools: remote_name → 工具"]
  OK --> A1["appendMCPTool 按行序取用"]
  L --> A2["appendBuiltinTool 按名 Build"]
  L --> A3["appendClientTool 只加 schema"]
```

降级是**按服务器**而不是按工具：一台服务器握手失败时，其全部工具一并缺席，不会出现「部分工具可用」的错觉。只有「读 `llm_tools` 表失败」这类数据库错误才会向上返回 error；其余一律转成 `ToolSet.Warnings`，由装配层逐条记录日志。

`ToolSet` 借用本次装配涉及的会话句柄，`Close()` 幂等；会话本身归 `llmaccess` 的清单缓存（`mcpCatalogCache`）所有：参数 `agent.mcpCatalogTTLSeconds`（默认 60 秒）内重建运行时直接复用已握手的会话与已取回的工具，不再全量拨号；配置指纹（传输 / URL / 凭据 / 超时）变化、远端新增被启用工具或有效期届满才重新拨号。新旧装配短暂并存时按引用计数归还，引用归零且条目陈旧才关闭会话；运行时关停时统一关闭。缓存同时记录每台服务器的健康快照（`{server, lastOK, handshakeMS, failures}`），经 `AgentStatusOut.tools` 在状态页展示停摆服务器。`mcp.LoadTools` 对空名单直接返回空切片（eino 的默认语义把空清单视为「取全部」，与本处「按名精确取用」相反，故在适配层显式收敛）。

---

## 13. 工具启停与租户黑名单

| 端点 | 作用 | 约束 |
| --- | --- | --- |
| `POST /api/v1/admin/llm/tool/list` | 工具列表（名称 / 来源 / 启用 / 时间过滤，含 `blacklistedTenants`） | 只读 |
| `POST /api/v1/admin/llm/tool/set-enabled` | 批量按 id 写目标启用状态 | 无来源限制 |
| `POST /api/v1/admin/llm/tool/delete` | 批量删除 | 批内含内置工具则整批拒绝 |
| `POST /api/v1/admin/llm/tool/:id/blacklist/set` | 以提交的租户名清单整体替换该工具的黑名单 | 空清单即清空；租户须已登记 |
| `POST /api/v1/admin/llm/mcp/:id/update` | 服务器级启停 | 未启用的服务器其工具整体跳过 |

停用的效果是「不再出现在模型可用工具清单」（`LoadTools` 只读 `enabled=true`），装配层无需感知停用逻辑。配置写入后经配置变更总线广播，运行时重建即生效。

### 13.1 租户黑名单

`llm_tools.enabled` 是全局开关；分租户的可见性由关联表 `llm_tool_tenant_blacklists`（`tool_id → llm_tools`、`tenant_name → tenants`，组合唯一）叠加表达，不复制工具行。链路上分三段：

1. **装配**：`LoadTools` 在读出启用行后批量读取关联表，聚合成 `ToolSet.TenantBlacklist`（工具名 → 被拉黑租户集合），随 `Snapshot` 发布；关联表读库失败与 `llm_tools` 读库失败同级，装配失败而不是静默忽略拒绝层。
2. **过滤**：`agent` 的租户门禁中间件在每次模型调用前按本次运行租户重写 `state.ToolInfos`，被拉黑工具不再下发给模型。租户来源：新运行取 `agent.RunContext.Request.TenantName`，审批续跑（不重建运行上下文）取 `turns` 经 `tools.WithRunTenant` 注入的 ctx 载体；两者皆空（嵌入式 / 测试装配）时不过滤。
3. **兜底**：同一中间件在 `WrapInvokableToolCall` 处再次校验，被拉黑时以工具失败文本回灌，覆盖旧检查点里仍残留的工具调用。

被拉黑只影响该租户的模型可见性与执行，不影响其他租户；清空清单即恢复。工具删除、MCP 服务器删除与 MCP 同步移除工具时同步清理关联行，外键另以 `ON DELETE CASCADE` 兜底。

---

## 14. 失败模式与降级

| 失败点 | 行为 | 是否影响主流程 |
| --- | --- | --- |
| `ToolSpecs` 与实现漂移 | `tools.Build` 返回英文错误，装配层告警并跳过该工具 | 否 |
| 内置工具 schema 推导失败 | `mustInferTool` panic（编程缺陷，启动阶段暴露） | 是（启动失败） |
| 内置工具 `Info()` 报错 | 告警并跳过该工具 | 否 |
| 工具名重复登记 / 空名 | `Register` panic | 是（启动失败） |
| `llm_tools` 读取失败 | `LoadTools` 返回 error，运行时装配失败 | 是 |
| `llm_tool_tenant_blacklists` 读取失败 | `LoadTools` 返回 error，运行时装配失败（拒绝层不可缺失） | 是 |
| MCP 服务器不可达 / 握手失败 | 告警，该服务器全部工具跳过 | 否 |
| MCP 远端已不提供某工具 | 同步时删除行；装配期按缺失跳过并告警 | 否 |
| MCP 新增工具重名 | 同步事务回滚并报错 | 是（该次同步失败） |
| client 工具 schema 缺失 | 告警并跳过该行（编程缺陷） | 否 |
| `ask_user` 入参非法 | 返回 `invalid ask_user arguments: ...` 文本，模型可重试 | 否 |
| `api_invoke` 校验失败 | 返回可回灌错误文本，不挂起 | 否 |
| `api_invoke` 能力不可调用 | `capability %s is not an invokable capability` | 否 |
| 审批分级失败 | 全部回落 `must` 并告警 | 否（更严格） |
| 用户拒绝执行 | 回灌 `the user declined ...` | 否 |
| 工具结果超 `context.toolResultTrimBytes` | 结构化裁剪并带 `truncated` 标记 | 否（输出仍为合法 JSON） |
| 无人值守运行遇到 `ask_user` | 返回固定降级提示 | 否 |
| 无人值守运行 `api_invoke` 无回调 | 返回不可用提示 | 否 |
| JS 引擎未装配 | `mermaid_check` 取引擎失败 | 是（该工具调用失败） |
| 技能不存在 / 未启用 / 跨租户 | 400 `aiSkillUnavailable` | 是（该次提问被拒） |
| 内置技能缺代码正文 | 选择器跳过、聊天请求 400 | 是 |

---

## 15. 关键不变量

1. **内置工具三处同步**：`ToolSpecs` / 实现注册表 / `llm_tools` 出厂行由守卫测试双向锁定，禁止只改一处。
2. **工具名全局唯一且为 `snake_case`**：内置技能名遵守 `[a-z][a-z0-9_]*`，工具名与技能名都复用为 i18n 文案键或稳定键。
3. **client 工具不由后端执行**：`ask_user` / `api_invoke` 首次调用只挂起；不存在「后端代用户调用原生接口」的路径。
4. **审批判定单点**：`needsHumanReview` 是唯一实现；前端只消费下发的 `approvalRequired`。
5. **`must` 是绝对下界**：任何阀门、任何来源都不能让 `must` 自动执行。
6. **`ask_user` 恒豁免审批**：`auditLevel=none`、`approvalRequired=false`，但 callID 仍进 `pending_calls`，该轮全部调用在作答后一次性提交。
7. **`api_invoke` 的租户与身份不可由模型指定**：模型只能给能力 ID 与参数；方法与路径由后端按能力快照解析。
8. **能力声明单点**：新增能力只改视图域的 `RegisterApi` / `RegisterListApi`，禁止在提示词或前端另维护清单。
9. **MCP 一致性约束**：`source='mcp'` 当且仅当 `mcp_server_id` 非空；违反即整批回滚。
10. **远端凭据不落日志**：请求头错误信息不带明文，`decodeHeaders` 只返回固定英文错误。
11. **技能按轮次锚定**：不存在「整会话唯一技能」字段；`skill_id` 以 NULL 表达未选，不以 0 充数。
12. **工具结果截断不得静默丢失语义**：截断必追加 `...`，模型可据此察觉内容不完整。

---

## 16. 源码索引

| 主题 | 文件 |
| --- | --- |
| 工具元信息注册表 | `internal/domain/ai/config/tool_specs.go` |
| 工具实现注册表与 schema 推导 | `internal/domain/ai/tools/registry.go` |
| `knowledge_search` | `internal/domain/ai/tools/knowledge.go` |
| `memory_write` | `internal/domain/ai/tools/memory.go` |
| 通用计算薄适配器 | `internal/domain/ai/tools/math.go`、`datetime.go`、`text.go`、`encoding.go`、`data.go`、`equation.go` |
| `mermaid_check` | `internal/domain/ai/tools/mermaid.go`、`internal/pkg/mermaid` |
| 纯算法实现 | `internal/pkg/utils` |
| client 工具执行器 | `internal/domain/ai/agent/client_tools.go` |
| `api_invoke` 参数校验 | `internal/domain/ai/agent/api_invoke.go` |
| client schema 注册表 | `internal/domain/ai/contract/client_tools.go` |
| 审核中间件与 run-local 状态 | `internal/domain/ai/agent/middleware_audit.go` |
| 审核分级评估器 | `internal/domain/ai/agent/audit.go` |
| 审批判定矩阵 | `internal/domain/ai/agent/audit.go` |
| 工具结果截断 | `internal/domain/ai/agent/middleware_tool.go` |
| 三处同步守卫测试 | `internal/domain/ai/config/tools_fixture_test.go` |
| 工具装配（含 MCP） | `internal/domain/ai/llmaccess/store.go`（`LoadTools` 装配）、`internal/domain/ai/llmaccess/tools.go`（`ToolSet` 与 MCP 连接） |
| MCP 适配层 | `internal/domain/ai/tools/mcp/mcp.go` |
| MCP 探活 | `internal/domain/ai/llmaccess/mcp_probe.go` |
| MCP 管理与对账 | `internal/adapter/http/views/llm/mcp.go` |
| 工具管理端点 | `internal/adapter/http/views/llm/register.go` |
| 内置技能注册表 | `internal/domain/ai/skill/builtin.go` |
| 内置技能正文 | `internal/domain/ai/skill/builtin_periodic_report_cocreate.go`、`builtin_risk_tag_rego_rule.go` |
| 技能存储 | `internal/domain/ai/skill/store.go` |
| 技能选择与校验 | `internal/adapter/http/views/ai/agent_stream.go`、`internal/adapter/http/views/ai/skill.go` |
| 技能模型 | `internal/models/ai/skill.go` |
| 能力模型与渲染 | `internal/domain/ai/capability/capability.go` |
| 能力声明点 | `internal/adapter/http/views/catalog.go` |
| 工具出厂行与技能出厂行 | `internal/migrations/core/002_fixtures.sql` |
