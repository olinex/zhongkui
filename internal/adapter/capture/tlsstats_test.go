package capture

import (
	"testing"
	"time"

	"zhongkuisec.com/zhongkui/internal/adapter/capture/decrypt"
)

// TestTLSStatsDeltaOf 验证两次快照之间按字段做差，且未变化的字段为零。
func TestTLSStatsDeltaOf(t *testing.T) {
	previous := decrypt.StatsSnapshot{
		FlowsAwaitingKey: 3,
		FlowsDecrypting:  2,
		FlowsPassthrough: 1,
		FlowsBroken:      1,
		FlowsDropped:     4,
		FlowsEvicted:     1,
		RecordsDecrypted: 10,
		RecordsFailed:    2,
		PlaintextBytes:   1024,
		DroppedBytes:     512,
		AuthFailures:     1,
	}
	current := decrypt.StatsSnapshot{
		FlowsAwaitingKey: 5,
		FlowsDecrypting:  6,
		FlowsPassthrough: 1,
		FlowsBroken:      3,
		FlowsDropped:     9,
		FlowsEvicted:     4,
		RecordsDecrypted: 30,
		RecordsFailed:    5,
		PlaintextBytes:   4096,
		DroppedBytes:     1536,
		AuthFailures:     3,
	}

	delta := tlsStatsDeltaOf(current, previous)
	if delta.AwaitingKey != 2 || delta.Decrypting != 4 || delta.Passthrough != 0 {
		t.Fatalf("flow delta mismatch: %+v", delta)
	}
	if delta.Broken != 2 || delta.Dropped != 5 || delta.Evicted != 3 {
		t.Fatalf("terminal flow delta mismatch: %+v", delta)
	}
	if delta.RecordsDecrypted != 20 || delta.RecordsFailed != 3 {
		t.Fatalf("record delta mismatch: %+v", delta)
	}
	if delta.PlaintextBytes != 3072 || delta.DroppedBytes != 1024 || delta.AuthFailures != 2 {
		t.Fatalf("byte/auth delta mismatch: %+v", delta)
	}
}

// TestTLSStatsDeltaOfCounterReset 验证计数回绕或解密器重建时按本次累计值处理，不出现负增量。
func TestTLSStatsDeltaOfCounterReset(t *testing.T) {
	delta := tlsStatsDeltaOf(
		decrypt.StatsSnapshot{FlowsDropped: 2, PlaintextBytes: 8},
		decrypt.StatsSnapshot{FlowsDropped: 9, PlaintextBytes: 64},
	)
	if delta.Dropped != 2 || delta.PlaintextBytes != 8 {
		t.Fatalf("reset delta mismatch: %+v", delta)
	}
}

// TestNewTLSStatsReporterInterval 验证未配置或非法采样间隔时回落到 10s。
func TestNewTLSStatsReporterInterval(t *testing.T) {
	if got := newTLSStatsReporter(nil, 0).interval; got != 10*time.Second {
		t.Fatalf("interval = %s, want 10s", got)
	}
	if got := newTLSStatsReporter(nil, 3*time.Second).interval; got != 3*time.Second {
		t.Fatalf("interval = %s, want 3s", got)
	}
}
