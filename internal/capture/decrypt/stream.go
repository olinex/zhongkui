package decrypt

import (
	"sort"
	"time"

	"zhongkuisec.com/zhongkui/internal/pkg/errors"
)

// tcpSegment 是一段已从 wire 缓冲复制出来的乱序 TCP 载荷。
type tcpSegment struct {
	// seq 是该段首字节的 32 位 TCP 序列号。
	seq uint32
	// payload 是该段尚未交付的载荷，由重组器独占。
	payload []byte
	// ts 是实际提供该段字节的 TCP 包捕获时间。
	ts time.Time
}

// tcpTimestampSpan 是一段连续已交付字节的捕获时间区间，end 为流内相对偏移的排他上界。
type tcpTimestampSpan struct {
	end uint64
	ts  time.Time
}

// tcpReassembler 恢复单个方向的有序 TCP 字节流。
//
// 序号比较使用 int32(a-b)，因此在相距不足 2^31 字节的正常窗口内可以正确处理
// 32 位序号回绕。实例只由抓包协程访问，不加锁。
type tcpReassembler struct {
	// expectedSeq 是下一个待交付字节的序列号。
	expectedSeq uint32
	// limit 是乱序载荷的总字节上限；小于等于 0 时不允许暂存乱序字节。
	limit int64
	// outOfOrder 按序列号升序保存互不重叠的乱序段。
	outOfOrder []tcpSegment
	// buffered 是 outOfOrder 中载荷的总字节数。
	buffered int64

	// deliveredBytes 是已交付字节总数，也是 timestampAt 使用的流内偏移基准。
	deliveredBytes uint64
	// timestampSpans 保存已交付字节的时间戳分段，end 为累计字节偏移的排他上界。
	timestampSpans []tcpTimestampSpan
}

// newTCPReassembler 创建单向重组器，expectedSeq 为首个待接收载荷字节的序列号。
func newTCPReassembler(expectedSeq uint32, limit int64) *tcpReassembler {
	return &tcpReassembler{
		expectedSeq: expectedSeq,
		limit:       limit,
	}
}

// bufferedBytes 返回当前乱序暂存载荷的字节数，不包含正在回调的有序数据。
func (r *tcpReassembler) bufferedBytes() int64 {
	return r.buffered
}

// expectedSequence 返回下一个待交付字节的序列号。
func (r *tcpReassembler) expectedSequence() uint32 {
	return r.expectedSeq
}

// feed 接收一个 TCP 载荷段，并按有序字节流调用 emit。
//
// 整段已经交付的重传被忽略；与已交付区间重叠的部分只保留新增尾部。
// 与乱序表重叠的新段只填充尚未暂存的区间，已暂存字节继续使用原包时间。
// seq == expectedSeq 的部分立即交付，随后按序列号连续消化乱序表。
//
// emit 的 chunk 只在本次回调期间有效；framer 等需要保留数据的调用方必须自行复制。
// 乱序段在入表时已深拷贝，不依赖 wire 的下一次读取缓冲。
// 待暂存的新增字节超过 limit 时返回 errBufferLimit；该错误属于终止性错误，
// 调用方应停止使用本实例。
func (r *tcpReassembler) feed(seq uint32, payload []byte, ts time.Time, emit func(chunk []byte, ts time.Time)) error {
	if len(payload) == 0 {
		return nil
	}
	if emit == nil {
		return errors.New("decrypt: nil TCP stream emit callback")
	}

	seq, payload = r.trimDeliveredPrefix(seq, payload)
	if len(payload) == 0 {
		return nil
	}

	for _, piece := range r.uncoveredPieces(seq, payload, ts) {
		if len(piece.payload) == 0 {
			continue
		}

		// 前一片交付并消化乱序表后，当前片可能恰好到达期望序号，也可能
		// 因异常重叠落到期望序号之前；统一再裁剪一次。
		piece.seq, piece.payload = r.trimDeliveredPrefix(piece.seq, piece.payload)
		if len(piece.payload) == 0 {
			continue
		}

		if piece.seq == r.expectedSeq {
			r.emitNow(piece, emit)
			r.drain(emit)
			continue
		}
		if !tcpSeqBefore(r.expectedSeq, piece.seq) {
			continue
		}

		additional := int64(len(piece.payload))
		if r.limit <= 0 || r.buffered+additional > r.limit {
			return errBufferLimit
		}
		piece.payload = append([]byte(nil), piece.payload...)
		r.insertOutOfOrder(piece)
	}

	return nil
}

// trimDeliveredPrefix 去除 seq 落在已交付区间内的前缀。
// 若整段都已交付，返回空载荷；否则返回从 expectedSeq 开始的新增尾部。
func (r *tcpReassembler) trimDeliveredPrefix(seq uint32, payload []byte) (uint32, []byte) {
	if !tcpSeqBefore(seq, r.expectedSeq) {
		return seq, payload
	}
	end := seq + uint32(len(payload))
	if !tcpSeqBefore(r.expectedSeq, end) {
		return seq, nil
	}
	skip := r.expectedSeq - seq
	if skip >= uint32(len(payload)) {
		return seq, nil
	}
	return r.expectedSeq, payload[skip:]
}

