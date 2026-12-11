# 领域模型：实体、关系与生命周期

> 状态：已校对
> 责任人：@olinex
> 依据：`internal/models/core`、`internal/models/network`、`internal/models/tag`、`internal/models/ai`

本页给出系统的实体地图：有哪些实体、它们如何关联、生命周期如何流转，以及字段细节应该去哪里查。字段与表结构的完整定义由生成参考页维护，本页不复制字段表。

## 1. 组织与身份

| 实体 | 作用 | 生命周期要点 |
| --- | --- | --- |
| `Tenant` | 租户边界，所有配置与数据的归属 | 创建后名称不可修改；内置系统租户受保护、禁止删除；状态分 `active` / `suspended` |
| `User` | 登录主体，归属租户在创建时确定 | 创建、改密、停用；账号级操作只作用于归属当前租户的账号；归属租户同时决定账号治理的可见范围；成员关系可跨租户 |
| `UserAvatar` | 用户头像 | 与用户一对一；未上传时按 `unionID` 生成默认 Identicon |
| `UserPasswordReset` | 密码重置令牌 | 一次性、可过期；只保存令牌哈希，不保存明文 |
| `TenantInvitation` | 把已有账号加入租户指定用户组的一次性凭据 | 签发 → 兑换 / 撤销 / 过期；兑换后记录兑换人与时间，撤销只标记不删行 |
| `Role` / `RolePermission` | 一组权限模板的集合，写入期用于给用户组加减权限，不参与运行时鉴权 | 名称不可修改；内置角色只读 |
| `Group` / `GroupRole` | 授权主体（Casbin 的 `sub`），一组用户 + 一组关联角色 | 权限行由「角色 → 权限模板」物化；内置组不可改角色关联 |
| `RbacPolicyTemplate` / `RbacPolicy` | 权限点定义 / 生效的策略行 | 模板按 `scope` 区分平台与租户；`p` 行只由物化服务写入 |
| `AccessKey` | 程序化访问凭据，按「可用领域」（`web` / `reporter`）区分 HTTP 与采集端 gRPC 用途 | 有有效期、启停状态与领域；密钥明文只展示一次 |
| `AccessKeyTenant` | 访问密钥与生效租户的绑定关系 | 创建时至少绑定一个租户；只能在这些租户内使用，越界返回错误码 1109 |
| `AccessKeyPool` | 访问密钥的内存/缓存池（非表实体），负责签名令牌的防重放校验 | 由 provider 进程内持有，随重启重建 |

鉴权链固定为「用户 → 用户组 → `p` 行」：角色只存在于元数据表（`roles` / `role_permissions`），不出现在策略行与分组关系中；用户组的 `p` 行等于其关联角色权限模板的并集。

「成员关系」是用户与用户组之间带租户维度的多对多关系（Casbin 的 `g` 行），是账号进入某个租户并取得权限的唯一途径；账号的归属租户只用于账号级操作与归属判定，不因加入其他租户而改变。已有账号加入新租户经 `TenantInvitation` 完成：邀请只记录「租户 + 用户组名」，兑换时再按组名重新解析用户组，避免组被删除或改归属后错绑。

权限点 object 按接口层分前缀：`web:{FullPath}`（管理端 HTTP，动作取 HTTP 方法）、`grpc:{FullMethod}`（gRPC 接口，动作 `INVOKE`）、`plaintext:{crypto|s3}:{model}:{field}`（字段级明文查看，动作 `READ`）。字段级明文权限与接口权限相互独立：能读流量列表不代表能看某字段明文。

租户是几乎所有实体的外键维度。跨租户操作必须显式解析作用域；系统租户是所有租户可见的只读公共区。

参考：[core 模型参考](../../generated/reference/internal/models/core.md)

## 2. 采集与流量数据

