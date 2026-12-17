# 异步任务、ETL 与配置热同步

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/pkg/jobs`、`internal/pkg/pipeline`、`internal/pkg/etl`、`internal/adapter/worker`、`internal/pkg/hotsync`、`internal/cmd/hotsync_bindings.go`

面向：需要新增异步任务、排查任务堆积、或改动配置变更广播语义的后端研发与运维。
> 目标：读完能回答五个问题——有哪些任务类型、一次批量任务如何执行与失败、定时触发器如何算触发点、配置变更如何跨进程收敛、出问题先看哪里。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准。

---

## 1. 结论摘要

zhongkui 的异步体系由四层组成，职责互不重叠：**任务类型清单**（`internal/pkg/jobs`）、**队列与调度**（`internal/pkg/pipeline`，asynq + etcd）、**流水线内核**（`internal/pkg/etl`，channel + errgroup）、**消费侧装配**（`internal/adapter/worker`）。配置热同步则是与队列无关的另一条路径：`internal/pkg/hotsync` 用「事件只带变更信号、权威数据在 DB」的语义，把配置域变更广播到各进程并各自读库收敛。

关键判断：

1. **任务类型只在一处声明**。`internal/pkg/jobs` 的 15 个常量是投递侧与消费侧共享的唯一字面量，同时喂给 `taskType` 枚举类；`internal/adapter/worker/collect.go` 的 `taskHandlerSpecs` 是该清单在消费侧的唯一登记点，两处不一致会立刻暴露。
2. **重试语义由投递侧决定，消费侧不改变它**。`ai:doc:parse` 与 `network:pcapimport` 以 `asynq.MaxRetry(0)` 投递，失败不自动重试；通知与邮件投递用 `MaxRetry(3)`；定时任务的 `maxRetry` 来自 etcd 配置（默认 3）。
3. **定时任务不是 asynq 原生 cron**。`UnifiedScheduler` 自建「触发点游标」：每个触发点投递一条独立任务，载荷 `CursorTaskPayload{TriggerAt, Payload}` 固定该点，积压与重试都不改变业务语义。
4. **游标推进用 CAS**，先全部入队成功再推进；多实例下由 etcd 选举保证只有领导者跑调度循环。
5. **ETL 的错误语义是「已提取不丢」**：任一阶段返回错误会取消整条流水线，但缓冲区已冲刷的半批与已派发的批量仍会被加载完成。
6. **批量任务的最后一道防线是中间件**：`RecoverWithStack` 常挂在 asynq ServeMux 最外层，捕获 panic 并把带堆栈的错误回写任务详情。
7. **配置变更成功的前提是本地收敛成功**：`Bus.Publish` 先同步收敛再广播，本地收敛失败直接返回错误；广播失败只告警，依赖周期兜底。
8. **作用域订阅按进程静态声明**：web 订阅 rbac / ai / tagrule / datasource，worker 订阅 tagrule / datasource / apitree / ai；未登记的 scope 在该进程退化为「只广播、不收敛」。
9. **收敛失败有三级兜底**：指数退避重试（200ms 起、上限 5s、最多 5 次）→ 降级为一次全量收敛 → 周期兜底（常规 5 分钟、AI 域 2 分钟）。
10. **变更审计只记信号不记内容**：广播成功后写一行 `config_change_events`（保留 30 天），字段是 scope / key / revision / source / role / reason，不含配置正文。

---

## 2. 职责边界

| 层 | 负责 | 明确不负责 | 关键文件 |
| --- | --- | --- | --- |
| `internal/pkg/jobs` | 任务类型字面量与 `taskType` 枚举 | 载荷结构、投递选项、处理逻辑 | `jobs.go` |
| `internal/pkg/pipeline` | 投递（Client）、消费（Server）、定时触发（UnifiedScheduler）、只读监控（Inspector） | 数据处理语义、业务逻辑 | `client.go`、`server.go`、`scheduler.go` |
| `internal/pkg/etl` | 泛型流水线、批量 Chain、Handler/Processor 注册表、载荷解码 | 队列实现、业务规则 | `etl.go`、`chain.go`、`handler.go` |
| `internal/adapter/worker` | 把业务处理器登记进 `etl` 注册表、装配依赖 | 队列与调度、业务实现 | `collect.go`、`handlers/base/batch.go` |
| `internal/pkg/hotsync` | 变更信号编解码、通道运行时、状态心跳、审计接口 | 数据库、业务收敛逻辑 | `bus.go`、`channel.go` |
| `internal/domain/configsync` | 审计落库（`config_change_events`） | 广播与收敛 | `sink.go` |

两条设计取舍值得记住：

- **队列与流水线解耦**。`etl.Task`（`Type()` / `Payload()`）是二者的桥；`asynq.Task` 天然满足该契约，所以队列任务可以直接投给 Handler，而 `etl` 包不需要 import asynq。
- **配置总线不依赖数据库**。总线只认 `Reconciler` 接口；把「变更写进 `config_change_events`」做成可选注入的 `AuditSink`，使既能单进程运行（`client == nil` 时退化为仅本地收敛），也能在没有 core 库的场景下测试。

---

## 3. 总体架构

```mermaid
flowchart LR
  subgraph Producers["投递侧"]
    GRPC["Reporter gRPC<br/>network:pcapimport"]
    VIEW["管理端视图层<br/>ai:doc:parse / mail:send / notify:*"]
    SCHED["UnifiedScheduler<br/>游标与 cron 触发点"]
    DISP["报告计划分发<br/>periodic-report:plan:run"]
  end

  REDIS[("Redis / asynq")]
  ETCD[("etcd<br/>scheduler/cfg<br/>scheduler/cursor")]

  subgraph WorkerProc["worker 进程"]
    SRV["pipeline.Server<br/>ServeMux"]
    MW["RecoverWithStack<br/>+ OTEL 中间件"]
    H["etl.HandlerFuncs<br/>15 类任务处理器"]
    PROC["etl.Processor<br/>ipv4-tcp / ipv6-tcp"]
  end

  SCHED -->|"读写配置与游标"| ETCD
  SCHED -->|"触发任务"| REDIS
  GRPC --> REDIS
  VIEW --> REDIS
  DISP --> REDIS
  REDIS --> SRV
  SRV --> MW
  MW --> H
  PROC -.->|"不经队列，由 runtime.Group 编排"| WorkerProc
