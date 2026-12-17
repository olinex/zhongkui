# 后端分层架构与工程约定

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/app/provider`、`internal/cmd`、`internal/tooling/lint`、`internal/adapter/http`、`internal/pkg/errors`、`scripts/check.sh`

面向：新增后端包、新写一个接口、或第一次排查「这段代码该放哪一层」的后端研发。
> 目标：读完之后能回答——六层各自负责什么、依赖只能朝哪个方向走、一次请求怎样从 Cobra 命令穿到数据库、依赖注入的生命周期在哪里关闭、错误与注释被哪些机器门禁强制、新增包与新增接口各要经过哪些判定。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/go-backend.md` 为准；两者冲突时以代码与规范为事实来源，并回写规范而不是维护第二份口径。

## 1. 结论摘要

1. **分层由机器门禁定义，不由目录好看程度定义**。`scripts/check.sh arch`（`internal/tooling/lint/archcheck`）用 `go/packages` 加载 `./internal/...` 的 import 图，按包路径前缀判定层归属，越层即失败。目录改了但没同步规则，构建期就会红。
2. **依赖方向单向收敛**：入口可依赖所有人，装配可依赖接口/领域/平台，接口可依赖领域/平台与同一适配器子树，领域可依赖领域/平台，平台只能依赖平台内部，工具层可依赖所有人但运行时不得反向依赖它。
3. **`adapter/*` 之间禁止互相引用**。四个适配器（http / grpc / capture / worker）互为平行实现，共享契约必须下沉到 `domain` 或平台层。这是本项目最容易被无意破坏的一条：两个适配器互相 import 在编译期合法，只有 archcheck 会拦。
4. **依赖注入固定三层模式**：`provider` 私有工厂 → `InjectXxx` 注册 → `InvokeXxx` 解析；`MustInvokeXxx` 只允许用于启动关键依赖。所有 provider 在 `internal/cmd/root.go` 的 `PersistentPreRunE` 一次性注册。
5. **适配器拿不到注入器**。`adapter` 不得 import `app`；HTTP 适配器经 `manager.Deps` / `views.Deps`、worker 经 `handlerdeps.Deps`、gRPC 经 `reporter.Deps` 接收显式依赖，视图层连 `*database.DB` 都不直接持有（只持 `views.DBDeps`，请求期 `Database(c)` 派生会话）。
6. **错误只有一条主路径**：`internal/pkg/errors` 包裹 `github.com/pkg/errors`，堆栈由 `base.Env.ErrorStack`（`ZKI_ERROR_STACK`，默认关闭）控制；面向用户的拒绝原因走 `response.DetailContext` 的 i18n 键，不把英文诊断直接下发。
7. **注释完备性是编译期之外的强制项**：`scripts/check.sh lint` 驱动自建 analyzer（`cmd/commentlint` → `internal/tooling/lint/commentlint`），检查包注释、导出声明、导出结构体字段（含非导出字段）与导出接口方法，缺口时退出码 3。
8. **视图层字段校验与代码生成同一事实源**：`search.toml` 同时生成 `views/search.go` 的搜索基座与 `views/enum_bindings.go` 的枚举绑定，生成文件禁止手改。
9. **六道检查 + 一道部署配置检查构成提交门禁**：`fmt / build / vet / test / lint / arch / license / docs / config` 由 `scripts/check.sh` 统一收敛，`scripts/ci.sh` 顺序串联。
10. **一切「新增」都先判定归属层**：新增顶层目录必须同步 `AGENTS.md` 分层表与 archcheck 规则，否则 archcheck 以 `LayerUnknown` 报「未归入六层结构」。

## 2. 六层职责

`AGENTS.md`「分层与依赖规则（六层）」是唯一登记处，下表为落地口径。

| 层 | 目录 | 职责 | 典型内容 |
| --- | --- | --- | --- |
| 入口 | `internal/cmd` | Cobra 命令、进程启动、装配调用 | `root.go`、`run.go`、`migrate.go`、`sync.go`、`docs.go` |
| 装配 | `internal/app` | DI provider、资源生命周期、适配器构造 | `internal/app/provider/*.go` |
| 接口 | `internal/adapter` | 协议适配与编排，不含业务规则 | `http`、`grpc`、`capture`、`worker` |
| 领域 | `internal/domain` | 业务规则、协议处理、识别引擎 | `ai`、`tagengine`、`network`、`rbac`、`datasource` |
| 平台 | `internal/pkg`、`models`、`migrations` | 通用基础设施、持久化模型、迁移 | `errors`、`database`、`pipeline`、`hotsync`、`models/*` |
| 工具 | `internal/tooling` | 开发期能力，不进运行时 | `docs`、`benchmark`、`demo`、`lint` |

三条例外要知道：

