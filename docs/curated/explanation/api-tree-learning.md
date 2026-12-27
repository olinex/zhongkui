# API 树自学习识别引擎

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/apitree/http`、`internal/domain/apitree/recognizer`、`internal/adapter/worker/handlers/apitree`、`internal/adapter/worker/processors/flow`、`internal/pkg/ml/cluster.go`、`internal/models/api`、`internal/models/network/http.go`、`internal/cmd/default_config.go`、`internal/migrations/raw/001_init.sql`

面向：需要判断「这条流量为什么归到 / 没归到某个 API」的安全运营与后端研发，以及要调整相似度阈值、扩展建树特征或排查快照不一致的人。

> 目标：读完能回答——API 树的数据结构长什么样；建树、归并、匹配三个函数各自怎么算；路径模板里的 `<int>`、`<uuid>` 从哪来；一次学习如何保证幂等与单写；为什么匹配与归并要用两套相似度口径；多实例怎样在秒级切换快照；哪些字段刻意不参与建树。
> 说明：本文讲识别与学习的机制、边界与失败模式，不复述表字段与函数签名。两张 head 表的关键列与索引见[流量数据模型与查询体系](traffic-data-and-query.md) §4.5，字段清单以生成参考页为准（[recognizer 参考](../../generated/reference/internal/domain/apitree/recognizer.md)、[http 参考](../../generated/reference/internal/domain/apitree/http.md)）。明文 h2 的帧与流表见[明文 HTTP/2 采集与建模](http2-plaintext-pipeline.md)，标签规则侧见[标签引擎与事件生命周期](tag-engine-and-events.md)。

---

## 1. 结论摘要

1. **API 的权威定义是一棵树，不是一张 URL 列表**。层级固定为「租户 → 端点 → 路径段 → 协议 → 方法 → 状态码 → 名称集合（查询参数名 / 请求头名 / 响应头名）」，任意一层精确匹配失败即视为未识别，不做模糊回退。
2. **树按小时批次生长，head 快照是唯一权威**。学习只读 head，不回放历史批次；ClickHouse 里的历史批次表 24 小时过期，只承担短期追溯与审计。
3. **一次学习是「加载 → 追加 → 归并 → 原子替换 → 广播」**。目标批次由触发时间决定，head 已推进到目标批次或更晚时直接跳过，因此同一任务可安全重试。
4. **路径模板来自归并，不是预先写好的占位符规则**。段节点先按字面量建树，段值被识别出 int / uuid / md5 / date / slug 等语义类型后，同构段才被升格为 `<int>`、`<uuid>` 这类动态段。
5. **归并与匹配用两套相似度口径**。归并比较累计聚类特征；匹配只取与流量数无关的结构量，再乘名称集合覆盖度——否则「完全相同的流量」会随学习量增加而失配。
6. **协议是 API 身份的一部分**。同一路径模板在 `http1` 与 `http2` 下是两个独立 API，协议节点匹配失败不跨协议回退。
7. **学习单写、匹配无锁**。只有 etcd 选主成功的调度器实例执行学习；识别侧只读不可变快照，切换是原子指针替换。
8. **多实例刷新有屏障**。刷新受 etcd 批次锁保护，同一时刻只有一个实例从数据库加载；全部在线实例写完成标记后锁才释放。
9. **未识别也留痕**。流量行始终回填 `api_batch`（本次识别所依据的批次），`api` / `api_id` 为空、`api_confidence` 为 0，便于回答「是没学到还是没匹配上」。
10. **刻意不参与建树的输入**：请求/响应正文（落库是 S3 对象键，无法还原结构）、加密头（读库拿不到明文，学习侧与匹配侧会不一致）、无响应状态码的流量、h2 的头与尾名。

---

## 2. 范围与边界

| 属于本文 | 不属于本文 |
| --- | --- |
| 树的节点层级、键与变体位图语义 | 管理端 API 树页面的交互与渲染 |
| 段值类型识别、归并升格与过期清理 | 明文 h2 的帧解析、HPACK 与流表状态机 |
| 归并 / 匹配两套相似度口径 | 标签规则校验、事件窗口与通知投递 |
| 小时批次学习、head/历史批次的持久化语义 | raw 库分区与 TTL 的通用设计（见流量数据模型文档） |
| 多实例快照刷新（事件、锁、屏障、兜底） | etcd 选主与调度器的通用语义（见任务与热同步文档） |

两条容易被误解的边界：

- **识别不读正文**。正文在落库模型里是 S3 对象键，引擎无法还原为结构体，因此 API 身份只由「端点 + 路径模板 + 协议 + 方法」构成；同一路径下按请求体区分的行为（如 GraphQL 单端点、RPC 风格接口）会被同一 API 吸收。
- **未识别不等于出错**。快照未加载、无响应状态码、相似度低于阈值都返回「未识别」而不是错误；只有流量无法转换为引擎输入（如 Host 为空）才产生错误。识别失败也不会中断入库，流量照常落库，只是没有 API 归属。

---

## 3. 一次学习与一次识别的完整路径

学习侧（worker，由选主成功的调度器触发）：

```mermaid
flowchart TB
  S["游标调度器<br/>apitree:http:learn<br/>cron 10 * * * *"] --> H["加载 head 快照<br/>http_api_nodes_head"]
  H --> W["按 created_at 读窗口流量<br/>http_transports → http2_transports"]
  W --> A["AppendTransports<br/>逐层匹配或创建节点"]
  A --> M["Merge<br/>段节点归并升格"]
  M --> D["DumpHead<br/>写 staging + 表名交换"]
  D --> B["广播 apitree 变更<br/>key = 目标批次号"]
  B --> R["各实例 SnapshotRefresher<br/>加载并原子替换快照"]