```

图中的分工是：投递侧只关心「投什么、什么选项」；Redis 与 etcd 分别承载任务本体与调度元数据；worker 进程用 `pipeline.Server` 消费事件驱动任务，同时以 `etl.Processor` 形式运行长期驻留的流处理协程（TCP 重组），后者不经过队列，由 `runtime.Group` 统一编排生命周期。

`worker` 命令的启动顺序是固定的（`internal/cmd/run.go`）：

1. 解析 AI 运行时并注入能力目录（离线装配同一份能力表，否则周期报告的接口调用会被白名单拒绝）。
2. `worker.Registry(ctx, deps)` 登记全部处理器与两个 Processor 工厂。
3. 依次解析 `pipeline.Server`、调度选举器、Processor 工厂表、标签引擎、数据源收敛器、API 快照刷新器。
4. `hotSync.Bind(workerHotSyncBindings(...))` 绑定 worker 的四个配置域。
5. 组装 `runtime.Group`：健康探针、配置总线、API 快照刷新器、`PipelineService`（队列 Server）、`ElectionService`（调度器）以及每个 Processor 一项；单个 Processor 创建失败只记录并跳过。

---

## 4. 任务注册表

### 4.1 任务类型清单

`internal/pkg/jobs` 声明 15 个任务类型常量；`TaskTypes()` 按类型名升序导出，`TaskTypeValues()` 同时供 `taskType` 枚举类使用。

| 任务类型 | 生产者 | 载荷 | 重试与保留 | 默认触发 |
| --- | --- | --- | --- | --- |
| `network:pcapimport` | Reporter gRPC（`internal/adapter/grpc/service.go`） | `pcap.PcapS3Object` | `MaxRetry(0)` | 事件驱动 |
| `tag:event:detect` | 游标调度器 | `CursorTaskPayload` | maxRetry 3 | interval 1m |
| `tag:event:suppress` | 游标调度器 | `CursorTaskPayload` | maxRetry 3 | interval 1m |
| `tag:event:cleanup` | cron 调度器 | `CursorTaskPayload{payload:{retention}}` | maxRetry 3 | cron `0 * * * *` |
| `apitree:http:learn` | cron 调度器 | `CursorTaskPayload` | maxRetry 3 | cron `10 * * * *` |
| `mail:send` | 密码重置与系统邮件 | `mail.MailSendInput` | `MaxRetry(3)` | 事件驱动 |
| `notify:send:group` | 标签事件抑制、通知视图层 | `notify.SendGroupInput` | `MaxRetry(3)` | 事件驱动 |
| `notify:send:target` | 同上（直绑目标场景） | `notify.SendTargetInput` | `MaxRetry(3)` | 事件驱动 |
| `ai:doc:parse` | 知识库上传 / 重新解析 | `knowledge.ParsePayload` | `MaxRetry(0)` | 事件驱动 |
| `periodic-report:plan:dispatch` | 游标调度器 | `CursorTaskPayload` | maxRetry 1 | interval 1m |
| `periodic-report:plan:run` | 报告计划分发 | `CursorTaskPayload{payload:{planID}}` | `RunMaxRetry=0`、`Timeout 30m`、`Retention 168h` | 事件驱动 |
| `periodic-report:run:cleanup` | cron 调度器 | `CursorTaskPayload` | maxRetry 1 | cron `0 3 * * *` |
| `feedbackloop:evaluate` | cron 调度器 | `CursorTaskPayload{payload:{window,lookback,...}}` | maxRetry 1 | cron `*/5 * * * *` |
| `identification:trend` | cron 调度器 | `CursorTaskPayload{payload:{window,baselineDays}}` | maxRetry 1 | cron `30 * * * *` |
| `identification:judge` | cron 调度器 | `CursorTaskPayload{payload:{sampleSize,...}}` | maxRetry 1 | cron `10 4 * * *` |

另外登记两个**不经过队列**的分布式处理器工厂：`ipv4-tcp`（`flow.ProcIpv4Tcp`）与 `ipv6-tcp`（`flow.ProcIpv6Tcp`）。

新增任务的完整改动面：在 `internal/pkg/jobs` 加常量并加入 `taskTypes` → 在 `internal/adapter/worker/collect.go` 的 `taskHandlerSpecs` 加一项 → 在领域包实现 `etl.Handler` 与载荷构造器 →（若需周期触发）在 `internal/cmd/default_config.go` 的 `defaultSchedulerTasks` 加默认配置。

### 4.2 三类执行模型

| 模型 | 契约 | 生命周期 | 典型用途 |
| --- | --- | --- | --- |
| Handler | `etl.Handler.Do(ctx, task) error` | 单任务、执行完返回 | 解析文档、发邮件、发通知 |
| BatchHandler | 内嵌 `etl.Chain`，额外 pre/post 钩子与指标 | 单任务、批量流水线 | PCAP 导入 |
| Processor | `Start(ctx, name)` / `Shutdown()` | 常驻、随进程生命周期 | TCP 流重组与打标 |

`Processor` 由 `runtime.NewProcessorService` 包装；`Handler` 由队列按任务类型路由。两者共用的抽象只有 `etl.Task` 与「配置参数经 ctx 注入」这两点。

### 4.3 配置驱动的处理器参数

`pipeline.Custom.Tasks`（`map[任务类型]map[string]any`）在注册期被注入处理器：

- `etl.HandlerRegistry(params)` 对全局注册表做快照，对 `params` 命中的类型包一层「调用前把参数塞进 ctx」；
- 处理器内部用 `etl.GetHandlerParam[T](ctx)` 取回强类型配置；
- 处理器工厂同理走 `etl.ProcessorFactoryRegistry(params)` 与 `etl.GetProcParam[T](ctx)`。

好处是同一份代码可为不同任务注入不同参数，配置不必烘进构造函数；代价是「注册期参数」与「任务载荷」两个来源并存，排障时要明确参数来自哪一层（注册期参数在 etcd 之外的 `config.toml` 里）。

---

## 5. 一次批量任务的阶段图

以 `network:pcapimport` 为例（`internal/adapter/worker/handlers/pcap/handler.go`：`bufferCount=100000`、`bufferTimeout=1s`）：

```mermaid
flowchart TD
  T["etl.Task<br/>PcapS3Object"] --> PRE["preE 前置钩子"]
  PRE --> EX["extract<br/>S3 下载 + 逐包解码 → chan any"]
  EX --> TR["transform<br/>TransFromPacketToModel"]
  TR --> BUF["buffer<br/>满 100000 或 1s 冲刷"]
  BUF --> L1["load：写入模型"]
  BUF --> L2["load：附属写入（并行）"]
  L1 --> POST["postE 后置钩子（延迟执行）"]
  L2 --> POST
  EX -.->|"任一步报错"| CANCEL["errgroup 取消 ctx"]
  CANCEL -.-> BUF
  BUF -.->|"冲刷半批后仍加载"| L1
