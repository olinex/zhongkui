# 明文 HTTP/2 采集与建模

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/domain/network/detectors/h2.go`、`internal/models/network/http2.go`、`internal/domain/network/tcp/reassembler.go`、`internal/migrations/raw/001_init.sql`、`internal/adapter/http/views/traffic/traffic_http2_transport.go`、`internal/adapter/capture/capture.go`、`internal/adapter/capture/config.go`、`internal/adapter/capture/decrypt/keylog.go`、`internal/adapter/capture/decrypt/suite.go`、`deploys/helm/zhongkui/templates/daemonset-capture.yaml`

本页说明平台如何采集与建模明文 HTTP/2（h2c），包括明文来源、实际覆盖范围、解析链路、丢弃策略、落库模型、资源上限与对外入口。字段级的完整定义由生成参考页维护，本页只解释为什么这样设计。

面向：需要排查「h2 行为什么没有 / 为什么降级」的研发与安全运营，以及要扩展 h2 解析、或评估某类链路是否在覆盖范围内的架构读者。

> 目标：读完能回答——哪些部署形态才会产生 h2 行、一条连接如何被解析成多条流、哪些情况会降级或丢弃、单行落库了哪些字段、资源上限与未完成响应的语义是什么。
> 说明：本页只解释为什么这样设计；指纹与探测器优先级见 `docs/curated/explanation/network-detection.md`，采集来源与 keylog 解密见 `docs/curated/explanation/capture-pipeline.md`，查询与保留策略见 `docs/curated/explanation/traffic-data-and-query.md`。

## 结论摘要

1. **后端只处理明文**。h2 行只可能来自 h2c 明文，或采集侧 keylog 解密成功后的明文报文；TLS 握手元数据（SNI/ALPN/证书/JA3）不解析、不建模。
2. **覆盖范围由部署形态决定**。nginx 默认 HTTP/1.1 回源时 h2 表长期接近零是预期行为；收益集中在服务网格、gRPC 与显式 h2c 上游，以及 keylog 覆盖完整的 TLS 链路。
3. **两个入口**：prior-knowledge 连接前言与 `Upgrade: h2c` + `101 Switching Protocols`；后者只有确认 101 才接管，非 101 完整回退 HTTP/1 且不消费字节。
4. **连接级探测器**一次提取产出 0..N 条已完成流，未收口的流留在会话里等后续帧；乱序重组、LRU 与消息间隔超时全部复用现有 `Router` / `Reassembler`。
5. **四层解析职责独立**：入口识别 → 帧层 → HPACK → 流表状态机，最后成形为伪头映射、URL 重建、trailers 与 `file_ext`。
6. **降级是确定的**：HPACK 或帧结构非法时，已完成流照常产出，之后不再产出新行，并累加 `tcp.h2.parse_errors`。
7. **未解密 TLS 记录流按策略丢弃**，不产生业务行，计 `tcp.flows.discarded`（`reason="encrypted"`）；该判定排在所有明文探测器之后，避免误伤明文。
8. **独立表 `http2_transports`，一条流一行**；连接级字段冗余到行上，单行详情无需回查。头/尾以「有序数组 JSON」整块加密落库，`settings` 不含凭据可明文。
9. **资源有界**：单方向正文 8 MiB、单连接并发未完成流 256、帧长默认 16384（随 `SETTINGS_MAX_FRAME_SIZE` 调整）。
10. **未完成响应必须产出**：空闲超时、TCP 流结束、解析降级三种情况提前收口，语义固定为 `rsp_status_code=0`、`timing_valid=false`。
11. **协议进入 API 身份**：API 树在段节点与方法节点之间插入协议节点，h1/h2 不共用同一个 API 节点、不跨协议回退。

---

## 1. 前提：后端处理明文，采集侧提供明文报文

后端应用层检测器只处理明文，不生成 TLS 握手元数据字段（版本、Cipher、证书、SNI、ALPN、JA3 等）。进入后端的 h2c 报文有两类采集来源：

- **TLS 终结侧采集**：在 nginx/Envoy 等终结者卸载 TLS 之后、回源到上游应用的回环或容器内网链路上抓包。采用这种方式时，采集点位于「终结者 → 上游」路径，可见协议由终结者的回源配置决定。
- **采集侧 keylog 解密**：启用 `capture.decrypt` 后，decrypt 子包使用采集机本地 NSS keylog 解密命中密钥的 TLS 流。解密在 wire 层完成：`wire.DecryptWire` 装饰器把应用数据重写为明文 TCP 报文后逐帧交给 dump，dump 无感知地写出这些明文帧。

启用采集侧解密时，无法解密的 TLS 流在采集侧直接丢弃、不上传；未启用解密时，到达后端的 TLS 记录流由 `encrypted` 检测器识别并按策略丢弃，不产生业务行。

### 采集侧 TLS 解密前置条件

在目标采集机上依次完成以下操作。仅打开 `capture.decrypt.enabled` 或仅创建 keylog 文件都不足以开始解密。

#### 1. 确认采集器 `snapLen` 能覆盖实际帧长

解密要求每个承载 TCP 载荷的数据包保留完整内容，否则跨段重组出的 TLS 记录不完整。`snapLen` 应不小于采集网卡上实际出现的最大帧长：

- 标准 MTU 1500 的以太网帧（含 VLAN 标签）通常不超过约 1522 字节，管理端默认的 `1600` 已经足够，无需为解密单独调整。
- 使用 jumbo frame、loopback、Linux SLL 或其他大帧链路时，按实际最大帧长在管理端「捕获长度」中调大；前端允许的上限 `65535` 覆盖 IPv4 单包上限。

解密器逐包检查 `CaptureLength < Length`：等待密钥阶段遇到截断会把该流按原始报文透传，已进入解密的流会标记为 `broken` 并停止输出，不会把残缺记录混入明文结果。开启解密后，`wire.DecryptWire` 装饰器会让写出的 pcap 文件头 snapLen 至少为 `65535`，因为一条解密记录的明文可能大于采集网卡的截断长度；该文件头调整只影响读取方对合成帧的解释，不改变实际采集的抓包长度。

#### 2. 部署 NSS keylog 并配置采集进程读取

在产生目标 TLS 连接的客户端或服务端配置 `SSLKEYLOGFILE=/var/lib/zhongkui/sslkeylog.log`，使其把 NSS keylog 追加到采集机本地文件；采集进程只需要读取该文件。先确保目录和文件存在，并收紧权限：

```bash
sudo mkdir -p /var/lib/zhongkui
sudo touch /var/lib/zhongkui/sslkeylog.log
sudo chmod 0600 /var/lib/zhongkui/sslkeylog.log
```

`0600` 适用于写入进程与采集进程属于同一运行身份的部署；采集进程以其他用户运行时，应调整属主，或用共享组与 `0640`、ACL 等方式保证其可读，同时避免向无关用户暴露密钥。

在采集进程配置中设置：

```toml
[capture.decrypt]
enabled = true
keylogFile = "/var/lib/zhongkui/sslkeylog.log"
```

建议使用绝对路径；相对路径按采集进程工作目录解析。修改配置后重启采集进程使开关和路径生效。解密启用时，keylog 文件不存在、不可读或没有任何受支持的有效条目会导致采集启动失败；空文件、只有注释/未知标签或坏行都不满足启动条件，因此应先让目标进程写入有效密钥。运行期追加的密钥会按文件变化自动增量加载，无需为每条新密钥重启采集；完整配置项见[配置参考](../../generated/reference/config.md)。

写入侧轮转或裁剪 keylog 时（logrotate 的 create/copytruncate、只保留最近若干行等），采集端会识别已读区间被改写并改为合并式重读，已加载的密钥不会因裁剪而丢失；若还需要补读截断前尚未读取的尾部，可配置 `keylogArchiveGlob` 指向归档文件（如 `/var/lib/zhongkui/sslkeylog.log.*`），并用 `keylogArchiveMaxFiles`、`keylogArchiveMaxBytes` 限制单次回读的归档数量与单文件读取上限。

#### 3. 确认协议、套件与等待行为符合目标流量

keylog 支持以下标签，均以 ClientHello 的 `client_random` 为索引：

- TLS1.2：`CLIENT_RANDOM`。
- TLS1.3：`CLIENT_HANDSHAKE_TRAFFIC_SECRET`、`SERVER_HANDSHAKE_TRAFFIC_SECRET`、`CLIENT_TRAFFIC_SECRET_0`、`SERVER_TRAFFIC_SECRET_0`；同一连接需要具备握手与应用数据阶段所需的密钥。

TLS1.2 已登记 ECDHE / DHE / RSA / 静态 ECDH / PSK 系列的 AES-GCM、AES-CBC、AES-CCM 与 ChaCha20-Poly1305 套件；TLS1.3 支持 AES-128-GCM、AES-256-GCM、ChaCha20-Poly1305 与 AES-CCM 系列。完整套件清单以 `internal/adapter/capture/decrypt/suite.go` 的注册表为准。TLS1.0/1.1、DTLS、QUIC、0-RTT 和 TLS1.3 KeyUpdate 不在支持范围。

已确认是 TLS 但无法解密的流在采集侧直接丢弃，不再上传：未命中密钥、等待超过 `keyWaitTimeout`（默认 `10s`）、单流缓冲超过 `maxPendingBytes`、握手畸形或版本/套件不受支持都属于这一类。丢弃只保留此前已经放行的 SYN/SYN-ACK，原始密文不会写入 pcap；统计以 `dropped` 与 `droppedBytes` 观测。只有握手完整、密钥匹配、记录完整且认证通过的流才会进入明文输出。

#### 4. Helm / Kubernetes 自行提供文件与挂载

当前 Chart 的 capture DaemonSet 只渲染固定的 `[capture.decrypt]` 配置，`values.yaml` 没有 `capture.decrypt`、`capture.extraVolumes` 或 `capture.extraVolumeMounts` 字段。不能通过添加这些 values 完成开启或挂载；需要自定义 DaemonSet/Chart 模板，或使用 post-render、Kustomize 等补丁，同时完成配置覆盖和卷挂载。

以下片段只列出需要合并的新增项，不是完整 DaemonSet；容器名必须保持为 `capture`：

```yaml
spec:
  template:
    spec:
      containers:
        - name: capture
          env:
            - name: ZKI_CAPTURE_DECRYPT_ENABLED
              value: "true"
            - name: ZKI_CAPTURE_DECRYPT_KEYLOGFILE
              value: /var/lib/zhongkui/sslkeylog.log
          volumeMounts:
            - name: tls-keylog
              mountPath: /var/lib/zhongkui/sslkeylog.log
              readOnly: true
      volumes:
        - name: tls-keylog
          hostPath:
            path: /var/lib/zhongkui/sslkeylog.log
            type: File