- `cmd/template`、`cmd/commentlint`、`cmd/configcheck`、`cmd/docsnap`、`cmd/licensecheck`、`cmd/nic_probe` 是**工具形态的 main 包**，位于 `cmd/` 而不是 `internal/`，因此不参与 archcheck 的六层判定；它们通过 import `internal/tooling` 或 `internal` 各层工作。
- `internal/pkg/llm` 只承载 AI 能力薄封装，业务枚举统一在 `internal/models/enum.go`，禁止把业务枚举上移进 `internal/pkg/llm`（`AGENTS.md` Key Rules #10）。
- `internal/pkg` 不得依赖 `models` 与 `migrations`，这条比「平台层只能依赖平台层」更严，方向是 `models` → `pkg` 单向。

## 3. 允许依赖矩阵

archcheck 的实际判定（`internal/tooling/lint/archcheck/archcheck.go` 的 `checkImport`）：

| 来源层 | 允许依赖 | 明确禁止 | 违规文案要点 |
| --- | --- | --- | --- |
| 入口 `cmd` | 全部层 | 被其他层引用 | 「入口层只能被入口层自身引用」 |
| 装配 `app` | `app` / `adapter` / `domain` / 平台 | `tooling`、`cmd` | 公共规则拦截 |
| 接口 `adapter` | `domain` / 平台 / 同适配器子树 | `app`、其他 `adapter`、`tooling`、`cmd` | 「适配器 A 不得依赖适配器 B，共享契约请下沉」 |
| 领域 `domain` | `domain` / 平台 | `adapter` / `app` / `tooling` / `cmd` | 「领域层只能依赖 domain 与平台层」 |
| 平台 `pkg` / `models` / `migrations` | 平台层内部 | 其余全部；`pkg` 不得依赖 `models` / `migrations` | 「internal/pkg 不得依赖 internal/models」 |
| 工具 `tooling` | 全部层 | 被运行时包依赖 | 「运行时包不得依赖工具层」 |

两条全局规则先于分层规则判定，顺序不能颠倒：

1. 目标层是 `cmd` 且来源不是 `cmd` → 违规。
2. 目标层是 `tooling` 且来源既不是 `tooling` 也不是 `cmd` → 违规。

判定细节（都影响「会不会漏判」）：

- 加载参数是 `Tests: false`，即**测试文件不参与门禁**。
- `packages.Load` 返回的 `pkg.Errors` 会被显式上抛并终止检查，避免加载失败被当成「零违规」的假通过。
- `moduleRoot()` 从当前工作目录向上找 `go.mod`：`go test` 的包目录不是模块根，不这么做会加载出空集合。
- `internal` 下未归入六层的顶层包（如新增 `internal/foo`）判为 `LayerUnknown`，来源与目标两侧都会报错。

```mermaid
flowchart TD
  CMD["入口层 internal/cmd"]
  APP["装配层 internal/app"]
  ADP["接口层 internal/adapter"]
  DOM["领域层 internal/domain"]
  PLAT["平台层 pkg / models / migrations"]
  TOOL["工具层 internal/tooling"]

  CMD --> APP
  CMD --> ADP
  CMD --> DOM
  CMD --> PLAT
  CMD --> TOOL
  APP --> ADP
  APP --> DOM
  APP --> PLAT
  ADP --> DOM
  ADP --> PLAT
  DOM --> PLAT
  TOOL --> DOM
  TOOL --> PLAT
```

上图是允许的依赖方向，实线不含反向。要点是「适配器之间没有边」：`http` 与 `worker` 若都需要同一段逻辑（例如文档格式识别、租户作用域解析），正确做法是把实现下沉到 `internal/domain` 或平台层，由两边分别 import 同一份实现，而不是让其中一个 import 另一个。

## 4. 一次请求的分层穿透

以 `POST /api/v1/admin/user/list` 为例，代码路径自上而下收敛：

```mermaid
sequenceDiagram
  participant C as Cobra run web
  participant M as manager.RouteRegister
  participant G as Gin 引擎
  participant MW as 中间件链
  participant V as views 子包 handler
  participant D as domain 领域服务
  participant DB as 平台层 database

  C->>M: 装配套件 Deps 并注册路由
  M->>G: engine.Use 全局中间件 + 视图域注册
  Note over G: 请求到达
  G->>MW: Recovery、Otel、Secure、CORS、Logger、i18n、CanonicalPath
  MW->>MW: 租户提取 → 租户校验 → 认证 → RBAC
  MW->>V: views.Bind 已带 Deps 的 handler
  V->>V: ShouldBindBodyWithJSON 绑定 In 并校验
  V->>D: 业务调用（需要跨接口复用的规则）
  V->>DB: deps.Core.Database 取请求作用域会话
  DB-->>V: GORM 结果
  V-->>MW: AbortWithGinW 统一封套
  MW-->>G: 写响应
```