```

每个阶段跑在独立 goroutine，由 `errgroupx` 统一管理（`Pipeline.Run`）。三个语义点必须记住：

1. **错误会取消 ctx，但不清空已完成的工作**。`bufferStage` 在 `ctx.Done()` 分支里先排空上游通道再 `flush`，因此「已提取的数据在冲刷后仍会被加载」。
2. **batch 通道的消费用 `for range` 而非 `select`**。这样既保证批次顺序，也能在 ctx 取消后仍然排空 buffer 冲刷出的最后一批。
3. **同批次的多个 `load` 函数并发执行**。它们共享同一个 `innerCtx`，任一出错会让整批返回错误，但不会打断其他批次。

`BatchHandler.Do` 的编排还包含三个隐含约定：

| 约定 | 实现 | 影响 |
| --- | --- | --- |
| 任务级 trace 与指标 | `totel.StartBatchTaskSpan`、`RecordTask/RecordTaskError/RecordItemsLoaded` | 可在 OTEL 侧按 `task.type` 拆分成功率与吞吐 |
| 前置钩子失败不执行流水线 | `preE` 返回错误直接返回 | 校验型前置（如载荷非法）不会浪费时间拉数据 |
| 后置钩子失败会 panic | `postE` 错误被 `defer` 里 `panic(pe)` | 交由 `RecoverWithStack` 兜底，任务记为失败而不是静默成功 |

`postE` 用 panic 传递错误是有意的：`defer` 中无法改变返回错误，而「后置钩子失败」必须让任务状态可见。

---

## 6. 投递与消费

### 6.1 消费侧装配

`pipeline.NewServer` 的装配顺序：

1. `asynq.NewServeMux()`；
2. 无条件 `mux.Use(RecoverWithStack(logger))`；
3. 叠加外部中间件（`provider` 传入 `otel.AsynqServerMiddleware()`）；
4. 把 `etl.HandlerFuncs` 逐项 `HandleFunc`（其中把 `*asynq.Task` 适配为 `etl.Task`），并逐个打印 `load pipeline task handle func`；
5. `asynq.NewServerFromRedisClient(cli.Client, cfg)`。

`RecoverWithStack` 做三件事：捕获 panic 并打印完整堆栈；任务返回错误时用 `DedupErrorMsg` 聚合重复文案后记录；把 `errors.WithStack(err)` 的错误串行化回 asynq，使 Inspector 的 `LastErr` 直接带堆栈。

`DedupErrorMsg` 针对 GORM ClickHouse 驱动把同类错误用 `"; "` 拼接的行为，把 `err_a; err_a; err_b` 折叠为 `err_a (x2); err_b (x1)`。

### 6.2 队列配置

配置前缀 `pipeline`，`ToAsynqConfig` 的映射如下（未列出的 asynq 字段使用库默认值，`DelayedTaskCheckInterval` 因 asynq 已弃用而不设置）：

| 配置项 | 默认值 | 映射到 asynq |
| --- | --- | --- |
| `concurrency` | `-1`（无限制） | `Concurrency` |
| `taskCheckInterval` | `1s` | `TaskCheckInterval` |
| `healthCheckInterval` | `15s` | `HealthCheckInterval` |
| `shutdownTimeout` | `10s` | `ShutdownTimeout` |
| `queues` | `{critical:6, default:3, low:1}` | `Queues` |
| `strictPriority` | `false` | `StrictPriority` |

此外 `BaseContext` 由 `TaskContext` 提供：为每条任务创建一个独立的 `do.Scope`（名字形如 `task:<随机后缀>`，后缀来自 `crypto.GenerateRandomString(16)`）放进 ctx，使任务处理期间解析到的依赖自成一个作用域，便于隔离与回收。

### 6.3 投递

`pipeline.NewClient` 用 `otel.WrapAsynqClient` 包装原生客户端，`EnqueueContext` 因而自带 trace 传播。投递侧的选项决定重试与保留：

| 投递点 | 选项 | 后果 |
| --- | --- | --- |
| `ai:doc:parse`（上传 / 重新解析） | `MaxRetry(0)` | 失败不重试，必须由用户点「重新解析」 |
| `network:pcapimport` | `MaxRetry(0)` | 导入失败即终态 |
| `mail:send`、`notify:send:*` | `MaxRetry(3)` | 渠道抖动可能自愈 |
| `periodic-report:plan:run` | `Queue default`、`Timeout 30m`、`MaxRetry 0`、`Retention 168h` | 失败保留 7 天可查 |
| 定时任务 | `Queue` / `Timeout` / `MaxRetry` / 可选 `Retention` 来自 etcd 配置 | 由管理员在「定时任务」页调整 |

---

## 7. 调度器

### 7.1 单一循环、两种触发模式

`UnifiedScheduler` 同时支持 `interval > 0` 的游标模式与 `cronSpec != ""` 的 cron 模式，二者互斥（`ValidateSchedule` 在配置写入与读取两侧都会拒绝同时设置或同时为空）。差异被压缩到「如何计算触发点」这一步，其余语义共享：

```mermaid
sequenceDiagram
  participant E as etcd 选举
  participant S as UnifiedScheduler
  participant C as etcd scheduler/cursor
  participant Q as asynq
  S->>E: CandidateID（host-pid）参与选举
  E-->>S: 胜出则 Start，失败则 Shutdown
  S->>C: getCursor(taskType)
  S->>S: 计算 (last, now] 内触发点
  loop 每个触发点
    S->>Q: Enqueue(CursorTaskPayload{TriggerAt})
  end
  S->>C: CAS 写回 next（仅当值仍为 last）
  S->>S: 等待 checkInterval（默认 1m）后重复
