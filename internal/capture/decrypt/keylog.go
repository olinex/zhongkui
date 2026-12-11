package decrypt

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"

	// 项目内部
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	"zhongkuisec.com/zhongkui/internal/pkg/logging"
)

const (
	// clientRandomLength 是 NSS keylog 中 client random 的固定字节数。
	clientRandomLength = 32

	// defaultKeyLogMaxEntries 是密钥索引的默认条目上限（一个 TLS1.3 连接通常占 4 条）。
	// 滚动裁剪保留的历史密钥会跨轮转累积，需要上限避免长时间运行的采集进程内存持续增长。
	defaultKeyLogMaxEntries = 65536

	// keylogAnchorBytes 是锚点长度：保存已读区间尾部 64 字节用于识别原地改写。
	// keylog 行是高熵十六进制，64 字节足以排除 copytruncate 后重新增长时的偶然匹配。
	keylogAnchorBytes = 64

	// defaultKeyLogArchiveMaxFiles 是单次轮转最多回读的归档文件数。
	defaultKeyLogArchiveMaxFiles = 4
	// defaultKeyLogArchiveMaxBytes 是单个归档的最大读取字节数（64 MiB）。
	defaultKeyLogArchiveMaxBytes int64 = 64 << 20
	// keyLogArchiveSeenFactor 是已处理归档身份的保留倍数，限制去重集合大小。
	keyLogArchiveSeenFactor = 4

	// labelClientRandom 标识 TLS1.2 主密钥。
	labelClientRandom = "CLIENT_RANDOM"
	// labelClientHandshakeTrafficSecret 标识 TLS1.3 客户端握手流量密钥。
	labelClientHandshakeTrafficSecret = "CLIENT_HANDSHAKE_TRAFFIC_SECRET"
	// labelClientEarlyTrafficSecret 标识 TLS1.3 客户端 0-RTT 早期数据密钥。
	labelClientEarlyTrafficSecret = "CLIENT_EARLY_TRAFFIC_SECRET"
	// labelServerHandshakeTrafficSecret 标识 TLS1.3 服务端握手流量密钥。
	labelServerHandshakeTrafficSecret = "SERVER_HANDSHAKE_TRAFFIC_SECRET"
	// labelClientTrafficSecret0 标识 TLS1.3 客户端应用流量密钥。
	labelClientTrafficSecret0 = "CLIENT_TRAFFIC_SECRET_0"
	// labelServerTrafficSecret0 标识 TLS1.3 服务端应用流量密钥。
	labelServerTrafficSecret0 = "SERVER_TRAFFIC_SECRET_0"
)

// clientRandomKey 是数组形式的 client random，可直接作为 map 键。
type clientRandomKey [clientRandomLength]byte

// trafficSecretKey 以 client random 和 TLS1.3 标签共同定位一条流量密钥。
type trafficSecretKey struct {
	// clientRandom 是 ClientHello 中的 32 字节随机数。
	clientRandom clientRandomKey
	// label 是 NSS keylog 中的流量密钥标签。
	label string
}

// keyLogOrderEntry 按首次插入顺序记录一个密钥条目，用于容量超限时淘汰最旧密钥。
type keyLogOrderEntry struct {
	// random 是 client random。
	random clientRandomKey
	// label 为空表示 TLS1.2 master secret；否则是 TLS1.3 traffic secret 标签。
	label string
}

// KeyLog 保存按 client random 索引的 TLS1.2 主密钥和 TLS1.3 流量密钥。
// 零值可直接使用；查找方法对 nil 接收者安全。
type KeyLog struct {
	// masterSecrets 保存 CLIENT_RANDOM 对应的 TLS1.2 主密钥。
	masterSecrets map[clientRandomKey][]byte
	// trafficSecrets 保存 TLS1.3 握手和应用流量密钥。
	trafficSecrets map[trafficSecretKey][]byte
	// supportedLines 是成功解析的受支持标签行数，重复行与轮转后的重读也计入。
	supportedLines int
	// badLines 是字段、client random 或 secret 格式非法的行数。
	badLines int
	// maxEntries 是索引条目上限；小于等于 0 时不限制。
	maxEntries int
	// order 按首次插入顺序保存条目引用，用于超限时淘汰最旧密钥。
	order []keyLogOrderEntry
}

