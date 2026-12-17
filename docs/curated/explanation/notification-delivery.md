# 通知投递体系

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/notify`、`internal/models/core/notification.go`、`internal/adapter/worker/handlers/notify`、`internal/adapter/worker/handlers/mail`、`internal/adapter/http/views/notification`、`internal/pkg/message`

> 面向：需要配置通知渠道与目标、排查「事件有了但通知没到」、维护模板与多语言文案的后端研发与运维。
> 目标：读完能回答——渠道、目标、组、模板、记录五者如何关联；事件如何变成一条通知任务；同一事件为何不会重复发送；失败后重试与幂等的边界在哪；告警文案的语言是如何选定的。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准；新增渠道的分步清单见 `docs/curated/how-to/add-notify-channel.md`，告警配置操作见 `docs/curated/tutorials/06-alert-channel.md`。

## 1. 结论摘要

通知投递是一条「事件 → 解析目标 → 渲染模板 → 占位 → 渠道发送 → 落终态」的异步链路，关键判断如下：

1. **渠道是连接配置，目标是接收者**。渠道（`notification_channels`）承载传输凭据（SMTP 账号密码等），目标（`notification_targets`）承载接收地址（收件邮箱、Webhook URL）与偏好语言；目标必须归属某个渠道，类型由渠道派生并快照。
2. **组只做聚合，不改变投递语义**。事件规则可绑定通知组或直绑单个目标；绑定组时先解析为逐目标直投任务扇出，最终仍走同一条 `notify:send:target` 路径。
3. **通知组真正生效的前提是「有目标且渠道启用」**。组不存在、组内无目标、目标禁用、所属渠道禁用，四种情况一律静默跳过并记日志，不算失败。
4. **幂等靠唯一索引，不靠锁**。`notification_records(event_type, event_id, target_id)` 唯一索引充当互斥锁：`INSERT ... ON CONFLICT DO NOTHING` 抢到槽位的人负责发送，其余人跳过；`pending` 占位有 5 分钟租约，超时视为发送者崩溃可被回收。
5. **模板内容以持久化行为第一优先**。先按 `(事件, 渠道类型, 语言)` 在 `notification_templates` 里按特异性选一行；没有可用行时回退 i18n 内置默认模板（`notify.<template>.title/.content`）；模板键未注册到事件注册表则直接报错，不做兜底。
6. **语言由目标决定**。目标的 `language` 为空或非法时回退平台默认语言；模板的渠道类型与语言均支持 `*` 通配。
7. **发送结果一定落库**。终态写 `payload`（实际发送的标题与正文快照）、`status`、`error`、`message_id`、`notified_at`；`notified_at` 只在成功时写。
8. **系统邮件是另一条链路**。`mail:send` 按系统 SMTP 配置直发指定收件人，不经过渠道/目标，也不落任何发送记录。

一句话概括：**事件先被翻译成「目标 + 模板键 + 参数」，再用记录表的唯一索引抢占一次发送权，按目标语言渲染后经渠道连接池投递，最后把结果写回同一条记录。**

## 2. 边界与职责

| 属于本主题 | 不属于本主题 |
| --- | --- |
| 渠道/目标/组/模板/记录的模型与接口语义 | 事件如何产生（见 `tag-engine-and-events.md`） |
| 异步任务编排、扇出、幂等占位、重试语义 | 标签规则与抑制算法（同上） |
| 模板解析优先级、渲染函数、语言选择 | 前端通知页面交互与表单渲染 |
| 占位渠道的不变式 | 系统 SMTP 配置项本身（见配置参考） |

明确不提供的能力：

- 没有投递确认回执与状态轮询；`message_id` 只保存渠道返回值，不反查。
- 没有全局令牌桶或限流；发送速率由 asynq 并发度与渠道自身能力决定。
- 没有「失败后人工重发」的专用接口；补发通过重新投递任务或再次触发事件完成。

## 3. 总体架构

```mermaid
flowchart LR
  subgraph Core["core PostgreSQL"]
    CH[("notification_channels")]
    TG[("notification_targets")]
    GR[("notification_groups")]
    GT[("notification_group_targets")]
    TP[("notification_templates")]
    RC[("notification_records")]
  end
  subgraph Sources["事件源"]
    TE["标签事件抑制任务"]
    API["管理端目标发送接口"]
  end
  subgraph Worker["worker 进程"]
    SG["notify:send:group"]
    ST["notify:send:target"]
    MS["mail:send"]
  end
  SVC["notify.Service"]
  POOL["message.Pool 渠道连接池"]
  CHANNEL["email / webhook 实现"]

  CH --> TG
  GR --> GT
  GT --> TG
  TE -->|"send:group / send:target"| SG
  TE --> ST
  API -->|"send:target"| ST
  SG -->|"解析并扇出"| SVC
  SG -->|"逐目标投递"| ST
  ST --> SVC
  SVC --> TP
  SVC --> RC
  SVC --> POOL
  POOL --> CHANNEL
  MS -->|"系统 SMTP 直发"| CHANNEL
