# 数据源插件与查询执行

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/datasource`、`internal/pkg/sqlitevtab`、`internal/pkg/sqlitevtab/vtab`、`internal/adapter/http/views/datasource`、`internal/domain/tagengine/builtin.go`

> 面向：需要接入外部数据（黑名单、资产库、配置中心）、排查 Rego 里 `sqlite.query` 报错、或要新增一种数据源类型的后端研发与运维。
> 目标：读完能回答——数据源如何注册成一张可查询的表；一次查询从 Rego 到外部库经过哪些环节；哪些边界是硬限制（只读、行数、超时、超集契约）；为什么同一条 SQL 在不同租户看到的表不同；新增一种数据源要改哪些文件。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准；操作步骤见 `docs/curated/tutorials/07-datasource-query.md`，新增插件的分步清单见 `docs/curated/how-to/add-datasource-plugin.md`。

## 1. 结论摘要

数据源子系统是「把外部数据变成只读的 SQLite 虚拟表」的接入层，关键判断如下：

1. **插件自注册，没有类型分发 switch**。每种类型实现 `vtab.DatasourcePlugin` 的七个方法并在自己的 `init()` 里调 `RegisterDatasourceType`；重复键直接 panic（启动期快速失败）。
2. **一个数据源 = 一张 vtable**。表型数据源暴露单表，Redis 暴露指定的一个数据结构（`string/hash/list/set/zset`），etcd 暴露 key/value 两列，Mongo 暴露一个集合。多表就要建多个数据源。
3. **vtable 以裸名注册在租户池里**。`Pools` 为每个租户独立持有 `SQLitePool`，规则里直接写 `FROM <name>`，不需要租户前缀；同名数据源在不同租户下不共享连接与凭据。
4. **配置解析只有一个入口**。`decodeDatasourceConfig` 先 `defaults.Set` 再 `json.Unmarshal`，注册、连接测试、自省、配置校验四条路径共用它，避免「能保存但跑不起来」。
5. **表型数据源的 `schema` 必填**。注册期不做自动自省：列定义由前端经 `/datasource/introspect` 得到或手填后随配置落库，注册时按配置声明 vtable。
6. **查询是只读的**。SQLite 连接挂了 `authorizer`，只放行 `SELECT/READ/FUNCTION/RECURSIVE/TRANSACTION`，其余（INSERT/UPDATE/DELETE/ATTACH/PRAGMA 等）一律拒绝。
7. **三个硬上限**：单次查询最多 1000 行、默认 5 秒超时、参数与结果只支持基础标量；任一越界即报错，在 Rego 中表现为规则体不满足（安全闭合）。
8. **下推是优化，不是正确性来源**。`BestIndex` 把可过滤列上的约束下推给数据源，但 `Omit` 恒为 false，SQLite 会逐行复查；因此数据源实现必须返回**真实匹配行的超集**，漏行无法被复查找回。
9. **热更新靠版本号惰性生效**。注册表条目带递增版本，连接借出时按版本同步模块，游标归还时旧实例被 `Invalidate` 而不是回池。
10. **启动期的注册来自配置变更总线的首轮全量收敛**。`Reload` 只由 `Reconciler` 驱动（空键 → 全量），进程启动时总线的初始 resync 就是用空键调一次。

一句话概括：**配置里的 schema 先被翻译成一张 SQLite 虚拟表，SQL 里的可过滤谓词被下推成数据源查询、结果再被 SQLite 逐行复查，最终只把前 1000 行以基础标量交回 Rego。**

## 2. 边界与职责

| 属于本主题 | 不属于本主题 |
| --- | --- |
| 插件接口、注册管线、schema 与类型映射 | 标签规则契约与事件生命周期（见 `tag-engine-and-events.md`） |
| 租户池、vtable 生命周期、查询执行 | 凭据加密的密钥体系（见字段加密相关文档） |
| 只读授权、行数/超时上限、下推契约 | 前端数据源页面的表单渲染 |
| 热加载与失败收敛 | 采集侧与流量处理 |

明确不提供的能力：

- 不支持写操作、DDL、多语句与事务提交；查询连接是一次性只读会话。
- 不支持跨数据源 JOIN 之外的联邦查询；每条 SQL 只能在当前租户池内的一张或多张已注册 vtable 上做。
- 不支持自动 schema 演进：外部表加列后必须更新配置并重载，否则新列不可见。

## 3. 总体架构

```mermaid
flowchart LR
  subgraph Admin["管理端"]
    UI["数据源页面"]
    API["views/datasource"]
  end
  subgraph Domain["领域层"]
    REC["datasource.Reconciler"]
    REL["datasource.Reload / SyncOne"]
  end
  subgraph VTab["internal/pkg/sqlitevtab/vtab"]
    REG["插件注册表"]
    POOLS["Pools：tenant → SQLitePool"]
    PRE["precheck：TestConn / Introspect"]
  end
  subgraph Base["internal/pkg/sqlitevtab"]
    POOL["SQLitePool：连接池 + 数据源池 + 注册表"]
    VT["dataVTab / dataCursor"]
  end
  subgraph Engine["标签引擎"]
    BI["builtin sqlite.query"]
  end
  DB[("core PostgreSQL datasources")]
  EXT[("外部：MySQL / PG / CH / Redis / etcd / Mongo / S3 文件")]

  UI --> API
  API -->|"创建/更新/删除"| POOLS
  API --> DB
  API -->|"发布变更"| REC
  REC --> REL
  REL --> DB
  REL --> POOLS
  POOLS --> REG
  POOLS --> POOL
  PRE --> REG
  POOL --> VT
  VT -->|"Open(pushdown)"| EXT
  BI --> POOL
