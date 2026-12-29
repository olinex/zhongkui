# AF_XDP 数据通路与内存模型

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/adapter/capture/wire/linux_xdp.go`、`internal/adapter/capture/wire/linux_ebpf_asm.go`、`internal/adapter/capture/wire/base.go`、`internal/adapter/capture/capture.go`、`docs/curated/kernel/xdp_bpf_design.md`

面向：需要改动 XDP 后端、排查「XDP 模式抓不到包 / 抓到一部分就停」或评估吞吐上限的研发。
> 目标：读完能回答——UMEM 与四个 ring 在代码里如何被 mmap 与驱动、一个 descriptor 从空闲到被消费经过哪些状态、内核与用户态各自读写哪一端的指针、批处理与背压长什么样、出错时资源按什么顺序释放、当前实现的能力上限在哪。
> 说明：本文只讲内核/用户态的数据通路与内存细节。整体方案、cBPF → eBPF 翻译、过滤热更新的设计动机见 `docs/curated/kernel/xdp_bpf_design.md`，采集链路上下文见 `docs/curated/explanation/capture-pipeline.md`。

---

## 1. 结论摘要

1. **每个 RX 队列一块 UMEM**。单帧 `frameSize` 默认按网卡 MTU 自动选 2048 / 4096 / 8192，帧数 `umemFrameCount` 默认 4096（默认组合即 16 MiB/队列），两者都可由 `capture.wire` 下发；总内存按绑定队列数线性增长（8 队列默认约 128 MiB）。
2. **每个队列注册三个 ring，没有 TX ring**。只 `setsockopt` 了 `XDP_RX_RING`、`XDP_UMEM_FILL_RING`、`XDP_UMEM_COMPLETION_RING`，容量都是 2048；这是纯接收设计，`XDP_TX_RING` 从未设置。
3. **ring 由 mmap 映射成 Go 切片**。按 `XDP_MMAP_OFFSETS` 给出的区域页偏移分别 `mmap`，区域内部再按四个字段偏移切分。
4. **producer/consumer/flags 三个头部字段与描述符数组按内核上报偏移各自定位**：Fill 环用户写 producer（`enqueue`）、内核读；RX/Comp 环内核写 producer、用户读 consumer 后再 `release` 推进 consumer；`flags` 由内核置 `XDP_RING_NEED_WAKEUP` 表示它已停在该环上。
5. **读路径交出 UMEM 视图，帧由消费方归还**。`readFrame` 读 descriptor、推进 RX consumer，并把 `Data` 直接指向 `umem[Addr .. Addr+min(Len,snaplen)]`（不复制）；帧要等消费方调用 `RawPacket.Release` 才回到 `freePool` 并补 Fill——`dump` 在 `WritePacket` 之后归还，`DecryptWire` 对丢弃或已深拷贝的原帧即时归还。
6. **读路径是一次一包**。没有批量收割、没有向量化接口，每个包一次函数调用；空环时先处理 Completion 环再等待。
7. **空环按 `idlePollTimeout` 等待**。RX 环为空时先回收 Completion、补 Fill，再按需唤醒内核并 `poll()` 等待至多 `idlePollTimeout`（默认 20ms），超时才让上游继续读取；该值配 0 时退回忙轮询，仅用于压测对照。
8. **XDP 程序按入口队列号重定向**：以 `ctx->rx_queue_index`（`struct xdp_md` 偏移 16）作为 `xsk_map` 的键，把命中的包投递到该队列自己的 socket；未命中返回 `XDP_PASS` 交回内核协议栈。
9. **零拷贝模式在 bind 后可观测**。`XDP_OPTIONS` 以 `getsockopt` 读取（该选项只有读语义），启动日志按 `XDP_OPTIONS_ZEROCOPY` 位输出 zero-copy / copy 模式。
10. **帧回收由消费方触发**。`RawPacket.Release` → `recycleFrame` 把帧索引追加回 `freePool` 并 `refillFillRing`，全程持 `poolMu`（读协程与消费方协程会并发访问空闲池与 Fill 环）；补环后若内核置了 `XDP_RING_NEED_WAKEUP` 就主动唤醒。Completion 环仍保留给 TX 完成回收，但本项目不发包，实际不产生条目。

第 5 条与第 10 条共同保证接收不会在初始 Fill 环耗尽后静默停止：漏 `Release` 会让该队列可用帧逐步耗尽，表现为 `capture.xdp.fill_ring_empty` / `rx_dropped` 增长而用户态读不到数据。多队列与合流见第 8、9 章。

---

## 2. 与整体方案的分工

| 主题 | 归属 |
| --- | --- |
| 为什么用 XDP、为什么在 Go 里编译过滤、cBPF 指令到 eBPF 的逐类翻译 | `docs/curated/kernel/xdp_bpf_design.md` |
| UMEM 布局、ring 结构与 mmap、descriptor 生命周期、批处理与背压、错误路径回收 | 本文 |
| 后端选择（`capture.wire.backend`）、降级顺序（XDP → afpacket → libpcap，仅 `auto`）与采集协程职责 | `docs/curated/explanation/capture-pipeline.md` |

三份文档合起来才是完整链路：整体方案解释「为什么」，本文解释「内存怎么排、指针怎么推」，采集链路解释「帧被谁消费、失败后谁重试」。

---

## 3. 内存模型：UMEM 与 frame

### 3.1 布局

```mermaid
flowchart TB
  subgraph UMEM["UMEM · 16 MiB · 一段连续 Go slice"]
    F0["frame 0<br/>offset 0 · 4096 B"]
    F1["frame 1<br/>offset 4096 · 4096 B"]
    F2["frame 2<br/>offset 8192 · 4096 B"]
    FN["..."]
    F4095["frame 4095<br/>offset 16773120 · 4096 B"]
  end
  REG["XDPUmemReg<br/>Addr / Len / Size=4096<br/>Headroom=0 / Flags=0"]
  REG -->|XDP_UMEM_REG| UMEM
