# 标签引擎与事件生命周期

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/tagengine`、`internal/models/tag`、`internal/adapter/worker/handlers/tag_event`、`internal/adapter/http/views/tag`、`internal/migrations/core/001_init.sql`、`internal/migrations/raw/001_init.sql`

> 面向：需要维护标签规则、排查标签事件不触发或误触发、调整阈值与抑制策略的后端研发与运维。
> 目标：读完能回答——一条 Rego 规则从草稿到生效要过哪些校验；引擎在哪里执行、输入文档里有什么；标签如何按窗口聚合成事件；`pending/alerting/suppressed/closed` 四态由谁驱动；改动规则后缓存如何收敛。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准；面向使用者的规则编写与告警验证步骤见 `docs/curated/tutorials/02-rego-basics.md`、`docs/curated/tutorials/03-first-tag.md` 与 `docs/curated/tutorials/04-tag-event-lifecycle.md`，本文不重复操作步骤。

## 1. 结论摘要

标签引擎是「规则编译成 OPA 查询 → 对流量模型实例求值 → 写出标签 → 按分钟聚合 → 按条件窗口判定 → 抑制 → 告警」的两段式链路：

1. **规则契约只有三件事**：`package zki`、必须产出 `tags` 规则、引擎查询固定为 `data.zki.tags`。`tags` 可用 `contains`、整体赋值或部分集赋值，但同一规则组内不得同时出现互相冲突的整体赋值。
2. **规则按 `(租户, 模型)` 分组**：分组键为 `tenant:model`，写入期校验的是「变更后的整组」，运行期加载的也是整组。跨规则冲突在写入期就被拦下，而不是等到求值报错。
3. **四层校验 + 两道门禁**：语法 → 契约 → 模型字段 lint → 运行期样例试跑；门禁是「目标模型必须已注册」与「`crypto.reveal` 字段必须由本次操作人持有明文权限」。
4. **标签值是字符串字面量**：`tags contains <值>` 的值、以及整体赋值中的每个元素都必须是字符串字面量；`crypto.reveal` 的字段名同样必须是字面量。这条收紧规则让标签保持「静态可审计」，也让解密范围可以在写入期一次性授权。
5. **求值是尽力而为的**：worker 的 `tagStage` 对每条 HTTP/1.1 与 HTTP/2 明文记录逐条调用 `RecognizeWithDetail`，失败只告警并保留原字段，绝不中断入库流水线。
6. **聚合发生在 ClickHouse**：`http_transports_2_tag_summings_mv` 与 `http2_transports_2_tag_summings_mv` 把命中标签按 `(tenant, minute, model, dimension, item, tags)` 折叠成 `SummingMergeTree` 行，同时用 `groupArray(id)` 保留原始记录 ID。
7. **检测是一条 UNION ALL SQL**：所有启用条件被拼成单条 `UNION ALL` 查询，窗口内 `SUM(cnt) > 0` 的分组全部回传，阈值判定在 Go 侧做（`Total > Threshold`），因此「未命中但贴近阈值」也可观测。
8. **抑制以指纹为单位**：`dedup_key = SHA-256(tenant + ruleID + 排序后的 model:dimension:item)`，同一指纹在规则的 `suppress_window` 内只告警一次，其余转 `suppressed`。
9. **状态机由两个定时任务驱动**：`tag:event:detect`（默认每分钟）产出 `pending` 事件，`tag:event:suppress`（默认每分钟）把 `pending` 收敛为 `alerting` / `suppressed` / `closed`，并在事务提交前投递通知任务。
10. **热加载靠缓存失效而非重编译推送**：写路径提交后经配置变更总线发布 `tenant:model` 精准键，各进程失效本地编译缓存，下次识别时按 DB 最新规则懒重编译。

一句话概括：**规则先被编译成按租户与模型隔离的 OPA 查询，流量落地时逐条打标；标签在 ClickHouse 按分钟折叠，事件检测按条件窗口把折叠结果重新判定为事件，再经指纹抑制决定是否告警。**

## 2. 边界与职责

| 属于本主题 | 不属于本主题 |
| --- | --- |
| Rego 规则契约、校验流水线、写路径与版本快照 | 前端 Rego 编辑器交互细节（见前端文档） |
| 引擎缓存、分组编译、识别求值与指标埋点 | 抓包与 TCP 流重组（见 `system-overview` 与采集相关文档） |
| 标签聚合表与物化视图口径 | 标签维度值的业务含义（见生成参考页） |
| 事件条件的表达式、窗口、阈值、`match_all` 语义 | 通知渠道配置与模板渲染（见 `notification-delivery.md`） |
| 抑制指纹、状态流转、清理策略 | 通知重试与幂等（同上） |

明确不提供的能力：

- 不支持在规则里自行访问数据库或网络；唯一的外部访问入口是 `sqlite.query`（见 `datasource-system.md`）。
- 不支持规则级别的资源配额（单条规则的求值耗时与内存无独立上限）。
- 不支持「规则试运行结果回写为预期断言」；样例校验只判「跑不跑得动」，不判「标签对不对」。

## 3. 总体架构

```mermaid
flowchart LR
  subgraph Web["web 进程"]
    V["views/tag 规则与事件接口"]
    E1["tagengine.Engine"]
    HS["hotsync Bus"]
  end
  subgraph Worker["worker 进程"]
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
  TS --> E2
  E2 -->|"读启用规则"| R
  V --> R
  V --> RV
  V --> S
  V --> ER
  V --> EC
  DET -->|"读条件"| EC
  DET -->|"UNION ALL 查询"| SUM
  DET -->|"写 pending"| EV
  SUP -->|"group-select + 批量更新"| EV
  SUP -->|"投递通知"| NFY
  CLN -->|"删除 suppressed"| EV
  EV --> EVH
