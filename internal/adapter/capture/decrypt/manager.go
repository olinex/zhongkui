package decrypt

import (
	"bytes"
	"encoding/binary"
	"net"
	"sort"
	"strings"
	"time"

	// 第三方
	"github.com/gopacket/gopacket/layers"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
	pkgtls "zhongkuisec.com/zhongkui/internal/pkg/tls"
)

const (
	// defaultManagerMaxFlows 是默认同时跟踪的双向流数量上限。
	defaultManagerMaxFlows = 4096
	// defaultManagerMaxPendingBytes 是默认单流等待与重组缓冲上限（1 MiB）。
	defaultManagerMaxPendingBytes int64 = 1 << 20
	// defaultManagerMaxBufferedBytes 是默认全局缓冲上限（256 MiB），超限时淘汰最久未活动的流。
	defaultManagerMaxBufferedBytes int64 = 256 << 20
	// defaultManagerKeyWaitTimeout 是默认等待 keylog 命中的最长时间。
	defaultManagerKeyWaitTimeout = 10 * time.Second
	// defaultManagerIdleTimeout 是默认的流空闲淘汰时间。
	defaultManagerIdleTimeout = 30 * time.Second

	// managerProbeBytesLimit 限制每个方向为 Hello 探测保留的有序前缀长度。
	managerProbeBytesLimit = 64 << 10
	// managerMaintenanceInterval 限制 keylog 检查与全表清理频率。
	managerMaintenanceInterval = time.Second
)

// ManagerConfig 是解密流管理器配置。
type ManagerConfig struct {
	// KeyLogPath 是 NSS keylog 文件路径，NewManager 会先完成首次加载。
	KeyLogPath string
	// KeyLogArchiveGlob 是轮转归档 keylog 的通配符；为空时不跟随归档。
	KeyLogArchiveGlob string
	// KeyLogArchiveMaxFiles 是单次轮转最多回读的归档文件数；小于等于 0 时使用 4。
	KeyLogArchiveMaxFiles int
	// KeyLogArchiveMaxBytes 是单个归档的最大读取字节数；小于等于 0 时使用 64 MiB。
	KeyLogArchiveMaxBytes int64
	// LinkType 是采集链路类型，用于解析帧和生成同类型合成帧。
	LinkType layers.LinkType
	// MaxFlows 是最大跟踪流数；小于等于 0 时使用 4096。
	MaxFlows int
	// MaxPendingBytes 是单流原始缓存、乱序、记录分帧、探测前缀与待重放记录的保守上限；小于等于 0 时使用 1 MiB。
	MaxPendingBytes int64
	// MaxBufferedBytes 是全部流合计的缓冲上限，应不小于 MaxPendingBytes；超限时淘汰最久未活动的流；小于等于 0 时使用 256 MiB。
	MaxBufferedBytes int64
	// KeyWaitTimeout 是进入 awaiting-key 后等待密钥的最长时间；小于等于 0 时使用 10s。
	KeyWaitTimeout time.Duration
	// IdleTimeout 是流最近一次活动后的保留时间；小于等于 0 时使用 30s。
	IdleTimeout time.Duration
	// Logger 是可选日志器；nil 时不输出日志。
	Logger *logging.Logger
	// Now 是可注入时钟；nil 时使用 time.Now。
	Now func() time.Time
}

// managerFlowState 是双向流在解密生命周期中的状态。
type managerFlowState uint8

const (
	// managerFlowUnknown 表示尚未观察到首个带载荷包。
	managerFlowUnknown managerFlowState = iota
	// managerFlowAwaitingKey 表示已识别 TLS，正在缓存原始帧并等待密钥。
	managerFlowAwaitingKey
	// managerFlowDecrypting 表示密钥就绪，只输出合成明文帧。
	managerFlowDecrypting
	// managerFlowPassthrough 表示明文流不再解析，后续原始帧直接放行。
	managerFlowPassthrough
	// managerFlowBroken 表示解密或协议失败，后续帧全部丢弃。
	managerFlowBroken
	// managerFlowClosed 表示已写出 RST，后续帧静默丢弃。
	managerFlowClosed
	// managerFlowDropped 表示流已确认是 TLS 但无法解密，原始密文在采集侧直接丢弃、不再上传。
	managerFlowDropped
)

// managerFlowKey 是归一化双向五元组。IP 统一为 16 字节表示，
// 两个端点按 IP、端口字典序排列，dir=0 指向较小端点，dir=1 指向较大端点。
type managerFlowKey struct {
	ipA   [16]byte
	ipB   [16]byte
	portA uint16
	portB uint16
}

// pendingTLSRecord 是等待密钥期间保存的完整记录副本。
type pendingTLSRecord struct {
	// order 是记录被分帧出来的全局顺序，用于跨方向稳定重放。
	order uint64
	// dir 是记录所属的归一化方向。
	dir int
	// record 保存记录类型、版本、时间戳和独立的密文载荷副本。
	record tlsRecord
}

// managerDirection 保存一个方向的 TCP 序号、模板和有序分帧状态。
type managerDirection struct {
	// template 是该方向首个可用帧的独立头部模板。
	template *frameTemplate
	// firstTime 是该方向首个已见帧时间，用于缺失握手的时间戳。
	firstTime time.Time
	// isn 是观察到或由首个载荷推断的初始序列号。
	isn uint32
	// isnSet 表示 isn 已由 SYN 或首个载荷确定。
	isnSet bool
	// synWritten 表示真实 SYN/SYN-ACK 已在 unknown 阶段原样写出。
	synWritten bool
	// finHandled 表示该方向已经生成过 FIN。
	finHandled bool

	// reassembler 在首个载荷到达时按 isn+1 或首包 seq 初始化。
	reassembler *tcpReassembler
	// framer 持续消费该方向的有序 TCP 字节。
	framer *recordFramer
	// probe 保存最多 managerProbeBytesLimit 的有序 TLS 前缀。
	probe []byte
	// completedRecordBytes 是已完整交给 framer 的记录总字节数，用于定位末字节时间。
	completedRecordBytes uint64
}