这张图说明三件事：其一，`internal/adapter/http` 的 `RouteRegister` 是唯一的装配入口，视图域只是被它按名调度；其二，handler 拿到的依赖在注册期固定（`views.Bind`），请求期零查找；其三，数据库会话不是 handler 自己拼 `WithContext`，而是 `DBDeps.Database(c)` 每次派生，避免漏绑定导致查询不随请求取消。

细节链路（中间件顺序、租户与 RBAC 判定、响应封套、SSE 分流）见「请求生命周期与访问控制」。

## 5. 依赖注入

### 5.1 三层模式

`samber/do/v2` 固定四段式，命名与顺序不可变：

```go
// 第一层：私有 provider 工厂
func NewGin(i do.Injector) (*gin.Engine, error) { /* ... */ }

// 第二层：注入函数，只在 root.go 里被调用
func InjectGin(i do.Injector) { do.Provide(i, NewGin) }

// 第三层：带错误的解析
func InvokeGin(i do.Injector) (*gin.Engine, error) { return do.Invoke[*gin.Engine](i) }

// 第四层：panic 版解析，仅用于启动关键依赖
func MustInvokeGin(i do.Injector) *gin.Engine { return do.MustInvoke[*gin.Engine](i) }
```

命名分两类：普通依赖用 `NewXxx`，需要按名取多实例的用 `do.ProvideNamed` / `InvokeNamed`（如 `InjectCoreDatabase` / `InvokeRawDatabase` 用 `CoreDbLabel`、`RawDbLabel` 区分）。

### 5.2 注册与解析时机

`internal/cmd/root.go` 的 `PersistentPreRunE` 是唯一注册点，顺序即依赖顺序：

1. 建 `do.New()` 与信号上下文（`signal.NotifyContext`，SIGINT / SIGTERM），把停止函数塞进 `SignalCtxName`。
2. 依次调用 47 个 `provider.InjectXxx`：日志（default / api / database / capture / etcd / grpc / pipeline）→ 配置（Viper / KeyDerivation / UniversalTranslator）→ 存储（S3 / Core / Raw / CacheRedis / PipelineRedis / Etcd）→ 领域（Rbac / TagEngine / ApiTree / FeatureRegistry / Ai / Datasource）→ 编排（HotSync / Pipeline 各组件 / Reporter）。
3. 只对启动关键依赖调用 `MustInvokeXxx`（共 5 处）：密钥派生器、翻译器、Otel Shutdowner、消息渠道连接池、SQLite vtable 连接池。其余依赖留给各命令在 `Run` 里显式 `Invoke`，失败自行打印退出。
4. 把注入器放进 context（`InjectorCtxName`），子命令经 `cmdToolBox(cmd)` 取回 `(ctx, injector)`。

### 5.3 生命周期

```mermaid
flowchart TD
  A["RootCmd.PersistentPreRunE"] --> B["do.New 注入器"]
  B --> C["signal.NotifyContext"]
  C --> D["InjectXxx 逐个注册 provider"]
  D --> E{"shouldSkipInjectorInit"}
  E -->|"是，bootstrap 命令"| F["只开信号上下文，不建注入器"]
  E -->|"否"| G["MustInvokeXxx 解析关键依赖"]
  G --> H["RunE 执行子命令逻辑"]
  H --> I["PersistentPostRunE"]
  I --> J["cancel 信号监听"]
  J --> K["ShutdownWithContext 10s 超时"]
  K --> L{"report.Succeed"}
  L -->|"true"| M["正常退出"]
  L -->|"false"| N["返回错误，进程非零退出"]
```

图上有个容易忽略的点：`ShutdownWithContext` 的返回值是**执行报告**而不是 `error`，判断成败必须看 `report.Succeed`；直接把它当 error 判断会让正常退出也被当成失败（`root.go` 的注释明确写了这一点）。

实现 `do.Shutdowner` / `do.ShutdownerWithContextAndError` 的资源会在这一步被统一关闭，例如 `internal/pkg/message.Pool`、`internal/pkg/sqlitevtab/vtab.Pools`、`internal/pkg/jsengine.Engine`。因此「资源必须由 do 托管」是硬约束：自己起 goroutine 又不在关闭阶段收敛，就会留下泄漏。

### 5.4 bootstrap 命令的旁路

`create default-config`、`version` 这类命令不能要求存在可用 `config.toml`，于是用 `Annotations: map[string]string{annotationSkipInjectorInit: ""}` 标记整条命令链。`shouldSkipInjectorInit` 沿 `Parent()` 上溯查找，命中即跳过全部 provider 初始化，只保留信号上下文。`internal/cmd/docs.go` 是另一种旁路：它自带空 `PersistentPreRunE` / `PersistentPostRunE`，在 `RunE` 内自建只含 `command` / `viper` / `key-derivation` / 翻译器的轻量注入器，以便在没有数据库、etcd 的环境里导出文档。

### 5.5 适配器如何拿到依赖

