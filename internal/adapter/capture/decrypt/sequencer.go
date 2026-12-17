package decrypt

import (
	"time"

	"zhongkuisec.com/zhongkui/internal/adapter/capture/wire"
	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// tcpSequenceState 是单向 TCP 明文序号空间及合成模板状态。
type tcpSequenceState struct {
	isn         uint32
	base        uint32
	emitted     uint64
	finCount    uint32
	synWritten  bool
	initialized bool
	isnSet      bool

	template         *frameTemplate
	templateBorrowed bool
	firstTime        time.Time
}

// flowSequencer 维护一条双向流的明文序号空间与握手补发状态。
// 零值可直接使用；未观察到 ISN 的方向按 isn=0、base=1 处理。
type flowSequencer struct {
	c2s tcpSequenceState
	s2c tcpSequenceState

	thirdAckWritten bool
}

// newFlowSequencer 创建零值的双向序号器。
func newFlowSequencer() *flowSequencer {
	return &flowSequencer{}
}

func (s *flowSequencer) init() {
	if !s.c2s.initialized {
		s.c2s.base = s.c2s.isn + 1
		s.c2s.initialized = true
	}
	if !s.s2c.initialized {
		s.s2c.base = s.s2c.isn + 1
		s.s2c.initialized = true
	}
}

func (s *flowSequencer) direction(c2s bool) *tcpSequenceState {
	if c2s {
		return &s.c2s
	}
	return &s.s2c
}

func (s *flowSequencer) peer(c2s bool) *tcpSequenceState {
	return s.direction(!c2s)
}

// setISN 记录方向 ISN、该方向是否已经写出 SYN，以及合成帧模板。
// 未见 SYN 时，调用方以首个载荷 seq-1 作为 isn、synWritten=false。
func (s *flowSequencer) setISN(c2s bool, isn uint32, synWritten bool, tmpl *frameTemplate, ts time.Time) {
	d := s.direction(c2s)
	if !d.isnSet || (synWritten && !d.synWritten && d.emitted == 0 && d.finCount == 0) {
		d.isn = isn
		d.base = isn + 1
		d.initialized = true
		d.isnSet = true
	}
	if synWritten {
		d.synWritten = true
	}
	if tmpl != nil && (d.template == nil || d.templateBorrowed) {
		d.template = tmpl
		d.templateBorrowed = false
	}
	if d.firstTime.IsZero() && !ts.IsZero() {
		d.firstTime = ts
	}
}

// markThirdAck 表示真实第三次握手 ACK 已经由 Manager 放行，不得重复补发。
func (s *flowSequencer) markThirdAck() {
	s.thirdAckWritten = true
}

func (s *flowSequencer) templateFor(c2s bool) (*frameTemplate, time.Time, error) {
	d := s.direction(c2s)
	if d.template != nil {
		return d.template, d.firstTime, nil
	}
	peer := s.peer(c2s)
	if peer.template != nil {
		d.template = peer.template.swapped()
		d.templateBorrowed = true
		if d.firstTime.IsZero() {
			d.firstTime = peer.firstTime
		}
		return d.template, d.firstTime, nil
	}
	return nil, time.Time{}, errors.Newf("decrypt: no frame template for direction c2s=%v", c2s)
}

func (s *flowSequencer) ackFor(c2s bool) uint32 {
	peer := s.peer(c2s)
	return peer.base + uint32(peer.emitted) + peer.finCount
}

// data 生成一个 ACK|PSH 明文数据包，成功后增加该方向已输出字节数。
func (s *flowSequencer) data(c2s bool, plaintext []byte, ts time.Time) (*wire.RawPacket, error) {
	s.init()
	d := s.direction(c2s)
	tmpl, tmplTime, err := s.templateFor(c2s)
	if err != nil {
		return nil, err
	}
	if ts.IsZero() {
		ts = tmplTime
	}
	seq := d.base + uint32(d.emitted)
	frame, err := buildFrame(tmpl, seq, s.ackFor(c2s), rewriterTCPFlagACK|rewriterTCPFlagPSH, plaintext, ts)
	if err != nil {
		return nil, err
	}
	d.emitted += uint64(len(plaintext))
	return frame, nil
}

// fin 生成 FIN|ACK，成功后将 FIN 占用的一个序号记入 finCount。
func (s *flowSequencer) fin(c2s bool, ts time.Time) (*wire.RawPacket, error) {
	s.init()
	d := s.direction(c2s)
	tmpl, tmplTime, err := s.templateFor(c2s)
	if err != nil {
		return nil, err
	}
	if ts.IsZero() {
		ts = tmplTime
	}
	seq := d.base + uint32(d.emitted) + d.finCount
	frame, err := buildFrame(tmpl, seq, s.ackFor(c2s), rewriterTCPFlagFIN|rewriterTCPFlagACK, nil, ts)
	if err != nil {
		return nil, err
	}
	d.finCount = 1
	return frame, nil
}

// rst 生成 RST|ACK；RST 不额外占用正常数据序号。
func (s *flowSequencer) rst(c2s bool, ts time.Time) (*wire.RawPacket, error) {
	s.init()
	d := s.direction(c2s)
	tmpl, tmplTime, err := s.templateFor(c2s)
	if err != nil {
		return nil, err
	}
	if ts.IsZero() {
		ts = tmplTime
	}
	seq := d.base + uint32(d.emitted) + d.finCount
	return buildFrame(tmpl, seq, s.ackFor(c2s), rewriterTCPFlagRST|rewriterTCPFlagACK, nil, ts)
}

// ensureHandshakeChecked 按缺失顺序补 SYN、SYN-ACK 与第三次 ACK，并返回首个合成错误。
// 成功生成的步骤会立即标记，重复调用不会重复输出；已生成的前序帧仍随结果返回，其状态也已推进。
func (s *flowSequencer) ensureHandshakeChecked() ([]*wire.RawPacket, error) {
	s.init()
	var frames []*wire.RawPacket

	if !s.c2s.synWritten {
		tmpl, ts, err := s.templateFor(true)
		if err != nil {
			return frames, err
		}
		frame, err := buildFrame(tmpl, s.c2s.isn, 0, rewriterTCPFlagSYN, nil, ts)
		if err != nil {
			return frames, err
		}
		s.c2s.synWritten = true
		frames = append(frames, frame)
	}

	if !s.s2c.synWritten {
		tmpl, ts, err := s.templateFor(false)
		if err != nil {
			return frames, err
		}
		frame, err := buildFrame(tmpl, s.s2c.isn, s.c2s.base, rewriterTCPFlagSYN|rewriterTCPFlagACK, nil, ts)
		if err != nil {
			return frames, err
		}
		s.s2c.synWritten = true
		frames = append(frames, frame)
	}

	if !s.thirdAckWritten {
		tmpl, ts, err := s.templateFor(true)
		if err != nil {
			return frames, err
		}
		frame, err := buildFrame(tmpl, s.c2s.base, s.s2c.base, rewriterTCPFlagACK, nil, ts)
		if err != nil {
			return frames, err
		}
		s.thirdAckWritten = true
		frames = append(frames, frame)
	}

	return frames, nil
}
