# 请求生命周期与访问控制

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/adapter/http`、`internal/adapter/http/views/search.toml`、`internal/domain/rbac`、`internal/pkg/base/consts.go`、`internal/pkg/utils/search.go`、`internal/pkg/sse`

面向：新增或修改管理端接口、排查 401/403/400、以及需要理解「为什么这个请求被拒绝」的后端与前端研发。
> 目标：读完之后能回答——一次 `/api/v1` 请求经过哪些中间件、租户与 `system` 租户分别是怎样确定的、认证与 RBAC 各判定什么、权限点怎么命名、响应封套与 i18n 文案从哪来、列表搜索基座有哪些硬约束、SSE 与普通 JSON 为什么不是一条路。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/go-platform.md` 为准；字段与枚举的完整取值见生成参考页，本文只写机制与不变量。

## 1. 结论摘要

1. **一次请求有两条边界**：全局中间件链对所有请求生效（7 个），分组中间件链按访问控制语义固化为 5 条具名链，业务域只按名引用，不得手写中间件。
2. **租户链的顺序就是语义**：租户提取 → 租户校验 → 认证 → RBAC 授权。租户必须先于认证确定，凭据（访问密钥 / JWT）才能在正确的租户范围内判定自身可用性。
3. **提取与校验分离**：`TenantResolveMiddleware` 只回答「请求声称属于哪个租户」，不碰数据库；`TenantMiddleware` 才判定存在性与生命周期（`1009` / `1409`）。
4. **`system` 是平台租户，不是通配符**。平台级接口用 `FixedTenantResolveMiddleware` 固定到 `system`：请求显式携带其他租户时在提取层直接以 `1411` 阻断，未携带则注入 `system`。`*` 只是 Casbin 匹配器的通配值。
5. **认证是「第一个匹配即终止」**：聚合器按注册顺序找第一个携带凭据的认证器；一旦匹配，认证失败即终止请求，**不回退**到其他认证方式或匿名身份。
6. **认证与授权回答两个不同问题**：认证回答「这个账号能否进入该租户」（访问密钥看绑定集合，JWT 看成员关系 `g` 行），授权回答「能不能调这个接口」（`p` 行）。两者取交集。
7. **鉴权链是「用户 → 用户组 → p 行」**，角色不参与鉴权；`p.sub` 恒为 `group:<owner_tenant>/<name>`。
8. **`OPTIONS` 只认证不鉴权的放行有门禁**：仅对 `views.RegisterApi` / `RegisterListApi` 登记到 `metaroute` 的路径生效，未登记的 `OPTIONS` 走完整鉴权（fail-closed）。
9. **错误只有一种形状**：`CodeError` 经 `ToGinH` / `ToGinW` 序列化为 `{code, summary, details?, data?}`；摘要是 `code.{码}` 的强制翻译（缺键 panic），详情是 `error.{MsgID}` 的宽松翻译（缺键回退 MsgID）。
10. **SSE 与 JSON 是两条输出路径**：SSE 自行写 `text/event-stream` 并绕过统一封套，流中途的错误变成 `error` 事件而不是 HTTP 错误码。

## 2. 装配期：请求到来之前

`manager.RouteRegister`（`internal/adapter/http/router.go`）在注册路由时完成四类一次性动作，顺序本身即约束：

| 顺序 | 动作 | 为什么必须在这一步 |
| --- | --- | --- |
| 1 | `core.Cache.SetDB(coreDB)` + `core.Cache.Load(ctx)` | 多租户隔离要在首个请求前就绪，后续中间件直接读缓存 |
| 2 | 构造 `JwtAuthenticator` / `AccessKeyAuthenticator` 并聚合成 `Authenticator` | 认证器是进程级单例 |
| 3 | `engine.SetTrustedProxies(...)` | 默认空列表即不信任任何代理，`ClientIP()` 退化为 TCP 对端地址 |
| 4 | 安装全局中间件 → 定义 5 条链 → `registerViewRoutes` | 链必须在注册期定序，业务域只引用 |

受信代理这条容易被忽略：Gin 默认信任所有代理并采信 `X-Forwarded-For`，来源地址可被伪造；`api.trustedProxies` 默认是空列表（不信任任何代理），反向代理部署必须显式填网段。配置值是 `serializer.CIDR`，非法网段在配置提取阶段即报错，启动失败而不是带病运行。这也决定了按来源 IP 限流（忘记密码）是否可信。

## 3. 中间件链

### 3.1 全局链（按添加顺序执行）

```mermaid
flowchart TD
  A["gin.Recovery 兜底 panic"] --> B["OtelMiddleware 追踪与指标"]
  B --> C["SecureHeadersMiddleware CSP/HSTS"]
  C --> D["CORSHeadersMiddleware"]
  D --> E["ZapLoggerMiddleware 访问日志"]
  E --> F["TranslateMiddleware 注入 Localizer/Translator"]
  F --> G["CanonicalPathMiddleware 拒绝点段路径"]
  G --> H{"路由分组"}
```

七层全局链里有两个位置特别关键。`TranslateMiddleware` 必须在任何可能产生错误的中间件之前，因为错误响应要读 `Localizer` 与 `Translator`；`CanonicalPathMiddleware` 必须在任何限流与鉴权之前——含 `.` / `..` 点段的路径会被浏览器或反向代理在发出前折叠，使「申请访问的端点」与「实际执行的端点」不一致，因此在 `400` 处直接拒绝（`ErrBadUrlPath` / `1004`），而不是先鉴权再判断。