```

识别侧（worker 的 flow 流水线，入库前）：

```mermaid
flowchart LR
  P["apiStage<br/>flow 处理器"] --> I["HTTP1Input / HTTP2Input"]
  I --> N["Recognizer.Match<br/>无锁读快照"]
  N --> T["树内逐层精确匹配<br/>租户→端点→段→协议→方法→状态码"]
  T --> C["结构相似度 ×<br/>名称集合覆盖度"]
  C --> O["回填 api / apiId /<br/>apiConfidence / apiBatch"]
```

两侧共用 `ToTransport`，保证同一条流量在「建树」与「匹配」两条路径上得到同一份结构。

| 阶段 | 输入 | 输出 | 失败语义 |
| --- | --- | --- | --- |
| 批次学习 | head 快照 + 窗口流量 | 新 head 快照 + 历史批次 | 失败即不推进批次，任务重试 |
| 快照刷新 | head 快照 | 实例内存快照 | 失败释放锁，其它实例重试 |
| 实时识别 | 单条流量的最小字段集 | API 归属与置信度 | 未识别也返回成功，仅缺归属 |
| 下游聚合 | 已回填 `api` 的行 | `tag_summings` 的 `api` 维度 | 维度未命中则统计缺该分组 |

---

## 4. 树的结构与节点语义

节点类型与键共同构成父节点的字典键（`ntype:vtype:key`），因此「同类型 + 同值类型 + 同键」才会被归为同一个节点。

### 4.1 一棵真实的树

以 `GET https://api.example.com/users/1001?debug=1` 为例，其中 `1001` 已被归并为 `<int>`：

```mermaid
graph TD
  ROOT["root<br/>depth 0"]
  TENANT["tenant: acme<br/>depth 1"]
  EP["endpoint: https://api.example.com:443<br/>depth 2"]
  SEG1["segment: users<br/>vtype=fix"]
  SEG2["segment: &lt;int&gt;<br/>vtype=int，key=''"]
  PROTO["protocol: http1"]
  METH["method: GET"]
  CODE["status_code: 200"]
  Q["query: __QUERIES__<br/>变体 = debug"]
  RH["req_header: __REQ_HEADERS__<br/>变体 = user-agent, accept"]
  SH["rsp_header: __RSP_HEADERS__<br/>变体 = content-type"]

  ROOT --> TENANT --> EP --> SEG1 --> SEG2 --> PROTO --> METH --> CODE
  CODE --> Q
  CODE --> RH
  CODE --> SH
```

每个节点存五组东西：

| 分组 | 字段 | 含义 |
| --- | --- | --- |
| 身份 | `ID` / `NType` / `VType` / `Key` / `Depth` | 节点 UUID、节点类型、值类型、键（动态段为空串）、深度 |
| 统计 | `Hits` / `LastHitTime` | 命中的流量条数（名称集合节点按流量计一次）、最后命中时间 |
| 结构 | `Variants` | 4096 位变体位图：固定节点存自身键，动态段存出现过的取值 |
| 聚类 | `ChildsPopularity` / `ChildsDispersion` / `ChildsConcentration` | 三个聚类特征，各由 `(N, 线性和, 平方和)` 三个大整数构成 |
| 关系 | `Parent` / `Childs` | 父指针（根为 nil）+ 以 `MapKey` 为键的子节点 map；叶子不建 map，位图也惰性创建 |

