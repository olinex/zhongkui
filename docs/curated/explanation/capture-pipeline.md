# 采集链路：从抓包到上报

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/adapter/capture`、`internal/adapter/capture/wire`、`internal/adapter/capture/decrypt`、`internal/adapter/grpc/service.go`、`internal/adapter/worker/handlers/pcap`、`internal/migrations/raw/001_init.sql`

面向：负责采集端部署、排障与容量规划的研发与运维，以及需要理解原始流量如何进入分析库的后端读者。
> 目标：读完能回答——采集端由哪些常驻协程组成、配置如何下发并热生效、一帧数据在哪个环节变成什么形态、解密命中与未命中分别走哪条分支、上传与上报如何重试且重复到什么程度、丢包与背压发生在哪一层。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/go-platform.md` 的「采集与流量」小节为准。XDP 内核侧细节见 `docs/curated/kernel/xdp_bpf_design.md` 与 `docs/curated/kernel/af-xdp-datapath.md`，明文 HTTP/2 的建模细节见 `docs/curated/explanation/http2-plaintext-pipeline.md`。

---

## 1. 结论摘要

zhongkui 的采集链路是「平台下发配置 + 采集端三段流水线 + gRPC 双向流对齐状态」的闭环，核心事实如下：

1. **采集端不自持配置**。采集器只持有自身资源三元组 `(tenant, name, version)`，抓包参数（设备、snaplen、混杂模式、读超时、BPF 表达式、启停）存储在 etcd 的 `{GLOBAL}/reporter/{tenant}/{name}/{version}/cfg`，由平台写入、采集端 Watch 拉取。
2. **一个进程三条长期协程**。`watch`（配置流）、`feedback`（状态流）、`upload`（抓包生命周期）由 `errgroupx` 并发运行，任一条返回错误即整体退出，再按各自 `maxRetries` 指数退避重试（初始 1s、上限 2s、总时长 30s）。
3. **抓包后端按能力降级**。Linux 上 `XDP（Native → Generic）→ afpacket → libpcap`，Darwin 与其他平台直接 libpcap；上层只依赖 `wire.Wire` 五方法接口。
4. **先落盘再上传**。数据包经 pcapgo 写出，同时穿过 `Zstd → AES-GCM` 流式管道，落成 `.zkcn` 分片；分片按包数（默认 1,000,000）、字节数（默认 100MB）或时间（默认 1m）三者先到者切分。
5. **每个分片一把独立密钥**。分片生成时随机 32 字节密钥（AES-256），密钥不进对象存储，只在 Feedback 里回传 `secret_key`，因此 S3 上不存在可直接解密的明文密钥。
6. **上传幂等由对象键承担**。对象键 `pcap/{tenant}/{name}/{version}/{unixMilli}_{sessionID}.zkcn` 由「分片时间戳 + 会话 ID」唯一确定，重传覆盖同一对象；上传启用 `Content-MD5`，对象 ETag 即内容 MD5，服务端下载时按 ETag 校验。单分片上传自带退避重试，重试耗尽后进入进程内 outbox 继续重投，上传失败不阻塞 dump。
7. **上报是带逐消息签名的客户端流**。gRPC 流建立期的鉴权只覆盖方法名，故每条 `FeedbackRequest` 额外用访问密钥做 HMAC-SHA256，服务端按凭据主体取密钥逐条校验，校验失败立即断流。
8. **服务端以租约状态 + 异步任务承接上传**。Feedback 落 etcd（带租约，离线自动消失），`uploaded=true` 且密钥长度合法时投递 `network:pcapimport`（任务标识取对象键，24 小时内重复上报不重复入队），由 worker 的批量处理器解密解压、解析 pcap、按层写入 raw 库。
9. **抓包流量自身被排除**。BPF 表达式恒与 S3 端点排除规则合并（`not (host <host> and port <port>)`），避免采集端把上传流量再抓一遍造成递归放大。
10. **TLS 解密是装饰器而非分支**。启用后 `wire.DecryptWire` 包住真实设备，`capturer` 与 `dump` 完全不感知解密；无法解密的 TLS 流在采集侧直接丢弃，不上传。

一句话概括数据流：**平台把配置写进 etcd，采集端 Watch 到变更后按需拉起抓包协程，网卡帧经可选解密、pcapgo 写出、Zstd 压缩与 AES-GCM 加密落成 `.zkcn` 分片，分片上传 S3 后经 Feedback 回传会话密钥，服务端据此投递解析任务，把原始帧拆成逐层流量表。**

---

## 2. 范围与边界

| 属于本链路 | 不属于本链路 |
| --- | --- |
| 采集端常驻协程、配置热更新、wire 后端选择 | XDP/eBPF 程序编译与 ring 生命周期（见内核文档） |
| pcap 分片切分、压缩加密、S3 上传 | TCP 重组、应用层识别、标签与 API 识别（见流量数据模型文档） |
| TLS keylog 解密的接入方式与命中/未命中分支 | 解密算法与记录状态机内部细节（归 `internal/adapter/capture/decrypt` 包注释） |
| Reporter gRPC 的 Watch/Feedback 契约与授权 | 管理端采集器 CRUD 的完整表单校验规则 |
| 服务端 pcap 导入任务的落库路径 | raw 库的查询、保留与投影（见流量数据模型文档） |

两条容易被误解的边界：

- 采集端**不解析协议**。它只认 `wire.RawPacket`（原始字节 + 捕获信息），协议解析全部在服务端 worker 完成。
- 采集端**不做内容筛选**。除 BPF 与解密丢弃外，采集端不按协议、状态码或载荷内容丢弃数据；筛掉流量的唯一手段是 BPF 表达式。

---

## 3. 总体架构

```mermaid
flowchart LR
  subgraph Admin["管理端 web"]
    UI["采集器页面"]
    API["/api/v1/admin/capturer/*"]
  end

  subgraph Etcd["etcd"]
    CFG[("reporter/{tenant}/{name}/{version}/cfg")]
    STS[("reporter/.../sts/{session}<br/>带租约")]
  end

  subgraph Capture["采集端进程"]
    W["watch 协程"]
    F["feedback 协程"]
    U["upload 协程"]
    H["uploadPacketHandler"]
    D["dump / upload 两阶段"]
  end

  subgraph Server["服务端"]
    GRPC["Reporter gRPC"]
    Q[("asynq: network:pcapimport")]
    WK["worker pcap BatchHandler"]
  end

  S3[("S3 桶 pcap/ 前缀")]
  RAW[("ClickHouse raw 库")]

  UI --> API
  API -->|CreateWithConfig / UpdateConfig| CFG
  W -->|Watch 流| GRPC
  GRPC -->|事件 + 心跳| W
  W -->|快照| U
  U -->|拉起| H
  H --> D
  D -->|.zkcn 分片| S3
  D -->|分片通知| F
  F -->|Feedback 流| GRPC
  GRPC --> STS
  GRPC -->|uploaded=true| Q
  Q --> WK
  WK -->|下载 + 解密 + 解析| S3
  WK --> RAW
```

