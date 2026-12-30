# 平台域规范（加密 / 认证 / RBAC / 标签 / 数据源 / 观测 / 采集 / 列表）

文内「见「X」」指本册同名小节或根 `AGENTS.md`；跨册引用会写明文件名。

## 摘要（先读这一节；足够即止）

- 加密列 `serializer.Crypto`（BYTEA 可空，offset 全局唯一）；摘要列 `serializer.Hash`（HMAC-SHA256）；S3 键列 `serializer.S3Crypto`。
- 地图更新与本地结构体 Scan 不解密：加密字段必须走「结构体 + `Select(列)`」；扫描容器须内嵌模型。
- S3 对象键带 `{tenant}.` 前缀，读取 / 复制前必须做对象级租户授权。
- 认证：密钥加载失败关闭；浏览器只用 HttpOnly Cookie；Access Key 签名覆盖 body digest；安全头固定。
- RBAC：用户 → 用户组 → p 行；角色不参与鉴权；p 行只由物化服务写入；`system` 是平台租户；撤权收敛上界 5 分钟。
- 标签引擎：`package zki` + `tags`；两层校验；运行期样例是写入硬门禁；`crypto.reveal` 字段级授权；`sqlite.query` 双注册。
- 数据源：插件 `init()` 自注册；类型键单一来源；schema 必填；租户独立池；下推必须是真实匹配行的超集。
- HotSync：新增变更域必须绑定 `Reconciler`；禁止自建广播 / 监听；事件只带信号；兜底周期显式声明。
- 可观测：指标名与属性只在 `internal/domain/metrics`；常开双写；delta 落库；无内置判定阈值；分布不得用均值替代。
- 采集：统一 `wire.Wire`；先落盘 `.zkcn` 再上传；上传失败走进程内 outbox，导入入队按对象键幂等；XDP 按 RX 队列 fan-out 并合流、空闲用 poll + need_wakeup；gRPC Watch / Feedback；状态键带租约；ClickHouse 用跳过索引。
- 批量：集合化动作用 `POST /{resource}/{action}`；`FlexList` 1..100；`BatchResultOut` 结构化失败；幂等语义固定。
- 投影：`fields` 非空即投影，`selectFields` 必须全覆盖；同行列禁止循环回填；跨行补全禁止 N+1。
- 关键词：条件恒 AND；单个带括号 OR 组；白名单来自 `filterByFields`；禁用 `greedy`。
- 密码重置：防枚举、按来源 IP 限流、令牌只存摘要、单次有效、不可用语义固定。
- 细则见下文各节。

## 细则

### 字段级加密存储（Field Encryption）

- **加密列用 `serializer.Crypto`**：敏感字段声明为 `*serializer.Crypto` 并带 `crypto:"mode=\"aes-gcm\",offset=...,length=..."` tag，SQL 列类型 `BYTEA` 且可空（`001_init.sql` 的 `COMMENT` 标注 `stored encrypted with the crypto serializer`）；写路径赋值 `serializer.NewCrypto([]byte(...))`，读路径取 `string(field.Value())`（`Value()` 对 nil 安全）。密钥派生路径为 `CryptoFieldTag` → `GetKeyDerivation` → `DeriveChildKey(offset,length)`。
- **`offset` 全局唯一且不越界**：须满足 `offset + max(key.MinKeyLength, length) <= key.PasswordBookSize`，否则密钥派生回绕甚至 panic；新增/调整 `crypto`/`hash`/`s3crypto` 字段由 `internal/pkg/crypto/field_offset_test.go`（AST 扫描 `internal/models`）守卫标签与序列化类型的绑定、offset 跨三类标签的唯一性与边界。
- **AI 会话全链路一并加密**：同一隔离域内的会话内容不得留下明文旁路，`agent_messages.payload/citations_json`、`agent_interactions.payload`、`agent_sessions.summary`、`agent_session_compactions.summary`、`agent_runs.pending_calls/citations`、`agent_messages.content/draft_json` 一律按上述口径加密。`agent_runs.pending_calls/citations` 落库为可空 `BYTEA`（无 DB 侧 JSONB 路径查询能力，现有读写仅整列存取，无此需求）；`agent_sessions.title` 保留明文（列表展示与检索语义）。
- **摘要字段用 `serializer.Hash` + 带密钥 HMAC**：用于去重/陈旧判定的摘要字段声明为 `serializer.Hash` 并带 `hash:"offset=...,length=..."` tag（SQL 列 `CHAR(64)`，ClickHouse `String`），写路径赋值 `serializer.NewHashDigest(...)`，读路径与出参取 `field.Digest()`；禁止裸 `sha256`（防离线爆破）。摘要算法在代码层固定为 HMAC-SHA256，`hash` 标签只含 offset/length，不含 `mode`；序列化器只做 string/[]byte 互转、nil 安全与 JSON，并校验字段类型为 `serializer.Hash` 且携带 `hash` 标签（`Scan`/`Value` 均校验）。摘要须在写库前预计算（确定性，可等值匹配与建唯一索引），故不可复用可逆且随机的 `serializer.Crypto`。一次性摘要用 `crypto.DigestForField`；正文等体积大、无法一次性持有的流式摘要用 `crypto.HashKeyForField` 派生密钥后自行 `hmac.New(sha256.New, key)` 计算，且摘要与 S3 对象键同源时须同批改为 HMAC，避免明文摘要经列值泄漏内容指纹。
- **S3 对象键列用 `serializer.S3Crypto`**：字段类型为 `serializer.S3Crypto` 并带 `s3crypto:"offset=...,length=32"` tag（列内只存对象键，ClickHouse `String` / PostgreSQL `VARCHAR`），对象内容固定经 `ZstdAESGCMPipeline`（zstd + AES-GCM）加密后存 S3。密钥由 `crypto.S3CryptoKeyForField`（网络模型传 `"json"`，无 json 标签的 AI 模型传 `""`）或模型 `ObjectCryptoKey()` 派生；同一对象的上传、读取与删除必须使用同一字段密钥，`ObjectCache.Store/Materialize/Open/Remove` 显式传入该密钥。SQLite 数据源文件使用专属密码本派生密钥（`sqliteObjectCryptoKeyOffset`），其余键由代码计算、未分配专属密钥的对象才传 `nil` 使用 S3 默认管道密钥。序列化器只做对象键的类型化封装与 JSON 兼容（零值输出 `""`），不做任何 S3 I/O；`s3crypto` 标签只含 offset/length，算法与管道在代码层固定。
- **S3 对象键带租户前缀（对象级授权的唯一依据）**：流量正文与样例副本的对象键末段一律以 `{tenant}.` 开头——`body/request|response/{tenant}.{hash}.{ext}`、`sample/{model}/{uid}/{tenant}.{field}.{ext}`（约定与解析见 `internal/pkg/s3/key.go`）。读取 / 服务端复制前必须解析键内租户并与目标记录租户比对（`tagengine.TenantObjectAuthorizer`、`views/utils.AuthorizeTrafficBodyObject`），字段级权限只说明「可看该字段」、不说明「可看任意对象键」；禁止为此回查业务表。租户名不允许含 `.`（首个 `.` 即分隔符），新增对象键构造必须复用同一约定。键格式变更必须同步修正种子样例与既有数据：历史键解析出的租户不匹配会被对象级授权静默拒绝（首个版本发布后，改为新增数据修复迁移，不在已应用的迁移里原地改数据）。
- **`map` 更新绕过序列化器**：`Updates(map[string]any{...})` / `Update(col, v)` 不经 field serializer，明文直写；加密字段必须走「结构体 + `Select(列...)`」更新以触发序列化器（先例见 `internal/domain/ai/memory/store.go`、`internal/adapter/http/views/ai/knowledge.go`、`internal/adapter/worker/handlers/knowledge/parse.go`）。
- **`Scan` 到本地结构体不解密**：检索/汇总行结构体须内嵌模型结构体（如 `struct{ ai.KnowledgeChunk; Score float64 }`）以继承 serializer tag，否则静默拿到密文。
- **已接受的残留明文**：全文检索列 `tsvector`（`search`）、向量列 `embedding`、`title` 保持明文可检索语义，不得写入需加密的正文；业务 Out 直接返回明文字段，无需注册 `plaintextModels`（后者仅用于前端持有密文时的 RBAC 解密查看）。
- **checkpoint 负载加密**：`agent_checkpoints.payload` 为 eino 引擎现场的加密列（crypto 序列化器），与 `agent_runs` 的业务挂起元数据成对存在；新架构下不存在运行事件表。

