# 流量数据模型与查询体系

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/models/network`、`internal/models/api`、`internal/migrations/raw/001_init.sql`、`internal/migrations/core/001_init.sql`、`internal/adapter/http/views/search.toml`、`internal/pkg/utils/search.go`

面向：需要写流量查询接口、评估查询耗时、或排查「查不到 / 查得慢」的后端与前端研发。
> 目标：读完能回答——流量数据落在哪两个库、表之间靠什么关联、两张写链路各自产出什么、搜索基座允许哪些字段排序/过滤/投影、为什么有的查询很快有的必然扫全表、数据什么时候被删掉。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/go-platform.md` 的「采集与流量」「列表字段投影」「列表关键词检索与安全边界」小节为准。采集侧如何产出这些数据见 `docs/curated/explanation/capture-pipeline.md`。

---

## 1. 结论摘要

1. **两个库分工明确**。明细与聚合放 ClickHouse raw 库（高写入、按时间分区、TTL 自动过期），API 树 head 快照与采集器元数据放 PostgreSQL core 库（需要事务替换与点查）。
2. **一帧拆成多层多行**。一次导入把同一个数据包同时写入链路层、网络层、传输层对应表，同一份载荷在多层表中重复出现，用 `session_id` + `trace_id` + `tcp_stream_id` 串联。
3. **写链路有两条且串行依赖**。第一条是 pcap 导入（S3 → 逐层表），第二条是组包（逐层表 → `http_transports` / `http2_transports` / `network_stacks`）；第二条不解析原始包，只从逐层表里按 `created_at` 水位增量轮询。
4. **租户过滤恒为 AND**。所有流量接口的租户条件由 `X-Tenant` 中间件注入并固定在 builder 上，`filterBy` 与关键词 OR 组只能在其之上 AND 追加，任何请求参数都无法放宽。
5. **时间范围是硬约束**。流量列表的 `createdAtFrom` / `createdAtTo` 是必填绑定，用于 `created_at` 分区裁剪；`timestamp`（采集时间）可选的比较条件不能替代它。
6. **总数与数据分两条查询**。ClickHouse 接口先跑轻量 `COUNT`，再跑带投影与 `LIMIT` 的数据查询，避免 `COUNT(*) OVER()` 在 LIMIT 前物化全部命中行的宽列。
7. **字段投影是白名单驱动的**。请求 `fields` 与 `search.toml` 的 `selectFields` 求交，未命中的列根本不会被 `SELECT`；列表 Out 的每个 JSON 键都必须在白名单里，由完整性测试双向比对兜底。
8. **可排序字段极少**。逐包与传输列表只有 `timestamp` 一个排序字段（默认倒序），堆栈列表是 `timestamp` + `seq` 双键升序（还原帧序）；它们都是 MergeTree 排序键的前缀，可按序读并在 `LIMIT` 后早停，其余字段排序都得先把命中集读出再排。
9. **关键词检索是 `LIKE`**。流量列走的是 `LIKE`/`ILIKE` 包含匹配，没有倒排索引；`fts` 动作只适用于 `tsvector` 列（知识库分块），流量表不使用。
10. **删除只有 TTL**。流量明细没有按行删除接口，只能等分区 TTL 到期；批量删除只存在于采集器元数据这类 core 库资源。

一句话概括查询链路：**必填入库时间范围把扫描裁剪到少量分区，排序字段命中排序键换来 LIMIT 早停，投影白名单决定实际读多少列，租户与过滤条件以 AND 叠加；离开这三件事中任意一件，查询就会退化为宽范围扫描。**

---

## 2. 范围与边界

| 属于本文 | 不属于本文 |
| --- | --- |
| 流量/HTTP/HTTP2/API 树的存储模型、分区、索引、TTL | 采集端抓包、分片上传、TLS 解密 |
| 两条写链路的阶段与批次语义 | TCP 重组算法与协议检测器实现 |
| 列表查询基座的字段约束与 SQL 形状 | 前端表格组件与列渲染 |
| 查询性能边界与慢查询成因 | 标签引擎规则求值、API 识别算法 |

一处容易误解的边界：`api-tree/children` 读的是 **PostgreSQL** 的 `http_api_nodes_head`，而 `api-meta/list` 读的也是 PostgreSQL 的 `http_api_meta_head`；只有 `http_transports` / `http2_transports` 上的 `api_id` / `api` / `api_batch` 列与它们对应。因此「按 API 反查流量」是「先用 core 库拿到 `api_id`，再用 raw 库按 `api` 列过滤」的两段查询，不是单库 JOIN。

---

## 3. 总体架构