这张图说明两侧职责的切分方式：**平台只写 etcd 的 `cfg` 键，采集端只写 etcd 的 `sts` 键**，两侧不直接互相调用业务接口。采集端的三个协程之间通过内存快照（配置）与通道（分片通知）通信，跨进程只经 gRPC 与 S3。

组件职责：

| 组件 | 职责 | 关键位置 |
| --- | --- | --- |
| `CaptureClient` | 三条长期协程编排、S3 排除规则拼接、失败重试、临时文件登记 | `internal/adapter/capture/client.go` 的 `Run` |
| `captureMutex` | 配置快照读写锁、版本号、心跳时间戳、变更通知通道（容量 1） | `internal/adapter/capture/snapshot.go` |
| `capturer` | 单次抓包会话：`dump` 与 `upload` 两阶段 errgroup | `internal/adapter/capture/capture.go` |
| `outbox` | 承接重试耗尽的分片，按退避继续重投并在成功后回灌 Feedback | `internal/adapter/capture/upload.go` |
| `wire.Wire` | 平台无关抓包设备抽象（Name / LinkType / SnapLen / SetBPFFilter / ZeroCopyReadPacketData / Close） | `internal/adapter/capture/wire/base.go` |
| `DecryptWire` | 在真实设备之上做 TLS 解密，输出 0..N 帧 | `internal/adapter/capture/wire/decrypt.go` |
| `decrypt.Manager` | 流状态机、keylog 加载、记录解密、明文帧合成 | `internal/adapter/capture/decrypt/manager.go` |
| `ReporterService` | Watch 事件下发与心跳、Feedback 校验与投递任务 | `internal/adapter/grpc/service.go` |
| pcap 导入处理器 | S3 拉取、ETag 校验、解密解压、pcap 解析、按层落库 | `internal/adapter/worker/handlers/pcap` |

---

## 4. 采集配置模型

配置分两层：**平台下发的抓包参数**（存 etcd，可热更新）与**采集端本地运行参数**（存配置文件，进程内不变）。

### 4.1 平台下发的抓包参数

`reporter_v1.Config` 是 etcd 中 `cfg` 键的值，由管理端 `CapturerConfigIn.ToGRPC()` 构造：

| 字段 | 含义 | 管理端约束 |
| --- | --- | --- |
| `device` | 网卡名，XDP 不接受 `any` | 必填，2~32 字符 |
| `snap_len` | 每包截断长度，同时是 pcap 文件头的 snaplen | 必填 |
| `promisc` | 是否混杂模式 | 布尔 |
| `timeout` | 读超时（毫秒），afpacket 轮询与 libpcap 超时共用 | 必填，1000~86400000 |
| `bpf_expr` | 用户过滤表达式 | 必填，3~1024 字符，提交时经 libpcap 编译校验 |
| `enabled` | 是否启用；`false` 时不拉起抓包 | 布尔 |

配置的生命周期由 `core.Capturer` 承担：元数据写 PostgreSQL 的 `capturers` 表（唯一键 `(tenant_name, name, version)`），配置写 etcd 的 `cfg` 键，两者在 `CreateWithConfig` / `UpdateConfig` / `DeleteWithConfig` 中成对维护。

### 4.2 采集端本地参数

配置前缀为 `capture`，四组子配置（`internal/adapter/capture/config.go`）：

| 配置键 | 默认值 | 作用 |
| --- | --- | --- |
| `capture.watch.intervalTimeout` | `60s` | 请求服务端心跳的间隔 |
| `capture.watch.tolerateRatio` | `3` | 心跳容忍倍数，允许间隔 = `intervalTimeout × (1 + ratio)` |
| `capture.watch.maxRetries` | `5` | Watch 协程重试次数 |
| `capture.feedback.intervalTimeout` | `5s` | 无分片时的状态上报间隔 |
| `capture.feedback.tolerateRatio` | `3` | 上报超时容忍倍数，作为 `timeout_seconds` 上报 |
| `capture.feedback.maxRetries` | `5` | Feedback 协程重试次数 |
| `capture.upload.dumpDir` | `./tmp` | 分片落盘目录 |
| `capture.upload.encoderLevel` | `2` | zstd 级别，1~4 |
| `capture.upload.intervalTimeout` | `1m` | 单个分片的最长堆积时间 |
| `capture.upload.segmentMaxBytes` | `100MB` | 单个分片的字节上限 |
| `capture.upload.writeBufferSize` | `64KiB` | 分片写盘的 bufio 缓冲大小 |
| `capture.upload.packetCount` | `1,000,000` | 单个分片的包数上限 |
| `capture.upload.maxRetries` | `5` | upload 协程重试次数 |
| `capture.upload.retryMaxAttempts` | `5` | 单分片上传的内部重试次数（含首次尝试） |
| `capture.upload.retryInitialInterval` | `1s` | 单分片重试的初始退避间隔 |
| `capture.upload.retryMaxInterval` | `30s` | 单分片重试与 outbox 重投的退避上限 |
| `capture.upload.outboxMaxSegments` | `512` | 进程内 outbox 允许积压的分片数上限 |
| `capture.upload.outboxMaxBytes` | `2GB` | 进程内 outbox 允许积压的字节数上限 |
| `capture.upload.shutdownGrace` | `30s` | 退出时等待 outbox 清空的最长时间 |
| `capture.wire.backend` | `auto` | 抓包后端选择，见第 5 章；显式指定时失败即报错、不回退 |

`capture.decrypt` 子配置见第 8 章；这些参数的默认值来自 struct tag，`DescribeConfig()` 会把它们渲染进配置文档。

另有 `capture.wire` 子配置：`backend` 决定后端选择，`idlePollTimeout`、`queueCount` 与 `statsInterval` 均已生效——前两者限制 XDP 读路径的空闲等待与绑定队列数（0 分别表示忙轮询与按网卡自动，队列上限 64），`statsInterval` 决定读取 `XDP_STATISTICS` 并导出丢包增量的间隔（默认 10s，0 表示不采集）。

> 分片上限与写缓冲已解耦：`segmentMaxBytes` 只决定何时切分片，`writeBufferSize` 只决定 `bufio.NewWriterSize` 的缓冲尺寸。调大分片不再自动放大单协程内存；需要更大写缓冲时单独调 `writeBufferSize`（上限 16 MiB）。

---

## 5. 抓包后端选择

后端由 `capture.wire.backend` 决定（`auto` / `platform` / `xdp` / `afpacket` / `libpcap`，默认 `auto`）：

- `auto`：先试平台原生实现，失败则回退 libpcap，即下图的全部分支。
- `platform` / `xdp` / `afpacket` / `libpcap`：只用指定后端，创建失败直接报错，**不回退**——要求零拷贝的部署不应悄悄退化为拷贝路径，网卡名写错也应当在启动期暴露而不是被 libpcap 掩盖。

