// Package decrypt 在采集侧用 NSS keylog 解密 TLS 流量，把应用数据重写为明文 TCP 帧，
// 使下游分析链路无需实现 TLS 即可看到明文协议。
//
// # 与采集链路的关系
//
// 解密不是抓包设备的一部分，而是 wire.Wire 的一层装饰器：启用 capture.decrypt 时，
// CaptureClient 创建 Manager，再用 wire.NewDecryptWire 包装真实抓包设备。装饰器负责把
// Manager 的 0..N 帧输出适配成 Wire 的单帧读取接口，因此 capturer 与 dump 只面对统一的
// wire.Wire，不感知解密。
//
// Manager 的所有方法只由 dump 协程串行调用，包内流状态因此无需加锁；只有统计计数器使用
// 原子量，允许 --stats-print 的统计协程并发读取。帧所有权也遵循同一约定：Process 可以直接
// 返回当前 wire 缓冲中的帧，由调用方在下次读取前消费；超出单帧的结果由装饰器深拷贝排队。
//
// # 整体结构
//
// 包内按一条处理流水线组织，各文件只依赖相邻环节，互不反向引用：
//
//   - manager.go：流程编排与流状态机。归一化五元组、判定 TCP/TLS、缓存等待、驱动探测与
//     激活、按序重放、预算淘汰、keylog 周期检查；对外只暴露 Process / ReloadKeys / Stats / Close。
//   - stream.go：单方向 TCP 重组，处理乱序、重传、32 位序号回绕与捕获时间映射。
//   - framing.go：把有序 TCP 字节流切成完整 TLS 记录，处理跨段记录与协议长度上限。
//   - handshake.go：跨记录组装握手消息，解析 ClientHello/ServerHello 的 random、套件、
//     协商版本与 encrypt_then_mac/early_data 扩展，并识别 Finished 与 TLS1.3 KeyUpdate。
//   - keylog.go：解析 NSS keylog 条目（CLIENT_RANDOM 与 TLS1.3 traffic secret 标签），
//     支持文件增量热加载；增量读取前用已读区间尾部的锚点确认文件未被改写，
//     copytruncate 后即使新内容已长过旧偏移也会转为全量合并；轮转、裁剪或原地重写后
//     保留已加载的历史密钥，并受条目上限约束。密钥只驻留内存，不进入日志。
//   - suite.go：密码套件登记表，声明适用版本、PRF/MAC 哈希与记录保护形态（GCM/CBC/CCM/ChaCha20）。
//   - kdf.go：TLS1.0/1.1 的 MD5+SHA1 组合 PRF、TLS1.2 PRF 与 TLS1.3 HKDF-Expand-Label，
//     派生主密钥、密钥块与 traffic key。
//   - decoder.go：按协商版本把记录分派给 TLS1.0~1.2 或 TLS1.3 单向状态机。
//   - tls12.go / tls13.go：各自版本的记录解密，维护序号、nonce、AAD、AEAD/MAC 校验
//     （CBC 含 TLS1.0 隐式 IV 与 RFC 7366 encrypt-then-MAC），
//     TLS1.3 还负责 handshake/app epoch 切换与 KeyUpdate。
//   - sequencer.go：维护输出侧明文序号空间，补发 SYN/SYN-ACK/第三次 ACK 与 FIN/RST，
//     保证重写后的帧能被 TCP 解析器按序还原。
//   - rewriter.go：解析原帧的链路/IP/TCP 头模板，据此合成与采集链路同类型的明文帧，
//     并重算长度与校验和。
//   - stats.go：Manager 的原子计数器与 StatsSnapshot 快照。
//   - errors.go：包级哨兵错误与认证失败错误类型，供 errors.Is 分类使用。
//
// # 一帧的处理流程
//
// wire.RawPacket 进入 Manager.Process 后依次经过：
//
//  1. 解析帧模板并归一化五元组，定位双向流与方向；
//  2. 非 IP/TCP、畸形或截断帧、以及确认不是 TLS 的明文流直接原样放行（passthrough）；
//  3. 识别为 TLS 后进入 awaiting-key：深拷贝原始帧，按序重组 TCP 并切出完整记录缓存，
//     同时解析 Hello 得到 probeInfo；
//  4. 密钥齐备即激活为 decrypting：按记录首次到达的全局顺序解密（避免先解某一方向破坏
//     TLS1.3 状态），再经 sequencer 生成握手补发帧与明文帧；
//  5. 激活后原始密文帧全部丢弃，只输出合成帧；FIN/RST 转换为对应的结束帧。
//
// 无法解密（等待密钥超时、缺少密钥条目、握手畸形、版本或套件不支持、单流预算超限）的流
// 进入 dropped 或 broken，后续原始密文不再上传：采集侧只保留能产生明文的数据，避免上传
// 无法使用的抓包内容。
//
// # 流状态机
//
// 每条双向流最多经历一次状态迁移：
//
//	unknown      尚未确认 TLS，按帧透传并识别首个 TLS 记录
//	awaiting-key 已确认 TLS，缓存原始帧与记录，等待 keylog 命中
//	decrypting   密钥就绪，只输出合成明文帧
//	passthrough  确认非 TLS 明文，后续帧直接放行
//	broken       记录认证或协议状态校验失败，后续帧丢弃
//	dropped      确认是 TLS 但无法解密，密文在采集侧丢弃
//	closed       已写出 RST，后续帧静默丢弃
//
// keylog 热加载按 managerMaintenanceInterval（1s）限频；等待密钥超过 KeyWaitTimeout
// 即进入 dropped。五元组被复用时，Manager 会按序号判断并重置旧流，避免把两条连接混在一起。
//
// # 资源与安全边界
//
//   - 单流缓冲上限 MaxPendingBytes，全局缓冲上限 MaxBufferedBytes；全局预算超限时淘汰
//     最久未活动的流，等待阶段的探测前缀也计入预算。
//   - keylog 索引上限为 65536 条：写入侧滚动裁剪时，全量重建会把新文件合并进已有索引，
//     保留轮转前加载的密钥以服务仍在传输的连接；超过上限则按插入顺序淘汰最旧密钥。
//   - keylog 增量读取前会回读已读区间尾部 64 字节锚点，识别 copytruncate 等原地改写，
//     避免从错误偏移继续读取造成行错位。
//   - 配置 keylogArchiveGlob 时，轮转场景还会从匹配的归档文件中补读截断前尚未读取的密钥；
//     归档数量与单文件读取大小受 MaxFiles/MaxBytes 限制，已合并的归档按身份去重。
//   - keylog 路径为空、文件不可读或没有任何受支持条目时 NewManager 直接失败，
//     不静默退化为只抓密文。
//   - 帧模板只复制原始头部布局，不修改原始帧；合成帧的数据由本包分配，其余帧仍归 wire 所有。
package decrypt