```

图说明：`setupUmem` 在 Go 堆上分配 16 MiB 连续字节，把首地址、总长、帧大小、headroom=0、flags=0 打包成 `unix.XDPUmemReg` 注册给内核。`Headroom=0` 意味着内核写入包数据时从帧首字节开始，没有为自定义元数据预留前缀；`Flags=0` 意味着未启用 unaligned chunk 模式，帧偏移必须按 4096 对齐（代码里的 `frameIdx * umemFrameSize` 正是这个假设）。

### 3.2 两个索引空间

代码里同时存在两套编号，必须区分：

| 编号 | 取值 | 出现在哪里 | 含义 |
| --- | --- | --- | --- |
| **帧索引** | `0..4095` | `freePool`、Completion 环换算 | 第几块 4 KiB |
| **UMEM 偏移** | `frameIdx × 4096` | descriptor 的 `Addr`、切片起点 | 字节偏移 |

`XDPDesc` 只有一个 `Addr` 字段表达位置，内核约定它填 UMEM 偏移而不是帧索引。因此：

- 写 Fill / RX 描述符时用 `frameIdx * umemFrameSize`。
- 从 Completion 读回时用 `desc.Addr / umemFrameSize` 还原帧索引。

任何一处混用都会让内核写到 UMEM 之外，触发 `EINVAL` 或静默丢包。

### 3.3 空闲帧池

`freePool` 是 `[]uint32`，初始装满 `0..4095`。它只在三个地方变化：

| 操作 | 位置 | 效果 |
| --- | --- | --- |
| 初始填充 Fill 环 | `fillInitialFrames` | 从池尾取帧写入 Fill，最多取 `fillRingSize`（2048），池剩 2048 |
| Completion 回收 | `processCompletions` | 把 Completion 里的帧索引追加回池 |
| 补 Fill 环 | `refillFillRing` | 从池尾弹出帧写入 Fill |

`fillInitialFrames` 的上限取 `min(len(freePool), fillRingSize)`，因此**上电后先有 2048 帧参与接收**，另外 2048 帧留在池里；读路径每消费一帧就追加回 `freePool` 并立即 `refillFillRing`，两批帧由此循环使用。

---

## 4. 四个 ring，实际三个

### 4.1 结构体与指针语义

```go
type afxdpRing struct {
    data     []byte         // mmap 出来的整段
    producer *uint32        // 指向 mmap 内 XDPRingOffset.Producer 处
    consumer *uint32        // 指向 XDPRingOffset.Consumer 处
    flags    *uint32        // 指向 XDPRingOffset.Flags 处
    desc     []unix.XDPDesc // 指向 XDPRingOffset.Desc 处
    size     int
}
```

`setupAfxdpRing` 按 ring 的区域页偏移（RX / FILL / COMPLETION 各不相同）`mmap` 一段足够容纳四个字段与整个描述符数组的内存，再由 `newAfxdpRing` 按 `XDP_MMAP_OFFSETS` 返回的 `Producer` / `Consumer` / `Flags` / `Desc` 四个绝对偏移分别定位。内核只保证这四个偏移的语义，不保证它们先后相邻，因此不能由某一个偏移推导其余三个。

### 4.2 四环对照

| ring | 方向 | 谁写 producer | 谁写 consumer | 本项目容量 | 是否注册 |
| --- | --- | --- | --- | --- | --- |
| FILL | 用户 → 内核 | 用户（`enqueue`） | 内核 | 2048 | 是 |
| COMPLETION | 内核 → 用户 | 内核 | 用户（`release`） | 2048 | 是 |
| RX | 内核 → 用户 | 内核 | 用户（`release`） | 2048 | 是 |
| TX | 用户 → 内核 | 用户 | 内核 | — | **否** |

TX 环缺席的后果不是「不能发包」这么简单：AF_XDP 里帧回到 Fill 环有两条路——TX 完成后进 Completion，或用户主动把读过的 RX 帧重新填回 Fill。当前实现只做了前者，而前者在没有 TX 时永远不产生条目。

### 4.3 描述符读写

```mermaid
sequenceDiagram
  participant U as 用户态
  participant F as FILL ring
  participant K as 内核 XDP
  participant R as RX ring
  participant C as COMPLETION ring

  U->>F: 写 desc[prod] = frameIdx*4096
  U->>F: enqueue(prod+1)
  K->>F: 读 desc[cons]
  K->>K: 把包写入该帧，推进自己的 cons
  K->>R: 写 desc = {Addr, Len, Options}
  K->>R: 推进 producer
  U->>R: 读 consumer，取 desc[idx]
  U->>U: data = umem[Addr .. Addr+min(Len,snaplen)]（零拷贝视图）
  U->>R: release((idx+1) % size)
  Note over U: 消费完成后 RawPacket.Release
  U->>F: recycleFrame：帧索引回 freePool + refillFillRing
  K-->>C: 仅在 TX 完成后写入
