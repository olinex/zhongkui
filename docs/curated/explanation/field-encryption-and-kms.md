# 字段加密与密钥管理

> 状态：草稿（AI 起草）
> 责任人：@olinex
> 依据：`internal/pkg/crypto`、`internal/pkg/serializer`、`internal/pkg/s3`、`internal/models`、`internal/app/provider/crypto.go`、`docs/curated/how-to/configure-kms.md`

面向：需要新增加密字段、排查「解密失败 / 摘要不匹配」、或做密钥合规评审的后端研发与运维。
> 目标：读完能回答四个问题——密钥从哪来、一条加密字段是怎么加解密的、offset 为什么必须全局唯一、哪些操作会让加密字段静默失效。
> 说明：本文描述当前实现，规范以 `AGENTS.md` 与 `agent-docs/` 为准。

---

## 1. 结论摘要

1. **字段级加密是「标签驱动」的**：结构体标签 `crypto` / `hash` / `s3crypto` 与序列化类型 `serializer.Crypto` / `Hash` / `S3Crypto` 一一绑定，GORM 通过注册的序列化器在 `Value` / `Scan` 时完成加解密与类型转换。
2. **密钥只从「主密钥 + 密码本」派生**：HKDF-SHA256，IKM 是主密钥，salt 是密码本在 `offset` 处的一段切片，info 为空；同一字段永远得到同一子密钥，不同字段靠 `offset` 区隔。
3. **密码本固定 65536 字节**，`offset + max(16, length) <= 65536` 是硬边界，越界会在 `bookBytes[offset:]` 处切片 panic。
4. **`offset` 全局唯一由测试守卫**：`internal/pkg/crypto/field_offset_test.go` 用 AST 扫描 `internal/models`，同时校验「标签类型与序列化类型匹配」与「三类标签之间 offset 不重复」。
5. **加密是 AES-GCM**，密文格式 `[12B nonce][密文][16B 认证标签]`，密钥长度决定 AES-128/192/256（本项目统一 32 字节）。
6. **摘要固定 HMAC-SHA256**，`hash` 标签不含 `mode`；摘要由 crypto 层在写库前预计算，序列化器只做封装。
7. **S3 只加密对象内容，不加密对象键**：列里存键，内容经 zstd + AES-GCM 管道加密；序列化器**不做任何 S3 I/O**，避免列表查询触发远程调用。
8. **KMS 是「取主密钥的外部命令」**，不绑定厂商；命令以 argv 执行、有超时、首次取值后缓存（含错误）。
9. **主密钥或密码本一变，历史密文即不可恢复**：这是设计上的不可逆选择，不存在「兼容旧密钥」的降级路径。
10. **加密字段不可用于过滤、排序与关键词检索**：`search.toml` 中这些列只出现在 `selectFields`，返回的是 base64 密文而不是明文。

---

## 2. 边界

本模块负责：

- 敏感列的在库加密（`BYTEA` / ClickHouse `String`）与读取解密；
- 需要「确定性等值」的场景提供带密钥摘要（去重、陈旧判定、唯一索引）；
- S3 对象内容的加密管道与按字段派生的对象密钥；
- 主密钥来源（配置文件 / KMS 命令）与派生器初始化。

明确不负责：

| 不在范围内 | 说明 |
| --- | --- |
| 传输加密 | 由 TLS / HTTPS 与 gRPC 凭据承担 |
| 列级数据库权限 | 由数据库账号与 RBAC 承担 |
| 采集端 `.zkcn` 的会话密钥 | 该路径用任务载荷里的 `SecretKey`（`combine.NewAESGCMCryptor`），与密码本派生体系是两套密钥，见 `internal/adapter/worker/handlers/pcap/extractor.go` |
| 全文检索列 | `tsvector`（`search`）与 `embedding` 保持明文，见第 11 节 |
| 密码哈希 | 登录口令用 `crypto.CheckPassword`（不可逆哈希），与可逆的字段加密无关 |

最后一条要特别强调：**`serializer.Crypto` 是可逆加密，不是哈希**。它能解回明文，因此任何「把口令存进 Crypto 字段」的做法都会把口令变成可读资产。

---

## 3. 密钥层级