| 实体 | 作用 | 生命周期要点 |
| --- | --- | --- |
| `Capturer` | 采集器实例的元数据 | 以租户 + 名称 + 版本标识；注册、心跳、下线 |
| `Datasource` | 第三方数据源连接配置 | 归属租户；增删改经 etcd 广播热同步；凭据加密落库 |
| `HttpTransport` / `Http2Transport` | HTTP/1.1 与 HTTP/2 一次交换的结构化表示 | 由采集端生成，写入 raw 库；h2 一条流一行，头/尾字段有序 JSON 加密存储；大字段落对象存储 |
| `PacketMeta` / `BaseMeta` / `TagsMeta` 等 | 网络模型的公共元信息片段 | 作为模型字段被复用，不独立建表 |
| `HttpApiMeta` / `HttpApiNode` | API 识别结果：API 元信息与 API 树节点 | head 快照持久化到 PostgreSQL，历史批次写入 ClickHouse；协议是 API 身份的一部分 |
| `DimensionSumming` | 维度聚合（设备指纹、通用维度等） | 由 `tag_summings` 的物化视图写入，按协议 + 维度 + 维度值聚合 |

流量实体是「读多写少、按时间增长」的数据：写入走 ClickHouse，查询按时间与维度过滤。加密字段在规则输入与查询展示中受脱敏约束。

参考：[network 模型参考](../../generated/reference/internal/models/network.md)、[采集架构](../../generated/explanation/capture-architecture.md)

## 3. 标签与告警

| 实体 | 作用 | 生命周期要点 |
| --- | --- | --- |
| `TagRule` | 一条 Rego 规则，绑定目标模型类型 | 归属租户；启停、编辑、删除 |
| `TagRuleVersion` | 规则的历史版本快照 | 每次变更产生版本，可回滚 |
| `TagEventRule` | 事件规则：窗口、条件、通知组 | 与标签规则配合，决定何时产生事件 |
| `TagEventRuleVersion` | 事件规则的历史版本快照 | 每次变更产生版本，可回滚 |
| `TagEventCondition` | 事件条件表达式 | 属于事件规则，随规则版本演进 |
| `TagEventRecord` | 一次命中产生的事件记录 | 只追加；携带规则版本 |
| `TagEventRecordHit` | 事件命中明细（哪些行命中） | 与事件记录一对多 |
| `TagSumming` | 标签窗口聚合统计 | 按窗口滚动计算 |
| `TagRuleSample` | 规则运行期样例数据 | 按租户与模型隔离，供校验使用 |

关系要点：

- 一条标签规则可以有多个历史版本，但同一时刻只有当前版本参与求值。
- 事件规则引用标签规则与通知组；规则变更后，新产生的事件记录使用新版本。
- 事件记录与命中明细是审计与溯源的基础，不随规则删除而删除。

参考：[tag 模型参考](../../generated/reference/internal/models/tag.md)、[教程第 0 章：教程总览与系列路线](../tutorials/00-roadmap.md)

## 4. 通知

| 实体 | 作用 | 生命周期要点 |
| --- | --- | --- |
| `NotificationChannel` | 渠道类型实例（如邮件、Webhook） | 归属租户；凭据加密 |
| `NotificationTarget` | 渠道下的具体投递目标 | 可加入多个通知组 |
| `NotificationGroup` | 目标集合 | 每个租户至多一个默认组 |
| `NotificationGroupTarget` | 组与目标的多对多关联 | 组内目标不重复 |
| `NotificationTemplate` | 租户级模板覆盖 | 未配置时回退到 i18n 默认模板 |
| `NotificationRecord` | 发送记录与负载快照 | 同一事件对同一目标至多一条 |

参考：[如何新增通知渠道与模板](../how-to/add-notify-channel.md)、[core 模型参考](../../generated/reference/internal/models/core.md)

## 5. AI 能力

