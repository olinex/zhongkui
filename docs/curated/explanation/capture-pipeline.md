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
6. **上传幂等由对象键承担**。对象键 `pcap/{tenant}/{name}/{version}/{unixMilli}_{sessionID}.zkcn` 由「分片时间戳 + 会话 ID」唯一确定，重传覆盖同一对象；上传启用 `Content-MD5`，对象 ETag 即内容 MD5，服务端下载时按 ETag 校验。
7. **上报是带逐消息签名的客户端流**。gRPC 流建立期的鉴权只覆盖方法名，故每条 `FeedbackRequest` 额外用访问密钥做 HMAC-SHA256，服务端按凭据主体取密钥逐条校验，校验失败立即断流。
8. **服务端以租约状态 + 异步任务承接上传**。Feedback 落 etcd（带租约，离线自动消失），`uploaded=true` 且密钥长度合法时投递 `network:pcapimport`，由 worker 的批量处理器解密解压、解析 pcap、按层写入 raw 库。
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
| `capture.upload.packetBufferSize` | `100MB` | 单个分片的字节上限，**同时是 bufio 写缓冲大小** |
| `capture.upload.packetCount` | `1,000,000` | 单个分片的包数上限 |
| `capture.upload.maxRetries` | `5` | upload 协程重试次数 |

`capture.decrypt` 子配置见第 8 章；这些参数的默认值来自 struct tag，`DescribeConfig()` 会把它们渲染进配置文档。

> 注意 `packetBufferSize` 的双重语义：它既是分片字节上限，又被当作 `bufio.NewWriterSize` 的缓冲尺寸使用（`dumpOne`），因此单个分片协程会按该值预分配写缓冲。调大它以容纳更大分片时，内存占用同步放大。

---

## 5. 抓包后端选择

`wire.NewWire` 只做一件事：先试平台原生实现，失败则回退 libpcap。