```mermaid
flowchart TD
  KMS["KMS 命令 stdout<br/>或 config 明文"] --> PARENT["主密钥 parent secret"]
  BOOK[("密码本<br/>65536 字节")] --> SALT["salt 切片<br/>offset 起 max(16, length) 字节"]
  PARENT --> HKDF["HKDF-SHA256(info=nil)"]
  SALT --> HKDF
  HKDF --> K1["字段子密钥 offset=12801"]
  HKDF --> K2["字段子密钥 offset=45928"]
  HKDF --> K3["S3 默认管道密钥 offset=43036"]
  HKDF --> KN["... 每个标签一个 offset"]
  K1 --> AES["AES-GCM 加密/解密列值"]
  K2 --> ZSTD["zstd + AES-GCM 加密对象内容"]
  K3 --> ZSTD
```

图解：整个体系只有一个根（主密钥）与一个盐源（密码本），其余全是派生的。这意味着两件事——**换主密钥等于换全部子密钥**；**offset 是子密钥的唯一标识**，重复使用会让两个字段共享同一条盐，属于必须被测试拦下的错误。

派生算法（`internal/pkg/crypto/key/keyderivation.go` 的 `DeriveChildKey`）：

```text
saltLen = max(MinKeyLength, length)          // MinKeyLength = 16
salt    = passwordBook[offset : offset+saltLen]（越界时从开头循环取）
key     = HKDF-SHA256(IKM=parentKey, salt=salt, info=nil, L=length)
```

约束与默认值：

| 项 | 取值 | 来源 |
| --- | --- | --- |
| 密码本大小 | 65536 字节 | `key.PasswordBookSize` |
| 最小密钥长度 | 16 字节（实际要求 `length > 16`） | `key.MinKeyLength` |
| 字段密钥长度 | 32 字节（AES-256） | 各标签的 `length=32` |
| 摘要算法 | HMAC-SHA256（代码固定） | `crypto.DigestForField` |
| 对象管道 | zstd + AES-GCM（代码固定） | `combine.NewZstdAESGCMPipeline` |
| GCM nonce | 12 字节，每次加密随机 | `mode.AesGcmNonceSize` |
| GCM 标签 | 16 字节 | `mode.AesGcmTagSize` |

初始化是全局单例（`key.InitGlobalKeyDerivation`，`sync.Once`）。`provider.InjectKeyDerivation` 在装配期做四件事：读 `crypto` 配置 → 加载密码本 → 构造主密钥提供者 → 初始化全局派生器。`internal/cmd/root.go` 对所有子命令都调用一次 `MustInvokeKeyDerivation`，因此**密码本缺失或主密钥非法会让任何命令（含 `migrate`、CLI 工具）在启动前失败**，这是刻意的 fail-closed。

---

## 4. 三类字段与序列化器

| 标签 | 序列化类型 | 列内存储 | 算法 | 加解密时机 |
| --- | --- | --- | --- | --- |
| `crypto:"mode=\"aes-gcm\",offset=...,length=..."` | `*serializer.Crypto` | 密文（`BYTEA` / `String`） | AES-GCM | 写库 `Value` 加密、读库 `Scan` 解密 |
| `hash:"offset=...,length=..."` | `serializer.Hash` | 64 字符十六进制摘要（`CHAR(64)` / `String`） | HMAC-SHA256（写库前已算好） | 序列化器只做类型封装 |
| `s3crypto:"offset=...,length=..."` | `serializer.S3Crypto` | S3 对象键（`VARCHAR(512)` / `String`） | zstd + AES-GCM（对象内容） | 由业务层显式调用 S3 API |

### 4.1 `Crypto` 的行为细节

- `NewCrypto(plaintext)` 构造写库实例；`Value()` 返回明文（nil 安全）。
- `Value`（GORM 写路径）：`nil` 指针或空明文都写 `NULL`，非空则加密后写密文。
- `Scan`（GORM 读路径）：同时保留明文与**原始密文**；长度不足 28 字节（nonce 12 + tag 16）视为空值，置零值。这条规则同时兼容 ClickHouse 驱动对嵌入结构体传入特殊零值的情况。
- `MarshalJSON` 输出 **base64 密文**（`cipher` 为空则输出空串），所以「详情接口返回密文、前端再用明文接口解密查看」是当前契约。
- `UnmarshalJSON` 接受 base64 字符串（含无 padding 变体），非字符串取值按零值处理。

### 4.2 `Hash` 的行为细节

- 零值表示未设置，`Digest()` 返回空串。
- `Value` 原样返回摘要字符串（匹配 `CHAR(64) NOT NULL DEFAULT ''`），不做任何计算。
- 写库前必须由业务代码用 `crypto.DigestForField(model, field, "json", data)` 计算；正文这类无法一次性持有的内容用 `crypto.HashKeyForField` 取密钥后自行 `hmac.New(sha256.New, key)` 流式计算。