### 认证与密钥加载安全基线（Security Baseline）

- **密钥加载失败关闭**：显式配置的 `crypto.password_book_path` 缺失、不可读或大小不符必须启动失败，禁止回退内置密码本；主密钥强度由配置结构体 `binding:"required_if=Source config,secretKey"` 在 `config.ExtractConfig` 阶段校验（≥32 字节、拒绝模板占位值），不得在 provider 内另行实现强度判断。
- **浏览器端认证凭据只走 HttpOnly Cookie**：登录 / 刷新响应不得返回 JWT 明文，前端不得把令牌写入 localStorage / sessionStorage 或注入 `X-Jwtoken`；退出登录由服务端下发过期 Cookie。需要脚本可读的会话信息（用户标识、过期时间）由授权信息接口下发。服务端 `getPureToken` 仍按 `api.auth.headerName` 读取请求头（默认 `X-Jwtoken`）并回退 Cookie，该请求头通道仅面向自动化客户端，禁止在浏览器端使用。
- **Access Key 签名必须覆盖请求体摘要**：`SignHTTPAccessKey` 的 `bodyDigest` 由 `auth.DigestBody` 生成，服务端 `AuthenticateAccessKey` 同口径校验；新增签名调用点必须同步服务端校验，gRPC 客户端流须对每条消息计算 checksum。
- **静态站点安全头与 API 同源约束**：`deploys/binary/nginx.conf.template` 必须保留 CSP / XFO / nosniff 等响应头；控制台页面 `script-src` 只允许 `'self'`，VitePress 文档站单独放宽并注明原因。

### RBAC 模型与租户自治（权限模板 / 角色 / 用户组 / 用户）

