# 系统总览：组件、数据流与部署拓扑

> 状态：已校对
> 责任人：@olinex
> 依据：`internal/adapter/capture`、`internal/adapter/grpc`、`internal/adapter/worker`、`internal/adapter/http`、`internal/domain/tagengine`、`internal/domain/notify`、`internal/app/provider`

本页回答三个问题：系统由哪些进程组成、一次采集到告警的数据怎么流动、改动某处代码时应该先看哪个包。字段级细节不在此展开，见「领域模型」与生成参考页。

## 1. 一句话架构

zhongkui 是一个多租户的网络流量采集与分析平台：采集端抓包并生成流量快照，经 Reporter 写入原始库与对象存储；标签引擎按 Rego 规则给流量打标签，再按时间窗口聚合触发风险事件；通知服务把事件投递到配置的渠道。管理端 API 负责配置与查询，AI 运行时在同一套权限与租户边界内提供问答与检索。

## 2. 运行组件

| 组件 | 启动方式 | 职责 | 关键代码 |
| --- | --- | --- | --- |
| 管理端 API | `zki run web` | 提供 `/api/v1` 接口、鉴权、功能开关、配置与查询 | `internal/adapter/http` |
| 后台 worker | `zki run worker` | 消费异步任务：数据源重载、标签引擎、流水线、API 树学习、周期报告、选举等 | `internal/adapter/worker` |
| 采集端 | `zki run capture` | 基于 XDP/wire 抓包、生成流量快照并上报 | `internal/adapter/capture` |
| 采集侧 TLS 解密 | 随采集端运行 | 读取本地 NSS keylog，把命中的 TLS 流重写为明文报文 | `internal/adapter/capture/decrypt` |
| Reporter gRPC | `zki run grpc` | 接收采集端上报，写入原始库与对象存储 | `internal/adapter/grpc` |
| 标签引擎 | 随 worker 运行 | 执行 Rego 规则、按窗口聚合、产生标签事件 | `internal/domain/tagengine` |
| 通知服务 | 随 worker/管理器调用 | 解析目标、渲染模板、投递并记录发送结果 | `internal/domain/notify` |
| AI 运行时 | 随 web 进程按需启用 | 会话、工具调用、检索增强与流式输出 | `internal/domain/ai` |

所有进程通过 `internal/app/provider` 统一装配依赖（数据库、Redis、etcd、S3、AI 运行时等），资源生命周期由注入器管理。

## 3. 两条主数据流

### 3.1 采集到告警

```text
采集端抓包
  → 生成流量快照（链路层 / 网络层 / HTTP/1.1 / HTTP/2 等模型）
  → 采集侧按本地 NSS keylog 解密命中的 TLS 流（可选，失败流丢弃）
  → Reporter 接收
      ├─ 原始数据写入 raw 库（ClickHouse）
      └─ 大字段（如报文体）写入 S3 兼容对象存储
  → API 识别阶段归纳 URL 模板并回填 api / api_id / api_confidence
     （HTTP/1.1 与 HTTP/2 按协议各自成为独立 API；API 树在 worker 中持续学习）
  → 标签引擎读取目标模型、执行 Rego 规则
  → 打标结果写入标签记录，并由物化视图展开维度聚合（dimension_summings）
  → 按时间窗口聚合统计
  → 命中条件产生标签事件（风险）
  → 通知服务按事件模板渲染并投递到通知渠道
```

关键边界：

- 规则只能读取模型暴露的输入文档，加密字段对规则不可见。
- 窗口统计与事件判定在标签引擎内完成，通知只消费事件，不参与判定。
- 原始数据与管理数据分库：ClickHouse 承载高写入流量，PostgreSQL 承载配置与业务实体。

### 3.2 管理面读写

```text
浏览器 → /api/v1（鉴权 + 租户中间件）→ 视图层 In/Out → 领域服务/存储
```

- 每个请求都带租户语义；跨租户读取必须经统一的作用域函数解析。
- 视图层负责入参/出参结构与校验，不承载业务规则。
- 所有接口在注册期声明用途与入参/出参元信息，供文档与 AI 能力目录复用。

## 4. 存储与外部依赖

| 依赖 | 用途 | 配置段 |
| --- | --- | --- |
| PostgreSQL（core） | 配置、用户、规则、标签、通知、AI 元数据 | `[database.core]` |
| ClickHouse（raw） | 原始流量数据：逐包/传输模型、HTTP/2、API 元信息与 API 树、标签/维度聚合 | `[database.raw]` |
| Redis | 缓存与异步任务队列 | `[redis.cache]`、`[redis.pipeline]` |
| etcd | 配置与规则变更广播 | `[etcd]` |
| S3 兼容存储 | 抓包快照与大字段 | `[s3]` |
| gRPC Reporter | 采集端与 Reporter 通信 | `[grpc.server.reporter]`、`[grpc.client.reporter]` |

本地开发可用 `scripts/dev-containers.sh start` 启动同名容器，用 `scripts/dev-doctor.sh` 检查工具链、容器与端口是否就绪；`zki describe config` 打印全部配置项，`zki describe deps` 探测连通性。

## 5. 多租户与边界