为什么不能复用 `Crypto` 承载摘要：`Crypto` 可逆且每次加密都产生不同密文（随机 nonce），无法做等值匹配与唯一索引；摘要必须「同内容同结果」。

### 4.3 `S3Crypto` 的行为细节

- 只持有对象键，`Value` 返回键字符串（零值返回 `""`，匹配 `VARCHAR(512) NOT NULL DEFAULT ''`）。
- 序列化器**不发起任何网络 I/O**。把对象下载放进序列化器会让「列表查询 100 行」变成「100 次 S3 请求」，也会让解密失败污染列表接口。
- 实际读写在业务层：`s3.ObjectCache.Store / Materialize / Open / Remove` 都显式接收 `cryptoKey`，`nil` 表示使用 S3 客户端默认管道密钥。

---

## 5. 一次加密写入与解密读取

```mermaid
sequenceDiagram
  participant Biz as 业务代码
  participant GORM as GORM 序列化器
  participant Tag as crypto 标签解析
  participant KD as KeyDerivation
  participant Mode as AES-GCM
  participant DB as PostgreSQL / ClickHouse

  Note over Biz,DB: 写入
  Biz->>GORM: 结构体赋值 serializer.NewCrypto(明文)
  GORM->>Tag: 读字段 tag（mode/offset/length）
  Tag->>KD: DeriveChildKey(offset, length)
  KD-->>Mode: 32 字节子密钥
  Mode->>Mode: 随机 nonce + Seal
  GORM->>DB: 写密文 nonce 加 cipher 加 tag

  Note over Biz,DB: 读取
  DB-->>GORM: 密文字节
  GORM->>Tag: 读字段 tag
  Tag->>KD: DeriveChildKey(offset, length)
  KD-->>Mode: 32 字节子密钥
  Mode->>Mode: 校验标签并 Open
  GORM-->>Biz: value=明文，cipher=密文
```

图解：写与读走完全对称的路径，且**每次调用都会重新派生密钥**（`DeriveChildKey` 每次都会取主密钥并跑一次 HKDF，没有进程内缓存）。这一点在批量场景下是可测量的开销：一行一个加密列就有一次 HKDF。主密钥提供者有缓存（KMS 命令只执行一次），但 HKDF 没有。

两个容易踩的点：

- **`Select` 决定是否解密**。只有被查出来的加密列才会走 `Scan`；用 `Select("id", "name")` 时加密列保持零值。
- **`map` 更新绕过序列化器**。`Updates(map[string]any{...})` 与 `Update(col, v)` 不经过 field serializer，会把明文直接写进列。加密字段必须走「结构体 + `Select(列...)`」更新。

---

## 6. 字段密钥 offset 分配表

`internal/models` 中现有 54 个带标签字段：42 个 `crypto`、6 个 `hash`、6 个 `s3crypto`。

### 6.1 AI 域（12800 段，紧密排布）

| 模型.字段 | 标签 | offset | length |
| --- | --- | --- | --- |
| `KnowledgeDocument.Content` | crypto | 12801 | 32 |
| `KnowledgeChunk.HeadingPath` | crypto | 12802 | 32 |
| `KnowledgeChunk.Content` | crypto | 12803 | 32 |
| `KnowledgeDocument.Hash` | hash | 12804 | 32 |
| `AgentMemory.Content` | crypto | 12805 | 32 |
| `AgentMemory.Hash` | hash | 12806 | 32 |
| `HttpTransport.RspHdrSecWebSocketAccept` | crypto | 12807 | 32 |
| `HttpTransport.ReqBodyHash` | hash | 12808 | 32 |
| `HttpTransport.RspBodyHash` | hash | 12809 | 32 |
| `AgentSession.Summary` | crypto | 12810 | 32 |
| `AgentMessage.Content` | crypto | 12811 | 32 |
| `AgentMessage.DraftJSON` | crypto | 12812 | 32 |
| `AgentMessage.CitationsJSON` | crypto | 12813 | 32 |
| `AgentRun.PendingCallsJSON` | crypto | 12815 | 32 |
| `AgentRun.CitationsJSON` | crypto | 12816 | 32 |
| `AgentSessionCompaction.Summary` | crypto | 12818 | 32 |
| `AgentCheckpoint.Payload` | crypto | 12820 | 32 |
| `AgentMessage.Payload` | crypto | 12821 | 32 |
| `AgentInteraction.Payload` | crypto | 12822 | 32 |
| `AgentSkill.Content` | crypto | 12823 | 32 |

