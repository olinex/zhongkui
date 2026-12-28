# 发布、构建与文档规范

文内「见「X」」指本册同名小节或根 `AGENTS.md`；跨册引用会写明文件名。

## 摘要（先读这一节；足够即止）

- 版本：SemVer + annotated tag 唯一来源；`v1.0.0` 前破坏性变更升 minor；清单 `version` 固定 `0.0.0` 占位。
- 预发布 `alpha/beta/rc` 只递增 `.n`，正式 tag 另建；发布流程见 CONTRIBUTING「版本与发布」。
- 构建与脚本边界：检查统一 `scripts/check.sh`（Go 侧 fmt / build / vet / test / bench / lint / arch / license / docs / tsgen / paramsgen / config，前端用 `web` 子命令串联 `scripts/web.sh` 的 lint / lint:style / type-check / test / conventions，缺 pnpm 时打印跳过原因并返回 0）；CI 编排 `scripts/ci.sh`；镜像由 `scripts/image.sh` 驱动，Dockerfile 在 `deploys/containers/`。
- 文档：`docs/generated` 只由生成器写入；`docs/curated` 人工维护；全部条目唯一登记在 `internal/tooling/docs/registry.go`。
- 策展页必须带元信息头、从模板起草、只写意图与取舍（字段 / 参数表链接生成页）；每包至多一条叙述条目。
- `zki create docs` 一次导出全部生成物；`--check` 与 `scripts/check.sh docs` 校验漂移；失败必须非零退出。
- 叙述档 Markdown 安全：标识符用反引号、禁止 `# ` 单井号标题、避免裸尖括号占位。
- 部署配置样例与 `zki create default-config` 的字段 / 类型一致，由 `scripts/check.sh config` 校验。
- 许可证门禁 `scripts/check.sh license`；例外登记在 `internal/tooling/lint/licensecheck` 并同步 `THIRD_PARTY_LICENSES.md`。
- 黄金基准回归 `scripts/check.sh bench`：固定 `medium` 规模，按可运行性执行——质量回归与离线确定性基线始终执行（不联网、不依赖数据库）；scifact medium 离线需本地数据集缓存；抓包吞吐基线需回环网卡与抓包权限（按 `GOOS-GOARCH` 隔离，重复 3 次取最高吞吐，随机型与负载波动默认不跑，`ZKI_BENCH_CAPTURE=1` 时执行）；在线三路与 RAG 端到端需 core 库、AI 运行时与已准备索引（仅 `ZKI_BENCH_ONLINE=1` 时执行）。缺环境时打印跳过原因，`scripts/ci.sh --with-services` 会准备依赖并以严格模式要求全部基线实际执行；单项失败不阻断其余基线，全部执行完后再以非零退出码汇总。
- 细则见下文各节。

## 细则

### 文档分类与导出（Diátaxis + gomarkdoc）

