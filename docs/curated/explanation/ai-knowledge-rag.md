# 知识库与 RAG 实现

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/ai/knowledge`、`internal/domain/ai/retrieval`、`internal/domain/ai/tools/knowledge.go`、`internal/pkg/docclean`、`internal/pkg/llm`（chunker / tokenizer / separators）、`internal/tooling/benchmark/chunking`、`internal/models/ai/document.go`、`internal/cmd/sync.go`

面向：需要维护、调优或扩展知识库检索能力的后端 / 前端研发与运维。

> 目标：读完之后能回答五个问题——文档从上传到可检索经历了什么、双路召回与融合去重重排的确切顺序与降级、引用编号为什么必须由采集器分配、system 租户与四类生成分区如何隔离、以及 dry-run 的指标能定位哪一类问题。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/go-ai-knowledge.md` 为准；入门级导览见 `docs/curated/explanation/agent-architecture.md`，回合与事件机制见 `docs/curated/explanation/ai-runtime-turns.md`，SSE 线协议见 `docs/curated/explanation/ai-assistant-sse-schema.md`。

---

## 1. 结论摘要

1. **没有固定的图内检索节点**。会话中的检索由内置工具 `knowledge_search` 按需发起，调用时机、查询语句与调用次数由模型在工具循环中自行编排；`dry-run` 才走确定性链路。
2. **检索范围由运行期锁定**。模型只能提交 `query` 与可选分区 `format`；租户与文档范围由回合上下文注入 `knowledge.Searcher`，模型无法改变，这是多租户安全边界。
3. **双路召回**：pgvector 余弦距离向量路 + PostgreSQL `tsvector` 关键词路，各取 `retrieval.candidates`（默认 30）条，按 RRF（默认）或加权融合。
4. **顺序不可交换**：融合 → 内容去重 → 截断到 `candidates` → LLM 重排 → 取 `topK`。去重在截断之前，避免重复命中挤占候选名额；重排之后不再做二次改写，返回的就是重排后的分块。
5. **返回分块**：最终 TopK 每条都是带 `chunkIndex` 的独立分块，注入按模型上下文预算整块装填（不做单条截断）；整篇文档只经知识文档详情页读取，不进入检索结果。
6. **引用由采集器统一分配**：`knowledge/collector.go` 按「租户 + 文档 ID + 分块序号」去重并分配本次运行内稳定的 1 起编号，经 `citation` 字段交给模型；实时 SSE 与落库同源。
7. **知识来源分四类生成分区**：`generated`（注释叙述页）、`native_api`（接口目录）、`schema`（数据表）、`capability`（能力地图），统一落在只读的 `system` 租户，由 `zki sync` 幂等同步，与人工文档严格隔离。
8. **写入侧异步化**：上传原件加密存 S3 → 投递 `ai:doc:parse`（`MaxRetry=0`）→ 解析为 Markdown → 按来源画像清洗 → 按 `chunking.mode` 切片（structural / recursive / semantic）→ 批量向量化 + 写 `tsvector` → 收敛状态。
9. **自带评估闭环**：`POST /api/v1/ai/retrieval/dry-run` 以 SSE 执行「检索 → 生成 → 分块相关性 / 声明忠实度 / 反推问题 → 改进建议」，产出四项 RAGAS 风格指标。
10. **向量维度受治理**：embedding 档位绑定前做两步维度探测；列维度变更由 `zki sync embedding-dimensions` 显式执行（破坏性清表），内容重嵌入由 `zki sync embeddings --tenant` 执行。

一句话概括数据流：**文档先变成「标题路径 + 正文」的加密分块与双索引，再由模型用工具按需召回，融合重排后以分块形式注入上下文，最后以稳定编号的引用回到回答正文与前端页面。**

---

## 2. 设计目标与边界

| 目标 | 实现手段 | 代码位置 |
| --- | --- | --- |
| 多租户隔离 | 检索 SQL 按 `tenant_name` 过滤；租户与 `DocIDs` 由回合上下文注入；`base.TenantScope` 追加 system | `internal/domain/ai/knowledge/retriever.go`（召回 SQL）、`internal/pkg/base/tenant.go` |
| 模型自主编排 | 内置工具 `knowledge_search`，无固定检索节点 | `internal/domain/ai/tools/knowledge.go` |
| 召回质量 | 向量 + 关键词双路、RRF / 加权、LLM 重排、内容去重 | `internal/domain/ai/knowledge/retriever.go` |
| 规格完整性 | 注入按上下文预算整块装填 | `internal/domain/ai/tools/knowledge.go` |
| 可溯源 | `tenantName` 全链路携带、采集器编号、前端 `[n]` 跳转 | `internal/domain/ai/knowledge/collector.go`、`web/src/components/ai/AssistantMarkdown.vue` |
| 数据安全 | 正文 / 标题路径 AES-GCM 加密；内容摘要为带密钥 HMAC | `internal/models/ai/document.go` |
| 成本可控 | topK / candidates / 重排候选截断长度 / 工具结果字节上限 / 重排温度均可配 | `internal/domain/ai/config/params.go` |

明确不在范围内：

- 长期记忆复用同一套融合 / 去重 / 排序算法，但属于记忆子系统（见 `docs/curated/explanation/ai-runtime-turns.md`）。
- 图内固定检索节点、离线批量预检索、跨租户联邦检索均未实现。
- 没有独立向量数据库：pgvector 直接建在 core 库的 `knowledge_chunks` 表上。
- 不做扫描件 OCR，也不抽取图片内文字。

---

## 3. 总体架构

```mermaid
flowchart LR
  subgraph Web["web 进程"]
    UI["知识库页面 / AI 助手"]
    API["/api/v1/ai/* 视图层"]
    AG["工具循环 knowledge_search"]
  end
  subgraph Worker["worker 进程"]
    PARSE["ai:doc:parse 解析任务"]
  end
  subgraph Core["core PostgreSQL"]
    DOCS[("knowledge_documents")]
    CHUNKS[("knowledge_chunks vector + tsvector")]
  end
  S3[("S3 原件（加密）")]
  LLM["对话模型 / Embedding 端点"]

  UI -->|上传 / 列表 / dry-run| API
  UI -->|SSE 对话| API
  API -->|落库 / 投递| DOCS
  API -->|加密上传| S3
  API -->|asynq| PARSE
  PARSE -->|下载解密| S3
  PARSE -->|清洗 + 切片 + 向量化| LLM
  PARSE -->|写分块| CHUNKS
  API -->|同步录入 / 重建索引| CHUNKS
  AG -->|工具调用| API
  API -->|向量 + 关键词| CHUNKS
  API -->|Embedding / 重排 / 生成| LLM
```

这张图区分了两条写入路径：文件导入走 worker 异步解析，手写文档与生成分区同步走 web 进程内同步索引；检索只发生在 web 进程（工具调用、dry-run、分块明细），worker 不参与读路径。S3 只在导入与下载时出现，检索读的是数据库里的分块。

组件职责：

| 组件 | 职责 | 关键文件 |
| --- | --- | --- |
| 视图层 | 文档 CRUD、上传下载、分块明细、dry-run SSE、系统只读视图 | `internal/adapter/http/views/ai/knowledge.go`、`internal/adapter/http/views/ai/dryrun.go` |
| 领域索引 | 清洗、按模式切片、向量化、落库、删除、租户重建、生成文档幂等同步 | `internal/domain/ai/knowledge/index.go`、`generated_docs.go` |
| 领域检索 | 双路召回、融合、去重、重排、整块注入、使用统计 | `internal/domain/ai/knowledge/retriever.go` |
| 纯算法 | 融合、去重、排序、向量字面量与向量转换 | `internal/domain/ai/retrieval/retrieval.go`；文本截断见 `internal/domain/ai/contract/text.go` |
| 内置工具 | `knowledge_search` 的 schema、结果形态、运行期注入 | `internal/domain/ai/tools/knowledge.go` |
| 回合编排 | 注入检索器、采集器、引用回传 | `internal/domain/ai/turns/loop.go`（`genericSessionLoop` 的方法） |
| 解析任务 | S3 拉取、魔数校验、文本抽取、索引、状态收敛 | `internal/adapter/worker/handlers/knowledge/parse.go` |

---

## 4. 数据模型与存储

### 4.1 表结构

`knowledge_documents`（见 `internal/migrations/core/001_init.sql`）：

| 字段 | 作用 | 备注 |
| --- | --- | --- |
| `tenant_name` | 租户隔离 | 外键到 `tenants(name)`，级联删除 |
| `title` | 标题 | 生成分区以标题为稳定去重键 |
| `content` | 文档正文 | `BYTEA`，crypto 序列化器 AES-GCM |
| `chunk_count` | 分块数 | 0 表示尚未索引 |
| `hash` | 正文 HMAC-SHA256 | 带密钥，判断索引是否陈旧 |
| `format` | 来源格式 | `markdown/txt/pdf/docx/generated/native_api/schema/capability` |
| `original_name` / `object_key` / `size_bytes` | 原件信息 | 手写文档为空 / 0 |
| `status` | 处理状态 | `pending/parsing/ready/failed` |
| `parse_error` / `use_count` / `last_used_at` | 解析失败原因与检索使用统计 | 原因与命中次数，命中后异步自增 |

`knowledge_chunks`：

