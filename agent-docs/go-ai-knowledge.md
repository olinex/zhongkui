# 知识检索与 AI 目录规范（RAG / 技能 / 接口目录 / system 租户）

文内「见「X」」指本册同名小节或根 `AGENTS.md`；跨册引用会写明文件名。

## 摘要（先读这一节；足够即止）

- RAG 检索由内置工具 `knowledge_search` 按需发起，入参仅 `query`；租户与文档范围由回合上下文注入，模型不可改。
- 引用由 Collector 统一分配编号并经 SSE 与落库同源下发；`tenantName` 全链路不得丢弃；按轮次重新编号。
- 整篇展开（small-to-big）受 `retrieval.expandDocLimit` 预算约束；`Complete=true` 时消费方不得再截断。
- 内置工具三处同步（`ToolSpecs` / 实现 / fixture）由守卫测试锁定；通用工具纯算法下沉 `internal/pkg/utils`。
- 内置技能 = `agent_skills` 的 builtin 注册行 + 代码正文；选择统一 `skillID`；技能按轮次锚定而非会话。
- 叙述页由代码注释派生，仅 `zki sync docs` 全量同步到 system 租户 `generated` 分区；参考页与 index/nav 不入 RAG。
- 原生接口目录由 `RegisterApi` / `RegisterListApi` 单点声明；`zki sync apis` 写 `native_api` 分区；示例生成必须确定性。
- 能力地图随接口声明（`WithCapability`），`zki sync capabilities` 写 `capability` 分区；`api_invoke` 以能力快照为白名单。
- system 是代码声明的公开共享数据唯一落点：单份、禁止复制、前端隐藏、只读开放、禁止删除。
- 向量对齐：`sync embedding-dimensions` 只改 schema（破坏性清表），`sync embeddings` 只改内容；检索 `format` 仅四类生成分区。
- 入库清洗只作用于分块（`knowledge_documents.content` 与 `hash` 仍按 docconv 原文），切片按 `chunking.mode` 三选一、预算为 token（256–512），语义失败必须回落 recursive 而非中断索引；回归以结构保真率 / 噪声清除率 1.0 为硬门槛。见「RAG 入库清洗与切片（docclean + 三种模式 + 回归门禁）」。
- 细则见下文各节。

## 细则

### RAG 入库清洗与切片（docclean + 三种模式 + 回归门禁）