`MapKey` 形如 `tenant:fix:acme`、`segment:int:""`。子节点查找默认走这个键做精确匹配，只有路径段在固定值未命中时才退化为「同层遍历 + 值类型兼容」。

### 4.2 节点类型与键

| 节点类型 | 键的取值 | 语义 |
| --- | --- | --- |
| `root` | 空串 | 全树入口，深度 0，值类型为 empty |
| `tenant` | 租户名 | 根下一级分区；租户为空的流量不建任何节点，也不参与匹配 |
| `endpoint` | `scheme://host:port` | 端点即主机加端口，`http` 缺省 80、`https` 缺省 443，非 http/https 直接报错 |
| `segment` | 路径段字面量或空串 | 路径按 `/` 切分；升格为动态段后键为空串，语义由值类型承担 |
| `protocol` | `http1` / `http2` | 协议并入 API 身份；路径为空时直接挂在端点节点下 |
| `method` | `GET` / `POST` … | 方法层精确匹配，一个方法节点对应一条 API 元信息 |
| `status_code` | 状态码字符串 | 响应状态码；无响应的流量（状态码 0）不参与建树与匹配 |
| `query` / `req_header` / `rsp_header` | 固定键（如 `__QUERIES__`） | 名称集合节点：变体是参数名 / 头名，不引入具体取值 |

### 4.3 三个设计要点

- **名称集合节点只记名字，不记取值**。参数值与头值波动极大，若进入特征会让相似度被噪声主导；「出现过哪些参数名」才是稳定的结构信号。
- **变体位图是布隆过滤器**。名字与固定段值都经 MD5 后取 4096 位中的一位，因此「未命中」是确定的、「命中」有极小概率是误判，用于相似度比较而非权限或检索判断。
- **端点不拆 host 与 port**。`https://a.example.com:443` 与 `https://a.example.com` 是同一节点，但 `:8443` 是另一个端点；同一主机多端口会被视为不同 API 面。

---

## 5. 路径模板怎么长出来

### 5.1 段值类型识别

新建段节点时值类型恒为 fix，键就是字面量。归并阶段会对候选段值调用类型识别，按优先级取第一个命中：

```text
bool → int → float
  → date → datetime → year_quarter → year_week
  → 国家(ISO 3166-1) → 语言(ISO 639-2) → 货币(ISO 4217) → 文字(ISO 15924)
  → locale(RFC 1766 / RFC 4646) → 文件扩展名
  → hex（32/40/64 位分别判为 md5 / sha1 / sha256）
  → slug → string
```

识别结果决定段节点升格后的展示标签（`<int>`、`<uuid>`、`<md5>`、`<date>`、`<slug>`、`<str>` 等），也是模板串可读性的来源。

### 5.2 两阶段归并

`Merge` 从根节点递归下行，每个节点先递归处理子节点，再做本层归并：

| 阶段 | 触发条件 | 做法 | 结果 |
| --- | --- | --- | --- |
| 阶段一：同类型升格 | 子节点数 ≥ `childsThreshold`（默认 5） | 把 fix 段按识别出的值类型分组，组内两两相似才整体升格 | `/users/1001`、`/users/1002`… 收敛为 `/users/<int>` |
| 阶段二：混合升格 | 段节点命中 ≥ `hitsThreshold`（默认 2） | 两两比较，相似且值类型可混合（如 int 与 float → float）时合并 | 不同类型混用的同一位置收敛为一个动态段 |

升格产生的是新节点：它继承被合并节点的命中次数、变体位图、子节点与最后命中时间（同键子节点递归融合），原节点随后被摘除并释放引用。归并结束后重算聚类特征；学习流程在追加结束后必须再显式调一次归并，否则导出的节点带着旧特征，下一批次匹配会失真。

### 5.3 树不会无限膨胀

追加前先做一次过期清理：**命中数为 0 且最后命中时间超过 `clearTimeout`（默认 24h）** 的节点连同子树被删除。已被访问过的节点（命中 ≥ 1）不会因为冷而被清掉——这是「嗅探流量不该改变树形」与「长期无人访问的噪声该消失」之间的取舍。

---

## 6. 相似度：两套口径

### 6.1 算法家族与命名

先把「是什么算法」说清楚：**没有单一的论文算法名**。引擎是四种经典机制的拼装，其中只有相似度内核有明确出处。