注：12814 / 12817 空缺，12807-12809 被网络模型的三个敏感列占用。这段是「按分配者顺序发放」的历史结果，不是按域严格隔离——新增字段时**不要假设 128xx 段还空着**，必须跑守卫测试。

### 6.2 平台域（离散分配）

| 模型.字段 | 标签 | offset |
| --- | --- | --- |
| `AccessKey.AccessKeySecret` | crypto | 3027 |
| `User.Password` | crypto | 3985 |
| `LlmModel.APIKey` | crypto | 7001 |
| `McpServer.Headers` | crypto | 7002 |
| `Datasource.Config` | crypto | 21002 |
| `NotificationChannel.Config` | crypto | 21001 |
| `NotificationTarget.Config` | crypto | 21069 |
| `KnowledgeDocument.ObjectKey` | s3crypto | 1638 |
| `PeriodicReportRun.ObjectKey` | s3crypto | 38549 |

### 6.3 网络域（大跨度散列）

| 模型.字段 | 标签 | offset |
| --- | --- | --- |
| `HttpTransport.ReqHdrAuthorization` | crypto | 5123 |
| `HttpTransport.ReqHdrProxyAuthorization` | crypto | 18456 |
| `HttpTransport.ReqHdrCookie` | crypto | 27901 |
| `HttpTransport.ReqHdrSecWebSocketKey` | crypto | 36234 |
| `HttpTransport.RspHdrWWWAuthenticate` | crypto | 44789 |
| `HttpTransport.RspHdrProxyAuthenticate` | crypto | 53123 |
| `HttpTransport.RspHdrSetCookie` | crypto | 61234 |
| `HttpTransport.ReqExtraHeaders` | crypto | 65472 |
| `HttpTransport.RspExtraHeaders` | crypto | 65504 |
| `HttpTransport.ReqBody` | s3crypto | 45928 |
| `HttpTransport.RspBody` | s3crypto | 61087 |
| `Http2Transport.ReqHeaders` | crypto | 13301 |
| `Http2Transport.ReqTrailers` | crypto | 13302 |
| `Http2Transport.RspHeaders` | crypto | 13303 |
| `Http2Transport.RspTrailers` | crypto | 13304 |
| `Http2Transport.ReqBody` | s3crypto | 13305 |
| `Http2Transport.ReqBodyHash` | hash | 13306 |
| `Http2Transport.RspBody` | s3crypto | 13307 |
| `Http2Transport.RspBodyHash` | hash | 13308 |
| `PacketIPv4.Payload` | crypto | 16429 |
| `PacketIPv6.Payload` | crypto | 31496 |
| `PacketIPv4TCP.Payload` | crypto | 38278 |
| `PacketIPv6TCP.Payload` | crypto | 50359 |
| `PacketIPv4UDP.Payload` | crypto | 65045 |
| `PacketIPv6UDP.Payload` | crypto | 40914 |

边界校验：最大的是 `65472 + 32 = 65504`、`65504 + 32 = 65536`（正好等于密码本大小，不越界）。任何新字段取 `offset + 32 <= 65536` 即安全；但要同时满足全局唯一。

### 6.4 非标签的固定偏移

| 用途 | offset | length | 位置 |
| --- | --- | --- | --- |
| S3 默认管道密钥（`.zkcn`、普通对象） | 43036 | 32 | `s3.CryptoKeyOffset` |
| SQLite 数据源文件密钥 | 44550 | 32 | `vtab.sqliteObjectCryptoKeyOffset` |

这两个不经标签，由代码常量固定，因此**不在守卫测试的唯一性检查范围内**——但它们在语义上同样占用密码本区间，新增固定偏移时必须自行比对这张表。

---

## 7. S3 对象加密

### 7.1 两条路径

| 路径 | 密钥来源 | 使用方 |
| --- | --- | --- |
| 默认管道 | `s3.CryptoKeyOffset = 43036` 派生 | 采集分片 `.zkcn`、无专属字段的对象 |
| 字段管道 | `s3crypto` 标签的 offset 派生 | 知识库原件（1638）、报告对象（38549）、HTTP 正文（45928 / 61087 / 13305 / 13307） |
| SQLite 专属 | 44550 | `sqlite_file` 数据源原件 |
| 采集会话密钥 | 任务载荷 `SecretKey` | PCAP 导入（`combine.NewAESGCMCryptor`） |

