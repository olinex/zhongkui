# 标签引擎与事件生命周期

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/tagengine`、`internal/models/tag`、`internal/adapter/worker/handlers/tag_event`、`internal/adapter/http/views/tag`、`internal/migrations/core/001_init.sql`、`internal/migrations/raw/001_init.sql`

> 面向：需要维护标签规则、排查标签事件不触发或误触发、调整阈值与抑制策略的后端研发与运维。
> 目标：读完能回答——一条 Rego 规则从草稿到生效要过哪些校验；引擎在哪里执行、输入文档里有什么；标签如何按窗口聚合成事件；`pending/alerting/suppressed/closed` 四态由谁驱动；改动规则后缓存如何收敛。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准；面向使用者的规则编写与告警验证步骤见 `docs/curated/tutorials/02-rego-basics.md`、`docs/curated/tutorials/03-first-tag.md` 与 `docs/curated/tutorials/04-tag-event-lifecycle.md`，本文不重复操作步骤。

## 1. 结论摘要

标签引擎是「规则编译成 OPA 查询 → 对流量模型实例先提标识再求值标签 → 写出标签 → 按分钟聚合 → 按规则主体与条件窗口判定 → 抑制 → 告警」的两段式链路：

1. **规则契约按类别分两类**：标签规则（`kind=tag`）的契约是三件事——`package zki`、产出 `tags` 规则、引擎查询 `data.zki.tags`；身份规则（`kind=client_identity` / `user_identity`）同样要求 `package zki`，但产出 `identity`，查询固定为 `data.zki.identity`。标签值必须是字符串字面量，身份规则的输出值是本就要落库的提取结果，不做该限制。类别由 `tag_rules.kind` 承载，创建后不可变。
2. **规则按 `(租户, 模型, kind)` 分组**：分组键为 `tenant:model:kind`，写入期校验的是「变更后的整组」，运行期加载的也是整组。同一租户同一模型下的标签组与两类身份组各自独立编译、互不复用；跨规则冲突在写入期就被拦下，而不是等到求值报错。
3. **四层校验 + 三道门禁**：语法 → 契约 → 模型字段 lint → 运行期样例试跑；门禁是「目标模型必须已注册」、「`crypto.reveal` 字段必须由本次操作人持有明文权限」与「同一 (租户, 模型, kind) 的身份规则至多一条」。
4. **标签值是字符串字面量**：`tags contains <值>` 的值、以及整体赋值中的每个元素都必须是字符串字面量；`crypto.reveal` 的字段名同样必须是字面量。这条收紧规则让标签保持「静态可审计」，也让解密范围可以在写入期一次性授权。
5. **求值分两段且都是尽力而为的**：worker 的 `identityStage` 先按身份规则为每条 HTTP/1.1 与 HTTP/2 明文记录提取 `clientId` / `userId`（未命中、非字符串、空串或超长一律按 `anonymous` 落库），紧随其后的 `tagStage` 对同一条记录调用 `RecognizeWithDetail`；两个阶段失败都只告警并保留原字段，绝不中断入库流水线。
6. **聚合发生在 ClickHouse**：`http_transports_2_tag_summings_mv` 与 `http2_transports_2_tag_summings_mv` 把命中标签按 `(tenant, minute, model, dimension, item, client_id, user_id, tags)` 折叠成 `SummingMergeTree` 行，同时用 `groupArray(id)` 保留原始记录 ID；每条流量按 5 个维度展开（`fpTcpClientSig` / `fpTcpServerSig` / `api` / `clientId` / `userId`）。
7. **规则即主体**：一条事件规则绑定一个主体（目标模型、标签维度、维度值、两个标识细分开关），主体在创建时写入、创建后不可变，且同租户内主体唯一（唯一索引 `uq_tag_event_rules_tenant_subject`）；条件只描述在该主体上的判定口径（窗口、阈值、表达式），不携带主体字段。需要更换主体时只能新建规则。
8. **检测以规则为单位组装、按主体实例聚合**：每条（规则, 条件）构造一个 SELECT 分支并合并为单条 `UNION ALL` 查询——租户与主体过滤取自规则、分组键由主体决定，条件只贡献时间窗口与标签表达式；命中结果再按主体实例（维度实际取值 + 参与细分的标识轴）聚合，同一实例命中的条件汇总为一条事件，`match_all` 在实例范围内判定。
9. **抑制以指纹为单位**：`dedup_key = SHA-256(tenant + ruleID + model:dimension:item:clientID:userID)`，主体实例取自事件内的首条命中，命中哪个条件不进入指纹；同一指纹在规则的 `suppress_window` 内只告警一次，其余转 `suppressed`。标识列恒非空，未开启细分或未提取到标识时以 `anonymous` 参与拼接。
10. **状态机由两个定时任务驱动**：`tag:event:detect`（默认每分钟）产出 `pending` 事件，`tag:event:suppress`（默认每分钟）把 `pending` 收敛为 `alerting` / `suppressed` / `closed`，并在事务提交前投递通知任务。
11. **热加载靠缓存失效而非重编译推送**：写路径提交后经配置变更总线发布 `tenant:model` 精准键，各进程失效本地编译缓存，下次识别时按 DB 最新规则懒重编译。

一句话概括：**规则先被编译成按租户、模型与类别隔离的 OPA 查询，流量落地时先提客户端/用户标识、再逐条打标；标签在 ClickHouse 按分钟折叠（含标识轴），事件检测以规则主体为单位把折叠结果判定并按主体实例聚合为事件，再经指纹抑制决定是否告警。**

## 2. 边界与职责

| 属于本主题 | 不属于本主题 |
| --- | --- |
| Rego 规则契约（标签 / 身份两类）、校验流水线、写路径与版本快照 | 前端 Rego 编辑器交互细节（见前端文档） |
| 引擎缓存、分组编译、识别求值与指标埋点 | 抓包与 TCP 流重组（见 `system-overview` 与采集相关文档） |
| 身份规则与 `client_id` / `user_id` 列的提取、归一与匿名兜底 | 标识的业务含义与外部账号体系的对应（取什么当标识由租户的 Rego 决定） |
| 标签聚合表与物化视图口径 | 标签维度值的业务含义（见生成参考页） |
| 事件规则主体与条件的表达式、窗口、阈值、`match_all` 语义与标识细分 | 通知渠道配置与模板渲染（见 `notification-delivery.md`） |
| 抑制指纹、状态流转、清理策略 | 通知重试与幂等（同上） |

明确不提供的能力：

- 不支持在规则里自行访问数据库或网络；唯一的外部访问入口是 `sqlite.query`（见 `datasource-system.md`）。
- 不支持规则级别的资源配额（单条规则的求值耗时与内存无独立上限）。
- 不支持「规则试运行结果回写为预期断言」；样例校验只判「跑不跑得动」，不判「标签对不对」。
- 不内置任何标识识别算法：`client_id` / `user_id` 只能由租户自己的身份规则提取，未写规则或规则未命中即为 `anonymous`。

## 3. 总体架构

```mermaid
flowchart LR
  subgraph Web["web 进程"]
    V["views/tag 规则与事件接口"]
    E1["tagengine.Engine"]
    HS["hotsync Bus"]
  end
  subgraph Worker["worker 进程"]
    IS["flow.identityStage 提标识"]
    TS["flow.tagStage 打标"]
    E2["tagengine.Engine"]
    DET["tag:event:detect"]
    SUP["tag:event:suppress"]
    CLN["tag:event:cleanup"]
    NFY["notify:send:group / target"]
  end
  subgraph Core["core PostgreSQL"]
    R[("tag_rules")]
    RV[("tag_rule_versions")]
    S[("tag_rule_samples")]
    ER[("tag_event_rules")]
    EC[("tag_event_conditions")]
    EV[("tag_event_records")]
    EVH[("tag_event_record_hits")]
  end
  subgraph Raw["raw ClickHouse"]
    SUM[("tag_summings")]
  end

  V -->|"写规则/校验/试跑"| E1
  V -->|"提交后发布变更"| HS
  HS -->|"失效缓存"| E1
  HS -->|"失效缓存"| E2
  IS --> E2
  IS -->|"回填 clientId / userId"| TS
  TS --> E2
  E2 -->|"读启用规则"| R
  V --> R
  V --> RV
  V --> S
  V --> ER
  V --> EC
  DET -->|"读启用规则"| ER
  DET -->|"读启用条件"| EC
  DET -->|"UNION ALL 查询"| SUM
  DET -->|"写 pending"| EV
  SUP -->|"group-select + 批量更新"| EV
  SUP -->|"投递通知"| NFY
  CLN -->|"删除 suppressed"| EV
  EV --> EVH
