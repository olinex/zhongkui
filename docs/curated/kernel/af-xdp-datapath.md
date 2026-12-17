# AF_XDP 数据通路与内存模型

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/adapter/capture/wire/linux_xdp.go`、`internal/adapter/capture/wire/linux_ebpf_asm.go`、`internal/adapter/capture/wire/base.go`、`internal/adapter/capture/dump.go`、`docs/curated/kernel/xdp_bpf_design.md`

面向：需要改动 XDP 后端、排查「XDP 模式抓不到包 / 抓到一部分就停」或评估吞吐上限的研发。
> 目标：读完能回答——UMEM 与四个 ring 在代码里如何被 mmap 与驱动、一个 descriptor 从空闲到被消费经过哪些状态、内核与用户态各自读写哪一端的指针、批处理与背压长什么样、出错时资源按什么顺序释放、当前实现的能力上限在哪。
> 说明：本文只讲内核/用户态的数据通路与内存细节。整体方案、cBPF → eBPF 翻译、过滤热更新的设计动机见 `docs/curated/kernel/xdp_bpf_design.md`，采集链路上下文见 `docs/curated/explanation/capture-pipeline.md`。

---

## 1. 结论摘要

1. **内存是进程内一块 16 MiB 的 Go slice**。`umemFrameSize = 4096`、`umemFrameCount = 4096`，注册给内核后由内核写入帧，用户态只读偏移。
2. **只注册三个 ring，没有 TX ring**。代码只 `setsockopt` 了 `XDP_RX_RING`、`XDP_UMEM_FILL_RING`、`XDP_UMEM_COMPLETION_RING`，容量都是 2048；这是纯接收设计，`XDP_TX_RING` 从未设置。
3. **ring 由 mmap 映射成 Go 切片**。`XDP_MMAP_OFFSETS` 给出各 ring 的 `desc` 偏移，`mmap` 后把前 8 字节解释为 producer/consumer 两个 `*uint32`，其后是 `[]unix.XDPDesc`。
4. **producer/consumer 命名与内核语义一致但不对称**：Fill 环用户写 producer（`enqueue`）、内核读；RX/Comp 环内核写 producer、用户读 consumer 后再 `release` 推进 consumer。
5. **读路径按 snaplen 复制并立即归还帧**。`ZeroCopyReadPacketData` 取 consumer、读 descriptor、把 UMEM 数据复制到独立缓冲、推进 consumer，并把帧索引追加回 `freePool` 后补 Fill；接口名沿用 `Wire` 契约，但 AF_XDP 路径以正确性优先，不再把 UMEM 切片直接交给上层。
6. **读路径是一次一包**。没有批量收割、没有向量化接口，每个包一次函数调用；ring 空时先处理 Completion 环再返回 `EAGAIN`。
7. **空环是忙轮询**。`EAGAIN` 在上层 `HasNext()` 里被视为可继续，`dumpOne` 因此立即再次读取，空闲时 CPU 占用为满核，代码里没有 `poll()` 或 `sendto` 唤醒。
8. **XDP 程序只做一件事**：把命中的包经 `xsk_map[key=0]` 重定向到本 socket，命中判定沿用 `bpf_redirect_map` 的返回值语义；未命中返回 `XDP_PASS` 交回内核协议栈。
9. **零拷贝模式在 bind 后可观测**。`XDP_OPTIONS` 以 `getsockopt` 读取（该选项只有读语义），启动日志按 `XDP_OPTIONS_ZEROCOPY` 位输出 zero-copy / copy 模式。
10. **帧回收由读路径负责**。RX 帧消费后立即追加回 `freePool` 并 `refillFillRing`；Completion 环仍保留给 TX 完成回收，但本项目不发包，实际不产生条目。

第 5 条与第 10 条共同保证接收不会在初始 Fill 环耗尽后静默停止；剩余边界见第 5 章与第 15 章。

---

## 2. 与整体方案的分工

| 主题 | 归属 |
| --- | --- |
| 为什么用 XDP、为什么在 Go 里编译过滤、cBPF 指令到 eBPF 的逐类翻译 | `docs/curated/kernel/xdp_bpf_design.md` |
| UMEM 布局、ring 结构与 mmap、descriptor 生命周期、批处理与背压、错误路径回收 | 本文 |
| 后端降级顺序（XDP → afpacket → libpcap）与采集协程职责 | `docs/curated/explanation/capture-pipeline.md` |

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
    producer *uint32        // 指向 mmap 内固定偏移
    consumer *uint32
    desc     []unix.XDPDesc // 紧随 producer/consumer 之后
    size     int
}
```