```mermaid
flowchart LR
  subgraph Raw["ClickHouse raw 库"]
    PKT["packet_* 逐层表<br/>11 张"]
    TR["http_transports"]
    H2["http2_transports"]
    STK["network_stacks"]
    TS["tag_summings"]
    DS["dimension_summings"]
    AM["http_api_meta / nodes<br/>小时批次"]
    OM["otel_metric_points"]
  end

  subgraph Core["PostgreSQL core 库"]
    CAP[("capturers")]
    MH[("http_api_meta_head")]
    NH[("http_api_nodes_head")]
  end

  S3[("S3 body/ 前缀")]
  WK1["pcap 导入 BatchHandler"]
  WK2["flow 组包处理器"]
  APIT["apitree 学习任务"]
  UI["/api/v1/traffic/*"]

  WK1 -->|逐层写入| PKT
  PKT -->|水位轮询| WK2
  WK2 -->|批量写入| TR
  WK2 --> H2
  WK2 --> STK
  APIT -->|小时批次| AM
  APIT -->|事务替换| MH
  APIT -->|事务替换| NH
  TR -->|物化视图| TS
  H2 -->|物化视图| TS
  TS -->|物化视图| DS
  TR -->|body 落对象| S3
  UI --> Raw
  UI --> Core
```

这张图说明数据的**单向流动性**：pcap 导入只写逐层表；组包只读逐层表、只写三类结果表；聚合表由物化视图在写入时自动派生，没有任何应用侧回填任务；API 树的 head 快照由独立的小时级学习任务生成，与流量明细没有写入依赖。

组件职责：

| 组件 | 职责 | 关键位置 |
| --- | --- | --- |
| 逐层模型 | 一帧的多层结构化表示与表名声明 | `internal/models/network`（`table_name.go` 集中声明） |
| API 树模型 | 小时批次与 head 快照两套表结构 | `internal/models/api/http.go`、`internal/models/api/table_name.go` |
| 导入处理器 | S3 拉取 → 解密解压 → pcap 解析 → 分层写入 | `internal/adapter/worker/handlers/pcap` |
| 组包处理器 | 水位轮询 → TCP 重组 → 标签 / API 识别 → 批量落库 | `internal/adapter/worker/processors/flow` |
| 搜索基座 | 过滤 / 关键词 / 排序 / 分页 / 投影的 SQL 构造 | `internal/pkg/utils/search.go` |
| 视图声明 | 每个 ListGet 的可排序、可过滤、可投影字段 | `internal/adapter/http/views/search.toml` |
| 流量视图 | 列表、详情、堆栈、API 聚合、维度、指纹、API 树接口 | `internal/adapter/http/views/traffic` |

---

## 4. 核心存储模型

### 4.1 表关系

```mermaid
erDiagram
  packet_ipv4_tcps ||--o{ http_transports : "tcp_stream_id"
  packet_ipv6_tcps ||--o{ http_transports : "tcp_stream_id"
  http_transports ||--o{ network_stacks : "trace_id"
  http2_transports ||--o{ network_stacks : "trace_id"
  http_transports ||--o{ tag_summings : "物化视图"
  http2_transports ||--o{ tag_summings : "物化视图"
  tag_summings ||--o{ dimension_summings : "物化视图"
  http_api_meta_head ||--o{ http_transports : "api / api_id"
  http_api_nodes_head ||--o{ http_api_meta_head : "api 路径模板"
```

图说明：`tcp_stream_id` 是 TCP 连接级的稳定标识（`FixedString(16)`），逐包表与传输表共用；`trace_id` 是「一次会话内某条流的跟踪标识」，把传输行与它的网络堆栈行绑在一起。标签与维度聚合不是外键关系，而是 ClickHouse 物化视图在插入时自动派生出的冗余统计表。

### 4.2 逐层明细表（raw 库）

11 张 `packet_*` 表结构同构，差异只在链路层/网络层字段与排序键：

| 表 | 一层含义 | 排序键主体 |
| --- | --- | --- |
| `packet_ethernets` | 以太网帧 | `(tenant, capture, version, session_id, src/dst MAC, eth_type, timestamp)` |
| `packet_linux_slls` / `packet_linux_sll2s` | Linux 抓包伪链路 | 同上，末项换 `link_type` / `sll*` 字段 |
| `packet_ppps` / `packet_dot11s` | PPP / 802.11 | 同上，末项换 `ppp_type` / `dot11_*` |
| `packet_ipv4` / `packet_ipv6` | 网络层 | `(tenant, capture, version, session_id, link_type, src, dst, ip_protocol, timestamp)` |
| `packet_ipv4_tcps` / `packet_ipv6_tcps` | 传输层 | `(timestamp, tenant, link_type, tcp_stream_id, ip_protocol, tcp_seq)` |
| `packet_ipv4_udps` / `packet_ipv6_udps` | 传输层 | 同构，按 UDP 字段 |

共同列：`id`（行 UUID）、`tenant` / `capture` / `version` / `session_id`（归属四元组）、`timestamp`（采集时间）、`created_at`（入库时间）、`truncated`、`capture_length`、`layer_stack`、`link_1..16`（链路槽位）、`payload`。

> 注意 TCP 表的排序键以 `timestamp` 打头，其余表以 `tenant` 打头。这不是笔误：TCP 表服务于「按时间顺序重组一条流」，而其他表服务于「按归属四元组取一次会话的包」。