限流器工厂 `RateLimiterFactory` **不挂链**：它是进程级单例，作为注册期静态依赖注入 `views.Deps`，由具体处理器按场景名取用（例如登录、忘记密码）。这样限流维度可以按业务语义选择（来源 IP / 账号 + 邮箱），而不是被迫做成统一的中间件。

### 3.2 五条具名链

| 链 | 组成 | 使用方 |
| --- | --- | --- |
| `Public` | 空链 | 忘记密码、凭令牌重置、`/features/list` |
| `Login` | 空链（认证器经 `views.Deps.Auth` 取） | 登录、刷新令牌 |
| `Authenticated` | 强制认证（无租户、无 RBAC） | `/user/self`、`/admin/enum` |
| `Tenant` | 租户提取 → 租户校验 → 强制认证 → RBAC 授权 | 绝大多数业务域 |
| `SystemTenant` | 固定 `system` 租户 → 租户校验 → 强制认证 → RBAC 授权 | `/admin/llm`、`etl` |

`views.Chain` 是「顺序即语义」的具名切片类型，`Then(handler)` 用于单条路由挂链（登录 / 刷新令牌），避免在各域重复拼装。

```mermaid
sequenceDiagram
  participant B as 浏览器
  participant R as 租户提取
  participant T as 租户校验
  participant A as 认证聚合器
  participant Z as RBAC 授权
  participant H as 处理器

  B->>R: 请求头、查询参数或 Cookie 携带租户
  R->>R: 百分号解码，缺省回落 default
  R->>T: 写入 TenantCtxName
  T->>T: 查租户缓存，确认存在且为 active
  T->>A: 已写入 TenantStatusCtxName
  A->>A: 按注册顺序匹配第一个凭据
  A->>A: 凭据自检租户范围
  A->>Z: 已写入 UserCtxName
  Z->>Z: Enforce 用户、web:FullPath、方法、租户
  Z->>H: 放行
  H-->>B: 统一封套 JSON
```

这张图把「顺序即语义」摊开成四步。租户提取只解析、不校验；租户校验才访问缓存；认证读的是已解析租户（`CurrentTenant(c)`），因此凭据能在正确范围内自检；授权同时读用户与租户，写入 `web:{FullPath}` 权限点。任何一步失败都以对应业务码中断，后续步骤不会执行。

## 4. 租户解析与 system 租户特例

### 4.1 解析优先级

| 优先级 | 来源 | 默认配置键 | 备注 |
| --- | --- | --- | --- |
| 1 | HTTP 请求头 | `api.tenant.headerName` = `X-Tenant` | 前端写入前需 `encodeURIComponent` |
| 2 | URL 查询参数 | `api.tenant.queryName` = `tenant` | |
| 3 | Cookie | `api.tenant.tenant` = `tenant` | |
| 4 | 回落 | `DefaultTenant` = `default` | 来源标记为 `tenantSourceDefault` |

租户名允许中文等非 ASCII 字符，而 HTTP 头值只允许 ISO-8859-1，因此前端先百分号编码、后端用 `url.PathUnescape` 还原。解码失败返回空串，由租户校验按「租户不存在」拒绝——非法传输编码不可能是合法租户。

**请求体与列表筛选元信息不得承载当前租户**。租户是传输层事实，只能来自上述三个通道之一，否则 `filterBy` 就能改写数据范围。

### 4.2 校验语义

`ValidateTenant` 只回答三件事，任一不满足即中断：

| 情形 | 返回 | HTTP | 业务码 |
| --- | --- | --- | --- |
| 上下文中没有租户 | `ErrTenantDoesNotExist` | 400 | `1009` |
| 租户缓存中没有该租户 | `ErrTenantDoesNotExist` | 400 | `1009` |
| 租户状态不是 `active` | `ErrTenantSuspended` | 403 | `1409` |

状态归一（空值按 `active` 处理）由 `models.TenantStatus` 保证，所以中间件只与 `active` 比较。通过后把状态写入 `TenantStatusCtxName`，避免后续重复回源。

### 4.3 system 与固定租户

`FixedTenantResolveMiddleware(cfg, base.SystemTenant)` 的规则只有两条：

1. 请求**显式**携带租户且与固定值不同 → 立即中断，`ErrTenantMismatch`（403 / `1411`）。此判定发生在认证与业务处理之前。
2. 请求未显式携带（本会回落 `default`）→ 直接写入固定值。这样平台接口不会因缺省回落而指向一个不存在的租户。

`system` 的完整语义（`AGENTS.md` Key Rules 与 `agent-docs/go-platform.md`「RBAC 模型与租户自治」）：

- 既是平台管理租户（平台用户组 / 角色归属 `system`，`p` 行与成员关系物化在 `nsp="*"`），也承载由代码声明的公开共享数据（接口目录等）。
- 不出现在租户管理列表，也不出现在租户用户的切换器里；禁止删除（`1405` 保护）。
- `*` 只是匹配器通配值，不是租户。

### 4.4 暂停只停管理端

租户状态为 `suspended` 时，该租户的 HTTP 请求在认证之前按 `1409` 拒绝，同时从 `authorization-info` 的可见集合与切换器中消失。但这条拦截**不覆盖**：

- gRPC Reporter（`Watch` / `Feedback`）：只经访问密钥领域、访问密钥租户绑定与 RBAC；
- 采集端与 pcap / 标签事件 / 通知等 worker 链路。