```

图说明：上半段是「供帧」，下半段是「取包」。与 AF_XDP 的标准用法一致，本实现不复制数据：`Data` 直接指向 UMEM 帧，有效期到 `Release` 或下一次读取为止；代价是调用方必须及时归还，漏归还会让该队列可用帧耗尽。Completion 环仍是 TX 的回收路径，但本项目不发包，实际不产生条目。

---

## 5. descriptor 生命周期

```mermaid
stateDiagram-v2
  [*] --> Free: setupUmem 初始化 freePool
  Free --> FillRing: fillInitialFrames / refillFillRing
  FillRing --> KernelOwned: 内核取走 desc 填包
  KernelOwned --> RxRing: 包就绪，写 RX desc 并推进 producer
  RxRing --> Consumed: 用户 dequeue（Data 指向 UMEM 帧，不复制）
  Consumed --> Released: release((idx+1) % size) 推进 RX consumer
  Released --> Free: 消费方 RawPacket.Release → recycleFrame
  Free --> FillRing: refillFillRing 立即补位
  KernelOwned --> Completion: TX 完成后内核写 Completion（当前无 TX）
  Completion --> Free: processCompletions 换算帧索引
```

图说明：主干是一条闭合回路——内核从 Fill 取帧、把包写进 UMEM、在 RX 环给出描述符，用户推进 consumer 后即可消费数据，直到 `RawPacket.Release` 才把帧索引还回 `freePool` 并补进 Fill。Completion 环仍保留给 TX 完成回收，但本项目不发包，实际不产生条目。

代码层面的三个关键点：

- `readFrame` 推进 `rxRing.release(idx+1)` 后返回引用 UMEM 的帧，并把 `recycleFrame(frameIdx)` 作为该帧的 `RawPacket.release` 交给消费方。
- `recycleFrame` 持 `poolMu` 追加 `freePool` 并 `refillFillRingLocked`，与读协程的补环路径（`processCompletions` / `waitForData`）串行化；补环后按 `need_wakeup` 主动唤醒内核。
- `afxdpRing.release` 对 `ring.size` 取模，consumer 不会在环容量处越界。

由此可推导的单会话上限：同时在途（已交付但未 Release）的帧最多 `umemFrameCount` 个；耗尽后 Fill 环补不进新帧，内核无法再向该 socket 投递任何包。这个推导是基于代码路径的静态结论，需要在目标内核与网卡上实测确认（见第 11 章）。

---

## 6. 单包读取时序

```mermaid
sequenceDiagram
  participant D as dumpOne
  participant W as xdpWire（合流通道）
  participant Q as xdpQueue 读协程
  participant R as RX ring
  participant C as COMPLETION ring
  participant K as 内核
  participant M as UMEM

  D->>W: ZeroCopyReadPacketData()
  alt 通道有帧
    W-->>D: RawPacket{Data, CaptureInfo}（Data 引用 UMEM）
  else 通道为空且 idlePollTimeout > 0
    W->>W: 等待通道至多 idlePollTimeout
    W-->>D: 帧 或 RawPacket{Err: EAGAIN}
  else 通道为空且 idlePollTimeout = 0
    W-->>D: RawPacket{Err: EAGAIN}
  end
  Q->>R: dequeue + desc = desc[idx]
  Q->>M: data = umem[Addr .. Addr+pktLen]（不复制）
  Q->>R: release(idx+1)
  Q->>W: 投入合流通道（通道满则阻塞）
  D->>W: RawPacket.Release()（写出后）
  W->>Q: recycleFrame：freePool + refillFillRing（持 poolMu）
  alt RX 环为空
    Q->>C: processCompletions() + refillFillRing()
    alt Fill 环 flags 置起 NEED_WAKEUP
      Q->>K: recvfrom(fd, NULL, MSG_DONTWAIT) 唤醒
    end
    Q->>Q: poll(fd, POLLIN, idlePollTimeout)
  end
