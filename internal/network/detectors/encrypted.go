package detectors

import (
	"bufio"
	"context"

	n "zhongkuisec.com/zhongkui/internal/models/network"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
	pkgtls "zhongkuisec.com/zhongkui/internal/pkg/tls"
)

// AppEncrypted 表示未被采集侧解密的 TLS 记录流。
// 后端应用层检测器只处理明文；采集侧启用 capture.decrypt 时可按本地 NSS keylog
// 解密 TLS 流并把明文 TCP 报文写入 pcap，无法解密的 TLS 流在采集侧直接丢弃、不会上传。
// 未启用解密时到达后端的 TLS 记录流按策略直接丢弃：不产出任何业务行，只累加丢弃指标。
const AppEncrypted AppProtocol = "encrypted"

// 编译期断言：确保 EncryptedDetector 实现了 AppProtocolDetector 接口
var _ AppProtocolDetector = (*EncryptedDetector)(nil)

// EncryptedDetector 未解密 TLS 记录流检测器。
// Detect 只比对 TLS 记录头，不解析任何内容；Extract 直接返回 ErrStreamDiscarded，
// 由重组器提前结束该流；Build 在丢弃路径上不可达，仅返回明确错误。
type EncryptedDetector struct{}

// isTLSRecord 判断 peek 是否以完整 TLS 记录头开头。
// 长度不足一个记录头时返回 false，交由后续数据到达后重判。
func isTLSRecord(peek []byte) bool {
	return pkgtls.LooksLikeRecord(peek, pkgtls.RecordHeaderLen)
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

// init 以最低优先级注册未解密 TLS 记录流检测器，保证明文协议优先被尝试，避免误丢明文流。
func init() {
	RegisterAppProtocolDetectorWithPriority(AppEncrypted, &EncryptedDetector{}, DetectorPriorityEncrypted)
}