// KeyLogArchiveConfig 是 keylog 轮转归档跟随配置；Glob 为空表示不跟随归档。
type KeyLogArchiveConfig struct {
	// Glob 是归档文件通配符，例如 /var/log/sslkeylog.log.*。
	Glob string
	// MaxFiles 是单次轮转最多回读的归档文件数；小于等于 0 时使用 4。
	MaxFiles int
	// MaxBytes 是单个归档的最大读取字节数，超过时只读尾部；小于等于 0 时使用 64 MiB。
	MaxBytes int64
	// Logger 是可选日志器；nil 时不输出归档告警。
	Logger *logging.Logger
}

// keyLogArchiveKey 是已合并归档的身份，用于跨多次检查去重。
type keyLogArchiveKey struct {
	path  string
	size  int64
	mtime int64
}

// KeyLogFile 按文件偏移增量加载 NSS keylog，并保留尚未遇到换行的尾部。
// 一个实例只供单个采集协程使用，不提供并发同步。
type KeyLogFile struct {
	// path 是 keylog 文件路径。
	path string
	// keys 是当前累计的有效密钥索引；全量重建失败时继续保留上一份索引。
	keys *KeyLog
	// offset 是最后一个完整行结束后的文件偏移，也是不完整尾部的起点。
	offset int64
	// readOffset 是已经读取到的文件位置，通常等于上次看到的文件大小。
	readOffset int64
	// pending 保存 offset 到 readOffset 之间尚未组成完整行的字节。
	pending []byte
	// anchor 是 [anchorOffset, readOffset) 的字节副本；空表示尚无锚点。
	anchor []byte
	// anchorOffset 是 anchor 的起始绝对偏移，恒等于 readOffset-len(anchor)。
	anchorOffset int64
	// archive 是轮转归档跟随配置。
	archive KeyLogArchiveConfig
	// archiveSeen 保存已合并的归档身份。
	archiveSeen map[keyLogArchiveKey]struct{}
	// archiveOrder 按合并顺序保存归档身份，用于限制 archiveSeen 大小。
	archiveOrder []keyLogArchiveKey
	// lastCheck 是上次增量检查的时间，用于限定归档候选的修改时间窗口。
	lastCheck time.Time
	// lastWarn 是上次输出归档告警的时间，用于限频。
	lastWarn time.Time
	// lastMod 是上次成功读取时文件的修改时间。
	lastMod time.Time
	// lastFileInfo 是上次读取的文件状态，用于识别同路径文件被整体替换。
	lastFileInfo os.FileInfo
	// initialized 表示是否已完成首次读取尝试。
	initialized bool
	// fullReloadRequired 表示最近一次全量重建没有有效条目，下次检查必须继续全量读取。
	fullReloadRequired bool
}

// NewKeyLogFile 创建可重复增量加载的 keylog 文件加载器。
// 首次调用 Load 或 MergeIncremental 时执行全量读取。
func NewKeyLogFile(path string) *KeyLogFile {
	return NewKeyLogFileWithArchive(path, KeyLogArchiveConfig{})
}

// NewKeyLogFileWithArchive 创建带轮转归档跟随配置的 keylog 加载器。
func NewKeyLogFileWithArchive(path string, archive KeyLogArchiveConfig) *KeyLogFile {
	if archive.MaxFiles <= 0 {
		archive.MaxFiles = defaultKeyLogArchiveMaxFiles
	}
	if archive.MaxBytes <= 0 {
		archive.MaxBytes = defaultKeyLogArchiveMaxBytes
	}
	return &KeyLogFile{
		path:        path,
		archive:     archive,
		archiveSeen: make(map[keyLogArchiveKey]struct{}),
	}
}

// ParseKeyLog 从 r 解析 NSS keylog。
// 空行、前导空白后的 # 注释和未知标签会被忽略；受支持标签的坏行跳过并计数。
// 输入结束时仍无换行的最后一行按完整行解析；没有任何有效受支持条目时返回错误。
func ParseKeyLog(r io.Reader) (*KeyLog, error) {
	if r == nil {
		return nil, errors.New("tlsdecrypt: nil keylog reader")
	}

	kl := newKeyLog()
	reader := bufio.NewReader(r)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			kl.parseLine(line)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return nil, errors.WithStack(readErr)
		}
	}
	if kl.supportedLines == 0 {
		return nil, errNoKeyLogEntries
	}
	return kl, nil
}