- **四层概念**：权限模板 `rbac_policy_templates` 是一个「对象 + 动作」的可授权点；角色 `roles` 是一组权限模板的集合；用户组 `groups` 是一组用户 + 一组关联角色；用户 `users` 是登录身份。鉴权链固定为 `用户 → 用户组 → p 行`。
- **角色不参与鉴权**：Casbin 的 `p.sub` 恒为用户组节点 `group:<owner_tenant>/<name>`，`g` 只连接用户与用户组；角色不出现在 `p` / `g` 中，只是写入期「快速给用户组加减一组权限」的工具。
- **物化不变量**：用户组的 `p` 行必须等于其关联角色权限模板的并集；系统组（`owner_tenant=system`）与共享组（`*`）物化在 `nsp="*"`，租户组物化在其归属租户。关联 / 取消角色、角色增删模板、角色 / 用户组删除都必须触发重新物化，差量幂等。
- **单一写入口**：`p` / `g` 行一律经 Casbin 引擎写入；`p` 行只由物化服务（`admin` 包 `reconcile*` / `ReconcileAllGroups`）写入，禁止直接改表。新建用户只写 `users` 行，成员关系由调用方经引擎分配。
- **创建即赋权**：`role/create` 可同时提交 `permissions`（`target` + `action` 列表），角色行与 `role_permissions` 在同一事务内写入，任一模板不存在或不可授予（同「防提权不变量」）即整体回滚；新角色尚无用户组引用，故创建不需要重新物化、也不需要广播策略变更。前端新建角色弹窗直接内嵌权限模板编辑，不要求「先建空角色再逐个添加」。
- **仅认证路由不挂载授权**：`Authorize` 内不得按路径开“仅认证”例外；`/user/self` 与 `/admin/enum` 在注册时使用 `AccessControl.Authenticated` 链（不含授权中间件），仅认证接口不得注册权限模板。`OPTIONS` 元信息请求按「方法 + 登记」放行：只有经 `views.RegisterApi` / `RegisterListApi` 登记到 `internal/adapter/http/metaroute` 的路径，`Authorize` 才直接返回通过；未登记的 `OPTIONS` 与其他请求一样走完整鉴权（fail-closed），避免把业务处理器挂到 `OPTIONS` 上绕过授权。CORS 预检则由 `secure.go` 的 CORS 中间件在进入业务分组前终止。
- **租户来源与优先级**：当前租户按 HTTP 请求头（`X-Tenant`）→ 查询参数（默认 `tenant`）→ Cookie（默认 `tenant`）的顺序解析，请求头优先；请求体与列表筛选元信息不得承载当前租户。解析（`TenantResolveMiddleware`）与校验（`TenantMiddleware`）分离：前者只提取，后者判定存在性与生命周期。
- **访问控制链单一装配点**：全部鉴权链路固化为 `views.AccessControl` 的五条具名链，且只在 `manager.RouteRegister` 内定序——`Public`（无鉴权：公共接口）、`Login`（凭据签发：仅注入认证器，登录 / 刷新令牌）、`Authenticated`（仅认证、无租户：`/user/self`、`/admin/enum`）、`Tenant`（普通租户）、`SystemTenant`（固定 system 的平台接口）。业务域只按名引用（`group.Group(path, access.Tenant...)`；单条路由用 `access.Login.Then(handler)...`），禁止在 `register.go` 手写中间件、直接引用裸中间件实例或另造组合方法。租户链顺序固定为「租户提取 → 租户校验 → 认证（凭据在租户范围内自检）→ RBAC 策略注入 → 授权」。语义上只能在某个租户下执行的平台接口（`/admin/llm`（即 llm 域）、`etl`）使用 `SystemTenant`（其前缀为 `FixedTenantResolveMiddleware`）：请求显式携带其他租户时在提取层直接以 `1411` 阻断，未携带则注入 `system`。超级管理员不单独成链：超管能力由 Casbin 通配模板（`*`）表达，平台级接口仍走 `SystemTenant` 的 RBAC 判定。
- **视图依赖边界（注册期注入试点）**：与请求无关的静态依赖（数据库 / S3 / etcd / 管道 / 标签引擎 / AI 运行时 / RBAC 策略引擎等）以 `views.Deps` 在路由注册期注入，handler 用 `views.Bind(deps, handler)` 绑定，请求期直接使用；请求级事实（用户 / 租户 / 租户状态 / 日志器 / 本地化器）仍经 `middlewares.GetXxx(c)` 取，两类不得混用。视图层全部业务域（`etl`、`plaintext`、`notification`、`datasource`、`tag`、`admin`、`ai`、`traffic`、`llm`、`user`）及全局 `features/list` 共用同一 `views.Deps`；配置实例与依赖注入容器同属静态依赖，但不得以容器形式进入视图层：由 provider 层在启动期解析配置、构造探测登记表并组装领域管理器（如 `Deps.Health` 封装服务目录查询与依赖探测），视图层只消费成品实例，不得持有 viper 或 `do.Injector` 做请求期动态解析。禁止为静态依赖新增注入中间件。数据库依赖（`Deps.Core` 核心库 / `Deps.Raw` raw 库，类型均为 `views.DBDeps`）必须以 `DBDeps.Database(c)` 取用——它每次派生绑定当前请求上下文的会话；handler 不得直接持有 `*database.DB` 再自行 `WithContext`，以免漏绑定导致查询不随请求取消。不得为数据库 / 管道 / 标签引擎 / 功能开关 / 消息池 / SQLite vtable 池等静态依赖新增注入请求上下文的中间件。RBAC 策略同步器同样属静态依赖（`Deps.RbacSync`）：管理端写路径提交后把同步器显式传给 `middlewares.BroadcastRbacChange(c, sync, reason)`（`sync` 为 nil 时跳过广播）。**RBAC 策略引擎（`*casbin.SyncedEnforcer`）同样是静态依赖**（`Deps.Rbac`）：授权中间件在构造期接收引擎（`RbacPolicyAuthorizeMiddleware(policy)` / `StaticAuthorize(c, span, policy, ...)`），handler 需要读写成员关系或策略行时直接用 `deps.Rbac`；**禁止**再为其新增请求上下文注入中间件或 `GetRbacPolicy` 式取件——策略全文常驻内存、由同步器在各副本间保持一致，与请求无关，经上下文传递会让「仅认证链」上的处理器在运行期 panic。同一约束适用于其余进程级单例：配置实例（`Deps.Config`）、统一鉴权聚合器（`Deps.Auth`，需签发 / 刷新 JWT 时用 `deps.Auth.JWT()`）、具名限流器工厂（`Deps.RateLimiterFactory`）一律经 `views.Deps` 注入，禁止新增 `GetConfig` / `GetJWT` / `GetRateLimiterFactory` 式取件与对应注入中间件。
- **system 是平台租户**：平台用户组 / 角色归属 `system`，其 `p` 行与成员关系使用 `*`；`system` 不出现在租户管理列表与租户用户的切换器中，且禁止删除。`*` 只是匹配器通配值，不是租户。
- **暂停（suspended）只停管理端，不停采集**：租户生命周期状态为 `active` / `suspended`，判定点是 `TenantMiddleware`（`TenantResolveMiddleware` 只做提取）——`suspended` 时该租户的 HTTP 请求在认证之前按 `1409` 拒绝，并同时从 `authorization-info` 的可见集合与切换器中消失（`system` / `default` 不可暂停）。该拦截**不覆盖** gRPC Reporter（`Watch` / `Feedback` 只经访问密钥领域、访问密钥租户绑定与 RBAC，见 `reporter.authorizeCapturer`）、采集端与 pcap / 标签事件 / 通知等 worker：暂停期间采集与数据处理继续进行，用于保留现场证据。若将来需要「暂停即停采」，必须在 reporter 入口或 etcd 采集配置侧另加判定，不得假设现有状态字段已覆盖这些链路。
- **owner_tenant 与多租户**：`users.owner_tenant` 决定账号级操作归属；`groups` / `roles.owner_tenant` 取 `system`、租户或 `*`（共享内置）。账号归属与成员关系分离，用户可同时属于多个租户的用户组，权限按请求租户生效。
- **防提权不变量**：不得修改自身成员关系；目标用户必须可见、目标用户组必须可操作；用户组只能关联请求租户角色或共享角色；关联角色 / 加入用户组 / 添加模板都必须满足权限包含性；租户角色不得包含通配模板或 `scope=system` 模板；内置角色 / 用户组不可改删；最后一名超级管理员不可移除或停用。
- **租户自治**：共享角色 `*/tenant-admin` 覆盖全部 `scope=tenant` 模板，共享内置用户组 `group:*/tenant-admin` 按租户绑定成员关系（`g(user, group:*/tenant-admin, <租户>)`），使租户管理员能在本租户内管理用户、角色、用户组与业务权限，但触达不到 `system` 对象与平台角色。
- **内置预设角色 / 用户组**：迁移种子除 `superuser` / `admin` / `default` / `tenant-admin` 外，另内置五个预设，名称常量集中在 `base` 包：`system/platform-ops`（平台运维：除通配外的全部 `scope=system` 模板 + 流量只读 + AI 只读）、`*/tenant-ops`（租户运维：非安全类租户能力——数据源、流量与明文查看、通知、AI 知识库与检索）、`*/tenant-operation`（租户运营：标签规则与样例、标签事件（告警）规则与记录、周期报告，以及 AI 会话 / Agent / 技能 / 记忆 / 提示词与状态）、`*/tenant-report-reader`（租户报告读者：周期报告、流量与标签事件记录的只读白名单）、`*/traffic-collector`（租户流量采集者：仅 Reporter gRPC 的 `Watch` / `Feedback` 两个 `grpc:` 权限点，供采集端凭据所属账号按租户绑定）。`tenant-ops` 与 `tenant-operation` 的权限集合必须**不相交**，账号治理（`admin/user/**`、`admin/group/**`、`admin/role/**`、`admin/rbac-policy-template/list`）只属于 `tenant-admin`；两侧边界由 `internal/adapter/http/views/admin/rbac_coverage_test.go` 的守卫测试锁定，调整种子时必须同步更新该测试。`platform-ops` / `tenant-ops` / `tenant-operation` 三个预设的 `role_permissions` 在 `002_fixtures.sql` 中**逐条平铺**（不再按 `scope` 或 target 前缀推导），新增接口权限模板后必须显式追加对应行，漏加会被上述守卫测试拦下。
- **ETL（数据处理）只属于平台角色**：ETL 的队列 / 任务 / 定时任务是全局资源（`views/etl` 不按租户过滤，数据来自全局 asynq 队列与 etcd），其 `web:/api/v1/etl/**` 权限模板因此必须登记为 `scope=system`，只由 `system/admin` 与 `system/platform-ops` 持有；`tenant-admin` / `tenant-ops` 等租户或共享角色一律不得授予（`ensureCanGrantTemplate` 也会拒绝把 `scope=system` 模板加进租户角色），否则租户即可查看并操作他租户的流水线。边界由 `TestEtlPlatformOnly` 守卫；前端 `navigation.ts` 的 ETL 子项声明了对应 `perm`，无权限时不展示。
- **接口层权限点前缀与凭据领域**：权限点 object 按接口层分三档——`web:{FullPath}`（管理端 HTTP，动作取 HTTP 方法）、`grpc:{FullMethod}`（gRPC 接口，动作 `base.ActionInvoke`）、`plaintext:{crypto|s3}:{model}:{field}`（字段级明文查看，动作 `base.ActionRead`）。字段级明文权限与接口权限相互独立：持有接口读权限不等于可看字段明文；`crypto.reveal` 的可用字段以规则写入期逐字段授权结果为准（见「标签引擎与 rego」）。访问密钥另有「可用领域」（`auth.DomainWeb` / `auth.DomainReporter`）：认证先校验领域再进入 RBAC，Web 端自助创建固定只含 `web`，`reporter` 领域只能经 CLI `zki create access-key --domain reporter` 签发。两类凭据都在认证阶段判定自身租户范围（认证器接收 `tenant` 入参）：访问密钥要求当前租户在其绑定集合内（不命中 `1109`），JWT 要求账号在该租户有成员关系（`g` 行，含 `*`，不命中 `1412`）；这只回答「能否进入该租户」，接口级权限仍由 `Authorize` 的 RBAC 判定，二者取交集。
- **可恢复性与收敛上界**：`zki sync rbac` 按「用户组 → 角色 → 模板」重建全部 `p` 行，幂等且可修复人工删行等漂移；管理端写路径与重建命令在 DB 提交后经 `internal/domain/rbac` 的 `Sync.Broadcast` / `rbac.Broadcast` 广播（etcd 键 `rbac.ChangeKey`）通知各副本即时 `LoadPolicy`，未收到的场景由每 5 分钟无条件全量重载（`fallbackReloadInterval`）兜底，故撤权在多实例间的收敛上界为 5 分钟、常态为广播时延。策略写入与重载统一经 `rbac.WithWriteLock` 串行化；enforcer 必须是 `casbin.SyncedEnforcer`（后台重载与请求期 Enforce 并发）；新增/调整策略写入路径必须同步接入 `middlewares.BroadcastRbacChange`。