创建前 `wire.NewWire` 先打印该网卡的后端可用矩阵（`wire backends on eth0: libpcap=yes afpacket=yes xdp=no(AF_XDP bind failed …)`）：libpcap 与 afpacket 只校验网卡存在，xdp 额外做一次「创建 AF_XDP socket 并 bind 0 号队列」的轻量探测（不分配 UMEM、不加载 eBPF）。矩阵把「网卡名与宿主机不一致」「驱动不支持 XDP」「缺 CAP_NET_RAW」三类问题在启动期区分开，同一份探测也由 `zki-capture nic-probe` 输出。

```mermaid
flowchart TD
  A["NewWire(ctx, config, logger, opts)"] --> B{"config == nil"}
  B -->|是| E1["返回错误"]
  B -->|否| P["打印后端可用矩阵<br/>ProbeBackends(device)"]
  P --> Q{"backend == auto?"}
  Q -->|否| R["newBackendWire(backend)<br/>只建指定后端"]
  R --> R1{"成功?"}
  R1 -->|是| OK4["返回指定后端"]
  R1 -->|否| E3["返回错误（不回退）"]
  Q -->|是| C["NewPlatformWire(config)"]
  C --> D{"Linux?"}
  D -->|是| X1["NewXdpWire<br/>Native XDP 优先"]
  X1 --> X2{"成功?"}
  X2 -->|是| OK["返回 xdpWire"]
  X2 -->|否| X3["Generic XDP (SKB)"]
  X3 --> X4{"成功?"}
  X4 -->|是| OK
  X4 -->|否| AP["NewAfpacketWire<br/>TPACKET_V2"]
  AP --> X5{"成功?"}
  X5 -->|是| OK2["返回 afpacketWire"]
  X5 -->|否| LP["NewLibpcapWire"]
  D -->|Darwin| LP
  D -->|其他| LP
  LP --> X6{"成功?"}
  X6 -->|是| OK3["返回 LibpcapWire"]
  X6 -->|否| E2["返回错误"]
```

图中两条降级路径互相独立：`NewPlatformWire` 内部完成 XDP → afpacket 的降级，`NewWire` 在其整体失败后再兜底 libpcap；显式后端走独立的 `newBackendWire` 分支，不参与任何降级。降级只在**创建期**发生一次，运行期出错不会切换后端，而是让抓包协程失败退出并由 `upload` 协程重试重建。

各后端在采集端的可观测差异：

| 后端 | 读取方式 | 过滤下发方式 | 备注 |
| --- | --- | --- | --- |
| `platform` | 平台原生链：Linux 为 xdp → afpacket，Darwin 为 libpcap | 同被选中的后端 | 不含 libpcap 兜底 |
| `xdp` | 每 RX 队列一个 socket，读协程逐帧投入合流通道 | 把 BPF 表达式编译成 eBPF 并重挂 XDP 程序 | 不支持 `device=any`；按 `rx_queue_index` 重定向，队列数默认取网卡值（上限 64） |
| `afpacket` | gopacket `ZeroCopyReadPacketData` | `pcap.CompileBPFFilter` + `SetBPF` | 开启 `PACKET_IGNORE_OUTGOING`，避免 loopback 双向重复 |
| `libpcap` | gopacket `ZeroCopyReadPacketData` | 由 libpcap 处理 | 32MB 缓冲、立即模式 |

### 5.1 过滤表达式：能力边界与受支持子集

过滤语义来自 pcap-filter 语法，统一由 libpcap 的 **dead handle** 编译成 cBPF（不打开网卡、不需要抓包权限，链路类型固定为以太网）：`afpacket` 把 cBPF 直接下发给内核 BPF，`xdp` 把同一份 cBPF 翻译成 eBPF 随 XDP 程序加载，`libpcap` 由 libpcap 自己编译执行。三个后端匹配的都是带以太头的帧，偏移一致。

| 类别 | 示例 | 说明 |
| --- | --- | --- |
| 协议原语 | `ip` `ip6` `arp` `tcp` `udp` `icmp` `icmp6` | 只判断头部协议字段 |
| 地址 / 网络 | `host 10.0.0.1` `net 10.0.0.0/8`，可加 `src` / `dst` | 主机名在编译期解析 |
| 端口 | `port 443` `portrange 1000-2000` `src port 53` | 依赖协议与分片偏移判断 |
| 组合 | `and` `or` `not`（也可写 `&&`、`\|\|`、`!`）与括号 | 编译期展开为分支跳转 |

结构性边界（不随配置改变）：

- **无状态**：每个包独立判定，读不到 map、计数器或跨包上下文，做不了「同一连接第 N 个包」这类规则。
- **只看包头与 snaplen 内的载荷**：载荷匹配受 `snap_len` 限制；XDP 侧还受 `capture.wire.frameSize` 与单帧上限约束。
- **过滤早于协议识别**：无法引用平台侧的识别结果、标签或 API 元信息。
- **三个后端的表达力一致**：`afpacket` 在内核 BPF 中执行 libpcap 生成的 cBPF，`xdp` 把同一份 cBPF 逐类翻译为 eBPF（覆盖 LD / LDX / ST / STX / ALU / JMP / RET / MISC 全部指令类；`linux_filter_coverage_test.go` 锁定协议、地址、端口、组合、载荷字节比较与 `len` 判断等常见表达式均可翻译）；翻译失败时 `SetBPFFilter` 直接报错，不会悄悄放行全量流量。

需要更强逻辑时的路径：改 XDP 骨架程序（`BuildXdpCollectionSpec` / `convertCbpfToEbpf`），或在 `linux_afpacket.go` 的 `SetBPFFilter` 里追加内核侧能力；语义层面的扩张（如按连接状态过滤）不属于翻译器能力，需要重新设计过滤阶段。验证方式固定为三步：`go test ./internal/adapter/capture/wire/`（编译与翻译单测）、Linux 容器构建、`scripts/verify-xdp.sh` 的实机项。

运维侧自检入口：`zki describe bpf --expr '<表达式>'` 以「能力 / 支持 / 说明」表格逐行给出该表达式在语法编译、afpacket、libpcap、xdp 四个环节的结论（含 cBPF / eBPF 指令数与不可用原因）；不带 `--expr` 时打印语义能力矩阵（支持哪些表达式、缺少哪些能力），实现细节不留在此处。

---

## 6. 端到端时序