```

图中有三条独立路径，读图时不要混淆：写路径（`views/tag` → 校验 → 落库 → 发布变更）、识别路径（`flow.identityStage` 提标识 → `flow.tagStage` → 引擎 → 写出 `Tags`/`TagRules` 与 `client_id`/`user_id` 字段）、事件路径（定时任务 → ClickHouse 聚合 → 事件表 → 通知）。三条路径共享同一份规则数据，但只有识别路径在高吞吐热路径上；识别路径内身份阶段必须先于打标阶段，因为标签规则的输入文档直接取自记录结构体，只有标识先回填，标签规则才能读到 `clientId` / `userId`。

组件职责：

| 组件 | 职责 | 关键文件 |
| --- | --- | --- |
| 引擎 | 分组缓存、编译、求值、指标、身份识别入口 | `internal/domain/tagengine/engine.go` |
| 契约与查询路径 | 按 `kind` 选择输出规则名与评估路径（`tags` / `identity`） | `internal/domain/tagengine/rule.go`、`internal/domain/tagengine/validate.go` |
| 分组编译 | 组级合并查询 + 逐规则查询 + 解密字段并集 | `internal/domain/tagengine/group.go` |
| 校验 | 语法/契约/组级语义/标签字面量/`reveal` 字面量 | `internal/domain/tagengine/validate.go` |
| 输入构建 | 模型 JSON → `input` 文档，剔除敏感字段 | `internal/domain/tagengine/input.go` |
| 字段元信息 | 反射推导扁平字段、类型、敏感标记 | `internal/domain/tagengine/inputmeta.go` |
| 字段 lint | `input.<field>` 引用检查（warning 级） | `internal/domain/tagengine/inputlint.go` |
| 样例校验 | 反序列化样例 → 组级评估 → 收集错误 | `internal/domain/tagengine/sample.go` |
| 内置函数 | `sqlite.query`、`crypto.reveal`、`codec.parse` | `internal/domain/tagengine/builtin.go` 等 |
| 标识模型 | `IdentityMeta`、`anonymous` 兜底与长度上限 | `internal/models/network/identity.go` |
| 身份阶段 | 先于打标回填 `clientId` / `userId` | `internal/adapter/worker/processors/flow/identity.go` |
| 事件检测 | 规则主体 + 条件 → SQL → 命中分组 → 主体实例聚合 | `internal/domain/tagengine/event.go` |
| 检测任务 | 加载启用规则与条件、过滤非法项、埋点、落库 | `internal/adapter/worker/handlers/tag_event/detect.go` |
| 抑制任务 | 单事务内批量状态流转 + 投递通知 | `internal/adapter/worker/handlers/tag_event/suppress.go` |
| 清理任务 | 删除过期 `suppressed` | `internal/adapter/worker/handlers/tag_event/cleanup.go` |
| 规则视图 | 校验、dry-run、版本、批量启停 | `internal/adapter/http/views/tag/tag_rule.go` |

## 4. 数据模型与存储

### 4.1 core 库表

`tag_rules`（`internal/migrations/core/001_init.sql`）：

| 字段 | 作用 | 备注 |
| --- | --- | --- |
| `tenant_name` / `model` / `name` | 分组三元组 | `UNIQUE (tenant_name, model, name)`，仅约束标签规则 |
| `kind` | 规则类别 | `tag` / `client_identity` / `user_identity`，`NOT NULL DEFAULT 'tag'`；创建后不可变 |
| `rego` | 规则源码 | `TEXT`，接口层上限 64 KiB |
| `reveal_fields` | 允许经 `crypto.reveal` 读取的字段名 | `JSONB`，默认 `[]`；空集合即全拒绝 |
| `enabled` | 是否启用 | 引擎只读取 `enabled = true` |
| `description` | 意图说明 | 最长 512 |

`kind` 的取值空间由枚举类 `tagRuleKind` 承载，接口层的创建、校验、dry-run 与列表/详情都带该字段；更新与回滚入参不含 `kind`，因此类别不可变。身份规则的唯一性由部分唯一索引 `uq_tag_rules_tenant_name_model_kind`（`(tenant_name, model, kind) WHERE kind <> 'tag'`）保证——同一租户在同一模型下每类身份规则至多一条，而同一模型的标签规则仍可有多条不同名的规则。写路径在创建前先查一次同类规则，给出可读的拒绝原因，索引是兜底。

`tag_rule_versions` 保存更新/回滚前的快照，版本号按规则内自增，最多保留 30 条（`tag.MaxTagRuleVersions`）；`tag_rule_samples` 存「目标模型实例的 JSON」，按 `(tenant_name, model, name)` 唯一，运行期样例校验只读同租户同模型的样例，标签规则与身份规则复用同一批样例。

`tag_event_rules` / `tag_event_conditions`：

| 表 | 关键字段 | 说明 |
| --- | --- | --- |
| `tag_event_rules` | `model`、`dimension`、`item`、`subdivide_client_id`、`subdivide_user_id`、`match_all`、`suppress_window`、`notification_group_id`、`notification_target_id` | 前五个字段构成规则主体，必填且创建后不可变（`model` / `dimension` 有非空 CHECK，`item` 空串表示维度值不限）；同租户同主体唯一（`uq_tag_event_rules_tenant_subject`）；`suppress_window` 单位纳秒，DB 默认 `3600000000000`（1 小时），显式 0 表示不抑制 |
| `tag_event_conditions` | `name`、`window`、`threshold`、`expression`、`enabled`、`description` | 只描述在规则主体上的判定口径；租户与主体由所属规则承载，条件不冗余存储 |
| `tag_event_rule_versions` | `name`、`match_all`、`description`、`suppress_window`、`conditions` | 条件集合以 JSON 文本快照，供回滚重建；主体不可变，故不进入快照 |

规则即主体：一条规则只绑定一个（模型, 维度, 维度值, 两个细分开关）组合，主体只出现在创建与试运行的入参中——更新与回滚入参只含规则头与条件集合，需要更换主体只能新建规则。创建前按该五元组在同租户内查重，冲突返回 HTTP 400 + 错误码 1207，唯一索引兜底并发插入。条件集合校验分两层：单字段的必填与范围（条件名必填、窗口 `gt=0,lte=7d`、阈值 `gt=0,max=1000000`、表达式必填、至少一条）由 binding tag 声明式校验，失败返回 1002，其详情键形如 `Conditions[0].Window`，已带条件下标；binding 无法表达的跨条件重名与表达式可解析性由语义校验返回 1201，按条件 `Index` 与 `Message` 逐条返回。

`dimension` 的取值来自枚举类 `tagEventDimension`，现含 `fpTcpClientSig` / `fpTcpServerSig` / `api` / `clientId` / `userId`：前三个来自流量字段展开，后两个取流量的 `client_id` / `user_id` 列（`item` 即标识值，未识别的流量都归入 `anonymous` 这一个 item）。

`tag_event_records` / `tag_event_record_hits`：

| 字段 | 作用 | 备注 |
| --- | --- | --- |
| `tenant_name` / `rule_id` | 归属 | 规则删除级联删除事件 |
| `rule_name` / `match_all` | 触发时快照 | 后续改规则不影响历史事件 |
| `dedup_key` | 抑制指纹 | `CHAR(64)`，SHA-256 十六进制 |
| `status` | 事件状态 | `pending/alerting/suppressed/closed` |
| `detected_at` | 检测时间 | 取自调度游标时间点，不是实际执行时刻 |
| `hits.ids` | 命中分组原始记录 ID | `JSONB`，由检测 SQL `arrayDistinct(arrayFlatten(groupArray(ids)))` 去重聚合 |
| `hits.client_id` / `hits.user_id` | 命中分组的标识值 | `VARCHAR(255) NOT NULL DEFAULT 'anonymous'`（`CHECK <> ''`）；未提取到标识或规则主体未按该轴细分时写 `anonymous`，不以 `NULL` / 空串表达「无值」 |
| `hits.model` / `hits.dimension` / `hits.item` | 命中分组的主体快照 | 模型与维度恒等于规则主体取值；`item` 在主体取值非空时恒为主体取值，为空时取命中分组的实际维度值 |

`tag_event_record_hits.condition_id` 刻意不建数据库外键：规则更新会删除并重建条件，级联或限制删除都会破坏既有命中数据或阻断更新，因此只在 ORM 层保留关联。

### 4.2 ClickHouse 聚合

`tag_summings` 是 `SummingMergeTree`，排序键 `(tenant, minute, model, dimension, item, client_id, user_id, tags)`（标识列插在 `item` 与 `tags` 之间），按天分区、30 天 TTL；`cnt` 为 `UInt32`，`ids` 为 `Array(UUID)` 且恒满足 `length(ids) == cnt`。`client_id` / `user_id` 与源表一样有非空 CHECK（`anonymous` 兜底），因此这两列既是聚合键的一部分，也是事件检测细分统计的可用轴。

两个物化视图分别从 `http_transports` 与 `http2_transports` 写入：先用 `ARRAY JOIN` 把指纹、API 与标识列展开成 5 个 `dimension`/`item` 行，再按 `(tenant, minute, model, dimension, item, client_id, user_id, tags)` 分组。

```sql
ARRAY JOIN arrayFilter(x -> x.2 != '', [
  ('fpTcpClientSig', fp_tcp_client_sig),
  ('fpTcpServerSig', fp_tcp_server_sig),
  ('api', if(api = '', '', concat(method, ' ', api))),
  ('clientId', client_id),
  ('userId', user_id)
]) AS sig
WHERE length(tags) > 0
GROUP BY tenant, minute, model, dimension, item, client_id, user_id, tags
```

`client_id` / `user_id` 既不参与 `arrayFilter` 过滤（非空约束保证它们恒有值），也同时原样落到目标表，因此 `dimension='clientId'` / `'userId'` 的行与「按标识细分统计」共用同一份标识数据：前者回答「某个标识打了哪些标签」，后者回答「某个标识在某个维度上命中了多少次」。

`dimension_summings` 是 180 天的按天汇总，只保留 `hits` 与首末分钟，供列表与趋势查询，避免触碰分钟级明细表；它按 `(tenant, model, dimension, item)` 归纳，不区分标识轴。

## 5. 规则模型与输入文档

### 5.1 契约

标签规则（`kind=tag`）：

```text
package zki