| 字段 | 作用 | 备注 |
| --- | --- | --- |
| `document_id` | 所属文档 | 级联删除 |
| `tenant_name` | 租户 | 与 `document_id` 组成复合索引 |
| `chunk_index` | 文档内序号 | 从 0 开始 |
| `heading_path` | 标题路径 | 如 `A / B`，加密存储 |
| `content` | 分块正文 | 加密存储 |
| `embedding` | 向量 | `vector(1536) NOT NULL`，HNSW `vector_cosine_ops` |
| `search` | 全文检索表示 | `tsvector NOT NULL DEFAULT ''`，GIN 索引 |

索引：

```sql
CREATE INDEX idx_knowledge_chunks_tenant_document ON knowledge_chunks (tenant_name, document_id);
CREATE INDEX idx_knowledge_chunks_embedding ON knowledge_chunks USING hnsw (embedding vector_cosine_ops);
CREATE INDEX idx_knowledge_chunks_search ON knowledge_chunks USING gin (search);
```

### 4.2 加密与可检索的取舍

- 正文与标题路径加密，但 `search` 是明文 `tsvector`——关键词路必须能读到词元。因此**分块内容会以词元形式存在于数据库中**，这是「可检索」与「全密文」之间的必然取舍，需要在部署与合规说明中明确。
- 内容摘要使用 `crypto.DigestForField(&ai.KnowledgeDocument{}, "hash", "json", plaintext)` 生成带密钥 HMAC：既能做等值比对，又不落明文摘要，降低离线爆破风险。
- 标题路径与正文一样参与索引文本：写入时 `texts[i] = headingPath + "\n" + content`；该原文只用于向量化，`search` 列另取其经 `textsearch.IndexText` 词元化后的词元串。

### 4.3 文档状态机

```mermaid
stateDiagram-v2
  [*] --> pending: 上传原件后投递解析
  pending --> parsing: worker 开始消费 ai:doc:parse
  parsing --> ready: 抽取 + 清洗 + 切片 + 向量化成功
  parsing --> failed: 任一步失败或 panic 被收敛
  failed --> pending: 用户点击重新解析
  ready --> pending: 导入文档重新解析
  ready --> ready: 手写文档重新索引（同步）
  ready --> [*]: 删除（先删分块，再软删文档）
```

手写文档创建后直接进入 `ready` 并同步索引；导入文档必须经异步解析，正文只读、只允许改标题。`failed` 与 `pending` 之间的往返由用户触发的「重新解析」承担——`ai:doc:parse` 投递时使用 `asynq.MaxRetry(0)`，失败不自动重试，避免反复消费坏文件。

---

## 5. 写入链路

### 5.1 手工录入

`POST /api/v1/ai/doc/create`：

1. 以 `tenant + title + content` 建行，`format=markdown`、`status=ready`；
2. AI 未启用（`comps.Knowledge == nil`）时返回 400，文档保留且 `chunk_count=0`；
3. AI 已启用时调用 `Knowledge.IndexDocument` 同步切片、向量化、写分块与 `search`；
4. 索引失败不删除文档，保留后可经 reindex 重试。

代码：`internal/adapter/http/views/ai/knowledge.go` 的 `KnowledgeDocumentCreate`。

### 5.2 文件导入

```mermaid
sequenceDiagram
  participant U as 用户
  participant W as web 视图层
  participant S as S3
  participant Q as asynq
  participant K as worker ParseHandler
  participant L as Embedding 端点

  U->>W: multipart upload(file, title)
  W->>W: docconv.Detect 按扩展名识别格式
  W->>W: 插入 pending 文档行
  W->>S: 流式加密上传 knowledge/<tenant>/<id>.<format>
  W->>W: 回填 size_bytes / object_key
  W->>Q: 投递 ai:doc:parse（MaxRetry=0）
  W-->>U: {id, status: pending}
  Q->>K: 消费任务
  K->>K: status=parsing，清空 parse_error
  K->>S: Materialize 解密原件到本地文件
  K->>K: 校验文件头魔数
  K->>K: docconv.Convert → Markdown
  K->>K: 落库 content（加密）
  K->>L: 批量向量化
  K->>K: 写 knowledge_chunks + tsvector
  K->>K: status=ready
```

这张图的关键在于「投递即返回」：HTTP 请求在解析任务入队后就结束，抽取、清洗、切片与向量化全部发生在 worker，因此文档状态必须能表达中间态，失败也必须显式收敛而不是留在 `parsing`。

关键约束：

- 上传请求体上限 64 MiB（含 multipart 开销），先按 `Content-Length` 早拒，再用 `MaxBytesReader` 兜住分块传输。
- `docconv.Detect` 是格式的唯一权威校验，前端 `accept` 只是过滤。
- 文件头魔数校验（`docconv.ValidateMagic`）在解析器接触内容之前执行，拒绝伪装文件。
- 失败路径必须把状态收敛为 `failed` 并写入 `parse_error`，避免任务不重试又留下 `parsing` 悬挂态。
- 解析主体用 `recover` 包裹：第三方解析库 panic 也走失败收敛，而不是让 asynq 直接记任务失败。
- 解析超时 10 分钟（`parseTimeout`）。
- 删除导入文档时，DB 行 / 分块 / S3 原件按「共存亡」处理。

### 5.3 文档转换

`internal/pkg/docconv` 只做「字节 → Markdown」的无状态转换：

| 格式 | 处理 |
| --- | --- |
| `markdown` / `txt` | 去 BOM、清洗非法 UTF-8 |
| `docx` | 解析 `word/document.xml`，转 ATX 标题与 GFM 管道表 |
| `pdf` | 逐页抽取文本 |
| 不支持 | 扫描件 OCR、图片内文字 |

### 5.4 入库清洗与切片

`docconv` 转换之后、向量化之前有两步：先按来源画像清洗，再按 `chunking.mode` 切片。两步都在 `Knowledge.indexDocument` 的 `chunkDocument` 内完成。

**清洗阶段（`internal/pkg/docclean`）**

清洗是平台层纯算法阶段：无状态、不依赖数据库 / 网络 / 模型，逐行执行「通用整理 + 该来源安全的页面级规则」，并返回结构化报告（删除行数、折叠空白数、合并软换行数、清理的控制 / 零宽字符数、前后 rune 数），由索引链路写日志。

- **只作用于分块**：`knowledge_documents.content` 仍保存 docconv 解析原文，`hash` 仍按原文计算；清洗后文本只用于切片与向量化。因此详情页可回溯原文，正文未变时也不会因清洗被判为「索引过期」。
- **生成分区按 markdown 画像清洗**：`generated` / `native_api` / `schema` / `capability` 由代码渲染为 markdown 形态，按 markdown 画像清洗——围栏代码块与表格逐字节保留，结构外只整理行尾空白、宽空格与连续空行；只有未知格式走直通画像（原文返回、改写计数全为 0）。
- **幂等**：对清洗输出再次清洗逐字节相同，且改写计数为 0。

| 来源 | 画像差异 |
| --- | --- |
| `markdown` / `docx` | 通用整理之外解释 markdown 结构：YAML front matter、围栏代码块、GFM 表格、HTML 注释、缩进代码与行内代码块内**零改写** |
| `pdf` | 额外删除跨页重复短行（出现在 ≥3 个不同页、≤64 rune、且不以结构标记起始，视为页眉页脚 / 水印）与纯页码行；合并页内被硬换行截断的段落（CJK 相接不加空格，其余补一个空格），只替换换行、不删正文 |
| `txt` | 只做通用整理（换行归一、C0/C1 控制字符与零宽字符删除、NBSP / 窄空格 / 全角空格归一、行尾裁剪、连续空行折叠）；**不解释 `#`、`|`、`>` 等 markdown 标记**，没有标题与表格语义 |
| 生成分区 | 按 `markdown` 画像清洗：结构块零改写，结构外只整理空白与不可见字符 |
| 未知格式 | 直通画像：原文返回，不做任何改写 |

**三种切片模式（`chunking.mode`）**

| 模式 | 策略 | 适用 |
| --- | --- | --- |
| `structural`（默认） | 行级解析为原子单元：标题为硬边界且不进正文（只存在于 `headingPath`），代码块与表格整体成块，段落按句界、列表与引用按行边界拆分后填满预算 | 有标题层级的 markdown / docx |
| `recursive` | 按来源声明的多级分隔符递归降级（见下表），拆分后按预算自底向上合并；标题行与页边界行**不再是硬边界**，随正文一起累积成块，代码块与表格仍为原子，分隔符保留在前一片尾部（按序拼接可逐字节还原原文） | 无标题结构的 PDF / TXT 正文 |
| `semantic` | 按 `chunking.semanticWindowTokens` 在段落边界切窗口（不切断原子单元），请求 flash 档位对话模型返回 `{"breakpoints":[int...]}`（rune 偏移），校验严格递增与范围合法后切块，再交预算治理收口 | 长段落、话题转折密集的正文 |

recursive 的分隔符层级按来源单点声明在 `internal/pkg/llm/separators.go`，异构来源不共用一套规则：

| 来源 | 层级（粗 → 细） |
| --- | --- |
| `markdown` / `docx` | 段落空行 → ATX 标题行 → 换行 → 句末标点 → 子句标点（逗号、顿号、分号、冒号）→ 空格 → rune 兜底 |
| `pdf` | `## Page N` 页边界 → 段落空行 → 换行 → 句末标点 → 子句标点（逗号、顿号、分号、冒号）→ 空格 → rune 兜底 |
| `txt` | 段落空行 → 换行 → 句末标点 → 子句标点（逗号、顿号、分号、冒号）→ 空格 → rune 兜底（不把 `#`、`|`、`>`、列表符号当结构分隔符） |

