package decrypt

import (
	"errors"
	"math"
	"math/rand"
	"testing"
	"time"
)

var (
	streamTestT1 = time.Date(2026, 12, 10, 9, 0, 0, 1, time.UTC)
	streamTestT2 = time.Date(2026, 12, 10, 9, 0, 0, 2, time.UTC)
	streamTestT3 = time.Date(2026, 12, 10, 9, 0, 0, 3, time.UTC)
)

type streamTestChunk struct {
	data string
	ts   time.Time
}

type streamTestCollector struct {
	chunks []streamTestChunk
}

func (c *streamTestCollector) emit(chunk []byte, ts time.Time) {
	c.chunks = append(c.chunks, streamTestChunk{data: string(chunk), ts: ts})
}

func (c *streamTestCollector) joined() string {
	result := ""
	for _, chunk := range c.chunks {
		result += chunk.data
	}
	return result
}

func TestTCPReassemblerOrderedAndRetransmission(t *testing.T) {
	r := newTCPReassembler(100, 1024)
	collector := &streamTestCollector{}

	if err := r.feed(100, []byte("abc"), streamTestT1, collector.emit); err != nil {
		t.Fatalf("feed ordered segment: %v", err)
	}
	if err := r.feed(103, []byte("def"), streamTestT2, collector.emit); err != nil {
		t.Fatalf("feed next segment: %v", err)
	}
	if err := r.feed(100, []byte("abcdef"), streamTestT3, collector.emit); err != nil {
		t.Fatalf("feed full retransmission: %v", err)
	}
	if err := r.feed(106, nil, streamTestT3, collector.emit); err != nil {
		t.Fatalf("feed empty payload: %v", err)
	}

	if got, want := collector.joined(), "abcdef"; got != want {
		t.Fatalf("joined stream = %q, want %q", got, want)
	}
	if len(collector.chunks) != 2 {
		t.Fatalf("emitted %d chunks, want 2: %#v", len(collector.chunks), collector.chunks)
	}
	if collector.chunks[0].ts != streamTestT1 || collector.chunks[1].ts != streamTestT2 {
		t.Fatalf("ordered chunks have wrong timestamps: %#v", collector.chunks)
	}
	if r.bufferedBytes() != 0 {
		t.Fatalf("buffered bytes = %d, want 0", r.bufferedBytes())
	}

	for _, test := range []struct {
		offset uint64
		want   time.Time
	}{
		{offset: 0, want: streamTestT1},
		{offset: 2, want: streamTestT1},
		{offset: 3, want: streamTestT2},
		{offset: 5, want: streamTestT2},
		{offset: 6, want: streamTestT2}, // 流尾偏移返回最后一个实际段的时间。
	} {
		got, ok := r.timestampAt(test.offset)
		if !ok || got != test.want {
			t.Errorf("timestampAt(%d) = %s, %v; want %s, true", test.offset, got, ok, test.want)
		}
	}
	if _, ok := r.timestampAt(7); ok {
		t.Fatal("timestampAt beyond stream tail should fail")
	}
}

func TestTCPReassemblerPartialOverlapOnlyEmitsNewTail(t *testing.T) {
	r := newTCPReassembler(100, 1024)
	collector := &streamTestCollector{}

	if err := r.feed(100, []byte("abc"), streamTestT1, collector.emit); err != nil {
		t.Fatal(err)
	}
	if err := r.feed(101, []byte("bcdef"), streamTestT2, collector.emit); err != nil {
		t.Fatalf("feed overlapping segment: %v", err)
	}

	if got, want := collector.joined(), "abcdef"; got != want {
		t.Fatalf("joined stream = %q, want %q", got, want)
	}
	if len(collector.chunks) != 2 || collector.chunks[1].data != "def" || collector.chunks[1].ts != streamTestT2 {
		t.Fatalf("overlap emitted wrong chunks: %#v", collector.chunks)
	}
	if r.expectedSequence() != 106 {
		t.Fatalf("expected sequence = %d, want 106", r.expectedSequence())
	}
}