| 适配器 | 依赖契约 | 传入方式 |
| --- | --- | --- |
| HTTP | `manager.Deps` → `views.Deps` / `views.DBDeps` | `cmd/run.go` 的 `newManagerDeps` 用 `MustInvokeXxx` 组装 |
| worker | `handlerdeps.Deps` | `cmd/run.go` 的 `newHandlerDeps` 组装 |
| gRPC | `reporter.Deps` | `cmd/run.go` 的 `newReporterDeps`，配置在此 `ExtractConfig` |
| capture | 直接 `MustInvokeViper` / `MustInvokeCaptureClient` | `captureCmd.Run` 内解析 |

适配器侧只能看到「成品实例」，看不到注入器与 Viper：`views.Deps` 的包注释与 `agent-docs/go-platform.md` 都明确禁止为静态依赖新增「注入中间件」或 `GetConfig` 式取件。

## 6. 配置与 CLI 组织

### 6.1 配置

| 关注点 | 约定 | 落点 |
| --- | --- | --- |
| 绑定 | `mapstructure` tag | 各包的 `config.go` |
| 默认值 | `default` tag + `defaults.Set(&cfg)` 反序列化前填充 | 禁止 if-else 手写默认分支 |
| 说明 | `comment` tag 必须中文，是 `describe config` 的唯一事实来源 | `DescribeConfig` 渲染 |
| 提取 | `config.ExtractConfig[T](viper, validator.Validate, ...)` | 启动期一次提取并校验 |
| 样例 | `deploys/binary/config.example.toml`、`deploys/compose/config.example.toml`、Helm `_helpers.tpl` 三处同步 | `scripts/check.sh config` |
| 热更新 | 可热更参数必须注入读取器按次读取 | 禁止构造期固化 `*config.Params` |

`scripts/check.sh config` 的权威源是 `zki create default-config`：先生成权威 TOML，再渲染 Helm 的 `config.toml`，最后由 `cmd/configcheck` 比对键集合、标量类型与可映射的 `ZKI_*` 覆盖键。取值不比对（各部署形态的主机名、路径、口令占位符本就不同）。

### 6.2 CLI

- 命令树字段（`Short` / `Long` / `Example` / flag usage）**本身就是 i18n key**，例如 `Short: "cmd.run.web.short"`、`RootCmd.PersistentFlags().StringP("config", "c", "", "flag.config")`。代码里不出现任何语言的字面量文案。
- 翻译统一经 `translate.T(key, data)`，缺失时返回 key 本身；数据占位统一写 `[[.X]]`（`translate` 层把 go-i18n 定界符注入为 `[[ / ]]`）。
- 本地化在 `Execute()` 入口的 `localizeCmdTree()` 完成，因为 `--help` 不触发 `PersistentPreRunE`。
- 键完整性由 `internal/cmd/i18n_test.go` 的 `TestCommandTreeKeysComplete` 兜底：遍历命令树断言每个 `Short/Long/Example/flag usage` 在 `zh-Hans` 下可解析。
- cobra 内置英文命令被替换：`help.go`（中文 help）、`completion.go`（中文 completion），在根命令 `init()` 里 `RootCmd.SetHelpCommand(helpCmd)`。

命令分组（`root.go` 的 `init()`）：

| 父命令 | 子命令 | 说明 |
| --- | --- | --- |
| `version` | — | 跳过注入器，只读编译期注入的版本信息 |
| `describe` | `config`、`scheduler`、`deps` | 配置说明、调度任务说明、依赖诊断 |
| `run` | `web`、`grpc`、`worker`、`capture` | 四个运行时进程 |
| `clear` | `database`、`etcd`、`demo` | 破坏性清理 |
| `migrate` | `up`、`down`、`up-to`、`down-to`、`status`、`dry-run`、`diff`、`check`、`create` | goose 封装 |
| `create` | `user`、`tls`、`access-key`、`capturer`、`password-book`、`testcase`、`docs`、`default-config`、`demo` | 一次性制品生成 |
| `sync` | `docs`、`apis`、`schema`、`capabilities`、`rbac`、`embeddings`、`embedding-dimensions` | 知识库与策略同步 |
| `s3` | `lifecycle apply/status/remove` | 对象存储生命周期 |

## 7. 错误处理与包装

`internal/pkg/errors` 是一层薄封装，目标只有一个：**同一份代码在开发环境带堆栈、在生产环境不带堆栈，而错误链始终可用**。

| API | 行为 | 使用场景 |
| --- | --- | --- |
| `New` / `Newf` | 按 `base.Env.ErrorStack` 决定是否带堆栈 | 创建新错误，或包装哨兵语义 |
| `WithStack` | nil 安全；已带堆栈不重复包装；关闭堆栈时原样返回 | 包裹第三方/标准库错误（最常见） |
| `Wrapf` | 保留 `errors.Is/As` 链；关闭堆栈时用 `%w` 保留链 | 需要补上下文而不是只补堆栈 |
| `Is` / `As` | 委托标准库，走错误链 | 哨兵比较、按错误类型分流 |
| `Join` | 忽略 nil | 聚合多个失败 |