// managerFlow 是一条双向流的全部状态。
type managerFlow struct {
	// key 是所属归一化五元组，便于淘汰时删除 map 项。
	key managerFlowKey
	// state 是当前流状态。
	state managerFlowState
	// dirs 是两个归一化方向的状态。
	dirs [2]managerDirection
	// clientDir 是客户端方向；未知时默认 0，Hello 探测可纠正。
	clientDir int
	// thirdAckWritten 表示真实第三次握手 ACK 已原样写出。
	thirdAckWritten bool
	// lastSeen 是最近一次收到该流帧的时间。
	lastSeen time.Time
	// waitingSince 是进入 awaiting-key 的时间。
	waitingSince time.Time

	// cached 是 awaiting 阶段按到达顺序保存的原始帧深拷贝。
	cached []*wire.RawPacket
	// cachedBytes 是 cached 中 Data 的总长度。
	cachedBytes int64
	// buffered 是该流当前计入全局预算的缓冲字节数，由 syncFlowBuffer 维护。
	buffered int64
	// pendingRecords 是等待激活时按全局顺序保存的 TLS 记录。
	pendingRecords []pendingTLSRecord
	// pendingRecordBytes 是 pendingRecords 中密文载荷总长度。
	pendingRecordBytes int64

	// probeInfo 是成功解析的双向 Hello 信息；密钥未齐时可重复创建解码器。
	probeInfo *tlsHandshakeInfo
	// decoder 在激活成功后负责后续记录解密。
	decoder *tlsDecoder
	// sequencer 维护明文序号空间和握手补发状态。
	sequencer *flowSequencer
}

// Manager 管理多条 TCP 流的 TLS 识别、等待、解密、丢弃与淘汰。
//
// 按设计所有方法通常由同一个 dump 协程调用；统计计数器使用原子量，
// 允许统计读取方并发调用 Stats。Manager 不关闭 keylog 文件，因为加载器每次读取后即关闭。
type Manager struct {
	// cfg 是已填充默认值的配置副本。
	cfg ManagerConfig
	// now 返回当前时间，测试可注入虚拟时钟。
	now func() time.Time
	// keys 是当前有效密钥索引。
	keys *KeyLog
	// keyFile 负责首次全量加载与后续增量读取。
	keyFile *KeyLogFile

	// flows 保存当前跟踪的全部流。
	flows map[managerFlowKey]*managerFlow
	// totalBuffered 是全部流当前计入全局预算的缓冲字节数之和。
	totalBuffered int64
	// pendingOut 保存 ReloadKeys 或周期检查提前生成、待下次 Process 带出的帧。
	pendingOut []*wire.RawPacket
	// nextRecordOrder 是全局记录到达序号。
	nextRecordOrder uint64

	// unsupportedLink 表示已确认链路类型全局不受支持，后续不再解析。
	unsupportedLink bool
	// lastKeyCheck 是上次周期 keylog 检查时间。
	lastKeyCheck time.Time
	// lastCleanup 是上次全表空闲扫描时间。
	lastCleanup time.Time
	// lastWarn 是上次 keylog 重载失败日志时间。
	lastWarn time.Time
	// hasWarned 表示至少输出过一次重载失败警告，避免零值时钟导致限流失效。
	hasWarned bool
	// closed 表示 Manager 已关闭，关闭后 Process 只透传。
	closed bool

	// counters 保存原子统计。
	counters managerCounters
}

// NewManager 创建流管理器并强制完成首次 keylog 加载。
// 文件不存在、不可读或没有受支持条目时返回错误；错误不包含密钥行内容。
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.MaxFlows <= 0 {
		cfg.MaxFlows = defaultManagerMaxFlows
	}
	if cfg.MaxPendingBytes <= 0 {
		cfg.MaxPendingBytes = defaultManagerMaxPendingBytes
	}
	if cfg.MaxBufferedBytes <= 0 {
		cfg.MaxBufferedBytes = defaultManagerMaxBufferedBytes
	}
	if cfg.KeyWaitTimeout <= 0 {
		cfg.KeyWaitTimeout = defaultManagerKeyWaitTimeout
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = defaultManagerIdleTimeout
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	if strings.TrimSpace(cfg.KeyLogPath) == "" {
		return nil, errors.New("decrypt: keylog path is required")
	}

	keyFile := NewKeyLogFileWithArchive(cfg.KeyLogPath, KeyLogArchiveConfig{
		Glob:     cfg.KeyLogArchiveGlob,
		MaxFiles: cfg.KeyLogArchiveMaxFiles,
		MaxBytes: cfg.KeyLogArchiveMaxBytes,
		Logger:   cfg.Logger,
	})
	keys, err := keyFile.Load()
	if err != nil {
		return nil, err
	}
	current := now()
	return &Manager{
		cfg:          cfg,
		now:          now,
		keys:         keys,
		keyFile:      keyFile,
		flows:        make(map[managerFlowKey]*managerFlow),
		lastKeyCheck: current,
		lastCleanup:  current,
	}, nil
}

