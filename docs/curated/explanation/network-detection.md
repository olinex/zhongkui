# 网络指纹与协议检测

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/network/detectors`、`internal/pkg/huginn`、`internal/adapter/worker/handlers/pcap/transformer.go`、`internal/domain/network/tcp/reassembler.go`、`internal/models/network/http.go`、`internal/models/network/http2.go`、`internal/models/network/tcp.go`、`internal/domain/tagengine/registry.go`、`internal/models/enum.go`、`internal/migrations/raw/001_init.sql`

面向：需要判断「这条流量为什么被识别成这个协议/这个设备」的安全运营与后端研发，以及要新增协议探测器、扩展指纹维度或校准规则阈值的人。

> 目标：读完能回答——被动指纹在哪个环节、用哪些包算出来；协议探测器按什么顺序、依据哪些控制流信号被选中；指纹从包表一路透传到业务模型与标签维度的路径；哪些失败只计数、哪些失败会中断一条流。
> 说明：本文讲检测原理与选择逻辑，不复述 h2 帧结构与落库字段。指纹引擎的包级输入契约由生成页维护：[被动指纹引擎契约（huginn）](../../generated/explanation/fingerprint-engine.md)；明文 HTTP/2 的帧/HPACK/流表细节见 `docs/curated/explanation/http2-plaintext-pipeline.md`，采集端明文来源见 `docs/curated/explanation/capture-pipeline.md`，标签规则执行见 `docs/curated/explanation/tag-engine-and-events.md`。

---

## 1. 结论摘要

zhongkui 的识别能力分四段：**包级被动指纹 → 流级协议探测 → 应用层建模 → 标签维度**。核心事实：

1. **指纹只在握手包上算**。只有 `SYN` / `SYN-ACK` 会被拼接成原始头字节送进指纹引擎，因为操作系统 TCP 栈的自报特征（TTL、窗口、选项布局、MSS、各类 quirk）只集中在三次握手的前两个包里；连接建立后这些字段不再出现。
2. **签名库内嵌、纯 Go**。`internal/pkg/huginn` 是 p0f 风格的被动指纹移植，`p0f.fp` 与本地扩展 `p0f.local.fp` 以 `go:embed` 内嵌，不依赖外部编译器或 FFI。
3. **指纹失败不阻断导入**。签名未命中、解析失败、缺握手包都只累加导入统计（`TCPFingerprint` / `FingerprintErr`），流水线照常继续。
4. **协议选择由显式优先级决定**。检测器注册表按优先级常量排序：h2c（`-100`）→ HTTP/1.x（`0`）→ 未解密 TLS 记录流（`100`），顺序写死在常量语义里，新增探测器不需要改调用方。
5. **三种控制流错误区分「等待 / 回退 / 丢弃」**：`ErrDataIncomplete` 等后续数据、`ErrProtocolMismatch` 回退给下一个探测器且不计失败、`ErrStreamDiscarded` 是终态丢弃并释放重组缓冲。
6. **两类指纹在不同阶段产出**：TCP 指纹来自 `StreamMeta`（pcap 阶段识别、组包时透传）；HTTP 指纹在 `Build` 阶段用 `Extract` 捕获的原始头字节现算，再交给 `guessDevice` 推导设备类别。
7. **MTU 取客户端优先、服务端回退**；两侧都没有指纹时落零值结构，不做插值猜测。
8. **指纹落成列后就是标签维度**。h1 与 h2 两张目标模型都登记了 `fpTcpClientSig` / `fpTcpServerSig` / `api` / `clientId` / `userId`，ClickHouse 物化视图按维度展开到 `tag_summings`，事件规则据此做窗口统计与告警。

---

## 2. 范围与边界

| 属于本文 | 不属于本文 |
| --- | --- |
| 被动 TCP/HTTP 指纹的输入、引擎与落列 | TLS 解密、密钥材料与采集侧重写（见采集链路文档） |
| 检测器注册表、优先级与选择顺序 | h2 帧层、HPACK、流表状态机内部（见明文 HTTP/2 文档） |
| 三类控制流错误的语义 | 标签规则校验、事件聚合与抑制（见标签引擎文档） |
| 指纹到标签维度的接入方式 | API 树识别与 API 元信息聚合（见流量数据模型文档） |

两条容易被误解的边界：

- **后端不解析 TLS**。到达后端的未解密 TLS 流由 `AppEncrypted` 按策略丢弃，不产生业务行；能进入明文探测器的只有 h2c 与采集侧已解密的报文。
- **检测器不做内容筛选**。探测器只回答「这段字节像哪个协议」，是否落库、是否打标由下游决定；唯一的丢弃决策是「未解密 TLS 记录流」。

---

## 3. 一条流被识别的完整路径

```mermaid
flowchart TB
  P["pcap 分片（worker 导入）"] --> T["transformer.enrichTCPFingerprint<br/>仅 SYN / SYN-ACK"]
  T --> R[("packet_ipv4_tcps / packet_ipv6_tcps<br/>PacketTCPFingerprint")]
  T -->|"指纹随包透传"| RM["TCP 重组器<br/>StreamMeta.Client/ServerFingerprint"]
  RM --> D{"检测器注册表<br/>按优先级依次尝试"}
  D -->|"h2c 前言 / Upgrade"| H2["AppH2 连接级探测器"]
  D -->|"HTTP/1.x 请求行"| H1["AppHttp 探测器"]
  D -->|"TLS 记录头"| F["AppEncrypted<br/>策略丢弃"]
  H1 --> B1["Build：HttpTransport<br/>TCP 指纹 + HTTP 指纹 + 设备猜测"]
  H2 --> B2["Build：Http2Transport<br/>TCP 指纹"]
  B1 --> TAG["tagengine：fpTcpClientSig / fpTcpServerSig / api / clientId / userId"]
  B2 --> TAG
  TAG --> SUM[("tag_summings")]