`setupAfxdpRing` 用 `XDP_MMAP_OFFSETS` 里对应 ring 的 `Desc` 偏移做起点，`mmap(descOff + 16*size)`，然后把起点解释为 producer、起点+4 为 consumer、起点+8 起为 `size` 个 16 字节描述符。注意 producer/consumer 位于**描述符数组之前**，而不是紧随其后。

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
  U->>U: 复制 umem[Addr .. Addr+min(Len,snaplen)] 到独立缓冲
  U->>R: release((idx+1) % size)
  U->>F: recycleFrame：帧索引回 freePool + refillFillRing
  K-->>C: 仅在 TX 完成后写入
```

图说明：上半段是「供帧」，下半段是「取包」。与 AF_XDP 的标准零拷贝用法不同，本实现读取后立即复制并把帧归还 Fill 环，因此 `Data` 不再指向 UMEM，调用方无需关心帧被内核复用的时机；代价是每包一次内存拷贝。Completion 环仍是 TX 的回收路径，但本项目不发包，实际不产生条目。

---

## 5. descriptor 生命周期

```mermaid
stateDiagram-v2
  [*] --> Free: setupUmem 初始化 freePool
  Free --> FillRing: fillInitialFrames / refillFillRing
  FillRing --> KernelOwned: 内核取走 desc 填包
  KernelOwned --> RxRing: 包就绪，写 RX desc 并推进 producer
  RxRing --> Consumed: 用户 dequeue + 复制 UMEM 数据
  Consumed --> Released: release((idx+1) % size) 推进 RX consumer
  Released --> Free: recycleFrame 帧索引回 freePool
  Free --> FillRing: refillFillRing 立即补位
  KernelOwned --> Completion: TX 完成后内核写 Completion（当前无 TX）
  Completion --> Free: processCompletions 换算帧索引
```

图说明：主干是一条闭合回路——内核从 Fill 取帧、把包写进 UMEM、在 RX 环给出描述符，用户复制数据后推进 consumer，并把帧索引还回 `freePool`、立即补进 Fill。Completion 环仍保留给 TX 完成回收，但本项目不发包，实际不产生条目。

代码层面的两个关键点：

- `ZeroCopyReadPacketData` 在复制数据后调用 `rxRing.release(idx+1)` 与 `recycleFrame(frameIdx)`，后者追加 `freePool` 并立即 `refillFillRing`。
- `afxdpRing.release` 对 `ring.size` 取模，consumer 不会在环容量处越界。

由此可推导的单会话上限：初始 Fill 环 2048 个描述符耗尽后，内核无法再向该 socket 投递任何包。这个推导是基于代码路径的静态结论，需要在目标内核与网卡上实测确认（见第 11 章）。

---

## 6. 单包读取时序

```mermaid
sequenceDiagram
  participant D as dumpOne
  participant W as xdpWire
  participant R as RX ring
  participant C as COMPLETION ring
  participant M as UMEM

  D->>W: ZeroCopyReadPacketData()
  alt rxRing == nil
    W-->>D: RawPacket{Err: EBADF}
  else dequeue 成功
    W->>R: load producer / consumer
    R-->>W: idx = consumer
    W->>R: desc = desc[idx]
    W->>M: data = umem[Addr .. Addr+pktLen]
    W->>R: release(idx+1)
    W-->>D: RawPacket{Data, CaptureInfo}
  else dequeue 失败（空环）
    W->>C: processCompletions()
    alt Completion 非空
      C-->>W: 帧索引列表
      W->>W: freePool 追加 + refillFillRing
    else Completion 为空
      W-->>W: 直接返回
    end
    W-->>D: RawPacket{Err: EAGAIN}
  end