```

三个与语义相关的细节：

1. **返回的 `Data` 是 UMEM 视图，帧按租约归还**。`readFrame` 只推进 RX consumer，帧索引要等 `RawPacket.Release` 才回 `freePool`；因此 `Data` 的有效期是「到 Release 或下一次读取为止」，跨帧保留必须复制。漏归还的后果是 Fill 环补不进新帧（`capture.xdp.fill_ring_empty` / `rx_dropped` 上升）。
2. **时间戳来自用户态**，见 §6.1。
3. **`CaptureLength` 与 `Length` 分离**。前者是切片长度（已按 snaplen 截断），后者是 `desc.Len` 原始帧长，pcap 读取方据此判断 `truncated`。

### 6.1 帧时间戳的来源与偏差

`XDPDesc` 只有 `Addr` / `Len` / `Options`，**不携带内核时间戳**；AF_XDP 也没有 `SO_TIMESTAMPING` 之类的补偿接口。因此 XDP 路径只能在取出帧的瞬间取 `time.Now()`，`CaptureInfo.Timestamp` 天然包含以下延迟：

1. 包进入内核到被 XDP 程序重定向进该队列 ring 的排队时间（ring 满时更长）；
2. 内核有数据到读协程被 `poll` 唤醒的等待（上限即 `capture.wire.idlePollTimeout`，默认 20ms）；
3. 从 RX 环 dequeue 到执行 `time.Now()` 的指令级开销（可忽略）。

时间戳在 `readFrame` 内、投入合流通道之前取，因此**不包含**多队列合流与解密排队；这两段延迟落盘时体现为「时间戳早于写出时刻」。

各后端的来源随后端而变，启动日志会打印 `frame timestamp source: kernel|user_space`（`Wire.TimestampSource()`）：

| 后端 | 时间戳来源 | 与真实收包时刻的偏差 |
| --- | --- | --- |
| `xdp` | 用户态 `time.Now()`（dequeue 时） | 含内核排队 + poll 唤醒，高负载或 ring 将满时放大 |
| `afpacket` | 内核写入的 tpacket 头 `tp_sec` / `tp_nsec` | 内核入队时刻，不含用户态排队 |
| `libpcap` | libpcap 从内核读取的时间戳 | 同上 |

因此**跨后端的 pcap 时间戳不能直接对比**，同一份流量用不同后端抓取会呈现系统性偏差；同一个后端内（同一主机、同一时钟）的先后顺序仍然可信。

需要量化偏差或对时序敏感时，用 AF_PACKET 路径做对照基准：在同一台主机上分别以 `capture.wire.backend=afpacket` 与 `xdp` 抓同一段流量，按包内容（或 TCP 序号）配对后比较两条 pcap 的 `Timestamp` 差值，其分布即为 XDP 路径的时间戳偏差；`zki benchmark capture --wire afpacket` 与 `--wire xdp` 也使用同一套回放数据与端点，可作为对照入口。若分析链路本身依赖毫秒级时序，应显式选择 `afpacket` / `libpcap` 后端，而不是 XDP。

---

## 7. 批处理与背压

### 7.1 没有批处理

AF_XDP 的常规优化是「一次收割 N 个 descriptor、一次补 N 个 Fill」。当前实现是逐包接口，`ZeroCopyReadPacketData` 每次只出 1 帧（`DecryptWire` 装饰后可能因解密放大成 0..N，但那发生在更上层）。每包的固定开销是两次原子 load、一次原子 store、一次边界判断，没有 syscall，也没有用户态内存拷贝；`Release` 另有一次 `poolMu` 短临界区与一次 Fill 环补位。

### 7.2 空环等待策略

`dumpOne` 的循环里，`ZeroCopyReadPacketData` 返回 `EAGAIN` 后判断的是 `HasNext()`：

| 错误 | `HasNext()` | 上层行为 |
| --- | --- | --- |
| `syscall.EAGAIN` | `true` | `continue`，立即再读 |
| `net.Error` 且 `Temporary()` | `true` | 立即再读 |
| 含 `timeout` 的错误 | `true` | 立即再读 |
| `io.EOF` / `EBADF` / `use of closed file` | `false` | 退出循环 |

`EAGAIN` 仍是「继续读」的信号，但等待发生在 `xdpWire` 内部：RX 环为空时先回收 Completion 环、补 Fill 环，若 Fill 环 `flags` 已被内核置起 `XDP_RING_NEED_WAKEUP` 则用 `recvfrom(fd, NULL, MSG_DONTWAIT)` 唤醒内核（FILL / RX 环的唤醒走接收路径，`sendto` 只用于 TX 环），随后 `poll(fd, POLLIN, idlePollTimeout)` 阻塞等待。因此空闲采集不再占满一个核，且一次等待至多两轮读取，避免内核误报可读导致自旋。

`capture.wire.idlePollTimeout` 配 0 时跳过 `poll`，退回原有的忙轮询路径，仅用于与压测基线对照。

### 7.3 背压链

```mermaid
flowchart LR
  N["网卡 / NAPI"] -->|按 rx_queue_index 重定向| RX["每队列 RX ring 2048"]
  RX -->|队列读协程逐包出队| F["合流通道<br/>队列数 × 64"]
  F -->|阻塞取件| D["dumpOne 写 .zkcn"]
  D -->|dumpChan 10| UP["FPutObject"]
  D -->|字节或包数超限| S["切分片"]
  RX -->|Fill 环无描述符| DROP["内核侧停止投递"]