// uncoveredPieces 返回入参载荷中尚未被乱序表覆盖的连续区间。
// 返回片段仍引用 payload；只有需要入表的片段才由 feed 复制。
func (r *tcpReassembler) uncoveredPieces(seq uint32, payload []byte, ts time.Time) []tcpSegment {
	if len(r.outOfOrder) == 0 {
		return []tcpSegment{{seq: seq, payload: payload, ts: ts}}
	}

	type coverage struct {
		start int64
		end   int64
	}
	payloadLen := int64(len(payload))
	covered := make([]coverage, 0, len(r.outOfOrder))
	for _, stored := range r.outOfOrder {
		// 以入参 seq 为零点，把序号差映射为有符号区间；回绕由 int32 差值自然处理。
		start := int64(int32(stored.seq - seq))
		end := start + int64(len(stored.payload))
		if end <= 0 || start >= payloadLen {
			continue
		}
		if start < 0 {
			start = 0
		}
		if end > payloadLen {
			end = payloadLen
		}
		if start < end {
			covered = append(covered, coverage{start: start, end: end})
		}
	}
	if len(covered) == 0 {
		return []tcpSegment{{seq: seq, payload: payload, ts: ts}}
	}

	sort.Slice(covered, func(i, j int) bool {
		if covered[i].start == covered[j].start {
			return covered[i].end < covered[j].end
		}
		return covered[i].start < covered[j].start
	})

	pieces := make([]tcpSegment, 0, len(covered)+1)
	cursor := int64(0)
	appendRange := func(start, end int64) {
		if end <= start {
			return
		}
		pieces = append(pieces, tcpSegment{
			seq:     seq + uint32(start),
			payload: payload[start:end],
			ts:      ts,
		})
	}
	for _, interval := range covered {
		if interval.start > cursor {
			appendRange(cursor, interval.start)
		}
		if interval.end > cursor {
			cursor = interval.end
		}
	}
	if cursor < payloadLen {
		appendRange(cursor, payloadLen)
	}
	return pieces
}

// insertOutOfOrder 按序列号插入互不重叠的乱序段。
func (r *tcpReassembler) insertOutOfOrder(seg tcpSegment) {
	index := sort.Search(len(r.outOfOrder), func(i int) bool {
		return !tcpSeqBefore(r.outOfOrder[i].seq, seg.seq)
	})
	r.outOfOrder = append(r.outOfOrder, tcpSegment{})
	copy(r.outOfOrder[index+1:], r.outOfOrder[index:])
	r.outOfOrder[index] = seg
	r.buffered += int64(len(seg.payload))
}

// drain 从 expectedSeq 开始连续消化乱序表。
func (r *tcpReassembler) drain(emit func(chunk []byte, ts time.Time)) {
	for len(r.outOfOrder) > 0 {
		seg := r.outOfOrder[0]
		originalLen := len(seg.payload)

		if tcpSeqBefore(seg.seq, r.expectedSeq) {
			end := seg.seq + uint32(originalLen)
			if !tcpSeqBefore(r.expectedSeq, end) {
				r.popFrontOutOfOrder()
				continue
			}
			skip := r.expectedSeq - seg.seq
			if skip >= uint32(originalLen) {
				r.popFrontOutOfOrder()
				continue
			}
			seg.seq = r.expectedSeq
			seg.payload = seg.payload[skip:]
		}
		if seg.seq != r.expectedSeq {
			return
		}

		r.popFrontOutOfOrder()
		r.emitNow(seg, emit)
	}
}

// popFrontOutOfOrder 移除队首乱序段并释放其载荷引用。
func (r *tcpReassembler) popFrontOutOfOrder() {
	if len(r.outOfOrder) == 0 {
		return
	}
	r.buffered -= int64(len(r.outOfOrder[0].payload))
	r.outOfOrder[0] = tcpSegment{}
	r.outOfOrder = r.outOfOrder[1:]
	if len(r.outOfOrder) == 0 {
		r.outOfOrder = nil
	}
}

// emitNow 推进期望序号并记录时间戳分段，然后把该段交给回调。
func (r *tcpReassembler) emitNow(seg tcpSegment, emit func(chunk []byte, ts time.Time)) {
	length := uint64(len(seg.payload))
	r.expectedSeq += uint32(len(seg.payload))
	r.deliveredBytes += length
	end := r.deliveredBytes

	if len(r.timestampSpans) > 0 && r.timestampSpans[len(r.timestampSpans)-1].ts.Equal(seg.ts) {
		r.timestampSpans[len(r.timestampSpans)-1].end = end
	} else {
		r.timestampSpans = append(r.timestampSpans, tcpTimestampSpan{end: end, ts: seg.ts})
	}

	emit(seg.payload, seg.ts)
}

// timestampAt 返回流内零基字节偏移 offset 所属 TCP 段的捕获时间。
//
// offset 必须相对于创建实例时的 expectedSeq；offset 恰好等于已交付字节总数时
// 视为流尾，返回最后一个已交付段的时间。offset 超出流尾或尚未交付时返回 false。
func (r *tcpReassembler) timestampAt(offset uint64) (time.Time, bool) {
	if r.deliveredBytes == 0 || offset > r.deliveredBytes {
		return time.Time{}, false
	}
	if offset == r.deliveredBytes {
		return r.timestampSpans[len(r.timestampSpans)-1].ts, true
	}
	index := sort.Search(len(r.timestampSpans), func(i int) bool {
		return r.timestampSpans[i].end > offset
	})
	if index >= len(r.timestampSpans) {
		return time.Time{}, false
	}
	return r.timestampSpans[index].ts, true
}

// tcpSeqBefore 按 RFC 1982 的有符号差值比较两个 32 位 TCP 序列号。
func tcpSeqBefore(a, b uint32) bool {
	return int32(a-b) < 0
}