```mermaid
sequenceDiagram
  participant AD as 管理端
  participant ET as etcd
  participant W as watch 协程
  participant U as upload 协程
  participant H as packetHandler
  participant S3 as S3
  participant FB as feedback 协程
  participant G as Reporter gRPC
  participant WK as worker

  AD->>ET: Put reporter/{t}/{n}/{v}/cfg
  W->>G: Watch(resource, globalVersion)
  G-->>W: Event CREATED / MODIFIED + 心跳
  W->>U: 写入配置快照（容量 1 通道）
  U->>H: 拉起 uploadPacketHandler
  H->>H: NewWire → 可选 DecryptWire → 拼 BPF → SetBPFFilter
  loop 每个分片
    H->>H: dumpOne 写 .zkcn（zstd + AES-GCM）
    H->>U: notice{ts, key, packets, bytes}
    U->>S3: FPutObject(Content-MD5)
    U->>FB: notice 转发（uploaded=true）
  end
  FB->>G: FeedbackRequest{status, uploaded, secret_key, checksum}
  G->>G: 校验 checksum → 校验 UUID → 授权 → Put 状态（租约）
  G->>WK: Enqueue network:pcapimport
  WK->>S3: GetObject + ETag 校验
  WK->>WK: 解密解压 → pcap 解析 → 按层写 raw 库
```

时序中值得注意的顺序约束：

- **配置先于抓包**。`upload` 协程在收到首个带 `enabled=true` 的快照前不会创建任何 wire。
- **上传先于上报**。`uploaded=true` 只在 `FPutObject` 成功并删除本地文件后发出，服务端不会收到指向不存在对象的导入任务。
- **密钥与分片同时到达服务端**。`secret_key` 随同一条 Feedback 送达，服务端入队前先校验长度（16/24/32），避免入队必然失败的任务。

### 6.1 启动与三条长期协程

`CaptureClient.Run` 用 `errgroupx.WithContext` 并发启动：

| 协程 | 循环体 | 退出条件 |
| --- | --- | --- |
| `watch` | `stream.Recv()` 逐条处理心跳/事件/错误 | 流错误、上下文取消、致命错误（心跳超时 / 版本不连续） |
| `feedback` | `select` 于 ticker 与 `uploadChan` | 流错误、上下文取消、签名器缺失 |
| `upload` | `select` 于上下文与配置快照通道 | 上下文取消、`uploadPacketHandler` 上抛错误 |
| `stats`（可选） | 按 `--stats-print` 间隔打印 pps/mbps | 上下文取消（退出前打印末次快照） |

三条协程各自包在 `runWithRetry` 中：指数退避、初始 1s、最大 2s、总时长 30s，重试次数取各子配置的 `maxRetries`。抓包失败与上报失败因此是**独立恢复**的——S3 短暂不可用不会让 Watch 流一起断开。

### 6.2 配置下发与热更新

`watch` 的处理规则（`client.go` 的 `watch`）：

| 输入 | 处理 | 违反时的后果 |
| --- | --- | --- |
| 心跳 | 首次直接记录；之后校验间隔 ≤ `intervalTimeout × (1 + ratio)` | 超时返回致命错误（`reason=heartbeat_timeout`），进程非零码退出 |
| `CREATED` | 无条件替换配置与版本号 | — |
| `MODIFIED` | 要求本地 `configVersion` 等于事件里的 `PrvSnapshot.ConfigVersion` | 不相等返回致命错误（`reason=config_version`） |
| `DELETED` | 清空配置与版本，等待新配置 | — |
| 任意事件 | 要求本地 `globalVersion < resp.globalVersion` | 否则返回致命错误（`reason=global_version`） |

这三处致命错误是刻意不降级的：配置错位会让采集端按过期参数抓包并上传错位的会话数据，比进程重启代价更高。它们以 `FatalError` 上抛，经 `backoff.Permanent` 跳过重试，最终由 `zki-capture run capture`（或 `zki run capture`）以非零码退出并按 `capture.fatal` 的 `reason` 计数，交由编排层的重启策略（systemd `Restart=always`、Compose `restart: unless-stopped`、Helm `restartPolicy: Always`）重建进程与会话。

热更新的生效路径是「**通道即脏标记**」：`captureMutex.notifyChan` 容量为 1，`update`/`reset` 阻塞式投递快照；`upload` 协程收到首个快照拉起 `uploadPacketHandler` 后进入内层等待循环，每 5s 检查一次通道长度，非空即取消当前 handler 上下文并重新拉起。因此一次配置变更的实际生效延迟上限约为「5s + 旧 handler 关闭时间」。

### 6.3 抓包到分片

`capturer.capture` 内部再分两阶段（`dump` 与 `upload`），两阶段通过 `dumpChan`（容量 10）传递 `notice`。

`dumpOne` 的单分片流程与切分条件：

| 触发条件 | 来源 | 行为 |
| --- | --- | --- |
| `ctx.Done()` | 配置变更或进程退出 | 结束当前分片，正常返回 |
| 定时器到期 | `capture.upload.intervalTimeout`（默认 1m） | 结束当前分片 |
| 字节数超限 | `byteCount > segmentMaxBytes` | 结束当前分片 |
| 包数超限 | `packetCount > packetCount` | 结束当前分片 |
| 读取返回 nil | wire 侧判定流结束 | 退出循环并收尾 |

写出链是固定的四层叠加：`pcapgo.Writer → zstd+AES-GCM pipeline → bufio.Writer → os.File`。defer 顺序按注册逆序执行，因此关闭顺序为「加密尾块刷新 → bufio 刷盘 → 文件关闭」，任何一层的关闭错误都会并入返回值，避免把截断的分片当成完整分片上传。

### 6.4 上传

`uploadOne` 用 `s3.FPutObject` 上传，`PutObjectOptions` 只有两项：`ContentType: application/zkcn` 与 `SendContentMd5: true`。由此得到两个性质：

- **完整性**：单次上传的 ETag 等于内容 MD5，服务端下载时可用 `StatObject` 的 ETag 与流式 MD5 比对（`s3.VerifyDownloadIntegrity`）。
- **对象级幂等**：对象键由分片时间戳与会话 ID 唯一确定，重传同一分片覆盖同一对象，不会产生第二个副本。

上传可靠性分三层（`internal/adapter/capture/upload.go`）：

| 层 | 触发条件 | 行为 |
| --- | --- | --- |
| 单分片重试 | 可重试错误（网络、HTTP 5xx、`SlowDown` / `RequestTimeout` / `InternalError` 等原因码、上下文超时） | 在 `uploadOne` 内按 `retryInitialInterval` 起指数退避、封顶 `retryMaxInterval`，最多 `retryMaxAttempts` 次；每次重试计 `capture.upload.retries{reason}` |
| 进程内 outbox | 单分片重试耗尽 | 分片带对象键、文件路径与 `notice`（含密钥）移交 outbox，由独立协程继续重投，dump 与后续分片不受阻塞；段数或字节数超限时淘汰最旧并计 `capture.upload.outbox.evicted` |
| 不可重试失败 | 鉴权、桶不存在、参数非法、文件不存在等配置类错误 | 不再重试，保留本地文件并把错误上抛，由 upload 协程失败退出重试，同时计 `capture.upload.permanent_failures` |

