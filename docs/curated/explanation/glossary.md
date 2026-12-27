# 术语表

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/models/enum.go`、`internal/domain/tagengine`、`internal/domain/ai`、`internal/adapter/http/views`、`agent-docs`、`docs/generated/reference/enums.md`

> 面向：第一次读本项目文档或代码的人，以及需要在评审、排障、交接中说清「这个词到底指哪个对象」的研发、运维与安全审查。
> 目标：读完能回答——某个中文词对应的英文名与代码位置是什么；哪两个词长得像但指不同实体；某个取值是数据库枚举还是纯展示概念。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准。术语按域分组，同一术语只在其主域出现；字段细节以 `docs/generated/reference/schema/` 为准。

## 1. 使用约定

- **中文名 + 英文名**：正文用中文，代码标识、数据库列与接口字段用英文；两者不一致时以代码为准，本文给出对应关系。
- **代码位置写「包或文件 + 关键符号」**，不贴源码；字段级定义查 `docs/generated/reference/schema/<域>/<表名>.md`。
- **易混淆词集中对照**：形近词、同名不同义的词统一放在第 11 章，各组表格内不重复解释。
- **取值来源只有一处**：枚举取值与枚举类名以 `internal/models/enum.go` 的注册为准，前端经 `web/src/utils/enums.ts` 消费同一份词表。

## 2. 三分钟读法

如果只想知道「这个词属于哪一层」，按下面四步判断，多数术语当场可定位：

1. **问「它是数据库里的行吗」**：能对应到一张表就是实体术语（如 `tenant`、`tag_rule`、`agent_session`），去 `docs/generated/reference/schema/` 查字段。
2. **问「它是可枚举的取值吗」**：若答案是「前端下拉能选」，通常是注册过的枚举类（如 `tenantStatus`、`agentRunPhase`），取值以 `internal/models/enum.go` 为准。
3. **问「它只在某个进程内存里存在吗」**：如采集器在线态、RBAC 策略全文、编译后的 Rego 查询、采集器配置，都在 etcd 或进程内，不在 core 库。
4. **问「它是给人看的说法还是代码里的名字」**：如「打标」「重排」「挂起现场」是文档用语，代码里分别是 `RecognizeWithDetail`、`rerank`、`agent_runs`。

第五步留给排障：术语背后通常有一个**判定点**（中间件、外键、唯一索引、TTL）。第 11 章的「判据」列给出该判定点位置，比记定义更有用。

## 3. 组织与平台

| 术语 | 英文/标识 | 定义 | 代码位置 |
| --- | --- | --- | --- |
| 租户 | tenant | 配置、数据与 AI 知识的隔离边界；以 `tenants.name`（≤32 字符）为唯一标识，绝大多数业务表都带 `tenant_name` 列并外键引用它 | `internal/models/core/tenant.go` |
| 系统租户 | system tenant | 承载「代码声明、全租户共享」数据的只读租户：内置技能注册行与四类生成知识；禁止删除（1405），不出现在租户列表与切换器 | `internal/pkg/base/consts.go` 的 `SystemTenant` |
| 默认租户 | default tenant | 由 fixture 种入的普通示例租户；请求未携带租户时回落于此。可被暂停，与 `system` 语义无关 | `internal/migrations/core/002_fixtures.sql` |
| 通配标签 | wide match label | `*` 作为匹配器通配值（共享内置组、共享角色、`p` 行的租户），不是 `tenants` 表里的行 | `internal/pkg/base/consts.go` 的 `WideMatchLabel` |
| 租户暂停 | tenant suspension | 状态 `suspended`：该租户的管理端 HTTP 请求在认证前被拒（1409）；gRPC 采集链路与 worker 继续运行 | `internal/adapter/http/middlewares`、`internal/adapter/http/response/codes.go` |
| 归属租户 | owner tenant | 账号创建时确定的归属（`users.owner_tenant`，外键 `RESTRICT`），决定账号级操作的治理范围；加入其他租户不改变归属 | `internal/models/core/user.go` |
| 当前租户 | current tenant | 本次请求所属租户，按「`X-Tenant` 头 → `tenant` 查询参数 → `tenant` Cookie」解析，均缺省时回落 `default` | `internal/adapter/http/middlewares/tenant_resolve.go` |
| 成员关系 | membership | 用户与用户组之间的 `g` 行，带租户维度；是账号进入某租户并取得权限的唯一途径，`system` 归属组记 `*` | `internal/models/core/rbac_policy.go` 的 `NewUserPolicy`、`IsTenantMember` |
| 用户组节点 | group key | 形如 `group:<owner_tenant>/<name>` 的 Casbin 主体标识；`p` 行的 `v0` 与 `g` 行的 `v1` 都用它 | `internal/models/core/rbac_policy.go` 的 `GroupKey` |
| 权限模板 | policy template | 一个「对象 + 动作」的可授权点（如 `web:/api/v1/tag/rule/list POST`），按 `scope` 分 `system` / `tenant` | `internal/models/core/rbac_policy.go` 的 `RbacPolicyTemplate` |
| 角色 | role | 一组权限模板的集合，**只在写入期**用于生成用户组的 `p` 行，不参与运行时鉴权 | `internal/models/core/role.go` |
| 用户组 | group | 授权主体：一组用户（成员关系）+ 一组关联角色；`builtin=true` 时不可删、改名或改角色关联 | `internal/models/core/group.go` |
| 权限点前缀 | permission prefix | `web:`（管理端 HTTP，动作取方法）、`grpc:`（gRPC，动作 `INVOKE`）、`plaintext:`（字段级明文，动作 `READ`） | `internal/pkg/base/consts.go` |
| 明文查看权限 | plaintext permission | 字段级权限 `plaintext:{crypto\|s3}:{model}:{field}` + `READ`，与接口读权限相互独立 | `internal/adapter/http/views/plaintext/plaintext.go` |
| 租户邀请 | tenant invitation | 把已有账号拉进某租户指定用户组的一次性凭据；兑换时按「租户 + 组名」重新解析用户组，避免错绑 | `internal/models/core/invitation.go` |
| 访问密钥 | access key | 程序化访问凭据：`access_key_id` + 密文 secret，带启停、过期时间与可用领域 | `internal/models/core/access_key.go` |
| 可用领域 | access key domain | 密钥可用于哪类服务：`web`（管理端 API）、`reporter`（采集端 gRPC）；领域不符返回 1108 | `internal/pkg/auth` |
| 生效租户 | access key tenant | 密钥绑定的租户集合，是密钥的权限上限；调用未绑定的租户返回 1109，空集合直接拒绝 | `internal/models/core/access_key.go` 的 `AccessKeyTenant` |
| 配置变更事件 | config change event | 每次配置变更总线广播成功后写入的审计行（`scope` / `change_key` / `revision`），保留 30 天 | `internal/models/core/config_change_event.go` |
| 功能开关 | feature flag | 控制某项能力是否对当前部署开放；关闭时入口不隐藏，以不可用态展示 | `internal/domain/features` |

常见误解：

- 「暂停租户」不等于「停采」：暂停只拦管理端 HTTP，采集端与 worker 仍在写入数据（用于保留现场证据）。
- 「超级管理员」不是独立角色或链路，而是由 Casbin 通配模板 `*` 表达的能力；平台接口仍走 `SystemTenant` 链做 RBAC 判定。
- `groups.owner_tenant='*'` 合法但 `users.owner_tenant='*'` 非法：前者是共享内置组，后者必须指向真实租户行。

## 4. 采集与流量

| 术语 | 英文/标识 | 定义 | 代码位置 |
| --- | --- | --- | --- |
| 采集器 | capturer | 一个抓包实例的元数据，按「租户 + 名称 + 版本」唯一；在线态与配置不落库 | `internal/models/core/capturer.go` |
| 采集配置键 | reporter config key | etcd 键 `reporter/{tenant}/{name}/{version}/cfg`；状态键为 `.../sts/{sessionID}`，按租约维护 | 同上 |
| 双库 | core / raw database | core 是 PostgreSQL（配置、规则、AI、知识库），raw 是 ClickHouse（逐包、传输、聚合、指标明细） | `internal/models/core`、`internal/models/network` |
| 对象存储 | S3 | 存放流量正文、知识库原件与报告产出；对象内容经 zstd + AES-GCM 加密 | `internal/pkg/s3` |
| 对象键租户 | object key tenant | 对象键末段以 `{tenant}.` 开头，是对象级授权的唯一依据；键内租户必须等于记录租户 | `internal/pkg/s3/key.go` |
| Reporter | reporter | 接收采集端 gRPC 上报（`Watch` / `Feedback`）并落库的服务 | `internal/adapter/grpc` |
| 传输模型 | transport model | 可被标签规则处理的目标模型：`HttpTransport`（h1）与 `Http2Transport`（h2 明文） | `internal/models/network/http.go`、`http2.go` |
| 明文 HTTP/2 / h2c | cleartext HTTP/2 | 不承载 TLS 的 HTTP/2；入口有 prior-knowledge 前言与 HTTP/1.1 `Upgrade: h2c` 两种 | `internal/domain/network/detectors` |
| 采集侧解密 | capture-side decryption | 采集端读取本地 NSS keylog，把命中的 TLS 流重写为明文；未命中的 TLS 流丢弃 | `internal/adapter/capture/decrypt` |
| 输入文档 | input document | 规则实际看到的模型投影：`Crypto` / `S3Crypto` 字段被剔除，需用 `crypto.reveal` 取明文 | `internal/domain/tagengine` |
| 指纹 | fingerprint | 从流量提取的识别特征：TCP 被动指纹（客户端/服务端签名、OS、MTU）与 HTTP 指纹（浏览器、服务端软件、设备类别） | `internal/domain/network/detectors`、`internal/models/network/http.go` |
| 流标识 | `tcp_stream_id` | 双向一致的 TCP 流 ID，用于把传输记录关联到逐包表 | `internal/models/network/http.go` 的 `HttpBase` |
| API 元信息 | API meta | 按「协议 + 路径模板 + 方法」归纳的接口身份与命中统计；`protocol` 是身份的一部分 | `internal/models/api/http.go` |
| API 树 | API tree | 自增长归纳的层级结构：根 → 租户 → 端点 → 路径段 → 协议 → 方法 → 查询 / 请求头 / 状态码 / 响应头 | `internal/domain/apitree/http` |
| 节点类型 | node type | API 树节点的枚举取值（`root` / `tenant` / `endpoint` / `segment` / `protocol` / `method` / …），落 `n_type` | `internal/models/enum.go` 的 `NodeType` |
| 值类型 | value type | 路径段取值的语义识别结果（`fix` / `uuid` / `md5` / `int` / `string` / `unknown` 等），落 `v_type` | `internal/models/enum.go` 的 `ValueType` |
| head 快照 | head snapshot | 最新一份完整 API 元信息 / 树，存 core 库；历史批次留 raw 库并 24 小时过期 | `internal/models/api/head.go` |
| 影子表 | staging table | 与 head 同结构的写入缓冲；写完与 head 交换表名，读者看不到半份快照 | `internal/migrations/core/001_init.sql` |
| 维度聚合 | dimension summing | 标签命中按「模型 + 维度 + 维度值 + 天」折叠的聚合，只服务列表与汇总查询 | `internal/models/tag/dimension_summing.go` |
| 设备指纹 | device fingerprint | 从 TCP/HTTP 特征归纳出的客户端或服务端标识，作为标签维度值展示 | `internal/domain/network/detectors`、`internal/adapter/http/views/traffic` |

常见误解：

- 「采集器在线」不能查 `capturers` 表：该表只有 `tenant_name` / `name` / `version`，在线态在 etcd。
- 抓包快照与「一次 HTTP 交换」不是一回事：快照是采集端落盘的原始文件，`http_transports` 是组包后的结构化结果。
- 删除租户不会清理 ClickHouse 里的历史流量，也不删 S3 对象；两库之间没有外键。

## 5. 标签与告警

| 术语 | 英文/标识 | 定义 | 代码位置 |
| --- | --- | --- | --- |
| 标签规则 | tag rule | 一段 Rego 源码，声明在什么条件下给某模型实例打哪些标签（`kind=tag`）或提取客户端 / 用户标识（`kind=client_identity` / `user_identity`）；按「租户 + 模型 + kind」分组 | `internal/models/tag/tag_rule.go` |
| Rego 契约 | rego contract | 规则必须 `package zki` 并按类别产出输出规则：标签规则产出 `tags`（查询 `data.zki.tags`），身份规则产出 `identity`（查询 `data.zki.identity`） | `internal/domain/tagengine` |
| 规则版本 | rule version | 规则变更前的历史快照，`(rule_id, version)` 唯一，最多 30 条 | `internal/models/tag/tag_rule_version.go` |
| 可打标模型键 | taggable model key | `ModelKey` 的子集，允许出现在标签规则 / 事件规则主体 / 聚合表的模型列；当前只有 h1 与 h2 传输模型 | `internal/models/enum.go` 的 `TaggableModelKey` |
| 打标 | tagging | 规则命中后把标签写入传输记录的 `tags` 与 `tag_rules` 列 | `internal/domain/tagengine`、`internal/models/network/base.go` 的 `TagsMeta` |
| 标签归属 | tag rules map | 「标签 → 产生它的规则 ID 集合」的 JSON，用于从标签回链到规则 | `internal/models/network/base.go` 的 `MarshalTagRules` |
| 窗口统计 | tag summing | 按分钟折叠的标签命中统计（`SummingMergeTree`），并用 `groupArray(id)` 保留原始记录 ID | `internal/models/tag/tag_summing.go` |
| 标签维度 | dimension | 聚合与事件规则主体使用的维度类型：`fpTcpClientSig`、`fpTcpServerSig`、`api`、`clientId`、`userId` | `internal/models/enum.go` 的 `Dimension` |
| 维度取值 | item | 维度对应的具体值：指纹签名串，或 `方法 + 空格 + 路径模板` | `internal/models/tag/tag_event_rule.go` 的 `TagEventRule.Item` |
| 事件规则 | tag event rule | 「一个主体 + 一组条件」的高层规则：主体（模型 / 维度 / 维度值 / 细分开关）创建后不可变，规则即主体 | 同文件 `TagEventRule` |
| 事件条件 | event condition | 规则主体上的单条判定口径：在 `window` 内，标签组合表达式的命中次数超过 `threshold` 即命中 | 同文件 `TagEventCondition` |
| 标签事件 | tag event | 事件条件命中后落的一条风险记录，带规则名与 `match_all` 快照 | `internal/models/tag/tag_event_record.go` |
| 命中明细 | event hit | 一条事件下某个条件的命中统计与原始记录 ID 列表 | 同文件 `TagEventRecordHit` |
| 抑制指纹 | dedup key | `SHA-256(租户 + 规则 ID + 主体实例键 model:dimension:item:clientID:userID)`；同指纹在抑制窗口内只告警一次 | `internal/migrations/core/001_init.sql` |
| 抑制窗口 | suppress window | 规则级告警去重时长（纳秒，出厂 1 小时）；0 表示不抑制，显式零值必须原样落库 | `internal/models/tag/tag_event_rule.go` |
| 全条件命中 | match all | `true` 时同一主体实例下全部条件都命中才触发；`false`（默认）任一条件命中即触发 | 同上 |
| 解密声明 | reveal fields | 规则中 `crypto.reveal("字段")` 的字面量字段集合；写入期逐字段授权，求值期按集合 fail-closed | `internal/models/tag/tag_rule.go` 的 `RevealFields` |
| 规则样例 | rule sample | 目标模型实例的 JSON 样例，用于运行期合法性校验；按「租户 + 模型」隔离 | `internal/models/tag/tag_rule_sample.go` |
| 运行期门禁 | runtime validation | 创建 / 更新 / 启用 / 回滚都必须通过的样例试跑校验，任一样例报错即拒绝 | `internal/domain/tagengine` 的 `ValidateGroupRuntime` |

常见误解：

- 「标签规则」与「事件规则」不是父子关系：前者产出标签，后者消费标签聚合，两者之间没有外键。
- 事件记录不是永久审计数据：`tag_event_records.rule_id` 是 `ON DELETE CASCADE`，删规则会连带删历史事件。
- `crypto.reveal` 的权限来自「规则写入人」的字段级明文权限，不从「规则写权限」继承。

## 6. 通知

| 术语 | 英文/标识 | 定义 | 代码位置 |
| --- | --- | --- | --- |
| 通知渠道 | notification channel | 渠道类型实例（如 email、webhook）；配置含凭据，按字段密钥加密落库 | `internal/models/core/notification.go` |
| 通知目标 | notification target | 渠道下的具体接收方（邮箱、Webhook URL、群机器人），带偏好语言 | 同上 |
| 通知组 | notification group | 一组通知目标的集合；每租户至多一个默认组（部分唯一索引保证） | 同上 |
| 目标关联 | group target | 通知组与目标的多对多关联行，`(group_id, target_id)` 唯一 | 同上 |
| 通知模板 | notification template | `(event, channel_type, language)` 唯一的标题与正文模板（Go `text/template`），`*` 为通配 | 同上 |
| 模板来源 | template source | `default`（内置，由事件模板注册表种子化）与 `override`（用户覆盖） | `internal/domain/notify/template.go` |
| 发送记录 | notification record | 「某事件对某目标」的一次投递结果，含状态、渠道消息 ID 与负载快照；`(event_type, event_id, target_id)` 唯一 | `internal/models/core/notification.go` |
| 投递占位 | delivery slot | 发送前对记录行做条件更新抢占槽位；抢占失败返回「稍后重试」，保证同一目标不被并发重复投递 | `internal/domain/notify/service.go` |
| 通知重试 | notification retry | asynq 任务最多重试 3 次；已成功的目标在重试中跳过（幂等） | `internal/adapter/worker/handlers/notify/task.go` |

常见误解：

- 「通知组」不是权限分组，与 `groups`（RBAC 用户组）同名不同义，两者毫无关系。
- 删除渠道/目标不会删历史发送记录：`notification_records` 的 `target_id` / `channel_id` 没有外键。

## 7. AI 运行时

| 术语 | 英文/标识 | 定义 | 代码位置 |
| --- | --- | --- | --- |
| 会话 | session | 用户与助手的一段连续对话，归属「租户 + 属主用户 + Agent 类型」 | `internal/models/ai/session.go` |
| 回合 | turn | 从一次提问（或一次动作续跑）到本轮结束的执行；同一会话内单活跃回合 | `internal/domain/ai/turns/loop.go` |
| TurnLoop | turn loop | 每会话一个的 ADK 多轮驱动：输入生成、Agent 选择、事件投影、续跑映射与 checkpoint | 同上 |
| 领域事件 | domain event | AI 助手唯一的流式输出协议（回合 / 消息 / 内容块 / 工具 / 交互），由 SSE 下发 | `internal/domain/ai/turns` |
| 内容块 | block | 一条助手消息内的有序展示单元：思考、正文、工具调用、审批、问卷、下一步、压缩、中断提示 | 同上 |
| 交互 | interaction | 需要用户参与并持久化的块（审批 / 问卷 / 下一步），落 `agent_interactions` | `internal/models/ai/agent_interaction.go` |
| 交互状态机 | interaction state | 四主状态 `waiting` / `running` / `paused` / `locked`，由既有事实全函数推导，不落库为独立列 | `internal/models/enum.go` 的 `AgentInteractionState` |
| 审核阀门 | review valve | 会话级人审策略 `each` / `auto` / `none`，与单次调用的审核重要级合成决定是否人工审核 | `internal/models/enum.go` 的 `ReviewValve` |
| 审核重要级 | audit level | 对一次客户端工具调用的风险分级（`must` / `suggest` / `auto` / `none`；分级模型不可用时为 `unavailable`） | `internal/domain/ai/agent` |
| 客户端工具 | client tool | 由前端在用户凭据下执行的工具；后端只下发调用描述并等待审批与执行结果 | `internal/domain/ai/agent` |
| 挂起现场 | agent run | 命中客户端工具时落库的业务现场：待执行调用、检索引用、档位、锚点消息；现场不过期 | `internal/models/ai/agent_run.go` |
| 引擎现场 | checkpoint | eino 序列化的图运行快照；续跑优先据此跳过已完成节点 | `internal/models/ai/agent_checkpoint.go` |
| 上下文压缩 | compaction | 把过长历史摘要化以控制上下文预算，进度以压缩块呈现 | `internal/models/ai/session.go` 的 `AgentSessionCompaction` |
| 滚动摘要 | rolling summary | 会话级摘要，覆盖到 `summary_upto_seq`；推进原因分 `rolling` / `auto` / `manual` | 同上 |
| 长期记忆 | memory | 跨轮次保留的事实 / 偏好 / 决策 / 产物；隔离四维为「租户 + 属主 + Agent 类型 + 来源会话」 | `internal/models/ai/memory.go` |
| Agent 类型 | agent kind | `general` / `knowledge` / `rego`；会话与记忆按它隔离 | `internal/models/enum.go` 的 `AgentKind` |
| 会话来由 | session origin | `chat`（用户会话）与 `periodic_report`（内部运行会话，不进助手列表） | `internal/models/enum.go` 的 `SessionOrigin` |
| 技能 | skill | 可复用的 Agent 能力封装，可声明输入字段、固定参数与周期执行能力；按轮次选用 | `internal/models/ai/skill.go` |
| 内置技能 | builtin skill | `agent_skills` 中 `source='builtin'`、固定落在 `system` 的注册行，正文由代码注册表按名提供 | `internal/domain/ai/skill/builtin.go` |
| 技能输入字段 | input fields | 用户声明的 JSON 数组，供报告计划渲染输入表单；周期技能必须且只能有一个 `nowTime` / `date` | `internal/models/ai/skill.go` |
| 固定参数 | fixed fields | 用户声明的 JSON 对象；周期技能须含 `timeOffset` 与 `timeWindow`（Go 时长字符串） | 同上 |
| 周期报告 | periodic report | 按 cron 调度技能生成报告并落对象存储的计划、运行记录与用户关注关系 | `internal/models/ai/periodicreport.go`、`internal/domain/ai/report` |
| 模型档位 | slot | `flash` / `standard` / `advanced` / `embedding` 四个固定槽位，每槽至多绑定一个模型 | `internal/models/enum.go` 的 `Slot`、`AllSlots` |
| 模型类型 | model kind | `chat`（对话）与 `embedding`（向量化）；档位要求的类型由 `SlotKind` 决定 | `internal/pkg/llm`、`internal/models/enum.go` 的 `SlotKind` |
| 接口模式 | API mode | `chat`（Chat Completions）与 `responses`（Response API）；后者只对 chat 类模型有效 | `internal/pkg/llm` 的 `APIMode` |
| MCP 服务器 | MCP server | 远程 MCP 端点登记（`streamable_http` / `sse`），是 MCP 工具的来源；schema 层不含 stdio 本地命令 | `internal/models/ai/llm.go` 的 `McpServer` |
| 工具 | tool | Agent 可调用的能力，来源分 `builtin` / `mcp` / `client`；启停状态落 `llm_tools.enabled` | `internal/models/enum.go` 的 `ToolSource`、`internal/domain/ai/config/tool_specs.go` |
| 参数注册表 | agent params | 行为参数与提示词的唯一来源：出厂值 `default_value` 只由 fixture 写，生效值 `value` 可调 | `internal/domain/ai/config/params.go`、`internal/models/ai/llm.go` 的 `AgentParam` |

常见误解：

- 「技能」不执行代码：它是一段可复用的提示词与流程，真正的执行单元是工具。
- 「运行现场」不过期：只要会话未删，任意时间都能恢复；会话删除是物理删除，现场随之消失。
- `agent_sessions.review_valve` 与单次调用的审核重要级是两个输入，缺一不可。

## 8. 知识库与生成知识

| 术语 | 英文/标识 | 定义 | 代码位置 |
| --- | --- | --- | --- |
| RAG | retrieval-augmented generation | 检索增强生成：模型经内置工具按需检索知识库，再据命中内容作答 | `internal/domain/ai/knowledge` |
| 知识检索工具 | `knowledge_search` | 唯一的内置检索入口，模型入参只有 `query` 与可选的生成分区 `format` | `internal/domain/ai/tools/knowledge.go` |
| 分块 | chunk | 文档切片后的最小检索单元，携带标题路径、正文（加密）、向量与 `tsvector` | `internal/models/ai/document.go` |
| 向量化档位 | embedding slot | 负责把分块与查询编码为向量的档位；维度必须与 `embedding` 列一致 | `internal/models/enum.go`、`internal/domain/ai/llmaccess` |
| 全文检索列 | `tsvector` | 分块的明文词元表示，支撑关键词路召回；与加密正文形成已知取舍 | `internal/models/ai/document.go` |
| 双路召回 | hybrid retrieval | 向量余弦路 + 关键词 `ts_rank_cd` 路各取 `candidates` 条后融合 | `internal/domain/ai/knowledge/retriever.go` |
| 关键词双层查询 | keyword query tiers | 宽松层（CJK 二元组 OR 池）只做过滤召回、严格层（窗口内漏一个）只做排序加权 | `internal/pkg/textsearch/textsearch.go` |
| RRF | reciprocal rank fusion | 默认融合策略，按名次倒数和计分：`Σ 1/(60 + rank)`；未知策略回退 RRF | `internal/domain/ai/retrieval` |
| 候选数 | candidates | 每路召回条数（默认 30），也是融合后送入精排的候选上限 | `internal/domain/ai/config/params.go` |
| 条数上限 | `retrieval.maxTopK` | 注入上下文的条数上限（默认 10）；CAR 开启时是动态条数的上限，关闭时是固定条数 | 同上 |
| 重排 | rerank | 用 `flash` 档位模型对候选做序号重排；调用或解析失败降级为融合排序前 topK | `internal/domain/ai/knowledge/retriever.go` |
| 查询改写 | `retrieval.queryRewriteEnabled` | 检索前用 `flash` 档位把查询扩成少量变体（原查询保留在首位）并做多查询融合；任一环节失败回落原查询，检索不失败 | `internal/domain/ai/knowledge/rewrite.go` |
| 来源冲突 | conflicts | 重排同一次调用产出的冲突对（`indices` 为候选序号）；系统只保留双方都在最终注入集合内的条目，按 citation 下发并要求模型显式说明分歧 | `internal/domain/ai/knowledge/retriever.go`、`internal/domain/ai/tools/knowledge.go` |
| 相关度阈值 | `retrieval.minRelevanceScore` | 最终结果按融合分过滤的阈值（默认 0 关闭）；整批低于阈值时结果集标记 `lowConfidence` | `internal/domain/ai/retrieval/retrieval.go` |
| 向量相似度下限 | `retrieval.minVectorSimilarity` | 向量路最高分低于该值（默认 0.47）时标记 `lowConfidence`，只标记不丢弃；绝对量级，按 embedding 模型定标 | `internal/domain/ai/knowledge/retriever.go` |
| 低置信度 | `lowConfidence` | 结果集级事实：阈值过滤后为空、结果为空，或向量路最高分低于相似度下限时为 true；关键词单路按 2σ 分布判据兜底 | `internal/domain/ai/knowledge/retriever.go`、`internal/domain/ai/retrieval/confidence.go` |
| 注入预算 | `budget.ToolInjectionBudget` | 单次检索注入的 token 预算：生效工具预留的 1/`budget.InjectionSharesPerTurn`（=2）；生效工具预留最多占可用空间一半 | `internal/domain/ai/budget`、`internal/domain/ai/turns/loop.go` |
| 引用采集器 | collector | 单次运行内累积命中，并按「租户 + 文档 + 分块序号」分配稳定编号的组件 | `internal/domain/ai/knowledge/collector.go` |
| 引用编号 | citation | 采集器分配的 1 起编号；模型正文用 `[n]` 标注，前端改写为文档链接 | 同上、`web/src/components/ai/AssistantMarkdown.vue` |
| 生成分区 | ingest partition | 四类代码声明知识：`generated` / `native_api` / `schema` / `capability`，固定落 `system` 租户 | `internal/domain/ai/knowledge/generated_docs.go` |
| 接口目录 | native API catalog | 平台 `/api/v1` 接口的用途与入参出参元信息注册表；`zki sync apis` 写入 `native_api` 分区 | `internal/adapter/http/views/catalog.go` |
| 能力地图 | capability map | 「意图 → 接口」索引，由视图层能力声明派生；`zki sync capabilities` 写入 `capability` 分区 | `internal/adapter/http/views/capability.go`、`internal/domain/ai/capability` |
| 检索试运行 | dry-run | 确定性「检索 → 生成 → 评估」链路，不进工具编排，用于评估 RAG 本身 | `internal/domain/ai/knowledge` |
| 评估指标 | RAGAS-style metrics | Context Precision、Faithfulness、Answer Relevance、Context Utilization 四项 | 同上 |
| 向量对齐 | embedding dimension sync | `zki sync embedding-dimensions` 只改列（破坏性清表），`zki sync embeddings` 只重嵌入内容 | `internal/domain/ai/llmaccess`、`internal/cmd/sync.go` |

常见误解：

- 「共享知识按租户各存一份」是错的：`system` 只存一份，检索时由 `base.TenantScope` 并入调用方范围。
- `format` 只能用于限定四类生成分区，不能用 `markdown` / `pdf` 收窄人工文档。
- 命中按注入预算整块装填后才进模型：装不下的条目整条不注入并在载荷 `message` 提示，不做单条 rune 截断。

## 9. 前端与设计体系

| 术语 | 英文/标识 | 定义 | 代码位置 |
| --- | --- | --- | --- |
| 设计令牌 | design token | 字体、字号、间距、圆角、边框、高度、阴影的唯一定义处；令牌层不定义颜色 | `web/src/styles/tokens.scss` |
| 四层样式 | style layering | 令牌 → 主题（Vuetify）→ 外壳（`.zk-*`）→ 组件（scoped 只布局），上层不得越层造值 | `web/src/plugins/vuetify.ts`、`web/src/styles/main.scss` |
| 外壳类 | `.zk-*` class | 跨组件复用的全局样式类；组件内只写布局 | `web/src/styles/main.scss` |
| 组件骨架 | component skeleton | 统一对话框、展开面板标题、拖拽手柄、表格与布局的复用载体 | `web/src/components/base/AppDialog.vue`、`ExpansionPanelTitle.vue` |
| 枚举类前端绑定 | enum class binding | 后端 `enum.Register` 的类名须与 `EnumClass` 成员、i18n 键 `enum.<类名>.<key>`、`search.toml` 字段绑定一致 | `web/src/utils/enums.ts`、`internal/models/enum.go` |
| 不可用态 | unavailable state | 功能开关关闭时的展示策略：入口不隐藏，以不可用态呈现 | `internal/domain/features` |
| 模型文案结构 | `model.*` i18n | 模型字段文案固定为 `__base` + 每实体的 `name` / `field` / `type` | `web/src/locales/` |
| 认证失效广播 | `AUTH_FAILED_EVENT` | 全局 401 事件：仅在「已登录且不在登录页」时复位状态并跳转；403 不跳转 | `web/src/utils/base.ts` |
| 图表主题 | chart theme | 图表系列色统一取 `ChartTheme.palette`，禁止组件内硬编码颜色 | `web/src/utils/chartTheme.ts` |
| 权限驱动导航 | permission-driven nav | 导航项声明所需 `perm`，无权限时不展示（与「不可用态」是两种不同策略） | `web/src/navigation.ts` |

常见误解：

- 「功能开关关闭」与「没有权限」的界面策略不同：前者仍显示入口、标为不可用；后者直接不渲染导航项。
- 组件里写颜色或间距属于越层：颜色只能取主题变量，数值只能取令牌。

## 10. 工程与治理

| 术语 | 英文/标识 | 定义 | 代码位置 |
| --- | --- | --- | --- |
| 六层分层 | six layers | 入口 / 装配 / 接口 / 领域 / 平台 / 工具，依赖方向固定，由机器门禁校验 | `AGENTS.md`、`internal/tooling/lint/archcheck` |
| 架构门禁 | archcheck | 校验 import 方向与分层归属的检查器（`scripts/check.sh arch`） | 同上 |
| 注释门禁 | commentlint | 校验导出符号注释等约定的检查器 | `internal/tooling/lint/commentlint` |
| 配置漂移门禁 | configcheck | 校验部署样例与配置结构体字段 / 类型一致的检查器 | `internal/tooling/lint/configcheck` |
| 许可证门禁 | licensecheck | 拒绝 GPL / AGPL / LGPL / SSPL 等许可证依赖；例外必须登记并同步许可证清单 | `internal/tooling/lint/licensecheck` |
| 文档注册表 | docs registry | 全部文档条目的唯一登记处：分类、分区、顺序、标题、来源、产物路径 | `internal/tooling/docs/registry.go` |
| Diátaxis 分类 | Diátaxis | 页面种类：`tutorial` / `how-to` / `reference` / `explanation` | `internal/tooling/docs/category.go` |
| 生成文档 | generated docs | 由代码声明或注释派生、可重算的页面，首行带 `DO NOT EDIT`，只写入 `docs/generated/` | `internal/tooling/docs` |
| 策展文档 | curated docs | 人持有并审校的页面（AI 可起草），只写入 `docs/curated/`，必须有元信息头 | `docs/curated/` |
| 投影页 | projection page | 正文由调用方按单一事实来源渲染、导出器只落盘并套统一页头的参考页 | `internal/tooling/docs/export.go` |
| 文档漂移检查 | docs drift check | `zki create docs --check` 导出到临时目录并逐文件比对，任何差异以非零退出 | `internal/cmd/docs.go`、`scripts/check.sh` |
| HotSync | hot sync | 配置变更经 etcd 广播信号、各进程按域 reconcile 的最终一致机制 | `internal/pkg/hotsync` |
| 异步任务 | asynq job | 基于 asynq 的后台任务（解析、打标、检测、通知、报告等），队列可暂停 | `internal/pkg/jobs` |
| 守卫测试 | guard test | 用测试锁定跨层一致性（枚举、fixture、文档、权限覆盖）的测试 | `internal/models/model_key_test.go`、`internal/tooling/docs/registry_test.go` |
| 出厂数据 | fixtures | 由 `002_fixtures.sql` 种入的内置租户、角色、参数与工具行 | `internal/migrations/core/002_fixtures.sql` |
| 版本来源 | SemVer tag | SemVer 2.0.0 + annotated tag 是唯一版本来源；清单 `version` 固定占位 `0.0.0` | `scripts/validate-semver.sh`、`Makefile` |
| 检查入口 | `scripts/check.sh` | 全部检查的单一入口（fmt / build / vet / test / lint / arch / license / docs / config） | `scripts/check.sh` |
| CI 编排 | `scripts/ci.sh` | CI 流水线编排；Makefile 不提供 `ci` 目标 | `scripts/ci.sh` |
| 镜像入口 | `scripts/image.sh` | 驱动 normal / slim / web 三种镜像构建，Dockerfile 在 `deploys/containers/` | `scripts/image.sh` |

常见误解：

- 「生成文档」与「策展文档」目录是硬边界：生成器只能写 `docs/generated/`、`docs/index.md` 与 `docs/nav.json`。
- 「检查」不写在 Makefile 里：全部检查收敛在 `scripts/check.sh`，Makefile 只负责构建。

## 11. 易混淆术语对照

| 术语 A | 术语 B | 差别 | 判据 / 位置 |
| --- | --- | --- | --- |
| 租户 `tenant` | 系统租户 `system` | 前者是隔离边界，后者是唯一的跨租户只读共享区；`system` 不出现在租户列表、不可删除 | `tenants.name`、`base.SystemTenant` |
| 租户 `tenant` | 通配 `*` | `*` 是匹配器通配值，不是 `tenants` 行 | `base.WideMatchLabel` |
| 归属租户 `owner_tenant` | 当前租户 `current tenant` | 前者是账号治理归属（不随请求变化），后者是本次请求落在哪个租户 | `users.owner_tenant`、`tenant_resolve.go` |
| 权限模板 `policy template` | 角色 `role` | 模板是「一个可授权点」，角色是模板的集合；角色不参与运行时鉴权 | `rbac_policy_templates`、`roles` |
| 角色 `role` | 用户组 `group` | 角色只是写入期工具，用户组才是 Casbin 的 `sub` | `p` 行 `v0` = `group:<owner>/<name>` |
| 用户组 `group`（RBAC） | 通知组 `notification group` | 前者是授权主体，后者是收件方集合，两者无任何关联 | `groups`、`notification_groups` |
| 标签规则 `tag rule` | 事件规则 `tag event rule` | 前者决定「打什么标签」，后者决定「标签命中何时变成事件」 | `tag_rules`、`tag_event_rules` |
| 事件规则 `tag event rule` | 标签事件 `tag event` | 前者是配置，后者是运行时记录；删前者会级联删后者 | `tag_event_records.rule_id` 外键 |
| 事件条件 `condition` | 命中明细 `hit` | 条件是配置（更新时删除重建），明细是快照（只存 `condition_id`，无外键） | `tag_event_record_hits` |
| 抑制窗口 `suppress window` | 条件窗口 `window` | 前者是规则级告警去重时长，后者是条件统计命中的时间范围 | `tag_event_rules`、`tag_event_conditions` |
| 技能 `skill` | 工具 `tool` | 技能是提示词与流程封装，工具是可调用函数；技能不执行代码 | `agent_skills`、`llm_tools` |
| 会话 `session` | 回合 `turn` | 会话是一段对话（有 `id`），回合是一次执行（无独立表） | `agent_sessions`、`agent_runs` |
| 运行现场 `agent run` | 引擎现场 `checkpoint` | 前者是业务数据（待执行调用、引用、锚点），后者是 eino 图状态；续跑优先用后者 | `agent_runs`、`agent_checkpoints` |
| 会话状态 `SessionStatus` | 记忆状态 `MemoryStatus` | 取值都是 `active` / `archived`，但作用对象与语义不同，不可互换 | `internal/models/enum.go` |
| 运行现场状态 `AgentRunStatus` | 运行阶段 `AgentRunPhase` | 前者描述现场是否被消费，后者描述一次回合的生命周期终态 | 同上 |
| 模型 `llm model` | 档位 `slot` | 模型是端点登记（可多条），档位是固定四槽的引用（每槽至多一条） | `llm_models`、`llm_bindings` |
| 记忆 `memory` | 知识分块 `chunk` | 记忆是会话内抽取的结论（四维隔离），分块是文档切片（租户内可见） | `agent_memories`、`knowledge_chunks` |
| 摘要 `summary` | 压缩检查点 `compaction` | 摘要是会话当前值，检查点是每次推进的历史快照（用于回退起点） | `agent_sessions.summary`、`agent_session_compactions` |
| 生成分区 `format` | 人工导入格式 | 只有四类生成分区可用于检索限定；`markdown` / `pdf` 等不能 | `knowledge_documents.format` |
| head 快照 | 历史批次 | head 是最新一份完整快照（core 库、无 TTL），历史批次按小时增量（raw 库、24 小时） | `internal/models/api/head.go`、`http.go` |
| 明文权限 `plaintext` | 接口权限 `web:` | 能读接口不等于能看某字段明文，两者独立判定 | `internal/adapter/http/views/plaintext` |
| 可用领域 `domain` | 生效租户 `tenant` | 领域回答「能开哪类服务」，租户回答「在哪几个租户内有效」 | `access_keys.domains`、`access_key_tenants` |
| 功能开关 `feature flag` | 权限 `permission` | 开关是部署级能力有无，权限是账号级可做与否 | `internal/domain/features`、`web/src/navigation.ts` |
| 生成文档 `generated` | 策展文档 `curated` | 前者由生成器写、可重算；后者由人写、需元信息头 | `internal/tooling/docs/registry.go` |
| 租户暂停 `suspended` | 账号停用 `active=false` | 前者停整个租户的管理端请求（1409），后者只是该账号不能登录 | `tenants.status`、`users.active` |

## 12. 源码索引

| 主题 | 文件 |
| --- | --- |
| 枚举取值与注册 | `internal/models/enum.go` |
| 枚举生成参考 | `docs/generated/reference/enums.md` |
| 租户与缓存 | `internal/models/core/tenant.go` |
| 租户解析中间件 | `internal/adapter/http/middlewares/tenant_resolve.go` |
| 租户作用域（并入 system） | `internal/pkg/base/tenant.go` |
| 平台常量（`system` / `*` / 动作） | `internal/pkg/base/consts.go` |
| RBAC 模型与成员关系 | `internal/models/core/rbac_policy.go`、`internal/domain/rbac` |
| 通知模型与投递 | `internal/models/core/notification.go`、`internal/domain/notify/service.go` |
| 通知模板注册表 | `internal/domain/notify/template.go` |
| 标签引擎与目标模型注册表 | `internal/domain/tagengine`、`internal/domain/tagengine/registry.go` |
| 标签事件模型与检测 | `internal/models/tag/tag_event_rule.go`、`internal/adapter/worker/handlers/tag_event` |
| AI 运行时驱动 | `internal/domain/ai/turns/loop.go` |
| AI 事件协议与内容块 | `internal/domain/ai/turns` |
| AI 会话持久化与删除 | `internal/domain/ai/session`、`internal/domain/ai/session/store.go` |
| AI 参数与工具注册表 | `internal/domain/ai/config/params.go`、`internal/domain/ai/config/tool_specs.go` |
| AI 记忆 | `internal/domain/ai/memory`、`internal/domain/ai/memory/store.go` |
| 知识检索 | `internal/domain/ai/knowledge/retriever.go` |
| 引用采集 | `internal/domain/ai/knowledge/collector.go` |
| 检索工具 | `internal/domain/ai/tools/knowledge.go` |
| 融合与去重算法 | `internal/domain/ai/retrieval` |
| 内置技能正文 | `internal/domain/ai/skill/builtin.go` |
| 周期报告 | `internal/domain/ai/report` |
| 向量维度治理 | `internal/domain/ai/llmaccess` |
| 文档注册表与导出 | `internal/tooling/docs/registry.go`、`internal/tooling/docs/export.go` |
| 检查器 | `internal/tooling/lint/archcheck`、`commentlint`、`configcheck`、`licensecheck` |
| 前端枚举与导航 | `web/src/utils/enums.ts`、`web/src/navigation.ts` |
| 前端设计令牌与主题 | `web/src/styles/tokens.scss`、`web/src/plugins/vuetify.ts` |
| 助手富文本渲染 | `web/src/components/ai/AssistantMarkdown.vue` |
| 表结构与保留期 | `internal/migrations/core/001_init.sql`、`internal/migrations/raw/001_init.sql` |
| 检查与发布脚本 | `scripts/check.sh`、`scripts/ci.sh`、`scripts/image.sh` |