同一个对象的上传、读取与删除**必须使用同一个密钥**。`ObjectCache` 的四个方法都显式带 `cryptoKey` 参数就是为了迫使调用方想清楚这一点：`Store`、`Materialize`、`Open`、`Remove` 传 `nil` 表示走默认管道。

### 7.2 对象内容的加密管道

`combine.NewZstdAESGCMPipeline` 把 zstd 压缩与 AES-GCM 串成流式管道：先压缩再加密，读取时先解密再解压。上传策略由 `s3.streamingUpload` 决定：

- `false`（默认）：加密到临时文件后以已知大小简单 PUT；
- `true`：`io.Pipe` 流式 + multipart/chunked 直传，零磁盘暂存。

默认取 `false` 是为了兼容 multipart 支持不完整的实现（如 RustFS Alpha）。

### 7.3 对象键的租户约定

对象键末段以 `{tenant}.` 开头，这是**对象级授权的唯一依据**：

```text
body/request/{tenant}.{hmac}.{ext}
body/response/{tenant}.{hmac}.{ext}
sample/{model}/{uid}/{tenant}.{field}.{ext}
pcap/{tenant}/{name}/{version}/{unixmilli}_{sessionID}.zkcn
```

`internal/pkg/s3/key.go` 的 `ObjectKeyTenant` / `ObjectKeyField` 负责解析：末段第一个 `.` 之前是租户，之后是内容标识。因此**租户名不允许含 `.`**（创建时限定字母数字与 `_-`），否则解析会歧义。

读取与服务端复制前必须解析键内租户并与目标记录租户比对。字段级权限只说明「可看该字段」，不说明「可看任意对象键」。

---

## 8. HMAC 摘要

| 用途 | 实现 |
| --- | --- |
| 一次性摘要 | `crypto.DigestForField(model, path, "json", data)` → 64 字符十六进制 |
| 流式摘要（大正文） | `crypto.HashKeyForField(model, path, "json")` 取密钥后自行 `hmac.New(sha256.New, key)` |
| S3 键同名摘要 | 与对象键同源时必须同批改为 HMAC，避免明文摘要经列值泄漏内容指纹 |

摘要字段的实际用途：知识文档 `hash`（判断索引是否陈旧）、Agent 记忆 `hash`（参与 `uq_agent_memories_scope_hash` 唯一索引）、HTTP 正文 `req_body_hash` / `rsp_body_hash`（内容去重与检索）。

禁止裸 `sha256`：无密钥摘要可被字典与彩虹表攻击，且能让持有列值的攻击者判断「某段明文是否在这张表里」。

---

## 9. KMS 接入

### 9.1 配置面

| 配置项 | 默认 | 说明 |
| --- | --- | --- |
| `crypto.source` | `config` | 枚举 `cryptoSource`：`config` / `kms` |
| `crypto.parent_secret_key` | 空 | `source=config` 时必填，且须过 `secretKey` 强度校验（≥32 字节、拒绝模板占位值、拒绝同一字符重复） |
| `crypto.password_book_path` | 空 | 为空时回退内置密码本（并在 stderr 告警） |
| `crypto.kms.command` | 空 | argv 数组，标准输出为主密钥明文 |
| `crypto.kms.timeout` | `10s` | 非正数按 10s 处理 |

`kms` 模式的执行语义：

- **argv 直执，不经 shell**，天然避免命令注入；
- 有超时（`context.WithTimeout`），超时错误信息带命令名与时长；
- 首次取值后缓存结果，**成功与失败都缓存**（`sync.Once`），所以「第一次取密钥失败」会让进程在此后所有派生上持续失败——重启才能重试；
- stdout 去首尾空白后即为密钥，为空时报 `returned empty secret key`；命令失败时错误会附带 stderr。

### 9.2 切换顺序与不可逆性

从 `config` 切到 `kms` 的唯一前置条件是**主密钥必须完全一致**：派生密钥由「主密钥 + 密码本」共同决定，换主密钥等于换全部子密钥，历史 `crypto` / `hash` / `s3crypto` 字段全部失效。因此正确做法是把既有主密钥导入 KMS 托管，而不是生成新的随机密钥。密码本同理：显式配置路径时**失败关闭**（文件缺失 / 大小不符直接报错），不会静默回退内置密码本——内置密码本随源码公开，回退等于把「公开盐值 + 配置主密钥」当生产方案。