```

图解：游标是唯一跨实例共享的状态；触发点逐个投递，任一条入队失败都会让 `setCursor` 不被执行，下一轮重新计算补投，因此不会丢触发点。CAS 的作用是防止 A 实例把游标写回 B 实例已经推进过的更早时间点。

触发点计算规则（`ComputeCursorTriggers`）：

- 游标取「以 interval 为步长、以 Unix 纪元为基准」的全局网格点；
- 首次运行（`last` 为零值）视为上一格为 `gridNow - interval`，因此会立即产出当前网格点；
- `BacklogEnabled=false` 时跳过全部历史，只投递「不晚于当前时刻的最近网格点」，且若该点已被覆盖则既不投递也不回退游标；
- `BacklogWindow > 0` 时只补投窗口内的点；`BacklogLimit` 限制单轮生成数量（0 表示不限）。

### 7.2 回看偏移

游标模式额外支持 `lookback`（默认 `5m`）：目标时刻取 `now - lookback`，确保统计的是「已结束且聚合完整的分钟」，而不是仍在写入的当前分钟。`tag:event:detect` 显式配置了 `lookback=5m`；报告计划分发显式配置 `lookback=0`。

### 7.3 默认调度任务

`internal/cmd/default_config.go` 的 `defaultSchedulerTasks` 在启动时经 `importTaskConfigs` 写入 etcd（**存在即不覆盖**，除非 `pipeline.scheduler.forceFlush = true`）：

| 任务 | 模式 | 超时 | 特殊参数 |
| --- | --- | --- | --- |
| `tag:event:detect` | interval 1m | 5m | `lookback 5m`、`backlogEnabled true`、`backlogWindow 1h`、`backlogLimit 60` |
| `tag:event:suppress` | interval 1m | 5m | `backlogEnabled true`、`backlogWindow 1h`、`backlogLimit 60` |
| `tag:event:cleanup` | cron `0 * * * *` | 5m | `payload.retention = 168h` |
| `periodic-report:plan:dispatch` | interval 1m | 1m | `maxRetry 1`、`lookback 0` |
| `periodic-report:run:cleanup` | cron `0 3 * * *` | 30m | `retention 168h` |
| `feedbackloop:evaluate` | cron `*/5 * * * *` | 5m | `window 15m`、`lookback 5m`、分位/比率样本门槛 20/30、`baselineDays 28` |
| `identification:trend` | cron `30 * * * *` | 10m | `window 24h`、`baselineDays 28` |
| `identification:judge` | cron `10 4 * * *` | 30m | `sampleSize 30`、`batchSize 20`、`minSamples 30`、`maxTenants 5` 等 |
| `apitree:http:learn` | cron `10 * * * *` | 10m | `maxRetry 3`、`backlogEnabled true`、`backlogWindow 6h`、`backlogLimit 6` |

配置的唯一事实来源是 etcd（`scheduler/cfg/<taskType>`）：`config.toml` 只是「首次写入的种子」，运行时以 etcd 为准；管理端「定时任务」页与调度循环读写同一份数据，不存在「文件与运行时两份状态」。

### 7.4 手动执行

`EnqueueSchedulerTaskNow` 以「当前时刻」作为 `TriggerAt` 立即投递一条任务并返回。由于载荷仍然携带 `TriggerAt`，处理器不需要区分「调度触发」与「人工触发」，幂等语义一致。

---

## 8. 失败、重试与补偿矩阵

| 失败点 | 行为 | 是否重试 | 补偿手段 |
| --- | --- | --- | --- |
| 处理器返回错误（`MaxRetry>0`） | asynq 按退避重试，`LastErr` 带堆栈 | 是 | 自然重试；超过次数进 archived |
| 处理器返回错误（`MaxRetry=0`） | 任务终态失败 | 否 | 领域状态需自行收敛为终态（如文档 `failed`） |
| 处理器 panic | `RecoverWithStack` 捕获并记录堆栈，任务正常返回 | 否 | 同 `MaxRetry=0` |
| `postE` 后置钩子失败 | 主动 panic → 被中间件捕获 → 任务失败 | 否 | 与上一条同 |
| 流水线某阶段（extract/transform）失败 | errgroup 取消 ctx，buffer 冲刷后加载残留批次 | 依投递选项 | 已提取数据不丢，但整批语义并不完整 |
| load 失败 | 整批返回错误，同批其他 load 的结果取决于是否已提交 | 依投递选项 | 依赖 load 自身事务边界 |
| 触发点入队失败 | 游标不推进，本轮中止 | 下一轮自动重算 | 游标机制天然补偿 |
| etcd 不可读配置 | `runAll` 返回错误并记日志，循环继续 | 下一轮 | 无本地缓存，无法降级 |
| 选举失败 | 调度器 `Shutdown`，该实例不跑调度循环 | — | 由其余实例接替 |
| 调度任务积压 | 按 `BacklogPolicy` 补投或丢弃并推进游标 | — | 管理员可调 `backlogLimit` / `backlogWindow` |

两条必须写进评审的约束：

- **`MaxRetry=0` 的任务必须自带状态收敛**。否则任务既不重试、领域状态又停在中间态（如文档永远 `parsing`），用户无法自助恢复。
- **`backlogEnabled=false` 会丢弃积压**，但不等于「永不触发」：`ComputeCursorTriggers` 专门保留「最近一次网格点」的投递，避免服务重启后任务再也不执行。cron 模式同理，用循环回溯找到「不晚于 now 的最近触发点」。

---

## 9. HotSync 配置变更总线

### 9.1 事件模型

`Envelope` 只承载信号，不含任何配置内容：

```go
type Envelope struct {
    Scope  Scope     // 配置域
    Tenant string    // 受影响租户，空串表示平台级
    Key    string    // 精准收敛键，空串表示全量
    Rev    int64     // 写入时未定，订阅端以 ModRevision 为准
    At     time.Time
    Source string    // 实例标识 host-pid
    Reason string    // 变更原因
}
```

这一设计的直接收益：**事件丢失不会造成数据不一致**。因为订阅端收到信号后是「读库收敛」，落库的权威数据永远是最新提交的那份；事件只是「该去读一下」的提示，丢掉一条由周期兜底补上即可。

### 9.2 配置域与作用域

| Scope | 收敛语义 | web 订阅 | worker 订阅 | 兜底周期 |
| --- | --- | --- | --- | --- |
| `rbac` | 全量重载策略并刷新租户缓存 | 是 | 否 | 5m |
| `ai` | 重读数据库整体重建运行时快照 | 是 | 是 | 2m |
| `tagrule` | 失效 tenant/model 分组的编译缓存 | 是 | 是 | 5m |
| `datasource` | 按 tenant/name 精准同步本地 vtable 池 | 是 | 是 | 5m |
| `apitree` | 按 batch 刷新 API 树快照 | 否 | 是 | 由 `apiSnapshotRefresher.ResyncInterval()` 决定 |

订阅矩阵在 `internal/cmd/hotsync_bindings.go` 集中声明。web 不订阅 `apitree`（管理端不跑识别），worker 不订阅 `rbac`（worker 不做鉴权），这是刻意的按需订阅：未绑定的 scope 在该进程内 `Publish` 时退化为「仅广播」，也不会启动周期兜底。

### 9.3 广播时序

```mermaid
sequenceDiagram
  participant API as 管理端写路径
  participant Bus as hotsync.Bus（web）
  participant DB as core 库
  participant E as etcd 事件键
  participant W as 其他进程通道
  participant Sink as configsync.AuditSink

  API->>DB: 提交业务变更（先落库）
  API->>Bus: Publish(scope, tenant, key, reason)
  Bus->>Bus: 本地渠道 apply(key) 同步收敛
  alt 本地收敛失败
    Bus-->>API: 返回错误（本次变更未生效）
  else 本地收敛成功
    Bus->>E: Put hotsync/<scope>/change（超时 3s）
    Bus->>Sink: Record(envelope, role)（best-effort）
    Bus-->>API: nil
  end
  W->>E: watch 收到新 revision
  W->>W: 解包 Envelope → 队列 enqueue(key)
  W->>W: 合并窗口（100ms）内去重 → Reconcile(key)
