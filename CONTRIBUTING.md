# 贡献指南

感谢你愿意为 zhongkui 做贡献。本指南说明开发环境、提交规范与评审要求。

## 1. 行为与沟通

- 参与本项目即表示同意遵守 [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)。
- 主仓位于 Gitee，GitHub 为只读镜像；Issue 与 Pull Request 请在 Gitee 提交。
- 想参与但不确定从哪里开始：先读 [ROADMAP.md](ROADMAP.md)，那里按领域列出了已知限制与改进方向，可就近认领一条。
- 安全问题不要公开提交，见 [SECURITY.md](SECURITY.md)。

## 2. 开发环境

前置：Git 与 curl。克隆仓库后执行一条命令安装其余依赖（Docker、Go 1.27.3、protoc、Node 26 + pnpm 10、libpcap 与 Go 辅助工具），需要提权的步骤会自动调用 sudo：

```bash
git clone https://gitee.com/olinex/zhongkui.git
cd zhongkui
scripts/install-tools.sh all        # 完整开发环境；只补装单项时用 base|docker|go|protobuf|ts|pcap|dev
scripts/dev-containers.sh start     # 启动 PostgreSQL / ClickHouse / Redis / etcd / S3
scripts/dev-doctor.sh               # 检查工具链、容器与依赖端口是否就绪
go run cmd/zki/main.go create default-config -o config.toml   # 再替换数据库口令与 S3 凭证
mkdir -p certs
go run cmd/zki/main.go create password-book -o certs/password-book.bin
go run cmd/zki/main.go create tls --name test --dir-path ./certs --ttl 8760h --dns-names localhost
go run cmd/zki/main.go migrate up   # 执行数据库迁移
```

网络受限导致 Go 依赖下载或校验超时时，按 [Linux 开发环境部署](docs/curated/tutorials/linux-dev.md)第 2 节配置 `GOPROXY` / `GOSUMDB` 后重试。

前端：

```bash
scripts/web.sh install
scripts/web.sh dev
```

## 3. 代码规范

- 后端与前端约定统一沉淀在 [AGENTS.md](AGENTS.md)，提交前请先阅读对应章节。
- 注释一律中文；导出声明必须有注释，由 `scripts/check.sh lint` 强制检查。
- 错误使用 `internal/pkg/errors` 包裹；面向用户的错误详情走 i18n。
- 前端禁止内联样式，样式分层与设计令牌见 AGENTS.md「Vue Frontend Conventions」。
- 不允许引入第二份设计文档或第二份事实来源。

## 4. 提交与分支

- 使用 Conventional Commits（Angular 规范）：`build`、`ci`、`docs`、`feat`、`fix`、`perf`、`refactor`、`revert`、`style`、`test`、`chore`。
- 一个提交只做一件事；格式化与重命名尽量独立提交。
- 功能开发使用特性分支，合并前保持 `scripts/ci.sh` 通过。
- 不要提交生成的二进制、覆盖率文件或本地配置。

### 分支与提交脚本

`master`、`develop`、`release/*` 受保护，只能通过 PR 合入。`scripts/gitflow.sh` 把常见的分支创建、同步、推送与对比页跳转组合成一条命令：

```bash
scripts/gitflow.sh feature start login-fix   # develop → feature/login-fix
scripts/gitflow.sh feature finish            # 推送并打开 feature → develop 的 PR
scripts/gitflow.sh release start v1.2.3      # develop → release/v1.2.3
scripts/gitflow.sh release finish v1.2.3     # 打开 release → master 的 PR；
                                             # PR 合并后重跑，创建标签并打开回合并 PR
scripts/gitflow.sh hotfix start fix-null     # master → hotfix/fix-null
scripts/gitflow.sh hotfix start --base release/v1.2.3 fix-null
                                             # release/v1.2.3 → hotfix/fix-null
scripts/gitflow.sh hotfix finish             # 推送并打开 hotfix → 基线分支的 PR
scripts/gitflow.sh sync                      # fetch --prune 并快进 develop / master
scripts/gitflow.sh status                    # 查看保护状态与领先/落后
scripts/gitflow.sh clean                     # 清理已合入目标分支的本地分支
scripts/gitflow.sh commit -t feat -s gitflow -m "新增提交助手" -y
```