正例：补上下文、保留链、不吞错。

```go
// 正确：补业务上下文，保留可 Is/As 的错误链
if err := deps.Core.Database(c).
    Where("tenant_name = ?", tenant).
    First(&row).Error; err != nil {
    return errors.Wrapf(err, "查询租户 %s 的用户失败", tenant)
}

// 正确：第三方错误统一加栈，nil 安全
if err := policy.Enforce(sub, obj, act, tenant); err != nil {
    return response.ErrAuthorizeFailed
}
```

反例：

```go
// 错误：静默丢弃错误
_ = db.Save(&row).Error

// 错误：用新错误覆盖原错误，丢掉错误链
if err != nil {
    return errors.New("保存失败")
}

// 错误：把英文诊断文案当用户可见详情（应走 DetailContext 的 i18n 键）
return response.CreateCodeError(400, 1002, errors.New("invalid page size"))
```

约定要点：

- 连续判断用 `if-else` 级联风格，`error` 永远是最后一个返回值（`JwtAuthenticator.Sign`、各 provider 工厂都是这个形状）。
- 面向用户的拒绝原因必须本地化：用 `response.CreateBadQueryError` / `CreateBadBodyMessageError` / `CreateSchedulerTaskError` / `CreateLlmBindingIncompatibleError` 等工厂以 `msgID + args` 传参，键写入 `internal/pkg/translate/locales/{zh-Hans,en}.toml` 的 `[error]` 表。
- 诊断性原因（端点不可达、凭据无效）才用 `CreateBadBodyError(err)` / `CreateAccidentError(err)`，详情原样输出。
- 视图层不得自行传状态码与业务码：`codes.go` 的 `createMessageError` 是私有的，就是为了让「状态码 + 业务码」配对只有一处。

## 8. 注释规范与 commentlint

注释是文档与 RAG 的**输入**，因此被门禁强制：

| 检查对象 | 要求 | 备注 |
| --- | --- | --- |
| 包注释 | 每个包必须有 `// Package xxx` | 按目录聚合：同目录任一文件带包注释即通过 |
| 导出类型/函数/方法/常量/变量 | 必须有注释 | 中文 |
| 导出结构体字段 | 必须有注释，**含非导出字段** | 字段带 `comment:"` tag 或行尾注释均视为已有 |
| 导出接口方法 | 必须有注释 | |
| `panic` 参数字面量 | 必须英文（不得含汉字） | 便于日志与 panic 检索 |

豁免：

- 包子句前的注释含生成标记（标准 `// Code generated <id> DO NOT EDIT.` 及 `DO NOT EDIT!!!` 等非标准写法）的文件整体跳过。
- `_test.go` 中 `Test` / `Benchmark` / `Example` / `Fuzz` 前缀函数跳过（测试替身的导出方法与导出类型仍须注释）。
- 内嵌字段、内嵌接口、多名字声明中「部分导出」的字段（如 `A, b string`）不检查。
- 外部测试包 `xxx_test` 的包注释由主包承载，不单独检查。

强制手段：`scripts/check.sh lint` → `go run cmd/commentlint/main.go ./...`（标准 `go/analysis` 驱动，诊断输出 `文件:行:列: 说明`，发现缺口退出码 3）。口径的权威实现是 `internal/tooling/lint/commentlint/analyzer.go`，行为由 `analyzer_test.go` 的 `analysistest` 用例锁定——新增豁免规则必须同时改实现、测试与本条目。

另一条不属于 lint、但属人工评审的约束：**注释只写现状，不写沿革**。禁止「曾经 / 原先 / 已迁移到 / 不再支持」这类历史叙述（`agent-docs/go-backend.md`「Comments」给出了三类允许保留的例外）。`commentlint` 只校验注释是否存在，不校验内容口径。

## 9. 代码生成器

| 生成器 | 输入 | 输出 | 触发 | 校验 |
| --- | --- | --- | --- | --- |
| `search-generate`（`cmd/template/main.go`） | `internal/adapter/http/views/search.toml` + `cmd/template/base.tmpl` | `views/search.go`（列表搜索基座） | `make build` 的生成规则 | 由 `go build` 与视图层完整性测试兜底 |
| `search-generate`（枚举绑定） | `search.toml` 的 `[[enums]]` + `enum_bindings.tmpl` | `views/enum_bindings.go` | 同上（与 search.go 同一条规则） | 枚举 i18n 守卫测试 |
| `protoc` | `api/reporter.proto` | `internal/pkg/protobuf/reporter/v1/*.pb.go` | `make build`（仅在检测到 `protoc` 时） | 生成码提交进仓库，构建期不重生成 |
| `docsnap` | Go 源码、迁移 SQL、`go.mod` | `internal/tooling/docs/ragdata/snapshot.json` | `make build`（RAG 快照依赖） | `scripts/check.sh docs` |
| `zki create docs` | 文档注册表 + 包注释 | `docs/generated/**`、`docs/index.md`、`docs/nav.json` | `make docs` | `zki create docs --check` |