语义是「暂停保留现场证据，不中断采集」。若将来需要「暂停即停采」，必须在 reporter 入口或 etcd 采集配置侧另加判定，不能假设现有状态位已覆盖。

## 5. 认证

### 5.1 聚合器语义

```mermaid
flowchart TD
  S["请求"] --> L["遍历 authenticators"]
  L --> M{"Match 命中凭据"}
  M -->|"否，全部不匹配"| N{"allowAnonymous"}
  N -->|"是"| AN["注入匿名用户 anon"]
  N -->|"否"| E401["401 ErrNoCredential"]
  M -->|"是"| AU["AuthenticateRequest tenant"]
  AU --> OK{"成功"}
  OK -->|"否"| E2["中断：不回退其他认证方式"]
  OK -->|"是"| SET["写入 UserCtxName 并 c.Next"]
```

聚合器按注册顺序（`AccessKeyAuthenticator` → `JwtAuthenticator`）选择第一路匹配的认证器。注意失败路径：**一旦匹配就只执行这一路**，失败即终止，不会退到下一路，也不会降级为匿名。这避免了「凭据错误反而拿到匿名身份」的降级漏洞。

`allowAnonymous` 只在 `Authenticated` / `Tenant` / `SystemTenant` 链上为 `false`（`forceAuthenticateMiddleware = authenticator.AuthenticateMiddleware(false)`）。

### 5.2 两路凭据

| 维度 | 访问密钥 | JWT |
| --- | --- | --- |
| 携带方式 | 请求头 `X-Access-Key` | 请求头 `X-Jwtoken`（默认），回退 Cookie |
| Match 判据 | 头存在即匹配 | 令牌非空即匹配 |
| 签名 | 覆盖请求体摘要（`DigestBody`）+ 方法标识 | 无 |
| 领域门禁 | 必须含 `web` 领域，否则 `1108` | 不适用 |
| 租户范围 | 密钥绑定租户集合，不含当前租户则 `1109` | 账号在该租户有成员关系，否则 `1412` |
| 典型使用方 | 自动化客户端、worker 内部调用 | 浏览器 |

两者的租户门禁都在 `tenant != ""` 时生效；账号级路由（`Authenticated` 链）传空串，明确表示「无租户范围」。

浏览器端约束见 `agent-docs/go-platform.md`「认证与密钥加载安全基线」：登录 / 刷新响应不得返回 JWT 明文，前端不得把令牌写入 localStorage / sessionStorage，`X-Jwtoken` 头通道仅面向自动化客户端。

### 5.3 认证失败的错误码

| 情形 | 错误实例 | HTTP | 业务码 |
| --- | --- | --- | --- |
| 未携带任何受支持凭据 | `ErrNoCredential` | 401 | `1005` |
| JWT 无效 | `ErrJwtBadToken` | 401 | `1005` |
| JWT 过期 | `ErrJwtTimeoutToken` | 401 | `1006` |
| 凭据对应用户不存在 | `ErrUserNotExist` | 401 | `1001` |
| 访问密钥无效 / 过期 | `ErrBadAccessKey` | 401 | `1107` |
| 访问密钥领域不覆盖 Web | `ErrAccessKeyDomainForbidden` | 403 | `1108` |
| 访问密钥未绑定当前租户 | `ErrAccessKeyTenantForbidden` | 403 | `1109` |
| 账号不属于当前租户 | `ErrTenantMembershipRequired` | 403 | `1412` |

## 6. RBAC 授权

### 6.1 判定输入

`middlewares.Authorize` 的 `policy.Enforce` 参数顺序与 Casbin 模型一致 `(sub, obj, act, nsp)`：

| 参数 | 取值 | 来源 |
| --- | --- | --- |
| `sub` | `user.UnionID` 的十六进制串 | `UserCtxName` |
| `obj` | `web:{c.FullPath()}` | `base.WebPrefix` + 路由全路径 |
| `act` | HTTP 方法（`POST` / `GET` / …） | `c.Request.Method` |
| `nsp` | 租户名 | `TenantCtxName` |

模型（`base.RbacModel`）的匹配器体现四条通配：

```text
m = (p.nsp == "*" || p.nsp == r.nsp) &&
    (p.obj == "*" || p.obj == r.obj) &&
    (p.act == "*" || p.act == r.act) &&
    (g(r.sub, p.sub, "*") || g(r.sub, p.sub, r.nsp))
```

### 6.2 判定流程

```mermaid
flowchart TD
  A["OPTIONS 且 metaroute 已登记"] -->|"是"| PASS["仅认证放行"]
  A -->|"否"| B["取租户"]
  B -->|"缺失"| E1["1009 / 400"]
  B --> C["取用户"]
  C -->|"缺失"| E2["1001 / 401"]
  C --> D{"FullPath 为空"}
  D -->|"是"| E3["1007 / 403"]
  D -->|"否"| F["Enforce sub, web:FullPath, method, tenant"]
  F -->|"error 或 !ok"| E4["1008 / 403 并记录日志"]
  F -->|"ok"| PASS
```

四个失败点里，`1007`（`FullPath` 为空）通常意味着路由注册有问题或请求落到未注册路径，而不是权限问题——排查时先看路由是否真的注册了，不要先去查策略行。

`1008` 的日志会带上 `用户:object:方法:租户` 与 Casbin 的错误原因，排查权限时以这条日志为准。

