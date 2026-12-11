# 变更日志

本文件记录面向用户的显著变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，
版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

## [0.1.0-alpha.1] - 2026-12-11

项目初始化版本，对应首个预发布 tag `v0.1.0-alpha.1`。本版本完成「采集 → 结构化 → API 识别 → 打标 → 窗口统计 → 风险告警 → 通知」闭环，并提供多租户管理端、内置 AI 助手与完整的文档/部署体系。接口、数据模型与配置在 `v0.1.0` 之前仍可能发生不兼容变更。

### 新增

- 流量采集：基于 XDP/wire 抓包，支持 BPF 过滤、混杂模式与快照分片，经 gRPC Reporter 上报；Linux 支持 XDP → AF_PACKET 降级，macOS 支持 libpcap。
- 协议解析：链路层 Ethernet / Loopback / Linux SLL / SLL2 / PPP / PPPoE / 802.1Q / 802.11 / LLC / SNAP / Raw IP；网络层 IPv4 / IPv6 及扩展头；传输层 TCP / UDP；隧道 IP-in-IP / VXLAN / GRE / Geneve / MPLS。
- HTTP 解析：HTTP/1.0、HTTP/1.1 与明文 HTTP/2（h2c，prior-knowledge 与 `Upgrade: h2c`），支持 HTTP/2 帧、HPACK、流状态机与时序建模。
- 采集侧 TLS 解密：读取采集机本地 NSS keylog，将命中的 TLS1.2/1.3 流还原为明文后进入 HTTP 解析；无法解密的流丢弃并记录统计。
- API 识别与聚合：从流量归纳协议 + 路径模板 + 方法 + 状态码的 API 元信息与 API 树，h1/h2 独立身份；管理端提供「API 聚合」页。
- 流量审计：IPv4/IPv6 TCP、HTTP/1.1、HTTP/2 列表与详情，支持字段投影、过滤、排序与字段级明文查看。
- 维度聚合与设备指纹：按客户端/服务端指纹与通用维度聚合标签命中，支持按协议过滤与分列。
- 标签规则：Rego v1，支持 dry-run、样例校验、字段 lint/补全、规则版本与回滚。
- 风险事件：事件条件支持 AND/OR/NOT、阈值与抑制窗口，保留事件规则版本、事件记录与命中明细。
- 通知：邮件（SMTP / STARTTLS / 隐式 TLS）与 Webhook，支持通知渠道、目标、组、租户级模板、发送记录与去重。
- 第三方数据源：PostgreSQL、MySQL/MariaDB、ClickHouse、MongoDB、Redis、etcd、SQLite 文件；支持连通性测试、结构自省（MongoDB 除外）与只读虚拟表查询。
- 多租户与权限：租户隔离与暂停、系统租户、用户/用户组/角色/RBAC、邀请码加入租户、字段级明文权限。
- 访问密钥：web/reporter 领域、多租户绑定、有效期与启停、HMAC 与请求体摘要防重放。
- AI 助手：OpenAI 兼容对话与向量化模型、模型登记与档位绑定、会话/SSE/上下文压缩/挂起续跑、长期记忆、知识库混合检索与重排、内置/客户端/MCP 工具、审批与技能。
- 周期报告：按 cron 调度技能生成报告，落对象存储并保留运行历史与订阅关系。
- 知识库文档解析：支持 Markdown、TXT、DOCX、PDF，统一解析为 Markdown 后切块向量化。
- 用户头像：支持上传 PNG / JPEG / WebP，未上传时按 `unionID` 生成默认 Identicon。
- 演示数据：`zki create demo` / `zki clear demo` 注入与清理带 `demo-` 前缀的演示租户。
- 管理端与运维：web/worker/grpc/capture 进程、异步任务与 etcd 配置广播、ETL/队列监控、健康检查、OpenTelemetry、系统状态页。
- 部署与发布：Linux 二进制 + systemd、Docker Compose、Kubernetes Helm；amd64/arm64 构建；文档站与 RAG 知识快照。
- 文档站：支持 ICP/公安备案信息注入、导航收起与 sitemap 生成。

### 安全

- 字段级 AES-GCM 加密，每个字段独立派生子密钥；抓包分片与 S3 正文均以密文落盘。
- 浏览器端令牌只走 HttpOnly Cookie，登录/刷新响应不返回 JWT 明文；支持服务端退出登录。
- 会话新增绝对有效期，滑动刷新不再无限续期；用户口令只保存 bcrypt 哈希。
- 访问密钥签名覆盖请求体 SHA-256 摘要；Reporter Feedback 逐消息 HMAC checksum。
- 默认 CSP 收紧为同源；文档导入校验文件头魔数，DOCX 解压上限 64 MiB、PDF 页数上限 2000 页。
- Redis 故障时登录与找回密码限流降级为进程内计数。
- Helm 默认开启 Reporter gRPC TLS、Cookie 默认 `Secure`，gRPC 反射服务默认关闭；LLM/MCP 出网拦截云元数据等链路本地地址。
- 主密钥与密码本失败关闭；支持通过外部命令/KMS 获取主密钥。

### 说明

- 这是项目初始化版本，不提供从更早版本升级的兼容性保证。

[0.1.0-alpha.1]: https://gitee.com/olinex/zhongkui/releases/tag/v0.1.0-alpha.1