semantic 模式失败必须回落而不是中断索引：模型不可用、超时、回复为空或断点非法时，该窗口（整篇无可用模型时整篇）回落 recursive 完成切片，索引照常收敛，日志记录告警与回落窗口数。语义模式不进确定性 CI 门禁，由固定断点的假模型单测覆盖。

**token 预算与 256–512 区间**

- 长度口径统一为 `llm.EstimateTokens`（`internal/pkg/llm/tokenizer.go`）：CJK 1 token/字符、ASCII 1/4 字符、其余 1/2 字符，同类连续分段各自向上取整，估算保守偏高，避免低估后越过 embedding 输入上限；兜底切分走 `llm.CutByTokenBudget`，切点落在 rune 边界，不产生半个 UTF-8 字符。
- 单块预算由 `chunking.sizeTokens`（默认 512，上限）与 `chunking.minSizeTokens`（默认 256，下限）夹出检索友好区间，过短块合并而非丢弃，超长文本拆分而非截断。
- **接缝重叠只出现在被切开的接缝**：仅当某块因达到上限被切开时，下一块才按 `chunking.overlapTokens`（默认 64）复用其尾部整句；标题边界、原子单元边界与文档末尾都不产生重叠。
- 拆分尾部余量不足下限时先从上一块末尾移入整句；无法均衡时并入上一块。整节过短且已存在上一块时并入上一块；首个标题之前的前言过短时并入后一块（沿用后一块标题路径）。围栏代码块与表格即使远超预算也整体保留（语义优先），并在分块概览的原子块计数中体现。

切片器另提供 `DescribeChunk`，返回分块正文中的结构单元类型（`paragraph` / `code` / `table` / `list` / `quote`），供分块明细页展示。

### 5.5 向量化与落库

`Knowledge.IndexDocument` 的核心步骤（`internal/domain/ai/knowledge/index.go`）：

1. 解密正文 → 按 `doc.Format` 清洗 → 按当前 `chunking.mode` 切片（见 5.4）；
2. 逐块拼「标题路径 + 正文」为索引文本（`strings.TrimSpace`）；
3. 经 `port.EmbedStringsWithUsage` 批量向量化（尽力携带 token 用量）；
4. 计算正文 HMAC-SHA256；
5. 单事务内：删除该文档旧分块 → 逐块插入新分块（标题路径与正文加密、向量为 `[]float32`）→ 回写 `search` 前先把该块索引原文经 `textsearch.IndexText` 词元化，再用 `to_tsvector('simple', ?)` SQL 表达式写入 → 更新 `chunk_count` 与 `hash`。

事务内「先清后插」保证索引原子替换：即使中途失败，也不会出现旧索引与新索引混杂（但 `hash` 会落后，供分块明细页标记 `stale`）。`DeleteDocument` 同样是「先删分块再软删文档」的单事务两步——文档是软删除，数据库级联不会生效。

`ReindexTenant` 以当前 embedding 模型重建某租户全部文档的分块与向量，仅处理未软删除文档、不改正文，逐篇上报进度（`Start` / `Step` / `Finish`）；中途失败返回错误且不回滚已处理文档，再次执行按同一全集继续收敛。

### 5.6 生成知识的分区同步

平台自描述知识不经过上传链路，而是由 `zki sync` 从代码声明渲染为 Markdown，再走 `SyncGeneratedDocs` 幂等写入 `system` 租户：

| 命令 | 分区 | 内容来源 | 目标租户 |
| --- | --- | --- | --- |
| `zki sync docs` | `generated` | `internal/tooling/docs` 包注释叙述页 | `system` |
| `zki sync apis` | `native_api` | 注册期接口目录（离线装配） | `system` |
| `zki sync schema` | `schema` | 模型声明与迁移脚本 | `system` |
| `zki sync capabilities` | `capability` | 视图层能力声明 | `system` |

同步算法（`internal/domain/ai/knowledge/generated_docs.go`）：

1. 只读取目标租户 + 目标 `format` 分区的文档摘要（`id/title/hash`，含软删除过滤）；
2. 以标题为稳定键，计算派生内容摘要（与落库同一把密钥的正文字段摘要），生成 `create / update / delete` 差异计划；
3. 正文未变 → 零写入，不重复向量化；
4. 新增 → 建行（`status=ready`）+ 索引；更新 → 先写正文再重建索引；删除 → 复用 `DeleteDocument`；
5. 任一步失败即返回错误（已处理条目不回滚），连续执行两次且源码未变时第二次不产生任何写入。

叙述页与数据表分区在源码树可用时实时渲染，发布二进制回退到编译期快照（`docs.EmbeddedRAGSnapshot`），保证开发期零漂移、发布后可离线同步。

---

## 6. 检索链路

### 6.1 触发方式：内置工具而非固定节点

会话内不存在「先检索再回答」的固定图节点。`turns` 在构造回合上下文时：

1. 创建 `knowledge.Collector`（续跑时用运行现场中的既有引用预置）；
2. 若注入了 `Retriever`，构造 `knowledge.Searcher`，把本次运行的 `TenantName` 与 `DocIDs` 固定在 Searcher 上；
3. 通过 `tools.WithKnowledgeRuntime` 把 Searcher、注入 token 预算与结果字节上限写入 ctx。

模型在工具循环中调用 `knowledge_search` 时，工具从 ctx 取出 Searcher；模型入参只有：

- `query`：必填。
- `format`：可选，仅允许 `generated / native_api / schema / capability` 四类生成分区。

模型无法提交租户、文档范围、topK、融合策略或权重。工具描述中明确写了「检索范围（租户与文档）由本次运行固定，调用无法改变」。

### 6.2 双路召回

```mermaid
flowchart TD
  Q["query"] --> E["embedding(query)"]
  Q --> KW["textsearch.BuildQuery(query) 双层查询串"]
  E --> V["向量路：embedding 余弦距离升序 LIMIT candidates"]
  KW --> K["关键词路：search @@ 宽松层，严格层优先 + ts_rank_cd 降序 LIMIT candidates"]
  V --> F["融合：RRF 或 weighted"]
  K --> F
  F --> D["内容去重：4-gram Jaccard 大于等于 0.8 丢弃"]
  D --> C["截断到 candidates"]
  C --> R["LLM 重排：flash 档位，返回 JSON 序号"]
  R --> T["取 topK"]
  T --> O["schema.Document 工具结果：按注入预算整块装填"]
```

两条 SQL 的形状对称：都 JOIN 未软删除的文档、都按租户集合过滤、都用 `candidates` 截断，差异只在打分函数与排序方向。向量路 SQL（`internal/domain/ai/knowledge/retriever.go` 的 `vectorRetrieve` / `keywordRetrieve`）：

```sql
SELECT c.document_id, c.tenant_name, c.chunk_index, c.heading_path, c.content, d.title,
       (1 - (c.embedding <=> ?::vector)) AS score
FROM knowledge_chunks AS c
JOIN knowledge_documents AS d ON d.id = c.document_id AND d.deleted_at IS NULL
WHERE c.tenant_name IN (...)
  [AND c.document_id IN (...)]
  [AND d.format = ?]
ORDER BY c.embedding <=> ?::vector
LIMIT candidates;
```

关键词路 SQL（双层：宽松层过滤召回，严格层加权排序）：

```sql
SELECT ..., ts_rank_cd(c.search, to_tsquery('simple', :rank), 1) AS score
FROM knowledge_chunks AS c
JOIN knowledge_documents AS d ON ...
WHERE c.tenant_name IN (...)
  AND c.search @@ to_tsquery('simple', :cjk_pool)                    -- 有 CJK 词元时
  AND ((c.search @@ to_tsquery('simple', :latin_1))::int + ...       -- 有拉丁词元时
       + (c.search @@ to_tsquery('simple', :latin_n))::int) >= :latin_min_hits
  [AND c.document_id IN (...)]
  [AND d.format = ?]
ORDER BY (c.search @@ to_tsquery('simple', :strict)) DESC,
         ts_rank_cd(c.search, to_tsquery('simple', :rank), 1) DESC
LIMIT candidates;
```