### 标签引擎与 rego（Tag Engine）

- **Rego 契约单一事实**：标签规则必须 `package zki` 并产出 `tags` 规则（`contains` / 赋值），引擎查询 `data.zki.tags`；写入必经两层校验——`ValidateRego` / `InspectRego`（语法 + 契约）与 `ValidateGroup`（`CompileGroup` 组级语义，拦截跨规则冲突）。
- **目标模型注册表为单一来源**：可打标模型在 `internal/domain/tagengine/registry.go` 的 `Target`（`Type` + `Dimensions`）登记，并同步 `models.TaggableModelKey` 子集常量；模型列的存储与展示口径（完整类型键 + `tagRuleModel` 枚举 label）见「枚举统一注册表 · 目标模型枚举（tagRuleModel）」，此处不再重述。
- **ID 类型锚点**：所有目标模型须有唯一 `ID` 字段且类型为 `serializer.HexUUID`（注册时反射校验，违规 panic），保证 `tag_summings.ids`（`Array(UUID)`）跨模型统一。
- **运行期样例校验是写入硬门禁**：创建 / 更新 / 启用 / 回滚必过 `ValidateGroupRuntime`；样例存 `tag_rule_samples`，按（租户, 模型）隔离、由 `EnsureModelSamples` / `ListModelSamples` 懒供给；空组、未注册模型、无样例的降级语义见 `internal/domain/tagengine/base.go` 包注释。
- **第三方数据源按租户池**：`vtab.Pools` 为每个租户独立持池，数据源以本地名注册（无 `{tenant}__` 前缀）；`Engine` 求值前按租户把池绑定到 ctx（`WithDatasourcePool`），builtin `sqlite.query` 从 ctx 取池；同名数据源跨租户不复用连接与凭据。
- **`sqlite.query` 全局注册**：经 `rego.RegisterBuiltin2` 同时注册 `ast` 与 `topdown`，使校验 / dry-run / 样例校验 / 识别全路径可用；生产识别时内置函数报错令规则体不满足（安全闭合），dry-run 与样例校验启用 `StrictBuiltinErrors` 让错误浮出。
- **敏感字段解密 `crypto.reveal(field)`**：敏感字段不出现在规则 `input` 文档中（`BuildInput` 按字段计划剔除 `serializer.Crypto` / `serializer.S3Crypto` 字段）；规则用 `crypto.reveal("<json字段名>")` 取明文，求值前由引擎把目标实例的秘密材料（Crypto 明文或密文、S3 对象键）绑定到 ctx，S3Crypto 按字段密钥经 `Zkcn.Load` 下载解密（对象不存在按空内容处理），正文上限由 `tagengine.s3cryptoMaxBytes` 控制。同一数据记录内按字段名做 `sync.Once` 单飞缓存（组级查询与逐规则评估共享），成功与错误都只计算一次；缓存随求值 ctx 释放，不跨记录保留。
- **`crypto.reveal` 字段级授权（解密不从「规则写权限」继承）**：参数必须是**字面量**字段名（`RevealFields` 静态提取，动态字段名在写路径直接拒绝）；写路径把提取结果落库到 `TagRule.RevealFields`，并只对「相对既有声明新增 / 变更」的字段按操作人在规则租户的 `plaintext:{crypto|s3}:{model}:{field}` + `READ` 权限逐字段授权（`authorizeTagRuleRevealFields`）。求值期（识别与 `ValidateGroupRuntime` 样例校验）以组内规则声明字段的并集作为解密范围，未声明一律拒绝（fail-closed，历史规则集合为空即全拒绝）；同时绑定对象键授权器，S3 正文对象键内租户必须等于目标记录租户。两条边界都必须在 `WithSensitiveTarget` 之前绑定（敏感字段上下文会固化当时 ctx）。
- **`codec.parse(contentType, text)`**：按 Content-Type（取 HTTP 头原值，可含 charset）把正文解析为 Rego 值（JSON 等），常与 `crypto.reveal("reqBody")` 配合按正文内容匹配；`Memoize` 开启，单次求值内相同入参只解析一次；Content-Type 为空 / 不支持或解析失败均报错，生产识别中令规则体不满足，dry-run 与样例校验经 `StrictBuiltinErrors` 浮出。
- **内置函数注册与前端元信息同源**：`CustomFunctions()` 是编辑器补全 / 悬停 / 校验的函数清单单一来源，新增 builtin 必须同时注册 `ast` 声明与 `topdown` 实现，并补 `CustomFunctions` 元信息与 `internal/pkg/translate/locales` 文案。
- **标签事件检测语义**：`Detect` 将全部启用条件组装为单条 UNION ALL 查询，`SUM(cnt) > threshold` 为命中；`GroupEvents` 中 `MatchAll = false` 任一条件命中即触发、`= true` 需全部条件命中；非法表达式条件跳过而不报错。

### 数据源插件体系（Datasource）

