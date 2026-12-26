# zhongkui（钟馗）

> 网络流量采集、标签计算与风险告警平台。

zhongkui 从网络流量出发，完成「采集 → 结构化 → API 识别 → 打标 → 窗口统计 → 风险告警 → 通知」的闭环，并提供多租户管理端与内置 AI 助手。在平台底座之上，重点打磨字段级数据加密、Rego 复杂规则、多源数据接入、AI 编写辅助与双协议流量分析五项能力，适合需要自建流量分析与风险识别能力的团队。

- 许可证：Apache-2.0
- 文档语言：中文
- 文档站点：[docs/.vitepress](docs/.vitepress/config.mts)（`scripts/docs.sh dev` 本地预览）
- 代码规范与架构约束：[AGENTS.md](AGENTS.md)

## 核心能力（平台底座）

| 能力 | 说明 |
| --- | --- |
| 流量采集 | 基于 XDP/wire 抓包，生成结构化流量快照并可靠上报 |
| 协议与指纹 | 解析网络层、HTTP/1.1 与明文 HTTP/2（h2c），提取 TCP/HTTP 指纹 |
| API 识别 | 从流量自动归纳协议 + 路径模板 + 方法 + 状态码的 API 元信息与 API 树，h1/h2 独立身份 |
| 设备指纹与维度聚合 | 按客户端/服务端指纹与通用维度聚合命中，按协议分列 |
| 风险事件 | 按时间窗口聚合标签命中，条件满足即产生风险事件 |
| 通知 | 邮件、Webhook 等渠道，支持租户级模板与发送去重 |
| 多租户 | 租户隔离配置与数据，邀请码引入已有账号，系统租户承载公共知识 |

## 能力清单

> 状态说明：✅ **已实现** 表示当前代码可用；🚧 **规划中** 来自代码中的占位或 TODO，仅表示方向，不构成版本承诺；⛔ **暂不支持** 表示当前版本不提供。

### 1. 网络协议与解析

| 层级 / 能力 | 状态 | 可解析协议与说明 |
| --- | --- | --- |
| 链路层 | ✅ 已实现 | Ethernet、Loopback、Linux SLL、Linux SLL2、PPP、PPPoE、802.1Q / QinQ VLAN、IEEE 802.11（RadioTap / Prism 头，CF / QoS 数据帧）、LLC、SNAP；Raw IP 无链路层，直接从网络层解析 |
| 网络层 | ✅ 已实现 | IPv4、IPv6、IPv6 扩展头（Hop-by-Hop、Routing、Fragment、Destination Options） |
| 隧道与封装 | ✅ 已实现 | IP-in-IP（IPv4）、VXLAN、GRE、Geneve、MPLS；内层按封装协议递归解析 |
| 传输层 | ✅ 已实现 | TCP、UDP |
| 应用层：HTTP/1.x | ✅ 已实现 | HTTP/1.0、HTTP/1.1；请求/响应解析、头字段建模与 HTTP 指纹 |
| 应用层：HTTP/2 | ✅ 已实现 | 明文 h2c，支持 prior-knowledge 与 `Upgrade: h2c`；帧、HPACK、流状态机、时序与正文 |
| 安全传输：TLS 识别 | ✅ 已实现 | 识别 TLS 记录头；未解密的 TLS 流按 `encrypted` 策略丢弃 |
| 安全传输：TLS 解密 | ✅ 已实现 | TLS1.2 / TLS1.3；覆盖 AES-GCM / CBC / CCM 与 ChaCha20-Poly1305 多类套件，仅使用采集机本地 NSS keylog |
| ARP | 🚧 规划中 | 模型占位，尚未产出 ARP 层字段 |
| 其他应用层协议 | 🚧 规划中 | 通用应用层模型构建尚未实现（DNS 等）；HTTP/1.1 与 HTTP/2 已有独立模型 |
| TLS 握手元数据 | ⛔ 暂不支持 | 不建模 SNI / ALPN / 证书 / JA3，也不由平台下发 keylog |
| QUIC / HTTP/3、DTLS、TLS1.0/1.1、0-RTT、KeyUpdate | ⛔ 暂不支持 | 当前不解析 |
| HTTP/2 优先级树与推送校验 | ⛔ 暂不支持 | 只记录 `weight` / `exclusive` 与 `parent_stream_id` / `is_push` |