// LoadKeyLog 打开并完整解析 path 指向的 NSS keylog 文件。
// 文件不可读或不存在有效受支持条目时返回不包含密钥内容的错误。
func LoadKeyLog(path string) (*KeyLog, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.Wrapf(err, "tlsdecrypt: open keylog %q", path)
	}
	defer func() {
		_ = file.Close()
	}()

	kl, err := ParseKeyLog(file)
	if err != nil {
		return nil, errors.Wrapf(err, "tlsdecrypt: parse keylog %q", path)
	}
	return kl, nil
}

// Load 检查文件变化并返回累计密钥索引。
// 文件大小和修改时间均未变化时直接复用索引；读取失败时同时返回上一份有效索引和错误。
// 可复用加载器只解析以换行结束的完整行，EOF 处的半行保留到下次追加后处理。
func (f *KeyLogFile) Load() (*KeyLog, error) {
	return f.MergeIncremental()
}

// Reload 强制检查一次文件状态，语义与 Load 相同。
// 可在 pcap 分片边界调用，避免仅依赖周期检查。
func (f *KeyLogFile) Reload() (*KeyLog, error) {
	return f.load(true)
}

// MergeIncremental 读取新增字节，把完整行合并进当前索引并返回该索引。
// 上次遗留的不完整尾部会与新增字节拼接解析，因此半行写入不会丢失或被提前计为坏行。
func (f *KeyLogFile) MergeIncremental() (*KeyLog, error) {
	return f.load(false)
}

// Merge 将 other 中的密钥与诊断计数合并到 k，重复的 client random+label 以 other 覆盖。
// 合并按 other 的插入顺序追加新条目，并在此后按容量上限淘汰最旧密钥。
func (k *KeyLog) Merge(other *KeyLog) {
	if k == nil || other == nil || k == other {
		return
	}
	if k.masterSecrets == nil {
		k.masterSecrets = make(map[clientRandomKey][]byte)
	}
	if k.trafficSecrets == nil {
		k.trafficSecrets = make(map[trafficSecretKey][]byte)
	}
	for _, ref := range other.order {
		if ref.label == "" {
			secret, ok := other.masterSecrets[ref.random]
			if !ok {
				continue
			}
			if _, exists := k.masterSecrets[ref.random]; !exists {
				k.order = append(k.order, ref)
			}
			k.masterSecrets[ref.random] = secret
			continue
		}
		key := trafficSecretKey{clientRandom: ref.random, label: ref.label}
		secret, ok := other.trafficSecrets[key]
		if !ok {
			continue
		}
		if _, exists := k.trafficSecrets[key]; !exists {
			k.order = append(k.order, ref)
		}
		k.trafficSecrets[key] = secret
	}
	// order 不完整时（仅测试会直接写 map）兜底补齐，避免静默丢键。
	for random, secret := range other.masterSecrets {
		if _, exists := k.masterSecrets[random]; !exists {
			k.order = append(k.order, keyLogOrderEntry{random: random})
		}
		k.masterSecrets[random] = secret
	}
	for key, secret := range other.trafficSecrets {
		if _, exists := k.trafficSecrets[key]; !exists {
			k.order = append(k.order, keyLogOrderEntry{random: key.clientRandom, label: key.label})
		}
		k.trafficSecrets[key] = secret
	}
	k.supportedLines += other.supportedLines
	k.badLines += other.badLines
	k.trim()
}

// BadLines 返回解析过程中跳过的坏行总数。
func (k *KeyLog) BadLines() int {
	if k == nil {
		return 0
	}
	return k.badLines
}

// SupportedLines 返回成功解析的受支持标签行数，重复覆盖也逐行计数。
func (k *KeyLog) SupportedLines() int {
	if k == nil {
		return 0
	}
	return k.supportedLines
}

// Len 返回当前索引中不同 client random+label 密钥条目的数量。
func (k *KeyLog) Len() int {
	if k == nil {
		return 0
	}
	return len(k.masterSecrets) + len(k.trafficSecrets)
}

// masterSecret 返回 clientRandom 对应的 TLS1.2 master secret 副本。
func (k *KeyLog) masterSecret(clientRandom []byte) ([]byte, bool) {
	if k == nil || len(clientRandom) != clientRandomLength {
		return nil, false
	}
	var random clientRandomKey
	copy(random[:], clientRandom)
	secret, ok := k.masterSecrets[random]
	if !ok {
		return nil, false
	}
	return bytes.Clone(secret), true
}

