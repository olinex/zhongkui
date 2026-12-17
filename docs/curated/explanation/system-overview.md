# 系统总览：组件、数据流与部署拓扑

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/app/provider`、`internal/cmd`、`internal/adapter`、`deploys/compose`、`deploys/helm`、`internal/migrations`

面向：接手 zhongkui 的后端 / 前端 / 运维研发。

> 目标：读完能回答——有哪些可部署进程、一次采集到告警经过哪些存储、管理端请求怎么被鉴权与路由、AI 运行时挂在哪里、哪些依赖失效会导致什么、首版明确不做什么。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准；字段级细节见「领域模型」与 `docs/generated/reference/`。

---

## 1. 结论摘要

1. **四个后端进程 + 一个静态前端**：管理端 API（`zki run web`）、后台 worker（`zki run worker`）、上报 gRPC（`zki run grpc`）、采集端（`zki run capture`）共用同一个二进制，只是子命令不同；静态前端是独立镜像（Compose 服务名 `zhongkui-web`，后端 API 容器名 `zhongkui-api`）。
2. **两种数据库分工固定**：PostgreSQL（core）承载配置与业务实体，ClickHouse（raw）承载流量时序与聚合；二者不互为备份，也不做双写。
3. **Redis 与 etcd 职责很窄**：Redis 只做缓存与异步任务队列，etcd 只做配置变更广播、服务目录、调度器选主与采集器配置/状态存储。
4. **两条主数据流彼此不同步**：采集链路是「采集端落盘 → gRPC Feedback → 异步 pcap 任务 → ClickHouse」；告警链路是「ClickHouse 物化视图聚合 → worker 定时检测 → 事件落 core 库 → 通知投递」。管理端只消费这两条链路的结果，不参与写入流量。
5. **配置变更走统一总线**：事件只带信号（scope / 租户 / 精准 key / revision），订阅方收到后回库收敛；事件丢失由周期兜底 Resync 覆盖，因此「事件即数据」的一致性隐患被结构性地排除。
6. **多租户是三层叠加**：库里 `tenant_name` 列、请求期租户解析与校验中间件、Casbin 策略行；缺任一层都可能跨租户读。
7. **AI 运行时不是独立服务**：它是 web 与 worker 进程内的装配件（`ai.Runtime`），复用同一套租户、RBAC 与字段明文权限边界。
8. **首版刻意留白**：ARP 解析、TLS 握手元数据、通用应用层模型、API 树人工纠错、跨租户联邦检索都未实现，见第 13 章。

---

## 2. 运行组件

| 组件 | 启动命令 | 入口 | 主要职责 | 代码 |
| --- | --- | --- | --- | --- |
| 管理端 API | `zki run web` | HTTP `:8080`，健康探针 `:19090` | 路由注册、鉴权授权、配置增删改查、流量与事件查询、AI 会话 SSE | `internal/adapter/http` |
| 后台 worker | `zki run worker` | 无入站端口，仅健康探针 | 队列消费、定时任务、分布式流处理、快照刷新、周期报告 | `internal/adapter/worker` |
| 上报 gRPC | `zki run grpc` | gRPC `:8081`（默认启用 TLS） | 采集器配置推流（Watch）与状态回传（Feedback）、投递解析任务 | `internal/adapter/grpc` |
| 采集端 | `zki run capture` | 出向 gRPC + 本地磁盘 + S3 | 抓包、流式压缩加密落盘、分片上传、可选 TLS 解密 | `internal/adapter/capture` |
| 静态前端 | 独立镜像 | HTTP `:80`（nginx） | Vue 3 控制台，反代 `/api` 到 API 进程 | `web`、`deploys/containers/web.Dockerfile` |
| CLI | `zki <verb>` | 终端 | `describe` / `migrate` / `create` / `sync` / `s3` / `clear` 六组运维命令 | `internal/cmd` |

同一进程内还并存多种后台能力，它们不是独立部署单元：

| 能力 | 承载进程 | 说明 |
| --- | --- | --- |
| 配置变更总线（hotsync） | web、worker | web 订阅 rbac / ai / tagrule / datasource；worker 订阅 tagrule / datasource / apitree / ai |
| 标签识别引擎 | web、worker | `tagengine.Engine` 只做本地编译缓存收敛，规则数据在 core 库 |
| 异步任务服务器 | worker | asynq，队列 `critical` / `default` / `low`，权重 6 / 3 / 1 |
| 调度器 | worker | 基于 etcd 选主的单活调度器，按 cron / interval 投递任务 |
| 流处理器 | worker | `ipv4-tcp` 与 `ipv6-tcp` 两个分布式常驻处理器，按租约分片轮询 ClickHouse |
| API 快照刷新器 | worker | 维护实例租约并加载 API 树最新快照 |
| 健康探针 | web、worker、grpc | `/healthz` `/readyz` `/startupz`，并可选向 etcd 服务目录上报 |
| AI 运行时 | web、worker | web 面向会话；worker 面向周期报告的 `api_invoke` 能力白名单 |

---

## 3. 部署拓扑

```mermaid
flowchart LR
  subgraph Edge["入口"]
    B["浏览器"]
    N["nginx / Ingress"]
    CAP["采集端<br/>zki run capture"]
  end

  subgraph App["zhongkui 进程"]
    WEB["静态前端<br/>zhongkui-web"]
    API["管理端 API<br/>zki run web"]
    WRK["worker<br/>zki run worker"]
    GRPC["Reporter gRPC<br/>zki run grpc"]
  end

  subgraph Data["数据与基础设施"]
    PG[("PostgreSQL core<br/>pgvector")]
    CH[("ClickHouse raw")]
    RD[("Redis<br/>cache / pipeline")]
    ET[("etcd")]
    S3[("S3 兼容存储")]
  end

  LLM["LLM 端点<br/>OpenAI 兼容"]

  B --> N
  N --> WEB
  N --> API
  CAP -->|"Watch / Feedback"| GRPC
  CAP -->|"分片上传 .zkcn"| S3
  WEB -->|"/api 反代"| API
  API --> PG
  API --> CH
  API --> RD
  API --> ET
  API --> S3
  WRK --> PG
  WRK --> CH
  WRK --> RD
  WRK --> ET
  WRK --> S3
  GRPC --> PG
  GRPC --> RD
  GRPC --> ET
  API -->|"对话 / 向量"| LLM
  WRK -->|"周期报告"| LLM