```

三个与语义相关的细节：

1. **返回的 `Data` 是独立缓冲，不是 UMEM 切片**。读路径在归还帧之前把 `desc.Len`（按 snaplen 截断）复制到 `make([]byte, pktLen)`，因此帧可以立即回到 Fill 环，调用方也可以安全地延后使用该切片；代价是每包一次内存拷贝。
2. **时间戳是 `time.Now()`**。`XDPDesc` 只有 `Addr`/`Len`/`Options`，没有内核时间戳字段，因此 `CaptureInfo.Timestamp` 取的是用户态读到该帧的时刻，与真实收包时刻存在排队延迟。
3. **`CaptureLength` 与 `Length` 分离**。前者是切片长度（已按 snaplen 截断），后者是 `desc.Len` 原始帧长，pcap 读取方据此判断 `truncated`。

---

## 7. 批处理与背压

### 7.1 没有批处理

AF_XDP 的常规优化是「一次收割 N 个 descriptor、一次补 N 个 Fill」。当前实现是逐包接口，`ZeroCopyReadPacketData` 每次只出 1 帧（`DecryptWire` 装饰后可能因解密放大成 0..N，但那发生在更上层）。每包的固定开销是两次原子 load、一次原子 store、一次边界判断、一次按 snaplen 的内存拷贝，没有 syscall。

### 7.2 空环即忙轮询

`dumpOne` 的循环里，`ZeroCopyReadPacketData` 返回 `EAGAIN` 后判断的是 `HasNext()`：

| 错误 | `HasNext()` | 上层行为 |
| --- | --- | --- |
| `syscall.EAGAIN` | `true` | `continue`，立即再读 |
| `net.Error` 且 `Temporary()` | `true` | 立即再读 |
| 含 `timeout` 的错误 | `true` | 立即再读 |
| `io.EOF` / `EBADF` / `use of closed file` | `false` | 退出循环 |

因此空闲采集（BPF 后无流量）表现为一个满核自旋。代码没有 `poll()`、没有 `sendto(MSG_DONTWAIT)`、没有 `XDP_USE_NEED_WAKEUP`，也就没有「睡眠等待可读」的路径。

### 7.3 背压链

```mermaid
flowchart LR
  N["网卡 / NAPI"] -->|重定向| RX["RX ring 2048"]
  RX -->|逐包出队| D["dumpOne 写 .zkcn"]
  D -->|dumpChan 10| UP["FPutObject"]
  D -->|字节或包数超限| S["切分片"]
  RX -->|Fill 环无描述符| DROP["内核侧停止投递"]
```

背压完全依靠「用户态不再读 → RX 环满 → 内核停止重定向」。这期间被封的包在驱动层被丢弃，项目内没有任何计数：既没读 `XDP_STATISTICS`（`xsk_getsockopt` 的 rx_dropped / rx_ring_full），也没在 ring 满时打点。

---

## 8. XDP 程序与 socket 的配合

```mermaid
flowchart LR
  subgraph K["内核"]
    P["xdp_filter_prog<br/>类型 XDP · GPL"]
    M["xsk_map<br/>XSKMap · key u32 · value fd"]
    S["AF_XDP socket<br/>queue 0"]
  end
    P -->|"bpf_redirect_map(map, 0, 0)"| M
  M -->|fd| S
  C["config.Device"] --> A["AttachXDP(ifindex, flags)"]
  A --> P