// trafficSecret 返回 clientRandom 和 label 对应的 TLS1.3 traffic secret 副本。
func (k *KeyLog) trafficSecret(clientRandom []byte, label string) ([]byte, bool) {
	if k == nil || len(clientRandom) != clientRandomLength {
		return nil, false
	}
	var random clientRandomKey
	copy(random[:], clientRandom)
	secret, ok := k.trafficSecrets[trafficSecretKey{clientRandom: random, label: label}]
	if !ok {
		return nil, false
	}
	return bytes.Clone(secret), true
}

// newKeyLog 创建带初始化 map 与默认容量上限的密钥索引。
func newKeyLog() *KeyLog {
	return &KeyLog{
		masterSecrets:  make(map[clientRandomKey][]byte),
		trafficSecrets: make(map[trafficSecretKey][]byte),
		maxEntries:     defaultKeyLogMaxEntries,
	}
}

// trim 在条目数超过 maxEntries 时按插入顺序淘汰最旧密钥。
func (k *KeyLog) trim() {
	if k.maxEntries <= 0 {
		return
	}
	for k.Len() > k.maxEntries && len(k.order) > 0 {
		ref := k.order[0]
		k.order = k.order[1:]
		if ref.label == "" {
			delete(k.masterSecrets, ref.random)
			continue
		}
		delete(k.trafficSecrets, trafficSecretKey{clientRandom: ref.random, label: ref.label})
	}
}

// parseLine 解析一行文本并写入 k；未知标签直接忽略，受支持坏行只增加计数。
func (k *KeyLog) parseLine(line []byte) {
	fields := bytes.Fields(line)
	if len(fields) == 0 || fields[0][0] == '#' {
		return
	}

	label := string(fields[0])
	switch label {
	case labelClientRandom,
		labelClientEarlyTrafficSecret,
		labelClientHandshakeTrafficSecret,
		labelServerHandshakeTrafficSecret,
		labelClientTrafficSecret0,
		labelServerTrafficSecret0:
	default:
		// 包括 EXPORTER_SECRET 在内的未知标签不属于本包的密钥索引。
		return
	}

	if len(fields) != 3 {
		k.badLines++
		return
	}
	random, ok := decodeClientRandom(fields[1])
	if !ok {
		k.badLines++
		return
	}
	secret, err := hex.DecodeString(string(fields[2]))
	if err != nil || len(secret) == 0 {
		k.badLines++
		return
	}

	k.supportedLines++
	if label == labelClientRandom {
		if _, exists := k.masterSecrets[random]; !exists {
			k.order = append(k.order, keyLogOrderEntry{random: random})
		}
		k.masterSecrets[random] = secret
	} else {
		key := trafficSecretKey{clientRandom: random, label: label}
		if _, exists := k.trafficSecrets[key]; !exists {
			k.order = append(k.order, keyLogOrderEntry{random: random, label: label})
		}
		k.trafficSecrets[key] = secret
	}
	k.trim()
}

// decodeClientRandom 将 64 个十六进制字符解码为 client random。
func decodeClientRandom(text []byte) (clientRandomKey, bool) {
	var random clientRandomKey
	if len(text) != clientRandomLength*2 {
		return random, false
	}
	if _, err := hex.Decode(random[:], text); err != nil {
		return random, false
	}
	return random, true
}

// parseCompleteLines 解析 data 中截至最后一个换行的完整行。
// completeEnd 是最后一个换行之后的偏移，tail 是尚未组成完整行的剩余字节。
func parseCompleteLines(data []byte) (kl *KeyLog, completeEnd int, tail []byte) {
	kl = newKeyLog()
	lastNewline := bytes.LastIndexByte(data, '\n')
	if lastNewline < 0 {
		return kl, 0, bytes.Clone(data)
	}
	completeEnd = lastNewline + 1

	lineStart := 0
	for lineStart < completeEnd {
		newline := bytes.IndexByte(data[lineStart:completeEnd], '\n')
		lineEnd := lineStart + newline + 1
		kl.parseLine(data[lineStart:lineEnd])
		lineStart = lineEnd
	}
	return kl, completeEnd, bytes.Clone(data[completeEnd:])
}