```

四个阶段各自的输入输出：

| 阶段 | 输入 | 输出 | 失败语义 |
| --- | --- | --- | --- |
| 包级指纹 | 单个 `SYN` / `SYN-ACK` 的原始头字节 | `PacketTCPFingerprint`（OS、OSQuality、Sig、MTU） | 只计数，不阻断导入 |
| 流级探测 | 重组后的双向字节流 + `StreamMeta` | 协议判定结果 | 等待 / 回退 / 丢弃三种控制流 |
| 应用层建模 | `Extract` 解析对象 + 元信息 | `HttpTransport` / `Http2Transport` | 建模型失败即该条流不产出 |
| 标签聚合 | 已落库行的指纹列 | `tag_summings` 维度行 | 维度未登记则该模型不出选项 |

---

## 4. 检测器注册表与选择顺序

`base.go` 定义三件事：`AppProtocolDetector`（`Detect` / `Extract` / `Build` 三步分离）、`StreamMeta`（会话级元信息：TraceID、客户端/服务端地址与端口、ISN、双向被动指纹、时间戳与按方向的时间查询）、以及有序注册表。

注册表按**显式优先级**稳定排序，数值小者先被尝试：

| 优先级常量 | 取值 | 使用者 | 为什么是这个位置 |
| --- | --- | --- | --- |
| `DetectorPriorityH2` | `-100` | `AppH2`（`http2`） | h2c 前言不是合法的 HTTP/1.x 请求行，但升级入口开头就是普通 HTTP/1.1 请求；只有排在 http1 之前，`Upgrade: h2c` 才会被 h2 探测器接管 |
| `DetectorPriorityDefault` | `0` | `AppHttp`（`http`） | 同优先级的常规明文协议按注册顺序稳定排列 |
| `DetectorPriorityEncrypted` | `100` | `AppEncrypted` | 只有全部明文探测器都不命中时才判为 TLS 记录流并丢弃，避免误伤明文 |

配套约定：

- **同一协议只允许注册一次**。`RegisterAppProtocolDetectorWithPriority` 遇到重复协议直接 panic——注册表是运行期固定装配的全局表，重复注册属于装配错误，静默覆盖会让「实现与预期不符」变得不可见。
- **注册与依赖注入分离**。探测器在包 `init` 中注册；正文落库所需的 S3 客户端由组包层通过 `InjectObjectClients` 调用 `LookupAppProtocolDetector` 后注入（幂等、原子指针写入），不允许用重复注册来「顺手注入」。
- **探测器实例无状态**。单流状态放在会话对象里（如 h2 的 `h2Conn`），连接级探测器由重组器按流复用同一会话，一条 TCP 流一个会话。
- **未知协议不猜**。所有探测器都返回 `ErrProtocolMismatch` 时该流只是没有应用层产出，不会被强行归类。

### 4.1 三种控制流错误

| 错误 | 含义 | 调用方行为 | 是否计失败 |
| --- | --- | --- | --- |
| `ErrDataIncomplete` | 数据不足以构成完整消息（如 h2 前言被拆在多段里） | 等待后续数据包后重试 | 否 |
| `ErrProtocolMismatch` | 数据已足够判定，但不是本协议（连接级探测器前缀不成立） | 回退到下一个探测器 | 否 |
| `ErrStreamDiscarded` | 按策略丢弃（未解密 TLS 记录流） | 不产出业务对象，提前释放重组缓冲，以正常结束返回 | 否，另记 `tcp.flows.discarded` |

区分这三者的意义在于：**「还没看够」「看够了但不是」「确定不要」必须可分辨**，否则要么过早判死一条慢流，要么把丢弃算成解析失败、污染故障率。

---

## 5. 被动 TCP 指纹从哪来

指纹引擎是 `internal/pkg/huginn`（p0f 风格纯 Go 实现）。它对外的契约与上游一致：

- 输入 `TCP` 时必须含握手包，否则返回「无结果」；命中后即使 OS 未匹配，也会返回 `sig` 与 `mtu`（`os` 为空串、`os_quality` 为 `0.0`），`mtu` 缺省 1500。
- 输入 `HTTP` 头字节时，浏览器 / 服务端未匹配的字段为空串、`quality` 为 `0.0`。
- 空输入、无法解析、签名库不可用时返回空结果，不抛错。

流水线只在 `enrichTCPFingerprint` 里调用它：仅对 `SYN` / `SYN-ACK` 拼接网络层 + 传输层的**原始头字节**，IPv4 走 `AnalyzeTCPIPv4`、IPv6 走 `AnalyzeTCPIPv6`，结果回填到 `PacketTCPFingerprint` 并随数据包模型写入 `packet_ipv4_tcps` / `packet_ipv6_tcps`。

组包阶段，重组器把两端指纹放进 `StreamMeta.ClientFingerprint` / `StreamMeta.ServerFingerprint`；`Build` 阶段由 `buildTcpFingerprint` 汇总为 `HttpTransport.TcpFingerprint`：

| 目标列 | 来源 |
| --- | --- |
| `fp_tcp_client_os` / `_quality` / `_sig` | 客户端 `SYN` 的识别结果 |
| `fp_tcp_server_os` / `_quality` / `_sig` | 服务端 `SYN-ACK` 的识别结果 |
| `fp_tcp_mtu` | 客户端优先，客户端缺失时回退服务端 |
| `fp_tcp_handshake_captured` | 两侧指纹指针任一非 nil（至少捕获到 SYN / SYN-ACK 握手样本） |

`PacketIPv4TCP.TcpFingerprint` / `PacketIPv6TCP.TcpFingerprint` 对 `SYN` / `SYN-ACK` 始终返回非 nil 结构（即使指纹库未命中、字段为空），非握手包返回 nil，因此「已拿到握手样本但指纹库未命中」与「整条流没有握手样本」在 `fp_tcp_handshake_captured` 上可区分；导入统计另以 `TCPFingerprintMiss` 单独计数未命中次数。一侧指纹缺失时只该侧字段为空，另一侧照常落库；两侧都没有握手样本时指纹字段为零值且 `fp_tcp_handshake_captured=false`，**不根据 HTTP 头或端口反推**。

---

## 6. HTTP 指纹与设备猜测

HTTP 指纹不在 pcap 阶段产生，而是 `HttpDetector.Extract` 把原始请求/响应头字节存进请求上下文（`rawHTTPKey`），`Build` 时由 `buildHttpFingerprint` 现算：

| 调用 | 输入 | 回填字段 |
| --- | --- | --- |
| `huginn.AnalyzeHTTPRequest` | 原始请求头字节 | `fp_http_browser`、`fp_http_browser_quality`、`fp_http_language` |
| `huginn.AnalyzeHTTPResponse` | 原始响应头字节 | `fp_http_server`、`fp_http_server_quality` |

h2 行复用同一分析口径（`analyzeHttpFingerprint`）：`buildH2HttpFingerprint` 由有序头块重建等价 h1 的请求/响应头字节（头名按 HTTP/1.1 规范大小写规范化、`:authority` 映射为 `Host`、其余伪头不进入头块），因此 `http2_transports` 与 `http_transports` 带同一组 `fp_http_*` / `fp_device_guess` 列。

h1 与 h2 的头名在观测提取与签名解析两侧都按 HTTP 规范做大小写规范化（HTTP 头名大小写不敏感），因此全小写头名（如 hyper/axum 等 Rust 服务端）与规范大小写命中同一签名。请求缺少 `User-Agent` 或响应缺少 `Server` 时，签名库无法给出可信身份，对应字段直接保持空串、quality 为 0，不进入匹配；请求的语言偏好仍从 `Accept-Language` 提取。`p0f.local.fp` 在 `p0f.fp` 之后拼接加载，补充现代浏览器（Chrome / Edge / Firefox / Safari）与服务端（nginx 无版本、OpenResty、Caddy）签名。

请求未携带原始头字节（上下文里没有 `rawHTTPKey`）时，指纹字段保持零值、不抛错，设备类别仍由 `guessDevice` 给出显式枚举值。`guessDevice` 按固定优先级推导 `fp_device_guess`：

```text
移动端（客户端 OS 命中 android/ios/ipad/iphone/symbian/blackberry/windows phone）
  > 桌面端（识别出浏览器且 quality > 0）
  > 服务端（识别出服务端软件且 quality > 0）
  > IoT（既无浏览器也无客户端 OS 指纹）
  > 未知