```

绑定关系的建立顺序（`loadAndAttachXdp`）：

1. `LoadAndAssign` 把程序与 map 加载进内核，得到 `Program` 与 `Map` 句柄。
2. `xsk_map.Put(&queueID=0, &fd)` 把 socket 的文件描述符登记为队列 0 的重定向目标。
3. `link.AttachXDP{Program, Interface: ifindex, Flags}` 挂载；`NewXdpWire` 先试 `XDPDriverMode`，失败再试 `XDPGenericMode`。

约束与后果：

| 约束 | 后果 |
| --- | --- |
| socket 绑定 `QueueID=0`、`SharedUmemFD=0` | 只接网卡 0 号队列；多队列网卡其余队列的流量走不到该 socket |
| `xsk_map` `MaxEntries=64` | 结构上支持 64 个队列，实际只填了 1 个 |
| 命中即重定向，未命中 `XDP_PASS` | 未命中流量完全不受影响，仍走内核协议栈 |
| `device=any` 被拒 | XDP 需要具体 ifindex，不能监听「所有设备」 |
| 无 `XDP_TX_RING` | 程序只能重定向**进** socket，无法从 socket 发包 |

在无过滤（`buildDefaultCollectionSpec`）的分支里，程序对返回值做了保护：`bpf_redirect_map` 失败时把 R0 改成 `XDP_PASS`（2）。而在带过滤的分支（`BuildXdpCollectionSpec`）里，重定向失败会把负值直接当 XDP action 返回，被内核视为无效动作并丢包——这是一个行为差异，见第 11 章。

---

## 9. 零拷贝与 copy 模式

| 维度 | zero-copy（Native XDP） | copy（Generic XDP / SKB） |
| --- | --- | --- |
| 数据落点 | 网卡 DMA 直接写 UMEM | 内核先收进 skb，再复制进 UMEM |
| 需要驱动支持 | 是（`XDP_SETUP_XSK_POOL`） | 否 |
| 本实现是否感知 | 是（启动日志按 `XDP_OPTIONS_ZEROCOPY` 输出） | 是 |
| 单帧成本 | 一次 DMA + 用户态复制 | DMA + skb 分配 + 内存拷贝 + 用户态复制 |

`socket` bind 之后，`setupXdpSocket` 以 `getsockopt(XDP_OPTIONS)` 读取内核实际选定的模式：

- `XDP_OPTIONS` 是只读选项，`setsockopt` 会返回 `ENOPROTOOPT`，旧实现因此让整个 XDP 初始化失败并回退 afpacket；
- 现在读取成功后按 `XDP_OPTIONS_ZEROCOPY` 位记录 zero-copy / copy 模式，读取失败只记日志、不影响接收；
- 代码对两种模式都正确：它始终通过 UMEM 偏移复制数据，不依赖帧是否被 DMA 直写。

如需确认链路层面的实际模式，仍可结合 `ethtool -S` 的 `rx_xsk_*` 计数与启动日志交叉验证。

---

## 10. 热更新与资源回收

### 10.1 过滤热更新

`SetBPFFilter` 的路径：

1. `CompileBPFProgramJIT(expr)`：打开一个 libpcap 实时句柄（`any`、65536、混杂、`BlockForever`）只为调用 `CompileBPFFilter` 拿到 cBPF，再翻译成 eBPF。
2. 把新 spec 存进 `x.bpfSpec`。
3. 依次尝试 `XDPDriverMode` 与 `XDPGenericMode` 重新挂载。

`loadAndAttachXdp` 在加载前会先关掉旧 link 与旧 objs，这是「可重复调用」的前提，但也带来一个窗口：**旧程序已卸载、新程序尚未挂上**。若此时 `LoadAndAssign` 失败，网卡上就没有 XDP 程序，所有流量回到协议栈，socket 收不到任何包。

### 10.2 资源回收顺序

```mermaid
flowchart TD
  C["Close()"] --> L["xdpLink.Close()<br/>卸载 XDP 程序"]
  L --> O["objs.Close()<br/>释放 program 与 map"]
  O --> F["unix.Close(xskFd)<br/>关闭 socket"]
  F --> M["cleanupRings()<br/>Munmap fill / comp / rx"]