```

读图要点：`Pools` 是租户维度的持有者，`SQLitePool` 是单租户的机制实现，`注册表` 是进程级的类型目录。三者职责不重叠：`Pools` 只做「哪个租户用哪个池」，`SQLitePool` 只做「池内有哪些表、怎么查」，注册表只做「有哪些类型、怎么造」。

组件职责：

| 组件 | 职责 | 关键文件 |
| --- | --- | --- |
| 插件契约与注册表 | 类型目录、自注册、重复键 panic | `internal/pkg/sqlitevtab/vtab/datasource_plugin.go` |
| 注册管线 | 校验名字 → 解码配置 → 委托插件 → 取 schema → 注册 vtable | `internal/pkg/sqlitevtab/vtab/register.go` |
| 租户池持有者 | tenant → `SQLitePool`，含 S3 对象存取 | `internal/pkg/sqlitevtab/vtab/pools.go` |
| 预检 | `TestConn` / `IntrospectSchema` / `ValidateConfigJSON` | `internal/pkg/sqlitevtab/vtab/precheck.go` |
| 通用设施 | vtable 适配、只读授权、行数/超时、错误哨兵 | `internal/pkg/sqlitevtab` |
| 各类型实现 | 连接池 + 数据源 + schema | `internal/pkg/sqlitevtab/vtab/<type>.go` |
| 领域收敛 | 全量 `Reload` 与精准 `SyncOne` | `internal/domain/datasource` |
| 管理接口 | CRUD、启停、预检 | `internal/adapter/http/views/datasource` |
| Rego 内置函数 | `sqlite.query` 的实现与类型转换 | `internal/domain/tagengine/builtin.go` |

## 4. 插件注册与调用关系

```mermaid
flowchart TD
  subgraph Plugin["DatasourcePlugin 契约"]
    K["Key()"]
    NC["NewConfig()"]
    CT["ConfigType()"]
    TC["TestConn()"]
    IS["IntrospectSchema()"]
    RG["Register()"]
    VC["ValidateConfig()"]
  end
  subgraph Entries["四条统一入口"]
    A1["registerInto：落库注册"]
    A2["TestConn：连通性预检"]
    A3["IntrospectSchema：结构自省"]
    A4["ValidateConfigJSON：停用场景校验"]
  end
  DEC["decodeDatasourceConfig"]
  P1["init() 自注册"]
  P1 --> REG["插件注册表"]
  A1 --> DEC
  A2 --> DEC
  A3 --> DEC
  A4 --> DEC
  DEC --> REG
  REG --> K
  REG --> NC
  A1 --> RG
  A2 --> TC
  A3 --> IS
  A4 --> VC
