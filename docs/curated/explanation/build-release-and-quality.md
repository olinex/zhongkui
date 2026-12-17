# 构建、发布与质量门禁

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`Makefile`、`scripts/check.sh`、`scripts/ci.sh`、`scripts/image.sh`、`deploys/containers`、`agent-docs/ops-docs-release.md`

面向：需要跑通本地门禁、做一次发布、调整镜像或排查「CI 为什么红」的研发与运维。
> 目标：读完之后能回答——Makefile 与 `scripts/` 各管什么、`check.sh` 每一项在验什么、CI 顺序与失败位置怎么对应、版本元数据从 tag 到二进制与页面标识是怎么流的、三个镜像之间是什么关系、迁移与回滚怎么做、许可证与文档漂移门禁的边界在哪。
> 说明：本文描述当前实现，规范以 `AGENTS.md` Key Rules #11-#13 与 `agent-docs/ops-docs-release.md` 为准。

## 1. 结论摘要

1. **职责三分**：Makefile 只做「项目文件构建」（编译、生成码、构建输入维护）；`scripts/check.sh` 收敛全部检查；`scripts/` 承担安装、服务、发布、镜像等操作编排。方向是 `scripts/` 可以调 `make`，`Makefile` 不得调操作编排类脚本。
2. **CI 只有一个入口**：`scripts/ci.sh` 顺序串联九项检查，Makefile 不提供 `ci` 目标；仓库内没有 CI 流水线定义文件（`.github` 不存在），平台侧工作流只应转调该脚本。
3. **检查项与实现一一对应**：`fmt` → `gofmt -l`、`build` → `go build ./...`、`vet`、`test`、`lint` → `cmd/commentlint`、`arch` → `archcheck` 测试、`license` → `cmd/licensecheck`、`docs` → `zki create docs --check` + `docsnap -check`、`config` → `helm template` + `cmd/configcheck`。
4. **版本唯一来源是 annotated tag**。开发构建只注入 `Commit`，发布构建用 `make build-release VERSION=...` 额外注入 `SemVer`；清单文件（`web/package.json`、Helm `Chart.yaml`）的 `version` 固定 `0.0.0` 占位，禁止人工对齐。
5. **版本元数据只有一处生成逻辑**：`make version-env` 写 `dist/build.env`，`scripts/dist.sh` 与 `normal.Dockerfile` 都调用它，不在别处重复实现。
6. **三个镜像单向依赖**：`normal` 编译 zki；`slim` 从已构建的 `normal` 镜像提取二进制（免编译）；`web` 编译控制台与文档站静态产物。任何 Dockerfile 不得直接调用 `make build`。
7. **交叉编译只在 `normal` 的构建阶段发生**，且所有 `RUN` 都在构建平台原生执行——目标架构层只做 `FROM` + `COPY`，避开 QEMU 下 apt 与 Go 二进制慢几十倍的问题。
8. **迁移由 CLI 显式执行**：goose 封装在 `internal/pkg/migrate`，迁移脚本经 embed 打进二进制；进程启动不自动迁移。
9. **许可证是硬门禁**：拒绝 GPL/AGPL/LGPL/SSPL/非商业与未知许可证，例外必须以「组件@版本 → 已核对 SPDX」登记，并同步 `THIRD_PARTY_LICENSES.md`。
10. **文档生成物同样有漂移门禁**：`docs/generated` 只由生成器写入，`docs/curated` 只由人写入，`check.sh docs` 对两者分别把关。

## 2. 职责边界

| 载体 | 负责 | 明确不负责 |
| --- | --- | --- |
| `Makefile` | 编译（含 ldflags 注入）、生成码、构建输入维护（RAG 快照、p0f 指纹库、文档导出） | 任何检查、安装、服务启停、发布、镜像、CI |
| `scripts/check.sh` | 九项检查的统一入口 | 不生成产物（`docs` 子命令只做 `--check`） |
| `scripts/ci.sh` | 顺序串联检查 | 不包含任何检查逻辑本身 |
| `scripts/image.sh` | 三个镜像目标的构建与 tag 规则 | 不编译二进制（交由 Dockerfile 阶段） |
| `scripts/dist.sh` | Release 压缩包打包与摘要 | 不实现版本计算（复用 `make version-env`） |
| `deploys/containers/*.Dockerfile` | 镜像内编译与装配 | 不得调用 `make build`；只允许 `make version-env` 与 `make build-release` |
| `scripts/gitflow.sh` | 分支流转、发布前检查、打 tag | 不重复实现 SemVer 校验（调 `validate-semver.sh`） |

Makefile 只被允许直接调用两个脚本：`scripts/dependences-update.sh`（构建输入维护）与 `scripts/validate-semver.sh`（纯校验工具）。

## 3. 命令职责矩阵

