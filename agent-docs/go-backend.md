# Go 后端通用规范

文内「见「X」」指本册同名小节或根 `AGENTS.md`；跨册引用会写明文件名。

## 摘要（先读这一节；足够即止）

- import 三分组：标准库 / 第三方 / 项目内部，组内字母序。
- 命名：导出 PascalCase、构造 `NewXxx`、错误哨兵 `Err*`、标识符后缀全大写 `ID`（Go 字段 / json tag / 前端同名同构）。
- 错误：项目 `errors` 包；第三方错误 `WithStack`；面向用户的业务错误必须走 i18n（`response.DetailContext`）。
- 注释：中文、导出符号与字段必有注释、包注释按目录聚合；只写现状不写沿革；`scripts/check.sh lint` 强制。
- 结构体：`BaseMeta → TimestampMeta → CaptureMeta → AsPacket` 嵌入组合；字段带 GORM/JSON/mapstructure tag；类型与其全部方法写在同一个 `.go` 文件（生成类型的方法放同包 `*_ext.go`）。
- 索引：`uq_/idx_{table}_{columns}`，列顺序与迁移一致（schema 级唯一）。
- 通用：`context.Context` 首参、单方法接口定义在消费方、goroutine 用 `errgroupx`、序列化类型实现 `Valuer`+`Scanner`、默认值用 `defaults` 标签。
- DI：`provider` → `InjectXxx` → `InvokeXxx`，`MustInvoke` 仅启动关键依赖；适配器不得 import provider。
- 配置：`mapstructure` + `default` + 中文 `comment`；部署样例三处同步并由 `scripts/check.sh config` 校验；热更新参数不得在构造期固化。
- CLI：命令树字段即 i18n key；`translate.T`；占位符 `[[.X]]`；长文案 `@相对路径`；长耗时任务需进度条 + 汇总结算表。
- 校验：自定义 tag 只在 `validator.Funcs()` 登记；枚举用 `enum=<类名>`（禁止 `oneof` 白名单）；HTTP 之外用 `Check`；JSON 帧用 `DecodeObject*`；领域 / 存储层不再为枚举入参写 `ParseXxx` 白名单回环。
- 任务载荷：handler 包内私有 `xxxTaskPayload` + `json/default/binding`；游标任务用 `pipeline.DecodeCursorTaskPayload`，直投用 `etl.DecodePayload`；解码失败必须报错，禁止回退默认值。
- 视图层 In/Out 禁止引用模型结构体（模型枚举类型例外，须用具名枚举）；数据经显式 `newXxxOut` 映射。
- 枚举：单一注册点、库里存 value、模型列用类型化枚举、前端只消费后端下发的类与取值；枚举值域不含零值，无值必须用显式成员（如 `none`）。
- 细则见下文各节。

## 细则

### Imports

按带注释标签的块组织，类型导入一律用 `import type`：

```ts
// 第三方
import consola from "consola";

// 插件 / 工具
import { registerPlugins } from "@/plugins";

// 组件
import App from "./App.vue";

// 类型
import type { App } from "vue";
```

### Naming Conventions

| Category                           | Style                                              | Example                                                         |
| ---------------------------------- | -------------------------------------------------- | --------------------------------------------------------------- |
| Exported types/functions           | PascalCase                                         | `JwtAuthenticator`, `GetUser`                                   |
| Unexported functions               | camelCase                                          | `filePath`, `newViperProvider`                                  |
| Constructor functions              | `NewXxx`                                           | `NewJwtAuthenticator`                                           |
| Getter functions                   | `GetXxx`                                           | `GetUser`, `GetTenant`                                          |
| Receiver variables                 | Single lowercase letter of type                    | `(j *JwtAuthenticator)`, `(u *User)`                            |
| Package-level constants/variables  | UpperCamelCase                                     | `AnonymousUsername`, `RateLimiterLogin`, `Prefix`               |
| Package-level error sentinels      | `Err` prefix                                       | `ErrUserNotExist`, `ErrJwtBadToken`                             |
| Package-level zero-value variables | camelCase                                          | `anonymous`                                                     |
| 标识符 `ID` 后缀                   | 全大写 `ID`（Go 字段 / json tag / 前端标识符一致） | `DocumentID`、json `documentID`、前端 `documentID`、`sessionID` |

- **`ID` 后缀前后端一致**：凡是「标识符」语义的字段与变量，后缀一律全大写 `ID`——Go 结构体字段 `DocumentID`、其 json tag `documentID`、前端 TS / 模板标识符 `documentID` 三者同名同构，禁止出现 `documentId` / `docId` 这类小写 `d` 写法（`Id` 仅允许作为外部官方 API 的既有拼写，如 Vue 的 `useId`）。

### Error Handling

- Use project `errors` package（`internal/pkg/errors`，包裹 `github.com/pkg/errors`）：
  - `errors.New(msg)` / `errors.Newf(format, args...)` — 创建错误
  - `errors.WithStack(err)` — 包裹第三方/stdlib 错误（最常见）
  - `errors.Is(err, target)` — 错误链比较
- Sequential error checks use `if-else` cascading style; error 始终是最后一个返回值。
- 面向用户的业务错误详情必须走 i18n：需要展示给用户的拒绝原因（如档位绑定失败）一律经 `response.DetailContext` 构造（`CreateBadQueryError` / `CreateSchedulerTaskError` / `CreateBadBodyMessageError` / `CreateLlmBindingIncompatibleError` 等以 `msgID + args` 传参），键写入 `internal/pkg/translate/locales/{zh-Hans,en}.toml` 的 `[error]` 表并保持中英齐备；禁止把 `errors.New`/`errors.Newf` 产出的英文文案直接作为 `details` 下发（`CreateBadBodyError(err)` 仅用于「原因本身是诊断信息、无需本地化」的场景，如端点不可达、凭据无效）。

```go
if cryptoKey, err := j.cfg.ExtractCryptoKey(j.kd); err != nil {
	return "", CreateAccidentError(err)
} else if tokenStr, err := token.SignedString(cryptoKey); err != nil {
	return "", ErrJwtBadToken
} else {
	return j.appendPrefix(tokenStr), nil
}
```