### 4.3 结果表（raw 库）

| 表 | 粒度 | 关键列 |
| --- | --- | --- |
| `http_transports` | 一次 HTTP 请求/响应事务 | `tcp_stream_id`、`stream_index`、`method`、`url`、`host`、`path`、`rsp_status_code`、`*_duration_ms`、`req_body`/`rsp_body`（S3 键）、`*_body_hash`（HMAC）、`api`/`api_id`/`api_confidence`/`api_batch`、`tags`、`tag_rules`、`fp_*` |
| `http2_transports` | 一条 HTTP/2 流 | `tcp_stream_id`、`stream_id`、`parent_stream_id`、`is_push`、`:method`/`:scheme`/`:authority`/`:path` 派生列、`req_headers`/`rsp_headers`（加密）、`frame_count`、`ttfb_ms`、`goaway_*` |
| `network_stacks` | 一个协议层帧 | `trace_id`、`cli_2_srv`、`top_proto`、`proto`、`level`、`seq`、`payload_start_offset`/`payload_end_offset`、`headers` |

变长与敏感内容的下沉规则：

- **请求/响应体**存 S3，表里只留对象键 `req_body` / `rsp_body` 与真实长度、HMAC-SHA256 摘要；摘要带密钥，可做等值比对而不落明文摘要。
- **敏感头**（`Authorization`、`Cookie`、`Set-Cookie`、WebSocket Key 等）以 `serializer.Crypto` 加密列存储，接口返回 base64 密文，明文经 `/api/v1/plaintext/crypto` 查看。
- **宽表未覆盖的头**进 `req_extra_headers` / `rsp_extra_headers`（加密 JSON），避免为了长尾头字段无限加列。
- **HTTP/2 头**整体以「有序 `[name, value]` 数组」的 JSON 加密存储，保留顺序与重复项，而不是拆成 100+ 个宽列。

### 4.4 聚合表（raw 库）

| 表 | 引擎 | 粒度 | 派生方式 |
| --- | --- | --- | --- |
| `tag_summings` | `SummingMergeTree` | 租户 + 分钟 + 模型 + 维度 + 维度值 + 标签组 | `http_transports_2_tag_summings_mv`、`http2_transports_2_tag_summings_mv` |
| `dimension_summings` | `AggregatingMergeTree` | 租户 + 模型 + 维度 + 维度值 + 天 | `tag_summings_2_dimension_summings_mv` |
| `otel_metric_points` | `MergeTree` | 租户 + 指标名 + 时间点 | 内置 ClickHouse 指标导出器写入 |
| `http_api_meta` / `http_api_nodes` | `MergeTree` | 小时批次 | apitree 学习任务（历史批次，24h TTL） |

`tag_summings` 的 `ids Array(UUID)` 保留每个聚合组下的原始 `http_transports.id`，merge 时拼接，用于从聚合下钻回原始行；这是「聚合可溯源」与「行体积」之间的取舍——标签基数越大，该列越长。

### 4.5 API 树（core 库）

`http_api_nodes_head` 与 `http_api_meta_head` 只保留最新一份完整快照：

| 表 | 关键列 | 索引 |
| --- | --- | --- |
| `http_api_nodes_head` | `batch`、`tenant`、`id`、`parent`、`sequence`（前序）、`n_type`、`v_type`、`key`、`depth`、`childs_count`、`hits`、`variants`（位图 BYTEA）、`childs_*` 统计 | `(tenant, parent, sequence)`、`(n_type, key)`、`(sequence)`、`(batch)` |
| `http_api_meta_head` | `batch`、`tenant`、`protocol`、`id`、`method`、`api`、`hits`、`status_codes`（JSONB） | `(tenant, protocol, id)` 唯一、`(api)`、`(batch)` |

设计要点：

- `tenant` 冗余在每一行（根节点为空串），使租户隔离与子节点查询都是等值过滤，无需沿 `parent` 链回溯。
- `childs_count` 在快照写入时固化，子节点查询不需要 `EXISTS` 或二次回填。
- 写入用「staging 表 + 一个只含 `ALTER TABLE RENAME` 的短事务」替换，读方最多被阻塞毫秒级；staging 随后清空，避免 dead tuple 堆积。
- `protocol` 进入唯一键：同一路径模板在 `http1` 与 `http2` 下各占一行，命中与状态码不混合。

---

## 5. 两条写链路

### 5.1 pcap 导入（S3 → 逐层表）

```mermaid
sequenceDiagram
  participant Q as asynq
  participant H as pcapHandler
  participant S3 as S3
  participant B as BatchHandler
  participant RAW as raw 库

  Q->>H: network:pcapimport
  H->>B: BatchHandler(100000, 1s)
  B->>S3: GetObject + ETag 校验
  B->>B: AES 解密 + zstd 解压
  B->>B: pcap 解析 → PcapItem
  B->>B: PacketModelBuilder → 分层模型
  B->>B: SYN 包补被动指纹
  B->>RAW: 11 类模型并发 Create
```