| 命令 | 归属 | 作用 | 关键副作用 |
| --- | --- | --- | --- |
| `make build` | Makefile | 开发构建 `bin/zki` | 触发 `BUILD_DEPS`（生成码 + RAG 快照） |
| `make build-release VERSION=v1.2.3` | Makefile | 发布构建，注入 SemVer | 校验 SemVer；不烘焙快照 |
| `make version-env VERSION=...` | Makefile | 只写 `dist/build.env` | 不编译任何产物 |
| `make rag-snapshot` | Makefile | 强制重新烘焙 `snapshot.json` | 改动 `internal/tooling/docs/ragdata/snapshot.json` |
| `make docs` | Makefile | `zki create docs` + `docsnap` | 重写 `docs/generated`、`docs/index.md`、`docs/nav.json` |
| `make p0f-update` | Makefile | 刷新上游 `p0f.fp` 并跑指纹测试 | 改动内嵌指纹库 |
| `make clean` | Makefile | 删除 protobuf 生成码 | 需重新生成才能编译 |
| `scripts/check.sh <子命令>` | 检查 | 单项检查 | 只读（`config` 用临时目录） |
| `scripts/ci.sh` | 编排 | 九项顺序执行 | 只读 |
| `scripts/web.sh <子命令>` | 操作 | 前端 install/dev/build/lint/lint:style/type-check | 依赖 `pnpm` |
| `scripts/docs.sh <子命令>` | 操作 | 文档站 install/dev/build/preview | 依赖 `pnpm` |
| `scripts/image.sh normal\|slim\|web` | 操作 | 构建镜像 | 产出本地 tag 或推送 |
| `scripts/dist.sh v1.2.3` | 操作 | 打 Release 压缩包 | 写 `dist/` |
| `scripts/chart-publish.sh v1.2.3` | 操作 | 发布 Helm Chart | 推送 chart 仓库 |
| `scripts/secret-scan.sh` | 操作 | Betterleaks 密钥扫描 | 可重建基线文件 |
| `scripts/gitflow.sh release finish` | 操作 | 合入、发布前检查、打 tag | 创建 annotated tag 并推送 |
| `scripts/install-tools.sh` | 操作 | 安装开发环境依赖 | 需要 sudo / Docker |

## 4. `scripts/check.sh` 各检查项

| 子命令 | 命令 | 判定标准 | 常见误报与规避 |
| --- | --- | --- | --- |
| `fmt` | `xargs -0 gofmt -l` | 无输出即通过 | 先过滤「已跟踪但磁盘已删除」的文件，避免 `lstat` 中断 |
| `build` | `go build ./...` | 全部包可编译 | 需要已提交的生成码与 RAG 快照 |
| `vet` | `go vet ./...` | 无诊断 | 与 `lint` 的分工：vet 管标准正确性，`lint` 管注释 |
| `test` | `go test ./...` + 透传参数 | 全部通过 | 可传 `-run` / `-count` 等参数 |
| `lint` | `go run cmd/commentlint/main.go ./...` | 无缺口，退出 0 | 缺口时退出码 **3**（不是 1） |
| `arch` | `go test ./internal/tooling/lint/archcheck/ -count=1` | `TestArchitecture` 通过 | 加载失败会 `Fatal`，不会「零违规」假通过 |
| `license` | `go run cmd/licensecheck/main.go --root .` | 无违规清单 | 需要 `pnpm` 才检查 Web 依赖，缺失时跳过并标记 |
| `docs` | `zki create docs --check`；`docsnap -root . -check` | 生成域无差异 | 改动注释 / 迁移 / 模型后必须重跑 `make docs` |
| `config` | 生成权威配置 → `helm template` → `cmd/configcheck` | 键集合、标量类型、`ZKI_*` 覆盖键一致 | 未安装 helm 时退出 **2**（环境问题，不是配置问题） |

两个环境相关细节：

- macOS 上 `gopacket/pcap`（cgo）会重复链接 `-lpcap`，`check.sh` 与 `Makefile` 都设置了 `CGO_LDFLAGS=-Wl,-no_warn_duplicate_libraries` 抑制 ld 警告。
- `config` 子命令支持 `HELM_BIN` 指定 helm 可执行文件；渲染时用 `--set config.redis.cachePassword=config-check` 让口令占位值通过安全校验（口令为空会启动失败，因此必须给占位值）。

### 4.1 本地跑全量门禁需要什么

| 工具 | 版本锚点 | 用途 | 缺失后果 |
| --- | --- | --- | --- |
| Go | 1.27.3 | 编译与全部 Go 侧检查 | 无法运行任何子命令 |
| `gofmt` | 随 Go | `fmt` | 同上 |
| `pnpm` | 见 `web/package.json` | 前端检查；`license` 的 Web 侧 | 前端三步与 Web 许可检查不可用 |
| `helm` | 任意近期版本 | `config` 的 chart 渲染 | `config` 退出 2 |
| `docker` + `buildx` | Docker 23+ | 镜像构建、`dist.sh` 自动构建二进制 | 需预置二进制或放弃镜像 |
| `protoc` + Go 插件 | — | 生成 protobuf 码 | 不装也可（生成码已提交） |
| `betterleaks` | 见 `scripts/install-betterleaks.sh` | `secret-scan.sh` | 密钥扫描不可用 |