```

图解：写路径的顺序被固定为「DB 提交 → 本地收敛 → 广播」。本地收敛失败会阻断响应，因为「返回成功但本进程仍读旧配置」比直接报错更危险；广播失败只累计 `Failures` 并打 warn，因为其余副本还可以靠周期兜底追上。

`Broadcast` 是给无本地状态的场景（CLI、演示数据）用的：它不做本地收敛、不要求总线已启动、也不要求绑定该 scope，但**广播失败会直接返回错误**。

### 9.4 通道运行时

每个 scope 一条通道，内部是「串行队列 + 合并窗口 + 重试 + watch 续传 + 周期兜底」：

| 环节 | 行为 | 参数 |
| --- | --- | --- |
| 入队 | 队列满（1024）后折叠为一次全量信号 | `signalBuffer = 1024` |
| 合并 | 窗口内按 key 去重；含全量信号时只保留全量 | `coalesce` 默认 100ms |
| 收敛 | 调 `Reconciler.Reconcile(ctx, key)`，成功清零连续失败并解除降级 | — |
| 重试 | 指数退避，耗尽后降级为一次全量收敛 | 200ms 起、上限 5s、最多 5 次 |
| watch 续传 | 从 `AppliedRev + 1` 继续；遇 `ErrCompacted` 先全量收敛再重置续传点 | 重连间隔 3s |
| 周期兜底 | 按 binding 声明的间隔投递全量信号 | 常规 5m、AI 域 2m |
| 状态心跳 | 每 15s 向带租约（TTL 45s）的状态键写一次快照 | `hotsync/status/<instance>/<scope>` |

合并窗口的去重口径**只有 key**：同一 key 上不同租户的事件合并为一次收敛。这是安全的，因为键本身已含租户（`datasource` 的 `tenant/name`、`tagrule` 的 `tenant/model`），而 `rbac` / `ai` / `apitree` 本来就是全量收敛。

失败降级的路径值得单独说明：

```mermaid
stateDiagram-v2
  [*] --> Healthy: 首轮全量收敛成功
  [*] --> Degraded: 首轮全量收敛失败（仅告警，继续运行）
  Healthy --> Healthy: 精准键收敛成功
  Healthy --> Degraded: 收敛失败（Failures++、ConsecutiveErr++）
  Degraded --> Degraded: 重试仍失败
  Degraded --> Healthy: 任一收敛成功（ConsecutiveErr 清零）
  Degraded --> Degraded: 精准键重试耗尽 → 降级全量