tags contains "http-login" if {
    input.method == "POST"
    input.path == "/v1/login"
}
```

身份规则（`kind=client_identity` / `kind=user_identity`）：

```text
package zki

identity := input.headers["x-device-id"] if {
    input.headers["x-device-id"]
}
```

两类契约共用包名与语法校验，差异只有「输出规则名 + 查询路径 + 是否限制字面量」三处，由 `regoContractFor(kind)` 一处集中声明（`internal/domain/tagengine/validate.go`）：

| 维度 | 标签规则（`tag`） | 身份规则（`client_identity` / `user_identity`） |
| --- | --- | --- |
| 输出规则名 | `tags`（`contains`、`tags := {...}`、部分集赋值均可） | `identity`（单值，整体赋值 / 头部赋值均可） |
| 评估查询 | `data.zki.tags`（`regoQuery`） | `data.zki.identity`（`regoIdentityQuery`） |
| 输出值限制 | 必须是字符串字面量 | 不限制（允许读流量字段、`crypto.reveal`、`codec.parse`、`sqlite.query`） |
| 结果提取 | 取第一个表达式的 `[]any`，逐项断言字符串，排序去重 | 取第一个表达式并断言为 `string`；未定义 / 空串 / 非字符串一律视为未命中 |

- 包名固定 `zki`（`base.GlobalPrefix`），解析后路径为 `data.zki`。
- 标签规则必须有 `tags` 规则，但同组内不得冲突（两条规则同时整体赋值 `tags` 等）。
- 标签规则若结果不是数组（例如规则写成了对象），`extractTags` 直接返回空，不报错；身份规则的 `extractIdentity` 同理由调用方按 `anonymous` 兜底。
- `kind` 为空或未登记取值时按标签契约处理（列缺省值即 `tag`，dry-run 的候选规则在写入前也可能尚未设置 kind）。

### 5.2 输入文档

`BuildInput` 优先调用目标模型的 `Inputer.TagRecogInput()`，否则 `json.Marshal` → `json.Unmarshal` 成 `map`（键即 json tag），最后经 `WithoutSensitiveFields` 剔除敏感字段：

| 字段类型 | 是否出现在 `input` | 明文获取方式 |
| --- | --- | --- |
| 普通字段 | 是 | 直接读 `input.<field>` |
| `serializer.Crypto`（`crypto` tag） | 否 | `crypto.reveal("<json字段名>")` |
| `serializer.S3Crypto`（`s3crypto` tag） | 否 | `crypto.reveal("<json字段名>")`，按对象键下载解密 |
| `serializer.Hash` | 是 | 只提供不可解密的 HMAC 摘要 |

标签规则与身份规则读同一份输入文档，因此 `clientId` / `userId`（`IdentityMeta` 的 json 字段）也是可取字段：身份阶段先把标识回填到记录，打标阶段构建的 `input` 里就能读到它们——这才是「标签规则可以按标识打标」的前提。未识别流量在 `input` 里读到的是 `anonymous` 而不是空串。

字段元信息由 `InputMetadata` 反射推导（BFS 展开匿名嵌入、浅层优先、按 `json` tag 取名），敏感字段仍出现在元信息中但标记 `Sensitive=true`，以便前端把它补全成 `crypto.reveal(field)`。

### 5.3 自定义内置函数

| 函数 | 签名 | 语义 | 生产识别失败时 |
| --- | --- | --- | --- |
| `sqlite.query` | `(sql, params[]) → array[object]` | 查询本租户已注册的 vtable | 规则体不满足（安全闭合） |
| `crypto.reveal` | `(field) → string` | 取敏感字段明文 | 同上 |
| `codec.parse` | `(contentType, text) → any` | 按 Content-Type 解析正文 | 同上 |

三者都经 `rego.RegisterBuiltin2`（或对应元数）同时注册 `ast` 声明与 `topdown` 实现，因此校验与 dry-run 不会误报 `undefined function`；dry-run 与样例校验启用 `rego.StrictBuiltinErrors(true)`，让 builtin 类型错误浮出为评估错误。

## 6. 规则生命周期

```mermaid
stateDiagram-v2
  [*] --> Draft: "编辑器内草稿"
  Draft --> Validated: "校验 / 试运行（不落库）"
  Validated --> Enabled: "创建（四层校验通过）"
  Enabled --> Disabled: "批量停用"
  Disabled --> Enabled: "批量启用（重跑校验）"
  Enabled --> Snapshot: "更新 / 回滚前快照"
  Snapshot --> Enabled: "更新成功后新内容生效"
  Draft --> Rejected: "校验失败（带行列号）"
  Rejected --> Draft: "修正后重试"
  Enabled --> Deleted: "删除（级联删版本）"
  Disabled --> Deleted: "删除（级联删版本）"
  Enabled --> [*]: "租户删除级联"