```

四条入口共享同一个解析函数，因此「前端能保存的配置」与「注册时能解析的配置」不会有语义差。`ConfigType()` 供接口层反射生成表单 schema（`/datasource/types`），保证前端字段与后端结构体同源。

### 4.1 内置类型

| 类型键 | 暴露形态 | 必填配置 | 连接探活 | 自省 |
| --- | --- | --- | --- | --- |
| `mysql` | 单表 | `addr`、`user`、`dbName`、`table`、`schema` | `PingContext` | `SHOW COLUMNS` |
| `postgres` | 单表 | 同上 | `PingContext` | `information_schema.columns` |
| `clickhouse` | 单表 | 同上（默认端口 9000） | `PingContext` | `DESCRIBE TABLE` |
| `sqlite_file` | 单表 | `table`、`schema`（文件另行上传） | 不支持（无网络连接） | `PRAGMA table_info`（需上传文件） |
| `redis` | 指定结构一张表 | `addr`、`struct`（`string/hash/list/set/zset`） | `Ping` | 返回该结构的固定列 |
| `etcd` | key/value 两列 | `endpoints` | `MemberList` | 返回固定两列 |
| `mongo` | 单集合 | `uri`、`db`、`collection`、`schema`（必填） | `Ping(Primary)` | 不支持，必须手填 |

默认值由 `default` 标签声明并由 `decodeDatasourceConfig` 统一填充：Redis 端口 6379、MySQL 3306、Postgres 5432、ClickHouse 9000。

### 4.2 注册管线

`registerInto` 是唯一注册路径，顺序固定：

1. `ValidateLocalName`：裸名必须是合法 SQL 标识符（`^[A-Za-z_][A-Za-z0-9_]*$`）。
2. `decodeDatasourceConfig`：按类型取空配置 → 填默认值 → 反序列化 JSON。
3. `lookupDatasourcePlugin`：类型未注册直接报 `unsupported type`。
4. `plugin.Register`：按租户建立外部连接池并构造数据源实例。
5. `schemaOf`：要求数据源实现 `dsSchemaProvider`（`datasourceSchema()`），否则报「不暴露 schema」。
6. `pool.RegisterDatasource(name, schema, make)`：校验名字与 schema，写入注册表并递增版本。

第 6 步的 `make` 直接返回第 4 步构造的同一个实例——因此一个数据源名对应一个数据源实例，实例池只做生命周期托管，不做多实例分摊。

### 4.3 列类型映射

| 前端类型键 | `sqlitevtab.ValueType` | SQLite 亲和性 | 可下推 |
| --- | --- | --- | --- |
| `string` | `ValueTypeString` | `TEXT` | 是 |
| `integer` | `ValueTypeInt64` | `INTEGER` | 是 |
| `float` | `ValueTypeFloat64` | `REAL` | 是 |
| `bool` | `ValueTypeBool` | `INTEGER` | 是 |
| `blob` | `ValueTypeBlob` | `BLOB` | 是 |
| `any` | `ValueTypeAny` | 省略声明 | 否 |

表型插件按「`ValueType != Any` 的列」自动生成 `Filterable`；Mongo 的 `Filterable` 恒空（数值等值比较存在类型强转歧义，任何下推都可能漏行）；Redis 只把键列标记为可过滤（Hash 为「键 + field」两列），etcd 只把 key 列标记为可过滤。

## 5. 一次查询的时序

```mermaid
sequenceDiagram
  participant R as "Rego 规则"
  participant B as "sqlite.query builtin"
  participant P as "SQLitePool"
  participant C as "sqliteConn"
  participant V as "dataVTab / dataCursor"
  participant D as "Datasource 实现"
  participant X as "外部数据源"

  R->>B: sqlite.query("SELECT ... WHERE k = ?", ["v"])
  B->>B: 从 ctx 取租户池
  alt 未绑定池
    B-->>R: ErrSQLitePoolNotActivated（规则体不满足）
  end
  B->>P: Query(ctx, sql, args)
  P->>P: 无 deadline 时套 5s 超时
  P->>C: 借出连接
  P->>C: 按注册表版本同步模块
  P->>C: Prepare + 绑定参数
  C->>V: BestIndex 生成下推计划
  C->>V: Filter 解码计划
  V->>D: Open(pushdown)
  D->>X: 执行外部查询（尽力过滤）
  X-->>D: 行
  D-->>V: Rows
  V-->>C: Column 逐行输出（最多 1000 行）
  C-->>P: cols + rows
  P-->>B: cols + rows
  B->>B: 转成 array[object]
  B-->>R: rows