```

图中有三条独立路径，读图时不要混淆：写路径（`views/tag` → 校验 → 落库 → 发布变更）、识别路径（`flow.tagStage` → 引擎 → 写出 `Tags`/`TagRules` 字段）、事件路径（定时任务 → ClickHouse 聚合 → 事件表 → 通知）。三条路径共享同一份规则数据，但只有识别路径在高吞吐热路径上。

组件职责：

| 组件 | 职责 | 关键文件 |
| --- | --- | --- |
| 引擎 | 分组缓存、编译、求值、指标 | `internal/domain/tagengine/engine.go` |
| 分组编译 | 组级合并查询 + 逐规则查询 + 解密字段并集 | `internal/domain/tagengine/group.go` |
| 校验 | 语法/契约/组级语义/标签字面量/`reveal` 字面量 | `internal/domain/tagengine/validate.go` |
| 输入构建 | 模型 JSON → `input` 文档，剔除敏感字段 | `internal/domain/tagengine/input.go` |
| 字段元信息 | 反射推导扁平字段、类型、敏感标记 | `internal/domain/tagengine/inputmeta.go` |
| 字段 lint | `input.<field>` 引用检查（warning 级） | `internal/domain/tagengine/inputlint.go` |
| 样例校验 | 反序列化样例 → 组级评估 → 收集错误 | `internal/domain/tagengine/sample.go` |
| 内置函数 | `sqlite.query`、`crypto.reveal`、`codec.parse` | `internal/domain/tagengine/builtin.go` 等 |
| 事件检测 | 条件 → SQL → 命中分组 → 事件聚合 | `internal/domain/tagengine/event.go` |
| 检测任务 | 加载条件、过滤非法项、埋点、落库 | `internal/adapter/worker/handlers/tag_event/detect.go` |
| 抑制任务 | 单事务内批量状态流转 + 投递通知 | `internal/adapter/worker/handlers/tag_event/suppress.go` |
| 清理任务 | 删除过期 `suppressed` | `internal/adapter/worker/handlers/tag_event/cleanup.go` |
| 规则视图 | 校验、dry-run、版本、批量启停 | `internal/adapter/http/views/tag/tag_rule.go` |

## 4. 数据模型与存储

### 4.1 core 库表

`tag_rules`（`internal/migrations/core/001_init.sql`）：

| 字段 | 作用 | 备注 |
| --- | --- | --- |
| `tenant_name` / `model` / `name` | 分组三元组 | `UNIQUE (tenant_name, model, name)` |
| `rego` | 规则源码 | `TEXT`，接口层上限 64 KiB |
| `reveal_fields` | 允许经 `crypto.reveal` 读取的字段名 | `JSONB`，默认 `[]`；空集合即全拒绝 |
| `enabled` | 是否启用 | 引擎只读取 `enabled = true` |
| `description` | 意图说明 | 最长 512 |

`tag_rule_versions` 保存更新/回滚前的快照，版本号按规则内自增，最多保留 30 条（`tag.MaxTagRuleVersions`）；`tag_rule_samples` 存「目标模型实例的 JSON」，按 `(tenant_name, model, name)` 唯一，运行期样例校验只读同租户同模型的样例。

`tag_event_rules` / `tag_event_conditions`：

| 表 | 关键字段 | 说明 |
| --- | --- | --- |
| `tag_event_rules` | `match_all`、`suppress_window`、`notification_group_id`、`notification_target_id` | `suppress_window` 单位纳秒，DB 默认 `3600000000000`（1 小时），显式 0 表示不抑制 |
| `tag_event_conditions` | `model`、`dimension`、`item`、`window`、`threshold`、`expression`、`enabled` | 租户由所属规则承载，条件自身不冗余存储 |
| `tag_event_rule_versions` | `conditions` | 条件集合以 JSON 文本快照，供回滚重建 |

`tag_event_records` / `tag_event_record_hits`：

| 字段 | 作用 | 备注 |
| --- | --- | --- |
| `tenant_name` / `rule_id` | 归属 | 规则删除级联删除事件 |
| `rule_name` / `match_all` | 触发时快照 | 后续改规则不影响历史事件 |
| `dedup_key` | 抑制指纹 | `CHAR(64)`，SHA-256 十六进制 |
| `status` | 事件状态 | `pending/alerting/suppressed/closed` |
| `detected_at` | 检测时间 | 取自调度游标时间点，不是实际执行时刻 |
| `hits.ids` | 命中分组原始记录 ID | `JSONB`，由检测 SQL `arrayDistinct(arrayFlatten(groupArray(ids)))` 去重聚合 |

`tag_event_record_hits.condition_id` 刻意不建数据库外键：规则更新会删除并重建条件，级联或限制删除都会破坏既有命中数据或阻断更新，因此只在 ORM 层保留关联。

### 4.2 ClickHouse 聚合

`tag_summings` 是 `SummingMergeTree`，排序键 `(tenant, minute, model, dimension, item, tags)`，按天分区、30 天 TTL；`cnt` 为 `UInt32`，`ids` 为 `Array(UUID)` 且恒满足 `length(ids) == cnt`。两个物化视图分别从 `http_transports` 与 `http2_transports` 写入，用 `ARRAY JOIN` 把指纹与 API 展开成 `dimension`/`item` 行：

```sql
ARRAY JOIN arrayFilter(x -> x.2 != '', [
  ('fpTcpClientSig', fp_tcp_client_sig),
  ('fpTcpServerSig', fp_tcp_server_sig),
  ('api', if(api = '', '', concat(method, ' ', api)))
]) AS sig
WHERE length(tags) > 0
GROUP BY tenant, minute, model, dimension, item, tags
```

`dimension_summings` 是 180 天的按天汇总，只保留 `hits` 与首末分钟，供列表与趋势查询，避免触碰分钟级明细表。

## 5. 规则模型与输入文档

### 5.1 契约

```text
package zki