### Comments

注释一律使用中文，禁止中英双语或纯英文（`// Package`、`// Deprecated:` 等由 Go 工具链识别的固定前缀按语言约定保留英文）；所有导出类型/函数/常量/结构体字段必须有注释，包必须有 `// Package xxx` 文档注释（按目录聚合，见下条检查范围）。

```go
// UserClaims 自定义 JWT 声明结构
// 继承 jwt.RegisteredClaims 标准声明，并添加用户相关字段
type UserClaims struct {
	jwt.RegisteredClaims
	UnionID serializer.HexUUID `json:"unionID"`
}
```

- **强制手段**：注释完备性由自建 analyzer 检查，入口为 `scripts/check.sh lint`（`cmd/commentlint` 驱动 `internal/tooling/lint/commentlint` 的 `analysis.Analyzer`，标准 `go/analysis` 驱动，诊断输出 `文件:行:列: 说明`，发现缺口时退出码 3），提交前与 CI 必跑，禁止只靠人工检查。
- **检查范围**：导出类型 / 函数 / 方法 / 常量 / 变量、导出结构体的字段（**含非导出字段**，字段带 `comment:"` tag 或行尾注释均视为已有注释）、导出接口的方法，以及包注释。
- **包注释按目录聚合**：同目录任一文件带包注释即视为该包已有包注释；被构建约束排除的同目录源文件同样计入（包注释允许落在 `//go:build linux` 这类实现文件中），外部测试包 `xxx_test` 的包注释由主包承载、不单独检查。
- **豁免规则**：包子句前的注释带生成标记（标准 `// Code generated <id> DO NOT EDIT.` 及 `DO NOT EDIT!!!` 等非标准生成头）的文件整体跳过，正文里提到标记不算生成文件；`_test.go` 中 `Test` / `Benchmark` / `Example` / `Fuzz` 前缀函数跳过（测试替身的导出方法与导出类型仍须注释）；内嵌字段、内嵌接口与多名字声明中「部分导出」的字段（如 `A, b string`）不检查。
- **口径与实现的单一来源**：检查口径的权威实现是 `internal/tooling/lint/commentlint/analyzer.go`，其行为契约由 `analyzer_test.go` 的 `analysistest` 用例（`testdata/src/`）锁定；新增/调整豁免规则必须同时改实现、测试用例与本条目。
- **只写现状，不写沿革**：注释与文档只描述**当前**的设计、契约、不变量与「为什么这样」，禁止出现「曾经 / 原先 / 此前 / 已删除 / 已迁移到 / 不再支持 / 不再有 X 字段」这类讲述历史的句子，也不为已不存在的字段或能力保留解释性说明（如「v4 列恒为空，因为 p 行不再有 eft 列」）。判定口径：**删掉该句后若不丢失任何可执行约束或现行语义，就删除**；若历史对比是唯一说得清的方式，说明缺少正向描述，应补齐正向描述而不是保留沿革。唯一允许的三类保留：描述运行期行为的「不再」（如「停用后旧令牌不再放行」）、约束后续改动的否定规则（如「不得在 p 行引入否定授权」）、迁移脚本中对存量数据的处理说明。
- **沿革约束的适用面**：Go / 前端 / SQL 注释、`AGENTS.md`、`docs/curated`，以及 `docs/generated` 与 RAG 快照的**源**——改完注释须重跑 `zki create docs` 与 `cmd/docsnap` 重新生成，禁止直接改生成物。该条属人工评审项：`commentlint` 只校验注释是否存在，不校验内容口径。

### Struct Organization

- 用结构体嵌入实现组合：`BaseMeta` → `TimestampMeta` → `CaptureMeta` → `AsPacket`
- 字段按逻辑分组，组间空行分隔；字段须带相应的 GORM/JSON/mapstructure tag
- **类型与方法同文件**：同一包内，命名类型的全部方法（含私有方法）必须与其类型定义声明在同一个 `.go` 文件。禁止把方法写到其他文件，也禁止按关注点把同一类型的方法拆到多个文件——需要按关注点组织时，用同文件内的区块注释，或把能力拆成独立类型。
- **避免碎片文件**：同一文件内的类型与其配套的私有辅助、支撑载体就近聚合；只剩一个结构体或一两个私有函数的独立文件应并入同包语义相邻的文件，不新开只有十几行的文件。
- **生成代码例外**：类型由代码生成（`*.pb.go` 等 `DO NOT EDIT` 文件）时，其方法放同包 `*_ext.go`，不得改动生成文件。
- **模型表名就近**：`TableName()` 属于模型类型自身，写在定义该模型的 `.go` 文件内（紧随类型声明），不另设集中登记文件；方法体保持单一 `return "字面量"` 形式，供文档生成按 AST 解析表名。

### Database Index Naming

Composite indexes / unique constraints use `uq`/`idx` prefix:

| Index type                | Format                           | Example                                 |
| ------------------------- | -------------------------------- | --------------------------------------- |
| Unique index / constraint | `uq_{table}_{column1}_{column2}` | `uq_capturers_tenant_name_name_version` |
| Regular index             | `idx_{table}_{column}`           | `idx_tag_rule_versions_rule_id`         |

- PostgreSQL 中索引名 schema 级唯一，必须带表名，否则跨表同名索引报 `relation already exists`
- 列顺序必须与 SQL migration 定义一致；GORM 组合索引列按结构体字段声明顺序生成，字段顺序须对齐（如 `uq_tag_rules_tenant_name_model_name` 要求 `TenantName` 先于 `Model` 先于 `Name`）
- 同时适用于 `internal/migrations` SQL 与 `internal/models` 中 GORM `uniqueIndex` / `index` tag

### General Go Rules

