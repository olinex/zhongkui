# 代码地图：三个进程、六层目录和找代码的方法

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/cmd`、`internal/app/provider`、`internal/adapter`、`internal/tooling/lint/archcheck`、`web/src`

> 面向：第一次打开 zhongkui 仓库、还没记住任何目录名的技术人员。
> 目标：读完之后能回答——这个项目由哪几个进程组成、代码分成哪几层、一个页面的数据从哪个目录流到哪个目录、想改一个功能该按什么顺序找文件、本地要先跑起来该看哪篇。
> 说明：本文是入门导览，只建立「东西大概摆在哪」的直觉；规范以 `AGENTS.md` 与 `agent-docs/` 为准，实现细节看 [系统总览](../explanation/system-overview.md) 与 [后端分层架构](../explanation/backend-architecture.md)。

---

## 1. 先用一句话说清

zhongkui 是一个网络流量抓包与分析平台：它把网卡上的流量抓下来、解析成结构化记录、按规则打标签、把命中规则的组合升级成告警，再通过邮件或 Webhook 通知出去，同时还提供一套用自然语言查询数据的 AI 助手。

对应到代码，只有两件东西要记住：

1. **后端有两个运行时二进制**：主二进制 `zki` 靠子命令切换身份——`zki run web` 是管理端，`zki run worker` 是后台任务，`zki run grpc` 是采集端的上报服务，`zki run otel` 是 OTLP 指标接收端，`zki run capture` 保留作单二进制调试入口，另有 `migrate` / `create` / `sync` / `describe` / `s3` / `clear` 运维命令；独立采集二进制 `zki-capture` 仅包含 `run capture` 与 `nic-probe`（Linux），用于部署采集端以约束体积与命令面。
2. **代码按六层摆**：入口、装配、接口、领域、平台、工具，只允许单向依赖，这条规则有机器门禁（`scripts/check.sh arch`）盯着。

前端 `web/` 是独立构建的 Vue 3 单页应用，由 nginx 把 `/api` 反代到后端，它不属于那六层。

---

## 2. 一个生活里的类比：一栋楼的三扇门

把这套系统想成一栋楼，楼里放着同一套档案柜。

```text
                        ┌──────────────────────────────────────────┐
                        │            楼里：档案柜（数据库等）        │
                        │   PostgreSQL  ClickHouse  Redis  etcd  S3 │
                        └───────▲────────────▲───────────▲─────────┘
                                │            │           │
   ┌──────────────┐   ┌─────────┴──┐  ┌──────┴─────┐  ┌──┴──────────────┐
   │  web 门      │   │ worker 门  │  │ capture 门 │  │ CLI（物业工具箱）│
   │ 页面 / 接口  │   │ 异步任务   │  │ 抓包 + 上报│  │ migrate / create │
   └──────────────┘   └────────────┘  └────────────┘  └──────────────────┘
```

三扇门通向同一批档案，但进来的目的完全不同：

- **web 门**：给人用的门。浏览器打开页面，页面调 `/api/v1/...` 接口，后端去档案柜读写配置和查询结果。所有人工操作都从这里进。
- **worker 门**：给「定时和后台」用的门。解析抓包文件、跑标签引擎、检测告警、发通知这些耗时活儿，都由它排队慢慢做，没有任何人直接连它。
- **capture 门**：给机器用的门。部署在采集机上，抓网卡上的包、压缩加密后传对象存储，再向 `zki run grpc`（Reporter 上报服务）汇报「我这个分片传完了」。它自己不写业务数据库。
- **CLI 是物业工具箱**：不常驻，只在需要时打开——建表（`migrate`）、生成密钥与证书（`create`）、同步知识库（`sync`）、查看配置与依赖状态（`describe`）、清理演示数据（`clear`）。

找代码时的方向感由此而来：**页面上的一次点击去 web 门里找，过一会儿才出现的结果去 worker 门里找，原始流量怎么进来的去 capture 门里找。**

---

## 3. 一张总图：进程与外部依赖

```mermaid
flowchart LR
  subgraph PROCS["zhongkui 进程（同一个二进制 zki）"]
    WEB["web<br/>管理端 HTTP"]
    WRK["worker<br/>异步任务与定时"]
    CAP["capture<br/>抓包端"]
    GRPC["grpc<br/>Reporter 上报"]
  end

  CLI["CLI<br/>migrate / create / sync / describe"]

  subgraph DEPS["外部依赖"]
    PG[("PostgreSQL core<br/>配置与业务实体")]
    CH[("ClickHouse raw<br/>流量与聚合")]
    RD[("Redis<br/>缓存与队列")]
    ET[("etcd<br/>配置广播与采集器状态")]
    S3[("S3 兼容存储<br/>分片与大正文")]
  end

  WEB --> PG
  WEB --> CH
  WEB --> RD
  WEB --> ET
  WEB --> S3
  WRK --> PG
  WRK --> CH
  WRK --> RD
  WRK --> ET
  WRK --> S3
  CAP -->|"Watch / Feedback"| GRPC
  CAP -->|"分片上传"| S3
  GRPC --> ET
  GRPC --> PG
  CLI --> PG
  CLI --> CH