### 9.3 部署限制

Helm Chart 当前把 `crypto.source` 固定为 `config`，并从 Secret 注入 `ZKI_CRYPTO_PARENT_SECRET_KEY`，没有 `[crypto.kms]` 入口（见 `deploys/helm/zhongkui/templates/_helpers.tpl`）。在 Chart 支持 KMS 之前，Helm 部署仍会打印父密钥告警。

---

## 10. 轮换与兼容

### 10.1 现状：没有轮换机制

系统不保存「密钥版本」或「密钥 ID」，也没有双密钥读取（尝试新密钥失败再试旧密钥）的逻辑。`Crypto` 的 `Scan` 只有一条路径：用当前标签派生的密钥解密。

因此三类动作的后果是明确的：

| 动作 | 后果 | 可恢复性 |
| --- | --- | --- |
| 改主密钥 | 全部加密列与摘要失效 | 不可恢复（除非事前全量重加密） |
| 换密码本 | 同上 | 不可恢复 |
| 改某字段的 `offset` / `length` | 该字段失效；若改成与他人相同，两字段互相污染 | 不可恢复 |

### 10.2 唯一的兼容面：新增字段

新增加密字段是安全的，只要满足：类型与标签匹配、`offset` 全局唯一、`offset + 32 <= 65536`、迁移脚本把列建为可空（`crypto`）/ `CHAR(64) NOT NULL DEFAULT ''`（`hash`）/ `VARCHAR(512) NOT NULL DEFAULT ''`（`s3crypto`）。历史行在这些列上是 NULL 或空串，读路径已有空值语义，无需回填。

### 10.3 若要做轮换

需要三步同时具备，当前都缺失：

1. 密文自描述（前缀或伴随列记录 key id），使读取能选对密钥；
2. 双密钥并存窗口与读路径回退；
3. 在线重加密任务（按列扫描、解密、用新密钥重写），以及可中断续跑。

在封闭首版本阶段（schema 可自由重构），更现实的做法是「停机重灌数据」而非实现在线轮换。

---

## 11. 加密字段的查询限制

### 11.1 不可过滤、不可排序、不可关键词检索

`internal/adapter/http/views/search.toml` 是列表接口的白名单来源，它按类型分成 `filterByFields` / `orderByFields` / `selectFields`。经核对：

| 列类型 | 出现在 `filterByFields` | 出现在 `orderByFields` | 出现在 `selectFields` |
| --- | --- | --- | --- |
| `crypto` 列（如 `req_hdr_authorization`、`api_key`、`content`） | 否 | 否 | 是 |
| `hash` 列（如 `req_body_hash`） | 否 | 否 | 是 |
| `s3crypto` 列（如 `req_body`、`object_key`） | 否 | 否 | 是 |

原因很直接：列里是密文，`LIKE` 与 `ORDER BY` 对密文没有语义；摘要列虽有确定性，但对它的等值匹配会把「摘要即索引」暴露成可枚举的判等 oracle。

`selectFields` 允许出现的原因不同——投影是「把这一列查出来」，返回给前端的是 `MarshalJSON` 的 base64 **密文**，不是明文；要看明文必须另走 `/api/v1/plaintext/{crypto,s3}`，那里有独立的字段级权限点 `plaintext:crypto:{model}:{field}` / `plaintext:s3:{model}:{field}`。

### 11.2 三个静默失效点

| 写法 | 结果 | 为什么 |
| --- | --- | --- |
| `Updates(map[string]any{"config": 明文})` | 明文入库 | map 更新不经 field serializer |
| `Scan` 到未内嵌模型的本地结构体 | 拿到密文 | 本地结构体没有 serializer tag，字段类型也不是 `serializer.Crypto` |
| 用 `Select` 省略加密列后又断言非空 | 读到零值 | 没查出来的列不会走 `Scan` |

第三个点最常见于「列表页复用详情 Out」的重构：原本详情查询带全列，改成分页列表后只 `Select` 部分列，加密字段就变成空值，而代码里可能仍然 `if doc.Content.Value() != nil` 之类的判断。

### 11.3 已接受的明文残留

| 列 | 为什么保留明文 |
| --- | --- |
| 知识分块 `search`（`tsvector`） | 关键词检索必须能读到词元 |
| 知识分块 `embedding` | 向量检索必须能算距离 |
| `title`、`name` 等展示字段 | 列表展示与排序语义 |
| 标签规则 `tags`、样例 JSON 中的非敏感片段 | 规则求值与样例校验 |