- **插件自注册**：新增数据源类型实现 `vtab.DatasourcePlugin` 并在该类型所在文件的 `init()` 调 `vtab.RegisterDatasourceType` 自注册（重复 Key panic，启动期快速失败），禁止按类型分发 switch 或维护平行类型清单。
- **类型键唯一来源**：类型键常量（`DatasourceTypeRedis` 等，见 `internal/pkg/sqlitevtab/vtab/register.go`）是 `Datasource.Type` 的唯一来源，模型层不重复定义。
- **schema 必填与预检边界**：表型数据源（mysql / postgres / clickhouse / sqlite_file）与 mongo 的 `schema` 必填，注册期不做自动自省；redis / etcd 结构固定由实现给出。`/datasource/test`、`/datasource/introspect` 为纯预检——不落库、不注册 vtable，失败置响应体而非 HTTP 5xx。
- **重载以存库 config 为准**：`Reload` / `SyncOne` 以存库 config 重调 `Pools.Register`；存量缺 `schema` 的行重载必然失败，需重建。
- **租户隔离与池化**：每个租户独立 `SQLitePool`，vtable 以裸名 `{name}` 注册、凭据不串扰；第三方连接经 `internal/pkg/resourcepool` 句柄池化、取数即还，池 Key 不含密码。
- **超集契约**：表型下推仅为优化，返回必须是真实匹配行的超集（由 sqlite 逐行复查）。
- **原件加密留存**：`sqlite_file` 原件经 `s3.ObjectCache` 加密留存，`Materialize` 按需拉取解密；未启用 S3 时注册报错。

### 配置变更总线（HotSync）

- **新增域必须经总线绑定**：新增配置变更域（写路径 + 本地收敛）必须实现 `hotsync.Reconciler` 并在 `internal/cmd/hotsync_bindings.go` 的 web / worker 绑定矩阵中显式登记；未登记的进程在该 scope 上退化为「仅广播、不收敛」，周期兜底同样不会运行。
- **禁止自建广播与监听**：业务包内禁止自建 etcd 广播键、watch 循环或周期兜底，一律经 `internal/pkg/hotsync` 的 `Bus.Publish` / `Bus.Broadcast` / `Bus.Bind`；`internal/pkg/etcd` 只保留客户端、键前缀、租约、选举与服务目录等基础能力。
- **事件只承载变更信号**：`hotsync.Envelope` 只含 `scope` / `key` / `reason` 等信号，不承载配置内容；写路径顺序固定为「DB 提交 → 本地收敛 → 广播」，广播失败仅告警并依赖周期兜底收敛，不得阻断已提交的业务响应。
- **事件必须携带租户归属**：`Bus.Publish` / `Bus.Broadcast` 的 `tenant` 参数在租户级写路径传受影响租户，平台级变更（AI 运行时、全局快照、CLI 全量重建、面板手动重同步）传空字符串，不得用请求方租户或任意默认租户填充全局变更；事件键仍为每 scope 单键（`hotsync/<scope>/change`），租户只作审计与面板过滤的元数据，不改变按 key 合并与收敛的语义。
- **兜底周期必须显式声明**：绑定必须给出 `WithResyncEvery` 或 `WithoutResync`，不得依赖零值默认；间隔按该域收敛成本确定（如 AI 运行时配置域 2 分钟、常规域 5 分钟），由 `internal/cmd/hotsync_bindings.go` 集中声明。
- **分层归属**：统一配置变更总线归 `internal/pkg/hotsync`（事件编解码、通道运行时、状态心跳与审计接口 `AuditSink`），不依赖数据库；变更审计落库归 `internal/domain/configsync`（`config_change_events` 写入与 30 天低频惰性清理），只依赖 `internal/models/core`、`internal/pkg/database` 与总线契约，二者不得反向依赖任何业务域。

### 可观测性（Observability）

- **指标语义单一来源**：识别类指标的指标名、属性键、阶段与结果只在 `internal/domain/metrics` 扩展；指标目录 `registry.go` 登记 `key / 层级 / 适用域 / 单位 / 统计形态 / 阈值来源 / 桶边界 / 样本要求`，业务包只能引用注册表、事件类型与 `Recorder`，禁止就地定义指标名、属性键、事件结构或平行枚举。
- **进程只经 OTLP 上报指标**：服务进程（web / grpc / worker / capture）不直接连接 raw 库写指标，而是按 `[otel.metrics.exporters.<name>]` 配置零个或多个导出目标（内置 `zki run otel` 或第三方 OTLP 后端），支持 `grpc` / `http` / `stdout`、TLS、压缩、超时与 headers，可同时启用多个目标；未启用任何目标时保持 no-op 且不要求 raw 库可用。导出周期由 `[otel.metrics] interval` 控制；`OTEL_EXPORT_EXTERNAL` 只控制 trace / log 外部导出。
- **独立 OTLP 指标接收端**：`zki run otel` 实现标准 `MetricsService/Export`，配置位于 `[grpc.server.otel]`（默认 `0.0.0.0:4317`，必须保持 `auth.accessKeyEnabled=false`，不挂载项目访问密钥拦截器）；接收端把 Gauge / Sum / Histogram 映射为 `otel_metric_points` 明细行并按 `[otel.metrics] batchSize`（默认 500）分批写 raw 库，ExponentialHistogram / Summary 跳过并计数，非法指标定义返回 `InvalidArgument`，写入失败返回可重试的 `Unavailable`。
- **delta 时序**：内置 exporter 对所有仪器强制 delta 时序；接收端同时接受 DELTA 与 CUMULATIVE，按「资源属性 + scope + 指标名 + 数据点属性」维护序列状态把 CUMULATIVE 差分为 delta（首次按当前值，回退按计数器重置）；区间求和不得重复计数，计数类指标跨窗口查询一律 `sum`，禁止把累计值再加和。
- **全链路多租户**：埋点、指标存储与查询、反馈与评估每一环都携带租户（`tenant` 属性 / 表字段，空串表示平台级）；普通租户只见自身与平台级数据，系统租户可跨租户总览并按租户下钻，视图层隔离不得依赖前端传参。
- **三层指标**：L1 由代码实时计数（领域引擎单点埋点，恒等式 `E = H + M + X`，跳过单独计 `skips`）；L2 由 `feedbackloop:evaluate` 定时聚合为 `identification_metric_rollups`（分位、集中度、趋势连续量）；L3 由 `identification:judge` 抽样调用 LLM 输出 0–100 连续分、样本量与置信区间。
- **无内置判定阈值**：指标只允许计数、比率、分布统计、集中度与趋势量；阈值只能来自系统运行参数（规则 `threshold`、匹配相似度阈值）、租户告警策略或统计定义；禁止用常数把连续量二值化（如 `low_confidence`、`near_threshold`）。
- **分布与分位**：直方图必须声明显式桶边界；L2 分位按桶内线性插值，先层内分位、再跨层等权中位；均值不得替代分布，空值不得落 0。
- **评估只产出指标**：评估不得自动改写识别配置；人工反馈仅用于反馈量、反馈提交比与抽检一致率（附样本量与置信区间），不得作为质量指标的分母。
- **接收端自指标**：接收端自身可观测性固定使用 `zk.observability.receiver.*` 前缀（请求数 / 写入行数 / 丢弃 / 错误），入库前必须跳过该前缀以避免自导出递归。
- **改动同步**：新增指标或属性维度时同步补 `internal/domain/metrics/registry.go` 目录条目、`registry_test.go` 守卫、`internal/pkg/translate/locales` 的 `metricSpec.<指标名>.title/.definition` 与 `[metric.<指标名>]` 中英文展示名，并保持 `deploys/` 下的 `OTEL_*` 样例与 `scripts/check.sh config` 通过。`MetricSpec.Formula` 只允许纯符号表达式：自然语言说明写入 definition，公式中的每个记号必须登记 `formulaVariables` 并补齐 `metricVar.<Symbol>` 双语文案。