tags contains "http-login" if {
    input.method == "POST"
    input.path == "/v1/login"
}
```

- 包名固定 `zki`（`base.GlobalPrefix`），解析后路径为 `data.zki`。
- 必须有 `tags` 规则；`contains`、`tags := {...}`、部分集赋值均可，但同组内不得冲突。
- 引擎只取第一个表达式的 `[]any`，逐项断言字符串，排序去重后返回。
- 若结果不是数组（例如规则写成了对象），`extractTags` 直接返回空，不报错。

### 5.2 输入文档

`BuildInput` 优先调用目标模型的 `Inputer.TagRecogInput()`，否则 `json.Marshal` → `json.Unmarshal` 成 `map`（键即 json tag），最后经 `WithoutSensitiveFields` 剔除敏感字段：

| 字段类型 | 是否出现在 `input` | 明文获取方式 |
| --- | --- | --- |
| 普通字段 | 是 | 直接读 `input.<field>` |
| `serializer.Crypto`（`crypto` tag） | 否 | `crypto.reveal("<json字段名>")` |
| `serializer.S3Crypto`（`s3crypto` tag） | 否 | `crypto.reveal("<json字段名>")`，按对象键下载解密 |
| `serializer.Hash` | 是 | 只提供不可解密的 HMAC 摘要 |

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

- 创建与更新都在「变更后的组」上校验，`buildTagRuleGroup` 从 DB 读出同租户同模型的其他启用规则并并入候选，再做组级语义编译。
- 更新与回滚都会先把当前内容写成新版本（`MAX(version) + 1`），再写入新内容，然后裁剪到 30 条。
- 删除在单事务内先删版本再删规则；规则不存在或不属于当前租户视为成功跳过（幂等）。
- 批量启用是唯一会「重跑校验」的状态变更：启用后该规则进入组编译集合，因此必须验到组级可编译，并同时重算 `reveal_fields`（历史规则缺声明集合时需在本次授权）。

### 6.1 写路径的后置动作

任何写操作（创建/更新/删除/启停/回滚）在 DB 提交后调用 `notifyTagRuleChange`：

1. 取当前请求租户与规则模型，组成 `tenant:model`。
2. 经 `deps.HotSync.Publish(hotsync.ScopeTagRule, tenant, key, reason)` 发布信号；总线先同步收敛本进程缓存，再广播给其他进程。
3. 发布失败只记告警，不回滚已提交的变更；兜底由每 5 分钟的周期收敛保证。
4. 未注入总线（测试环境）时直接跳过。

### 6.2 引擎缓存与收敛

- 缓存是 `sync.Map`，键 `tenant:model`，值是 `*compiledGroup`（组级合并查询 + 逐规则查询 + 解密字段并集）。
- `loadGroup` 未命中时从 DB 读启用规则并编译；编译失败直接返回错误，不缓存半成品。
- `Reconcile(key)`：空键 → `InvalidateAll`；`tenant:model` → `Invalidate`；键无法解析 → 记告警并 `InvalidateAll`（宁多失效，不漏失效）。
- web 与 worker 都绑定 `ScopeTagRule`，兜底间隔 5 分钟（`hotSyncDefaultResync`）。

## 7. 校验流水线

```mermaid
flowchart TD
  A["候选规则"] --> B{"目标模型已注册"}
  B -->|"否"| X1["400 未注册模型"]
  B -->|"是"| C["构建变更后的规则组"]
  C --> D["逐条 InspectRego"]
  D --> D1["语法：RegoV1 解析"]
  D1 --> D2["契约：package zki + tags 规则"]
  D2 --> D3["字面量：标签值 / reveal 字段"]
  D3 --> E["组级 CompileGroup"]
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
| 契约 | 包名 `data.zki`、存在 `tags` 规则、`CompileModulesWithOpt` 语义编译、标签值与 `reveal` 字段名字面量 | 错误 | 同上 |
| 组级语义 | `CompileGroup` 编译整组，拦截「两条规则同时整体赋值 `tags`」等跨规则冲突 | 错误 | 写路径 / 组 dry-run |
| 模型字段 | `LintInputRefs` 检查 `input.<field>` 是否存在；敏感字段被直接引用时改提示改用 `crypto.reveal` | 告警（不阻断） | 仅 `POST /tag/rule/validate` |
| 试运行 | `ValidateGroupRuntime` 用 `tag_rule_samples` 反序列化后逐样例组级评估 | 错误 | 写路径（任何状态变更） |
| 明文授权 | `authorizeTagRuleRevealFields`：仅对相对既有声明**新增**的字段按操作人 `plaintext:{crypto|s3}:{model}:{field}` + `READ` 逐项校验 | 错误（fail-closed） | 写路径 |