```

这张图只说「谁连谁」，不说调用频率。五个依赖各有分工：

- **PostgreSQL（core 库）**：租户、用户与权限、标签规则、通知配置、AI 会话、知识库，凡是「配置」与「业务实体」都在这里。
- **ClickHouse（raw 库）**：逐包记录、网络栈、HTTP 传输记录、标签分钟聚合，凡是「流量」都在这里，按 TTL 老化而不是手工删除。
- **Redis**：缓存（限流计数、访问密钥池）与异步任务队列，两件事分库互不影响。
- **etcd**：配置变更广播、服务目录、调度器选主，以及采集器的配置下发与状态回传。
- **S3 兼容存储**：抓包分片、HTTP 报文体、知识库原件、周期报告产物。

图里还有一个容易忽略的事实：**capture 不持有平台配置**，配置由 Reporter 下发，所以它既不连 PostgreSQL 也不连 Redis。本文按 web / worker / capture 三扇门来讲，第四个子命令 `grpc`（Reporter）就是采集门背后的收货窗口，通常与采集端一起部署。

---

## 4. 分步走一遍：从命令到代码

不管哪扇门，启动路径都一样：

1. `cmd/zki/main.go` 是主二进制入口，交给 `internal/cmd` 的 Cobra 命令树；`cmd/zki-capture/main.go` 是独立采集二进制入口，命令树在 `internal/cmd/capturecmd`，与主二进制共用 `internal/cmd/cmdkit` 的 CLI 公共能力与 `internal/cmd/capturecli` 的抓包命令实现。
2. 根命令的 `PersistentPreRunE` 在 `internal/cmd/root.go`，按固定顺序注册所有依赖提供者（provider），把数据库、缓存、etcd、S3、标签引擎、AI 运行时等实例准备好。
3. 子命令在 `internal/cmd/run.go` 里取出这个进程需要的那几件依赖，交给对应的适配器跑起来。

所以「这个进程启动时做了什么」的答案永远在 `internal/cmd` 与 `internal/app/provider` 两个目录，不在业务目录里。细节见 [系统总览](../explanation/system-overview.md) 第 9 章与 [后端分层架构](../explanation/backend-architecture.md) 第 5 章，入门阶段不用展开。

---

## 5. 回到项目：目录树

```text
zhongkui/
├── cmd/zki/              主二进制入口，只有 main.go
├── cmd/zki-capture/      独立采集二进制入口（run capture + nic-probe）
├── internal/
│   ├── cmd/              入口层：Cobra 命令树，四个进程和运维命令都从这进
│   ├── app/provider/     装配层：依赖注入，把各种客户端和引擎拼成可用实例
│   ├── adapter/          接口层：http / grpc / capture / worker，四个进程边界
│   ├── domain/           领域层：业务规则，标签引擎、通知、RBAC、AI、API 树等
│   ├── pkg/              平台层：通用基础设施，database / redis / etcd / s3 / hotsync
│   ├── models/           平台层：持久化模型与枚举的唯一注册点
│   ├── migrations/       平台层：core 与 raw 两套建表迁移与出厂数据
│   └── tooling/          工具层：文档生成、演示数据、lint 与架构门禁
├── web/src/              Vue 3 控制台：pages / apis / components / stores
└── docs/curated/         人写的文档（你正在读的这一篇）
```

`deploys/` 放部署样例，`scripts/` 放检查与发布脚本，`docs/generated` 是生成物、别手改；`web/` 不是后端六层里的一层，而是独立的单页应用。工具层 `internal/tooling` 单独说一句：它放文档导出、演示数据、基准测试与各种检查器，**只在开发期用**，运行时代码不允许依赖它。

---

## 6. 六层依赖方向：谁能依赖谁

```mermaid
flowchart TD
  CMD["入口层<br/>internal/cmd"]
  APP["装配层<br/>internal/app"]
  ADP["接口层<br/>internal/adapter"]
  DOM["领域层<br/>internal/domain"]
  PLAT["平台层<br/>internal/pkg · models · migrations"]
  TOOL["工具层<br/>internal/tooling"]

  CMD --> APP
  APP --> ADP
  ADP --> DOM
  DOM --> PLAT
  CMD --> TOOL
  TOOL --> PLAT