### 采集与流量（Capture & Traffic）

- **抓包统一经 `wire.Wire`**：以 `Name` / `LinkType` / `SetBPFFilter` / `ZeroCopyReadPacketData` / `Release` / `Close` 为契约，由 `wire.NewWire` 按 `capture.wire.backend` 选路（`auto` 为 Linux XDP Native → Generic → afpacket → libpcap、Darwin 与其他走 libpcap；`platform` / `xdp` / `afpacket` / `libpcap` 为强制指定，创建失败必须直接报错、禁止静默回退）；禁止直接 `pcap.OpenLive`。创建前必须打印该网卡的后端可用矩阵（`wire.ProbeBackends` + `wire.DescribeProbes`），探测实现归 `internal/adapter/capture/wire`，工具层（基准、`zki-capture nic-probe`）只能反向复用，不得在 `internal/tooling` 另存一份。`ZeroCopyReadPacketData` 允许在无包时阻塞（见下条），调用方必须继续容忍 `EAGAIN`。
- **帧租约**：`RawPacket.Data` 直接引用后端帧缓冲（AF_XDP 为 UMEM 帧），有效期到 `RawPacket.Release` 或下一次读取；消费方必须在用完后立即 `Release`（`dump` 在 `WritePacket` 之后、`DecryptWire` 对丢弃或已深拷贝的原帧），需要跨帧保留时必须自行复制，禁止把 `Data` 当作独立缓冲延后使用。漏归还会耗尽该队列可用帧，只能靠 `capture.xdp.fill_ring_empty` / `rx_dropped` 发现。
- **帧时间戳语义**：`CaptureInfo.Timestamp` 的来源由 `Wire.TimestampSource()` 标注并在采集启动日志打印——XDP 是 `user_space`（dequeue 时取 `time.Now()`，含内核排队与 `poll` 唤醒延迟），afpacket / libpcap 是 `kernel`；跨后端的 pcap 时间戳不得直接比较，需要毫秒级时序时显式选 `afpacket` / `libpcap`。
- **过滤表达式编译与子集**：表达式统一经 `wire.compileEthernetFilter`（libpcap dead handle、链路类型固定以太网）编译为 cBPF，禁止为编译打开实时句柄（`pcap.OpenLive`）；afpacket 下发 cBPF、XDP 把同一份 cBPF 翻译为 eBPF，超出翻译子集必须在 `SetBPFFilter` 失败而不是放行全量。受支持范围与能力边界以 `docs/curated/explanation/capture-pipeline.md` §5.1 为准，对外自检入口是 `zki describe bpf`。
- **XDP 读路径的空闲等待、ring 偏移与多队列**：RX 环为空时按 `capture.wire.idlePollTimeout` 阻塞在 `poll`，内核置 `XDP_RING_NEED_WAKEUP` 时用 `recvfrom(MSG_DONTWAIT)` 唤醒（FILL / RX 唤醒走接收路径，`sendto` 只用于 TX）；该值配 0 仅允许用于压测对照。ring 的 producer / consumer / flags / desc 必须按 `XDP_MMAP_OFFSETS` 的四个偏移各自定位，三个 ring 各用自己的区域页偏移 mmap，不得由 `Desc` 推导其余字段。每个 RX 队列独占一套 UMEM / 三环 / socket 与一个读协程，XDP 程序以 `ctx->rx_queue_index` 作为 `xsk_map` 键；队列数取 `min(网卡 RX 队列数, 64, capture.wire.queueCount)`，被裁剪时启动日志必须给出被忽略的队列区间。
- **丢包与积压必须可观测**：按 `capture.wire.statsInterval` 逐队列读 `XDP_STATISTICS`，导出 `capture.xdp.rx_dropped` / `rx_ring_full` / `fill_ring_empty` / `rx_invalid_descs`（attr `queue`，取增量）；dump 侧导出 `capture.dump.backlog.segments` / `backlog.bytes`（待上传队列 + outbox）。单个队列统计读取失败只告警一次并停止该队列轮询，禁止反复刷日志。
- **抓包性能基线统一入口**：`zki benchmark capture` 按 wire（`libpcap` / `platform` / `afpacket` / `xdp` / `xdp-native`）× 流量档位（`smoke` / `small` / `big`）× 抓取口径（`copy` / `raw`，可选 `--slow` 回放）运行基线；`go test -bench ./internal/tooling/benchmark/capture` 仅为同一 runner 的薄包装，不得再在测试文件中复制编排逻辑。pcap 数据用 `zki benchmark capture --prepare` 准备；环回 / veth / 物理网卡抓包需 root，环境不支持时按 skipped 处理而非失败。
- **XDP 实机验证入口**：`scripts/verify-xdp.sh` 汇总内核能力、网卡 RX 队列数、`zki-capture nic-probe` 探测与 `xdp` / `xdp-native` 基准运行，并对「绑定 N/M 队列、need_wakeup、zero-copy、空闲等待」逐项给出 PASS / FAIL / SKIP；背压与 `rx_dropped` 的判定步骤由脚本打印。容器 / 虚拟网卡（veth、virtio 单队列）不足以证明多队列与零拷贝，结论必须在目标物理网卡上得出。
- **致命错误受控退出**：心跳超时、全局版本错位与配置版本不连续必须返回 `capture.FatalError`（带 `FatalReason`），禁止 `panic`；`runWithRetry` 用 `backoff.Permanent` 跳过重试，`zki-capture run capture` / `zki run capture` 以非零码退出（上下文取消按正常停止处理）并计 `capture.fatal`（attr `reason`）。对应进程守护必须显式声明重启策略（systemd `Restart=always`、Compose `restart: unless-stopped`、Helm `restartPolicy: Always`）。
- **先落盘再上传**：Zstd + AES-GCM 流式写出 `.zkcn` 分片，对象键 `pcap/{tenant}/{name}/{version}/{unixmilli}_{sessionID}.zkcn`。
- **上传可靠性与 outbox**：分片上传必须在 `uploadOne` 内对可重试错误做有界退避（`upload.retry*`），重试耗尽后交入进程内 outbox 继续重投（`upload.outbox*`，超限淘汰最旧）；只有上传成功才删除本地文件并解除 `pendingFiles` 追踪，禁止用协程级重启代替分片级重试。分片密钥不落盘，outbox 不提供跨重启恢复，`Shutdown` 按 `upload.shutdownGrace` 收尾后保留未上传分片并告警。
- **Feedback 至少一次与导入幂等**：`uploaded=true` 是至少一次语义，Reporter 入队必须以对象键为幂等键（`asynq.TaskID` + `asynq.Unique` 24h），重复入队按已处理返回并计指标，禁止把重复上报判为流错误。
- **平台一致性经 gRPC**：以 `reporter_v1` 的 Watch / Feedback 交互；配置存 etcd、元数据存 DB，写操作需双写。
- **状态观测键**：`{GLOBAL}/reporter/{tenant}/{name}/{version}/sts/{sessionID}`（带租约）；一资源一行，取 `timestamp` 最大的会话。
- **流量审计只读**：独立路由组 `/api/v1/traffic`，只读查询 raw 库（ClickHouse），强制入库时间范围（`created_at` 分区裁剪），`timestamp` 采集时间选填；加密字段以 base64 密文、S3 body 以对象键返回，明文查看走 `/api/v1/plaintext/crypto` 与 `/api/v1/plaintext/s3`。
- **网络堆栈定位**：`network_stacks` 的 `payloadStartOffset` / `payloadEndOffset` 与 `HttpTransport.AppTailer` 的方向 offset 相交；堆栈以 `traceId` 关联。
- **ClickHouse 过滤走跳过索引**：高基数字段 `bloom_filter(0.02) GRANULARITY 4`，低基数字段 `set(N) GRANULARITY 1`；不扩展 `ORDER BY`。
- **协议与目标模型一一映射**：`http1` 对应 `network.HttpTransport`、`http2` 对应 `network.Http2Transport`。接口入参已包含协议时，统计或查询的模型范围由协议推导，不得再暴露与之重复的 `model` 入参。

