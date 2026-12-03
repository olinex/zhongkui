# 变更日志

本文件记录面向用户的显著变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，
版本号遵循 [语义化版本](https://semver.org/lang/zh-CN/)。

## [1.0.0-alpha.2] - 2026-12-03

### 修复

- web 镜像新增 `DOCS_SITE_URL` 构建参数：`deploys/containers/web.Dockerfile` 补齐 `ARG` / `ENV` 声明，`scripts/image.sh` 的 web 目标按同名环境变量透传，容器构建同样能生成 `sitemap.xml`；未设置时仍不产出，避免写入错误域名。
- `scripts/chart-publish.sh` 兼容不可写 `HOME`（如 CI 容器常见的 `HOME=/nonexistent`）：自动把 Helm 缓存、配置与数据目录指向可写缓存目录，并在 `--push` 成功后回读 OCI 制品校验 `version` 与 `appVersion`。
- `scripts/gitflow.sh` 在 UTF-8 locale 下 `$version` 紧跟全角标点会被并入变量名，`release finish` 创建标签后以 `unbound variable` 中断；改用 `${var}` 界定变量边界。

## [1.0.0-alpha.1] - 2026-12-02

首个面向 alpha 阶段的预发布版本。接口、数据模型与配置在 `v1.0.0` 之前仍可能发生破坏性变更。

### 新增

- 文档站与控制台支持展示 ICP、公安备案信息：备案号与查询链接由构建期环境变量注入（文档站 `DOCS_ICP_NUMBER` / `DOCS_ICP_URL` / `DOCS_POLICE_NUMBER` / `DOCS_POLICE_URL`，控制台 `VITE_ICP_NUMBER` / `VITE_ICP_URL` / `VITE_POLICE_NUMBER` / `VITE_POLICE_URL`），未配置时整块不渲染，适配内网部署。
- 文档站左侧导航支持收起 / 展开，状态保存在浏览器本地，收起后正文区自动铺满。
- 文档站支持生成 `sitemap.xml`：设置 `DOCS_SITE_URL` 后按页面结构自动生成，URL 自动补上 `DOCS_BASE` 子路径前缀。

### 安全

- 主密钥与密码本改为失败关闭：显式配置的密码本缺失、主密钥短于 32 字节或为模板占位值时启动失败，不再静默回退到随源码公开的内置密码本。
- 浏览器端认证凭据只走 HttpOnly Cookie：登录与刷新响应不再返回 JWT 明文，前端不再把令牌写入 localStorage，也不再注入 `X-Jwtoken`；新增 `/api/v1/user/sign-out` 用于服务端清除 Cookie。服务端仍接受 `api.auth.headerName` 指定的请求头，该通道仅面向自动化客户端。
- 默认 CSP 收紧为仅同源脚本与同源连接，移除 `script-src *` 与内联脚本放行。
- 会话新增绝对有效期（`api.auth.tokenMaxLifetime`，默认 168h），滑动刷新不再无限续期。
- 访问密钥签名原文加入请求体 SHA-256 摘要；Reporter Feedback 流新增逐消息 HMAC checksum，服务端逐条校验。
- 文档导入在解析前校验文件头魔数；DOCX 正文解压上限 64 MiB，PDF 页数上限 2000 页。
- Redis 故障时登录与找回密码限流降级为进程内计数，不再直接放行。
- Helm 默认开启 Reporter gRPC TLS（Chart 自动生成自签证书并在升级时复用），Cookie 默认 `Secure`，Redis 口令为空时渲染失败。
- gRPC 反射服务默认关闭；LLM/MCP 出网只拦截云元数据等链路本地地址。
- 部署制品固定第三方镜像版本/digest（RustFS、OTel Collector），Compose 要求显式指定发布 tag；静态站点补齐安全响应头。

### 变更

- **破坏性**：登录、刷新、资料修改、邮箱变更接口的响应由 `{ token }` 改为 `{ expiresAt }`；自动化调用请使用访问密钥。
- **破坏性**：`X-Access-Key` 签名原文由 `timestamp/nonce/method/body` 改为 `timestamp/nonce/method/bodyDigest`，旧客户端需同步升级。
- **破坏性**：`reporter.v1.FeedbackRequest` 新增 `checksum` 字段，服务端强制校验，采集端与服务端需同版本升级。
- 授权信息接口新增当前用户信息、令牌过期时间与签发时间，供前端在无法解析令牌时恢复会话。
- `web/.env.development` 与 `docs/.env.development` 默认注入示例备案号，本地 `pnpm dev` 即可看到页脚备案信息；生产构建仍只在显式传入环境变量时展示。
- `deploys/containers/web.Dockerfile` 新增备案相关构建参数（`VITE_ICP_*`、`DOCS_ICP_*`），默认空值即不展示。

### 修复

- `scripts/gitflow.sh` 的 `release finish` / `hotfix finish` 不再只按提交血缘判断合入：Gitee 使用 Squash 或 Rebase 合并会重写提交 SHA，重复执行时始终停在“创建 PR”一步。现改为先按 patch-id 比较、再按改动内容比对，合并后可正常创建标签。

## [0.0.0-alpha.1] - 2026-11-15

首个内部测试版本，完成「采集 → 结构化 → 打标 → 窗口统计 → 风险告警 → 通知」闭环。

### 新增

- 流量采集：基于 XDP/wire 抓包，生成结构化流量快照并经 gRPC 上报。
- 协议与指纹：解析网络层与 HTTP 传输模型，提取可用于匹配的指纹。
- 标签规则：以 Rego 规则打标，支持历史版本与回滚。
- 风险事件：按时间窗口聚合标签命中并产生风险事件。
- 通知：邮件、Webhook 等渠道，支持租户级模板与发送去重。
- 多租户：租户隔离配置与数据，系统租户承载公共知识。
- 管理端与 worker：HTTP API、异步任务与配置广播。
- 内置 AI 助手：会话、长期记忆、知识库检索、工具调用与人工审批。
- 文档体系：`docs/generated/` 与 `docs/curated/` 来源隔离，提供 VitePress 站点。
- 版本管理：SemVer + annotated tag，`make release` 统一发布流程。

[1.0.0-alpha.2]: https://gitee.com/olinex/zhongkui/releases/tag/v1.0.0-alpha.2
[1.0.0-alpha.1]: https://gitee.com/olinex/zhongkui/releases/tag/v1.0.0-alpha.1
[0.0.0-alpha.1]: https://gitee.com/olinex/zhongkui/releases/tag/v0.0.0-alpha.1