```

这张图只表达「谁连谁」，不表达调用频率：API 与 worker 对 ClickHouse 的访问是查询与批量写入两种模式，gRPC 只写 etcd 与投递任务、不直接写 ClickHouse。

### 3.1 三种部署形态

| 形态 | 入口文件 | 进程编排 | 适用 |
| --- | --- | --- | --- |
| 单机容器 | `deploys/compose/docker-compose.yml` | Compose 一次拉起 postgres / clickhouse / redis / etcd / rustfs 与四个 zhongkui 服务，外加 `s3-init`、`zhongkui-init`、`zhongkui-migrate` 三个一次性任务 | 试用、单机演示 |
| Kubernetes | `deploys/helm/zhongkui` | web / api / worker / grpc 为 Deployment，采集端为 DaemonSet，迁移为 Job，含 Ingress、Secret、可选 OTel Collector | 生产 |
| 二进制 | `deploys/binary` | systemd 单元 `zk-web.service` / `zk-worker.service` / `zk-grpc.service` / `zk-capture.service` + `nginx.conf.template` | 无容器环境 |

Compose 的默认端口只绑回环地址（`127.0.0.1`），唯一对外开放的是 `zhongkui-web` 的 80 端口；这是「先能跑起来，再谈暴露面」的取舍。

### 3.2 端口与探针

| 端口 | 默认值 | 归属 | 备注 |
| --- | --- | --- | --- |
| API HTTP | 8080 | `zki run web` | `/api/v1` 与 `/ping` |
| 健康探针 | 19090 | web / worker / grpc | 取 `[health].port`；容器部署各自隔离，同主机多进程需按进程改端口 |
| Reporter gRPC | 8081 | `zki run grpc` | `[grpc.server.reporter].tls.enabled` 默认 true |
| 前端 | 80 | `zhongkui-web` | 反代 `/api` 与 `/docs` |

`/readyz` 的语义是「已启动、未关机，且**全部已配置**的依赖可达」，任一已配置依赖探测失败即返回 503 并带 JSON 化依赖状态；`/healthz` 只看是否在监听且未关机。就绪探测覆盖 core / raw 数据库、cache / pipeline Redis、etcd、S3、SMTP 与两个 LLM 档位，实现见 `internal/app/provider/status.go` 的 `NewDependencyRegistry`。

---

## 4. 组件交互

```mermaid
sequenceDiagram
  participant U as 用户
  participant W as 前端
  participant A as 管理端 API
  participant E as etcd
  participant P as PostgreSQL
  participant R as Redis

  U->>W: 打开页面
  W->>A: POST /api/v1/...（HttpOnly Cookie）
  A->>A: 租户提取 → 租户校验 → 认证 → RBAC 授权
  A->>P: 读配置 / 业务实体
  A->>R: 限流计数、访问密钥池
  A-->>W: 统一响应封套
  A->>E: 写路径广播变更信号
  E-->>A: 本进程 hotsync 收敛
  E-->>R: （worker 侧）订阅同一 scope