- `commit` 按 Angular 规范拼装并校验 message；省略 `-t` 或 `-m` 时进入交互问答。
- `--breaking` 自动生成 `!` 与 `BREAKING CHANGE:` 页脚，`-i 12,#34` 生成 `Closes #12, #34`。
- `--dry-run` 只预览 message；`-a` 暂存已跟踪文件，`-- <文件>` 指定待提交文件。
- `master`、`develop` 上禁止提交，需先切到特性分支。
- PR 描述仍在 Gitee 页面填写，脚本只负责推送分支并打开对比页；`--no-open` 只打印链接。
- `--ci` 在推送前执行 `scripts/ci.sh`，`--force` 使用 `--force-with-lease`。
- 标签由 `release finish`（PR 合入 `master` 后）统一创建：先校验 CHANGELOG 版本段与清单版本占位、执行 `scripts/ci.sh`，再打 annotated tag；只推送 tag，不推送受保护分支。
- `release/*` 同样禁止直接推送，推送被拒绝时脚本会提示由有权限的维护者推送或在 Gitee 页面创建分支。
- 补丁基线默认 `master`，可用 `hotfix start --base <branch>` 指定（如仍在维护的 `release/*`）。基线记在本地 `git config branch.<name>.gitflowBase`，`finish` / `status` / `clean` 据此判定，换机器执行 `finish` 时需显式带 `--base`。基线不是 `master` 时，`finish` 只打标签并提示人工把补丁回移到 `master` / `develop`，不做自动合并。
- `hotfix start` 会同时记录创建时的提交，`finish` 据此拦下「自创建以来没有任何提交」的空分支，避免给基线打出空补丁版本；没有该记录的旧分支不拦。

## 5. 构建与脚本边界

本项目约定三层职责：