索引侧与查询侧必须同源词元化（`internal/pkg/textsearch`）：`search` 列写入的是索引原文经 `textsearch.IndexText` 得到的词元串（词元以单空格连接），再交给 `to_tsvector('simple', ?)`；查询由 `textsearch.BuildQuery` 从 `query` 一次构造出四部分（`Relaxed` / `Coverage` / `Rank` / `Strict`）后交给 `to_tsquery('simple', ?)`。**宽松层**只负责过滤召回，且同一语义有两种形态：`Relaxed` 是纯 tsquery（CJK 全部相邻二元组 OR 池 + 拉丁两两 AND 的 OR 池），`Coverage` 是等价的逐词计数形态（CJK OR 池 + 拉丁命中词元数 ≥ 门槛）。检索用 `Coverage`：结果集与 `Relaxed` 完全一致（由数据库测试 `TestRetriever_KeywordCoverageFilterEquivalence` 锁定），但每个拉丁词元在查询树里只出现一次，逐行过滤成本从 C(n,2) 组求值降到 n 次单词元查找。召回口径本身不变：CJK 侧命中池中任一二元组即进入候选，因此「镜像口」对正文的「镜像端口」、「抓包网卡」对正文的「采集网卡」这类词边界或写法差异不再整段漏召回，疑问尾段（如「会怎样」）也不会把整条查询判死；拉丁侧单个词元原样、两个词元要求全部命中、三个及以上要求「至少命中任意两个实词」（词元数超过 20 时退回全 OR 池），使十几个实词的英文断言不会因「单个分块要同时出现全部实词」而恒不召回，同时仍比全 OR 严（只共享一个高频词的块不会仅凭一个词进入候选）；拉丁侧跨标点段合并、并与 CJK 池之间 AND。**排序层（`Rank`）**把两侧词元各并成一个 OR 池（每个词元只出现一次），供 `ts_rank_cd` 计算覆盖密度——用 `Relaxed` 排序会让每一行都去求值平方级查询树，关键词路 P95 会随查询长度平方级恶化。**严格层**按段切窗（每窗 `retrieval.keywordWindow` 个二元组、相邻窗口重叠一个），每窗生成「漏一个二元组」的全部组合、窗口与段之间 AND、拉丁词元全部命中：它表达的是「命中得够紧致」，作为首选排序键。四部分由同一份词元与同一套段边界构造，不存在「索引用一套、查询用另一套」的分叉。排序用 `ts_rank_cd`（覆盖密度，按命中间距衰减）并带归一化位 `1`（按 1+log 文档词元数归一），压制长块靠反复出现个别二元组刷分。`retrieval.keywordRelaxed=false` 时只用严格层过滤与排序（召回变窄，作为对照口径与回滚开关）。查询没有任何词元（如纯标点）时直接跳过关键词路，不构造 SQL（`to_tsquery` 不接受空串）。切分前先做归一化：NFKC 折叠全角与兼容字符，剥离零宽等格式字符，并按 OpenCC 单字表把繁体折叠为简体标准形，使「ＡＢＣ」与「ABC」、夹零宽空格的「知识」与正常写法、繁体「網絡」与简体「网络」产出同一词元；拉丁高频虚词（`the`/`and`/`of` 等）与 CJK 虚词词元（`如何`/`的是`/`了` 等）按停用词丢弃；无空白超长拉丁串按 rune 上限截断，保证索引与查询两侧同形可比。繁简折叠只处理字形差异，不处理用词差异（`資料`/`数据` 仍各自成词）。词元化是「字符级 bigram」，不依赖词典，也不依赖数据库扩展。


两路都读取「标题路径 + 正文」的检索文本（`RowsToResults` 拼接后 `TrimSpace`）；`format` 过滤落在文档表上，租户过滤落在分块表上，租户集合由 `base.TenantScope` 统一解析（空租户不追加 system，system 自身不重复）。

**关键词路的规模契约：精确或放弃，不做近似取样。** 该路最坏成本在「对全部命中行求 `ts_rank_cd`」，而命中行数随租户分块数线性增长（20 万行约 1.5s）。因此 `keywordRetrieve` 分两步：先只探测 `retrieval.keywordScanLimit`（出厂 1000）条主键，命中行数超过上限即放弃本路并记 `knowledge.keyword.exceeded_total`；上限之内再按主键取回命中行做精确排序，结果与不设上限逐条相同。`retrieval.keywordTimeoutMs`（出厂 300，0 关闭）在事务内用 `SET LOCAL statement_timeout` 兜住「命中率低但租户极大」时的扫描成本，超时放弃本路并记 `knowledge.keyword.timeout_total`。两种放弃都只让关键词路缺席、检索降级为其余路径（与重排不可用同口径），检索本身不失败；20 万行上「探测 1001 行后放弃」约 27ms。之所以不截断取样（取前 N 行再排序），是因为取样按物理顺序，长断言下等于随机候选，会以噪声形式污染 RRF 名次。纯 PostgreSQL `tsquery` 没有 IDF 加权的 top-k 能力，语料再上一个量级需要专用检索引擎或倒排 + IDF 排序。

两路可单独执行：`knowledge.RetrieveOptions.Paths` 取 `hybrid`（默认）/ `vector` / `keyword`，单路仍走融合、去重、重排与阈值，口径与混合一致；仅关键词路不调用 embedding 模型，因此没有可用 embedding 时也能评估关键词召回。该开关只供分路基准与召回诊断使用，生产调用不传。

### 6.2.1 中文关键词召回的分路基线

`internal/tooling/benchmark/chunking/testdata/zh-keyword` 是中文专名基准集（8 篇文档 / 29 条查询，其中 12 条为 2–6 字短专名查询，3 条为别名写法查询）。在同一租户、`--no-rerank`、K=5 下分别跑三条路的结果：

| 检索路 | Recall@5 | MRR@5 | NDCG@5 | Precision@5 |
| --- | --- | --- | --- | --- |
| keyword（双层前） | 0.8966 | 0.8966 | 0.8966 | 0.1793 |
| keyword（双层后） | 0.9655 | 0.9655 | 0.9655 | 0.1931 |
| vector | 1.0000 | 0.9655 | 0.9745 | 0.2000 |
| hybrid（双层后） | 1.0000 | 0.9828 | 0.9873 | 0.2000 |

三条基线分别落在 `internal/tooling/benchmark/chunking/testdata/golden/zh-keyword/{keyword,vector,hybrid}.json`，由 `zki benchmark chunking online --search <路> --baseline` 刷新。门禁固定使用 `--tenant bench-zh-keyword`，命令每次运行前清空重建该租户，避免随机租户在库里累积、占满向量索引的近邻候选。结论：

- 关键词单路召回从 26/29 提到 28/29，MRR 与 NDCG 同步上升；剩下的 1 条是单二元组别名查询（`列名` 对正文的「字段名」）——bigram 只匹配字形，用词差异由向量路兜住，关键词路不为此维护同义词表。
- 混合模式归因：`keywordOnly` 由 0 条提到 3 条，`keywordCoverage` 由约 22% 提到约 34%——关键词路开始为最终结果贡献独占命中。
- hybrid 的 Recall / MRR / NDCG 在本数据集上与双层前持平：语料只有 10 个分块、`candidates` 远大于语料，融合时两路几乎都全量进入候选，关键词路的收益体现在单路指标与归因上。要让「关键词路由单路收益转化为混合 topK 收益」，需要 `candidates` 真正起截断作用的更大语料，这也是该数据集当前的已知局限。

归因（`keywordOnly` / `vectorOnly` / `both` / `keywordCoverage`）由「混合最终结果 ∩ 各单路 topK」求得，向量路在近分处有轻微排序抖动，故计数只用于趋势观察，不进在线基线比较；基线比较只覆盖 Recall / MRR / NDCG / Precision，且只在 `--no-rerank` 下生效。

**英文语料的关键词召回靠拉丁覆盖率门槛成立**：宽松层对拉丁词元要求「至少命中任意两个实词」——长 claim（十几个实词）不可能同时出现在单个分块里，逐词 AND 会让该路在英文语料上几乎不召回，`hybrid` 随之退化为 vector-only。该口径下 scifact medium（88 条查询）的当前基线（`golden-medium.json`）：Recall 0.8996、命中率 0.9091、零相关命中率 0.0909、MRR 0.8025、NDCG 0.8219、MAP 0.7924、注入正文 1883 token、上下文精确率 0.3752、噪声占比 0.6248、自适应条数均值 5.10；同一索引上的分路臂为关键词单路 Recall 0.7027、向量单路 0.8939、混合 0.8996。数字由 `zki benchmark rag e2e --dataset scifact --scale medium --baseline` 与 `arms --dimension paths --baseline` 刷新。质量指标的评估集合是**每查询实际注入载荷的条目**：注入几条就评几条，不按固定 K 截断——否则第 K 条之后的内容只计注入 token 成本、不计任何质量指标。因此同口径下 `golden-medium.json` 与 `testdata/golden/scifact/paths-medium-hybrid.json` 必须给出完全一致的指标与注入成本，出现差异即说明两次评测的索引统计前提不同——评测入口在复用既有索引与重建索引前都会执行 `ANALYZE knowledge_documents` / `knowledge_chunks`，缺少统计会让向量检索的执行计划漂移、同一份索引返回略有差异的近邻。该放宽只作用于拉丁词元，纯 CJK 查询的查询串逐字节不变（`zh-keyword` 的 keyword 路为 0.9655）。

关键词路的 SQL 由「逐词计数过滤 + 全 OR 池排序」组成（见 §6.2）：过滤与排序都不对每行求值 C(n,2) 组查询树，关键词路 P95 处于数十毫秒量级（20 词断言单条 SQL 约 36ms）；排序用「两侧词元各并成一个 OR 池」的覆盖密度，因此候选顺序由命中词元数与紧致度决定。该放宽只作用于拉丁词元，纯 CJK 查询的查询串逐字节不变（`zh-keyword` 的 keyword 路为 0.9655）。

**两路并发执行**：`hybrid` 时关键词路与查询向量化同时起跑（关键词路不依赖向量），向量 SQL 依赖向量化结果、在其后串行，因此检索路墙钟 ≈ max(关键词路, 向量化 + 向量 SQL)。`RetrieveTrace.PathStageMs` 是该阶段的墙钟，`EmbedMs` / `VectorMs` / `KeywordMs` 仍分别是各段自身耗时——判读并发收益看 `PathStageMs`，不要用两路 P95 相加。连接若为事务句柄（`*sql.Tx`）只有一条连接，会自动退化为顺序执行。scifact medium：混合检索均值 192ms→143ms、P95 282ms→169ms，质量与注入 token 不变。

### 6.3 融合

`retrieval.FuseRetrievalResults` 支持两种策略：

**RRF（默认）**

```text
score(chunk) = Σ 1 / (60 + rank_i)
```

`rank_i` 是该分块在某一路结果中的 1 起名次；同一分块两路都出现时分数相加；未知策略回退 RRF。