未列出的网络 / 传输层协议（如 ICMP、ICMPv6、SCTP）不产出逐包模型，解析在记录该层后终止；未列出的应用层载荷不做协议识别。

### 2. 流量采集与接入

| 能力 | 状态 | 说明 |
| --- | --- | --- |
| XDP / AF_XDP 抓包 | ✅ 已实现 | Linux 优先 XDP（Native → Generic），失败降级 AF_PACKET |
| libpcap 抓包 | ✅ 已实现 | macOS 使用 libpcap；其他平台无原生 wire 实现时启动报错 |
| 采集配置 | ✅ 已实现 | BPF 过滤、混杂模式、捕获长度、读超时；BPF 表达式经 libpcap 兜底校验 |
| 抓包快照与上报 | ✅ 已实现 | 分片经 Zstd + AES-GCM 加密后落 S3，经 gRPC Reporter 上报 |
| Reporter 鉴权与完整性 | ✅ 已实现 | Access Key（`reporter` 领域）、TLS、Feedback 逐消息 HMAC checksum |
| 采集侧 keylog 解密 | ✅ 已实现 | 命中密钥的 TLS 流重写为明文；未命中 / 超时 / 不支持直接丢弃并计数 |
| 采集器生命周期 | ✅ 已实现 | 注册、心跳、运行状态与最后上报时间 |
| PCAP 导出与报文级重放 | ⛔ 暂不支持 | 当前不提供导出或回放入口 |

### 3. 第三方数据源（Rego 查询）

| 数据源 | 状态 | 说明 |
| --- | --- | --- |
| PostgreSQL | ✅ 已实现 | 表 / 列自省与只读查询 |
| MySQL / MariaDB | ✅ 已实现 | 表 / 列自省与只读查询 |
| ClickHouse | ✅ 已实现 | 表 / 列自省与只读查询 |
| MongoDB | ✅ 已实现 | 集合查询；不支持自省，需手动填写完整列定义 |
| Redis | ✅ 已实现 | String / Hash / List / Set / ZSet |
| etcd | ✅ 已实现 | 键值查询 |
| SQLite 文件 | ✅ 已实现 | 上传数据库文件，原件经对象存储加密留存 |
| 新类型扩展 | ✅ 已实现 | 实现 `DatasourcePlugin` 并自注册即可扩展 |
| 连通性测试与结构自省 | ✅ 已实现 | 创建前探测与自省，非法配置不落库；MongoDB 除外 |
| 租户隔离与只读保护 | ✅ 已实现 | 每租户独立 SQLite 虚拟表、单次查询行数上限、禁止写操作 |

### 4. 标签、事件与通知

| 能力 | 状态 | 说明 |
| --- | --- | --- |
| Rego v1 标签规则 | ✅ 已实现 | 布尔 / 集合 / 字符串 / 结构化判定，统一产出 `tags` |
| 规则版本与回滚 | ✅ 已实现 | 标签规则与标签事件规则均保留版本快照 |
| 规则校验 | ✅ 已实现 | 语法与契约校验、整组语义编译、dry-run、样例校验、字段 lint 与补全 |
| 外部数据参与判定 | ✅ 已实现 | `sqlite.query(sql, params)` 查询已接入的数据源 |
| 字段级明文解密 | ✅ 已实现 | `crypto.reveal` 受字段级明文权限约束 |
| 事件条件 | ✅ 已实现 | AND / OR / NOT 表达式、阈值、抑制窗口 |
| 事件记录 | ✅ 已实现 | 事件记录、命中明细与规则版本追溯 |
| 邮件通知 | ✅ 已实现 | SMTP，支持 STARTTLS 与隐式 TLS |
| Webhook 通知 | ✅ 已实现 | HTTP POST，支持租户级模板 |
| 通知编排 | ✅ 已实现 | 渠道、目标、通知组、模板、发送记录与去重 |
| 新渠道扩展 | ✅ 已实现 | 通过渠道接口注册新类型 |