// load 执行首次全量加载或后续增量检查。
func (f *KeyLogFile) load(force bool) (*KeyLog, error) {
	if !f.initialized {
		return f.loadInitial()
	}

	kl, err := f.loadIncremental(force)
	if err != nil {
		// 增量读取或重建失败时不修改现有有效索引，并把旧索引随错误返回给调用方。
		return f.keys, err
	}
	return kl, nil
}

// loadInitial 首次读取整个文件，只解析以换行结束的完整行。
func (f *KeyLogFile) loadInitial() (*KeyLog, error) {
	data, info, err := readKeyLogFile(f.path)
	if err != nil {
		return nil, err
	}
	kl, completeEnd, tail := parseCompleteLines(data)
	f.keys = kl
	f.offset = int64(completeEnd)
	f.readOffset = int64(len(data))
	f.pending = tail
	f.setAnchor(data)
	f.lastMod = info.ModTime()
	f.lastFileInfo = info
	f.lastCheck = time.Now()
	f.initialized = true
	f.fullReloadRequired = kl.supportedLines == 0
	if f.fullReloadRequired {
		return nil, errors.Wrapf(errNoKeyLogEntries, "tlsdecrypt: load keylog %q", f.path)
	}
	return f.keys, nil
}

// loadIncremental 执行已初始化加载器的状态检查与增量读取。
//
// 判定与读取共用同一个已打开文件：先 open 再 fstat，避免 stat 与读取之间发生轮转；
// 追加场景还要通过锚点回读确认已读区间未被改写。
func (f *KeyLogFile) loadIncremental(force bool) (*KeyLog, error) {
	// 记录检查时间：归档候选只处理上次检查之后修改的文件。
	previousCheck := f.lastCheck
	defer func() {
		f.lastCheck = time.Now()
	}()

	file, err := os.Open(f.path)
	if err != nil {
		return nil, errors.Wrapf(err, "tlsdecrypt: open keylog %q", f.path)
	}
	defer func() {
		_ = file.Close()
	}()

	info, err := file.Stat()
	if err != nil {
		return nil, errors.Wrapf(err, "tlsdecrypt: stat keylog %q", f.path)
	}
	sameFile := f.lastFileInfo == nil || os.SameFile(f.lastFileInfo, info)
	unchanged := info.Size() == f.readOffset && info.ModTime().Equal(f.lastMod)
	if !force && sameFile && unchanged && !f.fullReloadRequired {
		return f.keys, nil
	}

	// 文件替换、截断、等长改写或空文件恢复时全量重建，避免旧偏移和旧密钥残留。
	if !sameFile || info.Size() <= f.readOffset || f.fullReloadRequired {
		return f.reloadAfterRotation(previousCheck)
	}
	matched, err := f.anchorMatches(file)
	if err != nil {
		return nil, err
	}
	if !matched {
		// copytruncate 后新内容已长过旧偏移，已读区间不再可信，必须从 0 重读。
		return f.reloadAfterRotation(previousCheck)
	}
	return f.readAppend(file, info, previousCheck)
}

// anchorMatches 回读已打开文件的锚点区间并与保存的副本比较。
// 不一致说明文件在已读区间被改写；读取不足锚点长度同样视为不一致。
func (f *KeyLogFile) anchorMatches(file *os.File) (bool, error) {
	if len(f.anchor) == 0 {
		return false, nil
	}
	if _, err := file.Seek(f.anchorOffset, io.SeekStart); err != nil {
		return false, errors.Wrapf(err, "tlsdecrypt: seek keylog anchor %q", f.path)
	}
	current := make([]byte, len(f.anchor))
	if _, err := io.ReadFull(file, current); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return false, nil
		}
		return false, errors.Wrapf(err, "tlsdecrypt: read keylog anchor %q", f.path)
	}
	return bytes.Equal(current, f.anchor), nil
}

// setAnchor 用完整读取的文件内容设置锚点。
func (f *KeyLogFile) setAnchor(data []byte) {
	start := len(data) - keylogAnchorBytes
	if start < 0 {
		start = 0
	}
	f.anchor = bytes.Clone(data[start:])
	f.anchorOffset = int64(start)
}