```

- 创建与更新都在「变更后的组」上校验，`buildTagRuleGroup` 从 DB 读出同租户同模型同 `kind` 的其他启用规则并并入候选，再做组级语义编译（组级编译的查询路径由 kind 决定，不同 kind 不能混在一组）。
- 更新与回滚都会先把当前内容写成新版本（`MAX(version) + 1`），再写入新内容，然后裁剪到 30 条；两者入参都不含 `kind`，类别的唯一性只在创建时把关。
- 删除在单事务内先删版本再删规则；规则不存在或不属于当前租户视为成功跳过（幂等）。
- 批量启用是唯一会「重跑校验」的状态变更：启用后该规则进入组编译集合，因此必须验到组级可编译，并同时重算 `reveal_fields`（历史规则缺声明集合时需在本次授权）。

### 6.1 写路径的后置动作

任何写操作（创建/更新/删除/启停/回滚）在 DB 提交后调用 `notifyTagRuleChange`：

1. 取当前请求租户与规则模型，组成 `tenant:model`。
2. 经 `deps.HotSync.Publish(hotsync.ScopeTagRule, tenant, key, reason)` 发布信号；总线先同步收敛本进程缓存，再广播给其他进程。
3. 发布失败只记告警，不回滚已提交的变更；兜底由每 5 分钟的周期收敛保证。
4. 未注入总线（测试环境）时直接跳过。

变更信号的键是 `tenant:model`（不带 kind）：`Invalidate` 会逐一失效该租户该模型下 `tag` / `client_identity` / `user_identity` 三个缓存键，因此一条信号就覆盖全部类别。

### 6.2 引擎缓存与收敛

- 缓存是 `sync.Map`，键 `tenant:model:kind`，值是 `*compiledGroup`（组级合并查询 + 逐规则查询 + 解密字段并集）。
- `loadGroup` 未命中时从 DB 读该类别启用规则并按该类别的查询路径编译；编译失败直接返回错误，不缓存半成品。
- `Reconcile(key)`：空键 → `InvalidateAll`；`tenant:model` → `Invalidate`（失效全部 kind）；键无法解析 → 记告警并 `InvalidateAll`（宁多失效，不漏失效）。
- web 与 worker 都绑定 `ScopeTagRule`，兜底间隔 5 分钟（`hotSyncDefaultResync`）；身份与标签共用同一个引擎实例，缓存互通。

## 7. 校验流水线

```mermaid
flowchart TD
  A["候选规则"] --> B{"目标模型已注册"}
  B -->|"否"| X1["400 未注册模型"]
  B -->|"是"| K{"创建身份规则且同类已存在"}
  K -->|"是"| X5["400 同类身份规则已存在"]
  K -->|"否"| C["构建变更后的规则组（同 kind）"]
  C --> D["逐条 InspectRegoFor(kind)"]
  D --> D1["语法：RegoV1 解析"]
  D1 --> D2["契约：package zki + tags / identity"]
  D2 --> D3["字面量：标签值（仅 tag）/ reveal 字段"]
  D3 --> E["组级 CompileGroupWithQuery"]
  E -->|"跨规则冲突"| X2["400 带行列号错误"]
  E --> F["提取 reveal_fields 并逐字段授权"]
  F -->|"缺明文权限"| X3["400 权限拒绝"]
  F --> G["运行期样例校验"]
  G -->|"样例报错"| X4["400 样例错误列表"]
  G -->|"无样例"| H["告警后放行"]
  G --> I["落库 + 事务快照"]
  H --> I