```

背压依靠「用户态不再读 → 合流通道满 → 队列读协程阻塞 → RX 环满 → 内核停止重定向」。这期间被丢的包发生在驱动层，用户态只能通过 `XDP_STATISTICS` 观测：`startStatsPoller` 按 `capture.wire.statsInterval`（默认 10s）逐队列 `getsockopt(SOL_XDP, XDP_STATISTICS)`，把累计值换算成增量后导出 `capture.xdp.rx_dropped` / `capture.xdp.rx_ring_full` / `capture.xdp.fill_ring_empty` / `capture.xdp.rx_invalid_descs`（均带 `queue` 属性）。某个队列读取失败只告警一次并停止轮询该队列，不影响抓包。

`--stats-print` 的 `wire:` 行会现读一次全部队列的累计值，输出 `rx_dropped / ring_full / fill_empty / invalid_descs / queues` 与 outbox 深度，使「内核丢包」与「上传积压」在命令行即可区分。

多队列使「数据偏少」多了一个来源：若 `capture.wire.queueCount` 小于网卡 RX 队列数（或队列数超过 `xsk_map` 的 64 项），未绑定队列的流量不会被采集，启动日志会明确打印「绑定 N/M 队列」与被忽略的队列区间。

---

## 8. XDP 程序与 socket 的配合

```mermaid
flowchart LR
  subgraph K["内核"]
    P["xdp_filter_prog<br/>类型 XDP · GPL"]
    M["xsk_map<br/>XSKMap · key 队列号 · value fd"]
    S0["AF_XDP socket<br/>queue 0"]
    S1["AF_XDP socket<br/>queue 1..N"]
  end
    P -->|"bpf_redirect_map(map, ctx->rx_queue_index, 0)"| M
  M -->|key 0| S0
  M -->|key 1..N| S1
  C["config.Device"] --> A["AttachXDP(ifindex, flags)"]
  A --> P