- **租户是租户边界**：配置、规则、数据源、通知、AI 文档与记忆都按租户隔离。
- **成员关系与邀请**：账号的归属租户与成员关系相互独立；用户通过带租户维度的成员关系加入用户组取得权限，已有账号可凭一次性租户邀请自助加入其他租户，账号归属不变。
- **系统租户**：代码声明的公共知识（接口目录、生成文档）写入内置系统租户，对所有租户只读可见；该租户禁止删除。
- **认证与授权**：管理端统一鉴权，接口级授权由策略中间件执行；权限点按接口层分 `web:`（HTTP）、`grpc:`（gRPC，动作 `INVOKE`）两类前缀。采集端 Reporter 的 Watch / Feedback 同样走资源级授权（凭据领域须含 `reporter`，账号须在采集器租户持有对应权限点）。
- **字段级明文边界**：流量字段的明文查看是独立的字段权限（`plaintext:{crypto|s3}:{model}:{field}` + `READ`），与接口读权限解耦；S3 正文对象键带租户前缀，读取前校验键内租户，避免跨租户读取。
- **规则输入脱敏**：敏感字段在进入 Rego 输入文档前被剔除，规则只能通过 `crypto.reveal` 获取明文，且只允许规则写入期已授权的字段；AI 工具调用不绕过这套边界。
- **双协议独立身份**：HTTP/1.1 与 HTTP/2 使用独立的传输模型与表；API 树在方法节点前插入协议节点，同一路径模板在两个协议下是两条 API 元信息。维度、指纹与标签统计按协议过滤，未指定协议时覆盖两者。

## 6. 代码地图

| 目录 | 职责 |
| --- | --- |
| `cmd/zki` | 二进制入口 |
| `internal/cmd` | Cobra 命令与子命令装配 |
| `internal/adapter/capture` | 抓包、快照生成、上报 |
| `internal/adapter/capture/decrypt` | 采集侧 NSS keylog 驱动的 TLS 解密与明文重写 |
| `internal/adapter/grpc` | 上报接收与落库 |
| `internal/domain/network` | 网络层模型、指纹与检测器 |
| `internal/domain/apitree` | HTTP API 识别、协议节点与 API 树学习 |
| `internal/tooling/demo` | 演示数据注入与清理 |
| `internal/models` | 数据模型与存储映射 |
| `internal/domain/tagengine` | Rego 规则、窗口统计、事件判定 |
| `internal/domain/notify` | 通知模板、渲染、投递 |
| `internal/adapter/worker` | 异步任务与处理器注册 |
| `internal/adapter/http` | HTTP 路由、中间件、视图层 |
| `internal/domain/ai` | Agent 运行时、检索、记忆、工具 |
| `internal/tooling/docs` | 文档注册表、生成与检查 |
| `internal/app/provider` | 依赖注入与生命周期 |
| `internal/pkg/docconv` | Markdown / TXT / DOCX / PDF 文档解析，供知识库入库使用 |
| `internal/pkg` | 通用工具包（pipeline、enum、errors 等） |
| `web` | Vue 3 + Vuetify 3 管理端 |

> 说明：上表是手工维护的稳定地图；每个包的符号细节以 `docs/generated/reference/` 下的自动生成页为准。

## 7. 延伸阅读

- [领域模型：实体、关系与生命周期](domain-model.md)
- [采集架构：wire/XDP、快照与上报](../../generated/explanation/capture-architecture.md)
- [明文 HTTP/2 采集与建模](http2-plaintext-pipeline.md)
- [教程第 0 章：教程总览与系列路线](../tutorials/00-roadmap.md)
- [异步任务与队列](../../generated/explanation/async-worker.md)
- [管理端分层与视图 In/Out 解耦](../../generated/explanation/manager-layering.md)
- [依赖注入与生命周期](../../generated/explanation/dependency-injection.md)

## 8. 首版能力边界（Known Limitations）

- **ARP 解析未实现**：`internal/models/network` 保留 ARP 模型占位，当前不产出 ARP 层字段，标签规则无法按 ARP 维度匹配。
- **TLS 握手元数据不建模**：后端 `decodeTLS` 跳过 TLS 层，只保留到传输层，不生成 TLS 版本、套件、证书、SNI 或 JA3 字段；应用层规则处理 pcap 中的明文报文，包括采集侧按本地 keylog 解密后重写的报文。采集侧解密只读取采集机本地 NSS keylog，平台不下发密钥或解密配置；仅覆盖 TLS1.2/1.3 的已登记套件，未命中、超时或不支持的流在采集侧丢弃。到达后端的未解密 TLS 流由 `encrypted` 检测器丢弃。
- **应用层模型构建为占位**：`builder.go` 的应用层构建返回 nil，抓包落库不包含通用应用层模型；需要应用层字段时请以 HTTP/1.1 与 HTTP/2 传输模型为准。
- **API 树缺少人工纠错**：API 识别按流量自动归纳 URL 模板与节点，暂不提供「用户反馈归纳是否正确、强制排除或锁定某个 API」的入口（`internal/domain/apitree/http/tree.go` 已登记该能力缺口）。
- **出网守卫只拦截元数据地址**：LLM 端点与 MCP 服务器允许访问私网/环回地址（常见于 VPC 与集群内部署），但链路本地地址（含云元数据）一律拒绝，且在拨号阶段按校验过的 IP 建连，避免 DNS 重绑定绕过；Webhook 仍使用更严格的「全私网拒绝」策略。
- **访问密钥请求体上限 8 MiB**：访问密钥签名需要覆盖请求体摘要，超限请求会被拒绝；大文件上传应使用浏览器登录态（HttpOnly Cookie）通道。
- **限流降级为单实例计数**：Redis 不可用时登录/找回密码改用进程内固定窗口计数，多实例部署下各节点独立计数（仍受同一阈值约束，不会退化为不限流）；同时 `/readyz` 会因 Redis 不可达而失败，编排层应停止向该实例转发新流量。
- **文档站 CSP 单独放宽**：VitePress 需要内联脚本完成主题与搜索初始化，`/docs/` 的 `script-src` 保留 `'unsafe-inline'`；控制台页面仍使用严格同源 CSP，二者作用域互不影响。高安全部署建议把文档站放到独立域名或端口，避免与控制台共享会话 Cookie。