`scripts/install-tools.sh` 把这些拆成 `base` / `docker` / `go` / `protobuf` / `ts` / `pcap` / `dev` 七组，`all` 一次装完。`protoc` 在本地缺失不会阻塞编译：`Makefile` 用 `HAVE_PROTOC` 判断是否把生成码纳入 `BUILD_DEPS`，CI 与镜像都依赖仓库已提交的生成码。

## 5. CI 阶段

```mermaid
flowchart TD
  A["scripts/ci.sh"] --> B["fmt 格式"]
  B --> C["build 编译"]
  C --> D["vet 静态检查"]
  D --> E["test 单元测试"]
  E --> F["lint 注释完备性"]
  F --> G["arch 六层依赖方向"]
  G --> H["license 许可证"]
  H --> I["docs 文档与快照漂移"]
  I --> J["config 部署配置漂移"]
  J --> K["打印 CI 检查全部通过"]
```

顺序是固定的：`build` 在 `test` 之前，因为编译不过时跑测试没有意义；`lint` 与 `arch` 在编译通过后才跑得动（两者都要加载全部包）；`docs` / `config` 这类比对型检查压在最后。任何一步失败即中断（`set -euo pipefail`），后续步骤不再执行，因此本地失败时先看最后一个通过项之后的那个检查，不要跳着看。

`config` 放在最后还有一个现实原因：它依赖外部 helm，最容易因环境问题失败；放最后能保证其余八项在缺 helm 的机器上仍然跑完并给出结论。

前端门禁不在 `ci.sh` 内，而是单独三步（`scripts/web.sh lint` / `lint:style` / `type-check`），PR 检查清单把它们与 `scripts/ci.sh` 并列为必过项。

## 6. 版本元数据流转

```mermaid
flowchart LR
  T["annotated tag vX.Y.Z"] --> G["gitflow release finish"]
  G --> G1["校验 SemVer / CHANGELOG 版本段 / 清单占位"]
  G1 --> G2["执行 scripts/ci.sh"]
  G2 --> G3["git tag -a 并推送 tag"]
  G3 --> V["make version-env"]
  V --> E["dist/build.env<br/>VERSION/COMMIT/BUILD_TIME/BUILDER"]
  E --> B1["make build-release -ldflags"]
  E --> B2["normal.Dockerfile build 阶段"]
  E --> B3["web 构建 VITE_BUILD_TAG / VITE_BUILD_COMMIT"]
  B1 --> P["internal/pkg/version.SemVer/Commit/BuildTime/Builder"]
  P --> CMD["zki version 输出"]
```

这张图的关键是「`dist/build.env` 是唯一交接点」。二进制构建、镜像构建、前端构建三处都从同一份环境文件取值，因此页面右下角的构建标识与 `zki version` 的输出必然对应同一个 tag 与 commit。若各自实现一遍版本计算，就会出现「页面显示 v1.2.3，二进制却是 v1.2.4」这类无法自证的错配。

版本变量与注入方式：

| 变量 | 来源 | 注入点 | 缺省表现 |
| --- | --- | --- | --- |
| `SemVer` | `VERSION` | `-X .../version.SemVer`（仅 release） | 空，`Version()` 回落 commit |
| `Commit` | `git rev-parse --short HEAD` | `-X .../version.Commit` | 空，运行时再尝试 `git rev-parse` |
| `BuildTime` | `date -u` | `-X .../version.BuildTime` | 空，显示 `(not set)` |
| `Builder` | `whoami` | `-X .../version.Builder` | 空，显示 `(not set)` |

`version.Get()` 的回落顺序是：`SemVer` → `Commit` → `unknown`。开发构建不注入 SemVer，就是为了避免把 `git describe` 的非语义化结果当成版本号。

发布语义（`agent-docs/ops-docs-release.md`「版本与发布」）：

- 正式版 `vX.Y.Z`；预发布 `vX.Y.Z-{alpha|beta|rc}.{n}`。
- `v1.0.0` 之前破坏性变更升 minor，`patch` 仅修复。
- 预发布期修复只递增 `.n`；功能变更或范围调整升 minor / patch 后从 `alpha.1` 重启。
- 正式发布另建不带后缀的 tag，可与同 `X.Y.Z` 的预发布 tag 并存。
- `create_release_tag` 的硬前置：必须在基线分支、工作区干净、SemVer 合规、`CHANGELOG.md` 含 `## [x.y.z] - YYYY-MM-DD` 版本段、`web/package.json` 的 `version` 保持 `0.0.0`、`scripts/ci.sh` 通过。

### 6.1 一次完整发布的操作序列