删除时机由成功与否决定：**只有上传成功才删除本地文件并解除 `pendingFiles` 追踪**，失败一律保留文件。outbox 只在进程内存中有效——分片密钥不进磁盘，进程重启后残留 `.zkcn` 无法再解密，因此跨重启恢复需要先解决密钥托管（登记为 `ROADMAP.md` 的新限制）。

退出时 `Shutdown` 先停 outbox 协程，再按 `capture.upload.shutdownGrace` 同步收尾一次；仍未成功的分片保留在 `dumpDir`，按数量计 `capture.upload.outbox.abandoned` 并逐条打 WARN。采集会话启动时还会扫描 `dumpDir`，发现残留分片即打一条 WARN 提示人工清理。

对象过期不由代码层设置（不写对象级 `Expires`），统一由 `zki s3 lifecycle` 按桶生命周期规则管理，`pcap/` 前缀已登记在 `LifecyclePrefixes` 中。

### 6.5 上报

`feedback` 协程把状态与分片通知编码为 `FeedbackRequest`：

| 字段 | 取值 |
| --- | --- |
| `timestamp` | 分片分片时间（有分片时）或 ticker 触发时间 |
| `status` | 当前 `type`（RUNNING/STOPPED）、`config_version`、`global_version` |
| `uploaded` | 有分片时为 `true`，纯心跳为 `false` |
| `secret_key` | 该分片的 AES 密钥（明文 base64 URL 无填充，32 字符） |
| `checksum` | `HMAC-SHA256(access_key_secret, FeedbackChecksumPayload(request))` |

签名器缺失时直接报错而不是发未签名消息：`signer == nil` 返回 `capture: feedback message signer is not configured`。

### 6.6 服务端落库

服务端 `Feedback` 的校验顺序（`internal/adapter/grpc/service.go`）：

1. 逐消息校验 checksum（失败 `PermissionDenied`）。
2. 校验 `session_id` 为合法 UUID（失败 `InvalidArgument`）。
3. 首个请求做资源级授权（凭据租户 ∩ 用户 RBAC），后续请求只比对资源三元组，不一致即 `PermissionDenied`。
4. 首个请求创建租约（时长取 `reporter.feedback.leaseDuration`，忽略客户端 `timeout_seconds`），后续请求续租。
5. 把整个 `FeedbackRequest` 序列化写入 `{GLOBAL}/reporter/{t}/{n}/{v}/sts/{sessionID}`，附租约。
6. `uploaded=true` 时校验密钥长度，投递 `network:pcapimport`（`MaxRetry=0`、`Retention=1h`、`Timeout=taskTimeout`）。

worker 侧 `pcapHandler` 用 `BatchHandler(100000, 1s)` 编排三个函数：

| 阶段 | 行为 | 失败语义 |
| --- | --- | --- |
| extract | `GetObject` → ETag 校验 → AES 解密 + zstd 解压 → `os.Pipe` → `pcap.OpenOfflineFile` → 逐包产出 `PcapItem` | 出错取消整条流水线 |
| transform | `PacketModelBuilder` 构建分层模型；SYN/SYN-ACK 包补被动指纹 | 模型构建失败仅打调试日志，返回 nil 模型 |
| load | 按 11 类模型并发 `Create` 到 raw 库对应表 | 任一类失败即整体失败 |

落库结束后数据进入「流量数据模型与查询体系」文档描述的组包链路（raw 库轮询 → TCP 重组 → 检测器 → `http_transports` / `http2_transports` / `network_stacks`）。

---

## 7. 抓包到快照的数据形态变化

| 阶段 | 形态 | 载体 | 关键变换 |
| --- | --- | --- | --- |
| 网卡 | 原始帧 | 内核 ring | XDP 重定向到 AF_XDP 或 AF_PACKET 入队 |
| `RawPacket` | `Data` + `CaptureInfo` | 后端帧缓冲（AF_XDP 为 UMEM） | `Data` 为零拷贝视图，消费完必须 `Release`；按 snaplen 截断，`CaptureLength`/`Length` 分别记录 |
| 解密后 | 合成帧 + 透传帧 | 进程内存 | 密文帧被丢弃，改为「握手补发帧 + 明文帧」 |
| pcap 记录 | 全局头 + 逐包记录 | `bufio` | snaplen 取 `Wire.SnapLen()`；解密装饰器下至少 65535 |
| 压缩流 | zstd 帧 | 管道 | 默认 `SpeedDefault` |
| 加密流 | `[4B 长度][密文]` | 管道 | AES-GCM 每块 64KB，nonce 由 `mode` 生成并前置 |
| `.zkcn` 分片 | 7 字节自描述头 + 块序列 | 本地磁盘 | 头 = `ZKCN` + 版本 1 + 压缩 ID + 加密 ID |
| S3 对象 | 同上 | 对象存储 | 键 `pcap/{tenant}/{name}/{version}/{milli}_{sessionID}.zkcn` |
| raw 表行 | 分层结构体 | ClickHouse | 一帧拆成链路层/网络层/传输层多表多行 |

自描述头是读侧唯一的算法协商点：`Pipeline.DecryptDecompress` 先读 7 字节，校验魔数、版本、压缩 ID 与加密 ID 与本地管道一致，不一致直接报错而不是猜测算法。

> 分片与帧的关系不是 1:1：一个分片包含多个 pcap 记录，一个 pcap 记录对应一次 `ZeroCopyReadPacketData` 的返回。服务端的空包过滤正是因为「解压管道尾部可能产生填充字节」会被 pcap reader 解析成长度为 0 的伪包（`extractor.go` 的 `len(packet.Data()) == 0` 分支）。

---

## 8. TLS 解密：命中与未命中

解密由 `uploadPacketHandler` 装配：先 `wire.NewWire` 建真实设备，再 `decrypt.NewManager` 加载 keylog，最后 `wire.NewDecryptWire` 包装。三个约束值得强调：

- keylog 首次加载失败**不降级**为只抓密文，而是让 handler 直接失败（`managerErr` 走 `cause`）。理由是「开了开关就必须真解密」，静默退化成密文会产出一批无法分析的数据。
- 解密器与统计器只通过回调交互：`cc.stats.SetExtraLine(func() string { return "decrypt: " + manager.Stats().String() })`。
- 统计另有一条指标通道：按 `capture.decrypt.statsInterval`（默认 10s）采样 `Manager.Stats()` 并导出增量（`capture.tls.*`），会话结束再补一次收尾采样。命令行行只在 `--stats-print` 时输出，指标则恒定可用，用于判断 keylog 是否覆盖目标服务。
- 装饰器把 `SnapLen()` 抬到至少 65535，因为一条解密记录的明文可能超过采集网卡的截断长度。