批次语义：提取上限 100,000 条、刷新间隔 1s；任一阶段出错取消整条流水线，但已提取的数据在缓冲冲刷后仍会加载完成（「已提取不丢」）。单个数据包只要有一层能建模就至少写一行；建不出模型时只打调试日志并跳过该包。

### 5.2 组包（逐层表 → 结果表）

```mermaid
flowchart LR
  P["Poll 水位区间<br/>created_at in (prev, cur)"] --> V{"vnode 分片"}
  V -->|"intHash64(tcp_stream_id) % N"| R["routerStage<br/>TCP 重组"]
  R --> T["tagStage<br/>标签求值"]
  T --> A["apiStage<br/>API 识别"]
  A --> B["Buffer<br/>batchSize / flushInterval"]
  B --> L["loadBatch<br/>http / http2 / stack 并发写"]
```

关键机制：

| 机制 | 取值 / 行为 |
| --- | --- |
| 水位字段 | `created_at`（入库时间），必须与查询过滤字段一致，否则重复或遗漏 |
| 分片分配 | `intHash64(tcp_stream_id) % vNodeCount` 命中本节点虚拟节点集合，默认 `vNodeCount=128` |
| 警戒偏移 | `pollOffset`（默认 5m），避免查询到仍在写入的数据 |
| 重放窗口 | `replayWindow`（默认 5m），用于回放旧数据 |
| 聚合阈值 | `batchSize`（默认 1000）、`flushInterval`（默认 1m） |
| 重组上限 | `maxReassemblerSize`（默认 1024 条并发流）、`maxOutOrderPacketSize`（默认 256 个乱序包）、`noticeTimeout`（默认 30s） |
| 背压 | 阻塞式：Router 或 Load 变慢时上游 Poll 同步退避 |

两条链路的关系是**异步且最终一致**：pcap 导入先落逐层表，组包随后才产出传输行；因此刚导入的抓包会有「逐层表已可查、传输表还查不到」的时间窗，长度由 `pollInterval`（默认 5s）与 `pollOffset`（默认 5m）共同决定。

---

## 6. 查询链路

### 6.1 接口清单

| 路径 | 数据源 | 用途 |
| --- | --- | --- |
| `POST /traffic/ipv4-tcp/list`、`/detail` | `packet_ipv4_tcps` | IPv4 TCP 逐包列表与行详情 |
| `POST /traffic/ipv6-tcp/list`、`/detail` | `packet_ipv6_tcps` | 同上 |
| `POST /traffic/http-transport/list`、`/detail` | `http_transports` | HTTP 事务列表与详情（详情额外返回标签归属） |
| `POST /traffic/http-transport/stack/list` | `network_stacks` | 以 `trace_id` 取该流的协议栈帧 |
| `POST /traffic/http2-transport/list`、`/detail` | `http2_transports` | 明文 HTTP/2 流 |
| `POST /traffic/api-meta/list`、`/summary` | `http_api_meta_head`（core） | API 元信息列表与汇总 |
| `POST /traffic/api-meta/tag-stats` | `tag_summings` | 某 API 的标签词云与命中时序 |
| `POST /traffic/dimension/list`、`/summary` | `dimension_summings` | 通用维度聚合 |
| `POST /traffic/fingerprint/tag-stats` | `tag_summings` | 某指纹签名的标签统计 |
| `POST /traffic/api-tree/children` | `http_api_nodes_head`（core） | 按父节点懒加载 API 树 |

### 6.2 列表查询的 SQL 形状

ClickHouse 列表接口固定三步（以 `HttpTransportListGet` 为例）：

1. `db.Model(...).Where("tenant = ?", tenant)` —— 租户条件固定在 builder 上。
2. `utils.BuildSearchCondQuery` 复制一份 Session，依次 AND 注入 `filterBy` 与关键词 OR 组，然后 `Count(&total)`。
3. `utils.BuildSearchDataQuery` 重新注入相同条件，叠加投影列、排序与 `Offset/Limit`，再 `Find(&rows)`。
4. `utils.ProjectSearchItems` 把行按请求字段投影成 `map[string]any`，返回 `{total, items}`。

用独立 Session 构建两条链是刻意的：GORM 的 `clone:0` 实例上 `Where` 会原地追加，复用同一实例会把条件注入两次。

core 库列表（`api-meta/list`、采集器列表等）用 `BuildSearchCountQuery`，单查询带 `COUNT(*) OVER() AS total`：PostgreSQL 的窗口函数没有 ClickHouse 那种「LIMIT 前物化宽列」问题，一次往返更划算。

### 6.3 详情与堆栈下钻

