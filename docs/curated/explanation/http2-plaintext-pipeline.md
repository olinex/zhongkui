# 明文 HTTP/2 采集与建模

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/network/detectors/h2.go`、`internal/models/network/http2.go`、`internal/network/tcp/reassembler.go`、`internal/migrations/raw/001_init.sql`、`internal/manager/views/traffic/traffic_http2_transport.go`

本页说明平台如何在不做 TLS 解密的前提下采集与建模明文 HTTP/2（h2c），包括采集假设、实际覆盖范围、解析链路、丢弃策略、落库模型、资源上限与对外入口。字段级的完整定义由生成参考页维护，本页只解释为什么这样设计。

## 1. 前提：不解密，只在 TLS 终结侧采集

平台不做任何 TLS 解密，也不保留 TLS 握手元数据（版本、Cipher、证书、SNI、ALPN、JA3 等）。明文来源只有一种：**在 TLS 终结侧抓取**——即 nginx/Envoy 等终结者卸载 TLS 之后、回源到上游应用的那一段回环或容器内网链路。

这条假设带来两个直接结论：

- 采集点必须部署在「终结者 → 上游」的路径上，而不是公网入口链路上；部署在公网侧只能看到加密流量。
- 加密流量在解码阶段被识别并直接丢弃，不产生任何业务行，也不提供任何解密入口或 `sslkeylog` 相关能力。

## 2. 实际覆盖范围：h2 只覆盖 h2c 上游

TLS 终结侧看到的协议版本由终结者的回源配置决定，而不是客户端使用的版本：

| 回源链路 | 终结侧明文协议 | 平台是否可见 |
| --- | --- | --- |
| nginx 默认回源（`proxy_http_version` 未改为 2） | HTTP/1.1 | 由现有 h1 检测器解析 |
| Envoy `http2_protocol_options` / 服务网格 sidecar | HTTP/2（h2c） | 由 h2 检测器解析 |
| gRPC 服务（`/package.Service/Method` 路径） | HTTP/2（h2c） | 由 h2 检测器解析 |
| 显式 h2c 上游（`grpc_pass`、h2c 监听） | HTTP/2（h2c） | 由 h2 检测器解析 |
| 公网客户端到 nginx 的 h2 段 | TLS 加密 | 按设计丢弃 |

因此上线后的预期收益必须按「h2c 上游占比」衡量，而不是按「公网 h2 流量占比」衡量。nginx 默认回源为 HTTP/1.1 的部署里，h2 表的行数可能长期接近于零，这是预期行为而非故障；灰度时应优先在启用 h2c 回源的服务网格与 gRPC 链路上验证。

采集侧只支持 prior-knowledge 前言（连接建立后直接发送 `PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n`），不支持 `Upgrade: h2c` 升级路径。

## 3. 解析链路

一条 h2c 连接按以下顺序被解析，各层职责独立：

1. **前言识别**：24 字节连接前言完整出现才判定命中；前言被拆在多个 TCP 段时判定为「数据不足」并等待后续数据，不会误判为非 h2。
2. **帧层**：9 字节帧头（`Length(24)/Type(8)/Flags(8)/R+StreamID(31)`），覆盖 `DATA`、`HEADERS`、`PRIORITY`、`RST_STREAM`、`SETTINGS`、`PUSH_PROMISE`、`PING`、`GOAWAY`、`WINDOW_UPDATE`、`CONTINUATION`，未知类型只计数；帧头与载荷可跨 TCP 段续接。
3. **HPACK**：两个方向各自维护一套动态表，支持 `HEADERS`+`CONTINUATION` 拼接、Huffman 解码与动态表尺寸更新；头/尾保留到达顺序与同名重复项。
4. **流表状态机**：`HEADERS` 建流、`DATA` 追加正文、`END_STREAM` 收口、`RST_STREAM` 标记异常、`PUSH_PROMISE` 记录父子关系；同一连接上的多条流互不阻塞，`stream_id` 正确且不串流。
5. **流级成形**：伪头映射（`:method`/`:scheme`/`:authority`/`:path`）、URL 重建、trailers 归集与 `file_ext` 推导。

解析器是**连接级探测器**：一次提取可产出 0..N 条已完成流，本次未收口的流留在会话里等待后续帧。TCP 乱序重组、LRU 淘汰、缓冲记账与「消息间隔超时」判定全部复用现有 `Router`/`Reassembler`，长连接（分钟级、数百条流）不会因为消息间隔被中断。

HPACK 解码失败或帧结构非法时，整条连接被标记为降级：已完成的流照常产出，之后不再产出新行，并累加 `tcp.h2.parse_errors`。

## 4. 加密流量丢弃策略与指标

首字节匹配 TLS 记录头（`0x14..0x17` + `0x03` + `0x00..0x04`）的 TCP 流被判为加密流量，行为固定为：

- 不产出任何 `http_transports` 或 `http2_transports` 行；
- 提前终止该流的重组与缓冲，不再等待空闲超时；
- 以 `tcp.flows.discarded` 计数，属性 `tcp.discard.reason="encrypted"`（原因标签即命中协议名）；
- 日志为 debug 级，不视为故障。

该判定排在所有明文协议之后，只有明文检测器都不命中时才生效，避免误伤明文流；以 `GET / HTTP/1.1` 开始的明文流行为与变更前完全一致。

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

h2 行与 h1 行经过同一条后续处理链：`apiStage` 回填 `api_id`/`api`/`api_confidence`/`api_batch`，标签引擎按注册的 h2 目标模型写入 `tags`，`http2_transports_2_tag_summings_mv` 把结果聚合到 `tag_summings`（含 `api` 维度的 `method + ' ' + api` 展开）。

参考：[network 模型参考](../../generated/reference/internal/models/network.md)、[`http2_transports` 表参考](../../generated/reference/schema/network/http2_transports.md)

## 6. 资源上限

解析器对单连接设置有界资源，超限行为是确定的，不会无限增长内存：

- **单流单方向正文上限 8 MiB**：超限后该方向正文不再累积（已累积内容一并丢弃），`*_body_length` 仍为真实长度，`*_body_skipped=true`，其余字段正常落库。
- **单连接并发未完成流上限 256**：超限的新流被拒绝，记录 `rst_error_code=REFUSED_STREAM` 且不产出，已在解析中的流不受阻塞。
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

前端在流量页面新增 `http2-transport` 类型：导航项、权限点、中英文案、列表列与详情字段，复用现有 `SearchTable` 与明文查看/详情对话框；头字段解密后以 JSON 渲染。维度、指纹与标签统计接口增加可选 `model` 参数（缺省为 h1），h2 页面固定传 h2 模型键，使 h2 的标签与维度可被统计；维度/指纹聚合页本期仍为 h1 视图。

参考：[`POST /api/v1/traffic/http2-transport/list`](../../generated/reference/api/traffic/post-traffic-http2-transport-list.md)、[`POST /api/v1/traffic/http2-transport/detail`](../../generated/reference/api/traffic/post-traffic-http2-transport-detail.md)

## 9. API 树协议层与枚举同步

协议被纳入 API 身份，而不是 h1/h2 共用同一个 API 节点：

- API 树在「段节点 → 方法节点」之间插入协议节点 `N_PROTOCOL`（`V_FIX`，Key 取 `http1` / `http2`），常量顺序与树层级一致；协议子树不存在即视为未识别，不跨协议回退。
- `api` 模板串保持「主机 + 路径模板」语义，拼接时跳过协议节点，不出现 `http1`/`http2` 字样。
- `http_api_meta` 与 PG head/staging 增加 `protocol` 列，排序键与唯一性按 `(protocol, api, method, status_codes)` 组织，同路径双协议产出两条元信息且 `hits`/`status_codes` 不混合。
- API 树 Learner 在同一学习窗口内同时消费 `http_transports` 与 `http2_transports`，使 h2 的 `:path`（含 gRPC `/package.Service/Method`）进入同一棵树。
- 节点类型与值类型的取值空间只存在于后端 `internal/pkg/enum` 注册表：`internal/apitree/http/enum.go` 注册 `apiNodeType`（含 `protocol`）与 `apiValueType`，经 `enum.*` 中英双语 label 下发。前端不硬编码数值映射，文案经枚举缓存解析；后端插入新枚举值导致数值整体后移时，前端无需任何数值改动即可正确显示。

## 10. 非目标

- TLS 解密与任何 TLS 元数据（SNI/ALPN/证书/JA3）、`sslkeylog`。
- HTTP/1.1 over TLS 的解析（加密即丢弃）。
- QUIC / HTTP/3。
- `Upgrade: h2c` 升级路径（仅支持 prior-knowledge 前言）。
- HTTP/2 优先级树语义（只记录 `weight`/`exclusive`）与服务端推送的父子关系校验（只记录 `parent_stream_id`/`is_push`）。
- 报文级重放与 PCAP 导出。
