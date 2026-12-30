# 第 1 章：接入流量

> 状态：已校对
> 责任人：@olinex
> 依据：`internal/adapter/capture/capture.go`、`internal/adapter/http/views/admin/admin_capturer.go`、`internal/models/core/access_key.go`

本章完成系列的第一个闭环：把真实流量接入平台。系列章节顺序与阅读路线见[第 0 章](00-roadmap.md)。

## 你将完成什么

- 在平台创建一条采集器记录和一个采集访问密钥。
- 在 Linux 采集机上配置 Reporter 地址与认证信息，并启动采集进程。
- 在「流量审计 → HTTP 传输」（或 HTTP/2 传输）中看到由该采集器产生的记录。

## 前置条件

- 已按[Linux 开发环境部署](linux-dev.md)或任一部署教程完成平台部署，`web`、`worker`、`grpc` 正常运行。
- 拥有平台管理员账号（租户与采集器管理属于平台接口），且至少有一个可用租户（本文以 `default` 为例）。
- 一台 Linux 采集机，具备抓包权限（通常需要 root 或 `CAP_NET_RAW`），并能访问平台的 Reporter gRPC 端口（默认 `8081`）。
- 采集机上已放置 `zki` 二进制与 `config.toml`。

## 步骤

### 1. 确认租户

登录管理端，进入「系统管理 → 租户」，确认目标租户存在。

验证：列表中出现你要使用的租户名称，例如 `default`。

如果还没有租户，先按[第 13 章](13-tenant-user-permission.md)创建；采集器、访问密钥与后续规则都按租户隔离。

### 2. 创建访问密钥

访问密钥带「可用领域」属性：`web` 对应管理端 Web API，`reporter` 对应采集端 Reporter gRPC；服务端在认证时会先校验领域，领域不匹配直接拒绝。

不要把自己的个人账号密钥下发到采集机，建议先建一个采集端专用的低权限账号（例如 `capture-svc`），再用 CLI 为其签发 `reporter` 领域的密钥：

```bash
zki create access-key -u capture-svc -d "capture client" --domain reporter --tenant default --enabled --ttl 8760h
```

- `--domain reporter`：必须带上，否则 Reporter 会拒绝认证；只含 `web` 领域的密钥无法用于采集端。
- `--tenant`：必须至少指定一个生效租户，密钥只在这些租户内可用；这里填采集器所属租户。
- 该账号需在采集器所属租户加入内置用户组「流量采集者」（`traffic-collector`），或持有等价的 Reporter 权限点（`grpc:/reporter.v1.ReporterService/Watch` 与 `grpc:/reporter.v1.ReporterService/Feedback`，动作 `INVOKE`），否则采集端的 Watch / Feedback 会被拒绝；按采集器实际所在租户加入即可，不要给平台级权限。
- `--ttl`：设置过期时间；生产环境建议按轮换周期设置，不要长期不过期。

执行后只展示一次 `AccessKeySecret`，立即记录 `AccessKeyID` 与 `AccessKeySecret`。

也可以在管理端「个人资料 → 访问密钥」自助创建：创建时须显式勾选可用领域（默认为空）与生效租户，勾选 `reporter` 并选中采集器所属租户后同样可用于采集端；采集端凭据仍建议用 CLI 统一签发与轮换。

验证：访问密钥列表中该条记录为启用状态，且未过期。

### 3. 创建采集器记录

进入「系统管理 → 采集器」，新建采集器：

| 字段 | 说明 |
| --- | --- |
| 租户 | 选择第 1 步确认的租户 |
| 名称 | 采集器名称，长度 3–32 |
| 版本号 | 采集器版本，长度 3–32，例如 `v1.0` |
| 设备 | 采集机上的网卡名，例如 `eth0` |
| BPF 表达式 | 抓包过滤条件，例如 `tcp port 80 or tcp port 443` |
| 捕获长度 | 单包截取长度（1–65535），常用 `1600` |
| 超时时长 | 单位为秒（1–86400） |
| 混杂模式 | 需要抓取非本机流量时开启 |
| 启用 | 保持开启 |

验证：采集器列表出现该记录，字段与填写一致。采集器的运行状态不在本页展示；启动采集端后到「系统管理 → 系统状态 → 采集器」查看运行中状态与最后上报时间。

> 也可以在平台侧用 CLI 创建：
> `zki create access-key -u capture-svc -d "capture client" --domain reporter --tenant default --enabled --ttl 8760h`
> `zki create capturer --tenant default --name capture-1 --version v1.0 --device eth0 --bpf-expr 'tcp port 80 or tcp port 443' --snap-len 1600 --read-timeout 5000 --promisc --enabled`