func TestTCPReassemblerOutOfOrderGapFillPreservesSourceTimestamps(t *testing.T) {
	r := newTCPReassembler(100, 1024)
	collector := &streamTestCollector{}

	// 先缓存 [102,106) 的 cdef，再缓存 [106,109) 的 ghi。
	if err := r.feed(102, []byte("cdef"), streamTestT2, collector.emit); err != nil {
		t.Fatal(err)
	}
	if err := r.feed(106, []byte("ghi"), streamTestT3, collector.emit); err != nil {
		t.Fatal(err)
	}
	if r.bufferedBytes() != 7 || len(collector.chunks) != 0 {
		t.Fatalf("before gap fill: buffered=%d chunks=%d, want 7 and 0", r.bufferedBytes(), len(collector.chunks))
	}

	// 补洞包自身携带 ab，并与已缓存的 cdef 重叠。只能交付新增的 ab，
	// 随后消化出的 cdef/ghi 必须继续使用各自入表时的时间。
	if err := r.feed(100, []byte("abcd"), streamTestT1, collector.emit); err != nil {
		t.Fatalf("feed hole-filling segment: %v", err)
	}

	if got, want := collector.joined(), "abcdefghi"; got != want {
		t.Fatalf("joined stream = %q, want %q", got, want)
	}
	want := []streamTestChunk{
		{data: "ab", ts: streamTestT1},
		{data: "cdef", ts: streamTestT2},
		{data: "ghi", ts: streamTestT3},
	}
	if len(collector.chunks) != len(want) {
		t.Fatalf("emitted %#v, want %#v", collector.chunks, want)
	}
	for i := range want {
		if collector.chunks[i] != want[i] {
			t.Errorf("chunk %d = %#v, want %#v", i, collector.chunks[i], want[i])
		}
	}
	if r.bufferedBytes() != 0 {
		t.Fatalf("buffered bytes after drain = %d, want 0", r.bufferedBytes())
	}
	if got, _ := r.timestampAt(4); got != streamTestT2 {
		t.Fatalf("timestampAt(4) = %s, want T2", got)
	}
	if got, _ := r.timestampAt(7); got != streamTestT3 {
		t.Fatalf("timestampAt(7) = %s, want T3", got)
	}
}

func TestTCPReassemblerOutOfOrderOverlapKeepsOriginalBytes(t *testing.T) {
	r := newTCPReassembler(100, 1024)
	collector := &streamTestCollector{}

	if err := r.feed(102, []byte("cdef"), streamTestT2, collector.emit); err != nil {
		t.Fatal(err)
	}
	// ef 已由 T2 提供，只有 gh 是新增尾部；重传包的 T3 不得覆盖 ef 的来源。
	if err := r.feed(104, []byte("efgh"), streamTestT3, collector.emit); err != nil {
		t.Fatal(err)
	}
	if r.bufferedBytes() != 6 {
		t.Fatalf("buffered bytes = %d, want 6", r.bufferedBytes())
	}
	if err := r.feed(100, []byte("ab"), streamTestT1, collector.emit); err != nil {
		t.Fatal(err)
	}

	want := []streamTestChunk{
		{data: "ab", ts: streamTestT1},
		{data: "cdef", ts: streamTestT2},
		{data: "gh", ts: streamTestT3},
	}
	if len(collector.chunks) != len(want) {
		t.Fatalf("emitted %#v, want %#v", collector.chunks, want)
	}
	for i := range want {
		if collector.chunks[i] != want[i] {
			t.Errorf("chunk %d = %#v, want %#v", i, collector.chunks[i], want[i])
		}
	}
}

func TestTCPReassemblerCopiesOutOfOrderPayload(t *testing.T) {
	r := newTCPReassembler(100, 1024)
	collector := &streamTestCollector{}
	wirePayload := []byte("cdef")

	if err := r.feed(102, wirePayload, streamTestT2, collector.emit); err != nil {
		t.Fatal(err)
	}
	for i := range wirePayload {
		wirePayload[i] = 'X'
	}
	if err := r.feed(100, []byte("ab"), streamTestT1, collector.emit); err != nil {
		t.Fatal(err)
	}
	if got, want := collector.joined(), "abcdef"; got != want {
		t.Fatalf("joined stream = %q, want %q; out-of-order payload was not copied", got, want)
	}
}

func TestTCPReassemblerSequenceWrap(t *testing.T) {
	start := uint32(math.MaxUint32 - 2) // 0xfffffffd，随后依次为 fffffffe、ffffffff、0、1、2。
	r := newTCPReassembler(start, 1024)
	collector := &streamTestCollector{}

	if err := r.feed(start+3, []byte("def"), streamTestT2, collector.emit); err != nil {
		t.Fatalf("feed out-of-order segment across wrap: %v", err)
	}
	if err := r.feed(start, []byte("abc"), streamTestT1, collector.emit); err != nil {
		t.Fatalf("feed wrapped prefix: %v", err)
	}
	if got, want := collector.joined(), "abcdef"; got != want {
		t.Fatalf("joined stream = %q, want %q", got, want)
	}
	if r.expectedSequence() != start+6 {
		t.Fatalf("expected sequence = %d, want %d", r.expectedSequence(), start+6)
	}
}