```mermaid
flowchart TD
  P["RawPacket"] --> T{"能否解析帧模板"}
  T -->|否| PT["原样透传"]
  T -->|是| K{"五元组会话状态"}
  K -->|unknown| C{"首段像 TLS 记录?"}
  C -->|否| PT
  C -->|是| AW["awaiting-key<br/>深拷贝原始帧 + 按序重组 + 切记录"]
  AW --> KY{"keylog 命中?"}
  KY -->|是| DE["decrypting<br/>按记录全局顺序解密 + 合成明文帧"]
  KY -->|超时 / 缺条目| DR["dropped<br/>后续密文不再上传"]
  DE --> OK["输出合成帧"]
  DE -->|认证或状态校验失败| BR["broken<br/>后续帧丢弃"]
  PT --> OUT["输出原帧"]
```

图解释：只有「确认是 TLS 且拿到密钥」的流才会产出明文；一旦确认是 TLS 却拿不到密钥（`KeyWaitTimeout` 默认 10s 内未命中、keylog 没有对应条目、握手畸形、版本或套件不支持、单流预算超限），该流的密文帧**在采集侧被丢弃**，不会上传。非 TLS 明文流（`passthrough`）逐帧原样放行。

两条链路的对照：

| 场景 | 采集侧行为 | 服务端可见内容 | 结果 |
| --- | --- | --- | --- |
| 解密命中 | 密文帧被丢弃，输出合成明文帧 | 明文 TCP 载荷 | 协议检测器正常识别，产出业务行 |
| 解密未命中 / 未启用解密 | 未启用：原始 TLS 记录照常上传 | TLS 记录头 | `encrypted` 检测器识别后丢弃，只累加丢弃指标 |
| 解密启用但流无法解密 | 密文帧丢弃，不上传 | 无 | 该流在平台上完全不可见 |

最后一行是解密方案的实际代价，需要在开通前与业务方确认：开启 `capture.decrypt` 后，keylog 覆盖不到的流会从「至少能看到密文元数据」变成「完全看不到」。

---

## 9. 幂等、重试与背压

### 9.1 幂等边界

| 环节 | 幂等键 | 重复行为 |
| --- | --- | --- |
| S3 对象写入 | `(timestamp, sessionID)` 组成的对象键 | 覆盖同名对象，内容相同 |
| 服务端状态写入 | `sts/{sessionID}` | 覆盖，续租 |
| 导入任务入队 | 对象键（`asynq.TaskID` + `asynq.Unique(24h)`） | 重复上报被判为「已存在」，计 `reporter.feedback.duplicate_tasks` 后继续，不重复入队 |

三环均为幂等。导入任务的幂等窗口是 24 小时，覆盖「Feedback 重连重发 + 任务排队 + 执行」的总时长；超出窗口后再次上报同一分片仍会重新入队，而这需要 24 小时后重复投递同一 `(sessionID, timestamp)`，实际只可能由人工重放触发。

解析层不做事后去重：raw 表（ClickHouse）无唯一约束，「先删后写」需要跨分区删除，代价高于入队去重，因此去重责任明确落在入队侧。

### 9.2 背压链

```mermaid
flowchart LR
  N["网卡 ring"] -->|生产| R["ZeroCopyReadPacketData"]
  R -->|阻塞式| D["dumpOne 写分片"]
  D -->|dumpChan 容量 10| UP["uploadOne FPutObject"]
  UP -->|uploadChan 容量 100| FB["feedback"]
  FB -->|gRPC 流| SRV["Reporter"]
```

背压是**阻塞式**的，正常路径没有丢弃点：S3 变慢 → `dumpChan` 满 → `dumpOne` 阻塞在投递上 → 不再读取网卡 → 内核 ring 溢出并丢包。XDP 后端按 `capture.wire.statsInterval` 读 `XDP_STATISTICS` 导出 `capture.xdp.rx_dropped` / `rx_ring_full` 等增量，afpacket 与 libpcap 后端没有等价能力，只能通过「网卡计数 − 分片累计包数」的差值间接观察。

上传失败会改变这条链的形状：分片进入 outbox 后 `upload` 协程立即回到消费 `dumpChan`，背压不回传到 dump，代价是 outbox 与磁盘占用上升。outbox 触及段数或字节上限时淘汰最旧分片（`capture.upload.outbox.evicted`），这属于「主动丢弃已积压的旧分片」，与内核 ring 溢出是两处独立的丢点：前者看 `outbox.evicted`，后者看 `capture.xdp.rx_dropped` / `rx_ring_full`。

配置变更还有一处独立的阻塞：`captureMutex` 的通知通道容量为 1，`watch` 协程在通道满时会阻塞在投递上，此时它无法处理心跳。若一次配置变更的生效链路超过心跳容忍窗口（默认 240s），`watch` 会在恢复后判定心跳超时并返回不可恢复错误，进程非零码退出。实际风险取决于 handler 关闭耗时与 5s 轮询间隔，量级上远小于 240s，但这一耦合关系值得在改动时保持警惕。

### 9.3 重试语义

| 协程 | 重试包装 | 不重试的情形 |
| --- | --- | --- |
| watch | `runWithRetry(watch.maxRetries)` | 心跳超时与版本不一致属致命错误（`FatalError`），`runWithRetry` 以 `backoff.Permanent` 直接上抛 |
| feedback | `runWithRetry(feedback.maxRetries)` | 签名器缺失属装配错误，重试无意义 |
| upload | `runWithRetry(upload.maxRetries)` | — |

退避参数固定为初始 1s、上限 2s、总时长 30s，因此「5 次重试」实际是在 30s 窗口内反复尝试，而不是 5 次长间隔等待。超过窗口仍失败即整体退出，由外部编排（进程守护）拉起重连。

单次上传内部自带重试：`uploadOne` 在 `retryMaxAttempts` 次内对可重试错误退避重投，重试耗尽后把分片移交进程内 outbox，由 outbox 协程以 `retryMaxInterval` 为上限持续重投；只有不可重试的配置类错误才让 `upload` 协程失败退出。因此「S3 短时不可用」表现为 outbox 深度上升，分片保留在本地且流水线继续运行。

---

## 10. 关键指标

采集端 OTel scope 为 `{GLOBAL}-capture`，指标（`internal/adapter/capture/totel/otel.go`）：

| 指标 | 类型 | 含义 |
| --- | --- | --- |
| `capture.segments.dumped` | counter | 完成写出的分片数 |
| `capture.segments.uploaded` | counter | 成功上传的分片数 |
| `capture.packets.captured` | counter | 累计写出帧数（解密开启时为明文帧） |
| `capture.bytes.captured` | counter | 累计写出字节数 |
| `capture.dump.errors` | counter | dump 阶段错误次数 |
| `capture.upload.errors` | counter | upload 阶段错误次数 |
| `capture.upload.retries` | counter | 单分片重试次数，`reason` 取 `network` / `server` / `timeout` |
| `capture.upload.permanent_failures` | counter | 不可重试的上传失败次数（配置类错误） |
| `capture.upload.outbox.depth` | gauge | outbox 当前积压分片数 |
| `capture.upload.outbox.evicted` | counter | 因 outbox 上限被淘汰的分片数 |
| `capture.upload.outbox.abandoned` | counter | 退出时仍未上传、被保留在本地目录的分片数 |