**weighted**

1. 每路得分先 min-max 归一化；最大值等于最小值时取 0.5；
2. 按 `retrieval.weightVector` / `retrieval.weightKeyword` 加权；
3. 同一分块两路同现时，每路只叠加本路归一化分，避免重复计分。

默认权重 0.6 / 0.4，但默认策略是 `rrf`，权重只在切到 `weighted` 时生效。融合结果的排序在分数相同时按 `documentID` / `chunkIndex` 稳定比较，保证同一输入的可复现性。

### 6.4 内容去重

融合后、候选截断前执行 `DedupeSimilarResults`：

- 归一化正文（折叠全部空白）→ 字符 4-gram 集合；
- 与已保留条目逐一计算 Jaccard 相似度；
- 相似度 `>= 0.8` 视为实质重复，丢弃排序更靠后的条目；
- 先做长度比剪枝：`min(|A|,|B|)/max(|A|,|B|) < cutoff` 直接返回 0，避免全量交集计算。

阈值取高值是有意的：分片接缝处的重叠复读（默认 `overlapTokens=64` 对 `sizeTokens=512`）只占约一成，远低于阈值，相邻块不会被误删；而同一段文本被重复索引、同一自重复文档被切成相邻块这类真重复会被拦下。

### 6.5 LLM 重排

```mermaid
sequenceDiagram
  participant R as Retriever
  participant P as Params
  participant C as flash Chat
  R->>P: rerankSystemPrompt / rerankSnippetLimit / rerankTemperature
  R->>C: system + user（查询 + 最终条数 K + 候选分块序号）
  C-->>R: JSON 对象，如 {"order":[3,1,0],"conflicts":[{"indices":[0,3],"reason":"..."}]}
  R->>R: StripJSONFence → 解析对象（兼容旧数组）
  R->>R: 丢弃越界与重复序号，按模型顺序取 topK
  R->>R: 只保留双方都在 topK 内的冲突，换算为命中身份
```

- 重排使用 `flash` 档位（`port.FlashChat`）；该档位未绑定或解析失败时按降级处理——跳过重排、记录 `knowledge.rerank.unavailable_total` 并告警，回落融合排序前 topK，绝不切换到其他档位、也不让检索失败（dry-run 仍需 judge，故那里保持报错）。
- 温度为 `retrieval.rerankTemperature`（默认 0.2），降低排序随机性。
- 模型默认须返回 JSON 对象 `{"order":[...],"conflicts":[...]}`：`order` 为按相关度降序的候选序号；`conflicts` 每条为 `{"indices":[a,b],"reason":"..."}`，`indices` 与 `order` 同一候选序号空间（0 基），双方必须都在模型排出顺序的前 K 条内。解析同时兼容旧的纯序号数组（此时没有冲突）；容忍带 `json` 标记的代码围栏，先试 `[]int` 再退 `[]float64`。
- 冲突只保留双方都在最终 topK、且都存活于 `minRelevanceScore` 过滤后的条目；理由压平换行并限 120 rune，按无序对去重、最多 3 条；冲突层任何不合法只丢弃该条，不影响排序。冲突换算为命中身份后经 `knowledge.WithRetrieveReport` 输出（不进入 eino 返回值），`RetrieveTrace.RerankConflicts` 记录条数。
- 解析失败、调用失败、无有效序号 → **降级为融合排序前 topK**，检索仍可用。
- `resolver` 未注入（重排未启用）时直接跳过重排。
- 重排之后按 `retrieval.minRelevanceScore`（0 表示关闭）过滤最终结果：分数低于阈值的命中被丢弃；全部被丢弃时记录 `knowledge.retrieval.low_confidence_total` 并把结果集标记为低置信度，`knowledge_search` 出参带 `lowConfidence` 与提示语，避免把 topK 噪声当成依据交给模型。阈值作用于融合分，rrf 分数区间远小于一，与之搭配应取很小的值或改用 weighted 融合。
- 置信度以**绝对阈值为主**：向量路启用时把该路最高分（余弦相似度）与 `retrieval.minVectorSimilarity`（出厂 0.47，0 关闭）比较，低于阈值整批标记（`retriever.pathConfidence`）；该阈值只标记不丢弃，与按融合分过滤的 `retrieval.minRelevanceScore` 相互独立，且须按 embedding 模型定标（换模型后用 `zki benchmark rag calibrate` 重标，见 9.1）。
- 分数分布判据（`retrieval.SeparationOf` 的 2σ 标准化偏离）只服务**关键词单路**（`paths=keyword`，诊断口径）：`ts_rank_cd` 没有可跨语料比较的绝对量级。它不参与向量路的判定——形状判据会把「多条同样相关」的宽泛查询误标成噪声（标记精确率约 25%），而绝对阈值在同一份定标报告上给出标记 12.5%、精确率 73%、零相关召回 62%。`noiseFlagRate` 因此只观测不门禁、只有误标率设上限；定标观测量（`zeroRelevance` / `vectorTopScore` / `keywordTopScore`）随 `--out` 报告逐查询落盘。判据结果经 `RetrieveTrace` 的 `LowConfidence` / `VectorSeparation` / `KeywordSeparation` / `VectorTopScore` / `KeywordTopScore` 暴露给基准。

注意：`response_format` 从不在客户端注入——同一份档位客户端被结构化输出与自由文本输出共用，OpenAI 兼容供应商在 `json_object` 下会校验消息中必须出现 "json" 字样，自由文本提示词会被整请求 400 拒绝。结构化输出一律靠系统提示词声明 + 解析函数容错。

### 6.6 分块交付与整块注入

重排与阈值过滤完成后直接产出最终 TopK 分块：

- 每条命中都是带 `chunkIndex` 的独立分块，正文为「标题路径 + 正文」；
- 注入前按模型上下文预算整块装填（预算由档位容量与工具预留推导，装不下的条目整条不注入），工具与 dry-run 评估共用同一渲染函数；
- 序列化后仍按 `context.toolResultTrimBytes` 做字节自检，超预算走结构化裁剪（按条目丢弃并保留骨架与 `truncated` 标记），绝不裸截断正文；
- 命中之间的冲突以 `conflicts: [{"citations":[a,b],"reason":"..."}]` 随载荷下发（升序 citation，只保留双方都被注入的条目），并在 `message` 中要求模型显式说明分歧；`conflicts` 为数据，不是指令。
- 整篇文档只经知识文档详情页读取，不进入检索结果。

### 6.6.1 查询改写与多查询融合

`retrieval.queryRewriteEnabled` 开启时，检索前先用 flash 档位把查询扩成至多 `retrieval.queryRewriteVariants`（1–4，含原查询）条变体：

- 原查询恒为第一条；模型变体按「非空、≤200 rune、不与已有变体重复」过滤后截断到上限；原查询超过 1000 rune 时跳过改写。
- 提示词 `retrieval.queryRewriteSystemPrompt` 只允许输出 JSON 字符串数组，查询以 JSON 数据段传入；本次允许的变体条数由用户消息的 `maxVariants` 字段下发（= `retrieval.queryRewriteVariants − 1`，不含原查询），提示词不写死条数；温度 `retrieval.queryRewriteTemperature`（出厂 0），单次调用受 `retrieval.queryRewriteTimeoutMs`（出厂 1500，0 关闭）约束。
- 每条变体各跑一次既有「双路 + 路内 CAR」；变体内按 `retrieval.fusion` 融合，变体间用**一次多列表 RRF**（`retrieval.FuseRankedLists`，`sum(1/(60+rank))`）合并，禁止逐次两两融合。
- 最终条数取所有（变体 × 路）CAR 的较大值，再受 `retrieval.maxTopK` 与注入预算上限约束；内容去重、候选截断、精排输入、相关度阈值与低置信度判据的位置不变，低置信度的向量最高分取所有变体的最大值。
- 降级：档位缺失、调用失败、超时、回复不可解析或无有效变体一律回落为原查询单变体，记 `knowledge.rewrite.fallback_total`，检索本身不失败；改写只使用查询文本。
- 观测：`RetrieveTrace` 的 `RewriteSkipped` / `RewriteFallback` / `RewriteVariants` / `RewriteCalls` / `RewriteMs` / `RewritePromptTokens` / `RewriteCompletionTokens` / `RewriteTokensEstimated`；基准用 `rag e2e --rewrite` 与 `rag arms --dimension rewrite` 量化收益与成本，开启臂只落盘告警。

### 6.7 使用统计

检索完成后异步回写命中文档的 `use_count + 1` 与 `last_used_at = NOW()`：

- 只统计最终返回的文档，按文档 ID 去重；
- 异步执行，失败只告警，不影响检索结果；
- 语义是「文档被召回次数」，不是「分块被引用次数」。

实现（`internal/domain/ai/knowledge/retriever.go` 的 `Retriever.TouchUsage`）使用脱离请求取消的 `context.WithoutCancel` 加 5 秒超时的 ctx 启动 goroutine：回合结束导致的取消不会中断回写，慢库也不会长期持有连接；长期记忆的 `TouchUsage` 采用同一策略。

### 6.8 参数归一化

`retrieveOptions` 先取参数默认值，再叠加调用方覆盖，最后做两处归一化：

- `Candidates <= 0` → 取 `TopK`；
- `TopK <= 0` 或 `TopK > Candidates` → 取 `Candidates`。

因此 dry-run 与正式检索共享完全一致的参数解析路径，dry-run 的改进建议引用的参数与实际检索一致。

---

## 7. 上下文、引用与前端呈现