- **四分类、两来源、唯一清单**：Diátaxis 只描述页面种类（`tutorial` / `how-to` / `reference` / `explanation`，见 `internal/tooling/docs/category.go`），导航分区（`Section`）描述读者旅程；来源（`Source`）只有 `comment`（代码声明派生）与 `curated`（人策展，AI 可起草）两种。全部条目（分类/分区/顺序/标题/摘要/角色/场景/责任人/来源/AI 摄入/来源包/产物路径/渲染档）唯一登记在 `internal/tooling/docs/registry.go` 的 `Registry()`，新增或调整文档一律改此处。
- **目录按来源隔离（硬边界）**：`docs/generated/` 只由生成器写入，每个文件首行带 `DO NOT EDIT`；`docs/curated/` 只由人写入（AI 起草的初稿也归此目录）。生成器只能写 `docs/generated/`、`docs/index.md`、`docs/nav.json`，路径白名单与「覆盖前校验生成标记」由 `internal/tooling/docs/export.go` 的 `writeGenerated` 强制；CI 在生成后要求 `git diff --exit-code -- docs/curated` 为空。
- **文档入口**：`zki create docs` 生成 `docs/index.md`（总目录 + 阅读路径 + 按角色索引）与 `docs/nav.json`（站点侧边栏与链接检查的机器可读大纲），链接相对 `docs/` 书写；项目根 `README.md` 是手写产品门面，生成器禁止写入；文档只维护中文，不提供英文版本。
- **策展文档（AI 起草 + 人审校）**：`docs/curated/**` 每页必须带三行元信息头——`> 状态：草稿（AI 起草）` 或 `> 状态：已校对`、`> 责任人：@账号`、`> 依据：` 反引号包裹的仓库相对路径；状态为「已校对」且责任人明确才可合并。页面必须从 `docs/templates/` 的模板起草，模板中的「起草须知」必须在定稿前删除。策展页只写意图与取舍：字段表、接口签名、枚举取值、命令参数表一律链接生成页，禁止复制。
- **单一事实来源**：概念与任务正文写在 `docs/curated/`，package 注释只写「包职责 / 文件分工 / 边界 / 不变量」；生成条目由注册表声明并在 `docs/generated/explanation/` 落盘，禁止手改。
- **投影页（Projection）**：正文由调用方按单一事实来源渲染，导出器只落盘并套用统一页头（分类固定为参考），输出必须位于 `generated/` 下；投影页不入 RAG；`Options.Projections` 为空时导出行为与不传时一致。
- **每个包至多一条叙述条目**：同一包的 package 注释只对应一篇叙述页，避免同包多页内容重复、被 RAG 重复索引。
- **导出与漂移检查**：`zki create docs`（`internal/cmd/docs.go`）一次导出叙述页、参考页、参考索引、`docs/index.md` 与 `docs/nav.json`；`zki create docs --check` 导出到临时目录并逐文件比对生成域，任何缺失、多余或内容不同都以非零退出（`scripts/check.sh docs`）。**抽取或生成失败不得静默**：出错必须经 `pterm.Error` 报错并返回错误使命令非零退出。
- **叙述档渲染约束（重要）**：叙述档在 `internal/tooling/docs/render.go` 中额外覆盖 `text` 模板（`narrativeTextTemplate`）关闭纯文本转义，因此叙述来源的 package 注释必须写成「原样 Markdown 且安全」——命令 / 路径 / 配置键 / 标识符一律用反引号包裹（否则 `_`、`*` 等会被 Markdown 解析成斜体 / 加粗）；禁止 `# ` 单井号标题（Go 文档注释只识别单井号为 heading，会渲染成固定层级并与注册表注入的 H1 标题重复、层级倒挂），顶层小节用 `## `、嵌套用 `### `；避免会被当作 HTML 标签吞掉的裸尖括号占位符。
- **参考档保持内置转义**：参考档不覆盖 `text` 模板，沿用 gomarkdoc 内置转义——这对符号文档里的字面量 `#`、尖括号是正确行为，不得关闭。
- **守卫测试**：`internal/tooling/docs/registry_test.go` 校验分类与分区合法、分区内顺序唯一、来源与根目录一致、责任人非空、来源包存在、孤儿页（生成与策展分别检查）、生成文件带标记、策展页元信息头与依据路径、叙述条目元信息完整；改注册表或文档后必须过此测试。

### 版本与发布

- **版本管理**：SemVer 2.0.0 + annotated tag 为唯一版本来源；`v1.0.0` 前允许破坏性变更（升 minor），`patch` 仅修复；开发构建只注入 Commit，release 构建经 `make build-release VERSION=...` 注入 SemVer；发布流程见 CONTRIBUTING「版本与发布」。清单文件（`web/package.json`、`deploys/helm/zhongkui/Chart.yaml`）的 `version` 固定为占位 `0.0.0`，发布时由 tag / 构建参数注入，禁止人工对齐。
  - **版本格式**：正式版 `vX.Y.Z`；预发布版 `vX.Y.Z-{alpha|beta|rc}.{n}`，分别为内部测试（API 可能变更）、功能冻结外部试用、候选发布。预发布期修复只递增 `.n`；功能变更或范围调整升 minor / patch 后从 `alpha.1` 重启。正式发布另建不带后缀的 tag，可与同 X.Y.Z 的预发布 tag 并存。
