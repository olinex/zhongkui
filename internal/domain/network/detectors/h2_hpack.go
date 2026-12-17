// h2_hpack.go 实现 h2 头块拼接与 HPACK 解码：HEADERS 与 CONTINUATION 拼成完整头块后解码，
// 再把伪头与普通头拆分给流状态机。HPACK 动态表按方向独立，且必须按连接顺序解码。
package detectors

import (
	"strings"

	"golang.org/x/net/http2/hpack"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// h2HeaderKind 表示一个头块的语义，决定伪头映射到流的请求侧还是响应侧。
type h2HeaderKind uint8

const (
	// h2HeaderRequest 表示请求头块（客户端方向的 HEADERS，且该流尚未出现请求头）。
	h2HeaderRequest h2HeaderKind = iota
	// h2HeaderRequestTrailer 表示请求尾块（客户端方向、带 END_STREAM 的 HEADERS）。
	h2HeaderRequestTrailer
	// h2HeaderResponse 表示响应头块（服务端方向的 HEADERS，且该流尚未出现响应头）。
	h2HeaderResponse
	// h2HeaderResponseTrailer 表示响应尾块（服务端方向、带 END_STREAM 的 HEADERS）。
	h2HeaderResponseTrailer
	// h2HeaderPushRequest 表示 PUSH_PROMISE 携带的被推送流请求头块。
	h2HeaderPushRequest
)

// h2HeaderBlock 表示一个正在拼接的头块：由 HEADERS 或 PUSH_PROMISE 起始，
// 若未带 END_HEADERS 则由同方向的 CONTINUATION 继续补齐。
type h2HeaderBlock struct {
	// streamID 头块内容所属流标识（PUSH_PROMISE 为被推送流）
	streamID uint32
	// frameStreamID 承载该头块的帧所在的流标识（PUSH_PROMISE 为父流，CONTINUATION 必须一致）
	frameStreamID uint32
	// kind 头块语义
	kind h2HeaderKind
	// parentStreamID 推送头块的父流标识，非推送块为 0
	parentStreamID uint32
	// fragments 已收到的头块片段（按到达顺序拼接）
	fragments []byte
}

// append 把一段头块片段拼接到块尾部。
func (b *h2HeaderBlock) append(fragment []byte) {
	b.fragments = append(b.fragments, fragment...)
}

// h2DecodeHeaderBlock 解码拼接到 END_HEADERS 的头块。
// 同一方向的头块不会被其他帧打断（RFC 9113 要求 CONTINUATION 紧随），
// 因此按到达顺序逐块解码即可满足「头块按连接顺序解码」的约束。
func h2DecodeHeaderBlock(dir *h2Dir, block *h2HeaderBlock) ([]hpack.HeaderField, error) {
	fields, err := dir.hpack.DecodeFull(block.fragments)
	if err != nil {
		return nil, errors.Wrapf(err, "http2 hpack decode failed, stream=%d", block.streamID)
	}
	return fields, nil
}

// h2ExtractPseudo 把头字段拆分为伪头映射与普通头切片。
// 普通头保持原顺序并保留同名重复项；伪头以「:name」为键，同名重复时后者覆盖前者。
func h2ExtractPseudo(fields []hpack.HeaderField) (pseudo map[string]string, headers []H2Header) {
	pseudo = make(map[string]string, 4)
	headers = make([]H2Header, 0, len(fields))
	for _, field := range fields {
		if strings.HasPrefix(field.Name, ":") {
			pseudo[field.Name] = field.Value
			continue
		}
		headers = append(headers, H2Header{Name: field.Name, Value: field.Value})
	}
	return pseudo, headers
}

// h2ApplySettingsLimit 按对端 SETTINGS 调整某方向的帧长度上限与 HPACK 动态表尺寸上限。
// 语义：SETTINGS 由发送方声明「我能接收/解码的上限」，因此作用于反方向（本端接收该方向数据）。
func (d *h2Dir) h2ApplySettingsLimit(last map[uint16]uint32) error {
	if value, ok := last[h2SettingMaxFrameSize]; ok {
		if value < h2MinMaxFrameSize || value > h2MaxMaxFrameSize {
			return errors.Newf("http2 SETTINGS_MAX_FRAME_SIZE %d out of range", value)
		}
		d.maxFrameSize = value
	}
	if value, ok := last[h2SettingHeaderTableSize]; ok {
		// 只放宽解码器允许的动态表尺寸，实际尺寸由对端在头块中下发的表尺寸更新指令决定
		d.hpack.SetAllowedMaxDynamicTableSize(value)
		d.hpackLimit = value
	}
	return nil
}