### 6.3 三层权限点

| 前缀 | 形态 | 动作用词 | 判定点 |
| --- | --- | --- | --- |
| `web` | `web:{FullPath}` | HTTP 方法 | HTTP 授权中间件 |
| `grpc` | `grpc:{FullMethod}` | `INVOKE` | Reporter gRPC 服务 |
| `plaintext` | `plaintext:{crypto\|s3}:{model}:{field}` | `READ` | 明文查看授权 |

字段级明文权限与接口权限**相互独立**：持有接口读权限不等于可看字段明文。`crypto.reveal` 的可用字段以规则写入期逐字段授权结果为准。

### 6.4 策略收敛

- `p` 行只由物化服务写入（`views/admin` 的 `reconcile*` / `ReconcileAllGroups`），禁止直接改表。
- 写路径在 DB 提交后经 `internal/domain/rbac` 的 `Sync.Broadcast` 广播（etcd 键 `rbac.ChangeKey`），各副本即时 `LoadPolicy`。
- 广播、订阅与周期兜底都由统一变更总线 `internal/pkg/hotsync` 承载，`rbac.Sync` 只实现 `Reconciler`（收到信号即全量重载，并在同一把进程级写锁内 `LoadPolicy`）。周期重同步的默认间隔是 `defaultResyncEvery = 5 * time.Minute`，可用 `WithResyncEvery` 按域覆盖，因此**撤权在多实例间的收敛上界默认是 5 分钟**，常态是广播时延。
- 租户状态与策略走同一通道：`Reload` 在重载策略后刷新租户缓存，使「暂停」不至于只在接收请求的那个副本生效；缓存刷新失败只告警，不阻断策略生效。
- 引擎必须是 `casbin.SyncedEnforcer`：后台重载会整体替换策略模型，必须与请求期 `Enforce` 互斥。

## 7. 权限点命名与批量动作

### 7.1 权限模板的 scope

`rbac_policy_templates` 的 `scope` 决定该模板能进入哪类角色：

| scope | 含义 | 可授予对象 |
| --- | --- | --- |
| `system` | 平台接口 | `system` 角色（如 `system/admin`、`system/platform-ops`） |
| `tenant` | 租户 / 业务接口 | 租户角色或共享角色 |

`ensureCanGrantTemplate` 会拒绝把 `scope=system` 模板加进租户角色。ETL 的 `/api/v1/etl/**` 因数据来自全局队列与 etcd，必须是 `scope=system`，由 `TestEtlPlatformOnly` 守卫。

### 7.2 批量动作

| 关注点 | 约定 |
| --- | --- |
| 路径形态 | `POST /{resource}/{action}`，标识符入 body |
| 可集合化动作 | `delete` / `enable` / `disable` / `activate` / `deactivate` |
| 保留路径标识符 | `join-group` / `leave-group` / `password/reset` / `frontend-config/reset` |
| 入参类型 | `views.FlexList[T]`，标量与数组等价 |
| 长度约束 | `views.ValidFlexLen`：1..100，越界 400 |
| 字段名 | user 用 `unionIds`；group / tenant 用 `names`；其余用 `ids` |
| 出参 | `views.BatchResultOut{Succeeded, Failed}`，HTTP 200 仅表示请求已处理 |
| 失败明细 | `{Code, Summary, Details}`，与常规错误响应体同源 |
| 幂等语义 | 不存在项与已处于目标状态项计入 `succeeded` |

`BatchExecute` 逐条执行、失败不中断，逐条错误经 `response.AsCodeError` 规约为业务码：业务拒绝透传自身 `CodeError`，内部故障统一 `CodeUnknown`。因此批量明细里的 `code` 与「单独调用该动作」的响应 `code` 完全同源，前端据码判定处置方式，禁止把 `err.Error()` 自由文本塞进明细。

权限点同步是去标识符段的路径：同一 `POST /{resource}/{action}` 只有一条模板；`OPTIONS` 不注册权限模板。

## 8. 视图层绑定与校验

### 8.1 绑定与形状校验

| 环节 | 实现 | 失败产物 |
| --- | --- | --- |
| body 绑定 | `ShouldBindBodyWithJSON` + `validator` | `CreateBadBodyError` → 400 / `1002`，详情为字段名到译文的映射 |
| query 校验 | 处理器按需 `CreateBadQueryError` | 400 / `1003` |
| 路径参数 | `GetRawParam` / `GetUint64Param` / `GetUUIDParam` | 400 / `1004`，并直接中断请求 |
| 业务不变量 | 领域 / 服务层哨兵错误 | 由领域语义决定 |

形状校验只在边界执行一次，下游只消费「已校验类型」：

- 枚举字段一律 `binding:"enum=<类名>"`，**禁止**就地写 `oneof=` 白名单——白名单落在用法处即与枚举注册表形成第二份取值事实。
- 条件必填用 `required_if=<字段> <值>` + `omitempty`，不要写成无条件 `required`。
- `trimmed` 只判定不裁剪：裁剪会让前端提交原值与落库值不一致。
- 禁止 `normalizeXxx` / `parseXxx` 这类只做 trim、枚举白名单、URL 或 JSON 形态判断的私有方法。

### 8.2 In/Out 解耦