```

绑定关系的建立顺序：

1. 每个队列先完成 `XDP_UMEM_REG`、三个 ring 尺寸设置、按区域偏移 `mmap` 与 `bind(QueueID=i)`，按 `capture.wire.queueCount` 与网卡 RX 队列数取 `min`（上限 64）。
2. `LoadAndAssign` 把程序与 map 加载进内核，得到 `Program` 与 `Map` 句柄。
3. 遍历队列执行 `xsk_map.Put(&queueID=i, &fd)`，把每个 socket 登记为其队列号的重定向目标。
4. `link.AttachXDP{Program, Interface: ifindex, Flags}` 挂载；`NewXdpWire` 先试 `XDPDriverMode`，失败再试 `XDPGenericMode`。每次重挂（含 `SetBPFFilter`）都会重新写入全部队列 fd。

socket 的 bind 早于上面两步，且在 bind 时置 `SockaddrXDP.Flags = XDP_USE_NEED_WAKEUP`：内核因此可以在停止轮询时把 `XDP_RING_NEED_WAKEUP` 写进 ring 的 `flags`，由用户态补 Fill 环后主动唤醒。内核 < 5.4 不支持该标志时 bind 会失败，实现退化为不带唤醒的绑定并打印警告，接收路径不受影响。

约束与后果：

| 约束 | 后果 |
| --- | --- |
| 每队列一个 socket，`QueueID` 与 `xsk_map` 键一致 | 多队列网卡的流量按入口队列分散到各 socket，不再只看到 0 号队列 |
| `xsk_map` `MaxEntries=64` | 单网卡最多绑定 64 个队列；超过时多余队列不被采集并在启动日志提示 |
| 命中即重定向，未命中 `XDP_PASS` | 未命中流量完全不受影响，仍走内核协议栈 |
| `device=any` 被拒 | XDP 需要具体 ifindex，不能监听「所有设备」 |
| 无 `XDP_TX_RING` | 程序只能重定向**进** socket，无法从 socket 发包 |
| `XDP_USE_NEED_WAKEUP` | 用户态必须在补 Fill 环后按 `flags` 主动唤醒，否则内核停在该环上不再投递 |
| 带过滤程序需先暂存队列号 | cBPF 翻译占用 `r0..r5` 与 `r10-4..r10-64`，队列号必须存到更深的栈槽（`r10-68`）再取回 |

在无过滤（`buildDefaultCollectionSpec`）的分支里，程序对返回值做了保护：`bpf_redirect_map` 失败时把 R0 改成 `XDP_PASS`（2）。而在带过滤的分支（`BuildXdpCollectionSpec`）里，重定向失败会把负值直接当 XDP action 返回，被内核视为无效动作并丢包——这是一个行为差异，见第 11 章。

---

## 9. 零拷贝与 copy 模式

| 维度 | zero-copy（Native XDP） | copy（Generic XDP / SKB） |
| --- | --- | --- |
| 数据落点 | 网卡 DMA 直接写 UMEM | 内核先收进 skb，再复制进 UMEM |
| 需要驱动支持 | 是（`XDP_SETUP_XSK_POOL`） | 否 |
| 本实现是否感知 | 是（启动日志按 `XDP_OPTIONS_ZEROCOPY` 输出） | 是 |
| 单帧成本 | 一次 DMA（用户态零拷贝） | DMA + skb 分配 + 内核拷贝进 UMEM |

`socket` bind 之后，`xdpQueue.setupSocket` 以 `getsockopt(XDP_OPTIONS)` 读取内核实际选定的模式：

- `XDP_OPTIONS` 是只读选项，`setsockopt` 返回 `ENOPROTOOPT` 表示该内核不支持探测，初始化据此回退 afpacket；
- 现在读取成功后按 `XDP_OPTIONS_ZEROCOPY` 位记录 zero-copy / copy 模式，读取失败只记日志、不影响接收；
- 代码对两种模式都正确：它始终按 UMEM 偏移切片引用帧，不依赖帧是否被 DMA 直写。

如需确认链路层面的实际模式，仍可结合 `ethtool -S` 的 `rx_xsk_*` 计数与启动日志交叉验证。

---

## 10. 热更新与资源回收

### 10.1 过滤热更新

`SetBPFFilter` 的路径：

1. `CompileBPFProgramJIT(expr)`：用 libpcap 的 dead handle（`pcap.CompileBPFFilter`，链路类型固定以太网、snapLen 65535）把表达式编译成 cBPF，再翻译成 eBPF。dead handle 不打开网卡、不需要抓包权限，因此容器内没有对应网卡或未授予 `CAP_NET_RAW` 时也能完成编译；固定以太网链路类型同时保证 cBPF 偏移与 XDP 收到的帧一致。
2. 把新 spec 存进 `x.bpfSpec`。
3. 依次尝试 `XDPDriverMode` 与 `XDPGenericMode` 重新挂载。

`loadAndAttachXdp` 在加载前会先关掉旧 link 与旧 objs，这是「可重复调用」的前提，但也带来一个窗口：**旧程序已卸载、新程序尚未挂上**。若此时 `LoadAndAssign` 失败，网卡上就没有 XDP 程序，所有流量回到协议栈，socket 收不到任何包。

### 10.2 资源回收顺序

```mermaid
flowchart TD
  C["Close()"] --> R["close(stop)<br/>停全部队列读协程"]
  R --> W["readers.Wait() 后 close(frames)<br/>关闭合流通道"]
  W --> L["xdpLink.Close()<br/>卸载 XDP 程序"]
  L --> O["objs.Close()<br/>释放 program 与 map"]
  O --> Q["逐队列 unix.Close(xskFd)"]
  Q --> M["逐队列 Munmap fill / comp / rx"]