约束：

- 生成文件的头部带 `DO NOT EDIT`，`commentlint` 整体跳过；`internal/tooling/docs/export.go` 的 `writeGenerated` 用路径白名单 + 覆盖前校验生成标记双重保护。
- `search.toml` 是**唯一配置源**：搜索类型、`orderByFields`、`filterByFields`、`selectFields`、`[[enums]]` 全在这一个文件里；一旦在别处写第二份，字段投影白名单与枚举绑定就会漂移。
- 生成规则依赖 `protoc` 而镜像构建环境没有 `protoc`，因此 `Makefile` 用 `HAVE_PROTOC` 分支：有则依赖生成码，无则只依赖 RAG 快照，避免镜像构建间接触发代码生成。
- 生成码是构建输入，提交进仓库；`make clean` 只删 protobuf 产物。

## 10. 门禁清单

`scripts/check.sh` 子命令与实现：

| 子命令 | 实际执行 | 失败表现 |
| --- | --- | --- |
| `fmt` | `gofmt -l` 检查已跟踪与未跟踪的 `*.go`（先过滤磁盘上不存在的文件） | 退出 1 并列出未格式化文件 |
| `build` | `go build ./...` | 编译错误 |
| `vet` | `go vet ./...` | vet 诊断 |
| `test` | `go test ./...`（额外参数原样透传） | 测试失败 |
| `lint` | `go run cmd/commentlint/main.go ./...` | 注释缺口，退出码 3 |
| `arch` | `go test ./internal/tooling/lint/archcheck/ -count=1` | 越层依赖，列出 `来源 -> 目标: 原因` |
| `license` | `go run cmd/licensecheck/main.go --root .` | 拒绝许可证清单 |
| `docs` | `zki create docs --check` + `docsnap -check` | 生成物漂移 |
| `config` | 生成权威配置 → `helm template` → `cmd/configcheck` | 键集合/类型漂移；缺 helm 时退出 2 |

`scripts/ci.sh` 不带参数、按固定顺序串联上述九项，最后打印「CI 检查全部通过」。Makefile 不提供 `ci` 目标，CI 平台只转调该脚本（`AGENTS.md` Key Rules #12）。

## 11. 新增包 / 新增接口的判定流程

```mermaid
flowchart TD
  S["要新增代码"] --> Q1{"是业务规则还是协议适配"}
  Q1 -->|"业务规则"| D1["internal/domain/子域"]
  Q1 -->|"协议适配"| A1{"哪种协议"}
  A1 -->|"HTTP"| A2["internal/adapter/http/views/子包"]
  A1 -->|"gRPC"| A3["internal/adapter/grpc"]
  A1 -->|"抓包"| A4["internal/adapter/capture"]
  A1 -->|"队列消费"| A5["internal/adapter/worker/handlers"]
  A1 -->|"通用基础设施"| P1["internal/pkg"]
  Q1 -->|"开发期工具"| T1["internal/tooling"]
  A2 --> Q2{"需要什么依赖"}
  A3 --> Q2
  A4 --> Q2
  A5 --> Q2
  Q2 -->|"进程级单例"| R1["provider 新增 Inject/Invoke 并在 root.go 注册"]
  Q2 -->|"请求级事实"| R2["middlewares.GetXxx(c) 从上下文取"]
  R1 --> Q3{"新顶层目录"}
  R2 --> Q3
  D1 --> Q3
  P1 --> Q3
  T1 --> Q3
  Q3 -->|"是"| R3["同步 AGENTS.md 分层表与 archcheck 规则"]
  Q3 -->|"否"| R4["跑 scripts/check.sh arch 与 lint"]
  R3 --> R4
```

判定顺序与理由：

1. **先判层，再判目录**。目录只是层的落点；判层错了，后面所有约定都会错（例如把「协议解析」放进 `adapter` 会让它无法被两个适配器复用）。
2. **静态依赖走 `Deps`，请求级事实走上下文**。判据是「与请求无关吗」：RBAC 引擎、S3 客户端、限流器工厂是静态依赖；用户、租户、租户状态、日志器、本地化器是请求级事实。两类不得混用（`internal/adapter/http/views/deps.go` 包注释）。
3. **不要为依赖新增中间件**。历史上用中间件把静态依赖塞进上下文会让「仅认证链」上的处理器在运行期 panic（缺少中间件即缺依赖）。
4. **新增顶层目录必须同步规范与门禁**，否则 archcheck 直接以 `LayerUnknown` 失败。