```

箭头指向「被依赖的一方」。读这张图只需要三条直觉：

1. **上层知道下层，下层不知道上层**。入口知道怎么装配接口层，接口层却完全不认识 HTTP 之外的入口代码；领域层更不知道「有一个网页在调我」。
2. **四个适配器是平行的兄弟，彼此之间没有连线**。`http` 与 `worker` 若都需要同一段逻辑，正确做法是把它下沉到 `domain` 或平台层，然后各自 import 同一份实现。
3. **工具层是一条旁路线**。入口可以用它，它自己也能读下层，但任何上线运行的包都不许依赖它——否则「开发期工具」就变成「生产依赖」。

这些依赖方向由 `internal/tooling/lint/archcheck` 在 CI 里检查。跨层 import 在 Go 编译期是合法的，只有这道门禁会报错，所以「编译通过」不等于「分层没破」。

---

## 7. 找一个功能：四步法

一个新需求的入口几乎总是页面或接口，顺着调用链往下找最快：

```text
①页面 / 路由 → ②API 层 → ③视图（接口实现） → ④领域服务 → 模型 / 迁移
```

四步各自的落点：

1. **页面与路由**：`web/src/pages/**`，目录结构即 URL，`[language]` 段是语言，`[type]` 这类段是动态参数。导航与权限点声明在 `web/src/navigation.ts` 与 `web/src/perms.ts`。
2. **API 层**：`web/src/apis/<域>.ts`，一个文件对应一个业务域，只返回 `AxiosPromise`，统一由 `base.ts` 发请求、按 HTTP 状态码分流回调。
3. **视图**：`internal/adapter/http/views/<域>/`，路由注册在 `register.go`，处理器与入参出参结构体在同目录的其它文件里。接口形状统一是 `POST /api/v1/<域>/<资源>/<动作>`。
4. **领域服务与模型**：需要跨接口复用的规则在 `internal/domain/<域>`；表结构在 `internal/models/<域>`，建表语句在 `internal/migrations/{core,raw}`。

### 举例：流量审计列表

假设你要改「流量审计」页面上的一个字段。

| 步骤 | 去哪个文件 |
| --- | --- |
| 页面 | `web/src/pages/[language]/traffic/[type].vue`（`type` 取 `ipv4-tcp` / `ipv6-tcp` / `http-transport` / `http2-transport`） |
| API 层 | `web/src/apis/traffic.ts` |
| 视图 | `internal/adapter/http/views/traffic/register.go` 注册 `/list`，处理器在 `traffic_ipv4_tcp.go` |
| 领域服务 | 这一步为空：处理器直接用 `deps.Raw.Database(c)` 查 ClickHouse，没有独立领域服务 |
| 模型与迁移 | `internal/models/network/` 的 `network.PacketIPv4TCP`；建表在 `internal/migrations/raw/001_init.sql` 的 `packet_ipv4_tcps` |

这张表里最有价值的是第四行：**不是每个功能都有领域服务**。只读查询类接口经常由视图层直接查库，规则密集的功能（标签引擎、通知投递、AI 回合）才下沉到 `internal/domain`。找不到 domain 目录时先看处理器是不是直接查了库。另外，列表的筛选与字段元信息由 `internal/adapter/http/views/search.toml` 统一声明并生成 `views/search.go`，加字段改 toml 再重新生成，**不要手改生成文件**。

---

## 8. 一张纵向切片图：从页面到数据库

```mermaid
sequenceDiagram
  participant P as 页面 traffic/[type].vue
  participant A as apis/traffic.ts
  participant B as apis/base.ts
  participant R as Gin 路由
  participant M as 中间件链
  participant V as views/traffic
  participant D as ClickHouse raw

  P->>A: 用户切换流量类型或翻页
  A->>B: POST /api/v1/traffic/ipv4-tcp/list
  B->>R: 携带 Cookie 与 X-Tenant 请求头
  R->>M: 租户提取 → 租户校验 → 认证 → RBAC
  M->>V: 交给 Ipv4TcpListGet
  V->>D: deps.Raw.Database(c) 查 packet_ipv4_tcps
  D-->>V: 返回行集
  V-->>B: {code, summary, data}
  B-->>P: getResponse 回调 → 表格渲染
```

这条切片串起三个仓库角落：前端的 `apis/`、后端的 `views/`、以及数据库。它建立的心算模型是——**页面永远只和 API 层说话，接口永远先过中间件链，数据永远带租户条件**。图里两点值得记住：中间件链顺序是「先确定租户、再认证、再授权」，不可交换；worker 里的异步任务走另一条路径，不由浏览器触发，从 `internal/adapter/worker` 进入。

---

## 9. 先把项目跑起来，再读代码

纯读代码的性价比很低。建议先让系统跑起来，点几下页面，有了「这个东西长什么样」的印象，再回头看目录。

- **源码起全套（Linux）**：[Linux 开发环境部署](../tutorials/linux-dev.md)。装工具链、起依赖容器、生成配置与密钥、迁移数据库、建管理员，最后跑起 `web` 与 `worker`。
- **容器一把起**：[Docker Compose 部署](../tutorials/deploy-docker-compose.md)。适合只想先看看界面与功能的读者。

跑起来后建议做三件事：看一次流量审计列表、读一条标签规则里的 Rego 代码、确认当前租户名。这三处正好覆盖「流量」「规则」「租户」三个最核心的概念。

---

## 10. 常见误解

**误解一：领域层会调用 web 层。** 不会。依赖方向是单向的，`internal/domain` 不认识 HTTP、不认识 Gin、也不认识 `views`。如果你在领域层想「直接返回一个 HTTP 错误码」，说明这段逻辑放错了位置，应该留在视图层。

**误解二：两个适配器可以互相 import。**
不行。`http` 与 `worker`、`capture` 与 `grpc` 都是平行实现，互相 import 在 Go 编译期合法，但会被架构门禁拦下。需要共享时，把实现下沉到 `internal/domain` 或平台层。

```text
错误理解：http ──import──> worker       （编译能过，门禁报错）
正确理解：http ──┐
          worker ─┴──> domain/xxx（把共享实现下沉）
```

**误解三：`docs/generated` 与 `views/search.go` 可以手改。** 它们是生成物，文件头带「请勿编辑」标记，下次生成会被覆盖。正确做法是改输入源：文档改包注释与迁移 SQL 后重新生成，列表筛选改 `search.toml` 后重新生成。

**误解四：每个接口都该有一个领域服务。** 不必。只读查询经常由视图层直接查库，有复用价值的规则才下沉；判断标准是「这段逻辑会不会被第二个入口用到」。

**误解五：挪动目录就等于换了层。** 层的身份由包路径前缀决定并由架构门禁校验，新增 `internal/<新目录>` 必须同时登记到分层规则里，否则门禁会以「未归入六层结构」失败。

---

## 11. 下一步读什么

你现在应该能回答：进程有哪几个、目录各管什么、一个功能从哪找起。接下来读 [下一步读什么：三条路线与文档地图](07-next-steps.md)：它按角色和问题给出阅读顺序，告诉你「想弄明白 X 该翻哪一篇」，也包括本文没展开的采集链路、内核抓包与 AI 运行时。