视图层 In/Out **禁止引用模型结构体**（`internal/models` 下的 `core` / `network` / `tag`）：既不得结构体嵌入，也不得作为字段类型，即使字段完全相同。数据流是「以模型查询数据库 → `newXxxOut(model)` 逐字段映射 → 独立 Out」，json tag 必须与来源字段一致，避免破坏前端契约。

允许出现在 In/Out 字段中的类型：基本类型、标准库类型、第三方类型、`internal/pkg` 共享类型、视图层自定义类型，以及**模型枚举类型**（非结构体）。`internal/domain/ai` 中声明了 json tag 且被设计为 JSON 协议载体的类型（如 `retrieval.RetrievalResult`）显式豁免，理由见 `agent-docs/go-backend.md`「View Layer In/Out Decoupling」。

## 9. 搜索基座

### 9.1 结构

`search.toml` 一次生成两类产物：`search.go`（搜索选项 / 筛选字段 / 字段投影）与 `enum_bindings.go`（结构体字段与枚举类绑定）。每个列表类型 `XxxListGet` 生成一个 `XxxListGetSearchIn`：

| 字段 | 类型 | 作用 |
| --- | --- | --- |
| `Pagination` | 内嵌 | `page`（1..100，默认 1）、`pageSize`（`oneof=10 20 50 100`，默认 10） |
| `Keyword` | `*utils.KeywordQuery` | 多列关键词检索，`value` 最长 256、`fields` 最多 32 项 |
| `OrderBy` | `[]XxxOrderBy` | `name` 必填且 `oneof` 白名单，`order` 取 `1` / `-1` |
| `FilterBy` | `*XxxFilterBy` | 每个字段独立的 `{action, value}`，`action` 必填且按字段动作集校验 |
| `Fields` | `[]string` | 字段投影，camelCase JSON 键 |

生成器同时产出 `GetOptions() *utils.SearchOptions`（`orderBy` / `filterBy` / `fields` / `keywordFields`），经 `OPTIONS` 元信息下发给前端。

### 9.2 过滤动作

`utils.buildFilterExpression` 把动作翻译为 SQL 片段，列名来自生成的白名单，值一律占位符绑定：

| 动作组 | 取值 | 生成 SQL |
| --- | --- | --- |
| 等值 | `eq` / `neq` | `col = ?` / `col != ?` |
| 前缀 / 后缀 / 包含 | `pfx`、`sfx`、`ctn` 及各自的 `i`（不区分大小写）与 `n`（取反）变体 | `LIKE` / `ILIKE` / `NOT LIKE` / `NOT ILIKE` |
| 全文 | `fts` | `col @@ plainto_tsquery('simple', ?)` |
| 空值 | `nil` / `nnil` | `IS NULL` / `IS NOT NULL` |
| 比较 | `lt` / `lte` / `gt` / `gte` | `<` / `<=` / `>` / `>=` |

未知动作直接返回错误（`Invalid action`），不会退化成无条件查询。

### 9.3 三条硬约束

**约束一：条件之间恒为 AND。** `filterBy` 每一项、`keyword` 的 OR 组、handler 固定在 builder 上的安全条件（租户、归属、用户、scope），三者互不覆盖。任何「把 `filterBy` 平铺成 OR」的写法都会让宽条件挤出窄条件，等于越权。

**约束二：关键词只生成一个带括号的 OR 组。** `injectKeywordGroup` 把白名单列按逐列动作组装成单个 OR 组，再以 AND 挂到既有条件上。括号必须显式：当前 builder 还没有 `WHERE` 时，无括号的顶层 OR 会被后续追加的 AND 抢先结合。白名单由生成器从「`string` 且动作含 `ctn` / `ictn`」的过滤字段派生，未知列与未声明动作静默忽略。

**约束三：字段投影必须在白名单内闭合。** `fields` 非空即投影：`ResolveSelectColumns` 按 `selectFields` 解析（未知字段静默忽略、去重），`BuildSearchDataQuery` 用 `Select(columns...)`，`ProjectSearchItems` 用反射把 Out 投影成 `map[string]any`。`selectFields` 必须覆盖该类型 Out 的全部 JSON 键，由 `search_projection_test.go` 双向比对兜底。

**禁止 `greedy`。** 生成的 `SearchIn` 不含该字段，携带该键的请求会被 JSON 绑定忽略——fail-safe：搜索失效但不放宽范围。

### 9.4 分页与总数的两种取法

| 函数 | SQL 形态 | 适用 |
| --- | --- | --- |
| `BuildSearchCountQuery` | `SELECT *, COUNT(*) OVER() AS total` + 排序 + 分页 | PostgreSQL 等无窗口函数物化问题的列表 |
| `BuildSearchCondQuery` + `BuildSearchDataQuery` | 条件前缀复用；data 查询只取当前页，count 单独 `count(*)` | ClickHouse 大宽表，避免窗口函数全量物化 |

两者共用 `BuildSearchCondQuery`，并以独立 `Session(&gorm.Session{})` 隔离构建链：GORM 的 `clone:0` 实例上 `Where` 会原地追加，复用同一实例会把条件重复注入。

## 10. 统一响应封套与 i18n

### 10.1 封套

| 方法 | 输出 | 用途 |
| --- | --- | --- |
| `ToGinH` | `{code, summary, details?}` | 错误响应 |
| `ToGinW(data)` | `{code, summary, details?, data}` | 成功响应带数据 |
| `AbortWithGinH` | `AbortWithStatusJSON(statusCode, ToGinH)` | 中断并返回错误 |
| `AbortWithGinW(data)` | 同上 + `data` | 中断并返回成功数据 |