新增一个 HTTP 接口的完整清单（顺序即执行顺序）：

| 步骤 | 动作 | 落点 |
| --- | --- | --- |
| 1 | 定义 `XxxIn` / `XxxOut`，不引用 `internal/models` 结构体 | `views/<域>/xxx.go` |
| 2 | 形状校验只写 `binding` 标签（枚举用 `enum=<类名>`） | 同上 |
| 3 | 注册路由并声明用途与元信息：`views.RegisterApi` / `RegisterListApi` | `views/<域>/register.go` |
| 4 | 列表接口若用搜索基座，先改 `search.toml` 再重新生成 `search.go` | `views/search.toml` |
| 5 | 选择访问控制链（`access.Tenant` 等），不手写中间件 | 同上 |
| 6 | 错误走 `response` 工厂；文案键补中英双语 | `response/codes.go`、`locales/*.toml` |
| 7 | 权限模板与种子同步（涉及新路径时必须） | `internal/migrations`、`views/admin` |
| 8 | 跑 `scripts/check.sh arch`、`lint`、`docs` | — |

## 12. 关键不变量

1. **依赖方向单向**：`cmd → app → adapter → domain → 平台层`；工具层只能被入口与自身依赖。
2. **`adapter/*` 之间零 import**：编译期不拦，只有 archcheck 拦。
3. **`adapter` 不得 import `app`**：依赖必须经显式 `Deps` 注入。
4. **运行时包不得 import `internal/tooling` 与 `internal/cmd`**。
5. **`internal/pkg` 不得依赖 `models` / `migrations`**。
6. **provider 只在 `root.go` 注册**，`MustInvokeXxx` 只用于启动关键依赖。
7. **关闭必须经 do Shutdown**：`report.Succeed` 才是成败判据。
8. **视图层 In/Out 不得引用模型结构体**（模型枚举类型例外），数据经 `newXxxOut` 显式映射。
9. **`comment` tag 中文是 `describe config` 的唯一来源**，配置样例三处必须同步。
10. **生成文件不得手改**，`search.toml` 是搜索基座与枚举绑定的唯一配置源。
11. **门禁只由 `scripts/check.sh` 定义**，Makefile 不承担检查，Dockerfile 不得调用 `make build`。

## 13. 失败模式与降级

| 失败点 | 行为 | 影响 |
| --- | --- | --- |
| archcheck 加载包失败 | 上抛错误、`TestArchitecture` 直接 `Fatal` | 门禁失败而非「零违规」假通过 |
| 新增 `internal/<新目录>` | `LayerUnknown` 违规，来源与目标两侧都报 | 必须同步规范与规则 |
| `commentlint` 发现缺口 | 退出码 3 | 提交前阻塞 |
| `check.sh config` 缺 helm | 打印「未找到 helm」并退出 2 | 环境缺依赖，不是配置本身的问题 |
| `check.sh fmt` 遇到磁盘已删除文件 | 先过滤出仍存在的文件再检查 | 避免 `lstat` 中断 |
| provider 解析失败 | `InvokeXxx` 返回错误由命令打印退出；`MustInvokeXxx` panic | 启动即失败，不带病运行 |
| 关闭阶段资源不收敛 | 10 秒超时兜底后返回错误 | 进程非零退出 |
| bootstrap 命令误建注入器 | 会因缺 `config.toml` 启动失败 | 必须打 `annotationSkipInjectorInit` |
| 生成码与 `search.toml` 不一致 | 字段投影白名单缺列 → 列表返回空字段 | 由 `search_projection_test.go` 双向比对兜底 |

## 14. 已知不足与改进建议

**14.1 archcheck 不检查测试文件**
`packages.Config{Tests: false}` 让 `_test.go` 完全脱离门禁。现象：测试辅助包可以随意跨层 import，越层依赖不会失败。原因：避免测试替身触发误报。影响：越层实践可能先在测试里固化，再被生产代码照抄。建议：增加一条只针对 `_test.go` 的宽松规则集（允许 `adapter` 测试引用 `app`），或至少在 CI 输出中把测试越层列为 warning。

**14.2 `views.Deps` 持续膨胀**
当前 `views.Deps` 已有 20 余个字段。现象：新增一个域往往要给所有域的注册函数多传一份依赖。原因：静态依赖统一走一个结构体，换来的是「请求期零查找」。影响：单点变更波及全部 `register.go`。建议：按域切分子结构体（如 `MailDeps` / `AiDeps`），在 `RouteRegister` 内组装，让子包只接收自己需要的那一组。

**14.3 provider 注入清单是手写列表**
`root.go` 的 `PersistentPreRunE` 手工列出 47 个 `InjectXxx`。现象：新增 provider 忘记注册时，只有运行到该命令才会暴露（`InvokeXxx` 报「provider not found」）。原因：samber/do 无编译期注册校验。影响：错误延后到运行期，且只在特定子命令出现。建议：为每个命令声明所需的 provider 集合，在启动期一次性断言可解析，把失败提前到进程启动。