| 环节 | 机制 | 经典名称 | 落地 |
| --- | --- | --- | --- |
| 树的组织 | 路径按 `/` 切段，逐层多叉树查找 | trie（前缀树） | `appendTransport` 的逐层 `matchOrCreate` |
| 节点相似度 | CF 三元组 `(N, LS, SS)` → 质心与半径 → 归一化距离 | BIRCH（Zhang et al., 1996）的聚类特征与簇半径 | `internal/pkg/ml` 的 `BirchClusterFeature` |
| 合并策略 | 自底向上、单遍、阈值触发 | 凝聚式层次聚类（single-pass 变体） | `mergeChilds` 的两阶段归并 |
| 取值去重 | 4096 位位图 + 字符串 MD5 取模 | Bloom filter | `CalBitmapPosition` |

对外描述建议用**基于 BIRCH 聚类特征的路径模板层次聚类**（CF-based hierarchical path clustering）。

CF 的可加性是整套设计成立的前提：`CF1 + CF2 = (N1+N2, LS1+LS2, SS1+SS2)`。因此跨批次、跨流量只需累加三个大整数，不必保留原始数据点——head 表只存九个矩（moment）列就能重建整棵树，树也才能按批次无限次增量生长。

### 6.2 与原版 BIRCH 的差异

| BIRCH 原版 | 本项目 |
| --- | --- |
| 建 CF 树，用直径阈值 T 控制插入 | 不建 CF 树，CF 直接挂在路径树节点上 |
| 输入是多维向量 | 每个特征是标量分布（如 `depth × hits`），CF 实际是一维 |
| 簇距离用 D0–D4 公式 | 自定义为「1 − min(1, 质心距 / 半径和)」，半径定义与 BIRCH 一致 |
| 有全局重建与精修阶段 | 无重建，靠批次增量归并 + 24 小时过期清理 |
| 只做聚类 | 额外以「值类型可合并」作为合并前置条件 |

两处容易被误认为算法的地方：值类型识别是校验器优先级链（正则 + ISO 编码校验），不是分类模型；路径模板也不是 Drain / LogMine 那类日志模板挖掘，而是靠「同层 CF 相似 + 值类型一致」逐步升格出来的。

### 6.3 三项聚类特征

聚类特征由三个标量族的统计量（N / 线性和 / 平方和）聚合而成，比较时按质心距离相对半径之和归一化到 `[0,1]`：

| 特征 | 计算口径 | 反映什么 |
| --- | --- | --- |
| 子节点热度 | `Σ(depth × hits)` | 这条路径下各层的访问量分布 |
| 子节点类型分布 | `Σ(depth × (子值类型哈希 × 子类型) × (父值类型哈希 × 父类型))` | 子树的类型组合是否同构 |
| 子节点值离散度 | `Σ(depth × 变体数)` | 每个位置上有多少种不同取值 |

### 6.4 两套口径

两种口径的差别是设计出来的：

| 口径 | 使用位置 | 公式 | 为什么 |
| --- | --- | --- | --- |
| 归并口径 | 段节点两两比较 | `热度×w1 + 类型分布×w2 + 值离散度×w3` | 两侧都是历次流量的累计，量级可比 |
| 匹配口径 | 候选流量与树内状态码节点 | `(结构×（w1+w3) + 类型分布×w2) × 名称集合覆盖度` | 候选侧只有一条流量，累计特征不可比 |

匹配口径里的「结构」只统计子节点深度分布，不看命中数；名称集合覆盖度按候选集合做分母（交集位数 / 候选位数），两侧都为空记 1 分、一侧为空记 0 分。用候选做分母而不是 Jaccard，是为了避免「树里积累的偶发可选头」把正常流量判成不相似。

判定阈值是 `confidenceThreshold`（默认 0.8），相似度大于等于阈值才算同一 API；权重默认 `popularityWeight=0.3`、`dispersionWeight=0.3`、`concentrationWeight=0.4`。

---

## 7. 核心算法

全部算法由三个函数构成：`appendTransport`（建树）、`merge`（归并）、`matchTransport`（匹配）。学习侧依次调用前两个，识别侧只调用第三个；三条路径共用同一套节点与相似度定义。

### 7.1 建树：appendTransport