- `context.Context` 始终是第一个参数
- 函数类型别名用于行为契约：`type LiveFunc = func(ctx context.Context, task *Task) error`
- 单方法接口定义在使用方（consumer side）
- goroutine 生命周期用 `errgroupx`（`internal/pkg/errgroupx`，errgroup 扩展，错误带 `goroutine#N` 溯源）
- 自定义序列化类型实现 `driver.Valuer` + `sql.Scanner`
- 能推断时不写显式类型参数：`etl.NewPipeline(extract, ...)` 而非 `etl.NewPipeline[any](extract, ...)`
- 配置结构体的默认值必须依赖 `github.com/creasty/defaults` 的 `default` tag，并在**反序列化前**调用 `defaults.Set(&cfg)` 填充，再由实际传入数据（如 JSON 解码）覆盖，缺省字段保持默认值；禁止用 if-else 手写默认值分支（如 `if port == 0 { port = 6379 }`）。该规则同样适用于不含 Viper 绑定、仅经 JSON 反序列化的配置结构体。

### Dependency Injection

`samber/do/v2` 固定三层模式：私有 provider 工厂 → `InjectXxx` → `InvokeXxx`；`MustInvokeXxx`（panic 版）仅用于启动关键依赖。

```go
// 第一层：私有 provider 工厂
func newViperProvider() do.Provider[*viper.Viper] { ... }

// 第二层：注入函数
func InjectViper(i do.Injector) { do.Provide(i, newViperProvider()) }

// 第三层：带错误的调用
func InvokeViper(i do.Injector) (*viper.Viper, error) { ... }

// 第三层b：panic 版调用（仅用于启动关键依赖）
func MustInvokeViper(i do.Injector) *viper.Viper { ... }
```

所有 provider 位于 `internal/app/provider/`，统一在 `root.go` 的 `PersistentPreRunE` 注入。

### Configuration

- Viper 绑定用 `mapstructure` tag；默认值用 `default` tag（`github.com/creasty/defaults`）
- `comment` tag 必须用中文书写，作为 `describe config`（`DescribeConfig`）渲染的唯一事实来源；可选英文翻译加在 `internal/pkg/translate/locales/en.toml` 的 `config.<path>`（如 `[config.i18n.rootPath]`），未命中回退中文
- 类型安全提取：`config.ExtractConfig[T]()`；配置前缀常量 `Prefix = "capture"`（`internal/adapter/capture/config.go`）
- **部署配置样例单一事实源**：`deploys/binary/config.example.toml`、`deploys/compose/config.example.toml` 与 Helm Chart 的 `templates/_helpers.tpl` 必须与 `zki create default-config` 的字段集合、层级和标量类型保持一致（取值可随部署形态不同）；新增或重命名配置字段时必须同步三处，并由 `scripts/check.sh config` 校验（缺失、多余、类型不一致及无法映射的 `ZKI_*` 覆盖键都会失败）
- **运行时参数不得固化**：`agent_params` 等可热更新参数必须注入读取器 / 回调并按次读取当前快照（如 `Runtime.Params().Get().Retrieval.TopK`）；禁止在构造期保存 `*config.Params` 或解析后的值，否则长生命周期 worker 在参数热更新后仍使用启动期旧值。

### CLI (Cobra)