三条容易被忽略的语义：

- **为什么只校验新增的 `reveal` 字段**：规则是租户的产物，运行期不绑定个人；已授权字段不应随编辑人变化反复校验，只有「新引入的解密读取」才需要由本次操作人自己具备权限。差集由 `addedRevealFields` 计算。
- **为什么先校验再看权限**：契约把 `crypto.reveal` 的参数限制为字面量，因此非法写法会优先得到契约错误，而不是含糊的权限错误。
- **无样例时为什么放行**：`ErrSampleNotProvisioned` 属降级放行，只记告警；规则仍有语法与契约保障，补样例后自动恢复运行期保障。

### 7.1 dry-run 与正式识别的差异

| 维度 | 正式识别 | 单规则 dry-run | 组 dry-run |
| --- | --- | --- | --- |
| 规则来源 | DB 启用规则 | 请求体候选规则 | 请求体候选组 |
| 编译选项 | 默认 | `StrictBuiltinErrors(true)` | `StrictBuiltinErrors(true)` |
| 输入 | `BuildInput(实例)` | 请求体 `input`（按字段权限过滤后绑定秘密表） | 同左 |
| 数据源池 | 目标记录租户的池 | 请求租户的池 | 请求租户的池 |
| 落库 | 不涉及 | 不落库、不影响缓存 | 同左 |