```

关键细节：

- **池从 ctx 取**。标签引擎在求值前按目标记录租户 `WithDatasourcePool(ctx, pools.Pool(tenant))`，builtin 只读 ctx，因此规则无法通过参数切换租户。
- **超时只在无 deadline 时补**。dry-run 与接口请求本身带 deadline 时以请求为准。
- **参数绑定类型有限**：`null`/`bool`/`int`/`int64`/`float64`/`string`/`[]byte`，其余返回 `ErrUnsupportedBindValue`。
- **结果列必须唯一**。SQLite 返回重复列名时直接报 `ErrDuplicateResultColumn`，因为结果是按列名转成对象，重名会静默覆盖。

### 5.1 结果类型映射

| 外部/SQLite 类型 | 中间 Go 值 | Rego 值 |
| --- | --- | --- |
| INTEGER | `int64` | number |
| FLOAT | `float64` | number |
| TEXT | `string` | string |
| BLOB | `[]byte` | string（原始字节） |
| NULL | `nil` | null |

`rowsToTerm` 把每行编成 `{列名: 值}` 对象数组，列名来自 `stmt.ColumnName`。因此规则里统一写成 `rows[0].value`，而不是按位置取值。

## 6. vtable 生命周期

```mermaid
stateDiagram-v2
  [*] --> Unregistered: "数据源尚未注册"
  Unregistered --> Registered: "Pools.Register（版本 +1）"
  Registered --> Registered: "同键覆盖注册（版本 +1，清空闲置实例）"
  Registered --> Tombstone: "Unregister（版本 +1，保留 schema）"
  Tombstone --> Registered: "再次 Register（新版本）"
  Tombstone --> [*]: "进程退出"
  Registered --> Active: "Query 借出连接并同步模块"
  Active --> Registered: "游标 Close：版本未变则实例回池"
  Active --> Registered: "游标 Close：版本已变则 Invalidate 销毁"
```

四个设计要点：

1. **注册表条目不可变**。覆盖时整体替换指针并升版本，读侧只需比对版本号。
2. **变更是惰性的**。`RegisterDatasource`/`UnregisterDatasource` 不触碰在途连接，模块同步发生在连接借出或 `Query` 时（`syncModules` 只重注册版本不一致的模块）。
3. **覆盖会清空闲置实例**。`dsPool.Clear(ctx, name)` 让下一次借出用新工厂重建，避免旧连接配置继续服务。
4. **注销保留 schema 并打墓碑**。保留 schema 是为了让已注册模块还能声明表结构；`Filter` 遇到墓碑直接报 `ErrDatasourceNotRegistered`，因此查询会失败而不是读到空表。

## 7. 限制与安全边界

| 边界 | 实现 | 越界后果 |
| --- | --- | --- |
| 只读 | 连接级 `readOnlyAuthorizer`（仅 `SELECT/READ/FUNCTION/RECURSIVE/TRANSACTION`） | `AUTH_DENY`，语句失败 |
| 行数 | `MaxRows` 默认 1000 | `ErrTooManyRows: row limit 1000` |
| 超时 | ctx 无 deadline 时补 5s | context deadline，规则体不满足 |
| 参数类型 | 7 种基础标量 | `ErrUnsupportedBindValue` |
| 结果列名 | 必须唯一 | `ErrDuplicateResultColumn` |
| 数据源名 | 合法标识符 + 非 SQLite 保留字 | 注册失败 |
| 列名 | 合法标识符且不重复 | `ErrInvalidColumnName` / `ErrDuplicateColumn` |
| schema | 表型与 Mongo 必填，至少一列 | 注册失败 |
| 下推正确性 | `Omit=false`，SQLite 逐行复查 | 数据源漏行则结果缺数据（无法补救） |
| 租户隔离 | 每租户独立 `SQLitePool`，裸名注册 | 无法跨租户访问同名的他人数据源 |
| S3 原件 | `sqlite_file` 配置与对象共存亡 | S3 未启用时注册报错 |
| 出网 | 由外部连接与网络策略决定 | 连接失败，注册或查询报错 |

`schema` 由前端提供的含义是「列名与类型是声明式的」：即使外部表实际列不同，注册也会成功，失败推迟到查询时的 SQL 执行。这是「不做自动自省」的直接代价，也是有意的取舍——自省会把注册变成需要外部连通的同步操作。

## 8. 热更新与写路径一致性

```mermaid
sequenceDiagram
  participant API as "views/datasource"
  participant P as "Pools"
  participant DB as "core PostgreSQL"
  participant BUS as "hotsync"
  participant W as "其他进程 Reconciler"

  API->>P: Register（先注册，即校验）
  alt 注册失败
    P-->>API: 错误 → 400，不落库
  end
  API->>DB: INSERT / UPDATE
  alt 落库失败
    API->>P: Unregister 回滚
  end
  API->>BUS: Publish(ScopeDatasource, tenant/name)
  BUS->>W: 精准信号
  W->>DB: 按 (tenant, name) 重读
  alt 存在且启用
    W->>P: Register（覆盖）
  else 不存在或禁用
    W->>P: Unregister（幂等）
  end