- **清洗是独立阶段、只作用于分块**：`internal/pkg/docclean` 是平台层纯算法包（无状态、不依赖 DB / 网络 / 业务模型），由 `Knowledge.chunkDocument`（`internal/domain/ai/knowledge/index.go`）在切片之前调用。清洗结果只用于切片与向量化——`knowledge_documents.content` 仍保存 docconv 解析原文、`hash` 仍按原文计算，**禁止把清洗结果回写正文或参与内容摘要**，否则正文未变也会被判为索引过期、详情页也无法回溯原文。清洗报告（删除行数、折叠空白数、合并软换行数、控制 / 零宽字符数、前后 rune 数）必须记入索引日志。
- **按来源画像清洗，结构块零改写**：`docclean.ProfileFor` 按 `doc.Format` 选画像。markdown / docx 解释 markdown 结构（YAML front matter、围栏代码块、GFM 表格、HTML 注释、缩进代码与行内代码内**零改写**）；pdf 额外删除跨页重复短行（出现在 ≥3 个不同页、≤64 rune、且不以结构标记起始）与纯页码行，并合并页内软换行（CJK 相接不加空格、其余补一个空格，只替换换行不删字）；txt 只做通用整理（换行归一、C0/C1 控制字符与零宽字符删除、NBSP / 窄空格 / 全角空格归一、行尾裁剪、连续空行折叠），**不解释 `#` / `|` / `>` 等 markdown 标记**。`generated` / `native_api` / `schema` / `capability` 由代码渲染为 markdown 形态，**按 markdown 画像清洗**（结构块零改写、结构外只整理空白与不可见字符）；只有未知格式才走 `docclean.PassThrough()`（原文返回、改写计数全 0）。清洗必须幂等（对输出再清洗逐字节相同、改写计数为 0）。
- **长度口径只有 token**：`llm.EstimateTokens`（`internal/pkg/llm/tokenizer.go`）是切片预算、质量指标与回归基线的唯一口径——CJK 1 token/字符、ASCII 1/4 字符、其余 1/2 字符，同类连续分段各自向上取整（保守偏高）；兜底切分走 `llm.CutByTokenBudget`，切点落在 rune 边界。禁止再用 `len(text)`（字节）或 rune 数当预算，检索友好区间为 256–512 token。
- **模式每次索引读取、不得构造期固化**：`chunking.mode`（`structural` / `recursive` / `semantic`）与 `chunking.sizeTokens`(512) / `overlapTokens`(64) / `minSizeTokens`(256) / `semanticWindowTokens`(2048) / `semanticSystemPrompt` 在 `chunkDocument` 内逐次读取，参数热更新后无需重启或重建组件。参数三处同步（`internal/domain/ai/config` 的 `Settings` 结构体声明、`002_fixtures.sql`、后端中英文案）；关系为 `overlapTokens < sizeTokens`、`minSizeTokens <= sizeTokens`、`semanticWindowTokens > sizeTokens`，由结构体 `binding` 标签在 `config.DecodeSettings` 内校验。
- **structural**（`llm.MarkdownChunker`）：标题为硬边界且不进正文（只存在于 `headingPath`），围栏代码块与表格为原子单元（超长也整体成块），普通段落按句界拆分、列表与引用按行边界拆分，拆分后填满上限；同路径过短块后向累积、尾部余量均衡、整节过短并入上一块、首个标题前的过短前言并入后一块。结构解释由来源画像开关（`llm.Source`）：txt 不解释标题 / 表格 / 引用。
- **recursive**（`llm.RecursiveChunker` + `separators.go`）：分隔符层级**按来源单点声明**、不得在切片逻辑内硬编码——markdown / docx 段落空行 → ATX 标题 → 换行 → 句末标点 → 子句标点（逗号、顿号、分号、冒号）→ 空格 → rune；pdf 以 `## Page N` 页边界起头 → 段落空行 → 换行 → …；txt 段落空行 → 换行 → …（无结构层级）。标题行与页边界行**不再是硬边界**，随正文一起累积成块（`headingPath` 取块内首个片段）；代码块与表格仍为原子；分隔符保留在前一片尾部，按序拼接可逐字节还原原文。
- **semantic**（`llm.SemanticChunker`）：按 `semanticWindowTokens` 在段落边界切窗口（不切断原子单元），请求 flash 档位对话模型返回 `{"breakpoints":[int...]}`（rune 偏移），校验严格递增与范围合法后切块，再交预算治理收口。**模型不可用、超时、回复为空或断点非法时必须回落 recursive 并计 `FallbackWindows`，禁止中断索引**；整篇无可用模型时同样整篇回落。语义模式不进确定性 CI 门禁，由固定断点的假模型单测覆盖。
- **overlap 只出现在被切开的接缝**：接缝复用只发生在「某块因达到 `sizeTokens` 被切开」时，取上一块尾部整句且累计不超过 `overlapTokens`；标题边界、原子单元边界与文档末尾不承载 overlap。
- **分块概览随口径**：`BuildChunkOverview`（`overview.go`）读 `chunking.sizeTokens` / `overlapTokens` / `minSizeTokens` 与 `chunking.mode`，出参 `chunkSize` / `chunkOverlap` / `chunkMinSize` 为 token 口径并新增 `chunkMode`；逐块字符数 / 行数仍按字符统计。
- **质量回归门禁**：`internal/tooling/ragquality` 内置黄金语料（`guide.md`、`report.pdf.md`、`manual.docx.md`、`notes.txt`）与标注查询，`RAG_GOLDEN_DIR` 可指向 BEIR 数据集（`corpus.jsonl` / `queries.jsonl` / `qrels/test.tsv`）。确定性 BM25（拉丁按词、CJK bigram）算 Recall@K / MRR@K / NDCG@K / Precision@K（qrels 分级增益；内置形态二值增益；Precision 分母固定为 K；K 由 `Evaluate` 入参给出，非正数取 `DefaultTopK`=5），另算结构保真率、噪声清除率、按 token 的过短率与超长率；**结构保真率与噪声清除率必须为 1.0（硬门槛，未达标不写基线）**，检索指标不得低于基线减容差、长度指标不得高于基线加容差，基线记录的评估深度与本次 K 不一致时直接判定不达标；structural 与 recursive 分别建基线，`RAG_GOLDEN_UPDATE=1` 刷新 `baseline.json`，规则变更与基线变更一并评审。
- **外部数据集基准命令**：`internal/tooling/ragbench` 负责 BEIR 数据集获取与三档裁剪（small 100 文档/50 查询、medium 1000/200、large 全量），CLI 提供 `zki benchmark rag-offline`（离线确定性，跳过依赖注入，无需配置/DB/模型）与 `zki benchmark rag-online`（导入专用租户 `bench-<dataset>` 并走真实 embedding + 混合检索，按 qrels 算文档级 Recall@K / MRR@K / NDCG@K / Precision@K（分级增益），`--no-rerank` 可跳过 LLM 重排）。两个子命令均支持 `--top-k`（默认 5、必须为正整数）：离线侧是评估截断深度 K，在线侧同时作为检索最终条数与指标 @K。数据集本地优先（`--dir`），缺失时从 BEIR 官方地址下载到用户缓存目录，`--no-download` 禁网；`--out` 输出 JSON 报告。在线评测使用当前 `chunking.mode` 但只读不改，`--cleanup` 清理基准租户的文档与分块。

### RAG 检索（内置工具编排）