若部署环境要求「正文不得以任何形式明文落库」，需要评估 `tsvector` 列的合规性：当前实现下分块内容会以词元形式存在。

---

## 12. 失败模式与降级

| 失败点 | 现象 | 原因 | 处置 |
| --- | --- | --- | --- |
| 密码本文件缺失 / 大小不符 | 启动失败，错误含字节数 | `LoadPasswordBookFromFile` 严格校验 65536 | 恢复文件（权限 0600），禁止改大小 |
| 未配置密码本 | 启动成功但 stderr 告警 | 回退内置密码本（仅开发便利） | 生产必须配置独立密码本 |
| `source=config` 未填主密钥 | 配置校验失败 | `required_if=Source config` | 补 `parent_secret_key` |
| 主密钥强度不足 | 配置校验失败 | `secretKey` 规则（≥32 字节 / 拒绝占位值） | 生成随机密钥 |
| `source=kms` 未填命令 | 启动失败：`crypto.kms.command is required` | `NewKMSSecretKeyProvider` | 补 argv |
| KMS 命令超时 | 启动失败：`timed out after 10s` | 凭据或网络不可达 | 修凭据 / 调 `timeout` |
| KMS 输出空 | 启动失败：`returned empty secret key` | 脚本把结果写到了 stderr | 修脚本 |
| 解密报 `ciphertext too short` | 该字段读失败 | 列值不是合法密文（明文直写 / 长度 < 28） | 排查写路径是否用了 map 更新 |
| 解密报认证失败 | 该字段读失败 | 主密钥或密码本与写入时不一致 | 回滚主密钥与密码本 |
| 摘要不匹配 | 去重 / 陈旧判定异常 | 同上，或摘要改成了裸 sha256 | 回滚实现与密钥 |
| 密钥派生 panic | 进程崩溃 | `offset + max(16,length) > 65536` | 修正 offset，跑守卫测试 |
| 对象解密失败 | 下载 / 预览失败 | 上传与读取用了不同字段密钥 | 统一 `cryptoKey` 参数来源 |

区分「解密失败」与「读不到值」很重要：前者返回错误，后者返回零值。排查时先确认列里有没有字节。

---

## 13. 关键不变量

1. **标签与类型必须一一绑定**：`crypto` ↔ `serializer.Crypto`（指针），`hash` ↔ `serializer.Hash`，`s3crypto` ↔ `serializer.S3Crypto`；守卫测试按 AST 检查。
2. **一个字段只能带一种标签**；声明了对应序列化类型的字段不得缺少标签。
3. **`offset` 在 `crypto` / `hash` / `s3crypto` 之间全局唯一**，且 `offset + max(16, length) <= 65536`。
4. **`hash` 与 `s3crypto` 标签不得带 `mode`**：算法在代码中固定，标签只声明密钥派生参数。
5. **加密列必须可空**，空值语义为 `NULL`（`crypto`）或空串（`hash` / `s3crypto`）。
6. **加密字段更新必须走结构体 + `Select`**，禁止用 map 更新。
7. **`Scan` 到本地结构体必须内嵌模型**，否则静默拿到密文。
8. **摘要必须在写库前预计算**，序列化器不做计算。
9. **S3 序列化器不做 I/O**，对象读写在业务层显式调用。
10. **同一对象的上传、读取、删除使用同一字段密钥**。
11. **对象键内租户必须等于目标记录租户**，字段级权限不隐含对象级权限。
12. **密码本显式配置时失败关闭**，不得回退内置密码本。
13. **主密钥来源只允许 `config` 与 `kms`**，未知取值启动失败。

---

## 14. 已知不足与改进建议