```

- **先注册后落库**，是为了让非法配置在写库前暴露；落库失败再回滚注册，保持内存与 DB 一致。
- **停用创建**的特殊处理：注册仅用于校验，落库成功后立刻 `Unregister`，停用数据源不常驻 vtable。
- **删除**顺序是「删库 → 注销 vtable → 清理 S3 对象」，通过 `best-effort` 注销保证幂等。
- **精准信号键是 `tenant/name`**；键无法解析时回退全量 `Reload`（宁多收敛，不漏收敛）。
- **`Unregister` 幂等**：进程内不存在该租户池或该数据源未注册时直接返回 nil。

## 9. 扩展新插件的步骤概览

| 步骤 | 内容 | 注意 |
| --- | --- | --- |
| 1 | 新建 `internal/pkg/sqlitevtab/vtab/<type>.go` | 一个类型一个文件，不要新建目录 |
| 2 | 实现 `DatasourcePlugin` 七方法 | `Register` 需返回实现了 `datasourceSchema()` 的数据源 |
| 3 | 在 `init()` 调 `RegisterDatasourceType` | 重复键会 panic，属预期 |
| 4 | 前端配置结构体加 `binding`/`form`/`default` 标签 | 表单 schema 与默认值都由反射与 defaults 推导 |
| 5 | 在类型键常量区登记 | 类型键是 `Datasource.Type` 的唯一来源，模型层不重复定义 |
| 6 | 补 i18n 文案 | 字段展示文案与 `enum.datasourceType.<key>` |
| 7 | 补测试 | 覆盖 `TestConn`/`IntrospectSchema`/`Register`/schema 与下推契约 |
| 8 | 跑门禁 | `scripts/check.sh fmt/build/vet/test/lint/arch`，新增依赖另跑 `license` |

不需要改的地方：`enum.go` 的数据源类型枚举（取值空间实时取自注册表）、管理接口的类型列表（由 `DatasourceTypes()` 派生）、前端类型下拉（由 `/datasource/types` 派生）。

## 10. 配置与调优

| 参数 | 默认值 | 作用 | 影响 |
| --- | --- | --- | --- |
| `SQLitePool` 连接上限 | 8 | 单租户 sqlite 连接数 | 并发查询超过后排队 |
| `SQLitePool.MaxRows` | 1000 | 单次查询行数上限 | 超限整条查询失败，不做截断 |
| `SQLitePool.QueryTimeout` | 5s | 无 deadline 时的默认超时 | 影响含 `sqlite.query` 的规则耗时 |
| `tagengine.s3cryptoMaxBytes` | 8 MiB | `crypto.reveal` 读取 S3Crypto 正文上限 | 与 `sqlite_file` 无关，但同属规则外部访问预算 |

行数上限刻意不做截断：截断会让规则在「看起来查到了」的情况下得出错误结论，而报错会让规则整体不满足，语义更安全。需要更大结果集时应把过滤条件下推到 SQL（`WHERE` 落在 `Filterable` 列上）而不是提高上限。

## 11. 关键不变量

1. **一个类型一个插件，重复键 panic**：不允许平行类型清单或按类型分发的 switch。
2. **配置解析只有一个入口**（`decodeDatasourceConfig`），四条入口共用。
3. **注册前必须先校验裸名与 schema**：非法名字会让 `CREATE TABLE` 声明注入 SQL。
4. **注册表条目不可变、变更靠版本号**：读侧只比对版本，不做锁内替换。
5. **vtable 以裸名注册在租户池内**：规则里不得出现租户前缀。
6. **查询只读**：authorizer 白名单之外一律拒绝。
7. **下推必须返回超集**：`Omit=false` 让 SQLite 复查每个返回行。
8. **一个数据源一个实例**：`make` 忽略 Key 直接返回构造好的实例。
9. **写路径顺序固定为「先注册校验 → 落库 → 发布信号」**，任一步失败都要回滚前一步。
10. **`sqlite_file` 的 S3 对象与配置共存亡**：创建失败清理对象，删除时一并移除。
11. **预检不落库、不注册 vtable**，租户固定空串，不与真实租户池串扰。

## 12. 失败模式与降级

| 失败点 | 行为 | 影响 |
| --- | --- | --- |
| 类型未注册 | `unsupported type`，写路径 400 | 数据源不可用 |
| 配置 JSON 非法 | `invalid <type> config`，写路径 400 | 不落库 |
| 缺必填字段 | `defaults` + `binding` 校验失败 | 不落库 |
| schema 缺列/重复/非法列名 | `validateSchema` 失败 | 不落库 |
| 本地名非法或为保留字 | `ValidateLocalName` / `validateDatasourceName` 失败 | 不落库 |
| 建连失败 | 插件 `Register` 返回错误，写路径 400 | 不落库 |
| 落库失败 | 回滚注销，500 | 内存与 DB 保持一致 |
| 查询超行数 | `ErrTooManyRows` | 该规则体不满足，标签不产出 |
| 查询超时 | context deadline | 同上 |
| 语句含写操作 | authorizer 拒绝 | 同上 |
| 数据源已注销 | `ErrDatasourceNotRegistered`（`rewrapVTabError` 重建错误链） | 同上 |
| 池未绑定 ctx | `ErrSQLitePoolNotActivated` | 规则不可用（引擎未注入 pools 时必然） |
| 外部表结构与配置不一致 | SQL 执行期报错 | 该规则失效，需更新 schema |
| 存量行缺 `schema` | `Reload` 抛错（该行注册失败） | 需重建该数据源 |
| `sqlite_file` 且未启用 S3 | `ErrSQLiteStoreNotInjected` | 无法创建 |

## 13. 已知不足与改进建议

**13.1 `Reload` 不清理陈旧 vtable。** 代码注释明确写到：`Reload` 只注册当前库中启用的数据源，不清理「进程运行期间已被删除」的存量注册。现象是：极端情况下（信号丢失且周期兜底未赶上）某些进程会短暂保留已删除数据源的表。建议：在 `Reload` 内做一次 `已注册集合 - 启用集合` 的差集注销。

**13.2 存量行缺 `schema` 会导致整行注册失败。** `Reload` 逐行注册并聚合错误，缺 `schema` 的旧行会持续失败并每次打日志。建议：在管理端列表中标注「配置不完整」，并提供一键补自省。

**13.3 一个数据源只能暴露一张表。** 需要联表分析多个业务表时必须建多个数据源，规则里再用 SQL 关联；数据源数量随业务表线性增长，配置负担重。建议：支持「一个数据源 + 多表」的配置形态，或允许在配置中声明表清单。

**13.4 `schema` 与外部真实结构漂移无检测。** 声明式 schema 无法感知外部表加列/改类型，只能等到查询报错。建议：在数据源详情页提供「重新自省并对比」操作，显示差异而不是直接覆盖。

**13.5 下推能力对 `any` 列完全关闭。** 未知类型映射为 `ValueTypeAny` 后既不参与下推，也不声明亲和性；对大表而言这等于强制全表拉取并由 SQLite 过滤，很容易撞上 1000 行上限。建议：为 `any` 列提供「显式声明为 string 后参与下推」的引导，或在自省结果中标注「不推荐用于过滤」。

**13.6 Mongo 完全不下推。** `Filterable` 恒空是正确性取舍，但集合较大时同样会撞行数上限。建议：在 Mongo 上引入「仅对精确匹配的字符串字段下推」，并保留 `Omit=false` 复查。

**13.7 每租户连接上限固定 8，无法按租户调。** `NewPools` 用 `NewSQLitePool()` 的默认选项建池，没有暴露 per-tenant 配置。建议：把连接数/超时/行数上限提到配置项，按租户或全局可调。

**13.8 预检与注册的租户不一致带来语义差。** 预检用空串租户建临时池，注册用真实租户池；若外部数据源按连接身份做行级隔离，预检通过不代表该租户能读到相同数据。建议：预检也接受租户参数，或在 UI 上说明「连接探测不等于数据可见性验证」。

## 14. 源码索引

| 主题 | 文件 |
| --- | --- |
| 插件契约与注册表 | `internal/pkg/sqlitevtab/vtab/datasource_plugin.go` |
| 注册管线与配置解码 | `internal/pkg/sqlitevtab/vtab/register.go` |
| 租户池持有者 | `internal/pkg/sqlitevtab/vtab/pools.go` |
| 预检 | `internal/pkg/sqlitevtab/vtab/precheck.go` |
| 类型/结构枚举 | `internal/pkg/sqlitevtab/vtab/enum.go` |
| 数据源标准接口与类型 | `internal/pkg/sqlitevtab/datasource.go` |
| 连接池与查询执行 | `internal/pkg/sqlitevtab/sqlite.go` |
| vtable 适配（下推/游标） | `internal/pkg/sqlitevtab/vtable.go` |
| 错误哨兵 | `internal/pkg/sqlitevtab/errors.go` |
| SQL 关键字表 | `internal/pkg/sqlitevtab/keywords.go` |
| MySQL 实现 | `internal/pkg/sqlitevtab/vtab/mysql.go`、`internal/pkg/sqlitevtab/vtab/mysql_table.go` |
| PostgreSQL 实现 | `internal/pkg/sqlitevtab/vtab/postgres.go`、`internal/pkg/sqlitevtab/vtab/postgres_table.go` |
| ClickHouse 实现 | `internal/pkg/sqlitevtab/vtab/clickhouse.go`、`internal/pkg/sqlitevtab/vtab/clickhouse_table.go` |
| Redis 实现 | `internal/pkg/sqlitevtab/vtab/redis.go`、`internal/pkg/sqlitevtab/vtab/redis_hash.go`、`internal/pkg/sqlitevtab/vtab/redis_string.go` |
| etcd 实现 | `internal/pkg/sqlitevtab/vtab/etcd.go`、`internal/pkg/sqlitevtab/vtab/etcd_table.go` |
| Mongo 实现 | `internal/pkg/sqlitevtab/vtab/mongo.go`、`internal/pkg/sqlitevtab/vtab/mongo_table.go` |
| SQLite 文件实现 | `internal/pkg/sqlitevtab/vtab/sqlite_file.go`、`internal/pkg/sqlitevtab/vtab/sqlite_file_table.go` |
| 静态/内置表 | `internal/pkg/sqlitevtab/vtab/static.go` |
| 领域收敛 | `internal/domain/datasource/reload.go`、`internal/domain/datasource/reconciler.go` |
| 数据源模型 | `internal/models/core/datasource.go` |
| 管理接口 | `internal/adapter/http/views/datasource/datasource.go`、`internal/adapter/http/views/datasource/register.go` |
| Rego 内置函数 | `internal/domain/tagengine/builtin.go` |
| 引擎绑定租户池 | `internal/domain/tagengine/engine.go`（`withTenantPool`） |
| 变更总线绑定 | `internal/cmd/hotsync_bindings.go` |
| 表结构 | `internal/migrations/core/001_init.sql` |