- **会话内检索由内置工具发起**：不存在图内固定检索节点，会话内的知识检索一律由内置工具 `knowledge_search` 按需发起——调用时机与查询语句由模型自行编排，可依上一轮结果改写查询多次调用。新增任何「模型按需取数」的能力都走同一范式（内置工具 + ADK 工具循环），不得改用固定编排节点。
- **工具入参仅 `query`**：`knowledge_search` 的入参 schema 只暴露 `query`（必填）；租户（`turns.ChatInput` / `agent.Request.TenantName`）与文档限定（`Request.DocIDs`）由本次回合上下文经 `tools.WithKnowledgeRuntime` 注入到 `internal/domain/ai` 侧适配器（`knowledge.Searcher`），模型入参**不得**携带或改变租户/文档范围——这是多租户安全边界，topK / 融合 / 权重等沿用 `retrieval.*` 参数，模型同样不可越权。
- **引用经采集器回传**：工具命中由运行期知识采集器（`internal/domain/ai/knowledge/collector.go` 的 `Collector`，在 `turns` 构造回合上下文时创建、互斥锁保护）累积，回合收敛时由 `OnAgentEvents` 取 `binding.collector.Snapshot()` 写入运行结果（实时 `message.citations` 与 `agent_runs.citations` 同源）；禁止在工具 goroutine 内直接写共享状态。模型未调用工具时引用为空。
- **参数治理**：单条命中内容截断沿用 `agent.retrievedDocSnippetLimit`（语义为 `knowledge_search` 单条命中截断长度）；用户消息只由业务数据段 + 提问段拼成，不内嵌检索知识段。
- **父子索引（small-to-big，父块 = 整篇文档）**：`Retriever.Retrieve` 在重排得最终 TopK 后调用 `expandDocuments`——按 `document_id` 取回命中分块所属文档的整篇检索文本（`loadDocFullTexts`，按 `chunk_index` 升序拼接「标题路径 + 正文」），同文档仅保留首条命中并替换为整篇全文、标记 `RetrievalResult.Complete=true`，同文档其余命中删除。展开发生在重排之后：向量 / 关键词 / 重排都作用于语义聚焦的小分块，仅最终返回内容提升为整篇，无需改 schema 或通用分块器（表格的原子性保留）。
  - **整篇展开预算 `retrieval.expandDocLimit`**（rune 数，默认 26000）：按结果顺序**逐篇累计**展开，单篇超过该值或累计后超出该值的文档**退回分块**而非截断整篇；非正数关闭展开。默认值取「覆盖全部 199 篇生成文档（最大者 `http-transport/list` 约 25042 rune）」，与 `agent.maxToolResultBytes` 量级配套——若调低，须同步核验 `agent.maxToolResultBytes` 仍能容纳「整篇展开 + 其余分块命中」的工具结果 JSON，否则会在 `agent/middleware_tool.go` 处被二次截断成非法 JSON。
  - **`Complete` 表达「不再截断」**：为 true 时消费方一律原样返回、不做片段截断——`internal/domain/ai/tools/knowledge.go` 的 `knowledge_search`（`hit.Complete` 时不走 `contract.TruncateText`）、`internal/domain/ai/knowledge/eval.go` 的 `evalSnippet` 均据此豁免 `SnippetLimit`。`Complete` 经 `schema.Document.MetaData` 与 `ToRetrievalResults` 往返，但**不参与线序列化**（`json:"-"`）。
  - **失败不中断**：取数失败按「增强逻辑失败绝不中断检索」处理——`r.warnf` 告警后返回原分块结果（与使用统计回写同策略）。