```

| 层 | 内容 | 阻断级别 | 复用入口 |
| --- | --- | --- | --- |
| 语法 | `ast.ParseModuleWithOpts(..., RegoV1)`，失败带行列号与 `tagrule.hint.*` 提示 | 错误 | 写路径 / 校验接口 / dry-run |
| 契约 | 按 `kind` 选契约：包名 `data.zki`、存在 `tags` 或 `identity` 规则、`CompileModulesWithOpt` 语义编译、`reveal` 字段名字面量；标签值字面量仅约束 `tag` | 错误 | 同上 |
| 类别唯一性 | 身份规则在 `(租户, 模型, kind)` 内至多一条（部分唯一索引兜底），标签规则不受限制 | 错误 | 仅写路径（创建） |
| 组级语义 | `CompileGroupWithQuery` 编译同 kind 整组，拦截「两条规则同时整体赋值 `tags`」等跨规则冲突 | 错误 | 写路径 / 组 dry-run |
| 模型字段 | `LintInputRefs` 检查 `input.<field>` 是否存在；敏感字段被直接引用时改提示改用 `crypto.reveal` | 告警（不阻断） | 仅 `POST /tag/rule/validate` |
| 试运行 | `ValidateGroupRuntimeFor` 用 `tag_rule_samples` 反序列化后逐样例组级评估，评估路径随 kind 切换 | 错误 | 写路径（任何状态变更） |
| 明文授权 | `authorizeTagRuleRevealFields`：仅对相对既有声明**新增**的字段按操作人 `plaintext:{crypto\|s3}:{model}:{field}` + `READ` 逐项校验 | 错误（fail-closed） | 写路径 |

四条容易被忽略的语义：

- **为什么只校验新增的 `reveal` 字段**：规则是租户的产物，运行期不绑定个人；已授权字段不应随编辑人变化反复校验，只有「新引入的解密读取」才需要由本次操作人自己具备权限。差集由 `addedRevealFields` 计算。
- **为什么先校验再看权限**：契约把 `crypto.reveal` 的参数限制为字面量，因此非法写法会优先得到契约错误，而不是含糊的权限错误。
- **无样例时为什么放行**：`ErrSampleNotProvisioned` 属降级放行，只记告警；规则仍有语法与契约保障，补样例后自动恢复运行期保障。
- **为什么按 kind 分组校验**：组级编译的查询路径由 kind 决定（`data.zki.tags` 或 `data.zki.identity`），把身份规则混进标签组会得到「引用了不存在的规则」这类误导性错误，因此写入期的组只合并同 kind 的规则，与引擎实际加载的集合保持一致。

### 7.1 dry-run 与正式识别的差异

| 维度 | 正式识别 | 单规则 dry-run | 组 dry-run |
| --- | --- | --- | --- |
| 规则来源 | DB 启用规则 | 请求体候选规则 | 请求体候选组 |
| 规则类别 | 由 `tag_rules.kind` 决定 | 请求体 `kind`（缺省 `tag`） | 请求体 `kind`（缺省 `tag`） |
| 编译选项 | 默认 | `StrictBuiltinErrors(true)` | `StrictBuiltinErrors(true)` |
| 输出 | 标签规则出 `Tags`/`TagRules`，身份规则出 `clientId`/`userId` | `tags`（标签规则）或 `identity`（身份规则） | 同左 |
| 输入 | `BuildInput(实例)` | 请求体 `input`（按字段权限过滤后绑定秘密表） | 同左 |
| 数据源池 | 目标记录租户的池 | 请求租户的池 | 请求租户的池 |
| 落库 | 不涉及 | 不落库、不影响缓存 | 同左 |

dry-run 的秘密表不是无条件绑定：`BindSensitiveInputFiltered` 按字段权限过滤，否则「有规则 dry-run 权限」就等于「能读任意明文」。

## 8. 规则执行

```mermaid
sequenceDiagram
  participant I as "flow.identityStage"
  participant S as "flow.tagStage"
  participant E as "tagengine.Engine"
  participant DB as "core PostgreSQL"
  participant O as "OPA 组级查询"
  participant M as "metrics"
  I->>E: RecognizeIdentities(ctx, transport)
  E->>E: 租户 / 模型键 与 tagStage 同口径
  E->>E: 查缓存 tenant:model:client_identity / user_identity
  alt 缓存未命中
    E->>DB: 读该 kind 的 enabled 规则
    E->>E: CompileGroupWithQuery（data.zki.identity）
  end
  E->>E: BuildInput（两类共用一次构建）
  E->>E: 分别绑定解密范围与敏感字段目标
  E->>O: Eval(input)
  O-->>E: identity 值（未定义 / 非字符串为空）
  E-->>I: IdentityValues{ClientID, UserID}
  I->>I: identityValue 校验（空串 / 超长 → anonymous）
  S->>E: RecognizeWithDetail(ctx, transport)
  E->>E: extractTenant → tenant
  E->>E: TypeKey → model
  E->>E: 查缓存 tenant:model:tag
  alt 缓存未命中
    E->>DB: 读 enabled 规则
    E->>E: CompileGroup（组级 + 逐规则）
  end
  E->>E: BuildInput（含已回填的 clientId / userId，剔除敏感字段）
  E->>E: 绑定租户池 / 对象键授权 / 解密字段范围
  E->>O: Eval(input)
  O-->>E: 标签集合
  E->>M: evaluations / findings / duration / rule_hits
  E-->>S: GroupDetailResult{Tags, Rules}
  S->>S: 写 Tags 与 TagRules（标签→规则 ID）
```

关键点：

- **租户从目标实例推导**：先读 `TenantName` 字符串字段，其次 `Tenant`（当其为字符串），都没有则回退 `base.DefaultTenant`。身份识别与标签识别用同一套推导。
- **模型键由反射推导**：未注册模型查不到规则，自然得到空组，`Recognize` 记 `skips{no_rules}` 后返回空，而不是报错。身份规则同理：该模型两类身份组都为空时 `RecognizeIdentities` 直接返回空值，不做求值。
- **身份识别不中断、不新增埋点**：`RecognizeIdentities` 对两类身份组分别加载与求值，某类失败只保留另一类的成功结果并把错误合并返回；异常只由 `identityStage` 记告警日志，不进入标签引擎的 `evaluations` 指标口径。
- **匿名兜底在流水线边界**：`identityStage.identityValue` 在写入前完成取值校验——空串与超过 `IdentityMaxLength`（255 字节）的取值都替换为 `anonymous`，超长额外记一条告警；模型层只声明列类型与非空契约，不做取值归一。因此落库的 `client_id` / `user_id` 恒非空，ClickHouse 的非空 CHECK 不会因规则缺省而失败。
- **组级 + 逐规则双编译**：`Recognize` 只跑组级合并查询（吞吐优先）；`RecognizeWithDetail` 先跑组级再逐条跑单规则，用于「标签 → 规则」归属与审计。逐规则查询与组级查询共享同一份 `ctx`（含解密缓存）。
- **安全边界绑定顺序**：`withRevealContext` 必须在 `WithSensitiveTarget` 之前——敏感字段上下文会固化当时的 ctx，之后再绑授权器不生效。
- **指标口径**：每条受检记录只记一次 `evaluations`（hit/miss/error）与一次耗时；命中时另记 `findings`（标签数）、`rule_hit_share`；逐规则场景另记 `rule_hits` 与 `tags_per_record`。无规则组不算受检单元。
- **失败即透传**：`tagStage` 收到错误只记告警，保留记录原有 `Tags`/`TagRules`，流水线继续；`identityStage` 同理，失败的标识退化为 `anonymous` 而不是放弃该记录。

## 9. 事件聚合

### 9.1 规则主体与条件到 SQL

`BuildDetectionQuery(db, rules, now)` 以规则为单位逐条（规则, 条件）构造子查询，再用 `db.Raw("? UNION ALL ?", ...)` 合并：

```sql
SELECT ? AS condition_id, tenant, model, dimension, item
       [, client_id] [, user_id]          -- 仅当规则主体开启对应标识细分
       , SUM(cnt) AS total,
       arrayDistinct(arrayFlatten(groupArray(ids))) AS ids
FROM tag_summings
WHERE tenant = ?                          -- 取自规则
  AND minute >= ? AND minute <= ?          -- 取自条件窗口，UTC 微秒精度字符串
  AND has(tags, ?) [AND has(tags, ?) ...]  -- 条件表达式树
  [AND model = ?] [AND dimension = ?] [AND item = ?]  -- 取自规则主体