| 实体 | 作用 | 生命周期要点 |
| --- | --- | --- |
| `LlmModel` / `LlmBinding` | 模型登记与档位绑定 | 绑定决定运行期使用哪个模型；维度与能力需匹配 |
| `McpServer` / `LlmTool` | 外部 MCP 服务与工具登记 | 工具启用受租户与配置控制 |
| `AgentParam` | 运行参数与提示词 | 有出厂值与运行值，可恢复出厂 |
| `AgentSession` | 会话 | 归属用户与租户；可压缩、可归档 |
| `AgentMessage` / `AgentMessageBlock` | 消息与结构化块 | 消息按轮次追加；块承载工具调用、审批、引用等 |
| `AgentMemory` | 长期记忆 | 按租户隔离；可重嵌入 |
| `AgentSkill` | 可复用技能（内置共创技能与自定义技能） | 归属租户；可声明固定参数、输入字段与周期执行能力 |
| `KnowledgeDocument` / `KnowledgeChunk` | 知识库文档与分块 | 文档可加密；支持 Markdown / TXT / DOCX / PDF 入库；分块携带向量与全文检索列 |
| `PeriodicReportPlan` / `PeriodicReportRun` | 周期报告计划与运行记录 | 计划按 cron 调度技能；运行记录保留产出对象键、状态与历史 |
| `PeriodicReportPlanWatch` | 用户对周期报告的订阅关系 | 按租户 + 用户 + 计划记录关注状态 |
| `AgentRun` / `AgentRunEvent` | 一次运行的现场与事件流 | 支持挂起、审批、续跑、取消 |
| `AgentSessionCompaction` | 会话压缩结果 | 旧消息被摘要替换，保留可追溯记录 |

参考：[AI Agent 功能架构详解](agent-architecture.md)、[LLM Agent + RAG 设计](../../generated/explanation/agent-rag-design.md)、[ai 模型参考](../../generated/reference/internal/models/ai.md)

## 6. 关系图

```text
Tenant 1 ── n User（归属）
Tenant 1 ── n TenantInvitation n ── 1 User（兑换人，可空）
User n ── n Group（成员关系，带租户维度）
Group n ── n Role（关联角色）
AccessKey n ── n Tenant（生效租户）
Tenant 1 ── n Capturer
Tenant 1 ── n Datasource
Tenant 1 ── n TagRule 1 ── n TagRuleVersion
Tenant 1 ── n TagEventRule 1 ── n TagEventCondition
Tenant 1 ── n TagEventRule 1 ── n TagEventRuleVersion
Tenant 1 ── n HttpApiMeta / HttpApiNode（协议 + 路径模板 + 方法）
TagSumming 1 ── n DimensionSumming（物化视图展开）
TagEventRule n ── 1 NotificationGroup
TagEventRule 1 ── n TagEventRecord 1 ── n TagEventRecordHit
NotificationGroup n ── n NotificationTarget n ── 1 NotificationChannel
NotificationTarget 1 ── n NotificationRecord
Tenant 1 ── n KnowledgeDocument 1 ── n KnowledgeChunk
Tenant 1 ── n AgentSkill 1 ── n PeriodicReportPlan 1 ── n PeriodicReportRun
PeriodicReportPlan n ── n User（订阅关系 PeriodicReportPlanWatch）
User 1 ── n AgentSession 1 ── n AgentMessage 1 ── n AgentMessageBlock
AgentSession 1 ── n AgentRun 1 ── n AgentRunEvent
Tenant 1 ── n AgentMemory
```

## 7. 生命周期与一致性

- **配置类实体**（规则、数据源、通知）以租户为隔离单位，变更经 etcd 广播到消费进程，最终一致而非强同步。
- **数据类实体**（流量、标签、事件）以追加为主，按时间查询；删除规则不影响既有事件记录。
- **AI 实体** 与会话绑定用户与租户；知识库文档区分人工文档与生成分区，同步只读写各自分区。
- **跨实体删除** 由外键与业务保护共同约束，例如系统租户禁止删除，避免级联清空共享知识。
- **邀请与成员关系**：邀请是一次性凭据，兑换以条件更新抢占邀请码（并发只有一个成功），成员关系写入失败时回滚抢占；成功后广播 RBAC 变更。撤销与过期不影响已兑换记录，审计可追溯；租户被暂停时兑换被拒绝，但既有成员关系与数据保留。

## 8. 字段查哪里

- 表结构与字段含义：`docs/generated/reference/internal/models/<域>.md`（当前为包级参考）。
- 接口入参/出参：`docs/generated/reference/api/index.md`。
- 枚举取值：`docs/generated/reference/enums.md`。
- 配置项：`docs/generated/reference/config.md`。
- CLI 子命令与参数：`docs/generated/reference/cli.md`。