dry-run 的秘密表不是无条件绑定：`BindSensitiveInputFiltered` 按字段权限过滤，否则「有规则 dry-run 权限」就等于「能读任意明文」。

## 8. 规则执行

```mermaid
sequenceDiagram
  participant S as "flow.tagStage"
  participant E as "tagengine.Engine"
  participant DB as "core PostgreSQL"
  participant O as "OPA 组级查询"
  participant M as "metrics"
  S->>E: RecognizeWithDetail(ctx, transport)
  E->>E: extractTenant → tenant
  E->>E: TypeKey → model
  E->>E: 查缓存 tenant:model
  alt 缓存未命中
    E->>DB: 读 enabled 规则
    E->>E: CompileGroup（组级 + 逐规则）
  end
  E->>E: BuildInput（剔除敏感字段）
  E->>E: 绑定租户池 / 对象键授权 / 解密字段范围
  E->>O: Eval(input)
  O-->>E: 标签集合
  E->>M: evaluations / findings / duration / rule_hits
  E-->>S: GroupDetailResult{Tags, Rules}
  S->>S: 写 Tags 与 TagRules（标签→规则 ID）
```

关键点：

- **租户从目标实例推导**：先读 `TenantName` 字符串字段，其次 `Tenant`（当其为字符串），都没有则回退 `base.DefaultTenant`。
- **模型键由反射推导**：未注册模型查不到规则，自然得到空组，`Recognize` 记 `skips{no_rules}` 后返回空，而不是报错。
- **组级 + 逐规则双编译**：`Recognize` 只跑组级合并查询（吞吐优先）；`RecognizeWithDetail` 先跑组级再逐条跑单规则，用于「标签 → 规则」归属与审计。逐规则查询与组级查询共享同一份 `ctx`（含解密缓存）。
- **安全边界绑定顺序**：`withRevealContext` 必须在 `WithSensitiveTarget` 之前——敏感字段上下文会固化当时的 ctx，之后再绑授权器不生效。
- **指标口径**：每条受检记录只记一次 `evaluations`（hit/miss/error）与一次耗时；命中时另记 `findings`（标签数）、`rule_hit_share`；逐规则场景另记 `rule_hits` 与 `tags_per_record`。无规则组不算受检单元。
- **失败即透传**：`tagStage` 收到错误只记告警，保留记录原有 `Tags`/`TagRules`，流水线继续。