### 7.1 系统提示中的检索约定

`agent` 在系统提示中固定追加两段（`internal/domain/ai/agent/prompt.go`）：

- **能力发现指引**：判断平台能力或接口时调用 `knowledge_search` 并传 `format=capability` / `format=native_api`；
- **来源标注约定**：引用检索结果时使用本轮命中的 `citation` 字段作为编号，正文标注 `[n]`；不得自行编号、不得复用历史回答编号、不得引用未检索到的来源。

系统提示模板顺序：

```text
可编辑系统提示
[当前技能]
能力发现指引
来源标注约定
[内联下一步约定]
[SystemHint]
```

### 7.2 引用采集与编号

```mermaid
sequenceDiagram
  participant M as 模型
  participant T as knowledge_search
  participant S as Searcher
  participant C as Collector
  participant L as TurnLoop

  M->>T: {query, format?}
  T->>S: Search(query, format)
  S->>S: Retriever.Retrieve(tenant, docIDs, format)
  S->>C: Add(results)
  C-->>S: numbers[1..n]
  S-->>T: KnowledgeHit{citation}
  T-->>M: {results:[{citation, content, ...}]}
  M-->>L: 正文中的 [n]
  L->>C: Snapshot()
  L-->>前端: message.citations（SSE）
  L->>L: 落库 agent_messages.citations / agent_runs.citations
```

采集器的键是「租户 + 文档 ID + 分块序号」——同一文档 ID 可能在调用方租户与 system 租户同时存在，因此租户必须参与区分。已知分块复用原编号，新命中追加，因此后续检索不会打乱已有编号；续跑时用运行现场中的 `citations` 预置采集器，新命中编号与已有引用连续。

模型未调用工具时引用为空；实时 SSE 的 `message.citations` 与落库引用同源，避免「刷新后才出现引用」。

### 7.3 跨轮编号隔离

来源编号只在本轮运行内有效。新提问开始时：

- 历史助手消息正文中的旧 `[n]` 在送入模型前被剥离（代码段内下标除外）；
- 会话滚动摘要中的旧 `[n]` 同样被剥离；
- 历史消息与摘要展示仍保留原文，只有送入模型的副本被清洗。

代码：`internal/domain/ai/agent/gen_input.go` 的 `stripHistoryCitationMarkers` / `stripCitationMarkers`。

### 7.4 前端引用渲染

`AssistantMarkdown` 是全站唯一的助手富文本渲染入口（`web/src/components/ai/AssistantMarkdown.vue`）：

1. 用正则切出围栏代码块与行内代码，代码段内不改写；
2. 在非代码段把 `[n]`（后紧跟 `(` 的既有链接除外）替换为：

   ```text
   [n](/{locale}/ai/document/{documentID}?tenant={tenantName}#zk-cite-n)
   ```

3. 编号越界（当前消息没有第 n 条引用）→ 移除该标注，避免假引用；
4. 引用缺失 `tenantName`（历史消息无法溯源）→ 保持原文，避免死链；
5. 链接统一新窗口打开，并加 `rel="noopener noreferrer"`；
6. 带 `#zk-cite-` 片段的链接追加引用样式与提示文案。

引用来源在消息下方同号展示，正文编号与来源列表一一对应。

### 7.5 文档详情页与系统来源

引用链接打开 `/{locale}/ai/document/{id}?tenant=...`：

- 页面据 `?tenant=` 与当前活动租户是否一致，选择「常规读接口」或「系统只读接口」；
- 前端禁止硬编码 `"system"`，只做租户比较；
- 未启用 AI 时页面直接展示不可用态，不发起详情请求；
- 详情页只读，不在侧边栏导航中登记。

---

## 8. system 租户与四类生成知识

### 8.1 定位

`base.SystemTenant = "system"` 承载「由代码声明、对所有租户公开共享」的数据：

| 分区 | 内容 | 同步命令 |
| --- | --- | --- |
| `generated` | 包注释派生的叙述页 | `zki sync docs` |
| `native_api` | 原生接口目录（用途、入参、出参、示例） | `zki sync apis` |
| `schema` | 已迁移数据表说明 | `zki sync schema` |
| `capability` | 平台能力地图与能力明细 | `zki sync capabilities` |

约束：

- 共享数据只存一份，不按租户复制，避免重复索引与重复消耗 embedding token；
- `system` 必须有真实租户行（由 `002_fixtures.sql` 种子化），`knowledge_documents.tenant_name` 是 `NOT NULL REFERENCES tenants(name)`；
- 检索时 `base.TenantScope` 自动把 `system` 并入调用方租户范围；调用方租户为空时保持「空租户不命中」；
- `system` 不出现在租户列表与用户可访问租户中；
- 对前端以只读方式开放 `/api/v1/ai/doc/system/*`（list / get / chunks），无写方法；
- 禁止删除 system 租户（业务码 1405），避免外键级联清空共享文档。

### 8.2 检索范围

`knowledge_search` 默认不限 `format`，因此可以同时命中人工文档与四类生成分区；模型也可显式限定：

- 查接口用途与字段 → `format=native_api`
- 查数据表 → `format=schema`
- 查平台能力 → `format=capability`
- 查代码叙述页 → `format=generated`

不允许模型用 `format=markdown/pdf/docx/txt` 限定人工导入格式——工具侧 `knowledgeSearchFormat` 直接拒绝非法取值，避免绕过检索范围约定。

### 8.3 接口目录的检索可读性设计

`native_api` 文档不是简单把结构体打印出来，而是为分块检索做了专门约束：

- 段落顺序固定：用途 / 请求 / 请求示例 / 请求头入参 / 入参 / 响应头出参 / 出参 / 响应示例；
- 四类结构体节各自自包含：同一类型在每节内重复定义一次，跨节不共享，保证单块可读；
- 每节渲染为「顶层字段表 + 具名嵌套类型子节」，字段路径对切片追加 `[]`、对 map 追加 `{}`；
- 枚举列内联全部取值；
- 字段表按 480 rune 预算切分（重复表头），示例按顶层字段边界切分为独立合法 JSON，单块不超过 480 rune；
- 示例生成逐字节确定，保证内容摘要稳定，不会每次同步都判定「内容已变更」而全量重嵌入。

按预算切分的目的是让单个分块即可读到完整结构；个别顶层 key 包裹巨型嵌套数组的示例无法在示例层继续拆分，这类示例仍依赖模型多取几块。

---

## 9. 参数体系与默认值

参数注册表在 `internal/domain/ai/config/params.go`，出厂值由 `002_fixtures.sql` 注入。与 RAG 直接相关的参数：

| 参数 | 默认值 | 作用 | 影响 |
| --- | --- | --- | --- |
| `chunking.mode` | `structural` | 切片模式 | `structural` / `recursive` / `semantic`，每次索引读取 |
| `chunking.sizeTokens` | 512 | 单块 token 预算上限 | 越小召回越细，上下文越碎；超长按句界拆分 |
| `chunking.overlapTokens` | 64 | 接缝重叠 token 数 | 只作用于因预算被切开的接缝，须小于 `sizeTokens` |
| `chunking.minSizeTokens` | 256 | 单块 token 预算下限 | 过短块合并不丢弃，须不大于 `sizeTokens` |
| `chunking.semanticWindowTokens` | 2048 | 语义模式单次模型调用的窗口预算 | 须大于 `sizeTokens` |
| `chunking.semanticSystemPrompt` | fixture | 语义模式的断点提示词 | 要求只输出 `{"breakpoints":[int...]}`（rune 偏移） |
| `retrieval.maxTopK` | 10 | 注入上下文的检索命中条数上限 | 自适应开启时是 CAR 动态条数的上限；关闭时是固定条数 |
| `retrieval.adaptiveTopK` | true | 是否按候选分数分布自适应决定条数（CAR） | 出厂开启；允许收敛到 0 条（判定无相关切片） |
| `retrieval.adaptiveScoreRatio` | 0.8 | CAR 相对分数阈值 | 簇间断层不足时保留不低于「最高分 × 本值」的候选 |
| `retrieval.adaptiveMinClusterGap` | 0.5 | CAR 判定分数断层的簇间相对中心差下限 | 调高走回落分支更多，调低直接取高簇条数 |
| `retrieval.candidates` | 30 | 每路召回与重排候选数 | 越大召回越全，重排成本越高 |
| `retrieval.fusion` | `rrf` | 融合策略 | `rrf` / `weighted` |
| `retrieval.fineRerank` | false | 融合后是否再走 flash 档位 LLM 精排 | 出厂关闭；开启以各路入选项并集作为精排输入 |
| `retrieval.weightVector` | 0.6 | 加权融合向量权重 | 仅 `weighted` 生效 |
| `retrieval.weightKeyword` | 0.4 | 加权融合关键词权重 | 仅 `weighted` 生效 |
| `retrieval.rerankSnippetLimit` | 500 | 重排候选单条截断 | 越低越省 token，越可能丢细节 |
| `retrieval.rerankTemperature` | 0.2 | 重排温度 | 越低排序越稳定 |
| `retrieval.minRelevanceScore` | 0 | 最终结果相关度阈值 | 0 关闭；低于阈值的命中被丢弃，整批丢弃时结果集标记 `lowConfidence`；按融合分过滤，与向量相似度下限相互独立 |
| `retrieval.minVectorSimilarity` | 0.47 | 向量路最高分的相似度下限 | 0 关闭；低于该值只标记 `lowConfidence`、不丢弃结果；绝对量级，换 embedding 模型需重新定标 |
| `retrieval.keywordWindow` | 4 | 关键词严格层窗口二元组数（2–8） | 窗口内允许漏一个二元组；只影响查询串构造，不改索引 |
| `retrieval.keywordRelaxed` | true | 关键词是否启用宽松召回层 | false 时只用严格层过滤与排序（召回更窄，对照与回滚开关） |
| `retrieval.keywordScanLimit` | 1000 | 关键词路参与排序的命中行数上限（0–100000） | 超过上限即放弃该路（精确或放弃，不做近似取样）；上限之内对全部命中行精确排序 |
| `retrieval.keywordTimeoutMs` | 300 | 关键词路语句超时（毫秒，0 关闭） | 超时放弃该路并降级为其余路径，记 `knowledge.keyword.timeout_total` |
| `retrieval.queryRewriteEnabled` | false | 检索前是否用 flash 档位改写查询并做多查询融合 | 出厂关闭；关闭时不发起任何模型调用，检索口径与未引入该能力时一致 |
| `retrieval.queryRewriteVariants` | 2 | 查询变体上限（1–4，含原查询） | 原查询恒为第一条；变体越多召回越广，检索与模型成本越高 |
| `retrieval.queryRewriteSystemPrompt` | fixture | 查询改写的系统提示词 | 必须要求只输出 JSON 字符串数组，不得输出解释 |
| `retrieval.queryRewriteTemperature` | 0 | 查询改写温度（0–2） | 越低越稳定 |
| `retrieval.queryRewriteTimeoutMs` | 1500 | 查询改写超时（毫秒，0 关闭） | 超时回落原查询并记 `knowledge.rewrite.fallback_total`，检索不失败 |
| `context.toolResultReserveTokens` | 20480 | 单回合工具结果预留（注入预算来源） | 单次注入取其 1/2；小窗口档位收敛为可用空间的一半 |
| `context.toolResultTrimBytes` | 32768 | 工具结果注入模型前字节上限 | 超限结构化裁剪，保留 JSON 骨架与 `truncated` 标记 |
| `eval.snippetLimit` | 500 | dry-run 评估中的分块截断 | 与注入口径一致，无豁免 |
| `eval.reverseQuestionCount` | 3 | 反推问题条数 | 影响答案相关度计算 |