- 命令树字段即翻译键本身：所有命令的 `Short`/`Long`/`Example` 与 flag usage **必须**写成 i18n key（`cmd.<path>.short|long|example`、`flag.<path>.<name>`），禁止在代码中硬编码任何语言的字面量文案；`Use` 字段保持命令名/语法不变
- 翻译统一接入 go-i18n（`internal/pkg/translate`）：运行文案用 `cli.<topic>` 键；代码中一律调用 `translate.T(key, data)`（缺失时返回 key 本身），禁止自定义带 fallback 的翻译辅助函数
- go-i18n 数据定界符约定：translate 层全局注入 `[[ / ]]` 定界符（`localize.go` 的 `dataDelimParser`），普通翻译消息的数据占位符统一写作 `[[.X]]`；`{{ }}` 仅用于 text/template 渲染的 notify.* 模板正文（其源串不含 `[[`，go-i18n fast-path 原样透出）。新增带数据占位的翻译文案必须用 `[[.X]]`，勿用 `{{.X}}`
- 回退语言固定为 `zh-Hans`：`locales/zh-Hans.toml` 必须覆盖全部 cmd._/flag._/cli.* 键；`locales/en.toml` 维护英文翻译，未命中时经 go-i18n 回退到 zh-Hans；两个文件都缺失时返回 key 本身
- 键完整性由 `internal/cmd/i18n_test.go` 的 `TestCommandTreeKeysComplete` 兜底：遍历命令树断言每个 Short/Long/Example/flag usage 在 zh-Hans 下可解析（解析结果不等于 key），新增命令/标志必须同步补翻译文件
- 跳过依赖注入的命令（标注 `annotationSkipInjectorInit`，或覆盖 `PersistentPreRunE` 旁路的 bootstrap 命令）统一经 `internal/cmd/viper.go` 的 `newFlagViper` 读取参数：只 `BindPFlags`、不读取配置文件，取值优先级为「显式 flag > `ZKI_*` 环境变量 > flag 默认值」；禁止直接 `cmd.Flags().GetXxx`
- 环境变量键统一为 `ZKI_` + 参数键，`.` 与 `-` 均映射为 `_`（`--data-dir` → `ZKI_DATA_DIR`、`--no-download` → `ZKI_NO_DOWNLOAD`、`--prepare-only` → `ZKI_PREPARE_ONLY`）；完整 viper（`config.NewViper`）与轻量 viper（`newFlagViper`）使用同一映射规则，完整 viper 额外叠加配置文件层（flag / 环境变量 > 配置文件 > 默认值）
- 迁移后的行为变化：`create default-config` 新增 `ZKI_OUTPUT` / `ZKI_FORCE` 覆盖，`create docs` 新增 `ZKI_CHECK`，`benchmark capture` / `chunking offline` / `chunking online` 新增对应 `ZKI_*`（如 `ZKI_WIRE`、`ZKI_LEVEL`、`ZKI_MODE`、`ZKI_DATASET`、`ZKI_SCALE`、`ZKI_PREPARE_ONLY`）；显式 flag 恒优先，无环境变量时回落 flag 默认值；轻量 viper 不读配置文件，同名顶层配置键不会影响这些命令
- `prompt:"..."` 标签提示由 `internal/pkg/cliinput` 按 `cli.input.prompt.<StructName>.<FieldName>` 经 `internal/pkg/translate` 的 `T` 函数翻译，中文文案维护在 `locales/zh-Hans.toml`、英文在 `en.toml`；cliinput 内部固定键为 `cli.input.prompt.confirm-suffix` / `cli.input.prompt.comma-separated-suffix` / `cli.input.mismatch`（前缀常量 `CliI18nPrefix`）
- 语言切换：环境变量 `ZKI_LANG`（`en` / `zh-Hans`，默认 `zh-Hans`），统一由 `internal/pkg/base/environments.go` 的 `GlobalEnv.Lang`（`GlobalPrefix` 为 `zki` + `split_words:"true"` 映射为 `ZKI_LANG`）提供，CLI 经 `base.Env.Lang` 读取
- 翻译入口 `internal/cmd/i18n.go`：命令树本地化在 `Execute()` 的 `localizeCmdTree()`（将字段值作为 key 经 `translate.T` 就地替换）
- 覆盖 cobra 内置英文命令：`internal/cmd/help.go`（中文 help）、`internal/cmd/completion.go`（中文 completion），根命令 `init()` 中 `RootCmd.SetHelpCommand(helpCmd)` 注册
- `--help` 不触发 `PersistentPreRunE`，故语言切换必须放在 `Execute()` 入口的 `localizeCmdTree()` 中
- **长文案走外部文件引用**：locale TOML 中长文本（尤其 HTML 邮件正文）写作 `key = "@相对路径"`，由 `internal/pkg/translate/bundle.go` 的 `resolveExternalLocales` 在解析前就地展开为同目录文件内容；内置（`//go:embed locales`，须递归以含 `locales/emails/*.html`）与磁盘两来源统一经 `fs.FS` 处理，改模板只编辑外部文件、无需改 TOML
- **长耗时 LLM 任务的进度与汇总**：CLI 中会调用 LLM（尤其是 embedding）的长耗时任务，必须提供「运行期实时进度条 + 结束后明细汇总表」：进度条展示已完成/总数、百分比、处理速度与预计剩余时间；结束后以表格逐条展示条目、动作、耗时、输入 token、输出 token，并附合计行
- **表头与空任务**：任务开始时一次性打印目标租户、使用的模型名与待处理总数；待处理总数为 0 时不创建进度条，改为打印「内容已是最新，无需处理」
- **上报契约**：进度与用量经可选上报接口（`internal/domain/ai/contract` 的 `SyncReporter`）注入；应用运行期（HTTP 视图层、worker）传 nil，保持零输出、零行为变化——进度输出只属于 CLI
- **用量降级**：embedding 供应商未返回 usage 时，token 列以 `-` 展示，绝不因此报错或中断
- **用量来源**：token 用量经上下文级 eino 回调（`callbacks.InitCallbacks`）采集，禁止改动进程级全局回调（`callbacks.InitCallbackHandlers` / `AppendGlobalHandlers`）
- **同步进度文案 i18n**：相关运行文案统一走 `translate.T`，键归属 `cli.sync.progress.*`，`zh-Hans.toml` 必备、`en.toml` 同步维护，数据占位统一 `[[.X]]`

### Protobuf

- `proto3`，文件在 `api/`；包名 `{service}.v1`；枚举值 UPPER_CASE（`CREATED` 等）；注释用 `///`；生成代码输出到 `internal/pkg/protobuf/`

### 字段校验标签（validator 自定义 tag）

- **单一登记点**：全部自定义校验规则的 tag → 校验函数登记表唯一维护在 `internal/pkg/validator` 的 `Funcs()`，`internal/app/provider/validator.go` 与各测试 setup（`views/base_test.go`、`views/*/testmain_test.go`、`views/*/setup_i18n_test.go`）一律经 `validator.Funcs()` 取用，禁止任何调用方重复抄写 tag 清单（漏抄会让该 tag 在对应场景下被判为未注册规则，表现为绑定失败而非编译错误）。
- **能力扩展范式**：新增规则一律「`TagXxx` 常量 + `IsValidXxx(string) bool` 谓词 + `ValidateXxx(fl validator.FieldLevel) bool` 适配器」，在 `Funcs()` 登记，并在中英文 locale（`internal/pkg/translate/locales/zh-Hans.toml` / `en.toml`）的 `[validator]` 段补 `validator.<tag>` 文案（缺失即 `MustLocalizeMessage` panic）。
- **通用字段级 tag（禁止就地实现同等能力）**：
  - `enum=<枚举类名>`：取值必须命中 `internal/pkg/enum` 注册表中该类的某个 **value**（按 value 严格匹配，不接受 key）；类名未注册属编程缺陷，直接 panic。
  - `httpUrl`：绝对 `http` / `https` 地址（scheme 与 host 均非空）；可选时配 `omitempty`。
  - `jsonObject`：所有取值均为字符串的 JSON 对象文本（字面量 `null`、数组、非字符串取值一律不合法）；可选时配 `omitempty`。
  - `trimmed`：字符串首尾无空白。后端**只判定、不静默裁剪**——裁剪会让前端提交原值与实际落库值不一致；由此前端对同名单行输入必须 trim，文本域（`v-textarea`）豁免（见「String Input Trimming 字符串输入去空白」）。