| 顺序 | 动作 | 命令 | 产物 / 状态 | 前置校验 |
| --- | --- | --- | --- | --- |
| 1 | 切发布分支 | `scripts/gitflow.sh release start v1.2.3` | `release/v1.2.3` | 工作区干净 |
| 2 | 补 CHANGELOG | 手工编辑 | `## [1.2.3] - YYYY-MM-DD` 段 | — |
| 3 | 本地全量检查 | `scripts/ci.sh` + 前端三步 | 全绿 | 需要的工具链齐全 |
| 4 | 合入基线并打 tag | `scripts/gitflow.sh release finish v1.2.3` | annotated tag 已推送 | 步骤 3 的检查在脚本内再跑一次 |
| 5 | 打 Release 包 | `scripts/dist.sh v1.2.3` | `dist/zki-v1.2.3.tar.gz` + sha256 | RAG 快照已烘焙 |
| 6 | 构建并推送镜像 | `scripts/image.sh normal v1.2.3` → `slim` → `web` | 三个 tag | `normal` 必须先于 `slim` |
| 7 | 发布 Helm Chart | `scripts/chart-publish.sh v1.2.3 --push` | chart 仓库新版本 | Chart 版本由参数注入 |
| 8 | 回合并 | 按脚本提示开 `master → develop` PR | — | 分支保护要求 PR |

步骤 4 之后的产物都从同一个 tag 派生，因此「回合并」放在最后：即使回合并延迟，已发布的制品仍然指向一致的 commit。

## 7. 编译参数

`Makefile` 把所有二进制产物统一到同一套编译参数，入口之间只允许版本信息与输出路径不同：

```text
go build -trimpath -ldflags "-s -w <版本注入>" -o $(OUT) cmd/zki/main.go
```

| 参数 | 作用 | 为什么固定 |
| --- | --- | --- |
| `-trimpath` | 去掉构建机绝对路径 | 保证可复现、不泄漏构建目录 |
| `-s -w` | 剥离符号表与调试信息 | 体积与信息泄露双重考虑 |
| `OUT` | 产物路径，默认 `bin/zki` | 镜像构建由 `normal.Dockerfile` 指定 `/out/zki` |
| `HAVE_PROTOC` | 是否把生成码纳入 `BUILD_DEPS` | 镜像构建环境没有 protoc，此时只依赖 RAG 快照 |
| `GENERATED_SRCS` | 生成码清单（protobuf 2 个 + views 2 个） | 从 RAG 快照依赖中排除，避免间接触发代码生成 |

`build-release` 刻意不触发 `BUILD_DEPS`：RAG 快照应由调用方保证已烘焙（本地用 `make rag-snapshot`，CI / 镜像依赖仓库提交的版本）。快照不存在时 `go build` 会因 `embed` 报错，这正是想要的行为——失败在编译期而不是运行期。

### 7.1 工具链版本锚定

| 组件 | 版本 | 声明位置 | 约束 |
| --- | --- | --- | --- |
| Go | 1.27.3 | `go.mod`、`scripts/install-tools.sh` 的 `GO_VERSION`、`normal.Dockerfile` 的 `GOLANG_IMAGE` | 三处必须一致 |
| 运行基底 | `debian:bookworm-slim` | `normal.Dockerfile` / `slim.Dockerfile` 的 `RUNTIME_IMAGE` | 可用 `--build-arg` 覆盖为加速镜像 |
| Node | `node:26-bookworm-slim` | `web.Dockerfile` 的 `NODE_IMAGE` | 仅用于编译静态产物 |
| pnpm | 10.34.9 | `web.Dockerfile` 的 `PNPM_VERSION` | 钉死版本让依赖层稳定命中缓存 |
| nginx | `nginx:1.27-alpine` | `web.Dockerfile` 的 `NGINX_IMAGE` | 运行期仅反代静态与 API |
| alpine | 3.20 | `slim.Dockerfile` 的 `ALPINE_IMAGE` | 只提供 busybox 与 musl 加载器 |
| UPX | 4.2.4 | `normal.Dockerfile` 的 `UPX_VERSION` + `deploys/dependences` 预置二进制 | 预编译二进制随上下文提供，避免构建期联网 |

版本锚定三处一致这条最容易漏：`GO_VERSION`（安装脚本）与 `GOLANG_IMAGE`（镜像）不一致时，本地能编译、镜像里编不过，或反之（新语法在旧工具链上报错）。因此升级 Go 版本必须同时改 `go.mod`、安装脚本与 Dockerfile。

## 8. 镜像构建关系

```mermaid
flowchart TD
  SRC["仓库源码 + 已提交 RAG 快照"] --> N["normal.Dockerfile<br/>build 阶段编译 zki"]
  N --> NI["normal 镜像<br/>debian-slim + zki + 默认配置"]
  NI --> S["slim.Dockerfile<br/>slim-prep 提取 zki 与依赖闭包"]
  S --> SI["slim 镜像<br/>scratch + 最小 rootfs"]
  SRC --> W["web.Dockerfile<br/>build 阶段编译 web/dist 与 docs dist"]
  W --> WI["web 镜像<br/>nginx + 静态产物"]
  N --> D["dist.sh<br/>binary-export 阶段导出 zki"]
```