- 列表只返回投影列 + `id`；行详情、收藏样例、堆栈下钻统一走 `POST /traffic/{type}/detail`，入参 `{id}`，未命中返回 404。
- 详情额外做的事：把行里的 `tag_rules`（标签 → 规则 ID 的 JSON）展开成 `[{tag, ruleID, ruleName}]`，其中规则名用一次 `IN` 查询从 core 库补全（raw 库不存名称，规则改名或删除必须实时反映）。
- 堆栈下钻靠 `AppTailer` 的方向 offset 与 `network_stacks.payload_start_offset`/`payload_end_offset` 相交，定位「这条事务的请求/响应分别由哪些帧承载」。

### 6.4 聚合查询

| 接口 | 查询形态 | 注意点 |
| --- | --- | --- |
| `api-meta/summary` | 单条 PostgreSQL 聚合（`COUNT` / `SUM` / `AVG` / `MAX` / `COUNT(DISTINCT)` / `FILTER`） | 活跃口径为 `last_hit_time >= now - 24h`（UTC） |
| `dimension/list` | 先在 `dimension_summings` 上按租户 + 模型集合 + 维度 + 保留窗口分组，外层以派生表复用搜索基座 | 协议由 `model` 派生列 `if(model=?,?,?)` 输出 |
| `tag-stats` | 一次聚合扫描同时产出标签词云与命中时序热力 | 读 `tag_summings`，按其 `ids` 可下钻原始行 |
| `api-tree/children` | `tenant = ? AND parent = ? AND n_type <> 租户节点`，`ORDER BY sequence` | 首层加载多一次 `(n_type, key)` 点查定位租户节点 |

---

## 7. 搜索基座的字段约束

每个 `ListGet` 在 `search.toml` 中声明四类字段，生成器据此产出强类型 `SearchIn`：

| 声明块 | 作用 | 约束 |
| --- | --- | --- |
| `orderByFields` | 允许排序的字段 | 必须列 `column`；`default = -1` 表示默认倒序 |
| `filterByFields` | 允许过滤的字段与动作 | `fieldType` 决定绑定校验；`actions` 限定可用动作；`binding = "required"` 表示必填 |
| `selectFields` | 投影白名单 | `fieldName` 必须等于 Out 的 JSON 键，`column` 必须是真实列，且须覆盖 Out 的全部 JSON 键 |
| 关键词白名单（派生） | 自由文本检索列 | 由 `fieldType = "string"` 且动作含 `ctn`/`ictn` 的字段自动派生 |

### 7.1 过滤动作语义

| 动作 | SQL | 适用类型 |
| --- | --- | --- |
| `eq` / `neq` | `= ?` / `!= ?` | 全部 |
| `pfx` / `ipfx` / `sfx` / `isfx` | `LIKE` / `ILIKE` 前缀或后缀 | `string` |
| `ctn` / `ictn` / `nctn` / `inctn` | `LIKE` / `ILIKE` 包含 | `string` |
| `lt` / `lte` / `gt` / `gte` | 比较运算 | 数值、时间 |
| `nil` / `nnil` | `IS NULL` / `IS NOT NULL` | 可空列 |
| `fts` | `@@ plainto_tsquery('simple', ?)` | `tsvector` 列（流量表不使用） |

值一律走占位符绑定，列名一律来自生成的白名单——请求方无法指定任意列或任意 SQL 片段。

### 7.2 关键词检索

`keyword: {value, fields: [{name, action}]}` 会被 `injectKeywordGroup` 编译成**一个带括号的 OR 组**，再整体 AND 到既有条件上：

```text
(host LIKE ? OR path LIKE ? OR url LIKE ?) AND tenant = ? AND created_at >= ? AND created_at <= ?
```

规则：

- `fields` 为空 → 全部白名单列各取缺省动作（`ctn`，字段只声明 `ictn` 时回退 `ictn`）。
- 未知列、未声明的动作**静默忽略**，不报错——与投影对未知字段的处理保持一致。
- 组内条件恒以 `OR` 拼接；若当前 builder 还没有 WHERE，会显式加括号。否则后续追加的 AND 会因 SQL 优先级落到组内最后一个条件上，导致宽条件挤出窄条件。
- 关键字最长 256 字符，`fields` 最多 32 项。

### 7.3 字段投影

- 请求 `fields`（camelCase JSON 键）为空 → 回退 `SearchOptions.Fields` 全白名单。
- `ResolveSelectColumns` 只在白名单非空且请求字段非空时返回列；未知字段忽略、重复去重。
- 投影命中后，ClickHouse 数据查询只 `SELECT` 这些列（不含 total）；total 由前置 count 提供。
- 输出是 `map[string]any` 列表，键 = 请求字段 ∩ 白名单。
- 完整性由视图层测试双向比对：`GetOptions().Fields` 与 Out 的 JSON 键集合必须相等，漏配即失败。

**投影的直接后果**：字段值若来自本行的数据库列，必须写进 `selectFields` 由 SQL 选列；不允许在 handler 里 `Find` 后循环补值——投影会裁剪 `Select`，漏配的列根本查不出来，循环补值只会掩盖漏配。

---

## 8. 分区、索引与保留

### 8.1 分区与 TTL