```

降级状态不是终态：只要任意一次收敛成功就会解除，且状态翻转会记录 `zk.hotsync.degraded` 的 0/1 变化。精准键重试耗尽的降级动作是「做一次全量收敛」，因为全量一定覆盖那个精准键，代价是高成本但语义正确；全量收敛本身失败时不再有更高层兜底，只能等周期兜底。

### 9.5 租户过滤

`Tenant` 字段只是「审计与面板过滤的元数据」：它不参与事件键布局，也不改变按 key 合并与收敛的语义。规范要求租户级写路径传受影响租户，平台级变更（AI 运行时、全局快照、CLI 全量重建、面板手动重同步）传空串。落地到 `config_change_events.tenant_name`，空串即平台级。

### 9.6 总线自身的可观测性

| 指标 | 类型 | 维度 | 语义 |
| --- | --- | --- | --- |
| `zk.hotsync.events` | Counter | `scope`、`event` | `broadcast` 为事件键写入成功次数，`reconcile` 为本地收敛次数（广播失败不计入） |
| `zk.hotsync.reconcile.duration` | Histogram | `scope` | 单次收敛耗时，成功与失败都记录 |
| `zk.hotsync.lag` | Gauge | `scope` | 收敛完成时相对最近 watch revision 的落后量，恒非负 |
| `zk.hotsync.degraded` | Gauge | `scope` | 降级 0/1，仅在状态变化时记录 |

`ChannelStatus` 快照（`PendingKeys`、`Failures`、`ConsecutiveErr`、`LastError`、`LastResyncAt` 等）经状态键上报，被管理端「配置同步」面板聚合成「通道是否健康、实例落后多少」。

---

## 10. 幂等与收敛

异步体系里所有「可能被执行两次」的地方都必须幂等，实现方式各不相同：

| 场景 | 幂等手段 | 依据 |
| --- | --- | --- |
| 定时任务重复投递 | 载荷携带 `TriggerAt`，处理器按该时间点划定数据范围 | `CursorTaskPayload` |
| 报告生成 | `(plan_id, trigger_at)` 唯一约束 | `internal/domain/ai/reports/periodic` |
| 指标窗口快照 | 按 `(tenant, domain, layer, metric_key, window_start, window_end)` upsert 覆盖 | `feedbackloop.upsertRollups` |
| 识别反馈 | 按 `(tenant_name, domain, related_id, target_id, operator_union_id)` 唯一索引 upsert | `feedbackloop.FeedbackService.Create` |
| 知识文档同步 | 标题为稳定键，正文摘要未变则零写入 | `internal/domain/ai/knowledge/generated_docs.go` |
| 配置收敛 | `Reconciler.Reconcile` 必须幂等，全量信号等价于「重读一遍」 | `hotsync.Reconciler` |
| 游标推进 | CAS：仅当值仍为读取时的 `last` 才写入 | `UnifiedScheduler.setCursor` |

---

## 11. 关键不变量

1. **任务类型单一声明**：新增任务必须先落 `internal/pkg/jobs`，禁止在投递侧或消费侧复制字面量。
2. **重试由投递侧决定**：消费侧不得「为了自愈」而改变重试语义；`MaxRetry=0` 的任务必须自行收敛领域状态。
3. **触发点载荷不可变**：同一触发点的重复投递载荷完全一致，处理器只按载荷内的 `TriggerAt` 定范围。
4. **游标先入队后推进**：任一条触发点入队失败即不推进游标。
5. **游标推进必须 CAS**：禁止无条件写回，否则多实例下会倒退。
6. **流水线错误不清空已提取数据**：buffer 在取消时排空并冲刷，load 用 `for range` 排空 batch 通道。
7. **中间件常挂**：`RecoverWithStack` 必须在 ServeMux 最外层，且不可按环境关闭。
8. **事件只带信号**：`Envelope` 不得承载配置内容，否则「事件即数据」会引入一致性隐患。
9. **本地收敛先于广播**：`Publish` 的收敛失败必须返回错误，不能以「广播成功」代表变更生效。
10. **绑定必须在 Start 前**：启动后 `Bind` 返回错误；同一 scope 不可重复绑定。
11. **兜底周期显式声明**：绑定必须给 `WithResyncEvery` 或 `WithoutResync`，不得依赖零值。
12. **收敛器必须幂等**：`Reconcile(ctx, "")` 等价于全量重建，且可重复执行。

---

## 12. 失败模式与降级

| 失败模式 | 现象 | 原因 | 影响 | 建议处置 |
| --- | --- | --- | --- | --- |
| 任务长期 `pending` | 队列积压、指标 `tasks.processed` 停滞 | worker 未启动 / Redis 不可用 / 并发被压低 | 业务功能延迟（如文档不解析） | 看 `etl/inspector/queue/list` 与 worker 日志 |
| 任务全部 `archived` | 大量失败记录 | 处理器系统性失败（如迁移缺失、S3 不可达） | 该类型任务不可用 | 查 `LastErr`（含堆栈），修复后 `task/state/run` 重跑 |
| 同一触发点重复执行 | 数据未重复但日志重复 | 游标 CAS 未推进（入队成功但写游标失败） | 靠处理器幂等吸收 | 检查 etcd 游标键与 `setCursor` 警告日志 |
| 定时任务永不执行 | 任务列表无新任务 | `cronSpec` 与 `interval` 同时为空或同时设置；etcd 配置被手工写坏 | 该周期能力失效 | 用 `zki describe scheduler` 查配置，修正后用 `task/update` |
| 配置改了但某进程仍旧 | 本实例读到旧规则 | 该进程未绑定对应 scope；watch 断流；收敛失败降级 | 行为不一致 | 查面板实例落后量、`degraded`、`LastError` |
| 配置改了且全部进程仍旧 | 全集群旧值 | 广播键写入失败且周期兜底尚未到点 | 最长 5 分钟（AI 域 2 分钟）不一致 | 面板「全量重同步」（`POST /api/v1/admin/configsync/resync`）触发一次全量信号 |
| 收敛持续失败 | `degraded=1`、`Failures` 增长 | 库不可达、收敛器实现非幂等、脏数据 | 该域配置停留在旧值 | 修数据后手动重同步；看 `zk.hotsync.reconcile.duration` |
| watch 报压缩 | 日志出现 `revision compacted` | etcd 已压实历史 revision | 短暂全量重读 | 无需人工干预，观察是否反复出现 |
| 状态键残留 | 面板显示已退出实例 | 进程被 kill -9，租约未撤销 | 面板脏数据 | 等 TTL 45s 过期 |

---

## 13. 常见运维排查表

| 想看什么 | 去哪里看 |
| --- | --- |
| 有哪些任务类型可被消费 | `internal/adapter/worker/collect.go` 的 `taskHandlerSpecs`；管理端任务列表的类型筛选项来自 `taskType` 枚举 |
| 队列/服务器/调度器运行态 | `POST /api/v1/etl/inspector/{server,scheduler,queue}/list` |
| 任务执行记录与失败原因 | `POST /api/v1/etl/inspector/task/list`（按状态过滤，`LastErr` 带堆栈） |
| 某个定时任务的配置 | `zki describe scheduler -n <taskType>`，或「定时任务」页 |
| 触发点是否推进 | etcd `scheduler/cursor/<taskType>` 的值（RFC3339Nano） |
| 配置同步各实例状态 | `POST /api/v1/admin/configsync/channel/list`（落后量、降级、`LastError`） |
| 配置变更时间线 | `POST /api/v1/admin/configsync/event/list` |
| 总线自身指标 | `zk.hotsync.*`（`scope` 维度拆分） |
| 批量任务吞吐 | `tasks.items.loaded`、`tasks.packets.extracted`（`task.type` 维度） |

---

## 14. 已知不足与改进建议

1. **调度器没有「跳过并发实例」的额外保护**。安全性完全依赖 etcd 选举 + 游标 CAS。若选举租约配置过短导致脑裂窗口，两个实例可能同时读到同一 `last`：先写者成功、后写者 CAS 失败，不会重复推进游标，但**同一轮可能重复投递相同触发点**，只能靠处理器幂等吸收。建议为「同触发点重复投递率」增加计数指标，便于发现选举抖动。
2. **`scheduler/cfg` 与 `config.toml` 的漂移不可见**。`importTaskConfigs` 默认「存在即不覆盖」，因此改 `config.toml` 的默认值对已部署环境无效，且没有任何提示。建议在状态页展示「etcd 配置 vs 代码默认值」的差异项。
3. **积压丢弃是静默的**。`backlogEnabled=false`（默认）时超窗触发点被直接跳过，只在日志里留下入队条数。建议对「被丢弃的触发点数」单独计数，避免「数据少了但没人知道」。
4. **`MaxRetry=0` 任务缺少统一的重跑入口**。知识库有「重新解析」，PCAP 导入没有等价入口，失败后只能重新上报。建议在 ETL 任务详情页为可安全重跑的任务类型提供「重新投递」按钮（复用 `task/:id/run`）。
5. **`postE` 用 panic 传递错误**。这让「后置钩子失败」与「真正的 panic」在日志上难以区分，也让 handler 无法优雅处理。建议在 `BatchHandler` 内改为命名返回值 + `defer` 覆写 `err`。
6. **HotSync 的 `Rev` 字段在负载中恒为 0**。写入时 revision 尚未确定，订阅端一律用 `ModRevision`，这本身正确，但会误导按负载字段做幂等的实现者。建议在字段注释外，考虑直接移除该字段或注明「保留字段，恒 0」。
7. **收敛耗时没有分位数视图**。`zk.hotsync.reconcile.duration` 是直方图，但面板只展示最新值与落后量。建议在「配置同步」页补 P50/P90，用于判断某域收敛是否在劣化。
8. **单个 scope 的通道数量上限被 1024 硬编码**。极端高频写入（如批量导入大量数据源）会折叠为全量信号，代价是该轮收敛成本升高。建议将缓冲上限纳入绑定参数，按域调整。

---

## 15. 源码索引

| 主题 | 文件 |
| --- | --- |
| 任务类型注册表 | `internal/pkg/jobs/jobs.go` |
| 消费侧装配清单 | `internal/adapter/worker/collect.go` |
| 处理器显式依赖 | `internal/adapter/worker/handlerdeps/deps.go` |
| 批量处理器 | `internal/adapter/worker/handlers/base/batch.go` |
| PCAP 批量任务 | `internal/adapter/worker/handlers/pcap/handler.go` |
| TCP 流处理器 | `internal/adapter/worker/processors/flow/processor.go`、`handler.go` |
| 流水线内核 | `internal/pkg/etl/etl.go` |
| 批量 Chain | `internal/pkg/etl/chain.go` |
| Handler/Processor 注册表 | `internal/pkg/etl/handler.go`、`processor.go`、`registry.go` |
| 队列投递 | `internal/pkg/pipeline/client.go` |
| 队列消费 | `internal/pkg/pipeline/server.go` |
| 中间件与错误去重 | `internal/pkg/pipeline/middleware.go` |
| 调度循环与游标 | `internal/pkg/pipeline/scheduler.go`、`cursor.go`、`sched_cron.go` |
| 调度配置与 CRUD | `internal/pkg/pipeline/config.go`、`sched_manager.go` |
| 任务状态枚举 | `internal/pkg/pipeline/state_enum.go` |
| 默认调度任务 | `internal/cmd/default_config.go` |
| worker 启动编排 | `internal/cmd/run.go` |
| 装配（队列/调度/总线） | `internal/app/provider/pipeline.go`、`hotsync.go` |
| 配置总线 | `internal/pkg/hotsync/bus.go`、`channel.go`、`binding.go`、`hotsync.go` |
| etcd 适配与心跳 | `internal/pkg/hotsync/transport_etcd.go`、`heartbeat.go` |
| 总线指标 | `internal/pkg/hotsync/metrics.go` |
| 订阅矩阵 | `internal/cmd/hotsync_bindings.go` |
| 变更审计落库 | `internal/domain/configsync/sink.go` |
| 审计表结构 | `internal/migrations/core/001_init.sql` |
| 配置同步面板 | `internal/adapter/http/views/admin/configsync.go` |
| 任务列表接口 | `internal/adapter/http/views/etl/register.go` |