三个目标的关系是单向的：`normal` 是唯一编译后端的地方，`slim` 只是「提取 + 组装最小 rootfs」，`web` 与后端二进制无关。`scripts/dist.sh` 复用 `normal.Dockerfile` 的 `binary-export` 阶段拿到两个架构的裸二进制，避免再维护一条独立构建路径。

| 目标 | 阶段 | 基底 | 是否编译 | 关键动作 |
| --- | --- | --- | --- | --- |
| `normal` | builder / runtime-cross / deps / build / runtime / app / final-normal | `debian:bookworm-slim` | 是（交叉编译） | UPX 压缩、`setcap` 授予抓包能力、Healthcheck `19090` |
| `slim` | normal / slim-tools / slim-prep / final-slim | `scratch` | 否 | 从 `zki.deps` 收集动态库闭包、重新 `setcap`、busybox 提供 `wget` 与 `sh` |
| `web` | builder / runtime / deps / build / final | `nginx:1.27-alpine` | 是（Node 构建） | 控制台与文档站串行构建，`/api/v1` 同源反代到 `ZKI_API_UPSTREAM` |

几个不显然但必须保持的约束：

- **所有 `RUN` 都在 `BUILDPLATFORM` 原生执行**，目标架构层只 `FROM` + `COPY`。目标架构的运行期依赖用 `apt-get install -d` 下载整条闭包后 `dpkg-deb -x` 解包成 rootfs，再整体 `COPY`——这样避开 QEMU 下执行 `dpkg`。
- **`setcap` 在 build 阶段完成**，由 `COPY --from=build` 随扩展属性带过去。不在 app 阶段对 26MB 的 zki 做 `setcap` / `chmod`，否则会触发 overlayfs copy-up，镜像平白多一份文件。
- **UPX 压缩前先导出 `zki.deps`**（`<ld> --list` 的输出）。压缩后 `ldd` / `readelf` 都无法识别，slim 组装 rootfs 只能依赖这份清单；跨架构时用 `qemu-<arch>-static` 执行动态链接器拿同样的输出。
- **运行时 capability 兼容性由 entrypoint 探测**：`gosu app zki --help` 失败则 `setcap -r` 并回退 root 运行（牺牲最小权限换可用性，OrbStack / QEMU 场景会命中）。
- **`web` 的类型检查不在镜像内**：`vue-tsc` 与 `vite build` 并发会争抢 CPU，类型检查交由 `scripts/web.sh type-check` 在 CI 承担。

`scripts/image.sh` 的 tag 规则：

| 目标 | 默认 tag | 版本要求 |
| --- | --- | --- |
| `normal` | `zhongkui:<version>` | 必填，先过 `validate-semver.sh` |
| `slim` | `zhongkui:<version>-slim` | 必填；`NORMAL_IMAGE` 默认取同版本 `zhongkui:<version>` |
| `web` | `zhongkui-web:<version>` | 可省略，默认 `latest` |

单平台（`PLATFORMS` 只含一个）时再追加 `-<arch>` 后缀，避免与本机架构 tag 互相覆盖；多平台产出 manifest list，必须显式追加 `--push` 或 `--output`（脚本会直接拒绝 `--load`）。平台只支持 `linux/amd64` 与 `linux/arm64`。

## 9. Release 制品

`scripts/dist.sh v1.2.3` 产出一个 `dist/zki-v1.2.3.tar.gz` 与 sha256 摘要：

| 路径 | 内容 |
| --- | --- |
| `core/zki_linux_amd64` | linux/amd64 二进制 |
| `core/zki_linux_arm64` | linux/arm64 二进制 |
| `web/html/` | 控制台静态产物（`web/dist`） |
| `web/html/docs/` | 文档站静态产物（`docs/.vitepress/dist`） |
| `deploys/binary/` | 二进制部署示例（配置、systemd unit、nginx 模板、OTel） |
| 顶层文件 | `LICENSE`、`NOTICE`、`THIRD_PARTY_LICENSES.md`、`README.md`、`CHANGELOG.md` |

二进制的两种来源：预置（`BIN_AMD64` / `BIN_ARM64` 同时指定，或放在 `dist/bin/`）或自动构建（`docker buildx` 调 `binary-export` 阶段）。脚本对「只指定一个」的情况直接报错，避免静默混用预置与自动构建。自动构建前会先 `make rag-snapshot`，因为快照必须与当前源码对齐。

## 10. 迁移执行与回滚

`internal/pkg/migrate` 封装 goose，迁移脚本经 `embed` 打进二进制，运行时只读内嵌副本。CLI 九个动作：

| 命令 | 作用 |
| --- | --- |
| `zki migrate up` / `down` | 全量升级 / 回退一版 |
| `zki migrate up-to <version>` / `down-to <version>` | 迁移到指定版本 |
| `zki migrate status` | 当前版本与已应用清单 |
| `zki migrate dry-run` | 演练，打印将执行的 SQL |
| `zki migrate diff` | 模型与数据库结构差异 |
| `zki migrate check` | 结构一致性校验 |
| `zki migrate create <name>` | 生成迁移文件骨架 |