func TestTCPReassemblerPartialOverlapAcrossWrap(t *testing.T) {
	start := uint32(math.MaxUint32 - 2)
	r := newTCPReassembler(start, 1024)
	collector := &streamTestCollector{}

	if err := r.feed(start, []byte("abc"), streamTestT1, collector.emit); err != nil {
		t.Fatal(err)
	}
	// 期望序号已经回绕到 0；重传段从 fffffffe 开始，只应交付 0 起始的 defg。
	if err := r.feed(start+1, []byte("bcdefg"), streamTestT2, collector.emit); err != nil {
		t.Fatal(err)
	}
	if got, want := collector.joined(), "abcdefg"; got != want {
		t.Fatalf("joined stream = %q, want %q", got, want)
	}
	if len(collector.chunks) != 2 || collector.chunks[1].data != "defg" {
		t.Fatalf("wrap overlap emitted wrong chunks: %#v", collector.chunks)
	}
}

func TestTCPReassemblerRandomizedOrderAndOverlap(t *testing.T) {
	const total = 512
	want := make([]byte, total)
	for i := range want {
		want[i] = byte(i % 251)
	}

	type inputSegment struct {
		offset  int
		payload []byte
		ts      time.Time
	}
	rng := rand.New(rand.NewSource(42))
	inputs := make([]inputSegment, 0, 128)
	for start := 0; start < total; {
		end := min(total, start+1+rng.Intn(37))
		inputs = append(inputs, inputSegment{
			offset:  start,
			payload: want[start:end],
			ts:      streamTestT1.Add(time.Duration(start) * time.Millisecond),
		})
		start = end
	}
	for i := 0; i < 100; i++ {
		start := rng.Intn(total)
		end := min(total, start+1+rng.Intn(60))
		inputs = append(inputs, inputSegment{
			offset:  start,
			payload: want[start:end],
			ts:      streamTestT2.Add(time.Duration(i) * time.Millisecond),
		})
	}
	rng.Shuffle(len(inputs), func(i, j int) {
		inputs[i], inputs[j] = inputs[j], inputs[i]
	})

	const base = uint32(1000)
	r := newTCPReassembler(base, total*2)
	collector := &streamTestCollector{}
	for i, input := range inputs {
		if err := r.feed(base+uint32(input.offset), input.payload, input.ts, collector.emit); err != nil {
			t.Fatalf("feed input %d (offset %d, len %d): %v", i, input.offset, len(input.payload), err)
		}
	}

	if got := collector.joined(); got != string(want) {
		t.Fatalf("randomized stream length/content mismatch: got %d bytes, want %d", len(got), len(want))
	}
	if r.expectedSequence() != base+total {
		t.Fatalf("expected sequence = %d, want %d", r.expectedSequence(), base+total)
	}
	if r.bufferedBytes() != 0 {
		t.Fatalf("buffered bytes = %d, want 0", r.bufferedBytes())
	}
	for offset := uint64(0); offset < total; offset++ {
		if _, ok := r.timestampAt(offset); !ok {
			t.Fatalf("timestampAt(%d) missing after complete stream", offset)
		}
	}
}

func TestTCPReassemblerBufferLimit(t *testing.T) {
	r := newTCPReassembler(100, 4)
	collector := &streamTestCollector{}

	if err := r.feed(104, []byte("efgh"), streamTestT1, collector.emit); err != nil {
		t.Fatalf("feed exactly limit bytes: %v", err)
	}
	if err := r.feed(108, []byte("i"), streamTestT2, collector.emit); !errors.Is(err, errBufferLimit) {
		t.Fatalf("feed beyond limit error = %v, want errBufferLimit", err)
	}
	if r.bufferedBytes() != 4 {
		t.Fatalf("buffered bytes = %d, want 4", r.bufferedBytes())
	}

	zeroLimit := newTCPReassembler(100, 0)
	if err := zeroLimit.feed(101, []byte("x"), streamTestT1, collector.emit); !errors.Is(err, errBufferLimit) {
		t.Fatalf("zero-limit out-of-order feed error = %v, want errBufferLimit", err)
	}
}