- **就地校验禁令**：视图层 In 结构体的字段合法性**一律由绑定标签表达**，禁止书写 `normalizeXxx` / `parseXxx` 这类仅做 trim、枚举白名单、URL 或 JSON 形态判断的私有方法；处理器只做「绑定 → 业务约束（唯一性、存在性等）→ 落库」。数据层解码（如密文列解出的 JSON 文本转 `map[string]string`）不属于校验，保留在处理器内。
- **枚举取值一律经 `enum=<类名>` 绑定，禁止就地书写取值白名单**：取值空间已注册为枚举类的字段，其校验必须写作 `enum=<类名>`；**禁止**写作 `oneof=<值1> <值2> ...` 这类就地枚举白名单——白名单一旦落在用法处即与枚举注册表形成第二份取值事实，注册表新增取值时不会同步（例如把 `agentKind` 写成 `oneof=knowledge rego` 会漏掉注册表里的 `general`）。本约束同样覆盖 `search.toml` 为生成过滤项声明的 `binding`（写作 `binding = "enum=<类名>"`），因生成的 `FilterByItem` 同为视图层字段校验的载体；非枚举的内部固定取值（分页档位、排序字段名、过滤动作符等，如 `oneof=eq`、`oneof=10 20 50 100`）不受此限。
- **条件必填**：同一 In 结构体存在多种用法时（如「带 id 时其余字段被忽略」），用 `required_if=<字段> <值>` + `omitempty` 表达条件必填，而非无条件的 `required`。
- **分层校验职责**：形状校验（必填 / 长度 / 范围 / 格式 / 枚举 / 条件必填）只在进入边界的结构体上用 `binding` 声明并执行一次；业务不变量（唯一性、存在性、租户归属、状态迁移）留在领域 / 服务层用哨兵错误表达；nil 依赖等编程前置条件属于内部错误，不得映射为字段校验错误。
- **领域层不重复枚举白名单校验**：枚举取值合法性由进入边界一次校验到位（视图层 `enum=<类名>`、配置读取层解码即校验），合法值写入后不会在库内变成非法值；因此领域 / 存储层**禁止**为枚举入参再写 `ParseXxx` 之类的取值回环校验，也不得以此包装缺省值（缺省值写 `defaults` 标签或调用点显式赋值）。仅「LLM 输出、外部接口原始文本」等真正不可信来源需要校验视图，校验落点仍在消费边界而非领域存储层。
- **契约类型单一事实源**：HTTP In 在视图层，worker 载荷在 handler 包，LLM 协议在拥有该协议的 AI 功能包，配置在配置结构体；`internal/models` 模型不携带 `binding` 标签。同一领域操作被多入口调用时，规则收敛到共享输入契约，禁止各入口复制规则。
- **校验视图（validation view）**：模型类型、共享协议类型、`map[string]json.RawMessage`、`json.RawMessage`、LLM 原始文本等无法携带标签的公开类型，在其消费边界定义私有 `xxxRule` / `xxxView` 结构体，装载数据后经 `validator.Check` 校验再映射回目标类型；禁止在调用点堆砌空值 / 长度 / 枚举 / URL / JSON 形态的 if 分支。
- **统一校验入口**：HTTP 之外的 worker / CLI / LLM 输出 / 自由形状数据一律经 `internal/pkg/validator` 的 `Check` / `CheckPartial`，不得直接调用 `validator.Validate.Struct`；`Check` 返回未包装的 `validator.ValidationErrors`，HTTP 层 `CreateBadBodyError` 仍可直接类型断言并本地化；模型 / 任务的纠错摘要统一经 `Describe`。
- **JSON 协议帧统一解析**：模型输出的裸 JSON 对象一律经 `DecodeObject`（严格拒绝代码围栏与前后缀文字）或 `DecodeObjectLenient`（容忍单层代码围栏）；禁止各包自写 `HasPrefix("{")` / `stripJSONFence`。可选对象与可选任意 JSON 值的「空串 / 空白 / null 视为未提供」语义统一经 `DecodeOptionalObject` / `DecodeOptionalValue`，禁止各包重复书写空值与 null 判断。顺序固定为「帧解析 → 结构体形状校验 → 业务处理」。
- **动态 schema**：规则依赖运行期 schema 时，复用 `validator` 导出的纯谓词（如 `IsValidJSONTypedValue`、`IsValidEnum`）或专用校验视图，禁止在业务包重复 `switch` / 取值白名单。
- **静态守卫**：`internal/pkg/validator` 的 AST 守卫测试扫描 `internal/` 全部 `binding` 标签，未登记且非内置的 tag 直接失败；同一包另以 AST 守卫禁止 `internal/pkg/validator/json.go` 之外自行用 `strings.HasPrefix("{")` / `HasSuffix("}")` / `TrimSuffix("```")` 判断 JSON 帧。新增自定义 tag 仍须在 `Funcs()` 登记并补中英文 locale。
- **执行一次**：下游只消费「已校验类型」，不得重复实现同一形状规则；类型注释标注「字段已由调用边界校验」。

### 任务载荷（asynq task payload）

- **结构体唯一事实源**：每个任务在 consumer handler 包内声明私有 `xxxTaskPayload`，字段同时带 `json`（载荷键）、`default`（默认值）与 `binding`（形状校验）标签；禁止用包内常量充当默认值，禁止在消费处手工 `payload["key"]`、类型断言或 `time.ParseDuration` 解析。
- **统一解码入口**：游标任务（携带 `triggerAt` 的 cron / interval 任务）一律经 `pipeline.DecodeCursorTaskPayload[T]`；直投任务（notify / mail / knowledge / pcap 等）一律经 `etl.DecodePayload[T]`。两者固定按「`defaults.Set` → JSON 覆盖 → `validator.Check`」执行，调用方只消费已校验类型。
- **必填与范围**：必填字段写 `binding:"required"`，正数 / 范围写 `gt=0` / `min` / `max`，枚举写 `enum=<类名>`；游标任务的 `triggerAt` 由解码器统一校验，消费方不得再手写零值判断，仅需 `triggerAt` 的任务使用 `pipeline.NoPayload`。
- **失败语义**：解码或校验失败必须返回错误交给调度重试与告警；禁止静默回退默认值——回退会把配置错误伪装成正常执行（例如 0 保留期的清理任务会误删全部数据）。
- **配置同步**：新增或修改载荷参数时，同步更新 `internal/cmd/default_config.go` 的任务 `Payload` 与 `deploys/*/config.example.toml`；默认值只写在结构体 `default` 标签，配置文件只写覆盖值。

### View Layer In/Out Decoupling 视图层解耦强约束