```mermaid
flowchart TD
  A["NewWire(ctx, config, logger)"] --> B{"config == nil"}
  B -->|是| E1["返回错误"]
  B -->|否| C["NewPlatformWire(config)"]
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

图中两条降级路径互相独立：`NewPlatformWire` 内部完成 XDP → afpacket 的降级，`NewWire` 在其整体失败后再兜底 libpcap。降级只在**创建期**发生一次，运行期出错不会切换后端，而是让抓包协程失败退出并由 `upload` 协程重试重建。

各后端在采集端的可观测差异：

| 后端 | 读取方式 | 过滤下发方式 | 备注 |
| --- | --- | --- | --- |
| `xdp` | 直接返回 UMEM 切片 | 把 BPF 表达式编译成 eBPF 并重挂 XDP 程序 | 不支持 `device=any`；单队列（queue 0） |
| `afpacket` | gopacket `ZeroCopyReadPacketData` | `pcap.CompileBPFFilter` + `SetBPF` | 开启 `PACKET_IGNORE_OUTGOING`，避免 loopback 双向重复 |
| `libpcap` | gopacket `ZeroCopyReadPacketData` | 由 libpcap 处理 | 32MB 缓冲、立即模式 |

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
| `watch` | `stream.Recv()` 逐条处理心跳/事件/错误 | 流错误、上下文取消、心跳超时 panic、版本不连续 panic |
| `feedback` | `select` 于 ticker 与 `uploadChan` | 流错误、上下文取消、签名器缺失 |
| `upload` | `select` 于上下文与配置快照通道 | 上下文取消、`uploadPacketHandler` 上抛错误 |
| `stats`（可选） | 按 `--stats-print` 间隔打印 pps/mbps | 上下文取消（退出前打印末次快照） |

三条协程各自包在 `runWithRetry` 中：指数退避、初始 1s、最大 2s、总时长 30s，重试次数取各子配置的 `maxRetries`。抓包失败与上报失败因此是**独立恢复**的——S3 短暂不可用不会让 Watch 流一起断开。

### 6.2 配置下发与热更新

`watch` 的处理规则（`client.go` 的 `watch`）：

| 输入 | 处理 | 违反时的后果 |
| --- | --- | --- |
| 心跳 | 首次直接记录；之后校验间隔 ≤ `intervalTimeout × (1 + ratio)` | 超时 **panic**，进程崩溃由编排层重启 |
| `CREATED` | 无条件替换配置与版本号 | — |
| `MODIFIED` | 要求本地 `configVersion` 等于事件里的 `PrvSnapshot.ConfigVersion` | 不相等 **panic** |
| `DELETED` | 清空配置与版本，等待新配置 | — |
| 任意事件 | 要求本地 `globalVersion < resp.globalVersion` | 否则 **panic**（视为错过事件） |

这三处 panic 是刻意的：配置错位会让采集端按过期参数抓包并上传错位的会话数据，比进程重启代价更高。

热更新的生效路径是「**通道即脏标记**」：`captureMutex.notifyChan` 容量为 1，`update`/`reset` 阻塞式投递快照；`upload` 协程收到首个快照拉起 `uploadPacketHandler` 后进入内层等待循环，每 5s 检查一次通道长度，非空即取消当前 handler 上下文并重新拉起。因此一次配置变更的实际生效延迟上限约为「5s + 旧 handler 关闭时间」。

### 6.3 抓包到分片

`capturer.capture` 内部再分两阶段（`dump` 与 `upload`），两阶段通过 `dumpChan`（容量 10）传递 `notice`。

`dumpOne` 的单分片流程与切分条件：

| 触发条件 | 来源 | 行为 |
| --- | --- | --- |
| `ctx.Done()` | 配置变更或进程退出 | 结束当前分片，正常返回 |
| 定时器到期 | `capture.upload.intervalTimeout`（默认 1m） | 结束当前分片 |
| 字节数超限 | `byteCount > packetBufferSize` | 结束当前分片 |
| 包数超限 | `packetCount > packetCount` | 结束当前分片 |
| 读取返回 nil | wire 侧判定流结束 | 退出循环并收尾 |

写出链是固定的四层叠加：`pcapgo.Writer → zstd+AES-GCM pipeline → bufio.Writer → os.File`。defer 顺序按注册逆序执行，因此关闭顺序为「加密尾块刷新 → bufio 刷盘 → 文件关闭」，任何一层的关闭错误都会并入返回值，避免把截断的分片当成完整分片上传。

### 6.4 上传

`uploadOne` 用 `s3.FPutObject` 上传，`PutObjectOptions` 只有两项：`ContentType: application/zkcn` 与 `SendContentMd5: true`。由此得到两个性质：

- **完整性**：单次上传的 ETag 等于内容 MD5，服务端下载时可用 `StatObject` 的 ETag 与流式 MD5 比对（`s3.VerifyDownloadIntegrity`）。
- **对象级幂等**：对象键由分片时间戳与会话 ID 唯一确定，重传同一分片覆盖同一对象，不会产生第二个副本。

上传成功后立即删除本地文件并从 `pendingFiles` 移除跟踪；上传失败则保留文件，由 `Shutdown` 统一清理。对象过期不由代码层设置（不写对象级 `Expires`），统一由 `zki s3 lifecycle` 按桶生命周期规则管理，`pcap/` 前缀已登记在 `LifecyclePrefixes` 中。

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
| `RawPacket` | `Data` + `CaptureInfo` | 进程内存 | 按 snaplen 截断，`CaptureLength`/`Length` 分别记录 |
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
| 导入任务入队 | **无去重键** | 同一分片重复上报会入队多次，解析出重复行 |

前两项天然幂等，第三项不是。客户端在 Feedback 流报错后会重连重发（`runWithRetry`），若服务端已入队但响应丢失，同一分片会被解析两次，raw 表中出现重复的 `packet_*` 行与重复的 `http_transports` 行。

### 9.2 背压链

```mermaid
flowchart LR
  N["网卡 ring"] -->|生产| R["ZeroCopyReadPacketData"]
  R -->|阻塞式| D["dumpOne 写分片"]
  D -->|dumpChan 容量 10| UP["uploadOne FPutObject"]
  UP -->|uploadChan 容量 100| FB["feedback"]
  FB -->|gRPC 流| SRV["Reporter"]