## 9. 事件聚合

### 9.1 条件到 SQL

`BuildDetectionQuery` 把每条有效条件构造成一个子查询，再用 `db.Raw("? UNION ALL ?", ...)` 合并：

```sql
SELECT ? AS condition_id, tenant, model, dimension, item,
       SUM(cnt) AS total,
       arrayDistinct(arrayFlatten(groupArray(ids))) AS ids
FROM tag_summings
WHERE tenant = ?
  AND minute >= ? AND minute <= ?          -- UTC 微秒精度字符串
  AND has(tags, ?) [AND has(tags, ?) ...]  -- 表达式树
  [AND model = ?] [AND dimension = ?] [AND item = ?]
GROUP BY tenant, model, dimension, item
HAVING SUM(cnt) > 0
```

- 表达式 `A AND B OR NOT C` 由 `tag.ParseBoolExpr` 解析为 `BoolExpr`，再翻译成 GORM `clause` 表达式树：每个标签标识符变成 `has(tags, ?)`，`AND`/`OR`/`NOT`/括号由 `clause.And/Or/Not` 与嵌套表达产生，参数绑定交给 GORM。
- 阈值**不下推**：`HAVING` 只过滤掉 `SUM(cnt) = 0` 的分组，低于阈值的分组也回传，交给 `GroupEvents` 过滤。这样「未命中贴近阈值」才有样本，且扫描量与按阈值过滤完全一致。
- 时间窗口边界经 `database.ToUTCDatetime64(now, 6)` 格式化为 UTC 微秒字符串，避免驱动时区差异。

### 9.2 阈值判定与事件成型

```mermaid
flowchart LR
  Q["UNION ALL 结果"] --> G["按 condition_id 分桶"]
  G --> T{"Total > Threshold"}
  T -->|"否"| SKIP["丢弃（但进 ConditionStat）"]
  T -->|"是"| MA{"规则 match_all"}
  MA -->|"false"| ONE["每个命中分组生成一条事件"]
  MA -->|"true"| ALL{"同规则所有条件均有命中"}
  ALL -->|"是"| MERGE["生成一条事件，Hits 汇总全部命中分组"]
  ALL -->|"否"| DROP["整条规则不触发"]
```

- `threshold <= 0` 的条件在加载阶段就被跳过（`skips{invalid_threshold}`），不会被赋予任何内置缺省阈值。
- 表达式非法（解析失败）的条件同样在加载阶段跳过（`skips{invalid_condition}`），检测 SQL 构造阶段再兜底跳过一次。
- `ConditionStat` 对**所有**有效条件产出统计（含未命中），字段是 `MaxTotal` 与 `Hit`，用于「超出阈值的相对余量」与「阈值贴近度」两类指标。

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
  H->>DB: 读启用条件（Preload 规则）
  H->>H: 过滤非法表达式 / 非正阈值（记 skips）
  H->>CH: UNION ALL 单次查询
  CH-->>H: 命中分组（含 ids）
  H->>H: GroupEvents + conditionStats
  H->>H: 逐条件埋点（命中余量 / 阈值贴近度）
  alt 有事件
    H->>EV: 单事务批量 Create（status=pending）
  end
