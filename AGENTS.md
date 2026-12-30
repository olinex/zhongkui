# Trae Project Rules - zhongkui

## Project Overview

- **Module**: `zhongkuisec.com/zhongkui` (Go 1.27.3)
- **Type**: 网络流量抓包与数据分析平台
- **Stack**: Go (Gin + GORM + gRPC + Cobra + Viper + OpenTelemetry) + Vue 3 + Vuetify 3

## Development Status 开发阶段

封闭首版本开发阶段（closed first-version development）：数据库 schema、项目架构等可自由重构，无需考虑向后兼容与既有数据迁移。版本与发布细则见 `agent-docs/ops-docs-release.md`。

## 规范加载协议（必须遵守）

本文件只保留项目概览、开发阶段、目录与分层、跨域铁律与路由；细节按任务按需加载，避免一次性注入全部规范。

1. 先查「规范路由表」，只加载命中的分册；单行 / 拼写级小改无需加载分册。
2. 每个分册以 `## 摘要` 开头：先读摘要，够用即止，不读细则。
3. 需要细则时按分册内 `###` 小节标题定位并只读该节；禁止整册通读，禁止一次加载多个不相关分册。
4. 跨域任务最多同时加载 2 个分册摘要；确认需要更多时先向用户说明。
5. 规范变更：跨域铁律回写本文件「Key Rules」，单域细节写对应分册；摘要与细则必须同步。

示例：改 Go 错误处理时只读 `agent-docs/go-backend.md` 的「摘要」；需要细节再读该册「Error Handling」一节，不必加载 AI / 前端 / 平台分册。

章节名兼容：代码注释中既有的「AGENTS.md『X』」引用按原小节名继续有效——`X` 现位于 `agent-docs/` 下的同名 `###` 小节（如「暂停只停管理端，不停采集」→ `go-platform.md`，「样式体系分层」→ `frontend-design.md`，「Comments」→ `go-backend.md`）。

## 规范路由表

| 任务领域 | 触发关键词 / 场景 | 必读分册 |
| --- | --- | --- |
| Go 通用 | 命名 / 错误 / 注释 / DI / 配置 / CLI / protobuf / validator / 任务载荷 / 视图 In-Out / 枚举 | `agent-docs/go-backend.md` |
| AI 运行时 | TurnLoop / 回合 / 事件投影 / 交互状态机 / 审批 / 提示词 / 超时 / 记忆 / 压缩 / 业务数据边界 | `agent-docs/go-ai-runtime.md` |
| 知识库与 AI 目录 | RAG / 技能 / generated 文档 / native_api / capability / system 租户 / 向量对齐 | `agent-docs/go-ai-knowledge.md` |
| 平台域 | 字段加密 / 认证基线 / RBAC / 标签引擎 / 数据源 / HotSync / 可观测 / 采集 / 批量 / 投影 / 检索 / 密码重置 | `agent-docs/go-platform.md` |
| 前端通用 | 结构 / API 层 / store / i18n / 表单校验 / SFC / 代码风格 | `agent-docs/frontend-core.md` |
| 前端设计基座 | 令牌 / 色板 / 排版 / 圆角 / 视觉层级 / 就地样式禁令 | `agent-docs/frontend-design.md` |
| 前端组件与布局 | 组件变体 / 对话框 / 展开面板 / 列表骨架 / 布局 / 功能开关 / 图表 | `agent-docs/frontend-components.md` |
| 发布与文档 | 版本 / 构建脚本 / 镜像 / CI 门禁 / 迁移 / 文档生成 / 许可证 | `agent-docs/ops-docs-release.md` |

## General Project Rules

### Directory Structure

```
├── api/                  # Protobuf definitions
├── cmd/
│   ├── zki/              # 主程序入口 (main.go)
│   ├── template/         # 代码生成器（生成 adapter/http/views/search.go 等）
│   ├── commentlint/      # 注释检查器入口（tooling/lint/commentlint）
│   ├── configcheck/      # 配置漂移检查入口
│   ├── docsnap/          # RAG 快照生成入口（文档导出见 internal/cmd/docs.go，命令 zki create docs）
│   ├── licensecheck/     # 许可证门禁入口
│   ├── tsgen/            # 前端协议类型与动作 / 错误码常量生成入口
│   ├── paramsgen/        # 参数出厂 fixture 与双语文案骨架生成入口
│   └── zki-capture/      # 独立采集二进制入口（run capture + nic-probe）
├── internal/
│   ├── cmd/              # 入口层：CLI 命令（Cobra）
│   ├── app/              # 装配层
│   │   └── provider/     # DI provider 与资源生命周期
│   ├── adapter/          # 接口层（进程边界）
│   │   ├── http/         # 管理端 HTTP（Gin）：router / views / middlewares / response / config
│   │   ├── grpc/         # Reporter gRPC 服务
│   │   ├── capture/      # 抓包端：wire / decrypt / dump / upload
│   │   └── worker/       # 异步任务消费：handlers / processors / handlerdeps
│   ├── domain/           # 领域层
│   │   ├── ai/ apitree/ tagengine/ network/ rbac/ notify/
│   │   └── datasource/ configsync/ metrics/ feedbackloop/ features/
│   ├── pkg/              # 平台层：通用基础设施（errors / logging / database / redis / etcd / s3 / hotsync / jobs 等）
│   ├── models/           # 平台层：持久化模型（core / api / network / tag / ai）
│   ├── migrations/       # 平台层：数据库迁移
│   └── tooling/          # 工具层：benchmark / demo / docs / testdb / lint（含 archcheck）
├── agent-docs/           # 按需加载的规范分册（根 AGENTS.md 索引）
├── web/                  # Vue 3 frontend
└── Makefile              # Build automation
```