```

顺序是刻意的：先停读协程并关闭合流通道（否则会向已关闭的通道发送帧），再断挂载点、释放程序与 map，最后逐队列关闭 socket 并解除映射。若先 `Munmap`，内核仍持有指向该内存的 UMEM 引用，后续投递会写入已解除映射的地址。

初始化失败路径的回滚按队列粒度进行（`xdpQueue.setupSocket`）：

| 失败点 | 已回滚的内容 |
| --- | --- |
| `Socket` 失败 | 无 |
| `XDP_UMEM_REG` / 三个 ring 尺寸设置失败 | 关闭该队列 fd 并解除已映射的 ring |
| `XDP_MMAP_OFFSETS` 失败 | 同上 |
| Fill / Comp / RX mmap 失败 | 同上 |
| `Bind` 失败（含去掉 need_wakeup 后仍失败） | 同上 |
| 队列 i 创建失败 | 释放本网卡已建好的队列 i-1..0，整体降级 afpacket |

`XDP_OPTIONS` 读取失败只记日志，不影响接收。

---

## 11. 性能参数

| 参数 | 当前值 | 影响 | 可调性 |
| --- | --- | --- | --- |
| `frameSize` | 来自 `capture.wire.frameSize`，0 表示按网卡 MTU 自动选 2048 / 4096 / 8192 | 支持最大帧长；小于 MTU + 18 时大帧被截断（启动期告警） | 本地配置 |
| `umemFrameCount` | 来自 `capture.wire.umemFrameCount`，默认 4096 | 每队列 UMEM 帧数，决定单队列在途帧上限 | 本地配置 |
| `rxRingSize` | 来自 `capture.wire.rxRingSize`，默认 2048 | 内核可积压的待读描述符数（每队列） | 本地配置，必须是 2 的幂 |
| `fillRingSize` | 来自 `capture.wire.fillRingSize`，默认 2048 | 在途可投递帧数（每队列）；帧在消费方 `Release` 后补位 | 本地配置，必须是 2 的幂 |
| `compRingSize` | 来自 `capture.wire.compRingSize`，默认 2048 | TX 完成回收容量（当前路径用不到） | 本地配置，必须是 2 的幂 |
| `Snaplen` | 来自 `config.SnapLen` | 每帧实际读取的字节数 | 平台下发 |
| 每次读取的 syscall 数 | 0（有空闲等待时为 `poll` 1 次） | 有包时不进内核 | — |
| 每包内存拷贝 | 0（`Data` 直接引用 UMEM 帧） | 消除用户态拷贝；代价是消费方必须及时 `Release` | — |
| `idlePollTimeout` | 来自 `capture.wire.idlePollTimeout`，默认 20ms | RX 环为空时的阻塞上限；0 表示忙轮询（仅压测对照） | 本地配置 |
| `queueCount` | 来自 `capture.wire.queueCount`，默认 0（按网卡自动） | 决定绑定的 RX 队列数与并发读协程数，上限 64 | 本地配置 |
| `statsInterval` | 来自 `capture.wire.statsInterval`，默认 10s | 读取 `XDP_STATISTICS` 并导出丢包增量的间隔；0 表示不采集 | 本地配置 |
| 合流通道容量 | 队列数 × 64 帧 | 决定多队列之间的缓冲深度，满后反压到各队列 ring | 编译期常量 |

内存占用估算：UMEM = 队列数 × 16 MiB；ring 映射每队列约 `3 × 32768` 字节，可忽略。8 队列约 128 MiB UMEM，启动日志会打印实际总量。

---

## 12. 失败矩阵

| 失败点 | 表现 | 代码行为 | 数据后果 |
| --- | --- | --- | --- |
| `device=any` | `NewXdpWire` 直接报错 | 降级 afpacket | 无影响 |
| `InterfaceByName` 失败 | 设备名不存在 | 降级 afpacket | 无影响 |
| `XDP_UMEM_REG` 失败 | 内核不支持 AF_XDP | 关 fd，降级 afpacket | 无影响 |
| ring 尺寸设置失败 | 超出内核上限 | 关 fd，降级 afpacket | 无影响 |
| `XDP_MMAP_OFFSETS` 失败 | 内核版本过旧 | 关 fd，降级 afpacket | 无影响 |
| `XDP_OPTIONS` 读取失败 | 内核不提供该只读选项 | 记日志，继续接收 | 无法判定 zero-copy / copy 模式 |
| `Bind` 失败 | 队列已被占用 / 驱动不支持 | 关 fd 与 ring 映射，降级 afpacket | 无影响 |
| 队列 i 创建失败 | 该队列 socket / ring 不可用 | 释放已建队列，降级 afpacket | 无影响 |
| `xsk_map.Put` 失败 | map 容量或内核拒绝 | 返回错误，重试其他挂载模式后降级 | 无影响 |
| 队列数被裁剪 | `queueCount` 小于网卡队列数或超过 64 | 只绑定前 N 个队列并打印被忽略区间 | 未绑定队列的流量不被采集 |
| `XDP_USE_NEED_WAKEUP` 不受支持 | 内核 < 5.4，bind 返回错误 | 去掉该标志重试 bind，打印警告 | 无影响（退化为无唤醒） |
| `poll` 失败 | 极少数内核错误 | 记日志并返回 `EAGAIN` | 由上层继续读取 |
| Native 挂载失败 | 驱动不支持 XDP | 试 Generic | 退化为 copy 模式 |
| 两种模式都失败 | 网卡/内核不支持 | `Close()` 后返回错误 | 降级 afpacket |
| 过滤编译失败 | 表达式非法 | 返回错误，上层 handler 失败重试 | 该会话无采集 |
| 重挂过滤失败 | 旧程序已卸载 | 返回错误 | 网卡无 XDP 程序，socket 收不到包 |
| Fill 环短暂耗尽 | 无描述符可用 | 读路径消费后立即补位 | 极端突发下可能丢包，但不会永久停收 |
| consumer 越界 | 未对 `ring.size` 取模 | 已取模 | 不再发生 |
| rxRing 为空 | 无包可读 | 回收 Completion、按需唤醒、`poll` 至多 `idlePollTimeout` | 返回 `EAGAIN`，空闲不再占满 CPU |

---

## 13. 关键不变量

1. **`desc.Addr` 永远是 UMEM 字节偏移，不是帧索引**。
2. **`freePool` 只存帧索引**，写 ring 时才乘 `umemFrameSize`；`freePool` 与 Fill 环写路径由 `poolMu` 串行化（读协程与消费方的 `Release` 会并发访问）。
3. **`Data` 是 UMEM 视图**，有效期到 `RawPacket.Release` 或下一次读取为止；帧在 `Release` 时才归还 Fill 环，跨帧保留必须复制。
4. **consumer 只在读完后推进**，且推进量为 1 个描述符。
5. **producer 写入必须用原子 store**，即使当前只有一个读者协程——另一端是内核。
6. **`Headroom=0`**：帧首字节即包数据起点，任何 headroom 需求都要改注册参数。
7. **卸载顺序固定为「停读协程 → 关合流通道 → link → objs → 逐队列 fd → 逐队列 munmap」**，否则会向已关闭的通道发送帧，或让内核向已解除映射的地址投递。
8. **重挂过滤前必须先清旧 link 与旧 objs**，否则重复挂载会失败；重挂后必须重新写入全部队列 fd。
9. **每个队列的 `xsk_map` 键与 `SockaddrXDP.QueueID` 必须一致**，且都被 `rx_queue_index` 选中。
10. **未命中过滤必须返回 `XDP_PASS`**，不能让未命中的流量被静默丢弃。
11. **ring 的四个字段按 `XDPRingOffset` 各自定位**，不得由 `Desc` 推导 producer / consumer / flags 的位置。
12. **每个 ring 用各自的区域页偏移 mmap**（RX / FILL / COMPLETION 不同），映射长度必须覆盖头部字段与整段描述符。
13. **唤醒只能走 `recvfrom(MSG_DONTWAIT)`**：FILL / RX 环属接收路径，`sendto` 仅用于 TX 环。
14. **带过滤的程序必须把队列号存到 `r10-68`**（cBPF 暂存槽位占用 `r10-4..r10-64`），再在重定向前取回为 map 键。
15. **每队列只有读协程碰自己的 ring**，`xdpWire` 只经合流通道跨队列交互，因此队列内部无需加锁。

## 14. 失败模式与降级

| 模式 | 现状 | 建议 |
| --- | --- | --- |
| 内核不支持 AF_XDP | 已降级到 afpacket | 保持 |
| 驱动不支持 Native | 已降级 Generic，再不行 afpacket | 保持 |
| 帧池耗尽 | 读路径消费后立即归还并补位 | 保持；突发场景看 `fill_ring_empty` 增量 |
| 过滤重挂失败 | 报错退出，由上层重试 | 重挂失败应保留旧程序 |
| 内核 < 5.4 不支持需要唤醒 | 去掉标志重试 bind，退化为无唤醒 | 保持；启动日志给出模式 |
| 空闲无流量 | 按 `idlePollTimeout` 阻塞在 `poll`，0 时忙轮询 | 保持；压测对照用 0 |
| 统计读取失败 | 该队列停止轮询并告警一次 | 保持；不再反复刷日志 |
| 网卡队列数多于绑定上限 | 只绑定前 64 个或 `queueCount` 个队列 | 由 P1-4 的后端矩阵探测在启动期提示，避免误判为「没流量」 |

---

## 15. 源码索引

| 主题 | 文件 |
| --- | --- |
| Ring 结构体与指针推进 | `internal/adapter/capture/wire/linux_xdp.go` 的 `afxdpRing` |
| 单队列资源与绑定 | 同上，`xdpQueue`、`newXdpQueue`、`setupUmem`、`setupSocket` |
| 队列数与容量解析 | 同上，`xdpQueueCounter`、`countRXQueues`、`resolveQueueCount` |
| 丢包统计轮询与命令行统计 | 同上，`startStatsPoller`、`pollStatistics`、`readStatistics`、`statsDelta`、`Stats` |
| socket 创建、ring 设置、mmap、bind | 同上，`setupAfxdpRing`、`newAfxdpRing`、`ringMmapLength` |
| 初始 Fill 填充 | 同上，`xdpQueue.fillInitialFrames` |
| 队列读协程与合流 | 同上，`xdpQueue.run`、`xdpWire.ZeroCopyReadPacketData` |
| 单包读取 | 同上，`xdpQueue.readOnce`、`readFrame` |
| 空闲等待与唤醒 | 同上，`xdpQueue.waitForData`、`wakeKernel`、`pollTimeoutMillis` |
| Completion 回收与补 Fill | 同上，`xdpQueue.processCompletions`、`refillFillRing` |
| 程序加载与挂载 | 同上，`loadAndAttachXdp`、`buildDefaultCollectionSpec` |
| 过滤热更新 | 同上，`SetBPFFilter` |
| 资源释放 | 同上，`xdpWire.Close`、`xdpQueue.close` |
| cBPF → eBPF 翻译 | `internal/adapter/capture/wire/linux_ebpf_asm.go` |
| 带过滤的 XDP 程序骨架 | 同上，`BuildXdpCollectionSpec` |
| Wire 接口与 `RawPacket` | `internal/adapter/capture/wire/base.go` |
| 消费循环与 `HasNext` 语义 | `internal/adapter/capture/capture.go` |
| 解密装饰器的 0..N 帧适配 | `internal/adapter/capture/wire/decrypt.go` |
| 整体方案与 JIT 设计 | `docs/curated/kernel/xdp_bpf_design.md` |