### 5. 流量审计与分析

| 能力 | 状态 | 说明 |
| --- | --- | --- |
| 流量列表与详情 | ✅ 已实现 | IPv4 / IPv6 TCP、HTTP/1.1、HTTP/2 |
| 查询能力 | ✅ 已实现 | 时间范围、过滤、排序、字段投影与分页 |
| 明文查看 | ✅ 已实现 | 加密字段默认返回密文；按字段级权限解密查看 |
| 标签展示与统计 | ✅ 已实现 | 标签命中、标签统计与时间热度 |
| API 识别 | ✅ 已实现 | 协议 + 路径模板 + 方法 + 状态码；h1/h2 独立 API 身份 |
| API 聚合 | ✅ 已实现 | API 元信息列表、汇总卡片、API 树与标签统计 |
| 维度聚合与设备指纹 | ✅ 已实现 | 通用维度与客户端/服务端指纹；聚合接口支持按协议过滤，页面按协议分列 |
| API 树人工纠错与锁定 | 🚧 规划中 | 代码中已登记 TODO，暂未提供用户反馈入口 |

### 6. AI 助手

| 能力 | 状态 | 说明 |
| --- | --- | --- |
| 模型接入 | ✅ 已实现 | OpenAI 兼容的对话与向量化模型；支持自定义接入地址与连通性测试 |
| 模型管理 | ✅ 已实现 | 模型登记、档位绑定（对话 / embedding）、参数与出厂值 |
| 会话与回合 | ✅ 已实现 | 会话、回合、SSE 事件流、上下文压缩、挂起 / 审批 / 续跑 / 取消 |
| 长期记忆 | ✅ 已实现 | 按租户隔离，支持抽取、摘要与重嵌入 |
| 知识库 | ✅ 已实现 | Markdown / TXT / DOCX / PDF 入库，向量 + 关键词混合检索、重排与引用 |
| 工具调用 | ✅ 已实现 | 内置工具、前端客户端工具、MCP 工具；写操作经审批卡片确认 |
| 技能 | ✅ 已实现 | 自定义技能（固定参数 / 输入字段）与内置共创技能 |
| 周期性报告 | ✅ 已实现 | cron 调度技能生成报告、对象存储留存、运行历史与订阅 |
| 规则 / 报告共创 | ✅ 已实现 | 内置 Rego 规则共创与周期报告共创技能 |

### 7. 多租户、身份与安全

| 能力 | 状态 | 说明 |
| --- | --- | --- |
| 租户隔离 | ✅ 已实现 | 配置、数据、数据源、通知、AI 知识均按租户隔离；支持暂停租户与内置系统租户 |
| 身份与授权 | ✅ 已实现 | 用户、用户组、角色、RBAC 权限模板、成员关系 |
| 租户邀请 | ✅ 已实现 | 一次性邀请码把已有账号加入指定用户组，账号归属不变 |
| 访问密钥 | ✅ 已实现 | `web` / `reporter` 领域、多租户绑定、有效期与启停、HMAC + 请求体摘要防重放 |
| 字段级明文权限 | ✅ 已实现 | `plaintext:{crypto\|s3}:{model}:{field}` + `READ`，与接口权限解耦 |
| 字段级加密 | ✅ 已实现 | AES-GCM，每字段独立派生子密钥；写入自动加密、读取自动解密 |
| 抓包与正文加密 | ✅ 已实现 | 抓包分片与 S3 正文均为密文落盘 |
| 会话安全 | ✅ 已实现 | 令牌只走 HttpOnly Cookie、绝对会话有效期、服务端退出登录 |
| 口令与限流 | ✅ 已实现 | 口令只存 bcrypt 哈希；Redis 限流不可用时降级为进程内计数 |
| 主密钥管理 | ✅ 已实现 | 支持外部命令 / KMS 获取主密钥 |
| 用户头像 | ✅ 已实现 | 上传 PNG / JPEG / WebP，未上传时按 `unionID` 生成默认 Identicon |

### 8. 部署与运维