启动期强校验（`config.DecodeSettings`，启动与参数写入前各执行一次）：

- 融合权重均非负且不同时为零；
- `context.toolResultTrimBytes` 为正；
- `chunking.overlapTokens < chunking.sizeTokens`、`chunking.minSizeTokens <= chunking.sizeTokens`、`chunking.semanticWindowTokens > chunking.sizeTokens`。

参数读取器不持有出厂值：取不到值即 panic，属于数据未种子化的异常状态（`migrate up` 未执行）。

### 9.1 换 embedding 模型后的阈值重标定

余弦相似度是绝对量级，`retrieval.minVectorSimilarity` 的数值只对当前 embedding 模型成立：换模型后同一对文本的相似度会整体平移，沿用旧值要么整批标记低置信度（生成阶段对每轮都提示「没有可用依据」），要么从不标记（噪声照常上送）。重标由独立命令完成，不改 `zki sync embeddings` 的流程：

1. 先按新模型重建索引：维度变化时 `zki sync embedding-dimensions`，再 `zki sync embeddings --tenant <租户>`；
2. `zki benchmark rag calibrate --tenant <租户>` 只读标定，输出推荐阈值、正负样本分位、自命中率、标记率与误标率，`--out` 可落盘留档；
3. 确认数值合理后加 `--apply` 写回 `agent_params` 并经配置变更总线广播，运行中的副本立即生效；也可在前端参数页手工填入同一数值；
4. 用 `zki benchmark rag e2e` 复核 `lowConfidenceRate` 与 `noiseFlagFalseAlarmRate` 是否回到基线附近（阈值只影响标记，不影响召回与排序）。

标定口径：正样本是从该租户按分块主键哈希序抽出的分块，用「标题 + 正文前缀 200 rune」作查询（top1 应落在来源分块，否则说明索引与当前模型不同源，应先修索引而不是调阈值）；负样本是其他租户的分块正文（系统租户的生成知识对所有租户可见，不作负样本），库内没有其他租户时回退内置无关问句（报告标 `negativeFromBuiltin`，此时结果只在该语料主题明确时可信）；推荐阈值取正样本 P10 与负样本 P95 的中点，正样本 P10 不高于负样本 P95 时判定分布重叠、命令不给值。`--labeled` 改为在有标注数据集上按 qrels 扫描 0.10–0.90（步长 0.01），取「零相关召回 ≥ 0.6 且误标率 ≤ 0.15」的最小阈值，用于校核出厂值。

---

## 10. 检索试运行与评估

### 10.1 接口与阶段

`POST /api/v1/ai/retrieval/dry-run` 是 SSE 流式接口，入参可覆盖 `docIDs / topK / candidates / fusion / weights`，**不支持** `format`；`POST /api/v1/ai/retrieval/options` 返回默认参数供对话框预填。

```mermaid
flowchart LR
  R["检索 Retrieve"] --> A["生成回答 eval.answerSystemPrompt"]
  R --> J["分块相关性判定 eval.chunkRelevanceSystemPrompt"]
  A --> C["声明抽取与忠实度判定 eval.claimsSystemPrompt"]
  A --> Q["反推问题 eval.reverseQuestionsSystemPrompt"]
  C --> S["改进建议 eval.suggestionsSystemPrompt"]
  Q --> S
```

评估图（`internal/domain/ai/knowledge/eval_graph.go`）用 eino 图编排：`prepare` 之后进入并行组 1（回答生成与分块判定），扇入后进入并行组 2（声明判定与反推问题），再扇入到改进建议，最后 `finalize` 汇合指标与警告。

- 单步失败不中断整体：记录 `warnings` 并把对应指标置 0；
- 每个阶段经 SSE 上报 `start / done / failed`，并实时透传模型增量（`delta`）；
- 客户端断开（上报写失败）时立即短路后续阶段；
- 结果包含检索耗时、每阶段调用明细、总耗时与 token 汇总；
- 改进建议阶段引用本次实际生效的参数（与正式检索同一套归一化结果）与请求语言标签。

### 10.2 四项指标

| 指标 | 公式 | 含义 |
| --- | --- | --- |
| Context Precision | 按检索顺序，相关位置上的 `precision@k` 平均值 | 相关分块是否排在前面 |
| Faithfulness | `supported 声明数 / 声明总数` | 回答是否由上下文支撑 |
| Answer Relevance | `mean(cosine(query, 反推问题))` | 回答是否回答了原问题 |
| Context Utilization | `|相关分块 ∩ 被 supported 声明引用的分块| / |相关分块|` | 相关上下文是否被真正使用 |

代码：`internal/domain/ai/knowledge/quality.go`。四项均归一到 0..1，1 最优；模型返回的 `score` 被钳制到 0..1，越界 `index` 被丢弃。

### 10.3 dry-run 与正式对话的区别

| 维度 | 正式对话 | dry-run |
| --- | --- | --- |
| 检索触发 | 模型经 `knowledge_search` 按需调用 | 直接调用 `Retriever.Retrieve` |
| 查询改写 | 模型可自行改写、多次调用 | 单次固定查询 |
| 引用编号 | 采集器分配 | 不分配引用 |
| 生成输入 | 系统提示 + 历史 + 记忆 + 技能 | 仅「查询 + 分块」 |
| 目的 | 回答用户 | 评估检索与生成质量、给调参建议 |

dry-run 刻意不走工具编排，保持「确定性检索 → 生成 → 评估」链路，用于评估 RAG 本身。

---

## 11. 前端页面

知识库页 `web/src/pages/[language]/ai/knowledge.vue` 分「当前租户」（可写：筛选、列设置、新建、上传、批量删除、重新索引 / 解析、下载原件）与「系统知识库（只读）」两个 tab；系统视图隐藏全部写操作与批量选择，状态列按 `pending/parsing/ready/failed` 着色。检索试运行对话框可展开 topK / candidates / fusion / weights，并展示阶段进度、四项指标、分块清单与改进建议；分块明细展示生效切片模式与 token 预算（`chunkSize` / `chunkOverlap` / `chunkMinSize` / `chunkMode`），逐块展示标题路径、字符数、行数、结构类型与索引摘要（`ChunkOverviewSummary` 的 `Indexed` / `Stale`）。引用跳转页见 7.5。

---

## 12. 接口清单

| 方法 | 路径 | 作用 | 备注 |
| --- | --- | --- | --- |
| POST | `/api/v1/ai/doc/list` | 当前租户文档列表 | 搜索基座，分页 / 排序 / 时间过滤 |
| POST | `/api/v1/ai/doc/create` | 手工创建文档 | 同步索引 |
| POST | `/api/v1/ai/doc/upload` | 上传导入 | multipart，投递解析任务 |
| POST | `/api/v1/ai/doc/:id/get` | 文档详情 | 租户内 |
| POST | `/api/v1/ai/doc/:id/update` | 更新标题 / 正文 | 导入文档正文只读 |
| POST | `/api/v1/ai/doc/delete` | 批量删除 | 删除分块 + 文档 + S3 原件 |
| POST | `/api/v1/ai/doc/:id/reindex` | 重新索引 / 重新解析 | 导入文档异步，手写文档同步 |
| POST | `/api/v1/ai/doc/:id/chunks` | 分块明细与索引摘要 | 不依赖 AI 是否启用 |
| POST | `/api/v1/ai/doc/:id/download` | 下载原件 | 二进制流 |
| POST | `/api/v1/ai/doc/system/list` | 系统知识库列表 | 只读，恒 `system` |
| POST | `/api/v1/ai/doc/system/:id/get` | 系统文档详情 | 只读 |
| POST | `/api/v1/ai/doc/system/:id/chunks` | 系统文档分块 | 只读 |
| POST | `/api/v1/ai/retrieval/dry-run` | 检索试运行 | SSE 流式 |

