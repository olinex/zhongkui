package decrypt

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

func buildFramingTestRecord(contentType uint8, version uint16, payload []byte) []byte {
	record := make([]byte, tlsRecordHeaderBytes+len(payload))
	record[0] = contentType
	binary.BigEndian.PutUint16(record[1:3], version)
	binary.BigEndian.PutUint16(record[3:5], uint16(len(payload)))
	copy(record[tlsRecordHeaderBytes:], payload)
	return record
}

func collectFramingTestRecords(records *[]tlsRecord) func(tlsRecord) error {
	return func(rec tlsRecord) error {
		// 模拟真实消费者保留记录：复制只在回调期间有效的 payload。
		rec.payload = append([]byte(nil), rec.payload...)
		*records = append(*records, rec)
		return nil
	}
}

func TestRecordFramerSingleRecord(t *testing.T) {
	framer := newRecordFramer(0)
	var records []tlsRecord
	raw := buildFramingTestRecord(0x17, 0x0303, []byte("ciphertext"))

	if err := framer.push(raw, streamTestT1, collectFramingTestRecords(&records)); err != nil {
		t.Fatalf("push complete record: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	got := records[0]
	if got.contentType != 0x17 || got.version != 0x0303 || string(got.payload) != "ciphertext" {
		t.Fatalf("record = type=%#x version=%#x payload=%q, want application data 0x0303 ciphertext",
			got.contentType, got.version, got.payload)
	}
	if !got.timestamp.Equal(streamTestT1) {
		t.Fatalf("timestamp = %s, want T1", got.timestamp)
	}
	if framer.pendingBytes() != 0 {
		t.Fatalf("pending bytes = %d, want 0", framer.pendingBytes())
	}
}

func TestRecordFramerByteByByteAcrossChunks(t *testing.T) {
	framer := newRecordFramer(0)
	var records []tlsRecord
	raw := buildFramingTestRecord(0x16, 0x0301, []byte("handshake-body"))

	for i, b := range raw {
		ts := streamTestT1.Add(time.Duration(i) * time.Millisecond)
		before := framer.pendingBytes()
		if err := framer.push([]byte{b}, ts, collectFramingTestRecords(&records)); err != nil {
			t.Fatalf("push byte %d: %v", i, err)
		}
		if i < len(raw)-1 {
			if len(records) != 0 {
				t.Fatalf("record emitted at byte %d before completion", i)
			}
			if framer.pendingBytes() <= before {
				t.Fatalf("pending bytes did not advance at byte %d: before=%d after=%d", i, before, framer.pendingBytes())
			}
			continue
		}
		if len(records) != 1 {
			t.Fatalf("got %d records after final byte, want 1", len(records))
		}
		if !records[0].timestamp.Equal(ts) {
			t.Fatalf("final-byte timestamp = %s, want %s", records[0].timestamp, ts)
		}
	}
	if string(records[0].payload) != "handshake-body" {
		t.Fatalf("payload = %q, want handshake-body", records[0].payload)
	}
	if framer.pendingBytes() != 0 {
		t.Fatalf("pending bytes = %d, want 0", framer.pendingBytes())
	}
}

func TestRecordFramerMultipleRecordsInOneChunk(t *testing.T) {
	framer := newRecordFramer(0)
	var records []tlsRecord
	first := buildFramingTestRecord(0x14, 0x0303, []byte{0x01})
	second := buildFramingTestRecord(0x15, 0x0303, []byte{0x02, 0x03})
	third := buildFramingTestRecord(0x17, 0x0304, []byte("last"))
	raw := bytes.Join([][]byte{first, second, third}, nil)

	if err := framer.push(raw, streamTestT2, collectFramingTestRecords(&records)); err != nil {
		t.Fatal(err)
	}
	if len(records) != 3 {
		t.Fatalf("got %d records, want 3", len(records))
	}
	wantPayloads := []string{"\x01", "\x02\x03", "last"}
	wantTypes := []uint8{0x14, 0x15, 0x17}
	for i := range records {
		if string(records[i].payload) != wantPayloads[i] || records[i].contentType != wantTypes[i] {
			t.Errorf("record %d = type=%#x payload=%q", i, records[i].contentType, records[i].payload)
		}
		if !records[i].timestamp.Equal(streamTestT2) {
			t.Errorf("record %d timestamp = %s, want shared T2", i, records[i].timestamp)
		}
	}
}

func TestRecordFramerTimestampIsCompletingChunk(t *testing.T) {
	framer := newRecordFramer(0)
	var records []tlsRecord
	raw := buildFramingTestRecord(0x17, 0x0303, []byte("0123456789"))

	if err := framer.push(raw[:8], streamTestT1, collectFramingTestRecords(&records)); err != nil {
		t.Fatal(err)
	}
	if framer.pendingBytes() != 8 || len(records) != 0 {
		t.Fatalf("after partial: pending=%d records=%d, want 8 and 0", framer.pendingBytes(), len(records))
	}
	// 第二个 chunk 提供剩余 7 个字节，记录完成时间必须取该 chunk 的 T2。
	if err := framer.push(raw[8:], streamTestT2, collectFramingTestRecords(&records)); err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !records[0].timestamp.Equal(streamTestT2) {
		t.Fatalf("completed record = %#v, want timestamp T2", records)
	}
}

func TestRecordFramerZeroLengthRecordUsesHeaderTimestamp(t *testing.T) {
	framer := newRecordFramer(0)
	var records []tlsRecord
	raw := buildFramingTestRecord(0x15, 0x0303, nil)

	if err := framer.push(raw[:4], streamTestT1, collectFramingTestRecords(&records)); err != nil {
		t.Fatal(err)
	}
	if err := framer.push(raw[4:], streamTestT2, collectFramingTestRecords(&records)); err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || !records[0].timestamp.Equal(streamTestT2) {
		t.Fatalf("zero-length record = %#v, want header-final-byte T2", records)
	}
}

func TestRecordFramerInvalidHeader(t *testing.T) {
	tests := []struct {
		name       string
		mutate     func([]byte)
		limit      int
		wantBroken bool
	}{
		{
			name: "invalid content type",
			mutate: func(raw []byte) {
				raw[0] = 0x18
			},
			wantBroken: true,
		},
		{
			name: "invalid major version",
			mutate: func(raw []byte) {
				raw[1] = 0x02
			},
			wantBroken: true,
		},
		{
			name: "unsupported minor version",
			mutate: func(raw []byte) {
				raw[2] = 0x05
			},
			wantBroken: true,
		},
		{
			name: "payload over protocol maximum",
			mutate: func(raw []byte) {
				binary.BigEndian.PutUint16(raw[3:5], maxTLSRecordPayload+1)
			},
			wantBroken: true,
		},
		{
			name: "payload over caller limit",
			mutate: func(raw []byte) {
				binary.BigEndian.PutUint16(raw[3:5], 32)
			},
			limit:      16,
			wantBroken: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			framer := newRecordFramer(test.limit)
			raw := buildFramingTestRecord(0x17, 0x0303, []byte("payload"))
			test.mutate(raw)
			var records []tlsRecord
			err := framer.push(raw[:5], streamTestT1, collectFramingTestRecords(&records))
			if test.wantBroken {
				if !errors.Is(err, errBroken) {
					t.Fatalf("push invalid header error = %v, want errBroken", err)
				}
				if len(records) != 0 {
					t.Fatalf("invalid header emitted %d records", len(records))
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestRecordFramerPendingBytesAcrossHeaderAndPayload(t *testing.T) {
	framer := newRecordFramer(0)
	raw := buildFramingTestRecord(0x17, 0x0303, []byte("0123456789"))
	var records []tlsRecord
	callback := collectFramingTestRecords(&records)

	if err := framer.push(raw[:2], streamTestT1, callback); err != nil {
		t.Fatal(err)
	}
	if got := framer.pendingBytes(); got != 2 {
		t.Fatalf("pending after partial header = %d, want 2", got)
	}
	if err := framer.push(raw[2:5], streamTestT1, callback); err != nil {
		t.Fatal(err)
	}
	if got := framer.pendingBytes(); got != 5 {
		t.Fatalf("pending after full header without body = %d, want 5", got)
	}
	if err := framer.push(raw[5:8], streamTestT1, callback); err != nil {
		t.Fatal(err)
	}
	if got := framer.pendingBytes(); got != 8 {
		t.Fatalf("pending after partial body = %d, want 8", got)
	}
	if err := framer.push(raw[8:], streamTestT2, callback); err != nil {
		t.Fatal(err)
	}
	if got := framer.pendingBytes(); got != 0 {
		t.Fatalf("pending after record = %d, want 0", got)
	}
}

func TestRecordFramerCallbackErrorPropagates(t *testing.T) {
	framer := newRecordFramer(0)
	raw := buildFramingTestRecord(0x17, 0x0303, []byte("x"))
	wantErr := errors.New("stop")
	err := framer.push(raw, streamTestT1, func(tlsRecord) error { return wantErr })
	if !errors.Is(err, wantErr) {
		t.Fatalf("push error = %v, want callback error", err)
	}
}