### 分层与依赖规则（六层）

六层职责与依赖方向固定，新增包必须先判定归属再落笔；`scripts/check.sh arch`（`internal/tooling/lint/archcheck`）是机器门禁。

| 层 | 目录 | 职责 | 允许依赖 |
| --- | --- | --- | --- |
| 入口 | `internal/cmd` | Cobra 命令、进程启动与依赖装配调用 | 全部层 |
| 装配 | `internal/app` | DI provider、资源生命周期、适配器构造 | `adapter`、`domain`、平台层 |
| 接口 | `internal/adapter` | HTTP / gRPC / 抓包端 / 异步消费者，只做协议适配与编排 | `domain`、平台层、同适配器子树 |
| 领域 | `internal/domain` | 业务规则、协议处理、识别引擎与领域服务 | `domain`（单向无环）、平台层 |
| 平台 | `internal/pkg` / `models` / `migrations` | 通用基础设施、持久化模型、迁移 | 平台层内部（`pkg` 不得依赖 `models` / `migrations`） |
| 工具 | `internal/tooling` | 文档、演示、基准、检查器等开发期能力 | 全部层 |

硬性约束：

- `adapter/*` 之间禁止互相 import；共享契约下沉到 `domain` 或平台层。
- `adapter` 不得 import `app`；依赖由入口/装配层通过显式 `Deps` 注入。
- 运行时包（`app` / `adapter` / `domain` / 平台层）不得 import `tooling`。
- 除入口与工具层外，任何包不得 import `internal/cmd`。
- 新增顶层目录必须同步本表与 `archcheck` 规则，否则门禁失败。

### Key Rules