GROUP BY tenant, model, dimension, item [, client_id] [, user_id]
HAVING SUM(cnt) > 0
```

- **租户与主体过滤取自规则**：模型、维度必有值，维度值（`item`）为空表示该维度值不限，此时该规则的分支会扫到该维度下的全部取值，事件再按实际取值分实例。
- 表达式 `A AND B OR NOT C` 由 `tag.ParseBoolExpr` 解析为 `BoolExpr`，再翻译成 GORM `clause` 表达式树：每个标签标识符变成 `has(tags, ?)`，`AND`/`OR`/`NOT`/括号由 `clause.And/Or/Not` 与嵌套表达产生，参数绑定交给 GORM。
- 阈值**不下推**：`HAVING` 只过滤掉 `SUM(cnt) = 0` 的分组，低于阈值的分组也回传，交给 `GroupEvents` 过滤。这样「未命中贴近阈值」才有样本，且扫描量与按阈值过滤完全一致。
- **细分开关属于规则主体**：主体开启 `subdivide_client_id` / `subdivide_user_id` 时，该规则所有分支的 `SELECT` 与 `GROUP BY` 同步追加 `client_id` / `user_id`，分组键从（维度, item）扩为（维度, item, 标识组合）；两个开关都关闭时不出现标识列，绑定参数与顺序也不因细分与否而变化。
- 标识取自 `tag_summings.client_id` / `user_id`（由物化视图从流量列透传），不是从流量表回查，因此检测只扫聚合表。
- 时间窗口边界经 `database.ToUTCDatetime64(now, 6)` 格式化为 UTC 微秒字符串，避免驱动时区差异。

### 9.2 阈值判定与主体实例聚合

```mermaid
flowchart LR
  Q["UNION ALL 结果"] --> G["按 (规则, 条件) 分桶"]
  G --> T{"Total > Threshold"}
  T -->|"否"| SKIP["丢弃（但进 ConditionStat）"]
  T -->|"是"| I["按主体实例归并（item 实际值 + 标识轴）"]
  I --> MA{"规则 match_all"}
  MA -->|"false"| ONE["每个实例生成一条事件，Hits 汇总该实例达阈值的条件"]
  MA -->|"true"| ALL{"该实例下全部启用条件均达阈值"}
  ALL -->|"否"| DROP["该实例不生成事件"]
  ALL -->|"是"| MERGE["生成一条事件，Hits 覆盖该实例全部条件"]
```

- `threshold <= 0` 的条件在加载阶段就被跳过（`skips{invalid_threshold}`），不会被赋予任何内置缺省阈值。
- 表达式非法（解析失败）的条件同样在加载阶段跳过（`skips{invalid_condition}`），检测 SQL 构造阶段再兜底跳过一次；全部条件都无效的规则不参与检测。
- **事件实例键**为（`item` 实际取值, 归一后的客户端标识, 归一后的用户标识）：主体 `item` 非空时恒为主体取值，为空时按命中分组里的实际维度值区分实例；未开启细分或未提取到标识的轴统一归一为 `anonymous`。因此一个实例永远对应唯一一个可处置主体。
- **`match_all` 的判定范围是单个实例**：`true` 时该实例下每个启用条件都必须有达阈值命中，缺一即该实例不生成事件（不产生残缺事件）；`false` 时任一条件达阈值即可生成事件，命中明细覆盖该实例达阈值的全部条件。
- 同一实例内命中多个条件时不会跨实例合并，命中明细与抑制指纹因此只含一个主体；明细按条件在规则内的顺序（条件 ID 升序）排列，输出稳定。
- `ConditionStat` 按（规则, 条件）对**所有**有效条件产出统计（含未命中），字段是 `MaxTotal` 与 `Hit`，用于「超出阈值的相对余量」与「阈值贴近度」两类指标。

### 9.3 检测任务的时序

```mermaid
sequenceDiagram
  participant SCH as "游标调度器"
  participant H as "EventDetectHandler"
  participant DB as "core PostgreSQL"
  participant CH as "ClickHouse"
  participant EV as "tag_event_records"

  SCH->>H: tag:event:detect（payload.triggerAt）
  H->>H: DecodeCursorTaskPayload
  H->>DB: 读启用规则
  H->>DB: 按规则 ID 读启用条件
  H->>H: 按规则主体组装 DetectionRule，过滤非法表达式 / 非正阈值（记 skips）
  H->>CH: UNION ALL 单次查询
  CH-->>H: 命中分组（含 ids）
  H->>H: GroupEvents 按主体实例聚合 + conditionStats
  H->>H: 逐条件埋点（命中余量 / 阈值贴近度）
  alt 有事件
    H->>EV: 单事务批量 Create（status=pending）
  end
```

这条时序解释了为什么检测是「一次查询 + 一次批量写」：条件再多也只有一个往返，事件再多也只有一个事务。代价是单次查询的复杂度随规则与条件数线性增长，规则极多时需要关注 ClickHouse 侧耗时。

### 9.4 事件落库

`toEventModel` 计算 `DedupKey`、状态固定 `pending`、`DetectedAt` 透传游标时间，命中明细逐条映射为 `tag_event_record_hits`；`persistEvents` 在单事务内 `Create` 记录（GORM 关联级联插入明细）。

命中明细的模型 / 维度 / `item` 即主体快照：检测 SQL 按规则主体过滤与分组，因此模型与维度恒等于规则主体取值，`item` 在主体取值非空时恒为主体取值、为空时取命中分组的实际维度值——后来改规则名或条件都不影响历史事件的归属。

命中明细的标识值在事件成型阶段经 `normalizeHitIdentity` 归一：规则主体未开启对应轴的细分时检测 SQL 未选出该列（空串），统一落为 `anonymous`；开启细分时写入分组列的值（含真实标识与匿名值 `anonymous`）。因此 `tag_event_record_hits.client_id` / `user_id` 恒非空，`anonymous` 既表示「未提取到标识」也表示「该轴未参与分组」，不需要用 `NULL` 区分。

检测时间取任务载荷的 `TriggerAt` 而不是 `time.Now()`：即使积压补投或多个触发点并行执行，每个触发点都用自身时间窗口计算，不会因实际执行时刻漂移而重复或遗漏。

## 10. 抑制与告警

### 10.1 状态流转

```mermaid
stateDiagram-v2
  [*] --> pending: "检测命中落库"
  pending --> suppressed: "落在 alerting 锚覆盖窗口内"
  pending --> alerting: "新键首条 / window=0 全部"
  pending --> suppressed: "同键非首条 pending"
  alerting --> closed: "同键出现更新的 alerting"
  alerting --> closed: "人工批量关闭"
  suppressed --> [*]: "清理任务删除（保留期）"
  closed --> [*]: "保留为历史"