```

使用 `hostPath` 时，目标节点必须预先存在该文件，且目标 TLS 进程与采集 Pod 应位于同一节点；其他需要写入 keylog 的业务容器还要自行把同一文件以可写方式挂载进业务容器。DaemonSet 覆盖的每个节点都要满足这些条件，否则文件无法挂载，或在 keylog 缺少有效条目时导致采集启动失败；应先在自定义模板中用 `nodeSelector`/`affinity` 把解密采集限定到已就绪节点，或逐节点预置有效 keylog 后再扩大范围。若密钥由外部流程同步到 Secret，可将 `hostPath` 卷替换为 `secret` 卷，并把 Secret 中的 `sslkeylog.log` 挂到与 `ZKI_CAPTURE_DECRYPT_KEYLOGFILE` 相同的路径；同时按采集容器的运行 UID/GID 设置 Secret 文件权限。Secret 适合外部同步的密钥材料，节点上由 TLS 进程持续追加的场景应使用可写的 hostPath 或共享存储，采集容器只保留只读挂载。

#### 5. 验证与数据取舍

让目标客户端新建 TLS 连接并产生请求，观察采集日志中的 `decrypt:` 统计（含 `dropped`/`droppedBytes`）以及后端对应的 HTTP/1.1 或 HTTP/2 业务行。解密成功的流以合成的明文 TCP 报文写入 pcap 并上传，原始密文报文不保留，因此该方式不提供解密成功流的密文取证副本；无法解密的 TLS 流在采集侧直接丢弃，不会出现在 pcap 中。

## 2. 实际覆盖范围：pcap 中的明文 h2c

TLS 终结侧回源链路的协议版本由终结者的回源配置决定；采集侧解密后的 h2 报文承载原 TLS 连接中的应用数据：

| 链路 | 进入后端的报文 | 平台是否可见 |
| --- | --- | --- |
| nginx 默认回源（`proxy_http_version` 未改为 2） | HTTP/1.1 明文 | 由现有 h1 检测器解析 |
| Envoy `http2_protocol_options` / 服务网格 sidecar 的 h2c 回源 | HTTP/2（h2c）明文 | 由 h2 检测器解析 |
| gRPC 服务（`/package.Service/Method` 路径）的 h2c 链路 | HTTP/2（h2c）明文 | 由 h2 检测器解析 |
| 显式 h2c 上游（`grpc_pass`、h2c 监听） | HTTP/2（h2c）明文 | 由 h2 检测器解析 |
| HTTP/1.1 `Upgrade: h2c` 升级（`101 Switching Protocols`） | HTTP/2（h2c）明文 | 由 h2 检测器接管，升级请求成为 stream 1 |
| 采集侧 keylog 命中的 TLS h2 连接 | 解密后的 HTTP/2（h2c）报文 | 由 h2 检测器解析 |
| 采集侧无法解密的 TLS h2 连接（未命中密钥/超时/不支持） | 采集侧直接丢弃，不上传 | 不可见，仅以 `dropped` 统计 |
| 未启用采集侧解密时上传的 TLS h2 连接 | TLS 记录流 | 由后端按加密流策略丢弃 |

因此上线后的预期收益需要同时考虑 h2c 上游占比，以及 TLS 流量的 keylog 覆盖与解密成功率。nginx 默认回源为 HTTP/1.1 的部署里，h2 表的行数可能长期接近于零，这是预期行为而非故障；灰度时应优先在启用 h2c 回源的服务网格与 gRPC 链路，或 keylog 完整覆盖的 TLS h2 链路上验证。

采集侧支持两种 h2c 入口：**prior-knowledge 前言**（连接建立后直接发送 `PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n`）与 **HTTP/1.1 `Upgrade: h2c` 升级**。升级路径要求请求同时带有 `Connection: Upgrade` 与 `Upgrade: h2c`；升级请求映射为 stream 1，只有服务端返回 `101 Switching Protocols` 后才切换为 h2 解析。非 101 响应回退给 HTTP/1 探测器且不消费任何字节；`101` 尚未到达时等待后续数据。带 chunked 请求体的升级请求不支持在升级路径内解析，按 HTTP/1 处理。

## 3. 解析链路

一条 h2c 连接按以下顺序被解析，各层职责独立：

1. **入口识别**：prior-knowledge 连接以 24 字节连接前言判定，前言被拆在多个 TCP 段时判定为「数据不足」并等待后续数据；HTTP/1.1 升级连接以升级请求 + `101 Switching Protocols` 判定，升级请求成为 stream 1，`Host` 映射为 `:authority`，`Connection` / `Upgrade` / `HTTP2-Settings` 等连接级头不进入有序头。
2. **帧层**：9 字节帧头（`Length(24)/Type(8)/Flags(8)/R+StreamID(31)`），覆盖 `DATA`、`HEADERS`、`PRIORITY`、`RST_STREAM`、`SETTINGS`、`PUSH_PROMISE`、`PING`、`GOAWAY`、`WINDOW_UPDATE`、`CONTINUATION`，未知类型只计数；帧头与载荷可跨 TCP 段续接。
3. **HPACK**：两个方向各自维护一套动态表，支持 `HEADERS`+`CONTINUATION` 拼接、Huffman 解码与动态表尺寸更新；头/尾保留到达顺序与同名重复项。
4. **流表状态机**：`HEADERS` 建流、`DATA` 追加正文、`END_STREAM` 收口、`RST_STREAM` 标记异常、`PUSH_PROMISE` 记录父子关系；同一连接上的多条流互不阻塞，`stream_id` 正确且不串流。
5. **流级成形**：伪头映射（`:method`/`:scheme`/`:authority`/`:path`）、URL 重建、trailers 归集与 `file_ext` 推导。

解析器是**连接级探测器**：一次提取可产出 0..N 条已完成流，本次未收口的流留在会话里等待后续帧。TCP 乱序重组、LRU 淘汰、缓冲记账与「消息间隔超时」判定全部复用现有 `Router`/`Reassembler`，长连接（分钟级、数百条流）不会因为消息间隔被中断。

HPACK 解码失败或帧结构非法时，整条连接被标记为降级：已完成的流照常产出，之后不再产出新行，并累加 `tcp.h2.parse_errors`。

## 4. 后端对未解密 TLS 流的丢弃策略与指标

采集侧启用解密后，无法解密的 TLS 流已在采集侧丢弃，不会到达后端。本节描述的是**未启用采集侧解密**时到达后端的 TLS 记录流：

首字节匹配 TLS 记录头（`0x14..0x17` + `0x03` + `0x00..0x04`）的 TCP 流被判为未解密 TLS 记录流，行为固定为：

- 不产出任何 `http_transports` 或 `http2_transports` 行；
- 提前终止该流的重组与缓冲，不再等待空闲超时；
- 以 `tcp.flows.discarded` 计数，属性 `tcp.discard.reason="encrypted"`（原因标签即命中协议名）；
- 日志为 debug 级，不视为故障。

该判定排在所有明文协议之后，只有明文检测器都不命中时才生效，避免误伤明文流；以 `GET / HTTP/1.1` 开始的明文流优先由 HTTP/1.x 检测器处理。

## 5. 落库模型 `http2_transports`

h2 使用独立表，一条流一行，连接级字段冗余到行上，使单行详情无需回查即可展示五元组。字段分组如下：

| 分组 | 主要内容 |
| --- | --- |
| 元信息 | `id`、`tenant`、`capture`、`version`、`session_id`、`trace_id`、`timestamp`、`created_at` |
| 连接 | `client_ip`/`port`/`isn`、`server_ip`/`port`/`isn`、`ip_version`、`tcp_stream_id` |
| 流 | `stream_id`、`parent_stream_id`、`is_push`、`weight`、`exclusive`、`req_end_stream`、`rsp_end_stream`、`rst_error_code`、`goaway_*` |
| 请求 | `method`、`scheme`、`authority`、`path`、`url`、`queries`、`file_ext`、`req_headers`、`req_trailers`、`req_body*` |
| 响应 | `rsp_status_code`、`rsp_headers`、`rsp_trailers`、`rsp_body*` |
| 时序 | `req_start`/`req_end`、`rsp_start`/`rsp_end`、`req_duration_ms`、`rsp_duration_ms`、`ttfb_ms`、`duration_ms`、`timing_valid` |
| 帧统计 | `frame_count`、`data_frame_count`、`header_block_count`、`client_settings`、`server_settings` |
| API 与指纹 | `api_id`、`api`、`api_confidence`、`api_batch`、`fp_tcp_*` |
| 标签 | `tags` |

与 h1 的 `http_transports` 相比，有两处结构性差异：

- **头/尾字段以有序 JSON 存储并整块加密**。h2 的头是任意键且同名可重复，h1 的「一列一个头」宽表范式不成立；同时 h2 无法像 h1 那样把 `Authorization`/`Cookie` 拆成独立加密列，若按明文 JSON 落库会造成安全回退，因此 `req_headers`、`rsp_headers`、`req_trailers`、`rsp_trailers` 统一为「`[名称, 取值]` 的有序数组」JSON 后整体加密。`client_settings`/`server_settings` 是不含凭据的明文 JSON。
- **时序以帧级捕获时间为准**。四个时间戳取该方向首帧首字节与末帧末字节所在 TCP 包的捕获时间，耗时字段由它们推导，口径与 h1 一致；因此表内没有 `http_version` 与 `stream_index` 列。

正文复用既有 S3 内容寻址存储与租户前缀约定，不新增明文落库路径。表约束与 `http_transports` 对齐：`ORDER BY (timestamp, tenant, client_port, server_port, ip_version, client_ip, server_ip)`、`PARTITION BY toStartOfHour(created_at)`、TTL 180 天；`id`、`client_ip`、`server_ip`、`authority`、`path`、`tcp_stream_id` 建 `bloom_filter` 索引，`method`、`rsp_status_code` 建 `set(N)` 索引。

h2 行与 h1 行经过同一条后续处理链：`apiStage` 回填 `api_id`/`api`/`api_confidence`/`api_batch`，标签引擎按注册的 h2 目标模型写入 `tags`，`http2_transports_2_tag_summings_mv` 把结果聚合到 `tag_summings`（含 `api` 维度的 `method + ' ' + api` 展开）。h2 行与 h1 一样携带 HTTP 指纹与设备类别：由有序头块重建等价 h1 的请求/响应头字节（头名按 HTTP/1.1 规范大小写规范化、`:authority` 映射为 `Host`）后复用 h1 的分析口径，`fp_device_guess` 取值来自枚举类 `deviceCategory`。

参考：[network 模型参考](../../generated/reference/internal/models/network.md)、[`http2_transports` 表参考](../../generated/reference/schema/network/http2_transports.md)

## 6. 资源上限

解析器对单连接设置有界资源，超限行为是确定的，不会无限增长内存：

- **单流单方向正文上限 8 MiB**：超限后保留前 8 MiB 前缀、`*_body_truncated=true`，后续字节只继续累计真实长度，`*_body_length` 仍为真实长度，其余字段正常落库；S3 客户端缺失导致未上传时另标 `*_body_skipped=true`。
- **单连接并发未完成流上限 256**：超限的新流被拒绝，记录 `rst_error_code=REFUSED_STREAM` 且不产出，已在解析中的流不受阻塞；被拒绝的累计数量由会话报告，经重组器差分导出为 `tcp.h2.refused_streams`。
- 帧长度上限默认 16384，收到对端 `SETTINGS_MAX_FRAME_SIZE` 后按声明调整；超过上限的帧使整条连接降级。
- HPACK 动态表尺寸随对端 `SETTINGS_HEADER_TABLE_SIZE` 调整。

## 7. 未完成响应的处理（无响应产出）

只收到请求、响应永不结束的流不能永久留在连接里，否则请求侧的 URL、头与正文全部丢失。解析器在三种情况下把这类流「提前收口」并产出：

- **单流空闲超时**：连接内某条流超过 `IdleTimeout`（取自重组器的 `noticeTimeout`，默认 30s）没有任何帧，即使连接上其他流仍在活动，也会单独产出该流；
- **TCP 流结束**：重组器信号通道关闭（正常收尾或空闲回收）时统一冲刷全部未收口流；
- **解析降级**：HPACK 或帧结构非法时，先把已解析出请求头的未收口流冲刷产出，再结束该连接的解析。

无响应行的语义是固定的：`rsp_status_code=0`、`rsp_end_stream=false`、`timing_valid=false`；请求侧的 method/path/authority/头/正文照常落库，因此「请求能看到、响应看不到」是可区分且可检索的。强制关闭（ctx 取消）路径不冲刷，因为此时下游已经停止消费，避免向已关闭的通道投递。冲刷量以 `tcp.h2.streams_flushed{reason="idle"|"eof"|"degraded"}` 观测。

## 8. API 与前端入口

只读接口与 h1 对齐：

- `POST /api/v1/traffic/http2-transport/list`
- `POST /api/v1/traffic/http2-transport/detail`

两者强制 `created_at` 时间范围、租户隔离、`fields` 投影白名单与可选排序/过滤；加密字段以密文返回，S3 字段返回对象键；`OPTIONS` 暴露可过滤/可排序字段与字段类型，头/尾字段声明为 `kind=crypto`（经全局明文查看接口解密后按 JSON 展示），`settings` 声明为 `kind=json`。权限点随路由自动生成（`traffic.http2.list` / `traffic.http2.detail`）。

前端在流量页面新增 `http2-transport` 类型：导航项、权限点、中英文案、列表列与详情字段，复用现有 `SearchTable` 与明文查看/详情对话框；头字段解密后以 JSON 渲染。维度、指纹与标签统计接口接受可选的 `protocol` 参数：未指定时同时覆盖 h1 与 h2 两个传输模型，指定时按协议过滤；设备指纹页按客户端/服务端维度展示，并对同一签名按协议分列。管理端「流量审计 → API 聚合」提供 API 元信息列表（含汇总卡片与标签统计）与 API 树两个视图，元信息同样按协议分列，不做 h1/h2 合并。

参考：[`POST /api/v1/traffic/http2-transport/list`](../../generated/reference/api/traffic/post-traffic-http2-transport-list.md)、[`POST /api/v1/traffic/http2-transport/detail`](../../generated/reference/api/traffic/post-traffic-http2-transport-detail.md)

## 9. API 树协议层与枚举同步

协议被纳入 API 身份，而不是 h1/h2 共用同一个 API 节点：

- API 树在「段节点 → 方法节点」之间插入协议节点 `N_PROTOCOL`（`V_FIX`，Key 取 `http1` / `http2`），常量顺序与树层级一致；协议子树不存在即视为未识别，不跨协议回退。
- `api` 模板串保持「主机 + 路径模板」语义，拼接时跳过协议节点，不出现 `http1`/`http2` 字样。
- `http_api_meta` 与 PG head/staging 增加 `protocol` 列，排序键与唯一性按 `(protocol, api, method, status_codes)` 组织，同路径双协议产出两条元信息且 `hits`/`status_codes` 不混合。
- API 树 Learner 在同一学习窗口内同时消费 `http_transports` 与 `http2_transports`，使 h2 的 `:path`（含 gRPC `/package.Service/Method`）进入同一棵树。
- 节点类型与值类型的取值空间只存在于后端 `internal/pkg/enum` 注册表：`internal/domain/apitree/http/enum.go` 注册 `apiNodeType`（含 `protocol`）与 `apiValueType`，经 `enum.*` 中英双语 label 下发。前端不硬编码数值映射，文案经枚举缓存解析；后端插入新枚举值导致数值整体后移时，前端无需任何数值改动即可正确显示。

## 10. 非目标

- TLS 握手元数据（SNI/ALPN/证书/JA3）的解析、结构化建模与展示，以及平台侧 keylog 分发和解密配置下发；密钥材料只保存在采集机本地。
- 未启用采集侧解密时到达后端的 TLS 记录流的应用层解析；这类流由 `encrypted` 检测器按策略丢弃。启用采集侧解密后，无法解密的 TLS 流在采集侧直接丢弃；解密成功的 HTTP/1.1 与 HTTP/2 报文进入对应的明文解析链路。
- QUIC / HTTP/3。
- HTTP/2 优先级树语义（只记录 `weight`/`exclusive`）与服务端推送的父子关系校验（只记录 `parent_stream_id`/`is_push`）。
- 报文级重放与 PCAP 导出。

## 11. 关键不变量

1. **后端不解析 TLS**：没有明文就没有 h2 行；不得为了「补数据」在后端尝试解密或推断 TLS 参数。
2. **明文优先**：`encrypted` 判定必须排在所有明文探测器之后，否则会把以 `GET / HTTP/1.1` 开头的明文流误判为加密流。
3. **h2 探测器排在 HTTP/1.x 之前**（`DetectorPriorityH2`）：否则 `Upgrade: h2c` 的升级请求会被 HTTP/1 探测器先认领。
4. **一条流一行**：连接级字段冗余到行上，任何「需要回查连接表」的新增字段都应先判定是否破坏单行详情契约。
5. **头/尾必须整块加密**：不得把 `req_headers` / `rsp_headers` / trailers 退化为明文 JSON；`settings` 只允许放不含凭据的协商参数。
6. **HPACK 两方向独立**：动态表按方向各自维护，且必须按连接到达顺序解码，乱序解码会产生错误头。
7. **未完成响应必须产出**（`idle` / `eof` / `degraded`），语义固定为 `rsp_status_code=0`、`rsp_end_stream=false`、`timing_valid=false`；强制关闭（ctx 取消）路径不冲刷。
8. **资源上限行为确定**：正文超限保留前 8 MiB 前缀、真实长度并标 `*_body_truncated=true`；并发未完成流超限只拒绝新流（`REFUSED_STREAM`），不阻塞在途流。
9. **协议是 API 身份的一部分**：同路径双协议产出两条 API 元信息，`hits` 与 `status_codes` 不混合，不做跨协议回退。
10. **解析器实例无状态**：单连接状态只能放在 `NewSession` 创建的会话里，一条 TCP 流一个会话。

## 12. 失败模式与降级

| 失败点 | 行为 | 是否影响主流程 |
| --- | --- | --- |
| 连接前言被 TCP 分段 | 判定数据不足，等待后续数据 | 否 |
| 升级请求未收到 101 | 回退 HTTP/1 探测器，不消费字节 | 否 |
| 升级请求带 chunked 请求体 | 不支持在升级路径解析，整条按 HTTP/1 处理 | 该流无 h2 行 |
| HPACK 解码失败 / 帧结构非法 | 连接降级：已完成流照常产出，之后不再产新行，计 `tcp.h2.parse_errors` | 部分行缺失 |
| 帧长超过 `SETTINGS_MAX_FRAME_SIZE` | 整条连接降级 | 部分行缺失 |
| 单方向正文超过 8 MiB | 截断并保留前 8 MiB 前缀，`*_body_length` 仍为真实长度、`*_body_truncated=true` | 正文不完整，行保留 |
| 单连接并发未完成流超过 256 | 新流被拒绝，标 `rst_error_code=REFUSED_STREAM` 且不产出，计 `tcp.h2.refused_streams` | 少数行缺失 |
| 单流空闲超过 `IdleTimeout` | 提前收口并产出，计 `tcp.h2.streams_flushed{reason="idle"}` | 否 |
| TCP 流结束 | 冲刷全部未收口流，计 `reason="eof"` | 否 |
| 解析降级 | 先冲刷已解析出请求头的未收口流，再结束解析，计 `reason="degraded"` | 部分行缺失 |
| 未解密 TLS 记录流 | 由 `AppEncrypted` 丢弃、释放缓冲，计 `tcp.flows.discarded` | 该流无业务行（预期） |
| ctx 取消（强制关闭） | 不冲刷未收口流 | 该次导入的尾部行缺失 |

## 13. 源码索引

| 主题 | 文件 |
| --- | --- |
| h2c 探测入口（前言识别、会话、主循环） | `internal/domain/network/detectors/h2.go` |
| 帧层解析 | `internal/domain/network/detectors/h2_frame.go` |
| HPACK 头块拼接与解码 | `internal/domain/network/detectors/h2_hpack.go` |
| 流表状态机与载荷成形 | `internal/domain/network/detectors/h2_stream.go` |
| `Upgrade: h2c` 入口 | `internal/domain/network/detectors/h2_upgrade.go` |
| 探测器优先级与注册表 | `internal/domain/network/detectors/base.go` |
| 未解密 TLS 记录流丢弃 | `internal/domain/network/detectors/encrypted.go` |
| 落库模型 | `internal/models/network/http2.go` |
| 表结构与物化视图 | `internal/migrations/raw/001_init.sql` |
| 只读接口与权限点 | `internal/adapter/http/views/traffic/traffic_http2_transport.go` |
| API 树协议节点 | `internal/domain/apitree/http/enum.go`、`internal/domain/apitree/http/` |
| 采集侧解密（keylog） | `internal/adapter/capture/decrypt/keylog.go`、`suite.go` |
| 采集侧配置与解密装饰 | `internal/adapter/capture/config.go`、`capture.go`、`wire/decrypt.go` |
| 前端 h2 列表与详情 | `web/src/pages/[language]/traffic/`、`web/src/apis/traffic.ts` |