### 动作接口批量化（Batch Operations）

- **集合化动作路径**：可集合化动作（`delete` / `enable` / `disable` / `activate` / `deactivate`）统一 `POST /{resource}/{action}`、标识符入 body；`join-group` / `leave-group` / `password/reset` / `frontend-config/reset` 等非集合化动作保留路径标识符（见 Key Rules #7）。
- **入参 `views.FlexList[T]`**：由 `internal/adapter/http/views/batch.go` 反序列化，同时接受标量与数组；`views.ValidFlexLen` 约束长度 1..100，越界返回 400。字段名按资源而定：user 用 `unionIds`（`serializer.HexUUID`），group / tenant 用 `names`，capturer / tag-rule / tag-rule-sample / tag-event-rule 用 `ids`。
- **出参 `views.BatchResultOut`**：`{Succeeded, Failed []BatchFailureOut}`，经 `views.BatchExecute` 逐条独立执行、失败不中断并汇总；HTTP 200 仅表示请求已处理，不代表全部成功。
- **失败明细结构化**：`BatchFailureOut.Reason` 为对象 `{Code, Summary, Details}`，与常规错误响应体（`code` / `summary` / `details`）字段一一对应；由 `response.AsCodeError` 规约后经 `CodeError.Code` / `Summary` / `Detail` 渲染，业务拒绝透传其业务码与本地化文案、内部故障统一为 `CodeUnknown`。故 `Code` 与单独调用该动作时的响应 `code` 同源，前端据码判定处置方式，禁止再把 `err.Error()` 自由文本写入明细。
- **批量拒绝须用业务码错误**：逐条执行返回的错误应为 `*response.CodeError`（如 `response.ErrProtectedAccount`，或 `codes.go` 中已封装「状态码 + 业务码 + 本地化详情」的专用工厂 `CreateXxxError(...)`），不得用 `errors.New(本地化文案)` 规避，也不得在视图层自行传入状态码与业务码，否则明细只能落在 `CodeUnknown`。
- **幂等语义**：不存在项与已处于目标状态项计入 `succeeded`；引用冲突 / 校验失败 / DB 错误计入 `failed`。租户类资源恒按中间件注入的 `tenant_name` 隔离，不随 body 传入。
- **权限点与自省**：权限点同步为去标识符段路径（`api:{FullPath}` + `POST`，见 `rbac_policy_templates` / `rbac_policies`），`OPTIONS` 不注册权限模板；每个动作接口在同一路径注册一次 `OPTIONS` 元信息路由（`WithBodyInput` + `WithBodyOutput[BatchResultOut]`），该路由只认证不鉴权（`Authorize` 仅对 `metaroute` 已登记的路径放行）。元信息处理器只能注册在 `OPTIONS` 上，`OPTIONS` 也只能挂元信息处理器，由 `internal/adapter/http/options_meta_gate_test.go` 门禁测试锁定。
- **前端**：`SearchTable.vue` 传 `batchActions` 时启用勾选列与批量栏（暴露 `clearSelection` / `selectItems`）；单条行操作与批量走同一接口（body 传标量或单元素数组）。

### 列表字段投影（fields / detail）

- **请求契约**：全部 `POST /xxx/list` 支持可选 `fields: []string`（camelCase，与列表项 JSON 键一致）；请求非空即投影，缺失 / 为空退回类型化全字段 Out。
- **后端投影**：searcher 实现 `utils.FieldProjector`（`GetFields()` + `ResolveSelectColumns()`）；`BuildSearchDataQuery` 在解析出非空列时 `Select(columns...)`（count 不受影响），`BuildSearchQuery` 投影时在投影列尾追加 `COUNT(*) OVER() AS total` 以保持 total 契约。
- **`ResolveSelectColumns` 语义**：`GetFields()` 为空 → 返回 nil（不投影）；白名单（`search.toml` 的 `selectFields`）为空 → 返回空列；否则按白名单解析（未知字段静默忽略、去重，白名单含 `id` 时恒含 `id`）。
- **`selectFields` 完整性**：`search.toml` 中全部 `ListGet` 类型必须配置（fieldName 为 Out 的 JSON 键、column 为数据库列、含 `id`；`NetworkStackListGet` 无 `id`），且须覆盖该类型 Out 的全部 JSON 键，由视图层完整性测试（反射 `GetOptions().Fields` 与 Out 键集合双向比对）fail-closed 兜底。
- **同行列禁止循环回填**：列表项字段凡取自**本行**的数据库列，必须写进该类型 `selectFields` 由 SQL 直接选列；禁止在 handler 中 `Find` 后用 `for` 循环为每条 item 赋值。原因：`ResolveSelectColumns` 会按白名单裁剪 `Select`，漏配的列不会被查出，循环补值不仅掩盖漏配，还常把「假定值」（如调用方租户）当真值返回。
- **跨行 / 聚合补全（允许，占位列）**：字段值不在本行（关联表名称、关联表聚合计数，如 `channelName`、`targetCount`）时，允许 handler 第二趟批量补全：去重外键 → 一次性 `IN` 查询 / `GROUP BY` 聚合 → map 回填，禁止逐条查询（N+1）。此类字段仍须在 `selectFields` 声明，`column` 取本表**真实存在**的列作占位（如 `channelName -> channel_id`、`targetCount -> id`），并在 `search.toml` 邻近处加注释说明「由处理器第二趟回填」。
- **输出形态**：投影路径经 `utils.ProjectSearchItems[T]` / `utils.ProjectItemFields` 产出 `utils.SearchProjectedOut{total, items []map[string]any}`（每项键 = 请求字段 ∩ 白名单 ∪ `id`）；`SearchOptions.Fields` 经 `OPTIONS` 自省下发。
- **流量三类型的 `id` 与详情**：`HttpTransport` / `PacketIPv4TCP` / `PacketIPv6TCP` 新增 `id`（`serializer.HexUUID`，写路径生成）；行详情 / 收藏样例 / 堆栈下钻改走 `POST /traffic/{type}/detail`（入参 `{tenant, id}`，未命中 404）拉全字段。
- **前端**：`SearchTable.vue` 的 `projectFields`（默认 `(visible) => ["id", ...visible]`）决定随请求发送的 `fields`；行操作依赖隐藏列时页面须覆写补齐。
- **列展示语义复用 OPTIONS 自省**：JSON / 加密 / S3 / hex / 字节数等展示语义不是数据类型——在 Out 结构体上以 `form:"kind=json|crypto|s3|hex|decByte"` 声明（统一 `k=v` 写法，冒号写法会 panic）；语义随 `meta.bodyOutput.fields[].kind` 下发，前端 `SearchTable` 经 `utils/meta` 的 `fieldMetaOfMeta` / `fieldKindSetsOfMeta` / `fieldRenderTypeOfMeta` 写入表头、分组与渲染类型。加密 / S3 列由 `SearchTable` 自动渲染 `EncryptedValueCell` 并经 `view-plaintext` 事件交由页面解密，页面不得再为单列写 `cell-<key>` 插槽；纯展示列交 `AdaptiveCell`。不得把 `type` 伪造成 `json`，也不得在前端硬编码字段清单或字段类型映射重复实现展示。