```

- `suppressed` 的语义是「从未向用户发送过通知」的抑制态，属可安全清理的无效数据；`closed` 是「已通知后被取代或人工关闭」的真实历史，长期保留。
- 这两个语义不可互换：把被取代的 `alerting` 改成 `suppressed` 会让清理任务删掉真实告警历史。

### 10.2 抑制算法

`EventSuppressHandler` 在单事务内完成五步，先一条 `group-select` 按 `dedup_key` 聚合，随后批量更新：

| 步骤 | 条件 | 动作 |
| --- | --- | --- |
| 1 | 落在「最早 `alerting` 锚的 `detected_at` + `suppress_window`」覆盖窗口内的 `pending` | → `suppressed` |
| 2 | 无锚、或首条 `pending` 已超出覆盖窗口的键，取首条 `pending` | → `alerting`，收集为待通知 |
| 3 | `suppress_window = 0` 的键 | 全部 `pending` → `alerting`，收集为待通知 |
| 4 | 新告警键中除首条外的其余 `pending` | → `suppressed` |
| 5 | 同键的前序 `alerting`（排除本次新告警 ID） | → `closed` |

锚的定义是「该键最早的 `alerting` 的 `detected_at`」，用 `MIN(...)` 取；`ROW_NUMBER() OVER (PARTITION BY dedup_key, rule_id ORDER BY detected_at, id)` 取每个键的首条 `pending`。时间统一以 `EXTRACT(EPOCH FROM ...)` 转成秒做比较，避免跨驱动的时间序列化差异。

指纹只由「租户 + 规则 + 主体实例」决定，与命中的条件集合无关：同一主体实例后来命中了别的条件也只是同一条键在窗口内的新 `pending`，不会重复告警；不同主体实例（不同维度取值或不同标识）的指纹天然不同，互不抑制。

```mermaid
sequenceDiagram
  participant S as "tag:event:suppress"
  participant DB as "core PostgreSQL"
  participant Q as "asynq"
  participant N as "notify:send:group"
  S->>DB: BEGIN
  S->>DB: group-select 按 dedup_key 聚合
  S->>DB: UPDATE 覆盖窗口内 pending → suppressed
  S->>DB: UPDATE 首条 pending → alerting RETURNING id
  S->>DB: UPDATE window0 键全部 pending → alerting RETURNING id
  S->>DB: UPDATE 同键其余 pending → suppressed
  S->>DB: UPDATE 前序 alerting → closed
  S->>DB: 预加载事件 + 规则 + 命中明细
  S->>Q: Enqueue notify 任务（MaxRetry=3）
  alt 投递失败
    S->>DB: ROLLBACK（事件保持 pending，下轮重估）
  else 投递成功
    S->>DB: COMMIT
  end