// Process 处理一个原始抓包帧，返回 0..N 个需要写入 pcap 的自有或当前帧。
//
// 无法识别为可解密 TCP 的帧原样返回；awaiting-key 的帧不会立即返回；
// decrypting 的原始帧全部丢弃，只返回合成明文、握手或结束帧。
func (m *Manager) Process(pkt *wire.RawPacket) []*wire.RawPacket {
	if m == nil {
		return []*wire.RawPacket{pkt}
	}
	now := m.now()
	out := m.takePendingOut()
	if m.closed {
		return appendFrame(out, pkt)
	}

	if pkt == nil {
		m.maybeReloadKeys(now, &out)
		m.maybeCleanup(now)
		return out
	}
	if m.unsupportedLink {
		m.maybeCleanup(now)
		return appendFrame(out, pkt)
	}

	tmpl, err := parseFrameTemplate(pkt.Data, m.cfg.LinkType)
	if err != nil {
		// 链路类型本身不受支持时全局停止解析；非 IP/TCP、IP 分片、畸形或截断头部
		// 仅透传当前帧，不改变后续帧的处理策略。
		if errors.Is(err, errUnsupportedLink) {
			m.unsupportedLink = true
		}
		m.maybeCleanup(now)
		return appendFrame(out, pkt)
	}

	key := makeManagerFlowKey(tmpl)
	flow := m.flows[key]
	if flow == nil {
		flow = m.createFlow(key, now)
	} else if flags := pkt.Data[tmpl.tcpOffset+13]; flags&rewriterTCPFlagSYN != 0 && flags&rewriterTCPFlagACK == 0 {
		seq := binary.BigEndian.Uint32(pkt.Data[tmpl.tcpOffset+4 : tmpl.tcpOffset+8])
		if m.shouldResetForReuse(flow, seq) {
			// 同一五元组被新连接复用：旧流已处于终态、解密中或明文透传时，
			// 新 SYN 必须重置状态，否则会被终态分支静默吞掉。
			m.resetFlowForReuse(flow)
		}
	}
	// 当前帧处理完统一刷新该流的预算占用；超限时淘汰最久未活动的流。
	defer func() {
		m.syncFlowBuffer(flow)
		m.enforceBufferBudget()
	}()
	// 先刷新当前流活动时间再执行清理，避免空闲超时边界上把刚到达的包误判为过期。
	flow.lastSeen = now
	dir := managerPacketDirection(key, tmpl)
	d := &flow.dirs[dir]
	if d.template == nil {
		d.template = tmpl
	}
	if d.firstTime.IsZero() {
		d.firstTime = pkt.CaptureInfo.Timestamp
		if d.firstTime.IsZero() {
			d.firstTime = now
		}
	}
	m.maybeReloadKeys(now, &out)
	m.maybeCleanup(now)

	payloadEnd, frameValid := managerFramePayloadEnd(pkt, tmpl)
	if !frameValid {
		switch flow.state {
		case managerFlowAwaitingKey:
			// 已确认 TLS 的流遇到截断后无法继续解密，原始密文在采集侧直接丢弃。
			m.dropFlow(flow)
		case managerFlowDecrypting:
			m.breakFlow(flow)
		case managerFlowUnknown:
			if managerLooksLikeTLS(managerAvailablePayload(pkt, tmpl)) {
				// 截断包已露出 TLS 记录头时，该流同样属于无法解密的密文流，直接丢弃。
				flow.state = managerFlowAwaitingKey
				flow.waitingSince = now
				m.counters.flowsAwaitingKey.Add(1)
				m.dropFlow(flow)
				break
			}
			m.markPassthrough(flow)
			out = appendFrame(out, pkt)
		case managerFlowPassthrough:
			out = appendFrame(out, pkt)
		case managerFlowBroken, managerFlowClosed, managerFlowDropped:
			// 失败/关闭/策略丢弃的流即使出现截包也不能重新放行原始密文。
		}
		return out
	}

	seq := binary.BigEndian.Uint32(pkt.Data[tmpl.tcpOffset+4 : tmpl.tcpOffset+8])
	flags := pkt.Data[tmpl.tcpOffset+13]
	payload := pkt.Data[tmpl.tcpOffset+tmpl.tcpHeaderLen : payloadEnd]
	// SYN 本身占用一个序号；极少数 SYN+payload 的数据从 seq+1 开始。
	payloadSeq := seq
	if flags&rewriterTCPFlagSYN != 0 && len(payload) > 0 {
		payloadSeq++
	}

	switch flow.state {
	case managerFlowUnknown:
		out = append(out, m.processUnknown(flow, dir, pkt, seq, flags, payload, payloadSeq, now)...)
	case managerFlowAwaitingKey:
		out = append(out, m.processAwaiting(flow, dir, pkt, flags, payload, payloadSeq, now)...)
	case managerFlowDecrypting:
		out = append(out, m.processDecrypting(flow, dir, flags, payload, payloadSeq, pkt.CaptureInfo.Timestamp)...)
	case managerFlowPassthrough:
		out = appendFrame(out, pkt)
	case managerFlowBroken, managerFlowClosed, managerFlowDropped:
		// 失败、已关闭或策略丢弃的流不再向 pcap 回灌任何密文或状态包。
	}
	return out
}

// ReloadKeys 强制增量/全量检查 keylog，并重试所有 awaiting-key 流。
// 返回重试期间生成的合成帧，以及此前滞留的 pendingOut；调用方负责写出。
func (m *Manager) ReloadKeys() []*wire.RawPacket {
	if m == nil || m.closed {
		return nil
	}
	now := m.now()
	beforeLen, beforeLines := m.keys.Len(), m.keys.SupportedLines()
	keys, err := m.keyFile.Reload()
	if err != nil {
		m.warnReloadFailure(now, err)
	} else if keys != nil {
		m.keys = keys
	}
	if err == nil && (m.keys.Len() != beforeLen || m.keys.SupportedLines() != beforeLines) {
		m.retryAllAwaiting(now)
	} else if err == nil {
		// 分片边界的强制检查也重试一次，覆盖密钥已写入但文件状态未变化的边缘情况。
		m.retryAllAwaiting(now)
	}
	return m.takePendingOut()
}

// Stats 返回当前累计统计快照。
func (m *Manager) Stats() StatsSnapshot {
	if m == nil {
		return StatsSnapshot{}
	}
	return m.counters.snapshot()
}