`SimpleOK` 是 `200/200` 的成功实例；列表接口的 `data` 通常是 `utils.SearchOut{total, items}` 或 `utils.SearchProjectedOut{total, items}`。

`details` 的类型决定序列化形态：

| `details` 类型 | 输出 |
| --- | --- |
| `nil` | 省略 `details` 字段 |
| `validator.ValidationErrors` | `{字段名: 译文}` 映射 |
| `LocalizedError`（`DetailContext`） | 本地化后的字符串 |
| `error` | `err.Error()` 文本 |
| 其他 | 原样输出 |

### 10.2 错误码分段

| 区间 | 领域 | 代表码 |
| --- | --- | --- |
| 1000-1099 | 基础码 | `1000` 未知、`1002` 请求体、`1003` 查询参数、`1004` 路径参数、`1005`/`1006` JWT、`1007`/`1008` 授权、`1009` 租户不存在 |
| 1100-1199 | 通用与账户 | `1100` 账号密码、`1103` 密钥超限、`1106` 限流、`1107`-`1109` 访问密钥 |
| 1200-1299 | 标签 | `1200`-`1205` |
| 1300-1399 | AI 助手 | `1300`-`1306` |
| 1400-1499 | 平台与运维 | `1405` system 保护、`1406` 越权、`1409` 租户暂停、`1411` 租户不符、`1412` 非成员 |

新增错误码必须落在所属区间，不得顺延或跨区间借用。

### 10.3 i18n 的两条翻译链

| 内容 | 键 | 缺键行为 | 原因 |
| --- | --- | --- | --- |
| 错误摘要 `summary` | `code.{码}` | `MustLocalizeMessage` **panic** | 摘要属协议字段，缺键是构建期缺陷 |
| 错误详情 `details` | `error.{MsgID}` | 回退返回 `MsgID` 本身 | 详情属展示内容，不能把 400 放大成 500 |
| 字段校验文案 | `validator.{tag}` | `MustLocalizeMessage` panic | 同摘要 |
| 枚举 label | `enum.{类名}.{key}` | 回退显示 key | 由 `TestEnumClassesHaveBilingualLabels` 兜底 |

`DetailContext.Localize` 先查 `error.{MsgID}` 再 `fmt.Sprintf` 填充参数。摘要与详情都依赖 `TranslateMiddleware` 注入的 `Localizer`；`GetLocalizer` / `GetTranslator` 在缺少注入时 panic，因此任何可能返回错误的中间件都必须排在 `TranslateMiddleware` 之后。

## 11. SSE 与普通 JSON 的分流

### 11.1 三类输出

```mermaid
flowchart TD
  H["处理器"] --> K{"业务形态"}
  K -->|"普通查询 / 写入"| J["CodeError.ToGinW 统一封套"]
  K -->|"流式生成"| S["SSEWriter / 领域事件写手"]
  K -->|"二进制下载"| B["直接写字节流 + Content-Disposition"]
  J --> R1["application/json"]
  S --> R2["text/event-stream"]
  B --> R3["application/octet-stream"]
```

第三类容易被忽略：知识库原件下载（`/ai/doc/:id/download`）直接流式返回二进制，**不经统一 JSON 封装**，因此它的失败也只能在开始写流之前用错误封套表达。

### 11.2 对比

| 维度 | 普通 JSON | SSE |
| --- | --- | --- |
| Content-Type | `application/json` | `text/event-stream` |
| 关键响应头 | 由安全头中间件统一设置 | 另加 `Cache-Control: no-cache`、`Connection: keep-alive`、`X-Accel-Buffering: no` |
| 错误表达 | HTTP 状态码 + `{code, summary}` | 流内 `error` 事件（`data: {"error": "..."}`） |
| 写手 | `AbortWithGinH` / `AbortWithGinW` | `sse.SSEWriter` 或领域自定义写手 |
| 刷新 | 一次写完 | 每条事件后 `Flush` |
| 心跳 | 无 | `ping` 事件或 `: ping` 注释行（助手流为 15 秒） |
| 断线续播 | 不涉及 | 可续播流带 `id:` 行与 `?after=` 游标 |
| 客户端断开 | 请求失败 | 写失败标记 `broken`，提前结束转发而不中止后台回合 |

`internal/pkg/sse` 提供两种事件类型：`SSEEvent`（无 `id` 行，用于检索试运行、审批续跑等不需要续播的流）与 `SSEIDEvent`（带单调自增 `id` 行，用于 AI 助手驻留运行）。助手流另有约定：快照与控制类事件（`snapshot.*`、`resume.*`）不写 `id:` 行，因为它们的序号不参与客户端续播游标。

### 11.3 为什么不能混用

- 一旦开始写 SSE 响应体，HTTP 状态码已提交，后续无法再改。因此所有校验（入参、租户、权限、AI 是否启用）必须在构造写手之前完成；助手流的注释明确写了「调用方须先完成全部校验」。
- 反过来，如果把长耗时任务的中间结果塞进 JSON 封套，就只能等全部完成再返回，失去流式意义。

## 12. 常见 401 / 403 / 400 排查

