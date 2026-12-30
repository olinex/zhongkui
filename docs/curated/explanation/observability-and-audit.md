# 可观测性与审计

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/pkg/logging`、`internal/pkg/otel`、`internal/domain/metrics`、`internal/pkg/health`、`internal/domain/feedbackloop`、`internal/domain/configsync`

面向：需要定位线上异常、补充埋点、或核查「谁改了什么」的后端研发与运维。
> 目标：读完能回答四个问题——日志/指标/追踪分别在哪里产生并落到哪里、健康探针在什么条件下失败、审计事件有哪些来源、识别指标三层如何从埋点走到看板。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准。

---

## 1. 结论摘要

1. **服务进程只经 OTLP 上报指标，由独立接收端统一落库**。`otel.Setup` 按 `[otel.metrics.exporters.<name>]` 为每个启用目标建立独立周期 reader（可同时指向内置 `zki run otel` 与第三方 OTLP 后端）；trace / log 外部导出仅在 `OTEL_EXPORT_EXTERNAL=true` 时装配。
2. **日志是七个具名 zap 实例**，不是一个大 logger：`default` / `api` / `database` / `capture` / `etcd` / `grpc` / `pipeline`，各自读 `zap.<name>` 配置，经 `otel.WrapSugaredLogger` 统一挂 trace 关联。
3. **请求日志只有一条**：`ZapLoggerMiddleware` 在处理链末尾输出 `Incoming request`，带 `method` / `path` / `ip` / `SS`（状态码）/ `LY`（耗时）。
4. **指标经 `internal/domain/metrics` 注册表治理**：名称、属性键、单位、统计方式、桶边界集中在注册表，业务包只调用 `Recorder`；注册表覆盖 L1 埋点 16 项、L2 趋势 29 项、L3 定性 11 项，共 56 项。
5. **指标明细写 raw 库 `otel_metric_points`**，delta 时序、按 `(tenant, metric_name, timestamp)` 排序、按天分区、TTL 30 天。
6. **健康探针是独立 HTTP 服务**（默认 `0.0.0.0:19090`），暴露 `/healthz`、`/readyz`、`/startupz`；就绪判定只被「已配置但不可达」的依赖阻断。
7. **审计分两类来源**：配置变更审计（`config_change_events`，总线广播成功后 best-effort 写入，保留 30 天）与人工复核（`identification_feedbacks`，按唯一索引 upsert）。登录、密码重置等认证动作没有独立审计表，只留服务端日志与限流计数。
8. **反馈回路把 L1 埋点收敛成 L2 快照**：`feedbackloop:evaluate` 每 5 分钟聚合窗口，`identification:trend` 每小时重算趋势字段，`identification:judge` 每天抽样做 L3 定性判定。
9. **趋势判定只产指标不下结论**：`delta_ratio` / `rolling_mean_7d` / `slope_7d` / `zscore_28d` 都是连续量，系统不内置任何阈值判定。
10. **告警链路的可观测性靠三处拼起来**：任务指标（`tasks.*`）看投递与处理是否成功、`notification_records` 看每次投递的结果、标签事件状态看是否被抑制。

---

## 2. 三类信号的产生与去向

```mermaid
flowchart LR
  subgraph Proc["服务进程（web / grpc / worker / capture）"]
    API["HTTP 视图层"]
    WK["worker 任务"]
    CAP["capture 采集端"]
    HL["健康探针"]
  end

  subgraph OTel["otel.Setup"]
    MP["MeterProvider<br/>每目标独立 delta reader"]
    TP["TracerProvider<br/>仅外部导出开启时"]
    LP["LoggerProvider<br/>仅外部导出开启时"]
  end

  subgraph Receiver["zki run otel"]
    RCV["OTLP MetricsService<br/>MetricsService/Export"]
  end

  CH[("raw 库<br/>otel_metric_points")]
  OTLP["第三方 OTLP / stdout"]
  OUT["stdout / stderr"]

  API -->|"ApiLogger + span"| OTel
  WK -->|"totel span/metrics"| OTel
  CAP -->|"capture totel"| OTel
  HL -->|"zk.health.*"| OTel
  MP -->|"OTLP/gRPC（内置目标）"| RCV
  MP -->|"OTLP / stdout（可选多目标）"| OTLP
  RCV --> CH
  TP --> OTLP
  LP --> OTLP
  API --> OUT
  WK --> OUT
  CAP --> OUT