```text
append(tran):
  if tran.tenant == "": 跳过整条流量                       # 不建节点，也不参与匹配
  prev = root
  prev = matchOrCreate(prev, tenant,      tran.tenant)
  prev = matchOrCreate(prev, endpoint,    scheme://host:port)
  for seg in split(trim(path, "/"), "/"):
      prev = matchOrCreateSegment(prev, seg)              # 先精确 fix，再按值类型兼容
  prev = matchOrCreate(prev, protocol,    "http1" | "http2")
  prev = matchOrCreate(prev, method,      tran.method)
  prev = matchOrCreate(prev, status_code, tran.statusCode)
  upsertNameSet(prev, query,       查询参数名集合)
  upsertNameSet(prev, req_header,  请求头名集合)
  upsertNameSet(prev, rsp_header,  响应头名集合)
```

`matchOrCreateSegment` 是唯一的非精确分支：先按 `(segment, fix, 字面量)` 找固定节点；找不到再遍历同层段节点，取第一个满足 `VTypeInclude(树节点类型, 当前值类型)` 的动态节点（`<str>` 能吸收 slug，`<float>` 能吸收 int）；都没有才新建 fix 段节点。

命中既有节点时只做三件事：`Hits += 1`、刷新 `LastHitTime`、动态段把本次取值写入变体位图。名称集合节点按「一条流量计一次命中」，名称只进位图——否则多个头名会把热度放大成「名称数 × 流量数」，让热度特征失真。

### 7.2 归并：merge

```text
merge(node):
  if node 是叶子: return
  for child in node.Childs: merge(child)                  # 自底向上
  if |node.Childs| >= childsThreshold:
      groups = 按 SegmentVTypeRecognize(key) 给 fix 段分组
      for vtype, group in groups:
          if |group| < childsThreshold: continue
          if 组内相邻两两 compare 不通过: continue        # compare 用归并口径
          leader = 新建段节点(vtype, key = "")
          for n in group: leader.inherit(n); detach(n)
          挂到 node；同键已存在则 inherit 进已有节点
  两两比较剩余段节点（Hits >= hitsThreshold）:
      if compare 通过 且 VTypeMixin(x.type, y.type) 成功:
          leader = 新建段节点(混合后的类型, key = "")
          leader.inherit(x); leader.inherit(y)
          挂到 node 或并入同键节点；标记 x、y 待删除
  删除被合并节点并递归释放子树引用；重算 node 的三个聚类特征
```

两个细节值得记住：

- **先递归子节点、再归并本层**。父层的相似度依赖子层算好的聚类特征，顺序反了会拿到旧特征。
- **归并一定产生新节点**。旧节点可能仍被上层引用，就地改键或改值类型会破坏父 map 的索引，所以用「新建 leader + 继承 + 摘除旧节点」。

`inherit` 合并的是命中数、变体位图、最后命中时间与整棵子树（同键子节点递归融合），不是简单替换。

### 7.3 匹配：matchTransport

```text
match(tran, cfg):
  if tran.tenant == "" or tran.statusCode == 0: return 未识别
  prev = root
  prev = matchChildOrFail(prev, tenant,      tran.tenant)      # 任一层缺失即未识别
  prev = matchChildOrFail(prev, endpoint,    scheme://host:port)
  for seg in split(path, "/"):
      prev = matchChildOrFail(prev, segment, seg)              # 含值类型兼容
  prev = matchChildOrFail(prev, protocol,    protocol)         # 不跨协议回退
  prev = matchChildOrFail(prev, method,      method)
  treeNode = matchChildOrFail(prev, status_code, statusCode)
  candidate = 用这条流量构造完整状态码节点（含三类名称集合）
  sim  = structure(candidate, treeNode)   * (w1 + w3)
  sim += dispersion(candidate, treeNode)  * w2
  sim *= nameSetCoverage(treeNode, candidate)                  # 三项名称集合覆盖度均值
  return treeNode.apiMeta(), sim, sim >= cfg.confidenceThreshold
```

与建树的关键差异是**只读不建**：匹配路径不得修改快照树，否则并发识别会污染共享内存。候选节点是临时对象，只为算相似度而存在。

### 7.4 相似度计算与代价

```text
compare(cf1, cf2) = 1 - min(1, |centroid1 - centroid2| / (radius1 + radius2))
```

聚类特征只保存 `(N, 线性和, 平方和)` 三个大整数，质心与半径都能由这三个量常数时间推出，不必保留原始数据点；两侧半径和与距离同时为 0 时记 1 分。