| 现象 | 首要怀疑 | 排查动作 |
| --- | --- | --- |
| 401 + `1005` | 未带凭据，或令牌格式错 | 看是否带 `X-Jwtoken` / `X-Access-Key`；浏览器场景检查 Cookie 是否被清 |
| 401 + `1006` | 令牌过期 | 走刷新流程；确认 `tokenTimeout` |
| 401 + `1001` | 凭据有效但用户已被删除 | 查 `users` 行 |
| 403 + `1412` | 账号不属于该租户 | 查 `g` 行（含 `*` 通配） |
| 403 + `1109` | 访问密钥未绑定该租户 | 查密钥绑定集合是否为空 |
| 403 + `1108` | 密钥领域不含 `web` | 该密钥只能用于 reporter，改用浏览器 JWT |
| 403 + `1008` | 缺权限点或策略未收敛 | 看授权日志里的 `用户:web:路径:方法:租户`；确认模板已授予并等广播 / 等 5 分钟兜底 |
| 403 + `1007` | 路由全路径为空 | 先确认路由真的注册了；不要先查策略 |
| 403 + `1409` | 租户已暂停 | 查租户状态；注意采集链路不受此限 |
| 403 + `1411` | 平台接口被显式指定了其他租户 | 前端去掉 `X-Tenant` / `?tenant` |
| 400 + `1009` | 租户不存在或未解析 | 查租户缓存是否已 `Load`、拼写是否正确 |
| 400 + `1002` | 请求体或字段校验失败 | 看 `details` 的字段映射；核对 `enum=` 取值是否命中注册表 |
| 400 + `1004` | 路径参数非法 | 看 `GetUint64Param` / `GetUUIDParam` 的解析分支 |
| 404 / 405 | 路由或方法不匹配 | `NoRoute` / `NoMethod` 已被重写为统一封套 |
| 列表返回字段缺失 | `selectFields` 漏配 | 跑 `search_projection_test.go` 的用例 |

## 13. 关键不变量

1. **租户只来自传输层三个通道**，不来自请求体或 `filterBy`。
2. **提取与校验分离**，解析中间件保持无数据库依赖。
3. **`system` 固定链拒绝显式其他租户**（`1411`），未携带时注入 `system`。
4. **认证失败不回退**：匹配即锁定该认证方式。
5. **认证通过不等于授权通过**：租户门禁与 `p` 行判定取交集。
6. **`OPTIONS` 放行仅限 `metaroute` 已登记路径**，否则 fail-closed。
7. **`p` 行只由物化服务写入**，角色不参与鉴权。
8. **授权链顺序固定**：租户 → 认证 → RBAC，任何重排都会改变拒绝语义。
9. **条件恒 AND**，含 `OR` 的 `Where` 片段必须自带括号。
10. **字段投影必须在 `selectFields` 白名单内闭合**，同行列不得循环回填。
11. **错误码区间固定**，新增码不得跨区间借用。
12. **摘要缺键 panic、详情缺键回退**，两者不容混用。
13. **SSE 一旦开始写流就不能再改状态码**，全部校验必须在写手构造之前完成。

## 14. 失败模式与降级

| 失败点 | 行为 | 是否影响主流程 |
| --- | --- | --- |
| 租户缓存未加载 | `RouteRegister` 直接返回错误，服务不启动 | 是 |
| 受信代理配置非法 | `serializer.CIDR` 解析失败，启动失败 | 是 |
| 认证器构造传入 nil | `NewAuthenticator` panic（装配错误） | 是 |
| JWT 解析失败 | 401 / `1005` | 是 |
| Casbin `Enforce` 返回错误 | 视为拒绝，返回 `1008` 并记录原因 | 是 |
| 策略广播丢失 | 5 分钟内全量重载兜底 | 否，但撤权延迟 |
| 限流器 Redis 不可用 | 回退进程内本地限流器，首次告警 | 否 |
| 场景未注册的限流器 | 返回错误 | 是（该接口的逻辑错误） |
| i18n 缺 `code.{码}` | panic（构建期缺陷） | 是 |
| i18n 缺 `error.{MsgID}` | 回退返回 `MsgID` | 否 |
| SSE 客户端断开 | 写手标记 `broken`，提前结束转发 | 否，后台回合继续 |
| 搜索投影字段未知 | 静默忽略（与白名单一致） | 否，但前端会缺列 |
| 搜索携带 `greedy` | JSON 绑定忽略该键，搜索范围不变 | 否 |

## 15. 已知不足与改进建议

**15.1 `Authenticated` 链上拿不到策略引擎的隐性依赖**
`/user/self`、`/admin/enum` 走仅认证链，中间件不注入 RBAC，处理器需要改写成员关系时只能经 `views.Deps.Rbac` 直接取。现象：同一条链上的处理器对「有没有策略引擎」的预期不一致。原因：链与依赖分属两个注入通道（链是中间件，引擎是静态依赖）。影响：新人容易在仅认证链上写 `GetRbacPolicy(c)` 之类的取件，运行期 panic。建议：在 `views.AccessControl` 的注释之外，为「仅认证链可用的 `Deps` 字段」列一份显式清单，并由守卫测试断言。

**15.2 租户来源优先级与前端约定耦合**
租户同时支持请求头、查询参数与 Cookie 三种来源，优先级在代码里固定。现象：前端若同时设置 `X-Tenant` 与 `?tenant=`，以请求头为准，排查时容易看错。原因：多通道兼容历史客户端。影响：跨租户问题的第一现场容易被误判。建议：在响应头或授权信息接口里回显「本次请求实际使用的租户与来源」，把解析结果变成可观测事实。