```

图中几条边说明了当前取舍：**指标只经 OTLP 上报**，可同时启用多个导出目标（内置 `zki run otel` 与第三方后端互不影响）；**落库只发生在 `zki run otel`**，其他服务不依赖 raw 库即可启动；**追踪与日志导出是可选的**，未部署 Collector 时不产生外部上报；**日志本身仍走 zap 的 stdout/stderr**，OTLP 日志只在外部导出开启时才有第二条通路。

`internal/app/provider/otel.go` 只从 viper 读取 `[otel]` 配置并装配导出目标，不再解析 raw 库或数据库日志器；raw 库依赖只在 `zki run otel` 的接收端 provider（`internal/app/provider/otel_receiver.go`）中出现。

---

## 3. 日志体系

### 3.1 七个具名日志器

| 名称 | 装配位置 | 主要使用方 |
| --- | --- | --- |
| `default` | `provider.NewDefaultLogger` | 健康探针服务、演示数据工具 |
| `api` | `provider.NewApiLogger` | 管理端 HTTP 视图层 |
| `database` | `provider.NewDatabaseLogger` | GORM 日志适配器、OTLP 指标接收端写入告警 |
| `capture` | `provider.NewCaptureLogger` | 采集端 |
| `etcd` | `provider.NewEtcdLogger` | etcd 客户端与选举 |
| `grpc` | `provider.NewGrpcLogger` | Reporter gRPC |
| `pipeline` | `provider.NewPipelineLogger` | 队列 Server/调度器、TCP 流处理器 |

每个实例都经 `logging.ExtractConfig(viper, validate, name)` 从 `zap.<name>` 读取配置。配置项与默认值：

| 配置项 | 默认值 | 作用 |
| --- | --- | --- |
| `level` | `info` | 取值 `debug/info/warn/error/dpanic/panic/fatal`，非法值 panic |
| `development` | `false` | 切换 zap 开发/生产 EncoderConfig |
| `encoding` | `json` | `json` 或 `console`；生产建议 json |
| `outputPaths` | `["stdout"]` | 支持 stdout / stderr / 文件路径 |
| `errorOutputPaths` | `["stderr"]` | 日志系统自身错误 |
| `disableCaller` / `disableStacktrace` | `false` | 保留调用点与错误堆栈 |

### 3.2 context 注入与 trace 关联

`logging.Ctx(ctx)` 默认是零开销 no-op；OTel 初始化后由 `logging.EnableCtx()` 替换为「把 context 作为结构化字段注入」的实现。该字段被 `contextStrippingCore` 从 stdout 输出中剥离，只供 otelzap bridge 抽取 trace/span 标识。因此：

- 业务代码统一写 `logger.Ctx(ctx).Infof(...)`，不手工拼 trace_id；
- 日志里不出现 `context` 字段，避免把整个 ctx 打印出来。

### 3.3 请求日志

`middlewares.ZapLoggerMiddleware` 做两件事：把 `ApiLogger` 放进 `gin.Context`（键 `logger`），并在 `c.Next()` 之后输出一条 `Incoming request`。`ApiLogger.logf` 会自动附加 `method` / `path` / `ip`，并用 `zap.AddCallerSkip(2)` 让调用点指向业务代码。

对应的访问日志字段是 `SS`（HTTP 状态码）与 `LY`（耗时）。`GetLogger(c)` 在中间件未挂载时直接 panic——这是刻意的快速失败，避免「日志静默丢失」。

### 3.4 数据库日志

GORM 侧使用 `internal/pkg/database` 的 `ZapGormLogger`，把 GORM 的 `Info/Warn/Error/Trace` 适配到 `logging.Logger`。它被两类使用方共享：数据库连接本身（慢查询与错误），以及 OTLP 指标接收端（`zki run otel` 写 raw 库失败时的告警）。

### 3.5 任务日志与降噪

队列消费端的日志有两个固定动作（`internal/pkg/pipeline/middleware.go`）：

- 任务启动期打印 `load pipeline task handle func <type>`，是「这版 worker 到底注册了哪些任务」最直接的证据；
- 任务失败时打印 `Task [id:..., type:...] raise error: ...`，错误串先经 `DedupErrorMsg` 折叠重复项。

`DedupErrorMsg` 针对 GORM ClickHouse 驱动把同类错误用 `"; "` 拼接的行为（如 `expected []byte, got string` 重复几十次），把 `a; a; b; a` 折叠为 `a (x3); b (x1)`，同时保持首次出现顺序。

---

## 4. 指标体系

### 4.1 装配与环境变量

`internal/pkg/otel/environments.go` 的 `OtelEnv` 由 `OTEL_` 前缀环境变量覆盖，默认值：

| 变量 | 默认 | 作用 |
| --- | --- | --- |
| `OTEL_PROVIDER` | `otlp` | 外部导出器类型，可选 `stdout` |
| `OTEL_OTLP_PROTOCOL` | `grpc` | OTLP 传输协议，可选 `http` |
| `OTEL_SAMPLER_TYPE` | `always_on` | `always_on` / `head` / `tail` |
| `OTEL_SAMPLER_RATIO` | `1.0` | 采样比例 |
| `OTEL_TAIL_ON_ERROR` | `true` | 尾部采样时保留出错链路 |
| `OTEL_EXPORT_EXTERNAL` | `false` | 是否启用外部 trace / log 导出（不影响指标导出目标） |

指标导出配置在 `config.toml` 的 `[otel.metrics]`：`interval`（默认 `60s`）控制导出周期，`batchSize`（默认 `500`）控制接收端批量写入 raw 库的单批行数上限；`[otel.metrics.exporters.<name>]` 定义导出目标（`enabled` / `protocol`（`grpc` / `http` / `stdout`）/ `endpoint` / `insecure` / `compression` / `timeout` / `headers`），可同时启用多个目标；启用 `grpc` / `http` 目标但 `endpoint` 为空或协议非法时配置校验失败。

`Setup` 的顺序是：设置 `TraceContext + Baggage` 传播器 → 构造资源（`service.name` 取进程角色）→ 按 `OTEL_EXPORT_EXTERNAL` 装配 Tracer Provider → 按 `[otel.metrics.exporters.*]` 为每个启用目标创建独立周期 reader 并设置 MeterProvider（无启用目标时不设置，保持 no-op）→ 按 `OTEL_EXPORT_EXTERNAL` 装配 Logger Provider。

### 4.2 指标导出目标与 OTLP 接收端

服务侧 `internal/pkg/otel/exporter.go` 按目标协议创建 gRPC / HTTP / stdout exporter，全部使用 delta 时序选择器（`deltaTemporalitySelector`），因此内置目标上报到接收端或第三方后端时区间求和都不会重复计数。

接收端 `internal/adapter/grpc/otlp` 实现标准 `opentelemetry.proto.collector.metrics.v1.MetricsService/Export`，作为独立进程 `zki run otel` 运行，配置位于 `[grpc.server.otel]`（默认 `0.0.0.0:4317`，不挂载项目访问密钥认证拦截器）：

1. **字段映射**：`service_name` 取资源属性 `service.name`，`tenant` 取数据点属性 `zk.tenant`（缺失为空串＝平台级），`scope` 取 instrumentation scope 名称，`attributes` 为属性集合的 JSON 对象字符串；Gauge / Sum / Histogram 分别落库为 `gauge` / `counter` / `histogram`；ExponentialHistogram / Summary 跳过并累加丢弃计数。
2. **时序语义**：接受 DELTA 与 CUMULATIVE；CUMULATIVE 按「资源属性集合 + scope + 指标名 + 数据点属性」维护序列状态差分为 delta（首次按当前值，当前值小于上次值按计数器重置处理），直方图同时差分计数、总和与桶计数。
3. **批量写入与错误语义**：经 `internal/domain/metrics/ingest.go` 按 `[otel.metrics] batchSize`（默认 500）分批写入 `otel_metric_points`；非法指标定义返回 `InvalidArgument` 且不写入，raw 库写入失败记 warn 日志并返回可重试的 `Unavailable`。
4. **自指标与防递归**：接收端发布 `zk.observability.receiver.requests` / `.rows` / `.dropped` / `.errors`（Counter，惰性创建以绑定已装配的全局 MeterProvider），入库前跳过 `zk.observability.receiver.` 前缀并计入丢弃，避免自导出递归放大。

### 4.3 指标明细表

`otel_metric_points`（`internal/migrations/raw/001_init.sql`）关键设计：

| 维度 | 取值 |
| --- | --- |
| 排序键 | `ORDER BY (tenant, metric_name, timestamp)` |
| 分区 | `PARTITION BY toDate(timestamp)` |
| 保留 | `TTL toDateTime(timestamp) + INTERVAL 30 DAY DELETE` |
| 属性存储 | `attributes String`，JSON 对象字符串（避开 ClickHouse Map 与 GORM 序列化的不确定性） |
| 直方图 | `bucket_counts Array(UInt64)` + `explicit_bounds Array(Float64)` |
| 时间精度 | `DateTime64(6, 'UTC')` |

写库按 `[otel.metrics] batchSize`（默认 500）分批（由 `zki run otel` 接收端执行），租户取数据点属性 `zk.tenant`（缺失即空串＝平台级），服务名取资源属性 `service.name`。

### 4.4 指标命名空间

| 前缀 / 名称 | 产生方 | 用途 |
| --- | --- | --- |
| `tasks.processed` / `tasks.errors` / `tasks.items.loaded` / `tasks.packets.extracted` | `adapter/worker/totel`（scope `zki-tasks`） | 批量任务成功率与吞吐 |
| `capture.segments.dumped` / `.uploaded` / `capture.packets.captured` / `capture.bytes.captured` / `capture.dump.errors` / `capture.upload.errors` | `adapter/capture/totel`（scope `zki-capture`） | 采集与上传健康度 |
| `zk.hotsync.events` / `.reconcile.duration` / `.lag` / `.degraded` | `pkg/hotsync/metrics.go` | 配置总线一致性与落后量 |
| `zk.health.live` / `.ready` / `.startup` / `.dependency.ready` | `pkg/health/metrics.go` | 探针状态与逐依赖就绪 |
| `zk.identification.*`（L1 16 项） | `domain/metrics.Recorder` | 识别链路的原始观测 |
| `zk.identification.trend.*`（L2 29 项） | `feedbackloop` 写入、`identification_metric_rollups` 承载 | 窗口趋势与分位 |
| `zk.identification.judge.*`（L3 11 项） | `feedbackloop.JudgeService` | LLM 定性评分 |
| `zk.observability.receiver.*` | `zki run otel` 接收端自身 | 接收请求数 / 写入行数 / 丢弃 / 错误 |

注意 L2 / L3 指标并不是 OTEL 指标：它们只是以同名 `metric_key` 落在 core 库的 `identification_metric_rollups`。同名是刻意的，让「L1 明细」与「L2 快照」在同一套命名下对照。

### 4.5 指标查询接口

管理端提供只读指标浏览器（`/api/v1/admin/metrics`）：

| 接口 | 作用 |
| --- | --- |
| `POST /admin/metrics/names` | 窗口内出现过的指标名、类型、单位与 scope |
| `POST /admin/metrics/summary` | 按指标名聚合点数、总量、仪表均值、直方图样本计数与总和 |
| `POST /admin/metrics/timeseries` | 按步长分桶的序列，可按白名单属性维度拆分 |

租户过滤是硬边界（`applyMetricTenantScope`）：普通租户只能看 `(tenant = 本租户 OR tenant = '')`；系统租户不传 `tenant` 时跨租户总览、传了则精确匹配。条件片段是常量，取值一律走占位符。

缺省窗口 1 小时、缺省步长 60 秒，步长收敛到 `[10, 3600]`。直方图在 SQL 内先折叠为逗号分隔字符串，再由 Go 侧做桶内插值——这是为了绕开 GORM 对 ClickHouse `Array` 列扫描的兼容问题。

---

## 5. 追踪

追踪的埋点分三层：

| 层 | 位置 | 埋点名称 |
| --- | --- | --- |
| HTTP 入口 | `otel.GinMiddleware`、`middlewares.StartMiddlewareSpan` / `StartHandlerSpan` | 请求 span 由 otelhttp 生成；子 span 作用域为 `gin-middleware` / `gin-handler` |
| 队列 | `otel.WrapAsynqClient`、`otel.AsynqServerMiddleware` | 由 OTEL 贡献库生成，贯穿投递与消费 |
| 领域 | `adapter/capture/totel`、`adapter/worker/totel` | `capture.run/watch/feedback/upload/capture/dump/dump_one/upload_file/upload_one`、`tasks.batch.do`、`tasks.batch.extract` |

关键取舍：**未开启外部导出时没有 TracerProvider**，`otel.Tracer(...)` 返回 noop tracer，所有 `Start` 调用零成本。因此埋点代码不需要判断「是否启用追踪」，而是「打开开关后立即生效」。

span 的属性命名遵循同一收敛：采集侧用 `capture.resource` / `capture.session_id` / `capture.device` / `capture.config_version` / `capture.file_path` / `capture.object_key`；任务侧用 `task.type`。错误统一经 `totel.EndSpan(span, &err)` 记录（`RecordError` + `SetStatus(codes.Error, ...)`）。

---

## 6. 健康检查与状态接口

### 6.1 三个探针端点

`internal/pkg/health` 起独立 HTTP 服务（`health.enabled` 默认 true、`health.host` 默认 `0.0.0.0`、`health.port` 默认 `19090`），全部路由经 `otelhttp.NewHandler(mux, "zk.health")` 包装：

| 端点 | 通过条件 | 失败响应 |
| --- | --- | --- |
| `/healthz` | 正在监听且未进入关机 | 503 `shutting down` |
| `/startupz` | 已调用 `ReportStarted()` | 503 `starting up` |
| `/readyz` | 已启动、未关机、且全部「已配置依赖」可达 | 503 + 依赖状态 JSON 数组 |

就绪语义的关键在于 `allStateReady`：只被 `State() == "unreachable"` 阻断。`status.Status.State()` 的三态是：

| 状态 | 含义 | 是否阻断就绪 |
| --- | --- | --- |
| `disabled` | 依赖未配置 | 否 |
| `unreachable` | 已配置但探测失败 | 是 |
| `ok` | 已配置且可达 | 否 |

每个依赖探测有独立超时（`health.readyTimeout`，默认 3s），并且 `Probe` 契约要求实现自行 recover panic、绝不抛出——否则一个探测实现写崩会让整个 `/readyz` 500。

### 6.2 etcd 服务目录

`health.registry` 默认 `enabled=true`、`keyPrefix=services/`、`ttl=15s`：探针服务启动后用 `base.InstanceID()`（`host-pid`）注册一条带租约的键，并在退出时吊销。管理端 `/admin/service/list` 读该目录，得到「当前有哪些 web/worker/grpc 实例在跑」。

### 6.3 状态查询接口

| 接口 | 数据来源 | 说明 |
| --- | --- | --- |
| `POST /admin/service/list` | etcd 服务目录 | 实例名、主机、版本、PID、启动时刻、live/ready/started |
| `POST /admin/deps/list` | 现场探测 | 每个依赖的 `configured` / `reachable` / `status` / `latency` / `message` |

两个接口的定位不同：`service/list` 看「谁在跑」，`deps/list` 看「跑着的进程能不能连上下游」。前者是历史快照（etcd 键），后者是当场探测结果。

### 6.4 健康指标

`zk.health.live` / `.ready` / `.startup` 是同步 Gauge（0/1），`zk.health.dependency.ready` 带 `dependency.name` 属性逐项发布。它们只在探针请求或 `Snapshot` 调用时更新——**没有独立的后台采样器**，因此「长时间没有探针请求」时指标会停止刷新，这是当前实现的既有限制。

---

## 7. 识别指标三层

### 7.1 分层定义

| 层 | 命名 | 产生方式 | 存储 |
| --- | --- | --- | --- |
| L1 | `base` | 领域引擎单点埋点，实时计数 / 直方图 / 仪表 | raw 库 `otel_metric_points` |
| L2 | `trend` | `feedbackloop:evaluate` 按窗口聚合 L1 与反馈 | core 库 `identification_metric_rollups` |
| L3 | `qualitative` | `identification:judge` 抽样调用对话模型 | 同表，`layer=qualitative` |

L1 的恒等式是 `E = H + M + X`（受检 = 命中 + 未命中 + 出错），跳过单独计 `zk.identification.skips`，不进受检分母。

### 7.2 注册表与门槛

`internal/domain/metrics/registry.go` 是唯一口径来源，每个 `MetricSpec` 声明 `Key` / `Layer` / `Domains` / `Unit` / `Stat` / `ThresholdSource` / `Resolution` / `SampleRequirement` / `Comparable` / `Nullable` / `Formula`。

样本门槛是常数而非配置：分布型（分位）20、比率/评分/指数型 30、计数与仪表值无门槛。快照状态由门槛与数据存在性共同决定：

| 状态 | 含义 |
| --- | --- |
| `ok` | 有数据且样本达标，可解读 |
| `insufficient_data` | 有数据但样本不足，只展示不解读 |
| `unavailable` | 窗口内没有数据源，主值留空 |

`ThresholdSource` 只声明「阈值从哪来」（无 / 系统参数 / 用户配置 / 统计推断），取值由各域参数或用户配置承载，注册表本身不写死数字。规范禁止用常数把连续量二值化（例如把它变成 `low_confidence` 标记）。

### 7.3 属性词汇

属性键集中在 `domain/metrics/semconv.go`：`zk.tenant`、`zk.domain`、`zk.stage`、`zk.outcome`、`zk.reason`、`zk.model`、`zk.protocol`、`zk.rule.id`、`zk.rule.name`、`zk.feedback`、`zk.service`、`zk.api.batch`、`zk.api.id`、`zk.error.type`。

`Event` 信封的规则是：除 `Tenant` 恒输出外，空串字段不产生属性——避免高基数空值维度；租户空串表示平台级，使「按租户一级分组」时平台级数据仍可独立汇总。

### 7.4 对外接口

`/api/v1/feedback-loop/metrics/*`：

| 接口 | 作用 |
| --- | --- |
| `POST /metrics/catalog` | 返回注册表条目（分层、适用域、单位、统计方式、公式）与本地化展示名 / 定义 |
| `POST /metrics/rollups/list` | 分页返回 L2 / L3 快照（主值与分位、样本量、状态、趋势字段） |

普通租户只见本租户数据，系统租户可跨租户总览。

---

## 8. 审计事件

### 8.1 配置变更审计

```mermaid
sequenceDiagram
  participant API as 管理端写路径
  participant Bus as hotsync.Bus
  participant ETCD as etcd 事件键
  participant Sink as configsync.AuditSink
  participant DB as core 库
  participant Panel as 配置同步面板

  API->>Bus: Publish(scope, tenant, key, reason)
  Bus->>Bus: 本地收敛（失败即返回错误）
  Bus->>ETCD: Put hotsync/<scope>/change
  ETCD-->>Bus: revision
  Bus->>Sink: Record(envelope, role)
  Sink->>DB: INSERT config_change_events（1/64 概率顺带清理过期行）
  Panel->>DB: 按 scope / tenant / 时间范围分页查询
  Panel->>ETCD: 读事件键 ModRevision + 各实例状态键
```

图解：审计写入发生在「广播成功之后」，因此审计行总是对应一次真实写入的事件键；`revision` 取 etcd Put 响应头，与面板计算落后量的口径同源（事件键 ModRevision − 实例 `appliedRev`）。写审计失败只记日志，不影响已提交的业务与广播。

`config_change_events` 的字段语义（`internal/migrations/core/001_init.sql`）：

| 字段 | 语义 |
| --- | --- |
| `scope` | `datasource` / `tagrule` / `rbac` / `apitree` / `ai` |
| `tenant_name` | 受影响租户，空串＝平台级变更 |
| `change_key` | 精准收敛键，空串＝全量信号 |
| `revision` | 事件写入 etcd 后的 revision |
| `source` / `role` | 发布实例（`host-pid`）与进程角色 |
| `reason` | 变更原因（如面板重同步固定为 `panel-resync`） |
| `occurred_at` | 事件发生时刻 |

保留 30 天，清理由写入路径以 1/64 概率惰性触发，不引入独立调度任务。索引两条：`(scope, occurred_at DESC)` 与 `(tenant_name, occurred_at DESC)`，分别覆盖「按域看时间线」与「按租户看时间线」。

### 8.2 人工复核审计

`identification_feedbacks` 是识别质量的唯一人工输入，也承担「谁在什么时候判定哪条结果错」的审计职责：

| 维度 | 取值 |
| --- | --- |
| 唯一键 | `(tenant_name, domain, related_id, target_id, operator_union_id)` |
| `verdict` | `correct` / `wrong` |
| `source` | `manual` / `auto` |
| 主体 | `related_*`（识别结果所在记录）与 `target_*`（被评估的规则或元信息），含模型键与人可读描述 |
| `operator_union_id` | 外键到 `users.union_id`（`ON DELETE RESTRICT`），保证操作人始终可追溯 |

重复提交按唯一索引 upsert 覆盖判定、来源、原因、上下文与主体描述，因此同一复核被纠正时不产生额外行。

### 8.3 通知投递记录

`notification_records` 记录「某事件对某目标的一次投递尝试」：`event_type + event_id + target_id` 唯一，含 `status`（`pending/success/failed`）、`error`、`message_id`、渠道类型快照与负载快照。它既是业务数据，也是告警链路的审计与排障依据。

### 8.4 认证类动作的现状

登录、密码重置这类动作**没有专用审计表**，当前只有两个留痕点：

- **服务端日志**：登录失败统一返回同一错误码，差异只进日志；密码重置申请在「账号与邮箱未匹配」时写一条 warn（`password reset request was not matched by an active account`），但响应与命中情形一致——这是防枚举的必要条件。
- **限流计数**：登录按「来源地址 + 账号名」双维度限流，密码重置按来源地址限流；维度取值经 SHA-256 摘要后拼进 Redis 键，避免明文账号与地址落键空间。

密码重置令牌只存 SHA-256 摘要（`user_password_resets.token_hash`），库泄露不能直接使用。这些点位的价值在于「不可枚举」而非「可审计」，需要在合规场景另行评估。

---

## 9. 反馈回路与趋势判定

### 9.1 一次窗口聚合

`feedbackloop.RollupService.Evaluate(from, to, quantileMinSamples, ratioMinSamples, baselineDays)`：

1. `collectCoverage`：统计窗口内 `evaluations` 覆盖的不同分钟数（数据完整度分子）。
2. `collectCounters`：按 `(tenant, domain, 维度)` 聚合 `evaluations` / `skips` / `findings` / `rule_hits`。
3. `collectHistograms`：桶计数用 `sumForEach` 逐桶累加，桶边界取窗口内最新数据点（`argMax(explicit_bounds, timestamp)`）。
4. `collectGauges`：`api.lag` / `api.snapshot_meta_count` 取均值与最大值。
5. `collectAPIActivity`：`uniqExact(zk.api.id)` 作为活跃率分子。
6. `collectFeedbacks`：从 core 库按 `(租户, 域, 判定)` 统计反馈条数。
7. `collectEnabledRules`：统计各域启用规则数（平台级行取全部租户合计）。
8. 展开快照行 → `upsertRollups` → `writeTrends` → 回读。

统计口径全部由任务载荷传入（`window` / `quantileMinSamples` / `ratioMinSamples` / `baselineDays`），服务本身不持有缺省值，保证同一窗口重算结果可复现。

### 9.2 分位与置信区间

- 桶内线性插值：`P_q = lower + (q*N - cum_prev) / count * (upper - lower)`，首桶下界按 0、溢出桶取最后边界。
- 分层分位：**先层内分位，再跨层取中位**（`strataQuantiles`），使口径不受单层样本规模影响。
- 比率型置信区间：二项比例的 Wilson 区间，置信水平 0.95（`confidenceZ = √2·erfinv(0.95)`），区间上下界写入 `detail.wilsonLow / wilsonHigh`。
- 均值不替代分布：`duration` 直方图的主值取 P50（毫秒），同时给 P90。

### 9.3 趋势字段

`trendUpdates` 只写能算出来的字段，其余保持 NULL：

| 字段 | 算法 | 失效条件 |
| --- | --- | --- |
| `delta_ratio` | `(当前 - 相邻上一窗口) / 上一窗口` | 无历史或上一窗口值为 0 |
| `rolling_mean_7d` | 最近 7 天同指标窗口值均值 | 无历史 |
| `slope_7d` | 按天聚合后对天序号做最小二乘 | 有效天数 < 2 |
| `zscore_28d` | `(当前 - 基线均值) / 基线标准差` | 历史 < 2 条或标准差为 0 |

`identification:trend` 用同一套算法补算历史窗口（`window=24h`、`baselineDays=28`），因此「评估写入后即时补写」与「事后补算」口径完全一致。

### 9.4 L3 定性判定

`JudgeService` 按窗口抽样（有标签请求 / 无标签请求 / 事件 / API 归属 / 规则意图等样本集），把样本交给对话模型按统一提示词打分并给出 verdict，再把结果收敛成与 L2 同表的快照。判定的口径常量：

- `judgePromptVersion = "identification-judge-v1"`，写入 `detail` 供口径变更后追溯；
- verdict 只能取 9 个合法字面量，未知取值归一为 `uncertain`（不计入比率分母）；
- 模型必须只返回 JSON 数组，元素含 `id` / `score`(0-100) / `verdict` / `reason`。

抽样、检索、模型调用任一环节失败只降级为单指标 `unavailable` 快照，不影响识别主链路。

---

## 10. 告警链路的可观测性

「告警是否可靠」由三段拼出来，缺一段就无法闭环：

| 环节 | 观测手段 | 局限 |
| --- | --- | --- |
| 事件检测 | `zk.identification.evaluations`（`zk.outcome` 拆分）+ 标签事件表 | 检测失败只体现在 `outcome=error` 计数上 |
| 抑制与投递 | 任务指标 `tasks.processed` / `tasks.errors`（`task.type=tag:event:suppress`） | 投递失败会触发事务回滚，事件保持 `pending` 等下轮 |
| 通知送达 | `notification_records.status` + `error` + `message_id` | 渠道侧「已投递未读」等状态不可得 |

三段的连接点是幂等键：同一事件对同一目标至多一条 `notification_records` 记录，因此「事件被投递两次」不会产生两条记录，排障时需要看任务的重复投递计数而不是记录数。

值得注意的现状：**告警链路没有独立的端到端指标**（例如「事件产生到通知送达的时延」）。要算这个时延，只能比对标签事件的创建时间与 `notification_records.notified_at`。

---

## 11. 关键不变量

1. **指标口径只在 `internal/domain/metrics`**：业务包不得就地定义指标名、属性键、事件结构或平行枚举。
2. **服务进程不直接依赖 raw 库写指标**：指标只经 OTLP 上报，由 `zki run otel` 接收端统一落库；未配置任何导出目标或接收端未部署时服务仍可启动。
3. **delta 时序不可回退为累计**：内置 exporter 强制 delta，接收端把 CUMULATIVE 差分为 delta；区间查询只能 `sum`。
4. **自指标必须跳过**：`zk.observability.receiver.*` 不入库，否则递归放大。
5. **指标查询的租户条件不可由前端决定**：普通租户恒为 `(tenant = 本租户 OR tenant = '')`。
6. **就绪只被 `unreachable` 阻断**：未配置依赖不得让整个进程不就绪。
7. **探针实现必须自吞 panic**：`Probe` 契约要求返回 `Status` 而非抛出。
8. **审计行不含配置内容**：只记 scope / key / revision / source / role / reason。
9. **审计失败不阻断业务**：`AuditSink.Record` 的错误只记日志。
10. **趋势字段只在可计算时写入**：无历史时留 NULL，不落 0。
11. **评估不得改写识别配置**：`identification:judge` 只产出指标。
12. **人工反馈不得当质量分母**：反馈量、提交比、抽检一致率须附样本量与置信区间。

---

## 12. 失败模式与降级

| 失败点 | 行为 | 影响 |
| --- | --- | --- |
| 指标导出目标不可达 | 由 SDK 重试，不影响其他导出目标与业务链路 | 该目标指标缺口 |
| 接收端非法请求 | 返回 `InvalidArgument`，不写入任何数据 | 该批指标被拒绝 |
| raw 库不可用 | `zki run otel` 写入失败记 warn、`zk.observability.receiver.errors` +1、返回 `Unavailable` | 接收端重试；其他服务仍可启动 |
| 外部 trace / log 导出器不可达 | 由 SDK 重试；未开启外部导出则不存在该问题 | 无 |
| 单依赖探测超时 | 该依赖 `unreachable` → `/readyz` 503 | 编排层停止摘流 |
| etcd 不可用 | 服务目录注册失败、`service/list` 读不到实例 | 面板看不到实例；探针仍工作 |
| 配置审计写入失败 | 总线记日志，变更已生效 | 时间线缺行 |
| L2 聚合失败 | 返回错误给任务，按 `maxRetry=1` 重试一次 | 该窗口快照缺失，可手动重跑 |
| 单行快照计算失败 | 跳过该行并告警，其余行继续 | 个别指标空白 |
| L3 抽样或模型调用失败 | 降级为 `unavailable` 快照 | 当日无 L3 读数 |
| 趋势回写失败 | 逐行告警，不中断 | 趋势字段为空 |

---

## 13. 源码索引

| 主题 | 文件 |
| --- | --- |
| 日志配置与构建 | `internal/pkg/logging/config.go`、`base.go` |
| 日志器装配 | `internal/app/provider/logger.go` |
| 请求日志中间件 | `internal/adapter/http/middlewares/logger.go` |
| HTTP trace 中间件 | `internal/adapter/http/middlewares/otel.go` |
| 数据库日志适配 | `internal/pkg/database/logger.go` |
| OTel 初始化 | `internal/pkg/otel/otel.go`、`config.go`、`environments.go`、`exporter.go`、`provider.go`、`resource.go`、`sampler.go` |
| OTel 装配与指标目标 | `internal/app/provider/otel.go` |
| OTLP 指标接收端装配 | `internal/app/provider/otel_receiver.go` |
| OTLP MetricsService 适配器 | `internal/adapter/grpc/otlp/receiver.go`、`service.go` |
| 指标明细入库写入器 | `internal/domain/metrics/ingest.go` |
| 指标注册表 | `internal/domain/metrics/registry.go` |
| 埋点事件与属性 | `internal/domain/metrics/event.go`、`semconv.go` |
| 埋点记录器 | `internal/domain/metrics/recorder.go` |
| 指标明细表结构 | `internal/migrations/raw/001_init.sql` |
| 指标查询接口 | `internal/adapter/http/views/admin/metrics.go` |
| 任务埋点 | `internal/adapter/worker/totel/otel.go` |
| 采集埋点 | `internal/adapter/capture/totel/otel.go` |
| 健康探针服务 | `internal/pkg/health/server.go`、`handlers.go`、`metrics.go`、`config.go`、`registrar.go` |
| 依赖状态模型 | `internal/pkg/status/status.go` |
| 健康装配 | `internal/app/provider/health.go` |
| 运维状态接口 | `internal/adapter/http/views/admin/service_deps.go`、`dependency_deps.go` |
| 反馈闭环服务 | `internal/domain/feedbackloop/feedback.go`、`rollup.go`、`judge.go`、`params.go` |
| 反馈闭环接口 | `internal/adapter/http/views/feedbackloop/register.go` |
| 配置变更审计 | `internal/domain/configsync/sink.go` |
| 审计模型与表 | `internal/models/core/config_change_event.go`、`internal/migrations/core/001_init.sql` |
| 通知投递记录 | `internal/models/core/notification.go` |
| 配置同步面板 | `internal/adapter/http/views/admin/configsync.go` |