| 能力 | 状态 | 说明 |
| --- | --- | --- |
| 运行进程 | ✅ 已实现 | `run web` / `run worker` / `run grpc` / `run capture` |
| 部署方式 | ✅ 已实现 | Linux 二进制 + systemd、Docker Compose、Kubernetes Helm |
| 构建产物 | ✅ 已实现 | amd64 / arm64 二进制、前后端镜像、Release 打包 |
| 依赖存储 | ✅ 已实现 | PostgreSQL + pgvector、ClickHouse、Redis、etcd、S3 兼容存储 |
| 可观测性 | ✅ 已实现 | 健康检查 / `readyz`、OpenTelemetry、系统状态页 |
| ETL 与队列监控 | ✅ 已实现 | 服务器、队列、任务与调度器状态；队列暂停 / 恢复 |
| 演示数据 | ✅ 已实现 | `zki create demo` / `zki clear demo` |
| 文档与 RAG | ✅ 已实现 | 文档生成与校验、RAG 知识快照、许可证与配置漂移检查 |
| 配置广播与选举 | ✅ 已实现 | etcd 配置 / 规则变更广播与 worker 选举 |

## 技术亮点

### 1. 严格的数据加密与保密规范

- **字段级加密**：敏感字段以 AES-GCM 加密存储，每个字段由独立派生的子密钥保护；写入自动加密、读取自动解密。
- **落盘即密文**：抓包分片经 Zstd + AES-GCM 流式管道写出，磁盘与对象存储中不出现明文载荷。
- **明文查看按字段授权**：流量审计默认返回密文与对象存储键；查看明文需具备 `plaintext:crypto:{model}:{field}` / `plaintext:s3:...` 粒度的 RBAC 权限。
- **规则与模型侧不可见**：加密字段进入 Rego 输入文档时序列化为空串；AI 会话、消息、记忆与知识库正文同样加密存储；用户口令只保存 bcrypt 哈希。

### 2. Rego 规则：复杂逻辑与数据处理

- **表达力**：规则以 Rego v1 编写，可组合布尔、集合、字符串与结构化数据判定，统一产出 `tags` 标签集合。
- **工程化校验**：保存前做语法与契约校验，并对整组规则做语义编译以拦截跨规则冲突；输入字段 lint 与编辑器补全由模型元信息自动推导。
- **外部数据参与判定**：规则可调用内置函数 `sqlite.query(sql, params)`，直接查询已接入的第三方数据源，实现跨源关联打标。
- **可验证、可回滚**：提供规则 dry-run 与样例校验；标签规则和标签事件规则均保留版本快照并支持回滚，事件条件支持 AND/OR/NOT 表达式、阈值与抑制窗口。

### 3. 外部数据源接入

- **插件化类型**：内置 Redis、MySQL、PostgreSQL、ClickHouse、MongoDB、etcd 与 SQLite 文件等数据源；实现 `DatasourcePlugin` 接口并自注册即可扩展新类型。
- **接入即校验**：创建前可做连通性探测与表结构自省，前端据此补全 schema；非法配置不会落库。
- **租户隔离**：每个数据源按租户注册为只读 SQLite 虚拟表，连接与凭据互不串扰；单次查询限制行数并禁止写操作。
- **可恢复**：已启用数据源由 worker 重载恢复注册，SQLite 文件原件经对象存储加密留存。

### 4. AI 助手：规则、技能与报告编写辅助

- **规则编写**：内置「风险标签 Rego 规则共创」技能，从风险场景澄清、字段与数据源能力核对，到起草、dry-run 评分，最终经审批创建规则。
- **技能编写**：内置「周期报告技能共创」技能，把报告口径、取数与结构固化为可无人值守运行的技能；自定义技能支持固定参数与输入字段。
- **报告编写**：周期计划按 cron 调度技能生成日报、周报、月报并落对象存储，保留历史运行记录与产出。
- **文档入库**：知识库支持 Markdown、TXT、DOCX 与 PDF，DOCX/PDF 先解析为 Markdown 再切块向量化。
- **安全边界**：写操作以审批卡片确认，AI 工具调用同样受能力白名单、租户与 RBAC 约束。