| 层 | 职责 | 允许 | 禁止 |
|---|---|---|---|
| **Makefile** | 项目文件构建 | 编译二进制、生成代码、格式化、静态检查、单元测试、构建依赖管理（生成码、RAG 快照） | 安装系统/第三方依赖、启动/停止外部服务、调用 `docker`/`scripts/*.sh`、发布 tag、运行长期进程 |
| **scripts/** | 操作与编排 | 安装依赖、启动/停止服务、CI/测试报告、打包发布、部署 | 反向被 Makefile 调用 |
| **deploys/** | 镜像与二进制构建 | `containers/` 下的前后端 Dockerfile（后端 `normal.Dockerfile`/`slim.Dockerfile`、前端 `web.Dockerfile`），镜像构建由 `scripts/image.sh` 统一驱动；后端在 `normal.Dockerfile` 构建阶段内完成编译（交叉编译环境 → 运行期依赖 → 依赖环境 → 制品 → 装配），`slim.Dockerfile` 从 normal 镜像提取 zki 免编译，前端产出控制台/文档站静态产物 | 直接调用 `make build` / `make build-release`、重复实现 `dist/build.env` 生成 |

依赖方向单向：`scripts/` → `Makefile`，`deploys/containers` 的 Dockerfile → `Makefile`（`normal.Dockerfile` 的构建阶段只调用 `make version-env` 与 `make build-release`，`slim.Dockerfile` 从已构建的 normal 镜像提取制品）；后端在 normal 镜像构建阶段内编译 zki，前端 Dockerfile 在构建阶段内编译 `web/dist` 与 `docs/.vitepress/dist`，不依赖宿主机预编译产物。`scripts/dist.sh` 复用 `normal.Dockerfile` 的 `binary-export` 阶段导出两个架构的 zki，再与本机构建的 `web/dist`、`docs/.vitepress/dist` 组装成 Release 包。

## 6. 版本与发布

版本号遵循 [语义化版本 2.0.0](https://semver.org/lang/zh-CN/)，首个发布版本为 `v0.1.0-alpha.1`，首个正式版本为 `v1.0.0`。

### 版本号格式

**正式版本**：`vX.Y.Z`

- `X`（Major）：破坏性变更升级
- `Y`（Minor）：向后兼容的功能新增，`v1.0.0` 前也承载破坏性调整
- `Z`（Patch）：向后兼容的 bug 修复

**预发布版本**：`vX.Y.Z-{label}.{n}`

| Label | 阶段 | 含义 | 示例 |
| --- | --- | --- | --- |
| `alpha` | 内部测试 | 功能仍在迭代，API 可能随时变更 | `v1.2.3-alpha.1` |
| `beta` | 公开测试 | 功能冻结，邀请外部用户试用，专注修复 bug | `v1.2.3-beta.1` |
| `rc` | 候选发布 | 若测试通过即可作为正式版发布 | `v1.2.3-rc.1` |

- 预发布序列号 `.n` 从 1 开始递增，同一 X.Y.Z 内修复 bug 只递增 `.n`，不升 Y/Z
- 功能变更或范围调整时，升 minor 或 patch 后从 `alpha.1` 重新开始
- 预发布阶段可跳过，直接从 alpha → rc 或 beta → rc
- 正式发布时创建不带预发布后缀的 tag，与该 X.Y.Z 的预发布 tag 并存

**版本号演进示例**：

```
v1.2.3-alpha.1 → v1.2.3-alpha.2 → v1.2.3-beta.1 → v1.2.3-rc.1 → v1.2.3
```

### 发布流程

- 版本号唯一来源是 annotated tag，禁止在代码或配置中硬编码。
- 分支流转：`feature/*` → `develop`；发布时从 `develop` 切出 `release/vX.Y.Z`，验证后合入 `master` 并打 tag，最后回合并 `develop`。
- 正式发布前必须更新 `CHANGELOG.md` 的 `## [X.Y.Z] - YYYY-MM-DD` 段（预发布版本的 CHANGELOG 可选更新，正式发布前必须补齐）。
- 版本号只存在于 annotated tag 中：清单文件的 `version` 一律保持占位（`web/package.json` 固定 `0.0.0`，`deploys/helm/zhongkui/Chart.yaml` 由 `chart-publish.sh --version` 覆盖），发布时由 tag / 构建参数注入，禁止人工对齐。
- 开发构建不注入 SemVer，`zki version` 回落显示 commit hash；只有 release 构建注入语义化版本。

### 多版本并行维护

默认单线：`master` 始终代表最新已发布线，历史版本只以 tag 存在。仅当同时存在两条需要独立发补丁的已发布线时，才启用多版本维护。

- **启用条件**：`master` 已进入新的 minor / major，而旧 minor 仍需继续交付安全或致命缺陷修复。判断口径是「两条线都要发补丁」，不是「旧版本还有人用」。
- **分支模型**：为旧线建立 `support/<major>.<minor>`（如 `support/1.2`），从该线最新 tag 切出并长期存在（`git checkout -b support/1.2 v1.2.3 && git push -u origin support/1.2`）；`master` 继续跟踪最新线，两者之间不做合并。
- **保护规则**：`support/*` 需与 `release/*` 一样在平台侧配置为受保护分支，只允许通过 PR 合入。
- **补丁流程**：
  1. `scripts/gitflow.sh hotfix start --base support/1.2 <name>`
  2. PR 合入 `support/1.2`
  3. `scripts/gitflow.sh hotfix finish --base support/1.2 --version v1.2.4` 打补丁 tag
  4. 用 **cherry-pick** 把补丁回移到 `master` 与 `develop`；禁止 `support/*` → `master` 合并，否则旧线历史会污染最新线
- **CHANGELOG**：各线只改自己版本对应的 `## [X.Y.Z]` 段；回移时连同该段一起 cherry-pick，冲突按「两侧版本段都保留」解决。
- **版本号与清单**：tag 仍是唯一来源，清单的 `version` 保持 `0.0.0` 占位，两条线并行发布不会争抢同一字段。
- **文档站**：旧线文档用 `DOCS_VERSION` + `versions.json` 单独构建部署，不覆盖最新版入口。
- **退役**：旧线 EOL 后删除 `support/<major>.<minor>` 分支，tag 永久保留。
- **脚本现状**：`support start/finish` 尚未实现，当前由 `hotfix --base support/<major>.<minor>` 承担补丁流程；引入第一条 support 分支时再补这两个子命令。

### 发布命令（Gitee 为主仓）

```bash
# 创建 annotated tag（PR 合入 master 后执行，会校验版本号、CHANGELOG 并跑 scripts/ci.sh）
scripts/gitflow.sh release finish v1.2.3
scripts/gitflow.sh release finish v1.2.3-rc.1

# 打包 Release：两个架构的 zki + 管理端 + 文档站
# 自动构建二进制需要 Go 1.27.3+ 与 Docker（buildx）；前端需要 pnpm 10
scripts/dist.sh v1.2.3

# 基础镜像无法直接从 Docker Hub 拉取时，调用时注入可访问的镜像地址（不要写进脚本）
GOLANG_IMAGE=<registry>/library/golang:1.27.3-bookworm \
RUNTIME_IMAGE=<registry>/library/debian:bookworm-slim \
scripts/dist.sh v1.2.3

# 已有两个 Linux 二进制时可直接复用
BIN_AMD64=/path/zki_linux_amd64 BIN_ARM64=/path/zki_linux_arm64 scripts/dist.sh v1.2.3

# 仅本机调试：编译当前平台二进制到 dist/zki，不生成发布包
make build-release VERSION=v1.2.3

# 构建镜像（scripts/image.sh：normal core / slim core / web 三种目标）
scripts/image.sh normal v1.2.3    # 后端完整镜像：zhongkui:v1.2.3（debian 基底，便于排障）
scripts/image.sh slim v1.2.3      # 后端最小镜像：zhongkui:v1.2.3-slim（从 normal 镜像提取 zki）
scripts/image.sh web v1.2.3       # 前端镜像：zhongkui-web:v1.2.3（nginx 基底）

# 按平台架构构建（PLATFORMS 走 buildx；单平台 tag 自动追加架构后缀，多平台需 --push）
PLATFORMS=linux/amd64 scripts/image.sh normal v1.2.3                     # zhongkui:v1.2.3-amd64
PLATFORMS=linux/arm64 scripts/image.sh normal v1.2.3                     # zhongkui:v1.2.3-arm64
PLATFORMS=linux/amd64,linux/arm64 scripts/image.sh normal v1.2.3 --push  # 多平台 manifest

# 推送 tag 到 Gitee
git push origin master --follow-tags
```

`scripts/dist.sh` 生成的 `dist/zki-<version>.tar.gz` 包含 `core/zki_linux_amd64`、`core/zki_linux_arm64`、`web/html`（管理端与 `/docs` 文档站）、`deploys/binary/`（配置、systemd unit 与 nginx 模板）以及许可证文件。

推送 tag 后在 Gitee 创建 Release，并上传 `dist/zki-<version>.tar.gz`；`scripts/dist.sh` 会在终端打印该制品的 sha256，可一并附在 Release 说明中。GitHub 为只读镜像，不发布 Release。

## 7. 测试与检查

提交前必须执行：

```bash
scripts/ci.sh
```

等价于：

| 命令 | 内容 |
| --- | --- |
| `scripts/check.sh fmt` | gofmt 格式检查 |
| `scripts/check.sh build` | `go build ./...` |
| `scripts/check.sh vet` | `go vet ./...` |
| `scripts/check.sh test` | `go test ./...` |
| `scripts/check.sh bench` | 黄金基准回归（固定 medium：质量回归、离线确定性、抓包吞吐、scifact 离线、在线三路、RAG 端到端；缺环境时打印跳过原因） |
| `scripts/check.sh lint` | 注释完备性检查 |
| `scripts/check.sh license` | 第三方依赖许可证门禁（Go + Web 生产依赖） |
| `scripts/check.sh docs` | 文档生成物与 RAG 快照一致性 |
| `scripts/check.sh config` | 部署配置样例与 Helm 渲染结果漂移检查 |

基准命令的 `--out` JSON 报告可用 `zki benchmark report <json...> --out report.html` 汇总为一份单文件 HTML（按 RAG 全链路环节组织，内联图表，离线可读）；命令只读文件，可在任意机器对历史报告重渲染。门禁退化时基准命令会先写出报告再以非零退出码结束，因此 `report.html` 仍能如实展示退化项。

一键生成用 `scripts/benchmark-report.sh`：`offline` 跑离线切片基准后汇总（无需数据库与模型），`online` 跑 RAG 端到端 / 基准臂 / 在线切片，`capture` 跑抓包基准，`all` 依次执行三者，`render` 只汇总目录里已有的 JSON。默认产物在 `reports/benchmark/`（`report.html` 与各 JSON，该目录已被 git 忽略），`--dir` / `--out` 可改路径，`--open` 生成后直接打开；首次跑 `online` 加 `--prepare-index` 准备索引，`--strict` 让基准步骤失败时脚本也返回非零。

`scripts/check.sh config` 需要 helm（可用 `HELM_BIN` 指定可执行文件）；它还可以在配置结构体变更后单独执行。

### 测试分层

- `scripts/check.sh test` 与 `scripts/ci.sh` 默认不需要 PostgreSQL、ClickHouse、Redis、S3；依赖外部服务的用例会自动跳过（SKIP）。
- 基准基线矩阵同理：质量回归与离线确定性基线始终执行，抓包吞吐需要抓包权限、scifact 需要本地数据集、在线三路需要 core 库与 AI 运行时，缺依赖时打印跳过原因；`scripts/ci.sh --with-services` 会准备依赖并要求全部基线实际执行。
- 运行集成测试：执行 `scripts/test-integration.sh`，脚本会自动启动开发依赖容器、创建测试库，并以 `ZKI_TEST_INTEGRATION=1` 运行全部测试；额外参数原样传给 `go test`（如 `scripts/test-integration.sh -v -run TestFoo`）。
- 也可自行提供 DSN：设置 `ZKI_TEST_INTEGRATION=1`，并配置 `ZKI_DATABASE_CORE_TEST_DSN`（PostgreSQL）/ `ZKI_DATABASE_RAW_TEST_DSN`（ClickHouse）；DSN 也可写在 `config.toml` 的 `[database.core_test]` / `[database.raw_test]` 中。
- 开关取值为 `1` 才启用；未设置或为 `0` 时跳过。开启后若 DSN 缺失或连接失败，测试会直接失败而不是跳过。

前端改动还需执行 `scripts/web.sh lint` 与 `scripts/web.sh type-check`。

许可证门禁会拒绝 GPL/AGPL/LGPL/SSPL/非商业与未知许可证。新增依赖若使用未收录的许可证，需先人工核对，再按以下方式登记：

- 新增允许的许可证类型：加入 `internal/tooling/lint/licensecheck` 的 `AllowedLicenses`；
- 上游未携带 LICENSE 但已核对的组件：加入 `knownMissingLicense`（键为 `module@version`）；
- npm 元数据缺失但已核对的包：加入 `knownUnknown`（键为 `name@version`）；
- 同步更新 `THIRD_PARTY_LICENSES.md` 中的组件、版本与许可证全文。

`scripts/check.sh license` 的 Web 侧需要 `pnpm`；只读 `web/pnpm-lock.yaml`，无需安装 `node_modules`。CI 通过 `LICENSE_CHECK_REQUIRE_WEB=1` 强制要求 Web 检查。

## 8. 文档要求

文档按来源分两个目录，边界由生成器与守卫强制：

| 目录 | 谁写 | 规则 |
| --- | --- | --- |
| `docs/generated/` | 生成器 | 带 `DO NOT EDIT`，禁止手改；由 `make docs` 生成 |
| `docs/curated/` | 人（AI 可起草） | 必须登记在注册表，必须带元信息头，生成器禁止写入 |

新增或修改文档时：

1. 事实类内容（接口、字段、枚举、配置、CLI）只改声明源，然后运行 `make docs`。
2. 意图类内容（教程、指南、概念、能力剧本）放在 `docs/curated/`，使用 `docs/templates/` 中的模板。
3. 在 `internal/tooling/docs/registry.go` 登记条目（分区、顺序、责任人、来源、AI 摄入）。
4. 运行 `scripts/check.sh docs`，确保没有孤儿页、死链或元信息缺失。
5. 策展文档只有在「状态：已校对」且责任人明确后才可合并。

文档站点（VitePress，源码即 `docs/` 下的 Markdown）：

```bash
scripts/docs.sh install   # 首次安装站点依赖
scripts/docs.sh dev       # 本地预览（默认 http://localhost:5173）
scripts/docs.sh build     # 构建静态站点到 docs/.vitepress/dist
```

站点配置在 `docs/.vitepress/config.mts`，侧边栏由 `docs/nav.json` 自动生成。不要手工编辑 `nav.json` 或 `index.md`，它们是 `make docs` 的产物。

站点启用 `cleanUrls`：`index.md` 的规范路由是所在目录（如 `/generated/reference/`）。请通过 `scripts/docs.sh dev` 或 `scripts/docs.sh preview` 访问，不要用 `file://` 直接打开 `dist/index.html`。部署到 Gitee/GitHub 项目页（子路径）时指定 base：

```bash
DOCS_BASE=/zhongkui/ scripts/docs.sh build
```

## 9. Pull Request 检查清单

- [ ] `scripts/ci.sh` 通过
- [ ] 前端改动已通过 `scripts/web.sh lint`
- [ ] 新增/修改接口已在 `RegisterApi` / `RegisterListApi` 声明用途与入参出参
- [ ] 新增模型字段已带中文注释与 gorm tag
- [ ] 新增枚举已在归属包注册并补齐中英 label
- [ ] 新增配置项已在配置结构体与 `describe config` 中可见
- [ ] 文档已按来源放入正确目录，且已登记注册表
- [ ] 没有复制字段表、枚举值或接口签名到策展文档
- [ ] 没有提交密钥、凭据或本地配置

## 10. 许可证

贡献即表示你同意以 Apache-2.0 许可发布你的贡献。第三方代码必须兼容该许可证，并在 [NOTICE](NOTICE) 与 [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md) 中登记来源、版本与许可证。