```

关键点在于写路径的顺序：**先落库、再广播、再返回**。广播失败不回滚已提交的业务写入（事件只是信号，兜底 Resync 会补上）；但「落库失败」与「广播失败」对调用方的表现不同，前者返回错误，后者只记日志与审计行 `config_change_events`。

### 4.1 装配链路

`internal/cmd/root.go` 的 `PersistentPreRunE` 是唯一的装配入口：先用 `do.New()` 建注入器，再按固定顺序注册全部 provider（配置、密钥派生、翻译器、S3、Gin、RBAC、各日志器、core/raw 数据库、两个 Redis、访问密钥池、etcd、hotsync、RBAC 同步器、标签引擎、API 识别器与学习器、快照刷新器、对象缓存、SQLite vtable 池、数据源收敛器、Reporter gRPC 服务端与客户端、管道检查器 / 调度器 / 注册表 / 客户端 / 服务端、采集客户端、邮件、功能开关、报告端点、消息池、JS 引擎、AI 运行时）。

三个「必须在其它一切之前解析」的项是密钥派生器、翻译器与 OTel 关闭器；`MessagePool` 与 `SQLiteVTabPools` 在启动期预解析，确保它们进入优雅关闭序列。退出时统一走 `ShutdownWithContext`（10 秒兜底），实际清理由 provider 实现的 `Shutdowner` 系列接口驱动。

---

## 5. 两条主数据流

### 5.1 采集到告警

```mermaid
flowchart TD
  A["网卡抓包<br/>XDP → afpacket → libpcap"] --> B["可选：NSS keylog<br/>TLS 流改写为明文"]
  B --> C["流式 Zstd + AES-GCM<br/>分片 .zkcn 落本地"]
  C --> D["S3 上传<br/>pcap/tenant/name/version"]
  D --> E["Feedback 回传分片已上传"]
  E --> F["Worker 投递 pcap 解析任务"]
  F --> G["解析包 → 网络模型<br/>批量写 ClickHouse"]
  G --> H["流处理器重组 TCP<br/>识别 HTTP/1.1 与 HTTP/2"]
  H --> I["标签引擎执行 Rego<br/>写 tags / tag_rules"]
  I --> J["物化视图聚合<br/>tag_summings → dimension_summings"]
  J --> K["定时任务 tag:event:detect<br/>单条 UNION ALL 查询"]
  K --> L["事件入库<br/>status=pending"]
  L --> M["tag:event:suppress<br/>抑制窗口判定"]
  M --> N["通知服务<br/>渲染模板并投递"]
```

| 阶段 | 触发方式 | 写入目标 | 失败语义 |
| --- | --- | --- | --- |
| 抓包与落盘 | 采集端常驻 | 本地 `dumpDir` | 分片保留在 `pendingFiles`，重试上传 |
| 上传 | 上传循环按分片 | S3 | 失败按退避重试；成功后删本地文件 |
| Feedback | gRPC 流，逐条 checksum | etcd（带租约的状态键） | 链路异常由 Watch 心跳超时判定 |
| pcap 解析 | worker 消费队列任务 | ClickHouse | 任务重试；统计经 `pcap` handler 打印 |
| 流重组与识别 | 分布式常驻处理器 | ClickHouse | 单处理器创建失败仅跳过，不影响其它处理器 |
| 打标 | 处理器内 `tagStage` | 传输记录 `tags` / `tag_rules` | 尽力而为：失败告警后透传，不中断入库 |
| 窗口聚合 | ClickHouse 物化视图 | `tag_summings` / `dimension_summings` | 由引擎保证；TTL 到期自动清理 |
| 事件检测 | 调度任务 `tag:event:detect` | `tag_event_records` / `tag_event_record_hits` | 返回错误则队列重试；非法条件跳过并埋点 |
| 抑制评估 | 调度任务 `tag:event:suppress` | 事件状态流转 | 同上去重键 `dedup_key` 判定窗口 |
| 通知投递 | 队列任务 `notify` | `notification_records` | 占位租约 5 分钟，超时可被后续重试回收 |

边界：

- 规则只能读到模型暴露的输入文档，加密字段需经 `crypto.reveal` 且在写规则时已逐字段授权。
- 打标是**尽力而为**：标签引擎异常时数据照常入库，只丢标签，不丢流量。
- 事件判定在标签引擎与 worker 内完成，通知只消费事件，不参与判定。
- 告警链路完全异步：采集端与 worker 之间没有任何同步调用。

### 5.2 管理端查询

```mermaid
sequenceDiagram
  participant C as 客户端
  participant G as Gin 引擎
  participant M as 中间件链
  participant V as 视图层
  participant D as 领域 / 存储

  C->>G: POST /api/v1/<domain>/<resource>/<action>
  G->>G: Recovery / OTel / 安全头 / CORS / 访问日志 / 翻译 / 路径规范
  G->>M: 按分组选择五条具名链之一
  M->>M: 租户提取 → 租户校验 → 认证 → 授权
  M->>V: views.Bind 注入的静态依赖已就位
  V->>V: In 结构体校验 → 显式映射
  V->>D: 查询 core / raw、调用领域服务
  D-->>V: 模型
  V->>V: 映射为独立 Out（禁止直接复用模型）
  V-->>C: 统一响应封套 / 业务错误码