// Close 释放对流表、缓存和待输出帧的引用。重复调用安全。
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.closed = true
	m.flows = nil
	m.pendingOut = nil
	m.totalBuffered = 0
	m.keys = nil
	m.keyFile = nil
}

// processUnknown 处理尚未确认 TLS 的流，返回应立即原样写出的帧。
func (m *Manager) processUnknown(
	flow *managerFlow,
	dir int,
	pkt *wire.RawPacket,
	seq uint32,
	flags uint8,
	payload []byte,
	payloadSeq uint32,
	now time.Time,
) []*wire.RawPacket {
	syn := flags&rewriterTCPFlagSYN != 0
	ackFlag := flags&rewriterTCPFlagACK != 0
	if !syn && ackFlag && !flow.thirdAckWritten && dir == flow.clientDir &&
		flow.dirs[0].synWritten && flow.dirs[1].synWritten {
		// 首个携带数据的 c2s ACK 也可能同时承担第三次握手 ACK。
		flow.thirdAckWritten = true
	}

	if syn {
		m.recordSYN(flow, dir, seq, ackFlag)
		if len(payload) == 0 {
			flow.dirs[dir].synWritten = true
			return []*wire.RawPacket{pkt}
		}
		// SYN 携带 TLS 载荷时不能直接写出，否则会把密文带入明文序号空间。
	} else if len(payload) == 0 {
		if ackFlag && !flow.thirdAckWritten && dir == flow.clientDir &&
			flow.dirs[0].synWritten && flow.dirs[1].synWritten {
			flow.thirdAckWritten = true
		}
		return []*wire.RawPacket{pkt}
	}

	if !managerLooksLikeTLS(payload) {
		m.markPassthrough(flow)
		return []*wire.RawPacket{pkt}
	}

	flow.state = managerFlowAwaitingKey
	flow.waitingSince = now
	m.counters.flowsAwaitingKey.Add(1)
	m.cacheRawFrame(flow, pkt)

	ordered, err := m.feedDirection(flow, dir, payloadSeq, payload, pkt.CaptureInfo.Timestamp)
	if err != nil {
		m.dropFlow(flow)
		return nil
	}
	if flow.cachedBytes > m.cfg.MaxPendingBytes || m.bufferedUsage(flow) > m.cfg.MaxPendingBytes {
		m.dropFlow(flow)
		return nil
	}
	if ordered {
		return m.tryActivateFlow(flow)
	}
	return nil
}

// processAwaiting 缓存当前原始帧并消费其有序载荷；密钥就绪时返回握手与明文帧。
func (m *Manager) processAwaiting(
	flow *managerFlow,
	dir int,
	pkt *wire.RawPacket,
	flags uint8,
	payload []byte,
	payloadSeq uint32,
	now time.Time,
) []*wire.RawPacket {
	if now.Sub(flow.waitingSince) >= m.cfg.KeyWaitTimeout {
		// 超时仍无密钥说明该 TLS 流无法解密，采集侧直接丢弃，不再上传无法使用的密文。
		m.dropFlow(flow)
		return nil
	}

	m.cacheRawFrame(flow, pkt)
	ordered, err := m.feedDirection(flow, dir, payloadSeq, payload, pkt.CaptureInfo.Timestamp)
	if err != nil {
		m.dropFlow(flow)
		return nil
	}
	if flow.cachedBytes > m.cfg.MaxPendingBytes || m.bufferedUsage(flow) > m.cfg.MaxPendingBytes {
		m.dropFlow(flow)
		return nil
	}
	if !ordered && flow.probeInfo == nil {
		return nil
	}

	out, _, terminal := m.tryActivateFlowResult(flow)
	if terminal && flow.state == managerFlowDecrypting {
		// 当前包的载荷已经在等待阶段喂过，这里只处理 FIN/RST 控制位。
		control, controlErr := m.handleDecryptingControl(flow, dir, flags, pkt.CaptureInfo.Timestamp)
		out = append(out, control...)
		if controlErr != nil {
			m.breakFlow(flow)
		}
	}
	return out
}

// processDecrypting 消费密文并丢弃全部原始帧，只返回解密和结束控制生成的帧。
func (m *Manager) processDecrypting(
	flow *managerFlow,
	dir int,
	flags uint8,
	payload []byte,
	payloadSeq uint32,
	ts time.Time,
) []*wire.RawPacket {
	out := make([]*wire.RawPacket, 0)
	_, err := m.feedDirectionCollect(flow, dir, payloadSeq, payload, ts, &out)
	if err != nil {
		m.noteRecordFailure(err)
		m.breakFlow(flow)
		return out
	}
	if m.bufferedUsage(flow) > m.cfg.MaxPendingBytes {
		m.breakFlow(flow)
		return out
	}

	control, err := m.handleDecryptingControl(flow, dir, flags, ts)
	out = append(out, control...)
	if err != nil {
		m.breakFlow(flow)
	}
	return out
}

// recordSYN 记录方向的 ISN，并根据 SYN/SYN-ACK 确定客户端方向。
// 首个无 ACK 的 SYN 是客户端；若只先观察到 SYN-ACK，则其反向为客户端。
func (m *Manager) recordSYN(flow *managerFlow, dir int, seq uint32, ackFlag bool) {
	d := &flow.dirs[dir]
	if !d.isnSet {
		d.isn = seq
		d.isnSet = true
	}
	if ackFlag {
		flow.clientDir = 1 - dir
	} else {
		flow.clientDir = dir
	}
}

// feedDirection 在 awaiting 阶段喂入一个方向，并把完整记录保存到 pendingRecords。
func (m *Manager) feedDirection(
	flow *managerFlow,
	dir int,
	seq uint32,
	payload []byte,
	ts time.Time,
) (bool, error) {
	return m.feedDirectionCollect(flow, dir, seq, payload, ts, nil)
}