### 5. 明文 HTTP/2 与 API 识别

- **双协议建模**：HTTP/1.1 与明文 HTTP/2（h2c，prior-knowledge 与 `Upgrade: h2c`）各自独立建模；h2 以流为单位记录帧、HPACK、时序与正文。
- **采集侧解密**：采集端可读取本地 NSS keylog，把命中的 TLS 流还原为明文后进入 h1/h2 解析；密钥只保留在采集机本地，平台不下发。
- **API 识别**：基于流量自动归纳 API 元信息与 API 树，同一路径模板在 h1/h2 下是两条独立 API；「API 聚合」页提供元信息、树形结构与标签统计。
- **设备指纹与维度聚合**：TCP/HTTP 指纹按客户端/服务端维度聚合，支持按协议筛选并在同一签名下分列 http1/http2。

## 架构一览

```text
采集端（XDP/wire）
   │  流量快照 + 可选的本地 keylog TLS 解密
   ▼
Reporter（gRPC） ──► ClickHouse（raw 库）
   │                   └─ 大字段 → S3
   ▼
API 识别（URL 模板 / API 树） ──► API 元信息与协议维度
   ▼
标签引擎（Rego + 窗口统计） ──► 风险事件 ──► 通知服务
   ▲
   │  配置 / 规则 / 数据源
管理端 API（/api/v1） ◄── 浏览器（Vue 3 + Vuetify 3）
   │
   └─ 异步任务 / 配置广播：Redis、etcd
```

各组件职责、数据流与代码地图见[系统总览](docs/curated/explanation/system-overview.md)。

## 部署

三种方式都可以从零完成部署与首次登录，按环境选择：

| 方式 | 适用场景 | 文档 |
| --- | --- | --- |
| Linux 二进制部署 | Linux 物理机、云主机、单机长期运行 | [Linux 二进制部署](docs/curated/tutorials/deploy-binary.md) |
| Docker Compose 部署 | 单机快速试用、演示、内置全部依赖 | [Docker Compose 部署](docs/curated/tutorials/deploy-docker-compose.md) |
| Kubernetes Helm 部署 | 生产集群，连接外部数据库/缓存/对象存储 | [Kubernetes Helm 部署](docs/curated/tutorials/deploy-helm.md) |

二进制 Release 包内含 `core/`（amd64/arm64）、`web/html`（管理端 + 文档站）、`deploys/binary/`（配置与 systemd 示例）与许可证文件。

官方镜像：

- core（web/worker/grpc/capture 共用）：`zhongkui-cn-beijing.cr.volces.com/open-source/zhongkui-core`
- web（nginx 静态站点）：`zhongkui-cn-beijing.cr.volces.com/open-source/zhongkui-web`

镜像为公有，默认无需登录；如使用私有镜像代理，请先 `docker login <registry>`。

三篇部署文档都包含：pgvector 扩展安装、Reporter gRPC 默认启动、OpenTelemetry 接入、管理员创建、验证与常见问题。

## Linux 开发环境

前置：Git 与 curl。克隆仓库后执行一条命令安装其余依赖（Docker、Go 1.27.3、protoc、Node 26 + pnpm 10、libpcap 与 Go 辅助工具）：

```bash
git clone https://gitee.com/olinex/zhongkui.git && cd zhongkui
scripts/install-tools.sh all

# 1. 启动依赖（PostgreSQL / ClickHouse / Redis / etcd / S3）
scripts/dev-containers.sh start
scripts/dev-doctor.sh                # 检查工具链、容器与依赖端口是否就绪

# 2. 生成配置与本地密钥（再按教程替换数据库口令与 S3 凭证）
go run cmd/zki/main.go create default-config -o config.toml
mkdir -p certs
go run cmd/zki/main.go create password-book -o certs/password-book.bin
go run cmd/zki/main.go create tls --name test --dir-path ./certs --ttl 8760h --dns-names localhost

# 3. 执行数据库迁移并创建管理员
go run cmd/zki/main.go migrate up
go run cmd/zki/main.go create user

# 4. 启动管理端与后台 worker（各开一个终端）
go run cmd/zki/main.go run web
go run cmd/zki/main.go run worker
```