```

| 链名 | 中间件 | 用途 |
| --- | --- | --- |
| `Public` | 无 | 忘记密码、凭令牌重置、`/features/list` |
| `Login` | 无认证，但取注册期注入的认证器 | 登录、刷新令牌 |
| `Authenticated` | 强制认证 | `/user/self`、`/admin/enum` |
| `Tenant` | 租户提取 → 租户校验 → 认证 → 授权 | 绝大多数业务接口 |
| `SystemTenant` | 固定 system 租户 → 校验 → 认证 → 授权 | `llm` 域、`etl` 等平台接口 |

全局中间件顺序即执行顺序：`gin.Recovery` → `OtelMiddleware` → `SecureHeadersMiddleware` → `CORSHeadersMiddleware` → `ZapLoggerMiddleware` → `TranslateMiddleware` → `CanonicalPathMiddleware`（拒绝含 `.` / `..` 点段的路径，先于限流与鉴权）。

视图层的硬约束是 In/Out 与模型解耦：处理器先查模型，再经 `newXxxOut` 逐字段映射，json tag 必须与来源字段一致，避免模型演进泄漏成接口契约变更。

---

## 6. AI 运行时位置

AI 运行时是**进程内装配件**，不是独立服务，也没有独立端口。

| 位置 | 装配点 | 承担 |
| --- | --- | --- |
| web | `manager.Deps.AiRuntime` → `views.Deps.Ai` | 会话 SSE、知识库 CRUD、检索试运行、工具编排 |
| worker | `handlerdeps.Deps.Ai` | 周期报告运行时的 `api_invoke` 能力调用 |
| 配置来源 | `llm_models` / `llm_bindings` / `agent_params` | 模型端点、档位绑定、行为参数；参数出厂值由 fixture 注入 |
| 收敛方式 | hotsync `scope=ai` | 配置变更后整体重建运行时装配态（含 MCP 拨号） |

worker 侧必须在启动时调用 `aiRuntime.SetCapabilities(manager.CollectCapabilities())`：worker 不注册 HTTP 路由，若不显式注入同一份能力目录，后台周期报告经 `api_invoke` 调用接口时白名单为空、全部被拒。web 侧在 `RouteRegister` 结束时注入同一份快照。

首次装配失败（如 embedding 维度与库列不一致、绑定模型端点信息不完整）会中止启动；模型注册表为空则装配为「未启用」而正常启动，等待前端注册模型。

---

## 7. 存储矩阵

| 存储 | 承载内容 | 关键约束 | 失效后果 |
| --- | --- | --- | --- |
| PostgreSQL core | 租户、用户、RBAC、通知、标签规则与事件、数据源、知识库、Agent 会话与记忆、LLM 配置、API head 快照、识别反馈、配置变更审计 | 加密列经 `serializer.Crypto`（AES-GCM）、摘要列经 `serializer.Hash`（HMAC-SHA256） | 全站不可用，`/readyz` 503 |
| ClickHouse raw | 逐包模型、网络栈、HTTP/1.1 与 HTTP/2 传输、API 历史批次、标签分钟聚合、维度日聚合、OTel 指标点 | 建表即带 TTL 与分区，见下表 | 流量查询与事件检测失败，采集数据写入失败 |
| Redis cache（db 0） | 限流计数、访问密钥池 | 可降级为进程内计数 | `/readyz` 失败，限流退化 |
| Redis pipeline（db 1） | asynq 队列与调度状态 | 与 cache 分库，互不影响 | 异步任务停摆，流处理器不受影响 |
| etcd | 采集器配置与状态、配置变更事件与状态心跳、服务目录、调度器选主 | 键均带项目前缀，状态键带租约 | 配置广播与选主失效，总线退化为仅本地收敛 |
| S3 兼容存储 | 抓包分片、HTTP 报文体、知识库原件、周期报告产物 | 对象键带租户前缀，正文经 zstd + AES-GCM | 大字段不可读写，`req_body_skipped` 置位 |

### 7.1 ClickHouse 保留期

| 表 | 引擎 | 保留/TTL |
| --- | --- | --- |
| `packet_ethernets` / `packet_linux_slls` / `packet_linux_sll2s` / `packet_ppps` / `packet_dot11s` | MergeTree | 24 小时 |
| `packet_ipv4` / `packet_ipv6` / `packet_ipv4_tcps` / `packet_ipv6_tcps` / `packet_ipv4_udps` / `packet_ipv6_udps` | MergeTree | 24 小时 |
| `network_stacks` | MergeTree | 180 天 |
| `http_transports` / `http2_transports` | MergeTree | 180 天 |
| `http_api_meta` / `http_api_nodes` | MergeTree，按 `batch` 分区 | 24 小时 |
| `tag_summings` | SummingMergeTree，按天分区 | 30 天 |
| `dimension_summings` | AggregatingMergeTree，按天分区 | 180 天 |
| `otel_metric_points` | MergeTree，按天分区 | 30 天 |

逐包明细只留 24 小时、传输记录留 180 天，是「原始证据短期、结构化结果长期」的取舍：需要长周期回溯时依赖传输模型与聚合表，而不是回放原始包。

### 7.2 对象键约定

| 用途 | 键格式 | 构造位置 |
| --- | --- | --- |
| 抓包分片 | `pcap/{tenant}/{name}/{version}/{unixmilli}_{sessionID}.zkcn` | `internal/pkg/s3` 的 `BuildCaptureObjectKey` |
| HTTP 报文体 | `body/request\|response/{tenant}.{hash}.{ext}` | 采集与解析共用的键构造 |
| 知识库原件 | `knowledge/<tenant>/<id>.<format>` | 知识库上传路径 |
| 标签规则样例副本 | `sample/{model}/{uid}/{tenant}.{field}.{ext}` | 样例落盘 |

键末段以 `{tenant}.` 开头是对象级授权的唯一依据：读取与复制前必须解析键内租户并与目标记录租户比对，字段级权限只说明「可看该字段」，不说明「可看任意对象键」。

---

## 8. 多租户与 system 边界

- **租户是隔离单位**：core 与 raw 的业务表都带 `tenant_name` / `tenant` 列，聚合与查询按它分组。
- **`default` 与 `system` 是内置租户**，由迁移 fixture 种入；`system` 另有平台语义。
- **`system` 的三重身份**：平台用户组 / 角色的归属租户、代码声明公开共享数据（接口目录、生成文档、内置技能）的唯一落点、前端不可见且禁止删除的只读区。
- **归属租户 ≠ 成员关系**：`users.owner_tenant` 决定账号级操作归属，跨租户协作只经带租户维度的成员关系（Casbin `g` 行）完成；账号归属不因加入其它租户而改变。
- **暂停只停管理端**：租户状态 `suspended` 时，该租户的 HTTP 请求在认证之前按 1409 拒绝；gRPC Reporter、采集端与后台 worker 继续运行，用于保留现场证据。
- **字段级明文权限与接口权限解耦**：`plaintext:{crypto|s3}:{model}:{field}` + `READ` 是独立权限点，能读流量列表不代表能看某字段明文。
- **AI 不绕过边界**：检索的租户与文档范围由回合上下文注入，工具入参不暴露租户；规则输入文档剔除敏感字段，`crypto.reveal` 只允许写规则期已授权字段。

---

## 9. 配置与启动顺序

### 9.1 配置来源与优先级

| 层 | 位置 | 说明 |
| --- | --- | --- |
| 配置文件 | `config.toml`（`--config` 指定） | 唯一完整配置来源，结构见 `deploys/compose/config.example.toml` |
| 环境变量 | `ZKI_*` | 覆盖配置项，Compose 与 Helm 主要走这条 |
| OTel 环境变量 | `OTEL_*` | 独立于 `ZKI_*`，内置指标落库恒开启，外部导出默认关闭 |
| 运行期参数 | `agent_params` 表 | LLM 行为参数不固化在配置里，改动经 hotsync `scope=ai` 生效 |

`zki describe config` 打印全部配置项，`zki describe deps` 探测全部依赖连通性。部署样例（二进制 / Compose / Helm）与 `zki create default-config` 的字段必须一致，由 `scripts/check.sh config` 校验。

### 9.2 启动顺序

1. **基础设施就绪**：PostgreSQL、ClickHouse、Redis、etcd、S3（含 bucket 存在）。Compose 用 healthcheck 表达，Helm 用外部依赖 + 迁移 Job。
2. **一次性初始化**：生成密码本（`zki create password-book`，缺失则拒绝启动且不回退内置密码本）与 Reporter TLS 证书（`zki create tls --name reporter`）。
3. **迁移**：`zki migrate up` 依次应用 core 与 raw 两套 goose 迁移，fixture 种入内置租户、内置用户组 / 角色 / 策略模板与 `agent_params` 出厂值。
4. **进程装配**：`PersistentPreRunE` 注册并解析 provider；密钥派生器、翻译器、OTel 关闭器最先解析。
5. **API 进程**：先 `Bind` hotsync（必须在路由注册前，使首个请求到达时写路径已能命中本地收敛）→ `RouteRegister` → 初始化租户缓存（`core.Cache.SetDB` + `Load`，失败即返回错误）→ 注册路由与能力快照 → 启动健康探针 → 启动总线 → 启动 HTTP 服务。
6. **worker**：装配 AI 运行时 → 注册 handler → 注入能力目录 → 解析队列服务端、调度器、处理器工厂 → `Binding` hotsync → 用 `runtime.Group` 统一编排「健康探针、总线、快照刷新器、队列服务端、选举调度器、各处理器」的启动与关闭。
7. **gRPC**：解析密钥派生器 → 启动健康探针 → 组装 Reporter 依赖 → 运行 gRPC 服务。
8. **采集端**：连 Reporter 拉取首帧配置 → 创建 `wire`（XDP → afpacket → libpcap 依次降级）→ 并发运行 watch / feedback / upload 三条长期任务。

启动顺序里有两个隐含依赖值得记住：**租户缓存在首批请求前必须加载完成**（否则租户隔离不可用），**能力白名单在 worker 首次 `api_invoke` 前必须注入**（否则能力调用全被拒）。

---

## 10. 关键不变量

1. **core 与 raw 不交叉写**：配置与实体只写 PostgreSQL，流量与聚合只写 ClickHouse。
2. **写路径顺序是「落库 → 广播 → 返回」**：先广播后落库会让订阅方读到旧值。
3. **事件只带信号**：hotsync 载荷不含配置内容，订阅方一律回库收敛。
4. **租户必须在认证之前确定**：`Tenant` 链顺序不可交换，否则凭据无法在正确租户范围内自检。
5. **`p` / `g` 行只由 Casbin 引擎写入**：`p` 行只由物化服务写入，禁止直接改表。
6. **加密字段必须走「结构体 + `Select(列)`」更新**：`Updates(map)` 绕过序列化器，会明文直写。
7. **对象键租户前缀是对象级授权的唯一依据**：不可为此回查业务表。
8. **打标失败不阻断入库**：流量主线优先于标签完整性。
9. **采集端不持有平台配置**：配置只由 Reporter 下发，版本不一致视为致命错误。
10. **`system` 禁止删除**：删它会级联清空共享知识。

---

## 11. 失败模式与降级

| 故障域 | 触发条件 | 系统行为 | 影响面 |
| --- | --- | --- | --- |
| core PostgreSQL | 连接或探测失败 | 启动即失败；运行期请求返回错误；`/readyz` 503 | 全站不可用 |
| raw ClickHouse | 连接或探测失败 | 流量查询报错；事件检测任务重试 | 流量视图与告警链路中断，采集端仍可上传 |
| Redis cache | 不可达 | 登录 / 找回密码限流降级为进程内固定窗口计数；`/readyz` 失败 | 多实例各节点独立计数，编排层应摘流量 |
| Redis pipeline | 不可达 | 任务投递与调度失败；流处理器仍独立运行 | 异步能力停摆，实时处理继续 |
| etcd | 不可达 | 配置广播失效，总线退化为仅本地收敛；调度器选主失败；采集器配置不可下发 | 配置改动不扩散，直到 etcd 恢复 |
| S3 | 不可达 | 报文体标记 `req_body_skipped`；知识库原件读写失败 | 大字段与原件不可用，结构化字段仍可查 |
| LLM 端点 | 超时或鉴权失败 | 功能开关以「不可用 + 原因」下发，前端展示不可用态；检索重排失败降级为融合排序 | AI 能力降级，其余功能不受影响 |
| 采集端链路 | Watch 心跳超时 / 全局版本不一致 | 客户端主动退出并按退避重连 | 单采集器中断 |
| 采集端解密 | keylog 未命中或套件不支持 | 该 TLS 流丢弃，不产生明文报文 | 该连接不可分析 |
| hotsync 收敛 | 重试耗尽 | 降级为一次全量收敛并标记 `degraded` | 收敛延迟增大，数据仍最终一致 |
| hotsync watch | revision 被压缩（`ErrCompacted`） | 回退全量收敛后继续监听 | 短时重读全表 |
| 通知投递 | 目标无可用渠道 / 组未绑定目标 | 静默跳过并记日志 | 该事件不产生通知 |
| 通知投递 | 进程崩溃留下 `pending` 占位 | 超过 5 分钟租约后由后续重试条件更新回收 | 最坏情况延迟一个租约重投 |
| 租户暂停 | 状态 `suspended` | HTTP 请求在认证前按 1409 拒绝 | 仅管理端；采集与后台处理继续 |
| 密钥加载 | 密码本缺失 / 大小不符 | 启动失败，不回退内置密码本 | 无法启动（fail-closed） |

降级设计的共同取向：**能保住数据主线的都保，保不住的显式标记**（`req_body_skipped`、`degraded`、功能开关的不可用原因），而不是静默返回空结果。

---

## 12. 已知不足与改进建议

| 现象 | 原因 | 影响 | 建议 |
| --- | --- | --- | --- |
| 同主机二进制部署会争抢 19090 | 三个进程共用一份 `[health].port` | 后启动的进程探针绑定失败 | 按进程提供端口覆盖，或在 systemd 单元中显式指定 |
| 配置广播依赖单一 etcd | 总线的传输实现只有 etcd | etcd 长时不可用时配置改动不扩散 | 增加状态面板提示，或提供备用传输 |
| 采集端配置只由 etcd 承载 | Reporter 直接读写 etcd 键 | etcd 抖动会在采集侧表现为重连风暴 | 在 Reporter 侧增加扇出缓冲与退避上限 |
| 告警链路端到端延迟不可观测 | 各阶段各自埋点，无统一链路 id | 难定位「事件晚了 5 分钟」是哪一段 | 以 `dedup_key` 或 trace id 串联阶段耗时 |
| 通知重投上限依赖租约 | 占位租约 5 分钟固定不可配 | 长耗时渠道会产生重复投递 | 把租约做成配置，或按渠道类型区分 |
| 逐包明细只有 24 小时 | TTL 固定 | 需要回放时已过期 | 关键场景另行导出，或按租户延长 TTL |
| 首版无跨租户运维视图 | 租户隔离是硬边界 | 平台运维需切租户排障 | 通过 `platform-ops` 用户组提供只读跨租户能力（部分已具备） |

---

## 13. 首版能力边界

- **ARP 解析未实现**：`internal/models/network/arp.go` 仅有占位，当前不产出 ARP 层字段，规则无法按 ARP 维度匹配。
- **TLS 握手元数据不建模**：后端 `decodeTLS` 跳过 TLS 层，只保留到传输层，不生成 TLS 版本、套件、证书、SNI 或 JA3；应用层规则处理的是 pcap 中的明文报文。采集侧解密只读取采集机本地 NSS keylog，平台不下发密钥或解密配置；仅覆盖 TLS 1.2 / 1.3 的已登记套件，未命中、超时或不支持的流在采集侧丢弃。到达后端的未解密 TLS 流由 `encrypted` 检测器丢弃。
- **应用层模型构建为占位**：`builder.go` 的应用层构建返回 nil，抓包落库不包含通用应用层模型；需要应用层字段时以 HTTP/1.1 与 HTTP/2 传输模型为准。
- **API 树缺少人工纠错**：识别按流量自动归纳 URL 模板与节点，暂不提供「反馈归纳是否正确、强制排除或锁定某个 API」的入口（`internal/domain/apitree/http/tree.go` 已登记该能力缺口）。
- **出网守卫只拦截元数据地址**：LLM 端点与 MCP 服务器允许访问私网 / 环回（常见于 VPC 与集群内部署），但链路本地地址（含云元数据）一律拒绝，且在拨号阶段按校验过的 IP 建连；Webhook 走更严格的「全私网拒绝」策略。
- **访问密钥请求体上限 8 MiB**：签名需覆盖请求体摘要，超限请求被拒；大文件上传应走浏览器登录态通道。
- **限流可降级为单实例计数**：Redis 不可用时改用进程内固定窗口计数，多实例各节点独立计数（仍受同一阈值约束，不会退化为不限流）。
- **文档站 CSP 单独放宽**：VitePress 需要内联脚本完成主题与搜索初始化，`/docs/` 的 `script-src` 保留 `'unsafe-inline'`；控制台页面仍使用严格同源 CSP，高安全部署建议把文档站放到独立域名。
- **无跨租户联邦检索**：知识检索与流量查询都限定在请求租户（加 `system` 只读共享区）。

---

## 14. 代码地图

| 目录 | 职责 |
| --- | --- |
| `cmd/zki` | 二进制入口 |
| `internal/cmd` | Cobra 命令树、装配顺序、hotSync 绑定矩阵 |
| `internal/app/provider` | DI provider、资源生命周期、依赖探测注册表 |
| `internal/adapter/http` | 路由、五条访问控制链、视图层 In/Out、统一响应 |
| `internal/adapter/grpc` | Reporter 的 Watch / Feedback 与资源级授权 |
| `internal/adapter/capture` | 抓包抽象、快照生成、落盘上传、TLS 解密 |
| `internal/adapter/worker` | 队列 handler、分布式流处理器、注册表 |
| `internal/domain` | 业务规则：网络模型、API 树、标签引擎、通知、数据源、RBAC、AI、识别反馈 |
| `internal/models` | 持久化模型与枚举单一注册点 |
| `internal/migrations` | core 与 raw 两套 goose 迁移与 fixture |
| `internal/pkg` | 通用基础设施（database / redis / etcd / s3 / pipeline / hotsync / health / serializer / crypto / docconv） |
| `internal/tooling` | 文档生成、演示数据、基准、lint 与架构门禁 |
| `web` | Vue 3 + Vuetify 3 控制台 |
| `deploys` | binary / compose / helm / containers |
| `scripts` | `check.sh`、`ci.sh`、`web.sh`、`image.sh` 等编排入口 |

---

## 15. 源码索引

| 主题 | 文件 |
| --- | --- |
| CLI 命令树与装配顺序 | `internal/cmd/root.go` |
| 四进程入口 | `internal/cmd/run.go` |
| hotsync 订阅矩阵 | `internal/cmd/hotsync_bindings.go` |
| DI provider 全量清单 | `internal/app/provider` |
| 依赖探测注册表 | `internal/app/provider/status.go` |
| 健康探针端点 | `internal/pkg/health/server.go`、`internal/pkg/health/handlers.go` |
| 路由装配与五条访问控制链 | `internal/adapter/http/router.go` |
| 视图层静态依赖 | `internal/adapter/http/deps.go` |
| 采集客户端主循环 | `internal/adapter/capture/client.go` |
| 采集侧 TLS 解密 | `internal/adapter/capture/decrypt` |
| Reporter gRPC 服务 | `internal/adapter/grpc/service.go` |
| worker 流处理器 | `internal/adapter/worker/processors/flow` |
| 事件检测任务 | `internal/adapter/worker/handlers/tag_event/detect.go` |
| 通知任务 | `internal/adapter/worker/handlers/notify/task.go` |
| 配置变更总线 | `internal/pkg/hotsync/hotsync.go` |
| ClickHouse 表与物化视图 | `internal/migrations/raw/001_init.sql` |
| core 表结构与外键 | `internal/migrations/core/001_init.sql` |
| 内置租户与出厂参数 | `internal/migrations/core/002_fixtures.sql` |
| Compose 拓扑 | `deploys/compose/docker-compose.yml` |
| Helm Chart | `deploys/helm/zhongkui` |
| 二进制与 systemd 单元 | `deploys/binary` |
| AI 运行时装配 | `internal/app/provider/ai.go`、`internal/domain/ai/runtime.go` |
| 多租户常量与 RBAC 模型 | `internal/pkg/base/consts.go` |
| 出网守卫 | `internal/pkg/egress/egress.go` |
| 限流降级实现 | `internal/adapter/http/middlewares/local_ratelimit.go` |

延伸阅读：

- [领域模型：实体、关系与生命周期](domain-model.md)
- [术语表](glossary.md)
- [采集架构](../../generated/explanation/capture-architecture.md)
- [明文 HTTP/2 采集与建模](http2-plaintext-pipeline.md)
- [标签引擎与事件](tag-engine-and-events.md)
- [异步任务与队列](../../generated/explanation/async-worker.md)
- [管理端分层与视图 In/Out 解耦](../../generated/explanation/manager-layering.md)
- [依赖注入与生命周期](../../generated/explanation/dependency-injection.md)
- [AI Agent 功能架构详解](agent-architecture.md)