// feedDirectionCollect 是双向 feed 的共同实现。
// awaiting 时收集待重放记录；decrypting 时把生成的明文帧追加到 out。
func (m *Manager) feedDirectionCollect(
	flow *managerFlow,
	dir int,
	seq uint32,
	payload []byte,
	ts time.Time,
	out *[]*wire.RawPacket,
) (bool, error) {
	d := &flow.dirs[dir]
	if len(payload) == 0 {
		return false, nil
	}
	if d.reassembler == nil {
		expected := seq
		if d.isnSet {
			expected = d.isn + 1
		} else {
			d.isn = seq - 1
			d.isnSet = true
		}
		d.reassembler = newTCPReassembler(expected, m.cfg.MaxPendingBytes)
	}
	if d.framer == nil {
		d.framer = newRecordFramer(0)
	}

	ordered := false
	var feedErr error
	onRecord := func(rec tlsRecord) error {
		recordEnd := d.completedRecordBytes + tlsRecordHeaderBytes + uint64(len(rec.payload))
		if recordTS, ok := d.reassembler.timestampAt(recordEnd - 1); ok {
			rec.timestamp = recordTS
		}
		d.completedRecordBytes = recordEnd

		if flow.state == managerFlowAwaitingKey {
			recordCopy := rec
			recordCopy.payload = bytes.Clone(rec.payload)
			m.nextRecordOrder++
			flow.pendingRecords = append(flow.pendingRecords, pendingTLSRecord{
				order:  m.nextRecordOrder,
				dir:    dir,
				record: recordCopy,
			})
			flow.pendingRecordBytes += int64(len(recordCopy.payload))
			return nil
		}

		plain, err := flow.decoder.decryptRecord(dir == flow.clientDir, rec)
		if err != nil {
			return err
		}
		m.counters.recordsDecrypted.Add(1)
		if len(plain) == 0 {
			return nil
		}
		frame, err := flow.sequencer.data(dir == flow.clientDir, plain, rec.timestamp)
		if err != nil {
			return err
		}
		m.counters.plaintextBytes.Add(int64(len(plain)))
		*out = append(*out, frame)
		return nil
	}

	err := d.reassembler.feed(seq, payload, ts, func(chunk []byte, chunkTS time.Time) {
		if feedErr != nil {
			return
		}
		ordered = true
		if flow.state == managerFlowAwaitingKey {
			m.appendProbeBytes(d, chunk)
		}
		feedErr = d.framer.push(chunk, chunkTS, onRecord)
	})
	if err != nil {
		return ordered, err
	}
	if feedErr != nil {
		return ordered, feedErr
	}
	return ordered, nil
}

// appendProbeBytes 复制有序前缀到探测缓冲区，并限制最大保留长度。
func (m *Manager) appendProbeBytes(d *managerDirection, chunk []byte) {
	if len(d.probe) >= managerProbeBytesLimit {
		return
	}
	remaining := managerProbeBytesLimit - len(d.probe)
	take := min(remaining, len(chunk))
	d.probe = append(d.probe, chunk[:take]...)
}

// tryActivateFlow 在有新有序数据后尝试探测 Hello 并创建解码器。
func (m *Manager) tryActivateFlow(flow *managerFlow) []*wire.RawPacket {
	out, _, _ := m.tryActivateFlowResult(flow)
	return out
}

// tryActivateFlowResult 返回激活输出、是否已完成探测/解码尝试以及是否进入终态。
// terminal 在成功激活或转为 passthrough/broken 时为 true；errNeedMore 时为 false。
func (m *Manager) tryActivateFlowResult(flow *managerFlow) (out []*wire.RawPacket, activated bool, terminal bool) {
	defer m.syncFlowBuffer(flow)
	if flow.probeInfo == nil {
		info, err := m.probeFlowHandshake(flow)
		if err != nil {
			if errors.Is(err, errNeedMore) {
				return nil, false, false
			}
			// 已确认 TLS 但握手畸形或版本/套件不受支持，无法解密，采集侧直接丢弃。
			m.dropFlow(flow)
			return nil, false, true
		}
		flow.probeInfo = info
	}

	decoder, err := newTLSDecoder(flow.probeInfo, m.keys)
	if err != nil {
		if errors.Is(err, errNeedMore) {
			return nil, false, false
		}
		// 缺少可用密钥或版本/套件不受支持：原始密文不再上传。
		m.dropFlow(flow)
		return nil, false, true
	}

	flow.decoder = decoder
	flow.state = managerFlowDecrypting
	m.counters.flowsDecrypting.Add(1)
	flow.sequencer = newFlowSequencer()
	for dir := 0; dir < 2; dir++ {
		d := &flow.dirs[dir]
		isn := d.isn
		flow.sequencer.setISN(dir == flow.clientDir, isn, d.synWritten, d.template, d.firstTime)
	}
	if flow.thirdAckWritten {
		flow.sequencer.markThirdAck()
	}

	handshake, err := flow.sequencer.ensureHandshakeChecked()
	if err != nil {
		m.breakFlow(flow)
		return handshake, false, true
	}
	out = append(out, handshake...)

	// 按记录首次分帧的全局顺序重放，避免先解码某一方向的全部记录而破坏 TLS1.3 状态。
	sort.SliceStable(flow.pendingRecords, func(i, j int) bool {
		return flow.pendingRecords[i].order < flow.pendingRecords[j].order
	})
	for _, pending := range flow.pendingRecords {
		plain, decryptErr := flow.decoder.decryptRecord(pending.dir == flow.clientDir, pending.record)
		if decryptErr != nil {
			m.noteRecordFailure(decryptErr)
			m.breakFlow(flow)
			return out, false, true
		}
		m.counters.recordsDecrypted.Add(1)
		if len(plain) == 0 {
			continue
		}
		frame, buildErr := flow.sequencer.data(
			pending.dir == flow.clientDir,
			plain,
			pending.record.timestamp,
		)
		if buildErr != nil {
			m.breakFlow(flow)
			return out, false, true
		}
		m.counters.plaintextBytes.Add(int64(len(plain)))
		out = append(out, frame)
	}

	// 原始缓存和待重放记录从此不再需要；framer 中未完成的记录继续保留。
	flow.cached = nil
	flow.cachedBytes = 0
	flow.pendingRecords = nil
	flow.pendingRecordBytes = 0
	for dir := range flow.dirs {
		flow.dirs[dir].probe = nil
	}
	return out, true, true
}