```

顺序是刻意的：先断挂载点，再释放程序与 map，最后关闭 socket 并解除映射。若先 `Munmap`，内核仍持有指向该内存的 UMEM 引用，后续投递会写入已解除映射的地址。

初始化失败路径的分级回滚同样值得记录（`setupXdpSocket`）：

| 失败点 | 已回滚的内容 |
| --- | --- |
| `Socket` 失败 | 无 |
| `XDP_UMEM_REG` / 三个 ring 尺寸设置失败 | `unix.Close(fd)` |
| `XDP_MMAP_OFFSETS` 失败 | `unix.Close(fd)` |
| Fill mmap 失败 | `unix.Close(fd)` |
| Comp mmap 失败 | `Munmap(fill)` + `Close(fd)` |
| RX mmap 失败 | `Munmap(fill)` + `Munmap(comp)` + `Close(fd)` |
| `Bind` 失败 | `unix.Close(fd)`，**未** `Munmap` 三个已映射的 ring |

最后一行是回滚不完整的地方：`NewXdpWire` 在 `setupXdpSocket` 返回错误时会调 `cleanupRings()` 补齐，因此实际泄漏被外层兜住；但 `setupXdpSocket` 自身不是自洽的，任何直接调用它的新代码都会泄漏映射。`XDP_OPTIONS` 读取失败只记日志，不再进入该回滚路径。

---

## 11. 性能参数

| 参数 | 当前值 | 影响 | 可调性 |
| --- | --- | --- | --- |
| `umemFrameSize` | 4096 | 支持最大帧长；小于 jumbo frame 时大帧被截断/丢弃 | 编译期常量 |
| `umemFrameCount` | 4096 | UMEM 总量 16 MiB，决定在途帧上限 | 编译期常量 |
| `rxRingSize` | 2048 | 内核可积压的待读描述符数 | 编译期常量 |
| `fillRingSize` | 2048 | 在途可投递帧数；帧消费后立即补位，不再构成单会话上限 | 编译期常量 |
| `compRingSize` | 2048 | TX 完成回收容量（当前路径用不到） | 编译期常量 |
| `Snaplen` | 来自 `config.SnapLen` | 每帧实际读取的字节数 | 平台下发 |
| 每次读取的 syscall 数 | 0 | 读路径全用户态 | — |
| 每包内存拷贝 | 1 次（UMEM → 独立缓冲） | 换取帧可立即回收与数据生命周期安全 | 需改接口才能去掉 |
| 空闲 CPU | 满核（忙轮询） | 无流量时仍占满一个核 | 需改代码 |

内存占用估算：UMEM 16 MiB + 三个 ring 映射各 `32768` 字节（`2048 × 16`）+ 描述符切片头。ring 部分可忽略，UMEM 是大头。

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
| `Bind` 失败 | 队列已被占用 / 驱动不支持 | 关 fd，降级 afpacket | 无影响 |
| Native 挂载失败 | 驱动不支持 XDP | 试 Generic | 退化为 copy 模式 |
| 两种模式都失败 | 网卡/内核不支持 | `Close()` 后返回错误 | 降级 afpacket |
| 过滤编译失败 | 表达式非法 | 返回错误，上层 handler 失败重试 | 该会话无采集 |
| 重挂过滤失败 | 旧程序已卸载 | 返回错误 | 网卡无 XDP 程序，socket 收不到包 |
| Fill 环短暂耗尽 | 无描述符可用 | 读路径消费后立即补位 | 极端突发下可能丢包，但不会永久停收 |
| consumer 越界 | 旧实现未取模 | 已对 `ring.size` 取模 | 不再发生 |
| rxRing 为空且 Completion 为空 | `EAGAIN` + 忙轮询 | `HasNext()` 返回 true | CPU 空转 |

---

## 13. 关键不变量

1. **`desc.Addr` 永远是 UMEM 字节偏移，不是帧索引**。
2. **`freePool` 只存帧索引**，写 ring 时才乘 `umemFrameSize`。
3. **`Data` 是独立缓冲**，不再指向 UMEM；帧在返回前已归还 Fill 环，调用方无需关心复用时机。
4. **consumer 只在读完后推进**，且推进量为 1 个描述符。
5. **producer 写入必须用原子 store**，即使当前只有一个读者协程——另一端是内核。
6. **`Headroom=0`**：帧首字节即包数据起点，任何 headroom 需求都要改注册参数。
7. **卸载顺序固定为 link → objs → fd → munmap**。
8. **重挂过滤前必须先清旧 link 与旧 objs**，否则重复挂载会失败。
9. **`xsk_map` 的 key 与 `SockaddrXDP.QueueID` 必须一致**，当前都是 0。
10. **未命中过滤必须返回 `XDP_PASS`**，不能让未命中的流量被静默丢弃。

## 14. 失败模式与降级

| 模式 | 现状 | 建议 |
| --- | --- | --- |
| 内核不支持 AF_XDP | 已降级到 afpacket | 保持 |
| 驱动不支持 Native | 已降级 Generic，再不行 afpacket | 保持 |
| 帧池耗尽 | 读路径消费后立即归还并补位 | 保持；突发场景可观测 Fill 环积压 |
| 过滤重挂失败 | 报错退出，由上层重试 | 重挂失败应保留旧程序 |
| 空闲忙轮询 | 满核自旋 | 引入 poll/wakeup 或自适应退避 |

---

## 15. 已知不足与改进建议

本轮已修复：RX 帧消费后立即归还 Fill 环、`release` 对 ring 容量取模、`XDP_OPTIONS` 改为 bind 后 `getsockopt` 读取。以下保留仍存在的边界。

### 15.1 忙轮询无唤醒

现象：没有 `poll()`、没有 `sendto(MSG_DONTWAIT)`、没设 `XDP_USE_NEED_WAKEUP`。
原因：读路径按「一直有包」假设实现。
影响：一旦 socket 因环空被内核停队，用户态只能靠忙轮询撞上后续 NAPI；在高突发场景下会放大延迟与丢包，空闲时还会占满一个核。
建议：引入 `XDP_USE_NEED_WAKEUP` 并在补 Fill 后按需 `sendto` 唤醒，空闲时用 `poll()` 阻塞；同时把忙轮询改为可配置。

### 15.2 单队列绑定

现象：只绑定 `QueueID=0`。
原因：未做多队列 fan-out。
影响：多队列网卡上只能看到 1/N 的流量。
建议：按 RSS 队列数各建一个 socket 与 `xsk_map` 条目（map 已支持 64 项），由多个读协程分别消费。

### 15.3 时间戳取自用户态

现象：`Timestamp` 取 `time.Now()`，`Options` 字段被忽略。
原因：`XDPDesc` 不含内核时间戳，需要按 `XDP_USE_SG` 之外的扩展方案另取。
影响：pcap 中的时间戳包含用户态排队延迟，在高负载下会出现「时间戳挤在一起」。
建议：至少在文档与排障手册里明确该偏差；若对时序敏感，可考虑保留 AF_PACKET 路径做时序基准对照。

### 15.4 常量不可配置

现象：UMEM 帧数、三个 ring 尺寸都是编译期常量。
原因：未做参数化。
影响：小内存机器与高吞吐机器只能用同一套尺寸。
建议：改为由 `capture` 配置下发，并对「ring 容量必须是 2 的幂」做启动期校验。

### 15.5 每包一次内存拷贝

现象：`ZeroCopyReadPacketData` 为把帧立即归还 Fill 环，先把 UMEM 数据复制到独立缓冲。
原因：`Wire` 接口只返回 `*RawPacket`，没有「消费完毕」回调，无法在不复制的前提下安全归还帧。
影响：高吞吐场景多一次内存拷贝；接口名仍保留 `ZeroCopy`，容易让调用方误以为返回的是 UMEM 视图。
建议：若后续要恢复零拷贝，可把接口扩展为 `ReadBatch` + 显式 `Release`，由 `dump` 在 `WritePacket` 之后归还，并同步更新 `DecryptWire` 的队列与克隆路径。

---

## 16. 源码索引

| 主题 | 文件 |
| --- | --- |
| Ring 结构体与指针推进 | `internal/adapter/capture/wire/linux_xdp.go` 的 `afxdpRing` |
| UMEM 分配与注册 | 同上，`setupUmem` |
| socket 创建、ring 设置、mmap、bind | 同上，`setupXdpSocket`、`setupAfxdpRing` |
| 初始 Fill 填充 | 同上，`fillInitialFrames` |
| 逐包读取 | 同上，`ZeroCopyReadPacketData` |
| Completion 回收与补 Fill | 同上，`processCompletions`、`refillFillRing` |
| 程序加载与挂载 | 同上，`loadAndAttachXdp`、`buildDefaultCollectionSpec` |
| 过滤热更新 | 同上，`SetBPFFilter` |
| 资源释放 | 同上，`Close`、`cleanupRings` |
| cBPF → eBPF 翻译 | `internal/adapter/capture/wire/linux_ebpf_asm.go` |
| 带过滤的 XDP 程序骨架 | 同上，`BuildXdpCollectionSpec` |
| Wire 接口与 `RawPacket` | `internal/adapter/capture/wire/base.go` |
| 消费循环与 `HasNext` 语义 | `internal/adapter/capture/dump.go` |
| 解密装饰器的 0..N 帧适配 | `internal/adapter/capture/wire/decrypt.go` |
| 整体方案与 JIT 设计 | `docs/curated/kernel/xdp_bpf_design.md` |