| 表 | 分区键 | TTL |
| --- | --- | --- |
| `packet_*`（11 张） | `toStartOfHour(created_at)` | 24 小时 |
| `http_transports` | `toStartOfHour(created_at)` | 180 天 |
| `http2_transports` | `toStartOfHour(created_at)` | 180 天 |
| `network_stacks` | `toStartOfHour(created_at)` | 180 天 |
| `http_api_meta` / `http_api_nodes` | `batch`（小时批次号） | 24 小时 |
| `tag_summings` | `toDate(minute)`（按天） | 30 天 |
| `dimension_summings` | `toYYYYMMDD(day)` | 180 天 |
| `otel_metric_points` | `toDate(timestamp)` | 30 天 |

两处刻意的选择：

- **逐层表按小时分区、只留 24 小时**，因为它们的价值是「组包输入」；组包完成后再留全量明细没有查询收益。
- **`tag_summings` 按天而不是按小时分区**：30 天窗口下小时分区会积累约 720 个活跃分区，按天只有约 31 个，避免 part 数量爆炸；代价是单分区更大。

### 8.2 索引

ClickHouse 侧没有二级索引，只有：

| 手段 | 配置 | 用途 |
| --- | --- | --- |
| `ORDER BY`（主键） | 见 4.2 / 4.3 各表 | 决定 granule 内数据有序性与可跳读性 |
| 跳数索引（bloom） | 高基数列 `bloom_filter(0.02) GRANULARITY 4` | IP、端口、`path`、`host`、`tcp_stream_id`、`session_id` |
| 跳数索引（set） | 低基数列 `set(32)` / `set(64)` / `set(16) GRANULARITY 1` | `method`、`rsp_status_code`、`http_version` |
| 跳数索引（id） | `bloom_filter(0.01) GRANULARITY 4` | 行 UUID 点查 |

约定：**不为查询新增 `ORDER BY` 列**。排序键变更需要重写全部分区，代价远高于加一个跳数索引；高基数字段用 bloom、低基数字段用 set 即可满足「缩小扫描 granule」的目标。

PostgreSQL 侧的索引见 4.5；`capturers` 有 `(tenant_name, name, version)` 唯一索引。

### 8.3 保留与清理

| 对象 | 清理方式 | 触发方 |
| --- | --- | --- |
| 流量明细与聚合 | ClickHouse 分区 TTL | ClickHouse 后台 merge |
| S3 请求/响应体、`pcap/` 分片 | 桶生命周期规则（`zki s3 lifecycle apply/status`） | 运维显式执行 |
| 标签规则样例副本 | 不在生命周期内，永久保留 | — |
| API 树历史批次 | 24h TTL；head 快照常驻 | ClickHouse / staging 替换 |
| 采集器元数据 | 批量删除（core 库） | 管理端 |

两个实现细节会影响读侧正确性：

- `dimension/list` 在查询里**显式**按 180 天窗口过滤（`dimensionSummaryRetentionDays = 180`），避免 TTL 异步删除期间读到已过期的桶。
- 没有「按行删除流量」的接口。要减少数据量只能调小 TTL 或缩小 BPF/入库范围；需要定向清除只能走 ClickHouse 的 mutation（运维操作，应用不提供）。

---

## 9. 查询性能边界

### 9.1 快的原因

| 机制 | 为什么有效 |
| --- | --- |
| `created_at` 必填 | 分区裁剪到少数小时分区，扫描量随窗口线性下降 |
| `ORDER BY timestamp DESC` + `LIMIT` | `timestamp` 是排序键前缀，可倒序读并在满足 LIMIT 后早停 |
| 先 count 后 data | 避免 `COUNT(*) OVER()` 在 LIMIT 前物化全部命中行的 body/headers 宽列 |
| 投影白名单 | 只读请求列，宽表的 `payload` / 加密头列不被触碰 |
| 跳数索引 | 等值与集合条件可跳过不含目标值的 granule |
| 聚合表 | 标签与维度统计不触碰 `http_transports`，改读预聚合的分钟/天桶 |

### 9.2 慢查询的常见原因

| 现象 | 原因 | 判据 |
| --- | --- | --- |
| 时间范围一大就慢 | 分区裁剪失效或窗口过大，扫描量与窗口成正比 | 请求里的 `createdAtFrom/To` 跨度 |
| 按非排序键排序很慢 | 命中集需全量读出再排序，`LIMIT` 无法早停 | `ORDER BY` 不是 `timestamp` |
| 关键词搜索慢 | `LIKE '%x%'` 无法使用跳数索引，逐 granule 过滤 | 请求带 `keyword` |
| 总数查询比数据查询还慢 | count 扫全部命中 granule，但只读过滤列 | 宽窗口 + 无窄过滤 |
| 深分页越翻越慢 | `OFFSET` 越大，跳过的行越多（ClickHouse 仍需读取） | `page` 变大而耗时线性增长 |
| 维度列表慢 | 子查询按 `model + item` 分组，分组数随基数增长 | 维度值基数 |
| 标签统计慢 | `tag_summings.ids` 为变长数组，merge 与读取成本随标签基数上升 | 标签组合数 |
| detail 偶发慢 | `id` 点查依赖 bloom，跨大量分区时仍需逐分区探测 | 未带 `created_at` 的详情查询（接口只按 `tenant + id`） |