// advanceAnchor 用本次读取到的追加字节滚动更新锚点。
func (f *KeyLogFile) advanceAnchor(added []byte) {
	if len(added) == 0 {
		return
	}
	combined := make([]byte, 0, len(f.anchor)+len(added))
	combined = append(combined, f.anchor...)
	combined = append(combined, added...)
	if len(combined) > keylogAnchorBytes {
		combined = combined[len(combined)-keylogAnchorBytes:]
	}
	f.anchor = combined
	f.anchorOffset = f.readOffset - int64(len(combined))
}

// readAppend 从上次 EOF 之后读取追加字节，并与未完整尾部一起解析。
// file 与 expected 是调用方已打开并通过锚点校验的文件及其状态；
// 读后若发现文件被替换或缩短则改为全量重建。
func (f *KeyLogFile) readAppend(file *os.File, expected os.FileInfo, previousCheck time.Time) (*KeyLog, error) {
	if _, err := file.Seek(f.readOffset, io.SeekStart); err != nil {
		return nil, errors.Wrapf(err, "tlsdecrypt: seek keylog %q", f.path)
	}
	added, err := io.ReadAll(file)
	if err != nil {
		return nil, errors.Wrapf(err, "tlsdecrypt: read keylog %q", f.path)
	}
	statInfo, err := file.Stat()
	if err != nil {
		return nil, errors.Wrapf(err, "tlsdecrypt: stat keylog %q", f.path)
	}
	if !os.SameFile(expected, statInfo) || statInfo.Size() < f.readOffset+int64(len(added)) {
		return f.reloadAfterRotation(previousCheck)
	}

	combined := make([]byte, 0, len(f.pending)+len(added))
	combined = append(combined, f.pending...)
	combined = append(combined, added...)
	delta, consumed, tail := parseCompleteLines(combined)

	// 读取和解析均成功后才修改索引与偏移，失败时调用方仍可继续使用旧索引。
	f.keys.Merge(delta)
	f.offset += int64(consumed)
	f.readOffset += int64(len(added))
	f.pending = tail
	f.advanceAnchor(added)
	f.lastMod = statInfo.ModTime()
	f.lastFileInfo = statInfo
	f.fullReloadRequired = false
	return f.keys, nil
}

// reloadFull 重新读取整个文件，并把新内容合并进现有索引。
// 滚动裁剪（logrotate 的 create 模式或只保留最近密钥）会把早期行从文件中移除，
// 这里保留已加载的历史密钥，避免仍在传输的连接因轮转而失去密钥。
// 新内容没有有效条目时保留旧索引，但推进读取状态并要求下次继续全量检查恢复。
func (f *KeyLogFile) reloadFull() (*KeyLog, error) {
	data, info, err := readKeyLogFile(f.path)
	if err != nil {
		return nil, err
	}
	kl, completeEnd, tail := parseCompleteLines(data)
	f.offset = int64(completeEnd)
	f.readOffset = int64(len(data))
	f.pending = tail
	f.setAnchor(data)
	f.lastMod = info.ModTime()
	f.lastFileInfo = info
	f.fullReloadRequired = kl.supportedLines == 0
	if f.fullReloadRequired {
		return nil, errors.Wrapf(errNoKeyLogEntries, "tlsdecrypt: reload keylog %q", f.path)
	}

	f.keys.Merge(kl)
	return f.keys, nil
}

// reloadAfterRotation 在轮转场景下先合并归档，再重建当前文件索引。
// 归档跟随是尽力而为的：读取失败只告警，不影响当前文件的合并结果。
func (f *KeyLogFile) reloadAfterRotation(previousCheck time.Time) (*KeyLog, error) {
	f.followArchives(previousCheck)
	return f.reloadFull()
}