```

读图要点：`mail:send` 与主链路完全并行，不读写数据库；`notify.Service` 是唯一同时接触模板、记录与渠道池的组件，因此「渲染 + 幂等 + 落终态」三件事集中在一处。

组件职责：

| 组件 | 职责 | 关键文件 |
| --- | --- | --- |
| 通知服务 | 解析组、加载目标、占位、渲染、发送、落终态 | `internal/domain/notify/service.go` |
| 事件模板注册表 | 事件 → 模板键、支持渠道、支持语言、样例参数 | `internal/domain/notify/template.go` |
| 任务契约 | 任务类型常量与载荷构造（含必填校验） | `internal/domain/notify/task.go` |
| 组发送处理器 | 解析组并扇出为逐目标任务 | `internal/adapter/worker/handlers/notify/task.go` |
| 单目标处理器 | 直投单个目标 | 同上 |
| 系统邮件处理器 | 按系统 SMTP 直发 | `internal/adapter/worker/handlers/mail/task.go` |
| 渠道基座 | 渠道接口、工厂注册表、统一发送入口 | `internal/pkg/message/channel.go`、`internal/pkg/message/pool.go` |
| 渠道实现 | `email`（SMTP）、`webhook`（HTTP POST） | `internal/pkg/message/email.go`、`internal/pkg/message/webhook.go` |
| 管理接口 | 渠道/目标/组/模板/记录 CRUD 与试运行 | `internal/adapter/http/views/notification` |

## 4. 数据模型

### 4.1 五张表的关系

```mermaid
erDiagram
  notification_channels ||--o{ notification_targets : "channel_id"
  notification_groups ||--o{ notification_group_targets : "group_id"
  notification_targets ||--o{ notification_group_targets : "target_id"
  notification_groups ||--o{ tag_event_rules : "notification_group_id"
  notification_targets ||--o{ tag_event_rules : "notification_target_id"
  notification_channels ||--o{ notification_records : "channel_id"
  notification_targets ||--o{ notification_records : "target_id"
```

- 渠道 → 目标是一对多且强绑定：删渠道会级联删目标（`ON DELETE CASCADE`）。
- 组与目标多对多，`(group_id, target_id)` 唯一，删除任一端级联删关联行。
- 事件规则可绑定组或直绑目标，两者都可为空；被引用对象删除时置空（`ON DELETE SET NULL`），规则本身不删除。
- 记录不与组/目标建立外键，只保存 ID 快照，因此删除目标后历史记录仍可读。

### 4.2 字段与约束

`notification_channels` / `notification_targets`：

| 字段 | 作用 | 备注 |
| --- | --- | --- |
| `tenant_name` + `name` | 租户内唯一标识 | 唯一索引 |
| `type` | 渠道类型键 | 取值来自 `message.Types()`（当前 `email`、`webhook`） |
| `config` | 配置 JSON | BYTEA，`serializer.Crypto` 加密落库；详情接口只输出密文 |
| `enabled` | 启停 | 停用的渠道/目标不参与发送 |
| 目标 `language` | 偏好语言 | 空串表示平台默认 |
| 目标 `channel_id` | 所属渠道 | 级联删除 |

`notification_groups` 的默认组由部分唯一索引保证「每租户至多一个」：

```sql
CREATE UNIQUE INDEX IF NOT EXISTS uq_notification_groups_tenant_default
    ON notification_groups (tenant_name) WHERE is_default;
```

`notification_templates` 的唯一键是 `(tenant_name, event, channel_type, language)`，`channel_type` 与 `language` 都允许 `*` 通配；`source` 区分 `default` 与 `override`。模板属于配置型数据，模型使用不含 `DeletedAt` 的 `database.BaseModel`，表也不保留 `deleted_at` 列；`restore-default` 直接 `DELETE` 该事件在该租户下的全部行，之后渲染回退到 i18n 默认模板。

`notification_records` 关键字段：

| 字段 | 作用 | 备注 |
| --- | --- | --- |
| `event_type` + `event_id` + `target_id` | 幂等键 | 唯一索引 `uq_notification_records_event_target` |
| `group_id` | 发送时所属组 | 0 表示直接投递（未经通知组）；组扇出透传真实组 ID |
| `channel_id` / `channel_type` | 渠道与类型快照 | 渠道删除或改类型后仍可追溯 |
| `status` | `pending` / `success` / `failed` | 见 `models.NotificationRecordStatus` |
| `error` | 失败原因 | 成功时为空串 |
| `message_id` | 渠道返回值 | SMTP 不返回值，恒空 |
| `payload` | 实际发送的标题与正文 JSON 快照 | 失败时可能是 `{}` |
| `notified_at` | 成功时间 | 失败时为 `NULL` |

### 4.3 凭据加密

渠道与目标的 `config` 都经 `crypto` 序列化器（AES-GCM）加密落库，读取明文走模型上的 `ConfigData()`。接口层的详情/列表结构体直接复用 `*serializer.Crypto`，`MarshalJSON` 输出 base64 密文；查看明文必须走字段级明文权限接口（`plaintext:{crypto|s3}:...`）。

写路径因此有一个容易踩的细节：更新时必须用**结构体 + `Select`**，因为 map 形式的 `Updates` 不会触发序列化器，密文不会重新生成。

## 5. 投递时序

```mermaid
sequenceDiagram
  participant E as "事件源（抑制任务）"
  participant Q as "asynq"
  participant G as "SendGroupHandler"
  participant S as "notify.Service"
  participant DB as "core PostgreSQL"
  participant T as "SendTargetHandler"
  participant P as "message.Pool"
  participant C as "渠道实现"

  E->>Q: notify:send:group（MaxRetry=3）
  Q->>G: 消费
  G->>S: ResolveGroupTargets
  S->>DB: 解析组（指定或租户默认）
  S->>DB: 加载启用目标且渠道启用
  S-->>G: []SendTargetInput
  loop 每个目标
    G->>Q: notify:send:target（MaxRetry=3）
  end
  Q->>T: 消费
  T->>S: SendToTarget
  S->>S: loadDirectTarget（缺失/禁用即跳过）
  S->>DB: INSERT 记录 ON CONFLICT DO NOTHING
  alt 抢到槽位
    S->>DB: 读目标语言
    S->>DB: 解析持久化模板（或 i18n 默认）
    S->>P: Send(渠道类型, 渠道配置, 目标, 渲染结果)
    P->>C: 借出实例并 Send
    C-->>P: messageID / error
    P-->>S: messageID / error
    S->>DB: UPDATE 终态（payload/status/error/notified_at）
  else 未抢到（已成功 / 他人发送中 / 租约内）
    S-->>T: 跳过或 ErrDeliveryPending
  end
```

三层扇出值得注意：一条事件 → 一条组任务 → N 条目标任务的展开发生在 worker 内部，因此组任务本身很快返回，真正的重试成本落在目标级任务上。

## 6. 幂等、重试与失败语义

### 6.1 占位（claim）

`claim` 用唯一索引做互斥锁，分支如下：

| 现有状态 | 判定 | 结果 |
| --- | --- | --- |
| 无记录 | `INSERT ... ON CONFLICT DO NOTHING` 影响 1 行 | 抢到槽位，负责发送 |
| `success` | — | 跳过（幂等） |
| `pending` 且 `updated_at` 在 5 分钟内 | 他人正在发送 | 返回 `ErrDeliveryPending`，交还任务重试 |
| `pending` 且 `updated_at` 早于租约截止 | 发送者崩溃/超时遗留 | 条件更新回收，只有 1 个并发方成功 |
| `failed` | 上次失败 | 条件更新回收 |
| 其他 | 未知状态 | 跳过 |

回收用的是条件更新：

```sql
UPDATE notification_records SET status = 'pending'
WHERE event_type = ? AND event_id = ? AND target_id = ?
  AND (status = 'failed' OR (status = 'pending' AND updated_at < ?))
```

只有 `RowsAffected == 1` 的调用方获得槽位，其余返回 `ErrDeliveryPending`。租约 `claimLease` 固定 5 分钟，取值逻辑是「明显大于一次渠道发送耗时，同时保证崩溃后不会永久占死槽位」。

### 6.2 终态（finalize）

占位成功后，无论渲染还是发送失败，都会走 `finalize` 写终态：

- 成功：`status=success`、`message_id`、`notified_at=now`、`payload` 为渲染结果 JSON。
- 失败：`status=failed`、`error` 为错误文本、`notified_at=NULL`，并把错误返回给任务以触发重试。
- `updated_at` 同时刷新，作为下一次占位租约的基准。

### 6.3 重试的来源

| 失败类型 | 是否重试 | 机制 |
| --- | --- | --- |
| 载荷解析失败 | 是 | 处理器返回错误，asynq 按任务选项重试 |
| 组解析数据库错误 | 是 | 同上 |
| 目标扇出投递失败 | 是 | `errors.Join` 累计后整体返回 |
| 槽位被他人占用 | 是 | `ErrDeliveryPending` 作为瞬时错误返回 |
| 渲染失败 | 是（但记录已置 failed） | `finalize` 返回错误 |
| 渠道发送失败 | 是（但记录已置 failed） | 同上；下次占位从 `failed` 回收 |
| 目标/渠道被禁用 | 否 | 记录日志后返回 nil |
| 组不存在 / 组内无目标 | 否 | 记录日志后返回 nil |

投递侧统一使用 `asynq.MaxRetry(3)`，重试次数写死在投递点（`buildSendTasks`、`SendGroupHandler`、`NotificationTargetSend`），不在消费侧配置。

## 7. 模板、语言与渲染

### 7.1 解析优先级

```mermaid
flowchart TD
  A["Message{template, params}"] --> B{"模板键已注册"}
  B -->|"否"| X["渲染失败：无可预知内容"]
  B -->|"是"| C["按 (事件, 渠道类型, 语言) 查持久化模板"]
  C -->|"命中"| D["text/template 渲染 title / content"]
  C -->|"未命中或渲染失败"| E["回退 i18n notify.<template>.title/.content"]
  E -->|"键缺失或渲染失败"| X
  D --> F["RenderedMessage{title, content, contentType}"]
  E --> F
```

「模板键必须先注册」是硬约束：后端无法预知前端会配置哪些键，未注册的键既没有持久化行也没有默认文案，因此直接报错而不是给一段空文案。

### 7.2 特异性选行

`resolveTemplate` 查出所有 `channel_type ∈ {当前类型, "*"}` 且 `language ∈ {目标语言, "*"}` 的行，然后打分：

| 条件 | 得分 |
| --- | --- |
| 渠道类型精确匹配 | 0 |
| 渠道类型为 `*` | 1 |
| 语言精确匹配 | 0 |
| 语言为 `*` | 1 |

总分最低者优先；平分时先比「渠道是否更精确」，再比「语言是否更精确」，仍平分按 ID 升序。规则是确定性的，同样数据每次渲染结果一致。

### 7.3 渲染函数

模板是 Go `text/template`，`Option("missingkey=zero")` 让缺失参数渲染为零值而非报错，并注入三个语义互斥的函数：

| 函数 | 语义 | 未命中时 |
| --- | --- | --- |
| `T "<i18n键>"` | 直接翻译完整 i18n 键 | 回退键本身 |
| `TenumKey "<类名>" "<key>"` | 按枚举 key 翻译 label | 回退 key |
| `TenumValue "<类名>" "<value>"` | 先按 value 解析条目再翻译 label（value 优先、key 其次） | 回退原 value |

三个函数的类名都兼容 `enum.` 前缀写法，便于模板作者按前端枚举类名书写。

### 7.4 语言选择

- 语言来源只有目标记录的 `language`；空串或解析失败回退 `base.DefaultLanguage`。
- 事件注册表为每个事件声明支持的 `Languages`（当前 `tag_event_record` 支持 `zh-Hans` 与 `en`），供管理端语言下拉使用；语言不支持 `*`，「对所有语言生效」由 `SupportedLanguages` 统一追加。
- 平台语言由 `base.Env.Lang` 决定，默认 `zh-Hans`。

### 7.5 编辑期能力

| 接口 | 作用 |
| --- | --- |
| `POST /notification/template/validate` | 校验编辑器内标题/正文的 `text/template` 语法（恒 200） |
| `POST /notification/template/dry-run` | 用事件内置样例参数渲染编辑器内文本 |
| `POST /notification/template/render-test` | 按事件在租户下解析持久化模板并渲染 |
| `POST /notification/template/restore-default` | 删除该事件在该租户的全部持久化行，回到 i18n 默认 |
| `POST /notification/template/events/meta` | 返回事件支持的语言与可用模板变量清单 |

`EventFields` 把样例参数的顶层键与数组元素对象键合并去重，供编辑器补全 `range` 循环内部的字段（如 `.ConditionName`）。

## 8. 渠道体系

### 8.1 渠道抽象

```go
type Channel interface {
    Type() ChannelType
    Send(ctx context.Context, target *Target, msg *RenderedMessage) (messageID string, err error)
}
```

- 注册表以类型键索引工厂（`Factory(config json.RawMessage) (Channel, error)`），重复注册 panic。
- `RegisterChannel` 同时注册渠道级/目标级配置结构体类型，供接口层反射生成前端表单 schema。
- `message.Pool` 按「类型 + 规范化渠道级配置」建池：配置 JSON 先按键升序规范化，字段顺序不同的等价配置复用同一连接池；渠道实例借出/归还，失效自动重建，进程退出时 `Shutdown` 统一释放。

### 8.2 内置渠道

| 类型 | 渠道级配置 | 目标级配置 | 投递语义 |
| --- | --- | --- | --- |
| `email` | `host`（必填）、`port`（默认 25）、`username`、`password`、`from`（必填且须为邮箱） | `{"to": "..."}`（必填且须为邮箱） | 465 端口隐式 TLS；其余端口在 EHLO 声明支持时升级 STARTTLS，否则明文继续；配置了用户名才执行 AUTH PLAIN；SMTP 不返回消息 ID |
| `webhook` | 空对象（占位符渠道） | `{"url": "...", "headers": {...}}`，`url` 必填且须为 http/https | HTTP POST JSON；2xx 视为成功，非 2xx 报 `webhook: unexpected status <code>` |

Webhook 在建立连接前经 `egress.CheckURL` 做出网校验——目标 URL 由租户自行配置，不校验会让本渠道成为服务端 SSRF 入口。

### 8.3 占位渠道不变式

「占位符渠道」的定义完全是结构性的：**渠道级配置结构体字段数为 0**（`IsPlaceholderType`）。

| 不变式 | 实现位置 |
| --- | --- |
| 每个租户自动拥有占位渠道（`name = type`，`config` 为空，`enabled=true`） | 迁移为存量租户补齐；新租户由创建逻辑在事务内种子化 |
| 前端不得创建占位渠道 | `NotificationChannelCreate` 在 `IsPlaceholderType` 时直接 400 |
| 占位渠道不得删除 | `NotificationChannelBatchDelete` 返回 `CodeNotificationChannelBuiltin` |
| 占位渠道类型清单与代码同源 | `message.PlaceholderTypes()`（当前为 `webhook`） |

这条设计的目的是：Webhook 的连接信息全在目标级配置里，渠道层面没有可配置项，若允许用户自建 webhook 渠道就会产生一堆空配置渠道；固定为租户内置数据后，新增 Webhook 目标只需选类型、填 URL。

## 9. 接口清单

| 方法 | 路径 | 作用 |
| --- | --- | --- |
| POST | `/notification/channel/types` | 渠道类型枚举 + 配置 schema（含 `placeholder` 标记） |
| POST | `/notification/channel/list` `/create` `/:id/get` `/:id/update` | 渠道管理（名称与类型不可变） |
| POST | `/notification/channel/delete` `/enable` `/disable` | 批量删除与启停 |
| POST | `/notification/target/list` `/create` `/:id/get` `/:id/update` | 目标管理（类型由渠道派生） |
| POST | `/notification/target/:id/test-send` | 按目标语言渲染测试消息并**同步实际投递** |
| POST | `/notification/target/:id/send` | 投递 `notify:send:target` 异步任务 |
| POST | `/notification/target/delete` `/enable` `/disable` | 批量删除与启停 |
| POST | `/notification/group/list` `/create` `/:id/get` `/:id/update` | 组管理（更新仅描述） |
| POST | `/notification/group/:id/set-default` | 设默认组 |
| POST | `/notification/group/delete` | 批量删除 |
| POST | `/notification/template/list` `/create` `/update` | 模板管理（写入强制 `source=override`） |
| POST | `/notification/template/restore-default` `/render-test` `/validate` `/dry-run` `/events/meta` | 编辑期能力 |
| POST | `/notification/record/list` `/:id/get` | 发送记录只读查询 |

语义差异需要留意：`test-send` 是**同步真实投递**，不写 `notification_records`，失败以 400 + `CodeNotificationSendFailed` 返回具体原因；`:id/send` 是异步任务，只回显目标与事件引用。

## 10. 关键不变量

1. **渠道与目标的类型必须一致**：目标 `type` 是创建时从渠道派生的快照，后续不可改（渠道类型不可变）。
2. **占位渠道每租户唯一且不可删**：由结构性判定（渠道级配置字段数为 0）驱动，不做硬编码名单。
3. **`config` 只能以密文落库**：更新必须用结构体 + `Select`，否则序列化器不生效。
4. **幂等键是 `(event_type, event_id, target_id)`**：`event_id` 必须非零，0 会让同类型事件折叠到同一条记录。
5. **同一次发送只有一人负责**：占位、回收都靠条件更新，`RowsAffected == 1` 是唯一获胜判据。
6. **`notified_at` 只在成功时写**：失败记录保留 `error`，`notified_at` 保持 `NULL`。
7. **模板键必须先注册**：未注册的键既不查持久化行也不走默认文案，直接失败。
8. **渲染结果必须落 `payload` 快照**：保证「所见即所发」，便于事后核对发送内容。
9. **目标语言为空时用平台默认**：不允许出现「无语言」的渲染分支。
10. **跳过不是失败**：组缺失、目标禁用、渠道禁用一律返回 nil，不产生重试噪音。

## 11. 失败模式与降级

| 现象 | 可能原因 | 行为 | 排查入口 |
| --- | --- | --- | --- |
| 事件有 `alerting` 但无记录 | 规则未绑定组且租户无默认组 | 解析组返回空，任务成功结束 | 查 `notification_groups.is_default` |
| 同上 | 组内无启用目标 | `loadTargets` 过滤后为空 | 查 `notification_group_targets` 与目标 `enabled` |
| 记录 `status=failed`，`error` 为 SMTP 认证失败 | 渠道 `username`/`password` 错误或服务器拒绝 | 返回错误触发重试，最多 3 次 | 查渠道密文配置（需明文权限） |
| 记录 `status=failed`，`error` 为 `unexpected status 4xx` | Webhook 端点拒绝或鉴权头缺失 | 同上 | 查目标 `headers` 与对端日志 |
| 记录 `status=failed`，`error` 含 `egress` | 出网校验拒绝（内网地址、非法 URL） | 同上 | 查目标 URL 是否指向内网 |
| 记录长期 `pending` | 发送者崩溃，租约未到期 | 5 分钟后被下一轮回收 | 等下一轮；`updated_at` 判断租约 |
| 记录已 `success` 但用户没收到 | 渠道 2xx 但实际未送达（如进入垃圾箱） | 系统判成功 | 查渠道侧投递日志 |
| 报错「no usable template」 | 模板键已注册但持久化行渲染失败且 i18n 默认缺失 | `status=failed` | 查 `notification_templates` 与 locales |
| 报错「no notification template spec」 | 模板键未注册到事件注册表 | 直接失败，不做兜底 | 查 `eventTemplateSpecs` |
| 渠道创建 400 | 配置无法被工厂反序列化/校验（如 `port` 传字符串） | 拒绝落库 | 先调 `/channel/types` 拿 schema |
| 创建 webhook 渠道 400 | 占位渠道禁止前端创建 | 拒绝 | 直接建目标即可 |

## 12. 已知不足与改进建议

**12.1 组删除后历史记录的 `group_id` 成为悬空数值。** `notification_records.group_id` 没有外键，通知组删除后历史记录仍保留旧 ID；发送记录是历史留存，不能随配置删除。影响是按组反查时需容忍「组已不存在」。建议展示层对查不到的组回退为「已删除组」，不要把它当成 0 或当前默认组。

**12.2 渲染与发送对渠道类型的取值不一致。** 渲染时用 `target.Channel.Type`，为空则回退 `target.Type` 快照；但 `pool.Send` 只用 `target.Channel.Type`。若渠道 `type` 为空（历史数据或直接改库），会出现「渲染成功、发送报类型未注册」的矛盾错误。建议：统一为一个取值来源，并在加载目标时校验非空。

**12.3 占位失败会消耗重试次数。** `ErrDeliveryPending` 被当作普通错误返回，asynq 会计一次重试。当同一事件对同一目标有并发投递时，落后的任务可能把 3 次重试耗在「等别人发完」上，最终以失败告终（尽管对方已成功）。建议：区分「可等待」与「真失败」，对 `ErrDeliveryPending` 使用 `asynq.RetryIn` 短延迟重试，或不占用重试额度。

**12.4 模板渲染失败不可预览。** `render-test` 只在管理端按需调用，真实发送时的渲染失败只能从 `notification_records.error` 反查，且失败记录不回存渲染前的模板行 ID。建议：在失败记录里附带模板行 ID 与解析路径（持久化/i18n）。

**12.5 记录无保留期与清理。** `notification_records` 只有租户 + 创建时间索引，没有 TTL 或清理任务，长期运行会无界增长。建议：增加与 `tag:event:cleanup` 同类的清理任务，按租户配置保留期。

**12.6 `test-send` 与真实链路行为不一致。** `test-send` 直接调 `MessagePool.Send`，不经模板解析、不写记录、不做幂等；它验证的是「渠道通不通」，不是「告警长什么样」。建议：在 UI 上明确区分「连接测试」与「模板预览」，或让 `test-send` 走 `RenderPreview` + 池发送并标注为非正式投递。

**12.7 缺失速率与并发控制。** 事件风暴时（例如抑制窗口被设为 0 且条件宽泛）会一次性扇出大量目标任务，既压渠道也可能触发对端限流。建议：为每租户/每渠道增加发送令牌桶，或在扇出侧做批量合并。

**12.8 系统邮件与通知邮件是两套配置。** `mail:send` 用系统 SMTP（`smtp.*`），通知 `email` 渠道用租户自建渠道配置；同一部署可能同时存在两套 SMTP 凭据，运维容易混淆。建议：在文档与状态页并列展示两套配置的来源与生效范围。

## 13. 源码索引

| 主题 | 文件 |
| --- | --- |
| 通知服务（解析/占位/渲染/终态） | `internal/domain/notify/service.go` |
| 事件模板注册表 | `internal/domain/notify/template.go` |
| 任务契约与载荷 | `internal/domain/notify/task.go` |
| 枚举注册 | `internal/domain/notify/enum.go` |
| 组发送与单目标处理器 | `internal/adapter/worker/handlers/notify/task.go` |
| 系统邮件处理器 | `internal/adapter/worker/handlers/mail/task.go` |
| 通知模型 | `internal/models/core/notification.go` |
| 记录/状态/事件类型枚举 | `internal/models/enum.go` |
| 渠道基座与工厂 | `internal/pkg/message/channel.go` |
| 渠道连接池 | `internal/pkg/message/pool.go` |
| 模板渲染 | `internal/pkg/message/render.go` |
| 渠道配置 schema | `internal/pkg/message/schema.go` |
| 邮件渠道 | `internal/pkg/message/email.go` |
| Webhook 渠道 | `internal/pkg/message/webhook.go` |
| 渠道接口 | `internal/adapter/http/views/notification/notification_channel.go` |
| 目标接口 | `internal/adapter/http/views/notification/notification_target.go` |
| 组接口 | `internal/adapter/http/views/notification/notification_group.go` |
| 模板接口 | `internal/adapter/http/views/notification/notification_template.go` |
| 记录接口 | `internal/adapter/http/views/notification/notification_record.go` |
| 路由注册 | `internal/adapter/http/views/notification/register.go` |
| 表结构 | `internal/migrations/core/001_init.sql` |
| 占位渠道种子 | `internal/migrations/core/002_fixtures.sql` |
| 事件到通知的绑定 | `internal/adapter/worker/handlers/tag_event/suppress.go` |