### 4. 配置采集机的 Reporter 连接

在采集机的 `config.toml` 中填写 Reporter 地址、TLS 与访问密钥：

```toml
[grpc.client.reporter]
host = '10.0.0.12'   # Reporter gRPC 所在主机
port = 8081
serviceConfig = {}

[grpc.client.reporter.tls]
enabled = true
domain = 'reporter'                              # 必须与证书 SAN 一致
cert = ''
certFilePath = '/etc/zhongkui/certs/reporter-cert.pem'

[grpc.client.reporter.auth]
enabled = true
authorize = 'accesskeySecret'
accessKeyID = '<第 2 步的 AccessKeyID>'          # 必须是带 reporter 领域的密钥
accessKeySecret = '<第 2 步的 AccessKeySecret>'
```

同时确认 `[capture.resource]` 中的租户、名称、版本与第 3 步创建的采集器一致。

验证：`zki describe config` 能打印上述配置；`zki describe deps` 能探测数据库、Redis、etcd、S3 等依赖连通性（不探测 Reporter 端口，采集端连通性以启动日志与系统状态为准）。

### 5. 启动采集端

在前台启动用于排查：

```bash
sudo zki-capture run capture --config /etc/zhongkui/config.toml
```

确认无误后改用 systemd 托管：

```bash
sudo cp deploys/binary/zk-capture.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now zk-capture
sudo journalctl -u zk-capture -f
```

验证：日志中没有 TLS、认证或 Reporter 连接错误，并周期性出现抓包与上报记录；「系统管理 → 系统状态 → 采集器」中该采集器为运行中，最后上报时间持续更新。

### 6. 在流量审计中确认数据

打开「流量审计 → HTTP 传输」（或「IPv4 TCP」）。

验证：

- 能看到与采集器名称、版本对应的记录。
- 记录的时间、源/目的地址与端口符合 BPF 表达式的预期。
- 详情中能看到该条流量的基础字段与标签区域（此时标签可能为空，第 3 章会写入第一条标签）。

如果采集链路上存在 h2c（服务网格、gRPC、`Upgrade: h2c`）或采集端已启用本地 keylog 解密，可在「流量审计 → HTTP/2 传输」看到对应的 h2 流。平台还会基于已采集流量衍生两个只读视图：

- 「流量审计 → API 聚合」：按协议 + 路径模板 + 方法归纳 API 元信息，并以树形展示 API 结构；
- 「流量审计 → 设备指纹」：按客户端/服务端签名与通用维度聚合命中情况，同一签名按协议分列。

## 成功标志

「流量审计」中持续出现由你的采集器产生的记录，且「系统管理 → 系统状态 → 采集器」中状态为运行中、最后上报时间持续更新。

## 下一步

- 继续[第 2 章：Rego 规则讲解](02-rego-basics.md)，理解平台如何对这些流量打标签。
- 配置项细节见[配置参考](../../generated/reference/config.md)；采集端 CLI 见[CLI 参考](../../generated/reference/cli.md)。

## 常见问题

- **采集器一直没有「最后上报」**：先确认采集端已启动；再到「系统管理 → 系统状态 → 采集器」查看。检查采集机到 Reporter 的 `8081` 端口、TLS `domain` 与证书 SAN、访问密钥是否启用且未过期。
- **能启动但抓不到数据**：确认网卡名正确、BPF 表达式没有过滤掉目标流量、混杂模式是否满足场景、进程是否有抓包权限。
- **HTTPS 流量没有 HTTP/2 或 HTTP 传输行**：后端不解密 TLS；需要在 TLS 终结侧回源链路上抓包，或按[明文 HTTP/2 采集与建模](../explanation/http2-plaintext-pipeline.md)启用采集侧 NSS keylog 解密。未解密 TLS 流会按 `encrypted` 策略丢弃，只保留此前放行的 TCP 行。
- **鉴权失败**：确认 `accessKeyID` / `accessKeySecret` 与平台创建时一致，且密钥未被停用；再排查三种常见原因：密钥缺少 `reporter` 领域（自助创建时未勾选，或用 `--domain reporter` 重新签发）；密钥未绑定采集器所属租户（`--tenant` 未包含该租户）；密钥所属账号在采集器所在租户未加入「流量采集者」组（`traffic-collector`）且不具备 `grpc:/reporter.v1.ReporterService/{Watch,Feedback}` + `INVOKE` 权限点，此时 Watch / Feedback 会被拒绝。