要点：

- **进程启动不自动迁移**。`goose.UpContext` 只在 `internal/pkg/migrate` 内被调用，`internal/cmd/run.go` 的四个进程入口都不触发迁移，因此「部署新版本」与「升级 schema」是两个显式步骤。
- **goose 的日志被接管**：`ptermGooseLogger` 把库内固定格式串翻译为中文，未匹配的消息（如 verbose 输出的 SQL）原样透传。
- **ClickHouse 方言特判**：goose 默认按 postgres 生成版本表读写 SQL，ClickHouse 的版本表由本包手工创建（无自增 `id`），必须显式 `SetDialect`，否则所有版本行 `id` 恒为 0，goose 会误判当前版本为 0。
- **回滚策略**：`down` / `down-to` 依赖迁移文件里的 down 段；首个版本发布前的 schema 变更允许直接重构（`AGENTS.md`「开发阶段」），发布后改为新增迁移，不在已应用的迁移里原地改数据。
- 新增迁移的分步清单见 `docs/curated/how-to/write-migration.md`。

## 11. 许可证门禁

`scripts/check.sh license` → `cmd/licensecheck` → `internal/tooling/lint/licensecheck`，检查两个依赖闭包：

| 范围 | 判据 | 缺依赖时 |
| --- | --- | --- |
| Go 运行时 | `./cmd/zki` 的依赖闭包（真正链接进二进制的模块） | 失败 |
| Web 生产依赖 | `web` 目录的 `pnpm-lock.yaml` 生产依赖 | 标记 `WebSkipped` 并跳过 |

判定规则：

- `AllowedLicenses` 是一份显式白名单（MIT、Apache-2.0、BSD-2/3-Clause、ISC、MPL-2.0、EPL-2.0、0BSD、Unlicense、Python-2.0、CC0-1.0、Zlib、BSL-1.0、OFL-1.1）。
- `deniedFragments` 直接拒绝强 copyleft、源码可用限制与非商业条款：`GPL`、`SSPL`、`BUSL`、`COMMONS CLAUSE`、`NONCOMMERCIAL` / `NON-COMMERCIAL`、`CC-BY-NC` 等。
- 无法识别的许可证按违规处理（fail-closed）。
- 例外只允许以「组件@版本 → 已核对 SPDX」登记在 `internal/tooling/lint/licensecheck`，并同步更新 `THIRD_PARTY_LICENSES.md`。

注意 `GPL` 片段会同时命中 `LGPL` 与 `AGPL`，这正是设计意图——三者都属于需要人工豁免的情形。

## 12. 文档生成与漂移检查

```mermaid
flowchart LR
  R["internal/tooling/docs/registry.go<br/>唯一清单"] --> E1["zki create docs"]
  C["包注释"] --> E1
  AP["接口目录 catalog.go"] --> E1
  E1 --> O1["docs/generated/**"]
  E1 --> O2["docs/index.md + docs/nav.json"]
  S["Go 源码 / 迁移 SQL / go.mod"] --> E2["cmd/docsnap"]
  E2 --> O3["internal/tooling/docs/ragdata/snapshot.json"]
  O1 --> K["check.sh docs --check"]
  O3 --> K
  U["docs/curated/** 人工维护"] --> K2["CI 断言 git diff 为空"]
```

边界是「两个来源、两个目录」：`docs/generated/` 只由生成器写入（每文件首行带 `DO NOT EDIT`），`docs/curated/` 只由人写入（AI 起草的初稿也归这里）。导出器只能写 `docs/generated/`、`docs/index.md`、`docs/nav.json`，路径白名单与「覆盖前校验生成标记」由 `writeGenerated` 强制。

漂移检查的两条命令都在 `check.sh docs` 里：`zki create docs --check` 导出到临时目录逐文件比对生成域，`docsnap -check` 比对 RAG 快照。任何缺失、多余或内容不同都以非零退出。

改注释或迁移后必须重跑 `make docs`——这不是可选项，因为 `docs` 检查会在 CI 拦下。

## 13. 门禁失败排查