| 操作 | 复杂度 | 说明 |
| --- | --- | --- |
| 建树单条流量 | O(路径段数) | 每层一次 map 查找，只有动态段才遍历同层 |
| 归并单层 | O(k²)（k 为该层子节点数） | `hitsThreshold` / `childsThreshold` 先把候选压到很小 |
| 匹配单条流量 | O(路径段数 + 名称集合位数) | 无锁读快照，不写任何节点 |
| 内存 | 每节点约 512 B 位图（4096 位）+ 常数 | 叶子不建 `Childs` map，位图惰性创建 |

---

## 8. 批次、窗口与幂等

- **批次号是 Unix 小时数**（`时间戳 / 3600`）。批次号可直接还原成 UTC 整点，历史表的 TTL 表达式据此按批次过期。
- **目标批次由触发时间决定**，不是由「当前时间」决定：任务载荷里的游标时间点即使因积压补投或重试晚到，也仍然落到同一个批次，配合 `head >= target` 即跳过的判断，保证同批次不重复学习。
- **学习窗口是 `[源批次起点, 目标批次起点)`**：源批次取 head 的批次，head 为空时回退为「目标批次前 1 小时」；窗口左边界不会早于 `目标批次 - clearTimeout`，避免长时间停机后一次任务扫描数天流量。
- **来源顺序固定为 h1 → h2**。两个来源各自按 `created_at ASC` 分批读取，协议节点天然隔离两者，所以来源顺序不影响最终树形。
- **无响应状态码的行在读取阶段就被跳过**：状态码层是必经节点，这类流量进去只会污染热度。

---

## 9. 持久化：head 快照与历史批次

| 用途 | 存储 | 写入方式 | 保留 |
| --- | --- | --- | --- |
| head 快照（权威） | PostgreSQL core 库 `http_api_nodes_head` / `http_api_meta_head` | staging 表全量写入 + 只含 `ALTER TABLE RENAME` 的短事务交换 | 不设 TTL，停机恢复的唯一来源 |
| 历史批次（审计） | ClickHouse raw 库 `http_api_nodes` / `http_api_meta` | 同样的遍历与批量写入，不同存储模型 | 按批次分区，24 小时过期 |

几个关键约定：

- **先写 head，再写历史**。head 替换成功即视为本次学习成功；历史批次写失败只记告警，不回滚、不重试——它不是权威副本。
- **交换而不是删除重建**。staging 先 `TRUNCATE`（此时无读者，不阻塞前端），写完再交换表名；交换是纯元数据操作，读者最多被阻塞毫秒级，交换后 staging 里是上一份快照，立即清空以免死元组堆积。
- **加载用只读可重复读事务**。多条批量 SELECT 属于同一快照，不会因为并发的 head 替换提交而重建出「半新半旧」的树。
- **重建依赖前序与深度**。head 按 `sequence`（前序遍历序号）读出，按 `depth` 还原父子关系；深度跳级超过 1 直接报错，不做容错猜测。
- **每行冗余租户**。租户不只是根下一级节点，还写在每个节点行上，使租户隔离与子节点查询都是等值过滤。

---

## 10. 多实例快照同步

刷新有两条触发路径，共用同一套收敛逻辑：

1. **变更事件**（低延迟）：学习完成或演示数据重建 head 后，经统一配置变更总线以 `apitree` scope 发布，key 为目标批次号；订阅端据此只加载指定批次。
2. **周期兜底**（事件丢失）：总线按 `refreshInterval`（默认 5m）做一次全量对齐。

为避免所有实例同时从数据库全量加载，加载过程受 etcd 保护：

| etcd 键 | 语义 |
| --- | --- |
| `apitree/http/instances/<memberID>` | 在线实例注册，租约 30 秒，存活即在线 |
| `apitree/http/snapshot/<batch>/lock` | 批次刷新锁，CAS 抢锁 + 租约（默认 30 秒），持锁者崩溃自动失效 |
| `apitree/http/snapshot/<batch>/refreshed/<memberID>` | 实例完成标记，用于屏障判定 |

流程是：抢锁前随机抖动 → CAS 抢锁 → 抢不到就等锁被删除（默认最长 1 分钟）后重试一次 → 持锁加载并续约 → 写完成标记 → 屏障检查（完成标记数 ≥ 在线实例数才删除锁与标记）。锁未删除时，等待方观察到删除事件再来；持锁实例异常退出时锁随租约过期。本实例加载完成后立即替换自己的快照，不等待屏障。

幂等性靠批次比较：当前快照批次已不低于目标批次时直接返回，不做重复加载。

