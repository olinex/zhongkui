# 领域模型：实体、关系与生命周期

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/models`、`internal/migrations/core/001_init.sql`、`internal/migrations/raw/001_init.sql`、`docs/generated/reference/schema/index.md`、`agent-docs/go-platform.md`、`internal/pkg/base/consts.go`

> 面向：需要判断「某个字段属于哪个实体」「删掉一个对象会连带删掉什么」「这条数据属于哪个租户」的后端研发、运维与安全审查。
> 目标：读完能回答——系统有哪些实体、按域怎么分组；每个实体归属哪个租户维度、怎么生怎么灭；外键与级联在哪里替你兜底、哪里不兜底；字段定义该去哪个生成页查。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准。表格只列关键列，完整列定义见 `docs/generated/reference/schema/`（每张表一页）。

## 1. 结论摘要

zhongkui 的领域模型是「一个租户基表 + 四个域（组织 / 流量 / 标签告警 / AI）+ 两个库 + 三处外部状态」的结构，关键判断如下：

1. **租户是唯一的横向切分维度**。绝大多数业务表都带 `tenant_name` 列并外键引用 `tenants(name)`；租户不是「分组标签」，而是外键、索引与授权判定的共同锚点。
2. **两个数据库分工固定**：core（PostgreSQL）承载配置、规则、AI 与知识库，共 54 张表（含 2 张 staging 影子表）；raw（ClickHouse）承载流量与聚合，共 22 张表与 3 个物化视图。跨库没有外键，只有 `tenant` 列语义对齐。
3. **配置态与运行态分离**。采集器（`capturers`）只在 core 库留元数据，配置与上报状态在 etcd（`reporter/{tenant}/{name}/{version}/cfg|sts`）；API 树的历史批次在 raw 库，最新一份快照在 core 库的 `*_head` 表。
4. **删除语义分三类**：软删除（`deleted_at`）、硬删除 + 数据库级联、以及「只追加不删除」（事件记录、通知记录、识别反馈、审计事件）。三类混用，是最容易误判影响面的地方。
5. **AI 会话的删除是硬删除而非软删除**。`agent_sessions` 有 `deleted_at` 列，但 `session.Store.DeleteSession` 用 `Unscoped()` 物理删除会话行及其消息、交互、压缩检查点、记忆、运行现场与引擎检查点。
6. **标签事件记录的生命周期短于它的审计价值**：`tag_event_records.rule_id` 是 `ON DELETE CASCADE`，删除事件规则会连带删除历史事件与命中明细；通知记录反而因为没有外键而幸存。
7. **共享数据只有一处**：`system` 租户承载内置技能注册行与四类生成知识，禁止删除、不出现在租户列表，检索侧由 `base.TenantScope` 并入调用方租户范围。
8. **平台级数据用空串表达**：`identification_feedbacks` / `identification_metric_rollups` / `config_change_events` 的 `tenant_name = ''` 表示平台级，因此这三张表**没有**租户外键，隔离只能靠读写路径。
9. **热数据靠 TTL，不靠删除**：raw 库逐包表 24 小时、`http_transports` / `http2_transports` / `network_stacks` 180 天、`tag_summings` 30 天、`dimension_summings` 180 天、`otel_metric_points` 30 天，过期即 `DELETE`，没有行级删除接口。
10. **快照替换而非更新**：`http_api_meta_head` / `http_api_nodes_head` 与两张 staging 影子表成对存在，学习流程先在 staging 写全量再交换表名，读者永远看不到写了一半的树。

一句话概括：**租户切分一切、core 记配置、raw 记流量、etcd 记运行态；配置类靠外键级联收敛，数据类靠 TTL 老化，审计类靠「不删」维持。**

## 2. 边界与职责

| 本文覆盖 | 本文不覆盖 |
| --- | --- |
| 实体清单、分域关系、关键字段、租户归属 | 字段级完整定义（见 `docs/generated/reference/schema/`） |
| 生命周期、删除语义、外键与级联 | 各字段的加密算法与密钥派生（见 `field-encryption-and-kms.md`） |
| 租户边界的判定点与失败码 | 请求链路上的鉴权顺序细节（见 `request-access-control.md`） |
| 状态机取值与迁移方向 | 状态机由谁驱动、调度周期（见 `tag-engine-and-events.md`、`notification-delivery.md`） |
| 存储归属与保留期 | 迁移脚本编写规范（见 `how-to/write-migration.md`） |

明确不在模型层表达的东西：

- **没有跨库外键**。raw 库的 `tenant` 与 core 库的 `tenants.name` 只是同名语义，租户删除不会清理 ClickHouse 中的历史流量。
- **没有逻辑分区表**。所有租户共用同一组物理表，隔离靠列与索引，不靠 schema / database 分库。
- **没有实体基类继承**。`database.BaseModel`（`id` + 时间戳）与 `gorm.Model`（含 `deleted_at`）两种基座并存，用哪个决定该表能否软删除。

## 3. 存储归属

```mermaid
flowchart LR
  subgraph Core["core PostgreSQL"]
    ORG[("组织与身份<br/>14 张表")]
    CFG[("规则 / 通知 / 数据源")]
    AI[("AI 会话与知识库<br/>18 张表")]
    HEAD[("http_api_*_head<br/>+ staging")]
  end
  subgraph Raw["raw ClickHouse"]
    PKT[("逐包表 × 11")]
    TR[("http_transports / http2_transports")]
    SUM[("tag_summings / dimension_summings")]
    APIH[("http_api_meta / http_api_nodes")]
  end
  ETCD[("etcd<br/>采集配置与状态 / HotSync 事件键")]
  S3[("S3<br/>流量正文 / 知识原件 / 报告产出")]
  LEARN["API 树学习<br/>worker apitree"]

  CFG -->|"变更广播"| ETCD
  ETCD -->|"失效缓存 / 重载配置"| ORG
  AI -->|"正文对象键"| S3
  TR -->|"物化视图聚合"| SUM
  LEARN -->|"历史批次"| APIH
  LEARN -->|"整树快照"| HEAD
  TR -->|"正文对象键"| S3