```

这里有个容易忽略的事实：**设备类别是启发式，不是证据**。它的价值在于给运营一个「这批流量大概来自什么端」的粗粒度视角，不能作为单条告警的判定依据；质量分为 0 的指纹一律不参与「桌面端 / 服务端」判定，但会落到数据列里。`fp_device_guess` 取值来自枚举类 `deviceCategory`（`mobile` / `desktop` / `server` / `iot` / `unknown`），中英双语 label 由枚举注册表下发，前端经枚举缓存解析；`unknown` 是显式兜底成员，零值不承载语义。

---

## 7. 从指纹到标签

指纹既是展示字段，也是标签引擎的输入维度。`tagengine` 的静态目标清单里，`HttpTransport` 与 `Http2Transport` 都登记了五个维度（三个指纹 / API 维度加两个标识维度）：

| 维度常量 | 存储值 | 语义 |
| --- | --- | --- |
| `DimensionFPTcpClientSig` | `fpTcpClientSig` | 客户端 TCP 被动指纹签名 |
| `DimensionFPTcpServerSig` | `fpTcpServerSig` | 服务端 TCP 被动指纹签名 |
| `DimensionAPI` | `api` | 「请求方法 + 空格 + API 路径模板」 |
| `DimensionClientID` | `clientId` | 身份规则提取的客户端标识，未识别为 `anonymous` |
| `DimensionUserID` | `userId` | 身份规则提取的用户标识，未识别为 `anonymous` |

约束有两层：**维度取值必须与 ClickHouse 物化视图展开列一致**（h1/h2 各一张 `*_2_tag_summings_mv`），且**未登记维度的模型不出维度选项**——所以新增一个「按浏览器告警」的维度，必须同时改 `models.Dimension`、`tagengine` 目标清单与物化视图，缺一处就会静默少数据。

事件规则侧按维度做窗口统计：`tag_event_rules` 的规则主体可以直接指定 `fpTcpClientSig` 这类维度（以及维度取值）来过滤，因此「某类指纹签名在窗口内激增」是开箱即用的告警形态，不需要额外建模。

---

## 8. 明文 h2c 的检测入口

`AppH2` 是连接级探测器：一次提取可产出 0..N 条已完成流，未收口的流留在会话里等待后续帧。两个入口的判定方式不同：

| 入口 | 识别依据 | 未命中时的行为 |
| --- | --- | --- |
| prior-knowledge | 连接开头 24 字节连接前言 `PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n` | 前言被拆在多段里时返回 `ErrDataIncomplete` 等待 |
| HTTP/1.1 Upgrade | 请求同时带 `Connection: Upgrade` 与 `Upgrade: h2c`，且服务端返回 `101 Switching Protocols` | 非 101 响应回退给 HTTP/1 探测器且不消费任何字节；101 未到达时等待 |

升级请求映射为 stream 1，`Host` 映射为 `:authority`，`Connection` / `Upgrade` / `HTTP2-Settings` 等连接级头不进入有序头列表；带 chunked 请求体的升级请求不支持在升级路径内解析，按 HTTP/1 处理。帧层、HPACK、流表与资源上限见 [明文 HTTP/2 采集与建模](http2-plaintext-pipeline.md)。

---

## 9. 关键指标

| 指标 / 统计 | 维度 | 用途 |
| --- | --- | --- |
| 导入统计 `TCPFingerprint` / `TCPFingerprintMiss` / `FingerprintErr` | 每次 pcap 导入任务 | 判断指纹引擎是否在正常工作；`TCPFingerprintMiss` 单列「拿到握手样本但未命中签名」，与解析失败分开；失败率骤升通常意味着签名库或包结构变化 |
| `tcp.h2.parse_errors` | 全局 | h2 帧/HPACK 非法导致的连接降级 |
| `tcp.h2.refused_streams` | 全局 | 并发未完成流超限被拒绝的 h2 流数量（不产出业务行） |
| `tcp.detector.hits` | `tcp.app.protocol` | 各协议探测器的命中次数，用于判断新增探测器是否真正生效 |
| `tcp.detector.mismatches` | `tcp.app.protocol` | 前缀误命中后回退（`ErrProtocolMismatch`）的次数，用于识别互相抢流的探测器 |
| `tcp.flows.discarded` | `tcp.discard.reason="encrypted"` | 未启用采集侧解密时的 TLS 记录流丢弃量 |
| `tcp.h2.streams_flushed` | `reason="idle"\|"eof"\|"degraded"` | 未完成响应的提前收口量 |

指纹识别本身没有独立的 OTel 指标，只有导入统计计数——这意味着「指纹质量下降」只能通过数据列的空值率间接观察。

---

## 10. 关键不变量

1. **指纹只在 `SYN` / `SYN-ACK` 上计算**，不扩展到数据包或 ACK，否则指纹语义与 p0f 签名库不再可比。
2. **检测器优先级常量的语义不可调整**：`h2 < http1 < encrypted`。把 encrypted 提到明文之前会把明文流误判为加密流。
3. **同一协议只注册一次**，重复注册是装配错误，直接 panic。
4. **探测器实例无状态**，单流状态只能放在会话对象里；连接级探测器的会话按 TCP 流唯一。
5. **`ErrStreamDiscarded` 是终态**，不得重试；`ErrProtocolMismatch` 不得计入失败指标，回退量单独计 `tcp.detector.mismatches`。
6. **指纹失败只计数**，绝不中断导入或丢弃数据包。
7. **设备猜测优先级固定**：移动端 > 桌面端 > 服务端 > IoT > 未知，且质量分为 0 的指纹不参与「桌面端 / 服务端」判定。
8. **维度取值单点定义**：`models.Dimension` 常量、`tagengine` 目标清单与 ClickHouse 物化视图展开列三者必须同名同义。
9. **MTU 客户端优先、服务端回退**，两侧缺失时留空，不插值。
10. **握手样本与指纹结果分开记录**：`fp_tcp_handshake_captured` 表达是否拿到握手包样本，指纹字段表达是否命中签名；流量详情对无样本显式标注「无握手样本」，对样本存在但未命中标注「指纹库未命中」。

---

## 11. 失败模式与降级

| 失败点 | 行为 | 是否影响主流程 |
| --- | --- | --- |
| 签名未命中（OS / 浏览器 / 服务端无匹配） | 对应字段为空串、quality 为 0，`sig` / `mtu` 仍填充；导入统计累加 `TCPFingerprintMiss` | 否 |
| 请求缺 `User-Agent` / 响应缺 `Server` | 对应浏览器 / 服务端字段为空串、quality 为 0，不参与签名匹配（避免无依据的误判） | 否 |
| 包解析失败 | 返回空结果，累加 `FingerprintErr` | 否 |
| 整条流没有握手包样本 | 指纹字段为零值、`fp_tcp_handshake_captured=false`，流量详情标注「无握手样本」 | 否（该行缺指纹） |
| HTTP 原始头字节缺失 | HTTP 指纹整块零值，设备类别退化为 unknown / IoT 判定 | 否（该行缺指纹） |
| h2 前言被 TCP 分段 | `ErrDataIncomplete`，等待后续数据 | 否 |
| 升级请求未收到 101 | 回退 HTTP/1 探测器，不消费字节 | 否 |
| 未解密 TLS 记录流 | `AppEncrypted` 丢弃、释放缓冲、计 `tcp.flows.discarded` | 该流无业务行（预期行为） |
| h2 帧/HPACK 非法 | 连接降级：已完成流照常产出，之后不再产出新行 | 部分行缺失 |
| 单连接未完成流超过 256 / 单方向正文超过 8 MiB | 拒绝新流（`REFUSED_STREAM`）或截断正文并保留前缀（`*_body_truncated=true`，长度仍为真实值） | 部分字段/行缺失 |
| 检测器重复注册 | 进程启动 panic | 是（装配错误，不降级） |
| 目标模型未登记维度 | 该模型不出维度选项，统计静默缺失 | 否（数据不完整） |

---

## 12. 源码索引

| 主题 | 文件 |
| --- | --- |
| 探测器接口、注册表、优先级常量、控制流错误 | `internal/domain/network/detectors/base.go` |
| HTTP/1.x 探测、TCP 与 HTTP 指纹汇总、设备猜测 | `internal/domain/network/detectors/http.go` |
| 明文 h2c 探测入口（前言 / Upgrade） | `internal/domain/network/detectors/h2.go`、`h2_upgrade.go` |
| h2 帧层 / HPACK / 流表 | `internal/domain/network/detectors/h2_frame.go`、`h2_hpack.go`、`h2_stream.go` |
| 未解密 TLS 记录流丢弃 | `internal/domain/network/detectors/encrypted.go` |
| 探测器依赖注入（S3 客户端） | `internal/domain/network/detectors/inject.go` |
| 指纹引擎（p0f 移植） | `internal/pkg/huginn/binding.go`、`observe_tcp.go`、`observe_http.go`、`database.go` |
| 内嵌签名库 | `internal/pkg/huginn/p0f.fp`、`p0f.local.fp` |
| 包级指纹回填 | `internal/adapter/worker/handlers/pcap/transformer.go` |
| 导入统计计数 | `internal/adapter/worker/handlers/pcap/stats.go` |
| 流元信息与指纹透传 | `internal/domain/network/tcp/reassembler.go` |
| 指纹与设备类别列定义 | `internal/models/network/http.go`、`internal/models/network/tcp.go`、`internal/models/network/http2.go` |
| 标签目标与维度清单 | `internal/domain/tagengine/registry.go` |
| 维度常量 | `internal/models/enum.go` |
| 表结构与物化视图 | `internal/migrations/raw/001_init.sql` |