### 列表关键词检索与安全边界

- **条件恒 AND**：`filterBy` 的每一项、顶层 `keyword` 的 OR 组、handler 固定在 builder 上的安全 / 业务条件（租户、归属、用户、scope 等），三者之间恒为 AND。禁止任何“把 `filterBy` 平铺成 OR”的实现——宽条件会挤出窄条件，等于越权。
- **关键词入参**：多列关键词检索统一走顶层 `keyword: {value, fields: [{name, action}]}`——每个 OR 条件自带动作；`fields` 为空表示全部白名单列（各取缺省动作）。由 `utils.injectKeywordGroup` 生成**单个带括号的 OR 组**再 AND 到既有条件；`name` 与 `action` 都必须命中该接口白名单（未知列、未在字段 `actions` 中声明的动作均静默忽略，与 `fields` 投影一致），`value` 去空白后为空则不注入条件。
- **白名单来源**：可检索列由 `search.toml` 的 `filterByFields` 自动派生——仅收录 `fieldType = "string"` 且动作含 `ctn`/`ictn` 的字段，并把该字段声明的 `actions` 一并生成（`search-generate` 生成 `KeywordFields()` 与 `SearchOptions.KeywordFields`）；`fts`（tsvector 列）与仅 `eq` 的枚举 / 状态字符串不进入自由文本检索；关键词缺省动作为 `ctn`，仅声明 `ictn` 时回退 `ictn`。
- **禁用 `greedy`**：生成的 `SearchIn` 不含 `greedy` 字段；携带该键的请求会被 JSON 绑定忽略（fail-safe：搜索失效但不放宽范围），新增接口不得再引入同类“客户端可触发的 OR”契约。
- **安全条件写法**：安全 / 业务边界只能加在 builder 上（`db.Where(...)`），不得写入 `filterBy`；任何含 `OR` 的 `Where` 片段必须自身加括号（如 `Where("(a = ? OR b = ?)", ...)`），否则与外层 AND 组合时会被 SQL 优先级破坏（裸 OR 会让过滤失效甚至详情命中错误用户）。
- **回归测试**：`internal/pkg/utils/search_test.go` 的 `TestKeywordGroupSQL` 断言 SQL 形状；列表接口的隔离用例（命中他租户 / 他人数据必须 0 行，且携带 `greedy` 结果不变）覆盖 `admin_rbac_test.go`、`admin_group_test.go`、`ai/memory_test.go`，新增列表接口应补同类用例。

---

### 密码重置（忘记密码）安全链路

- **公共路由与开关**：`POST /api/v1/user/password/forgot`（申请）与 `POST /api/v1/user/password/reset`（凭令牌重置）均为公共路由（无需认证）；可发性由功能开关注册表判断（`features.PasswordResetKey`）。
- **防枚举**：`forgot` 无论账号与邮箱是否匹配一律返回成功；仅命中的 `Active` 用户才生成令牌、发信并落库。命中后的技术性失败（令牌生成 / 落库 / 入队失败）同样返回该统一成功响应，差异只写服务端日志，避免响应差异成为「账号名↔邮箱」配对的枚举 oracle。
- **申请限流**：`forgot` 按**请求来源地址**（`c.ClientIP()`）维度经 Redis 固定窗口限流（通用件 `internal/pkg/redis.FixedWindowLimiter`，维度键为来源地址的 SHA-256 摘要，避免明文地址落键）。维度不取「账号名 + 邮箱」：字典攻击会不断更换组合（每猜一个组合都是新键），按组合计数永不触发。上限与窗口取 `PasswordReset.RateLimit` / `PasswordReset.RateLimitWindow`，超限返回业务码 `CodeTooManyRequests`；Redis 不可用时放行并告警（限流属纵深防御，不阻断正常找回）。**前提**：`c.ClientIP()` 的可信度取决于受信代理配置——`manager.Config` 顶层 `api.trustedProxies`（受信代理 IP / 网段列表，元素类型 `serializer.CIDR`：裸地址补 `/32` / `/128`，掩码外的位归一化为零）在 `RouteRegister` 中经 `engine.SetTrustedProxies` 生效，**默认空列表即不信任任何代理**（`ClientIP` 退化为 TCP 对端地址，不采信 `X-Forwarded-For`）；反向代理部署时须显式填入代理网段，否则来源地址可被伪造而绕过限流。非法网段在配置提取阶段（`serializer.CIDR` 文本解析）即报错使启动失败；per-IP 亦无法约束僵尸网络等分布式来源。
- **令牌只存摘要**：`user_password_resets.token_hash` 存 SHA-256 十六进制（`CHAR(64)`，唯一索引）；原始高熵令牌只出现在邮件链接，库泄露不可直接使用。
- **单次有效**：重置成功时在同一事务内把该用户全部未使用令牌置 `used = true`（多封邮件仅一次可用）；校验条件为 `token_hash = ? AND used = false AND expired_at > now`。
- **链接格式**：`{FrontendBaseURL}/{lang}/auth/reset-password?token=...`，语言段取 `base.DefaultLanguage`；`FrontendBaseURL` 是 `manager.Config` 顶层项目级配置。
- **不可用语义**：SMTP 未启用或 `host` / `from` 缺失时关闭 `PasswordResetKey`，`forgot` 返回业务码 `CodePasswordResetUnavailable`，不生成令牌、不发信。