---

## 11. 与标签、API 聚合的衔接

- **回填的列**：`api_id`（方法节点 UUID）、`api`（端点 + 路径模板）、`api_confidence`、`api_batch`。API 的方法与流量自身的方法恒等（方法层精确匹配），因此不重复存列。
- **标签维度 `api` 的取值是「方法 + 空格 + 模板」**，由 ClickHouse 物化视图在写入 `tag_summings` 时拼接（`concat(method, ' ', api)`）；`api` 为空时该维度不出行。
- **维度口径必须与物化视图展开列一致**：h1 与 h2 各一张 `*_2_tag_summings` 物化视图，都展开 `fpTcpClientSig` / `fpTcpServerSig` / `api` / `clientId` / `userId`。新增维度要同时改模型常量、标签目标清单与物化视图，缺一处会静默少数据。
- **API 聚合页读的是 head 快照**：元信息列表来自 `http_api_meta_head`，树形结构按 `parent + sequence` 从 `http_api_nodes_head` 展开，因此页面看到的是「最近一次学习的结果」，而不是流量表的实时聚合。

---

## 12. 关键配置

配置段前缀为 `apitree`，未声明该段的旧配置直接使用结构体默认值。

| 配置项 | 默认 | 作用 |
| --- | --- | --- |
| `confidenceThreshold` | `0.8` | 判定同一 API 的相似度阈值 |
| `popularityWeight` / `dispersionWeight` / `concentrationWeight` | `0.3` / `0.3` / `0.4` | 三项聚类特征在相似度中的权重 |
| `appendMergeInterval` | `100` | 追加多少条流量触发一次中途归并 |
| `hitsThreshold` | `2` | 参与两两比较的段节点命中下限 |
| `childsThreshold` | `5` | 触发同类型升格与分组的子节点数量下限 |
| `clearHitsThreshold` | `1` | 过期清理时保留的命中下限（低于该值才可能被清） |
| `clearTimeout` | `24h` | 过期清理的时间阈值，同时是学习窗口的最大回看跨度 |
| `batchSize` | `10000` | 数据库批量读写条数 |
| `refreshInterval` | `5m` | 快照兜底轮询间隔 |
| `lockTtl` / `barrierTimeout` / `lockJitter` | `30s` / `1m` / `2s` | 刷新锁租约、屏障等待上限与抢锁抖动 |

学习任务本身在调度器里配置：`apitree:http:learn`，cron `10 * * * *`（每小时第 10 分钟学习上一个小时批次）、超时 10 分钟、重试 3 次、积压窗口 6 小时、积压上限 6。

---

## 13. 关键指标

| 指标 | 维度 | 用途 |
| --- | --- | --- |
| `zk.identification.api.lag` | 批次 | 学习侧：目标批次与 head 批次之差；刷新侧：目标批次与已加载批次之差 |
| `zk.identification.api.snapshot_meta_count` | 批次 | 本轮落库的 API 元信息条数，判断树是否在正常扩张 |
| `zk.identification.api.similarity` | 租户 / 协议 | 命中记录的相似度分布，阈值调参的主要依据 |
| `zk.identification.api.similarity_threshold` | 批次 | 当前生效阈值，便于回溯「某天之后命中率变了」 |
| `zk.identification.evaluations` / `.duration` / `.findings` | 结果 / 领域 | 识别受检单元的成功、未命中、出错与耗时 |
| `zk.identification.skips` | 原因 | `no_snapshot`（快照未加载）与 `no_status_code`（无响应）两类跳过 |
| 趋势口径 `zk.identification.trend.api_*` | 协议 | 相似度分位、滞后均值与最大值 |

学习与刷新本身不是受检单元（不记 evaluations 与耗时）；`lag` 只在收敛动作发生时刷新，长期没有学习任务时它的值会停在旧值。

---

## 14. 关键不变量