```

这条时序解释了为什么检测是「一次查询 + 一次批量写」：条件再多也只有一个往返，事件再多也只有一个事务。代价是单次查询的复杂度随条件数线性增长，条件极多时需要关注 ClickHouse 侧耗时。

### 9.4 事件落库

`toEventModel` 计算 `DedupKey`、状态固定 `pending`、`DetectedAt` 透传游标时间，命中明细逐条映射为 `tag_event_record_hits`；`persistEvents` 在单事务内 `Create` 记录（GORM 关联级联插入明细）。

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

1. **契约三元组不可放宽**：`package zki`、存在 `tags` 规则、查询 `data.zki.tags`。
2. **标签值与 `reveal` 字段名必须是字面量**：否则标签失去静态可审计性，解密范围无法在写入期授权。
3. **写入期校验的是「变更后的整组」**：只校验单条规则会放过跨规则冲突。
4. **`reveal_fields` 空集合等于全拒绝**：历史规则未声明即无法解密，这是 fail-closed 的默认。
5. **安全边界必须在 `WithSensitiveTarget` 之前绑定**：顺序颠倒会让授权器失效。
6. **阈值判定不在 SQL 下推**：只有 `SUM(cnt) > 0` 下推，`Total > Threshold` 在 Go 侧执行。
7. **检测时间取游标而非执行时刻**：保证补投幂等。
8. **`dedup_key` 由租户 + 规则 + 排序后的命中分组决定**：命中分组集合相同即视为同一事件键。
9. **通知投递在状态变更提交之前**：投递失败即回滚，事件留在 `pending`。
10. **`suppressed` 与 `closed` 语义不可互换**：前者可清理，后者是历史。
11. **清理保留期非法必须中断**：不得以 0 保留期删数据。
12. **写路径提交后必须发布变更信号**：否则其他进程会长期使用旧编译缓存（兜底最长 5 分钟）。

## 13. 失败模式与降级

| 失败点 | 行为 | 是否影响主流程 |
| --- | --- | --- |
| 规则编译失败（组内冲突） | 写路径 400；运行期 `loadGroup` 返回错误 | 运行期该组识别失败 |
| 目标模型未注册 | 写路径 400（`CodeTagRuleModelNotRegistered`） | 是（拒绝落库） |
| 样例未预置 | 告警后放行写路径 | 否（仅降级） |
| 未预置样例且规则含 `sqlite.query` | 运行期校验同样跳过 | 否 |
| `crypto.reveal` 缺权限 | 写路径 400（fail-closed） | 是 |
| 识别求值报错 | `tagStage` 告警并保留原 `Tags` | 否（best-effort） |
| 无启用规则 | 记 `skips{no_rules}`，返回空标签 | 否 |
| 检测 SQL 失败 | 任务返回错误 → asynq 重试 | 本轮无事件，下轮重试 |
| 条件表达式非法 | 记 `skips{invalid_condition}` 并跳过该条件 | 否（其余条件继续） |
| 条件阈值非正 | 记 `skips{invalid_threshold}` 并跳过 | 否 |
| 事件落库失败 | 任务返回错误 → 重试 | 是（本轮事件丢失） |
| 抑制事务内通知投递失败 | 事务回滚，事件保持 `pending` | 否（下轮重估） |
| 清理保留期解析失败 | 返回错误，本轮不清理 | 否（数据保留） |
| 变更信号发布失败 | 只告警，不阻断 | 否（靠 5 分钟兜底） |
| 缓存收敛键无法解析 | 告警 + 全量失效 | 否（收敛范围变大） |

## 14. 已知不足与改进建议

**14.1 逐规则求值放大热路径成本。** `tagStage` 用 `RecognizeWithDetail`，在组级合并查询之外对每条规则再跑一次查询。规则数增长时单条流量记录的求值次数线性增长，而逐规则结果主要用于「标签 → 规则 ID」归属。建议：同一份 `ctx` 内把组级与逐规则求值分离到采样路径，或在组级求值后用规则名注入的方式反推归属。

**14.2 `extractTags` 静默吞掉非数组结果。** 规则若把 `tags` 写成对象或标量，引擎返回空标签且不报错，表现为「规则明明命中却不打标」。建议：在契约层直接要求 `tags` 产出集合语义，或在求值后对非数组做一次告警埋点。

**14.3 单条规则无资源配额。** OPA 求值耗时完全取决于规则本身，没有单规则超时或结果规模上限；一条写坏的规则（如笛卡尔式 `some` 展开）可以拖慢整条流水线。建议：为每组建一次求值设置 per-record 预算，并在指标中记录规则级耗时分布。

**14.4 字段 lint 只在 validate 接口生效。** 写路径不复用 `LintInputRefs`，因此「引用了不存在的 `input` 字段」这类拼写错误仍可落库，只在实际求值时表现为标签永不命中。建议：把 lint 的 warning 一并返回写路径响应，至少在前端可见。

**14.5 阈值与窗口的语义边界只在接口层校验。** 直接改库可以写入 `threshold <= 0` 或超大 `window`，检测任务只是跳过该条件并记跳过埋点，没有错误上报。建议：在加载条件时对非法项产出一条显式告警指标，而不是静默跳过。

**14.6 抑制算法的锚只看最早 `alerting`。** 长期告警的键若锚点记录被人工关闭，覆盖窗口会重算，可能导致一次额外告警。建议：明确「人工关闭是否重置抑制窗口」的产品语义，并在文档与 UI 上写清。

**14.7 检测与抑制各一分钟，事件可见延迟可达两分钟。** 两个任务串行接力，最坏情况（检测与抑制恰好在同一分钟内错开）会让告警延迟接近两分钟。建议：把抑制评估改为检测任务成功后的即时投递，或用更短间隔的两段调度。

**14.8 事件与规则版本没有强关联。** 事件只快照 `rule_name`/`match_all` 与命中明细，没有记录触发时的规则版本号；排障时无法直接定位「是哪一版规则产生的这条事件」。建议：在 `tag_event_records` 增加规则版本快照字段。

## 15. 源码索引

| 主题 | 文件 |
| --- | --- |
| 引擎与缓存 | `internal/domain/tagengine/engine.go` |
| 分组编译 | `internal/domain/tagengine/group.go` |
| 单规则编译 | `internal/domain/tagengine/rule.go` |
| 校验与提示映射 | `internal/domain/tagengine/validate.go` |
| 字段元信息 | `internal/domain/tagengine/inputmeta.go` |
| 字段 lint | `internal/domain/tagengine/inputlint.go` |
| 输入文档 | `internal/domain/tagengine/input.go` |
| 样例校验 | `internal/domain/tagengine/sample.go` |
| 样例懒供给 | `internal/domain/tagengine/samples.go` |
| 模型注册表 | `internal/domain/tagengine/registry.go` |
| 内置函数 | `internal/domain/tagengine/builtin.go`、`internal/domain/tagengine/reveal.go`、`internal/domain/tagengine/sensitive_builtin.go`、`internal/domain/tagengine/codec_builtin.go` |
| 事件检测与聚合 | `internal/domain/tagengine/event.go` |
| 配置 | `internal/domain/tagengine/config.go` |
| 变更收敛 | `internal/domain/tagengine/reconciler.go` |
| 规则模型 | `internal/models/tag/tag_rule.go`、`internal/models/tag/tag_rule_version.go`、`internal/models/tag/tag_rule_sample.go` |
| 事件模型 | `internal/models/tag/tag_event_rule.go`、`internal/models/tag/tag_event_record.go`、`internal/models/tag/tag_summing.go` |
| 规则视图 | `internal/adapter/http/views/tag/tag_rule.go` |
| 事件视图 | `internal/adapter/http/views/tag/tag_event_rule.go`、`internal/adapter/http/views/tag/tag_event_record.go` |
| 检测任务 | `internal/adapter/worker/handlers/tag_event/detect.go` |
| 抑制任务 | `internal/adapter/worker/handlers/tag_event/suppress.go` |
| 清理任务 | `internal/adapter/worker/handlers/tag_event/cleanup.go` |
| 打标阶段 | `internal/adapter/worker/processors/flow/tag.go` |
| core 表结构 | `internal/migrations/core/001_init.sql` |
| ClickHouse 聚合 | `internal/migrations/raw/001_init.sql` |
| 调度默认值 | `internal/cmd/default_config.go` |
| 变更总线绑定 | `internal/cmd/hotsync_bindings.go` |