**14.4 生成物没有独立的「生成即校验」门禁**
`search.go` 约 19.5k 行、`enum_bindings.go` 约 100 行，均由 `make build` 的依赖规则触发。现象：改了 `search.toml` 却没重新生成时，`go build` 不会失败（旧生成码仍然编译通过）。原因：Makefile 只在目标比依赖旧时重建，而 CI 的 `build` 子命令走 `go build ./...` 不触发 make。影响：字段投影与枚举绑定可能静默落后。建议：在 `check.sh` 增加一个 `generate-check`（生成到临时目录后逐文件比对），与 `docs` 漂移检查同构。

**14.5 注释内容口径无法机器校验**
`commentlint` 只判「有没有注释」，不判「写的是现状还是沿革」。现象：历史叙述句只能人工评审拦。原因：语义判断成本高。影响：`docs/generated` 与 RAG 快照会带上过时描述。建议：维护一份沿革词表（「曾经 / 原先 / 已迁移 / 不再支持」）做轻量文本扫描，命中即要求人工确认，而不是静默通过。

**14.6 配置漂移检查依赖外部 helm**
`check.sh config` 缺 helm 时退出 2 而不是跳过。现象：本地未装 helm 的开发者无法跑全量 `ci.sh`。原因：Helm 渲染是校验 `_helpers.tpl` 覆盖键的唯一手段。影响：本地与 CI 结果不一致，容易被绕过。建议：把 helm 纳入 `scripts/install-tools.sh` 的安装清单，或在文档中固定「CI 才能跑全量 config」的口径。

**14.7 适配器共享契约的下沉成本偏高**
`adapter` 之间禁止互引，方向正确，但现实中两个适配器常需要同一段编排逻辑（如知识库解析、报告生成）。现象：为避免违规，代码被复制或被迫塞进 `domain` 变成一个不纯粹的领域服务。原因：缺少「适配器共用编排」的明确落点。影响：`domain` 里出现带 HTTP/队列语义的服务。建议：在规范中显式定义一类「共享编排」包（放在 `domain` 下但标注无持久化副作用），或提供 `internal/pkg` 级别的编排原语。

**14.8 「不写沿革」与生成页的耦合**
包注释既服务 godoc，又服务 `docs/generated` 与 RAG。现象：注释里一句历史说明会同时污染三处。原因：单一事实来源策略把注释当唯一输入。影响：纠正成本高（改注释要重跑 `zki create docs` 与 `docsnap`）。建议：把「沿革词表」检查前置到 `commentlint`，让问题在写的时候就暴露。

## 15. 源码索引

| 主题 | 文件 |
| --- | --- |
| 分层规范与 Key Rules | `AGENTS.md` |
| Go 通用规范（错误 / 注释 / DI / 配置 / CLI） | `agent-docs/go-backend.md` |
| 架构门禁实现 | `internal/tooling/lint/archcheck/archcheck.go` |
| 架构门禁用例与入口 | `internal/tooling/lint/archcheck/archcheck_test.go` |
| 注释检查器 | `internal/tooling/lint/commentlint/analyzer.go`、`cmd/commentlint/main.go` |
| 配置漂移检查 | `internal/tooling/lint/configcheck/configcheck.go`、`cmd/configcheck` |
| 许可证门禁 | `internal/tooling/lint/licensecheck/licensecheck.go`、`cmd/licensecheck` |
| 根命令与注入顺序 | `internal/cmd/root.go` |
| 各进程入口与依赖组装 | `internal/cmd/run.go` |
| 文档导出命令 | `internal/cmd/docs.go` |
| 迁移命令 | `internal/cmd/migrate.go`、`internal/pkg/migrate/migrate.go` |
| provider 示例（Gin） | `internal/app/provider/web.go` |
| provider 示例（数据库 / 命名实例） | `internal/app/provider/database.go` |
| HTTP 路由装配 | `internal/adapter/http/router.go` |
| HTTP 服务生命周期 | `internal/adapter/http/service.go` |
| 视图注册期依赖契约 | `internal/adapter/http/views/deps.go` |
| 错误封装 | `internal/pkg/errors/errors.go` |
| 全局环境变量（`ZKI_ERROR_STACK` 等） | `internal/pkg/base/environments.go` |
| 搜索基座与投影 | `internal/pkg/utils/search.go` |
| 生成器入口 | `cmd/template/main.go`、`cmd/template/base.tmpl` |
| 生成配置源 | `internal/adapter/http/views/search.toml` |
| 检查入口 | `scripts/check.sh` |
| CI 串联 | `scripts/ci.sh` |
| 构建与版本注入 | `Makefile` |