| `capture.xdp.wakeups` | counter | XDP 读路径主动唤醒内核的次数 |
| `capture.xdp.idle_polls` | counter | XDP 空闲等待未取到数据的次数 |
| `capture.xdp.queues` | gauge | 当前绑定的 RX 队列数 |
| `capture.xdp.rx_dropped` | counter | 内核侧丢弃的包数（attr `queue`） |
| `capture.xdp.rx_ring_full` | counter | RX ring 满的次数（attr `queue`） |
| `capture.xdp.fill_ring_empty` | counter | Fill 环无描述符的次数（attr `queue`） |
| `capture.xdp.rx_invalid_descs` | counter | 非法 RX 描述符数（attr `queue`） |
| `capture.dump.backlog.segments` | gauge | 已落盘未上传成功的分片数（待上传队列 + outbox） |
| `capture.dump.backlog.bytes` | gauge | 上述分片的字节数 |
| `capture.fatal` | counter | 导致采集进程退出的不可恢复错误次数，`reason` 取 `heartbeat_timeout` / `global_version` / `config_version` |
| `capture.tls.flows` | counter | 解密流状态迁移次数，`state` 取 `awaiting_key` / `decrypting` / `passthrough` / `broken` / `dropped` / `evicted` |
| `capture.tls.records.decrypted` | counter | 成功解密的 TLS 记录数 |
| `capture.tls.records.failed` | counter | 分帧或解密失败的 TLS 记录数 |
| `capture.tls.plaintext.bytes` | counter | 解密后输出的明文字节数 |
| `capture.tls.dropped.bytes` | counter | 因无法解密而丢弃的密文字节数 |
| `capture.tls.auth_failures` | counter | 记录认证、完整性或填充校验失败次数 |

诊断口径：

- `segments.dumped − segments.uploaded` 持续为正 → 上传堵塞或失败。
- `dump.backlog.*` 或 `outbox.depth` 持续增长 → S3 或网络侧瓶颈；伴随 `outbox.evicted` 增长说明已在主动丢弃旧分片。
- `xdp.rx_dropped` / `xdp.rx_ring_full` 增长而 backlog 不增长 → 用户态读得慢（背压回传到内核），需要提高解析/写盘吞吐或降低抓包范围。
- `xdp.rx_dropped` 与 backlog 同时增长 → 上传瓶颈已经顶到内核侧，应优先排查 S3。
- `xdp.queues` 小于网卡队列数 → 采集端只看到部分流量，核对 `capture.wire.queueCount`。
- `upload.retries` 增长但 `outbox.depth` 平稳 → 抖动被重试层吸收，无需介入。
- `permanent_failures` 增长 → 凭据、桶名或权限配置错误，重试不会恢复。
- `fatal` 增长 → 进程因心跳超时或配置版本错位重启，核对 Reporter 侧的心跳与 etcd 写入是否连续。
- `tls.flows{state="dropped"}` 与 `tls.dropped.bytes` 增长 → keylog 未覆盖目标服务（或命中超时），该流在平台上完全不可见；`state="awaiting_key"` 长期大于 `decrypting` 说明密钥来得太晚。
- `tls.auth_failures` 增长 → keylog 条目与流量不匹配（密钥错误或版本/套件不支持），需核对 keylog 来源。
- `tls.records.failed` 增长但 `tls.flows{state="decrypting"}` 平稳 → 单条记录畸形或截断（`snapLen` 过小）。
- `dump.errors` 增长但 `segments.dumped` 不动 → 写盘或加密管道问题。
- `packets.captured` 与网卡收包计数差距扩大 → 背压导致的 kernel 丢包。
- 命令行 `--stats-print` 输出 `pps`/`mbps`、解密附加行（`decrypt: ...`）与后端统计行（`wire: rx_dropped=… ring_full=… fill_empty=… invalid_descs=… queues=… outbox=…`）。

---

## 11. 失败矩阵

| 失败点 | 现象 | 采集端行为 | 数据后果 |
| --- | --- | --- | --- |
| `wire.NewWire` 全部后端失败 | handler 返回错误 | upload 协程重试；超次数后整体退出 | 无采集 |
| `device=any` 且 XDP 可用 | XDP 主动拒绝，降级 afpacket | 自动降级 | 无影响 |
| BPF 表达式非法 | `SetBPFFilter` 返回错误 | handler 失败 → 重试 | 无采集 |
| S3 端点为空或不可解析 | `buildS3ExclusionFilter` 报错 | handler 失败 → 重试 | 无采集（刻意不放开递归风险） |
| 分片写盘失败 / 磁盘满 | `os.Create` 或 `WritePacket` 报错 | dump 失败上抛 | 当前分片丢弃 |
| 文件 Close/Flush 失败 | 返回值并入 error | 分片不上传 | 该分片丢弃 |
| `FPutObject` 可重试失败 | 单分片重试中 | 退避重投；耗尽后进入 outbox 继续重投 | 不丢（直至 outbox 淘汰或进程退出） |
| `FPutObject` 配置类失败 | `AccessDenied` / `NoSuchBucket` 等 | 保留本地文件并上抛，upload 协程重试 | 分片保留在本地，需人工处理 |
| outbox 超出段数 / 字节上限 | 淘汰最旧分片 | 删除文件并计 `outbox.evicted` | 最旧分片丢失 |
| 退出时 outbox 未清空 | `shutdownGrace` 超时 | 保留文件、计 `outbox.abandoned`、WARN | 文件不可解密，需人工清理 |
| Feedback 签名器缺失 | 返回装配错误 | feedback 协程退出 | 状态与密钥不上报，服务端不导入 |
| checksum 不匹配 | gRPC `PermissionDenied` | 流被断，重连后仍失败 | 所有分片无法导入 |
| 心跳超时 | `watch` 返回致命错误 | 不重试、非零码退出，编排层重启 | 重启后按 etcd 最新配置重建 |
| 配置版本不连续 | `watch` 返回致命错误 | 不重试、非零码退出，编排层重启 | 重启后全量对齐 |
| keylog 首次加载失败 | `NewManager` 报错 | handler 失败 → 重试 | 无采集（不降级为密文） |
| 解密缓冲超限 | 淘汰最久未活动流 | 继续运行 | 被淘汰流的密文丢弃 |
| S3 下载 ETag 校验失败 | extract 阶段报错 | 任务失败（`MaxRetry=0`） | 该分片永不导入 |
| 导入任务 panic | pipeline 中间件兜底 | 任务失败，错误回写 asynq | 该分片不落库 |
| Feedback 重复上报同一分片 | 对象键任务已存在 | 忽略重复入队并计数 | 无重复行 |

---

## 12. 关键不变量

