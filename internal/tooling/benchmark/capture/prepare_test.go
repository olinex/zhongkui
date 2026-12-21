package bench

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// prepareFilesForTest 在 dir 下写入离线可用的基准数据：三个采样 pcap 用内嵌 test.pcap
// 内容占位（Prepare 只检查存在性），fallback.pcap 由 Prepare 生成。
func prepareFilesForTest(t *testing.T, dir string) error {
	t.Helper()
	for _, name := range []string{"test.pcap", "smallFlows.pcap", "bigFlows.pcap"} {
		if err := os.WriteFile(filepath.Join(dir, name), testPcapData, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// TestPrepareGeneratesFallback 校验准备流程：已有采样文件时跳过下载，缺失的 fallback 由
// GenerateFallbackPcap 生成且可被回放加载。
func TestPrepareGeneratesFallback(t *testing.T) {
	dir := t.TempDir()
	if err := prepareFilesForTest(t, dir); err != nil {
		t.Fatalf("write seed files: %v", err)
	}
	if err := Prepare(context.Background(), dir, nil); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	packets, err := LoadPcap(filepath.Join(dir, "fallback.pcap"))
	if err != nil {
		t.Fatalf("LoadPcap(fallback) error = %v", err)
	}
	if len(packets) != fallbackPackets {
		t.Fatalf("fallback.pcap contains %d packets, want %d", len(packets), fallbackPackets)
	}
}

// TestPrepareKeepsExistingFallback 校验已存在的 fallback 不被重复生成（尺寸与内容保持）。
func TestPrepareKeepsExistingFallback(t *testing.T) {
	dir := t.TempDir()
	if err := prepareFilesForTest(t, dir); err != nil {
		t.Fatalf("write seed files: %v", err)
	}
	fallback := filepath.Join(dir, "fallback.pcap")
	if err := GenerateFallbackPcap(fallback, 10); err != nil {
		t.Fatalf("GenerateFallbackPcap() error = %v", err)
	}
	before, err := os.Stat(fallback)
	if err != nil {
		t.Fatalf("stat fallback: %v", err)
	}
	if err := Prepare(context.Background(), dir, nil); err != nil {
		t.Fatalf("Prepare() error = %v", err)
	}
	after, err := os.Stat(fallback)
	if err != nil {
		t.Fatalf("stat fallback after prepare: %v", err)
	}
	if before.Size() != after.Size() {
		t.Fatalf("fallback.pcap was regenerated: size %d -> %d", before.Size(), after.Size())
	}
}