打开 `[api]` 配置的地址即可登录。完整步骤、验证方式与常见问题见[Linux 开发环境部署](docs/curated/tutorials/linux-dev.md)。

采集真实流量需要额外启动 `run capture`，并具备抓包权限；原理见[采集链路：从抓包到上报](docs/curated/explanation/capture-pipeline.md)。

## 文档

- 文档总目录：[docs/index.md](docs/index.md)
- 开始使用：[Linux 开发环境部署](docs/curated/tutorials/linux-dev.md) · [Linux 二进制部署](docs/curated/tutorials/deploy-binary.md) · [Docker Compose 部署](docs/curated/tutorials/deploy-docker-compose.md) · [Kubernetes Helm 部署](docs/curated/tutorials/deploy-helm.md) · [教程：从接入流量到 AI 共创（第 0 章起）](docs/curated/tutorials/00-roadmap.md)
- 核心概念：[系统总览](docs/curated/explanation/system-overview.md) · [领域模型](docs/curated/explanation/domain-model.md) · [术语表](docs/curated/explanation/glossary.md)
- 操作指南：[故障排查](docs/curated/how-to/troubleshooting.md) · [数据源插件](docs/curated/how-to/add-datasource-plugin.md) · [通知渠道](docs/curated/how-to/add-notify-channel.md)
- 参考：[参考索引](docs/generated/reference/index.md)

文档按来源隔离：`docs/generated/` 由代码声明生成、禁止手改；`docs/curated/` 由人持有并审校。约定见[文档体系架构与执行规划](docs/curated/explanation/documentation-architecture.md)。

## 构建与测试

```bash
make build                  # 编译到 bin/zki
scripts/check.sh lint       # 注释完备性检查
scripts/check.sh test       # 单元测试
scripts/check.sh bench      # 黄金基准回归（固定 medium 参数，缺环境时跳过；ci.sh --with-services 强制全量）
scripts/benchmark-report.sh offline   # 跑离线切片基准并生成单文件 HTML 报告（reports/benchmark/report.html）
scripts/check.sh docs       # 校验生成文档与代码声明是否一致
scripts/ci.sh               # 以上检查与配置漂移检查的合集

scripts/dist.sh v1.2.3   # 打包 Release：两架构二进制 + 管理端 + 文档站
```

## 目录结构

```text
cmd/zki/            二进制入口
internal/adapter/capture/   抓包、快照与上报
internal/adapter/capture/decrypt/ 采集侧 NSS keylog 驱动的 TLS 解密
internal/adapter/grpc/  上报接收与落库
internal/domain/network/   网络模型、指纹与检测
internal/domain/apitree/   HTTP API 识别与 API 树
internal/domain/tagengine/ Rego 规则、窗口统计与事件判定
internal/domain/notify/    通知模板、渲染与投递
internal/adapter/http/   HTTP 路由、中间件与视图层
internal/domain/ai/        AI 助手运行时
internal/tooling/docs/      文档注册表、生成与检查
internal/models/    领域模型
web/                Vue 3 + Vuetify 3 管理端
docs/               文档（generated / curated）
```

## 兼容性

- 管理端与 worker：Linux、macOS。
- 采集端：Linux（XDP → AF_PACKET 降级，需要内核与抓包权限）与 macOS（libpcap）；其他平台无原生抓包实现。
- 数据库：PostgreSQL、ClickHouse；缓存与队列：Redis；协调：etcd；对象存储：S3 兼容实现。

## 贡献与安全

- 贡献指南：[CONTRIBUTING.md](CONTRIBUTING.md)
- 后续开发计划：[ROADMAP.md](ROADMAP.md)
- 安全策略：[SECURITY.md](SECURITY.md)
- 行为准则：[CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)
- 变更日志：[CHANGELOG.md](CHANGELOG.md)

主仓位于 Gitee，GitHub 为只读镜像；Issue 与 Pull Request 请在 Gitee 提交。

## 许可证

Apache License 2.0，详见 [LICENSE](LICENSE)。第三方组件、版本与许可证全文见 [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md)。