// probeFlowHandshake 优先按当前客户端方向探测；方向不明确且另一方向是完整
// ClientHello 时交换客户端方向后重试。
func (m *Manager) probeFlowHandshake(flow *managerFlow) (*tlsHandshakeInfo, error) {
	client := flow.clientDir
	server := 1 - client
	info, err := probeTLSHandshake(flow.dirs[client].probe, flow.dirs[server].probe)
	if err == nil {
		return info, nil
	}
	if !errors.Is(err, errUnsupported) {
		return nil, err
	}

	other := 1 - client
	otherHello, otherErr := probeClientHelloRecord(flow.dirs[other].probe)
	if otherErr == nil && otherHello != nil {
		swappedServer := client
		info, swappedErr := probeTLSHandshake(flow.dirs[other].probe, flow.dirs[swappedServer].probe)
		if swappedErr == nil {
			flow.clientDir = other
			return info, nil
		}
		if errors.Is(swappedErr, errNeedMore) {
			// 另一方向已确认是 ClientHello，但 ServerHello 尚未收齐。
			flow.clientDir = other
			return nil, errNeedMore
		}
	}
	return nil, err
}

// handleDecryptingControl 将原始 FIN/RST 翻译到明文序号空间；原始控制包本身不写出。
func (m *Manager) handleDecryptingControl(flow *managerFlow, dir int, flags uint8, ts time.Time) ([]*wire.RawPacket, error) {
	if flags&rewriterTCPFlagFIN != 0 && !flow.dirs[dir].finHandled {
		frame, err := flow.sequencer.fin(dir == flow.clientDir, ts)
		if err != nil {
			return nil, err
		}
		flow.dirs[dir].finHandled = true
		return []*wire.RawPacket{frame}, nil
	}
	if flags&rewriterTCPFlagRST != 0 {
		frame, err := flow.sequencer.rst(dir == flow.clientDir, ts)
		if err != nil {
			return nil, err
		}
		flow.state = managerFlowClosed
		return []*wire.RawPacket{frame}, nil
	}
	return nil, nil
}

// dropFlow 丢弃无法解密的 TLS 流：清空全部缓冲并进入 dropped，后续帧不再上传。
// 丢弃的缓存密文载荷与待重放记录字节计入 droppedBytes，用于观察因无法解密而节省的上传量。
func (m *Manager) dropFlow(flow *managerFlow) {
	if flow == nil || flow.state == managerFlowDropped {
		return
	}
	flow.cachedBytes += flow.pendingRecordBytes
	m.counters.droppedBytes.Add(flow.cachedBytes)
	m.counters.flowsDropped.Add(1)
	m.clearFlowBuffers(flow)
	flow.state = managerFlowDropped
	m.syncFlowBuffer(flow)
}

// clearFlowBuffers 释放等待、记录与重组状态，不改变流状态。
func (m *Manager) clearFlowBuffers(flow *managerFlow) {
	flow.cached = nil
	flow.cachedBytes = 0
	flow.pendingRecords = nil
	flow.pendingRecordBytes = 0
	flow.probeInfo = nil
	flow.decoder = nil
	for dir := range flow.dirs {
		flow.dirs[dir].reassembler = nil
		flow.dirs[dir].framer = nil
		flow.dirs[dir].probe = nil
		flow.dirs[dir].completedRecordBytes = 0
	}
}

// markPassthrough 记录一次进入明文透传状态的计数。
func (m *Manager) markPassthrough(flow *managerFlow) {
	if flow.state == managerFlowPassthrough {
		return
	}
	flow.state = managerFlowPassthrough
	flow.decoder = nil
	flow.sequencer = nil
	flow.probeInfo = nil
	m.counters.flowsPassthrough.Add(1)
}

// breakFlow 进入 broken 并释放等待缓存、记录与重组状态。
func (m *Manager) breakFlow(flow *managerFlow) {
	if flow == nil || flow.state == managerFlowBroken {
		return
	}
	flow.state = managerFlowBroken
	m.clearFlowBuffers(flow)
	flow.sequencer = nil
	m.syncFlowBuffer(flow)
	m.counters.flowsBroken.Add(1)
}

// noteRecordFailure 累加记录失败数，并按错误类型识别认证/填充失败。
func (m *Manager) noteRecordFailure(err error) {
	m.counters.recordsFailed.Add(1)
	if errors.Is(err, errAuthFailed) {
		m.counters.authFailures.Add(1)
	}
}

// cacheRawFrame 深拷贝需要跨 wire 缓冲区生命周期保留的原始帧。
func (m *Manager) cacheRawFrame(flow *managerFlow, pkt *wire.RawPacket) {
	if pkt == nil {
		return
	}
	clone := &wire.RawPacket{
		Data:        bytes.Clone(pkt.Data),
		CaptureInfo: pkt.CaptureInfo,
		Err:         pkt.Err,
	}
	flow.cached = append(flow.cached, clone)
	flow.cachedBytes += int64(len(clone.Data))
}

// bufferedUsage 返回每流保守缓冲用量：原始帧、待重放记录、探测前缀、乱序段和未完成记录。
func (m *Manager) bufferedUsage(flow *managerFlow) int64 {
	usage := flow.cachedBytes + flow.pendingRecordBytes
	for dir := range flow.dirs {
		usage += int64(len(flow.dirs[dir].probe))
		if flow.dirs[dir].reassembler != nil {
			usage += flow.dirs[dir].reassembler.bufferedBytes()
		}
		if flow.dirs[dir].framer != nil {
			usage += flow.dirs[dir].framer.pendingBytes()
		}
	}
	return usage
}