| 失败项 | 现象 | 常见原因 | 处理 |
| --- | --- | --- | --- |
| `fmt` | 列出文件路径 | 编辑后未 gofmt | `gofmt -w <文件>` |
| `build` | 编译错误或 `embed` 报错 | 生成码未更新；缺 `snapshot.json` | 跑 `make build` 触发依赖；或 `make rag-snapshot` |
| `vet` | 具体诊断 | 可疑格式串、不可达代码 | 按诊断修 |
| `test` | 用例失败 | 逻辑变更破坏既有断言 | 先确认真失败还是断言过时 |
| `lint` | `文件:行:列: 说明`，退出码 3 | 漏注释、或 `panic` 里写了中文 | 补中文注释；panic 文案改英文 |
| `arch` | `来源 -> 目标: 原因` | 跨层 import、适配器互引、新顶层目录未归类 | 下沉契约或同步规范与规则 |
| `license` | 违规清单 | 新增依赖为 GPL/未知许可 | 换依赖，或登记例外并更新第三方清单 |
| `docs` | 生成域差异 | 改了注释 / 迁移没重跑生成 | `make docs` 后提交生成物 |
| `docs` | 快照差异 | 改了 Go 源码 / 迁移 / `go.mod` | `make rag-snapshot` 后提交快照 |
| `config`（退出 2） | 「未找到 helm」 | 环境缺 helm | 装 helm 或用 `HELM_BIN` 指定 |
| `config`（退出 1） | 缺键 / 多键 / 类型不符 | 新增配置字段未同步三处样例 | 同步 `deploys/binary`、`deploys/compose`、Helm `_helpers.tpl` |
| 前端 `lint` | ESLint 报告 | 风格或规则违规 | `scripts/web.sh lint --fix` |
| 前端 `type-check` | `vue-tsc` 报错 | 类型不匹配 | 修类型 |
| 镜像构建 | 「缺少 RAG 知识快照」 | 快照未烘焙或未提交 | `make rag-snapshot` 后提交 |

## 14. 关键不变量

1. **检查只在 `scripts/check.sh` 定义**，Makefile 不含检查逻辑，CI 平台不自行实现检查。
2. **Makefile 不得调用操作编排类脚本**，只允许 `dependences-update.sh` 与 `validate-semver.sh`。
3. **任何 Dockerfile 不得直接调用 `make build`**；后端的交叉编译只发生在 `normal.Dockerfile` 内，且只调 `make version-env` 与 `make build-release`。
4. **版本元数据只在 `make version-env` 生成**，Dockerfile 与 `dist.sh` 不得重复实现。
5. **tag 是版本唯一来源**，清单文件 `version` 保持 `0.0.0` 占位。
6. **`slim` 不编译**，只从已构建的 `normal` 镜像提取。
7. **RAG 快照必须与源码对齐**：构建依赖它、`check.sh docs` 校验它、`dist.sh` 自动重烘它。
8. **文档生成域与策展域物理隔离**，生成器不得写 `docs/curated`。
9. **许可证例外必须登记在代码里并同步第三方清单**，不能只写在文档。
10. **迁移不在进程启动时自动执行**，升级 schema 是显式操作。

## 15. 失败模式与降级

| 失败点 | 行为 | 影响 |
| --- | --- | --- |
| `gofmt` 遇到已删除文件 | 先过滤仍存在的文件 | 不中断 |
| archcheck 加载包失败 | 返回错误，测试 `Fatal` | 门禁失败而非假通过 |
| `config` 缺 helm | 退出 2 | 环境问题被明确区分 |
| `config` 渲染 Helm 失败 | 打印 helm 的 stderr 并退出 2 | 便于定位 chart 问题 |
| license 检查缺 `pnpm` | 标记 `WebSkipped` | Web 依赖未覆盖（非默认开启） |
| 缺少 `snapshot.json` | `go build` 因 `embed` 失败 | 构建期失败，不是运行期 |
| 镜像内 UPX 压缩后无法 `ldd` | 用压缩前导出的 `zki.deps` | slim 仍可正确收集依赖 |
| 运行时 file capability 不兼容 | entrypoint `setcap -r` 并回退 root | 服务可用，权限降级 |
| `dist.sh` 只预置一个架构二进制 | 直接报错 | 避免混用来源 |
| 多平台镜像未给输出目标 | 脚本拒绝 `--load` 并退出 | 避免误以为产出可用镜像 |
| 发布时清单写了真实版本号 | `create_release_tag` 拒绝打 tag | 防止多版本并行冲突 |

## 16. 已知不足与改进建议

**16.1 没有 CI 流水线定义文件**
仓库内没有 `.github` 或其他平台的流水线配置，`scripts/ci.sh` 是唯一编排入口。现象：外部平台必须自行知道「先调什么、用什么镜像」。原因：刻意让检查逻辑只有一份，平台侧只转调。影响：新接入一个平台时需要人工对齐环境（Go 版本、helm、pnpm、protoc）。建议：补一份最小的工作流转调样例（只写环境准备 + `scripts/ci.sh`），并在 `agent-docs/ops-docs-release.md` 登记所需外部命令。

**16.2 `config` 检查强依赖 helm**
现象：本地无 helm 时无法跑完整 `ci.sh`。原因：Helm 渲染是校验 `_helpers.tpl` 覆盖键的唯一手段。影响：开发者容易跳过该项，直到 CI 才暴露。建议：把 helm 纳入 `scripts/install-tools.sh` 的安装清单，或在 `check.sh` 输出中明确提示「跳过 config 需要显式 --skip」。

**16.3 生成物没有独立的「生成即校验」门禁**
`search.go` 与 `enum_bindings.go` 由 `make build` 的依赖规则触发生成，但 `check.sh build` 走的是 `go build ./...`，不会触发 make。现象：改了 `search.toml` 却没重新生成时，编译仍然通过（旧生成码仍合法）。原因：Makefile 的时间戳依赖在 `go build` 路径上不生效。影响：字段投影白名单与枚举绑定可能静默落后。建议：增加 `check.sh generate`（生成到临时目录逐文件比对），与 `docs` 漂移检查同构。