```

**通知在事务提交前投递**，投递失败即回滚事务：宁可让事件多留一轮 `pending`，也不接受「状态已告警但通知丢了」。这是本链路最重要的取舍。

### 10.3 事件到通知的绑定

| 规则绑定 | 生成的任务 | 说明 |
| --- | --- | --- |
| `notification_target_id` 非空 | `notify:send:target` | 单目标直投，跳过组 |
| 否则 | `notify:send:group` | `GroupID` 为 `NULL` 时由通知服务解析租户默认组 |

消息体只固化模板键与参数（`notify.TemplateTagEventAlert` = `tag_event.alert`），文案由通知服务按目标语言渲染；事件源不关心最终文本。

### 10.4 清理

`tag:event:cleanup` 按 cron `0 * * * *` 运行，载荷 `retention` 默认 `168h`（7 天）：

- 单条 `DELETE` 删除 `status = suppressed AND detected_at < now - retention`，命中明细经数据库外键级联删除。
- 保留期解析失败时**中断清理并返回错误**，绝不以 0 保留期继续删除。

## 11. 配置与调优

| 参数 | 默认值 | 作用 | 影响 |
| --- | --- | --- | --- |
| `tagengine.s3cryptoMaxBytes` | `8388608`（8 MiB） | `crypto.reveal` 读取 S3Crypto 正文上限 | 超出即报错，生产识别中规则体不满足 |
| `pipeline.scheduler.tasks.tag:event:detect.interval` | `1m` | 检测触发间隔 | 决定事件最早可见延迟 |
| 同上 `.timeout` | `5m` | 单次检测超时 | 超时按失败重试 |
| 同上 `.lookback` | `5m` | 触发基准时刻的回看偏移 | 让检测读取「已结束且聚合完整」的分钟，避免读到仍在写入的当前分钟 |
| 同上 `.backlogWindow` / `.backlogLimit` | `1h` / `60` | 积压补投窗口与条数上限 | 防止长期停摆后一次补投过多 |
| `pipeline.scheduler.tasks.tag:event:suppress.interval` | `1m` | 抑制评估间隔 | 决定告警发出延迟 |
| `pipeline.scheduler.tasks.tag:event:cleanup.cronSpec` | `0 * * * *` | 清理频率 | 只影响 `suppressed` 留存 |
| 同上 `.payload.retention` | `168h` | 抑制态保留期 | 过小会让抑制样本消失，影响调参 |
| 条件 `window` | 无默认（必填） | 统计窗口 | 上限 7 天（`lte=604800000000000` ns） |
| 条件 `threshold` | 无默认（必填） | 命中阈值 | `gt=0,max=1000000`；`Total > threshold` 才命中 |
| 规则 `suppressWindow` | `3600s` | 同键抑制窗口 | `0` 表示不抑制；上限 7 天 |
| `sqlitevtab` 单次查询行数 | `1000` | `sqlite.query` 返回上限 | 超限报 `ErrTooManyRows` |
| `sqlitevtab` 查询超时 | `5s` | 调用方 ctx 无 deadline 时生效 | 影响含 `sqlite.query` 的规则耗时 |

调优顺序建议：先看 `tag_summings` 是否有数据（无数据说明打标或聚合没生效），再看条件 `window`/`threshold` 与 `ConditionStat` 的 `MaxTotal`，最后调 `suppressWindow`。抑制窗口调大能显著降低通知量，但会同时压低「真实持续攻击」的可见频次。

## 12. 关键不变量

1. **契约三元组不可放宽**：`package zki` + 该类别要求的输出规则（`tags` 或 `identity`）+ 对应查询路径（`data.zki.tags` / `data.zki.identity`）。
2. **标签值与 `reveal` 字段名必须是字面量**：否则标签失去静态可审计性，解密范围无法在写入期授权；身份规则的输出值不受该限制，因为标识本就要落库。
3. **`kind` 创建后不可变，身份规则同类至多一条**：更新与回滚只恢复名称、描述、模型与 Rego 内容，类别由部分唯一索引与写路径双重把关。
4. **写入期校验的是「变更后的整组」**：只校验单条规则会放过跨规则冲突，且组内只能合并同 `kind` 的规则。
5. **`reveal_fields` 空集合等于全拒绝**：历史规则未声明即无法解密，这是 fail-closed 的默认。
6. **安全边界必须在 `WithSensitiveTarget` 之前绑定**：顺序颠倒会让授权器失效。
7. **身份阶段必须先于打标阶段**：标签规则的输入文档取自记录结构体，标识未回填时规则读不到 `clientId` / `userId`。
8. **标识列恒非空**：`client_id` / `user_id` 未识别时为 `anonymous`（由 `identityStage` 在写入前兜底、库侧由 CHECK 约束保证），因此「无值」不能写成空串。
9. **规则即主体，主体不可变且同租户唯一**：主体（模型 / 维度 / 维度值 / 两个细分开关）只在创建时写入，更新与回滚入参不含主体；同租户同主体至多一条规则，写路径先查返回 1207、唯一索引兜底。条件不携带主体字段。
10. **检测以规则为单位组装，过滤与分组取主体**：每条（规则, 条件）一个 UNION ALL 分支，租户与主体过滤来自规则，分组键由主体的标识细分开关决定。
11. **事件按主体实例聚合**：实例键为（`item` 实际值, 客户端标识, 用户标识），`match_all` 在实例范围内判定——同一实例下每个启用条件都要达阈值才生成事件，不同实例永不合并。
12. **阈值判定不在 SQL 下推**：只有 `SUM(cnt) > 0` 下推，`Total > Threshold` 在 Go 侧执行。
13. **检测时间取游标而非执行时刻**：保证补投幂等。
14. **`dedup_key` 由租户 + 规则 + 主体实例决定**：实例串为 `model:dimension:item:clientID:userID`，取自事件首条命中，标识列恒非空（具体值或 `anonymous`）；命中哪个条件不进入指纹，主体实例不同则互不抑制。
15. **通知投递在状态变更提交之前**：投递失败即回滚，事件留在 `pending`。
16. **`suppressed` 与 `closed` 语义不可互换**：前者可清理，后者是历史。
17. **清理保留期非法必须中断**：不得以 0 保留期删数据。
18. **写路径提交后必须发布变更信号**：否则其他进程会长期使用旧编译缓存（兜底最长 5 分钟）。

## 13. 失败模式与降级

| 失败点 | 行为 | 是否影响主流程 |
| --- | --- | --- |
| 规则编译失败（组内冲突） | 写路径 400；运行期 `loadGroup` 返回错误 | 运行期该组识别失败 |
| 目标模型未注册 | 写路径 400（`CodeTagRuleModelNotRegistered`） | 是（拒绝落库） |
| 身份规则同类已存在 | 写路径 400（先查后写，部分唯一索引兜底） | 是（拒绝落库） |
| 样例未预置 | 告警后放行写路径 | 否（仅降级） |
| 未预置样例且规则含 `sqlite.query` | 运行期校验同样跳过 | 否 |
| `crypto.reveal` 缺权限 | 写路径 400（fail-closed） | 是 |
| 识别求值报错 | `tagStage` 告警并保留原 `Tags` | 否（best-effort） |
| 身份识别求值报错 | `identityStage` 告警，保留成功提取的那一类取值，另一类按 `anonymous` 落库 | 否（best-effort） |
| 身份规则输出非字符串 / 未定义 / 空串 | 视为未命中，落库为 `anonymous` | 否 |
| 标识取值超过 255 字节 | 记告警并归一为 `anonymous` | 否 |
| 无启用规则 | 记 `skips{no_rules}`，返回空标签 | 否 |
| 同租户同主体的事件规则已存在 | 写路径 400（错误码 1207，先查后写，唯一索引 `uq_tag_event_rules_tenant_subject` 兜底） | 是（拒绝落库） |
| 事件条件集合非法 | 单字段必填/越界：写路径 400（1002，详情键含 `Conditions[i].<字段>`）；重名或表达式不可解析：写路径 400（1201，逐条 `Index` + `Message`） | 是（拒绝落库） |
| 规则停用或无启用条件 | 该规则不参与检测（不组装查询分支） | 否 |
| 检测 SQL 失败 | 任务返回错误 → asynq 重试 | 本轮无事件，下轮重试 |
| 条件表达式非法 | 记 `skips{invalid_condition}` 并跳过该条件 | 否（其余条件继续） |
| 条件阈值非正 | 记 `skips{invalid_threshold}` 并跳过 | 否 |
| 事件落库失败 | 任务返回错误 → 重试 | 是（本轮事件丢失） |
| 抑制事务内通知投递失败 | 事务回滚，事件保持 `pending` | 否（下轮重估） |
| 清理保留期解析失败 | 返回错误，本轮不清理 | 否（数据保留） |
| 变更信号发布失败 | 只告警，不阻断 | 否（靠 5 分钟兜底） |
| 缓存收敛键无法解析 | 告警 + 全量失效 | 否（收敛范围变大） |

## 14. 源码索引

| 主题 | 文件 |
| --- | --- |
| 引擎与缓存 | `internal/domain/tagengine/engine.go` |
| 契约与查询路径 | `internal/domain/tagengine/validate.go`、`internal/domain/tagengine/rule.go` |
| 分组编译 | `internal/domain/tagengine/group.go` |
| 单规则编译 | `internal/domain/tagengine/rule.go` |
| 校验与提示映射 | `internal/domain/tagengine/validate.go` |
| 字段元信息 | `internal/domain/tagengine/inputmeta.go` |
| 字段 lint | `internal/domain/tagengine/inputlint.go` |
| 输入文档 | `internal/domain/tagengine/input.go` |
| 样例校验 | `internal/domain/tagengine/sample.go` |
| 样例懒供给 | `internal/domain/tagengine/samples.go` |
| 模型注册表（含维度声明） | `internal/domain/tagengine/registry.go` |
| 内置函数 | `internal/domain/tagengine/builtin.go`、`internal/domain/tagengine/reveal.go`、`internal/domain/tagengine/sensitive_builtin.go`、`internal/domain/tagengine/codec_builtin.go` |
| 事件检测与聚合 | `internal/domain/tagengine/event.go` |
| 配置 | `internal/domain/tagengine/config.go` |
| 变更收敛 | `internal/domain/tagengine/engine.go` |
| 规则模型 | `internal/models/tag/tag_rule.go`、`internal/models/tag/tag_rule_version.go`、`internal/models/tag/tag_rule_sample.go` |
| 事件模型 | `internal/models/tag/tag_event_rule.go`、`internal/models/tag/tag_event_record.go`、`internal/models/tag/tag_summing.go` |
| 标识模型 | `internal/models/network/identity.go` |
| 枚举取值 | `internal/models/enum.go`（`TagRuleKind`、`DimensionClientID` / `DimensionUserID`） |
| 规则视图 | `internal/adapter/http/views/tag/tag_rule.go` |
| 事件视图 | `internal/adapter/http/views/tag/tag_event_rule.go`、`internal/adapter/http/views/tag/tag_event_record.go` |
| 检测任务 | `internal/adapter/worker/handlers/tag_event/detect.go` |
| 抑制任务 | `internal/adapter/worker/handlers/tag_event/suppress.go` |
| 清理任务 | `internal/adapter/worker/handlers/tag_event/cleanup.go` |
| 打标阶段 | `internal/adapter/worker/processors/flow/tag.go` |
| 身份阶段 | `internal/adapter/worker/processors/flow/identity.go` |
| 流水线装配（阶段顺序） | `internal/adapter/worker/processors/flow/handler.go` |
| core 表结构 | `internal/migrations/core/001_init.sql` |
| ClickHouse 聚合 | `internal/migrations/raw/001_init.sql` |
| 调度默认值 | `internal/cmd/default_config.go` |
| 变更总线绑定 | `internal/cmd/hotsync_bindings.go` |