// syncFlowBuffer 重新计算单流用量并把差值计入全局预算。
func (m *Manager) syncFlowBuffer(flow *managerFlow) {
	if flow == nil {
		return
	}
	usage := m.bufferedUsage(flow)
	m.totalBuffered += usage - flow.buffered
	flow.buffered = usage
}

// enforceBufferBudget 在全局缓冲超限时按最近活动时间淘汰流，直到回到预算内。
// 临界情况下可能淘汰当前正在处理的流；其缓冲已释放，不会影响已生成帧的写出。
func (m *Manager) enforceBufferBudget() {
	for m.totalBuffered > m.cfg.MaxBufferedBytes {
		victim := m.oldestBufferedFlow()
		if victim == nil {
			return
		}
		m.evictFlow(victim)
	}
}

// oldestBufferedFlow 返回仍占用缓冲且最久未活动的流。
func (m *Manager) oldestBufferedFlow() *managerFlow {
	var oldest *managerFlow
	for _, flow := range m.flows {
		if flow.buffered <= 0 {
			continue
		}
		if oldest == nil || flow.lastSeen.Before(oldest.lastSeen) {
			oldest = flow
		}
	}
	return oldest
}

// shouldResetForReuse 判断无 ACK 的 SYN 是否来自复用五元组的新连接。
// 终态流一律重置；其余状态仅当 SYN 序号与已记录的客户端 ISN 不同才重置，
// 避免把同一连接的 SYN 重传当成新连接并清空已缓存的握手数据。
func (m *Manager) shouldResetForReuse(flow *managerFlow, seq uint32) bool {
	switch flow.state {
	case managerFlowDropped, managerFlowBroken, managerFlowClosed:
		return true
	case managerFlowUnknown:
		return false
	}
	d := &flow.dirs[flow.clientDir]
	return !d.isnSet || d.isn != seq
}

// resetFlowForReuse 将复用同一五元组的新连接重置为 unknown 状态。
// 清空方向、序号、模板、缓存与解码器，使新 SYN 按独立连接重新跟踪。
func (m *Manager) resetFlowForReuse(flow *managerFlow) {
	if flow == nil || flow.state == managerFlowUnknown {
		return
	}
	m.clearFlowBuffers(flow)
	flow.state = managerFlowUnknown
	flow.dirs = [2]managerDirection{}
	flow.clientDir = 0
	flow.thirdAckWritten = false
	flow.waitingSince = time.Time{}
	flow.sequencer = nil
	m.syncFlowBuffer(flow)
	m.counters.flowsSeen.Add(1)
}

// createFlow 创建流，并在达到 MaxFlows 时先淘汰最久未活动的已有流。
func (m *Manager) createFlow(key managerFlowKey, now time.Time) *managerFlow {
	for len(m.flows) >= m.cfg.MaxFlows {
		oldest := m.oldestFlow()
		if oldest == nil {
			break
		}
		m.evictFlow(oldest)
	}
	flow := &managerFlow{key: key, lastSeen: now, clientDir: 0}
	m.flows[key] = flow
	m.counters.flowsSeen.Add(1)
	return flow
}

// maybeCleanup 每秒最多执行一次空闲扫描；流数超限时同时按 LRU 收敛。
// 等待密钥超时与淘汰都直接丢弃原始密文，不产生可上传帧。
func (m *Manager) maybeCleanup(now time.Time) {
	if now.Sub(m.lastCleanup) < managerMaintenanceInterval {
		return
	}
	m.lastCleanup = now
	for key, flow := range m.flows {
		if flow.state == managerFlowAwaitingKey && now.Sub(flow.waitingSince) >= m.cfg.KeyWaitTimeout {
			m.dropFlow(flow)
			continue
		}
		if now.Sub(flow.lastSeen) >= m.cfg.IdleTimeout {
			m.evictFlow(flow)
			delete(m.flows, key)
		}
	}
	for len(m.flows) > m.cfg.MaxFlows {
		oldest := m.oldestFlow()
		if oldest == nil {
			break
		}
		m.evictFlow(oldest)
	}
}

// oldestFlow 返回 lastSeen 最早的流；相同时间以 map 遍历结果为准。
func (m *Manager) oldestFlow() *managerFlow {
	var oldest *managerFlow
	for _, flow := range m.flows {
		if oldest == nil || flow.lastSeen.Before(oldest.lastSeen) {
			oldest = flow
		}
	}
	return oldest
}

// evictFlow 淘汰一条流；等待密钥的流直接丢弃原始密文，解密中的流丢弃后续报文。
func (m *Manager) evictFlow(flow *managerFlow) {
	if flow == nil {
		return
	}
	if flow.state == managerFlowAwaitingKey {
		m.dropFlow(flow)
	}
	m.clearFlowBuffers(flow)
	flow.sequencer = nil
	m.syncFlowBuffer(flow)
	delete(m.flows, flow.key)
	m.counters.flowsEvicted.Add(1)
}

// maybeReloadKeys 每秒最多检查一次 keylog；索引变化时重试所有等待流。
func (m *Manager) maybeReloadKeys(now time.Time, out *[]*wire.RawPacket) {
	if now.Sub(m.lastKeyCheck) < managerMaintenanceInterval {
		return
	}
	m.lastKeyCheck = now
	beforeLen, beforeLines := m.keys.Len(), m.keys.SupportedLines()
	keys, err := m.keyFile.MergeIncremental()
	if err != nil {
		m.warnReloadFailure(now, err)
		return
	}
	if keys != nil {
		m.keys = keys
	}
	if m.keys.Len() == beforeLen && m.keys.SupportedLines() == beforeLines {
		return
	}
	for _, flow := range m.flows {
		if flow.state != managerFlowAwaitingKey {
			continue
		}
		frames, _, _ := m.tryActivateFlowResult(flow)
		*out = append(*out, frames...)
	}
}