- 强约束：视图层（`internal/adapter/http/views`）的 In/Out 结构体**禁止直接引用模型层**（`internal/models` 下的 `core` / `network` / `tag`）的结构体 —— 不得通过结构体嵌入（struct embedding）引用，不得作为字段类型引用；即使两个结构体字段完全相同，也必须独立定义。
- 允许出现在 In/Out 结构体字段中的类型：基本类型、标准库类型（如 `time.Time`）、第三方类型（gopacket/layers、`gorm.io/datatypes.JSON` 等）、`internal/pkg` 共享类型（`serializer.*`、`utils.BaseTotalOut` 等）、视图层自定义类型（如 `TcpOptionOut` / `LayerInfoOut`），以及**模型层枚举类型**（非结构体，如 `models.TaggableModelKey`）——语义属于某枚举类的字段必须使用其具名类型（见「枚举统一注册表 · 视图层 In/Out 的枚举字段」）。
- 模型层专属类型（`network.LayerLevel` / `network.TCPOptions` / `network.LayerStack` 等）同样不得出现在 In/Out 结构体字段中，一律用视图层等价类型替换（如 `uint8`、`[]TcpOptionOut`、`[]LayerInfoOut`）。
- 数据流：处理器以模型查询数据库，再经显式映射函数（`newXxxOut`，入参为模型指针）逐字段转换为独立 Out；JSON 字段名（json tag）须与映射来源字段保持一致，避免破坏前端契约。
- **`internal/domain/ai` 的 JSON 协议载体类型豁免**：上述禁令只约束**模型层**（`internal/models`）。`internal/domain/ai` 中**声明了 json tag、且被设计为 JSON 协议载体**的结构体类型（线形态的唯一权威定义，同时充当 SSE 事件载荷、加密列 JSON 形状与 API 出参三处契约）**允许**直接作为 In/Out 字段类型——镜像它们只会产生必须与线载荷逐字节一致的平行结构体，与「单一事实来源」及「实时流与刷新渲染一致」两条约束相冲突，故显式豁免并登记先例：`retrieval.RetrievalResult`（`AgentMessageItemOut.citations`）、`contract.QuestionnaireQuestion` / `contract.QuestionnaireAnswer`（`AgentQuestionnaireOut.questions` / `.answers`）、`knowledge.DryRunResult`（`DryRunOut` 类型别名）。反之，`internal/domain/ai` 中的**值类型别名**（如 `contract.AuditLevel` / `contract.ToolExecOwner`）与**基础类型别名**（如 `contract.BusinessData`）与模型层枚举同构、无协议载体语义，一律镜像为视图层等价类型（`string` / `map[string]any`），不得直通。
- 例外：**局部匿名扫描容器**（`var rows []struct { network.Xxx; utils.BaseTotalOut }`）仅作 GORM 扫描用途，不属于 In/Out 结构体，允许内嵌模型，沿用 notification 模块既有模式。

### 枚举统一注册表（enum 注册表 / search-generate 规范）

- **单一数据来源**：所有枚举值统一注册进 `internal/pkg/enum` 注册表（`enum.Register(enum.Type{Name, Entries})` 或 `enum.RegisterSource(name, entriesSource)`，条目 `enum.Entry{Key, Value}`），每个枚举类（类名如 `channelType`、`httpMethod`）有且仅有一个注册点，类内 key 互斥唯一、value 互斥唯一。数据库内存储该字段枚举值时一律存 **value**（不可存 key）。被模型列存储的枚举类，GORM 字段必须使用类型化枚举（如 `models.IdentificationDomain`），禁止裸 `string`；视图层 In/Out 同样使用归属包的具名枚举类型（见本节「视图层 In/Out 的枚举字段」）。
- **零值禁用与 `none` 成员**：枚举取值必须是枚举类成员，零值（空串 / 0）不得承载「无值 / 未决 / 无子状态 / 无挂起」等语义。需要表达无值的枚举类必须登记显式成员 `none`（置于取值序列首位），并在中英 `zh-Hans.toml` / `en.toml` 补齐 `enum.<类名>.none`（缺失由 `views/enum_i18n_test.go` 兜底）。派生 / 归一函数（如 `pausedSubstateOf`、`normalizePendingSubstate`）显式识别 `none` 而不是空串；持久化列以 `not null` + 枚举缺省值（如 `phase VARCHAR(16) NOT NULL DEFAULT 'none'`、`message_kind ... DEFAULT 'chat'`）在库侧保证非空，且每个枚举列必须显式声明 `CHECK (col <> '')`（PostgreSQL 与本项目 ClickHouse 裸表均如此，后者写作 `CONSTRAINT ck_<表>_<列>_not_empty CHECK <列> != ''`）；禁止 `DEFAULT ''`，确实需要「未设置」语义时用 `none` 枚举成员作缺省值。读写路径不得再以零值判空兜底——出现判空兜底即说明列约束缺失，应补约束而不是补代码。JSON 线载荷中的枚举字段一律由构造方显式赋值，不用 `omitempty` 让字段缺省兼作「无值」——`err` / `delta` / `summary` 这类自由文本字段的 `omitempty` 不受此约束。仅「未设置 = 继承上层默认」的覆盖型配置字段（如 `AgentSession.TargetModel`、`ChatInput.Thinking`）允许零值，且须在字段注释与归一函数中写明。视图层 In 的枚举字段缺省一律由 `default:` 标签 + 绑定前 `defaults.Set` 给出（如 `Source ... default:"manual" binding:"enum=identificationFeedbackSource"`），handler 内禁止把绑定的空值改写成默认值——显式空串应直接由 `enum=<类名>` 拒绝（不要再写 `omitempty,enum=`）。先例：`agentRunPhase` / `agentInteractionSubstate` / `evalStageStatus` / `llmSlot` / `identificationRelatedModel` / `identificationTargetModel` 的 `none` 成员。
- **声明与注册的落点**：`internal/models` 各子包（core / api / tag / network / ai）的枚举类型与取值常量统一声明在 `internal/models/enum.go`，唯一注册点仍留在**取值空间的归属子包**的 `init()`；`internal/models` 之外的枚举（pkg、domain 域包）仍按「取值空间的归属包」就地声明并注册。声明形态两类：
  - 取值空间固定的枚举：取值类型、类型化取值常量、按条目顺序组织的取值序列与 `enum.Register` 统一集中在 `internal/models/enum.go`（模型层）或该枚举取值空间的归属包内（pkg / domain 域包），模型层子包不再保留任何枚举声明或注册，非模型包在自家 `init()` 经 `enum.EntriesOf` + `enum.Register` 在注册时快照条目；若包内已有该取值空间的常量/清单（如 `base.SupportLanguages`、`base.ScopeSystem`、`vtab.redisKind*`），则**直接复用**为条目来源，不重复声明取值。当前枚举注册点：`language` / `templateScope` / `metricUnit` → `internal/pkg/base`；`httpMethod` / `httpVersion` → `internal/models/network`；`notificationSource` / `notificationRecordStatus` / `identificationDomain` / `identificationVerdict` / `identificationFeedbackSource` / `identificationMetricLayer` / `identificationMetricRollupStatus` → `internal/models/core`；`tagAlertStatus` → `internal/models/tag`；`datasourceStruct` → `internal/pkg/sqlitevtab/vtab`；`llmModelKind` / `llmAPIMode` / `chunkUnitKind` → `internal/pkg/llm`；`llmSlot`（取值空间 `Slot` / `AllSlots`）→ `internal/models/ai`；`llmToolSource` → `internal/models/ai`；`agentKind` / `agentRunStatus` / `memoryKind` / `memoryStatus` → `internal/models/ai`；`mcpTransport` → `internal/models/ai`；`evalStage` / `evalStageStatus` → `internal/domain/ai/contract`；`diagnosisCategory` → `internal/domain/ai/knowledge`；`identificationStage` / `identificationOutcome` / `identificationMetricKey` → `internal/domain/metrics`。模型层枚举的类型、取值、取值序列与注册均在 `internal/models/enum.go` 一处，子包不得重复声明或注册；`internal/models` 之外的枚举仍与它的取值空间同包，跨层共用类由消费方 import 归属包引用其常量。
  - 业务注册表来源（channelType / notificationEvent / datasourceType / tagRuleModel / tagEventDimension）：值空间随业务注册表在代码内固定，由**所属业务包**（message / notify / vtab / tagengine）经 `enum.RegisterSource(类名, func() []enum.Entry)` 声明条目来源——条目不在注册时快照，而在每次读取（`Get` / `List`）时从业务注册表实时派生，避免包内多 `init()` 的文件顺序影响条目完整性；与 `/channel/types`、`/template/events`、`/datasource/types`、tagengine 注册表共用单一来源。视图层不再组装任何枚举类。
