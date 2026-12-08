package detectors

import (
	"bufio"
	"context"

	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// AppEncrypted 表示加密流量（TLS 记录层）。
// 平台不做任何 TLS 解密，只采集 TLS 终结侧的明文，因此识别到加密流量后按策略直接丢弃：
// 不产出任何业务行，只累加丢弃指标。
const AppEncrypted AppProtocol = "encrypted"

const (
	// tlsRecordHeaderLen TLS 记录头长度：ContentType(1) + Version(2) + Length(2)
	tlsRecordHeaderLen = 5
	// tlsRecordVersionMajor TLS 记录头协议版本的主版本号，TLS 恒为 0x03
	tlsRecordVersionMajor = 0x03
	// tlsRecordVersionMaxMinor TLS 记录头协议版本的次版本号上限（0x04 对应 TLS 1.3）
	tlsRecordVersionMaxMinor = 0x04
)

// 编译期断言：确保 EncryptedDetector 实现了 AppProtocolDetector 接口
var _ AppProtocolDetector = (*EncryptedDetector)(nil)

// EncryptedDetector 加密流量检测器。
// Detect 只比对 TLS 记录头，不解析任何内容；Extract 直接返回 ErrStreamDiscarded，
// 由重组器提前结束该流；Build 在丢弃路径上不可达，仅返回明确错误。
type EncryptedDetector struct{}

// isTLSRecord 判断 peek 是否以 TLS 记录头开头。
// 依据为 ContentType ∈ 0x14..0x17（ChangeCipherSpec/Alert/Handshake/ApplicationData）
// 且版本号为 0x03 0x00..0x04；长度不足一个记录头时返回 false，交由后续数据到达后重判。
func isTLSRecord(peek []byte) bool {
	if len(peek) < tlsRecordHeaderLen {
		return false
	}
	if peek[0] < 0x14 || peek[0] > 0x17 {
		return false
	}
	if peek[1] != tlsRecordVersionMajor {
		return false
	}
	return peek[2] <= tlsRecordVersionMaxMinor
}

// Detect 判断当前方向的数据是否为 TLS 记录。
// 两个方向（客户端 ClientHello / 服务端 ServerHello、Alert、ApplicationData）都可能命中，
// 故不区分方向：重组器要求双向 Detect 均为真才会进入提取阶段。
func (d *EncryptedDetector) Detect(
	ctx context.Context,
	peek []byte,
	c2s bool,
) (ok bool, err error) {
	return isTLSRecord(peek), nil
}

// Extract 不解析任何内容，直接返回 ErrStreamDiscarded，通知重组器丢弃该流。
func (d *EncryptedDetector) Extract(
	ctx context.Context,
	clientReader, serverReader *bufio.Reader,
) (clientPayload, serverPayload any, err error) {
	return nil, nil, ErrStreamDiscarded
}

// Build 在丢弃路径上不可达（Extract 已终止该流），仅返回明确错误以便误用时快速暴露。
func (d *EncryptedDetector) Build(
	ctx context.Context,
	baseMeta *n.BaseMeta,
	streamMeta *StreamMeta,
	streamIndex uint32,
	clientPayload, serverPayload any,
	buildTailer BuildTailer,
) (app any, err error) {
	return nil, errors.New("encrypted stream has no build stage")
}

// init 以最低优先级注册加密流量检测器，保证明文协议优先被尝试，避免误丢明文流。
func init() {
	RegisterAppProtocolDetectorWithPriority(AppEncrypted, &EncryptedDetector{}, DetectorPriorityEncrypted)
}