- **关键词路索引与查询同源词元化**：`search` 列写入索引原文经 `internal/pkg/textsearch` 的 `IndexText` 得到的词元串，查询串由 `QueryText` 生成后再 `to_tsquery('simple', ?)`；禁止对原始文本直接调用 `plainto_tsquery`。词元化固定做 NFKC 归一化、零宽字符剥离、OpenCC 单字繁简折叠与拉丁/CJK 停用词过滤，查询串再按「CJK 奇偶两组 OR + 组间 AND（至少两个 bigram）、拉丁 AND」构造；改动任一口径都属破坏性变更，须重建 `search` 列。
- **不得预设知识库内容范畴**：知识库由用户自行上传维护，内容随租户而异，任何一侧都不得假定它是「平台知识」或某一领域资料。工具描述（`knowledgeSearchTool.Info`）、参数说明与系统提示（`agent.systemPrompt`）一律用中性措辞——如「检索用户维护的知识库中的文档片段」「当回答需要引用知识库中的既有资料时调用」；描述检索能力时须写明「语义与关键词混合检索」，不得简化为「语义相似度检索」。系统提示 `agent.systemPrompt` 需引导模型按需调用 `knowledge_search`，并按命中条目的 `citation` 编号在正文相应位置标注 `[n]`。
- **三层链路与出厂默认**：内置工具元信息（`internal/domain/ai/config` 的 `ToolSpecs`）、出厂行（`002_fixtures.sql` 的 `llm_tools` 段）、实现注册表（`internal/domain/ai/tools` 的 `Register`）三处必须同步，由 `internal/domain/ai/config/tools_fixture_test.go` 双向守卫；`knowledge_search` 是只读基础能力，出厂 `enabled=true`，管理员仍可在「工具」页停用，停用后不再进入模型可用工具清单。
- **通用内置工具按能力类别分文件、纯算法下沉 pkg**：数学 / 时间 / 文本 / 编码 / 数据等通用计算能力，其**纯算法按类别分文件实现于 `internal/pkg/utils`**（`math.go` / `equation.go` / `datetime.go` / `text.go` / `encoding.go` / `data.go`，只含算法与结果结构体，不 import Eino），`internal/domain/ai/tools` 只留**同名的 6 个薄适配器**（仅 `args` / schema / `Info` / `InvokableRun` / `init()` 的 `Register`：解析 JSON 入参、按需补缺省、调 utils 导出函数、包工具名前缀错误、序列化结果），每个文件在 `init()` 登记本类别工具。如此分层的理由是让与业务无关的纯计算能力可被其它模块直接复用，并把依赖方向固定为 `internal/domain/ai → internal/pkg` 以减少导入环——故 `internal/pkg/utils` 不得反向依赖 `internal/domain/ai`，也不得 import Eino（`github.com/cloudwego/eino/...`）。粒度遵循「一能力一工具」（工具名 `snake_case`、全局唯一），不按类别聚合为单个带 `operation` 的多能力工具。这些工具均为无状态、纯计算、无副作用、无租户边界的只读能力，故与 `knowledge_search` 同策略出厂 `enabled=true`（管理员仍可在「工具」页停用），同样受上述内置工具三处同步守卫约束。依赖取舍：表达式求值复用既有依赖 `github.com/casbin/govaluate`，UUID 用 `github.com/google/uuid`，其余用标准库，`datetime_calc` 内嵌 `time/tzdata` 兜底 IANA 时区。
- **JS 运行时是独立组件、脚本按注册注入**：`internal/pkg/jsengine` 提供进程内唯一的 goja 运行时（`Engine`：`Start` 预热、`Do` 互斥访问、`Shutdown` 释放），装配与生命周期由 `internal/app/provider/jsengine.go` 统一管理（provider 构造时 `Start`，服务启动路径经 AI 运行时解析即完成预热，关闭阶段由 samber/do 调用其 `Shutdown`；不进入 AI 的命令行子命令不承担加载开销）。业务包在自己的 `init` 里通过 `Register`（需要浏览器桩或 Go 绑定的场景）或 `RegisterScript`（纯嵌入式源码）登记注入项，引擎启动时按登记顺序执行一次；业务语义（浏览器桩、mermaid bundle 等）不得写进引擎本身。注册项名称唯一，空名与重名在登记期 panic（fail fast）；引擎启动后新增的注册项不会回灌已启动的实例，故注册一律放在 `init`。
- **图表校验走官方解析器（jsengine + 官方 bundle）**：`mermaid_check` 不自行维护语法规则，其校验能力在 `internal/pkg/mermaid`——把官方 `assets/mermaid.min.js` 注册进上述共享 JS 引擎并调用 `mermaid.parse`，单二进制内完成、不依赖 Node/Chromium；`internal/domain/ai/tools/mermaid.go` 经 `tools.Deps.JS` 取引擎、只做适配，`llmaccess.Store` 以 `SetJSEngine` 承接，装配层用 `ai.WithJSEngine` 注入。该 bundle **必须与 `web/package.json` 的 `mermaid` 版本同源**（当前 12.1.0，MIT），升级前端 mermaid 时同步替换，否则校验口径与前端渲染分叉。goja VM 非并发安全，单引擎内串行（单次 parse 约 50ms）；解析前把 ```mermaid 围栏与标签内 HTML 标签做等长空白替换以绕开「解析期需要真实 DOM」的限制，行号/列号不漂移；官方报错行号在 mermaid 12.1.0 下比源码行号大 1，`Check` 已校正。
- **dry-run 不走工具**：检索试运行（`Retriever.DryRun` 与视图层 dry-run 端点）保持「确定性检索 → 生成 → RAGAS 评估」链路不变，仍用于评估 RAG 本身，不经 LLM 工具编排。
- **引用须携带 `tenantName` 以支持溯源**：`RetrievalResult` 新增 `tenantName` 字段（json `tenantName`），自检索 SQL → Eino `MetaData` → SSE `done` → 消息落库（`CitationsJSON`）全线贯通，任一环节不得丢弃；前端据此判断来源租户并把引用标题渲染为指向独立知识文档详情页的超链接。
- **正文引用标注按来源编号对齐**：`knowledgeCollector` 对命中按（租户 + 文档 ID + 分块序号）去重，并分配本次运行内稳定的 1 起编号，经 `KnowledgeHit.Citation` → `knowledge_search` 结果的 `citation` 字段提供给模型；系统提示要求模型在正文中用 `[n]` 标注来源。前端 `AssistantMarkdown` 把 `[n]` 改写为指向第 n 条引用文档详情页的上标链接（跳过代码块与行内代码，编号越界时移除该标注、缺失租户时保持原文），来源列表同号展示，二者据此一一对应。编号必须由采集器分配且在后续检索追加时保持不变，不得由模型自行编号。引用编号按轮次隔离：新提问从 1 重新编号，历史正文与摘要中的旧 `[n]` 在送入模型前剥离（代码段除外），禁止跨轮复用编号。

### 内置技能（Builtin Skills）

- **`agent_skills` 注册行 + 代码正文、跨租户**：内置技能是 `agent_skills` 表中 `source='builtin'`、固定落在 `base.SystemTenant` 的注册行——`name` / 明文 `description` / `enabled` 由 `002_fixtures.sql` 注入，`content` 为 NULL，技能正文由 `internal/domain/ai/skill/builtin.go` 的 `BuiltinSkills` 代码注册表按 `name` 提供；与内置工具「`llm_tools` 注册行 + 代码实现」的组织方式同构。`source` 取值 `custom | builtin`（枚举类 `agentSkillSource`）。当前代码注册表登记了「周期报告技能共创」技能 `periodic_report_cocreate`（正文见 `internal/domain/ai/skill/builtin_periodic_report_cocreate.go`，只覆盖日报/周报/月报类报告技能，涵盖周期与时间窗口、数据取数契约、指标口径、满分 100 的评分标准与最终创建指引；不承担通用技能共创）与「风险标签 Rego 规则共创」技能 `risk_tag_rego_rule`（正文见 `internal/domain/ai/skill/builtin_risk_tag_rego_rule.go`，覆盖风险场景澄清、模型字段与数据能力核对、Rego 契约、validate 与 dry-run 验证、满分 100 的评分标准与审批后创建；不承担标签事件规则或通用 Rego 咨询）；新增内置技能必须同时追加一条 `BuiltinSkill` 与一条 fixture 注册行。`agent_skills.description` 为明文列，`content` 仍为加密列（内置行为 NULL）。
- **统一技能选择 `skillID`**：内置与自定义技能都落在 `agent_skills` 并有行 ID，聊天请求与选择器一律用 `skillID` 表达一次选择，不使用任何 `builtin:<name>` / `custom:<id>` 引用前缀。`AgentChatIn.skillID` 非 0 时技能须存在且启用（自定义技能还须属于当前租户），内置正文按行的 `name` 取自代码注册表。
- **技能按轮次锚定、不绑定会话**：技能归属「一轮用户提问」而非 `agent_sessions`——同一会话的后续轮次可换用其他技能，也可不选技能。`turns` 在追加用户消息时把本轮 `SkillID` 与 `SkillName` 快照写入该行 `agent_messages.skill_id/skill_name`（仅用户消息有值），`turn.started` 的 `userMessage`、`/render` 的 `snapshot.message` 与消息列表出参一并回传，前端用户气泡据同一字段展示本轮技能（即时气泡与刷新后的历史气泡同源）。`skill_id` 可空且带外键 `REFERENCES agent_skills(id) ON DELETE SET NULL`——未选技能以 NULL 表达（模型层用 `*uint`，`ai.SkillIDColumn` / `ai.SkillIDFromColumn` 在 0 与 NULL 间转换），技能常规删除为软删除故历史引用保持；`skill_name` 是写入时的名称快照而非实时关联，技能后续重命名 / 停用 / 删除不影响历史展示；会话内不得再引入任何「整会话唯一技能」字段，也不得以 0 充当「无技能」外键值。
- **技能写入能力与参数完整性**：AI 侧开放 `ai.skill.create`（写入）与 `ai.skill.detail`（只读），不开放 `ai.skill.update`——创建必须一次成功，不允许用更新接口补救半截正文。`periodicCapable`（是否可周期执行）、`inputFields`（输入字段）与 `fixedFields`（固定字段 / 固定参数）均由用户或调用方直接填写，平台不做模型评审：创建与更新接口整体覆盖这三个字段，并对周期技能强制要求「必须且只能有一个 `name=nowTime`、`type=date` 的输入字段」，同时要求固定参数包含 `timeOffset` 与 `timeWindow`。`api_invoke` 参数统一要求顶层 `complete: true`（与 `capability` / `params` / `pathParams` 同级），由模型在全部字段完整输出后置位；`prepareApiInvokeCall` 先 `json.Unmarshal` 原入参（截断参数会直接解析失败），再在能力 / 路径 / params 校验通过后检查该标志，缺失或为 false 时返回可回灌的错误文本，模型须重新发起同一能力的完整调用，平台不会挂起或执行半截参数。JSON 对象键序无语义，不得用正则假设 `complete` 位于参数末尾。不要假设 client 工具参数有固定字符上限：eino 会在内存中拼接完整流式参数后才进入工具；若模型提前结束，同一流中不存在后续 token，只能靠完整性标志识别并重试，不能靠「再组装一次」恢复。
- **管理语义对齐内置工具**：技能列表同时返回当前租户的自定义技能与全局内置技能，内置行以 `source='builtin'` 直接表达只读语义（不下发独立 readonly 字段）；内置技能可启停（`/:id/status`），但编辑（`/:id/update`）与批量删除（`/delete`）对内置行一律拒绝（删除为整批拒绝），前端不提供内置行的编辑/删除入口。前端来源列经 `enumLabelOf(agentSkillSource)` 渲染并以锁形图标标识只读。
- **单点装配与守卫**：内置技能以注册行（名称 / 明文描述 / 启停）为准、正文取自代码注册表，二者合入既有 `turns.ChatInput` 技能文本字段，复用「当前技能」提示词段，不改 `turns` / `agent` 契约；`validateBuiltinSkills` 在 `init` 期 fail-fast，`internal/domain/ai/skill/builtin_test.go` 守卫代码注册表，`builtin_fixture_test.go` 双向守卫「代码注册表名 ↔ 系统租户 fixture 行名」，防止只加一侧。
- **选择器合并语义**：`POST /api/v1/ai/skill/options` 先返回 `source='builtin'` 且已启用的注册行（`id` 升序，即 fixture 注入顺序），再返回当前租户已启用的自定义技能（`created_at` 倒序），不返回正文；停用的内置技能既不可选也不注入。

### 注释生成文档入 RAG（generated 分区）

- **仅由命令行全量扫库更新、禁止人工维护**：叙述页由代码注释派生（`internal/tooling/docs` 的 `Registry()` 自动生成条目，经 `internal/tooling/docs.GeneratedNarrativeDocuments` 渲染），禁止人工维护第二份说明；运行期不隐式写库，仅由 `zki sync docs` 走常规工具箱（DB + embedding）全量扫库同步，只入 RAG 不落盘（与「自省注入的知识库不可被随意修改」的既有约定一致）。
- **固定写内置系统租户**：叙述页与原生接口目录同属代码声明的公开共享数据，`zki sync docs` 与 `zki sync apis` 一致，固定同步至 `base.SystemTenant`（无 `--tenant` 参数），经 `base.TenantScope` 对所有租户的检索可见。
- **分区隔离**：叙述页落在 `format='generated'`（`docconv.FormatGenerated`）的专用知识域，与人工业务文档分区隔离；同步（`SyncGeneratedDocs`，接收调用方传入的文档集与目标 format）只读写该分区，不得影响人工文档。
- **幂等同步**：按新增 / 更新 / 删除差异计划幂等执行——正文未变的条目零写入（不重复向量化），条目下线即清理，连续两次执行且源码未变时第二次不产生任何写入。
- **检索范围**：`knowledge_search` 不限定 format，可命中叙述页与人工文档。
- **投影边界（参考页不入 RAG）**：进 RAG 的是**单篇**叙述页；`docs/generated/reference/**`（逐包参考档与参考索引）与 `docs/index.md`、`docs/nav.json` 是随 `zki create docs` 生成、带 `DO NOT EDIT` 的人读产物，**不入 RAG**，避免同一份说明以整页粒度重复索引。

### 原生接口知识目录（注册期声明 + RAG 同步）

- **注册期单一声明点**：全部原生接口的 OPTIONS 元信息必须经 [catalog.go](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/adapter/http/views/catalog.go) 的 `RegisterApi` / `RegisterListApi[M,N]` 声明；禁止在 helper 之外直接调用 `StructMetaGinHandler` / `ListMetaGinHandler`（守卫测试扫描 `internal/adapter/http/views/**` 非测试源码拦截裸用）。
- **fail-fast**：helper 的 `description`（单行中文用途，取自该接口处理器注释）去空白后为空即 panic；声明缺失用途的接口不允许进入 RAG。
- **声明内容**：helper 在向 gin 注册 OPTIONS 元信息路由的同时，把「完整路径（`group.BasePath()` + 相对路径）、各方法入参 / 出参元信息、单行用途、RAG 开关」记入进程内注册表，键为 `(HTTP 方法, 完整路径)`，重复登记以最后一次为准，导出按（路径, 方法）确定性排序。
- **RAG 开关**：`WithRagEnabled(bool)` 逐接口控制，缺省纳入；声明为不纳入的接口从同步文档集排除，下次同步时其 `native_api` 分区条目被幂等删除。
- **离线装配**：[catalog.go](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/adapter/http/catalog.go) 的 `CollectApiCatalog()` / `CollectApiKnowledgeDocs()` 以 `/api/v1` 组 + 空操作访问控制链（`views.AccessControl`）完成最小注册，在无 DB / Redis / Etcd 环境下取得与生产一致的目录；在线装配（`RouteRegister`）与离线装配必须共用同一份域注册清单 `registerViewRoutes(v1, deps, access)`，新增 / 移除视图域只改该函数，避免两份清单漂移。
- **RAG 分区**：接口知识落在专用分区 `docconv.FormatNativeApi`（值 `native_api`，已登记进 `documentFormat` 枚举并具备中英 label，见 [docconv.go](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/pkg/docconv/docconv.go)），与叙述页分区 `generated` 及人工文档严格隔离；同步只读写本分区。
- **子命令**：`zki sync apis`（[sync.go](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/cmd/sync.go)）把注册期声明的接口目录渲染为 Markdown 知识文档后，复用 `Knowledge.SyncGeneratedDocs` 幂等同步到 `base.SystemTenant` 的 `native_api` 分区（无 `--tenant`，理由见「注释生成文档入 RAG · 固定写内置系统租户」）；AI 运行时未启用时以本地化错误终止，不触碰数据；正文未变零写入，接口下线或退出 RAG 即清理。
- **文档渲染形态（检索可读性约束）**：`renderApiKnowledgeDoc` 段落顺序固定为「用途 / 请求 / 请求示例 / 请求头入参 / 入参 / 响应头出参 / 出参 / 响应示例」，四类结构体节各自自包含（同一节内某类型只定义一次，跨节各自重复，便于分块检索时无需依赖整篇展开即可读到本节的类型定义）。每节渲染为「顶层字段表 + 具名嵌套类型子节」：子节标题为 `### <字段路径>（<类型全名>）`，字段路径对切片/数组追加 `[]`、map 追加 `{}`（如 `options[]`），递归展开深度上限 `nestedSectionMaxDepth`；`time.Time` 等标量结构体不展开，类型名集合防环。枚举列内联该枚举类全部取值（`<类名>：<值1>、<值2>`，未注册时退化为仅类名）；`Enum` / `EnumType` 与 `default` 均取自既有标签，不新增标签。
- **示例生成必须确定性**：[catalog_example.go](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/adapter/http/views/catalog_example.go) 的 `BuildJSONExample` 逐字节幂等——示例正文参与文档内容摘要（HMAC-SHA256）比对，用 map 组装对象（遍历顺序随机）会导致每次同步都判定「内容已变更」而全量重嵌入。一律按结构体字段声明顺序手工拼装；取值只用类型化占位，不臆造业务样例——枚举字段取枚举类首个 value、有 `default` 标签取该默认值（注意 `utils.ParseScalar` 整数返回 `int`、浮点返回 `float64`，两者都要处理）、字符串 `"string"`、数值 `0`、布尔 `false`、`time.Time` 固定字面量、对象递归展开、数组取单元素示例；深度上限 `jsonExampleMaxDepth` + 类型名集合防环。
- **预算分页（分块可读性约束）**：字段表与示例代码块按预算切分，使单个分块即可读到完整内容、无需依赖整篇展开——`writeFieldTable` 逐行累积，超 `fieldTableMaxRunes`（480 rune，含表头预算）即另起一张表（重复表头，保证每张表自包含）；`writeExampleSection` 经 `splitJSONExampleBlocks` 在顶层字段边界分组，每组收口为独立合法 JSON 对象且 ≤ `exampleBlockMaxRunes`（480 rune）。两处常量与切分逻辑须保持确定性（同一输入逐字节幂等）。已知不足：单个顶层 key 包裹巨型嵌套数组（如 `{"items":[...]}`）时无法在示例层继续拆分，此类示例依赖整篇展开交付。
- **接口详情走 RAG**：接口目录经 `zki sync apis` 进入 `native_api` 分区后，模型查询接口用途与字段统一走 `knowledge_search` 的 `format=native_api`；不维护第二份接口快照或专用描述工具。

### AI 能力地图（capability）

- **唯一声明点**：能力在视图层随接口声明，经 `views.WithCapability(...)` 写入接口目录；`views.CapabilityItems()` 从同一份目录派生能力快照。新增能力只改对应视图域的 `RegisterApi` / `RegisterListApi` 调用，禁止在提示词、前端或其他包另维护第二份清单。
- **引用天然同源**：能力的 method/path 直接取自接口声明，不手写；`internal/adapter/http/catalog_capability_test.go` 强制校验 ID 唯一、字段齐备、访问性质合法，以及与接口目录一致。
- **只读优先、写入须审批**：能力地图以 `AccessRead` 为主；敏感、诊断或仅用于编辑器辅助的只读接口标为 `Invokable=false`（可被检索知晓但 `api_invoke` 拒绝）。写入能力只有在「客户端工具挂起 + 用户审批卡片」链路就绪后，才可标为 `AccessWrite` 且 `Invokable=true`；当前 `ai.skill.create`（技能创建）与 `tag.rule.create`（标签规则创建）按此登记，`tag.rule.validate` / `tag.rule.dry-run` / `tag.rule.model.metadata` / `tag.rule.functions` / `tag.rule.sqlite.meta` 因「风险标签 Rego 规则共创」需要闭环验证而开放为可调用只读能力，新增写能力或开放编辑器辅助接口须逐个评审。
- **按需检索**：能力地图与每条能力明细经 `zki sync capabilities` 写入 `capability` 分区；模型判断平台能力时调用 `knowledge_search` 并传 `format=capability`。整张地图不作为 system message 常驻，系统提示只附加一句固定的能力发现指引（`agentCapabilityHint`）。
- **运行期白名单**：`manager.RouteRegister` 在 `registerViewRoutes` 之后经 `Runtime.SetCapabilities` 注入能力快照，仅供 `api_invoke` 做可调用白名单校验（`Invokable` 单点决定，只读与写入能力均按此判定），不进入模型上下文。
- **人机同源**：`zki create docs` 经 `manager.CollectCapabilities()` 生成 `docs/generated/reference/capability-map.md`，内容与 `capability` 分区的整体地图同源，禁止另写一份能力说明。
- **能力知识分区**：`capability.KnowledgeDocs(manager.CollectCapabilities())` 生成「一篇整体地图 + 每条能力一篇明细」，`zki sync capabilities` 只写 `docconv.FormatCapability`（值 `capability`）分区；标题即稳定去重键，不得人工维护第二份能力说明。
- **检索分区白名单**：`format` 仅允许 `generated` / `native_api` / `schema` / `capability` 四类生成分区，空值表示全部分区；检索在向量路与关键词路 SQL 中统一按 `knowledge_documents.format` 过滤。接口详情查询见「原生接口知识目录 · 接口详情走 RAG」。
- **api_invoke（client，读写）**：模型只能提供能力 ID、`pathParams` 与 `params`；后端在挂起前完成白名单解析（能力必须 `Invokable`（`AccessRead` 或 `AccessWrite`）标记为可调用、路径参数受限字符集、请求体 ≤64 KiB 且必须是 JSON 对象），并把 `method/path/params` 规范入参写入挂起现场；写入能力会真实改变数据，调用文案要求模型仅在用户明确确认后发起，且所有 client 工具（含 api_invoke）一律走人工审批卡片。列表查询的 `filterBy.timestampFrom/To` 在缺省时镜像为 `createdAtFrom/To`（`created_at` 为分区键，缺失会被接口 400 拒绝并退化为全分区扫描）。能力快照本身就是接口白名单（与接口目录同源），其端点存在性由 `internal/adapter/http/catalog_capability_test.go` 守卫，运行期不再另查接口目录。前端只执行该规范入参，不得信任模型给的任意方法或 URL。

### 内置系统租户（system，代码声明的公开共享数据）

- **定位与单一常量**：`base.SystemTenant = "system"`（[consts.go](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/pkg/base/consts.go)）承载**由代码声明、对所有租户公开共享**的数据，与 `base.DefaultTenant` 并列为内置租户。占用者为原生接口目录（`native_api`）、数据表（`schema`）、平台能力（`capability`）与注释叙述页（`generated`）。禁止在任何位置写 `"system"` 字面量。
- **只存一份，禁止复制**：共享数据**不得**按租户各复制一份（那会重复索引、重复消耗 embedding token）；一律单份落在 system 作用域，经检索并入生效。
- **真实行 + 种子化**：`knowledge_documents` / `knowledge_chunks` 的 `tenant_name` 为 `NOT NULL REFERENCES tenants(name) ON DELETE CASCADE`，故 system 必须有真实租户行；该行作为结构性内置行由 [002_fixtures.sql](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/migrations/core/002_fixtures.sql) 第 1 段与 `default` 一并种子化（值须与 `base.SystemTenant` / `base.DefaultTenant` 一致，`001_init.sql` 只保留建表语句、不承载种子，不新增独立迁移文件），其 webhook 占位通知渠道由同文件第 7 段「为每个已存在租户补齐占位渠道」自动覆盖（维持「每个租户必有占位渠道」不变式）。`tenants.created_by` 非空，内置行写全零 UUID 表达「系统自身开通」。
- **检索并入**：检索在调用方限定租户之外自动并入 system 作用域，由公用函数 [base.TenantScope](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/pkg/base/tenant.go) 统一解析（空租户不追加，保持「空租户不命中」语义；system 自身不重复）；凡是按租户取数的跨租户操作都应复用它，向量路与关键词路两处 SQL 必须一并使用。`WithDocIDs` 的文档限定保持不变，显式限定文档时不穿透 system。
- **对前端完全隐藏**：`system` 不出现在租户列表（[admin_tenant.go](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/adapter/http/views/admin/admin_tenant.go) 的 `TenantListGet` 过滤 `name <> system`）与用户可访问租户（[user.go](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/adapter/http/views/user/user.go) 的 `visibleTenants` 过滤），前端无需改动。
- **只读开放为例外**：上述「对前端完全隐藏」的**例外**——系统租户以**只读**方式开放给知识库页的「系统知识库（只读）」视图：后端新增专用只读接口组 `/api/v1/ai/doc/system/*`（`list` / `:id/get` / `:id/chunks`），恒读 `base.SystemTenant`、不提供任何写方法（权限点登记于 [002_fixtures.sql](file:///Users/olin/Documents/workspace/golang/zhongkui/internal/migrations/core/002_fixtures.sql)）；仍**不进租户列表、不可写、不可删除**。
- **系统视图整体只读**：知识库管理页在「当前租户」与「系统知识库（只读）」视图间切换；系统视图下一律隐藏写操作与批量选择，仅保留查看详情 / 分块。
- **前端禁止硬编码 `"system"`**：知识文档详情路由页 `web/src/pages/[language]/ai/document/[id].vue`（新标签打开、只读）须据 `?tenant=` 与当前活动租户是否一致，选用「常规读接口」或「系统只读接口」。
- **禁止删除**：`TenantBatchDelete` 对 system 直接拒绝（业务码 `1405` / `ErrSystemTenantProtected`），避免经外键级联清空共享文档；不修改 `core.Cache` 本身（`TenantExist` 等仍须能识别该真实租户）。

### 向量与模型对齐（sync embeddings / sync embedding-dimensions）

- **命令分组**：两条命令同属 `zki sync` 组、互为并列：`zki sync embedding-dimensions --dimensions <n>` 只改 schema（列维度），`zki sync embeddings --tenant <ns>` 只改内容（重嵌入向量）。`embedding-dimensions` 不是 goose 迁移、也不产迁移文件，故不归 `zki migrate`。
- **分工**：列维度重建（`ALTER TYPE` + 清空 + 重建 HNSW）属 `zki sync embedding-dimensions`（须先解绑 embedding 档位）；内容重嵌入属 `zki sync embeddings --tenant <ns>`（以当前 embedding 模型重算知识库文档分块向量 `Knowledge.ReindexTenant` 与全部 active 长期记忆向量 `MemoryStore.ReindexEmbeddings`）。两者互不替代。
- **范围与边界**：`sync embeddings` 按租户隔离，只重算 `knowledge_chunks` 的向量与 `agent_memories.embedding`，不改文档/记忆正文，也不重写 `search`（tsvector）列；`--tenant` 必填。内置系统租户的共享文档（如原生接口目录）不随租户重嵌入，需显式执行 `zki sync embeddings --tenant system` 对齐；`zki sync apis` 在正文变更时会自行重新向量化。
- **破坏性提醒**：`sync embedding-dimensions` 的 DDL 会 `DELETE` 整张 `knowledge_chunks` 与 `agent_memories`（不只是清向量），故维度变更后长期记忆已无内容可重嵌入（只能重新积累），知识库文档由 `knowledge_documents` 原文经 `sync embeddings` 重建；「同维度换模型」时迁移不触发清表，此时长期记忆与知识库文档都需要 `sync embeddings` 对齐。
- **索引维度由运维独占**：前端不提交 `dimensions`（Create / Update / Test 入参均无该字段），`llm_models.dimensions` 仅为绑定校验时探测写入的只读缓存；绑定或修改已绑 embedding 档位时经 `verifyEmbeddingCompat`（`ProbeEmbeddingDimensions` 两步探测：先原生维度、再按列维度定向）校验其与 `knowledge_chunks.embedding` 列维度一致，不匹配返回 400 并指引先执行 `zki sync embedding-dimensions`；目标维度仅由该命令 `--dimensions` 显式指定，不做隐式推断。