1. 无死代码：及时清理未使用的 import、变量、函数。
2. 一致性优先：遵循所改文件/模块既有模式；新增能力先判定归属层（见「分层与依赖规则（六层）」）。
3. 错误处理：禁止忽略错误，始终包裹上下文（见「Error Handling」）。
4. 类型安全：TypeScript strict mode；Go 适当使用泛型。
5. 测试文件与被测源码放在一起（`_test.go` / `_test.ts`）。
6. 代码与注释中禁止 emoji，除非显式要求。
7. API：资源命名 + POST，路径模式与集合化动作见「动作接口批量化（Batch Operations）」，前端契约见 Vue「API Layer」。
8. DI：新依赖一律走 `internal/app/provider` → `InjectXxx` → `InvokeXxx`（见「Dependency Injection」）；适配器不得直接 import provider。
9. 语言：注释、文档、送入模型的提示词与工具描述统一中文（见「Comments」「LLM 提示词与工具文案（中文约束）」）。
10. 分层边界：`internal/pkg/llm` 只承载 AI 能力薄封装——OpenAI 兼容客户端、端点配置快照（`ModelConfig`）、embedding 探针与 Markdown 分块器，以及客户端入参契约所需的 `ModelKind` 取值与解析（模型档位 `Slot`、取值序列 `AllSlots` 与解析 helper 声明在 `internal/models/enum.go`，并因被 `agent_sessions.slot` 用作 GORM 字段类型）；LLM 行为参数注册表（`Specs` / `Params`）与内置工具元信息（`ToolSpecs`）归 `internal/domain/ai/config`，pgvector 列校准（`ReconcileEmbeddingColumn` 等）与 embedding 兼容性判定（`VerifyEmbeddingCompat`）归 `internal/domain/ai/llmaccess`，业务数据清洗（`SanitizeBusinessData`）归 `internal/domain/ai/agent`；分块器入参契约所需的切片模式 `ChunkMode` 与分块结构单元 `ChunkUnitKind` 随分块器声明在 `internal/pkg/llm`，不属业务枚举；业务枚举统一声明在 `internal/models/enum.go`（`ToolSource` / `llmToolSource`、`Slot` / `llmSlot`、`AgentKind` / `AgentRunStatus` / `SessionStatus` / `MessageRole` / `MemoryKind` / `MemoryStatus`），禁止上移进 `internal/pkg/llm`。
11. 第三方依赖许可证门禁：新增 Go 运行时依赖或 Web 生产依赖前必须通过 `scripts/check.sh license`；GPL/AGPL/LGPL/SSPL/非商业与未知许可证一律拒绝，例外只允许以「组件@版本 → 已核对 SPDX」登记在 `internal/tooling/lint/licensecheck`，并同步更新 `THIRD_PARTY_LICENSES.md`。
12. 构建与脚本边界：Makefile 只负责项目文件构建（编译、生成码、构建依赖管理）；所有检查（gofmt / build / vet / test / lint / arch / license / docs / config，以及前端门禁 `web`）统一收敛在 `scripts/check.sh`，安装、服务启停、测试报告、发布等操作统一封装在 `scripts/`；`scripts/` 可调用 `make`，`Makefile` 不得调用操作编排类脚本（安装 / 服务 / 发布 / 镜像 / CI / 部署），只允许直接调用构建输入维护脚本（`scripts/dependences-update.sh`）与纯校验工具（`scripts/validate-semver.sh`）；CI 编排统一在 `scripts/ci.sh`，Makefile 不提供 `ci` 目标；镜像 Dockerfile 统一放在 `deploys/containers/`，由 `scripts/image.sh` 驱动（normal / slim / web）；后端仅在 `normal.Dockerfile` 内交叉编译 zki（只允许调用 `make version-env` 与 `make build-release`，版本元数据不得在 Dockerfile 内重复实现），`slim.Dockerfile` 从已构建的 normal 镜像提取 zki、不再编译，`web.Dockerfile` 编译 `web/dist` 与 `docs/.vitepress/dist`；任何 Dockerfile 不得直接调用 `make build`。
13. 提交前检查：Go 侧 `scripts/check.sh fmt`、`build`、`vet`、`test`、`bench`、`lint`、`arch` 全部通过；前端 `scripts/web.sh lint`、`lint:style`、`type-check`、`test`、`conventions` 全部通过（`scripts/check.sh web` 按此顺序串联这五项，缺 pnpm 时打印跳过原因并返回 0）；涉及配置结构体或部署样例变更时另跑 `scripts/check.sh config`，涉及注释 / 文档变更时另跑 `scripts/check.sh docs`。许可证门禁见第 11 条。
14. Go 类型与方法同文件：同一包内，命名类型（结构体 / 接口 / 基础类型）的全部方法必须与类型定义声明在同一个 `.go` 文件内，禁止把方法写到其他文件（含 `table_name.go` 这类集中登记文件），也不得按关注点把同一类型的方法拆到多个文件；确需按关注点组织时用同文件内的区块注释或拆出新类型。唯一例外是类型由代码生成（如 protobuf `*.pb.go`）时，其方法放在同包 `*_ext.go`。
15. 指标只经 OTLP 上报：服务进程（web / grpc / worker / capture）不得直接连接 raw 库写指标，导出目标经 `[otel.metrics.exporters.<name>]` 配置（可指向内置 `zki run otel` 或第三方 OTLP 后端）；`zki run otel` 实现标准 OTLP/gRPC `MetricsService/Export` 统一落库 `otel_metric_points`，`grpc.server.otel` 不得启用项目访问密钥认证；`OTEL_EXPORT_EXTERNAL` 只控制 trace / log 外部导出。
16. 枚举取值非空：枚举类型的值必须是所属枚举类中已登记的成员，禁止以零值（空串 / 0）承载「无值 / 未决 / 无子状态 / 无挂起」等语义——需要表达无值时必须在枚举类中新增显式成员（如 `none`），并同步双语文案、前端展示与派生归一函数。仅「未设置 = 继承上层默认」的覆盖型配置字段允许零值，且须在字段注释与归一函数中写明。该约束覆盖内存字段、函数返回值、派生快照、持久化列与 JSON 线载荷：线载荷中的枚举字段一律由构造方显式赋值，不用 `omitempty` 掩盖未赋值；持久化列的合法取值由 `not null` + 枚举缺省值在库侧保证，读写路径不得再写零值判空兜底（存在判空兜底即说明约束缺失，应补约束而不是补代码）。

## 规范维护

- 新增规范先判定归属：跨域（影响所有任务）写本文件「Key Rules」，单域细节写 `agent-docs/<分册>.md`。
- 分册结构固定为 `# 册名` + `## 摘要` + `## 细则`；摘要不超过 15 条，只写不可推导的硬约束与专节入口。
- 目录 / 分层 / 门禁变更须同时改本文件与受影响分册；`agent-docs/*.md` 不进入文档生成与 RAG。
- 禁止在 `docs/curated` 或其他文件重复维护同一份规范。