**16.4 镜像构建的可复现性依赖外部镜像源**
`normal.Dockerfile` 与 `web.Dockerfile` 内嵌了 apt / Go / npm 镜像源默认值（`mirrors.aliyun.com`、`goproxy.cn`、华为云 npm）。现象：不同网络环境需要覆盖 `ARG`，否则可能极慢或超时。原因：国内构建环境优先。影响：构建结果一致但耗时差异大，且默认值会随镜像源变化失效。建议：把镜像源收敛到 `deploys/dependences` 或环境变量层，Dockerfile 只保留占位，避免默认值与现实脱节。

**16.5 `slim` 对 `normal` 的隐式依赖**
`slim` 需要 `NORMAL_IMAGE` 指向已推送的多架构 manifest 或本地同版本 tag。现象：只跑 `scripts/image.sh slim v1.2.3` 而本地没有 `zhongkui:v1.2.3` 时，报错发生在 `FROM` 阶段，信息不够直观。原因：`COPY --from` 不支持 `ARG` 展开，必须先用 `FROM ${NORMAL_IMAGE}` 生成命名阶段。影响：新人对失败原因判断成本高。建议：在脚本里预检 `docker image inspect` / `docker manifest inspect`，缺失时给出明确提示。

**16.6 许可证检查的 Web 侧可被跳过**
`RequireWeb` 默认不开启，缺 `pnpm` 时只标记 `WebSkipped`。现象：本地跑 `license` 看似通过，实际没检查 npm 生产依赖。原因：CI 与本地环境差异。影响：新增 Web 依赖的许可风险可能直到 CI 才暴露。建议：`ci.sh` 里显式要求 Web 侧必检（`RequireWeb`），本地默认宽松。

**16.7 发布前的 `ci.sh` 与 PR 的 `ci.sh` 是同一套**
现象：发布检查没有额外覆盖「制品可用性」（如镜像可启动、迁移可 dry-run）。原因：`create_release_tag` 只调 `scripts/ci.sh`。影响：发布门禁与合并门禁强度相同，制品问题要靠人工验证。建议：为 release 分支增加一组「制品冒烟」（`zki version` 输出、`migrate dry-run`、镜像 `HEALTHCHECK`），与合并门禁分离。

**16.8 `dist.sh` 的静态产物与镜像构建有两条路径**
`dist.sh` 在宿主机跑 `pnpm build-only`，`web.Dockerfile` 在镜像内跑同一命令。现象：同一版本可能产出两份略有差异的静态产物（取决于 Node / pnpm 版本）。原因：宿主机打包与镜像构建各自实现。影响：Release 压缩包与镜像内的前端可能不完全一致。建议：让 `dist.sh` 复用 `web.Dockerfile` 的 `build` 阶段导出产物（`--output type=local`），与二进制的 `binary-export` 做法保持一致。

## 17. 源码索引

| 主题 | 文件 |
| --- | --- |
| 构建目标与版本注入 | `Makefile` |
| 检查统一入口 | `scripts/check.sh` |
| CI 串联 | `scripts/ci.sh` |
| 前端操作封装 | `scripts/web.sh` |
| 文档站操作封装 | `scripts/docs.sh` |
| 镜像构建驱动 | `scripts/image.sh` |
| 后端镜像 | `deploys/containers/normal.Dockerfile` |
| 最小后端镜像 | `deploys/containers/slim.Dockerfile` |
| 前端镜像 | `deploys/containers/web.Dockerfile` |
| Release 打包 | `scripts/dist.sh` |
| 版本号校验 | `scripts/validate-semver.sh` |
| 分支与发布流转 | `scripts/gitflow.sh` |
| Helm Chart 发布 | `scripts/chart-publish.sh` |
| 密钥扫描 | `scripts/secret-scan.sh` |
| 开发环境安装 | `scripts/install-tools.sh` |
| 版本信息读取 | `internal/pkg/version/version.go` |
| 版本命令 | `internal/cmd/version.go` |
| 迁移封装 | `internal/pkg/migrate/migrate.go` |
| 迁移命令 | `internal/cmd/migrate.go` |
| 架构门禁 | `internal/tooling/lint/archcheck/archcheck.go` |
| 注释门禁 | `internal/tooling/lint/commentlint/analyzer.go` |
| 配置漂移门禁 | `internal/tooling/lint/configcheck/configcheck.go` |
| 许可证门禁 | `internal/tooling/lint/licensecheck/licensecheck.go` |
| 文档导出 | `internal/cmd/docs.go`、`internal/tooling/docs` |
| RAG 快照生成 | `cmd/docsnap` |
| 发布与文档规范 | `agent-docs/ops-docs-release.md` |
| 第三方许可证清单 | `THIRD_PARTY_LICENSES.md` |
| 迁移写作指南 | `docs/curated/how-to/write-migration.md` |