```

背压是**阻塞式**的，没有任何丢弃点：S3 变慢 → `dumpChan` 满 → `dumpOne` 阻塞在投递上 → 不再读取网卡 → 内核 ring 溢出并丢包。采集端不感知这些丢包，也没有 ring 丢弃计数（XDP 路径不读 `XDP_STATISTICS`），只能通过「网卡计数 − 分片累计包数」的差值间接观察。

配置变更还有一处独立的阻塞：`captureMutex` 的通知通道容量为 1，`watch` 协程在通道满时会阻塞在投递上，此时它无法处理心跳。若一次配置变更的生效链路超过心跳容忍窗口（默认 240s），`watch` 会在恢复后判定心跳超时而 panic。实际风险取决于 handler 关闭耗时与 5s 轮询间隔，量级上远小于 240s，但这一耦合关系值得在改动时保持警惕。

### 9.3 重试语义

| 协程 | 重试包装 | 不重试的情形 |
| --- | --- | --- |
| watch | `runWithRetry(watch.maxRetries)` | panic 直接崩溃进程，不进入退避 |
| feedback | `runWithRetry(feedback.maxRetries)` | 签名器缺失属装配错误，重试无意义 |
| upload | `runWithRetry(upload.maxRetries)` | — |

退避参数固定为初始 1s、上限 2s、总时长 30s，因此「5 次重试」实际是在 30s 窗口内反复尝试，而不是 5 次长间隔等待。超过窗口仍失败即整体退出，由外部编排（进程守护）拉起重连。

单次上传内部没有重试：`uploadOne` 只调用一次 `FPutObject`。失败后该分片文件保留在磁盘、`notice` 已从通道取走，因此**该分片不会再被重新入队**，只有整个 upload 协程重启后由后续分片继续，丢失的分片只能通过本地残留文件人工追回。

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

诊断口径：

- `segments.dumped − segments.uploaded` 持续为正 → 上传堵塞或失败。
- `dump.errors` 增长但 `segments.dumped` 不动 → 写盘或加密管道问题。
- `packets.captured` 与网卡收包计数差距扩大 → 背压导致的 kernel 丢包。
- 命令行 `--stats-print` 输出的 `pps`/`mbps` 与解密附加行（`decrypt: ...`）用于现场压测。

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
| `FPutObject` 失败 | upload 报错 | 保留本地文件，协程重试 | 该分片丢失（不重新入队） |
| Feedback 签名器缺失 | 返回装配错误 | feedback 协程退出 | 状态与密钥不上报，服务端不导入 |
| checksum 不匹配 | gRPC `PermissionDenied` | 流被断，重连后仍失败 | 所有分片无法导入 |
| 心跳超时 | `watch` panic | 进程崩溃重启 | 重启后按 etcd 最新配置重建 |
| 配置版本不连续 | `watch` panic | 进程崩溃重启 | 重启后全量对齐 |
| keylog 首次加载失败 | `NewManager` 报错 | handler 失败 → 重试 | 无采集（不降级为密文） |
| 解密缓冲超限 | 淘汰最久未活动流 | 继续运行 | 被淘汰流的密文丢弃 |
| S3 下载 ETag 校验失败 | extract 阶段报错 | 任务失败（`MaxRetry=0`） | 该分片永不导入 |
| 导入任务 panic | pipeline 中间件兜底 | 任务失败，错误回写 asynq | 该分片不落库 |
| Feedback 重复上报同一分片 | 服务端无去重 | 正常推进 | raw 表重复行 |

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
9. **心跳与版本不连续一律 panic**，不用告警代替。
10. **临时分片文件必须登记**（`pendingFiles`），保证 `Shutdown` 能清理残留。
11. **`FeedbackRequest` 每条都要签名**，流级鉴权不覆盖消息体。
12. **导入任务密钥长度必须在入队前校验**（16/24/32），避免入队必然失败的任务。

## 13. 失败模式与降级

### 13.1 已实现的降级

| 场景 | 降级方式 | 代价 |
| --- | --- | --- |
| XDP 不可用 | Native → Generic → afpacket → libpcap | 吞吐下降，功能不变 |
| 解密未启用 | 原始 TLS 记录照常上传 | 后端按策略丢弃，指标可见 |
| 分片上传失败 | 保留本地文件，协程级重试 | 当前分片丢失 |
| 状态上报失败 | 协程级重试；租约到期后状态自动消失 | 页面显示离线 |
| 抓包流量自捕获 | BPF 排除 S3 端点 | 该端点流量不可见 |

### 13.2 刻意不做降级的地方

| 场景 | 行为 | 原因 |
| --- | --- | --- |
| keylog 加载失败 | 失败退出 | 半解密状态比不采集更危险 |
| S3 端点非法 | 失败退出 | 放开排除规则会造成流量递归放大 |
| 心跳超时 / 版本不连续 | panic | 继续运行会产出错位数据 |
| BPF 编译失败 | 失败退出 | 无过滤的抓包会迅速压垮磁盘与带宽 |

---

## 14. 已知不足与改进建议

### 14.1 单分片上传无内部重试

现象：`FPutObject` 一次失败即丢弃该分片，文件留在本地。
原因：`uploadOne` 未封装重试，重试只发生在协程层，而协程重启后 `notice` 已经丢失。
影响：网络抖动会稳定丢数据，且丢失量与时长的关系不可控。
建议：在 `uploadOne` 内对可重试错误做有限次退避；或把 `notice` 写入本地待上传队列，重启后扫描 `dumpDir` 恢复。

### 14.2 导入任务没有幂等键

现象：同一 `(sessionID, timestamp)` 分片可被多次投递并解析多次。
原因：服务端只按报告顺序入队，不做去重。
影响：raw 表重复行，后续统计偏高。
建议：以对象键作为幂等键在入队前去重（如 etcd/Redis 短期占位），或在解析层按 `(session_id, timestamp)` 先删后写。

### 14.3 背压没有丢弃策略与观测

现象：S3 变慢时内核 ring 溢出丢包，采集端无任何计数。
原因：`dump → upload` 全链路阻塞式，XDP 路径不读 `XDP_STATISTICS`。
影响：丢包不可见，容量规划缺少依据。
建议：为 XDP 路径定期读取 socket 统计并导出为指标；在 dump 阶段增加「分片堆积数 / 堆积字节」指标。

### 14.4 `packetBufferSize` 语义重载

现象：同一参数既是分片字节上限，又是 bufio 缓冲大小。
原因：`dumpOne` 直接把该值传给 `bufio.NewWriterSize`。
影响：调大分片会成倍放大单协程内存；调小分片会缩小写缓冲、增加系统调用。
建议：拆成「分片上限」与「写缓冲」两个参数。

### 14.5 心跳超时依赖进程崩溃恢复

现象：心跳/版本异常直接 panic。
原因：把「配置对齐」当作不可恢复状态。
影响：进程重启会中断所有在途分片；容器环境下重启策略若为 `Never` 则永久停机。
建议：保留 panic 的同时在编排层明确重启策略，并把 panic 计数纳入告警。

### 14.6 解密覆盖率不可观测

现象：开启解密后，哪些流被 `dropped` 只能在会话结束日志里看到累计值。
原因：解密统计仅通过 `Stats()` 输出一行文本。
影响：无法判断 keylog 配置是否覆盖目标服务。
建议：把 `dropped` / `broken` / `decrypting` 的流计数拆成独立指标并打上 `reason` 维度。

---

## 15. 源码索引

| 主题 | 文件 |
| --- | --- |
| 采集客户端总览与包注释 | `internal/adapter/capture/client.go` |
| 配置结构与默认值 | `internal/adapter/capture/config.go` |
| 配置快照与变更通知 | `internal/adapter/capture/snapshot.go` |
| 单会话两阶段编排 | `internal/adapter/capture/capture.go` |
| pcap 写出与分片切分 | `internal/adapter/capture/dump.go` |
| S3 上传与本地清理 | `internal/adapter/capture/upload.go` |
| 命令行统计 | `internal/adapter/capture/stats.go` |
| OTel 埋点 | `internal/adapter/capture/totel/otel.go` |
| Wire 接口与后端选择 | `internal/adapter/capture/wire/base.go` |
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