1. **没有密钥版本，轮换等于数据重加密**。现象：改主密钥或换密码本后历史密文全部不可读；原因：密文不自描述、读路径无回退；影响：任何密钥合规动作都要求停机；建议：在密文前加 1 字节 key id 前缀（或增加伴随列），读路径按 id 选密钥，为重加密任务留出窗口。
2. **每次 `Scan`/`Value` 都重新派生密钥**。现象：批量查询大量加密列时 HKDF 调用次数与「行数 × 加密列数」成正比；原因：`DeriveChildKey` 无缓存；影响：批量接口 CPU 偏高；建议：按 `(Offset, Length)` 做进程内 LRU 缓存（密钥是派生结果，缓存不增加持久化风险），或按连接生命周期缓存。
3. **`MarshalJSON` 只输出密文，`Value()` 只输出明文**，两者语义不对称。现象：同一结构体在「详情接口」与「业务读取」下给出不同观感；原因：为兼顾前端「密文回传 + 明文接口解密」；影响：新增字段时容易误判返回值；建议：在 Out 层显式区分 `cipher` 与 `plaintext` 字段名，或给前端契约补文档约束。
4. **固定偏移不在守卫范围内**。`s3.CryptoKeyOffset = 43036` 与 `vtab` 的 44550 由常量硬编码，只有各自的单测做过边界检查，没有与 54 个标签 offset 的联合唯一性校验。建议把固定偏移登记到同一张表并纳入守卫测试。
5. **审计与解密权限的粒度不匹配**。谁能看明文由 `plaintext:*` 权限点决定，但没有任何「谁在什么时候查看了哪个字段的明文」的记录。建议为明文查看接口增加审计事件（操作人、模型、字段、目标 ID、时间），这是敏感数据场景的常见合规要求。
6. **`Crypto` 使用 `unsafe.Pointer` 写 unexported 字段**。这是 Go 1.22+ 下 `reflect.Set` 对只读字段的限制所致的变通。若未来 Go 版本收紧 `unsafe` 语义，需要改为导出字段 + 自定义类型，或改为 `Crypto` 提供内部 setter 由序列化器通过接口调用。建议在升级 Go 版本时把这条列为回归检查项。
7. **S3 对象没有服务端加密作为第二层**。当前完全依赖应用层 zstd + AES-GCM。若桶本身被设置为私有但无 SSE，运维侧误配（如公开读）会让密文直接可下载。建议在部署文档中明确要求开启桶级 SSE 与最小权限策略。
8. **`hash` 摘要可作为等值 oracle**。虽然摘要带密钥，但同一密钥下「猜明文 → 算摘要 → 比对」在离线场景仍可行（成本取决于明文熵）。对低熵字段（如手机号、身份证）不应仅靠摘要去标识化，需要额外加盐或直接加密。

---

## 15. 源码索引

| 主题 | 文件 |
| --- | --- |
| 标签解析与密钥派生入口 | `internal/pkg/crypto/field.go` |
| 密钥派生（HKDF） | `internal/pkg/crypto/key/keyderivation.go` |
| 主密钥提供者（config / kms） | `internal/pkg/crypto/key/provider.go`、`config.go` |
| 密码本加载 | `internal/pkg/crypto/key/password_book.go` |
| AES-GCM 模式与注册表 | `internal/pkg/crypto/mode/aes_gcm.go`、`mode.go` |
| 压缩 + 加密管道 | `internal/pkg/crypto/combine/combine.go`、`pipeline.go`、`cryptor.go` |
| 加密序列化器 | `internal/pkg/serializer/crypto.go` |
| 摘要序列化器 | `internal/pkg/serializer/hash.go` |
| S3 键序列化器 | `internal/pkg/serializer/s3crypto.go` |
| 字段标签守卫测试 | `internal/pkg/crypto/field_offset_test.go` |
| 密钥派生装配 | `internal/app/provider/crypto.go` |
| 全局初始化 | `internal/cmd/root.go` |
| 密码本生成命令 | `internal/cmd/crypto.go` |
| S3 客户端与默认密钥 | `internal/pkg/s3/client.go`、`config.go` |
| 对象键租户约定 | `internal/pkg/s3/key.go` |
| 对象缓存（字段密钥传参） | `internal/pkg/s3/objectcache.go` |
| 加密临时对象 | `internal/pkg/s3/zkcn.go` |
| SQLite 专属密钥 | `internal/pkg/sqlitevtab/vtab/sqlite_file.go` |
| 明文查看与字段权限点 | `internal/adapter/http/views/plaintext/plaintext.go` |
| 标签规则解密授权 | `internal/domain/tagengine` |
| 加密字段定义（模型） | `internal/models/ai/document.go`、`session.go`、`memory.go`、`llm.go`、`agent_run.go` |
| 加密字段定义（网络） | `internal/models/network/http.go`、`http2.go`、`ipv4.go`、`ipv6.go`、`tcp.go`、`udp.go` |
| 加密字段定义（平台） | `internal/models/core/user.go`、`access_key.go`、`datasource.go`、`notification.go` |
| 列类型与注释 | `internal/migrations/core/001_init.sql`、`internal/migrations/raw/001_init.sql` |
| KMS 接入操作指南 | `docs/curated/how-to/configure-kms.md` |