### 9.3 接口层能施加的约束

- **必填时间范围**：流量列表把 `createdAtFrom`/`createdAtTo` 设为 `binding = "required"`，缺失直接 400，不给「全表扫」的机会。
- **`timestamp` 只做比较**：`timestampFrom`/`timestampTo` 是可选条件，不能替代 `created_at` 的裁剪作用。
- **`fields` 越小越快**：前端默认 `["id", ...visible]`，隐藏列越多、投影越窄。
- **不允许正文进列表**：`reqBody`/`rspBody` 返回的是 S3 对象键，查看内容必须二次请求，列表体积因此可控。

---

## 10. 失败矩阵

| 失败点 | 行为 | 影响面 |
| --- | --- | --- |
| 缺少 `X-Tenant` | 中间件中断，返回租户不存在 | 单请求 |
| `createdAtFrom/To` 缺失 | 绑定校验 400 | 单请求 |
| 过滤动作不在字段 `actions` 内 | 关键词链路静默忽略；`filterBy` 链路在生成期就不存在该动作 | 单条件 |
| 投影字段不在白名单 | 静默忽略，不输出该键 | 单字段 |
| 投影字段在白名单但列不存在 | 生成器完整性测试失败，属于构建期错误 | 全站 |
| raw 库连接失败 | 500 意外错误 | 单请求 |
| core 库查询失败（api-meta / api-tree） | 500 意外错误 | 单请求 |
| API 树缺少租户节点 | 返回空 `children`，不视为错误 | 单请求（空状态） |
| `tag_rules` 解码失败 | 详情接口 500（视为持久化数据异常，不伪装成「无归属」） | 单行详情 |
| 标签规则已被删除 | 详情仍返回 `ruleID`，`ruleName` 为空 | 单行展示 |
| pcap 导入任务失败 | `MaxRetry=0`，不自动重试 | 该分片不落库 |
| 组包轮询查询失败 | 非关机场景按错误上报，不推进水位 | 该节点暂停推进 |
| 组包水位保存失败 | 重启后从上次水位重放（幂等性依赖重组器） | 可能重复写入 |
| ClickHouse mutation 超内存 | 仅出现在运维手工清理路径 | 清理失败 |

---

## 11. 关键不变量

1. **租户只来自 `X-Tenant`**，请求体同名字段一律忽略；跨租户 `id` 按「不存在」处理，不泄露存在性。
2. **`filterBy`、关键词 OR 组、调用方固定条件三者恒为 AND**，任何「把 `filterBy` 平铺成 OR」的实现都是越权缺陷。
3. **含 `OR` 的 `Where` 片段必须自身加括号**。
4. **过滤值一律占位符绑定，列名一律来自生成白名单**。
5. **`selectFields` 必须覆盖 Out 的全部 JSON 键**，由完整性测试 fail-closed 兜底。
6. **本行列值必须由 SQL 投影取出**，禁止 handler 循环回填。
7. **count 与 data 必须用独立 Session 构建**，避免条件重复注入。
8. **水位字段与轮询过滤字段必须一致**（都是 `created_at`），否则重复或遗漏。
9. **head 快照替换必须在短事务内用 RENAME 完成**，读方不得看到半成品树。
10. **聚合表只由物化视图写入**，应用侧不回填，避免双写口径分叉。
11. **保留窗口在查询侧显式表达**（如 180 天），不只依赖 TTL 异步删除。
12. **body 与敏感头不得进宽表明文列**：body 进 S3、头进加密列。

## 12. 失败模式与降级

### 12.1 查询侧的降级

| 场景 | 降级方式 | 代价 |
| --- | --- | --- |
| 未知投影字段 | 忽略该键 | 前端少一列，不报错 |
| 未知关键词列 / 动作 | 忽略该条件 | 检索范围不变窄 |
| API 树无租户节点 | 返回空列表 | 前端展示空状态 |
| 标签规则已删除 | 保留 `ruleID`、名称留空 | 前端提示需重新识别 |
| 组包尚未产出传输行 | 详情页只能看到逐层表 | 「查得到包、查不到事务」的时间窗 |

### 12.2 无降级的地方

| 场景 | 行为 | 原因 |
| --- | --- | --- |
| 缺租户 | 请求中断 | 无租户即无隔离 |
| 缺 `created_at` 范围 | 400 | 放开即全分区扫描 |
| `tag_rules` 解码失败 | 500 | 伪装成「无归属」会误导溯源 |
| head 快照写入失败 | 学习任务失败，旧快照继续服务 | 宁可用旧树，不发布半棵树 |

---