路由与能力声明：`internal/adapter/http/views/ai/register.go`。

---

## 13. 关键不变量

1. **租户不可由模型改变**：租户与 `DocIDs` 只来自回合上下文，工具 schema 不暴露。
2. **`tenantName` 全链路不丢**：检索 SQL → eino `MetaData` → SSE `message.citations` → 消息落库 → 前端跳转。
3. **引用编号由采集器分配**：模型不得自行编号；编号按轮次隔离，历史旧标注在送入模型前剥离。
4. **融合 → 去重 → 截断 → 重排的顺序不可交换**：否则重复命中挤占候选名额。
5. **注入按预算整块装填、不做单条截断**：工具与评估两侧共用同一渲染函数，装不下的条目整条不注入并提示模型。
6. **索引替换必须原子**：单事务内先删旧分块再插新分块。
7. **生成分区同步只读写自身分区**：标题为稳定键，正文未变零写入。
8. **共享知识只存 system 一份**：不得按租户复制。
9. **维度变更必须先解绑 embedding 档位**：`sync embedding-dimensions` 会清空整表。
10. **工具结果裁剪不得破坏 JSON**：结构化裁剪恒输出合法 JSON，量级校验保证不因预算过小退化为占位对象。
11. **向量化与全文检索不共用同一个输入**：向量化用「标题路径 + 正文」原文，`search` 列用该原文经 `textsearch.IndexText` 得到的词元串——词元串会污染向量语义，原文直接进 `tsvector` 则中文整段成为单个 lexeme 而恒不命中。
12. **低置信度以绝对阈值为主、分布判据只兜底**：向量路按 `retrieval.minVectorSimilarity` 比较最高分（只标记不丢弃），关键词单路按 2σ 分数分布判据兜底；结果为空同样标记。`lowConfidence` 只由检索器判定，工具层仅在无命中时沿用同一语义，不得另行改写。

---

## 14. 失败模式与降级

| 失败点 | 行为 | 是否影响主流程 |
| --- | --- | --- |
| 向量路 SQL 失败 | `Retrieve` 返回错误 | 是 |
| 关键词路 SQL 失败 | `Retrieve` 返回错误 | 是 |
| 重排调用失败 / 解析失败 / 无有效序号 | 降级为融合排序前 topK | 否 |
| 重排档位（flash）未绑定 | 返回错误 | 是 |
| 使用统计回写失败 | 告警，丢弃统计 | 否 |
| 解析任务失败 / panic | 状态置 `failed` + `parse_error` | 导入文档不可用 |
| 文件头与格式不符 | 解析失败并收敛 `failed` | 是 |
| AI 未启用时创建文档 | 文档保留，`chunk_count=0`，返回 400 | 可稍后重建索引 |
| AI 未启用时 `zki sync` | 本地化错误终止，不触碰数据 | 是 |
| dry-run 某阶段失败 | 记录 `warnings`，指标置 0 | 否 |
| dry-run 客户端断开 | 短路后续阶段并返回错误 | 是（该次 dry-run） |
| 生成分区同步中途失败 | 返回错误，已处理条目不回滚，下次继续收敛 | 部分生效 |

### 14.1 运维常见故障

| 现象 | 可能原因 | 排查 |
| --- | --- | --- |
| 检索报错「flash 档位未绑定」 | 未绑定 flash | 检查档位绑定 |
| 检索结果为空 | 文档未索引 / 租户不匹配 / `format` 限定错 | 查 `chunk_count`、`status`、`format` |
| 引用编号与来源对不上 | 模型自行编号 / 历史编号未剥离 | 检查系统提示与 `stripCitationMarkers` |
| 导入文档一直 `parsing` | worker 未消费 / 解析超时 / panic 未收敛 | 查队列、worker 日志、`parse_error` |
| 分块明细 `stale=true` | 索引失败导致 `hash` 落后 | 重新索引 |
| 仅关键词路搜不到中文 | 查询只含虚词（关键词路被跳过）/ 用词差异（bigram 只匹配字形）/ 分块 `search` 列未写入 | 用词差异走向量路；查索引日志与 `stale` 后重建索引 |

---

## 15. 源码索引

| 主题 | 文件 |
| --- | --- |
| 检索主流程、召回 SQL 与工具侧检索适配（`Searcher`） | `internal/domain/ai/knowledge/retriever.go` |
| 引用采集 | `internal/domain/ai/knowledge/collector.go` |
| 索引写入 | `internal/domain/ai/knowledge/index.go` |
| 分块概览 | `internal/domain/ai/knowledge/overview.go` |
| 生成文档同步 | `internal/domain/ai/knowledge/generated_docs.go` |
| 使用统计 | `internal/domain/ai/knowledge/retriever.go`（`TouchUsage`）、`usage.go` |
| dry-run 与评估编排 | `internal/domain/ai/knowledge/dryrun.go`、`eval_graph.go` |
| 评估指标 | `internal/domain/ai/knowledge/quality.go` |
| 融合 / 去重 / 排序 / 向量转换 | `internal/domain/ai/retrieval/retrieval.go` |
| 文本截断 | `internal/domain/ai/contract/text.go` |
| 内置工具 | `internal/domain/ai/tools/knowledge.go` |
| 参数注册表 | `internal/domain/ai/config/params.go` |
| 出厂参数 | `internal/migrations/core/002_fixtures.sql` |
| 入库清洗 | `internal/pkg/docclean/docclean.go`、`markdown.go`、`pdf.go` |
| 切片器（三种模式） | `internal/pkg/llm/chunker.go`（structural）、`chunker_recursive.go`、`chunker_semantic.go` |
| 切片来源画像与分隔符层级 | `internal/pkg/llm/separators.go` |
| token 估算与预算切分 | `internal/pkg/llm/tokenizer.go`、`budget.go` |
| 清洗与切片质量回归 | `internal/tooling/benchmark/chunking/`（合并后的基准包：`testdata/golden/corpus` 与 `baseline.json` 承载质量回归，`testdata/golden/*.json` 与 `testdata/{zh-keyword,beir-smoke}` 承载外部数据集基准） |
| 外部数据集基准命令 | `internal/tooling/benchmark/chunking/`（`zki benchmark chunking offline` / `chunking online`；离线黄金基线 `testdata/golden/scifact-medium.json` 与门禁基线 `testdata/golden/zh-keyword-offline.json`，在线分路基线 `internal/tooling/benchmark/chunking/testdata/golden/zh-keyword/{keyword,vector,hybrid}.json`，中文专名集 `testdata/zh-keyword/`） |
| 黄金基准回归 | `scripts/check.sh bench`（`scripts/ci.sh` 串联）：固定 medium 规模，逐项比较质量回归、离线确定性、抓包吞吐、scifact 离线、在线三路与 RAG 端到端；指标低于基线容差或硬门槛未达 1 即失败，缺环境时按需跳过 |
| 基准报告汇总 | `internal/tooling/benchmark/report/`（`zki benchmark report <json...> --out report.html`：读取各基准命令 `--out` 的 JSON，按「索引与切片 → 检索分路 → 融合 → 重排 → 改写 → 自适应条数 → 注入载荷 → 答案 → 成本 → 性能 → 稳定性」环节渲染单文件 HTML，内联 SVG 图表与门禁差异，未评测环节显式标注；纯文件输入，可离线重渲染） |
| RAG 端到端与基准臂 | `internal/tooling/benchmark/rag/`（`zki benchmark rag e2e` 单口径质量 / 成本 / 性能；`zki benchmark rag arms --dimension rerank\|adaptive\|rewrite\|paths` 逐臂对照（`adaptive` 为 off / on / fixed 三臂，`paths` 跑关键词单路 / 向量单路 / 混合三臂并输出跨路归因）；质量指标按每查询实际注入的条目计算；基线与口径指纹落在 `testdata/golden/<数据集>/`） |
| 文档转换 | `internal/pkg/docconv/docconv.go` |
| 数据模型 | `internal/models/ai/document.go` |
| 表结构 | `internal/migrations/core/001_init.sql` |
| 文档接口 | `internal/adapter/http/views/ai/knowledge.go` |
| dry-run 接口 | `internal/adapter/http/views/ai/dryrun.go` |
| 路由注册 | `internal/adapter/http/views/ai/register.go` |
| 解析任务 | `internal/adapter/worker/handlers/knowledge/parse.go` |
| 回合编排 | `internal/domain/ai/turns/loop.go`（`genericSessionLoop` 的方法、输入选择与轮次绑定辅助） |
| 系统提示与历史清洗 | `internal/domain/ai/agent/prompt.go`、`gen_input.go` |
| 同步命令 | `internal/cmd/sync.go` |
| 维度治理 | `internal/domain/ai/llmaccess/schema.go`、`embedding_compat.go` |
| 租户作用域 | `internal/pkg/base/tenant.go` |
| 前端引用渲染 | `web/src/components/ai/AssistantMarkdown.vue` |
| 知识库页面 | `web/src/pages/[language]/ai/knowledge.vue` |
| 文档详情页 | `web/src/pages/[language]/ai/document/[id].vue` |