```

这张图回答「一个实体到底存在哪」：判定依据是**写入频率与查询形态**，不是业务归属。逐包数据每秒数十万行且只按时间窗查询，落 ClickHouse；配置每秒个位数变更且要强一致读取，落 PostgreSQL；采集端的运行状态需要被多个进程 Watch，落 etcd；大正文按内容摘要寻址、需要独立生命周期，落 S3。两处写入路径值得单独记住：`tag_summings` 是唯一由物化视图写入的表，应用进程不直接 insert；API 树由 worker 的学习流程同时产出「raw 库历史批次」与「core 库 head 快照」两份，前者按小时过期、后者整表替换。

## 4. 组织与身份

### 4.1 实体关系

```mermaid
erDiagram
  TENANT ||--o{ USER : "owner_tenant 归属"
  TENANT ||--o{ TENANT_INVITATION : "邀请所属租户"
  TENANT ||..o{ GROUP : "owner_tenant 无外键"
  TENANT ||--o{ ACCESS_KEY_TENANT : "密钥生效租户"
  USER ||--o| USER_AVATAR : "一对一 头像"
  USER ||--o{ USER_PASSWORD_RESET : "重置令牌"
  USER ||--o{ ACCESS_KEY : "持有密钥"
  ACCESS_KEY ||--o{ ACCESS_KEY_TENANT : "绑定租户"
  GROUP ||--o{ GROUP_ROLE : "关联"
  ROLE ||--o{ GROUP_ROLE : "被关联"
  ROLE ||--o{ ROLE_PERMISSION : "挂模板"
  RBAC_POLICY_TEMPLATE ||--o{ ROLE_PERMISSION : "被挂载"
  GROUP ||..o{ RBAC_POLICY : "物化 p 行"
  USER ||..o{ RBAC_POLICY : "成员关系 g 行"
```

这张图里实线是数据库外键，虚线是**由服务写入、但没有外键**的派生关系。三条判断值得单独记住：

- `roles` 与 `role_permissions` 只参与写入期的权限物化，**不出现在 `rbac_policies` 里**；鉴权链固定为「用户 → 用户组 → `p` 行」。
- `groups` / `roles` 的 `owner_tenant` 允许取值 `*`（共享内置），而 `*` 不是 `tenants` 行，所以这两张表**故意不建租户外键**，由应用层校验。
- 成员关系（`g` 行）是账号进入某个租户的唯一途径；账号的 `owner_tenant` 只用于账号级操作，加入其他租户不会改变归属。

### 4.2 实体表

| 实体（表） | 关键字段 | 租户归属 | 生命周期 | 删除语义 |
| --- | --- | --- | --- | --- |
| `Tenant`（`tenants`） | `name`(唯一)、`status`、`created_by` | 自身即边界 | 创建 → 使用 → `suspended` → 恢复 | 硬删除；`system` 受保护（业务码 1405）；`default` / `system` 不可暂停 |
| `User`（`users`） | `union_id`(PK)、`owner_tenant`、`username`、`email`、`active`、`current_tenant` | `owner_tenant`（`RESTRICT`） | 创建 → 改密 → 停用（`active=false`）→ 软删 | `deleted_at` 软删除；`owner_tenant` 外键 `RESTRICT` 阻止删除「还有账号」的租户 |
| `UserAvatar`（`user_avatars`） | `user_union_id`(PK 兼 FK)、`content`、`content_type` | 随用户 | 上传即覆盖同一行 | 随用户 `CASCADE`；内容 1 B–256 KiB 由 `CHECK` 约束 |
| `UserPasswordReset`（`user_password_resets`） | `token_hash`(唯一)、`expired_at`、`used` | 随用户 | 申请 → 使用 / 过期 | 随用户 `CASCADE`；有 `deleted_at` 列，仅供清理 |
| `TenantInvitation`（`tenant_invitations`） | `code`(唯一)、`group_name`、`invited_union_id`、`expires_at`、`used_at`、`revoked_at` | 邀请所属租户 | 签发 → 兑换 / 撤销 / 过期 | 永不删行：撤销只置 `revoked_at`；随租户 `CASCADE` |
| `Group`（`groups`） | `owner_tenant`、`name`、`builtin` | `system` / 租户 / `*` | 建组 → 关联角色 → 物化 `p` 行 | 硬删除；`builtin=true` 不可删、改名或改角色关联 |
| `Role`（`roles`）/ `RolePermission`（`role_permissions`） | `owner_tenant`、`name`、`builtin`；`role_id`+`template_id` | 同上 | 建角色 → 挂模板 → 物化 | 硬删除；关联行随角色或模板 `CASCADE` |
| `GroupRole`（`group_roles`） | `group_id`+`role_id`(唯一) | 经组与角色 | 关联 / 取消即触发重物化 | 随组或角色 `CASCADE` |
| `RbacPolicyTemplate`（`rbac_policy_templates`） | `target`+`action`(唯一)、`scope` | `scope` 区分 `system` / `tenant` | 路由注册期登记 | 硬删除；权限点模板是权限的唯一词表 |
| `RbacPolicy`（`rbac_policies`） | `ptype`(`p`/`g`)、`v0`–`v3` | `p` 行 `v3`=租户；`g` 行 `v2`=租户 | 只由物化服务与 Casbin 引擎写入 | 硬删除；禁止直接改表 |
| `AccessKey`（`access_keys`）/ `AccessKeyTenant`（`access_key_tenants`） | `access_key_id`、`access_key_secret`(加密)、`domains`、`expired_at`；`tenant_name` | 绑定租户集合（至少一个） | 签发 → 使用（`last_access_at`）→ 过期 / 停用 | 随用户 `CASCADE`；绑定随密钥与租户 `CASCADE`；空绑定集一律拒绝 |
| `ConfigChangeEvent`（`config_change_events`） | `scope`、`change_key`、`revision`、`source`、`role` | `tenant_name` 空串=平台级 | 每次广播写一行，保留 30 天 | 由写入路径惰性清理，无软删除 |

关系要点：

- 邀请只记「租户 + 用户组名」，兑换时**按组名重新解析**用户组（本租户优先，其次共享内置组），避免组被改归属或重建后错绑。
- 访问密钥的「可用领域」（`web` / `reporter`）与「生效租户」是两道独立门禁：领域不符返回 1108，租户未绑定返回 1109，两者都在进入 RBAC 之前判定。
- 成员关系与账号归属永不合并；`system` 归属用户组的 `g` 行记 `*`，对全部租户生效。

## 5. 采集与流量

### 5.1 实体关系

```mermaid
erDiagram
  TENANT ||--o{ CAPTURER : "采集器元数据"
  TENANT ||--o{ DATASOURCE : "数据源配置"
  CAPTURER ||..o{ HTTP_TRANSPORT : "capture 标识"
  HTTP_TRANSPORT }o--o{ TAG_SUMMING : "物化视图聚合"
  HTTP2_TRANSPORT }o--o{ TAG_SUMMING : "物化视图聚合"
  TAG_SUMMING }o--o{ DIMENSION_SUMMING : "物化视图聚合"
  HTTP_TRANSPORT }o..o| HTTP_API_META : "入库前回填 api_id"
  HTTP_API_NODE ||..|| HTTP_API_NODE : "parent 自引用"
  HTTP_API_META ||..|| HTTP_API_META_HEAD : "整批快照"
  HTTP_API_NODE ||..|| HTTP_API_NODES_HEAD : "整树快照"
  HTTP_TRANSPORT }o..o{ PACKET_TABLES : "tcp_stream_id 关联"
  NETWORK_STACK }o..o{ PACKET_TABLES : "逐包还原"
```

这张图划分了「流」与「包」两条线：`http_transports` / `http2_transports` 是**一次交换**的结构化结果（一条 h2 流一行），`packet_*` 与 `network_stacks` 是**逐包与协议栈**的原始记录，两者通过 `tcp_stream_id` 关联。API 树是第三层：节点树自引用，元信息按「协议 + 路径模板 + 方法」归纳，流量行只回填 `api_id` / `api` / `api_confidence` / `api_batch` 四个字段，不回填整棵树。

### 5.2 实体表

| 实体（表） | 关键字段 | 租户归属 | 生命周期 | 删除语义 |
| --- | --- | --- | --- | --- |
| `Capturer`（`capturers`） | `tenant_name`、`name`、`version`（三者唯一） | 租户 | 注册（先落库、后写 etcd）→ 心跳与状态在 etcd → 下线 | 删除时先删库行再删 etcd 键；etcd 写失败会补偿删除刚建的行 |
| `Datasource`（`datasources`） | `name`、`type`（`redis`/`mysql`）、`enabled`、`config`(加密) | 租户（连接池按租户隔离） | 增删改 → HotSync 广播 → 各进程重建 sqlite vtable | 硬删除；随租户 `CASCADE` |
| `HttpTransport`（`http_transports`，raw） | `tenant`、`capture`、`version`、`session_id`、`timestamp`、`tags`、`tag_rules`、`api`、指纹列 | 租户（`BaseMeta` 的 `primaryKey`） | 入库即定稿 | 仅 180 天 TTL 清理，无行级删除 |
| `Http2Transport`（`http2_transports`，raw） | 同上 + 头/尾字段有序 JSON（域字段加密） | 租户 | 一条明文 h2 流一行 | 仅 180 天 TTL |
| `NetworkStack`（`network_stacks`）/ `Packet*`（逐包 11 张） | 协议栈、逐包元数据与载荷摘要 | 租户 | 逐包表按小时分区 | 逐包 24 小时 TTL；`network_stacks` 180 天 |
| `HttpApiMeta` / `HttpApiNode`（raw） | `batch`(小时批号)、`protocol`、`api`、`method`、`hits`、`n_type`、`parent` | 租户 | 按批学习，批次即分区 | 24 小时 TTL（`batch*3600 + 24h`） |
| `HttpApiMetaHead` / `HttpApiNodeHead`（core，含 `_staging`） | `batch`、`tenant`、`protocol`、`id`、`childs_count`、`variants`(BYTEA) | 租户；根节点 `tenant=''` | 全量快照，staging 写入后与 head 换名 | 无删除语义，只有整表替换；无 TTL、无租户外键 |
| `TagSumming`（`tag_summings`，raw） | `tenant`、`minute`、`model`、`dimension`、`item`、`tags`、`cnt`、`ids` | 租户 | 物化视图写入，`SummingMergeTree` 自动累加 | 30 天 TTL，按天分区 |
| `DimensionSumming`（`dimension_summings`，raw） | `tenant`、`model`、`dimension`、`item`、`day`、`hits` | 租户 | 由 `tag_summings` 二次物化 | 180 天 TTL；不含标签明细与原始 ID |

关系要点：

- `capturers` 只记「谁存在」，不记「是否在线」；在线态、当前会话、抓包速率都在 etcd 的 `sts/{sessionID}` 下，DB 与 etcd 的一致性靠补偿而非事务。
- 数据源以「租户内本地名」注册为 vtable，跨租户即使连同一个外部实例也不复用连接池，凭据不串。
- API 元信息的唯一键是 `(tenant, protocol, id)`：同一路径模板在 http1 与 http2 下各占一行，命中与状态码不混合。

## 6. 标签与告警

### 6.1 实体关系

```mermaid
erDiagram
  TENANT ||--o{ TAG_RULE : "规则"
  TAG_RULE ||--o{ TAG_RULE_VERSION : "版本快照 ≤30"
  TENANT ||--o{ TAG_RULE_SAMPLE : "样例"
  TENANT ||--o{ TAG_EVENT_RULE : "事件规则"
  TAG_EVENT_RULE ||--o{ TAG_EVENT_CONDITION : "条件（更新时重建）"
  TAG_EVENT_RULE ||--o{ TAG_EVENT_RULE_VERSION : "版本快照 ≤30"
  TAG_EVENT_RULE ||--o{ TAG_EVENT_RECORD : "命中即落事件"
  TAG_EVENT_RECORD ||--o{ TAG_EVENT_RECORD_HIT : "命中明细"
  TAG_EVENT_CONDITION ||..o{ TAG_EVENT_RECORD_HIT : "condition_id 无外键"
  TAG_RULE }o..o{ TAG_SUMMING : "打标后按分钟聚合"
  TAG_EVENT_RULE }o--o| NOTIFICATION_GROUP : "绑定通知组"
  TAG_EVENT_RULE }o--o| NOTIFICATION_TARGET : "直绑目标"
```

这张图的核心是「两层规则」：`tag_rules` 决定**给一条流量打什么标签**，`tag_event_rules` 决定**什么时候把标签命中升级成事件**。两者之间没有外键，衔接点是 `tag_summings` 的 `model / dimension / item / tags` 四个维度列与事件条件里的同名列。三条易踩的约束：

- 条件的更新是「删除 + 重建」，所以命中明细只存 `condition_id` 而**不建外键**（建了会阻断规则更新或清掉历史命中）。
- `tag_event_records.rule_id` 是 `CASCADE`：删规则等于删该规则的全部历史事件。
- 规则级抑制窗口 `suppress_window`（纳秒，出厂 1 小时）作用于 `dedup_key`，不改写事件状态之外的任何数据。

### 6.2 实体表

| 实体（表） | 关键字段 | 租户归属 | 生命周期 | 删除语义 |
| --- | --- | --- | --- | --- |
| `TagRule`（`tag_rules`） | `tenant_name`+`model`+`name`(唯一)、`rego`、`reveal_fields`、`enabled` | 租户 | 草稿 → 语法/契约校验 → 样例门禁 → 启用 → 回滚 | 硬删除；版本随规则 `CASCADE` |
| `TagRuleVersion`（`tag_rule_versions`） | `rule_id`+`version`(唯一)、`rego`、`model` | 快照时的租户 | 每次变更前快照，最多保留 30 版 | 随规则 `CASCADE`；超限裁掉最旧版本 |
| `TagRuleSample`（`tag_rule_samples`） | `tenant_name`+`model`+`name`(唯一)、`input`(JSONB) | 租户 | 懒供给（`EnsureModelSamples`）或手工维护 | 硬删除；随租户 `CASCADE` |
| `TagEventRule`（`tag_event_rules`） | `name`、`match_all`、`suppress_window`、`notification_group_id`、`notification_target_id`、`enabled` | 租户 | 启用 → 检测 → 抑制 → 告警 | 硬删除；有 1 小时默认抑制窗口 |
| `TagEventCondition`（`tag_event_conditions`） | `model`、`dimension`、`item`、`window`(纳秒)、`threshold`、`expression` | 经规则承载 | 随规则更新重建 | 随规则 `CASCADE`；命中明细不建外键 |
| `TagEventRuleVersion`（`tag_event_rule_versions`） | `rule_id`+`version`(唯一)、`conditions`(JSON 文本) | 快照时的租户 | 每次变更前快照，最多 30 版 | 随规则 `CASCADE` |
| `TagEventRecord`（`tag_event_records`） | `rule_id`、`rule_name`(快照)、`match_all`(快照)、`dedup_key`、`status`、`detected_at` | 租户 | `pending` → `alerting` / `suppressed`；`alerting` → `closed` | 随规则 `CASCADE`；无软删除 |
| `TagEventRecordHit`（`tag_event_record_hits`） | `tag_event_record_id`、`condition_id`、`condition_name`(快照)、`count`、`threshold`、`ids`(JSONB) | 经记录承载 | 与事件记录同时产生 | 随记录 `CASCADE` |

### 6.3 状态机

```mermaid
stateDiagram-v2
  [*] --> pending: detect 产出候选事件
  pending --> alerting: 超出抑制窗口并发送通知
  pending --> suppressed: 抑制窗口内已有同指纹事件
  alerting --> closed: 手动或自动关闭
  suppressed --> [*]: 定期清理
  closed --> [*]: 保留为告警历史
```

事件状态只有四个取值，却对应三种完全不同的留存策略：`suppressed`（从未通知、属无效数据）会被定期清理；`alerting`（已通知）在关闭后保留；`closed` 是终态。状态迁移由两个定时任务驱动（`tag:event:detect` 产出 `pending`，`tag:event:suppress` 收敛到其余三态），本文只描述数据侧语义，调度与判定细节见 `tag-engine-and-events.md`。

## 7. 通知

### 7.1 实体关系

```mermaid
erDiagram
  TENANT ||--o{ NOTIFICATION_CHANNEL : "渠道"
  NOTIFICATION_CHANNEL ||--o{ NOTIFICATION_TARGET : "渠道下目标"
  TENANT ||--o{ NOTIFICATION_GROUP : "通知组"
  NOTIFICATION_GROUP ||--o{ NOTIFICATION_GROUP_TARGET : "组成员"
  NOTIFICATION_TARGET ||--o{ NOTIFICATION_GROUP_TARGET : "被加入"
  TENANT ||--o{ NOTIFICATION_TEMPLATE : "模板覆盖"
  TAG_EVENT_RECORD ||..o{ NOTIFICATION_RECORD : "event_id 无外键"
  NOTIFICATION_TARGET ||..o{ NOTIFICATION_RECORD : "target_id 无外键"
```

这张图要说明的是「发送记录故意不建外键」：`notification_records` 只保存 `group_id` / `target_id` / `channel_id` 的**数值快照**加上 `channel_type` 快照，因此删除渠道、目标或通知组都不会销毁历史发送记录。代价是无法用 `JOIN` 还原当时的配置，只能靠 `payload` 与 `channel_type` 追溯。

### 7.2 实体表

| 实体（表） | 关键字段 | 租户归属 | 生命周期 | 删除语义 |
| --- | --- | --- | --- | --- |
| `NotificationChannel`（`notification_channels`） | `tenant_name`+`name`(唯一)、`type`、`enabled`、`config`(加密) | 租户 | 建渠道 → 建目标 → 组 → 发送 | 硬删除；目标随渠道 `CASCADE` |
| `NotificationTarget`（`notification_targets`） | `channel_id`、`type`(快照)、`language`、`config`(加密)、`enabled` | 租户 | 同上 | 随渠道 `CASCADE`；被事件规则直绑时 `SET NULL` |
| `NotificationGroup`（`notification_groups`） | `tenant_name`+`name`(唯一)、`is_default`（部分唯一索引保证每租户至多一个默认组） | 租户 | 建组 → 加目标 | 被规则绑定 `SET NULL`；未绑定时回落默认组 |
| `NotificationGroupTarget`（`notification_group_targets`） | `group_id`+`target_id`(唯一) | 经组与目标 | 组与目标多对多 | 随组或目标 `CASCADE` |
| `NotificationTemplate`（`notification_templates`） | `tenant_name`+`event`+`channel_type`+`language`(唯一)、`title`、`content`、`source` | 租户 | fixture 种子 `default` → 用户改写为 `override` | `deleted_at` 软删除；`channel_type` / `language` 支持 `*` 通配 |
| `NotificationRecord`（`notification_records`） | `event_type`+`event_id`+`target_id`(唯一)、`status`、`message_id`、`payload`、`notified_at` | 租户 | `pending` → `success` / `failed`；成功目标后续重试跳过 | 只追加；无外键、无软删除 |

关系要点：

- 两个唯一约束承担幂等：`(event_type, event_id, target_id)` 保证「同一事件对同一目标至多一条记录」；`(tenant_name) WHERE is_default` 保证每租户至多一个默认组。
- 模板渲染按 `channel_type` + `language` 匹配，`*` 是通配；用户覆盖不修改内置行，而是以 `source='override'` 另存一行，同键唯一。
- 发送任务的 asynq 重试上限为 3，重试只对未成功的目标生效。

## 8. AI 配置与运行时

### 8.1 实体关系

```mermaid
erDiagram
  LLM_MODEL ||--o| LLM_BINDING : "slot 唯一"
  MCP_SERVER ||--o{ LLM_TOOL : "同步远端工具"
  TENANT ||--o{ AGENT_SKILL : "自定义技能"
  TENANT ||--o{ AGENT_SESSION : "会话"
  USER ||--o{ AGENT_SESSION : "属主"
  AGENT_SESSION ||--o{ AGENT_MESSAGE : "消息 seq 单调"
  AGENT_SESSION ||--o{ AGENT_INTERACTION : "审批 / 问卷 / 下一步"
  AGENT_SESSION ||--o{ AGENT_SESSION_COMPACTION : "压缩检查点"
  AGENT_SESSION ||--o{ AGENT_MEMORY : "长期记忆"
  AGENT_SESSION ||--o{ AGENT_RUN : "挂起现场"
  AGENT_RUN }o..o| AGENT_CHECKPOINT : "checkpoint_id"
  AGENT_SKILL ||--o{ PERIODIC_REPORT_PLAN : "计划使用的技能"
  PERIODIC_REPORT_PLAN ||--o{ PERIODIC_REPORT_RUN : "每次触发一行"
  PERIODIC_REPORT_PLAN ||--o{ PERIODIC_REPORT_PLAN_WATCH : "用户关注"
  PERIODIC_REPORT_RUN }o..o| AGENT_SESSION : "运行专属会话"
  AGENT_MESSAGE }o..o| AGENT_SKILL : "skill_id 轮次快照"
```

这张图区分了两类实体：左侧 `llm_models` / `llm_bindings` / `mcp_servers` / `llm_tools` / `agent_params` 是**全局配置**（不按租户隔离，只有平台角色可改）；右侧 `agent_sessions` 及其从属表是**租户 + 属主用户数据**（每张表都同时带 `tenant_name` 与 `user_union_id`）。周期报告横跨两侧：它有租户、有属主，但引用全局技能表。

### 8.2 实体表

| 实体（表） | 关键字段 | 租户归属 | 生命周期 | 删除语义 |
| --- | --- | --- | --- | --- |
| `LlmModel`（`llm_models`） | `name`(唯一)、`kind`(`chat`/`embedding`)、`api_mode`、`dimensions`、`context_tokens`、`enabled` | 全局 | 登记 → 绑定 embedding 探测维度 → 可绑定 | `deleted_at` 软删除；被 `llm_bindings` 引用时 `RESTRICT` |
| `LlmBinding`（`llm_bindings`） | `slot`(唯一，`flash`/`standard`/`advanced`/`embedding`)、`model_id` | 全局 | 每槽至多一行，可解绑重建 | 硬删除（无 `deleted_at`）；`model_id` 外键 `RESTRICT` |
| `AgentParam`（`agent_params`） | `key`(唯一)、`value`、`default_value` | 全局 | fixture 种子 → 调参 → 恢复出厂 | 无删除路径；`default_value` 任何接口都不写 |
| `McpServer`（`mcp_servers`）/ `LlmTool`（`llm_tools`） | `name`(唯一)、`transport`；`source`(`builtin`/`mcp`)、`mcp_server_id`、`enabled`(默认 false) | 全局 | 登记 → 同步 `tools/list` → 装配 | 软删除；工具随服务器 `CASCADE` |
| `AgentSession`（`agent_sessions`） | `tenant_name`、`user_union_id`、`target_model`、`agent_kind`、`origin`、`review_valve`、`summary`(加密)、`message_seq`、`summary_upto_seq`、`pending_interrupt_id` | 租户 + 属主 | 新建 → 多轮追加 → 压缩 → 归档 | 有 `deleted_at` 列，但 `DeleteSession` 走 `Unscoped()` 硬删除 |
| `AgentMessage`（`agent_messages`） | `session_id`+`user_union_id`+`seq`(唯一)、`role`、`message_kind`、`payload`、`content`、`citations_json`、`phase`、`skill_id`、`skill_name` | 租户 + 属主 | 逐轮追加，`seq` 从 1 单调分配 | 随会话 `CASCADE`；无 `deleted_at` |
| `AgentInteraction`（`agent_interactions`） | `session_id`、`seq`、`kind`、`status`、`message_id`（0=未绑定）、`payload`(加密) | 租户 + 属主 | `pending` → `answered` / `cancelled` | 随会话 `CASCADE`；`message_id` 不建外键 |
| `AgentSessionCompaction`（`agent_session_compactions`） | `upto_seq`、`summary`(加密)、`reason`(`rolling`/`auto`/`manual`)、`tokens_before`、`tokens_after` | 租户 + 属主 | 每次摘要推进一行，`upto_seq` 单调 | 随会话 `CASCADE` |
| `AgentRun`（`agent_runs`） | `status`、`pending_calls`(加密)、`citations`(加密)、`slot`、`anchor_message_id`、`checkpoint_id` | 租户 + 属主 | `pending` → `consumed`；现场不设过期 | 随会话硬删；`anchor_message_id` 不建外键 |
| `AgentCheckpoint`（`agent_checkpoints`） | `checkpoint_id`(唯一)、`payload`(加密) | 无租户列（按会话清理） | 挂起写入 → 续跑读取 → 收敛删除 | 随会话删除时显式清理；无外键 |
| `AgentMemory`（`agent_memories`） | `tenant`+`user`+`agent_kind`+`session_id`+`hash`(唯一)、`embedding`、`search`、`status` | 租户 + 属主 + AgentKind + 会话 | 从会话抽取 → 命中累计（`use_count`）→ 归档 | 随会话硬删（`Unscoped`） |
| `AgentSkill`（`agent_skills`） | `source`(`custom`/`builtin`)、`name`、`content`(加密)、`enabled`、`periodic_capable`、`input_fields`、`fixed_fields` | 租户；内置固定 `system` | 新建 / 内置注册 → 启停 → 被轮次选用 | `deleted_at` 软删除；同租户未删除行内 `name` 唯一 |
| `PeriodicReportPlan`（`periodic_report_plans`） | `skill_id`、`cron_spec`、`input_values`、`enabled`、`retention_days`(默认 90)、`next_run_at` | 租户 + 属主 | 建计划 → cron 触发 → 按保留天数清理历史 | 软删除；`skill_id` 外键 `RESTRICT`（有关联计划的技能不能删） |
| `PeriodicReportRun`（`periodic_report_runs`） | `plan_id`+`trigger_at`（未删除行唯一）、`status`、`object_key`、`session_id`、`error` | 租户（经计划） | `running` → `success` / `failed` | 软删除；`session_id` 随会话删除 `SET NULL` |
| `PeriodicReportPlanWatch`（`periodic_report_plan_watches`） | `user_union_id`+`tenant_name`+`plan_id`（未删除行唯一） | 租户 + 用户 | 关注 / 取消关注 | 软删除；随计划 `CASCADE` |

关系要点：

- 技能归属**轮次**而非会话：`agent_messages.skill_id` 只写在用户消息上，`skill_name` 是写入时的名字快照，技能改名或删除后历史气泡仍如实展示。
- 记忆的隔离四维是「租户 + 属主 + AgentKind + 来源会话」，记忆只在来源会话内可见，管理端不提供新增或编辑。
- 运行现场（`agent_runs`）与引擎现场（`agent_checkpoints`）成对存在：前者存业务数据（待执行调用、引用、锚点消息），后者存 eino 序列化的图状态；续跑优先按 `checkpoint_id` 恢复，缺失时回落按消息重放。

## 9. 知识库

### 9.1 实体关系

```mermaid
erDiagram
  TENANT ||--o{ KNOWLEDGE_DOCUMENT : "文档"
  KNOWLEDGE_DOCUMENT ||--o{ KNOWLEDGE_CHUNK : "分块（先删后插）"
  SYSTEM_TENANT ||--o{ KNOWLEDGE_DOCUMENT : "四类生成分区"
  KNOWLEDGE_CHUNK ||..o{ RETRIEVAL : "向量 + 关键词双路"
  AGENT_RUN ||..o{ RETRIEVAL : "引用随现场落库"
```

这张图说明两件事：分块与文档是「整篇替换」关系——重建索引在单事务内先删该文档全部分块再插入，`hash` 落后即表示索引陈旧；`system` 租户是文档表上的一个普通 `tenant_name` 取值，共享数据不复制到各租户，检索时由 `base.TenantScope` 把 `system` 并入调用方范围。

### 9.2 实体表

| 实体（表） | 关键字段 | 租户归属 | 生命周期 | 删除语义 |
| --- | --- | --- | --- | --- |
| `KnowledgeDocument`（`knowledge_documents`） | `title`、`content`(加密)、`chunk_count`、`hash`(HMAC)、`format`、`original_name`、`object_key`、`size_bytes`、`status`、`parse_error`、`use_count` | 租户（含 `system`） | `pending` → `parsing` → `ready` / `failed`；手工录入直接 `ready` | `deleted_at` 软删除；删除时先删分块、软删文档，最后删 S3 原件（手工录入无原件则跳过） |
| `KnowledgeChunk`（`knowledge_chunks`） | `document_id`、`tenant_name`、`chunk_index`、`heading_path`(加密)、`content`(加密)、`embedding` `vector(1536)`、`search` `tsvector` | 租户 | 随索引重建整体替换 | 随文档 `CASCADE`；无 `deleted_at`；无独立删除入口 |
| 生成分区（`format` 四值） | `format` ∈ `generated` / `native_api` / `schema` / `capability`，`title` 为稳定同步键 | 固定 `system` | `zki sync` 幂等同步（新增 / 更新 / 删除） | 复用文档删除路径；正文未变时零写入 |

关系要点：

- `format` 是分区的唯一判据，模型检索时只能按四类生成分区过滤，不能用 `markdown` / `pdf` 等人工导入格式收窄范围。
- 分块正文与标题路径加密，但 `search` 是明文 `tsvector`；这是「可检索」与「全密文」之间的已知取舍。
- 向量列维度恒等于 `llm_models.dimensions`（经真实探测写入）；改维度是破坏性操作，会清空分块与记忆。

## 10. 识别反馈与审计

| 实体（表） | 关键字段 | 租户归属 | 生命周期 | 删除语义 |
| --- | --- | --- | --- | --- |
| `IdentificationFeedback`（`identification_feedbacks`） | `domain`、`verdict`、`source`、`related_model`/`related_id`、`target_model`/`target_id`、`operator_union_id`、`reason` | `tenant_name` 空串=平台级 | 每次复核一行；同键重复提交覆盖结论 | 硬删除；操作人外键 `RESTRICT`；无租户外键 |
| `IdentificationMetricRollup`（`identification_metric_rollups`） | `layer`、`metric_key`、`window_start`/`window_end`、`value`、`p10`/`p50`/`p90`、`numerator`/`denominator`、`status`、`delta_ratio` | 空串=平台级 | 按窗口 upsert，同窗口重算覆盖 | 硬删除；无外键；快照是「当前结论」而非追加日志 |

这两张表是识别反馈闭环的落点：反馈记录「谁对哪个识别主体判了正确或误判」，指标快照记录「某个窗口的指标结论」。它们都用空串表达平台级数据，因此**不能**用外键约束租户归属——这是与其余业务表最大的结构性差异。

## 11. 生命周期与删除语义

### 11.1 三类删除

| 类别 | 判定依据 | 覆盖实体 | 影响面 |
| --- | --- | --- | --- |
| 软删除 | 表有 `deleted_at` 列，删除路径置位 | `users`、`user_password_resets`、`notification_templates`、`knowledge_documents`、`agent_sessions`、`agent_skills`、`agent_memories`、`agent_runs`、`llm_models`、`mcp_servers`、`llm_tools`、`periodic_report_plans`、`periodic_report_runs`、`periodic_report_plan_watches` | 行保留；唯一索引需带 `WHERE deleted_at IS NULL` 才能重建同名对象 |
| 硬删除 + 级联 | 无 `deleted_at` 列，删除路径直接 `DELETE` | 标签全域、通知渠道/目标/组/记录、`knowledge_chunks`、`agent_messages`、`agent_interactions`、`agent_session_compactions`、`agent_checkpoints`、`llm_bindings`、`agent_params`、RBAC 全域、`capturers`、`datasources`、`access_keys` | 不可恢复；由数据库外键把从属行一起带走 |
| 只追加 / TTL | 无删除接口 | `tag_event_records` 与命中、`notification_records`、`identification_*`、`config_change_events`、raw 库全部流量表 | 靠业务「不删」约定或 TTL 老化 |

### 11.2 删除影响矩阵

| 删除对象 | 数据库动作 | 级联结果 | 业务保护 | 残留 |
| --- | --- | --- | --- | --- |
| 租户 | 硬删除 `tenants` 行 | 所有 `REFERENCES tenants(name)` 的子表 `CASCADE`（知识、AI、标签、通知、采集器、数据源、审计等） | `system` 受保护，返回 1405；有账号归属时 `owner_tenant` 的 `RESTRICT` 直接阻止 | raw 库流量、S3 对象、etcd 采集配置不会清理 |
| 用户 | 软删除 `users`（`deleted_at`） | **不触发任何级联** | 最后一名超级管理员不可停用或移除 | 会话、密钥等从属行全部保留；硬删除才会级联 |
| AI 会话 | 硬删除（`Unscoped`） | 消息、交互、压缩检查点、记忆、运行现场、引擎检查点一并物理删除 | 运行中的回合需先中止 | 周期报告产出（S3 对象）与 `periodic_report_runs.session_id` 置空 |
| 知识文档 | 软删文档 + 删分块 + 删 S3 原件 | 分块 `CASCADE` 先清；索引整体消失 | `system` 文档只读，无写接口 | `agent_messages.citations_json` 里的历史引用按租户与文档 ID 记录，跳转会失败 |
| 标签事件规则 | 硬删除规则 | 条件、版本、**历史事件与命中明细**全部 `CASCADE` | 无 | 通知记录因无外键而保留，但 `event_id` 指向已消失的事件 |
| 通知渠道 | 硬删除渠道 | 目标 `CASCADE` → 组成员关联 `CASCADE`；事件规则直绑目标 `SET NULL` | 无 | `notification_records` 保留，`channel_id` / `target_id` 成为悬空数值 |
| 技能 | 软删除 | 消息上的 `skill_id` 保持（`skill_name` 为快照） | 有周期报告计划的技能被 `RESTRICT` 拦住 | 计划必须先改绑或删除才能删技能 |
| LLM 模型 | 软删除 | 无级联 | 被档位绑定引用时 `RESTRICT`，须先解绑 | 解绑后档位为空，相关能力按未配置处理 |

### 11.3 外键动作分布

| 外键动作 | 出现位置 | 语义 |
| --- | --- | --- |
| `ON DELETE CASCADE` | 绝大多数 `tenant_name`、`user_union_id`、`session_id`、`document_id`、`rule_id`、`group_id`、`target_id`、`plan_id` | 「父不存在则子无意义」，从属数据随主体消失 |
| `ON DELETE RESTRICT` | `users.owner_tenant`、`llm_bindings.model_id`、`periodic_report_plans.skill_id`、`identification_feedbacks.operator_union_id` | 「仍被引用时禁止删除」，用于保护归属与配置引用 |
| `ON DELETE SET NULL` | `users.current_tenant`、`tag_event_rules.notification_group_id` / `notification_target_id`、`periodic_report_runs.session_id` | 「引用消失后语义仍成立」，降级为未设置 |
| 无外键（仅数值或字符串引用） | `notification_records.*`、`tag_event_record_hits.condition_id`、`agent_interactions.message_id`、`agent_runs.anchor_message_id` / `checkpoint_id`、`http_api_*_head.tenant`、`identification_*` | 有意保留历史或避免阻断更新；一致性由应用层承担 |

## 12. 关键机制

### 12.1 状态机取值汇总

| 实体 | 列 | 取值 | 说明 |
| --- | --- | --- | --- |
| 租户 | `tenants.status` | `active` / `suspended` | 暂停只停管理端 HTTP（1409），采集与 worker 继续 |
| 知识文档 | `knowledge_documents.status` | `pending` / `parsing` / `ready` / `failed` | 失败必须落 `parse_error`，不允许停在 `parsing` |
| 标签事件 | `tag_event_records.status` | `pending` / `alerting` / `suppressed` / `closed` | 见 6.3 |
| 会话 | `agent_sessions.status` | `active` / `archived` | 归档不参与列表与上下文 |
| 消息阶段 | `agent_messages.phase` | 空 / `done` / `failed` / `cancelled` / `suspended` | 空表示仍在途；中断提示由渲染层按阶段生成，不写入正文 |
| 交互 | `agent_interactions.status` | `pending` / `answered` / `cancelled` | 回滚或抢占时作废 |
| 运行现场 | `agent_runs.status` | `pending` / `consumed` | 现场不过期，会话未删即可恢复 |
| 记忆 | `agent_memories.status` | `active` / `archived` | 归档不参与检索与注入 |
| 通知记录 | `notification_records.status` | `pending` / `success` / `failed` | 成功目标在重试中跳过 |
| 报告运行 | `periodic_report_runs.status` | `running` / `success` / `failed` | 失败原因写 `error` |

### 12.2 版本快照

两类规则都有历史版本表，语义一致：**变更前**把当前内容以递增版本号快照，同一规则内 `(rule_id, version)` 唯一，最多保留 30 条（`MaxTagRuleVersions` / `MaxTagEventRuleVersions`），超限裁掉最旧版本。`TagRuleVersion` 逐列快照 Rego 与模型键；`TagEventRuleVersion` 把全部条件业务字段序列化为一段 JSON（`conditions`），回滚时据此重建条件集合。快照存在于规则行上，规则被删除时随外键一并消失。

### 12.3 租户边界

| 边界层 | 载体 | 判定点 | 失败表现 |
| --- | --- | --- | --- |
| 数据列 | 各表 `tenant_name`（`NOT NULL` + 外键） | 所有查询按列过滤 | 漏写过滤条件即跨租户泄漏，无数据库兜底 |
| 请求解析 | `X-Tenant` 请求头 → `tenant` 查询参数 → `tenant` Cookie | `TenantResolveMiddleware` 只提取，不校验 | 未携带时回落 `default` |
| 存在性与生命周期 | `tenants.name` / `tenants.status` | `TenantMiddleware` | 不存在 1009；已暂停 1409 |
| 账号进入权 | `g` 行（成员关系，支持 `*`） | JWT 认证器按请求租户判定 | 无成员关系 1412 |
| 程序化凭据 | `access_keys.domains` + `access_key_tenants` | 认证器先判领域再判租户 | 领域不符 1108；租户未绑定 1109 |
| 接口授权 | `p` 行（`v3` = 租户，`*` 通配） | `Authorize` 中间件 | 权限不足 1008 |
| 共享知识 | `base.TenantScope` 把 `system` 并入调用方范围 | 检索 SQL 的 `tenant_name IN (...)` | 租户为空时保持「空租户不命中」 |
| 对象存储 | 对象键首段 `{tenant}.` | `AuthorizeTrafficBodyObject` / `Tagengine.TenantObjectAuthorizer` | 键内租户与记录租户不符即拒绝 |
| 平台级数据 | `tenant_name = ''` | 读写路径自行判空 | 无外键、无中间件，属已知薄弱点 |

### 12.4 加密列与明文列

- 需要保密的正文与凭据一律 `BYTEA` + `serializer.Crypto`（AES-GCM，按字段 `offset` 派生密钥）：用户密码、访问密钥、数据源与通知配置、AI 会话的 `payload` / `content` / `summary` / `citations`、知识文档与分块正文、`agent_checkpoints.payload`。
- 需要等值比对或陈旧判定的摘要用 `serializer.Hash`（带密钥 HMAC-SHA256，`CHAR(64)`）：`knowledge_documents.hash`、`agent_memories.hash`。
- `tag_event_records.dedup_key` 同为 `CHAR(64)`，但它是普通 SHA-256（模型字段是 `string`，不走 `hash` 序列化器）：输入是「租户 + 规则 ID + 排序后的命中分组键」，值本身不承载可恢复的原文。
- 需要可检索的列保持明文：`knowledge_chunks.search`、`agent_memories.search`、`embedding`、`agent_sessions.title`、`notification_templates` 的 `title` / `content` 模板。

## 13. 配置、参数与默认值

| 项 | 值 | 位置 |
| --- | --- | --- |
| 规则历史版本上限 | 30（两类规则各自独立） | `MaxTagRuleVersions`、`MaxTagEventRuleVersions` |
| 事件规则默认抑制窗口 | 3600000000000 ns（1 小时） | `tag_event_rules.suppress_window` 列默认值 |
| 报告默认保留天数 | 90 | `periodic_report_plans.retention_days` |
| 知识向量维度 | 1536 | `knowledge_chunks.embedding`、`agent_memories.embedding` |
| 报告正文对象键加密 | `s3crypto` 序列化器 | `periodic_report_runs.object_key` |
| 逐包表保留 | 24 小时（按小时分区） | `internal/migrations/raw/001_init.sql` |
| 传输明细保留 | 180 天 | 同上 |
| 标签分钟聚合保留 | 30 天（按天分区） | 同上 |
| 维度日聚合保留 | 180 天 | 同上 |
| 指标明细保留 | 30 天 | `otel_metric_points` |
| API 历史批次保留 | 24 小时 | `http_api_meta` / `http_api_nodes` |
| 配置变更审计保留 | 30 天 | `config_change_events` 模型注释 |

## 14. 失败模式与降级矩阵

| 失败点 | 行为 | 是否留下不一致 |
| --- | --- | --- |
| 采集器落库成功、etcd 写失败 | 补偿删除刚建的 `capturers` 行，返回错误 | 不留下『库有行、etcd 无配置』；反序崩溃会留下不可用的孤儿行，靠唯一约束暴露 |
| 数据源变更广播失败 | 本地池保留旧配置，等下一次广播或兜底周期 | 最终一致，短窗口内各进程配置不同 |
| 标签规则求值报错 | 保留原字段，不中断入库流水线 | 该记录无标签，`tag_rules` 归属列为空 |
| 事件检测 SQL 失败 | 本轮不产事件，下次窗口重试 | 事件时间线出现空洞 |
| 通知发送失败 | 记录 `failed` + `error`，任务按 asynq 重试（上限 3） | 超限后记录停在 `failed` |
| 知识解析失败 | 状态收敛为 `failed` + `parse_error` | 文档保留，可重新解析 |
| 索引重建中途失败 | 单事务回滚，旧分块不受影响，`hash` 落后 | 分块明细页标记 `stale` |
| embedding 维度与列不符 | 拒绝绑定，返回 1404 | 不写入半套向量 |
| 会话现场缺少 `checkpoint_id` | 续跑回落为按消息重放 | 已完成的工具调用可能重跑，依赖工具幂等 |
| 压缩估值不可用 | `tokens_after` 留 0，读取侧回落末次真实测量 | 仅展示口径差异 |
| 租户被暂停 | 管理端请求 1409；采集端与 worker 继续 | 期间仍有新数据写入，用于保留现场证据 |
| `system` 租户被尝试删除 | 返回 1405 | 共享知识与内置技能不受影响 |

## 15. 关键不变量

1. **租户列不可缺省**：业务表一律 `tenant_name NOT NULL`；唯一例外是显式表达平台级数据的空串列（`identification_*`、`config_change_events`）。
2. **租户来源只有请求上下文**：请求体与列表筛选元信息不得承载当前租户。
3. **`p` / `g` 行只经 Casbin 引擎写入**，`p` 行只由物化服务写，禁止直接改表。
4. **角色不出现在策略表**：鉴权链恒为「用户 → 用户组 → `p` 行」。
5. **账号归属与成员关系永不合并**：`users.owner_tenant` 决定账号级操作归属，进入租户靠 `g` 行。
6. **`system` 是唯一共享租户**：单份存储、不复制、不可删除、不出现在租户列表。
7. **知识索引替换原子**：单事务内先删旧分块再插新分块。
8. **事件抑制以 `dedup_key` 为单位**：同指纹在窗口内只告警一次。
9. **报告运行幂等**：`(plan_id, trigger_at)` 在未删除行内唯一，cron 重复触发只落一行。
10. **技能按轮次锚定**：`skill_id` 只出现在用户消息上，且以 `NULL` 而非 `0` 表达「未选」。
11. **删除会话是物理删除**：会话行及其从属数据整行消失，不存在软删残留。
12. **head 快照只整表替换**：写入落在 staging，换名后读方立即看到完整快照。

## 16. 已知不足与改进建议

### 16.1 事件记录随规则删除，审计断链

- 现象：删除一条标签事件规则后，该规则全部 `tag_event_records` 与命中明细消失，通知记录中的 `event_id` 变成悬空值。
- 原因：`tag_event_records.rule_id` 为 `ON DELETE CASCADE`，且规则表无 `deleted_at`。
- 影响：无法事后复盘「当时的规则为什么报了这条告警」，与「事件记录是审计基础」的定位冲突。
- 建议：把规则删除改为软删除或禁止删除「已有事件」的规则；如需保留外键级联，至少把事件表改为 `SET NULL` 并把规则名/条件快照补全。

### 16.2 会话软删除列与硬删除实现不一致

- 现象：`agent_sessions` 有 `deleted_at` 列且列表索引带 `WHERE deleted_at IS NULL`，但删除路径是 `Unscoped()` 物理删除。
- 原因：会话删除要连带清理消息、记忆、运行现场与引擎检查点，软删除会让这些数据失去归属。
- 影响：列语义与实现分叉；依赖 `deleted_at` 的统计或清理逻辑取不到预期数据。
- 建议：要么移除列的软删语义并在注释中明确「仅历史兼容」，要么提供独立的归档态（`status='archived'`）表达「保留但不可用」。

### 16.3 通知记录缺少外键，配置删除后无法回溯

- 现象：删除渠道或目标后，`notification_records` 的 `channel_id` / `target_id` 指向不存在的行。
- 原因：有意不建外键，避免历史记录被级联删除。
- 影响：只能靠 `channel_type` 与 `payload` 快照追溯，无法还原目标名称。
- 建议：在记录中补充 `target_name` / `channel_name` 快照列，与 `channel_type` 同批写入。

### 16.4 平台级空串租户无法用约束保护

- 现象：`identification_feedbacks` / `identification_metric_rollups` / `config_change_events` 用空串表达平台级，读写路径必须自己判空。
- 原因：平台级数据没有归属租户，`tenant_name` 不能引用 `tenants(name)`。
- 影响：任何漏判空的查询都会把平台级数据混进租户视图。
- 建议：引入显式的 `scope` 列（`platform` / `tenant`）或保留租户常量（如 `system`）替代空串，让约束可表达。

### 16.5 软删除与唯一索引的组合缺口

- 现象：`agent_skills`、`periodic_report_runs`、`periodic_report_plan_watches` 用部分唯一索引（`WHERE deleted_at IS NULL`），但 `llm_models.name`、`mcp_servers.name`、`llm_tools.name` 是普通唯一索引。
- 原因：后者建表时按「名字全局唯一」设计，未考虑软删除后重建。
- 影响：软删除一个模型后，无法用同名重新登记，只能改名绕过。
- 建议：统一改为覆盖索引或部分唯一索引，并在迁移中处理既有重名数据。

### 16.6 采集器运行态与元数据分居两套存储

- 现象：`capturers` 只有 `tenant_name` / `name` / `version`，在线态、会话与速率都在 etcd。
- 原因：运行态需要被多进程 Watch，且变更频率远高于配置。
- 影响：DB 与 etcd 之间没有事务，只能靠补偿删除与唯一约束收敛；数据库无法直接回答「现在有哪些采集器在线」。
- 建议：在管理端明确区分「已登记」与「在线」两类视图，或在 etcd 侧提供带租约的汇总键，避免调用方拼接两处状态。

### 16.7 head 快照缺少租户外键与保留策略

- 现象：`http_api_meta_head` / `http_api_nodes_head` 的 `tenant` 是裸字符串，无外键、无 TTL，只在下次学习时整表替换。
- 原因：快照以「整棵树」为单位替换，逐行清理会破坏树结构。
- 影响：租户删除后其节点会残留到下一次快照生成。
- 建议：在快照生成阶段过滤已删除租户，或在租户删除流程中显式触发一次快照重建。

### 16.8 版本上限与应用常量耦合

- 现象：历史版本上限 30 硬编码在两个常量里，不能按租户或部署调整。
- 原因：早期以「够用且不膨胀」的经验值定死。
- 影响：审计要求高的部署无法保留更长历史；调大后又没有按规则维度的存储配额。
- 建议：迁移到参数注册表（与 `retrieval.*` 同机制），或按租户可配置并补清理任务。

## 17. 字段查哪里

| 想知道什么 | 去哪查 |
| --- | --- |
| 某张表有哪些列、类型、注释 | `docs/generated/reference/schema/<域>/<表名>.md`（每表一页，索引见 `docs/generated/reference/schema/index.md`） |
| 某个 Go 结构体与包职责 | `docs/generated/reference/internal/models/<域>.md` |
| 枚举取值与枚举类名 | `docs/generated/reference/enums.md`（注册源在 `internal/models/enum.go`） |
| 接口入参 / 出参与错误码 | `docs/generated/reference/api/`、`internal/adapter/http/response/codes.go` |
| 配置项与默认值 | `docs/generated/reference/config.md` |
| CLI 子命令与参数 | `docs/generated/reference/cli.md` |
| 建表语句、索引、TTL、物化视图 | `internal/migrations/core/001_init.sql`、`internal/migrations/raw/001_init.sql` |
| 出厂数据（内置租户、角色、参数、工具） | `internal/migrations/core/002_fixtures.sql` |

## 18. 源码索引

| 主题 | 文件 |
| --- | --- |
| 租户与缓存 | `internal/models/core/tenant.go` |
| 用户与归属 | `internal/models/core/user.go` |
| 邀请 | `internal/models/core/invitation.go` |
| 用户组与角色关联 | `internal/models/core/group.go`、`internal/models/core/role.go` |
| RBAC 策略与模板 | `internal/models/core/rbac_policy.go` |
| 访问密钥 | `internal/models/core/access_key.go` |
| 采集器与 etcd 键 | `internal/models/core/capturer.go` |
| 数据源 | `internal/models/core/datasource.go` |
| 通知五表 | `internal/models/core/notification.go` |
| 识别反馈与指标快照 | `internal/models/core/identification.go` |
| 配置变更审计 | `internal/models/core/config_change_event.go` |
| 表名集中声明（core） | `internal/models/core/table_name.go` |
| HTTP 传输模型 | `internal/models/network/http.go` |
| HTTP/2 传输模型 | `internal/models/network/http2.go` |
| 网络元信息片段 | `internal/models/network/base.go` |
| API 元信息与节点 | `internal/models/api/http.go`、`internal/models/api/head.go` |
| 标签规则与事件 | `internal/models/tag/tag_rule.go`、`internal/models/tag/tag_event_rule.go`、`internal/models/tag/tag_event_record.go` |
| 标签聚合 | `internal/models/tag/tag_summing.go`、`internal/models/tag/dimension_summing.go` |
| AI 配置 | `internal/models/ai/llm.go` |
| 会话与消息 | `internal/models/ai/session.go` |
| 运行现场与检查点 | `internal/models/ai/agent_run.go`、`internal/models/ai/agent_checkpoint.go` |
| 记忆 | `internal/models/ai/memory.go` |
| 技能 | `internal/models/ai/skill.go` |
| 周期报告 | `internal/models/ai/periodicreport.go` |
| 知识文档与分块 | `internal/models/ai/document.go` |
| 会话删除路径 | `internal/domain/ai/session/store.go` |
| 枚举与模型键 | `internal/models/enum.go` |
| 租户作用域 | `internal/pkg/base/tenant.go` |
| 建表迁移 | `internal/migrations/core/001_init.sql`、`internal/migrations/raw/001_init.sql` |