## 13. 已知不足与改进建议

### 13.1 关键词检索无法走索引

现象：`keyword` 触发 `LIKE '%x%'` / `ILIKE '%x%'`，逐 granule 全列扫描。
原因：ClickHouse 的跳数索引对中缀匹配无效，`fts` 动作只服务 `tsvector` 列。
影响：大窗口下的自由文本检索是最慢的一类请求。
建议：为 `host` / `path` 提供 token 级别列（如 `path_tokens Array(String)` + `has()` 跳数索引），或把关键词检索限定在窄时间窗并前置提示。

### 13.2 深分页成本线性增长

现象：`page` 很大时单请求耗时随页号增长。
原因：`Offset/Limit` 实现，跳过的行仍需读取。
影响：导出、逐页翻查类操作体验差。
建议：为 `timestamp` 排序引入游标分页（`timestamp < 上一页末值`），前端保留页码仅作展示。

### 13.3 详情接口不带时间条件

现象：`/detail` 只按 `tenant + id` 查询，跨 180 天分区探测。
原因：设计上要求「列表投影后能按 id 补齐」，未强制携带时间。
影响：长保留期表（transports / stacks）上偶发慢请求。
建议：允许请求方可选携带 `createdAt` 提示分区，或按 `id` 的生成时间做分区裁剪。

### 13.4 导入任务与组包都缺少幂等键

现象：同一分片重复导入、同一水位区间重复组包，都可能产生重复行。
原因：raw 表没有唯一约束（ClickHouse 不强制唯一），两条链路都依赖「上游只投一次」。
影响：统计偏高、去重靠人工。
建议：导入侧以对象键去重；组包侧在批次内按 `(tcp_stream_id, stream_index)` 去重，或在查询侧引入 `ReplacingMergeTree`。

### 13.5 标签归因需要跨库补名称

现象：详情接口为补 `ruleName` 额外查一次 core 库。
原因：raw 库不存规则名称，且改名/删除必须实时反映。
影响：详情多一次跨库往返；core 库抖动会丢名称（保留 ID）。
建议：当前取舍合理，若要优化可在管理端缓存「规则 ID → 名称」并接受短时陈旧。

### 13.6 逐层表 24 小时保留与「事后取证」冲突

现象：超过 24 小时只能看到传输行与堆栈，逐包明细已过期。
原因：逐层表定位为组包输入。
影响：需要回溯原始包时必须依赖 S3 上的 `.zkcn` 分片，而分片寿命由桶生命周期决定，两者窗口不一致。
建议：在运维文档中明确「逐包取证窗口 = min(逐层表 TTL, S3 生命周期)」，或为取证场景提供按会话延长保留的开关。

---

## 14. 源码索引

| 主题 | 文件 |
| --- | --- |
| 流量与传输模型 | `internal/models/network/http.go`、`internal/models/network/http2.go`、`internal/models/network/base.go` |
| 逐包模型与构建器 | `internal/models/network/builder.go`、`internal/models/network/assemble_registry.go` |
| 表名声明 | `internal/models/network/table_name.go`、`internal/models/api/table_name.go` |
| API 树模型 | `internal/models/api/http.go`、`internal/models/api/head.go` |
| raw 库表结构 | `internal/migrations/raw/001_init.sql` |
| core 库表结构与索引 | `internal/migrations/core/001_init.sql` |
| 搜索基座 | `internal/pkg/utils/search.go` |
| 视图字段声明 | `internal/adapter/http/views/search.toml` |
| 生成后的搜索类型 | `internal/adapter/http/views/search.go` |
| 流量接口注册 | `internal/adapter/http/views/traffic/register.go` |
| HTTP 传输视图 | `internal/adapter/http/views/traffic/traffic_http_transport.go` |
| HTTP/2 传输视图 | `internal/adapter/http/views/traffic/traffic_http2_transport.go` |
| 逐包视图 | `internal/adapter/http/views/traffic/traffic_ipv4_tcp.go`、`internal/adapter/http/views/traffic/traffic_ipv6_tcp.go` |
| API 聚合与树视图 | `internal/adapter/http/views/traffic/traffic_api_aggregation.go` |
| 维度与指纹视图 | `internal/adapter/http/views/traffic/traffic_dimension.go`、`internal/adapter/http/views/traffic/traffic_fingerprint.go` |
| 标签统计视图 | `internal/adapter/http/views/traffic/traffic_api_tag_stats.go` |
| 导入处理器 | `internal/adapter/worker/handlers/pcap/extractor.go`、`internal/adapter/worker/handlers/pcap/loader.go`、`internal/adapter/worker/handlers/pcap/transformer.go` |
| 组包处理器 | `internal/adapter/worker/processors/flow/handler.go`、`internal/adapter/worker/processors/flow/param.go` |
| API 树学习 | `internal/domain/apitree/http/head.go`、`internal/adapter/worker/handlers/apitree/learn.go` |
| 批次删除骨架 | `internal/adapter/http/views/batch.go` |