**15.3 权限点与路由字符串强耦合**
`obj` 直接取 `c.FullPath()`，因此路径改名等于权限点改名。现象：调整路由（如把 `/list` 改 `/query`）会让既有角色瞬间失去该接口权限，且不会在构建期报错。原因：权限点由运行时路径动态生成。影响：路由重构需要人工同步 `rbac_policy_templates` 种子。建议：在 `check.sh` 增加路由与权限模板的交叉校验（类似 `rbac_template_coverage_test.go` 的全量比对），把断链在 CI 阶段暴露。

**15.4 批量动作的幂等语义未被统一表达**
约定是「不存在项与已处于目标状态项计入 `succeeded`」，但每个动作由各域的 `act` 函数自行实现，语义靠评审维持。现象：某个动作把「已删除」判为失败时，前端会看到莫名其妙的失败明细。原因：`BatchExecute` 只是骨架，不理解业务状态。影响：同类动作在不同资源上的行为可能不一致。建议：为可集合化动作抽取「目标状态判定」的共享契约（如 `IsAlreadyInTargetState`），由 `BatchExecute` 统一分类。

**15.5 搜索基座的动作集合在 TOML 里逐字段重复**
`search.toml` 中同一类字段（如所有 `string`）重复书写同一串动作列表，字符串字段的动作串出现十余次。现象：新增一个动作需要改大量 `actions` 数组。原因：配置按类型粒度展开，未支持「动作组引用」。影响：漏改某个字段会造成能力不一致且无编译期提示。建议：在 `cmd/template` 支持 `actionGroup = "string"` 之类的引用，由生成器展开，保持生成结果不变。

**15.6 投影与「同行列禁止循环回填」依赖人工纪律**
投影会裁剪 `Select`，漏配列不会被查出；当前靠 `search_projection_test.go` 与评审约束。现象：新增列表字段忘记加 `selectFields` 时，字段恒为空而不是报错。原因：白名单外的列被静默忽略。影响：问题表现为「数据没同步」而非「配置错误」，定位成本高。建议：为投影路径在开发环境开启「请求字段未命中白名单即告警」的模式，把静默忽略变成可发现信号。

**15.7 SSE 的错误语义与前端契约分散**
助手流有领域自定义写手（`assistantSSEWriter`），检索试运行走通用 `sse.SSEWriter`，两者事件类型与心跳策略不同。现象：前端需要按接口区分解析逻辑。原因：不同流的能力需求不同（续播、快照、交互状态）。影响：新增流式接口时容易发明第三套事件约定。建议：把「可续播流」与「一次性流」固化为两类明确契约，并提供判定表，要求新接口二者择一并登记。

**15.8 授权失败的日志是唯一证据**
`1008` 的排查完全依赖授权中间件写的一条 Info 日志。现象：日志级别被调高或采样后，权限问题几乎无法复盘。原因：Casbin 内置日志被显式关闭（避免重复打印）。影响：线上权限投诉难以定位到具体 `p` 行。建议：为授权拒绝单独维护一个可开关的审计通道（结构化事件，含命中的模板 ID），与访问日志解耦。

## 16. 源码索引

| 主题 | 文件 |
| --- | --- |
| 路由装配与中间件定序 | `internal/adapter/http/router.go` |
| HTTP 服务生命周期 | `internal/adapter/http/service.go` |
| 访问控制链类型 | `internal/adapter/http/views/access.go`、`internal/adapter/http/views/chain.go` |
| 视图注册期依赖契约 | `internal/adapter/http/views/deps.go` |
| 租户解析 | `internal/adapter/http/middlewares/tenant_resolve.go` |
| 租户校验 | `internal/adapter/http/middlewares/tenant.go` |
| 认证聚合器 | `internal/adapter/http/middlewares/authenticator.go` |
| JWT 认证 | `internal/adapter/http/middlewares/jwt.go` |
| 访问密钥认证 | `internal/adapter/http/middlewares/access_key.go` |
| RBAC 授权 | `internal/adapter/http/middlewares/authorize.go` |
| 路径形态守卫 | `internal/adapter/http/middlewares/path.go` |
| 国际化中间件 | `internal/adapter/http/middlewares/i18n.go` |
| 限流器工厂 | `internal/adapter/http/middlewares/ratelimit.go` |
| 元信息路由登记 | `internal/adapter/http/metaroute/metaroute.go` |
| 响应封套 | `internal/adapter/http/response/response.go` |
| 错误码与错误实例 | `internal/adapter/http/response/codes.go` |
| i18n 上下文访问器 | `internal/adapter/http/response/i18n.go` |
| 批量动作骨架 | `internal/adapter/http/views/batch.go` |
| 接口目录声明 | `internal/adapter/http/views/catalog.go` |
| 路径参数解析 | `internal/adapter/http/views/base.go` |
| 搜索基座生成物 | `internal/adapter/http/views/search.go` |
| 搜索基座配置源 | `internal/adapter/http/views/search.toml` |
| 搜索与投影实现 | `internal/pkg/utils/search.go` |
| RBAC 模型与常量 | `internal/pkg/base/consts.go` |
| RBAC 引擎构造 | `internal/domain/rbac/enforcer.go` |
| SSE 编码与写手 | `internal/pkg/sse/sse.go` |
| 助手流写手 | `internal/adapter/http/views/ai/agent_events.go` |
| 平台域规范（认证 / RBAC / 投影 / 关键词） | `agent-docs/go-platform.md` |