- **归属判据是取值空间的拥有者，而非存储位置**：_被模型列存储 ≠ 归 model_。取值空间仅作为某个模型列的值域存在时，归该模型包（类型与取值声明在 `internal/models/enum.go`，注册在对应子包，如 `knowledgeDocStatus` → `internal/models/ai`、`notificationRecordStatus` → `internal/models/core`、`tagAlertStatus` → `internal/models/tag`）；若该词汇由某个非 model 子系统定义或使用（如 `documentFormat` 由 `internal/pkg/docconv` 的 `Format` 定义），则归该子系统所属包，**不得**因「存在同名模型列」而迁入 model——后者会迫使 `internal/pkg` 反向依赖 `models`，或就地重复声明常量造成定义漂移；被模型列存储且需要参与模型字段类型化的跨层共用词汇，其类型与取值声明在 `internal/models/enum.go`、注册归模型子包（如 `mcpTransport` → `internal/models/ai`，领域侧建连逻辑 import `models.Transport`），避免 models 反向依赖 domain。编排层（`internal/adapter/worker`、`internal/adapter/http`）不设枚举注册点：记录的生命周期状态是持久化行的值域，归其模型包，驱动状态迁移的 handler/view 只是消费方。
- **字段与枚举类绑定**：`search.toml` `[[enums]]` 仅作「结构体类型 + 字段 JSON 名 → 枚举类名」绑定引用（`type` / `field` / `set`），`search-generate` 生成进视图层 `enum_bindings.go` 的 `enumBindings`（绑定视图层结构体字段名，属视图层关注点），meta.go 反射输出 `FieldMeta.EnumType`；运行时字段（如 `NotificationTemplateCreateIn.event`）经 `views.AddEnumBinding(typeName, field, className)`（`enum_registry.go`）在模块 `init()` 补充。`set` 类名仅为引用，不携带可选项——可选项唯一来源是 enum 注册表。
- **i18n label 键**：统一前缀 `enum.<类名>.<key>`（如 `enum.notificationEvent.tag_event_record`、`enum.httpMethod.GET`），只允许经 **key** 翻译 label，禁止经 value 翻译；中英文 `zh-Hans.toml` / `en.toml` 结构一一对应，新增枚举条目（含注册表来源的新渠道/事件）必须同步补两语言键，未命中回退显示 key 本身。**禁止**任何 `model.*.option.*` 平铺或分组键。键完整性由 `internal/adapter/http/views/enum_i18n_test.go` 的 `TestEnumClassesHaveBilingualLabels` 兜底：遍历 `enum.List()` 断言每个类每个条目的 label 键在每种支持语言下均可解析（解析结果不等于 key），新增枚举类/条目必须同步补两语言翻译文件。
- **统一枚举接口**：`POST /admin/enum/get`（按 `{type, lang}` 返回单类条目）与 `POST /admin/enum/list`（按 `lang` 返回全量类条目），出参条目均为 `{key, value, label}`，label 跟随请求语言。前端按（枚举类, 语言）组合缓存（`stores/enums.ts`），仅后端进程重启才可能更新，页面间不重复请求。
- **前端消费契约**：类名常量集中在 `utils/enums.ts` 的 `EnumClass`；`enumFieldTypeOfMeta` 从 meta `bodyOutput` 取字段 `enumType`，`ensureEnum` / `enumEntriesOf` / `enumLabelOf`（value/key 双解析优先 value）/ `enumOptionsOf` 统一经枚举 store；表头/筛选（SearchTable.vue、AdaptiveCell.vue）与页面下拉一律按 `enumType` 定位枚举类，禁止手工维护选项字面量。通知模板 `t` 函数类感知：`t "<类名>" <key|value>` 优先按 value 匹配再按 key 匹配，经 `enum.<类名>.<key>` 渲染 label。
- **模型键分层（ModelKey / 子集枚举类）**：`models.ModelKey` 是**全局模型键**，取值为 `internal/models` 各子包全部数据库结构体（以 `TableName()` 为判据）的完整类型键（`pkgpath.TypeName`），常量名为 `ModelKey` + 结构体类型名，注册为枚举类 `modelKey`（Key 取 `models.DisplayKey` 短展示键、Value 为完整类型键）；它只回答「这是哪个模型」，**不作为任何模型列的列类型**。某处允许哪些模型由**子集类型**表达（`models.TaggableModelKey` / `models.IdentificationRelatedModelKey` / `models.IdentificationTargetModelKey` 等，取值由全局常量转换得出、字面量只有一份），每个子集各自注册枚举类（`tagRuleModel` / `identificationRelatedModel` / `identificationTargetModel`），模型列与视图入参一律使用子集类型并以 `enum=<子集类>` 绑定校验。新增数据库结构体必须同步 `internal/models/enum.go` 的模型键常量与 `enum.modelKey.<key>` 双语文案，一致性由 `internal/models/model_key_test.go` 的 AST 守卫测试（常量名 / 常量值 / 子集与 tagengine 注册表）兜底；会话缺省档位字段 `AgentSession.TargetModel`（`models.Slot`）与模型键无关，勿混用。
- **目标模型枚举（tagRuleModel）**：Key 为 `models.DisplayKey` 推导的短展示键（camelCase，如 `httpTransport`），Value 为完整类型键（数据库存储语义，驱动 `WHERE model = ?` 匹配 tag_summings）；`TagEventRecordHit.Model` 落库存**完整类型键（value）**（`toEventHit` 直存 `hit.Model`、不做 value→key 预转换，与 `TagRule.Model` / `TagSumming.Model` / `TagEventCondition.Model` 一致），展示 label 由消费方经 `tagRuleModel` 枚举类按 `enum.tagRuleModel.<短展示键>` 推导，通知模板 `t "tagRuleModel" .Model` 与展示经同一枚举类收敛；`TagEventRecordHitRecordsIn.Model` 已是 `models.TaggableModelKey`，模型分发直接与 `models.TaggableModelKeyHttpTransport` 等子集常量比对，不做短键归一。识别反馈的相关主体模型（含 `tag.TagEventRecord`，**不属于**可打标模型）经枚举类 `identificationRelatedModel` 收敛，目标主体模型（`tag.TagRule` / `tag.TagEventRule` / `api.HttpApiMeta`，**均不属于**可打标模型）经枚举类 `identificationTargetModel` 收敛且由识别域唯一推导（入参不提交），两者都不得复用 `tagRuleModel`。禁止 snake_case 与完整类型键作为展示键双写。
- **视图层 In/Out 的枚举字段**：语义属于某个枚举类的字段必须声明为归属包的**具名枚举类型**（如 `models.TaggableModelKey`、`models.IdentificationTargetModelKey`、`message.ChannelType`、`hotsync.Scope`、`models.LayerLevel`、`base.TemplateScope`），禁止用 `string` / `int64` 裸类型承载取值空间；由注册表派生的枚举类同样必须提供具名类型（`jobs.TaskType` / `pipeline.TaskState` / `auth.Domain`），数值枚举不得只留 `type X = int64` 别名（`models.NodeType` / `models.ValueType` 为定义类型并持有取值常量 `models.NodeTypeRoot` / `models.ValueTypeFix` 等，领域层直接引用这些常量，不再重复声明 `N_*` / `V_*` 别名，常量保持无类型以免与 int64 列比较时逐处转换）。基础类型只允许出现在 DB 扫描 / asynq 原始值 / 请求绑定等边界，由边界处显式转换进入枚举类型；字段类型化后不得再用 `string(x)` 中转。视图包以编译期断言守卫字段类型（如 `var _ models.TaggableModelKey = TagRuleListOut{}.Model`），回退为基础类型即编译失败；新增类型与枚举条目的一致性由各归属包测试（`base` / `jobs` / `pipeline` / `auth`）兜底。
- **前端禁止声明枚举字面量**：枚举的取值集合、默认值与展示文案**一律由后端接口返回**，前端不得在任何文件中书写枚举取值数组或取值常量——包括 `const SLOT_ORDER = ["flash", "standard", "advanced", "embedding"]`（取值集合）与 `const DEFAULT_SLOT = "standard"`（默认值）这类形式。理由：字面量一旦落在前端就会与后端注册表/参数配置漂移。取值集合与默认值经接口下发（搜索类走 `enumType` / 参数类走 `options` + `enumType` / 状态类走 `defaultSlot` 等），选项文案经 `enum.<类名>.<key>` 渲染，需要固定展示顺序时以接口返回顺序为准，前端不自行排序。
- **参数注册表由结构体声明派生**：AI 行为参数唯一声明在 `internal/domain/ai/config` 的 `Settings` 结构体（分组结构名小写即 `group`，字段的 `key` 标签即库内键，字段类型即 `kind`，`binding` 标签承载必填与同组关系），`ParamSpec` / `Specs` 是反射派生的只读视图，禁止手写第二份注册表。封闭取值参数的取值空间有两种声明：类型归本包时由字段类型实现 `paramOptioned`（`RetrievalPaths`）；类型归归属包时（`models.Slot` / `contract.AuditFallbackStrategy` / `retrieval.FusionStrategy` / `llm.ChunkMode`）在 `params.go` 的 `externalValueSpaces` 按参数键登记，`Options` 与 `EnumType` 均由该声明派生，禁止在注册表处重抄字面量；`param/list` 出参带 `enumType`，前端据此经枚举 store 渲染下拉项文案。解码与校验统一经 `config.DecodeSettings`（逐键解析 → 封闭取值 → `validator.Check`），错误文案含参数键；一致性由 `internal/domain/ai/config` 的派生/解码测试与 `param_enum_test.go` 兜底。