// retryAllAwaiting 在强制分片边界检查后重试全部等待流。
func (m *Manager) retryAllAwaiting(now time.Time) {
	for _, flow := range m.flows {
		if flow.state != managerFlowAwaitingKey {
			continue
		}
		if now.Sub(flow.waitingSince) >= m.cfg.KeyWaitTimeout {
			m.dropFlow(flow)
			continue
		}
		frames, _, _ := m.tryActivateFlowResult(flow)
		m.pendingOut = append(m.pendingOut, frames...)
	}
}

// warnReloadFailure 以最多每秒一次的频率输出不含密钥内容的重载失败日志。
func (m *Manager) warnReloadFailure(now time.Time, err error) {
	if m.cfg.Logger == nil || (m.hasWarned && now.Sub(m.lastWarn) < managerMaintenanceInterval) {
		return
	}
	m.hasWarned = true
	m.lastWarn = now
	m.cfg.Logger.Warnf("decrypt: reload keylog failed, keeping previous keys: %v", err)
}

// takePendingOut 取出热加载提前生成的待输出帧。
func (m *Manager) takePendingOut() []*wire.RawPacket {
	if len(m.pendingOut) == 0 {
		return nil
	}
	out := m.pendingOut
	m.pendingOut = nil
	return out
}

// appendFrame 将非 nil 帧追加到结果切片。
func appendFrame(frames []*wire.RawPacket, pkt *wire.RawPacket) []*wire.RawPacket {
	if pkt == nil {
		return frames
	}
	return append(frames, pkt)
}

// managerLooksLikeTLS 判断载荷前缀是否可能是 TLS 记录头。
// 首段不足 3 字节时保守进入等待，避免把拆开的记录头误判为非 TLS。
func managerLooksLikeTLS(payload []byte) bool {
	return pkgtls.LooksLikeRecord(payload, 1)
}

// managerAvailablePayload 返回截断帧中实际可读的 TCP 载荷前缀。
// 载荷起点超出实际帧长时返回空切片。
func managerAvailablePayload(pkt *wire.RawPacket, tmpl *frameTemplate) []byte {
	if pkt == nil || tmpl == nil {
		return nil
	}
	start := tmpl.tcpOffset + tmpl.tcpHeaderLen
	if start >= len(pkt.Data) {
		return nil
	}
	return pkt.Data[start:]
}

// managerFramePayloadEnd 返回 IP 声明的 TCP 载荷排他结束偏移，并剔除 Ethernet
// 短帧可能携带的链路层填充。抓包截断或声明长度异常时 valid=false。
func managerFramePayloadEnd(pkt *wire.RawPacket, tmpl *frameTemplate) (end int, valid bool) {
	if pkt == nil || tmpl == nil || len(pkt.Data) == 0 {
		return 0, false
	}
	info := pkt.CaptureInfo
	if info.CaptureLength < info.Length {
		return 0, false
	}
	if info.CaptureLength > 0 && info.CaptureLength > len(pkt.Data) {
		return 0, false
	}

	var ipEnd int
	switch tmpl.ipVersion {
	case 4:
		if tmpl.ipOffset+rewriterIPv4MinHeaderLen > len(pkt.Data) {
			return 0, false
		}
		totalLength := int(binary.BigEndian.Uint16(pkt.Data[tmpl.ipOffset+2 : tmpl.ipOffset+4]))
		ipEnd = tmpl.ipOffset + totalLength
	case 6:
		if tmpl.ipOffset+rewriterIPv6HeaderLen > len(pkt.Data) {
			return 0, false
		}
		payloadLength := int(binary.BigEndian.Uint16(pkt.Data[tmpl.ipOffset+4 : tmpl.ipOffset+6]))
		ipEnd = tmpl.ipOffset + rewriterIPv6HeaderLen + payloadLength
	default:
		return 0, false
	}
	if totalLength := ipEnd - tmpl.ipOffset; totalLength < tmpl.ipHeaderLen+tmpl.tcpHeaderLen {
		return 0, false
	}
	if ipEnd > len(pkt.Data) {
		return 0, false
	}
	return ipEnd, true
}

// makeManagerFlowKey 将模板地址转换为 16 字节并归一化端点顺序。
func makeManagerFlowKey(tmpl *frameTemplate) managerFlowKey {
	srcIP := managerIP16(tmpl.srcIP)
	dstIP := managerIP16(tmpl.dstIP)
	key := managerFlowKey{ipA: srcIP, ipB: dstIP, portA: tmpl.srcPort, portB: tmpl.dstPort}
	if managerEndpointLess(dstIP, tmpl.dstPort, srcIP, tmpl.srcPort) {
		key.ipA, key.ipB = dstIP, srcIP
		key.portA, key.portB = tmpl.dstPort, tmpl.srcPort
	}
	return key
}

// managerPacketDirection 返回当前帧在归一化 key 中的方向编号。
func managerPacketDirection(key managerFlowKey, tmpl *frameTemplate) int {
	srcIP := managerIP16(tmpl.srcIP)
	if srcIP == key.ipA && tmpl.srcPort == key.portA {
		return 0
	}
	return 1
}

// managerIP16 将 IPv4/IPv6 地址统一为 16 字节表示。
func managerIP16(ip net.IP) [16]byte {
	var out [16]byte
	if v6 := ip.To16(); v6 != nil {
		copy(out[:], v6)
	}
	return out
}

// managerEndpointLess 按 IP、端口顺序比较两个端点。
func managerEndpointLess(ipA [16]byte, portA uint16, ipB [16]byte, portB uint16) bool {
	if cmp := bytes.Compare(ipA[:], ipB[:]); cmp != 0 {
		return cmp < 0
	}
	return portA < portB
}