1. **配置只从 etcd 的 `cfg` 键来**：请求体声明的 `Resource` 只是「想监听谁」，服务端一律用库内采集器三元组重建键。
2. **状态键与载荷一律取库内采集器字段**，防止跨租户写入。
3. **`uploaded=true` 必须在对象可读之后发出**，否则会出现指向不存在对象的导入任务。
4. **每个分片一把独立密钥，密钥不进 S3**。
5. **BPF 表达式恒与 S3 排除规则合并**，不允许只下发用户表达式。
6. **解密开启失败即失败**，不静默退化为密文采集。
7. **解密装饰器只允许 dump 协程串行调用**，`Manager` 内部因此不加锁，只有统计计数器是原子量。
8. **关闭顺序固定为「加密尾块 → bufio → 文件」**，任一层错误都要并入返回值。
9. **心跳与版本不连续一律以受控致命错误退出**（非零码，`reason` 进指标），不用告警代替，也不重试。
10. **上传失败不删除本地分片**：只有 `FPutObject` 成功才 `os.Remove` 并解除 `pendingFiles` 追踪，失败必须留文件，避免把「未上传」伪装成「已清理」。
11. **outbox 只在进程内有效**：分片密钥不落盘，因此 outbox 不提供跨重启恢复；`Shutdown` 保留残留分片而不是删除。
12. **`FeedbackRequest` 每条都要签名**，流级鉴权不覆盖消息体。
13. **导入任务密钥长度必须在入队前校验**（16/24/32），避免入队必然失败的任务。
14. **重复上报不得让 Feedback 流失败**：重复任务按「已处理」返回，否则客户端会重建流并继续重发。
15. **帧租约必须归还**：`RawPacket.Data` 引用后端帧（AF_XDP 为 UMEM），有效期到 `Release` 或下一次读取；`dump` 在 `WritePacket` 后立即归还，`DecryptWire` 对丢弃与已深拷贝的原帧即时归还，跨帧保留必须自行复制。漏归还表现为 `capture.xdp.fill_ring_empty` / `rx_dropped` 增长而用户态读不到数据。
16. **过滤表达式编译不得打开实时句柄**：统一用 libpcap dead handle 按以太网链路类型编译，禁止 `pcap.OpenLive` 仅为编译服务；编译失败或 XDP 翻译失败必须让 `SetBPFFilter` 失败，不允许退化为无过滤抓包。
17. **帧时间戳来源随后端不同**：XDP 为 `user_space`（dequeue 时取 `time.Now()`，含内核排队与 `poll` 唤醒延迟），afpacket / libpcap 为 `kernel`；来源由 `Wire.TimestampSource()` 给出并打进启动日志 `frame timestamp source`，跨后端的 pcap 时间戳不得直接比较。

## 13. 失败模式与降级

### 13.1 已实现的降级

| 场景 | 降级方式 | 代价 |
| --- | --- | --- |
| XDP 不可用（仅 `backend=auto`） | Native → Generic → afpacket → libpcap | 吞吐下降，功能不变 |
| 显式指定后端不可用 | 不降级，启动即失败并打印后端矩阵 | 需修 `capture.wire.backend` 或网卡/权限 |
| 解密未启用 | 原始 TLS 记录照常上传 | 后端按策略丢弃，指标可见 |
| 分片上传失败 | 单分片重试 → 进程内 outbox 继续重投 | 内存与磁盘积压上升；outbox 超限时丢最旧分片 |
| 状态上报失败 | 协程级重试；租约到期后状态自动消失 | 页面显示离线 |
| 抓包流量自捕获 | BPF 排除 S3 端点 | 该端点流量不可见 |

### 13.2 刻意不做降级的地方

| 场景 | 行为 | 原因 |
| --- | --- | --- |
| keylog 加载失败 | 失败退出 | 半解密状态比不采集更危险 |
| S3 端点非法 | 失败退出 | 放开排除规则会造成流量递归放大 |
| 心跳超时 / 版本不连续 | 致命错误退出（非零码） | 继续运行会产出错位数据 |
| BPF 编译失败 | 失败退出 | 无过滤的抓包会迅速压垮磁盘与带宽 |

---

## 14. 源码索引

| 主题 | 文件 |
| --- | --- |
| 采集客户端总览与包注释 | `internal/adapter/capture/client.go` |
| 配置结构与默认值 | `internal/adapter/capture/config.go` |
| 配置快照与变更通知 | `internal/adapter/capture/snapshot.go` |
| 单会话两阶段编排、pcap 写出分片与 S3 上传清理 | `internal/adapter/capture/capture.go`（`capturer` 的 `capture` / `dump` / `upload` 及辅助方法） |
| 上传重试、错误分类与进程内 outbox | `internal/adapter/capture/upload.go` |
| 上传通知载体 | `internal/adapter/capture/capture.go`（`notice`） |
| 命令行统计 | `internal/adapter/capture/stats.go` |
| OTel 埋点 | `internal/adapter/capture/totel/otel.go` |
| Wire 接口与后端选择 | `internal/adapter/capture/wire/base.go` |
| 后端枚举、能力矩阵渲染与各平台探测 | `internal/adapter/capture/wire/backend.go`、`internal/adapter/capture/wire/linux_probe.go` |
| 过滤表达式编译与 XDP 可执行性检查 | `internal/adapter/capture/wire/filter.go`、`internal/adapter/capture/wire/linux_filter.go`、`internal/cmd/bpf.go` |
| 不可恢复错误分类与退出路径 | `internal/adapter/capture/fatal.go`、`internal/cmd/run.go`（`captureCmd`） |
| XDP 实现 | `internal/adapter/capture/wire/linux_xdp.go` |
| eBPF 汇编与过滤编译 | `internal/adapter/capture/wire/linux_ebpf_asm.go` |
| afpacket 实现 | `internal/adapter/capture/wire/linux_afpacket.go` |
| libpcap 实现 | `internal/adapter/capture/wire/libpcap.go` |
| 解密装饰器 | `internal/adapter/capture/wire/decrypt.go` |
| 解密流管理器 | `internal/adapter/capture/decrypt/manager.go`、`internal/adapter/capture/decrypt/docs.go` |
| 压缩加密管道 | `internal/pkg/crypto/combine/pipeline.go`、`internal/pkg/crypto/combine/cryptor.go` |
| 对象键与生命周期前缀 | `internal/pkg/s3/capture_object.go`、`internal/pkg/s3/lifecycle.go` |
| Reporter 服务 | `internal/adapter/grpc/service.go` |
| 采集器元数据与 etcd 键 | `internal/models/core/capturer.go` |
| 采集器视图 | `internal/adapter/http/views/admin/admin_capturer.go` |
| 导入任务契约 | `internal/domain/network/pcap/task.go` |
| pcap 解析与落库 | `internal/adapter/worker/handlers/pcap` |
| raw 表结构 | `internal/migrations/raw/001_init.sql` |