// followArchives 扫描轮转归档并把其中的密钥合并进索引。
func (f *KeyLogFile) followArchives(previousCheck time.Time) {
	if f.archive.Glob == "" || f.keys == nil {
		return
	}
	paths, err := filepath.Glob(f.archive.Glob)
	if err != nil {
		f.warnArchive("expand archive glob %q failed: %v", f.archive.Glob, err)
		return
	}
	type archiveCandidate struct {
		path string
		info os.FileInfo
	}
	candidates := make([]archiveCandidate, 0, len(paths))
	var currentInfo os.FileInfo
	if current, statErr := os.Stat(f.path); statErr == nil {
		currentInfo = current
	}
	for _, path := range paths {
		if path == f.path {
			continue
		}
		info, statErr := os.Stat(path)
		if statErr != nil || !info.Mode().IsRegular() {
			continue
		}
		// 当前文件即使被通配符匹配到也不能当作归档；轮转归档通常正是上一次读取的 inode。
		if currentInfo != nil && os.SameFile(currentInfo, info) {
			continue
		}
		// 只处理上次检查之后修改的文件，避免每次轮转重复扫描陈旧归档。
		if !previousCheck.IsZero() && info.ModTime().Before(previousCheck) {
			continue
		}
		candidates = append(candidates, archiveCandidate{path: path, info: info})
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].info.ModTime().After(candidates[j].info.ModTime())
	})
	if len(candidates) > f.archive.MaxFiles {
		candidates = candidates[:f.archive.MaxFiles]
	}
	for _, candidate := range candidates {
		key := keyLogArchiveKey{
			path:  candidate.path,
			size:  candidate.info.Size(),
			mtime: candidate.info.ModTime().UnixNano(),
		}
		if _, handled := f.archiveSeen[key]; handled {
			continue
		}
		data, readErr := readKeyLogArchive(candidate.path, f.archive.MaxBytes)
		if readErr != nil {
			f.warnArchive("read rotated keylog %q failed: %v", candidate.path, readErr)
			continue
		}
		if len(data) > 0 {
			parsed, _, _ := parseCompleteLines(data)
			f.keys.Merge(parsed)
		}
		f.markArchiveHandled(key)
	}
}

// markArchiveHandled 记录已合并的归档身份，并把集合限制在 MaxFiles*4 内。
func (f *KeyLogFile) markArchiveHandled(key keyLogArchiveKey) {
	if f.archiveSeen == nil {
		f.archiveSeen = make(map[keyLogArchiveKey]struct{})
	}
	if _, exists := f.archiveSeen[key]; exists {
		return
	}
	f.archiveSeen[key] = struct{}{}
	f.archiveOrder = append(f.archiveOrder, key)
	limit := f.archive.MaxFiles * keyLogArchiveSeenFactor
	for len(f.archiveOrder) > limit {
		oldest := f.archiveOrder[0]
		f.archiveOrder = f.archiveOrder[1:]
		delete(f.archiveSeen, oldest)
	}
}

// warnArchive 输出限频的归档告警；未配置日志器时静默。
func (f *KeyLogFile) warnArchive(format string, args ...any) {
	if f.archive.Logger == nil {
		return
	}
	now := time.Now()
	if !f.lastWarn.IsZero() && now.Sub(f.lastWarn) < time.Minute {
		return
	}
	f.lastWarn = now
	f.archive.Logger.Warnf("tlsdecrypt: "+format, args...)
}

// readKeyLogArchive 读取归档文件；超过 maxBytes 时只读尾部并丢弃首个不完整行。
func readKeyLogArchive(path string, maxBytes int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.Wrapf(err, "tlsdecrypt: open keylog archive %q", path)
	}
	defer func() {
		_ = file.Close()
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, errors.Wrapf(err, "tlsdecrypt: stat keylog archive %q", path)
	}
	start := int64(0)
	if maxBytes > 0 && info.Size() > maxBytes {
		start = info.Size() - maxBytes
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return nil, errors.Wrapf(err, "tlsdecrypt: seek keylog archive %q", path)
		}
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, errors.Wrapf(err, "tlsdecrypt: read keylog archive %q", path)
	}
	if start > 0 {
		newline := bytes.IndexByte(data, '\n')
		if newline < 0 {
			return nil, nil
		}
		data = data[newline+1:]
	}
	return data, nil
}

// readKeyLogFile 打开并完整读取 keylog，同时返回文件状态。
func readKeyLogFile(path string) ([]byte, os.FileInfo, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "tlsdecrypt: open keylog %q", path)
	}
	defer func() {
		_ = file.Close()
	}()
	info, err := file.Stat()
	if err != nil {
		return nil, nil, errors.Wrapf(err, "tlsdecrypt: stat keylog %q", path)
	}
	data, err := io.ReadAll(file)
	if err != nil {
		return nil, nil, errors.Wrapf(err, "tlsdecrypt: read keylog %q", path)
	}
	return data, info, nil
}