1. **head 快照是唯一权威**，历史批次只做审计；重建树只读 head，不回放历史。
2. **批次号 = Unix 小时数**，学习目标批次由触发时间决定，`head >= target` 必须跳过。
3. **head 替换必须是 staging + 表名交换**，不允许原地清空再写——否则读者会看到空树或半棵树。
4. **学习单写**：只有选主成功的实例调用 `Learn`；识别侧只读快照，不得持有可变引用。
5. **租户与协议是硬隔离**：租户为空的流量不建节点、不参与匹配；协议节点缺失即未识别，不跨协议、不跨租户回退。
6. **状态码是必经层**：状态码为 0 的流量既不进学习窗口，也不参与匹配。
7. **名称集合只记名字**，不得把参数值或头值写入变体，否则相似度会被取值噪声主导。
8. **匹配不得使用累计量**（命中数、变体总数）作为特征，否则同一流量会随学习量增长而失配。
9. **追加结束后必须归并一次**，否则导出的节点携带陈旧聚类特征。
10. **归并产生新节点、继承旧节点**，不得就地改写被合并节点的键或值类型（它可能仍被上层引用）。
11. **阈值与权重只在配置里改**，不得在节点代码里就地写死常量。
12. **维度取值与物化视图展开列同名同义**，改动需三处同步。

---

## 15. 失败模式与降级

| 失败点 | 行为 | 是否影响主流程 |
| --- | --- | --- |
| head 尚未建立 | 从空树开始学习；刷新侧保持当前（空）快照 | 否，首次学习后自愈 |
| head 批次不早于目标批次 | 直接跳过本次学习（幂等） | 否 |
| 学习任务积压超过 6 小时 | 超出积压窗口的触发点被丢弃，只处理最近若干个 | 部分批次缺失（后续批次基于 head 继续，不回补） |
| 单条流量转换失败（Host 为空、URL 非法） | 记告警并跳过该行，学习继续 | 否，该行不进树 |
| 历史批次写入失败 | 只记告警，head 已生效，不重试 | 否 |
| 变更广播失败 | 其它实例靠周期兜底（默认 5m）对齐 | 否，延迟收敛 |
| 快照未加载即接收流量 | 返回未识别，但 `api_batch` 仍为 0 | 否，该批流量无 API 归属 |
| 抢锁失败 | 等锁释放后重试一次；仍失败则本次刷新报错，等下一轮 | 否 |
| 持锁实例崩溃 | 锁随租约（默认 30s）过期，等待方重新抢锁 | 否 |
| 屏障长时间无法凑齐 | 锁保留但会在租约到期后失效，不会永久阻塞 | 否，可能重复加载一次 |
| 相似度低于阈值 | 返回未识别（`api` 为空、`confidence` 为 0） | 否，只缺归属 |
| 段值类型识别错误（如纯数字用户名被识别为 int） | 该位置被升格为 `<int>`，不同用户名可能被并入同一模板 | 是（模板过粗，需要人工纠错） |
| 节点 key 冲突（同类型同值重复插入） | 建树返回错误，本次学习失败并重试 | 是（数据或逻辑异常） |

---

## 16. 源码索引

| 主题 | 文件 |
| --- | --- |
| 树结构、追加、匹配入口、批次换算 | `internal/domain/apitree/http/tree.go` |
| 节点、聚类特征、归并升格、过期清理、相似度 | `internal/domain/apitree/http/node.go` |
| BIRCH 聚类特征（CF、质心、半径、比较） | `internal/pkg/ml/cluster.go` |
| 值类型识别、升格关系、标签与位图位置 | `internal/domain/apitree/http/vtype.go` |
| 端点提取（scheme + host + port） | `internal/domain/apitree/http/url.go` |
| 节点类型与值类型枚举注册 | `internal/domain/apitree/http/enum.go` |
| head 快照原子替换、加载、批次查询 | `internal/domain/apitree/http/head.go`、`dumper.go` |
| 批次学习、窗口读取、广播 | `internal/domain/apitree/recognizer/learner.go` |
| 识别器与匹配结果 | `internal/domain/apitree/recognizer/recognizer.go` |
| 流量适配（h1 / h2）、头名派生 | `internal/domain/apitree/recognizer/convert.go` |
| 运行时配置 | `internal/domain/apitree/recognizer/config.go` |
| 多实例快照刷新（锁、屏障、实例注册） | `internal/domain/apitree/recognizer/refresh.go` |
| 学习任务处理器 | `internal/adapter/worker/handlers/apitree/learn.go` |
| 入库前回填 API 归属 | `internal/adapter/worker/processors/flow/api.go` |
| 调度任务默认值 | `internal/cmd/default_config.go` |
| 依赖装配 | `internal/app/provider/apitree.go` |
| head 与历史批次表结构 | `internal/migrations/core/001_init.sql`、`internal/migrations/raw/001_init.sql` |
| 树与元信息模型 | `internal/models/api/*.go` |
| 流量侧 API 列 | `internal/models/network/http.go` |
| 标签目标与维度 | `internal/domain/tagengine/registry.go` |
